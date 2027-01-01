package kernel

import (
	"encoding/binary"
	"time"

	"github.com/suelsilva/gonidbg/internal/emu"
)

// Readiness: what poll, select and epoll report. They answer for the state of
// the moment; waiting for it to change is the scheduler's part (PollTimeout).

const (
	pollIn    = 0x001
	pollOut   = 0x004
	pollErr   = 0x008
	pollHup   = 0x010
	pollNval  = 0x020
	pollRdHup = 0x2000

	maxPollFds = 1 << 16
)

// revents is what poll reports for fd, POLLERR, POLLHUP and POLLNVAL included.
func (c *Context) revents(fd int32) uint32 {
	f := c.fdTable()[fd]
	if f == nil {
		if fd >= 0 && fd <= 2 { // /dev/null, as an app has them
			return pollIn | pollOut
		}
		return pollNval
	}
	return c.fileEvents(f)
}

func (c *Context) fileEvents(f *openFile) uint32 {
	switch f.kind {
	case fkPidfd:
		if p := c.processOf(f.pipeID); p == nil || p.ended {
			return pollIn
		}
		return 0
	case fkInotify:
		if len(f.inotify.events) > 0 {
			return pollIn
		}
		return 0
	case fkPipeRW:
		if len(c.pipes[f.pipeID]) > 0 {
			return pollIn | pollOut
		}
		return pollOut
	case fkPipeR:
		var ev uint32
		if len(c.pipes[f.pipeID]) > 0 {
			ev = pollIn
		}
		if !f.alone && !c.pipeOpen(f.pipeID, fkPipeW) {
			ev |= pollHup
		}
		return ev
	case fkPipeW:
		if !c.pipeOpen(f.pipeID, fkPipeR) {
			return pollOut | pollErr
		}
		return pollOut
	case fkEvent:
		if f.eventVal > 0 {
			return pollIn | pollOut
		}
		return pollOut
	case fkTimer:
		if t := f.timer; t.count > 0 || t.remaining(c.virtualNow()) == 0 {
			return pollIn
		}
		return 0
	case fkSignal:
		if c.pendingIn(f.sigmask) >= 0 {
			return pollIn
		}
		return 0
	case fkSocket:
		if f.sock != nil {
			return c.netEvents(f)
		}
		return c.queueEvents(f)
	case fkEpoll:
		if len(c.epollReady(f, 1, false)) > 0 {
			return pollIn
		}
		return 0
	}
	return pollIn | pollOut // a regular file never blocks
}

// queueEvents is fileEvents for a socket that another of the guest is connected to.
func (c *Context) queueEvents(f *openFile) (ev uint32) {
	if len(c.pipes[f.pipeID]) > 0 || f.shutRd {
		ev = pollIn
	}
	if f.shutRd {
		ev |= pollRdHup
	}
	if !c.socketOpenTx(f.pipeID) {
		if ev |= pollIn | pollRdHup; f.sock == nil || f.sock.family == afUnixFamily || f.shutWr {
			ev |= pollHup // of TCP, only when both sides are done
		}
	}
	if !f.shutWr || f.sock != nil {
		ev |= pollOut
	}
	return ev
}

func (c *Context) pipeOpen(id, end int) bool {
	for f := range c.allFiles() {
		if f.pipeID == id && (f.kind == end || f.kind == fkPipeRW) {
			return true
		}
	}
	return false
}

type epollEvent struct {
	events uint32
	data   uint64
}

type epollItem struct {
	fd int32
	epollEvent
	// EPOLLET: what was last reported, and as of which activity.
	seen     uint32
	seenAt   uint64
	reported bool
}

const (
	epollET      = 1 << 31
	epollOneshot = 1 << 30
)

// activity changes whenever something happens to a file that an edge-triggered
// watcher has to hear of, even if it was ready before.
func (c *Context) activity(f *openFile) uint64 {
	switch {
	case f == nil:
		return 0
	case f.kind == fkTimer:
		return uint64(f.timer.next)
	case f.reads() || f.writes() || f.kind == fkSocket:
		n := c.pipeSeq[f.pipeID] + c.pipeSeq[f.peerPipe]
		f.sock.outsides(func(o *outside) {
			_, _, events, _ := o.state()
			n += events
		})
		return n
	}
	return f.seq
}

// wrote records that data went into a pipe's or socket's queue.
func (c *Context) wrote(queue int) { set(&c.pipeSeq, queue, c.pipeSeq[queue]+1) }

const epollEventSize = 16 // not packed on arm64

// canPoll reports whether the file can be waited for: the plain ones are always ready,
// and epoll does not take them.
func (f *openFile) canPoll() bool {
	switch f.kind {
	case fkNormal, fkNull, fkZero, fkDir:
		return false
	case fkRandom:
		return f.path == "/dev/random"
	}
	return true
}

func sysEpollCtl(c *Context, a [6]uint64) int64 {
	ep, op, fd := c.fdTable()[int32(a[0])], a[1], int32(a[2])
	if ep == nil || c.fdTable()[fd] == nil && (fd < 0 || fd > 2) {
		return -EBADF
	}
	if f := c.fdTable()[fd]; f != nil && !f.canPoll() {
		return -EPERM
	}
	if ep.kind != fkEpoll || int32(a[0]) == fd {
		return -EINVAL
	}
	at := -1
	for i, it := range ep.epoll {
		if it.fd == fd {
			at = i
		}
	}
	var ev epollEvent
	if op != 2 {
		b, err := c.B.MemRead(a[3], epollEventSize)
		if err != nil {
			return -EFAULT
		}
		ev = epollEvent{binary.LittleEndian.Uint32(b), binary.LittleEndian.Uint64(b[8:])}
	}
	switch op {
	case 1: // EPOLL_CTL_ADD
		if at >= 0 {
			return -EEXIST
		}
		ep.epoll = append(ep.epoll[:len(ep.epoll):len(ep.epoll)], epollItem{fd: fd, epollEvent: ev})
	case 2: // EPOLL_CTL_DEL
		if at < 0 {
			return -ENOENT
		}
		ep.epoll = append(ep.epoll[:at:at], ep.epoll[at+1:]...)
	case 3: // EPOLL_CTL_MOD
		if at < 0 {
			return -ENOENT
		}
		ep.epoll = append([]epollItem(nil), ep.epoll...)
		ep.epoll[at] = epollItem{fd: fd, epollEvent: ev}
	default:
		return -EINVAL
	}
	return 0
}

// epollReady is what epoll_wait would report. With take, it is being reported:
// edge-triggered and one-shot entries remember that.
func (c *Context) epollReady(ep *openFile, limit int, take bool) []epollEvent {
	var out []epollEvent
	if take {
		ep.epoll = append([]epollItem(nil), ep.epoll...)
	}
	for i, it := range ep.epoll {
		if c.fdTable()[it.fd] == ep { // an epoll that watches itself through a dup
			continue
		}
		ev := c.revents(it.fd)
		if ev&pollNval != 0 { // closed: Linux drops it from the set
			continue
		}
		if it.events&^(epollET|epollOneshot) == 0 && it.reported {
			continue // one-shot, and it was
		}
		ev &= it.events | pollErr | pollHup
		at := c.activity(c.fdTable()[it.fd])
		if it.events&epollET != 0 && it.reported && at == it.seenAt && ev&^it.seen == 0 {
			if take {
				ep.epoll[i].seen = ev
			}
			continue
		}
		if ev == 0 || len(out) == limit {
			continue
		}
		out = append(out, epollEvent{ev, it.data})
		if take {
			ep.epoll[i].seen, ep.epoll[i].seenAt, ep.epoll[i].reported = ev, at, true
			if it.events&epollOneshot != 0 {
				ep.epoll[i].events &= epollET | epollOneshot
			}
		}
	}
	return out
}

func sysEpollPwait(c *Context, a [6]uint64) int64 {
	ep, limit := c.fdTable()[int32(a[0])], int(int32(a[2]))
	switch {
	case ep == nil:
		return -EBADF
	case ep.kind != fkEpoll || limit <= 0:
		return -EINVAL
	}
	var b []byte
	ready := c.epollReady(ep, limit, false)
	for _, ev := range ready {
		b = binary.LittleEndian.AppendUint64(b, uint64(ev.events))
		b = binary.LittleEndian.AppendUint64(b, ev.data)
	}
	if len(b) > 0 && c.B.MemWrite(a[1], b) != nil {
		return -EFAULT
	}
	if !c.peeking {
		c.epollReady(ep, limit, true)
	}
	return int64(len(ready))
}

func sysPpoll(c *Context, a [6]uint64) int64 {
	n := a[1]
	if n > maxPollFds {
		return -EINVAL
	}
	b, err := c.B.MemRead(a[0], n*8)
	if err != nil {
		return -EFAULT
	}
	var ready int64
	for p := b; len(p) > 0; p = p[8:] {
		fd, events := int32(binary.LittleEndian.Uint32(p)), uint32(binary.LittleEndian.Uint16(p[4:]))
		var ev uint32
		if fd >= 0 {
			ev = c.revents(fd) & (events | pollErr | pollHup | pollNval)
		}
		binary.LittleEndian.PutUint16(p[6:], uint16(ev))
		if ev != 0 {
			ready++
		}
	}
	if n > 0 && c.B.MemWrite(a[0], b) != nil {
		return -EFAULT
	}
	return ready
}

// fdSetSize is the bytes that a set of n descriptors takes: whole longs.
func (c *Context) fdSetSize(n int32) uint64 {
	bits := 8 * c.word()
	return (uint64(n) + bits - 1) / bits * c.word()
}

func sysPselect6(c *Context, a [6]uint64) int64 {
	n := int32(a[0])
	if n < 0 || n > maxPollFds {
		return -EINVAL
	}
	size := c.fdSetSize(n)
	// What each set asks for; poll's POLLHUP and POLLERR count as readable.
	wants := [3]uint32{pollIn | pollHup | pollErr, pollOut | pollErr, 0}
	var sets [3][]byte
	for i := range sets {
		if a[1+i] == 0 || size == 0 {
			continue
		}
		b, err := c.B.MemRead(a[1+i], size)
		if err != nil {
			return -EFAULT
		}
		sets[i] = b
	}
	var ready int64
	for i, b := range sets {
		for fd := int32(0); b != nil && fd < n; fd++ {
			bit := byte(1) << (fd % 8)
			if b[fd/8]&bit == 0 {
				continue
			}
			switch ev := c.revents(fd); {
			case ev&pollNval != 0:
				return -EBADF
			case ev&wants[i] != 0:
				ready++
			default:
				b[fd/8] &^= bit
			}
		}
	}
	for i, b := range sets {
		if b != nil && c.B.MemWrite(a[1+i], b) != nil {
			return -EFAULT
		}
	}
	return ready
}

// Poll answers ppoll, pselect6 or epoll_pwait for the state of the moment.
// again is true when nothing is ready and the caller would wait. Until then the
// guest's arguments are left as they are, so that the call can be repeated.
func (c *Context) Poll(num uint64, a [6]uint64) (ret int64, again bool) {
	if num == SYS_pselect6 {
		// An empty answer clears the sets it was asked about.
		var saved [3][]byte
		size := c.fdSetSize(max(0, min(int32(a[0]), maxPollFds)))
		for i := range saved {
			if a[1+i] != 0 && size != 0 {
				saved[i], _ = c.B.MemRead(a[1+i], size)
			}
		}
		if ret = sysPselect6(c, a); ret == 0 {
			for i, b := range saved {
				if len(b) > 0 {
					_ = c.B.MemWrite(a[1+i], b)
				}
			}
		}
		return ret, ret == 0
	}
	c.peeking = true
	ret = table[num](c, a)
	c.peeking = false
	return ret, ret == 0
}

// PollTimeout is how long the call may wait; forever if negative.
func (c *Context) PollTimeout(num uint64, a [6]uint64) time.Duration {
	if num == SYS_epoll_pwait {
		if ms := int32(a[3]); ms >= 0 {
			return time.Duration(ms) * time.Millisecond
		}
		return -1
	}
	if c.Arm32 && a[5]&inlineTimeout != 0 {
		return time.Duration(a[5]&^inlineTimeout) * time.Microsecond
	}
	at := a[2]
	if num == SYS_pselect6 {
		at = a[4]
	}
	if at == 0 {
		return -1
	}
	w, ok := c.words(at, 2)
	if !ok {
		return 0
	}
	sec, nsec := w[0], w[1]
	const day = 24 * 60 * 60 // enough, and far from overflowing
	return time.Duration(min(sec, day))*time.Second + time.Duration(min(nsec, uint64(time.Second)))
}

func sysIoctl(c *Context, a [6]uint64) int64 {
	fd := int32(a[0])
	f := c.fdTable()[fd]
	if f == nil && (fd < 0 || fd > 2) {
		return -EBADF
	}
	if f != nil && f.kind == fkBinder {
		return c.binderIoctl(f, uint32(a[1]), a[2])
	}
	const (
		fionread = 0x541b
		fionbio  = 0x5421
		fioclex  = 0x5451
		fionclex = 0x5450
	)
	if f != nil && f.sock != nil && f.sock.family != afUnixFamily && uint32(a[1])>>8 == 0x89 {
		return c.interfaceIoctl(uint32(a[1]), a[2])
	}
	switch uint32(a[1]) {
	case fionbio:
		b, err := c.B.MemRead(a[2], 4)
		if err != nil {
			return -EFAULT
		}
		if f != nil {
			if f.flags &^= oNONBLOCK; binary.LittleEndian.Uint32(b) != 0 {
				f.flags |= oNONBLOCK
			}
		}
		return 0
	case fioclex, fionclex:
		set(&c.cloexec, fd, uint32(a[1]) == fioclex)
		return 0
	case fionread:
		n := 0
		switch {
		case f == nil:
		case f.kind == fkInotify:
			for _, ev := range f.inotify.events {
				n += len(ev.bytes())
			}
		case f.kind == fkSocket && f.sock != nil:
			n = c.unread(f)
		case f.reads() || f.writes() || f.kind == fkSocket:
			n = len(c.pipes[f.pipeID])
		case f.kind == fkEvent || f.kind == fkEpoll:
			return -ENOTTY
		default:
			n = max(0, len(c.fileData(f))-int(f.pos))
		}
		if err := c.B.MemWrite(a[2], binary.LittleEndian.AppendUint32(nil, uint32(n))); err != nil {
			return -EFAULT
		}
		return 0
	}
	switch {
	case f == nil:
	case f.kind == fkRandom && uint32(a[1]) == rndGetEntCnt:
		// arc4random kills the process if the entropy pool does not answer.
		if err := c.B.MemWrite(a[2], binary.LittleEndian.AppendUint32(nil, 256)); err != nil {
			return -EFAULT
		}
		return 0
	case f.unlinkedFrom == "/dev/ashmem":
		return c.ashmemIoctl(f, uint32(a[1]), a[2])
	}
	// No other device is emulated, and answering 0 would claim that the caller's buffer
	// was filled in.
	return -ENOTTY
}

const (
	rndGetEntCnt = 0x80045200

	ashmemSetName   = 0x41007701
	ashmemGetName   = 0x81007702
	ashmemSetSize   = 0x40087703
	ashmemSetSize32 = 0x40047703 // the size of a long is part of the number
	ashmemGetSize   = 0x7704
	ashmemSetProt   = 0x40087705
	ashmemSetProt32 = 0x40047705
	ashmemGetProt   = 0x7706
	ashmemPin       = 0x40087707
	ashmemUnpin     = 0x40087708
	ashmemPinStatus = 0x7709
	ashmemNameLen   = 256
)

// ashmemIoctl services a shared-memory region (linux/ashmem.h).
func (c *Context) ashmemIoctl(f *openFile, req uint32, arg uint64) int64 {
	switch req {
	case ashmemSetName:
		b, err := c.B.MemRead(arg, 1)
		var name []byte
		for ; err == nil && b[0] != 0 && len(name) < ashmemNameLen-1; b, err = c.B.MemRead(arg+uint64(len(name)), 1) {
			name = append(name, b[0])
		}
		if err != nil {
			return -EFAULT
		}
		f.ashName = string(name)
	case ashmemGetName:
		name := f.ashName
		if name == "" {
			name = "dev/ashmem"
		}
		if c.B.MemWrite(arg, append([]byte(name), 0)) != nil {
			return -EFAULT
		}
	case ashmemSetSize, ashmemSetSize32:
		f.ashSize = int64(arg)
	case ashmemGetSize:
		return f.ashSize
	case ashmemGetProt:
		return int64(emu.ProtAll &^ f.ashTaken)
	case ashmemSetProt, ashmemSetProt32:
		if int(arg)&f.ashTaken != 0 { // what was taken does not come back
			return -EINVAL
		}
		f.ashTaken = emu.ProtAll &^ int(arg)
	case ashmemPin, ashmemUnpin, ashmemPinStatus:
	default:
		return -ENOTTY
	}
	return 0
}
