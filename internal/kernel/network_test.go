package kernel

import (
	"bytes"
	"context"
	"io"
	"net"
	"syscall"
	"testing"
	"time"
)

// pipeOutside is an outside with one end of a pipe, and the other end.
func pipeOutside(datagrams bool) (*outside, net.Conn, chan struct{}) {
	guest, world := net.Pipe()
	wake := make(chan struct{}, 1)
	return newOutside(wake, datagrams, func(context.Context) (net.Conn, error) { return guest, nil }), world, wake
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(what)
		}
	}
}

// Neither direction keeps more than so much.
func TestOutsideLimits(t *testing.T) {
	o, world, _ := pipeOutside(false)
	defer world.Close()
	defer o.close()
	sent := make(chan int, 1)
	go func() {
		n := 0
		_ = world.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
		for n < 64<<20 {
			k, err := world.Write(make([]byte, 1<<16))
			if n += k; err != nil {
				break
			}
		}
		sent <- n
	}()
	if n := <-sent; n < maxUnread || n > maxUnread+1<<17 {
		t.Errorf("it took %d bytes that nobody read", n)
	}
	total := 0
	for {
		d, whole, err, ok := o.read(1<<20, false)
		if !ok {
			break
		}
		if err != 0 || whole != len(d) || len(d) == 0 {
			t.Fatal(len(d), whole, err)
		}
		total += len(d)
	}
	if _, _, _, left := o.state(); left != 0 || total < maxUnread {
		t.Errorf("%d left of %d", left, total)
	}
	n := 0
	for n < 64<<20 && o.write(make([]byte, 1<<16)) > 0 {
		n += 1 << 16
	}
	if n < maxUnsent || n > maxUnsent+1<<17 || o.polled()&pollOut != 0 {
		t.Errorf("it took %d bytes to send, and says %#x", n, o.polled())
	}
}

// What is read in parts is all there, and looking does not take it.
func TestOutsideReads(t *testing.T) {
	o, world, wake := pipeOutside(false)
	go func() {
		_, _ = world.Write([]byte("abcdef"))
		_, _ = world.Write([]byte("ghi"))
	}()
	until(t, "nothing came", func() bool { _, _, _, n := o.state(); return n == 9 })
	<-wake
	for _, want := range []struct {
		n    uint64
		peek bool
		is   string
	}{{8, true, "abcdefgh"}, {2, false, "ab"}, {3, true, "cde"}, {5, false, "cdefg"}, {9, false, "hi"}} {
		if d, _, _, ok := o.read(want.n, want.peek); !ok || string(d) != want.is {
			t.Errorf("read %d: %q, want %q", want.n, d, want.is)
		}
	}
	if o.polled()&(pollIn|pollHup) != 0 {
		t.Errorf("empty, and says %#x", o.polled())
	}
	world.Close()
	until(t, "no end", func() bool { return o.polled()&pollRdHup != 0 })
	if d, _, err, ok := o.read(9, false); len(d) != 0 || err != 0 || !ok {
		t.Errorf("the end is %q %d %v", d, err, ok)
	}
	o.close()
}

// An error is told once, and not to who only looks.
func TestOutsideErrors(t *testing.T) {
	wake := make(chan struct{}, 1)
	o := newOutside(wake, false, func(context.Context) (net.Conn, error) { return nil, syscall.EHOSTUNREACH })
	<-wake
	if got := o.polled(); got != pollIn|pollOut|pollErr|pollHup|pollRdHup {
		t.Errorf("refused: %#x", got)
	}
	if _, _, err, _ := o.read(1, true); err != 0 {
		t.Errorf("a look took the error %d", err)
	}
	if err := o.takeError(); err != EHOSTUNREACH || o.takeError() != 0 {
		t.Errorf("error %d", err)
	}
	if got := o.polled(); got != pollIn|pollOut|pollHup|pollRdHup {
		t.Errorf("told: %#x", got)
	}
	if o.write([]byte("x")) != -EPIPE {
		t.Error("it can be written to")
	}
}

// What was written before close arrives, even if there was no connection yet, and one
// that is not made is given up.
func TestOutsideCloses(t *testing.T) {
	guest, world := net.Pipe()
	made := make(chan struct{})
	o := newOutside(make(chan struct{}, 1), false, func(context.Context) (net.Conn, error) { <-made; return guest, nil })
	o.write([]byte("last words"))
	o.close()
	close(made)
	if b, _ := io.ReadAll(world); !bytes.Equal(b, []byte("last words")) {
		t.Errorf("it got %q", b)
	}
	given := make(chan error, 1)
	o = newOutside(make(chan struct{}, 1), false, func(ctx context.Context) (net.Conn, error) {
		<-ctx.Done()
		given <- ctx.Err()
		return nil, ctx.Err()
	})
	o.close()
	select {
	case <-given:
	case <-time.After(5 * time.Second):
		t.Error("it goes on trying")
	}
}

// halfConn is a connection that can end one of its directions, and may be slow to take
// what it is given.
type halfConn struct {
	net.Conn
	half     chan struct{}
	deadline chan time.Time
}

func (h halfConn) CloseWrite() error                  { close(h.half); return nil }
func (h halfConn) SetWriteDeadline(t time.Time) error { h.deadline <- t; return nil }

func TestOutsideEnds(t *testing.T) {
	guest, world := net.Pipe()
	h := halfConn{guest, make(chan struct{}), make(chan time.Time, 1)}
	o := newOutside(make(chan struct{}, 1), false, func(context.Context) (net.Conn, error) { return h, nil })
	o.write([]byte("a"))
	o.finish()
	b := make([]byte, 1)
	if _, err := world.Read(b); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.half:
	case <-time.After(5 * time.Second):
		t.Fatal("the other side does not know that it is all")
	}
	if o.write([]byte("b")) != -EPIPE {
		t.Error("it can still be written to")
	}
	o.close()
	if _, err := world.Read(b); err != io.EOF {
		t.Error(err)
	}

	guest, world = net.Pipe()
	h = halfConn{guest, make(chan struct{}), make(chan time.Time, 1)}
	made := make(chan struct{})
	o = newOutside(make(chan struct{}, 1), false, func(context.Context) (net.Conn, error) { <-made; return h, nil })
	o.write([]byte("nobody takes this"))
	o.close()
	close(made)
	select {
	case at := <-h.deadline:
		if left := time.Until(at); left < lingers/2 || left > lingers {
			t.Errorf("it stays for %v", left)
		}
	case <-time.After(5 * time.Second):
		t.Error("it would stay forever")
	}
	world.Close()
}

// With a network, netlink tells of Wi-Fi as well.
func TestNetlinkTellsOfWiFi(t *testing.T) {
	for _, net := range []*Network{nil, {}} {
		c := &Context{Process: Process{Pid: 1}, pipes: map[int][]byte{}, Net: net}
		f := &openFile{kind: fkSocket, pipeID: 1, peerPipe: 1, sockType: sockRaw, netlink: true}
		c.fdTable()[3] = f
		ask := []byte{20, 0, 0, 0, rtmGetLink, 0, 0x01, 0x03, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
		if n := c.request(f, ask); n != int64(len(ask)) {
			t.Fatal(n)
		}
		d, _, _, err := c.recv(f, 8192, 0)
		if err != 0 || !bytes.Contains(d, []byte("lo\x00")) || bytes.Contains(d, []byte("wlan0\x00")) != (net != nil) {
			t.Errorf("network %v: %d, %q", net != nil, err, d)
		}
	}
}
