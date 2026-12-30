package kernel

import "encoding/binary"

// Moving data between a pipe and another file, and reading and writing with flags.

const spliceNonblock = 2

func (f *openFile) reads() bool  { return f.kind == fkPipeR || f.kind == fkPipeRW }
func (f *openFile) writes() bool { return f.kind == fkPipeW || f.kind == fkPipeRW }

func sysSplice(c *Context, a [6]uint64) int64 { // in, *offset, out, *offset, length, flags
	in, out := c.fdTable()[int32(a[0])], c.fdTable()[int32(a[2])]
	if onFd(c, a) != 0 || onFd(c, [6]uint64{a[2]}) != 0 {
		return -EBADF
	}
	if in == nil || !in.reads() && in.kind != fkNormal && in.kind != fkSocket {
		return -EINVAL
	}
	fromPipe, toPipe := in.reads(), out != nil && out.writes()
	switch {
	case !fromPipe && !toPipe, fromPipe && toPipe && in.pipeID == out.pipeID:
		return -EINVAL
	case fromPipe && a[1] != 0, toPipe && a[3] != 0:
		return -ESPIPE
	case !toPipe && out != nil && out.flags&oAPPEND != 0:
		return -EINVAL
	}
	n := min(a[4], maxPipeBuf)
	if n == 0 {
		return 0
	}
	if toPipe {
		if n = min(n, uint64(maxPipeBuf-len(c.pipes[out.pipeID]))); n == 0 {
			return -EAGAIN
		}
	}
	if !fromPipe {
		return c.fileToPipe(in, a, n)
	}
	d := c.pipes[in.pipeID]
	if len(d) == 0 {
		return c.emptyPipe(in)
	}
	d = append([]byte(nil), d[:min(n, uint64(len(d)))]...)
	var r int64
	if a[3] != 0 {
		at, err := c.offset(a[3])
		if err != 0 {
			return err
		}
		if out == nil || !out.writable {
			return -EINVAL
		}
		if r = c.writeOverlay(out, at, d, false); r > 0 {
			_ = c.B.MemWrite(a[3], binary.LittleEndian.AppendUint64(nil, uint64(at+r)))
		}
	} else {
		r = c.writeFd(int32(a[2]), d)
	}
	if r > 0 {
		c.pipes[in.pipeID] = c.pipes[in.pipeID][r:]
	}
	return r
}

// offset reads a loff_t.
func (c *Context) offset(at uint64) (int64, int64) {
	b, err := c.B.MemRead(at, 8)
	if err != nil {
		return 0, -EFAULT
	}
	v := int64(binary.LittleEndian.Uint64(b))
	if v < 0 {
		return 0, -EINVAL
	}
	return v, 0
}

func (c *Context) fileToPipe(in *openFile, a [6]uint64, n uint64) int64 {
	if in.kind == fkSocket {
		d, _, _, err := c.recv(in, n, 0)
		if err != 0 {
			return err
		}
		return c.writeFd(int32(a[2]), d)
	}
	return c.sendfile([6]uint64{a[2], a[0], a[1], n}, 8)
}

func sysCopyFileRange(c *Context, a [6]uint64) int64 { // in, *offset, out, *offset, length, flags
	in, out := c.fdTable()[int32(a[0])], c.fdTable()[int32(a[2])]
	switch {
	case onFd(c, a) != 0 || onFd(c, [6]uint64{a[2]}) != 0:
		return -EBADF
	case a[5] != 0, in == nil || out == nil || in.kind != fkNormal || out.kind != fkNormal:
		return -EINVAL
	case !out.writable || out.flags&oAPPEND != 0:
		return -EBADF
	}
	from, to := in.pos, out.pos
	for _, at := range []struct {
		addr uint64
		pos  *int64
	}{{a[1], &from}, {a[3], &to}} {
		if at.addr != 0 {
			v, err := c.offset(at.addr)
			if err != 0 {
				return err
			}
			*at.pos = v
		}
	}
	d := c.fileData(in)
	d = d[min(from, int64(len(d))):]
	n := min(a[4], uint64(len(d)))
	if in.path == out.path && from < to+int64(n) && to < from+int64(n) {
		return -EINVAL // over itself
	}
	if n == 0 {
		return 0
	}
	if r := c.writeOverlay(out, to, append([]byte(nil), d[:n]...), false); r < 0 {
		return r
	}
	moved := func(addr uint64, pos *int64, v int64) {
		if addr == 0 {
			*pos = v
		} else {
			_ = c.B.MemWrite(addr, binary.LittleEndian.AppendUint64(nil, uint64(v)))
		}
	}
	moved(a[1], &in.pos, from+int64(n))
	moved(a[3], &out.pos, to+int64(n))
	return int64(n)
}

// emptyPipe is what reading a pipe with nothing in it gives, when it does not wait.
func (c *Context) emptyPipe(f *openFile) int64 {
	if f.alone || c.pipeOpen(f.pipeID, fkPipeW) {
		return -EAGAIN
	}
	return 0
}

func sysTee(c *Context, a [6]uint64) int64 { // in, out, length, flags
	in, out := c.fdTable()[int32(a[0])], c.fdTable()[int32(a[1])]
	switch {
	case onFd(c, a) != 0 || onFd(c, [6]uint64{a[1]}) != 0:
		return -EBADF
	case in == nil || out == nil || !in.reads() || !out.writes() || in.pipeID == out.pipeID:
		return -EINVAL
	case a[2] == 0:
		return 0
	}
	d := c.pipes[in.pipeID]
	if len(d) == 0 {
		return c.emptyPipe(in)
	}
	n := min(a[2], uint64(len(d)), uint64(maxPipeBuf-len(c.pipes[out.pipeID])))
	if n == 0 {
		return -EAGAIN
	}
	return c.writeFd(int32(a[1]), append([]byte(nil), d[:n]...))
}

func sysVmsplice(c *Context, a [6]uint64) int64 { // pipe, iovec, count, flags
	f := c.fdTable()[int32(a[0])]
	switch {
	case onFd(c, a) != 0 || f == nil || !f.reads() && !f.writes():
		return -EBADF
	case f.kind == fkPipeR:
		return sysReadv(c, a)
	}
	return sysWritev(c, a)
}

const (
	rwfAppend = 0x10
	rwfKnown  = 0x1f // HIPRI, DSYNC, SYNC, NOWAIT, APPEND
)

func sysPreadv2(c *Context, a [6]uint64) int64 {
	if a[5]&^rwfKnown != 0 {
		return -EOPNOTSUPP
	}
	if int64(a[3]) == -1 {
		return sysReadv(c, a)
	}
	return sysPreadv(c, a)
}

func sysPwritev2(c *Context, a [6]uint64) int64 {
	if a[5]&^rwfKnown != 0 {
		return -EOPNOTSUPP
	}
	if f := c.fdTable()[int32(a[0])]; a[5]&rwfAppend != 0 && f != nil && f.writable {
		end := int64(len(c.fileData(f)))
		if int64(a[3]) == -1 {
			f.pos = end
		} else {
			a[3] = uint64(end)
		}
	}
	if int64(a[3]) == -1 {
		return sysWritev(c, a)
	}
	return sysPwritev(c, a)
}
