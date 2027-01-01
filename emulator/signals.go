package emulator

import (
	"encoding/binary"
	"errors"
	"slices"

	"github.com/suelsilva/gonidbg/internal/arm64"
	"github.com/suelsilva/gonidbg/internal/emu"
	"github.com/suelsilva/gonidbg/internal/kernel"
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

	filter *kernel.SigInfo // all of it, for a call that a filter of the program traps
}

func (f *faultInfo) info() kernel.SigInfo {
	if f.filter != nil {
		return *f.filter
	}
	return kernel.SigInfo{Signo: f.signo, Code: f.code, Addr: f.addr}
}

// signalFrame is what rt_sigreturn puts back besides what is in the ucontext.
type signalFrame struct {
	ctx *savedCPU
	tid int
}

// copyFrames copies those of a thread, for another to have them, or those of all if from
// is 0.
func copyFrames(in map[uint64]*signalFrame, from, to int) map[uint64]*signalFrame {
	out := map[uint64]*signalFrame{}
	for at, f := range in {
		switch from {
		case 0:
			out[at] = &signalFrame{f.ctx.retain(), f.tid}
		case f.tid:
			out[at] = &signalFrame{f.ctx.retain(), to}
		}
	}
	return out
}

func releaseFrames(frames map[uint64]*signalFrame) {
	for _, f := range frames {
		f.ctx.release()
	}
}

// Layout of the frame: siginfo_t, then ucontext_t with its sigcontext. This is the
// one of arm64; see arm32.go for the other.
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
	if t := e.kctx.Traced(); t != nil {
		if err := e.be.RegWrite(emu.RegPC, pc); err != nil {
			return false, err
		}
		if e.resumed(t) {
			return false, nil
		}
		if pc, err = e.be.RegRead(emu.RegPC); err != nil {
			return false, err
		}
	}
	if e.kctx.SignalReady() { // sent to this thread while it was not running
		if err := e.be.RegWrite(emu.RegPC, pc); err != nil {
			return false, err
		}
		if !e.deliverPending() {
			return false, nil
		}
		if pc, err = e.be.RegRead(emu.RegPC); err != nil || e.halted() {
			return false, err
		}
	}
	for {
		e.fault, e.resume = nil, false
		t := e.kctx.Traced()
		stepping := t != nil && t.Mode == kernel.TraceStep
		if len(e.rewound) > 0 {
			delete(e.rewound, e.kctx.ThreadID())
		}
		if stepping {
			t.Mode = kernel.TraceCont
			expired, err = e.step(pc)
		} else {
			expired, err = start(pc)
		}
		if err != nil {
			var undefined *arm64.UndefinedError
			if errors.As(err, &undefined) {
				at, _ := e.be.RegRead(emu.RegPC) // with the Thumb bit, if it has one
				e.fault = &faultInfo{signo: kernel.SIGILL, code: illOpc, addr: undefined.PC, pc: at}
			}
		} else if e.fault == nil && !e.resume && !stepping { // nearly every run
			return expired, nil
		}
		t = e.kctx.Traced() // which may be new
		fault, resume := e.fault, e.resume
		e.fault, e.resume = nil, false
		if fault != nil && e.debugFault != nil && e.debugFault(fault) {
			if pc, err = e.be.RegRead(emu.RegPC); err != nil {
				return false, err
			}
			continue
		}
		switch {
		case e.kctx.Exited, e.slice.yield != yieldNone && !resume && !stepping, e.interrupted() != nil, e.slice.yield == yieldTrace:
			return expired, err
		case fault != nil && t != nil: // the tracer is the first to know
			if err := e.be.RegWrite(emu.RegPC, fault.pc); err != nil {
				return expired, err
			}
			if e.traceStop(t, fault.signo, fault.info()) {
				return false, nil
			}
			if !e.deliverPending() {
				return false, nil
			}
		case stepping:
			if err != nil || e.afterStep(t) {
				return false, err
			}
			if !e.deliverPending() {
				return false, nil
			}
		case fault != nil:
			act, ok := e.kctx.FaultAction(fault.signo)
			if !ok {
				e.fatal = fault.signo
				return expired, err
			}
			if e.be.RegWrite(emu.RegPC, fault.pc) != nil || !e.pushSignal(fault.info(), act) {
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
		if pc, err = e.be.RegRead(emu.RegPC); err != nil || e.halted() {
			return false, err
		}
	}
}

// halted reports whether the running thread, or its process, is stopped.
func (e *Emulator) halted() bool {
	t := e.kctx.Traced()
	return e.kctx.Stopped() || t != nil && t.Stopped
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
		t := e.kctx.Traced()
		if t != nil && t.Interrupt {
			e.rewind()
			status := eventStatus(kernel.EventStop)
			if e.traceStop(t, status, trapInfo(status)) {
				return true
			}
			continue
		}
		var info kernel.SigInfo
		var act kernel.SigAction
		if t != nil && t.Inject.Signo != 0 { // the tracer has seen it
			info, t.Inject = t.Inject, kernel.SigInfo{}
			ignored := false
			if act, ignored = e.kctx.Action(info.Signo); ignored {
				continue
			}
		} else {
			ok := false
			if info, act, ok = e.kctx.TakeSignal(); !ok {
				return true
			}
			if t != nil && info.Signo != kernel.SIGKILL {
				e.rewind()
				if e.traceStop(t, info.Signo, info) {
					return true
				}
				continue
			}
		}
		if !act.Handled() && e.current().child && slices.Contains([]int{kernel.SIGSTOP, kernel.SIGTSTP, kernel.SIGTTIN, kernel.SIGTTOU}, info.Signo) {
			if r := e.restart; r != nil { // no handler comes in between: the call goes on
				r.restarts = true
			}
			e.restartCall(true)
			e.kctx.Stop(info.Signo)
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
	if len(e.rewound) > 0 {
		e.unwind()
	}
	e.restartCall(act.Flags&kernel.SA_RESTART != 0)
	regs, err := e.be.ReadGPRegs()
	if err != nil {
		return false
	}
	sp, tid := regs[31], e.kctx.Tid
	// Frames below SP belong to handlers that were left with longjmp.
	for at, f := range e.sigFrames {
		if f.tid == tid && at < sp && sp-at < fiberStackSize {
			f.ctx.release()
			delete(e.sigFrames, at)
		}
	}
	top := sp
	alt := e.kctx.AltStack()
	if act.Flags&kernel.SA_ONSTACK != 0 && alt.Size > 0 && sp-alt.Base >= alt.Size {
		top = alt.Base + alt.Size
	}
	ucontext := e.ucontext64
	if e.abi.ptr == 4 {
		ucontext = e.ucontext32
	}
	f := append(info.Bytes(e.abi.ptr, e.kctx.User()), ucontext(&regs, info.Addr, e.kctx.ReturnMask(), alt)...)
	record := uint64(len(f)) // the frame record, for unwinders
	f = e.abi.appendPointer(e.abi.appendPointer(f, regs[29]), regs[30])
	base := (top - uint64(len(f))) &^ 15
	uc := base + siginfoSize
	record += base

	ctx, err := e.be.SaveContext()
	if err != nil {
		return false
	}
	if err := e.be.MemWrite(base, f); err != nil {
		_ = ctx.Free()
		return false
	}
	if old := e.sigFrames[base]; old != nil {
		old.ctx.release()
	}
	e.sigFrames[base] = &signalFrame{&savedCPU{ctx, 1}, tid}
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

// restartCall goes back to the system call that a signal interrupted, for it to be made
// again after the handler, if it is one of those and the handler wants that.
func (e *Emulator) restartCall(wanted bool) {
	if r := e.restart; r != nil && r.restarts && (wanted || r.always) {
		_ = e.be.RegWrite(emu.RegPC, r.svc)
		_ = e.be.RegWrite(emu.RegX0, r.x0)
	}
	e.restart = nil
}

// ucontext64 is the interrupted state as arm64's handlers get it.
func (e *Emulator) ucontext64(regs *[34]uint64, fault, mask uint64, alt kernel.AltStack) []byte {
	le := binary.LittleEndian
	u := make([]byte, ucSize)
	le.PutUint64(u[ucStack:], alt.Base)
	le.PutUint64(u[ucStack+16:], alt.Size)
	le.PutUint64(u[ucSigmask:], mask)
	le.PutUint64(u[ucMcontext:], fault)
	for i, v := range regs { // X0 to X30, SP, PC and PSTATE
		le.PutUint64(u[mcRegs+i*8:], v)
	}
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
	return u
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
	defer f.ctx.release()
	u, err := b.MemRead(sp+siginfoSize, mcReserved) // enough of either kind
	if err == nil {
		err = b.RestoreContext(f.ctx.CPUContext)
	}
	if err != nil {
		e.stopNote = "rt_sigreturn: " + err.Error()
		_ = b.Stop()
		return
	}
	// The vector registers come back from the saved context; the others from the
	// ucontext, which the handler may have edited.
	e.resume = true
	defer b.Stop()
	if e.abi.ptr == 4 {
		e.leaveSignal32(b, u)
		return
	}
	le := binary.LittleEndian
	for i := range 31 {
		_ = b.RegWrite(emu.RegX0+emu.Reg(i), le.Uint64(u[mcRegs+i*8:]))
	}
	_ = b.RegWrite(emu.RegSP, le.Uint64(u[mcSP:]))
	_ = b.RegWrite(emu.RegNZCV, le.Uint64(u[mcPstate:]))
	_ = b.RegWrite(emu.RegPC, le.Uint64(u[mcPC:]))
	e.kctx.SetSigMask(le.Uint64(u[ucSigmask:]))
}

// memFault records an invalid access, for run to turn into a signal.
func (e *Emulator) memFault(typ int, addr, pc uint64) {
	const adrAln, adrErr = 1, 2 // BUS_ADRALN, BUS_ADRERR
	m, _ := e.be.(emu.SharedMapper)
	switch {
	case typ == arm64.MemUnaligned:
		e.fault = &faultInfo{signo: kernel.SIGBUS, code: adrAln, addr: addr, pc: pc}
		return
	case m != nil && typ >= arm64.MemReadUnmapped && typ <= arm64.MemFetchUnmapped && m.Beyond(addr):
		e.fault = &faultInfo{signo: kernel.SIGBUS, code: adrErr, addr: addr, pc: pc}
		return
	}
	code := int32(segvMapErr)
	if _, err := e.be.MemRead(addr, 1); err == nil || typ >= arm64.MemWriteProt && typ <= arm64.MemFetchProt {
		code = segvAccErr
	}
	e.fault = &faultInfo{signo: kernel.SIGSEGV, code: code, addr: addr, pc: pc}
}

func (e *Emulator) dropSignalFrames() {
	releaseFrames(e.sigFrames)
	e.sigFrames = map[uint64]*signalFrame{}
	e.fault, e.resume, e.restart = nil, false, nil
}
