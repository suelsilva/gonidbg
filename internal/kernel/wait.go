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
	// Restarts tells that a signal whose handler has SA_RESTART does not end the call.
	Restarts bool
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
		if at := c.waitMask(num, a); at != 0 {
			b, err := c.B.MemRead(at, 8)
			if err != nil {
				return w, false
			}
			c.waitWith(binary.LittleEndian.Uint64(b))
		}
		ready = func() bool { _, again := c.Poll(num, a); return !again }
		files = func() []*openFile { return c.polledFiles(num, a) }
	case SYS_wait4, SYS_waitid:
		if ready, ok = c.waitsForChild(num, a); !ok {
			return w, false
		}
		w.Restarts = true
	case SYS_connect:
		f, waits := c.waitToConnect(a)
		if !waits {
			return w, false
		}
		w.Timeout = forever(f.sock.sendWithin)
		ready, w.Restarts = func() bool { return c.connected(f) }, w.Timeout < 0
	case SYS_ioctl:
		f := c.fdTable()[int32(a[0])]
		if f == nil || f.kind != fkBinder || uint32(a[1]) != binderWriteRead || !c.binderBlocks(f, a[2]) {
			return w, false
		}
		ready = func() bool { return len(f.binder.pending[tid]) > 0 }
	case SYS_flock, SYS_fcntl, arm32Call | 221:
		if ready, ok = c.waitToLock(num, a); !ok {
			return w, false
		}
		w.Restarts = true
	case SYS_accept, SYS_accept4:
		f := c.fdTable()[int32(a[0])]
		if f == nil || f.sock == nil || !f.sock.listening || f.flags&oNONBLOCK != 0 || num == SYS_accept4 && a[3]&^acceptFlags != 0 {
			return w, false
		}
		w.Timeout = forever(f.sock.receiveWithin)
		ready, w.Restarts = func() bool { return len(f.sock.waiting) > 0 || !f.sock.listening }, w.Timeout < 0
	case SYS_write, SYS_writev, SYS_sendto, SYS_sendmsg, SYS_sendmmsg:
		// Only what goes outside is ever too much.
		f := c.fdTable()[int32(a[0])]
		if f == nil || f.sock == nil || f.sock.out == nil || f.flags&oNONBLOCK != 0 ||
			num == SYS_sendto && a[3]&msgDontWait != 0 || num == SYS_sendmsg && a[2]&msgDontWait != 0 || num == SYS_sendmmsg && a[3]&msgDontWait != 0 {
			return w, false
		}
		w.Timeout = forever(f.sock.sendWithin)
		ready, w.Restarts = func() bool { return c.netEvents(f)&(pollOut|pollErr|pollHup) != 0 }, w.Timeout < 0
	case SYS_read, SYS_readv, SYS_recvfrom, SYS_recvmsg, SYS_recvmmsg:
		f := c.fdTable()[int32(a[0])]
		if f == nil || f.flags&oNONBLOCK != 0 || !f.waits() {
			return w, false
		}
		if num == SYS_recvfrom && a[3]&msgDontWait != 0 || num == SYS_recvmsg && a[2]&msgDontWait != 0 || num == SYS_recvmmsg && a[3]&msgDontWait != 0 {
			return w, false
		}
		if f.sock != nil {
			w.Timeout = forever(f.sock.receiveWithin)
		}
		ready, w.Restarts = func() bool { return c.fileEvents(f)&(pollIn|pollHup|pollErr) != 0 }, w.Timeout < 0
		if num == SYS_recvfrom && a[3]&msgWaitAll != 0 && !f.framed() {
			ready = func() bool { return c.hasAll(f, a[2]) }
		}
		files = func() []*openFile { return []*openFile{f} }
	case SYS_splice, SYS_tee:
		f, to, flags := c.fdTable()[int32(a[0])], a[1], a[3]
		if num == SYS_splice {
			to, flags = a[2], a[5]
		}
		if f == nil || !f.reads() || (uint64(f.flags)&oNONBLOCK|flags&spliceNonblock) != 0 {
			return w, false
		}
		if out := c.fdTable()[int32(to)]; out != nil && out.writes() && out.pipeID == f.pipeID {
			return w, false
		}
		ready, w.Restarts = func() bool { return c.fileEvents(f)&(pollIn|pollHup) != 0 }, true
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
	case SYS_rt_sigsuspend, ARM32sigsuspend:
		mask := uint64(uint32(a[2]))
		if num == SYS_rt_sigsuspend {
			b, err := c.B.MemRead(a[0], 8)
			if err != nil {
				return w, false
			}
			mask = binary.LittleEndian.Uint64(b)
		}
		c.waitWith(mask)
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
			delete(c.lockWaits, c.Pid)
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

// forever makes of a time that is zero the one for no limit.
func forever(d time.Duration) time.Duration {
	if d == 0 {
		return -1
	}
	return d
}

// waits reports whether reading f can block.
func (f *openFile) waits() bool {
	switch f.kind {
	case fkPipeR, fkPipeRW, fkEvent, fkTimer, fkSignal, fkSocket, fkInotify:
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

// TimerClock is what timers go by, since the device started.
func (c *Context) TimerClock() time.Duration { return c.Uptime + c.virtualNow() }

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
func (c *Context) setTimer(t *timer, at, old uint64, absolute bool) int64 {
	now := c.virtualNow()
	if old != 0 {
		if err := c.getTimer(t, old); err != 0 {
			return err
		}
	}
	w, ok := c.words(at, 4)
	if !ok {
		return -EFAULT
	}
	if c.signed(w[0]) < 0 || c.signed(w[2]) < 0 || w[1] >= uint64(time.Second) || w[3] >= uint64(time.Second) {
		return -EINVAL
	}
	value := c.timespecOf(w[2:])
	t.interval, t.count = c.timespecOf(w), 0
	if t.armed = value != 0; absolute {
		clock, _ := c.Clock(t.clock)
		value = max(0, value-clock)
	}
	t.next = now + value
	return 0
}

func (c *Context) getTimer(t *timer, addr uint64) int64 {
	every, everyNs := spec(t.interval)
	left, leftNs := spec(max(0, t.remaining(c.virtualNow())))
	return c.putWords(addr, every, everyNs, left, leftNs)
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

// NextTimer is the time until one that sends a signal goes off, negative if none will.
func (c *Context) NextTimer() time.Duration { return c.nextTimer() }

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
		value, ok := c.words(a[1], 1)
		b, err := c.B.MemRead(a[1]+c.word(), 12) // sigev_signo, sigev_notify, tid
		if !ok || err != nil {
			return -EFAULT
		}
		le := binary.LittleEndian
		t.value, t.signo = value[0], int(int32(le.Uint32(b)))
		switch notify := le.Uint32(b[4:]); notify {
		case 0: // SIGEV_SIGNAL
		case 1: // SIGEV_NONE
			t.signo = 0
		case 4: // SIGEV_THREAD_ID
			t.tid = int(int32(le.Uint32(b[8:])))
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
	w := make([]uint64, 4)
	if a[1] != 0 {
		var ok bool
		if w, ok = c.words(a[1], 4); !ok {
			return -EFAULT
		}
	}
	tv := func(w []uint64) time.Duration {
		return time.Duration(w[0])*time.Second + time.Duration(w[1])*time.Microsecond
	}
	for i := 0; i < 4; i += 2 {
		if c.signed(w[i]) < 0 || w[i+1] >= 1000000 {
			return -EINVAL
		}
	}
	if a[0] != 0 {
		return 0 // ITIMER_VIRTUAL and ITIMER_PROF count CPU time, which does not pass here
	}
	value := tv(w[2:])
	set(&c.timers, itimerReal, timer{clock: clockRealtime, armed: value > 0, next: c.virtualNow() + value, interval: tv(w), signo: 14})
	return 0
}

func sysGetitimer(c *Context, a [6]uint64) int64 {
	if a[0] > 2 {
		return -EINVAL
	}
	var every, left time.Duration
	if t, ok := c.timers[itimerReal]; ok && a[0] == 0 {
		every, left = t.interval, max(0, t.remaining(c.virtualNow()))
	}
	return c.putWords(a[1], uint64(every/time.Second), uint64(every%time.Second/time.Microsecond),
		uint64(left/time.Second), uint64(left%time.Second/time.Microsecond))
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
			le.PutUint32(b[16:], c.User())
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
