package emulator

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sisi0318/gonidbg/internal/emu"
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
