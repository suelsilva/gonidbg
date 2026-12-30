package kernel

import (
	"cmp"
	"encoding/binary"
)

// Calls about processes, and what an application is refused.

// ownProcess checks a process id.
func (c *Context) ownProcess(id uint64) int64 {
	switch pid := int(int32(id)); {
	case c.processOf(pid) != nil && !c.processOf(pid).ended:
		return 0
	case pid == c.Pid, c.HasThread != nil && c.HasThread(pid):
		return 0
	case pid == 1:
		return -EPERM
	}
	return -ESRCH
}

// processVM copies between two lists of ranges, one of them of another process or not.
func processVM(write bool) Handler {
	return func(c *Context, a [6]uint64) int64 { // pid, local, count, remote, count, flags
		if a[5] != 0 || a[2] > 1024 || a[4] > 1024 {
			return -EINVAL
		}
		local, err := c.iovecs(a[1], a[2])
		if err != 0 {
			return err
		}
		remote, err := c.iovecs(a[3], a[4])
		if err != 0 {
			return err
		}
		if r := c.ownProcess(a[0]); r != 0 {
			return r
		}
		other := cmp.Or(c.processOf(int(int32(a[0]))), &c.Process)
		if !c.MayTrace(other) {
			return -EPERM
		}
		from, to := remote, local
		if write {
			from, to = local, remote
		}
		var done int64
		for len(from) > 0 && len(to) > 0 {
			const page = 4096
			n := min(from[0].len, to[0].len, page-remoteOffset(remote)%page)
			if n > 0 {
				may := true
				if len(remote) > 0 {
					c.within(other, func() { may = c.allows(remote[0].base, write) })
				}
				if !may {
					break
				}
				var d []byte
				var err error
				read := func() { d, err = c.B.MemRead(from[0].base, n) }
				store := func() { err = c.B.MemWrite(to[0].base, d) }
				if write {
					read()
				} else {
					c.within(other, read)
				}
				if err != nil {
					break
				}
				if write {
					c.within(other, store)
				} else {
					store()
				}
				if err != nil {
					break
				}
			}
			for _, v := range []*[]iovec{&from, &to} {
				if (*v)[0].base += n; true {
					(*v)[0].len -= n
				}
				if (*v)[0].len == 0 {
					*v = (*v)[1:]
				}
			}
			if remote = from; write {
				remote = to
			}
			done += int64(n)
		}
		if done == 0 && len(from) > 0 && len(to) > 0 {
			return -EFAULT
		}
		return done
	}
}

func remoteOffset(v []iovec) uint64 {
	if len(v) == 0 {
		return 0
	}
	return v[0].base
}

// allows reports whether the protection of the page at addr lets it be read or written.
func (c *Context) allows(addr uint64, write bool) bool {
	r, ok := c.Mem.Find(addr)
	if !ok {
		return true // not from mmap; whether it is there is seen when it is used
	}
	need := 1
	if write {
		need = 2
	}
	return r.Prot&need != 0
}

func sysPidfdOpen(c *Context, a [6]uint64) int64 {
	switch pid := int(int32(a[0])); {
	case a[1]&^oNONBLOCK != 0, pid <= 0:
		return -EINVAL
	case c.processOf(pid) == nil:
		return -ESRCH
	}
	fd := c.allocFd(&openFile{path: "anon_inode:[pidfd]", kind: fkPidfd, pipeID: int(int32(a[0])), flags: uint32(a[1])})
	set(&c.cloexec, fd, true)
	return int64(fd)
}

func (c *Context) isPidfd(fd uint64) bool {
	f := c.fdTable()[int32(fd)]
	return f != nil && f.kind == fkPidfd
}

func sysPidfdSendSignal(c *Context, a [6]uint64) int64 { // pidfd, signal, info, flags
	switch {
	case a[3] != 0:
		return -EINVAL
	case !c.isPidfd(a[0]):
		return -EBADF
	case a[2] != 0:
		return sysRtSigqueueinfo(c, [6]uint64{uint64(c.files[int32(a[0])].pipeID), a[1], a[2]})
	}
	return sysKill(c, [6]uint64{uint64(c.files[int32(a[0])].pipeID), a[1]})
}

func sysPidfdGetfd(c *Context, a [6]uint64) int64 {
	if a[2] != 0 {
		return -EINVAL
	}
	if !c.isPidfd(a[0]) {
		return -EBADF
	}
	of := c.processOf(c.files[int32(a[0])].pipeID)
	if of == nil || of.ended {
		return -ESRCH
	}
	f := of.files[int32(a[1])]
	if f == nil {
		return -EBADF
	}
	fd := c.allocFd(f)
	set(&c.cloexec, fd, true)
	return int64(fd)
}

func sysProcessMadvise(c *Context, a [6]uint64) int64 { // pidfd, iovec, count, advice, flags
	if a[4] != 0 {
		return -EINVAL
	}
	if _, err := c.iovecs(a[1], a[2]); err != 0 {
		return err
	}
	if !c.isPidfd(a[0]) {
		return -EBADF
	}
	const willNeed, cold, pageOut = 3, 20, 21
	if a[3] != willNeed && a[3] != cold && a[3] != pageOut {
		return -EINVAL
	}
	return -EPERM // it takes CAP_SYS_NICE, even on oneself
}

func sysMlock2(c *Context, a [6]uint64) int64 {
	if a[2]&^1 != 0 {
		return -EINVAL
	}
	return table[SYS_mlock](c, a)
}

// ---- capabilities: none

const (
	capVersion1 = 0x19980330
	capVersion2 = 0x20071026
	capVersion3 = 0x20080522
)

// capHeader checks a cap_user_header_t and returns how many 32-bit sets go with it.
func (c *Context) capHeader(at uint64) (sets uint64, err int64) {
	b, fault := c.B.MemRead(at, 8)
	if fault != nil {
		return 0, -EFAULT
	}
	switch binary.LittleEndian.Uint32(b) {
	case capVersion1:
		sets = 1
	case capVersion2, capVersion3:
		sets = 2
	default:
		if c.B.MemWrite(at, binary.LittleEndian.AppendUint32(nil, capVersion3)) != nil {
			return 0, -EFAULT
		}
		return 0, -EINVAL
	}
	if pid := binary.LittleEndian.Uint32(b[4:]); !c.knownTask(uint64(pid)) {
		return 0, -ESRCH
	}
	return sets, 0
}

func sysCapget(c *Context, a [6]uint64) int64 {
	sets, err := c.capHeader(a[0])
	if a[1] == 0 && (err == 0 || err == -EINVAL) { // only asking for the version
		return 0
	}
	if err != 0 {
		return err
	}
	if c.B.MemWrite(a[1], make([]byte, 12*sets)) != nil {
		return -EFAULT
	}
	return 0
}

func sysCapset(c *Context, a [6]uint64) int64 {
	sets, err := c.capHeader(a[0])
	if err != 0 {
		return err
	}
	b, fault := c.B.MemRead(a[1], 12*sets)
	if fault != nil {
		return -EFAULT
	}
	for _, v := range b {
		if v != 0 {
			return -EPERM
		}
	}
	return 0
}

// ---- the clock's discipline

// adjtimex fills in struct timex for a clock that nothing keeps in step.
func (c *Context) adjtimex(at uint64) int64 {
	modes, err := c.B.MemRead(at, 4)
	if err != nil {
		return -EFAULT
	}
	if binary.LittleEndian.Uint32(modes) != 0 {
		return -EPERM
	}
	const unsynchronized, timeError = 0x40, 5
	now := c.Now()
	// modes, offset, freq, maxerror, esterror, status, constant, precision, tolerance,
	// time, tick; the ints have the room of a long.
	if err := c.putWords(at, 0, 0, 0, 16000000, 16000000, unsynchronized, 2, 1, 32768000,
		uint64(now.Unix()), uint64(now.Nanosecond()/1000), 10000); err != 0 {
		return err
	}
	return timeError
}

func sysClockAdjtime(c *Context, a [6]uint64) int64 {
	if a[0] != clockRealtime {
		return -EOPNOTSUPP
	}
	return c.adjtimex(a[1])
}

// ---- namespaces

func sysUnshare(_ *Context, a [6]uint64) int64 {
	const (
		filesystem, files, semaphores = 0x200, 0x400, 0x40000
		namespaces                    = 0x7e020080
	)
	switch {
	case a[0]&^(filesystem|files|semaphores|namespaces) != 0:
		return -EINVAL
	case a[0]&namespaces != 0:
		return -EPERM
	}
	return 0
}

func sysSetns(c *Context, a [6]uint64) int64 {
	if r := onFd(c, a); r != 0 {
		return r
	}
	return -EINVAL // no file here is a namespace
}
