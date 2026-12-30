package kernel

import (
	"encoding/binary"
	"slices"
)

// Sockets, and in particular connected pairs of Unix ones. For those of the Internet and
// Unix ones with a name see inet.go.
//
// Each end of a connection inside the guest reads one byte queue of Context.pipes and writes the other's. In a
// datagram or sequenced-packet pair every message is preceded there by its length.

func sysSocketpair(c *Context, a [6]uint64) int64 {
	const afLocalTypeMask = 0xf
	if a[0] != afUnixFamily {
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
		return c.allocFd(&openFile{path: "socket:", kind: fkSocket, pipeID: rx, peerPipe: tx, sockType: int(kind), flags: flags, peer: c.credentials()})
	}
	p, q := mk(x, y), mk(y, x)
	if a[1]&oCLOEXEC != 0 {
		set(&c.cloexec, p, true)
		set(&c.cloexec, q, true)
	}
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

func (f *openFile) framed() bool { return f.sockType != sockStream }

// peerName is the address of who sends: the kernel, or a Unix socket without one.
func (f *openFile) peerName() []byte {
	if f.netlink {
		return []byte{afNetlink, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	}
	return nil
}

func (c *Context) send(f *openFile, d []byte, to *address) int64 {
	switch {
	case f.netlink:
		return c.request(f, d)
	case f.sock != nil:
		return c.sendTo(f, d, to)
	}
	return c.sendQueue(f, d)
}

// sendQueue sends to the other end inside the guest.
func (c *Context) sendQueue(f *openFile, d []byte) int64 {
	if f.shutWr || !c.socketOpen(f.peerPipe) {
		return -EPIPE
	}
	if len(c.pipes[f.peerPipe])+len(d) > maxPipeBuf {
		return -EAGAIN
	}
	size := len(d)
	if f.framed() {
		size += 4
		c.pipes[f.peerPipe] = binary.LittleEndian.AppendUint32(c.pipes[f.peerPipe], uint32(len(d)))
	}
	c.pipes[f.peerPipe] = append(c.pipes[f.peerPipe], d...)
	if w := c.takeWith(f, c.asks(f.peerPipe)); size > 0 {
		c.attach(f.peerPipe, size, w)
	}
	c.wrote(f.peerPipe)
	return int64(len(d))
}

// recv takes up to n bytes, or a message, whose length is whole. An empty result without
// an error is the end of the stream. from is the address of who sent it.
func (c *Context) recv(f *openFile, n uint64, flags uint64) (d []byte, whole int, from []byte, err int64) {
	peek, ok := flags&msgPeek != 0, false
	if f.sock == nil {
		if d, whole, ok = c.recvQueue(f, n, peek); !ok {
			return nil, 0, nil, -EAGAIN
		}
		return d, whole, f.peerName(), 0
	}
	d, whole, a, err, ok := c.receive(f, n, peek)
	switch {
	case !ok:
		err = -EAGAIN
	case err == 0 && a.path != "", err == 0 && f.sock.family != afUnixFamily && f.sockType == sockDgram:
		if from = a.bytes(f.sock.family); !a.IsValid() && a.path == "" {
			from = nil
		}
	}
	return d, whole, from, err
}

// recvQueue takes from the queue of a connection inside the guest. ok is false when there
// is nothing to read yet; an empty result with ok is the end of the stream.
func (c *Context) recvQueue(f *openFile, n uint64, peek bool) (d []byte, whole int, ok bool) {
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
	if s := c.controls[f.pipeID]; s != nil && !f.framed() {
		take = s.upTo(take, f.passCred)
	}
	d = append([]byte(nil), q[head:head+take]...)
	if f.framed() {
		c.came.files, c.came.who = c.detach(f.pipeID, head+whole, peek)
	} else {
		c.came.files, c.came.who = c.detach(f.pipeID, take, peek)
	}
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
	for f := range c.allFiles() {
		if f.kind == fkSocket && f.pipeID == q && !f.shutRd {
			return true
		}
	}
	return c.unaccepted(q, 0)
}

func (c *Context) socketOpenTx(q int) bool {
	for f := range c.allFiles() {
		if f.kind == fkSocket && f.peerPipe == q && !f.shutWr {
			return true
		}
	}
	return c.unaccepted(0, q)
}

// unaccepted reports whether a connection that waits to be accepted reads a queue, or
// writes one.
func (c *Context) unaccepted(rx, tx int) (found bool) {
	c.sockets(func(_ *openFile, s *netSocket) bool {
		found = slices.ContainsFunc(s.waiting, func(in incoming) bool { return in.rx == rx || in.tx == tx })
		return found
	})
	return found
}

// destination reads the address that a call sends to, if it gives one.
func (c *Context) destination(f *openFile, at, size uint64) (*address, int64) {
	if at == 0 || size == 0 || f.sock == nil {
		return nil, 0
	}
	family, to, err := c.address(at, size)
	switch {
	case err != 0:
		return nil, err
	case f.sockType != sockDgram && f.sock.family != afUnixFamily:
		return nil, 0 // TCP does not look at it
	case family != f.sock.family && f.sock.family == afUnixFamily:
		return nil, -EINVAL
	case family != f.sock.family:
		return nil, -EAFNOSUPPORT
	case f.sock.family != afUnixFamily && to.Port() == 0:
		return nil, -EINVAL
	}
	return &to, 0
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
	to, err := c.destination(f, a[4], a[5]&0xffffffff)
	if err != 0 {
		return err
	}
	return c.send(f, d, to)
}

func sysRecvfrom(c *Context, a [6]uint64) int64 {
	f, err := c.socket(a[0])
	if err != 0 {
		return err
	}
	d, whole, from, err := c.recv(f, min(a[2], maxPipeBuf), a[3])
	if err != 0 {
		return err
	}
	if c.B.MemWrite(a[1], d) != nil {
		return -EFAULT
	}
	if err := c.putAddress(a[4], a[5], from); err != 0 {
		return err
	}
	if a[3]&msgTrunc != 0 && f.framed() {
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
func (c *Context) msghdr(at uint64) (h []uint64, v []iovec, err int64) {
	h, ok := c.words(at, 7)
	if !ok {
		return nil, nil, -EFAULT
	}
	v, err = c.iovecs(h[2], h[3])
	return h, v, err
}

func sysSendmsg(c *Context, a [6]uint64) int64 {
	f, err := c.socket(a[0])
	if err != 0 {
		return err
	}
	h, v, err := c.msghdr(a[1])
	if err != 0 {
		return err
	}
	d, err := c.gather(v)
	if err != 0 {
		return err
	}
	to, err := c.destination(f, h[0], h[1]&0xffffffff)
	if err != 0 {
		return err
	}
	if h[4] != 0 && h[5] != 0 && f.unix() {
		if c.with, err = c.controlOf(h[4], h[5]); err != 0 {
			return err
		}
	}
	defer func() { c.with = nil }()
	return c.send(f, d, to)
}

// unix reports whether f is a Unix socket, of a pair or not.
func (f *openFile) unix() bool { return !f.netlink && (f.sock == nil || f.sock.family == afUnixFamily) }

func sysRecvmsg(c *Context, a [6]uint64) int64 {
	f, err := c.socket(a[0])
	if err != 0 {
		return err
	}
	h, v, err := c.msghdr(a[1])
	if err != 0 {
		return err
	}
	var room uint64
	for _, x := range v {
		room += min(x.len, maxPipeBuf)
	}
	d, whole, from, err := c.recv(f, min(room, maxPipeBuf), a[2])
	if err != 0 {
		return err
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
	flags := uint32(a[2] & msgCmsgCloexec)
	if f.framed() && whole > n {
		flags |= msgTrunc
	}
	if h[0] != 0 {
		if len(from) > 0 {
			_ = c.B.MemWrite(h[0], from[:min(uint64(len(from)), h[1]&0xffffffff)])
		}
		_ = c.B.MemWrite(a[1]+c.word(), binary.LittleEndian.AppendUint32(nil, uint32(len(from))))
	}
	used := uint64(0)
	if f.unix() {
		room := h[5]
		if h[4] == 0 {
			room = 0
		}
		var more uint32
		if used, more, err = c.putControl(f, h[4], room, c.came, a[2]); err != 0 {
			return err
		}
		flags |= more
	}
	_ = c.putWords(a[1]+5*c.word(), used)
	_ = c.B.MemWrite(a[1]+6*c.word(), binary.LittleEndian.AppendUint32(nil, flags))
	if a[2]&msgTrunc != 0 && f.framed() {
		return int64(whole)
	}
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
	if f.sock != nil {
		return c.shutdown(f, a[1])
	}
	f.shutRd = f.shutRd || a[1] != 1
	f.shutWr = f.shutWr || a[1] != 0
	return 0
}

func sysListen(c *Context, a [6]uint64) int64 {
	f, err := c.socket(a[0])
	switch {
	case err != 0:
		return err
	case f.netlink, f.sock == nil && f.sockType == sockDgram:
		return -EOPNOTSUPP
	case f.sock == nil:
		return -EINVAL // a pair
	}
	return c.listen(f, int32(a[1]))
}

const acceptFlags = oNONBLOCK | oCLOEXEC

func sysAccept4(c *Context, a [6]uint64) int64 {
	f, err := c.socket(a[0])
	switch {
	case err != 0:
		return err
	case a[3]&^acceptFlags != 0:
		return -EINVAL
	case f.netlink, f.sock == nil && f.sockType == sockDgram:
		return -EOPNOTSUPP
	case f.sock == nil:
		return -EINVAL
	}
	return c.accept(f, a[1], a[2], a[3])
}

// sysSockName answers getsockname, sysPeerName getpeername.
func sysSockName(c *Context, a [6]uint64) int64 { return c.nameOf(a, false) }
func sysPeerName(c *Context, a [6]uint64) int64 { return c.nameOf(a, true) }

func (c *Context) nameOf(a [6]uint64, peer bool) int64 {
	f, err := c.socket(a[0])
	if err != 0 {
		return err
	}
	if f.sock != nil {
		return c.sockName(f, a[1], a[2], peer)
	}
	name := []byte{afUnixFamily, 0} // it has none
	if f.netlink {                  // the number the kernel gives is the process's
		name = binary.LittleEndian.AppendUint32([]byte{afNetlink, 0, 0, 0}, uint32(c.Pid))
		name = append(name, 0, 0, 0, 0)
	}
	if a[1] == 0 {
		return -EFAULT
	}
	return c.putAddress(a[1], a[2], name)
}

func sysGetsockopt(c *Context, a [6]uint64) int64 {
	f, err := c.socket(a[0])
	if err != 0 {
		return err
	}
	b, e := c.B.MemRead(a[4], 4)
	if e != nil {
		return -EFAULT
	}
	room := int32(binary.LittleEndian.Uint32(b))
	if room < 0 {
		return -EINVAL
	}
	var out []byte
	if f.sock != nil {
		if !f.sock.hasLevel(a[1], f.sockType) {
			return -EOPNOTSUPP
		}
		out = c.option(f, a[1], a[2])
	} else {
		out = c.pairOption(f, a[1], a[2])
	}
	if out == nil {
		return -ENOPROTOOPT
	}
	out = out[:min(len(out), int(room))]
	if c.B.MemWrite(a[3], out) != nil || c.B.MemWrite(a[4], binary.LittleEndian.AppendUint32(nil, uint32(len(out)))) != nil {
		return -EFAULT
	}
	return 0
}

// pairOption is an option of a netlink socket or of one end of a pair.
func (c *Context) pairOption(f *openFile, level, name uint64) []byte {
	if level != solSocket {
		return nil
	}
	v := []uint32{0}
	switch name {
	case soType:
		v[0] = uint32(f.sockType)
	case soError:
	case soSndbuf, soRcvbuf:
		v[0] = 212992
	case soPeercred:
		v = []uint32{uint32(f.peer.pid), f.peer.uid, f.peer.gid}
	case soPasscred:
		if f.passCred {
			v[0] = 1
		}
	case soDomain:
		if v[0] = afUnixFamily; f.netlink {
			v[0] = afNetlink
		}
	default:
		return nil
	}
	var out []byte
	for _, x := range v {
		out = binary.LittleEndian.AppendUint32(out, x)
	}
	return out
}

// sysSetsockopt accepts the options of a socket pair, none of which shows here.
func sysSetsockopt(c *Context, a [6]uint64) int64 {
	f, err := c.socket(a[0])
	if err != 0 {
		return err
	}
	if a[1] == solSocket && a[2] == soPasscred && f.unix() {
		b, e := c.B.MemRead(a[3], 4)
		switch {
		case a[4]&0xffffffff < 4:
			return -EINVAL
		case e != nil:
			return -EFAULT
		}
		f.passCred = binary.LittleEndian.Uint32(b) != 0
		return 0
	}
	if f.sock != nil {
		return c.setOption(f, a[1], a[2], a[3], a[4]&0xffffffff)
	}
	if a[1] != solSocket {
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
