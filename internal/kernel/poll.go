package kernel

import (
	"encoding/binary"
	"time"
)

// Readiness: what poll, select and epoll report. They answer for the state of
// the moment; waiting for it to change is the scheduler's part (PollTimeout).

const (
	pollIn   = 0x001
	pollOut  = 0x004
	pollErr  = 0x008
	pollHup  = 0x010
	pollNval = 0x020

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
	switch f.kind {
	case fkPipeR:
		var ev uint32
		if len(c.pipes[f.pipeID]) > 0 {
			ev = pollIn
		}
		if !c.pipeOpen(f.pipeID, fkPipeW) {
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
	case fkEpoll:
		if len(c.epollReady(f, 1)) > 0 {
			return pollIn
		}
		return 0
	}
	return pollIn | pollOut // a regular file never blocks
}

func (c *Context) pipeOpen(id, end int) bool {
	for _, f := range c.fdTable() {
		if f.pipeID == id && f.kind == end {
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
}

const epollEventSize = 16 // not packed on arm64

func sysEpollCtl(c *Context, a [6]uint64) int64 {
	ep, op, fd := c.fdTable()[int32(a[0])], a[1], int32(a[2])
	if ep == nil || c.fdTable()[fd] == nil && (fd < 0 || fd > 2) {
		return -EBADF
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
		ep.epoll = append(ep.epoll[:len(ep.epoll):len(ep.epoll)], epollItem{fd, ev})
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
		ep.epoll[at].epollEvent = ev
	default:
		return -EINVAL
	}
	return 0
}

func (c *Context) epollReady(ep *openFile, limit int) []epollEvent {
	var out []epollEvent
	for _, it := range ep.epoll {
		if c.fdTable()[it.fd] == ep { // an epoll that watches itself through a dup
			continue
		}
		ev := c.revents(it.fd)
		if ev&pollNval != 0 { // closed: Linux drops it from the set
			continue
		}
		if ev &= it.events | pollErr | pollHup; ev != 0 && len(out) < limit {
			out = append(out, epollEvent{ev, it.data})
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
	ready := c.epollReady(ep, limit)
	for _, ev := range ready {
		b = binary.LittleEndian.AppendUint64(b, uint64(ev.events))
		b = binary.LittleEndian.AppendUint64(b, ev.data)
	}
	if len(b) > 0 && c.B.MemWrite(a[1], b) != nil {
		return -EFAULT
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

func sysPselect6(c *Context, a [6]uint64) int64 {
	n := int32(a[0])
	if n < 0 || n > maxPollFds {
		return -EINVAL
	}
	size := uint64(n+63) / 64 * 8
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
		size := uint64(max(0, min(int32(a[0]), maxPollFds))+63) / 64 * 8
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
	ret = table[num](c, a)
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
	at := a[2]
	if num == SYS_pselect6 {
		at = a[4]
	}
	if at == 0 {
		return -1
	}
	b, err := c.B.MemRead(at, 16)
	if err != nil {
		return 0
	}
	sec, nsec := binary.LittleEndian.Uint64(b), binary.LittleEndian.Uint64(b[8:])
	const day = 24 * 60 * 60 // enough, and far from overflowing
	return time.Duration(min(sec, day))*time.Second + time.Duration(min(nsec, uint64(time.Second)))
}

func sysIoctl(c *Context, a [6]uint64) int64 {
	fd := int32(a[0])
	f := c.fdTable()[fd]
	if f == nil && (fd < 0 || fd > 2) {
		return -EBADF
	}
	const (
		fionread = 0x541b
		fionbio  = 0x5421
		fioclex  = 0x5451
		fionclex = 0x5450
	)
	switch uint32(a[1]) {
	case fionbio, fioclex, fionclex:
		return 0
	case fionread:
		n := 0
		switch {
		case f == nil:
		case f.kind == fkPipeR || f.kind == fkPipeW:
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
	ashmemGetSize   = 0x7704
	ashmemSetProt   = 0x40087705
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
	case ashmemSetSize:
		f.ashSize = int64(arg)
	case ashmemGetSize:
		return f.ashSize
	case ashmemGetProt:
		return 7 // PROT_READ|WRITE|EXEC: nothing was taken away
	case ashmemSetProt, ashmemPin, ashmemUnpin, ashmemPinStatus:
	default:
		return -ENOTTY
	}
	return 0
}
