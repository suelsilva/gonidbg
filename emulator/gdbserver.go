package emulator

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/suelsilva/gonidbg/internal/emu"
	"github.com/suelsilva/gonidbg/internal/kernel"
)

// GDBServer lets gdb, lldb or IDA ("Remote GDB debugger") debug the guest: it speaks the
// remote protocol of gdb, with what lldb adds to it.
//
// It has the first process, with all its threads. The code only runs while the program
// that uses the emulator calls it: a debugger that asks for something in between waits
// for the next call.
type GDBServer struct {
	e  *Emulator
	l  net.Listener
	d  *Debugger // for the commands of "monitor"
	tc gdbTarget

	mu   sync.Mutex
	conn net.Conn

	packets   chan string   // from the debugger, while the guest is stopped
	left      chan struct{} // closed when nobody takes them any more
	interrupt atomic.Bool   // the debugger wants it to stop
	gone      atomic.Bool   // nobody is there

	remove  func()
	noAck   bool
	fresh   bool             // the debugger has not seen the guest stop
	faulted bool             // it is stopped by a fault: the instruction is still to run
	moved   bool             // as it is where the debugger puts PC
	saved   []emu.CPUContext // by QSaveRegisterState
	lldb    bool
	breaks  map[uint64]int            // how many times each was asked for
	watches map[string]emu.HookHandle // by the packet that made it
	inWatch map[string]struct{}       // to take out once the access is over
	thread  int                       // that registers are of, by H
	step    gdbStep
	files   map[int][]byte
	told    int // how many libraries lldb knows of
	passing int // the signal that the debugger lets through
}

type gdbStep struct {
	tid      int    // 0: nobody steps
	low, end uint64 // and goes on while it is in here
	pc       uint64 // where it was, if it is still to run that instruction
}

// ServeGDB waits for a debugger at a TCP address, as "127.0.0.1:1234". Whoever reaches it
// controls the guest, and reads the files of its libraries: it is for this machine. The
// guest runs as always until Wait, or until one comes.
func (e *Emulator) ServeGDB(addr string) (*GDBServer, error) {
	d, err := e.NewDebugger()
	if err != nil {
		return nil, err
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		d.Detach()
		return nil, err
	}
	s := &GDBServer{e: e, l: l, d: d, breaks: map[uint64]int{}, watches: map[string]emu.HookHandle{}, inWatch: map[string]struct{}{},
		files: map[int][]byte{}, packets: make(chan string)}
	s.tc = gdbTarget64
	if e.abi.ptr == 4 {
		s.tc = gdbTarget32
	}
	s.gone.Store(true)
	h, err := e.be.HookCode(1, 0, func(_ emu.Backend, pc uint64, _ uint32) { s.at(pc) })
	if err != nil {
		s.Close()
		return nil, err
	}
	s.remove = e.trackHook(h)
	e.debugFault = s.fault
	return s, nil
}

// Addr is where it listens.
func (s *GDBServer) Addr() net.Addr { return s.l.Addr() }

// Wait returns when a debugger connects. The guest stops at its next instruction.
func (s *GDBServer) Wait() error {
	conn, err := s.l.Accept()
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.conn = conn
	s.mu.Unlock()
	s.noAck, s.lldb, s.fresh, s.told = false, false, true, 0
	s.packets = make(chan string)
	s.gone.Store(false)
	s.interrupt.Store(true)
	s.left = make(chan struct{})
	go s.receive(conn, s.packets, s.left)
	return nil
}

// Break stops at an address, as if the debugger had asked for it.
func (s *GDBServer) Break(addr uint64) { s.breaks[s.e.abi.plain(addr)]++ }

// Close tells the debugger that the program ended, and stops listening. As with the rest of
// the emulator, it is for the goroutine that runs the guest.
func (s *GDBServer) Close() error {
	if !s.gone.Load() {
		s.send("W00")
	}
	s.leave()
	if s.remove != nil {
		s.remove()
		s.remove = nil
	}
	s.e.debugFault = nil
	s.d.Detach()
	return s.l.Close()
}

// leave forgets the debugger, and what it asked for.
func (s *GDBServer) leave() {
	s.gone.Store(true)
	s.breaks, s.step = map[uint64]int{}, gdbStep{}
	for _, h := range s.watches {
		_ = h.Remove()
	}
	clear(s.watches)
	s.mu.Lock()
	if s.conn != nil {
		s.conn.Close()
		s.conn = nil
		close(s.left)
	}
	s.mu.Unlock()
}

// ---- packets

// receive reads what the debugger sends: packets for whoever runs the guest, and its
// request to stop, which comes at any time.
func (s *GDBServer) receive(conn net.Conn, packets chan<- string, left <-chan struct{}) {
	defer close(packets)
	r := bufio.NewReader(conn)
	for {
		c, err := r.ReadByte()
		if err != nil {
			s.gone.Store(true)
			return
		}
		switch c {
		case 3:
			s.interrupt.Store(true)
		case '$':
			body, err := r.ReadString('#')
			if err != nil {
				s.gone.Store(true)
				return
			}
			var sum [2]byte
			if sum[0], err = r.ReadByte(); err == nil {
				sum[1], err = r.ReadByte()
			}
			if err != nil {
				s.gone.Store(true)
				return
			}
			body = body[:len(body)-1]
			if want, err := strconv.ParseUint(string(sum[:]), 16, 8); err != nil || byte(want) != checksum(body) {
				s.write("-")
				continue
			}
			select {
			case packets <- unescapeGDB(body):
			case <-left:
				return
			}
		}
	}
}

func checksum(s string) (sum byte) {
	for i := range len(s) {
		sum += s[i]
	}
	return sum
}

func unescapeGDB(s string) string {
	if !strings.Contains(s, "}") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '}' && i+1 < len(s) {
			i++
			b.WriteByte(s[i] ^ 0x20)
		} else {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func escapeGDB(s []byte) string {
	var b strings.Builder
	for _, c := range s {
		if c == '$' || c == '#' || c == '}' || c == '*' {
			b.WriteByte('}')
			c ^= 0x20
		}
		b.WriteByte(c)
	}
	return b.String()
}

func (s *GDBServer) write(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != nil {
		if _, err := s.conn.Write([]byte(text)); err != nil {
			s.gone.Store(true)
		}
	}
}

func (s *GDBServer) send(body string) { s.write(fmt.Sprintf("$%s#%02x", body, checksum(body))) }

// ---- stopping

// at is called before every instruction.
func (s *GDBServer) at(pc uint64) {
	if s.gone.Load() || s.e.current() != s.e.first() {
		return
	}
	for key := range s.inWatch {
		s.dropWatch(key)
	}
	tid := s.e.kctx.ThreadID()
	switch {
	case s.interrupt.Load():
		s.interrupt.Store(false)
		s.stop(sigint, "")
	case s.step.tid == tid && s.step.pc == pc && s.step.low == 0:
		s.step.pc = 0 // it has not run it yet
	case s.step.tid == tid && (pc < s.step.low || pc >= s.step.end):
		s.stop(kernel.SIGTRAP, "")
	case s.breaks[pc] > 0:
		s.stop(kernel.SIGTRAP, "swbreak:;")
	}
}

// fault is told of the signal that an instruction causes, before the guest is. It returns
// true if the guest is not to know.
func (s *GDBServer) fault(f *faultInfo) (hidden bool) {
	if s.gone.Load() || s.e.current() != s.e.first() {
		return false
	}
	_ = s.e.be.RegWrite(emu.RegPC, f.pc)
	s.passing = 0
	s.faulted = true
	s.stop(f.signo, "")
	s.faulted = false
	return s.passing == 0 && !s.gone.Load()
}

func (s *GDBServer) stop(signo int, why string) {
	s.step = gdbStep{}
	s.thread, s.moved = 0, false
	if s.fresh { // it asks why by itself
		signo = kernel.SIGTRAP
	} else {
		s.send(s.stopReply(signo, why))
	}
	s.fresh = false
	for body := range s.packets {
		if !s.noAck {
			s.write("+")
		}
		reply, resume := s.answer(body, signo)
		if resume {
			return
		}
		s.send(reply)
		if body == "QStartNoAckMode" {
			s.noAck = true
		}
		if s.gone.Load() {
			break
		}
	}
	s.leave()
}

func (s *GDBServer) stopReply(signo int, why string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "T%02xthread:%x;", gdbSignal(signo), s.e.kctx.ThreadID())
	if s.lldb {
		reason := "signal"
		switch {
		case why == "swbreak:;":
			reason = "breakpoint"
		case strings.Contains(why, "watch:"):
			reason = "watchpoint"
			_, at, _ := strings.Cut(strings.TrimSuffix(why, ";"), ":")
			v, _ := strconv.ParseUint(at, 16, 64)
			fmt.Fprintf(&b, "description:%x;", strconv.FormatUint(v, 10))
		case signo == kernel.SIGTRAP:
			reason = "trace"
		}
		if n := len(s.e.modules); n != s.told {
			s.told = n
			b.WriteString("library:;") // for it to ask for the list
		}
		b.WriteString("reason:" + reason + ";threads:")
		for i, tid := range s.threads() {
			if i > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, "%x", tid)
		}
		b.WriteByte(';')
	} else {
		b.WriteString(why)
	}
	pc := s.tc.regs[s.tc.pc]
	fmt.Fprintf(&b, "%02x:%x;", pc.num, s.readReg(pc))
	return b.String()
}

// gdbSignal is gdb's own number of a signal of Linux.
func gdbSignal(signo int) int {
	if signo == kernel.SIGBUS {
		return 10
	}
	return signo // the others that come here have the same one
}

// ---- threads

func (s *GDBServer) threads() []int {
	e := s.e
	self, first := e.kctx.ThreadID(), e.firstPid()
	list := []int{self}
	if self != first {
		list = append(list, first)
	}
	for _, f := range e.fibers {
		if f.proc == e.first() && f.started && f.state != fsDone && f.tid != self {
			list = append(list, f.tid)
		}
	}
	return list
}

// with runs fn with the registers of a thread on the CPU, and keeps what it changes.
func (s *GDBServer) with(tid int, fn func()) {
	e := s.e
	if tid <= 0 || tid == e.kctx.ThreadID() {
		fn()
		return
	}
	for _, p := range slices.Backward(e.paused) {
		if p.tid == tid {
			p.ctx = e.changed(p.ctx, fn)
			return
		}
	}
	for _, f := range e.fibers {
		if f.tid == tid && f.ctx != nil {
			f.ctx = e.changed(f.ctx, fn)
			return
		}
	}
}

// ---- registers

type gdbReg struct {
	num  int
	name string
	size int
	reg  emu.Reg // of what is not of the vectors
	vec  int     // where it is in floatRegs
}

type gdbTarget struct {
	regs   []gdbReg
	pc     int // in regs
	xml    string
	triple string
}

var gdbTarget64 = func() gdbTarget {
	t := gdbTarget{pc: 32, triple: "aarch64-unknown-linux-android"}
	var core, fpu strings.Builder
	for i := range 31 {
		t.regs = append(t.regs, gdbReg{i, "x" + strconv.Itoa(i), 8, emu.RegX0 + emu.Reg(i), -1})
		fmt.Fprintf(&core, `<reg name="x%d" bitsize="64"/>`, i)
	}
	t.regs = append(t.regs, gdbReg{31, "sp", 8, emu.RegSP, -1}, gdbReg{32, "pc", 8, emu.RegPC, -1}, gdbReg{33, "cpsr", 4, emu.RegNZCV, -1})
	core.WriteString(`<reg name="sp" bitsize="64" type="data_ptr"/><reg name="pc" bitsize="64" type="code_ptr"/><reg name="cpsr" bitsize="32"/>`)
	for i := range 32 {
		t.regs = append(t.regs, gdbReg{34 + i, "v" + strconv.Itoa(i), 16, 0, 16 * i})
		fmt.Fprintf(&fpu, `<reg name="v%d" bitsize="128" type="aarch64v"/>`, i)
	}
	t.regs = append(t.regs, gdbReg{66, "fpsr", 4, 0, 512}, gdbReg{67, "fpcr", 4, 0, 516}, gdbReg{68, "tpidr", 8, emu.RegTPIDR_EL0, -1})
	fpu.WriteString(`<reg name="fpsr" bitsize="32"/><reg name="fpcr" bitsize="32"/>`)
	t.xml = `<?xml version="1.0"?><!DOCTYPE target SYSTEM "gdb-target.dtd"><target version="1.0"><architecture>aarch64</architecture><osabi>GNU/Linux</osabi>` +
		`<feature name="org.gnu.gdb.aarch64.core">` + core.String() + `</feature>` +
		`<feature name="org.gnu.gdb.aarch64.fpu"><vector id="v2d" type="ieee_double" count="2"/><vector id="v2u" type="uint64" count="2"/><vector id="v4f" type="ieee_single" count="4"/>` +
		`<vector id="v4u" type="uint32" count="4"/><vector id="v8u" type="uint16" count="8"/><vector id="v16u" type="uint8" count="16"/>` +
		`<union id="aarch64v"><field name="d" type="v2d"/><field name="s" type="v4f"/><field name="b" type="v16u"/><field name="h" type="v8u"/><field name="w" type="v4u"/><field name="x" type="v2u"/></union>` +
		fpu.String() + `</feature><feature name="org.gnu.gdb.aarch64.tls"><reg name="tpidr" bitsize="64" type="data_ptr"/></feature></target>`
	return t
}()

var gdbTarget32 = func() gdbTarget {
	t := gdbTarget{pc: 15, triple: "armv7a-unknown-linux-androideabi"}
	var core, fpu strings.Builder
	for i := range 13 {
		t.regs = append(t.regs, gdbReg{i, "r" + strconv.Itoa(i), 4, emu.RegX0 + emu.Reg(i), -1})
		fmt.Fprintf(&core, `<reg name="r%d" bitsize="32"/>`, i)
	}
	t.regs = append(t.regs, gdbReg{13, "sp", 4, emu.RegSP, -1}, gdbReg{14, "lr", 4, emu.RegLR, -1}, gdbReg{15, "pc", 4, emu.RegPC, -1}, gdbReg{25, "cpsr", 4, emu.RegNZCV, -1})
	core.WriteString(`<reg name="sp" bitsize="32" type="data_ptr"/><reg name="lr" bitsize="32"/><reg name="pc" bitsize="32" type="code_ptr"/><reg name="cpsr" bitsize="32" regnum="25"/>`)
	for i := range 32 {
		t.regs = append(t.regs, gdbReg{26 + i, "d" + strconv.Itoa(i), 8, 0, 8 * i})
		fmt.Fprintf(&fpu, `<reg name="d%d" bitsize="64" type="ieee_double"/>`, i)
	}
	t.regs = append(t.regs, gdbReg{58, "fpscr", 4, 0, 256})
	fpu.WriteString(`<reg name="fpscr" bitsize="32" type="int" group="float"/>`)
	t.xml = `<?xml version="1.0"?><!DOCTYPE target SYSTEM "gdb-target.dtd"><target version="1.0"><architecture>arm</architecture><osabi>GNU/Linux</osabi>` +
		`<feature name="org.gnu.gdb.arm.core">` + core.String() + `</feature><feature name="org.gnu.gdb.arm.vfp">` + fpu.String() + `</feature>` +
		`<feature name="org.gnu.gdb.arm.neon"></feature></target>`
	return t
}()

func (t *gdbTarget) find(num int) (gdbReg, bool) {
	for _, r := range t.regs {
		if r.num == num {
			return r, true
		}
	}
	return gdbReg{}, false
}

func (s *GDBServer) readReg(r gdbReg) []byte {
	if r.vec >= 0 {
		if f := s.e.floatRegs(); r.vec+r.size <= len(f) {
			return f[r.vec : r.vec+r.size]
		}
		return make([]byte, r.size)
	}
	v, _ := s.e.be.RegRead(r.reg)
	if r.reg == emu.RegPC {
		v = s.e.abi.plain(v)
	}
	return binary.LittleEndian.AppendUint64(nil, v)[:r.size]
}

func (s *GDBServer) writeReg(r gdbReg, b []byte) bool {
	if len(b) < r.size || bytes.Equal(b[:r.size], s.readReg(r)) {
		return len(b) >= r.size
	}
	if r.vec >= 0 {
		f := s.e.floatRegs()
		if r.vec+r.size > len(f) {
			return false
		}
		copy(f[r.vec:], b[:r.size])
		s.e.setFloatRegs(f)
		return true
	}
	v := binary.LittleEndian.Uint64(append(append([]byte(nil), b[:r.size]...), make([]byte, 8)...))
	switch {
	case r.reg == emu.RegSP:
		s.e.topSPValid = false
	case r.reg == emu.RegPC && s.e.abi.ptr == 4 && s.e.codeState().Thumb:
		v |= 1
	}
	s.moved = s.moved || r.reg == emu.RegPC
	return s.e.be.RegWrite(r.reg, v) == nil
}

// ---- answers

const (
	gdbError = "E01"
	sigint   = 2
)

func ok(b bool) string {
	if b {
		return "OK"
	}
	return gdbError
}

// answer gives what a packet asks for. resume says that it lets the guest go on, which is
// answered when that stops again.
func (s *GDBServer) answer(body string, signo int) (reply string, resume bool) {
	if body == "" {
		return "", false
	}
	rest := body[1:]
	switch body[0] {
	case '?':
		return s.stopReply(signo, ""), false
	case 'g':
		s.with(s.thread, func() {
			for _, r := range s.tc.regs {
				reply += hex.EncodeToString(s.readReg(r))
			}
		})
	case 'G':
		b, _ := hex.DecodeString(rest)
		s.with(s.thread, func() {
			for _, r := range s.tc.regs {
				if len(b) < r.size {
					break
				}
				s.writeReg(r, b)
				b = b[r.size:]
			}
		})
		return "OK", false
	case 'p':
		n, _ := strconv.ParseUint(rest, 16, 32)
		r, there := s.tc.find(int(n))
		if !there {
			return gdbError, false
		}
		s.with(s.thread, func() { reply = hex.EncodeToString(s.readReg(r)) })
	case 'P':
		num, value, _ := strings.Cut(rest, "=")
		n, _ := strconv.ParseUint(num, 16, 32)
		b, err := hex.DecodeString(value)
		r, there := s.tc.find(int(n))
		done := false
		if there && err == nil {
			s.with(s.thread, func() { done = s.writeReg(r, b) })
		}
		return ok(done), false
	case 'm', 'x':
		at, n, valid := addressAndSize(rest)
		if !valid {
			return gdbError, false
		}
		b := s.read(at, n)
		switch {
		case body[0] == 'x' && n == 0:
			return "OK", false
		case len(b) == 0:
			return gdbError, false
		case body[0] == 'x':
			return escapeGDB(b), false
		}
		return hex.EncodeToString(b), false
	case 'M', 'X':
		where, data, _ := strings.Cut(rest, ":")
		at, n, valid := addressAndSize(where)
		b := []byte(data)
		if body[0] == 'M' {
			b, _ = hex.DecodeString(data)
		}
		return ok(valid && uint64(len(b)) == n && (n == 0 || s.e.be.MemWrite(at, b) == nil)), false
	case 'H':
		if len(rest) > 0 && rest[0] == 'g' {
			v, err := strconv.ParseInt(rest[1:], 16, 32)
			if err != nil {
				return gdbError, false
			}
			s.thread = int(v)
		}
		return "OK", false
	case 'T':
		v, _ := strconv.ParseInt(rest, 16, 32)
		for _, tid := range s.threads() {
			if tid == int(v) {
				return "OK", false
			}
		}
		return gdbError, false
	case 'Z', 'z':
		return s.point(body), false
	case 'c', 'C', 's', 'S':
		if body[0] == 'C' || body[0] == 'S' {
			s.passing = signo
			_, rest, _ = strings.Cut(rest, ";")
		}
		if at, err := strconv.ParseUint(rest, 16, 64); err == nil {
			s.writeReg(s.tc.regs[s.tc.pc], binary.LittleEndian.AppendUint64(nil, at))
		}
		if body[0]|0x20 == 's' {
			s.stepFrom(s.e.kctx.ThreadID(), 0, 0)
		}
		return "", true
	case 'D':
		s.send("OK")
		s.leave()
		return "", true
	case 'k':
		s.kill()
		return "", true
	case 'v':
		return s.answerV(body, signo)
	case '_': // memory for lldb, which would call mmap instead
		if rest == "" || rest[0] != 'M' {
			return "OK", false
		}
		size, perms, _ := strings.Cut(rest[1:], ",")
		n, err := strconv.ParseUint(size, 16, 32)
		if err != nil || n == 0 {
			return gdbError, false
		}
		prot := 0
		for i, c := range "rwx" {
			if strings.ContainsRune(perms, c) {
				prot |= 1 << i
			}
		}
		return strconv.FormatUint(s.e.Alloc(n, prot), 16), false
	case 'q', 'Q':
		return s.query(body), false
	}
	return reply, false
}

func (s *GDBServer) kill() {
	s.leave()
	_ = s.e.be.Stop()
}

// stepFrom stops after the next instruction of a thread, or after it leaves [low, end).
func (s *GDBServer) stepFrom(tid int, low, end uint64) {
	s.step = gdbStep{tid: tid, low: low, end: end}
	if s.moved || s.faulted && s.passing == 0 {
		pc, _ := s.e.be.RegRead(emu.RegPC)
		s.step.pc = s.e.abi.plain(pc)
	}
}

func (s *GDBServer) answerV(body string, signo int) (reply string, resume bool) {
	switch {
	case body == "vCont?":
		return "vCont;c;C;s;S;r", false
	case strings.HasPrefix(body, "vCont;"):
		self := s.e.kctx.ThreadID()
		done := false
		for _, action := range strings.Split(body[6:], ";") {
			what, who, named := strings.Cut(action, ":")
			if what == "" {
				continue
			}
			tid := self
			if named {
				if v, err := strconv.ParseInt(who, 16, 32); err == nil && v > 0 {
					tid = int(v)
				}
			}
			if (what[0] == 'C' || what[0] == 'S') && tid == self {
				s.passing = signo
			}
			switch what[0] {
			case 's', 'S':
				if !done {
					s.stepFrom(tid, 0, 0)
				}
				done = true
			case 'r':
				low, end, _ := strings.Cut(what[1:], ",")
				a, _ := strconv.ParseUint(low, 16, 64)
				b, _ := strconv.ParseUint(end, 16, 64)
				if !done && a != 0 {
					s.stepFrom(tid, a, b)
				}
				done = true
			}
		}
		return "", true
	case strings.HasPrefix(body, "vKill"):
		s.send("OK")
		s.kill()
		return "", true
	case strings.HasPrefix(body, "vFile:"):
		return s.file(body[6:]), false
	}
	return "", false
}

func addressAndSize(s string) (at, n uint64, valid bool) {
	a, b, _ := strings.Cut(s, ",")
	at, err1 := strconv.ParseUint(a, 16, 64)
	n, err2 := strconv.ParseUint(b, 16, 64)
	return at, n, err1 == nil && err2 == nil && n <= emu.MaxMemReadLen
}

// read gives what there is from an address on, up to n bytes.
func (s *GDBServer) read(at, n uint64) (out []byte) {
	for n > 0 {
		part := min(n, 0x1000-at&0xfff)
		b, err := s.e.be.MemRead(at, part)
		if err != nil {
			break
		}
		out, at, n = append(out, b...), at+part, n-part
	}
	return out
}

// point puts a breakpoint or a watchpoint, or takes it out.
func (s *GDBServer) point(body string) string {
	f := strings.Split(body[1:], ",")
	if len(f) < 3 {
		return gdbError
	}
	at, err := strconv.ParseUint(f[1], 16, 64)
	if err != nil {
		return gdbError
	}
	kind, _, _ := strings.Cut(f[2], ";")
	n, _ := strconv.ParseUint(kind, 16, 32)
	insert := body[0] == 'Z'
	switch f[0] {
	case "0", "1":
		at = s.e.abi.plain(at)
		if insert {
			s.breaks[at]++
		} else if s.breaks[at]--; s.breaks[at] <= 0 {
			delete(s.breaks, at)
		}
		return "OK"
	case "2", "3", "4":
		key := body[1:]
		if !insert {
			if s.watches[key] == nil {
				return gdbError
			}
			s.inWatch[key] = struct{}{} // the access that it stopped before may be going on
			return "OK"
		}
		w, can := s.e.be.(emu.MemWatcher)
		if !can || n == 0 {
			return ""
		}
		if _, pending := s.inWatch[key]; pending {
			delete(s.inWatch, key)
			return "OK"
		}
		if s.watches[key] != nil {
			return "OK"
		}
		name := map[string]string{"2": "watch", "3": "rwatch", "4": "awatch"}[f[0]]
		s.watches[key] = w.WatchMem(at, at+n-1, f[0] != "2", f[0] != "3", func(uint64) bool {
			if _, pending := s.inWatch[key]; !pending && !s.gone.Load() && s.e.current() == s.e.first() {
				s.stop(kernel.SIGTRAP, fmt.Sprintf("%s:%x;", name, at))
			}
			return false
		})
		return "OK"
	}
	return ""
}

func (s *GDBServer) dropWatch(key string) {
	delete(s.inWatch, key)
	if h := s.watches[key]; h != nil {
		_ = h.Remove()
		delete(s.watches, key)
	}
}

func (s *GDBServer) query(body string) string {
	name, args, _ := strings.Cut(body, ":")
	switch name {
	case "qSupported":
		return "PacketSize=20000;QStartNoAckMode+;vContSupported+;swbreak+;hwbreak+;qXfer:features:read+;qXfer:libraries-svr4:read+;qXfer:auxv:read+;qXfer:threads:read+"
	case "QStartNoAckMode":
		return "OK"
	case "QSaveRegisterState":
		ctx, err := s.e.be.SaveContext()
		if err != nil {
			return gdbError
		}
		s.saved = append(s.saved, ctx)
		return strconv.Itoa(len(s.saved))
	case "QRestoreRegisterState":
		n, err := strconv.Atoi(args)
		if err != nil || n < 1 || n > len(s.saved) || s.saved[n-1] == nil {
			return gdbError
		}
		s.moved = true
		err = s.e.be.RestoreContext(s.saved[n-1])
		_ = s.saved[n-1].Free()
		s.saved[n-1] = nil
		return ok(err == nil)
	case "qC":
		return fmt.Sprintf("QC%x", s.e.kctx.ThreadID())
	case "qAttached":
		return "1"
	case "qSymbol":
		return "OK"
	case "qfThreadInfo":
		var ids []string
		for _, tid := range s.threads() {
			ids = append(ids, strconv.FormatInt(int64(tid), 16))
		}
		return "m" + strings.Join(ids, ",")
	case "qsThreadInfo":
		return "l"
	case "qHostInfo":
		s.lldb = true
		return fmt.Sprintf("triple:%x;ptrsize:%d;endian:little;watchpoint_exceptions_received:before;", s.tc.triple, s.e.abi.ptr)
	case "qProcessInfo":
		return fmt.Sprintf("pid:%x;triple:%x;ostype:linux;endian:little;ptrsize:%d;", s.e.firstPid(), s.tc.triple, s.e.abi.ptr)
	case "qMemoryRegionInfo":
		return s.region(args)
	case "qXfer":
		return s.transfer(args)
	}
	if text, found := strings.CutPrefix(body, "qThreadExtraInfo,"); found {
		tid, _ := strconv.ParseInt(text, 16, 32)
		return hex.EncodeToString([]byte(s.threadName(int(tid))))
	}
	if text, found := strings.CutPrefix(body, "qRcmd,"); found {
		command, _ := hex.DecodeString(text)
		return s.monitor(string(command))
	}
	return ""
}

func (s *GDBServer) threadName(tid int) string {
	if tid == s.e.firstPid() {
		return "main"
	}
	for _, f := range s.e.fibers {
		if f.tid == tid {
			return "of " + s.e.NearestSym(s.e.abi.plain(f.routine))
		}
	}
	return ""
}

// monitor is a command of the console debugger, as "monitor bt".
func (s *GDBServer) monitor(command string) string {
	f := strings.Fields(command)
	if len(f) == 0 {
		f = []string{"help"}
	}
	var out bytes.Buffer
	switch f[0] {
	case "c", "cont", "continue", "s", "si", "step", "n", "ni", "next", "fin", "finish", "q", "quit", "kill", "b", "break", "d", "del", "delete", "bl", "info":
		out.WriteString("that is for the debugger to do\n")
	default:
		s.d.In, s.d.Out, s.d.sc, s.d.quiet = strings.NewReader(command+"\n"), &out, nil, true
		pc, _ := s.e.be.RegRead(emu.RegPC)
		s.d.repl(s.e.abi.plain(pc))
	}
	return hex.EncodeToString(out.Bytes())
}

func (s *GDBServer) region(args string) string {
	at, err := strconv.ParseUint(args, 16, 64)
	if err != nil {
		return gdbError
	}
	last := uint64(0)
	for _, m := range s.e.mapEntries() {
		if at < m.lo {
			return fmt.Sprintf("start:%x;size:%x;", last, m.lo-last)
		}
		if at < m.hi {
			return fmt.Sprintf("start:%x;size:%x;permissions:%s;name:%x;", m.lo, m.hi-m.lo, strings.ReplaceAll(m.perms[:3], "-", ""), m.label)
		}
		last = m.hi
	}
	return fmt.Sprintf("start:%x;size:%x;", last, -last)
}

// transfer is qXfer: an object, of which a part at a time is read.
func (s *GDBServer) transfer(args string) string {
	f := strings.SplitN(args, ":", 4)
	if len(f) < 4 || f[1] != "read" {
		return ""
	}
	var all []byte
	switch f[0] {
	case "features":
		if f[2] != "target.xml" {
			return "E00"
		}
		all = []byte(s.tc.xml)
	case "auxv":
		b, err := s.e.fs.Read("/proc/self/auxv")
		if err != nil {
			return gdbError
		}
		all = b
	case "threads":
		var b strings.Builder
		b.WriteString(`<?xml version="1.0"?><threads>`)
		for _, tid := range s.threads() {
			fmt.Fprintf(&b, `<thread id="%x" name="%s"/>`, tid, xmlText(s.threadName(tid)))
		}
		all = []byte(b.String() + `</threads>`)
	case "libraries-svr4":
		all = []byte(s.libraries())
	default:
		return ""
	}
	from, n, valid := addressAndSize(f[3])
	if !valid {
		return gdbError
	}
	if from >= uint64(len(all)) {
		return "l"
	}
	if all = all[from:]; uint64(len(all)) > n {
		return "m" + escapeGDB(all[:n])
	}
	return "l" + escapeGDB(all)
}

func xmlText(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", `"`, "&quot;").Replace(s)
}

// fileOf is the name that the debugger gets for a library: that of its file on this
// machine, where the debugger may be, or else the one that the guest knows.
func (s *GDBServer) fileOf(m *Module) string {
	if path, err := filepath.Abs(m.path); err == nil {
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return m.guestPath(s.e.vm.App())
}

func (s *GDBServer) libraries() string {
	var b strings.Builder
	b.WriteString(`<library-list-svr4 version="1.0">`)
	for _, m := range s.e.modules {
		fmt.Fprintf(&b, `<library name="%s" lm="0x%x" l_addr="0x%x" l_ld="0x%x"/>`, xmlText(s.fileOf(m)), s.e.records.maps[s.e.recordOf(m)], m.Base, m.Base+m.Img.DynamicAddr)
	}
	b.WriteString(`</library-list-svr4>`)
	return b.String()
}

// file reads files, for a debugger that has not got them: only those of the libraries that
// are loaded, and those that the guest sees.
func (s *GDBServer) file(request string) string {
	op, args, _ := strings.Cut(request, ":")
	f := strings.Split(args, ",")
	fail := func(errno int) string { return fmt.Sprintf("F-1,%x", errno) }
	number := func(i int) int {
		if i >= len(f) {
			return -1
		}
		v, err := strconv.ParseUint(f[i], 16, 31)
		if err != nil {
			return -1
		}
		return int(v)
	}
	switch op {
	case "setfs":
		return "F0"
	case "open":
		name, _ := hex.DecodeString(f[0])
		if number(1)&3 != 0 {
			return fail(13)
		}
		b, err := s.content(string(name))
		if err != nil {
			return fail(2)
		}
		fd := len(s.files) + 3
		for s.files[fd] != nil {
			fd++
		}
		s.files[fd] = append(b, 0)[:len(b)]
		return fmt.Sprintf("F%x", fd)
	case "close":
		delete(s.files, number(0))
		return "F0"
	case "pread":
		b, open := s.files[number(0)]
		n, from := number(1), number(2)
		if !open || n < 0 || from < 0 {
			return fail(9)
		}
		b = b[min(from, len(b)):]
		b = b[:min(n, len(b), 0x8000)]
		return fmt.Sprintf("F%x;%s", len(b), escapeGDB(b))
	case "fstat":
		b, open := s.files[number(0)]
		if !open {
			return fail(9)
		}
		st := make([]byte, 64) // struct stat of the protocol, big-endian
		binary.BigEndian.PutUint32(st[8:], 0o100644)
		binary.BigEndian.PutUint64(st[28:], uint64(len(b)))
		return fmt.Sprintf("F%x;%s", len(st), escapeGDB(st))
	}
	return ""
}

func (s *GDBServer) content(name string) ([]byte, error) {
	for _, m := range s.e.modules {
		if name == s.fileOf(m) || name == m.guestPath(s.e.vm.App()) {
			return s.e.moduleFile(m)
		}
	}
	if !strings.HasPrefix(name, "/") {
		return nil, errors.New("not an absolute name")
	}
	return s.e.fs.Read(name)
}
