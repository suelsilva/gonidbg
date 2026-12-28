package ref

import (
	"bytes"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
)

func TestInstructions(t *testing.T) {
	codes, err := Instructions()
	if err != nil {
		t.Fatal(err)
	}
	runs, thumb := 0, 0
	for _, c := range codes {
		if len(c.Bytes) == 0 || len(c.Runs) == 0 {
			t.Errorf("%s: %d bytes, %d runs", c.Asm, len(c.Bytes), len(c.Runs))
		}
		if c.Thumb {
			thumb++
		}
		runs += len(c.Runs)
	}
	if len(codes) < 12000 || runs < 48000 || thumb < 5000 || thumb > len(codes)-5000 {
		t.Errorf("%d codes, %d of them Thumb, %d runs", len(codes), thumb, runs)
	}

	// What is read is what was written.
	var first bytes.Buffer
	if err := Format(&first, codes); err != nil {
		t.Fatal(err)
	}
	again, err := Read(bytes.NewReader(first.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	var second bytes.Buffer
	if err := Format(&second, again); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first.Bytes(), second.Bytes()) {
		t.Error("Format and Read do not agree")
	}
}

// A few instructions computed here, to know that the inputs, the outputs and the
// text of a code belong together.
func TestKnownResults(t *testing.T) {
	codes, err := Instructions()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, c := range codes {
		var a, b, x, y int
		for _, r := range c.Runs {
			in, want := Input(r.Class, r.Seed), Input(r.Class, r.Seed)
			name, _, _ := strings.Cut(c.Asm, " ")
			scan := func(format string) bool {
				args := []any{&a, &b, &x, &y}[:strings.Count(format, "%d")]
				_, err := fmt.Sscanf(c.Asm+" end", format+" end", args...) // " end": nothing follows
				return err == nil
			}
			switch {
			case name == "adds" && scan("adds r%d, r%d, r%d"):
				n, m := in.R[b], in.R[x]
				sum := n + m
				want.R[a] = sum
				want.CPSR &= 0x0fffffff
				want.CPSR |= sum&(1<<31) | (n&m|(n|m)&^sum)>>31<<29 | (n^sum)&(m^sum)>>31<<28
				if sum == 0 {
					want.CPSR |= 1 << 30
				}
			case name == "ubfx" && scan("ubfx r%d, r%d, #%d, #%d"):
				want.R[a] = in.R[b] >> x & (1<<y - 1)
			case name == "movt" && scan("movt r%d, #%d"):
				want.R[a] = in.R[a]&0xffff | uint32(b)<<16
			case name == "vadd.i32" && scan("vadd.i32 d%d, d%d, d%d"):
				n, m := in.D[b], in.D[x]
				want.D[a] = uint64(uint32(n)+uint32(m)) | (n>>32+m>>32)<<32
			case name == "vadd.f64" && scan("vadd.f64 d%d, d%d, d%d") && in.FPSCR&0xc00000 == 0:
				want.D[a] = math.Float64bits(math.Float64frombits(in.D[b]) + math.Float64frombits(in.D[x]))
			default:
				continue
			}
			seen[name]++
			if d := r.Diff(want, Memory()); d != "" {
				t.Errorf("%s, seed %d: computed %s", c.Asm, r.Seed, d)
			}
		}
	}
	for _, name := range []string{"adds", "ubfx", "movt", "vadd.i32", "vadd.f64"} {
		if seen[name] < 4 {
			t.Errorf("%s: %d runs", name, seen[name])
		}
	}
}

func TestDiff(t *testing.T) {
	r := Run{Class: 's', Seed: 7}
	r.Out = Input('s', 7)
	r.Out.D[3] = 0x7fc00000_3f800000
	r.Out.FPSCR &^= 0x9f
	r.Mem = []Write{{Window + 5, []byte{1, 2}}}
	mem := Memory()
	mem[5], mem[6] = 1, 2
	for name, c := range map[string]struct {
		same   bool
		change func(s *State, mem []byte)
	}{
		"nothing":           {true, func(*State, []byte) {}},
		"another NaN":       {true, func(s *State, _ []byte) { s.D[3] = 0xffa00001_3f800000 }},
		"exception bits":    {true, func(s *State, _ []byte) { s.FPSCR |= 0x91 }},
		"mode bits of CPSR": {true, func(s *State, _ []byte) { s.CPSR |= 0x30 }},
		"a register":        {false, func(s *State, _ []byte) { s.R[14]++ }},
		"a flag":            {false, func(s *State, _ []byte) { s.CPSR ^= 1 << 27 }},
		"QC":                {false, func(s *State, _ []byte) { s.FPSCR ^= 1 << 27 }},
		"a number for NaN":  {false, func(s *State, _ []byte) { s.D[3] = 0x7f800000_3f800000 }},
		"the other half":    {false, func(s *State, _ []byte) { s.D[3]++ }},
		"memory written":    {false, func(_ *State, m []byte) { m[6] = 3 }},
		"memory not":        {false, func(_ *State, m []byte) { m[4095]++ }},
	} {
		s, m := r.Out, slices.Clone(mem)
		c.change(&s, m)
		if d := r.Diff(s, m); (d == "") != c.same {
			t.Errorf("%s: %q", name, d)
		}
	}
	// With integers in them, D registers have no NaNs to forgive.
	r.Class = 'i'
	s := r.Out
	s.D[3] = 0xffa00001_3f800000
	if r.Diff(s, mem) == "" {
		t.Error("another NaN passed for class i")
	}
}

func TestInput(t *testing.T) {
	for seed := range uint32(2000) {
		for _, class := range []byte("isdSDn") {
			in := Input(class, seed)
			if in != Input(class, seed) {
				t.Fatal("an input changes from one call to the next")
			}
			if in.R[8] != Base || in.R[13] != Stack || in.R[9] > 128 || in.R[9]&3 != 0 {
				t.Fatalf("%c%d: r8=%#x r9=%#x sp=%#x", class, seed, in.R[8], in.R[9], in.R[13])
			}
			if in.FPSCR&^0xf0c00000 != 0 || in.FPSCR&0xc00000 != 0 && class != 's' && class != 'd' {
				t.Fatalf("%c%d: fpscr=%#x", class, seed, in.FPSCR)
			}
			for _, v := range in.D {
				for _, h := range []uint32{uint32(v), uint32(v >> 32)} {
					f := math.Abs(float64(math.Float32frombits(h)))
					if class == 'n' && f != 0 && !(f > 1e-15) {
						t.Fatalf("n%d: %#x", seed, h)
					}
				}
			}
		}
	}
}
