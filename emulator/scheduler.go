package emulator

import (
	"cmp"
	"context"
	"encoding/binary"
	"fmt"
	"slices"
	"time"

	"github.com/suelsilva/gonidbg/internal/emu"
	"github.com/suelsilva/gonidbg/internal/kernel"
)

// Cooperative thread scheduler: each pthread_create'd guest thread becomes a
// fiber with its own guest stack, isolated bionic TLS block (TPIDR_EL0 +
// pthread_internal_t), distinct kernel tid, and saved CPUContext.
//
// Fibers run in two situations: when the host calls RunThreads, and when the
// guest thread that is executing blocks (futex, pthread_join, sleep) and cannot
// be suspended itself. The main thread never can — the Go call that started it
// is waiting for its result — and neither can a fiber that is inside a nested
// guest call made by a host callback. Such a thread waits by running the others
// from inside its own syscall, see blockOn.
//
// Nothing here sleeps on the host, but for what comes through the network, if there is
// one (Config.Network). Sleeps and timeouts are ordered on a virtual
// clock (Emulator.schedNow) that jumps to the next deadline when no fiber is
// runnable, so a run is as fast as the guest code and reproducible.

const (
	fiberStackSize = 0x100000 // 1 MiB guest stack per fiber
	maxFiberStack  = 64 << 20
	fiberTLSSize   = tlsSize // slots, pthread_internal_t and the libraries' TLS
	fiberSliceCap  = 20000   // serviced syscalls per slice before preemption
	fiberSliceInsn = 2000000 // instructions per slice, on engines that can count them
	fiberMaxSlices = 80      // slices per fiber and RunThreads call (bounds daemon loops)
	schedMaxRounds = 100000  // safety bound on scheduler rounds
	maxStuckWaits  = 64      // waits nothing can end that one call gets away with
	maxSleepRounds = 5000    // while a thread that cannot be suspended sleeps
	maxSleepSpins  = 8       // slices that a thread which never waits may use of that
	altStackSize   = 0x8000  // the stack that libc gives each thread for its signals

	// sliceTime is how far the virtual clock moves per slice. It only has to be
	// positive: a wait with a timeout must end even while another fiber stays
	// runnable the whole time.
	sliceTime = 100 * time.Microsecond

	noTimeout = time.Duration(-1)
	// maxWait caps one sleep or timeout, so that adding them up cannot overflow
	// the virtual clock. Only the order of deadlines matters to the scheduler.
	maxWait = 24 * time.Hour
)

type fiberState int

const (
	fsRunnable fiberState = iota // fresh, or resumable now
	fsRunning                    // in a slice, or blocked further down the host stack
	fsWaiting                    // on a futex uaddr, until woken or (if timed) its deadline
	fsSleeping                   // until its deadline
	fsJoining                    // until the fiber it joins has finished
	fsPolling                    // until poll reports something, or (if timed) its deadline
	fsVfork                      // until the process it made goes its way
	fsDone                       // returned, exited or faulted
)

// Why a slice stopped before the thread finished.
const (
	yieldNone = iota
	yieldPreempt
	yieldFutexWait
	yieldSleep
	yieldJoin
	yieldPoll
	yieldVfork
	yieldTrace // stopped for a tracer (ptrace.go)
	yieldExit
)

// AArch64 syscall numbers intercepted by the scheduler.
const (
	sysNRexit           = 93
	sysNRfutex          = 98
	sysNRnanosleep      = 101
	sysNRclockNanosleep = 115
	sysNRschedYield     = 124

	timerAbstime = 1

	// Negated errno values as a syscall returns them.
	retEPERM     = ^uint64(1 - 1)
	retESRCH     = ^uint64(3 - 1)
	retEINTR     = ^uint64(4 - 1)
	retEAGAIN    = ^uint64(11 - 1)
	retEFAULT    = ^uint64(14 - 1)
	retEINVAL    = ^uint64(22 - 1)
	retEDEADLK   = ^uint64(35 - 1)
	retENOSYS    = ^uint64(38 - 1)
	retETIMEDOUT = ^uint64(110 - 1)
)

// fiber is one guest thread spawned via pthread_create.
type fiber struct {
	id       int
	tid      int
	routine  uint64    // start_routine
	arg      uint64    // its argument
	sp       uint64    // dedicated stack top
	stack    uint64    // base of the stack mapping (0 once released)
	tls      uint64    // its block (tls.go), 0 once released
	detached bool      // nobody will join it
	started  bool      // false until first run
	ctx      *savedCPU // saved full CPU context while suspended
	state    fiberState
	altStack uint64      // for signals, with SA_ONSTACK
	futex    futexWait   // fsWaiting
	call     callPoint   // fsWaiting, fsSleeping, fsPolling: the system call
	rem      uint64      // fsSleeping: where to say how long was left
	timed    bool        // fsWaiting, fsPolling: the wait has a deadline
	poll     func() bool // fsPolling: something is ready
	// interrupted reports whether what is ready is a signal (fsPolling).
	interrupted func() bool
	expires     time.Duration // fsPolling: when the call gives up (noTimeout: never)
	deadline    time.Duration // fsWaiting and fsPolling (timed), fsSleeping: on Emulator.schedNow's clock
	joining     *fiber        // fsJoining
	slices      int           // slices used in the current RunThreads call
	ret         uint64        // result for pthread_join, once state == fsDone
	jni         jniThread     // its pending exception and local references

	proc     *process
	bare     bool     // made by clone: what libc knows of it, if it does, is not from here
	clearTID uint64   // CLONE_CHILD_CLEARTID: what to clear when it ends, and wake
	vfork    *process // fsVfork
}

// savedCPU is a CPU context shared by a suspended fiber and the snapshots that
// captured it.
type savedCPU struct {
	emu.CPUContext
	refs int
}

func (c *savedCPU) retain() *savedCPU {
	if c != nil {
		c.refs++
	}
	return c
}

func (c *savedCPU) release() {
	if c == nil {
		return
	}
	if c.refs--; c.refs == 0 {
		_ = c.Free()
	}
}

// copyFibers returns an independent copy of a thread table; the CPU contexts,
// which nothing modifies, are shared.
func copyFibers(in []*fiber) []*fiber {
	if len(in) == 0 {
		return nil
	}
	copies := make(map[*fiber]*fiber, len(in))
	out := make([]*fiber, len(in))
	for i, f := range in {
		c := *f
		c.ctx.retain()
		c.jni.refs = f.jni.refs.clone()
		out[i], copies[f] = &c, &c
	}
	for _, f := range out {
		if f.joining != nil {
			if c := copies[f.joining]; c != nil {
				f.joining = c
			}
		}
	}
	return out
}

func releaseFibers(fs []*fiber) {
	for _, f := range fs {
		f.ctx.release()
		f.ctx = nil
	}
}

// ready reports whether f can run at virtual time now.
func (f *fiber) ready(now time.Duration) bool {
	switch f.state {
	case fsRunnable:
		return true
	case fsSleeping:
		return f.deadline <= now
	case fsWaiting:
		return f.timed && f.deadline <= now
	case fsJoining:
		return f.joining.state == fsDone
	case fsVfork:
		return f.vfork.over
	case fsPolling:
		return f.timed && f.deadline <= now || f.poll()
	}
	return false
}

// hasDeadline reports whether time alone will make f runnable.
func (f *fiber) hasDeadline() bool {
	return f.state == fsSleeping || (f.state == fsWaiting || f.state == fsPolling) && f.timed
}

// sliceState is the bookkeeping of the slice in progress. Slices nest — a
// thread blocked inside a nested call runs other threads — so it is saved and
// replaced as a unit.
type sliceState struct {
	fiber *fiber // nil: the main thread
	// depth is Emulator.callDepth while the thread's own code runs. Deeper means
	// inside a nested guest call, where the thread cannot be suspended.
	depth       int
	ops         int           // syscalls serviced
	yield       int           // why the slice stopped (yield*)
	futex       futexWait     // yieldFutexWait
	wait        time.Duration // yieldFutexWait (or noTimeout), yieldSleep
	rem         uint64        // yieldSleep
	call        callPoint     // of the system calls that a signal interrupts
	join        *fiber        // yieldJoin
	vfork       *process      // yieldVfork
	code        int           // yieldExit: what it was called with
	poll        func() bool   // yieldPoll
	interrupted func() bool   // yieldPoll
	retry       uint64        // yieldJoin, yieldPoll: PC of the call to repeat when resumed
}

// callPoint is a system call that waits, for when a signal interrupts it. It then fails
// with EINTR, or is made again after the handler: some calls always, others if the
// handler has SA_RESTART, and some never.
type callPoint struct {
	svc, after uint64 // the address of the call, and the next one
	x0         uint64 // its first argument
	restarts   bool
	always     bool
}

func (e *Emulator) callPoint(b emu.Backend, restarts bool) callPoint {
	after, _ := b.RegRead(emu.RegPC)
	x0, _ := b.RegRead(emu.RegX0)
	return callPoint{svc: e.svcAt(b), after: after, x0: x0, restarts: restarts}
}

// signalled reports whether a signal waits for f.
func (e *Emulator) signalled(f *fiber) bool {
	switch f.state {
	case fsWaiting, fsSleeping, fsJoining:
		return e.kctx.SignalReadyFor(f.tid)
	}
	return false
}

// canRun may leave the process of f in place.
func (e *Emulator) canRun(f *fiber) bool {
	if f.state == fsRunning || f.state == fsDone {
		return false
	}
	e.enter(f.proc)
	return !e.frozen(f) && (f.ready(e.schedNow) || e.signalled(f))
}

// frozen reports whether nothing but another process can make f go on.
func (e *Emulator) frozen(f *fiber) bool {
	if t := e.kctx.TraceeOf(f.tid); t != nil && t.Stopped {
		return true
	}
	return e.kctx.ProcessWith(e.pidOf(f.proc)).Stopped()
}

// back is what puts in place again the process, and the thread, that are there now.
func (e *Emulator) back() func() {
	p, tid := e.current(), e.kctx.Tid
	return func() {
		e.enter(p)
		e.kctx.Tid = tid
	}
}

// newFiber registers a pthread_create'd start routine as a runnable fiber with
// its own stack and isolated bionic TLS block. attr is a pthread_attr_t, or 0.
func (e *Emulator) newFiber(routine, arg, attr uint64) *fiber {
	e.nextFiberID++
	// pthread_attr_t: flags, stack_base, stack_size, guard_size, policy, priority. The
	// first is an int, in the space of a pointer.
	layout, ptr := &e.thread, e.abi.ptr
	at := make([]byte, layout.attrSize)
	if attr != 0 {
		if b, err := e.be.MemRead(attr, layout.attrSize); err == nil {
			copy(at, b)
		}
	} else {
		copy(at[3*ptr:], e.abi.appendPointer(nil, 0x1000))
	}
	size, base := uint64(fiberStackSize), e.abi.pointer(at[ptr:])
	given := base != 0 // by the program, which also frees it
	if want := (e.abi.pointer(at[2*ptr:]) + 0xfff) &^ 0xfff; given {
		size = e.abi.pointer(at[2*ptr:])
	} else {
		if want > size {
			size = min(want, maxFiberStack)
		}
		base = e.Alloc(size, emu.ProtRead|emu.ProtWrite)
	}
	tls := e.Alloc(fiberTLSSize, emu.ProtRead|emu.ProtWrite)
	tid := e.firstPid() + e.nextFiberID
	e.initThread(tls, tid)
	copy(at[ptr:], e.abi.appendPointer(e.abi.appendPointer(nil, base), size)) // pthread_getattr_np reports these
	_ = e.be.MemWrite(tls+layout.attr, at)
	if layout.stackTop != 0 {
		e.putPtr(tls+layout.stackTop, base+size)
	}
	e.kctx.StartThread(tid)
	altStack := e.Alloc(altStackSize, emu.ProtRead|emu.ProtWrite)
	e.kctx.SetAltStack(tid, kernel.AltStack{Base: altStack, Size: altStackSize})
	for _, m := range e.modules {
		e.initTLS(m, tls)
	}

	f := &fiber{
		id:       e.nextFiberID,
		tid:      tid,
		routine:  routine,
		arg:      arg,
		sp:       (base+size)&^15 - 0x200, // headroom
		stack:    base,
		altStack: altStack,
		tls:      tls,
		detached: binary.LittleEndian.Uint32(at)&1 != 0,
		state:    fsRunnable,
		proc:     e.current(),
	}
	if given {
		f.stack = 0
	}
	e.fibers = append(e.fibers, f)
	e.listThread(f.handle())
	return f
}

// afterStartRoutine finds where libc's __pthread_start goes on when the start
// routine returns: it passes the result to pthread_exit. Without the symbol,
// pthread_exit itself does, or else the sentinel, which skips the destructors.
func (e *Emulator) afterStartRoutine(libc *Module) uint64 {
	for _, s := range libc.Img.AddrSyms {
		if s.Name != "_ZL15__pthread_startPv" {
			continue
		}
		addr := libc.Base + s.Offset
		if s.Thumb {
			addr |= 1
		}
		if at := e.afterCall(addr, s.Size); at != 0 {
			return at
		}
	}
	if exit, ok := e.syms["pthread_exit"]; ok {
		return exit
	}
	return sentinel
}

// handle is the thread's pthread_t: as in bionic, its pthread_internal_t, which
// pthread_self returns and libc's functions look into.
func (f *fiber) handle() uint64 { return f.tls }

// Libc's list of threads, linked through next and prev at the start of each
// pthread_internal_t. raise, pthread_kill and whatever else takes a pthread_t
// look it up there. Its head is a local symbol: with a stripped libc there is no
// list, and those functions fail.
func (e *Emulator) listThread(t uint64) {
	if e.threadList == 0 {
		return
	}
	prev := e.abi.ptr // the offset of that field
	next, _ := e.ReadPointer(e.threadList)
	e.putPtr(t, next)
	e.putPtr(t+prev, 0)
	if next != 0 {
		e.putPtr(next+prev, t)
	}
	e.putPtr(e.threadList, t)
}

func (e *Emulator) unlistThread(t uint64) {
	if e.threadList == 0 {
		return
	}
	next, _ := e.ReadPointer(t)
	prev, _ := e.ReadPointer(t + e.abi.ptr)
	if next != 0 {
		e.putPtr(next+e.abi.ptr, prev)
	}
	if prev != 0 {
		e.putPtr(prev, next)
	} else if head, _ := e.ReadPointer(e.threadList); head == t {
		e.putPtr(e.threadList, next)
	}
}

// PendingThreads reports how many fibers are not yet finished.
func (e *Emulator) PendingThreads() int {
	n := 0
	for _, f := range e.fibers {
		if f.state != fsDone {
			n++
		}
	}
	return n
}

// RunThreads runs all spawned guest threads cooperatively until none can make
// progress, or every one still going has used its share of slices for this call
// (a daemon loop would otherwise never let it return; the next RunThreads
// resumes it). The main thread's full CPU state is saved and restored around
// the run. Returns the number of slices executed.
//
// Like a guest call it is bounded by Config.CallTimeout and, on a Pool worker,
// by the context the worker was acquired with. Threads that were interrupted
// stay suspended and can be resumed.
//
// Calling it is not needed for a thread the main thread waits for: blocking in
// pthread_join, on a futex (mutex, condition variable, semaphore) or in a sleep
// lets the other threads run.
func (e *Emulator) RunThreads() (int, error) { return e.RunThreadsContext(e.leaseCtx) }

// RunThreadsContext is RunThreads bounded by ctx.
func (e *Emulator) RunThreadsContext(ctx context.Context) (ran int, err error) {
	if e.closed() {
		return 0, errClosed
	}
	runnable := false
	back := e.back()
	for _, f := range e.fibers {
		f.slices = 0
		runnable = runnable || e.canRun(f) || f.hasDeadline()
	}
	back()
	if !runnable {
		return 0, nil
	}
	if e.callDepth == 0 {
		disarm, armErr := e.armWatchdog(ctx)
		if armErr != nil {
			return 0, fmt.Errorf("run threads: %w", armErr)
		}
		if disarm != nil {
			defer func() {
				if cause := disarm(); cause != nil && err != nil {
					err = fmt.Errorf("run threads: %w", cause)
				}
			}()
		}
	}
	_, ran, err = e.runFibers(schedOpts{timeout: noTimeout, budget: fiberMaxSlices, rounds: schedMaxRounds})
	if e.callDepth > 0 && e.interrupted() != nil {
		_ = e.be.Stop() // called from a hook: the runs above consumed the request
	}
	return ran, err
}

// schedOpts says when runFibers returns, besides when nothing is left to run.
type schedOpts struct {
	ready   func() bool   // as soon as this reports true (nil: never)
	timeout time.Duration // after this much virtual time (noTimeout: never)
	budget  int           // slices each fiber may use (0: any number)
	rounds  int           // passes over the thread table
	spins   int           // slices that ended with the thread still busy (0: any number)
}

type schedResult int

const (
	schedReady     schedResult = iota // opts.ready reported true
	schedTimedOut                     // opts.timeout elapsed
	schedIdle                         // no fiber can run, now or at a later time
	schedExhausted                    // opts.rounds or opts.spins used up
	schedAborted                      // the guest exited or the call was interrupted (err says which)
)

// pausedThread is one that cannot leave the CPU and has others run on top of it.
type pausedThread struct {
	tid int
	ctx *savedCPU
}

// runFibers runs guest threads on behalf of the one that is executing, whose
// CPU state it saves and restores.
func (e *Emulator) runFibers(o schedOpts) (res schedResult, ran int, err error) {
	self, err := e.be.SaveContext()
	if err != nil {
		return schedAborted, 0, fmt.Errorf("scheduler: save context: %w", err)
	}
	// Raised so that a guest call made by a host callback inside a slice is
	// recognised as nested even when this was called from the top level.
	e.callDepth++
	back := e.back()
	if e.callDepth == 1 && e.slice.fiber == nil { // nobody called the main thread
		e.mainAway = self
		defer func() { e.mainAway = nil }()
	}
	held := &pausedThread{e.kctx.ThreadID(), &savedCPU{self, 2}} // one of them is for here
	e.paused = append(e.paused, held)
	ready := o.ready
	if ready != nil && len(e.processes) > 0 {
		ready = func() bool { back(); return o.ready() }
	}
	defer func() {
		e.callDepth--
		back()
		e.paused = e.paused[:len(e.paused)-1]
		_ = e.be.RestoreContext(held.ctx.CPUContext)
		if held.ctx.CPUContext != self { // a debugger changed it
			held.ctx.release()
		}
		_ = self.Free()
	}()

	start := e.schedNow
	expired := func() bool { return o.timeout >= 0 && e.schedNow-start >= o.timeout }
	spins := 0
	quiet := time.Duration(0) // since something came from outside
	for round := 0; round < o.rounds; round++ {
		progressed := false
		for _, f := range slices.Clone(e.fibers) { // slices create and forget fibers
			if ready != nil && ready() {
				return schedReady, ran, nil
			}
			if !e.canRun(f) || (o.budget > 0 && f.slices >= o.budget) {
				continue
			}
			err := e.runFiberSlice(f)
			e.schedNow += sliceTime
			e.ranFor += sliceTime
			ran++
			progressed = true
			if err != nil {
				return schedAborted, ran, err
			}
			if cause := e.interrupted(); cause != nil {
				return schedAborted, ran, cause
			}
			if f.state == fsRunnable && o.spins > 0 {
				if spins++; spins >= o.spins {
					return schedExhausted, ran, nil
				}
			}
		}
		if ready != nil && ready() {
			return schedReady, ran, nil
		}
		if expired() {
			e.advance(0)
			return schedTimedOut, ran, nil
		}
		if progressed {
			continue
		}
		outside := e.kctx.Outside()
		if !outside && e.kctx.News() {
			continue // the last of them ended after everybody looked
		}
		next, ok := e.nextDeadline(o)
		if outside {
			// A connection goes on meanwhile, in real time.
			d := e.kctx.Patience() - quiet
			for _, until := range []struct {
				at time.Duration
				ok bool
			}{{next, ok}, {start + o.timeout, o.timeout >= 0}} {
				if until.ok {
					d = min(d, until.at-e.schedNow)
				}
			}
			if d > 0 {
				took, news := e.kctx.AwaitOutside(d, func() bool { return e.interrupted() != nil })
				e.waited += took
				e.advance(took)
				if cause := e.interrupted(); cause != nil {
					return schedAborted, ran, cause
				}
				if quiet += took; news {
					quiet = 0
					for _, f := range e.fibers {
						f.slices = max(0, f.slices-1) // it is not a loop that does nothing
					}
				}
				continue
			}
		}
		// Everyone is waiting: skip to the next deadline.
		if o.timeout >= 0 && (!ok || next > start+o.timeout) {
			e.advance(start + o.timeout - e.schedNow)
			return schedTimedOut, ran, nil
		}
		if !ok {
			return schedIdle, ran, nil
		}
		e.advance(next - e.schedNow)
	}
	return schedExhausted, ran, nil
}

// nextDeadline returns the earliest time a sleeping or timed-waiting fiber with
// slices left becomes runnable, or a timer that somebody may be waiting for goes off.
func (e *Emulator) nextDeadline(o schedOpts) (at time.Duration, ok bool) {
	timers := o.ready != nil
	for _, f := range e.fibers {
		if f.state == fsDone || o.budget > 0 && f.slices >= o.budget {
			continue
		}
		timers = true
		if !f.hasDeadline() || e.frozen(f) {
			continue
		}
		if !ok || f.deadline < at {
			at, ok = f.deadline, true
		}
	}
	if timers {
		soon := func() {
			if d := e.kctx.NextTimer(); d >= 0 && (!ok || e.schedNow+d < at) {
				at, ok = e.schedNow+d, true
			}
		}
		soon()
		if len(e.processes) > 0 {
			defer e.back()()
			for _, p := range append([]*process{e.first()}, e.processes...) {
				e.enter(p)
				soon()
			}
		}
	}
	return at, ok
}

// finishFiber marks f done and gives back its stack. Without this every
// pthread_create on a long-lived emulator kept 1 MiB of guest address space for
// good. The TLS block stays, because its address is the pthread_t, until the
// thread is joined.
func (e *Emulator) finishFiber(f *fiber) {
	e.dropDebug(f.tid)
	f.state = fsDone
	f.ctx.release()
	f.ctx = nil
	for r := range f.jni.refs.live {
		e.vm.Release(r)
	}
	f.jni = jniThread{}
	if f.clearTID != 0 {
		if e.be.MemWrite(f.clearTID, make([]byte, 4)) == nil {
			e.wakeFutex(f.clearTID, 1, anyBit)
		}
	}
	for _, stack := range []*uint64{&f.stack, &f.altStack} {
		if *stack != 0 {
			e.Free(*stack)
			*stack = 0
		}
	}
	e.kctx.EndThread(f.tid, e.slice.code)
	if f.detached {
		e.forgetFiber(f)
	}
}

// forgetFiber drops a finished fiber once it has been joined, or if it is
// detached.
func (e *Emulator) forgetFiber(f *fiber) {
	if f.tls != 0 {
		e.unlistThread(f.handle())
		e.Free(f.tls)
		f.tls = 0
	}
	if i := slices.Index(e.fibers, f); i >= 0 {
		e.fibers = slices.Delete(e.fibers, i, i+1)
	}
}

func (e *Emulator) fiberByHandle(h uint64) *fiber {
	for _, f := range e.fibers {
		if f.tls != 0 && f.handle() == h && f.proc == e.current() {
			return f
		}
	}
	return nil
}

// loadFiber puts f's registers on the CPU and returns the PC to run from.
func (e *Emulator) loadFiber(f *fiber) (pc uint64, err error) {
	if !f.started {
		if err := e.be.RegWrite(emu.RegSP, f.sp); err != nil {
			return 0, err
		}
		_ = e.be.RegWrite(emu.RegTPIDR_EL0, f.tls+e.thread.slots)
		_ = e.be.RegWrite(emu.RegX0, f.arg)
		// Returning from the start routine is calling pthread_exit, which runs the
		// destructors of thread-local data.
		_ = e.be.RegWrite(emu.RegLR, e.threadExit)
		f.started = true
		return f.routine, nil
	}
	err = e.be.RestoreContext(f.ctx.CPUContext)
	f.ctx.release()
	f.ctx = nil
	if err != nil {
		return 0, err
	}
	// Why it goes on: its deadline passed, what it waited for came (a wake would have
	// made a waiter runnable), or a signal.
	switch {
	case f.state == fsWaiting && f.timed && f.deadline <= e.schedNow:
		_ = e.be.RegWrite(emu.RegX0, retETIMEDOUT)
	case f.state == fsWaiting, f.state == fsSleeping && f.deadline > e.schedNow, f.state == fsPolling && f.interrupted():
		_ = e.be.RegWrite(emu.RegX0, retEINTR)
		_ = e.be.RegWrite(emu.RegPC, f.call.after)
		if f.state == fsSleeping {
			e.putSpec(f.rem, f.deadline-e.schedNow)
		}
		f.poll = nil
		call := f.call
		e.restart = &call
	}
	return e.be.RegRead(emu.RegPC)
}

// startSlice runs guest code from pc, for a bounded number of instructions on
// engines that can count them. expired reports that the bound ended the run.
func (e *Emulator) startSlice(pc uint64) (expired bool, err error) {
	return e.run(pc, func(pc uint64) (bool, error) {
		if sr, ok := e.be.(emu.SliceRunner); ok {
			return sr.StartSlice(pc, sentinel, fiberSliceInsn)
		}
		return false, e.be.Start(pc, sentinel)
	})
}

// runFiberSlice runs f until it finishes, blocks, or is preempted. A fault ends
// the thread, not the process; the returned error means the process is over.
func (e *Emulator) runFiberSlice(f *fiber) error {
	outer, outerTid := e.slice, e.kctx.Tid
	outerSC, outerSched, outerNote, outerRestart := e.scCount, e.schedOps, e.stopNote, e.restart
	e.restart = nil
	defer func() {
		e.slice, e.kctx.Tid = outer, outerTid
		e.scCount, e.schedOps, e.stopNote, e.restart = outerSC, outerSched, outerNote, outerRestart
	}()
	e.enter(f.proc)
	e.slice = sliceState{fiber: f, depth: e.callDepth}
	e.kctx.Tid = f.tid
	e.scCount, e.schedOps, e.stopNote = 0, 0, ""

	lost := func(what string, err error) error {
		e.logf("[sched] thread %d: %s: %v", f.id, what, err)
		if f.proc.child {
			e.kctx.Kill(cmp.Or(e.fatal, kernel.SIGKILL))
			e.endProcess()
			return nil
		}
		e.finishFiber(f)
		return nil
	}
	pc, err := e.loadFiber(f)
	if err != nil {
		return lost("cannot resume", err)
	}
	f.state, e.fatal = fsRunning, 0
	expired, err := e.startSlice(pc)
	if err != nil {
		return lost("fault", err)
	}
	if e.slice.yield == yieldExit {
		if !f.bare {
			f.ret, _ = e.ReadPointer(f.tls + e.thread.result)
		}
		code := e.slice.code
		e.finishFiber(f)
		if f.proc.child && len(e.threadsOf(f.proc)) == 0 {
			e.kctx.ExitCode = code
		}
		e.endsIfChild()
		return nil
	}
	if exited, code := e.GuestExited(); exited {
		if e.endsIfChild() {
			return nil
		}
		e.finishFiber(f)
		return fmt.Errorf("guest exit_group(%d) in fiber %d", code, f.id)
	}
	if pc, _ := e.be.RegRead(emu.RegPC); pc == sentinel {
		f.ret, _ = e.be.RegRead(emu.RegX0)
		e.finishFiber(f)
		if e.endsIfChild() {
			e.logf("[process] it came back to where it was called from, which only the first process can")
		}
		return nil
	}
	if e.stopNote != "" { // a trap instruction; resuming would only hit it again
		return lost("stopped", fmt.Errorf("%s", e.stopNote))
	}

	if e.slice.yield == yieldJoin || e.slice.yield == yieldPoll {
		_ = e.be.RegWrite(emu.RegPC, e.slice.retry)
	}
	ctx, err := e.be.SaveContext()
	if err != nil {
		return lost("cannot suspend", err)
	}
	f.ctx = &savedCPU{ctx, 1}
	if !expired {
		// Running out of instructions is not counted: a long computation has to
		// be allowed to finish, however many slices it takes.
		f.slices++
	}
	f.call = e.slice.call
	switch s := &e.slice; s.yield {
	case yieldFutexWait:
		f.state, f.futex, f.timed = fsWaiting, s.futex, s.wait >= 0
		f.deadline = e.schedNow + s.wait
	case yieldSleep:
		f.state, f.deadline, f.rem = fsSleeping, e.schedNow+s.wait, s.rem
	case yieldJoin:
		f.state, f.joining = fsJoining, s.join
	case yieldVfork:
		f.state, f.vfork = fsVfork, s.vfork
	case yieldPoll:
		f.timed, f.deadline = s.wait >= 0, e.schedNow+s.wait // to look again; expires is the end
		f.state, f.poll, f.interrupted = fsPolling, s.poll, s.interrupted
	default:
		f.state = fsRunnable
	}
	return nil
}

// canSuspend reports whether the executing guest thread can be stopped here and
// resumed later. See the comment at the top of the file.
func (e *Emulator) canSuspend() bool {
	return e.slice.fiber != nil && e.callDepth == e.slice.depth
}

// suspend ends the current slice for reason. Only valid if canSuspend.
func (e *Emulator) suspend(b emu.Backend, reason int) {
	e.slice.yield = reason
	_ = b.Stop()
}

// blockOn makes a thread that cannot be suspended wait for ready by running the
// other threads. On schedAborted and schedExhausted it has asked the engine to
// stop, and the caller must return to it without touching guest state.
func (e *Emulator) blockOn(b emu.Backend, what string, timeout time.Duration, ready func() bool) schedResult {
	res, _, err := e.runFibers(schedOpts{ready: ready, timeout: timeout, rounds: schedMaxRounds})
	switch res {
	case schedAborted:
		if e.interrupted() == nil && !e.kctx.Exited {
			e.stopNote = err.Error()
		}
		_ = b.Stop()
	case schedExhausted:
		e.stopNote = fmt.Sprintf("blocked %s; the other threads ran for %d rounds without ending the wait", what, schedMaxRounds)
		e.logf("[sched] %s — stopping", e.stopNote)
		_ = b.Stop()
	}
	return res
}

// yield lets every other thread that can run have a slice, when the running one cannot be
// suspended.
func (e *Emulator) yield(b emu.Backend) {
	e.advance(0)
	back := e.back()
	others := slices.ContainsFunc(e.fibers, e.canRun)
	if back(); others {
		e.runOthers(b, schedOpts{timeout: noTimeout, rounds: 1})
	}
}

// runOthers is runFibers for a thread that goes on afterwards.
func (e *Emulator) runOthers(b emu.Backend, o schedOpts) schedResult {
	res, _, err := e.runFibers(o)
	if res == schedAborted {
		if e.interrupted() == nil && !e.kctx.Exited {
			e.stopNote = err.Error()
		}
		_ = b.Stop()
	}
	return res
}

// sleep services nanosleep and clock_nanosleep.
func (e *Emulator) sleep(b emu.Backend, req, rem uint64, clock int32, absolute bool) {
	fail := func(ret uint64) { _ = b.RegWrite(emu.RegX0, ret) }
	if _, known := e.kctx.Clock(clock); !known {
		fail(retEINVAL)
		return
	}
	d, ok := e.timespec(req)
	if !ok {
		if _, err := e.be.MemRead(req, 1); err != nil {
			fail(retEFAULT)
		} else {
			fail(retEINVAL)
		}
		return
	}
	if absolute {
		d, rem = e.untilGuestTime(clock, d), 0
	}
	d = min(d, maxWait)
	call := e.callPoint(b, false)
	_ = b.RegWrite(emu.RegX0, 0)
	if e.canSuspend() {
		e.slice.wait, e.slice.rem, e.slice.call = d, rem, call
		e.suspend(b, yieldSleep)
		return
	}
	// Nothing can happen meanwhile, nearly always.
	if len(e.fibers) == 0 && e.kctx.NextTimer() < 0 && !e.kctx.Outside() {
		e.advance(d)
		return
	}
	start, tid := e.schedNow, e.kctx.ThreadID()
	switch e.runOthers(b, schedOpts{ready: func() bool { return e.kctx.SignalReadyFor(tid) }, timeout: d, rounds: maxSleepRounds, spins: maxSleepSpins}) {
	case schedReady:
		if left := d - (e.schedNow - start); left > 0 {
			e.putSpec(rem, left)
			fail(retEINTR)
		}
	case schedExhausted: // the others would go on for much longer than is worth it
		e.advance(max(0, d-(e.schedNow-start)))
	}
}

// putSpec writes a struct timespec, if there is where.
func (e *Emulator) putSpec(at uint64, d time.Duration) {
	if at != 0 {
		_ = e.be.MemWrite(at, e.abi.appendPointer(e.abi.appendPointer(nil, uint64(d/time.Second)), uint64(d%time.Second)))
	}
}

// timespec reads a struct timespec. ok is false for a null, unreadable or
// invalid one.
func (e *Emulator) timespec(addr uint64) (d time.Duration, ok bool) {
	if addr == 0 {
		return 0, false
	}
	raw, err := e.be.MemRead(addr, 2*e.abi.ptr) // two longs
	if err != nil {
		return 0, false
	}
	sec, nsec := e.abi.long(raw), e.abi.long(raw[e.abi.ptr:])
	if sec < 0 || nsec < 0 || nsec >= int64(time.Second) {
		return 0, false
	}
	const maxSec = int64(1<<62) / int64(time.Second) // stay clear of overflow
	return time.Duration(min(sec, maxSec))*time.Second + time.Duration(nsec), true
}

// untilGuestTime converts an absolute guest clock reading to a duration from now.
func (e *Emulator) untilGuestTime(clock int32, abs time.Duration) time.Duration {
	now, _ := e.kctx.Clock(clock)
	return max(0, abs-now)
}

// handleWait services the calls that wait for a file, a timer or a signal (see
// kernel.WaitFor). It returns false once there is an answer, or no more time, and
// leaves giving it to the kernel layer.
func (e *Emulator) handleWait(b emu.Backend, num uint64, a [6]uint64) bool {
	w, blocks := e.kctx.WaitFor(num, a)
	var f *fiber
	if e.canSuspend() {
		f = e.slice.fiber
	}
	// settled ends the wait if it is over.
	settled := func() (over, handled bool) {
		state := kernel.WaitReady
		if blocks {
			state = w.State()
		}
		if state == kernel.WaitMore {
			return false, false
		}
		if f != nil {
			f.poll = nil
		}
		e.stuckWaits = 0
		if state == kernel.WaitInterrupted {
			call := e.callPoint(b, w.Restarts)
			e.restart = &call
			_ = b.RegWrite(emu.RegX0, retEINTR)
			return true, true
		}
		return true, false
	}
	if over, handled := settled(); over {
		return handled
	}
	expires := noTimeout
	switch {
	case f != nil && f.poll != nil: // the call is being repeated
		expires = f.expires
	case w.Timeout >= 0:
		expires = e.schedNow + min(w.Timeout, maxWait)
	}
	// left is how long to wait before looking again.
	left := func() time.Duration {
		d := noTimeout
		if expires != noTimeout {
			d = max(0, expires-e.schedNow)
		}
		if t := w.NextTimer(); t >= 0 && (d == noTimeout || t < d) {
			d = t
		}
		return d
	}
	look := func() bool { return w.State() != kernel.WaitMore }
	if f != nil {
		if expires != noTimeout && expires <= e.schedNow {
			f.poll = nil
			return false
		}
		f.expires = expires
		e.slice.poll, e.slice.wait, e.slice.retry = look, left(), e.svcAt(b)
		e.slice.interrupted = func() bool { return w.State() == kernel.WaitInterrupted }
		e.slice.call = e.callPoint(b, w.Restarts)
		e.suspend(b, yieldPoll)
		return true
	}
	for {
		switch e.blockOn(b, "in "+kernel.Name(num), left(), look) {
		case schedReady, schedTimedOut:
			if over, handled := settled(); over {
				return handled
			}
			if expires != noTimeout && expires <= e.schedNow {
				return false
			}
		case schedIdle:
			// Nobody is left to make it ready: on a device it would hang. As
			// futexWait does, get past it a few times.
			if e.stuckWaits++; e.stuckWaits < maxStuckWaits {
				e.kctx.EndWait()
				_ = b.RegWrite(emu.RegX0, retEINTR)
				return true
			}
			e.stopNote = "deadlock: blocked in " + kernel.Name(num) + " and no other thread can run"
			_ = b.Stop()
			return true
		default:
			return true
		}
	}
}

// advance moves virtual time, and with it a pinned guest clock. The time that
// slices take is only added here: while nobody waits for time to pass, a pinned
// clock stands still.
func (e *Emulator) advance(d time.Duration) {
	e.schedNow += d
	e.kctx.AdvanceClock(d + e.ranFor)
	e.ranFor = 0
}

func isSchedSyscall(num uint64) bool {
	switch num {
	case kernel.SYS_clone, sysNRexit, sysNRfutex, sysNRnanosleep, sysNRclockNanosleep, sysNRschedYield:
		return true
	}
	return num == kernel.SYS_ptrace || isWaitSyscall(num)
}

func isWaitSyscall(num uint64) bool {
	switch num {
	case kernel.SYS_ppoll, kernel.SYS_pselect6, kernel.SYS_epoll_pwait, kernel.SYS_read, kernel.SYS_readv, kernel.SYS_recvfrom,
		kernel.SYS_recvmsg, kernel.SYS_recvmmsg, kernel.SYS_connect, kernel.SYS_accept, kernel.SYS_accept4, kernel.SYS_write, kernel.SYS_writev,
		kernel.SYS_wait4, kernel.SYS_waitid, kernel.SYS_sendto, kernel.SYS_sendmsg, kernel.SYS_sendmmsg, kernel.SYS_rt_sigtimedwait, kernel.SYS_rt_sigsuspend, kernel.SYS_splice, kernel.SYS_tee,
		kernel.SYS_flock, kernel.SYS_fcntl, kernel.SYS_ioctl, kernel.ARM32fcntl64, kernel.ARM32sigsuspend:
		return true
	}
	return false
}

// handleSchedSyscall services the syscalls that block, wake or end a thread. It
// returns false to leave the call to the kernel layer.
func (e *Emulator) handleSchedSyscall(b emu.Backend, num uint64, args [6]uint64) bool {
	if isWaitSyscall(num) {
		return e.handleWait(b, num, args)
	}
	arg := func(i int) uint64 { return args[i] }
	switch num {
	case sysNRexit:
		// exit ends one thread (pthread_exit gets here), exit_group the process.
		// On the main thread the two are the same to us: nothing is left to
		// return to the caller.
		if !e.canSuspend() {
			return false
		}
		e.slice.code = int(arg(0) & 0xff)
		e.suspend(b, yieldExit)
	case sysNRfutex:
		if ret, ok := e.futex(b, args); ok {
			_ = b.RegWrite(emu.RegX0, ret)
		}
	case kernel.SYS_ptrace:
		if e.spaces() == nil {
			return false
		}
		ret := e.ptrace(b, args[0], args[1], args[2], args[3])
		e.kctx.LogCall(num, args, int64(ret))
		_ = b.RegWrite(emu.RegX0, ret)
	case kernel.SYS_clone:
		e.clone(b, args[0], args[1], args[2], args[3], args[4])
	case sysNRschedYield:
		_ = b.RegWrite(emu.RegX0, 0)
		if e.canSuspend() {
			e.slice.wait, e.slice.rem = 0, 0
			e.suspend(b, yieldSleep)
		} else {
			e.yield(b)
		}
	case sysNRnanosleep:
		e.sleep(b, arg(0), arg(1), 0, false)
	case sysNRclockNanosleep:
		e.sleep(b, arg(2), arg(3), int32(arg(0)), arg(1)&timerAbstime != 0)
	default:
		return false
	}
	return true
}
