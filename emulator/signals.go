package emulator

import (
	"encoding/binary"
	"errors"

	"github.com/sisi0318/gonidbg/internal/arm64"
	"github.com/sisi0318/gonidbg/internal/emu"
	"github.com/sisi0318/gonidbg/internal/kernel"
)

// Signal delivery. The kernel package decides what is due; here the handler gets
// a frame on the guest stack and runs as ordinary guest code, as on Linux. It may
// therefore return, leave with siglongjmp, or change the interrupted registers
// through its ucontext argument.
//
// The engine is stopped to deliver: a hook cannot redirect execution on every
// backend, but starting again at another PC works on all of them.

// faultInfo is what the CPU last trapped on.
type faultInfo struct {
	signo int
	code  int32
	addr  uint64
	pc    uint64
}

// signalFrame is what rt_sigreturn puts back besides what is in the ucontext.
type signalFrame struct {
	ctx emu.CPUContext
	tid int
}

// Layout of the frame: siginfo_t, then ucontext_t with its sigcontext.
const (
	siginfoSize = 128
	ucLink      = 8
	ucStack     = 16
	ucSigmask   = 40
	ucMcontext  = 176
	mcRegs      = ucMcontext + 8
	mcSP        = mcRegs + 31*8
	mcPC        = mcSP + 8
	mcPstate    = mcPC + 8
	mcReserved  = ucMcontext + 288
	ucSize      = mcReserved + 4096
	frameSize   = siginfoSize + ucSize + 16 // and the frame record

	fpsimdMagic = 0x46508001
	fpsimdSize  = 528

	segvMapErr = 1
	segvAccErr = 2
	trapBrkpt  = 1
	illOpc     = 1
)

// run starts the engine at pc and keeps it going through the signals that
// interrupt it. It returns as start does: on the sentinel, on a stop someone
// asked for, or with the error of a fault that no handler takes.
func (e *Emulator) run(pc uint64, start func(pc uint64) (expired bool, err error)) (expired bool, err error) {
	if e.kctx.SignalReady() { // sent to this thread while it was not running
		if err := e.be.RegWrite(emu.RegPC, pc); err != nil {
			return false, err
		}
		if !e.deliverPending() {
			return false, nil
		}
		if pc, err = e.be.RegRead(emu.RegPC); err != nil {
			return false, err
		}
	}
	for {
		e.fault, e.resume = nil, false
		expired, err = start(pc)
		if err != nil {
			var undefined *arm64.UndefinedError
			if errors.As(err, &undefined) {
				e.fault = &faultInfo{kernel.SIGILL, illOpc, undefined.PC, undefined.PC}
			}
		} else if e.fault == nil && !e.resume { // nearly every run
			return expired, nil
		}
		fault, resume := e.fault, e.resume
		e.fault, e.resume = nil, false
		switch {
		case e.kctx.Exited, e.slice.yield != yieldNone && !resume, e.interrupted() != nil:
			return expired, err
		case fault != nil:
			act, ok := e.kctx.FaultAction(fault.signo)
			if !ok {
				return expired, err
			}
			info := kernel.SigInfo{Signo: fault.signo, Code: fault.code, Addr: fault.addr}
			if e.be.RegWrite(emu.RegPC, fault.pc) != nil || !e.pushSignal(info, act) {
				return expired, err
			}
			e.stopNote = ""
		case resume:
			if !e.deliverPending() {
				return expired, err
			}
		default:
			return expired, err
		}
		if pc, err = e.be.RegRead(emu.RegPC); err != nil {
			return false, err
		}
	}
}

// signalsDue stops the engine if the syscall just serviced left a signal to
// deliver; run takes over from there.
func (e *Emulator) signalsDue(b emu.Backend) {
	if e.kctx.SignalReady() {
		e.resume = true
		_ = b.Stop()
	}
}

// deliverPending enters the handlers of everything that is due, the last one on
// top. It reports false if a signal without a handler ended the process.
func (e *Emulator) deliverPending() bool {
	for {
		info, act, ok := e.kctx.TakeSignal()
		if !ok {
			return true
		}
		if !act.Handled() || !e.pushSignal(info, act) {
			e.logf("[signal] %d ends the process", info.Signo)
			e.kctx.Kill(info.Signo)
			return false
		}
	}
}

// pushSignal makes the current thread enter act's handler. It reports false,
// with nothing changed, if there is no stack to do it on.
func (e *Emulator) pushSignal(info kernel.SigInfo, act kernel.SigAction) bool {
	regs, err := e.be.ReadGPRegs()
	if err != nil {
		return false
	}
	sp, tid := regs[31], e.kctx.Tid
	// Frames below SP belong to handlers that were left with longjmp.
	for at, f := range e.sigFrames {
		if f.tid == tid && at < sp && sp-at < fiberStackSize {
			_ = f.ctx.Free()
			delete(e.sigFrames, at)
		}
	}
	top := sp
	alt := e.kctx.AltStack()
	if act.Flags&kernel.SA_ONSTACK != 0 && alt.Size > 0 && sp-alt.Base >= alt.Size {
		top = alt.Base + alt.Size
	}
	base := (top - frameSize) &^ 15
	uc, record := base+siginfoSize, base+siginfoSize+ucSize

	le := binary.LittleEndian
	f := make([]byte, frameSize)
	copy(f, info.Bytes())
	u := f[siginfoSize:]
	le.PutUint64(u[ucStack:], alt.Base)
	le.PutUint64(u[ucStack+16:], alt.Size)
	le.PutUint64(u[ucSigmask:], e.kctx.ReturnMask())
	le.PutUint64(u[ucMcontext:], info.Addr)
	for i, v := range regs[:31] {
		le.PutUint64(u[mcRegs+i*8:], v)
	}
	le.PutUint64(u[mcSP:], sp)
	le.PutUint64(u[mcPC:], regs[32])
	le.PutUint64(u[mcPstate:], regs[33])
	if vr, ok := e.be.(emu.VecReader); ok {
		if vecs, err := vr.ReadVecRegs(); err == nil {
			r := u[mcReserved:]
			le.PutUint32(r, fpsimdMagic)
			le.PutUint32(r[4:], fpsimdSize)
			for i, v := range vecs {
				le.PutUint64(r[16+i*16:], v[0])
				le.PutUint64(r[24+i*16:], v[1])
			}
		}
	}
	le.PutUint64(f[siginfoSize+ucSize:], regs[29]) // the frame record, for unwinders
	le.PutUint64(f[siginfoSize+ucSize+8:], regs[30])

	ctx, err := e.be.SaveContext()
	if err != nil {
		return false
	}
	if err := e.be.MemWrite(base, f); err != nil {
		_ = ctx.Free()
		return false
	}
	if old := e.sigFrames[base]; old != nil {
		_ = old.ctx.Free()
	}
	e.sigFrames[base] = &signalFrame{ctx, tid}
	e.kctx.EnterHandler(info.Signo, act)

	ret := e.sigReturn
	if act.Flags&kernel.SA_RESTORER != 0 && act.Restorer != 0 {
		ret = act.Restorer
	}
	for _, w := range []struct {
		r emu.Reg
		v uint64
	}{
		{emu.RegX0, uint64(info.Signo)}, {emu.RegX0 + 1, base}, {emu.RegX0 + 2, uc}, {emu.RegX0 + 29, record},
		{emu.RegLR, ret}, {emu.RegSP, base}, {emu.RegPC, act.Handler},
	} {
		_ = e.be.RegWrite(w.r, w.v)
	}
	return true
}

// signalReturn services rt_sigreturn: the handler whose frame SP is on is done.
func (e *Emulator) signalReturn(b emu.Backend) {
	sp, _ := b.RegRead(emu.RegSP)
	f := e.sigFrames[sp]
	if f == nil {
		e.stopNote = "rt_sigreturn outside a signal handler"
		_ = b.Stop()
		return
	}
	delete(e.sigFrames, sp)
	defer f.ctx.Free()
	u, err := b.MemRead(sp+siginfoSize, mcReserved)
	if err == nil {
		err = b.RestoreContext(f.ctx)
	}
	if err != nil {
		e.stopNote = "rt_sigreturn: " + err.Error()
		_ = b.Stop()
		return
	}
	// The vector registers come back from the saved context; the others from the
	// ucontext, which the handler may have edited.
	le := binary.LittleEndian
	for i := range 31 {
		_ = b.RegWrite(emu.RegX0+emu.Reg(i), le.Uint64(u[mcRegs+i*8:]))
	}
	_ = b.RegWrite(emu.RegSP, le.Uint64(u[mcSP:]))
	_ = b.RegWrite(emu.RegNZCV, le.Uint64(u[mcPstate:]))
	_ = b.RegWrite(emu.RegPC, le.Uint64(u[mcPC:]))
	e.kctx.SetSigMask(le.Uint64(u[ucSigmask:]))
	e.resume = true
	_ = b.Stop()
}

// memFault records an invalid access, for run to turn into a signal.
func (e *Emulator) memFault(addr, pc uint64) {
	code := int32(segvMapErr)
	if _, err := e.be.MemRead(addr, 1); err == nil {
		code = segvAccErr
	}
	e.fault = &faultInfo{kernel.SIGSEGV, code, addr, pc}
}

func (e *Emulator) dropSignalFrames() {
	for _, f := range e.sigFrames {
		_ = f.ctx.Free()
	}
	e.sigFrames = map[uint64]*signalFrame{}
	e.fault, e.resume = nil, false
}
