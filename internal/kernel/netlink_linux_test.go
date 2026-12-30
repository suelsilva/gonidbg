package kernel

import (
	"encoding/binary"
	"runtime"
	"syscall"
	"testing"
)

// The loopback interface as Go reads it from a socket of this kernel layer, and as it
// does from the machine's own, if that is Linux.
func TestLoopbackByNetlink(t *testing.T) {
	c := &Context{Process: Process{Pid: 1234}, pipes: map[int][]byte{}}
	fd := sysSocket(c, [6]uint64{afNetlink, 3 | 0x80000, 0})
	if fd < 0 {
		t.Fatal(fd)
	}
	f := c.fdTable()[int32(fd)]
	ask := func(kind uint16, family byte) []byte {
		le := binary.LittleEndian
		b := le.AppendUint32(nil, 20)
		b = le.AppendUint16(le.AppendUint16(b, kind), nlDump|1)
		b = append(le.AppendUint32(le.AppendUint32(b, 7), 0), family, 0, 0, 0)
		if n := c.request(f, b); n != 20 {
			t.Fatalf("request %d: %d", kind, n)
		}
		var all []byte
		for {
			d, _, _, _ := c.recv(f, 8192, 0)
			all = append(all, d...)
			if len(d) < 16 || le.Uint16(d[4:]) == nlDone {
				return all
			}
		}
	}
	for _, q := range []struct {
		kind   int
		family byte
		n      int
	}{{syscall.RTM_GETLINK, 0, 1}, {syscall.RTM_GETADDR, 0, 2}, {syscall.RTM_GETADDR, syscall.AF_INET, 1}, {syscall.RTM_GETADDR, syscall.AF_INET6, 1}, {syscall.RTM_GETROUTE, 0, 0}} {
		own := loopback(t, ask(uint16(q.kind), q.family))
		if len(own) != q.n {
			t.Errorf("%+v: %v", q, own)
		}
		if runtime.GOOS != "linux" || q.n == 0 {
			continue
		}
		raw, err := syscall.NetlinkRIB(q.kind, int(q.family))
		if err != nil {
			t.Skip(err)
		}
		host := loopback(t, raw)
		for k, v := range own {
			if h, ok := host[k]; !ok || h != v {
				t.Errorf("%+v %s: %q, and the machine's is %q", q, k, v, h)
			}
		}
	}
	// Anything else is refused by a message.
	if d := ask(99, 0); len(d) < 20 || binary.LittleEndian.Uint16(d[4:]) != nlError || int32(binary.LittleEndian.Uint32(d[16:])) != -EOPNOTSUPP {
		t.Errorf("an unknown request: %x", d)
	}
	c.HidesLinks = func() bool { return true }
	if n := c.request(f, []byte{20, 0, 0, 0, rtmGetLink, 0, 0, 3, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}); n != -EACCES {
		t.Errorf("the links, for a newer application: %d", n)
	}
	if n := sysSocket(c, [6]uint64{afInet, 1, 0}); n != -EACCES {
		t.Errorf("a socket of the network: %d", n)
	}
}

// loopback has the messages about interface 1: what is fixed in them, and the
// attributes that this layer gives.
func loopback(t *testing.T, raw []byte) map[string]string {
	t.Helper()
	messages, err := syscall.ParseNetlinkMessage(raw)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for i := range messages {
		m := &messages[i]
		if len(m.Data) < 8 || m.Header.Type != rtmNewLink && m.Header.Type != rtmNewAddr || binary.LittleEndian.Uint32(m.Data[4:]) != 1 {
			continue
		}
		head := string(m.Data[:8])
		if m.Header.Type == rtmNewLink {
			head = string(m.Data[:12])
		}
		attributes, err := syscall.ParseNetlinkRouteAttr(m)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range attributes {
			if a.Attr.Type <= 4 {
				head += string(rune('0'+a.Attr.Type)) + string(a.Value)
			}
		}
		out[string(m.Data[:1])+string(rune('0'+m.Header.Type-16))] = head
	}
	return out
}
