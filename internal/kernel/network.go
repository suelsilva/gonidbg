package kernel

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"
	"syscall"
	"time"
)

// Network is what the sockets of the guest reach outside of it. IPv6 only if it has an
// address of it, and only what the guest starts: no port is ever opened for others. 127.0.0.1 and Unix sockets are
// always the guest's own, and never this machine's.
type Network struct {
	// LAN lets the guest reach private addresses too: the network this machine is in.
	// Without it they are answered as if there was no route.
	LAN bool
	// Allow, if not nil, has the last word on a destination. network is "tcp" or "udp".
	Allow func(network string, to netip.AddrPort) bool
	// Dial, if not nil, makes the connections instead of this machine's network. What it
	// returns can as well be one end of a net.Pipe with a server of a test on the other.
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
	// Resolve, if not nil, finds the addresses of a name instead of this machine's.
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	// Address is what the guest is told that its own address is; not valid: DeviceAddress.
	Address netip.Addr
	// Address6 is what the guest is told that its IPv6 address is. Not valid: it has none,
	// and is in a network without IPv6.
	Address6 netip.Addr
	// Patience is how long a wait takes real time with nothing arriving, before the
	// emulator goes back to skipping over it. 0: 30 seconds.
	Patience time.Duration
	// Log, if not nil, is told of each connection when it is made, or not, and of each
	// name looked up ("dns"). It is called from other goroutines, maybe several at once.
	Log func(network, to string, err error)
}

// DeviceAddress is the one of the device in its Wi-Fi network, unless told another.
var DeviceAddress = netip.AddrFrom4([4]byte{192, 168, 0, 104})

func (n *Network) address() netip.Addr {
	if n != nil && n.Address.Is4() {
		return n.Address
	}
	return DeviceAddress
}

// address6 is the IPv6 address of the device, if it has one.
func (n *Network) address6() (netip.Addr, bool) {
	if n == nil || !n.Address6.Is6() || n.Address6.Is4In6() {
		return netip.Addr{}, false
	}
	return n.Address6, true
}

var (
	carrierNAT = netip.MustParsePrefix("100.64.0.0/10")
	thisHost   = netip.MustParsePrefix("0.0.0.0/8")
	reserved   = netip.MustParsePrefix("240.0.0.0/4")
)

// refuses gives the error for a destination that the guest may not reach, or 0.
func (n *Network) refuses(network string, to netip.AddrPort) int64 {
	ip := to.Addr()
	_, six := n.address6()
	switch {
	case ip.Is6() && (!six || ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast()), !n.LAN && ip.Is6() && !ip.IsGlobalUnicast():
		return -ENETUNREACH
	case thisHost.Contains(ip), reserved.Contains(ip), ip.IsLoopback(), ip.IsMulticast():
		return -ENETUNREACH
	case !n.LAN && (ip.IsPrivate() || ip.IsLinkLocalUnicast() || carrierNAT.Contains(ip)):
		return -ENETUNREACH
	case n.Allow != nil && !n.Allow(network, to):
		return -ENETUNREACH
	}
	return 0
}

func (n *Network) dial(ctx context.Context, network, address string) (net.Conn, error) {
	dial := n.Dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: 127 * time.Second}).DialContext // as many tries as Linux makes
		if to, err := netip.ParseAddrPort(address); err == nil && to.Addr().Is6() {
			network += "6"
		} else {
			network += "4"
		}
	}
	conn, err := dial(ctx, network, address)
	if n.Log != nil {
		n.Log(network, address, err)
	}
	return conn, err
}

// errnoOf is the guest's number for an error of the network of this machine.
func errnoOf(err error) int64 {
	var timeout net.Error
	for e, n := range map[error]int64{syscall.ECONNREFUSED: ECONNREFUSED, syscall.ECONNRESET: ECONNRESET, syscall.EPIPE: EPIPE,
		syscall.ENETUNREACH: ENETUNREACH, syscall.EHOSTUNREACH: EHOSTUNREACH, syscall.ETIMEDOUT: ETIMEDOUT, syscall.EMSGSIZE: EMSGSIZE} {
		if errors.Is(err, e) {
			return n
		}
	}
	switch {
	case errors.As(err, &timeout) && timeout.Timeout(), errors.Is(err, os.ErrDeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		return ETIMEDOUT
	case errors.Is(err, io.ErrClosedPipe), errors.Is(err, net.ErrClosed):
		return ECONNRESET
	}
	return ECONNREFUSED
}

// outside is a connection with something that is not the guest. Goroutines do what may
// take time, and the guest finds here how things are.
type outside struct {
	datagrams bool
	wake      chan struct{} // told of whatever happens
	cancel    context.CancelFunc

	mu       sync.Mutex
	room     sync.Cond // what was received was read, or it is over
	more     sync.Cond // there is something to send, or it is over
	conn     net.Conn
	dialing  bool
	err      int64 // why there is no connection, or how it ended
	received [][]byte
	unread   int
	ended    bool // nothing else will arrive
	sending  [][]byte
	unsent   int
	noMore   bool // the guest will send nothing else
	closed   bool
	events   uint64
}

const (
	maxUnread = 4 << 20
	maxUnsent = 1 << 20
	lingers   = 10 * time.Second // to send what is left after a close
)

// newOutside starts a connection.
func newOutside(wake chan struct{}, datagrams bool, dial func(context.Context) (net.Conn, error)) *outside {
	ctx, cancel := context.WithCancel(context.Background())
	o := &outside{datagrams: datagrams, wake: wake, cancel: cancel, dialing: true}
	o.room.L, o.more.L = &o.mu, &o.mu
	go func() {
		conn, err := dial(ctx)
		o.mu.Lock()
		o.dialing = false
		if o.closed && conn != nil && len(o.sending) == 0 {
			conn.Close()
			conn, err = nil, net.ErrClosed
		}
		if err != nil {
			o.err, o.ended, o.noMore = errnoOf(err), true, true
			o.happened()
			o.mu.Unlock()
			return
		}
		o.conn = conn
		o.happened()
		o.mu.Unlock()
		go o.send()
		o.receive()
	}()
	return o
}

// happened tells who waits, of something new. The lock is held.
func (o *outside) happened() {
	o.events++
	o.tell()
}

func (o *outside) tell() {
	select {
	case o.wake <- struct{}{}:
	default: // it was told, and has not looked yet
	}
}

func (o *outside) receive() {
	buf := make([]byte, 64<<10)
	for {
		n, err := o.conn.Read(buf)
		o.mu.Lock()
		if n > 0 || err == nil && o.datagrams {
			o.received = append(o.received, append([]byte(nil), buf[:n]...))
			o.unread += n
		}
		if err != nil {
			if !errors.Is(err, io.EOF) && !o.closed {
				o.err = errnoOf(err)
			}
			if o.ended = !o.datagrams || o.closed; !o.ended { // a datagram was refused; others may not be
				o.happened()
				o.mu.Unlock()
				time.Sleep(10 * time.Millisecond)
				continue
			}
			o.happened()
			o.mu.Unlock()
			return
		}
		o.happened()
		for o.unread > maxUnread && !o.closed {
			o.room.Wait()
		}
		o.mu.Unlock()
	}
}

func (o *outside) send() {
	o.mu.Lock()
	defer o.mu.Unlock()
	for {
		for len(o.sending) == 0 && !o.noMore && !o.closed {
			o.more.Wait()
		}
		if len(o.sending) == 0 {
			if half, ok := o.conn.(interface{ CloseWrite() error }); ok && !o.closed {
				_ = half.CloseWrite()
			}
			for !o.closed {
				o.more.Wait()
			}
			o.conn.Close()
			o.cancel()
			return
		}
		b := o.sending[0]
		if o.closed {
			_ = o.conn.SetWriteDeadline(time.Now().Add(lingers))
		}
		o.mu.Unlock()
		_, err := o.conn.Write(b)
		o.mu.Lock()
		full := o.unsent > maxUnsent
		o.sending = o.sending[1:]
		o.unsent -= len(b)
		if err != nil {
			o.err, o.sending, o.unsent = errnoOf(err), nil, 0
			if !o.datagrams {
				o.noMore, o.ended = true, true
			}
		}
		if err != nil || full && o.unsent <= maxUnsent {
			o.happened()
		} else {
			o.tell()
		}
	}
}

// close ends the connection, after sending what there is to send.
func (o *outside) close() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return
	}
	o.closed, o.noMore = true, true
	o.room.Broadcast()
	o.more.Broadcast()
	if o.conn == nil && len(o.sending) == 0 {
		o.cancel()
	}
}

// finish is shutdown of the side that sends.
func (o *outside) finish() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.noMore = true
	o.more.Broadcast()
}

// write leaves b to be sent. It is refused with EAGAIN if there is too much already.
func (o *outside) write(b []byte) int64 {
	o.mu.Lock()
	defer o.mu.Unlock()
	switch {
	case o.err != 0 && !o.datagrams:
		return -EPIPE
	case o.err != 0:
		err := o.err
		o.err = 0
		return -err
	case o.noMore:
		return -EPIPE
	case o.unsent > maxUnsent:
		return -EAGAIN
	}
	o.sending = append(o.sending, append([]byte(nil), b...))
	o.unsent += len(b)
	o.more.Signal()
	return int64(len(b))
}

// read takes up to n bytes, or one datagram. ok is false when there is nothing yet; with
// it, an empty result is the end, or an error in err.
func (o *outside) read(n uint64, peek bool) (d []byte, whole int, err int64, ok bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.received) == 0 {
		if o.err != 0 && !peek {
			err, o.err = o.err, 0
			return nil, 0, err, true
		}
		return nil, 0, 0, o.ended
	}
	if o.datagrams {
		b := o.received[0]
		if !peek {
			o.received = o.received[1:]
			o.unread -= len(b)
		}
		return b[:min(uint64(len(b)), n)], len(b), 0, true
	}
	for i := 0; i < len(o.received) && uint64(len(d)) < n; i++ {
		b := o.received[i]
		d = append(d, b[:min(uint64(len(b)), n-uint64(len(d)))]...)
	}
	if !peek {
		left := len(d)
		for left > 0 {
			if b := o.received[0]; len(b) <= left {
				o.received, left = o.received[1:], left-len(b)
			} else {
				o.received[0], left = b[left:], 0
			}
		}
		o.unread -= len(d)
		o.room.Signal()
	}
	return d, len(d), 0, true
}

// polled is what poll reports.
func (o *outside) polled() (ev uint32) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.dialing {
		return 0
	}
	if len(o.received) > 0 {
		ev |= pollIn
	}
	if o.ended {
		ev |= pollIn | pollRdHup
	}
	if o.unsent <= maxUnsent || o.ended {
		ev |= pollOut
	}
	if o.err != 0 {
		ev |= pollErr | pollIn
	}
	if o.ended && (o.noMore || o.err != 0) {
		ev |= pollHup
	}
	return ev
}

func (o *outside) state() (dialing bool, err int64, events uint64, unread int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.dialing, o.err, o.events, o.unread
}

// takeError is SO_ERROR.
func (o *outside) takeError() int64 {
	o.mu.Lock()
	defer o.mu.Unlock()
	err := o.err
	o.err = 0
	return err
}
