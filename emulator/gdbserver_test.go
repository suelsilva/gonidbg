package emulator

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/suelsilva/gonidbg/internal/emu"
)

// gdbClient speaks as gdb does. It was written from the protocol's manual; the same server
// was tried by hand with LLDB 20, which is not everywhere.
type gdbClient struct {
	t    *testing.T
	conn net.Conn
	r    *bufio.Reader
}

func (c *gdbClient) send(body string) {
	c.t.Helper()
	if _, err := fmt.Fprintf(c.conn, "$%s#%02x", body, checksum(body)); err != nil {
		c.t.Fatal(err)
	}
}

func (c *gdbClient) receive() string {
	c.t.Helper()
	_ = c.conn.SetReadDeadline(time.Now().Add(20 * time.Second))
	for {
		b, err := c.r.ReadByte()
		if err != nil {
			c.t.Fatal(err)
		}
		if b == '$' {
			break
		}
	}
	body, err := c.r.ReadString('#')
	if err != nil {
		c.t.Fatal(err)
	}
	sum := make([]byte, 2)
	for i := range sum {
		sum[i], _ = c.r.ReadByte()
	}
	body = body[:len(body)-1]
	if want := fmt.Sprintf("%02x", checksum(body)); string(sum) != want {
		c.t.Fatalf("checksum %s, want %s", sum, want)
	}
	return unescapeGDB(body)
}

func (c *gdbClient) ask(body string) string {
	c.t.Helper()
	c.send(body)
	return c.receive()
}

func (c *gdbClient) want(body, want string) {
	c.t.Helper()
	if got := c.ask(body); got != want {
		c.t.Errorf("%s: %q, want %q", body, got, want)
	}
}

func (c *gdbClient) number(body string) uint64 {
	c.t.Helper()
	b, err := hex.DecodeString(c.ask(body))
	if err != nil {
		c.t.Fatalf("%s: %v", body, err)
	}
	var v uint64
	for i, x := range b[:min(len(b), 8)] {
		v |= uint64(x) << (8 * i)
	}
	return v
}

type gdbSession struct {
	*gdbClient
	e    *Emulator
	s    *GDBServer
	done chan struct{}
	ret  uint64
	err  error
	pc   int // the number of PC
	word int
}

func debugGuest(t *testing.T, lib, symbol string, args ...uint64) *gdbSession {
	t.Helper()
	e := bootNDK(t, lib, nil)
	s, err := e.ServeGDB("127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	conn, err := net.Dial("tcp", s.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := s.Wait(); err != nil {
		t.Fatal(err)
	}
	g := &gdbSession{gdbClient: &gdbClient{t, conn, bufio.NewReader(conn)}, e: e, s: s, done: make(chan struct{}), pc: 32, word: 8}
	if e.abi.ptr == 4 {
		g.pc, g.word = 15, 4
	}
	go func() {
		defer close(g.done)
		g.ret, g.err = e.CallSymbol(symbol, args...)
		s.Close()
	}()
	return g
}

func (g *gdbSession) finish() {
	g.t.Helper()
	select {
	case <-g.done:
	case <-time.After(20 * time.Second):
		g.t.Fatal("the guest does not end")
	}
}

func (g *gdbSession) sym(name string) uint64 {
	g.t.Helper()
	v, ok := g.e.Sym(name)
	if !ok {
		g.t.Fatal("no " + name)
	}
	return g.e.abi.plain(v)
}

var debuggedLibs = []string{"debugged.so", "debugged-arm32.so"}

func TestGDBServer(t *testing.T) {
	for _, lib := range debuggedLibs {
		t.Run(lib, func(t *testing.T) {
			g := debugGuest(t, lib, "outer", 4)
			leaf, middle, counter := g.sym("leaf"), g.sym("middle"), g.sym("counter")
			readPC := fmt.Sprintf("p%x", g.pc)

			if got := g.ask("qSupported:multiprocess+;swbreak+"); !strings.Contains(got, "qXfer:features:read+") {
				t.Error(got)
			}
			g.want("QStartNoAckMode", "OK")
			tid := fmt.Sprintf("%x", g.e.kctx.Pid)
			stopped := func(got, want string) {
				t.Helper()
				if !strings.HasPrefix(got, "T"+want+"thread:"+tid+";") {
					t.Errorf("stopped with %q, want %q", got, want)
				}
			}
			stopped(g.ask("?"), "05")
			if got, want := g.number(readPC), g.sym("outer"); got != want {
				t.Errorf("begins at %#x, want %#x", got, want)
			}
			g.want("qC", "QC"+tid)
			g.want("qfThreadInfo", "m"+tid)
			g.want("qsThreadInfo", "l")
			g.want("T"+tid, "OK")
			g.want("T7f7f", "E01")
			g.want("Hg"+tid, "OK")

			// Breakpoints, steps and registers.
			at := fmt.Sprintf(",%x,%d", leaf, 4)
			g.want("Z0"+at, "OK")
			stop := g.ask("vCont;c")
			stopped(stop, "05")
			if !strings.Contains(stop, "swbreak:;") || g.number(readPC) != leaf || g.number("p0")&0xffffffff != 4 {
				t.Errorf("%s: pc = %#x", stop, g.number(readPC))
			}
			all, _ := hex.DecodeString(g.ask("g"))
			if n := g.pc * g.word; len(all) < n+g.word || g.e.abi.pointer(all[n:]) != leaf {
				t.Errorf("g has %d bytes", len(all))
			}
			sp, _ := g.e.be.RegRead(emu.RegSP) // for the function to begin again
			size := 2
			if g.word == 8 {
				size = 4
			}
			stopped(g.ask("vCont;s:"+tid), "05")
			if got := g.number(readPC); got != leaf+uint64(size) {
				t.Errorf("a step took it to %#x", got)
			}
			g.want(fmt.Sprintf("P%x=%s", g.pc, hex.EncodeToString(g.e.abi.appendPointer(nil, leaf))), "OK") // back
			if g.word == 4 {
				g.want("P0=0a000000", "OK")
				g.want("Pd="+hex.EncodeToString(g.e.abi.appendPointer(nil, sp)), "OK")
			} else {
				g.want("P0=0a00000000000000", "OK")
			}
			g.want("z0"+at, "OK")
			stopped(g.ask("s"), "05") // and it is that one which runs
			if got := g.number(readPC); got != leaf+uint64(size) {
				t.Errorf("a step from a new place took it to %#x", got)
			}
			stopped(g.ask(fmt.Sprintf("vCont;r%x,%x:%s;c", leaf, leaf+0x20, tid)), "05")
			if got := g.number(readPC); got < middle || got > middle+0x40 {
				t.Errorf("after the function: %#x", got)
			}

			// Memory.
			g.want(fmt.Sprintf("m%x,4", counter), "09000000")
			g.want(fmt.Sprintf("x%x,4", counter), "\x09\x00\x00\x00")
			g.want(fmt.Sprintf("M%x,4:64000000", counter), "OK")
			g.want(fmt.Sprintf("X%x,2:}\x03\x01", counter), "OK")
			g.want(fmt.Sprintf("m%x,4", counter), "23010000")
			g.want("m10,4", "E01")
			g.want("M10,1:00", "E01")
			if got := g.ask(fmt.Sprintf("m%x,20000", counter)); len(got) == 0 || len(got) >= 0x40000 {
				t.Errorf("up to the end of the memory: %d", len(got))
			}

			// Watchpoints stop before the access.
			watch := fmt.Sprintf(",%x,4", counter)
			g.want("Z2"+watch, "OK")
			stop = g.ask("c")
			if !strings.Contains(stop, fmt.Sprintf("watch:%x;", counter)) {
				t.Error(stop)
			}
			g.want(fmt.Sprintf("m%x,4", counter), "23010000")
			g.want("z2"+watch, "OK")
			stopped(g.ask("vCont;s:"+tid), "05")
			g.want(fmt.Sprintf("m%x,4", counter), "28010000")
			g.want("D", "OK")
			g.finish()
			// leaf(10, 9), with its first argument changed; and then leaf(5, 0x128).
			if want := uint64(10*3 + 9 + 1 + 5*3 + 0x128 + 1); g.err != nil || g.ret != want {
				t.Errorf("outer = %d, %v, want %d", g.ret, g.err, want)
			}
		})
	}
}

func TestGDBFaults(t *testing.T) {
	for _, lib := range debuggedLibs {
		g := debugGuest(t, lib, "broken", 16)
		if got := g.ask("c"); !strings.HasPrefix(got, "T0b") {
			t.Errorf("%s: %s", lib, got)
		}
		if got := g.number("p0"); got != 16 {
			t.Errorf("%s: r0 = %d", lib, got)
		}
		g.want("P0="+hex.EncodeToString(g.e.abi.appendPointer(nil, g.sym("counter"))), "OK")
		if got := g.ask("s"); !strings.HasPrefix(got, "T05") || g.number(fmt.Sprintf("p%x", g.pc)) == g.sym("broken") {
			t.Errorf("%s: the instruction did not run again: %s", lib, got)
		}
		g.want("c", "W00")
		g.finish()
		if g.err != nil || g.ret != 6 {
			t.Errorf("%s: %d, %v", lib, g.ret, g.err)
		}

		// With the signal, the guest gets it, as if nobody was looking.
		g = debugGuest(t, lib, "broken", 16)
		g.ask("c")
		g.want("C0b", "W00")
		g.finish()
		if g.err == nil {
			t.Errorf("%s: it survived", lib)
		}
	}
}

func TestGDBThreads(t *testing.T) {
	for _, lib := range debuggedLibs {
		g := debugGuest(t, lib, "threaded", 4)
		g.want(fmt.Sprintf("Z0,%x,4", g.sym("leaf")), "OK")
		stop := g.ask("vCont;c")
		_, tid, _ := strings.Cut(stop, "thread:")
		tid, _, _ = strings.Cut(tid, ";")
		first := fmt.Sprintf("%x", g.e.kctx.Pid)
		if tid == first {
			t.Errorf("%s: %s", lib, stop)
		}
		g.want("qfThreadInfo", "m"+tid+","+first)
		if got, _ := hex.DecodeString(g.ask("qThreadExtraInfo," + tid)); !strings.HasPrefix(string(got), "of debugged") {
			t.Errorf("%s: %s", lib, got)
		}
		pc := fmt.Sprintf("p%x", g.pc)
		g.want("Hg"+first, "OK")
		lr := map[int]string{8: "p1e", 4: "pe"}[g.word]
		if at := g.number(lr); g.number(pc) == g.sym("leaf") || g.e.ModuleAt(at) != g.e.FindModule(lib) { // in pthread_join
			t.Errorf("%s: the other thread is at %#x, called from %#x", lib, g.number(pc), at)
		}
		g.want("Hg"+tid, "OK")
		if got := g.number(pc); got != g.sym("leaf") {
			t.Errorf("%s: pc = %#x", lib, got)
		}
		g.want("c", "W00")
		g.finish()
		if g.ret != 19 {
			t.Errorf("%s: %d, %v", lib, g.ret, g.err)
		}
	}
}

// What a debugger learns about the program, and how it stops one that runs.
func TestGDBKnows(t *testing.T) {
	for _, lib := range debuggedLibs {
		g := debugGuest(t, lib, "outer", 1)
		read := func(object, annex string) string {
			t.Helper()
			var all strings.Builder
			for {
				part := g.ask(fmt.Sprintf("qXfer:%s:read:%s:%x,300", object, annex, all.Len()))
				all.WriteString(part[1:])
				if part[0] == 'l' {
					return all.String()
				}
			}
		}
		if got := read("features", "target.xml"); !strings.Contains(got, `<reg name="sp"`) || !strings.HasSuffix(got, "</target>") {
			t.Error(got)
		}
		m := g.e.FindModule(lib)
		list := read("libraries-svr4", "")
		if !strings.Contains(list, "testdata/"+lib+`"`) || !strings.Contains(list, fmt.Sprintf(`l_addr="0x%x"`, m.Base)) || strings.Contains(list, `lm="0x0"`) {
			t.Error(list)
		}
		if got := read("auxv", ""); len(got) == 0 || len(got)%(2*g.word) != 0 {
			t.Errorf("auxv has %d bytes", len(got))
		}
		if got := g.ask(fmt.Sprintf("qMemoryRegionInfo:%x", g.sym("leaf"))); !strings.Contains(got, "permissions:rx;") {
			t.Error(got)
		}

		// Its files, and no others.
		_, path, _ := strings.Cut(list, `name="`)
		for !strings.HasPrefix(path, "/") || !strings.Contains(strings.SplitN(path, `"`, 2)[0], lib) {
			_, path, _ = strings.Cut(path, `name="`)
		}
		path, _, _ = strings.Cut(path, `"`)
		open := func(name string) string { return g.ask("vFile:open:" + hex.EncodeToString([]byte(name)) + ",0,0") }
		fd := open(path)
		want, err := os.ReadFile("testdata/" + lib)
		if err != nil {
			t.Fatal(err)
		}
		var got []byte
		for {
			n, part, _ := strings.Cut(g.ask(fmt.Sprintf("vFile:pread:%s,1000,%x", fd[1:], len(got))), ";")
			if n == "F0" || len(got) > len(want) {
				break
			}
			got = append(got, part...)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("read %d bytes of %d", len(got), len(want))
		}
		g.want("vFile:close:"+fd[1:], "F0")
		self, _ := os.Executable()
		for _, name := range []string{self, "testdata/debugged.c", "/nothing"} {
			if got := open(name); got != "F-1,2" {
				t.Errorf("%s: %s", name, got)
			}
		}
		if got := open("/proc/self/maps"); !strings.HasPrefix(got, "F") || got == "F-1,2" {
			t.Errorf("the guest's own: %s", got)
		}

		if out, _ := hex.DecodeString(g.ask("qRcmd," + hex.EncodeToString([]byte("bt")))); !strings.Contains(string(out), lib+"!outer") {
			t.Errorf("monitor bt: %s", out)
		}
		if out, _ := hex.DecodeString(g.ask("qRcmd," + hex.EncodeToString([]byte("c")))); !strings.Contains(string(out), "debugger") {
			t.Errorf("monitor c: %s", out)
		}
		g.want("nonsense", "")

		// A state that is saved comes back.
		id := g.ask("QSaveRegisterState")
		if _, err := strconv.Atoi(id); err != nil {
			t.Error(id)
		}
		g.want("P0="+strings.Repeat("11", g.word), "OK")
		g.want("QRestoreRegisterState:"+id, "OK")
		if got := g.number("p0"); got != 1 {
			t.Errorf("r0 = %#x", got)
		}
		g.want("QRestoreRegisterState:"+id, "E01")
		if at, err := strconv.ParseUint(g.ask("_M1000,rw"), 16, 64); err != nil || g.e.be.MemWrite(at, []byte{1}) != nil {
			t.Errorf("memory at %#x: %v", at, err)
		}
		g.want("D", "OK")
		g.finish()
		if g.err != nil || g.ret != 1*3+6+1+2*3+8+1 {
			t.Errorf("outer = %d, %v", g.ret, g.err)
		}
	}
}

func TestGDBInterrupt(t *testing.T) {
	g := debugGuest(t, "debugged.so", "outer", 1)
	// b . , instead of the function
	g.want(fmt.Sprintf("M%x,4:00000014", g.sym("leaf")), "OK")
	g.send("c")
	time.Sleep(20 * time.Millisecond)
	if _, err := g.conn.Write([]byte{3}); err != nil {
		t.Fatal(err)
	}
	if got := g.receive(); !strings.HasPrefix(got, "T02") {
		t.Error(got)
	}
	if got := g.number("p20"); got != g.sym("leaf") {
		t.Errorf("pc = %#x", got)
	}
	g.send("k")
	g.finish()
	if g.err == nil {
		t.Error("it was not stopped")
	}
}

// A debugger that goes away without a word leaves the guest running.
func TestGDBGone(t *testing.T) {
	g := debugGuest(t, "debugged.so", "outer", 1)
	g.want(fmt.Sprintf("Z0,%x,4", g.sym("leaf")), "OK")
	g.conn.Close()
	g.finish()
	if g.err != nil || g.ret != 25 {
		t.Errorf("outer = %d, %v", g.ret, g.err)
	}
}
