package kernel

import (
	"context"
	"encoding/binary"
	"fmt"
	"iter"
	"maps"
	"net"
	"net/netip"
	"path"
	"slices"
	"strings"
	"time"
)

// Sockets of the Internet and Unix ones with a name. Those of the guest talk to each
// other here; what is beyond is an outside (network.go).

const (
	sockStream, sockDgram, sockRaw, sockSeqpacket = 1, 2, 3, 5

	msgPeek, msgTrunc, msgDontWait, msgWaitAll = 0x2, 0x20, 0x40, 0x100
)

// netSocket is what a socket has besides the queues of a pair. It is copied by snapshots,
// except for the outside: a connection cannot go back in time.
type netSocket struct {
	family, proto int

	local, peer address // their zero is none
	bound       bool    // local was asked for
	connected   bool
	connecting  bool
	result      *int64 // of a connect that waited, for when the call is repeated
	listening   bool
	backlog     int
	waiting     []incoming // connections that nobody has accepted
	err         int64      // to be told once
	reset       bool       // the peer has gone, leaving something undone

	inbox   []datagram // of a socket of datagrams
	groups  []netip.Addr
	options map[[2]uint64][]byte

	receiveWithin, sendWithin time.Duration // 0: any time

	out  *outside                    // of a connected stream
	outs map[netip.AddrPort]*outside // of one of datagrams, by where they go
}

type incoming struct {
	rx, tx int
	from   address
	who    ucred
}

type datagram struct {
	from address
	by   int // the queue of the socket that sent it
	data []byte
	with *attachment
}

// address is that of a socket: one of the Internet or, of a Unix one, a path, which is of
// the abstract ones if it starts with a zero.
type address struct {
	netip.AddrPort
	path string
}

func (s *netSocket) clone() *netSocket {
	if s == nil {
		return nil
	}
	n := *s
	n.waiting, n.inbox = slices.Clone(s.waiting), slices.Clone(s.inbox)
	n.options, n.outs = maps.Clone(s.options), maps.Clone(s.outs)
	return &n
}

// outsides are the connections of the socket.
func (s *netSocket) outsides(fn func(*outside)) {
	if s == nil {
		return
	}
	if s.out != nil {
		fn(s.out)
	}
	for _, o := range s.outs {
		fn(o)
	}
}

// Outside reports whether there is any connection with what is not the guest, which goes
// on while the guest does nothing.
func (c *Context) Outside() bool {
	any := false
	for f := range c.allFiles() {
		f.sock.outsides(func(o *outside) {
			dialing, _, _, _ := o.state()
			o.mu.Lock()
			any = any || dialing || !o.ended || o.unsent > 0
			o.mu.Unlock()
		})
	}
	return any
}

// AwaitOutside waits, in real time, for something to happen to a connection, at most d if
// that is not negative. stop is asked now and then whether to give up.
func (c *Context) AwaitOutside(d time.Duration, stop func() bool) (took time.Duration, happened bool) {
	start := time.Now()
	const look = 20 * time.Millisecond
	for {
		left := look
		if d >= 0 {
			if left = min(look, d-time.Since(start)); left <= 0 {
				return d, false
			}
		}
		t := time.NewTimer(left)
		select {
		case <-c.netWake():
			t.Stop()
			return time.Since(start), true
		case <-t.C:
			if stop() {
				return time.Since(start), false
			}
		}
	}
}

// News reports whether something happened to a connection since it was last asked, or
// waited for.
func (c *Context) News() bool {
	select {
	case <-c.wake:
		return true
	default:
		return false
	}
}

// Patience is how long nothing may arrive before waiting for it takes no time.
func (c *Context) Patience() time.Duration {
	if c.Net != nil && c.Net.Patience > 0 {
		return c.Net.Patience
	}
	return 30 * time.Second
}

func (c *Context) netWake() chan struct{} {
	if c.wake == nil {
		c.wake = make(chan struct{}, 1)
	}
	return c.wake
}

// CloseNetwork ends every connection with the outside.
func (c *Context) CloseNetwork() {
	for f := range c.allFiles() {
		f.sock.outsides((*outside).close)
	}
}

// keepOutsides closes the connections that some files have and others have not.
func keepOutsides(old []*openFile, now iter.Seq[*openFile]) {
	kept := map[*outside]bool{}
	for f := range now {
		f.sock.outsides(func(o *outside) { kept[o] = true })
	}
	for _, f := range old {
		f.sock.outsides(func(o *outside) {
			if !kept[o] {
				o.close()
			}
		})
	}
}

// ---- addresses -------------------------------------------------------------

func (c *Context) address(at, size uint64) (family int, a address, err int64) {
	if size > 128 {
		return 0, a, -EINVAL
	}
	b, e := c.B.MemRead(at, size)
	if e != nil {
		return 0, a, -EFAULT
	}
	if len(b) < 2 {
		return 0, a, -EINVAL
	}
	family = int(binary.LittleEndian.Uint16(b))
	switch family {
	case afUnixFamily:
		a.path = string(b[2:])
		if len(a.path) > 0 && a.path[0] != 0 {
			a.path, _, _ = strings.Cut(a.path, "\x00")
		}
	case afInet:
		if len(b) < 16 {
			return 0, a, -EINVAL
		}
		a.AddrPort = netip.AddrPortFrom(netip.AddrFrom4([4]byte(b[4:8])), binary.BigEndian.Uint16(b[2:]))
	case afInet6:
		if len(b) < 24 {
			return 0, a, -EINVAL
		}
		a.AddrPort = netip.AddrPortFrom(netip.AddrFrom16([16]byte(b[8:24])), binary.BigEndian.Uint16(b[2:]))
	}
	return family, a, 0
}

// bytes is the sockaddr of a, as a socket of a family shows it.
func (a address) bytes(family int) []byte {
	b := binary.LittleEndian.AppendUint16(nil, uint16(family))
	switch family {
	case afUnixFamily:
		if a.path == "" {
			return b
		}
		b = append(b, a.path...)
		if a.path[0] != 0 {
			b = append(b, 0)
		}
	case afInet:
		ip := netip.IPv4Unspecified()
		if own := a.Addr().Unmap(); own.Is4() {
			ip = own
		}
		v := ip.As4()
		b = append(append(binary.BigEndian.AppendUint16(b, a.Port()), v[:]...), make([]byte, 8)...)
	case afInet6:
		v := netip.IPv6Unspecified().As16()
		if a.IsValid() && (a.Addr() != netip.IPv4Unspecified()) {
			v = a.Addr().As16()
		}
		b = append(binary.BigEndian.AppendUint16(b, a.Port()), 0, 0, 0, 0)
		b = append(append(b, v[:]...), 0, 0, 0, 0)
	}
	return b
}

// putAddress writes an address where there is room for size, as accept and others do.
func (c *Context) putAddress(at, size uint64, b []byte) int64 {
	if at == 0 {
		return 0
	}
	n, err := c.B.MemRead(size, 4)
	if err != nil {
		return -EFAULT
	}
	room := int32(binary.LittleEndian.Uint32(n))
	if room < 0 {
		return -EINVAL
	}
	if c.B.MemWrite(at, b[:min(len(b), int(room))]) != nil || c.B.MemWrite(size, binary.LittleEndian.AppendUint32(nil, uint32(len(b)))) != nil {
		return -EFAULT
	}
	return 0
}

// here reports whether ip is this device.
func (c *Context) here(ip netip.Addr) bool {
	ip = ip.Unmap()
	if own, ok := c.Net.address6(); ok && ip == own {
		return true
	}
	return ip.IsLoopback() || ip.IsUnspecified() || ip == c.phoneAddress()
}

func (c *Context) sockets(fn func(f *openFile, s *netSocket) bool) {
	for p := range c.all() {
		for _, fd := range slices.Sorted(maps.Keys(p.files)) {
			if f := p.files[fd]; f.sock != nil && fn(f, f.sock) {
				return
			}
		}
	}
}

// at finds the socket of a kind that is at an address, for one that calls from another.
func (c *Context) at(kind int, to address, from *netSocket) (found *openFile) {
	c.sockets(func(f *openFile, s *netSocket) bool {
		if f.sockType != kind || (s.family == afUnixFamily) != (to.path != "") {
			return false
		}
		if to.path != "" {
			if to.path[0] == 0 && s.local.path == to.path || to.path[0] != 0 && c.fifos[to.path] == -f.pipeID {
				found = f
			}
			return found != nil
		}
		if !s.local.IsValid() || s.local.Port() != to.Port() {
			return false
		}
		if ip := s.local.Addr().Unmap(); !ip.IsUnspecified() && ip != to.Addr().Unmap() && !to.Addr().IsUnspecified() {
			return false
		}
		if s.connected && (from == nil || kind == sockStream || s.peer.Port() != from.local.Port()) {
			return false // it hears only from its peer
		}
		found = f
		return true
	})
	return found
}

func (c *Context) freePort(kind int) uint16 {
	const first, last = 32768, 60999
	for {
		if c.nextPort++; c.nextPort < first || c.nextPort > last {
			c.nextPort = first + 4001
		}
		used := false
		c.sockets(func(f *openFile, s *netSocket) bool {
			used = used || f.sockType == kind && s.local.IsValid() && s.local.Port() == uint16(c.nextPort)
			return used
		})
		if !used {
			return uint16(c.nextPort)
		}
	}
}

// ensureBound gives the socket a port, if it has none.
func (c *Context) ensureBound(f *openFile, ip netip.Addr) {
	s := f.sock
	if s.family == afUnixFamily {
		return
	}
	port := s.local.Port()
	if port == 0 {
		port = c.freePort(f.sockType)
	}
	if s.local.IsValid() && !s.local.Addr().IsUnspecified() {
		ip = s.local.Addr()
	}
	s.local.AddrPort = netip.AddrPortFrom(ip, port)
}

// ---- the calls -------------------------------------------------------------

func (c *Context) openSocket(family, kind, flags, proto uint64) int64 {
	if family != afUnixFamily {
		if c.Net == nil {
			return -EACCES // as for an application without the permission INTERNET
		}
		switch {
		case kind == sockRaw:
			return -EPERM
		case kind != sockStream && kind != sockDgram:
			return -ESOCKTNOSUPPORT
		case kind == sockStream && proto != 0 && proto != 6, kind == sockDgram && proto != 0 && proto != 17:
			return -EPROTONOSUPPORT
		}
	} else if kind != sockStream && kind != sockDgram && kind != sockSeqpacket {
		return -ESOCKTNOSUPPORT
	}
	if c.pipes == nil {
		c.pipes = map[int][]byte{}
	}
	c.nextPipeID++
	return int64(c.allocFd(&openFile{path: "socket:", kind: fkSocket, pipeID: c.nextPipeID, sockType: int(kind), flags: uint32(flags)&oNONBLOCK | oRDWR,
		sock: &netSocket{family: int(family), proto: int(proto)}}))
}

func (c *Context) bind(f *openFile, at, size uint64) int64 {
	s := f.sock
	family, a, err := c.address(at, size)
	switch {
	case err != 0:
		return err
	case family != s.family:
		if s.family == afUnixFamily {
			return -EINVAL
		}
		return -EAFNOSUPPORT
	case s.bound || s.connected || s.listening:
		return -EINVAL
	}
	if family == afUnixFamily {
		if a.path == "" { // a name of its choice
			c.nextPort++
			a.path = fmt.Sprintf("\x00%05x", c.nextPort)
		}
		if other := c.at(f.sockType, a, nil); other != nil {
			return -EADDRINUSE
		}
		if a.path[0] != 0 {
			p := c.absolute(a.path)
			dir := path.Dir(p)
			if _, _, _, exists := c.pathExists(p); exists {
				return -EADDRINUSE
			}
			if _, isDir, _, exists := c.pathExists(dir); !exists {
				return -ENOENT
			} else if !isDir {
				return -ENOTDIR
			}
			if err := c.refuses(p, Write); err != 0 {
				return err
			}
			set(&c.fifos, p, -f.pipeID)
			delete(c.deleted, p)
			c.notify(p, inCreate, 0)
		}
		s.local, s.bound = a, true
		return 0
	}
	if !c.here(a.Addr()) && !(a.Addr().Unmap().IsMulticast() && f.sockType == sockDgram) {
		return -EADDRNOTAVAIL
	}
	if a.Port() != 0 && a.Port() < 1024 {
		return -EACCES
	}
	if a.Port() != 0 {
		if other := c.at(f.sockType, a, nil); other != nil && (other.sock.listening || !s.flag(solSocket, soReuseAddr) || !other.sock.flag(solSocket, soReuseAddr)) &&
			!(s.flag(solSocket, soReusePort) && other.sock.flag(solSocket, soReusePort)) {
			return -EADDRINUSE
		}
	}
	s.local, s.bound = a, true
	c.ensureBound(f, a.Addr())
	return 0
}

func (c *Context) listen(f *openFile, backlog int32) int64 {
	s := f.sock
	switch {
	case f.sockType == sockDgram:
		return -EOPNOTSUPP
	case s.connected || s.connecting || s.family == afUnixFamily && !s.bound:
		return -EINVAL
	}
	ip := netip.IPv4Unspecified()
	if s.family == afInet6 {
		ip = netip.IPv6Unspecified()
	}
	c.ensureBound(f, ip)
	s.listening, s.backlog = true, int(min(uint32(backlog), 4096))
	f.peer = c.credentials()
	return 0
}

func (c *Context) accept(f *openFile, at, size, flags uint64) int64 {
	s := f.sock
	switch {
	case f.sockType == sockDgram:
		return -EOPNOTSUPP
	case !s.listening:
		return -EINVAL
	case len(s.waiting) == 0:
		return -EAGAIN
	}
	in := s.waiting[0]
	if err := c.putAddress(at, size, in.from.bytes(s.family)); err != 0 {
		return err
	}
	s.waiting = append([]incoming(nil), s.waiting[1:]...)
	local := s.local
	if s.family != afUnixFamily && local.Addr().IsUnspecified() {
		local.AddrPort = netip.AddrPortFrom(in.from.Addr(), local.Port())
	}
	fd := c.allocFd(&openFile{path: "socket:", kind: fkSocket, pipeID: in.rx, peerPipe: in.tx, sockType: f.sockType, flags: uint32(flags)&oNONBLOCK | oRDWR, peer: in.who,
		sock: &netSocket{family: s.family, proto: s.proto, local: local, peer: in.from, connected: true}})
	if flags&oCLOEXEC != 0 {
		set(&c.cloexec, fd, true)
	}
	return int64(fd)
}

// connect starts a connection. EINPROGRESS tells that it is being made.
func (c *Context) connect(f *openFile, at, size uint64) int64 {
	s := f.sock
	family, to, err := c.address(at, size)
	switch {
	case err != 0:
		return err
	case s.listening:
		return -EISCONN // and not EINVAL: it is what Linux says of a stream
	case s.connected && f.sockType != sockDgram:
		return -EISCONN
	case s.connecting:
		return -EALREADY
	}
	if family == 0 && f.sockType == sockDgram { // AF_UNSPEC: no longer connected
		s.peer, s.connected = address{}, false
		return 0
	}
	if family != s.family {
		if s.family == afUnixFamily {
			return -EINVAL
		}
		return -EAFNOSUPPORT
	}
	if s.family == afUnixFamily {
		if serve := c.service(to.path, f.sockType); serve != nil {
			s.connected, s.peer = true, to
			s.out = newOutside(c.netWake(), f.sockType != sockStream, func(context.Context) (net.Conn, error) { return serve(), nil })
			return 0
		}
		if err := c.reachName(&to); err != 0 {
			return err
		}
		return c.connectHere(f, to)
	}
	if ip := to.Addr(); ip.IsUnspecified() {
		to.AddrPort = netip.AddrPortFrom(loopbackOf(ip), to.Port())
	}
	if c.here(to.Addr()) {
		c.ensureBound(f, to.Addr())
		return c.connectHere(f, to)
	}
	dest := netip.AddrPortFrom(to.Addr().Unmap(), to.Port())
	if f.sockType == sockDgram {
		if err := c.Net.refuses("udp", dest); err != 0 && !dest.Addr().IsMulticast() {
			return err
		}
		own := c.ownAddress(s, to.Addr())
		if dest.Addr().IsMulticast() {
			own = c.sourceFor(s, dest.Addr())
		}
		c.ensureBound(f, own)
		s.peer, s.connected = to, true
		return 0
	}
	if err := c.Net.refuses("tcp", dest); err != 0 {
		return err
	}
	c.ensureBound(f, c.ownAddress(s, to.Addr()))
	if s.out != nil {
		s.out.close() // of a try that failed
	}
	s.peer, s.connecting = to, true
	s.out = newOutside(c.netWake(), false, func(ctx context.Context) (net.Conn, error) { return c.Net.dial(ctx, "tcp", dest.String()) })
	return -EINPROGRESS
}

func loopbackOf(ip netip.Addr) netip.Addr {
	if ip.Unmap().Is4() {
		return netip.AddrFrom4([4]byte{127, 0, 0, 1})
	}
	return netip.IPv6Loopback()
}

// ownAddress is that of the device from which it reaches another, as a socket of a family
// shows it.
func (c *Context) ownAddress(s *netSocket, to netip.Addr) netip.Addr {
	if own, ok := c.Net.address6(); ok && !to.Unmap().Is4() {
		return own
	}
	if s.family == afInet6 {
		return netip.AddrFrom16(c.phoneAddress().As16())
	}
	return c.phoneAddress()
}

// connectHere connects to a socket of the guest.
func (c *Context) connectHere(f *openFile, to address) int64 {
	s := f.sock
	other := c.at(f.sockType, to, s)
	if f.sockType == sockDgram {
		if other == nil && s.family == afUnixFamily {
			return c.noSuchName(to)
		}
		s.peer, s.connected = to, true
		return 0
	}
	if other == nil || !other.sock.listening {
		if s.family == afUnixFamily {
			return c.noSuchName(to)
		}
		return -ECONNREFUSED
	}
	if s.family == afUnixFamily && f.flags&oNONBLOCK != 0 && len(other.sock.waiting) > other.sock.backlog {
		return -EAGAIN
	}
	c.nextPipeID++
	f.peerPipe = c.nextPipeID
	from := s.local
	other.sock.waiting = append(slices.Clone(other.sock.waiting), incoming{rx: f.peerPipe, tx: f.pipeID, from: from, who: c.credentials()})
	f.peer = other.peer
	c.wrote(other.pipeID)
	c.wrote(f.pipeID)
	s.peer, s.connected = to, true
	return 0
}

// reachName makes the path of a Unix address absolute, and tells whether it can be used.
func (c *Context) reachName(to *address) int64 {
	if to.path == "" {
		return -EINVAL
	}
	if to.path[0] == 0 {
		return 0
	}
	to.path = c.absolute(to.path)
	if strings.HasPrefix(to.path, "/dev/socket/") {
		return -EACCES // the services of the system that are not for applications
	}
	return c.refuses(to.path, Write)
}

func (c *Context) noSuchName(to address) int64 {
	if to.path[0] != 0 {
		if _, _, _, exists := c.pathExists(to.path); !exists {
			return -ENOENT
		}
		for _, kind := range []int{sockStream, sockDgram, sockSeqpacket} {
			if other := c.at(kind, to, nil); other != nil && (kind != sockStream || other.sock.listening) {
				return -EPROTOTYPE
			}
		}
	}
	return -ECONNREFUSED
}

func sysConnect(c *Context, a [6]uint64) int64 {
	f, err := c.socket(a[0])
	if err != 0 {
		return err
	}
	s := f.sock
	if s == nil {
		return -EISCONN // a pair
	}
	if r := s.result; r != nil { // it waited for this
		s.result = nil
		return *r
	}
	if s.connecting {
		dialing, err, _, _ := s.out.state()
		if dialing {
			if f.flags&oNONBLOCK == 0 {
				return -EINPROGRESS // it waited for as long as SO_SNDTIMEO says
			}
			return -EALREADY
		}
		c.connectionMade(f)
		s.out.takeError()
		return -err
	}
	return c.connect(f, a[1], a[2])
}

// connectionMade notes how a connection that was being made came out.
func (c *Context) connectionMade(f *openFile) {
	s := f.sock
	if s == nil || !s.connecting {
		return
	}
	if dialing, err, _, _ := s.out.state(); !dialing {
		s.connecting, s.connected = false, err == 0
	}
}

// connected reports whether a call that waits for a connection has its result, and keeps
// it for when the call is repeated.
func (c *Context) connected(f *openFile) bool {
	s := f.sock
	if s.result != nil || !s.connecting {
		return true
	}
	if dialing, _, _, _ := s.out.state(); dialing {
		return false
	}
	c.connectionMade(f)
	r := -s.out.takeError()
	s.result = &r
	return true
}

// waitToConnect starts a connection of a socket that blocks, and tells whether there is
// something to wait for.
func (c *Context) waitToConnect(a [6]uint64) (f *openFile, waits bool) {
	f, err := c.socket(a[0])
	if err != 0 || f.sock == nil || f.flags&oNONBLOCK != 0 {
		return nil, false
	}
	s := f.sock
	if s.connecting && s.result == nil { // the call is repeated, to look again
		return f, true
	}
	if s.result != nil {
		return nil, false
	}
	if r := c.connect(f, a[1], a[2]); r != -EINPROGRESS {
		s.result = &r
		return nil, false
	}
	return f, true
}

// ---- data ------------------------------------------------------------------

// sendTo sends d, to an address if one is given.
func (c *Context) sendTo(f *openFile, d []byte, to *address) int64 {
	s := f.sock
	if f.sockType == sockDgram {
		return c.sendDatagram(f, d, to)
	}
	c.connectionMade(f)
	switch {
	case s.connecting:
		return -EAGAIN
	case f.shutWr:
		return -EPIPE
	case !s.connected:
		if s.family == afUnixFamily {
			return -ENOTCONN
		}
		return -EPIPE
	case to != nil && s.family == afUnixFamily:
		return -EISCONN
	case s.out != nil:
		return s.out.write(d)
	case s.err != 0:
		err := s.err
		s.err = 0
		return -err
	case s.reset:
		return -EPIPE
	case s.family != afUnixFamily && !c.socketOpen(f.peerPipe):
		s.err, s.reset = EPIPE, true // what comes back is told in the next call
		return int64(len(d))
	}
	return c.sendQueue(f, d)
}

func (c *Context) sendDatagram(f *openFile, d []byte, to *address) int64 {
	s := f.sock
	if s.err != 0 {
		err := s.err
		s.err = 0
		return -err
	}
	dest := s.peer
	switch {
	case f.shutWr:
		return -EPIPE
	case to != nil:
		dest = *to
	case !s.connected && s.family == afUnixFamily:
		return -ENOTCONN
	case !s.connected:
		return -EDESTADDRREQ
	}
	if s.family == afUnixFamily {
		if s.out != nil && to == nil {
			return s.out.write(d)
		}
		if c.service(dest.path, f.sockType) != nil {
			return int64(len(d)) // told to nobody
		}
		if err := c.reachName(&dest); err != 0 {
			return err
		}
	} else {
		if len(d) > 65507 {
			return -EMSGSIZE
		}
		if ip := dest.Addr(); ip.IsUnspecified() {
			dest.AddrPort = netip.AddrPortFrom(loopbackOf(ip), dest.Port())
		}
		if dest.Addr().Unmap().IsMulticast() {
			c.ensureBound(f, anyOf(s))
			return c.sendToGroup(f, d, dest)
		}
		if !c.here(dest.Addr()) {
			return c.sendOutside(f, d, netip.AddrPortFrom(dest.Addr().Unmap(), dest.Port()))
		}
		c.ensureBound(f, anyOf(s))
	}
	other := c.at(sockDgram, dest, s)
	if other == nil {
		if s.family == afUnixFamily {
			return c.noSuchName(dest)
		}
		if s.connected { // what comes back is told in the next call
			s.err = ECONNREFUSED
		}
		return int64(len(d))
	}
	from := s.local
	if s.family != afUnixFamily {
		if from.Addr().IsUnspecified() {
			from.AddrPort = netip.AddrPortFrom(loopbackOf(dest.Addr()), from.Port())
		}
	}
	if !c.deliver(other, from, f, d) && s.family == afUnixFamily {
		return -EAGAIN
	}
	return int64(len(d)) // or it is lost
}

// deliver leaves a datagram from f for another socket. It reports false if it has too many.
func (c *Context) deliver(to *openFile, from address, f *openFile, d []byte) bool {
	held := 0
	for _, x := range to.sock.inbox {
		held += len(x.data)
	}
	if held+len(d) > 212992 {
		return false
	}
	to.sock.inbox = append(slices.Clone(to.sock.inbox), datagram{from, f.pipeID, slices.Clone(d), c.takeWith(f, to.passCred)})
	c.wrote(to.pipeID)
	return true
}

// anyOf is the address of a socket that has none.
func anyOf(s *netSocket) netip.Addr {
	if s.family == afInet6 {
		return netip.IPv6Unspecified()
	}
	return netip.IPv4Unspecified()
}

func (c *Context) sendOutside(f *openFile, d []byte, to netip.AddrPort) int64 {
	s := f.sock
	if err := c.Net.refuses("udp", to); err != 0 {
		return err
	}
	c.ensureBound(f, c.ownAddress(s, to.Addr()))
	o := s.outs[to]
	if o == nil {
		o = newOutside(c.netWake(), true, func(ctx context.Context) (net.Conn, error) { return c.Net.dial(ctx, "udp", to.String()) })
		s.outs = maps.Clone(s.outs)
		set(&s.outs, to, o)
	}
	return o.write(d)
}

// receive takes up to n bytes, or one message. ok is false when there is nothing yet.
func (c *Context) receive(f *openFile, n uint64, peek bool) (d []byte, whole int, from address, err int64, ok bool) {
	s := f.sock
	if f.sockType == sockDgram {
		if s.err != 0 {
			err, s.err = -s.err, 0
			return nil, 0, from, err, true
		}
		if len(s.inbox) > 0 {
			x := s.inbox[0]
			if !peek {
				s.inbox = s.inbox[1:]
			}
			if s.family == afUnixFamily { // the name is the one it has now
				c.sockets(func(o *openFile, t *netSocket) bool {
					if o.pipeID == x.by {
						x.from = t.local
					}
					return o.pipeID == x.by
				})
			}
			c.came = arrival{who: nobody}
			if x.with != nil {
				c.came = arrival{x.with.files, x.with.who}
			}
			return x.data[:min(uint64(len(x.data)), n)], len(x.data), x.from, 0, true
		}
		for _, to := range slices.SortedFunc(maps.Keys(s.outs), netip.AddrPort.Compare) {
			if d, whole, err, ok := s.outs[to].read(n, peek); ok && (err == 0 || s.connected) {
				from.AddrPort = to
				return d, whole, from, -err, true
			}
		}
		if s.out != nil {
			d, whole, err, ok = s.out.read(n, peek)
			return d, whole, s.peer, -err, ok
		}
		return nil, 0, from, 0, f.shutRd
	}
	c.connectionMade(f)
	switch {
	case s.connecting:
		return nil, 0, from, 0, false
	case !s.connected && s.out == nil:
		if f.shutRd {
			return nil, 0, from, 0, true
		}
		if s.family == afUnixFamily {
			return nil, 0, from, -EINVAL, true
		}
		return nil, 0, from, -ENOTCONN, true
	case s.out != nil:
		if f.shutRd {
			return nil, 0, from, 0, true
		}
		d, whole, err, ok = s.out.read(n, peek)
		return d, whole, s.peer, -err, ok
	}
	if s.err != 0 && s.err != EPIPE && len(c.pipes[f.pipeID]) == 0 {
		err, s.err = -s.err, 0
		return nil, 0, from, err, true
	}
	d, whole, ok = c.recvQueue(f, n, peek)
	return d, whole, s.peer, 0, ok
}

// netEvents is what poll reports for a socket.
func (c *Context) netEvents(f *openFile) (ev uint32) {
	s := f.sock
	c.connectionMade(f)
	if f.sockType == sockDgram {
		if len(s.inbox) > 0 || f.shutRd {
			ev = pollIn
		}
		if s.err != 0 {
			ev |= pollErr
		}
		s.outsides(func(o *outside) { ev |= o.polled() & (pollIn | pollErr) })
		return ev | pollOut
	}
	switch {
	case s.listening:
		if len(s.waiting) > 0 {
			return pollIn
		}
		return 0
	case s.out != nil:
		ev = s.out.polled()
		if f.shutRd && !s.connecting {
			ev |= pollIn
		}
		return ev
	case !s.connected:
		return pollOut | pollHup
	}
	ev = c.queueEvents(f)
	if s.reset {
		ev |= pollHup | pollIn | pollRdHup
	}
	if s.err != 0 {
		ev |= pollErr
	}
	return ev
}

// unread is how many bytes can be read now, of the next datagram in those.
func (c *Context) unread(f *openFile) int {
	s := f.sock
	if f.sockType == sockDgram {
		if len(s.inbox) > 0 {
			return len(s.inbox[0].data)
		}
		n := 0
		s.outsides(func(o *outside) {
			if d, whole, _, ok := o.read(0, true); ok && n == 0 && d != nil {
				n = whole
			}
		})
		return n
	}
	if s.out != nil {
		_, _, _, n := s.out.state()
		return n
	}
	if f.framed() && len(c.pipes[f.pipeID]) > 0 {
		return int(binary.LittleEndian.Uint32(c.pipes[f.pipeID]))
	}
	return len(c.pipes[f.pipeID])
}

// hasAll reports whether n bytes can be read from a stream, or it will give no more.
func (c *Context) hasAll(f *openFile, n uint64) bool {
	ev := c.fileEvents(f)
	if f.sock == nil {
		return uint64(len(c.pipes[f.pipeID])) >= n || ev&pollHup != 0
	}
	over := ev&(pollHup|pollErr) != 0 || f.shutRd
	if o := f.sock.out; o != nil {
		o.mu.Lock()
		over = over || o.ended
		o.mu.Unlock()
	} else {
		over = over || !c.socketOpenTx(f.pipeID)
	}
	return over || uint64(c.unread(f)) >= n
}

// sockName answers getsockname and getpeername.
func (c *Context) sockName(f *openFile, at, size uint64, peer bool) int64 {
	s := f.sock
	a := s.local
	if peer {
		c.connectionMade(f)
		if !s.connected {
			return -ENOTCONN
		}
		a = s.peer
	}
	if at == 0 {
		return -EFAULT
	}
	return c.putAddress(at, size, a.bytes(s.family))
}

func (c *Context) shutdown(f *openFile, how uint64) int64 {
	s := f.sock
	c.connectionMade(f)
	if s.listening {
		s.listening = false
		c.turnAway(s)
		return 0
	}
	if !s.connected {
		return -ENOTCONN
	}
	f.shutRd = f.shutRd || how != 1
	if how != 0 && !f.shutWr {
		f.shutWr = true
		if s.out != nil {
			s.out.finish()
		}
	}
	c.wrote(f.pipeID)
	return 0
}

// ---- options ---------------------------------------------------------------

const (
	solSocket                                    = 1
	soReuseAddr, soType, soError                 = 2, 3, 4
	soSndbuf, soRcvbuf, soLinger                 = 7, 8, 13
	soReusePort, soPeercred, soRcvtimeo          = 15, 17, 20
	soSndtimeo, soAcceptconn, soProtocol         = 21, 30, 38
	soDomain, soMark, soBindToDevice, soCookie   = 39, 36, 25, 57
	soRcvtimeoNew, soSndtimeoNew                 = 66, 67
	ipprotoIP, ipprotoTCP, ipprotoUDP, ipprotoV6 = 0, 6, 17, 41
	tcpMaxseg, tcpInfo                           = 2, 11
)

func (s *netSocket) flag(level, name uint64) bool {
	for _, b := range s.options[[2]uint64{level, name}] {
		if b != 0 {
			return true
		}
	}
	return false
}

func (c *Context) setOption(f *openFile, level, name, at, size uint64) int64 {
	s := f.sock
	b, err := c.B.MemRead(at, min(size, 256))
	if err != nil {
		return -EFAULT
	}
	if err, ok := c.groupOption(s, f.sockType, level, name, b); ok {
		return err
	}
	const last = 82 // of the options that sockets of every kind have
	switch {
	case !s.hasLevel(level, f.sockType), level == solSocket && name > last:
		return -ENOPROTOOPT
	case level == solSocket:
		switch name {
		case soMark, soBindToDevice:
			return -EPERM
		case soType, soError, soDomain, soProtocol, soAcceptconn, soPeercred, soCookie:
			return -ENOPROTOOPT
		case soRcvtimeo, soSndtimeo, soRcvtimeoNew, soSndtimeoNew:
			if len(b) < int(2*c.word()) {
				return -EINVAL
			}
			d, ok := timevalOf(b, c.word())
			if !ok {
				return -EDOM
			}
			if name == soRcvtimeo || name == soRcvtimeoNew {
				s.receiveWithin = d
			} else {
				s.sendWithin = d
			}
		case soSndbuf, soRcvbuf:
			if len(b) >= 4 { // which is doubled, for what Linux keeps besides the data
				b = binary.LittleEndian.AppendUint32(nil, max(2*min(binary.LittleEndian.Uint32(b), 212992), 4608))
			}
		}
	}
	if len(b) < 4 && !(level == ipprotoIP && len(b) > 0) {
		return -EINVAL
	}
	if level == solSocket && slices.Contains([]uint64{soReuseAddr, 5, 6, 9, 10, soReusePort}, name) || // DONTROUTE, BROADCAST, KEEPALIVE, OOBINLINE
		level == ipprotoTCP && (name == 1 || name == 3 || name == 12) || level == ipprotoV6 && name == 26 { // NODELAY, CORK, QUICKACK; V6ONLY
		v := uint32(0)
		if binary.LittleEndian.Uint32(b) != 0 {
			v = 1
		}
		b = binary.LittleEndian.AppendUint32(nil, v)
	}
	s.options = maps.Clone(s.options)
	set(&s.options, [2]uint64{level, name}, b)
	return 0
}

// hasLevel reports whether the options of a level are of a socket like this.
func (s *netSocket) hasLevel(level uint64, kind int) bool {
	return level == solSocket || s.family != afUnixFamily && (level == ipprotoIP || level == ipprotoV6 && s.family == afInet6 ||
		level == ipprotoTCP && kind == sockStream || level == ipprotoUDP && kind == sockDgram)
}

// firstOptions are the values that are not zero from the start.
var firstOptions = map[[2]uint64]int64{
	{ipprotoTCP, tcpMaxseg}: 1448, {ipprotoTCP, 4}: 7200, {ipprotoTCP, 5}: 75, {ipprotoTCP, 6}: 9, // KEEPIDLE, KEEPINTVL, KEEPCNT
	{ipprotoIP, 2}: 64, {ipprotoIP, 10}: 1, {ipprotoIP, 33}: 1, {ipprotoIP, 34}: 1, {ipprotoV6, 16}: 64, // TTL, MTU_DISCOVER, MULTICAST_TTL and _LOOP; UNICAST_HOPS
}

func timevalOf(b []byte, word uint64) (time.Duration, bool) {
	var sec, usec int64
	if word == 8 {
		sec, usec = int64(binary.LittleEndian.Uint64(b)), int64(binary.LittleEndian.Uint64(b[8:]))
	} else {
		sec, usec = int64(int32(binary.LittleEndian.Uint32(b))), int64(int32(binary.LittleEndian.Uint32(b[4:])))
	}
	if usec < 0 || usec >= 1e6 {
		return 0, false
	}
	return time.Duration(max(sec, 0))*time.Second + time.Duration(usec)*time.Microsecond, true
}

// option gives the value of one.
func (c *Context) option(f *openFile, level, name uint64) []byte {
	s := f.sock
	number := func(v int64) []byte { return binary.LittleEndian.AppendUint32(nil, uint32(v)) }
	if level == solSocket {
		switch name {
		case soType:
			return number(int64(f.sockType))
		case soDomain:
			return number(int64(s.family))
		case soProtocol:
			switch {
			case s.family == afUnixFamily:
				return number(0)
			case f.sockType == sockStream:
				return number(ipprotoTCP)
			}
			return number(ipprotoUDP)
		case soAcceptconn:
			if s.listening {
				return number(1)
			}
			return number(0)
		case soError:
			err := s.err
			if s.err = 0; s.out != nil && err == 0 {
				c.connectionMade(f)
				err = s.out.takeError()
			}
			return number(err)
		case soPeercred:
			if s.family != afUnixFamily || !s.connected {
				return append(append(number(0), number(-1)...), number(-1)...)
			}
			return append(append(number(int64(f.peer.pid)), number(int64(f.peer.uid))...), number(int64(f.peer.gid))...)
		case soPasscred:
			return number(int64(b2i(f.passCred)))
		}
	}
	if v, ok := s.options[[2]uint64{level, name}]; ok {
		return v
	}
	switch {
	case level == solSocket && (name == soSndbuf || name == soRcvbuf):
		if s.family != afUnixFamily && f.sockType == sockStream {
			return number(map[uint64]int64{soSndbuf: 87040, soRcvbuf: 131072}[name])
		}
		return number(212992)
	case level == solSocket && name == soLinger:
		return make([]byte, 8)
	case level == solSocket && (name == soRcvtimeo || name == soSndtimeo):
		return make([]byte, 2*c.word())
	case level == ipprotoTCP && f.sockType == sockStream && name == tcpInfo:
		b := make([]byte, 104)
		if b[0] = 7; s.connected { // TCP_CLOSE or TCP_ESTABLISHED
			b[0] = 1
		}
		return b
	}
	return number(firstOptions[[2]uint64{level, name}])
}

// hangUp tells the others that a socket nobody has open any more is gone.
func (c *Context) hangUp(f *openFile) {
	s := f.sock
	if s == nil {
		return
	}
	s.outsides((*outside).close)
	c.turnAway(s)
	if s.connected && f.sockType == sockStream && len(c.pipes[f.pipeID]) > 0 { // what it did not read
		c.reset(f.peerPipe)
	}
	delete(c.pipes, f.pipeID)
}

// turnAway ends the connections that nobody accepted.
func (c *Context) turnAway(s *netSocket) {
	for _, in := range s.waiting {
		c.reset(in.tx)
	}
	s.waiting = nil
}

// reset ends at once the connection of the socket that reads a queue.
func (c *Context) reset(queue int) {
	c.sockets(func(f *openFile, s *netSocket) bool {
		if f.pipeID == queue {
			s.err, s.reset = ECONNRESET, true
		}
		return f.pipeID == queue
	})
}
