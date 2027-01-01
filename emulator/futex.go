package emulator

import (
	"fmt"
	"slices"
	"time"

	"github.com/suelsilva/gonidbg/internal/emu"
	"github.com/suelsilva/gonidbg/internal/kernel"
)

// Futexes: what mutexes, condition variables, semaphores and pthread_join wait on.

const (
	futexOpWait        = 0
	futexOpWake        = 1
	futexOpRequeue     = 3
	futexOpCmpRequeue  = 4
	futexOpWakeOp      = 5
	futexOpLockPI      = 6
	futexOpUnlockPI    = 7
	futexOpTrylockPI   = 8
	futexOpWaitBitset  = 9
	futexOpWakeBitset  = 10
	futexOpLockPI2     = 13
	futexClockRealtime = 256

	futexTidMask = 0x3fffffff
	futexWaiters = 0x80000000
	anyBit       = 0xffffffff
)

// futexWait is what a thread waits for.
type futexWait struct {
	addr uint64
	key  futexKey
	bits uint32 // FUTEX_WAIT_BITSET: which wakes are for it
	pi   bool   // for the lock itself, which the one that unlocks it hands over
}

// futexKey tells a place in memory from others: that of a page that several processes
// see, or an address in one of them.
type futexKey struct {
	space *space
	page  *emu.SharedPage
	at    uint64
}

func (e *Emulator) futexKey(addr uint64) futexKey {
	addr = e.abi.untag(addr)
	if s := e.spaces(); s != nil {
		if p := s.SharedAt(addr); p != nil {
			return futexKey{nil, p, addr & 0xfff}
		}
	}
	return futexKey{e.current().space, nil, addr}
}

// rekeyFutexes is for when pages of the process in place become shared.
func (e *Emulator) rekeyFutexes() {
	again := func(w *futexWait) {
		if w.key.space == e.current().space {
			w.key = e.futexKey(w.addr)
		}
	}
	for _, h := range e.hostWaiters {
		again(&h.futexWait)
	}
	for _, f := range e.fibers {
		if f.state == fsWaiting {
			again(&f.futex)
		}
	}
}

// hostWaiter is a thread waiting on a futex without being suspended (blockOn).
type hostWaiter struct {
	futexWait
	tid   int
	woken bool
}

// futex services the system call. ok is false when the thread was suspended or the call
// is being stopped.
func (e *Emulator) futex(b emu.Backend, a [6]uint64) (ret uint64, ok bool) {
	uaddr, op, val := a[0], a[1]&0x7f, a[2]
	switch op {
	case futexOpWakeOp:
		return e.futexWakeOp(uaddr, a[4], uint64(uint32(val)), uint64(uint32(a[3])), uint32(a[5])), true
	case futexOpWake:
		return uint64(e.wakeFutex(uaddr, uint64(uint32(val)), anyBit)), true
	case futexOpWakeBitset:
		if uint32(a[5]) == 0 {
			return retEINVAL, true
		}
		return uint64(e.wakeFutex(uaddr, uint64(uint32(val)), uint32(a[5]))), true
	case futexOpRequeue, futexOpCmpRequeue:
		if cur, err := e.ReadU32(uaddr); op == futexOpCmpRequeue && (err != nil || cur != uint32(a[5])) {
			return retEAGAIN, true
		}
		n := 0
		if uint32(val) != 0 {
			n = e.wakeFutex(uaddr, uint64(uint32(val)), anyBit)
		}
		return uint64(n + e.requeueFutex(uaddr, a[4], uint64(uint32(a[3])))), true
	case futexOpUnlockPI:
		return e.unlockPI(uaddr), true
	case futexOpTrylockPI:
		ret, _ := e.lockPI(uaddr, true)
		return ret, true
	}

	// The others wait, FUTEX_WAIT for a time and the rest until one.
	w := futexWait{addr: uaddr, key: e.futexKey(uaddr), bits: anyBit}
	timeout := noTimeout
	if a[3] != 0 {
		d, valid := e.timespec(a[3])
		if !valid {
			return retEINVAL, true
		}
		if op != futexOpWait {
			clock := int32(kernel.ClockMonotonic)
			if a[1]&futexClockRealtime != 0 || op == futexOpLockPI {
				clock = 0
			}
			d = e.untilGuestTime(clock, d)
		}
		timeout = min(d, maxWait)
	}
	switch op {
	case futexOpWaitBitset:
		if w.bits = uint32(a[5]); w.bits == 0 {
			return retEINVAL, true
		}
		fallthrough
	case futexOpWait:
		// Linux looks at the word first: if it has already changed, whoever changed it
		// may have done its waking too.
		cur, err := e.ReadU32(uaddr)
		if err != nil {
			return retEFAULT, true
		}
		if cur != uint32(val) {
			return retEAGAIN, true
		}
	case futexOpLockPI, futexOpLockPI2:
		if ret, done := e.lockPI(uaddr, false); done {
			return ret, true
		}
		w.pi = true
	default:
		return retENOSYS, true
	}
	return e.waitFutex(b, w, timeout)
}

// waitFutex makes the running thread wait.
func (e *Emulator) waitFutex(b emu.Backend, w futexWait, timeout time.Duration) (ret uint64, ok bool) {
	if e.canSuspend() {
		e.slice.call = e.callPoint(b, w.pi || timeout < 0)
		e.slice.call.always = w.pi
		_ = b.RegWrite(emu.RegX0, 0) // what a woken waiter sees; see loadFiber for the others
		e.slice.futex, e.slice.wait = w, timeout
		e.suspend(b, yieldFutexWait)
		return 0, false
	}

	h := &hostWaiter{futexWait: w, tid: e.kctx.ThreadID()}
	e.hostWaiters = append(e.hostWaiters, h)
	res := e.blockOn(b, fmt.Sprintf("on futex 0x%x", w.addr), timeout, func() bool { return h.woken || e.kctx.SignalReadyFor(h.tid) })
	e.hostWaiters = slices.DeleteFunc(e.hostWaiters, func(x *hostWaiter) bool { return x == h })
	if h.woken {
		e.stuckWaits = 0
		return 0, res != schedAborted && res != schedExhausted
	}
	switch res {
	case schedReady:
		e.stuckWaits = 0
		if w.pi || timeout < 0 {
			call := e.callPoint(b, true)
			call.always = w.pi
			e.restart = &call
		}
		return retEINTR, true
	case schedTimedOut:
		e.stuckWaits = 0
		return retETIMEDOUT, true
	case schedIdle:
		// Nobody is left who could wake this thread: on a device it would hang.
		// Waking it spuriously, which futex allows, gets past waits for something
		// that is not emulated. But a caller that checks its condition and waits
		// again must not be kept spinning.
		if e.stuckWaits++; e.stuckWaits < maxStuckWaits && !w.pi {
			return 0, true
		}
		e.stopNote = fmt.Sprintf("deadlock: blocked on futex 0x%x and no other thread can run", w.addr)
		e.logf("[sched] %s — stopping", e.stopNote)
		_ = b.Stop()
	}
	return 0, false
}

// waiting calls fn for each thread that waits on addr until it returns false: first those
// that are suspended, which came first more often than not.
func (e *Emulator) waiting(addr uint64, fn func(w *futexWait, tid int, wake func()) bool) {
	key := e.futexKey(addr)
	for _, h := range e.hostWaiters {
		if h.key == key && !h.woken && !fn(&h.futexWait, h.tid, func() { h.woken = true }) {
			return
		}
	}
	for _, f := range e.fibers {
		if f.state == fsWaiting && f.futex.key == key && !fn(&f.futex, f.tid, func() { f.state = fsRunnable }) {
			return
		}
	}
}

// wakeFutex wakes up to n threads waiting on addr, at least one, and returns how many.
func (e *Emulator) wakeFutex(addr, n uint64, bits uint32) int {
	woken := uint64(0)
	e.waiting(addr, func(w *futexWait, _ int, wake func()) bool {
		if w.bits&bits != 0 && !w.pi {
			wake()
			woken++
		}
		return woken < n
	})
	return int(woken)
}

// requeueFutex makes up to n of the threads waiting on from wait on to instead.
func (e *Emulator) requeueFutex(from, to, n uint64) int {
	moved := uint64(0)
	if n == 0 {
		return 0
	}
	e.waiting(from, func(w *futexWait, _ int, _ func()) bool {
		if !w.pi {
			w.addr, w.key = to, e.futexKey(to)
			moved++
		}
		return moved < n
	})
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
	n := e.wakeFutex(a, wakeA, anyBit)
	x, y := int32(old), int32(cmp)
	if [16]bool{x == y, x != y, x < y, x <= y, x > y, x >= y}[op>>24&15] {
		n += e.wakeFutex(b, wakeB, anyBit)
	}
	return uint64(n)
}

// A lock with priority inheritance has its owner's thread id in the word, and the
// kernel gives it to the next one: there is no priority to inherit here, but the rest
// is the same.

// lockPI takes the lock for the running thread. done is false if it has to wait.
func (e *Emulator) lockPI(addr uint64, try bool) (ret uint64, done bool) {
	cur, err := e.ReadU32(addr)
	if err != nil {
		return retEFAULT, true
	}
	self, owner := uint32(e.kctx.ThreadID()), cur&futexTidMask
	switch {
	case owner == self:
		return retEDEADLK, true
	case owner == 0:
		_ = e.WriteU32(addr, self)
		return 0, true
	case try:
		return retEAGAIN, true
	case int(owner) != e.firstPid() && !slices.ContainsFunc(e.fibers, func(f *fiber) bool { return f.tid == int(owner) && f.state != fsDone }):
		return retESRCH, true
	}
	_ = e.WriteU32(addr, cur|futexWaiters)
	return 0, false
}

func (e *Emulator) unlockPI(addr uint64) uint64 {
	cur, err := e.ReadU32(addr)
	if err != nil {
		return retEFAULT
	}
	if int(cur&futexTidMask) != e.kctx.ThreadID() {
		return retEPERM
	}
	next := uint32(0)
	e.waiting(addr, func(w *futexWait, tid int, wake func()) bool {
		if w.pi {
			next = uint32(tid) | futexWaiters // whether or not there are more: so does Linux
			wake()
		}
		return next == 0
	})
	_ = e.WriteU32(addr, next)
	return 0
}
