package emulator

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/suelsilva/gonidbg/internal/emu"
)

type ktrStep struct {
	pc         uint64
	tid, insn  uint32
	flags      uint16
	invocation uint32
	regs       [ktrRegs]uint64
}

// readKTR reads a file by the description of the format, and gives each step with all of
// its registers.
func readKTR(t *testing.T, path string) (steps []ktrStep, meta []uint64, maps string) {
	t.Helper()
	d, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	le := binary.LittleEndian
	if string(d[:4]) != "KTRF" || le.Uint32(d[4:]) != 2 {
		t.Fatalf("header %x", d[:8])
	}
	foot := d[len(d)-32:]
	if string(foot[24:28]) != "KTRT" || le.Uint32(foot[28:]) != 1 || le.Uint32(foot[16:]) != 2 {
		t.Fatalf("footer %x", foot)
	}
	end := le.Uint64(foot)
	if end+le.Uint64(foot[8:]) != uint64(len(d)) {
		t.Fatalf("the trailer is at %d, of %d", end, len(d))
	}
	last := map[uint32][ktrRegs]uint64{}
	b := d[416:end]
	for len(b) > 0 {
		s := ktrStep{pc: le.Uint64(b[8:]), tid: le.Uint32(b[24:]), insn: le.Uint32(b[28:]), flags: le.Uint16(b[34:]), invocation: le.Uint32(b[36:])}
		mask := le.Uint64(b[16:])
		s.regs = last[s.tid]
		b = b[40:]
		for i := range s.regs {
			if mask>>i&1 != 0 {
				s.regs[i] = le.Uint64(b)
				b = b[8:]
			}
		}
		last[s.tid] = s.regs
		steps = append(steps, s)
	}
	tlv := d[end : len(d)-32]
	for len(tlv) > 0 {
		kind, n := le.Uint32(tlv), le.Uint32(tlv[4:])
		data := tlv[8 : 8+n]
		if tlv = tlv[8+n:]; kind == 1 {
			for ; len(data) > 0; data = data[8:] {
				meta = append(meta, le.Uint64(data))
			}
		} else {
			maps = string(data)
		}
	}
	return steps, meta, maps
}

func TestTraceKTR(t *testing.T) {
	e := bootNDK(t, "debugged.so", nil)
	path := filepath.Join(t.TempDir(), "trace.ktr")
	m := e.MainModule()
	stop, err := e.TraceKTR(m, path)
	if err != nil {
		t.Fatal(err)
	}
	var want []ktrStep // what really ran
	h, err := e.be.HookCode(m.Base, m.Base+m.Size()-1, func(b emu.Backend, pc uint64, _ uint32) {
		all, _ := b.ReadGPRegs()
		s := ktrStep{pc: pc, tid: uint32(e.kctx.ThreadID())}
		copy(s.regs[:32], all[:32])
		s.regs[32] = all[33]
		want = append(want, s)
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, symbol := range []string{"outer", "threaded"} {
		if _, err := e.CallSymbol(symbol, 4); err != nil {
			t.Fatal(err)
		}
	}
	_ = h.Remove()
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	steps, meta, maps := readKTR(t, path)
	head, _ := os.ReadFile(path)
	le := binary.LittleEndian
	first, end := le.Uint64(head[0xa0:]), le.Uint64(head[0xa8:])
	leaf, _ := e.Sym("leaf")
	if le.Uint32(head[8:]) != uint32(e.kctx.Pid) || le.Uint32(head[12:]) == 0 || le.Uint64(head[16:]) != m.Base || !strings.HasPrefix(string(head[32:160]), "debugged.so\x00") ||
		first < m.Base || first > leaf || end <= leaf || end > m.Base+m.Size() {
		t.Errorf("header %x", head[:0xb0])
	}
	returns, back, n := 0, 0, 0
	for _, s := range steps {
		if s.flags&ktrReturnOfCall != 0 {
			returns++
			if s.pc != sentinel {
				t.Errorf("returns to %#x", s.pc)
			}
			continue
		}
		if s.flags&ktrReturnToRange != 0 {
			back++
		}
		if n >= len(want) || s.pc != want[n].pc || s.tid != want[n].tid || s.regs != want[n].regs {
			t.Fatalf("step %d: %+v, want %+v", n, s, want[min(n, len(want)-1)])
		}
		if insn, _ := e.insnAt(s.pc); insn != s.insn {
			t.Errorf("%#x: %#x, want %#x", s.pc, s.insn, insn)
		}
		n++
	}
	if n != len(want) || meta[1] != uint64(n) {
		t.Errorf("%d steps, %d by the file, want %d", n, meta[1], len(want))
	}
	if returns != 2 || back != 2 { // from pthread_create and pthread_join
		t.Errorf("%d returns, and %d from outside", returns, back)
	}
	if meta[4] != uint64(back) {
		t.Errorf("%d jumps out by the file, and %d came back", meta[4], back)
	}
	// All the registers are only where what came before does not say them.
	last, count := map[uint32]ktrStep{}, map[uint32]int{}
	for _, s := range steps {
		p, known := last[s.tid]
		out := false // it went to code that is not traced
		if known && p.flags&ktrReturnOfCall == 0 {
			out = s.flags&ktrReturnToRange != 0 || !m.contains(p) || p.insn&0xffe0001f == 0xd4000001
		}
		due := !known || p.invocation != s.invocation || out || s.flags&ktrReturnOfCall != 0 || count[s.tid]%ktrFullEvery == 0
		if full := s.flags&ktrFull != 0; full != due {
			t.Errorf("%#x after %#x: all registers %v, want %v", s.pc, p.pc, full, due)
		}
		last[s.tid] = s
		count[s.tid]++
	}
	calls := map[uint32]bool{}
	for _, s := range steps {
		calls[s.invocation] = true
	}
	if len(calls) != 3 { // and the thread
		t.Errorf("%d calls", len(calls))
	}
	if !strings.Contains(maps, "/debugged.so\n") || len(meta) != 14 {
		t.Errorf("%d words, %s", len(meta), maps)
	}

	if _, err := bootNDK(t, "debugged-arm32.so", nil).TraceKTR(nil, path); err == nil {
		t.Error("it traces 32 bits")
	}
}

// contains is for the test above: whether what comes after a step is in the library too.
func (m *Module) contains(s ktrStep) bool {
	switch {
	case s.insn&0x7c000000 == 0x14000000:
		to := s.pc + uint64(int64(int32(s.insn<<6)>>4))
		return to >= m.Base && to < m.Base+m.Size()
	case s.insn&0xff9ffc1f == 0xd61f0000:
		to := s.regs[s.insn>>5&31]
		return to >= m.Base && to < m.Base+m.Size()
	}
	return true
}

func TestFollows(t *testing.T) {
	const pc = 0x10000
	for _, tc := range []struct {
		insn uint32
		to   []uint64 // but the next
		name string
	}{
		{0x14000004, []uint64{pc + 16}, "b"}, {0x97fffffe, []uint64{pc - 8}, "bl"}, {0x54000080, []uint64{pc + 16}, "b.eq"}, {0x54ffffc1, []uint64{pc - 8}, "b.ne"},
		{0xb4000080, []uint64{pc + 16}, "cbz"}, {0x35ffffc0, []uint64{pc - 8}, "cbnz"}, {0x36000080, []uint64{pc + 16}, "tbz"}, {0xb7ffffc0, []uint64{pc - 8}, "tbnz"},
		{0xd61f0200, []uint64{0x1234, pc}, "br"}, {0xd65f03c0, []uint64{0x1234, pc}, "ret"}, {0x8b000000, nil, "add"},
	} {
		if !follows(tc.insn, pc, pc+4) {
			t.Errorf("%s: the next", tc.name)
		}
		for _, to := range tc.to {
			if !follows(tc.insn, pc, to) {
				t.Errorf("%s: %#x", tc.name, to)
			}
		}
		if tc.insn>>25 != 0xd6>>1 && follows(tc.insn, pc, pc+0x400) {
			t.Errorf("%s: somewhere else", tc.name)
		}
	}
}

// A handler begins with all the registers.
func TestKTRSignals(t *testing.T) {
	e := bootNDK(t, "debugged.so", nil)
	path := filepath.Join(t.TempDir(), "trace.ktr")
	stop, err := e.TraceKTR(e.MainModule(), path)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = e.CallSymbol("faulted")
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	handler, _ := e.Sym("on_fault")
	steps, _, _ := readKTR(t, path)
	for _, s := range steps {
		if s.pc == handler && s.flags&ktrFull == 0 {
			t.Error("it does not")
		}
		handler = map[bool]uint64{true: 0, false: handler}[s.pc == handler]
	}
	if handler != 0 {
		t.Error("the handler did not run")
	}
}
