package emulator

import (
	"context"
	"encoding/binary"
	"fmt"
	"slices"
	"time"

	"github.com/sisi0318/gonidbg/internal/emu"
	"github.com/sisi0318/gonidbg/internal/kernel"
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
// Nothing here sleeps on the host. Sleeps and timeouts are ordered on a virtual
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

	// sliceTime is how far the virtual clock moves per slice. It only has to be
	// positive: a wait with a timeout must end even while another fiber stays
	// runnable the whole time.
	sliceTime = 100 * time.Microsecond

	// Offsets in bionic's pthread_internal_t (sdk23, LP64).
	pthreadTidOff    = 0x10
	pthreadAttrOff   = 0x18 // pthread_attr_t: flags, stack_base, stack_size, guard_size, ...
	pthreadAttrSize  = 56
	pthreadReturnOff = 0x70 // return_value, stored by pthread_exit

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
	yieldExit
)

// AArch64 syscall numbers & futex operations intercepted by the scheduler.
const (
	sysNRexit           = 93
	sysNRfutex          = 98
	sysNRnanosleep      = 101
	sysNRclockNanosleep = 115
	sysNRschedYield     = 124

	futexOpWait        = 0
	futexOpWake        = 1
	futexOpRequeue     = 3
	futexOpCmpRequeue  = 4
	futexOpWakeOp      = 5
	futexOpWaitBitset  = 9
	futexOpWakeBitset  = 10
	futexClockRealtime = 256

	timerAbstime = 1

	// Negated errno values as a syscall returns them.
	retEINTR     = ^uint64(4 - 1)
	retEAGAIN    = ^uint64(11 - 1)
	retEFAULT    = ^uint64(14 - 1)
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
	waitAddr uint64        // fsWaiting: futex uaddr
	timed    bool          // fsWaiting, fsPolling: the wait has a deadline
	poll     func() bool   // fsPolling: something is ready
	expires  time.Duration // fsPolling: when the call gives up (noTimeout: never)
	deadline time.Duration // fsWaiting and fsPolling (timed), fsSleeping: on Emulator.schedNow's clock
	joining  *fiber        // fsJoining
	slices   int           // slices used in the current RunThreads call
	ret      uint64        // result for pthread_join, once state == fsDone
	jni      jniThread     // its pending exception and local references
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
	depth int
	ops   int // syscalls serviced
	yield int // why the slice stopped (yield*)
	addr  uint64
	wait  time.Duration // yieldFutexWait (or noTimeout), yieldSleep
	join  *fiber        // yieldJoin
	poll  func() bool   // yieldPoll
	retry uint64        // yieldJoin, yieldPoll: PC of the call to repeat when resumed
}

// hostWaiter is a thread waiting on a futex without being suspended (blockOn).
type hostWaiter struct {
	addr  uint64
	woken bool
}

// newFiber registers a pthread_create'd start routine as a runnable fiber with
// its own stack and isolated bionic TLS block. attr is a pthread_attr_t, or 0.
func (e *Emulator) newFiber(routine, arg, attr uint64) *fiber {
	e.nextFiberID++
	at := make([]byte, pthreadAttrSize)
	if attr != 0 {
		if b, err := e.be.MemRead(attr, pthreadAttrSize); err == nil {
			copy(at, b)
		}
	}
	le := binary.LittleEndian
	size := uint64(fiberStackSize)
	if want := (le.Uint64(at[16:]) + 0xfff) &^ 0xfff; want > size {
		size = min(want, maxFiberStack)
	}
	base := e.Alloc(size, emu.ProtRead|emu.ProtWrite)
	tls := e.Alloc(fiberTLSSize, emu.ProtRead|emu.ProtWrite)
	tid := e.kctx.Pid + e.nextFiberID
	e.initThread(tls, tid)
	le.PutUint64(at[8:], base) // pthread_getattr_np reports these
	le.PutUint64(at[16:], size)
	_ = e.be.MemWrite(tls+pthreadAttrOff, at)
	e.kctx.InheritSigMask(tid)
	for _, m := range e.modules {
		e.initTLS(m, tls)
	}

	f := &fiber{
		id:       e.nextFiberID,
		tid:      tid,
		routine:  routine,
		arg:      arg,
		sp:       base + size - 0x200, // 16-aligned, headroom
		stack:    base,
		tls:      tls,
		detached: le.Uint32(at)&1 != 0,
		state:    fsRunnable,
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
		for at := libc.Base + s.Offset; at < libc.Base+s.Offset+s.Size; at += 4 {
			if op, ok := e.insnAt(at); ok && op&0xfffffc1f == 0xd63f0000 { // BLR
				return at + 4
			}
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
	next, _ := e.ReadU64(e.threadList)
	_ = e.WriteU64(t, next)
	_ = e.WriteU64(t+8, 0)
	if next != 0 {
		_ = e.WriteU64(next+8, t)
	}
	_ = e.WriteU64(e.threadList, t)
}

func (e *Emulator) unlistThread(t uint64) {
	if e.threadList == 0 {
		return
	}
	next, _ := e.ReadU64(t)
	prev, _ := e.ReadU64(t + 8)
	if next != 0 {
		_ = e.WriteU64(next+8, prev)
	}
	if prev != 0 {
		_ = e.WriteU64(prev, next)
	} else if head, _ := e.ReadU64(e.threadList); head == t {
		_ = e.WriteU64(e.threadList, next)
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
	for _, f := range e.fibers {
		f.slices = 0
		runnable = runnable || f.ready(e.schedNow) || f.hasDeadline()
	}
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
}

type schedResult int

const (
	schedReady     schedResult = iota // opts.ready reported true
	schedTimedOut                     // opts.timeout elapsed
	schedIdle                         // no fiber can run, now or at a later time
	schedExhausted                    // opts.rounds used up
	schedAborted                      // the guest exited or the call was interrupted (err says which)
)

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
	defer func() {
		e.callDepth--
		_ = e.be.RestoreContext(self)
		_ = self.Free()
	}()

	start := e.schedNow
	expired := func() bool { return o.timeout >= 0 && e.schedNow-start >= o.timeout }
	for round := 0; round < o.rounds; round++ {
		progressed := false
		for _, f := range slices.Clone(e.fibers) { // slices create and forget fibers
			if o.ready != nil && o.ready() {
				return schedReady, ran, nil
			}
			if !f.ready(e.schedNow) || (o.budget > 0 && f.slices >= o.budget) {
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
		}
		if o.ready != nil && o.ready() {
			return schedReady, ran, nil
		}
		if expired() {
			e.advance(0)
			return schedTimedOut, ran, nil
		}
		if progressed {
			continue
		}
		// Everyone is waiting: skip to the next deadline.
		next, ok := e.nextDeadline(o.budget)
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
// slices left becomes runnable.
func (e *Emulator) nextDeadline(budget int) (at time.Duration, ok bool) {
	for _, f := range e.fibers {
		if !f.hasDeadline() {
			continue
		}
		if budget > 0 && f.slices >= budget {
			continue
		}
		if !ok || f.deadline < at {
			at, ok = f.deadline, true
		}
	}
	return at, ok
}

// finishFiber marks f done and gives back its stack. Without this every
// pthread_create on a long-lived emulator kept 1 MiB of guest address space for
// good. The TLS block stays, because its address is the pthread_t, until the
// thread is joined.
func (e *Emulator) finishFiber(f *fiber) {
	f.state = fsDone
	f.ctx.release()
	f.ctx = nil
	for r := range f.jni.refs.live {
		e.vm.Release(r)
	}
	f.jni = jniThread{}
	if f.stack != 0 {
		e.Free(f.stack)
		f.stack = 0
	}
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
		if f.tls != 0 && f.handle() == h {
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
		_ = e.be.RegWrite(emu.RegTPIDR_EL0, f.tls+tlsSlotsOff)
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
	if f.state == fsWaiting { // its deadline passed; a wake would have made it runnable
		_ = e.be.RegWrite(emu.RegX0, retETIMEDOUT)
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
	outerSC, outerSched, outerNote := e.scCount, e.schedOps, e.stopNote
	defer func() {
		e.slice, e.kctx.Tid = outer, outerTid
		e.scCount, e.schedOps, e.stopNote = outerSC, outerSched, outerNote
	}()
	e.slice = sliceState{fiber: f, depth: e.callDepth}
	e.kctx.Tid = f.tid
	e.scCount, e.schedOps, e.stopNote = 0, 0, ""

	lost := func(what string, err error) error {
		e.logf("[sched] thread %d: %s: %v", f.id, what, err)
		e.finishFiber(f)
		return nil
	}
	pc, err := e.loadFiber(f)
	if err != nil {
		return lost("cannot resume", err)
	}
	f.state = fsRunning
	expired, err := e.startSlice(pc)
	if err != nil {
		return lost("fault", err)
	}
	if e.slice.yield == yieldExit {
		f.ret, _ = e.ReadU64(f.tls + pthreadReturnOff)
		e.finishFiber(f)
		return nil
	}
	if exited, code := e.GuestExited(); exited {
		e.finishFiber(f)
		return fmt.Errorf("guest exit_group(%d) in fiber %d", code, f.id)
	}
	if pc, _ := e.be.RegRead(emu.RegPC); pc == sentinel {
		f.ret, _ = e.be.RegRead(emu.RegX0)
		e.finishFiber(f)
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
	switch s := &e.slice; s.yield {
	case yieldFutexWait:
		f.state, f.waitAddr, f.timed = fsWaiting, s.addr, s.wait >= 0
		f.deadline = e.schedNow + s.wait
	case yieldSleep:
		f.state, f.deadline = fsSleeping, e.schedNow+s.wait
	case yieldJoin:
		f.state, f.joining = fsJoining, s.join
	case yieldPoll:
		f.timed, f.deadline = s.wait >= 0, e.schedNow+s.wait // to look again; expires is the end
		f.state, f.poll = fsPolling, s.poll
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

// pause is a sleep (or, for d == 0, a yield) of a thread that cannot be
// suspended: every other thread that is runnable by the end of it gets a slice.
func (e *Emulator) pause(b emu.Backend, d time.Duration) {
	e.advance(d)
	if !slices.ContainsFunc(e.fibers, func(f *fiber) bool { return f.ready(e.schedNow) }) {
		return
	}
	if res, _, err := e.runFibers(schedOpts{timeout: noTimeout, rounds: 1}); res == schedAborted {
		if e.interrupted() == nil && !e.kctx.Exited {
			e.stopNote = err.Error()
		}
		_ = b.Stop()
	}
}

// wakeFutex wakes up to maxWake threads waiting on uaddr and returns how many.
func (e *Emulator) wakeFutex(uaddr uint64, maxWake uint64) int {
	n := uint64(0)
	for _, w := range e.hostWaiters {
		if n < maxWake && w.addr == uaddr && !w.woken {
			w.woken = true
			n++
		}
	}
	for _, f := range e.fibers {
		if n < maxWake && f.state == fsWaiting && f.waitAddr == uaddr {
			f.state = fsRunnable
			n++
		}
	}
	return int(n)
}

// requeueFutex makes up to n of the threads waiting on from wait on to instead.
func (e *Emulator) requeueFutex(from, to, n uint64) int {
	moved := uint64(0)
	for _, w := range e.hostWaiters {
		if moved < n && w.addr == from && !w.woken {
			w.addr = to
			moved++
		}
	}
	for _, f := range e.fibers {
		if moved < n && f.state == fsWaiting && f.waitAddr == from {
			f.waitAddr = to
			moved++
		}
	}
	return int(moved)
}

// futexWakeOp services FUTEX_WAKE_OP: change *b, wake waiters on a, and those on b
// too if its old value passes the test. Both come encoded in op.
func (e *Emulator) futexWakeOp(a, b, wakeA, wakeB uint64, op uint32) uint64 {
	old, err := e.ReadU32(b)
	if err != nil {
		return retEFAULT
	}
	arg, cmp := uint32(int32(op<<8)>>20), uint32(int32(op<<20)>>20)
	if op>>31 != 0 {
		arg = 1 << (arg & 31)
	}
	v := arg
	switch op >> 28 & 7 {
	case 1:
		v = old + arg
	case 2:
		v = old | arg
	case 3:
		v = old &^ arg
	case 4:
		v = old ^ arg
	}
	_ = e.WriteU32(b, v)
	n := e.wakeFutex(a, wakeA)
	x, y := int32(old), int32(cmp)
	if [16]bool{x == y, x != y, x < y, x <= y, x > y, x >= y}[op>>24&15] {
		n += e.wakeFutex(b, wakeB)
	}
	return uint64(n)
}

// futexWait services FUTEX_WAIT / FUTEX_WAIT_BITSET and returns the value for
// X0. ok is false when the thread was suspended or the call is being stopped.
func (e *Emulator) futexWait(b emu.Backend, uaddr uint64, val uint32, timeout time.Duration) (ret uint64, ok bool) {
	// Check *uaddr == val first per Linux futex semantics; if the word has
	// already changed, return -EAGAIN without parking so we never suffer a lost
	// wakeup.
	cur, err := e.ReadU32(uaddr)
	if err != nil {
		return retEFAULT, true
	}
	if cur != val {
		return retEAGAIN, true
	}
	if e.canSuspend() {
		_ = b.RegWrite(emu.RegX0, 0) // what a woken waiter sees; see loadFiber for a timeout
		e.slice.addr, e.slice.wait = uaddr, timeout
		e.suspend(b, yieldFutexWait)
		return 0, false
	}

	w := &hostWaiter{addr: uaddr}
	e.hostWaiters = append(e.hostWaiters, w)
	res := e.blockOn(b, fmt.Sprintf("on futex 0x%x", uaddr), timeout, func() bool { return w.woken })
	e.hostWaiters = slices.DeleteFunc(e.hostWaiters, func(x *hostWaiter) bool { return x == w })
	switch res {
	case schedReady:
		e.stuckWaits = 0
		return 0, true
	case schedTimedOut:
		e.stuckWaits = 0
		return retETIMEDOUT, true
	case schedIdle:
		// Nobody is left who could wake this thread: on a device it would hang.
		// Waking it spuriously, which futex allows, gets past waits for something
		// that is not emulated. But a caller that checks its condition and waits
		// again must not be kept spinning.
		if e.stuckWaits++; e.stuckWaits < maxStuckWaits {
			return 0, true
		}
		e.stopNote = fmt.Sprintf("deadlock: blocked on futex 0x%x and no other thread can run", uaddr)
		e.logf("[sched] %s — stopping", e.stopNote)
		_ = b.Stop()
	}
	return 0, false
}

// timespec reads a struct timespec. ok is false for a null, unreadable or
// invalid one.
func (e *Emulator) timespec(addr uint64) (d time.Duration, ok bool) {
	if addr == 0 {
		return 0, false
	}
	raw, err := e.be.MemRead(addr, 16)
	if err != nil {
		return 0, false
	}
	sec, nsec := int64(binary.LittleEndian.Uint64(raw)), int64(binary.LittleEndian.Uint64(raw[8:]))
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
func (e *Emulator) handleWait(b emu.Backend, num uint64) bool {
	var a [6]uint64
	for i := range a {
		a[i], _ = b.RegRead(emu.RegX0 + emu.Reg(i))
	}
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
		pc, _ := b.RegRead(emu.RegPC)
		e.slice.poll, e.slice.wait, e.slice.retry = look, left(), pc-4
		e.suspend(b, yieldPoll)
		return true
	}
	for {
		switch e.blockOn(b, "in "+kernel.Names[num], left(), look) {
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
				_ = b.RegWrite(emu.RegX0, retEINTR)
				return true
			}
			e.stopNote = "deadlock: blocked in " + kernel.Names[num] + " and no other thread can run"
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
	case sysNRexit, sysNRfutex, sysNRnanosleep, sysNRclockNanosleep, sysNRschedYield:
		return true
	}
	return isWaitSyscall(num)
}

func isWaitSyscall(num uint64) bool {
	switch num {
	case kernel.SYS_ppoll, kernel.SYS_pselect6, kernel.SYS_epoll_pwait, kernel.SYS_read, kernel.SYS_readv, kernel.SYS_recvfrom,
		kernel.SYS_recvmsg, kernel.SYS_recvmmsg, kernel.SYS_rt_sigtimedwait, kernel.SYS_rt_sigsuspend:
		return true
	}
	return false
}

// handleSchedSyscall services the syscalls that block, wake or end a thread. It
// returns false to leave the call to the kernel layer.
func (e *Emulator) handleSchedSyscall(b emu.Backend, num uint64) bool {
	if isWaitSyscall(num) {
		return e.handleWait(b, num)
	}
	arg := func(i int) uint64 { v, _ := b.RegRead(emu.RegX0 + emu.Reg(i)); return v }
	switch num {
	case sysNRexit:
		// exit ends one thread (pthread_exit gets here), exit_group the process.
		// On the main thread the two are the same to us: nothing is left to
		// return to the caller.
		if !e.canSuspend() {
			return false
		}
		e.suspend(b, yieldExit)
	case sysNRfutex:
		uaddr, op, val := arg(0), arg(1), arg(2)
		switch op & 0x7f {
		case futexOpWakeOp:
			_ = b.RegWrite(emu.RegX0, e.futexWakeOp(uaddr, arg(4), uint64(uint32(val)), uint64(uint32(arg(3))), uint32(arg(5))))
		case futexOpWake, futexOpWakeBitset:
			_ = b.RegWrite(emu.RegX0, uint64(e.wakeFutex(uaddr, max(uint64(uint32(val)), 1))))
		case futexOpWait, futexOpWaitBitset:
			timeout := noTimeout
			if d, ok := e.timespec(arg(3)); ok {
				timeout = d
				if op&0x7f == futexOpWaitBitset { // an absolute time, unlike FUTEX_WAIT's
					clock := int32(kernel.ClockMonotonic)
					if op&futexClockRealtime != 0 {
						clock = 0
					}
					timeout = e.untilGuestTime(clock, d)
				}
				timeout = min(timeout, maxWait)
			}
			if ret, ok := e.futexWait(b, uaddr, uint32(val), timeout); ok {
				_ = b.RegWrite(emu.RegX0, ret)
			}
		case futexOpRequeue, futexOpCmpRequeue:
			if cur, err := e.ReadU32(uaddr); op&0x7f == futexOpCmpRequeue && (err != nil || cur != uint32(arg(5))) {
				_ = b.RegWrite(emu.RegX0, retEAGAIN)
				break
			}
			n := e.wakeFutex(uaddr, uint64(uint32(val)))
			n += e.requeueFutex(uaddr, arg(4), uint64(uint32(arg(3))))
			_ = b.RegWrite(emu.RegX0, uint64(n))
		default:
			_ = b.RegWrite(emu.RegX0, retENOSYS)
		}
	case sysNRnanosleep, sysNRclockNanosleep, sysNRschedYield:
		var d time.Duration
		switch num {
		case sysNRnanosleep:
			d, _ = e.timespec(arg(0))
		case sysNRclockNanosleep:
			d, _ = e.timespec(arg(2))
			if arg(1)&timerAbstime != 0 {
				d = e.untilGuestTime(int32(arg(0)), d)
			}
		}
		d = min(d, maxWait)
		_ = b.RegWrite(emu.RegX0, 0)
		if e.canSuspend() {
			e.slice.wait = d
			e.suspend(b, yieldSleep)
		} else {
			e.pause(b, d)
		}
	default:
		return false
	}
	return true
}
