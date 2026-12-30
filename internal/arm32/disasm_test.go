package arm32

import (
	"bufio"
	"compress/gzip"
	"encoding/binary"
	"fmt"
	"math/rand"
	"os"
	"strings"
	"testing"
)

func disasm(raw, pc uint32, thumb bool) string {
	d := Disassembler{Thumb: thumb}
	return next(&d, raw, pc)
}

func next(d *Disassembler, raw, pc uint32) string {
	code := binary.LittleEndian.AppendUint32(nil, raw)
	if d.Thumb && raw>>16 != 0 {
		code = binary.LittleEndian.AppendUint32(nil, raw<<16|raw>>16)
	}
	text, got, _ := d.Next(code, pc)
	if d.Thumb && raw>>16 == 0 {
		got &= 0xffff
	}
	if got != raw {
		return fmt.Sprintf("read as %#x", got)
	}
	return text
}

// testdata/disasm.txt.gz has instructions for which llvm-objdump writes the same, once
// numbers are in one base: those of ref, and random ones of every pattern. Among them
// are those that are no instruction for either.
func TestDisasmAgainstLLVM(t *testing.T) {
	againstLLVM(t, "testdata/disasm.txt.gz", 10000)
	againstLLVM(t, "testdata/disasm-newer.txt.gz", 3000) // those of newer.go
}

func againstLLVM(t *testing.T, path string, atLeast int) {
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	lines, bad := 0, 0
	for sc := bufio.NewScanner(z); sc.Scan(); lines++ {
		var mode string
		var raw, pc uint32
		if _, err := fmt.Sscanf(sc.Text(), "%s %x %x", &mode, &raw, &pc); err != nil {
			t.Fatal(sc.Text(), err)
		}
		want := strings.SplitN(sc.Text(), " ", 4)[3]
		if got := disasm(raw, pc, mode == "t"); got != want {
			if bad++; bad < 20 {
				t.Errorf("%s %#x: %q, want %q", mode, raw, got, want)
			}
		}
	}
	if lines < atLeast || bad != 0 {
		t.Errorf("%d of %d are wrong", bad, lines)
	}
}

// What LLVM says nothing about, or says in another way.
func TestDisasmForms(t *testing.T) {
	for _, tc := range []struct {
		raw   uint32
		thumb bool
		want  string
	}{
		{0xf57ff070, false, "sb"},
		{0xf3bf8f70, true, "sb"},
		{0xe52de004, false, "push {lr}"},
		{0xe49df004, false, "pop {pc}"},
		{0xe59f0010, false, "ldr r0, [pc, #0x10] ; 0x1018"},
		{0xe51f0010, false, "ldr r0, [pc, #-0x10] ; 0xff8"},
		{0xeafffffe, false, "b 0x1000"},
		{0xfa000000, false, "blx 0x1008"},
		{0xfb000000, false, "blx 0x100a"},
		{0xe7f000f0, false, ".word 0xe7f000f0"},
		{0xee29c7ee, false, ".word 0xee29c7ee"},
		{0xec5f0b10, false, ".word 0xec5f0b10"}, // vmov r0, pc, d0
		{0xec50fb10, false, ".word 0xec50fb10"},
		{0x4801, true, "ldr r0, [pc, #0x4] ; 0x1008"},
		{0xa001, true, "adr r0, #0x4 ; 0x1008"},
		{0xf2af0004, true, "adr.w r0, #-0x4 ; 0x1000"},
		{0xe7fe, true, "b 0x1000"},
		{0xf7fffffe, true, "bl 0x1000"},
		{0xde01, true, "udf #0x1"},
		{0xb802, true, ".short 0xb802"},
	} {
		if got := disasm(tc.raw, 0x1000, tc.thumb); got != tc.want {
			t.Errorf("%#x: %q, want %q", tc.raw, got, tc.want)
		}
	}
}

// Whatever the interpreter runs has a text, and every pattern is of use.
func TestDisasmIsComplete(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	missing := 0
	try := func(raw uint32, thumb bool) {
		var in inst
		var h handler
		switch {
		case !thumb:
			h, _ = decodeARM(&in, raw, 0)
		case raw>>16 != 0:
			h, _ = decodeThumb32(&in, raw, 0)
		default:
			h, _ = decodeThumb16(&in, raw, 0, false)
		}
		text := disasm(raw, 0, thumb)
		data := strings.HasPrefix(text, ".") || strings.HasPrefix(text, "udf") || strings.HasPrefix(text, "read")
		if (h == nil) != data {
			if missing++; missing < 20 {
				t.Errorf("thumb=%v %#08x: %s, but decoded = %v", thumb, raw, text, h != nil)
			}
		}
	}
	for range 300000 {
		raw := rnd.Uint32()
		try(raw, false)
		try(raw|0xe<<28, false)
		if raw>>27 >= 29 {
			try(raw, true)
		}
	}
	for raw := uint32(0); raw < 0xe800; raw++ {
		try(raw, true)
	}

	tb := tables()
	for name, table := range map[string][]compiled{"arm": tb.arm, "uncond": tb.uncond, "vfp": tb.vfp, "neon": tb.neon, "thumb16": tb.thumb16, "thumb32": tb.thumb32} {
		for i := range table {
			p, reached := &table[i], false
			for range 2000 {
				raw := rnd.Uint32()&^p.mask | p.value
				if name == "thumb16" {
					raw &= 0xffff
				}
				first := 0
				for table[first].mask&raw != table[first].value {
					first++
				}
				reached = reached || first == i
			}
			if !reached {
				t.Errorf("%s: %q never comes out", name, p.text)
			}
		}
	}
}

// Inside an IT block instructions have conditions, and the short ones set no flags.
func TestDisasmIT(t *testing.T) {
	d := Disassembler{Thumb: true}
	for _, tc := range []struct {
		raw  uint32
		want string
	}{
		{0xbf16, "itet ne"}, {0x1840, "addne r0, r0, r1"}, {0xf04f0001, "moveq.w r0, #0x1"}, {0x4288, "cmpne r0, r1"},
		{0x1840, "adds r0, r0, r1"},
		{0xbf08, "it eq"}, {0x4770, "bxeq lr"}, {0x4770, "bx lr"},
		{0xbfe8, "it al"}, {0x2001, "mov r0, #0x1"},
		{0xbf37, "itett lo"}, {0xee300a00, "vaddlo.f32 s0, s0, s0"}, {0xef400840, "vaddhs.i8 q8, q0, q0"}, {0xbf00, "noplo"}, {0xdf00, "svclo #0x0"}, {0xdf00, "svc #0x0"},
	} {
		if got := next(&d, tc.raw, 0); got != tc.want {
			t.Errorf("%#x: %q, want %q", tc.raw, got, tc.want)
		}
	}
	if s := (ITState(0x64001030)); s != 0x12 {
		t.Errorf("ITSTATE = %#x", s)
	}
	for _, code := range [][]byte{nil, {0}, {0x4f, 0xf0}, {0x4f, 0xf0, 1}} {
		if text, _, n := (&Disassembler{Thumb: true}).Next(code, 0); n != 0 {
			t.Errorf("% x: %q, %d", code, text, n)
		}
	}
}

func TestFlow(t *testing.T) {
	reg := func(i int) uint32 { return 0x2000 + uint32(i) }
	const thumb, z = 1 << 5, 1 << 30
	for _, tc := range []struct {
		raw  uint32
		size int
		cpsr uint32
		want Flow
	}{
		{0xeb000000, 4, 0, Flow{Call: true, Target: 0x1008, Reg: -1}},
		{0xebfffffe, 4, 0, Flow{Call: true, Target: 0x1000, Reg: -1}},
		{0x0b000000, 4, 0, Flow{}},
		{0x0b000000, 4, z, Flow{Call: true, Target: 0x1008, Reg: -1}},
		{0xfb000000, 4, 0, Flow{Call: true, Target: 0x100b, Reg: -1}},
		{0xe12fff33, 4, 0, Flow{Call: true, Target: 0x2003, Reg: 3}},
		{0xe12fff13, 4, 0, Flow{Reg: -1}},
		{0xef000000, 4, 0, Flow{SVC: true, Reg: -1}},
		{0x4798, 2, thumb, Flow{Call: true, Target: 0x2003, Reg: 3}},
		{0x4718, 2, thumb, Flow{Reg: -1}},
		{0xdf00, 2, thumb, Flow{SVC: true, Reg: -1}},
		{0xf000f801, 4, thumb, Flow{Call: true, Target: 0x1007, Reg: -1}},
		{0xf000e802, 4, thumb, Flow{Call: true, Target: 0x1008, Reg: -1}},
		{0xf000b801, 4, thumb, Flow{Reg: -1}},
		{0x4798, 2, thumb | 8<<8, Flow{}}, // it eq
		{0x4798, 2, thumb | 8<<8 | z, Flow{Call: true, Target: 0x2003, Reg: 3}},
	} {
		if got := FlowOf(tc.raw, tc.size, 0x1000, tc.cpsr, reg); got != tc.want {
			t.Errorf("%#x with %#x: %+v, want %+v", tc.raw, tc.cpsr, got, tc.want)
		}
	}
}
