package emulator

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The sockets between threads of the guest, against what Linux prints
// (testdata/network.c).
func TestNetworkAsLinux(t *testing.T) {
	for _, lib := range networkLibs {
		asLinux(t, lib, "network", func(c *Config) { c.Network = &Network{} })
	}
}

// asLinux compares what a function of a library in testdata says, line by line, with what
// it said on Linux.
func asLinux(t *testing.T, lib, name string, change func(*Config)) {
	t.Helper()
	want, err := os.ReadFile("testdata/" + name + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(callText(t, bootNDK(t, lib, change), name, "/data/local/tmp"), "\n")
	for i, line := range strings.Split(string(want), "\n") {
		if i >= len(got) {
			got = append(got, "nothing")
		}
		if got[i] != line {
			t.Errorf("%s, line %d:\n%s\nwant\n%s", lib, i+1, got[i], line)
		}
	}
}

// world is a Network whose every address is one of the servers of a test, by the port.
func world(t *testing.T, servers map[string]string) *Network {
	return &Network{
		Dial: func(ctx context.Context, network, to string) (net.Conn, error) {
			at, ok := servers[network+" "+to]
			if !ok {
				return nil, syscall.ECONNREFUSED
			}
			return (&net.Dialer{}).DialContext(ctx, network, at)
		},
		Resolve: func(_ context.Context, host string) ([]netip.Addr, error) {
			if host != "example.com" {
				return nil, errors.New("no such name")
			}
			return []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("2606:2800::1"), netip.MustParseAddr("93.184.216.35")}, nil
		},
		Patience: 5 * time.Second,
	}
}

func callText(t *testing.T, e *Emulator, name string, args ...any) string {
	t.Helper()
	raw := make([]uint64, len(args))
	for i, a := range args {
		switch a := a.(type) {
		case string:
			raw[i] = e.WriteCStringAlloc(a)
		case int:
			raw[i] = uint64(a)
		}
	}
	p, err := e.CallSymbol(name, raw...)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := e.ReadCStr(p)
	return s
}

var networkLibs = []string{"network.so", "network-arm32.so"}

// A page asked for by name, from a server that takes its time.
func TestNetworkFetch(t *testing.T) {
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(50 * time.Millisecond)
		_, _ = io.WriteString(w, "you asked "+r.Host+" for "+r.URL.Path+strings.Repeat(".", 20000))
	}))
	defer web.Close()
	for _, lib := range networkLibs {
		var log []string
		n := world(t, map[string]string{"tcp 93.184.216.34:80": web.Listener.Addr().String()})
		var mu sync.Mutex
		n.Log = func(network, to string, err error) {
			mu.Lock()
			defer mu.Unlock()
			log = append(log, fmt.Sprint(network, " ", to, " ", err == nil))
		}
		e := bootNDK(t, lib, func(c *Config) { c.Network = n })
		for nonblocking := range 2 {
			page := callText(t, e, "fetch", "example.com", "80", nonblocking)
			if !strings.HasPrefix(page, "HTTP/1.0 200 OK\r\n") || !strings.Contains(page, "you asked example.com for /page..") || !strings.HasSuffix(page, strings.Repeat(".", 20000)) {
				t.Errorf("%s: page of %d bytes: %.200q", lib, len(page), page)
			}
			if got := callText(t, e, "fetch", "example.com", "81", nonblocking); got != "connect: -111" {
				t.Errorf("%s: a port nobody listens to: %q", lib, got)
			}
		}
		if got := callText(t, e, "fetch", "nowhere.example", "80", 0); got != "name: 7" { // EAI_NODATA
			t.Errorf("%s: a name that does not exist: %q", lib, got)
		}
		mu.Lock()
		if want := "[dns example.com true tcp 93.184.216.34:80 true dns example.com true tcp 93.184.216.34:81 false"; !strings.HasPrefix(fmt.Sprint(log), want) {
			t.Errorf("%s: log %v", lib, log)
		}
		mu.Unlock()
	}
}

func TestNetworkNames(t *testing.T) {
	const want = "0 93.184.216.34:same/16 2 17 example.com; 93.184.216.35:same/16 2 17 -; 93.184.216.34:same/16 1 6 example.com; 93.184.216.35:same/16 1 6 -;" +
		" example.com 2 4 93.184.216.34 93.184.216.35"
	for _, lib := range networkLibs {
		e := bootNDK(t, lib, func(c *Config) { c.Network = world(t, nil) })
		if got := callText(t, e, "look_up", "example.com"); got != want {
			t.Errorf("%s: %s\nwant %s", lib, got, want)
		}
		if got := callText(t, e, "look_up", "localhost"); !strings.HasPrefix(got, "0 127.0.0.1") {
			t.Errorf("%s: localhost: %s", lib, got)
		}
		if got := callText(t, e, "look_up", "other.example"); got != "7" {
			t.Errorf("%s: another: %s", lib, got)
		}
	}
}

func TestNetworkDatagrams(t *testing.T) {
	server, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	go func() {
		b := make([]byte, 100)
		for {
			n, from, err := server.ReadFrom(b)
			if err != nil {
				return
			}
			if string(b[:n]) != "silence" {
				_, _ = server.WriteTo(append([]byte("re: "), b[:n]...), from)
			}
		}
	}()
	for _, lib := range networkLibs {
		e := bootNDK(t, lib, func(c *Config) {
			c.Network = world(t, map[string]string{"udp 9.9.9.9:53": server.LocalAddr().String()})
		})
		if got := callText(t, e, "ask", "9.9.9.9", 53, "who?", 3000); got != "sent 4 got 8 re: who? from 9.9.9.9:same/16" {
			t.Errorf("%s: %s", lib, got)
		}
		start := time.Now()
		if got := callText(t, e, "ask", "9.9.9.9", 53, "silence", 100); got != "sent 7 got -11" {
			t.Errorf("%s: without an answer: %s", lib, got)
		}
		if took := time.Since(start); took < 90*time.Millisecond || took > 3*time.Second {
			t.Errorf("%s: 100 ms took %v", lib, took)
		}
	}
}

// What the guest may reach, without anything being connected to.
func TestNetworkLimits(t *testing.T) {
	const unreachable = -101
	for _, lib := range networkLibs {
		for _, c := range []struct {
			name string
			net  *Network
			ip   string
			want int32
		}{
			{"no network", nil, "93.184.216.34", -9}, // there is no socket
			{"private", &Network{}, "192.168.0.1", unreachable},
			{"private", &Network{}, "10.1.2.3", unreachable},
			{"private", &Network{}, "172.16.0.1", unreachable},
			{"of a link", &Network{}, "169.254.169.254", unreachable},
			{"of an operator", &Network{}, "100.64.0.1", unreachable},
			{"this machine", &Network{LAN: true}, "127.0.0.1", -111}, // the guest's own
			{"the device", &Network{}, "192.168.0.104", -111},
			{"many", &Network{LAN: true}, "224.0.0.1", unreachable},
			{"zero", &Network{LAN: true}, "0.1.2.3", unreachable},
			{"reserved", &Network{LAN: true}, "255.255.255.255", unreachable},
			{"refused", &Network{Allow: func(network string, to netip.AddrPort) bool {
				return network != "tcp" || to.String() != "93.184.216.34:22"
			}}, "93.184.216.34", unreachable},
			{"let through", &Network{LAN: true}, "192.168.0.1", -111},
		} {
			if c.net != nil {
				c.net.Dial = func(_ context.Context, network, to string) (net.Conn, error) {
					if c.name != "let through" {
						t.Errorf("%s: it was reached: %s %s", c.name, network, to)
					}
					return nil, syscall.ECONNREFUSED
				}
			}
			e := bootNDK(t, lib, func(cfg *Config) { cfg.Network = c.net })
			if got := callInt(t, e, "keep", e.WriteCStringAlloc(c.ip), 22); got != c.want {
				t.Errorf("%s: %s %s: %d, want %d", lib, c.name, c.ip, got, c.want)
			}
		}
	}
}

// echo is a server that gives back what it gets, and tells of who comes and goes.
func echo(t *testing.T) (addr string, events chan string) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	events = make(chan string, 100)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				events <- "came"
				_, _ = io.Copy(c, c)
				c.Close()
				events <- "left"
			}()
		}
	}()
	return l.Addr().String(), events
}

func expect(t *testing.T, events chan string, want string) {
	t.Helper()
	select {
	case got := <-events:
		if got != want {
			t.Errorf("event %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Errorf("no event, want %q", want)
	}
}

// A connection goes on through snapshots; what was opened after one ends with going back
// to it, and so does everything with Close.
func TestNetworkAndSnapshots(t *testing.T) {
	addr, events := echo(t)
	for _, lib := range networkLibs {
		e := bootNDK(t, lib, func(c *Config) { c.Network = world(t, map[string]string{"tcp 1.2.3.4:7": addr}) })
		ip := e.WriteCStringAlloc("1.2.3.4")
		before, err := e.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		call := func(want int32, name string, args ...uint64) {
			t.Helper()
			if got := callInt(t, e, name, args...); got != want {
				t.Errorf("%s: %s%v = %d, want %d", lib, name, args, got, want)
			}
		}
		call(0, "keep", ip, 7)
		expect(t, events, "came")
		call('a', "talk", 'a')
		during, err := e.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		call('b', "talk", 'b')
		if err := e.Restore(during); err != nil {
			t.Fatal(err)
		}
		call('c', "talk", 'c') // the same connection
		if err := e.Restore(before); err != nil {
			t.Fatal(err)
		}
		expect(t, events, "left")
		if err := e.Restore(during); err != nil { // it is not there to go back to
			t.Fatal(err)
		}
		call(-32, "talk", 'd')
		call(0, "drop")
		call(0, "keep", ip, 7)
		expect(t, events, "came")
		call('e', "talk", 'e')
		e.Close()
		expect(t, events, "left")
	}
}

// More than the emulator keeps for a server that reads slowly.
func TestNetworkUpload(t *testing.T) {
	const size = 20 << 20
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
			n, _ := io.Copy(io.Discard, c)
			_ = binary.Write(c, binary.LittleEndian, uint32(n))
			c.Close()
		}
	}()
	for _, lib := range networkLibs {
		e := bootNDK(t, lib, func(c *Config) {
			c.Network = world(t, map[string]string{"tcp 1.2.3.4:7": l.Addr().String()})
			c.MaxSyscalls = -1
		})
		if got := callInt(t, e, "keep", e.WriteCStringAlloc("1.2.3.4"), 7); got != 0 {
			t.Fatal(got)
		}
		if got := callInt(t, e, "upload", size); got != size {
			t.Errorf("%s: %d arrived of %d", lib, got, size)
		}
	}
}

// A server that never answers does not keep the caller for longer than it said.
func TestNetworkStops(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for _, lib := range networkLibs {
		e := bootNDK(t, lib, func(c *Config) {
			c.Network = world(t, map[string]string{"tcp 1.2.3.4:7": l.Addr().String()})
			c.CallTimeout = 300 * time.Millisecond
		})
		if got := callInt(t, e, "keep", e.WriteCStringAlloc("1.2.3.4"), 7); got != 0 {
			t.Fatal(got)
		}
		start := time.Now()
		if _, err := e.CallSymbol("talk", 'x'); !errors.Is(err, ErrCallTimeout) {
			t.Errorf("%s: %v", lib, err)
		}
		if took := time.Since(start); took < 250*time.Millisecond || took > 3*time.Second {
			t.Errorf("%s: it took %v", lib, took)
		}
	}
}

// What a wait that takes real time does to the clocks, and how long it can be.
func TestNetworkAndTime(t *testing.T) {
	addr, _ := echo(t)
	for _, lib := range networkLibs {
		e := bootNDK(t, lib, func(c *Config) {
			c.Network = world(t, map[string]string{"tcp 1.2.3.4:7": addr})
			c.Network.Patience = 300 * time.Millisecond
			c.Epoch = 0
		})
		within := func(what string, least, most time.Duration, name string, args ...uint64) {
			t.Helper()
			start := time.Now()
			callInt(t, e, name, args...)
			if took := time.Since(start); took < least || took > most {
				t.Errorf("%s: %s took %v", lib, what, took)
			}
		}
		within("a sleep alone", 0, 100*time.Millisecond, "rest", 200)
		if got := callInt(t, e, "keep", e.WriteCStringAlloc("1.2.3.4"), 7); got != 0 {
			t.Fatal(got)
		}
		within("a sleep with a connection", 200*time.Millisecond, 2*time.Second, "rest", 200)
		within("a timer with a connection", 200*time.Millisecond, 2*time.Second, "timer", 200)
		within("a timer that went on during a sleep", 400*time.Millisecond, 2*time.Second, "timer_and_rest", 400)
		within("an hour with nothing coming", 300*time.Millisecond, 3*time.Second, "rest", 3600_000)
		if got := callInt(t, e, "edges"); got != 101010 {
			t.Errorf("%s: what comes three times is told as %d", lib, got)
		}
		callInt(t, e, "drop")
		within("a sleep after it", 0, 100*time.Millisecond, "rest", 200)
	}
}

// A connection that nobody answers, with a limit from the program.
func TestNetworkConnectsWithin(t *testing.T) {
	for _, lib := range networkLibs {
		gone := make(chan bool, 1)
		e := bootNDK(t, lib, func(c *Config) {
			c.Network = &Network{Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
				<-ctx.Done()
				gone <- true
				return nil, ctx.Err()
			}}
		})
		if got := callInt(t, e, "keep_within", e.WriteCStringAlloc("1.2.3.4"), 7, 100); got != -115 {
			t.Errorf("%s: %d", lib, got)
		}
		callInt(t, e, "drop")
		select {
		case <-gone:
		case <-time.After(5 * time.Second):
			t.Errorf("%s: it goes on trying", lib)
		}
	}
}

func TestNetworkInterfaces(t *testing.T) {
	for _, lib := range networkLibs {
		for _, c := range []struct {
			net  *Network
			want string
		}{
			{nil, "lo 127.0.0.1 255.0.0.0;"},
			{&Network{}, "lo 127.0.0.1 255.0.0.0;wlan0 192.168.0.104 255.255.255.0;"},
			{&Network{Address: netip.MustParseAddr("10.1.2.3")}, "lo 127.0.0.1 255.0.0.0;wlan0 10.1.2.3 255.255.255.0;"},
		} {
			e := bootNDK(t, lib, func(cfg *Config) { cfg.Network = c.net })
			got := strings.SplitAfter(callText(t, e, "interfaces"), ";")
			slices.Sort(got) // later versions give them the other way round
			if got := strings.Join(got, ""); got != c.want {
				t.Errorf("%s: %s, want %s", lib, got, c.want)
			}
		}
	}
}

// The interfaces are those of the network that the owner is in.
func TestNetworkInterfacesOfAnOwner(t *testing.T) {
	d, err := KnownDevice("moto-g84")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[bool]bool{}
	for hour := int64(0); hour < 24 && len(seen) < 2; hour++ {
		e := bootNDK(t, networkLibs[0], func(cfg *Config) {
			cfg.Network, cfg.Device, cfg.Unit, cfg.Epoch, cfg.API = &Network{}, d, "account 1", 1799000000+hour*3600, 0
		})
		o := e.Owner()
		if seen[o.Wifi] {
			continue
		}
		seen[o.Wifi] = true
		got := strings.SplitAfter(callText(t, e, "interfaces"), ";")
		slices.Sort(got)
		if want := fmt.Sprintf("lo 127.0.0.1 255.0.0.0;%s %s 255.255.255.0;", o.Interface, o.Address); strings.Join(got, "") != want {
			t.Errorf("%s, want %s", got, want)
		}
		if got := callText(t, e, "by_ioctl"); !strings.Contains(got, o.Interface+" "+o.Address.String()+" ") {
			t.Errorf("Wi-Fi %v: %s", o.Wifi, got)
		}
	}
	if len(seen) != 2 {
		t.Errorf("only %v in a day", seen)
	}
}

func TestNetworkInterfacesByIoctl(t *testing.T) {
	mac := either(0, -13)
	want := fmt.Sprintf("0 0 1; lo 127.0.0.1 0 255.0.0.0 0 65536 index 1 lo mac %d set -1; wlan0 192.168.0.104 0 255.255.255.0 0 1500 index 24 wlan0 mac %d set -1; -19", mac, mac)
	for _, lib := range networkLibs {
		if got := callText(t, bootNDK(t, lib, func(c *Config) { c.Network = &Network{} }), "by_ioctl"); got != want {
			t.Errorf("%s: %s\nwant %s", lib, got, want)
		}
	}
}

// Sockets between the parts of the guest go back with a snapshot.
func TestLocalSocketsAndSnapshots(t *testing.T) {
	for _, lib := range networkLibs {
		e := bootNDK(t, lib, nil) // Unix ones are there without a network
		call := func(step uint64, want int32) {
			t.Helper()
			if got := callInt(t, e, "local", step); got != want {
				t.Errorf("%s: step %d: %d, want %d", lib, step, got, want)
			}
		}
		call(0, 0)
		s, err := e.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		call(2, -11)
		for range 2 {
			call(1, 0)
			if err := e.Restore(s); err != nil {
				t.Fatal(err)
			}
			call(2, -11) // nobody came
			call(1, 0)
			call(2, 1)
			call(2, -11)
		}
	}
}

func TestUnixSocketsAndPolicy(t *testing.T) {
	for _, lib := range networkLibs {
		e := bootNDK(t, lib, nil)
		for _, c := range []struct {
			path  string
			binds uint64
			want  int32
		}{
			{"/dev/socket/zygote", 0, -13}, {"/dev/socket/dnsproxyd", 0, -13}, {"/no/such", 0, -2}, {"/system/x", 1, either[int32](0, -30)}, {"/data/local/tmp/s", 1, 0}, {"/data/local/tmp/s", 1, -98},
			{"/data/local/tmp/s", 0, -111}, {"/dev/null", 1, -98}, {"/data/anr", 0, either[int32](-2, -13)},
		} {
			if got := callInt(t, e, "unix_at", e.WriteCStringAlloc(c.path), c.binds); got != c.want {
				t.Errorf("%s: %s, %d: %d, want %d", lib, c.path, c.binds, got, c.want)
			}
		}
	}
}

func TestNetworkNamesAsked(t *testing.T) {
	for _, lib := range networkLibs {
		e := bootNDK(t, lib, func(c *Config) { c.Network = world(t, nil) })
		for _, c := range []struct {
			host, service string
			family        int
			want          string
		}{
			{"example.com", "443", 10, "7"}, // only of IPv6
			{"example.com", "443", 2, "0 93.184.216.34:other/16 2 17; 93.184.216.35:other/16 2 17; 93.184.216.34:other/16 1 6; 93.184.216.35:other/16 1 6;"},
			{"example.com", "", 0, "0 93.184.216.34:same/16 2 17; 93.184.216.35:same/16 2 17; 93.184.216.34:same/16 1 6; 93.184.216.35:same/16 1 6; 93.184.216.34:same/16 3 0; 93.184.216.35:same/16 3 0;"},
			{"example.com", "no-such-service", 0, "9"},
		} {
			service := uint64(0)
			if c.service != "" {
				service = e.WriteCStringAlloc(c.service)
			}
			if got := callText(t, e, "look_up_as", c.host, int(service), c.family); got != c.want {
				t.Errorf("%s: %s %s %d: %s\nwant %s", lib, c.host, c.service, c.family, got, c.want)
			}
		}
	}
}

// What happens outside at the very moment when the scheduler looks is not missed.
func TestNetworkAnswersAtOnce(t *testing.T) {
	for _, lib := range networkLibs {
		e := bootNDK(t, lib, func(c *Config) {
			c.Network = &Network{Dial: func(context.Context, string, string) (net.Conn, error) { return nil, syscall.ECONNREFUSED }}
		})
		ip, wrong := e.WriteCStringAlloc("1.2.3.4"), map[int32]int{}
		for range 4000 {
			if got := callInt(t, e, "keep", ip, 7); got != -111 {
				wrong[got]++
			}
			callInt(t, e, "drop")
		}
		if len(wrong) > 0 {
			t.Errorf("%s: other answers: %v", lib, wrong)
		}
	}
}

// Groups of UDP, against what Linux prints.
func TestNetworkGroups(t *testing.T) {
	for _, lib := range []string{"groups.so", "groups-arm32.so"} {
		e := bootNDK(t, lib, func(c *Config) { c.Network = &Network{} })
		b, err := os.ReadFile("testdata/groups.txt")
		if err != nil {
			t.Fatal(err)
		}
		if got := callText(t, e, "groups", 23456); got != string(b) {
			t.Errorf("%s:\n%s\nwant\n%s", lib, got, b)
		}
	}
}

// With an IPv6 address there is a way to those outside, and a name's come first.
func TestNetworkSix(t *testing.T) {
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "six") }))
	defer web.Close()
	dns, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer dns.Close()
	go func() {
		b := make([]byte, 100)
		for {
			n, from, err := dns.ReadFrom(b)
			if err != nil {
				return
			}
			_, _ = dns.WriteTo(append([]byte("I heard "), b[:n]...), from)
		}
	}()
	for i, lib := range networkLibs {
		six := func(n *Network) *Network { n.Address6 = netip.MustParseAddr("2804:14c::a:b"); return n }
		servers := map[string]string{"tcp [2606:2800::1]:80": web.Listener.Addr().String(), "udp [2001:db8::5]:53": dns.LocalAddr().String()}
		e := bootNDK(t, lib, func(c *Config) { c.Network = six(world(t, servers)) })
		if page := callText(t, e, "fetch", "example.com", "80", 0); !strings.HasSuffix(page, "six") {
			t.Errorf("%s: %q", lib, page)
		}
		other := []string{"groups.so", "groups-arm32.so"}[i]
		e = bootNDK(t, other, func(c *Config) { c.Network = six(world(t, servers)) })
		if got := callText(t, e, "ask6", "2001:db8::5", 53); got != "0 as 2804:14c::a:b 5 I heard hello" {
			t.Errorf("%s: %q", other, got)
		}
		if got := callText(t, e, "ask6", "fe80::1", 53); got != "-101" {
			t.Errorf("%s: in the network of this machine: %q", other, got)
		}
		addresses := strings.Split(callText(t, e, "six_addresses"), ";")
		slices.Sort(addresses)
		want := ";lo ::1;wlan0 2804:14c::a:b;wlan0 fe80::a:b"
		if e.android.api < 24 { // which has no getifaddrs: libcompat's knows of the old ones
			want = ";lo ::1"
		}
		if got := strings.Join(addresses, ";"); got != want {
			t.Errorf("%s: %s", other, got)
		}
		e = bootNDK(t, other, func(c *Config) { c.Network = world(t, servers) })
		if got := callText(t, e, "ask6", "2001:db8::5", 53); got != "-101" {
			t.Errorf("%s: without an address: %q", other, got)
		}
	}
}
