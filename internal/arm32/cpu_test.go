package arm32

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/suelsilva/gonidbg/internal/arm32/ref"
	"github.com/suelsilva/gonidbg/internal/arm64"
)

// boot returns a CPU about to run code, given in hexadecimal, at ref.Slot.
func boot(t testing.TB, code string, thumb bool) *CPU {
	t.Helper()
	c := newRef(t)
	if err := c.Mem.HostWrite(ref.Window, ref.Memory()); err != nil {
		t.Fatal(err)
	}
	poke(t, c, ref.Slot, code)
	c.PC, c.Thumb = ref.Slot, thumb
	c.R[8], c.R[rSP] = ref.Base, ref.Stack
	return c
}

func poke(t testing.TB, c *CPU, at uint64, code string) {
	t.Helper()
	b, err := hex.DecodeString(code)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Mem.HostWrite(at, b); err != nil {
		t.Fatal(err)
	}
}

func (c *CPU) mustRun(t testing.TB, count uint64) {
	t.Helper()
	if err := c.Run(0, count); err != nil {
		t.Fatal(err)
	}
}

func word(t testing.TB, c *CPU, at uint64) uint32 {
	t.Helper()
	b := make([]byte, 4)
	if err := c.Mem.HostRead(at, b); err != nil {
		t.Fatal(err)
	}
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

const (
	// mcr p15, 0, r0, c7, c10, 5; clrex; dsb sy; isb sy; pld [r0, r1]; pli [r0, #4]; cpsid i
	hints = "ba0f07ee1ff07ff54ff07ff56ff07ff501f0d0f704f0d0f480000cf1"

	exclAddress = "9f0f98e1932f8de1"         // ldrex r0, [r8]; strex r2, r3, [sp]
	exclSize    = "9f0f98e1932fc8e1"         // ldrex r0, [r8]; strexb r2, r3, [r8]
	exclTwice   = "9f0fb8e1942fa8e1943fa8e1" // ldrexd r0, r1, [r8]; strexd r2, r4, r5, [r8]; strexd r3, r4, r5, [r8]

	vldrLiteral = "00bf9fed020b9fed031affe7111111112222222233333333"

	vfpAdd       = "200a30ee" // vadd.f32 s0, s0, s1
	vfpMla       = "020b01ee" // vmla.f64 d0, d1, d2
	vfpFma       = "020ba1ee" // vfma.f64 d0, d1, d2
	vfpFnms      = "020b91ee" // vfnms.f64 d0, d1, d2
	vfpCmp0      = "400bb5ee" // vcmp.f64 d0, #0
	vfpFromU     = "400ab8ee" // vcvt.f32.u32 s0, s0
	vfpFromFixed = "ce0abaee" // vcvt.f32.s32 s0, s0, #4
)

func TestExceptions(t *testing.T) {
	for _, tc := range []struct {
		code  string
		thumb bool
		intno uint32
		pc    uint64
	}{
		{"000000ef", false, arm64.ExcpSWI, ref.Slot + 4},
		{"00df", true, arm64.ExcpSWI, ref.Slot + 2},
		{"710020e1", false, arm64.ExcpBKPT, ref.Slot},
		{"01be", true, arm64.ExcpBKPT, ref.Slot},
	} {
		c := boot(t, tc.code, tc.thumb)
		if err := c.Run(0, 1); err == nil {
			t.Errorf("%s: no error without a hook", tc.code)
		}
		c = boot(t, tc.code, tc.thumb)
		calls := 0
		c.AddInterruptHook(func(intno uint32) {
			calls++
			if intno != tc.intno || c.PC != tc.pc {
				t.Errorf("%s: exception %d at %#x, want %d at %#x", tc.code, intno, c.PC, tc.intno, tc.pc)
			}
			c.Stop()
		})
		c.mustRun(t, 0)
		if calls != 1 {
			t.Errorf("%s: hook called %d times", tc.code, calls)
		}
	}
}

func TestErrors(t *testing.T) {
	// UDF, in both sizes and modes. The error has the encoding as it is written.
	for _, tc := range []struct {
		code  string
		thumb bool
		raw   uint32
	}{{"f000f0e7", false, 0xe7f000f0}, {"00de", true, 0xde00}, {"f0f700a0", true, 0xf7f0a000}} {
		c := boot(t, tc.code, tc.thumb)
		var u *arm64.UndefinedError
		if err := c.Run(0, 1); !errors.As(err, &u) || u.PC != ref.Slot || u.Insn != tc.raw {
			t.Errorf("%s: %v", tc.code, err)
		}
	}
	// An access that faults leaves registers, and memory, as they were. These
	// begin in the window and end past it.
	for name, code := range map[string]string{
		"ldm": "0f00b8e8", "ldr": "0400b8e5", "ldrd": "d800e8e1", "str": "0400a8e5", "vldm": "080bb8ec", "vstm": "080ba8ec", "stm": "0f00a8e8", "strd": "f800e8e1",
	} {
		c := boot(t, code, false)
		c.R[8] = ref.Window + ref.WinLen - 8
		if name == "ldr" || name == "str" {
			c.R[8] += 4
		}
		if name == "ldrd" || name == "strd" {
			c.R[8] -= 4
		}
		before, d := c.R, c.D
		var f *arm64.Fault
		if err := c.Run(0, 1); !errors.As(err, &f) || f.PC != ref.Slot || f.Addr < ref.Window+ref.WinLen {
			t.Errorf("%s: %v", name, err)
		}
		mem := make([]byte, ref.WinLen)
		if err := c.Mem.HostRead(ref.Window, mem); err != nil {
			t.Fatal(err)
		}
		if c.R != before || c.D != d || string(mem) != string(ref.Memory()) || c.PC != ref.Slot {
			t.Errorf("%s: something changed", name)
		}
	}
}

// cmp r0, r0; itttt eq; add r1, #1; ldr r2, [r3]; add r1, #1; add r1, #1
const itBlock = "804201bf491c1a68491c491c"

// An IT block can be left and taken up again anywhere.
func TestITBlockInterrupted(t *testing.T) {
	c := boot(t, itBlock, true) // the load faults
	c.R[3] = 0x20
	if err := c.Run(0, 0); err == nil || c.PC != ref.Slot+6 || c.R[1] != 1 {
		t.Fatalf("%v at %#x, r1 = %d", err, c.PC, c.R[1])
	}
	x := c.SaveContext()
	if got := c.CPSR()>>8&0xfc | c.CPSR()>>25&3; got != 0x02 {
		t.Errorf("ITSTATE = %#x", got)
	}
	// With the page there, it goes on, from the saved state or from CPSR.
	psr := c.CPSR()
	for _, resume := range []func(){func() { c.RestoreContext(x) }, func() { c.R[1], c.PC = 1, ref.Slot+6; c.SetCPSR(psr) }} {
		c.it, c.NZCV, c.Thumb = 0, 0, false
		resume()
		c.R[3] = ref.Base
		if err := c.Run(ref.Slot+12, 0); err != nil || c.R[1] != 3 || c.R[2] != word(t, c, ref.Base) || c.it != 0 {
			t.Errorf("%v, r1 = %d, r2 = %#x", err, c.R[1], c.R[2])
		}
	}
	// cmp r0, r0; it eq; ldreq r2, [r3]: the first of a block.
	c = boot(t, "804208bf1a68", true)
	c.R[3] = 0x20
	if err := c.Run(0, 0); err == nil || c.it != 0x08 || c.PC != ref.Slot+4 {
		t.Errorf("%v at %#x, ITSTATE = %#x", err, c.PC, c.it)
	}
	// One at a time, by count.
	c = boot(t, itBlock, true)
	c.R[3] = ref.Base
	for k := range 6 {
		if err := c.Run(0, 1); err != nil || c.PC != ref.Slot+2*uint64(k+1) {
			t.Fatalf("step %d: %v at %#x", k, err, c.PC)
		}
	}
	if c.R[1] != 3 || c.InsnCount() != 6 {
		t.Errorf("r1 = %d after %d instructions", c.R[1], c.InsnCount())
	}
	// ite eq; moveq r1, #1; movne r1, #2; movs r1, #0. The same encoding sets flags
	// after the block, and not in it: each slot has to know.
	c = boot(t, "0cbf012102210021", true)
	c.mustRun(t, 3)
	if c.R[1] != 2 || c.NZCV != 0 {
		t.Errorf("r1 = %d, nzcv = %#x", c.R[1], c.NZCV)
	}
	c.mustRun(t, 1)
	if c.R[1] != 0 || c.NZCV != flagZ {
		t.Errorf("after: r1 = %d, nzcv = %#x", c.R[1], c.NZCV)
	}
	c.PC, c.NZCV = ref.Slot+2, flagN // into the block, past its IT
	c.mustRun(t, 2)
	if c.R[1] != 2 || c.NZCV != 0 {
		t.Errorf("outside: r1 = %d, nzcv = %#x", c.R[1], c.NZCV)
	}
	c.PC, c.NZCV = ref.Slot, flagZ
	c.mustRun(t, 3)
	if c.R[1] != 1 || c.NZCV != flagZ {
		t.Errorf("again: r1 = %d, nzcv = %#x", c.R[1], c.NZCV)
	}
}

// Every way of running gives the same: at once, one instruction at a time, and
// with a hook on each, which must see them all.
func TestWaysOfRunning(t *testing.T) {
	codes, err := ref.Instructions()
	if err != nil {
		t.Fatal(err)
	}
	c := newRef(t)
	hooked := newRef(t)
	var seen []uint64
	hooked.AddCodeHook(1, 0, func(at uint64, size uint32) {
		if size != 2 && size != 4 || !hooked.Thumb && size != 4 {
			t.Errorf("size %d at %#x", size, at)
		}
		seen = append(seen, at)
	})
	for k, code := range codes {
		if len(code.Bytes) < 5 && k%20 != 0 {
			continue
		}
		r := code.Runs[0]
		in := ref.Input(r.Class, r.Seed)
		seen = seen[:0]
		got, mem, err := runCode(hooked, code.Bytes, code.Thumb, in)
		if d := r.Diff(got, mem); err != nil || d != "" {
			t.Errorf("hooked: %s: %v %s", code.Asm, err, d)
		}
		if _, _, err := runCode(c, nil, code.Thumb, in); err != nil {
			t.Fatal(err)
		}
		if err := c.Mem.HostWrite(ref.Slot, code.Bytes); err != nil {
			t.Fatal(err)
		}
		c.PC, c.Thumb = ref.Slot, code.Thumb
		steps := 0
		for end := ref.Slot + uint64(len(code.Bytes)); c.PC != end && steps < 1000; steps++ {
			if steps >= len(seen) || seen[steps] != c.PC {
				t.Fatalf("%s: step %d is at %#x, the hook saw %#x", code.Asm, steps, c.PC, seen)
			}
			if err := c.Run(end, 1); err != nil {
				t.Fatal(err)
			}
		}
		if err := c.Mem.HostRead(ref.Window, mem); err != nil {
			t.Fatal(err)
		}
		if d := r.Diff(getState(c), mem); d != "" || steps != len(seen) {
			t.Errorf("stepped: %s: %s, %d steps of %d", code.Asm, d, steps, len(seen))
		}
	}
}

// Code of several pages gives the same with a hook on every instruction.
func TestLongCodeWithHooks(t *testing.T) {
	const n = 2500 // of each
	for _, thumb := range []bool{false, true} {
		var want uint32
		var code strings.Builder
		for i := range uint32(n) {
			v := i * 7 & 0xff
			want = want*3 + v
			if thumb {
				fmt.Fprintf(&code, "%02x2001eb41010918", v) // movs r0, #v; add.w r1, r1, r1, lsl #1; adds r1, r1, r0
			} else {
				fmt.Fprintf(&code, "%02x00a0e3811081e0001081e0", v)
			}
		}
		for _, hooked := range []bool{false, true} {
			c := newRef(t)
			if err := c.Mem.Map(0x200000, 0x10000, arm64.ProtAll); err != nil {
				t.Fatal(err)
			}
			poke(t, c, 0x200000, code.String())
			seen := 0
			if hooked {
				c.AddCodeHook(1, 0, func(uint64, uint32) { seen++ })
			}
			c.PC, c.Thumb = 0x200000, thumb
			if c.mustRun(t, 3*n); c.R[1] != want || hooked && seen != 3*n {
				t.Errorf("thumb=%v hooked=%v: r1 = %#x, want %#x; %d seen", thumb, hooked, c.R[1], want, seen)
			}
		}
	}
}

func TestHookChangesCourse(t *testing.T) {
	c := boot(t, "0100a0e30200a0e3", false) // mov r0, #1; mov r0, #2
	remove := c.AddCodeHook(ref.Slot, ref.Slot, func(uint64, uint32) { c.PC += 4 })
	c.R[0] = 9
	if err := c.Run(ref.Slot+4, 0); err != nil || c.R[0] != 9 {
		t.Errorf("%v, r0 = %d", err, c.R[0])
	}
	remove()
	c.PC = ref.Slot
	if err := c.Run(ref.Slot+4, 0); err != nil || c.R[0] != 1 {
		t.Errorf("removed: %v, r0 = %d", err, c.R[0])
	}
	c.AddCodeHook(ref.Slot+4, ref.Slot+4, func(uint64, uint32) { c.Stop() })
	c.PC = ref.Slot
	if err := c.Run(0, 0); err != nil || c.PC != ref.Slot+4 || c.R[0] != 1 {
		t.Errorf("stopped: %v at %#x", err, c.PC)
	}
}

func TestSelfModifyingCode(t *testing.T) {
	c := boot(t, "0100a0e30200a0e3", false)
	for want, code := range map[uint32]string{1: "0100a0e3", 7: "0700a0e3"} {
		poke(t, c, ref.Slot, code)
		c.PC = ref.Slot
		if c.mustRun(t, 1); c.R[0] != want {
			t.Errorf("r0 = %d, want %d", c.R[0], want)
		}
	}
	// str r1, [pc, #-4] writes over the next instruction of the page it is on.
	poke(t, c, ref.Slot, "04100fe50000a0e1")
	c.R[1], c.PC = 0xe3a00005, ref.Slot // mov r0, #5
	if c.mustRun(t, 2); c.R[0] != 5 {
		t.Errorf("own page: r0 = %d", c.R[0])
	}
	// A page the program wrote to, then runs, then writes to again.
	for _, want := range []uint32{3, 4} {
		c.Mem.Write32(ref.Slot+0xc00, 0xe3a00000|want)
		c.PC = ref.Slot + 0xc00
		if c.mustRun(t, 1); c.R[0] != want {
			t.Errorf("written by the program: r0 = %d, want %d", c.R[0], want)
		}
	}
	// A snapshot brings the old code back.
	s := c.Mem.SnapshotPages()
	poke(t, c, ref.Slot, "0900a0e3")
	c.PC = ref.Slot
	c.mustRun(t, 1)
	c.Mem.RestorePages(s)
	c.PC = ref.Slot + 4
	if c.mustRun(t, 1); c.R[0] != 5 {
		t.Errorf("restored: r0 = %d", c.R[0])
	}
}

// A 32-bit Thumb instruction may have a half in each of two pages.
func TestAcrossPages(t *testing.T) {
	c := boot(t, "", true)
	at := uint64(ref.Slot&^0xfff + 0xffe)
	for _, tc := range []struct {
		code string
		want uint32
	}{{"41f23420", 0x1234}, {"41f23520", 0x1235}} { // movw r0, #...
		poke(t, c, at, tc.code)
		c.PC = at
		if c.mustRun(t, 1); c.R[0] != tc.want || c.PC != at+4 {
			t.Errorf("r0 = %#x at %#x", c.R[0], c.PC)
		}
		// Only the second half changes.
		poke(t, c, at+2, "3720")
		c.PC = at
		if c.mustRun(t, 1); c.R[0] != 0x1237 {
			t.Errorf("second half: r0 = %#x", c.R[0])
		}
	}
	// Nor does an IT block keep what was there: it eq; addeq.w r1, r1, #1, then #2.
	c.SetCPSR(flagZ | 1<<5)
	poke(t, c, at-2, "08bf01f1")
	for _, second := range []string{"0101", "0201"} {
		poke(t, c, at+2, second)
		c.PC, c.R[1] = at-2, 0
		if c.mustRun(t, 2); c.R[1] != uint32(second[1]-'0') {
			t.Errorf("in an IT block: r1 = %d after %s", c.R[1], second)
		}
	}
	// And the second page may not be there.
	last := uint64(ref.Slot&^0xfff + 0x1ffe)
	poke(t, c, last, "41f2")
	c.PC = last
	var f *arm64.Fault
	if err := c.Run(0, 1); !errors.As(err, &f) || f.Addr != last+2 {
		t.Errorf("%v", err)
	}
}

// add r1, pc, #1; bx r1, then Thumb on the same page: movs r0, #7; bx lr.
func TestModeSwitch(t *testing.T) {
	c := boot(t, "01108fe211ff2fe107207047", false)
	poke(t, c, ref.Slot+0x100, "0200a0e3")
	for range 3 {
		c.PC, c.Thumb, c.R[rLR] = ref.Slot, false, ref.Slot+0x100
		if err := c.Run(ref.Slot+0x104, 0); err != nil || c.Thumb || c.R[0] != 2 {
			t.Fatalf("%v, thumb %v, r0 = %d", err, c.Thumb, c.R[0])
		}
	}
	// An exception hook may switch it too.
	c = boot(t, "00df0000", true)
	poke(t, c, ref.Slot+4, "0200a0e3")
	c.AddInterruptHook(func(uint32) { c.PC, c.Thumb = ref.Slot+4, false })
	if err := c.Run(ref.Slot+8, 0); err != nil || c.R[0] != 2 {
		t.Errorf("%v, r0 = %d", err, c.R[0])
	}
}

// What ends where the memory does is written; a byte further, and nothing is.
func TestStoresAtTheEnd(t *testing.T) {
	for code, size := range map[string]uint32{
		"0f0088e8": 16, "f800c8e1": 16, "0f0a08f4": 16, "040b88ec": 16, "0c0088e5": 16, "be00c8e1": 16, // stm, strd, vst1, vstm, str, strh
		"8f0888f4": 4, "020b88ed": 16, // vst1 of a lane, vstr
	} {
		c := boot(t, code, false)
		for i := range 4 {
			c.R[i] = 0x11111111
		}
		c.D[0], c.D[1] = 0x1111111111111111, 0x1111111111111111
		c.R[8] = ref.Window + ref.WinLen - size
		if c.mustRun(t, 1); word(t, c, ref.Window+ref.WinLen-4)>>16 != 0x1111 {
			t.Errorf("%s does not write the end", code)
		}
		before := make([]byte, 64)
		if err := c.Mem.HostRead(ref.Window+ref.WinLen-64, before); err != nil {
			t.Fatal(err)
		}
		c.D[0], c.D[1] = 0x2222222222222222, 0x2222222222222222
		for i := range 4 {
			c.R[i] = 0x22222222
		}
		c.PC, c.R[8] = ref.Slot, c.R[8]+1
		var f *arm64.Fault
		if err := c.Run(0, 1); !errors.As(err, &f) {
			t.Errorf("%s past the end: %v", code, err)
		}
		after := make([]byte, 64)
		if err := c.Mem.HostRead(ref.Window+ref.WinLen-64, after); err != nil || !bytes.Equal(before, after) {
			t.Errorf("%s wrote part of it, %v", code, err)
		}
	}
}

func TestSystemRegisters(t *testing.T) {
	c := boot(t, "700f1dee501f0dee502f1dee", false)
	c.TPIDRURO, c.R[1] = 0x1000, 0x2000
	if c.mustRun(t, 3); c.R[0] != 0x1000 || c.R[2] != 0x2000 || c.TPIDRURW != 0x2000 {
		t.Errorf("r0 = %#x, r2 = %#x", c.R[0], c.R[2])
	}
	c = boot(t, "1dee700f", true)
	c.TPIDRURO = 0x3000
	if c.mustRun(t, 1); c.R[0] != 0x3000 {
		t.Errorf("thumb: r0 = %#x", c.R[0])
	}
	// msr cpsr_fsxc, r0; mrs r1, cpsr: the mode is not a program's to change.
	c = boot(t, "00f02fe100100fe1", false)
	c.R[0] = 0xffffffff
	if c.mustRun(t, 2); c.R[1] != 0xf80f0000 || c.Thumb || c.it != 0 {
		t.Errorf("r1 = %#x", c.R[1])
	}
	c.SetCPSR(c.CPSR())
	if c.CPSR() != 0xf80f0010 {
		t.Errorf("cpsr = %#x", c.CPSR())
	}
	// msr apsr_g, #0x50000; msr apsr_nzcvq, #0xf0000000: each its own bits.
	c = boot(t, "05f824e30ff228e3", false)
	if c.mustRun(t, 1); c.CPSR() != 0x50010 {
		t.Errorf("apsr_g: cpsr = %#x", c.CPSR())
	}
	if c.mustRun(t, 1); c.CPSR() != 0xf0050010 {
		t.Errorf("apsr_nzcvq: cpsr = %#x", c.CPSR())
	}
	c = boot(t, "1e0f51ec", false) // mrrc p15, 1, r0, r1, c14
	c.icount = 1<<32 + 5
	if c.mustRun(t, 1); c.R[0] != 5 || c.R[1] != 1 {
		t.Errorf("counter = %#x %#x", c.R[1], c.R[0])
	}
	// Barriers and hints do nothing.
	c = boot(t, hints, false)
	before := c.R
	if c.mustRun(t, uint64(len(hints)/8)); c.R != before {
		t.Error("a hint changed a register")
	}
	// vmrs r0, fpexc is the kernel's.
	c = boot(t, "100af8ee", false)
	if err := c.Run(0, 1); err == nil {
		t.Error("fpexc can be read")
	}
}

func TestExclusive(t *testing.T) {
	// ldrex r0, [r8]; str r1, [r8]; strex r2, r3, [r8]: fails if the value changed.
	for r1, want := range map[uint32]uint32{0x1234: 1, word(t, boot(t, "", false), ref.Base): 0} {
		c := boot(t, "9f0f98e1001088e5932f88e1", false)
		c.R[1], c.R[3] = r1, 0x55
		if c.mustRun(t, 3); c.R[2] != want || (word(t, c, ref.Base) == 0x55) != (want == 0) {
			t.Errorf("r1 = %#x: status %d, memory %#x", r1, c.R[2], word(t, c, ref.Base))
		}
	}
	for name, code := range map[string]string{"another address": exclAddress, "another size": exclSize} {
		c := boot(t, code, false)
		c.Mem.Write32(ref.Stack, c.Mem.Read32(ref.Base)) // the same value
		if c.mustRun(t, 2); c.R[2] != 1 {
			t.Errorf("%s: status %d", name, c.R[2])
		}
	}
	c := boot(t, exclTwice, false)                                // one load is good for one store
	c.R[4], c.R[5] = word(t, c, ref.Base), word(t, c, ref.Base+4) // the value does not change
	if c.mustRun(t, 3); c.R[2] != 0 || c.R[3] != 1 {
		t.Errorf("status %d, then %d", c.R[2], c.R[3])
	}
	// Leaving for another thread keeps the monitor with the registers.
	c = boot(t, "9f0f98e1932f88e1", false)
	c.mustRun(t, 1)
	x := c.SaveContext()
	c.excl.size = 0
	c.RestoreContext(x)
	if c.mustRun(t, 1); c.R[2] != 0 {
		t.Error("the context has no monitor")
	}
}

// What the reference has not, because its translator cannot do it or does it
// wrong. The numbers are worked out by hand.
func TestNotInReference(t *testing.T) {
	for _, tc := range []struct {
		code  string
		thumb bool
		n     uint64
	}{{"0400a8e40010e8e4042038e4", false, 3}, {"48f8040e08f8011e28f8021e", true, 3}} {
		c := boot(t, tc.code, tc.thumb) // strt, strbt, ldrt; strt, strbt, strht
		c.R[0], c.R[1] = 0x11223344, 0xaabbccdd
		m := word(t, c, ref.Base+4)
		if c.mustRun(t, tc.n); tc.thumb {
			if a, b := word(t, c, ref.Base), word(t, c, ref.Base+4); a>>8 != 0xccdddd || b != 0x11223344 {
				t.Errorf("thumb: %#x %#x", a, b)
			}
		} else if a, b := word(t, c, ref.Base), word(t, c, ref.Base+4); a != 0x11223344 || b != m&^0xff|0xdd || c.R[2] != b || c.R[8] != ref.Base {
			t.Errorf("arm: %#x %#x, r2 = %#x, r8 = %#x", a, b, c.R[2], c.R[8])
		}
	}
	// vmov r0, r1, s3, s4; vmov s30, s31, r2, r3
	for code, thumb := range map[string]bool{"310a51ec1f2a43ec": false, "51ec310a43ec1f2a": true} {
		c := boot(t, code, thumb)
		c.D[1], c.D[2], c.R[2], c.R[3] = 0x3<<32|0x2, 0x5<<32|0x4, 30, 31
		if c.mustRun(t, 2); c.R[0] != 3 || c.R[1] != 4 || c.D[15] != 31<<32|30 {
			t.Errorf("vmov: r0 = %d, r1 = %d, d15 = %#x", c.R[0], c.R[1], c.D[15])
		}
	}
	// vcvtb.f32.f16 s0, s1; vcvtt.f32.f16 s2, s1; vcvtt.f16.f32 s1, s0; vcvtb.f16.f32 s1, s2
	c := boot(t, "600ab2eee01ab2eec00af3ee410af3ee", false)
	c.setS(1, 0xc0003c00) // -2 and 1
	if c.mustRun(t, 4); c.s(0) != 0x3f800000 || c.s(2) != 0xc0000000 || c.s(1) != 0x3c00c000 {
		t.Errorf("vcvt: %#x %#x %#x", c.s(0), c.s(2), c.s(1))
	}
	// fstmiax r8!, {d0, d1}; fldmdbx r8!, {d2, d3}: a word more than they hold.
	c = boot(t, "050ba8ec052b38ed", false)
	c.D[0], c.D[1] = 0x1111, 0x2222
	c.mustRun(t, 1)
	if c.R[8] != ref.Base+20 {
		t.Errorf("fstmiax: r8 = %#x", c.R[8])
	}
	c.D[4] = 0x3333
	if c.mustRun(t, 1); c.D[2] != 0x1111 || c.D[3] != 0x2222 || c.D[4] != 0x3333 || c.R[8] != ref.Base {
		t.Errorf("fldmdbx: %#x %#x, r8 = %#x", c.D[2], c.D[3], c.R[8])
	}
	// fldmiax r8, {d0-d15}: all it can have.
	c = boot(t, "210b98ec", false)
	for i := range 16 {
		if err := c.Mem.HostWrite(ref.Base+uint64(8*i), []byte{byte(i + 1), 0, 0, 0, 0, 0, 0, 0}); err != nil {
			t.Fatal(err)
		}
	}
	if c.mustRun(t, 1); c.D[0] != 1 || c.D[15] != 16 {
		t.Errorf("fldmiax of 16: %#x %#x", c.D[0], c.D[15])
	}
	// Thumb: nop; vldr d0, 1f; vldr s2, 1f+8, where PC is not a multiple of 4.
	c = boot(t, vldrLiteral, true)
	if c.mustRun(t, 3); c.D[0] != 0x2222222211111111 || c.s(2) != 0x33333333 {
		t.Errorf("vldr: %#x %#x", c.D[0], c.s(2))
	}
	// vcvtb.f32.f16 s0, s0 and vcvtt.f16.f32 s0, s1, with and without infinities.
	for _, tc := range []struct{ fpscr, wide, half uint32 }{{0, 0x7f800000, 0x7c007c00}, {fpscrAHP, 0x47800000, 0x7fff7c00}} {
		c = boot(t, "400ab2eee00ab3ee", false)
		c.FPSCR = tc.fpscr
		c.setS(0, 0x7c00)
		if c.mustRun(t, 1); uint32(c.s(0)) != tc.wide {
			t.Errorf("vcvtb with fpscr %#x: %#x", tc.fpscr, c.s(0))
		}
		c.setS(0, 0x7c00)
		c.setS(1, 0x7f800000)
		if c.mustRun(t, 1); uint32(c.s(0)) != tc.half {
			t.Errorf("vcvtt with fpscr %#x: %#x", tc.fpscr, c.s(0))
		}
	}
	// adr.w r0, #-8 and #8, where PC is a multiple of 4 and where not.
	for code, want := range map[string]uint32{"aff20800": ref.Slot - 4, "0ff20800": ref.Slot + 12, "00bfaff20800": ref.Slot - 4, "00bf0ff20800": ref.Slot + 12} {
		c = boot(t, code, true)
		if c.mustRun(t, uint64(len(code)/8+len(code)%8/4)); c.R[0] != want {
			t.Errorf("adr.w %s = %#x, want %#x", code, c.R[0], want)
		}
	}
	// Jumps through a table, from Thumb and from ARM code; pld and pli go nowhere.
	for _, tc := range []struct {
		code  string
		thumb bool
		jumps bool
	}{{"d8f804f0", true, true}, {"58f820f0", true, true}, {"00f198e7", false, true}, {"98f804f0", true, false}, {"98f904f0", true, false}} {
		c = boot(t, tc.code, tc.thumb)
		c.R[0] = 1
		if err := c.Mem.HostWrite(ref.Base+4, []byte{0x01, 0x05, 0x00, 0x10}); err != nil { // Slot + 0x101
			t.Fatal(err)
		}
		c.mustRun(t, 1)
		if want := uint64(ref.Slot + 0x100); tc.jumps && (c.PC != want || !c.Thumb) || !tc.jumps && c.PC != ref.Slot+4 {
			t.Errorf("%s goes to %#x", tc.code, c.PC)
		}
	}
	// movne pc, lr, taken and not. In ARM code it may go to Thumb code.
	c = boot(t, "0ef0a011", false)
	c.R[rLR] = ref.Slot + 0x101
	if c.mustRun(t, 1); c.PC != ref.Slot+0x100 || !c.Thumb {
		t.Errorf("movne: pc = %#x", c.PC)
	}
	c.PC, c.Thumb, c.NZCV = ref.Slot, false, flagZ
	if c.mustRun(t, 1); c.PC != ref.Slot+4 {
		t.Errorf("movne not taken: pc = %#x", c.PC)
	}
}

// FPSCR reaches the operations, and comes back from them, at each kind of one.
func TestVFPStatus(t *testing.T) {
	// The other tests go by name.
	if got, want := [...]uint32{excIO, excDZ, excOF, excUF, excIX, excID, fpscrQC, fpscrDN, fpscrFZ, fpscrAHP, flagN, flagZ, flagC, flagV, flagQ},
		[...]uint32{1, 2, 4, 8, 16, 128, 1 << 27, 1 << 25, 1 << 24, 1 << 26, 1 << 31, 1 << 30, 1 << 29, 1 << 28, 1 << 27}; got != want {
		t.Errorf("bits of FPSCR and CPSR: %#x, want %#x", got, want)
	}
	bitsOf := func(f float32) uint64 { return uint64(math.Float32bits(f)) }
	c := boot(t, vfpAdd, false)
	c.D[0] = bitsOf(1) | bitsOf(0x1p-30)<<32
	c.mustRun(t, 1)
	if c.s(0) != bitsOf(1) || c.FPSCR != excIX {
		t.Errorf("vadd: %#x, fpscr %#x", c.s(0), c.FPSCR)
	}
	c.PC, c.FPSCR = ref.Slot, toPlusInf<<22
	if c.mustRun(t, 1); c.s(0) != bitsOf(1)+1 || c.FPSCR != toPlusInf<<22|excIX {
		t.Errorf("vadd upwards: %#x, fpscr %#x", c.s(0), c.FPSCR)
	}
	// With IXC set the host's arithmetic does it, and nothing else changes.
	c.PC, c.FPSCR, c.D[0] = ref.Slot, excIX, bitsOf(1.5)|bitsOf(2.25)<<32
	if c.mustRun(t, 1); c.s(0) != bitsOf(3.75) || c.FPSCR != excIX {
		t.Errorf("vadd by the host: %#x, fpscr %#x", c.s(0), c.FPSCR)
	}

	one, two, three := math.Float64bits(1), math.Float64bits(2), math.Float64bits(3)
	for name, tc := range map[string]struct {
		code       string
		d          [3]uint64
		fpscr      uint32
		want       uint64
		wantStatus uint32
	}{
		"vmla":  {vfpMla, [3]uint64{one, two, three}, 0, math.Float64bits(7), 0},
		"vfma":  {vfpFma, [3]uint64{1, one | 1, one | 1}, toMinusInf << 22, one | 2, toMinusInf<<22 | excIX},
		"vfma+": {vfpFma, [3]uint64{1, one | 1, one | 1}, toPlusInf << 22, one | 3, toPlusInf<<22 | excIX},
		"vfnms": {vfpFnms, [3]uint64{one, two, three}, 0, math.Float64bits(5), 0},
		// Default NaNs, and a denormal flushed.
		"vfma dn": {vfpFma, [3]uint64{one, 0xfff8000000000005, one}, fpscrDN, 0x7ff8000000000000, fpscrDN},
		"vmla fz": {vfpMla, [3]uint64{one, 1, three}, fpscrFZ, one, fpscrFZ | excID},
		"vcmp #0": {vfpCmp0, [3]uint64{0xfff0000000000001}, 0, 0xfff0000000000001, flagC | flagV | excIO},
		"vcmp -0": {vfpCmp0, [3]uint64{1 << 63}, flagN, 1 << 63, flagZ | flagC},
	} {
		c := boot(t, tc.code, false)
		copy(c.D[:], tc.d[:])
		c.FPSCR = tc.fpscr
		if c.mustRun(t, 1); c.D[0] != tc.want || c.FPSCR != tc.wantStatus {
			t.Errorf("%s: %#x, fpscr %#x, want %#x, %#x", name, c.D[0], c.FPSCR, tc.want, tc.wantStatus)
		}
	}
	// vcvt.f32.u32 s0, s0 rounds as FPSCR says; from fixed point, to nearest.
	for _, tc := range []struct {
		code string
		mode uint32
		in   uint64
		want uint64
	}{{vfpFromU, toPlusInf, 0x01000001, 0x4b800001}, {vfpFromU, toNearest, 0x01000001, 0x4b800000}, {vfpFromU, toNearest, 0xffffffff, 0x4f800000}, {vfpFromU, toMinusInf, 0, 0},
		{vfpFromFixed, toPlusInf, 0x01000001, 0x49800000}, {vfpFromFixed, toZero, 0xffffffff, 0xbd800000}} {
		c := boot(t, tc.code, false)
		c.D[0], c.FPSCR = tc.in, tc.mode<<22
		if c.mustRun(t, 1); c.s(0) != tc.want {
			t.Errorf("%s of %#x, mode %d: %#x, want %#x", tc.code, tc.in, tc.mode, c.s(0), tc.want)
		}
	}
}

func TestContext(t *testing.T) {
	c := boot(t, "0100a0e3", false)
	for i := range 15 {
		c.R[i] = uint32(i) * 3
	}
	c.D[7], c.FPSCR, c.Q, c.GE, c.NZCV, c.TPIDRURO, c.TPIDRURW = 7, 1<<22, flagQ, 0x50000, flagN, 8, 9
	x := c.SaveContext()
	r, d := c.R, c.D
	c.mustRun(t, 1)
	c.R, c.D = [256]uint32{}, [32]uint64{}
	c.Thumb, c.FPSCR, c.Q, c.GE, c.NZCV, c.TPIDRURO, c.TPIDRURW = true, 0, 0, 0, 0, 0, 0
	c.RestoreContext(x)
	if c.R != r || c.D != d || c.Thumb || c.PC != ref.Slot || c.FPSCR != 1<<22 || c.CPSR() != flagN|flagQ|0x50000|0x10 || c.TPIDRURO != 8 || c.TPIDRURW != 9 || c.InsnCount() != 0 {
		t.Errorf("%+v", c.SaveContext())
	}
	c.Release()
	if err := c.Run(0, 1); err == nil {
		t.Error("still runs after Release")
	}
}
