package emu

import (
	"fmt"

	"github.com/suelsilva/gonidbg/internal/arm32"
)

// The pure-Go backend for 32-bit ARM code. There is no other: it is not in the
// registry, which is about engines for arm64.
//
// It has the same abstract registers, X0 to X12 being R0 to R12 and X30 LR. A PC
// carries the Thumb bit, as a function pointer does, wherever it is read, written
// or started from; hooks are given plain addresses. RegNZCV is the whole CPSR, and
// RegTPIDR_EL0 the thread pointer.
type interp32Backend struct {
	interpMemory
	c *arm32.CPU
}

// NewARM32 returns a backend that runs ARM and Thumb code.
func NewARM32() Backend {
	b := &interp32Backend{c: arm32.New()}
	b.interpMemory = interpMemory{b.c.Mem, b, 1 << 32}
	return b
}

func (b *interp32Backend) CodeHooksSupported() bool { return true }

func (b *interp32Backend) RegRead(r Reg) (uint64, error) {
	c := b.c
	switch {
	case r >= RegX0 && r <= RegX12:
		return uint64(c.R[r-RegX0]), nil
	case r == RegSP:
		return uint64(c.R[13]), nil
	case r == RegLR:
		return uint64(c.R[14]), nil
	case r == RegPC:
		return uint64(c.At()), nil
	case r == RegNZCV:
		return uint64(c.CPSR()), nil
	case r == RegTPIDR_EL0:
		return uint64(c.TPIDRURO), nil
	case r >= RegD0 && r <= RegD7:
		return c.D[r-RegD0], nil
	case r == RegFPSCR:
		return uint64(c.FPSCR), nil
	}
	return 0, fmt.Errorf("emu(interp, arm32): reg_read: no register %d", int(r))
}

func (b *interp32Backend) RegWrite(r Reg, val uint64) error {
	c, v := b.c, uint32(val)
	switch {
	case r >= RegX0 && r <= RegX12:
		c.R[r-RegX0] = v
	case r == RegSP:
		c.R[13] = v
	case r == RegLR:
		c.R[14] = v
	case r == RegPC:
		c.GoTo(v)
	case r == RegNZCV:
		c.SetCPSR(v)
	case r == RegTPIDR_EL0:
		c.TPIDRURO = v
	case r >= RegD0 && r <= RegD7:
		c.D[r-RegD0] = val
	case r == RegFPSCR:
		c.FPSCR = v
	default:
		return fmt.Errorf("emu(interp, arm32): reg_write: no register %d", int(r))
	}
	return nil
}

// ReadGPRegs leaves what 32-bit code has no register for at zero.
func (b *interp32Backend) ReadGPRegs() (out [34]uint64, err error) {
	c := b.c
	for i := range 13 {
		out[i] = uint64(c.R[i])
	}
	out[30], out[31], out[32], out[33] = uint64(c.R[14]), uint64(c.R[13]), uint64(c.At()), uint64(c.CPSR())
	return out, nil
}

// ReadVecRegs returns Q0 to Q15.
func (b *interp32Backend) ReadVecRegs() (out [32][2]uint64, err error) {
	for i := range 16 {
		out[i] = [2]uint64{b.c.D[2*i], b.c.D[2*i+1]}
	}
	return out, nil
}

func (b *interp32Backend) HookCode(start, end uint64, fn CodeHookFunc) (HookHandle, error) {
	return funcHook(b.c.AddCodeHook(start, end, func(addr uint64, size uint32) {
		defer guardHook(b, "code")
		fn(b, addr, size)
	})), nil
}

func (b *interp32Backend) HookInterrupt(fn InterruptHookFunc) (HookHandle, error) {
	return funcHook(b.c.AddInterruptHook(func(intno uint32) {
		defer guardHook(b, "interrupt")
		fn(b, intno)
	})), nil
}

func (b *interp32Backend) Start(begin, until uint64) error { return b.StartCount(begin, until, 0) }

func (b *interp32Backend) StartCount(begin, until, count uint64) error {
	b.c.GoTo(uint32(begin))
	if err := b.c.Run(until, count); err != nil {
		return fmt.Errorf("emu(interp, arm32): %w", err)
	}
	return nil
}

func (b *interp32Backend) StartSlice(begin, until, count uint64) (expired bool, err error) {
	first := b.c.InsnCount()
	err = b.StartCount(begin, until, count)
	return err == nil && b.c.PC != until && b.c.InsnCount()-first >= count, err
}

func (b *interp32Backend) Stop() error { b.c.Stop(); return nil }

type interp32Context struct{ x *arm32.Context }

func (c *interp32Context) Free() error { c.x = nil; return nil }

func (b *interp32Backend) SaveContext() (CPUContext, error) {
	return &interp32Context{b.c.SaveContext()}, nil
}

func (b *interp32Backend) RestoreContext(ctx CPUContext) error {
	c, ok := ctx.(*interp32Context)
	if !ok || c.x == nil {
		return fmt.Errorf("emu(interp, arm32): invalid CPU context")
	}
	b.c.RestoreContext(c.x)
	return nil
}

func (b *interp32Backend) Close() error {
	b.c.Release()
	return nil
}

// FloatStatus and SetFloatState implement FloatState. There is one register for both.
func (b *interp32Backend) FloatStatus() (status, control uint32) { return b.c.FPSCR, 0 }

func (b *interp32Backend) SetFloatState(vecs [32][2]uint64, status, _ uint32) {
	for i := range b.c.D {
		b.c.D[i] = vecs[i/2][i%2]
	}
	b.c.FPSCR = status
}
