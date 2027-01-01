package kernel

import (
	"encoding/binary"
	"slices"

	"github.com/suelsilva/gonidbg/internal/emu"
)

// Signals: dispositions, per-thread masks and what is pending. The emulator
// delivers them (it owns the registers); this file decides which and to whom.

const (
	SIGILL  = 4
	SIGTRAP = 5
	SIGBUS  = 7
	SIGKILL = 9
	SIGSYS  = 31
	SIGSEGV = 11
	SIGCHLD = 17
	SIGCONT = 18
	SIGSTOP = 19
	SIGTSTP = 20
	SIGTTIN = 21
	SIGTTOU = 22

	sigURG   = 23
	sigWINCH = 28
	maxSig   = 64
	sigPIPE  = 13

	firstRealTime = 32 // from here on every signal sent is kept

	SA_SIGINFO   = 0x00000004
	SA_RESTORER  = 0x04000000
	SA_RESTART   = 0x10000000
	SA_ONSTACK   = 0x08000000
	SA_NODEFER   = 0x40000000
	SA_RESETHAND = 0x80000000

	sigDFL = 0
	sigIGN = 1

	siUser  = 0
	siTkill = -6

	ssOnStack = 1
	ssDisable = 2
	minStack  = 5120 // MINSIGSTKSZ on arm64
)

// SigInfo is the part of siginfo_t this kernel fills in.
type SigInfo struct {
	Signo int
	Code  int32
	Addr  uint64 // faults: si_addr
	Pid   int    // kill and tkill: the sender
	Value uint64 // sigqueue and timers: si_value
	Timer int32  // si_timerid

	Errno, Call int32  // SIGSYS of a filter: si_errno and si_syscall
	Arch        uint32 // si_arch
}

// SigAction is struct kernel_sigaction.
type SigAction struct{ Handler, Flags, Restorer, Mask uint64 }

// AltStack is what sigaltstack registered for a thread.
type AltStack struct{ Base, Size uint64 }

type pendingSignal struct {
	tid  int // 0: the process, so whichever thread runs first
	info SigInfo
}

type signalState struct {
	actions map[int]SigAction
	masks   map[int]uint64 // by tid
	stacks  map[int]AltStack
	pending []pendingSignal
	// suspended is, for a thread in a call that waits with a mask of its own, as
	// sigsuspend does, the one to go back to.
	suspended map[int]uint64
}

func (s signalState) clone() signalState {
	return signalState{copyMap(s.actions), copyMap(s.masks), copyMap(s.stacks), append([]pendingSignal(nil), s.pending...), copyMap(s.suspended)}
}

func copyMap[K comparable, V any](in map[K]V) map[K]V {
	if in == nil {
		return nil
	}
	out := make(map[K]V, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func set[K comparable, V any](m *map[K]V, k K, v V) {
	if *m == nil {
		*m = map[K]V{}
	}
	(*m)[k] = v
}

// ThreadID is the running thread's, the process's for the main one.
func (c *Context) ThreadID() int { return c.tid() }

func (c *Context) tid() int {
	if c.Tid != 0 {
		return c.Tid
	}
	return c.Pid
}

func sigBit(sig int) uint64 { return 1 << (sig - 1) }

// SigMask returns the running thread's blocked signals; SetSigMask replaces them.
func (c *Context) SigMask() uint64 { return c.sig.masks[c.tid()] }

func (c *Context) SetSigMask(mask uint64) {
	set(&c.sig.masks, c.tid(), mask&^(sigBit(SIGKILL)|sigBit(SIGSTOP)))
}

// AltStack returns the running thread's alternate signal stack (Size 0: none).
func (c *Context) AltStack() AltStack { return c.sig.stacks[c.tid()] }

// ignored reports whether a signal with this disposition does nothing.
func (a SigAction) ignored(sig int) bool {
	if a.Handler != sigDFL {
		return a.Handler == sigIGN
	}
	return sig == SIGCHLD || sig == SIGCONT || sig == sigURG || sig == sigWINCH
}

// Handled reports whether the guest installed a function for the signal.
func (a SigAction) Handled() bool { return a.Handler != sigDFL && a.Handler != sigIGN }

// raise queues a signal for tid (0: the process).
func (c *Context) raise(tid int, info SigInfo) {
	if info.Signo == SIGKILL {
		for _, t := range c.tracees {
			if t.Of == c.Pid {
				t.Stopped = false
			}
		}
	}
	if c.stopped != 0 && (info.Signo == SIGCONT || info.Signo == SIGKILL) {
		c.Stop(0)
	}
	blocked := tid != 0 && c.sig.masks[tid]&sigBit(info.Signo) != 0
	if !blocked && c.drops(tid, info.Signo) {
		return
	}
	if info.Signo < firstRealTime {
		// The old signals are not counted: one that already waits is enough.
		for _, p := range c.sig.pending {
			if p.tid == tid && p.info.Signo == info.Signo {
				return
			}
		}
	}
	c.sig.pending = append(c.sig.pending, pendingSignal{tid, info})
}

// drops reports whether a signal does nothing, and nobody is to hear of it.
func (c *Context) drops(tid, signo int) bool {
	if tid == 0 {
		tid = c.Pid
	}
	return c.sig.actions[signo].ignored(signo) && (len(c.tracees) == 0 || c.TraceeOf(tid) == nil)
}

func (c *Context) nextSignal() int { return c.pendingIn(^c.SigMask()) }

// SignalReadyFor is SignalReady for another thread.
func (c *Context) SignalReadyFor(tid int) bool {
	if len(c.sig.pending) == 0 && len(c.timers) == 0 && len(c.tracees) == 0 {
		return false
	}
	defer func(running int) { c.Tid = running }(c.Tid)
	c.Tid = tid
	return c.SignalReady()
}

// SignalReady reports whether TakeSignal has something for the running thread.
func (c *Context) SignalReady() bool {
	if t := c.Traced(); t != nil && (t.Inject.Signo != 0 || t.Interrupt) {
		return true
	}
	c.fireTimers()
	for len(c.sig.pending) > 0 {
		i := c.nextSignal()
		if i < 0 {
			return false
		}
		if signo := c.sig.pending[i].info.Signo; !c.drops(c.tid(), signo) {
			return true
		}
		c.takePending(i) // it was blocked when it came, and does nothing
	}
	return false
}

// TakeSignal removes the next signal the running thread must act on.
func (c *Context) TakeSignal() (SigInfo, SigAction, bool) {
	for {
		i := c.nextSignal()
		if i < 0 {
			return SigInfo{}, SigAction{}, false
		}
		info := c.takePending(i)
		if !c.drops(c.tid(), info.Signo) {
			return info, c.sig.actions[info.Signo], true
		}
	}
}

// Action is what a signal does, and whether that is nothing.
func (c *Context) Action(signo int) (act SigAction, ignored bool) {
	act = c.sig.actions[signo]
	return act, act.ignored(signo)
}

// Raise sends a signal to a thread of the process that runs.
func (c *Context) Raise(tid int, info SigInfo) { c.raise(tid, info) }

// FaultAction returns the handler for a signal the CPU raised. A blocked or
// ignored one kills the process on Linux, so it has none.
func (c *Context) FaultAction(sig int) (SigAction, bool) {
	act := c.sig.actions[sig]
	return act, act.Handled() && c.SigMask()&sigBit(sig) == 0
}

// ReturnMask is the mask a handler entered now goes back to.
func (c *Context) ReturnMask() uint64 {
	if m, ok := c.sig.suspended[c.tid()]; ok {
		return m
	}
	return c.SigMask()
}

// waitWith puts the mask that a call waits with, if it is not there already.
func (c *Context) waitWith(mask uint64) {
	if _, repeated := c.sig.suspended[c.tid()]; !repeated {
		set(&c.sig.suspended, c.tid(), c.SigMask())
		c.SetSigMask(mask)
	}
}

// EndWait puts back the mask from before a call that waited with another and that no
// signal ended.
func (c *Context) EndWait() {
	if mask, ok := c.sig.suspended[c.tid()]; ok {
		delete(c.sig.suspended, c.tid())
		c.SetSigMask(mask)
	}
}

// waitMask is where the mask is that ppoll, pselect6 or epoll_pwait waits with, or 0.
func (c *Context) waitMask(num uint64, a [6]uint64) uint64 {
	switch num {
	case SYS_ppoll:
		return a[3]
	case SYS_epoll_pwait:
		return a[4]
	}
	if a[5] == 0 { // pselect6 has it in a pair, with its size
		return 0
	}
	b, err := c.B.MemRead(a[5], c.word())
	if err != nil {
		return 0
	}
	if len(b) == 4 {
		return uint64(binary.LittleEndian.Uint32(b))
	}
	return binary.LittleEndian.Uint64(b)
}

// unmasked is a call that waits with a mask, which ends with it.
func unmasked(call func(*Context, [6]uint64) int64) func(*Context, [6]uint64) int64 {
	return func(c *Context, a [6]uint64) int64 {
		r := call(c, a)
		if !c.peeking {
			c.EndWait()
		}
		return r
	}
}

// EnterHandler blocks what act says while its handler runs, and returns the mask
// to put back.
func (c *Context) EnterHandler(sig int, act SigAction) (old uint64) {
	old = c.SigMask()
	delete(c.sig.suspended, c.tid())
	mask := old | act.Mask
	if act.Flags&SA_NODEFER == 0 {
		mask |= sigBit(sig)
	}
	c.SetSigMask(mask)
	if act.Flags&SA_RESETHAND != 0 {
		delete(c.sig.actions, sig)
	}
	return old
}

// brokenPipe raises SIGPIPE after a call that failed with EPIPE, for a program that has
// done something about it. One that has not would die, but not in an application: ART
// keeps the signal blocked.
func (c *Context) brokenPipe(num uint64, a [6]uint64) {
	const noSignal = 0x4000
	flags := map[uint64]uint64{SYS_sendto: a[3], SYS_sendmsg: a[2], SYS_sendmmsg: a[3]}[num]
	if flags&noSignal == 0 && c.sig.actions[sigPIPE].Handled() {
		c.raise(c.tid(), SigInfo{Signo: sigPIPE, Code: siUser, Pid: c.Pid})
	}
}

// Kill ends the process as an unhandled signal does.
func (c *Context) Kill(sig int) {
	c.Exited, c.Signal = true, sig
	c.ExitCode = 128 + sig
}

func sysRtSigaction(c *Context, a [6]uint64) int64 {
	sig := int(int32(a[0]))
	if sig < 1 || sig > maxSig || a[1] != 0 && (sig == SIGKILL || sig == SIGSTOP) {
		return -EINVAL
	}
	var act SigAction
	if a[1] != 0 {
		w, ok := c.words(a[1], 3)
		mask, err := c.B.MemRead(a[1]+3*c.word(), 8)
		if !ok || err != nil {
			return -EFAULT
		}
		act = SigAction{w[0], w[1], w[2], binary.LittleEndian.Uint64(mask)}
	}
	if a[2] != 0 {
		old := c.sig.actions[sig]
		b := c.appendWords(nil, old.Handler, old.Flags, old.Restorer)
		if err := c.B.MemWrite(a[2], binary.LittleEndian.AppendUint64(b, old.Mask)); err != nil {
			return -EFAULT
		}
	}
	if a[1] != 0 {
		c.setAction(sig, act)
	}
	return 0
}

// IgnoreSignal leaves a signal ignored, as a process may find it when it starts.
func (c *Context) IgnoreSignal(sig int) { c.setAction(sig, SigAction{Handler: sigIGN}) }

// setAction changes what a signal does. One that does nothing is dropped, even if it is
// waiting to be unblocked.
func (c *Context) setAction(sig int, act SigAction) {
	set(&c.sig.actions, sig, act)
	if act.ignored(sig) {
		c.dropPending(func(p pendingSignal) bool { return p.info.Signo == sig })
	}
}

func (c *Context) dropPending(which func(pendingSignal) bool) {
	c.sig.pending = slices.DeleteFunc(slices.Clone(c.sig.pending), which)
}

func sysRtSigprocmask(c *Context, a [6]uint64) int64 {
	old := c.SigMask()
	mask := old
	if a[1] != 0 {
		b, err := c.B.MemRead(a[1], 8)
		if err != nil {
			return -EFAULT
		}
		v := binary.LittleEndian.Uint64(b)
		switch a[0] {
		case 0: // SIG_BLOCK
			mask |= v
		case 1: // SIG_UNBLOCK
			mask &^= v
		case 2: // SIG_SETMASK
			mask = v
		default:
			return -EINVAL
		}
	}
	if a[2] != 0 {
		if err := c.B.MemWrite(a[2], binary.LittleEndian.AppendUint64(nil, old)); err != nil {
			return -EFAULT
		}
	}
	c.SetSigMask(mask)
	return 0
}

// blockedPending are the signals that wait for the running thread to unblock them.
func (c *Context) blockedPending() uint64 {
	var mask uint64
	for _, p := range c.sig.pending {
		if p.tid == 0 || p.tid == c.tid() {
			mask |= sigBit(p.info.Signo)
		}
	}
	return mask & c.SigMask()
}

func sysRtSigpending(c *Context, a [6]uint64) int64 {
	if err := c.B.MemWrite(a[0], binary.LittleEndian.AppendUint64(nil, c.blockedPending())); err != nil {
		return -EFAULT
	}
	return 0
}

func sysRtSigtimedwait(c *Context, a [6]uint64) int64 {
	b, err := c.B.MemRead(a[0], 8)
	if err != nil {
		return -EFAULT
	}
	i := c.pendingIn(binary.LittleEndian.Uint64(b))
	if i < 0 {
		return -EAGAIN
	}
	info := c.takePending(i)
	if a[1] != 0 && c.B.MemWrite(a[1], info.Bytes(c.word(), c.User())) != nil {
		return -EFAULT
	}
	return int64(info.Signo)
}

// pendingIn is the index of the running thread's next pending signal in mask, blocked
// or not, or -1. As in Linux its own come before the process's, then the lowest number,
// then the oldest.
func (c *Context) pendingIn(mask uint64) int {
	best, tid := -1, c.tid()
	for i, p := range c.sig.pending {
		if p.tid != 0 && p.tid != tid || mask&sigBit(p.info.Signo) == 0 {
			continue
		}
		if best >= 0 {
			b := c.sig.pending[best]
			if own, was := p.tid != 0, b.tid != 0; own != was {
				if was {
					continue
				}
			} else if p.info.Signo >= b.info.Signo {
				continue
			}
		}
		best = i
	}
	return best
}

func (c *Context) takePending(i int) SigInfo {
	info := c.sig.pending[i].info
	c.sig.pending = append(c.sig.pending[:i:i], c.sig.pending[i+1:]...)
	return info
}

// ReadSigInfo is what Bytes wrote.
func ReadSigInfo(b []byte, word uint64) (s SigInfo) {
	le := binary.LittleEndian
	s.Signo, s.Code = int(int32(le.Uint32(b))), int32(le.Uint32(b[8:]))
	if s.Signo == SIGSYS && s.Code == 1 {
		s.Errno = int32(le.Uint32(b[4:]))
		if word == 4 {
			s.Addr, s.Call, s.Arch = uint64(le.Uint32(b[12:])), int32(le.Uint32(b[16:])), le.Uint32(b[20:])
		} else {
			s.Addr, s.Call, s.Arch = le.Uint64(b[16:]), int32(le.Uint32(b[24:])), le.Uint32(b[28:])
		}
		return s
	}
	fault := s.Code > 0 && (s.Signo == SIGILL || s.Signo == SIGTRAP || s.Signo == SIGBUS || s.Signo == SIGSEGV)
	switch {
	case word == 4 && fault:
		s.Addr = uint64(le.Uint32(b[12:]))
	case word == 4:
		s.Pid, s.Value = int(int32(le.Uint32(b[12:]))), uint64(le.Uint32(b[20:]))
	case fault:
		s.Addr = le.Uint64(b[16:])
	default:
		s.Pid, s.Value = int(int32(le.Uint32(b[16:]))), le.Uint64(b[24:])
	}
	return s
}

// Bytes is the siginfo_t, for longs of the given size, of one that a process of uid sent.
func (s SigInfo) Bytes(word uint64, uid uint32) []byte {
	b := make([]byte, 128)
	if s.Arch != 0 { // of a filter
		le := binary.LittleEndian
		le.PutUint32(b, uint32(s.Signo))
		le.PutUint32(b[4:], uint32(s.Errno))
		le.PutUint32(b[8:], uint32(s.Code))
		at := 16
		if word == 4 {
			at = 12
			le.PutUint32(b[at:], uint32(s.Addr))
		} else {
			le.PutUint64(b[at:], s.Addr)
		}
		le.PutUint32(b[at+int(word):], uint32(s.Call))
		le.PutUint32(b[at+int(word)+4:], s.Arch)
		return b
	}
	if word == 4 {
		// The fields start right after si_code, and a sigval has 4 bytes.
		le := binary.LittleEndian
		le.PutUint32(b, uint32(s.Signo))
		le.PutUint32(b[8:], uint32(s.Code))
		switch {
		case s.Pid != 0:
			le.PutUint32(b[12:], uint32(s.Pid))
			le.PutUint32(b[16:], uid)
			le.PutUint32(b[20:], uint32(s.Value))
		case s.Addr == 0 && (s.Value != 0 || s.Timer != 0):
			le.PutUint32(b[12:], uint32(s.Timer))
			le.PutUint32(b[20:], uint32(s.Value))
		default:
			le.PutUint32(b[12:], uint32(s.Addr))
		}
		return b
	}
	binary.LittleEndian.PutUint32(b, uint32(s.Signo))
	binary.LittleEndian.PutUint32(b[8:], uint32(s.Code))
	if s.Pid != 0 {
		binary.LittleEndian.PutUint32(b[16:], uint32(s.Pid))
		binary.LittleEndian.PutUint32(b[20:], uid)
		binary.LittleEndian.PutUint64(b[24:], s.Value)
	} else if s.Addr == 0 && (s.Value != 0 || s.Timer != 0) {
		binary.LittleEndian.PutUint32(b[16:], uint32(s.Timer))
		binary.LittleEndian.PutUint64(b[24:], s.Value)
	} else {
		binary.LittleEndian.PutUint64(b[16:], s.Addr)
	}
	return b
}

func sysSigaltstack(c *Context, a [6]uint64) int64 {
	old := c.AltStack()
	if a[1] != 0 {
		flags := uint64(0) // an int, in the space of a long
		switch sp, _ := c.B.RegRead(emu.RegSP); {
		case old.Size == 0:
			flags = ssDisable
		case sp-old.Base < old.Size:
			flags = ssOnStack
		}
		if err := c.putWords(a[1], old.Base, flags, old.Size); err != 0 {
			return err
		}
	}
	if a[0] == 0 {
		return 0
	}
	w, ok := c.words(a[0], 3)
	if !ok {
		return -EFAULT
	}
	if sp, _ := c.B.RegRead(emu.RegSP); old.Size != 0 && sp-old.Base < old.Size {
		return -EPERM // it is in use
	}
	s, least := AltStack{w[0], w[2]}, uint64(minStack)
	if c.Arm32 {
		least = 2048
	}
	switch flags := uint32(w[1]); {
	case flags&ssDisable != 0:
		s = AltStack{}
	case flags&^ssOnStack != 0:
		return -EINVAL
	case s.Size < least:
		return -ENOMEM
	}
	c.SetAltStack(c.tid(), s)
	return 0
}

// SetAltStack registers the alternate signal stack of a thread.
func (c *Context) SetAltStack(tid int, s AltStack) { set(&c.sig.stacks, tid, s) }

func validSignal(sig uint64) bool { return int32(sig) >= 0 && int32(sig) <= maxSig }

func sysKill(c *Context, a [6]uint64) int64 {
	if !validSignal(a[1]) {
		return -EINVAL
	}
	return c.signal(int(int32(a[0])), SigInfo{Signo: int(a[1]), Code: siUser, Pid: c.Pid})
}

func (c *Context) tkill(tid int, sig uint64) int64 {
	switch {
	case tid <= 0 || !validSignal(sig):
		return -EINVAL
	case tid != c.Pid && (c.HasThread == nil || !c.HasThread(tid)):
		if p := c.processOf(tid); p != nil { // the main thread of another
			if info := (SigInfo{Signo: int(sig), Code: siTkill, Pid: c.Pid}); sig != 0 && !p.ended {
				c.as(p, func() { c.raise(tid, info) })
			}
			return 0
		}
		return -ESRCH
	case sig != 0:
		c.raise(tid, SigInfo{Signo: int(sig), Code: siTkill, Pid: c.Pid})
	}
	return 0
}

func sysTkill(c *Context, a [6]uint64) int64 { return c.tkill(int(int32(a[0])), a[1]) }

func sysTgkill(c *Context, a [6]uint64) int64 {
	if tgid := int(int32(a[0])); tgid <= 0 {
		return -EINVAL
	} else if tgid != c.Pid && (tgid != int(int32(a[1])) || c.processOf(tgid) == nil) {
		return -ESRCH
	}
	return c.tkill(int(int32(a[1])), a[2])
}

// prctl options that read something back, or that a caller checks.
const (
	prSetPdeathsig  = 1
	prGetPdeathsig  = 2
	prGetDumpable   = 3
	prSetDumpable   = 4
	prGetKeepCaps   = 7
	prSetName       = 15
	prGetName       = 16
	prSetKeepCaps   = 8
	prGetTiming     = 13
	prSetTiming     = 14
	prGetSeccomp    = 21
	prSetSeccomp    = 22
	prCapRead       = 23
	prCapDrop       = 24
	prGetSecureBits = 27
	prSetSecureBits = 28
	prPerfOff       = 31
	prPerfOn        = 32
	prMemoryKill    = 33
	prGetMemoryKill = 34
	prSetMM         = 35
	prSetSubreaper  = 36
	prGetSubreaper  = 37
	prSetHugeOff    = 41
	prGetHugeOff    = 42
	prCapAmbient    = 47
	prSetTagged     = 55
	prGetTagged     = 56
	prSetFlusher    = 57
	prSetTimerSlack = 29
	prGetTimerSlack = 30
	prSetNoNewPriv  = 38
	prGetNoNewPriv  = 39
	prSetVMA        = 0x53564d41
	prSetPtracer    = 0x59616d61
	taskCommLen     = 16
)

func sysPrctl(c *Context, a [6]uint64) int64 {
	switch op := int32(a[0]); op {
	case prSetName:
		b := make([]byte, taskCommLen-1)
		n := 0
		for ; n < len(b); n++ {
			ch, err := c.B.MemRead(a[1]+uint64(n), 1)
			if err != nil {
				return -EFAULT
			}
			if ch[0] == 0 {
				break
			}
			b[n] = ch[0]
		}
		set(&c.names, c.tid(), string(b[:n]))
	case prGetName:
		b := make([]byte, taskCommLen)
		copy(b[:taskCommLen-1], c.ThreadName())
		if err := c.B.MemWrite(a[1], b); err != nil {
			return -EFAULT
		}
	case prGetDumpable:
		return int64(c.prctl[op])
	case prGetNoNewPriv, prGetHugeOff:
		if a[1]|a[2]|a[3]|a[4] != 0 {
			return -EINVAL
		}
		return int64(c.prctl[op])
	case prSetHugeOff:
		if a[2]|a[3]|a[4] != 0 {
			return -EINVAL
		}
		set(&c.prctl, prGetHugeOff, uint64(b2i(a[1] != 0)))
	case prSetDumpable, prSetNoNewPriv:
		if a[1] > 1 || op == prSetNoNewPriv && (a[1] != 1 || a[2]|a[3]|a[4] != 0) {
			return -EINVAL
		}
		get := int32(prGetDumpable)
		if op == prSetNoNewPriv {
			get = prGetNoNewPriv
		}
		set(&c.prctl, get, a[1])
	case prGetPdeathsig:
		if err := c.B.MemWrite(a[1], binary.LittleEndian.AppendUint32(nil, uint32(c.prctl[op]))); err != nil {
			return -EFAULT
		}
	case prSetPdeathsig:
		if !validSignal(a[1]) {
			return -EINVAL
		}
		set(&c.prctl, prGetPdeathsig, a[1])
	case prGetTimerSlack:
		return int64(c.timerSlack())
	case prSetTimerSlack:
		if a[1] == 0 || int64(a[1]) < 0 {
			a[1] = defaultSlack
			if own := c.prctl[slackAtStart]; own != 0 {
				a[1] = own
			}
		}
		set(&c.prctl, prGetTimerSlack, a[1])
	case prGetTiming, prPerfOff, prPerfOn:
	case prSetTiming:
		if a[1] != 0 {
			return -EINVAL
		}
	case prSetSeccomp:
		switch a[1] {
		case seccompStrict:
			return c.setStrict()
		case seccompFilter:
			return c.addFilter(a[2], 0)
		}
		return -EINVAL
	case prCapRead:
		if a[1] > lastCapability {
			return -EINVAL
		}
		return 0 // none is left to an application
	case prCapDrop, prSetSecureBits, prSetFlusher, prSetMM:
		return -EPERM
	case prGetSecureBits:
		if c.prctl[prGetKeepCaps] != 0 {
			return 1 << 4
		}
	case prCapAmbient:
		const isSet, raise, lower, clearAll = 1, 2, 3, 4
		switch {
		case a[1] == clearAll && a[2]|a[3]|a[4] == 0:
		case a[1] < isSet || a[1] > lower || a[3]|a[4] != 0 || a[2] > lastCapability:
			return -EINVAL
		case a[1] == raise:
			return -EPERM
		}
	case prGetMemoryKill:
		if a[1]|a[2]|a[3]|a[4] != 0 {
			return -EINVAL
		}
		if v, ok := c.prctl[op]; ok {
			return int64(v)
		}
		return 2 // PR_MCE_KILL_DEFAULT
	case prMemoryKill:
		if a[3]|a[4] != 0 || a[1] > 1 || a[1] == 0 && a[2] != 0 || a[2] > 2 {
			return -EINVAL
		}
		v := a[2]
		if a[1] == 0 {
			v = 2
		}
		set(&c.prctl, prGetMemoryKill, v)
	case prSetSubreaper:
		set(&c.prctl, prGetSubreaper, uint64(b2i(a[1] != 0)))
	case prGetSubreaper:
		if err := c.B.MemWrite(a[1], binary.LittleEndian.AppendUint32(nil, uint32(c.prctl[op]))); err != nil {
			return -EFAULT
		}
	case prSetTagged, prGetTagged:
		switch {
		case c.Arm32, op == prSetTagged && a[1]&^1 != 0, op == prGetTagged && a[1] != 0, a[2]|a[3]|a[4] != 0:
			return -EINVAL
		case op == prGetTagged:
			return int64(c.prctl[op])
		}
		set(&c.prctl, prGetTagged, a[1])
	case prSetKeepCaps:
		if a[1] > 1 {
			return -EINVAL
		}
		set(&c.prctl, prGetKeepCaps, a[1])
	case prGetSeccomp:
		return int64(c.mode())
	case prGetKeepCaps:
		if v, ok := c.prctl[op]; ok {
			return int64(v)
		}
		if c.Sandboxed {
			return 1 // as the zygote leaves it
		}
	case prSetVMA, prSetPtracer:
	default:
		return -EINVAL
	}
	return 0
}

const (
	defaultSlack   = 50000 // ns
	slackAtStart   = -1    // in Process.prctl: what a process began with
	lastCapability = 40
)

func (c *Context) timerSlack() uint64 {
	if v, ok := c.prctl[prGetTimerSlack]; ok {
		return v
	}
	return defaultSlack
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// SignalSets are the signals of a thread as /proc/<pid>/status shows them.
type SignalSets struct{ Pending, Shared, Blocked, Ignored, Caught uint64 }

// SignalSets returns those of a thread.
func (c *Context) SignalSets(tid int) (s SignalSets) {
	s.Blocked = c.sig.masks[tid]
	for sig, act := range c.sig.actions {
		switch {
		case act.Handled():
			s.Caught |= sigBit(sig)
		case act.Handler == sigIGN:
			s.Ignored |= sigBit(sig)
		}
	}
	for _, p := range c.sig.pending {
		switch p.tid {
		case tid:
			s.Pending |= sigBit(p.info.Signo)
		case 0:
			s.Shared |= sigBit(p.info.Signo)
		}
	}
	return s
}
