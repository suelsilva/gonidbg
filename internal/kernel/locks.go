package kernel

import (
	"encoding/binary"
	"math"
	"slices"
)

// Locks on files, of three kinds: those of a process, on parts of a file (F_SETLK); those of
// an open file, on parts too (F_OFD_SETLK); and those of an open file on all of it (flock),
// which know nothing of the others.

type fileLock struct {
	file     *openFile
	owner    int // the process; 0 if it is the open file's
	write    bool
	from, to int64 // the first and the last byte
}

// wholeLock is one of flock's.
type wholeLock struct {
	file      *openFile
	exclusive bool
}

const (
	lockRead, lockWrite, lockNone = 0, 1, 2 // F_RDLCK, F_WRLCK, F_UNLCK
	lockShared, lockExclusive     = 1, 2    // LOCK_SH, LOCK_EX
	lockNow, lockRelease          = 4, 8    // LOCK_NB, LOCK_UN
)

// sameFile reports whether two open files are of one file.
func sameFile(a, b *openFile) bool {
	return a == b || a.path == b.path && a.kind == b.kind && a.pipeID == b.pipeID && a.kind != fkSocket && a.unlinkedFrom == b.unlinkedFrom
}

func (l *fileLock) sameOwner(m *fileLock) bool {
	return l.owner == m.owner && (l.owner != 0 || l.file == m.file)
}

func (l *fileLock) overlaps(m *fileLock) bool {
	return sameFile(l.file, m.file) && l.from <= m.to && m.from <= l.to
}

// against is the first lock that does not let there be this one.
func (c *Context) against(l *fileLock) *fileLock {
	for i := range c.locks {
		if m := &c.locks[i]; (l.write || m.write) && !l.sameOwner(m) && l.overlaps(m) {
			return m
		}
	}
	return nil
}

// put gives the owner of l that part of the file, or takes it away. There is no other in
// the way.
func (c *Context) putLock(l fileLock, none bool) {
	var out []fileLock
	at := len(c.locks)
	place := -1
	for _, m := range c.locks {
		if !m.sameOwner(&l) || !sameFile(m.file, l.file) {
			out = append(out, m)
			continue
		}
		if place < 0 {
			place = len(out)
		}
		joins := !none && m.write == l.write && m.from <= addOne(l.to) && l.from <= addOne(m.to)
		switch {
		case joins:
			l.from, l.to = min(l.from, m.from), max(l.to, m.to)
		case m.to < l.from || l.to < m.from:
			out = append(out, m)
		default: // what is left of it at both sides
			if m.from < l.from {
				left := m
				left.to = l.from - 1
				out = append(out, left)
			}
			if m.to > l.to {
				right := m
				right.from = l.to + 1
				out = append(out, right)
			}
		}
	}
	if !none {
		if place < 0 {
			place = min(at, len(out))
		}
		for place < len(out) && out[place].sameOwner(&l) && sameFile(out[place].file, l.file) && out[place].from < l.from {
			place++
		}
		out = slices.Insert(out, place, l)
	}
	c.locks = out
}

func addOne(v int64) int64 {
	if v == math.MaxInt64 {
		return v
	}
	return v + 1
}

// size is that of a file for SEEK_END.
func (c *Context) lengthOf(f *openFile) int64 {
	if f.writable {
		return int64(len(c.wstore()[f.path]))
	}
	return int64(len(f.data))
}

// lockCall is fcntl for a lock. The commands are those of the kernel, F_GETLK, F_SETLK and
// F_SETLKW and the F_OFD_ ones, and wide says that the structure has offsets of 64 bits.
func (c *Context) lockCall(f *openFile, cmd, at uint64, wide bool) int64 {
	l, kind, whence, err := c.readLock(f, cmd, at, wide)
	if err != 0 {
		return err
	}
	if cmd == 5 || cmd == 36 { // F_GETLK
		if kind == lockNone {
			return -EINVAL
		}
		m := c.against(&l)
		if m == nil {
			return c.writeLock(at, wide, lockNone, whence, -1, -1, -1)
		}
		size, pid, how := int64(0), m.owner, uint16(lockRead)
		if m.to != math.MaxInt64 {
			size = m.to - m.from + 1
		}
		if m.owner == 0 {
			pid = -1
		}
		if m.write {
			how = lockWrite
		}
		return c.writeLock(at, wide, how, 0, m.from, size, pid)
	}
	if kind != lockNone {
		if m := c.against(&l); m != nil {
			if (cmd == 7) && c.deadlock(&l, m) {
				return -EDEADLK
			}
			return -EAGAIN
		}
	}
	c.putLock(l, kind == lockNone)
	return 0
}

func (c *Context) readLock(f *openFile, cmd, at uint64, wide bool) (l fileLock, kind, whence uint16, err int64) {
	le := binary.LittleEndian
	n := uint64(16)
	if wide {
		n = 32
	}
	b, e := c.B.MemRead(at, n)
	if e != nil {
		return l, 0, 0, -EFAULT
	}
	kind, whence = le.Uint16(b), le.Uint16(b[2:])
	start, size, pid := int64(int32(le.Uint32(b[4:]))), int64(int32(le.Uint32(b[8:]))), le.Uint32(b[12:])
	if wide {
		start, size, pid = int64(le.Uint64(b[8:])), int64(le.Uint64(b[16:])), le.Uint32(b[24:])
	}
	l = fileLock{file: f, owner: c.Pid}
	if cmd >= 36 { // of the open file
		if l.owner = 0; pid != 0 {
			return l, 0, 0, -EINVAL
		}
	}
	switch whence {
	case 0:
	case 1:
		start += f.pos
	case 2:
		start += c.lengthOf(f)
	default:
		return l, 0, 0, -EINVAL
	}
	if start < 0 {
		return l, 0, 0, -EINVAL
	}
	l.from, l.to = start, math.MaxInt64
	switch {
	case size > 0:
		if start > math.MaxInt64-(size-1) {
			return l, 0, 0, -EOVERFLOW
		}
		l.to = start + size - 1
	case size < 0:
		if start+size < 0 {
			return l, 0, 0, -EINVAL
		}
		l.from, l.to = start+size, start-1
	}
	mode := f.flags & 3
	switch kind {
	case lockRead:
		if mode == oWRONLY && cmd != 5 && cmd != 36 {
			return l, 0, 0, -EBADF
		}
	case lockWrite:
		if l.write = true; mode == 0 && cmd != 5 && cmd != 36 {
			return l, 0, 0, -EBADF
		}
	case lockNone:
	default:
		return l, 0, 0, -EINVAL
	}
	return l, kind, whence, 0
}

func (c *Context) writeLock(at uint64, wide bool, kind, whence uint16, start, size int64, pid int) int64 {
	le := binary.LittleEndian
	b := le.AppendUint16(nil, kind)
	if kind == lockNone { // nothing else changes
		if c.B.MemWrite(at, b) != nil {
			return -EFAULT
		}
		return 0
	}
	b = le.AppendUint16(b, whence)
	if wide {
		b = le.AppendUint64(le.AppendUint64(append(b, 0, 0, 0, 0), uint64(start)), uint64(size))
	} else {
		if start > math.MaxInt32 || size > math.MaxInt32 {
			return -EOVERFLOW
		}
		b = le.AppendUint32(le.AppendUint32(b, uint32(start)), uint32(size))
	}
	if c.B.MemWrite(at, le.AppendUint32(b, uint32(pid))) != nil {
		return -EFAULT
	}
	return 0
}

// deadlock reports whether the owner of m waits, by way of others, for the process that
// wants l.
func (c *Context) deadlock(l, m *fileLock) bool {
	const most = 10
	for range most {
		if m == nil || m.owner == 0 {
			return false
		}
		if m.owner == l.owner {
			return true
		}
		waits, ok := c.lockWaits[m.owner]
		if !ok {
			return false
		}
		m = c.against(&waits)
	}
	return false
}

// waitToLock is what F_SETLKW and flock wait for.
func (c *Context) waitToLock(num uint64, a [6]uint64) (ready func() bool, ok bool) {
	f := c.fdTable()[int32(a[0])]
	if f == nil {
		return nil, false
	}
	pid := c.Pid
	if num == SYS_flock {
		op := a[1]
		if op&lockNow != 0 || op != lockShared && op != lockExclusive {
			return nil, false
		}
		c.dropWhole(f) // it lets go of the one it has before it waits for another
		return func() bool { return !c.keepsWhole(f, op == lockExclusive) }, true
	}
	cmd, wide := a[1], c.word() == 8
	if num == arm32Call|221 && cmd == 14 {
		cmd, wide = 7, true
	}
	if cmd != 7 && cmd != 38 {
		return nil, false
	}
	l, kind, _, err := c.readLock(f, cmd, a[2], wide || cmd == 38)
	if err != 0 || kind == lockNone {
		return nil, false
	}
	m := c.against(&l)
	if m == nil || cmd == 7 && c.deadlock(&l, m) {
		return nil, false
	}
	if cmd == 7 {
		set(&c.lockWaits, pid, l)
	}
	return func() bool {
		m := c.against(&l)
		if m == nil || cmd == 7 && c.deadlock(&l, m) {
			delete(c.lockWaits, pid)
			return true
		}
		return false
	}, true
}

// closeLocks lets go of what a process has on a file, one descriptor of which it closes:
// of all, whatever descriptor they were asked with.
func (c *Context) closeLocks(f *openFile) {
	if len(c.locks) > 0 {
		c.locks = slices.DeleteFunc(c.locks, func(l fileLock) bool { return l.owner == c.Pid && sameFile(l.file, f) })
	}
}

// releaseLocks lets go of what an open file has, which nobody has any longer.
func (c *Context) releaseLocks(f *openFile) {
	if len(c.locks) > 0 {
		c.locks = slices.DeleteFunc(c.locks, func(l fileLock) bool { return l.owner == 0 && l.file == f })
	}
	c.dropWhole(f)
}

func (c *Context) dropWhole(f *openFile) {
	if len(c.whole) > 0 {
		c.whole = slices.DeleteFunc(c.whole, func(l wholeLock) bool { return l.file == f })
	}
}

// keepsWhole reports whether another open file does not let f lock the file.
func (c *Context) keepsWhole(f *openFile, exclusive bool) bool {
	return slices.ContainsFunc(c.whole, func(l wholeLock) bool { return l.file != f && (exclusive || l.exclusive) && sameFile(l.file, f) })
}

func sysFlock(c *Context, a [6]uint64) int64 {
	f := c.fdTable()[int32(a[0])]
	op := a[1] &^ lockNow
	switch {
	case op != lockShared && op != lockExclusive && op != lockRelease:
		return -EINVAL
	case f == nil && int32(a[0]) >= 0 && int32(a[0]) <= 2:
		return 0
	case f == nil:
		return -EBADF
	}
	i := slices.IndexFunc(c.whole, func(l wholeLock) bool { return l.file == f })
	if i >= 0 && op != lockRelease && c.whole[i].exclusive == (op == lockExclusive) {
		return 0
	}
	c.dropWhole(f) // before it is known whether there can be the other
	if op == lockRelease {
		return 0
	}
	if c.keepsWhole(f, op == lockExclusive) {
		return -EAGAIN
	}
	c.whole = append(c.whole, wholeLock{f, op == lockExclusive})
	return 0
}
