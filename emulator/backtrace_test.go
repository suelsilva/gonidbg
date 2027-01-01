package emulator

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/suelsilva/gonidbg/internal/emu"
)

// shadow keeps the calls that really happen, instruction by instruction, to compare a
// backtrace with.
type shadow struct {
	e     *Emulator
	stack []shadowCall
	next  uint64 // where the call that is running now returns to
	sp    uint64
}

type shadowCall struct{ ret, sp uint64 }

// at is called before each instruction of the main thread. entered says that it is the
// first of a function.
func (s *shadow) at(d *Debugger, pc uint64) (entered bool) {
	sp, _ := s.e.be.RegRead(emu.RegSP)
	if s.next != 0 {
		if pc != s.next { // or it was done here, without a call
			s.stack = append(s.stack, shadowCall{s.next, s.sp})
			entered = true
		}
		s.next = 0
	}
	for i, c := range slices.Backward(s.stack) { // one, or many of a longjmp
		if c.ret == pc && sp >= c.sp {
			s.stack = s.stack[:i]
			break
		}
	}
	s.next, s.sp = d.afterCall(pc), sp
	return entered
}

func TestBacktrace(t *testing.T) {
	for _, tc := range []struct {
		lib, symbol string
		atLeast     int
	}{
		{"media.so", "media", 1000}, {"media-arm32.so", "media", 1000}, {"debugged.so", "outer", 4}, {"debugged-arm32.so", "outer", 4},
	} {
		t.Run(tc.lib, func(t *testing.T) {
			e := bootNDK(t, tc.lib, nil)
			d, err := e.NewDebugger()
			if err != nil {
				t.Fatal(err)
			}
			d.Detach() // only for what it knows about calls
			s := &shadow{e: e}
			checked, bad, deepest := 0, 0, 0
			first := 0
			h, err := e.be.HookCode(1, 0, func(_ emu.Backend, pc uint64, _ uint32) {
				if first == 0 {
					first = e.kctx.ThreadID()
				}
				if e.kctx.ThreadID() != first {
					return
				}
				if !s.at(d, pc) {
					return
				}
				checked++
				deepest = max(deepest, len(s.stack))
				var got, want []string
				for _, f := range e.Backtrace()[1:] {
					got = append(got, fmt.Sprintf("%#x", f.PC))
				}
				for _, c := range slices.Backward(s.stack) {
					want = append(want, fmt.Sprintf("%#x", c.ret))
				}
				if !slices.Equal(got, want) {
					if bad++; bad <= 5 {
						var names []string
						for _, f := range e.Backtrace() {
							names = append(names, f.String())
						}
						t.Errorf("at %s\n got %v\nwant %v\n%s", e.NearestSym(pc), got, want, strings.Join(names, "\n"))
					}
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = h.Remove() }()
			if _, err := e.CallSymbol(tc.symbol); err != nil {
				t.Fatal(err)
			}
			t.Logf("%d stacks, the deepest of %d, %d wrong", checked, deepest, bad)
			if checked < tc.atLeast || deepest < 2 {
				t.Errorf("only %d stacks, the deepest of %d", checked, deepest)
			}
		})
	}
}

// A handler goes back to what the signal interrupted.
func TestBacktraceOfHandlers(t *testing.T) {
	for _, lib := range debuggedLibs {
		for symbol, want := range map[string][]string{
			"signaled": {"leaf", "on_signal", "", "kill", "signaled"},
			"faulted":  {"leaf", "on_fault", "", "broken", "faulted"},
		} {
			e := bootNDK(t, lib, nil)
			var frames []StackFrame
			at, _ := e.Sym("leaf")
			remove, err := e.HookAddr(e.abi.plain(at), func(*Hook) { frames = e.Backtrace() })
			if err != nil {
				t.Fatal(err)
			}
			_, _ = e.CallSymbol(symbol)
			remove()
			var got []string
			for i, f := range frames {
				_, name, _ := strings.Cut(f.Symbol, "!")
				name, _, _ = strings.Cut(name, "+")
				if f.Signal != (i == 3) {
					t.Errorf("%s, %s: a signal at %s: %v", lib, symbol, f, f.Signal)
				}
				got = append(got, strings.TrimPrefix(name, "__"))
			}
			if len(got) > 2 {
				got[2] = "" // what returns from the handler
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s, %s: %q, want %q\n%v", lib, symbol, got, want, frames)
			}
		}
	}
}
