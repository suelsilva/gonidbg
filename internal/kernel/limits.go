package kernel

import (
	"encoding/binary"
	"math"
)

// The limits of a process on what it uses.

const (
	limitFileSize = 1
	limitFiles    = 7
	limitCount    = 16
	noLimit       = ^uint64(0)
)

// Limit is a resource limit, soft and hard.
func (c *Context) Limit(resource uint64) (cur, max uint64) { return c.limitOf(&c.Process, resource) }

func (c *Context) limitOf(p *Process, resource uint64) (cur, max uint64) {
	if l, ok := p.limits[resource]; ok {
		return l[0], l[1]
	}
	if l, ok := c.Limits[resource]; ok {
		return l[0], l[1]
	}
	switch resource {
	case 3: // RLIMIT_STACK
		return 8 << 20, 8 << 20
	case limitFiles:
		return 1024, 4096
	case 13: // RLIMIT_NICE: down to -20, for every process that init starts
		return 40, 40
	}
	return noLimit, noLimit
}

func (c *Context) setLimit(p *Process, resource, cur, max uint64) int64 {
	if cur > max {
		return -EINVAL
	}
	const mostFiles = 1 << 20 // fs.nr_open
	if resource == limitFiles && max > mostFiles {
		return -EPERM
	}
	if _, hard := c.limitOf(p, resource); max > hard {
		return -EPERM
	}
	set(&p.limits, resource, [2]uint64{cur, max})
	return 0
}

// longLimit makes of a limit in a long of 32 bits, where all ones are none, one of 64.
func (c *Context) longLimit(v uint64) uint64 {
	if c.word() == 4 && uint32(v) == math.MaxUint32 {
		return noLimit
	}
	return v
}

func sysGetrlimit(c *Context, a [6]uint64) int64 {
	if a[0] >= limitCount {
		return -EINVAL
	}
	cur, max := c.Limit(a[0])
	if c.word() == 4 {
		cur, max = min(cur, math.MaxUint32), min(max, math.MaxUint32)
	}
	return c.putWords(a[1], cur, max)
}

func sysSetrlimit(c *Context, a [6]uint64) int64 {
	w, ok := c.words(a[1], 2)
	switch {
	case !ok:
		return -EFAULT
	case a[0] >= limitCount:
		return -EINVAL
	}
	return c.setLimit(&c.Process, a[0], c.longLimit(w[0]), c.longLimit(w[1]))
}

func sysPrlimit64(c *Context, a [6]uint64) int64 {
	pid, resource, from, to := int(int32(a[0])), a[1], a[2], a[3]
	le := binary.LittleEndian
	if resource >= limitCount {
		return -EINVAL
	}
	p := &c.Process
	if pid != 0 && pid != c.Pid {
		if p = c.processOf(pid); p == nil {
			if p = &c.Process; !c.knownTask(uint64(pid)) {
				return -ESRCH
			}
		}
	}
	cur, max := c.limitOf(p, resource)
	if from != 0 {
		b, err := c.B.MemRead(from, 16)
		if err != nil {
			return -EFAULT
		}
		if err := c.setLimit(p, resource, le.Uint64(b), le.Uint64(b[8:])); err != 0 {
			return err
		}
	}
	if to != 0 && c.B.MemWrite(to, le.AppendUint64(le.AppendUint64(nil, cur), max)) != nil {
		return -EFAULT
	}
	return 0
}

// makesFiles is how many descriptors a call needs before it looks at anything else.
func (c *Context) makesFiles(num uint64, a [6]uint64) int {
	switch num {
	case SYS_openat, SYS_eventfd2, SYS_epoll_create1, SYS_timerfd_create, SYS_inotify_init1, SYS_memfd_create, SYS_socket, SYS_pidfd_open:
		return 1
	case SYS_accept, SYS_accept4:
		if f := c.fdTable()[int32(a[0])]; f != nil && f.sock != nil && f.sock.listening {
			return 1
		}
	case SYS_signalfd4:
		if int32(a[0]) == -1 {
			return 1
		}
	case SYS_pipe2, SYS_socketpair:
		return 2
	case SYS_dup:
		if fd := int32(a[0]); fd >= 0 && fd <= 2 || c.fdTable()[fd] != nil {
			return 1
		}
	}
	return 0
}

// freeDescriptors is how many more the process may have: none, one, two or a lot.
func (c *Context) freeDescriptors() int {
	most, _ := c.Limit(limitFiles)
	if uint64(len(c.files))+3+maxPassedFiles < most {
		return math.MaxInt
	}
	n, t := 0, c.fdTable()
	for fd := uint64(3); fd < most && n < maxPassedFiles; fd++ {
		if t[int32(fd)] == nil {
			n++
		}
	}
	return n
}

// lacksFiles reports whether the call would go beyond RLIMIT_NOFILE.
func (c *Context) lacksFiles(num uint64, a [6]uint64) bool {
	n := c.makesFiles(num, a)
	return n > 0 && c.freeDescriptors() < n
}

// fits is how many of n bytes can be written at a place, by RLIMIT_FSIZE. None is an error,
// and a signal.
func (c *Context) fits(at int64, n int) (int, int64) {
	most, _ := c.Limit(limitFileSize)
	if most > math.MaxInt64 || at+int64(n) <= int64(most) || n == 0 {
		return n, 0
	}
	if at >= int64(most) {
		return 0, c.tooBig()
	}
	return int(int64(most) - at), 0
}

func (c *Context) tooBig() int64 {
	const sigXFSZ = 25
	c.raise(c.tid(), SigInfo{Signo: sigXFSZ, Pid: c.Pid})
	return -EFBIG
}
