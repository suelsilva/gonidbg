package kernel

import (
	"encoding/binary"
	"slices"
)

// What goes through a Unix socket besides bytes: descriptors, and who sends.

type ucred struct {
	pid      int
	uid, gid uint32
}

// nobody is who sent what does not say it.
var nobody = ucred{0, 65534, 65534}

func (c *Context) credentials() ucred { return ucred{c.Pid, c.User(), c.User()} }

// attachment is what went along with a message.
type attachment struct {
	at, end int64 // the bytes of the message, counted from the first that the queue had
	files   []*openFile
	who     ucred
}

// sideband is what went along with the messages of a queue of Context.pipes.
type sideband struct {
	read int64 // bytes that have left the queue
	list []attachment
}

const (
	scmRights, scmCredentials = 1, 2
	msgCtrunc                 = 8
	msgCmsgCloexec            = 0x40000000
	soPasscred                = 16
	maxPassedFiles            = 253
)

// headerSize is that of a struct cmsghdr, which is also what its size is rounded to.
func (c *Context) headerSize() (size, align uint64) { return c.word() + 8, c.word() }

// controlOf reads what a sendmsg sends besides the data.
func (c *Context) controlOf(at, size uint64) (*attachment, int64) {
	const most = 1<<31 - 1
	head, align := c.headerSize()
	if size > most {
		return nil, -ENOBUFS
	}
	if size < head {
		return nil, 0
	}
	b, err := c.B.MemRead(at, size)
	if err != nil {
		return nil, -EFAULT
	}
	out := &attachment{who: c.credentials()}
	said := false
	le := binary.LittleEndian
	for uint64(len(b)) >= head {
		n := uint64(le.Uint32(b))
		if c.word() == 8 {
			n = le.Uint64(b)
		}
		if n < head || n > uint64(len(b)) {
			return nil, -EINVAL
		}
		level, kind, data := le.Uint32(b[head-8:]), le.Uint32(b[head-4:]), b[head:n]
		next := min((n+align-1)&^(align-1), uint64(len(b)))
		b = b[next:]
		if level != solSocket {
			continue
		}
		switch kind {
		case scmRights:
			if len(out.files)+len(data)/4 > maxPassedFiles {
				return nil, -EINVAL
			}
			for ; len(data) >= 4; data = data[4:] {
				fd := int32(le.Uint32(data))
				f := c.fdTable()[fd]
				if f == nil && fd >= 0 && fd <= 2 {
					f = &openFile{path: "/dev/null", kind: fkNull}
				}
				if f == nil {
					return nil, -EBADF
				}
				out.files = append(out.files, f)
			}
		case scmCredentials:
			if len(data) != 12 {
				return nil, -EINVAL
			}
			w := ucred{int(int32(le.Uint32(data))), le.Uint32(data[4:]), le.Uint32(data[8:])}
			if w != c.credentials() {
				return nil, -EPERM
			}
			said = true
		default:
			return nil, -EINVAL
		}
	}
	if !said && len(out.files) == 0 {
		return nil, 0
	}
	if !said {
		out.who = nobody
	}
	return out, 0
}

// takeWith is what the call that sends now sends along, for a message from f to a socket
// that asks who it is from, or does not. nil: nothing.
func (c *Context) takeWith(f *openFile, asks bool) *attachment {
	w := c.with
	c.with = nil
	if f.passCred || asks {
		if w == nil {
			w = &attachment{}
		}
		w.who = c.credentials()
	}
	return w
}

// asks reports whether who reads a queue wants to know who writes.
func (c *Context) asks(queue int) bool {
	for f := range c.allFiles() {
		if f.kind == fkSocket && f.pipeID == queue && f.passCred {
			return true
		}
	}
	return false
}

// attach records what went along with the last n bytes of a queue.
func (c *Context) attach(queue, n int, w *attachment) {
	if w == nil {
		return
	}
	s := c.controls[queue]
	if s == nil {
		s = &sideband{}
		set(&c.controls, queue, s)
	}
	w.end = s.read + int64(len(c.pipes[queue]))
	w.at = w.end - int64(n)
	s.list = append(s.list, *w)
}

// upTo is how much of n bytes at the start of a queue of a stream a call takes: descriptors
// end it, and another sender does if who reads asks for it.
func (s *sideband) upTo(n int, asks bool) int {
	who, first := nobody, true
	pos := s.read
	for _, a := range s.list {
		if a.at >= s.read+int64(n) {
			break
		}
		if asks {
			if a.at > pos { // bytes that nobody signed
				if !first && who != nobody {
					return int(pos - s.read)
				}
				who, first = nobody, false
			}
			if !first && a.who != who {
				return int(max(a.at, s.read) - s.read)
			}
			who, first = a.who, false
		}
		pos = a.end
		if len(a.files) > 0 {
			return int(min(a.end-s.read, int64(n)))
		}
	}
	if asks && !first && who != nobody && pos < s.read+int64(n) {
		return int(pos - s.read)
	}
	return n
}

// detach is what comes along with the first n bytes of a queue, which leave it unless they
// are only looked at.
func (c *Context) detach(queue, n int, peek bool) (files []*openFile, who ucred) {
	who = nobody
	s := c.controls[queue]
	if s == nil {
		return nil, who
	}
	end := s.read + int64(n)
	for i, a := range s.list {
		if a.at >= end {
			break
		}
		if a.at <= s.read {
			who = a.who
		}
		files = append(files, a.files...)
		if !peek {
			s.list[i].files = nil
		}
	}
	if peek {
		return slices.Clone(files), who
	}
	s.read = end
	s.list = slices.DeleteFunc(s.list, func(a attachment) bool { return a.end <= end })
	return files, who
}

// arrival is what came along with what a call receives.
type arrival struct {
	files []*openFile
	who   ucred
}

// lose drops what a call received and has no place for.
func (c *Context) lose(files []*openFile) {
	for _, f := range files {
		c.release(f)
	}
}

// dropMessages loses what was on its way to a socket that has gone.
func (c *Context) dropMessages(f *openFile) {
	if f.kind != fkSocket {
		return
	}
	var lost []*openFile
	if s := c.controls[f.pipeID]; s != nil {
		delete(c.controls, f.pipeID)
		for _, a := range s.list {
			lost = append(lost, a.files...)
		}
	}
	if f.sock != nil {
		for _, x := range f.sock.inbox {
			if x.with != nil {
				lost = append(lost, x.with.files...)
			}
		}
		f.sock.inbox = nil
	}
	c.lose(lost)
}

// inFlight gives the files that are on their way through a socket.
func (c *Context) inFlight(yield func(*openFile) bool) bool {
	for _, s := range c.controls {
		for _, a := range s.list {
			for _, f := range a.files {
				if !yield(f) {
					return false
				}
			}
		}
	}
	return true
}

// putControl writes what came along where a recvmsg wants it. It returns how much of the
// buffer it took, and the flags for it.
func (c *Context) putControl(f *openFile, at, room uint64, came arrival, flags uint64) (used uint64, out uint32, err int64) {
	head, align := c.headerSize()
	le := binary.LittleEndian
	put := func(kind uint32, data []byte) bool {
		var b []byte
		size := head + uint64(len(data))
		if c.word() == 8 {
			b = le.AppendUint64(b, size)
		} else {
			b = le.AppendUint32(b, uint32(size))
		}
		b = append(le.AppendUint32(le.AppendUint32(b, solSocket), kind), data...)
		if c.B.MemWrite(at+used, b[:min(uint64(len(b)), room-used)]) != nil {
			return false
		}
		used += min((size+align-1)&^(align-1), room-used)
		return true
	}
	if f.passCred {
		b := le.AppendUint32(le.AppendUint32(le.AppendUint32(nil, uint32(came.who.pid)), came.who.uid), came.who.gid)
		switch {
		case room < head:
			out |= msgCtrunc
		default:
			if room < head+uint64(len(b)) {
				out |= msgCtrunc
				b = b[:room-head]
			}
			if !put(scmCredentials, b) {
				return used, out, -EFAULT
			}
		}
	}
	if len(came.files) == 0 {
		return used, out, 0
	}
	fits := 0
	if room-used > head {
		fits = int((room - used - head) / 4)
	}
	fits = min(fits, len(came.files), c.freeDescriptors())
	var b []byte
	for _, x := range came.files[:fits] {
		fd := c.allocFd(x)
		if flags&msgCmsgCloexec != 0 {
			set(&c.cloexec, fd, true)
		}
		b = le.AppendUint32(b, uint32(fd))
	}
	if fits > 0 && !put(scmRights, b) {
		return used, out, -EFAULT
	}
	if fits < len(came.files) {
		out |= msgCtrunc
	}
	rest := came.files[fits:]
	c.came.files = nil
	c.lose(rest)
	return used, out, 0
}
