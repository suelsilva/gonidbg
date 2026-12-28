package kernel

import (
	"encoding/binary"
	"path"
	"strconv"
	"time"
)

// The rest of the calls that need no more than a little state.

func ok(*Context, [6]uint64) int64 { return 0 }

func fails(errno int64) Handler { return func(*Context, [6]uint64) int64 { return -errno } }

// onFd is a call that has nothing to do beyond checking its descriptor.
func onFd(c *Context, a [6]uint64) int64 {
	if fd := int32(a[0]); c.fdTable()[fd] == nil && (fd < 0 || fd > 2) {
		return -EBADF
	}
	return 0
}

// setID answers the setuid family: an app may only become what it already is.
func setID(args int) Handler {
	return func(_ *Context, a [6]uint64) int64 {
		for _, id := range a[:args] {
			if uint32(id) != appUID && int32(id) != -1 {
				return -EPERM
			}
		}
		return 0
	}
}

func (c *Context) setMode(p string, mode uint64) int64 {
	_, isDir, _, exists := c.pathExists(p)
	if !exists {
		return -ENOENT
	}
	kind := uint32(0x8000)
	if isDir {
		kind = 0x4000
	}
	set(&c.modes, inoFor(p), kind|uint32(mode)&0o7777)
	return 0
}

func sysFchmod(c *Context, a [6]uint64) int64 {
	if r := onFd(c, a); r != 0 {
		return r
	}
	if f := c.fdTable()[int32(a[0])]; f != nil && (f.kind == fkNormal || f.kind == fkDir) {
		if r := c.setMode(f.path, a[1]); r == 0 {
			return 0
		}
		set(&c.modes, inoFor(f.path), 0x8000|uint32(a[1])&0o7777) // unlinked
	}
	return 0
}

func sysFchownat(c *Context, a [6]uint64) int64 {
	if _, _, _, exists := c.pathExists(c.resolveAt(a[0], a[1])); !exists {
		return -ENOENT
	}
	return setID(2)(c, [6]uint64{a[2], a[3]})
}

func sysFchown(c *Context, a [6]uint64) int64 {
	if r := onFd(c, a); r != 0 {
		return r
	}
	return setID(2)(c, [6]uint64{a[1], a[2]})
}

func sysUtimensat(c *Context, a [6]uint64) int64 {
	p := ""
	if a[1] == 0 {
		f := c.fdTable()[int32(a[0])]
		if f == nil {
			return -EBADF
		}
		p = f.path
	} else if p = c.resolveAt(a[0], a[1]); true {
		if _, _, _, exists := c.pathExists(p); !exists {
			return -ENOENT
		}
	}
	const utimeNow, utimeOmit = 0x3fffffff, 0x3ffffffe
	now := time.Duration(c.Now().UnixNano())
	t := c.fileTimes(inoFor(p))
	if a[2] == 0 {
		t = [2]time.Duration{now, now}
	} else {
		w, ok := c.words(a[2], 4)
		if !ok {
			return -EFAULT
		}
		for i := range t {
			sec, nsec := w[2*i], w[2*i+1]
			switch nsec {
			case utimeNow:
				t[i] = now
			case utimeOmit:
			default:
				if nsec >= uint64(time.Second) {
					return -EINVAL
				}
				t[i] = time.Duration(sec)*time.Second + time.Duration(nsec)
			}
		}
	}
	set(&c.times, inoFor(p), t)
	return 0
}

// fileTimes is the access and modification time of a file, since 1970. Files
// nobody changed date from the device's last boot.
func (c *Context) fileTimes(ino uint64) [2]time.Duration {
	if t, ok := c.times[ino]; ok {
		return t
	}
	boot := time.Duration(c.Now().UnixNano()) - c.SinceBoot()
	return [2]time.Duration{boot, boot}
}

func (c *Context) touch(p string) {
	now := time.Duration(c.Now().UnixNano())
	set(&c.times, inoFor(p), [2]time.Duration{now, now})
}

func sysTruncate(c *Context, a [6]uint64) int64 {
	fd := sysOpenat(c, [6]uint64{uint64(0xffffffff_ffffff9c), a[0], oWRONLY})
	if fd < 0 {
		return fd
	}
	defer c.closeFd(int32(fd))
	return sysFtruncate(c, [6]uint64{uint64(fd), a[1]})
}

func sysFallocate(c *Context, a [6]uint64) int64 {
	f := c.fdTable()[int32(a[0])]
	if f == nil || !f.writable {
		return -EBADF
	}
	if a[1] != 0 { // punching holes and the like
		return -EOPNOTSUPP
	}
	if int64(a[2]) < 0 || int64(a[3]) <= 0 {
		return -EINVAL
	}
	if end := a[2] + a[3]; end > uint64(len(c.fileData(f))) {
		return sysFtruncate(c, [6]uint64{a[0], end})
	}
	return 0
}

func sysChdir(c *Context, a [6]uint64) int64 {
	p := c.resolveAt(uint64(0xffffffff_ffffff9c), a[0])
	if _, isDir, _, exists := c.pathExists(p); !exists {
		return -ENOENT
	} else if !isDir {
		return -ENOTDIR
	}
	c.cwd = p
	return 0
}

func sysFchdir(c *Context, a [6]uint64) int64 {
	f := c.fdTable()[int32(a[0])]
	if f == nil {
		return -EBADF
	}
	if f.kind != fkDir {
		return -ENOTDIR
	}
	c.cwd = f.path
	return 0
}

func (c *Context) workDir() string {
	if c.cwd == "" {
		return "/"
	}
	return c.cwd
}

func sysUmask(c *Context, a [6]uint64) int64 {
	old := int64(0o77)
	if c.umask != nil {
		old = int64(*c.umask)
	}
	m := uint32(a[0]) & 0o777
	c.umask = &m
	return old
}

func sysMemfdCreate(c *Context, a [6]uint64) int64 {
	name := c.readCStr(a[0])
	if len(name) > 249 || a[1]&^7 != 0 {
		return -EINVAL
	}
	c.nextOrphan++
	key := orphanPrefix + strconv.Itoa(c.nextOrphan)
	c.wstore()[key] = nil
	return int64(c.allocFd(&openFile{path: key, unlinkedFrom: "/memfd:" + name, flags: oRDWR, writable: true}))
}

func sysSendfile(c *Context, a [6]uint64) int64 { return c.sendfile(a, c.word()) }

// sendfile has an offset of the given size in memory, if any.
func (c *Context) sendfile(a [6]uint64, size uint64) int64 {
	in := c.fdTable()[int32(a[1])]
	if in == nil || onFd(c, a) != 0 {
		return -EBADF
	}
	if in.kind != fkNormal {
		return -EINVAL
	}
	pos := in.pos
	if a[2] != 0 {
		b, err := c.B.MemRead(a[2], size)
		if err != nil {
			return -EFAULT
		}
		pos = int64(binary.LittleEndian.Uint64(append(b, make([]byte, 8)...)))
	}
	data := c.fileData(in)
	if pos < 0 || pos >= int64(len(data)) {
		return 0
	}
	d := data[pos:]
	d = d[:min(uint64(len(d)), a[3])]
	n := c.writeFd(int32(a[0]), append([]byte(nil), d...))
	if n <= 0 {
		return n
	}
	if a[2] != 0 {
		_ = c.B.MemWrite(a[2], binary.LittleEndian.AppendUint64(nil, uint64(pos+n))[:size])
	} else {
		in.pos = pos + n
	}
	return n
}

// writeFd writes host bytes to a descriptor.
func (c *Context) writeFd(fd int32, d []byte) int64 {
	f := c.fdTable()[fd]
	if f == nil {
		return int64(len(d)) // standard output
	}
	if f.kind == fkSocket {
		return c.send(f, d)
	}
	if r := c.writevChunk(f, fd, d); r < 0 {
		return r
	}
	return int64(len(d))
}

func sysPreadv(c *Context, a [6]uint64) int64  { return c.vectored(a, sysPread64) }
func sysPwritev(c *Context, a [6]uint64) int64 { return c.vectored(a, sysPwrite64) }

func (c *Context) vectored(a [6]uint64, one Handler) int64 {
	v, err := c.iovecs(a[1], a[2])
	if err != 0 {
		return err
	}
	var done int64
	for _, x := range v {
		if x.len == 0 {
			continue
		}
		n := one(c, [6]uint64{a[0], x.base, x.len, a[3] + uint64(done)})
		if n < 0 {
			if done == 0 {
				return n
			}
			break
		}
		done += n
		if uint64(n) < x.len {
			break
		}
	}
	return done
}

func sysCloseRange(c *Context, a [6]uint64) int64 {
	first, last := uint32(a[0]), uint32(a[1])
	if first > last {
		return -EINVAL
	}
	const cloexec = 4
	for fd := range c.fdTable() {
		if uint32(fd) >= first && uint32(fd) <= last {
			if a[2]&cloexec != 0 {
				set(&c.cloexec, fd, true)
			} else {
				c.closeFd(fd)
			}
		}
	}
	return 0
}

// ---- scheduling and identity -----------------------------------------------

func (c *Context) knownTask(id uint64) bool {
	t := int(int32(id))
	return t == 0 || t == c.Pid || c.HasThread != nil && c.HasThread(t)
}

func sysSchedSetscheduler(c *Context, a [6]uint64) int64 {
	switch {
	case !c.knownTask(a[0]):
		return -ESRCH
	case a[1] == 1 || a[1] == 2: // real-time
		return -EPERM
	case a[1] > 6:
		return -EINVAL
	}
	return 0
}

func sysSchedGetscheduler(c *Context, a [6]uint64) int64 {
	if !c.knownTask(a[0]) {
		return -ESRCH
	}
	return 0 // SCHED_OTHER
}

func sysSchedGetparam(c *Context, a [6]uint64) int64 {
	if !c.knownTask(a[0]) {
		return -ESRCH
	}
	if c.B.MemWrite(a[1], make([]byte, 4)) != nil {
		return -EFAULT
	}
	return 0
}

func schedPriority(v int64) Handler {
	return func(_ *Context, a [6]uint64) int64 {
		switch a[0] {
		case 1, 2:
			return v
		case 0, 3, 5:
			return 0
		}
		return -EINVAL
	}
}

func sysSchedSetaffinity(c *Context, a [6]uint64) int64 {
	if !c.knownTask(a[0]) {
		return -ESRCH
	}
	b, err := c.B.MemRead(a[2], min(a[1], 8))
	if err != nil {
		return -EFAULT
	}
	if len(b) == 0 || b[0] == 0 {
		return -EINVAL // none of the eight cores
	}
	c.affinity = b[0]
	return 0
}

func sysSetpriority(c *Context, a [6]uint64) int64 {
	n := max(-20, min(19, int(int32(a[2]))))
	if a[0] > 2 {
		return -EINVAL
	}
	if n < c.nice {
		return -EACCES
	}
	c.nice = n
	return 0
}

func sysGetpriority(c *Context, a [6]uint64) int64 {
	if a[0] > 2 {
		return -EINVAL
	}
	return int64(20 - c.nice) // the system call's encoding
}

func sysMincore(c *Context, a [6]uint64) int64 {
	if a[0]&0xfff != 0 {
		return -EINVAL
	}
	pages := (a[1] + 0xfff) >> 12
	if pages > 1<<20 {
		return -ENOMEM
	}
	for i := range pages {
		if _, err := c.B.MemRead(a[0]+i<<12, 1); err != nil {
			return -ENOMEM
		}
	}
	out := make([]byte, pages)
	for i := range out {
		out[i] = 1
	}
	if c.B.MemWrite(a[2], out) != nil {
		return -EFAULT
	}
	return 0
}

func sysExecve(c *Context, a [6]uint64) int64 {
	if _, _, _, exists := c.pathExists(path.Clean(c.resolveAt(uint64(0xffffffff_ffffff9c), a[0]))); !exists {
		return -ENOENT
	}
	return -EACCES
}

// sysRtSigqueueinfo sends a signal with data (sigqueue, pthread_sigqueue).
func sysRtSigqueueinfo(c *Context, a [6]uint64) int64 {
	if r := sysKill(c, [6]uint64{a[0], 0}); r != 0 {
		return r
	}
	return c.queueInfo(0, a[1], a[2])
}

func sysRtTgsigqueueinfo(c *Context, a [6]uint64) int64 {
	if r := sysTgkill(c, [6]uint64{a[0], a[1], 0}); r != 0 {
		return r
	}
	return c.queueInfo(int(int32(a[1])), a[2], a[3])
}

func (c *Context) queueInfo(tid int, sig, at uint64) int64 {
	if !validSignal(sig) {
		return -EINVAL
	}
	b, err := c.B.MemRead(at, 32)
	if err != nil {
		return -EFAULT
	}
	if sig != 0 {
		value := binary.LittleEndian.Uint64(b[24:])
		if c.Arm32 {
			value = uint64(binary.LittleEndian.Uint32(b[20:]))
		}
		c.raise(tid, SigInfo{Signo: int(sig), Code: int32(binary.LittleEndian.Uint32(b[8:])), Pid: c.Pid, Value: value})
	}
	return 0
}

func sysMembarrier(_ *Context, a [6]uint64) int64 {
	if a[0] == 0 { // query: the global command, trivially true on one core at a time
		return 1
	}
	if a[0] == 1 {
		return 0
	}
	return -EINVAL
}

// onSocket fails with errno on a socket, which here is always a connected pair.
func onSocket(errno int64) Handler {
	return func(c *Context, a [6]uint64) int64 {
		if _, err := c.socket(a[0]); err != 0 {
			return err
		}
		return -errno
	}
}
