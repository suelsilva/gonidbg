package kernel

import (
	"encoding/binary"
	"time"
)

// Calls that wait. This file knows what each one waits for; the emulator's
// scheduler does the waiting, letting the other threads run and skipping over time
// in which nothing happens.

const oNONBLOCK = 0x800

// WaitState is what a waiting call finds when it looks.
type WaitState int

const (
	WaitMore        WaitState = iota // nothing yet
	WaitReady                        // the call can complete
	WaitInterrupted                  // a signal has to be handled first: EINTR
)

// Wait describes a call that may block.
type Wait struct {
	// State looks again. It has no effect on the guest.
	State func() WaitState
	// Timeout is how long the call waits at most; negative for no limit.
	Timeout time.Duration
	// NextTimer is the time until a timer that could end the wait goes off;
	// negative if there is none.
	NextTimer func() time.Duration
}

// WaitFor returns what the call would wait for. ok is false for a call that
// completes at once whatever the state of things.
func (c *Context) WaitFor(num uint64, a [6]uint64) (w Wait, ok bool) {
	tid := c.Tid
	w.Timeout = -1
	var ready func() bool
	var files func() []*openFile
	switch num {
	case SYS_ppoll, SYS_pselect6, SYS_epoll_pwait:
		w.Timeout = c.PollTimeout(num, a)
		if w.Timeout == 0 {
			return w, false
		}
		ready = func() bool { _, again := c.Poll(num, a); return !again }
		files = func() []*openFile { return c.polledFiles(num, a) }
	case SYS_read, SYS_readv, SYS_recvfrom, SYS_recvmsg, SYS_recvmmsg:
		f := c.fdTable()[int32(a[0])]
		if f == nil || f.flags&oNONBLOCK != 0 || !f.waits() {
			return w, false
		}
		const msgDontWait = 0x40
		if num == SYS_recvfrom && a[3]&msgDontWait != 0 || num == SYS_recvmsg && a[2]&msgDontWait != 0 || num == SYS_recvmmsg && a[3]&msgDontWait != 0 {
			return w, false
		}
		ready = func() bool { return c.fileEvents(f)&(pollIn|pollHup) != 0 }
		files = func() []*openFile { return []*openFile{f} }
	case SYS_rt_sigtimedwait:
		b, err := c.B.MemRead(a[0], 8)
		if err != nil {
			return w, false
		}
		if a[2] != 0 {
			if w.Timeout = c.timespec(a[2]); w.Timeout == 0 {
				return w, false
			}
		}
		want := binary.LittleEndian.Uint64(b)
		ready = func() bool { return c.pendingIn(want) >= 0 }
	case SYS_rt_sigsuspend:
		b, err := c.B.MemRead(a[0], 8)
		if err != nil {
			return w, false
		}
		if _, repeated := c.sig.suspended[c.tid()]; !repeated {
			set(&c.sig.suspended, c.tid(), c.SigMask())
			c.SetSigMask(binary.LittleEndian.Uint64(b))
		}
		ready = func() bool { return false }
	default:
		return w, false
	}
	w.State = func() WaitState {
		// The scheduler looks on behalf of a thread that is not running.
		defer func(running int) { c.Tid = running }(c.Tid)
		c.Tid = tid
		c.fireTimers()
		switch {
		case ready():
			return WaitReady
		case c.SignalReady():
			return WaitInterrupted
		}
		return WaitMore
	}
	w.NextTimer = func() time.Duration {
		next := c.nextTimer()
		if files != nil {
			for _, f := range files() {
				if f != nil && f.kind == fkTimer {
					next = sooner(next, f.timer.remaining(c.virtualNow()))
				}
			}
		}
		return next
	}
	return w, true
}

// waits reports whether reading f can block.
func (f *openFile) waits() bool {
	switch f.kind {
	case fkPipeR, fkEvent, fkTimer, fkSignal, fkSocket:
		return true
	}
	return false
}

func (c *Context) polledFiles(num uint64, a [6]uint64) (out []*openFile) {
	t := c.fdTable()
	switch num {
	case SYS_epoll_pwait:
		if ep := t[int32(a[0])]; ep != nil {
			for _, it := range ep.epoll {
				out = append(out, t[it.fd])
			}
		}
	case SYS_ppoll:
		b, _ := c.B.MemRead(a[0], min(a[1], maxPollFds)*8)
		for ; len(b) >= 8; b = b[8:] {
			out = append(out, t[int32(binary.LittleEndian.Uint32(b))])
		}
	case SYS_pselect6:
		n := min(int32(a[0]), maxPollFds)
		if n <= 0 || a[1] == 0 {
			return nil
		}
		b, _ := c.B.MemRead(a[1], uint64(n+7)/8)
		for fd := int32(0); int(fd) < len(b)*8; fd++ {
			if b[fd/8]>>(fd%8)&1 != 0 {
				out = append(out, t[fd])
			}
		}
	}
	return out
}

func sooner(a, b time.Duration) time.Duration {
	if a < 0 || b >= 0 && b < a {
		return b
	}
	return a
}

// timespec reads a relative struct timespec; an invalid one is no time at all.
func (c *Context) timespec(addr uint64) time.Duration {
	b, err := c.B.MemRead(addr, 16)
	if err != nil {
		return 0
	}
	return timespecOf(b)
}

func timespecOf(b []byte) time.Duration {
	sec, nsec := int64(binary.LittleEndian.Uint64(b)), int64(binary.LittleEndian.Uint64(b[8:]))
	if sec < 0 || nsec < 0 || nsec >= int64(time.Second) {
		return 0
	}
	const maxSec = 1 << 32 // stay clear of overflow
	return time.Duration(min(sec, maxSec))*time.Second + time.Duration(nsec)
}

func putTimespec(b []byte, d time.Duration) {
	binary.LittleEndian.PutUint64(b, uint64(d/time.Second))
	binary.LittleEndian.PutUint64(b[8:], uint64(d%time.Second))
}

// ---- timers ----------------------------------------------------------------

// timer is a timerfd, a POSIX timer or an interval timer. Times are on
// virtualNow's clock.
type timer struct {
	clock    int32
	armed    bool
	next     time.Duration
	interval time.Duration
	count    uint64 // expirations not yet reported

	signo int // POSIX: the signal, 0 for none
	tid   int
	value uint64
}

// virtualNow moves with the guest's clock and also over the time the scheduler
// skips, which a clock that is not pinned does not show.
func (c *Context) virtualNow() time.Duration {
	now := c.Elapsed()
	if c.Epoch == 0 && c.Skipped != nil {
		now += c.Skipped()
	}
	return now
}

func (t *timer) remaining(now time.Duration) time.Duration {
	if !t.armed {
		return -1
	}
	return max(0, t.next-now)
}

// update counts the expirations up to now.
func (t *timer) update(now time.Duration) {
	if !t.armed || now < t.next {
		return
	}
	n := time.Duration(1)
	if t.interval > 0 {
		n += (now - t.next) / t.interval
		t.next += n * t.interval
	} else {
		t.armed = false
	}
	t.count += uint64(n)
}

// itimerspec is it_interval then it_value.
func (c *Context) setTimer(t *timer, spec, old uint64, absolute bool) int64 {
	now := c.virtualNow()
	if old != 0 {
		if err := c.getTimer(t, old); err != 0 {
			return err
		}
	}
	b, err := c.B.MemRead(spec, 32)
	if err != nil {
		return -EFAULT
	}
	for _, at := range []int{8, 24} {
		if binary.LittleEndian.Uint64(b[at:]) >= uint64(time.Second) {
			return -EINVAL
		}
	}
	value := timespecOf(b[16:])
	t.interval, t.count = timespecOf(b), 0
	if t.armed = value != 0; absolute {
		clock, _ := c.Clock(t.clock)
		value = max(0, value-clock)
	}
	t.next = now + value
	return 0
}

func (c *Context) getTimer(t *timer, addr uint64) int64 {
	b := make([]byte, 32)
	putTimespec(b, t.interval)
	putTimespec(b[16:], max(0, t.remaining(c.virtualNow())))
	if c.B.MemWrite(addr, b) != nil {
		return -EFAULT
	}
	return 0
}

// itimerReal is the key of setitimer's ITIMER_REAL among the POSIX timers.
const itimerReal = -1

// fireTimers raises the signals of the timers that went off.
func (c *Context) fireTimers() {
	if len(c.timers) == 0 {
		return
	}
	now := c.virtualNow()
	for id, t := range c.timers {
		t.update(now)
		if t.count > 0 && t.signo != 0 {
			const siTimer, siKernel = -2, 0x80
			info := SigInfo{Signo: t.signo, Code: siTimer, Value: t.value, Timer: int32(id)}
			if id == itimerReal {
				info = SigInfo{Signo: t.signo, Code: siKernel}
			}
			c.raise(t.tid, info)
			t.count = 0
		}
		c.timers[id] = t
	}
}

func (c *Context) nextTimer() time.Duration {
	next := time.Duration(-1)
	for _, t := range c.timers {
		if t.signo != 0 {
			next = sooner(next, t.remaining(c.virtualNow()))
		}
	}
	return next
}

func sysTimerfdCreate(c *Context, a [6]uint64) int64 {
	if _, ok := c.Clock(int32(a[0])); !ok {
		return -EINVAL
	}
	return int64(c.allocFd(&openFile{path: "anon_inode:[timerfd]", kind: fkTimer, flags: uint32(a[1]) & oNONBLOCK, timer: timer{clock: int32(a[0])}}))
}

func (c *Context) timerfd(fd uint64) (*openFile, int64) {
	f := c.fdTable()[int32(fd)]
	if f == nil {
		return nil, -EBADF
	}
	if f.kind != fkTimer {
		return nil, -EINVAL
	}
	return f, 0
}

func sysTimerfdSettime(c *Context, a [6]uint64) int64 {
	f, err := c.timerfd(a[0])
	if err != 0 {
		return err
	}
	return c.setTimer(&f.timer, a[2], a[3], a[1]&1 != 0)
}

func sysTimerfdGettime(c *Context, a [6]uint64) int64 {
	f, err := c.timerfd(a[0])
	if err != 0 {
		return err
	}
	return c.getTimer(&f.timer, a[1])
}

func sysTimerCreate(c *Context, a [6]uint64) int64 {
	if _, ok := c.Clock(int32(a[0])); !ok {
		return -EINVAL
	}
	c.timerID++
	t := timer{clock: int32(a[0]), signo: 14, value: uint64(c.timerID - 1)} // SIGALRM by default
	if a[1] != 0 {
		b, err := c.B.MemRead(a[1], 20) // sigev_value, sigev_signo, sigev_notify, tid
		if err != nil {
			return -EFAULT
		}
		le := binary.LittleEndian
		t.value, t.signo = le.Uint64(b), int(int32(le.Uint32(b[8:])))
		switch notify := le.Uint32(b[12:]); notify {
		case 0: // SIGEV_SIGNAL
		case 1: // SIGEV_NONE
			t.signo = 0
		case 4: // SIGEV_THREAD_ID
			t.tid = int(int32(le.Uint32(b[16:])))
		default:
			return -EINVAL
		}
		if t.signo < 0 || t.signo > maxSig {
			return -EINVAL
		}
	}
	if c.B.MemWrite(a[2], binary.LittleEndian.AppendUint32(nil, uint32(c.timerID-1))) != nil {
		return -EFAULT
	}
	set(&c.timers, c.timerID-1, t)
	return 0
}

// posixTimer makes a handler for a call on an existing timer.
func posixTimer(fn func(c *Context, t *timer, a [6]uint64) int64) Handler {
	return func(c *Context, a [6]uint64) int64 {
		t, ok := c.timers[int(int32(a[0]))]
		if !ok || int32(a[0]) < 0 {
			return -EINVAL
		}
		r := fn(c, &t, a)
		c.timers[int(int32(a[0]))] = t
		return r
	}
}

func sysTimerDelete(c *Context, a [6]uint64) int64 {
	if _, ok := c.timers[int(int32(a[0]))]; !ok || int32(a[0]) < 0 {
		return -EINVAL
	}
	delete(c.timers, int(int32(a[0])))
	return 0
}

// setitimer and getitimer use struct timeval.
func sysSetitimer(c *Context, a [6]uint64) int64 {
	if a[2] != 0 {
		if r := sysGetitimer(c, [6]uint64{a[0], a[2]}); r != 0 {
			return r
		}
	}
	if a[0] > 2 {
		return -EINVAL
	}
	var b []byte
	if b = make([]byte, 32); a[1] != 0 {
		var err error
		if b, err = c.B.MemRead(a[1], 32); err != nil {
			return -EFAULT
		}
	}
	tv := func(b []byte) time.Duration {
		return time.Duration(binary.LittleEndian.Uint64(b))*time.Second + time.Duration(binary.LittleEndian.Uint64(b[8:]))*time.Microsecond
	}
	if a[0] != 0 {
		return 0 // ITIMER_VIRTUAL and ITIMER_PROF count CPU time, which does not pass here
	}
	value := tv(b[16:])
	set(&c.timers, itimerReal, timer{clock: clockRealtime, armed: value > 0, next: c.virtualNow() + value, interval: tv(b), signo: 14})
	return 0
}

func sysGetitimer(c *Context, a [6]uint64) int64 {
	if a[0] > 2 {
		return -EINVAL
	}
	b := make([]byte, 32)
	if t, ok := c.timers[itimerReal]; ok && a[0] == 0 {
		put := func(b []byte, d time.Duration) {
			binary.LittleEndian.PutUint64(b, uint64(d/time.Second))
			binary.LittleEndian.PutUint64(b[8:], uint64(d%time.Second/time.Microsecond))
		}
		put(b, t.interval)
		put(b[16:], max(0, t.remaining(c.virtualNow())))
	}
	if c.B.MemWrite(a[1], b) != nil {
		return -EFAULT
	}
	return 0
}

// ---- signalfd --------------------------------------------------------------

func sysSignalfd4(c *Context, a [6]uint64) int64 {
	b, err := c.B.MemRead(a[1], 8)
	if err != nil {
		return -EFAULT
	}
	mask := binary.LittleEndian.Uint64(b)
	if fd := int32(a[0]); fd != -1 {
		f := c.fdTable()[fd]
		if f == nil {
			return -EBADF
		}
		if f.kind != fkSignal {
			return -EINVAL
		}
		f.sigmask = mask
		return int64(fd)
	}
	return int64(c.allocFd(&openFile{path: "anon_inode:[signalfd]", kind: fkSignal, flags: uint32(a[3]) & oNONBLOCK, sigmask: mask}))
}

// readSignals fills struct signalfd_siginfo records.
func (c *Context) readSignals(f *openFile, dst, n uint64) int64 {
	const size = 128
	if n < size {
		return -EINVAL
	}
	var done uint64
	for ; done+size <= n; done += size {
		i := c.pendingIn(f.sigmask)
		if i < 0 {
			break
		}
		info := c.takePending(i)
		b := make([]byte, size)
		le := binary.LittleEndian
		le.PutUint32(b, uint32(info.Signo))
		le.PutUint32(b[8:], uint32(info.Code))
		le.PutUint32(b[12:], uint32(info.Pid))
		if info.Pid != 0 {
			le.PutUint32(b[16:], appUID)
		}
		le.PutUint32(b[24:], uint32(info.Timer))
		le.PutUint32(b[44:], uint32(info.Value))
		le.PutUint64(b[48:], info.Value)
		if c.B.MemWrite(dst+done, b) != nil {
			return -EFAULT
		}
	}
	if done == 0 {
		return -EAGAIN
	}
	return int64(done)
}
