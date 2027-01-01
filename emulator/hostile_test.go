package emulator

import (
	"encoding/binary"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	stack "runtime/debug"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/suelsilva/gonidbg/dvm"
)

// rounds is how many times the tests of this file try: GONIDBG_ROUNDS is for a longer run.
func rounds(n int) int {
	if v, err := strconv.Atoi(os.Getenv("GONIDBG_ROUNDS")); err == nil {
		return v
	}
	return n
}

func seeded(t *testing.T) *rand.Rand {
	seed := uint64(1)
	if os.Getenv("GONIDBG_ROUNDS") != "" {
		seed = uint64(time.Now().UnixNano())
	}
	t.Logf("seed %d", seed)
	return rand.New(rand.NewPCG(seed, 2))
}

// damage changes a text in a few places.
func damage(r *rand.Rand, s string) string {
	b := []byte(s)
	odd := []string{"", "-1", "0", "ffffffffffffffff", "7fffffff", "80000000", "FFFFFFFFFFFFFFFFFF", ",", ";", ":", "=", "\x00", "}", "$", "ffffffff"}
	for range r.IntN(4) {
		at := 0
		if len(b) > 0 {
			at = r.IntN(len(b) + 1)
		}
		end := min(at+r.IntN(9), len(b))
		switch r.IntN(4) {
		case 0:
			b = slices.Delete(b, at, end)
		case 1:
			b = slices.Insert(b, at, byte(r.Uint32()))
		default:
			b = slices.Replace(b, at, end, []byte(odd[r.IntN(len(odd))])...)
		}
	}
	return string(b)
}

// inLeaf runs fn while the guest is stopped at a function.
func inLeaf(t *testing.T, e *Emulator, fn func()) {
	t.Helper()
	at, _ := e.Sym("leaf")
	done := false
	remove, err := e.HookAddr(e.abi.plain(at), func(*Hook) {
		if !done {
			done = true
			fn()
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	_, _ = e.CallSymbol("outer", 4) // whatever was done to it
	if !done {
		t.Fatal("it did not get there")
	}
}

// What a debugger sends may make no sense, and only gets an answer that says so.
func TestGDBHostile(t *testing.T) {
	r := seeded(t)
	for _, lib := range debuggedLibs {
		e := bootNDK(t, lib, nil)
		s, err := e.ServeGDB("127.0.0.1:0")
		if err != nil {
			t.Skip(err)
		}
		leaf, _ := e.Sym("leaf")
		counter, _ := e.Sym("counter")
		packets := []string{
			"?", "g", "G" + strings.Repeat("00", 40), "p0", "p20", "P0=0100000000000000", fmt.Sprintf("m%x,40", counter), fmt.Sprintf("x%x,40", counter),
			fmt.Sprintf("M%x,4:01020304", counter), fmt.Sprintf("X%x,4:abcd", counter), "Hg1", "Hc-1", "T1", fmt.Sprintf("Z0,%x,4", leaf), fmt.Sprintf("z0,%x,4", leaf),
			fmt.Sprintf("Z2,%x,4", counter), fmt.Sprintf("Z4,%x,8", counter), fmt.Sprintf("z2,%x,4", counter), "vCont?", "vCont;s:1;c", fmt.Sprintf("vCont;r%x,%x:1", leaf, leaf+8), "vCont;C0b", "C0b;10", "s",
			"_M1000,rwx", "_m1000", "qSupported:swbreak+", "QStartNoAckMode", "qHostInfo", "qProcessInfo", fmt.Sprintf("qMemoryRegionInfo:%x", leaf), "qfThreadInfo", "qThreadExtraInfo,1",
			"qXfer:features:read:target.xml:0,100", "qXfer:auxv:read::0,1000", "qXfer:threads:read::0,1000", "qXfer:libraries-svr4:read::0,1000", "QSaveRegisterState", "QRestoreRegisterState:1",
			"qRcmd,6274", "qRcmd,75203078302031303030303030", "qRcmd,7820307831303030302066666666666666", "vFile:open:2f70726f632f73656c662f6d617073,0,0", "vFile:pread:3,1000,0", "vFile:fstat:3", "vFile:close:3", "vFile:setfs:0",
		}
		inLeaf(t, e, func() {
			for range rounds(3000) {
				p := damage(r, packets[r.IntN(len(packets))])
				if strings.HasPrefix(p, "k") || strings.HasPrefix(p, "D") || strings.HasPrefix(p, "vKill") {
					continue
				}
				begin := time.Now()
				s.gone.Store(true) // nobody is there: a watchpoint does not stop
				func() {
					defer func() {
						if x := recover(); x != nil {
							t.Fatalf("%s, %q: %v", lib, p, x)
						}
					}()
					s.answer(p, 5)
				}()
				if d := time.Since(begin); d > 2*time.Second {
					t.Errorf("%s, %q takes %v", lib, p, d)
				}
			}
		})
		s.Close()
	}
}

// Nor does what an agent asks for.
func TestMCPHostile(t *testing.T) {
	r := seeded(t)
	for _, lib := range debuggedLibs {
		e := bootNDK(t, lib, func(c *Config) { c.CallTimeout = 200 * time.Millisecond })
		s, err := e.ServeMCP("127.0.0.1:0")
		if err != nil {
			t.Skip(err)
		}
		values := []any{nil, true, -1.0, 0.0, 1.0, 4096.0, 1e18, 1e300, "", "leaf", "counter", "0x10", "-1", "ffffffffffffffff", "0xfffffffffffffff0", lib, lib + "!leaf+0x4", lib + "+0x100", "$pc", "$sp", ".", "+",
			"string", "hex", "68 ?? 6c", "??", "stack", "heap", "int32", "double", "pointer", "uint8", "bl", "X0", "R0", "PC", "S0", "s:text", "b:00", []any{}, []any{"0x1", "s:a", "b:zz", "null", 5.0}, map[string]any{"a": 1.0}}
		try := func() {
			for range rounds(1500) {
				tool := s.tools[r.IntN(len(s.tools))]
				if tool.run == nil || tool.name == "dump_module" {
					continue // it writes a file where it is told
				}
				a := mcpArgs{}
				for _, p := range tool.params {
					if v := values[r.IntN(len(values))]; r.IntN(5) != 0 {
						if text, ok := v.(string); ok && r.IntN(3) == 0 {
							v = damage(r, text)
						}
						a[p.name] = v
					}
				}
				begin := time.Now()
				func() {
					defer func() {
						if x := recover(); x != nil {
							t.Fatalf("%s, %s %v: %v", lib, tool.name, a, x)
						}
					}()
					_, _, _ = tool.run(a)
				}()
				if d := time.Since(begin); d > 3*time.Second {
					t.Errorf("%s, %s %v takes %v", lib, tool.name, a, d)
				}
			}
		}
		s.paused = true
		s.current, _ = e.Sym("leaf")
		s.current = e.abi.plain(s.current)
		inLeaf(t, e, func() {
			try()
			s.Close() // or it waits for the agent at the breakpoints of before
		})
		s.paused = false // and now calls of functions too
		try()
	}
}

// The functions that Android's libraries of our own ask of the host get whatever the guest
// gives them.
func TestNDKHostile(t *testing.T) {
	r := seeded(t)
	for _, lib := range []string{"media.so", "media-arm32.so"} {
		e := bootNDK(t, lib, nil)
		vm := e.VM()
		drawn := 0
		refs := []uint64{
			uint64(vm.Box(e.NewSurface(20, 10, 1, func(Frame) { drawn++ }))), uint64(vm.Box(dvm.NewKeyEvent(vm, &dvm.KeyEvent{}))),
			uint64(vm.Box(dvm.NewMotionEvent(vm, &dvm.MotionEvent{Pointers: make([]dvm.Pointer, 17)}))), uint64(vm.Box(dvm.NewMotionEvent(vm, &dvm.MotionEvent{History: make([]dvm.MotionSample, 3)}))),
		}
		good := e.Malloc(0x4000)
		names := slices.Sorted(maps.Keys(ndkFuncs))
		for range rounds(20000) {
			name := names[r.IntN(len(names))]
			var args [6]uint64
			for i := range args {
				switch r.IntN(6) {
				case 0:
					args[i] = refs[r.IntN(len(refs))]
				case 1:
					args[i] = good + r.Uint64N(0x4100)
				case 2:
					args[i] = r.Uint64N(40)
				case 3:
					args[i] = r.Uint64()
				case 4:
					args[i] = -r.Uint64N(40)
				}
				if e.abi.ptr == 4 {
					args[i] &= 0xffffffff
				}
			}
			if r.IntN(4) == 0 {
				_ = e.WriteU64(good+r.Uint64N(0x100)*8, args[r.IntN(6)])
			}
			begin := time.Now()
			func() {
				defer func() {
					if x := recover(); x != nil {
						t.Fatalf("%s, %s(%#x): %v\n%s", lib, name, args, x, stack.Stack())
					}
				}()
				ndkFuncs[name](e, func(i int) uint64 {
					if i < len(args) {
						return args[i]
					}
					return 0
				})
			}()
			if d := time.Since(begin); d > time.Second {
				t.Errorf("%s, %s(%#x) takes %v", lib, name, args, d)
			}
		}
	}
}

// A library that was damaged is refused, or loaded for what it says; the emulator goes on.
func TestLoadingHostile(t *testing.T) {
	r := seeded(t)
	for _, lib := range debuggedLibs {
		good, err := os.ReadFile("testdata/" + lib)
		if err != nil {
			t.Fatal(err)
		}
		e := bootNDK(t, lib, func(c *Config) { c.CallTimeout = 200 * time.Millisecond })
		snap, err := e.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		loaded := 0
		for range rounds(200) {
			raw := slices.Clone(good)
			for range 1 + r.IntN(3) {
				at := r.IntN(len(raw) - 8)
				if r.IntN(3) != 0 {
					at = r.IntN(0x240) // the headers
				}
				v := []uint64{0, 1, 0x7fffffff, 0xffffffff, 1 << 40, 1 << 62, 1 << 63, ^uint64(0) - 0xfff, r.Uint64()}[r.IntN(9)]
				if r.IntN(2) == 0 {
					raw[at] = byte(v)
				} else {
					binary.LittleEndian.PutUint64(raw[at&^7:], v)
				}
			}
			begin := time.Now()
			func() {
				defer func() {
					if x := recover(); x != nil {
						t.Fatalf("%s: %v\n%s", lib, x, stack.Stack())
					}
				}()
				if m, err := e.LoadModuleBytes(raw, "damaged.so"); err == nil {
					loaded++
					_ = e.RunInit(m)
					_, _ = e.CallSymbol("outer", 3)
				}
			}()
			if d := time.Since(begin); d > 3*time.Second {
				t.Errorf("%s takes %v", lib, d)
			}
			if err := e.Restore(snap); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := e.CallSymbol("outer", 4); err != nil || got != 52 || loaded == 0 {
			t.Errorf("%s: after %d of them, outer = %d, %v", lib, loaded, got, err)
		}
	}
}
