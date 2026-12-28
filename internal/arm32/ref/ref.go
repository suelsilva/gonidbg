// Package ref holds what a real ARM run made of thousands of instructions: the
// answers the 32-bit interpreter is checked against. See gen for how they were
// produced.
package ref

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

// The addresses a case runs at. They show in results: PC, LR, stored pointers.
const (
	Slot   = 0x10000400 // the code under test
	Window = 0x10010000 // the memory it can use
	WinLen = 0x1000
	Base   = Window + 0x800 // R8 of every case
	Stack  = Window + 0x600 // SP of every case
)

// State is what an instruction can see and change, besides memory.
type State struct {
	R     [15]uint32 // R0 to R12, SP, LR
	CPSR  uint32     // N, Z, C, V, Q and GE; the other bits are zero
	FPSCR uint32
	D     [32]uint64
}

// CPSRMask selects the bits of CPSR that State has.
const CPSRMask = 0xf80f0000

// Code is one instruction, or a few that only make sense together.
type Code struct {
	Thumb bool
	Bytes []byte
	Asm   string
	Runs  []Run
}

// Run is one execution of a Code, from Input(Class, Seed).
type Run struct {
	Class byte
	Seed  uint32
	Out   State
	Mem   []Write
}

// Diff says how a result is not the recorded one, or "" if it is. The recording
// comes from a translator of ARM code to x86, and leaves to the ARM manual what
// that does its own way:
//
//   - which NaN comes out of an operation: any will do, except from class 'i';
//   - the cumulative exception bits of FPSCR, other than QC: not compared;
//   - FZ, DN, and denormals in NEON: no run has them.
func (r *Run) Diff(got State, mem []byte) string {
	want := r.Out
	for i, v := range got.R {
		if v != want.R[i] {
			return fmt.Sprintf("r%d = %#x, want %#x", i, v, want.R[i])
		}
	}
	if got.CPSR&CPSRMask != want.CPSR {
		return fmt.Sprintf("cpsr = %#x, want %#x", got.CPSR&CPSRMask, want.CPSR)
	}
	if got.FPSCR&fpscrMask != want.FPSCR {
		return fmt.Sprintf("fpscr = %#x, want %#x", got.FPSCR&fpscrMask, want.FPSCR)
	}
	for i, v := range got.D {
		if v != want.D[i] && (r.Class == 'i' || !sameNumber(v, want.D[i])) {
			return fmt.Sprintf("d%d = %#x, want %#x", i, v, want.D[i])
		}
	}
	after := Memory()
	for _, w := range r.Mem {
		copy(after[w.Addr-Window:], w.Data)
	}
	for i, b := range after {
		if mem[i] != b {
			return fmt.Sprintf("byte at %#x = %#x, want %#x", Window+i, mem[i], b)
		}
	}
	return ""
}

const fpscrMask = ^uint32(0x9f)

// sameNumber compares a double, or two singles: a NaN is as good as another.
func sameNumber(a, b uint64) bool {
	nan := func(v uint32) bool { return v<<1 > 0xff000000 }
	same := func(a, b uint32) bool { return a == b || nan(a) && nan(b) }
	return a<<1 > 0xffe0000000000000 && b<<1 > 0xffe0000000000000 ||
		same(uint32(a), uint32(b)) && same(uint32(a>>32), uint32(b>>32))
}

// Write is memory that came out different.
type Write struct {
	Addr uint32
	Data []byte
}

type rng uint64

func (r *rng) next() uint64 {
	*r += 0x9e3779b97f4a7c15
	z := uint64(*r)
	z = (z ^ z>>30) * 0xbf58476d1ce4e5b9
	z = (z ^ z>>27) * 0x94d049bb133111eb
	return z ^ z>>31
}

func (r *rng) pick(n int) int { return int(r.next() >> 33 % uint64(n)) }

var ints = []uint32{0, 1, 2, 7, 8, 15, 16, 31, 32, 33, 64, 255, 256, 0x7f, 0x80, 0x7fff, 0x8000, 0xffff, 0x10000,
	0x7fffffff, 0x80000000, 0x80000001, 0xffffffff, 0xfffffffe, 0xffff8000, 0x00ff00ff, 0x80808080, 0x7f7f7f7f, 0x80007fff}

var singles = []uint32{0, 0x80000000, 0x3f800000, 0xbf800000, 0x3f000000, 0x40200000, 0x40600000, 0xc0200000, // 0, 1, 0.5, 2.5, 3.5
	0x7f800000, 0xff800000, 0x7fc00000, 0x7fc12345, 0xffc00001, 0x7f812345, 0xffa00000, // infinities, quiet and signalling NaNs
	0x00000001, 0x807fffff, 0x00800000, 0x7f7fffff, 0xff7fffff, // denormals, smallest and largest
	0x4effffff, 0x4f000000, 0xcf000000, 0x4f7fffff, 0x4f800000, 0x477fff00, 0x33000000, 0x3effffff} // edges of the conversions

var doubles = []uint64{0, 1 << 63, 0x3ff0000000000000, 0xbff0000000000000, 0x3fe0000000000000, 0x4004000000000000, 0xc004000000000000,
	0x7ff0000000000000, 0xfff0000000000000, 0x7ff8000000000000, 0x7ff8000012345678, 0xfff8000000000001, 0x7ff4000012345678, 0xfff0000000000001,
	1, 0x800fffffffffffff, 0x0010000000000000, 0x7fefffffffffffff,
	0x41dfffffffc00000, 0x41e0000000000000, 0xc1e0000000000000, 0xc1e0000000200000, 0x41efffffffe00000, 0x41f0000000000000,
	0x47efffffe0000000, 0x47effffff0000000, 0x380fffffffffffff, 0x36a0000000000000, 0x3690000000000000} // edges of double to single

func (r *rng) integer() uint32 {
	if r.pick(2) == 0 {
		return ints[r.pick(len(ints))]
	}
	return uint32(r.next())
}

func (r *rng) single() uint32 {
	switch r.pick(4) {
	case 0:
		return singles[r.pick(len(singles))]
	case 1: // any bits
		return uint32(r.next())
	default: // about the size of the others, so that sums round and cancel
		return math.Float32bits(float32(int32(r.next())) / float32(uint32(1)<<r.pick(32)))
	}
}

func (r *rng) normal() uint32 {
	for {
		v := singles[r.pick(len(singles))]
		if r.pick(4) != 0 {
			v = math.Float32bits(float32(int32(r.next())) / float32(uint32(1)<<r.pick(32)))
		}
		// Neither NaNs nor numbers whose product is out of range.
		if e := v >> 23 & 0xff; v<<1 == 0 || v<<1 == 0xff000000 || e > 80 && e < 170 {
			return v
		}
	}
}

func (r *rng) double() uint64 {
	switch r.pick(4) {
	case 0:
		return doubles[r.pick(len(doubles))]
	case 1:
		return r.next()
	default:
		return math.Float64bits(float64(int64(r.next())) / float64(uint64(1)<<r.pick(64)))
	}
}

// lanes is a vector of 8, 16, 32 or 64-bit integers, half of them edge cases.
func (r *rng) lanes() uint64 {
	size := 8 << r.pick(4)
	var v uint64
	for at := 0; at < 64; at += size {
		x := r.next()
		switch r.pick(6) {
		case 0:
			x = 0
		case 1:
			x = ^uint64(0)
		case 2:
			x = 1 << (size - 1)
		case 3:
			x = 1<<(size-1) - 1
		case 4: // a shift count
			x = uint64(int64(r.pick(2*size+4) - size - 2))
		}
		v |= (x & (^uint64(0) >> (64 - size))) << at
	}
	return v
}

// Input is the state a run starts from. The class says what D0 to D31 hold and
// how FPSCR rounds:
//
//	i     integers
//	s, d  singles or doubles of any kind, in every rounding mode
//	S, D  the same, rounding to nearest
//	n     singles without NaNs or denormals, rounding to nearest
//
// Flush-to-zero and default-NaN are never on; see Diff.
func Input(class byte, seed uint32) State {
	r := rng(uint64(seed)<<8 | uint64(class))
	var s State
	for i := range s.R {
		s.R[i] = r.integer()
	}
	s.R[8], s.R[13] = Base, Stack
	s.R[9] = uint32(r.pick(33)) * 4 // an index
	s.CPSR = uint32(r.next()) & 0xf00f0000
	s.FPSCR = uint32(r.next()) & 0xf0000000
	for i := range s.D {
		switch class {
		case 's', 'S':
			s.D[i] = uint64(r.single()) | uint64(r.single())<<32
		case 'd', 'D':
			s.D[i] = r.double()
		case 'n':
			s.D[i] = uint64(r.normal()) | uint64(r.normal())<<32
		default:
			s.D[i] = r.lanes()
		}
	}
	if class == 's' || class == 'd' {
		s.FPSCR |= uint32(r.pick(4)) << 22 // RMode
	}
	return s
}

// Memory is what Window holds before each run.
func Memory() []byte {
	r, b := rng(32), make([]byte, WinLen)
	for i := range b {
		b[i] = byte(r.next())
	}
	return b
}

//go:embed instructions.txt.gz
var instructions []byte

// Instructions reads the recorded runs.
func Instructions() ([]Code, error) {
	z, err := gzip.NewReader(bytes.NewReader(instructions))
	if err != nil {
		return nil, err
	}
	return Read(z)
}

// Format writes codes as text: a line for each code ("T 1840 adds r0, r0, r1"),
// then one per run ("  i17 r0=5 psr=20000000"), with only what changed.
func Format(w io.Writer, codes []Code) error {
	b := bufio.NewWriter(w)
	for _, c := range codes {
		mode := 'A'
		if c.Thumb {
			mode = 'T'
		}
		fmt.Fprintf(b, "%c %x %s\n", mode, c.Bytes, c.Asm)
		for _, r := range c.Runs {
			fmt.Fprintf(b, "  %c%d", r.Class, r.Seed)
			in := Input(r.Class, r.Seed)
			for i, v := range r.Out.R {
				if v != in.R[i] {
					fmt.Fprintf(b, " r%d=%x", i, v)
				}
			}
			if r.Out.CPSR != in.CPSR {
				fmt.Fprintf(b, " psr=%x", r.Out.CPSR)
			}
			if r.Out.FPSCR&fpscrMask != in.FPSCR {
				fmt.Fprintf(b, " fpscr=%x", r.Out.FPSCR&fpscrMask)
			}
			for i, v := range r.Out.D {
				if v != in.D[i] {
					fmt.Fprintf(b, " d%d=%x", i, v)
				}
			}
			for _, m := range r.Mem {
				fmt.Fprintf(b, " @%x=%x", m.Addr-Window, m.Data)
			}
			fmt.Fprintln(b)
		}
	}
	return b.Flush()
}

// Read parses what Format wrote.
func Read(rd io.Reader) ([]Code, error) {
	var codes []Code
	s := bufio.NewScanner(rd)
	for n := 1; s.Scan(); n++ {
		line := s.Text()
		run, isRun := strings.CutPrefix(line, "  ")
		var err error
		if !isRun {
			f := strings.SplitN(line, " ", 3)
			if len(f) != 3 {
				return nil, fmt.Errorf("line %d: %q", n, line)
			}
			c := Code{Thumb: f[0] == "T", Asm: f[2]}
			c.Bytes, err = hex.DecodeString(f[1])
			codes = append(codes, c)
		} else if len(codes) == 0 {
			err = fmt.Errorf("a run before any code")
		} else {
			var r Run
			r, err = readRun(run)
			c := &codes[len(codes)-1]
			c.Runs = append(c.Runs, r)
		}
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
	}
	return codes, s.Err()
}

func readRun(line string) (Run, error) {
	f := strings.Fields(line)
	if len(f) == 0 || len(f[0]) < 2 {
		return Run{}, fmt.Errorf("run %q", line)
	}
	seed, err := strconv.ParseUint(f[0][1:], 10, 32)
	if err != nil {
		return Run{}, err
	}
	r := Run{Class: f[0][0], Seed: uint32(seed)}
	r.Out = Input(r.Class, r.Seed)
	for _, item := range f[1:] {
		name, value, _ := strings.Cut(item, "=")
		if at, ok := strings.CutPrefix(name, "@"); ok {
			off, err := strconv.ParseUint(at, 16, 32)
			if err != nil {
				return Run{}, err
			}
			data, err := hex.DecodeString(value)
			if err != nil {
				return Run{}, err
			}
			r.Mem = append(r.Mem, Write{Window + uint32(off), data})
			continue
		}
		v, err := strconv.ParseUint(value, 16, 64)
		if err != nil {
			return Run{}, err
		}
		i, _ := strconv.Atoi(name[1:])
		switch {
		case name == "psr":
			r.Out.CPSR = uint32(v)
		case name == "fpscr":
			r.Out.FPSCR = uint32(v)
		case name[0] == 'r' && i < len(r.Out.R):
			r.Out.R[i] = uint32(v)
		case name[0] == 'd' && i < len(r.Out.D):
			r.Out.D[i] = v
		default:
			err = fmt.Errorf("unknown item %q", item)
		}
		if err != nil {
			return Run{}, err
		}
	}
	return r, nil
}
