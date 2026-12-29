package kernel

import "encoding/binary"

// Connected pairs of Unix sockets. There is no network (see sysSocket).
//
// Each end reads one byte queue of Context.pipes and writes the other's. In a
// datagram or sequenced-packet pair every message is preceded there by its length.

func sysSocketpair(c *Context, a [6]uint64) int64 {
	const afUnix, afLocalTypeMask, sockStream, sockDgram, sockSeqpacket = 1, 0xf, 1, 2, 5
	if a[0] != afUnix {
		return -EAFNOSUPPORT
	}
	kind := a[1] & afLocalTypeMask
	if kind != sockStream && kind != sockDgram && kind != sockSeqpacket {
		return -ESOCKTNOSUPPORT
	}
	if c.pipes == nil {
		c.pipes = map[int][]byte{}
	}
	c.nextPipeID += 2
	x, y := c.nextPipeID-1, c.nextPipeID
	flags := uint32(a[1])&oNONBLOCK | oRDWR
	mk := func(rx, tx int) int32 {
		return c.allocFd(&openFile{path: "socket:", kind: fkSocket, pipeID: rx, peerPipe: tx, sockType: int(kind), flags: flags})
	}
	p, q := mk(x, y), mk(y, x)
	b := binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(nil, uint32(p)), uint32(q))
	if c.B.MemWrite(a[3], b) != nil {
		c.closeFd(p)
		c.closeFd(q)
		return -EFAULT
	}
	return 0
}

func (c *Context) socket(fd uint64) (*openFile, int64) {
	f := c.fdTable()[int32(fd)]
	if f == nil {
		return nil, -EBADF
	}
	if f.kind != fkSocket {
		return nil, -ENOTSOCK
	}
	return f, 0
}

func (f *openFile) framed() bool { return f.sockType != 1 }

// peerName is the address of who sends: the kernel, or a Unix socket without one.
func (f *openFile) peerName() []byte {
	if f.netlink {
		return []byte{afNetlink, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	}
	return nil
}

func (c *Context) send(f *openFile, d []byte) int64 {
	if f.netlink {
		return c.request(f, d)
	}
	if f.shutWr || !c.socketOpen(f.peerPipe) {
		return -EPIPE
	}
	if len(c.pipes[f.peerPipe])+len(d) > maxPipeBuf {
		return -EAGAIN
	}
	if f.framed() {
		c.pipes[f.peerPipe] = binary.LittleEndian.AppendUint32(c.pipes[f.peerPipe], uint32(len(d)))
	}
	c.pipes[f.peerPipe] = append(c.pipes[f.peerPipe], d...)
	c.wrote(f.peerPipe)
	return int64(len(d))
}

// recv takes up to n bytes. ok is false when there is nothing to read yet; an
// empty result with ok is the end of the stream.
func (c *Context) recv(f *openFile, n uint64, peek bool) (d []byte, whole int, ok bool) {
	q := c.pipes[f.pipeID]
	if len(q) == 0 {
		return nil, 0, f.shutRd || !c.socketOpenTx(f.pipeID)
	}
	head := 0
	whole = len(q)
	if f.framed() {
		head, whole = 4, int(binary.LittleEndian.Uint32(q))
	}
	take := int(min(uint64(whole), n))
	d = append([]byte(nil), q[head:head+take]...)
	if !peek {
		used := head + take
		if f.framed() { // the rest of a message that did not fit is lost
			used = head + whole
		} else {
			whole = take
		}
		c.pipes[f.pipeID] = q[used:]
	}
	return d, whole, true
}

// socketOpen reports whether someone can still read the queue, socketOpenTx
// whether someone can still write to it.
func (c *Context) socketOpen(q int) bool {
	for _, f := range c.fdTable() {
		if f.kind == fkSocket && f.pipeID == q && !f.shutRd {
			return true
		}
	}
	return false
}

func (c *Context) socketOpenTx(q int) bool {
	for _, f := range c.fdTable() {
		if f.kind == fkSocket && f.peerPipe == q && !f.shutWr {
			return true
		}
	}
	return false
}

func sysSendto(c *Context, a [6]uint64) int64 {
	f, err := c.socket(a[0])
	if err != 0 {
		return err
	}
	if a[2] > maxPipeBuf {
		return -EMSGSIZE
	}
	d, e := c.B.MemRead(a[1], a[2])
	if e != nil {
		return -EFAULT
	}
	return c.send(f, d)
}

func sysRecvfrom(c *Context, a [6]uint64) int64 {
	f, err := c.socket(a[0])
	if err != 0 {
		return err
	}
	const msgPeek, msgTrunc = 2, 0x20
	d, whole, ok := c.recv(f, min(a[2], maxPipeBuf), a[3]&msgPeek != 0)
	if !ok {
		return -EAGAIN
	}
	if c.B.MemWrite(a[1], d) != nil {
		return -EFAULT
	}
	if a[5] != 0 {
		from := f.peerName()
		if a[4] != 0 {
			_ = c.B.MemWrite(a[4], from)
		}
		_ = c.B.MemWrite(a[5], binary.LittleEndian.AppendUint32(nil, uint32(len(from))))
	}
	if a[3]&msgTrunc != 0 {
		return int64(whole)
	}
	return int64(len(d))
}

type iovec struct{ base, len uint64 }

// iovecs reads the vector of a msghdr, or of readv and writev.
func (c *Context) iovecs(at, n uint64) ([]iovec, int64) {
	if n > 1024 {
		return nil, -EINVAL
	}
	w, ok := c.words(at, 2*n)
	if !ok {
		return nil, -EFAULT
	}
	v := make([]iovec, n)
	for i := range v {
		v[i] = iovec{w[2*i], w[2*i+1]}
	}
	return v, 0
}

func (c *Context) gather(v []iovec) ([]byte, int64) {
	var d []byte
	for _, x := range v {
		if x.len > maxPipeBuf || len(d)+int(x.len) > maxPipeBuf {
			return nil, -EMSGSIZE
		}
		b, err := c.B.MemRead(x.base, x.len)
		if err != nil {
			return nil, -EFAULT
		}
		d = append(d, b...)
	}
	return d, 0
}

// msghdr reads the vector of a struct msghdr, whose fields take a word each: name,
// namelen, iov, iovlen, control, controllen and flags.
func (c *Context) msghdr(at uint64) ([]iovec, int64) {
	h, ok := c.words(at, 7)
	if !ok {
		return nil, -EFAULT
	}
	return c.iovecs(h[2], h[3])
}

func sysSendmsg(c *Context, a [6]uint64) int64 {
	f, err := c.socket(a[0])
	if err != 0 {
		return err
	}
	v, err := c.msghdr(a[1])
	if err != 0 {
		return err
	}
	d, err := c.gather(v)
	if err != 0 {
		return err
	}
	return c.send(f, d)
}

func sysRecvmsg(c *Context, a [6]uint64) int64 {
	f, err := c.socket(a[0])
	if err != 0 {
		return err
	}
	v, err := c.msghdr(a[1])
	if err != 0 {
		return err
	}
	var room uint64
	for _, x := range v {
		room += min(x.len, maxPipeBuf)
	}
	const msgPeek, msgTrunc = 2, 0x20
	d, whole, ok := c.recv(f, min(room, maxPipeBuf), a[2]&msgPeek != 0)
	if !ok {
		return -EAGAIN
	}
	n := len(d)
	for _, x := range v {
		k := int(min(x.len, uint64(len(d))))
		if c.B.MemWrite(x.base, d[:k]) != nil {
			return -EFAULT
		}
		d = d[k:]
	}
	// msg_namelen, msg_controllen and msg_flags
	flags := uint32(0)
	if f.framed() && whole > n {
		flags = msgTrunc
	}
	from := f.peerName()
	if h, ok := c.words(a[1], 2); ok && h[0] != 0 && len(from) > 0 {
		_ = c.B.MemWrite(h[0], from[:min(uint64(len(from)), h[1]&0xffffffff)])
	}
	_ = c.B.MemWrite(a[1]+c.word(), binary.LittleEndian.AppendUint32(nil, uint32(len(from))))
	_ = c.putWords(a[1]+5*c.word(), 0)
	_ = c.B.MemWrite(a[1]+6*c.word(), binary.LittleEndian.AppendUint32(nil, flags))
	return int64(n)
}

func sysShutdown(c *Context, a [6]uint64) int64 {
	f, err := c.socket(a[0])
	if err != 0 {
		return err
	}
	if a[1] > 2 {
		return -EINVAL
	}
	f.shutRd = f.shutRd || a[1] != 1
	f.shutWr = f.shutWr || a[1] != 0
	return 0
}

// sysSockName answers getsockname and getpeername: an unnamed Unix socket.
func sysSockName(c *Context, a [6]uint64) int64 {
	f, err := c.socket(a[0])
	if err != 0 {
		return err
	}
	b, e := c.B.MemRead(a[2], 4)
	if e != nil {
		return -EFAULT
	}
	name := []byte{afUnixFamily, 0}
	if f.netlink { // the number the kernel gives is the process's
		name = binary.LittleEndian.AppendUint32([]byte{afNetlink, 0, 0, 0}, uint32(c.Pid))
		name = append(name, 0, 0, 0, 0)
	}
	n := min(int(binary.LittleEndian.Uint32(b)), len(name))
	if c.B.MemWrite(a[1], name[:n]) != nil || c.B.MemWrite(a[2], []byte{byte(len(name)), 0, 0, 0}) != nil {
		return -EFAULT
	}
	return 0
}

func sysGetsockopt(c *Context, a [6]uint64) int64 {
	f, err := c.socket(a[0])
	if err != 0 {
		return err
	}
	const solSocket, soType, soError, soSndbuf, soRcvbuf, soPeercred, soDomain = 1, 3, 4, 7, 8, 17, 39
	if a[1] != solSocket {
		return -ENOPROTOOPT
	}
	var v []uint32
	switch a[2] {
	case soType:
		v = []uint32{uint32(f.sockType)}
	case soError:
		v = []uint32{0}
	case soSndbuf, soRcvbuf:
		v = []uint32{212992}
	case soPeercred:
		v = []uint32{uint32(c.Pid), AppUID, AppUID}
	case soDomain:
		v = []uint32{afUnixFamily}
		if f.netlink {
			v[0] = afNetlink
		}
	default:
		return -ENOPROTOOPT
	}
	var out []byte
	for _, x := range v {
		out = binary.LittleEndian.AppendUint32(out, x)
	}
	b, e := c.B.MemRead(a[4], 4)
	if e != nil {
		return -EFAULT
	}
	out = out[:min(len(out), int(binary.LittleEndian.Uint32(b)))]
	if c.B.MemWrite(a[3], out) != nil || c.B.MemWrite(a[4], binary.LittleEndian.AppendUint32(nil, uint32(len(out)))) != nil {
		return -EFAULT
	}
	return 0
}

// sysSetsockopt accepts the options of a socket pair, none of which shows here.
func sysSetsockopt(c *Context, a [6]uint64) int64 {
	if _, err := c.socket(a[0]); err != 0 {
		return err
	}
	if a[1] != 1 {
		return -ENOPROTOOPT
	}
	return 0
}

// mmsg makes sendmmsg and recvmmsg of their single-message forms: an array of
// struct mmsghdr, each a msghdr and the length it came to.
func mmsg(one Handler) Handler {
	return func(c *Context, a [6]uint64) int64 {
		size := 8 * c.word()
		done := int64(0)
		for i := range min(a[2], 1024) {
			at := a[1] + i*size
			n := one(c, [6]uint64{a[0], at, a[3]})
			if n < 0 {
				if done == 0 {
					return n
				}
				break
			}
			if c.B.MemWrite(at+7*c.word(), binary.LittleEndian.AppendUint32(nil, uint32(n))) != nil {
				return -EFAULT
			}
			done++
		}
		return done
	}
}
