package emulator

import (
	"encoding/binary"
	"maps"

	"github.com/suelsilva/gonidbg/internal/emu"
	"github.com/suelsilva/gonidbg/internal/kernel"
)

// ptrace: a process stops the threads of another, looks into them, changes them and lets
// them go on. The kernel package has who traces whom (kernel/trace.go).
//
// A thread stops in one of two ways, as when it waits: a fiber leaves the CPU, with its
// registers in fiber.ctx; the main thread of the first process, which cannot, runs the
// others from where it is (hold), with its registers in Emulator.held.

const (
	ptraceTraceMe      = 0
	ptracePeekText     = 1
	ptracePeekData     = 2
	ptracePeekUser     = 3
	ptracePokeText     = 4
	ptracePokeData     = 5
	ptracePokeUser     = 6
	ptraceCont         = 7
	ptraceKill         = 8
	ptraceSingleStep   = 9
	ptraceGetRegs      = 12 // these are only of 32-bit code
	ptraceSetRegs      = 13
	ptraceAttach       = 16
	ptraceDetach       = 17
	ptraceGetThread    = 22
	ptraceSetSyscall   = 23
	ptraceSyscall      = 24
	ptraceGetVFP       = 27
	ptraceSetVFP       = 28
	ptraceSetOptions   = 0x4200
	ptraceGetEventMsg  = 0x4201
	ptraceGetSigInfo   = 0x4202
	ptraceSetSigInfo   = 0x4203
	ptraceGetRegSet    = 0x4204
	ptraceSetRegSet    = 0x4205
	ptraceSeize        = 0x4206
	ptraceInterrupt    = 0x4207
	ptraceListen       = 0x4208
	ptraceGetSigMask   = 0x420a
	ptraceSetSigMask   = 0x420b
	ptraceKnownOptions = 0x3000ff

	regsGeneral    = 1 // NT_PRSTATUS
	regsFloat      = 2 // NT_PRFPREG
	regsVFP        = 0x400
	regsTLS        = 0x401
	regsBreak      = 0x402
	regsWatch      = 0x403
	regsSystemCall = 0x404

	trapTrace = 2 // si_code of SIGTRAP
	trapHW    = 4
	siKernel  = 0x80
)

func errno(n uint64) uint64 { return -n }

// ptrace services the system call.
func (e *Emulator) ptrace(b emu.Backend, req, pid, addr, data uint64) uint64 {
	tid := int(int32(pid))
	switch req = uint64(uint32(req)); req {
	case ptraceTraceMe:
		self := e.kctx.ThreadID()
		if e.kctx.TraceeOf(self) != nil || e.traceMe {
			return errno(kernel.EPERM)
		}
		if e.kctx.IsChild() {
			e.kctx.Trace(e.kctx.ParentPid, e.kctx.Pid, self)
		} else {
			e.traceMe = true // by whoever started it, which is not here
		}
		return 0
	case ptraceAttach, ptraceSeize:
		return e.attach(tid, req == ptraceSeize, addr, data)
	}
	t := e.kctx.TraceeOf(tid)
	if t == nil || t.Tracer != e.kctx.Pid {
		return errno(kernel.ESRCH)
	}
	of := e.kctx.ProcessWith(t.Of)
	switch req {
	case ptraceKill:
		e.kctx.RaiseIn(of, 0, kernel.SigInfo{Signo: kernel.SIGKILL, Pid: e.kctx.Pid})
		return 0
	case ptraceInterrupt:
		if !t.Seized {
			return errno(kernel.EIO)
		}
		if t.Interrupt = !t.Stopped; t.Interrupt && e.away(t) {
			e.kctx.StopTracee(t, eventStatus(kernel.EventStop), trapInfo(eventStatus(kernel.EventStop)))
		}
		return 0
	}
	if !t.Stopped {
		return errno(kernel.ESRCH)
	}
	switch req {
	case ptraceCont, ptraceSyscall, ptraceSingleStep, ptraceDetach:
		if data > 64 {
			return errno(kernel.EIO)
		}
		mode := map[uint64]int{ptraceSyscall: kernel.TraceSyscall, ptraceSingleStep: kernel.TraceStep}[req]
		e.kctx.ResumeTracee(t, mode, int(data))
		if req == ptraceDetach {
			e.kctx.Detach(t)
		}
		return 0
	case ptracePeekText, ptracePeekData:
		return e.peek(b, of, addr, data)
	case ptracePokeText, ptracePokeData:
		var err error
		e.inProcess(of, func() { err = b.MemWrite(addr, e.abi.appendPointer(nil, data)) })
		if err != nil {
			return errno(kernel.EIO)
		}
		return 0
	case ptraceSetOptions:
		if data&^ptraceKnownOptions != 0 {
			return errno(kernel.EINVAL)
		}
		t.Options = data
		return 0
	case ptraceGetEventMsg:
		return e.give(b, data, e.abi.appendPointer(nil, t.Message))
	case ptraceGetSigInfo:
		if t.Info.Signo == 0 {
			return errno(kernel.EINVAL)
		}
		return e.give(b, data, t.Info.Bytes(e.abi.ptr, e.kctx.User()))
	case ptraceSetSigInfo:
		raw, err := b.MemRead(data, 128)
		if err != nil {
			return errno(kernel.EFAULT)
		}
		if t.Info.Signo == 0 {
			return errno(kernel.EINVAL)
		}
		t.Info = kernel.ReadSigInfo(raw, e.abi.ptr)
		return 0
	case ptraceGetSigMask, ptraceSetSigMask:
		if addr != 8 {
			return errno(kernel.EINVAL)
		}
		if req == ptraceGetSigMask {
			return e.give(b, data, binary.LittleEndian.AppendUint64(nil, e.kctx.MaskOf(of, tid)))
		}
		raw, err := b.MemRead(data, 8)
		if err != nil {
			return errno(kernel.EFAULT)
		}
		e.kctx.SetMaskOf(of, tid, binary.LittleEndian.Uint64(raw))
		return 0
	case ptraceGetRegSet, ptraceSetRegSet:
		raw, err := b.MemRead(data, 2*e.abi.ptr) // struct iovec
		if err != nil {
			return errno(kernel.EFAULT)
		}
		base, size := e.abi.pointer(raw), e.abi.pointer(raw[e.abi.ptr:])
		n, ret := e.regSet(b, t, addr, base, size, req == ptraceSetRegSet)
		if int64(ret) < 0 {
			return ret
		}
		return e.give(b, data+e.abi.ptr, e.abi.appendPointer(nil, n))
	}
	if e.abi.ptr == 4 {
		return e.ptrace32(b, t, req, addr, data)
	}
	return errno(kernel.EIO)
}

// ptrace32 has the requests that 64-bit code does without.
func (e *Emulator) ptrace32(b emu.Backend, t *kernel.Tracee, req, addr, data uint64) uint64 {
	const words, vfp = 18 * 4, 32*8 + 4
	whole := func(set, size uint64, write bool) uint64 {
		_, ret := e.regSet(b, t, set, data, size, write)
		return ret
	}
	switch req {
	case ptraceGetRegs, ptraceSetRegs:
		return whole(regsGeneral, words, req == ptraceSetRegs)
	case ptraceGetVFP, ptraceSetVFP:
		return whole(regsVFP, vfp, req == ptraceSetVFP)
	case ptraceGetThread:
		return whole(regsTLS, 4, false)
	case ptraceSetSyscall:
		t.Renamed, t.Number = t.Call == 1, uint64(uint32(data))
		return 0
	case ptracePeekUser, ptracePokeUser:
		if addr&3 != 0 || addr >= words {
			return errno(kernel.EIO)
		}
		var regs []byte
		e.onTracee(t, func() { regs = e.generalRegs(t) })
		if req == ptracePeekUser {
			return e.give(b, data, regs[addr:addr+4])
		}
		binary.LittleEndian.PutUint32(regs[addr:], uint32(data))
		e.onTracee(t, func() { e.setGeneralRegs(t, regs) })
		return 0
	}
	return errno(kernel.EIO)
}

func (e *Emulator) give(b emu.Backend, at uint64, d []byte) uint64 {
	if b.MemWrite(at, d) != nil {
		return errno(kernel.EFAULT)
	}
	return 0
}

func (e *Emulator) peek(b emu.Backend, of *kernel.Process, addr, data uint64) uint64 {
	var d []byte
	var err error
	e.inProcess(of, func() { d, err = b.MemRead(addr, e.abi.ptr) })
	if err != nil {
		return errno(kernel.EIO)
	}
	return e.give(b, data, d)
}

// inProcess runs fn with another process in place.
func (e *Emulator) inProcess(k *kernel.Process, fn func()) {
	defer e.back()()
	e.enterOf(k)
	fn()
}

// attach makes a thread of another process a tracee.
func (e *Emulator) attach(tid int, seize bool, addr, options uint64) uint64 {
	p := e.first()
	if tid != e.firstPid() {
		p = nil
		for _, f := range e.fibers {
			if f.tid == tid && f.state != fsDone {
				p = f.proc
			}
		}
	}
	if p == nil {
		return errno(kernel.ESRCH)
	}
	if seize && (addr != 0 || options&^ptraceKnownOptions != 0) {
		return errno(kernel.EIO)
	}
	if p == e.current() || e.kctx.TraceeOf(tid) != nil {
		return errno(kernel.EPERM)
	}
	of := e.kctx.ProcessWith(e.pidOf(p))
	if !e.kctx.MayTrace(of) {
		return errno(kernel.EPERM)
	}
	t := e.kctx.Trace(e.kctx.Pid, of.Pid, tid)
	if seize {
		t.Seized, t.Options = true, options
		return 0
	}
	info := kernel.SigInfo{Signo: kernel.SIGSTOP, Code: siKernel}
	if of.Stopped() || e.away(t) {
		e.kctx.StopTracee(t, kernel.SIGSTOP, info)
		return 0
	}
	e.kctx.RaiseIn(of, tid, info)
	return 0
}

// away reports whether a thread is the main one of the first process while no code of it
// runs: on a device it would be waiting in Java.
func (e *Emulator) away(t *kernel.Tracee) bool { return e.mainAway != nil && t.Tid == e.firstPid() }

// ---- stopping --------------------------------------------------------------

func eventStatus(event int) int { return kernel.SIGTRAP | event<<8 }

func trapInfo(code int) kernel.SigInfo {
	return kernel.SigInfo{Signo: kernel.SIGTRAP, Code: int32(code)}
}

func callStatus(t *kernel.Tracee) int {
	if t.Options&kernel.TraceSysGood != 0 {
		return kernel.SIGTRAP | 0x80
	}
	return kernel.SIGTRAP
}

// traceStop stops the running thread for its tracer. It returns true if the thread has to
// leave the CPU, and false once it goes on.
func (e *Emulator) traceStop(t *kernel.Tracee, status int, info kernel.SigInfo) (leave bool) {
	e.kctx.StopTracee(t, status, info)
	e.stopNote = ""
	if e.canSuspend() {
		return true
	}
	e.hold(t)
	return false
}

// hold runs the others until the tracer lets the thread, which cannot leave, go on.
func (e *Emulator) hold(t *kernel.Tracee) {
	ctx, err := e.be.SaveContext()
	if err != nil {
		return
	}
	back := e.back()
	set(&e.held, t.Tid, &savedCPU{ctx, 1})
	res := e.blockOn(e.be, "stopped by ptrace", noTimeout, func() bool { return !t.Stopped })
	back()
	if res == schedIdle {
		e.logf("[ptrace] nobody lets thread %d go on: it does", t.Tid)
		t.Stopped = false
	}
	_ = e.be.RestoreContext(e.held[t.Tid].CPUContext)
	e.held[t.Tid].release()
	delete(e.held, t.Tid)
}

func set[K comparable, V any](m *map[K]V, k K, v V) {
	if *m == nil {
		*m = map[K]V{}
	}
	(*m)[k] = v
}

// stopInHook is traceStop from a system call. It returns true if the caller has to leave the
// hook with nothing else done.
func (e *Emulator) stopInHook(b emu.Backend, t *kernel.Tracee, status int, info kernel.SigInfo) bool {
	if e.traceStop(t, status, info) {
		if e.slice.yield == yieldNone {
			e.slice.yield = yieldTrace
		}
		_ = b.Stop()
		return true
	}
	return false
}

// callEntry is what a traced thread does before a system call. It returns true if the call
// is not to be made now.
func (e *Emulator) callEntry(b emu.Backend, t *kernel.Tracee, num, code uint64) bool {
	again := func(status int, info kernel.SigInfo) bool {
		_ = b.RegWrite(emu.RegPC, e.svcAt(b))
		if !e.stopInHook(b, t, status, info) {
			e.resume = true // the engine starts again from where the call is
			_ = b.Stop()
		}
		return true
	}
	switch {
	case t.InCall:
		if t.Renamed && uint32(t.Number) == 0xffffffff { // the tracer does not want it
			t.Renamed = false
			e.callExit(b, t)
			return true
		}
	case t.Mode == kernel.TraceSyscall:
		t.InCall = true
		status := callStatus(t)
		t.Call = 1
		return again(status, trapInfo(status))
	}
	if (num == sysNRexit || num == kernel.SYS_exit_group) && t.Wants(kernel.EventExit) && !t.ToldExit {
		t.ToldExit, t.Message = true, code&0xff<<8
		return again(eventStatus(kernel.EventExit), trapInfo(eventStatus(kernel.EventExit)))
	}
	return false
}

// called is kernel.Context.Call for a thread that may be traced.
func (e *Emulator) called(t *kernel.Tracee) (num uint64, args [6]uint64) {
	if t != nil && t.InCall && t.Renamed && uint32(t.Number) != 0xffffffff {
		r := e.abi.callReg()
		own, _ := e.be.RegRead(r)
		_ = e.be.RegWrite(r, t.Number)
		defer func() { _ = e.be.RegWrite(r, own) }()
	}
	return e.kctx.Call()
}

// callExit is what it does after one.
func (e *Emulator) callExit(b emu.Backend, t *kernel.Tracee) {
	if !t.InCall || t.Stopped || e.kctx.Exited {
		return
	}
	switch e.slice.yield {
	case yieldPoll, yieldJoin, yieldExit, yieldTrace: // it is made again, or never returns
		return
	case yieldFutexWait, yieldSleep, yieldVfork:
		t.Finished = true // when it runs next
		return
	}
	t.InCall, t.Renamed = false, false
	if t.Mode != kernel.TraceSyscall {
		return
	}
	t.Call = 2
	status := callStatus(t)
	e.stopInHook(b, t, status, trapInfo(status))
}

// resumed is what a traced thread does when it gets the CPU back, at pc. It returns true if
// it stops there again.
func (e *Emulator) resumed(t *kernel.Tracee) (leave bool) {
	if t.Stopped {
		if e.canSuspend() {
			return true
		}
		e.hold(t) // the host calls a function on a thread that its tracer has stopped
	}
	if t.Forked {
		if t.Forked = false; t.Wants(kernel.EventVforkDone) {
			status := eventStatus(kernel.EventVforkDone)
			if e.traceStop(t, status, trapInfo(status)) {
				return true
			}
		}
	}
	if !t.Finished {
		return false
	}
	t.Finished = false
	inCall := t.InCall
	t.InCall, t.Renamed = false, false
	switch {
	case t.Mode == kernel.TraceSyscall && inCall:
		t.Call = 2
		status := callStatus(t)
		leave = e.traceStop(t, status, trapInfo(status))
	case t.Mode == kernel.TraceStep:
		leave = e.stepped(t)
	}
	return leave
}

// stepped stops a thread that ran one instruction.
func (e *Emulator) stepped(t *kernel.Tracee) bool {
	pc, _ := e.be.RegRead(emu.RegPC)
	t.Mode = kernel.TraceCont
	return e.traceStop(t, kernel.SIGTRAP, kernel.SigInfo{Signo: kernel.SIGTRAP, Code: trapTrace, Addr: e.abi.plain(pc)})
}

// step runs one instruction from pc.
func (e *Emulator) step(pc uint64) (bool, error) {
	if sr, ok := e.be.(emu.SliceRunner); ok {
		return sr.StartSlice(pc, sentinel, 1)
	}
	return false, e.be.Start(pc, sentinel)
}

// afterStep says what comes after that. leave is true if the thread stops, or waits in the
// call that it stepped into.
func (e *Emulator) afterStep(t *kernel.Tracee) (leave bool) {
	switch e.slice.yield {
	case yieldNone:
	case yieldPoll, yieldJoin:
		t.Mode = kernel.TraceStep // the instruction is not over
		return true
	case yieldFutexWait, yieldSleep, yieldVfork:
		t.Mode, t.Finished = kernel.TraceStep, true
		return true
	default:
		return true
	}
	if pc, _ := e.be.RegRead(emu.RegPC); pc == sentinel || e.kctx.Exited {
		return true
	}
	return e.stepped(t)
}

// rewind goes back to the system call that a stop interrupts, as Linux does before it
// stops: if no handler comes after it, the call is made again.
func (e *Emulator) rewind() {
	r := e.restart
	if e.restart = nil; r == nil {
		return
	}
	set(&e.rewound, e.kctx.ThreadID(), r)
	_ = e.be.RegWrite(emu.RegPC, r.svc)
	_ = e.be.RegWrite(emu.RegX0, r.x0)
}

// unwind undoes it for a handler: the call failed with EINTR, unless pushSignal restarts it.
func (e *Emulator) unwind() {
	tid := e.kctx.ThreadID()
	r := e.rewound[tid]
	if r == nil {
		return
	}
	delete(e.rewound, tid)
	if pc, _ := e.be.RegRead(emu.RegPC); pc == r.svc {
		_ = e.be.RegWrite(emu.RegPC, r.after)
		_ = e.be.RegWrite(emu.RegX0, retEINTR)
		e.restart = r
	}
}

// traceNew is what the tracer of a thread is told when that makes another one, tid.
func (e *Emulator) traceNew(b emu.Backend, flags uint64, of *process, tid int) {
	t := e.kctx.Traced()
	if t == nil {
		return
	}
	event := kernel.EventFork
	switch {
	case flags&kernel.CloneVfork != 0:
		event = kernel.EventVfork
	case flags&0xff != kernel.SIGCHLD:
		event = kernel.EventClone
	}
	if !t.Wants(event) {
		return
	}
	k := e.kctx.ProcessWith(e.pidOf(of))
	n := e.kctx.Trace(t.Tracer, k.Pid, tid)
	n.Options, n.Seized = t.Options, t.Seized
	if n.Seized {
		n.Interrupt = true
	} else {
		e.kctx.RaiseIn(k, tid, kernel.SigInfo{Signo: kernel.SIGSTOP, Code: 0, Pid: 0})
	}
	t.Message = uint64(tid)
	status := eventStatus(event)
	e.stopInHook(b, t, status, trapInfo(status))
}

func (e *Emulator) pidOf(p *process) int {
	if p == e.current() {
		return e.kctx.Pid
	}
	return p.k.Pid
}

// ---- registers -------------------------------------------------------------

// onTracee runs fn with the registers of a stopped thread on the CPU, and keeps what fn
// makes of them.
func (e *Emulator) onTracee(t *kernel.Tracee, fn func()) {
	if ctx := e.held[t.Tid]; ctx != nil {
		e.held[t.Tid] = e.changed(ctx, fn)
		return
	}
	for _, f := range e.fibers {
		if f.tid == t.Tid && f.ctx != nil {
			f.ctx = e.changed(f.ctx, fn)
			return
		}
	}
	if e.away(t) {
		e.changed(&savedCPU{e.mainAway, 2}, fn) // whatever it changes: the next call sets them all
	}
}

// changed gives what fn makes of some registers, in the place of old.
func (e *Emulator) changed(old *savedCPU, fn func()) *savedCPU {
	self, err := e.be.SaveContext()
	if err != nil {
		return old
	}
	defer func() {
		_ = e.be.RestoreContext(self)
		_ = self.Free()
	}()
	if e.be.RestoreContext(old.CPUContext) != nil {
		return old
	}
	fn()
	now, err := e.be.SaveContext()
	if err != nil {
		return old
	}
	old.release()
	return &savedCPU{now, 1}
}

// regSet copies a set of registers of a stopped thread to memory, or from it. n is how
// many bytes; ret is 0 or an error.
func (e *Emulator) regSet(b emu.Backend, t *kernel.Tracee, set, at, size uint64, write bool) (n, ret uint64) {
	var now []byte
	word := uint64(4)
	switch set {
	case regsGeneral:
		e.onTracee(t, func() { now = e.generalRegs(t) })
		word = e.abi.ptr
	case regsFloat, regsVFP:
		if (set == regsVFP) != (e.abi.ptr == 4) {
			return 0, errno(kernel.EINVAL)
		}
		e.onTracee(t, func() { now = e.floatRegs() })
	case regsTLS:
		e.onTracee(t, func() {
			v, _ := b.RegRead(emu.RegTPIDR_EL0)
			now = e.abi.appendPointer(nil, v)
		})
		word = e.abi.ptr
	case regsBreak, regsWatch:
		if e.abi.ptr == 4 {
			return 0, errno(kernel.EINVAL)
		}
		now = e.debug[t.Tid].state(set == regsWatch)
	case regsSystemCall:
		if e.abi.ptr == 4 {
			return 0, errno(kernel.EINVAL)
		}
		v := uint64(0xffffffff)
		if t.Renamed {
			v = t.Number
		} else if t.Call != 0 {
			e.onTracee(t, func() { v, _ = b.RegRead(e.abi.callReg()) })
		}
		now = binary.LittleEndian.AppendUint32(nil, uint32(v))
	default:
		return 0, errno(kernel.EINVAL)
	}
	if size%word != 0 {
		return 0, errno(kernel.EINVAL)
	}
	n = min(size, uint64(len(now)))
	if !write {
		return n, e.give(b, at, now[:n])
	}
	d, err := b.MemRead(at, n)
	if err != nil {
		return 0, errno(kernel.EFAULT)
	}
	if set == regsBreak || set == regsWatch {
		return n, e.setDebug(t.Tid, set == regsWatch, d)
	}
	copy(now, d)
	e.onTracee(t, func() {
		switch set {
		case regsGeneral:
			e.setGeneralRegs(t, now)
		case regsFloat, regsVFP:
			e.setFloatRegs(now)
		case regsTLS:
			_ = b.RegWrite(emu.RegTPIDR_EL0, e.abi.pointer(now))
		case regsSystemCall:
			t.Renamed, t.Number = t.Call == 1, uint64(binary.LittleEndian.Uint32(now))
		}
	})
	return n, 0
}

// shownPC is where a thread says that it is: past the call that it has stopped before.
func (e *Emulator) shownPC(t *kernel.Tracee, pc uint64) uint64 {
	switch {
	case t.Call != 1:
		return pc
	case e.abi.isThumb(pc):
		return pc + 2
	}
	return pc + 4
}

// generalRegs is struct user_pt_regs: x0 to x30, sp, pc and pstate; or, in 32 bits, r0 to
// r15, cpsr and the first argument of the call.
func (e *Emulator) generalRegs(t *kernel.Tracee) []byte {
	regs, _ := e.be.ReadGPRegs()
	pc := e.shownPC(t, regs[32])
	if e.abi.ptr == 4 {
		var out []byte
		cpsr, _ := e.be.RegRead(emu.RegNZCV)
		words := append([]uint64(nil), regs[:13]...)
		words = append(words, regs[31], regs[30], e.abi.plain(pc), cpsr, regs[0])
		if t.Call != 0 {
			words[12] = uint64(t.Call - 1) // how a tracer tells the two stops from each other
		}
		for _, v := range words {
			out = binary.LittleEndian.AppendUint32(out, uint32(v))
		}
		return out
	}
	regs[32] = pc
	if t.Call != 0 {
		regs[7] = uint64(t.Call - 1)
	}
	out := make([]byte, 0, 34*8)
	for _, v := range regs {
		out = binary.LittleEndian.AppendUint64(out, v)
	}
	return out
}

func (e *Emulator) setGeneralRegs(t *kernel.Tracee, d []byte) {
	was := e.generalRegs(t)
	word := int(e.abi.ptr)
	put := func(i int, r emu.Reg) {
		if v := e.abi.pointer(d[i*word:]); v != e.abi.pointer(was[i*word:]) {
			_ = e.be.RegWrite(r, v)
		}
	}
	if e.abi.ptr == 4 {
		for i := range 13 {
			put(i, emu.RegX0+emu.Reg(i))
		}
		put(13, emu.RegSP)
		put(14, emu.RegLR)
		put(16, emu.RegNZCV)
		if pc := e.abi.pointer(d[15*4:]); pc != e.abi.pointer(was[15*4:]) {
			if binary.LittleEndian.Uint32(d[16*4:])&0x20 != 0 {
				pc |= 1
			}
			_ = e.be.RegWrite(emu.RegPC, pc)
			delete(e.rewound, t.Tid)
		}
		return
	}
	for i := range 31 {
		put(i, emu.RegX0+emu.Reg(i))
	}
	put(31, emu.RegSP)
	put(33, emu.RegNZCV)
	if pc := e.abi.pointer(d[32*8:]); pc != e.abi.pointer(was[32*8:]) {
		_ = e.be.RegWrite(emu.RegPC, pc)
		delete(e.rewound, t.Tid)
	}
}

// floatRegs is struct user_fpsimd_state: v0 to v31, fpsr and fpcr, and 8 bytes of nothing;
// or, in 32 bits, d0 to d31 and fpscr.
func (e *Emulator) floatRegs() []byte {
	var out []byte
	v, _ := e.be.(emu.VecReader)
	if v == nil {
		return nil
	}
	vecs, _ := v.ReadVecRegs()
	status, control := e.floatStatus()
	if e.abi.ptr == 4 {
		for i := range 32 {
			out = binary.LittleEndian.AppendUint64(out, vecs[i/2][i%2])
		}
		return binary.LittleEndian.AppendUint32(out, status|control)
	}
	for _, x := range vecs {
		out = binary.LittleEndian.AppendUint64(binary.LittleEndian.AppendUint64(out, x[0]), x[1])
	}
	out = binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(out, status), control)
	return append(out, make([]byte, 8)...)
}

func (e *Emulator) floatStatus() (status, control uint32) {
	if f, ok := e.be.(emu.FloatState); ok {
		return f.FloatStatus()
	}
	return 0, 0
}

func (e *Emulator) setFloatRegs(d []byte) {
	f, ok := e.be.(emu.FloatState)
	if !ok {
		return
	}
	le := binary.LittleEndian
	var vecs [32][2]uint64
	if e.abi.ptr == 4 {
		for i := range 32 {
			vecs[i/2][i%2] = le.Uint64(d[i*8:])
		}
		f.SetFloatState(vecs, le.Uint32(d[256:]), le.Uint32(d[256:]))
		return
	}
	for i := range vecs {
		vecs[i] = [2]uint64{le.Uint64(d[i*16:]), le.Uint64(d[i*16+8:])}
	}
	f.SetFloatState(vecs, le.Uint32(d[512:]), le.Uint32(d[516:]))
}

// ---- hardware breakpoints and watchpoints ----------------------------------

// debugRegs are those of a thread. They stop it before the instruction at an address, or
// before one that reads or writes there.
type debugRegs struct {
	breaks, watches [16]debugReg
}

type debugReg struct {
	addr    uint64
	control uint32
}

const (
	debugEnabled = 1
	debugUser    = 2 << 1
	debugArch    = 6 << 8 // ARMv8.0
	debugBreaks  = 6
	debugWatches = 4
)

// bytes is what a register covers: its first address, and how many from there.
func (r debugReg) bytes() (at, n uint64) {
	mask := r.control >> 5 & 0xff
	if mask == 0 {
		return r.addr, 0
	}
	first := uint64(0)
	for mask&1 == 0 {
		mask >>= 1
		first++
	}
	for ; mask != 0; mask >>= 1 {
		n++
	}
	return r.addr + first, n
}

// state is struct user_hwdebug_state.
func (d *debugRegs) state(watches bool) []byte {
	le := binary.LittleEndian
	if d == nil {
		d = &debugRegs{}
	}
	list, count := &d.breaks, uint32(debugBreaks)
	if watches {
		list, count = &d.watches, debugWatches
	}
	out := le.AppendUint32(le.AppendUint32(nil, debugArch|count), 0)
	for _, r := range list {
		out = le.AppendUint32(le.AppendUint32(le.AppendUint64(out, r.addr), r.control), 0)
	}
	return out
}

func (e *Emulator) setDebug(tid int, watches bool, d []byte) uint64 {
	le := binary.LittleEndian
	regs := debugRegs{}
	if old := e.debug[tid]; old != nil {
		regs = *old
	}
	list, count := &regs.breaks, debugBreaks
	if watches {
		list, count = &regs.watches, debugWatches
	}
	if !emu.HasCodeHooks(e.be) {
		return errno(kernel.ENOSPC)
	}
	for i, at := 0, 8; at+12 <= len(d); i, at = i+1, at+16 {
		if i == count {
			return errno(kernel.ENOSPC)
		}
		addr, control := le.Uint64(d[at:]), le.Uint32(d[at+8:])
		mask, access := control>>5&0xff, control>>3&3
		if control&debugEnabled == 0 {
			list[i] = debugReg{addr &^ 3, 0}
			continue
		}
		low := mask & -mask
		if addr >= 1<<48 || mask == 0 || (mask/max(low, 1))&(mask/max(low, 1)+1) != 0 || watches != (access != 0) || !watches && mask != 0xf {
			return errno(kernel.EINVAL)
		}
		if watches { // the bytes count from an address that is a multiple of 8
			off := addr & 7
			addr, mask = addr-off, mask<<off&0xff
		}
		list[i] = debugReg{addr, mask<<5 | access<<3 | debugUser | debugEnabled}
	}
	set(&e.debug, tid, &regs)
	e.setTraps()
	return 0
}

// setTraps puts hooks where the registers of any thread are to stop it.
func (e *Emulator) setTraps() {
	for _, h := range e.traps {
		_ = h.Remove()
	}
	e.traps = nil
	running := func() *debugRegs { return e.debug[e.kctx.ThreadID()] }
	trap := func(b emu.Backend, addr uint64) {
		pc, _ := b.RegRead(emu.RegPC)
		e.fault = &faultInfo{signo: kernel.SIGTRAP, code: trapHW, addr: addr, pc: pc}
	}
	at := map[debugReg]bool{}
	for _, d := range e.debug {
		for _, r := range d.breaks {
			if r.control != 0 && !at[r] {
				at[r] = true
				h, err := e.be.HookCode(r.addr, r.addr, func(b emu.Backend, pc uint64, _ uint32) {
					if d := running(); d != nil {
						for _, x := range d.breaks {
							if x == r {
								trap(b, pc)
								_ = b.Stop()
								return
							}
						}
					}
				})
				if err == nil {
					e.traps = append(e.traps, h)
				}
			}
		}
		for _, r := range d.watches {
			if w, ok := e.be.(emu.MemWatcher); ok && r.control != 0 && !at[r] {
				at[r] = true
				first, n := r.bytes()
				e.traps = append(e.traps, w.WatchMem(first, first+n-1, r.control>>3&1 != 0, r.control>>4&1 != 0, func(addr uint64) bool {
					if d := running(); d != nil {
						for _, x := range d.watches {
							if x == r {
								trap(e.be, addr)
								return true
							}
						}
					}
					return false
				}))
			}
		}
	}
}

// dropDebug forgets those of a thread that ended.
func (e *Emulator) dropDebug(tid int) {
	if e.debug[tid] != nil {
		delete(e.debug, tid)
		e.setTraps()
	}
}

func copyDebug(in map[int]*debugRegs) map[int]*debugRegs {
	out := maps.Clone(in)
	for tid, d := range out {
		c := *d
		out[tid] = &c
	}
	return out
}
