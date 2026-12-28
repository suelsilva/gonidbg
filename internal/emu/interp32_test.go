package emu

import "testing"

// The 32-bit backend by itself: a PC has the Thumb bit, and going on from where a
// run stopped is not starting again.
func TestInterp32(t *testing.T) {
	b := NewARM32()
	defer b.Close()
	if err := b.MemMap(0x1000, 0x1000, ProtAll); err != nil {
		t.Fatal(err)
	}
	if err := b.MemMap(1<<32-0x1000, 0x2000, ProtAll); err == nil {
		t.Error("mapped past 4 GiB")
	}
	// movs r1, #0; cmp r1, r1; itttt eq; addeq r1, #1 (four times); movs r2, #9
	code := []byte{0x00, 0x21, 0x89, 0x42, 0x01, 0xbf, 0x01, 0x31, 0x01, 0x31, 0x01, 0x31, 0x01, 0x31, 0x09, 0x22}
	if err := b.MemWrite(0x1000, code); err != nil {
		t.Fatal(err)
	}
	reg := func(r Reg) uint64 {
		v, err := b.RegRead(r)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	at := uint64(0x1001)
	for step := range 8 {
		if err := b.StartCount(at, 0, 1); err != nil {
			t.Fatal(err)
		}
		if at = reg(RegPC); at != 0x1001+2*uint64(step+1) {
			t.Fatalf("step %d: PC = %#x", step, at)
		}
		// The flags of cmp stay: in the block, add does not set them.
		if nz := reg(RegNZCV) >> 30; step >= 1 && step < 7 && nz != 1 {
			t.Errorf("step %d: NZ = %b", step, nz)
		}
	}
	if reg(RegX1) != 4 || reg(RegX2) != 9 {
		t.Errorf("r1 = %d, r2 = %d", reg(RegX1), reg(RegX2))
	}

	for i, r := range []Reg{RegX0, RegX7, RegX12, RegSP, RegLR, RegTPIDR_EL0, RegD0, RegD7} {
		if err := b.RegWrite(r, uint64(i+1)*0x10); err != nil {
			t.Fatal(err)
		}
	}
	for i, r := range []Reg{RegX0, RegX7, RegX12, RegSP, RegLR, RegTPIDR_EL0, RegD0, RegD7} {
		if reg(r) != uint64(i+1)*0x10 {
			t.Errorf("register %d = %#x", r, reg(r))
		}
	}
	if _, err := b.RegRead(RegX13); err == nil {
		t.Error("X13 can be read")
	}
	regs, _ := b.ReadGPRegs()
	if regs[0] != 0x10 || regs[30] != 0x50 || regs[31] != 0x40 || regs[32] != at {
		t.Errorf("registers: %#x", regs)
	}
	ctx, err := b.SaveContext()
	if err != nil {
		t.Fatal(err)
	}
	_ = b.RegWrite(RegX0, 0)
	_ = b.RegWrite(RegPC, 0x1000)
	if b.RestoreContext(ctx) != nil || reg(RegX0) != 0x10 || reg(RegPC) != at {
		t.Errorf("restored: r0 = %#x, PC = %#x", reg(RegX0), reg(RegPC))
	}
}
