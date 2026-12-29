package emulator

import (
	"crypto/sha256"
	"slices"
	"strings"
	"testing"
)

// boot32 starts a process of 32-bit code, with a library or, for "", without any.
func boot32(t *testing.T, so string, mod func(*Config)) *Emulator {
	t.Helper()
	return bootWith(t, "", func(c *Config) {
		c.SOPath, c.ABI, c.Epoch = so, "armeabi-v7a", 1700000000
		if mod != nil {
			mod(c)
		}
	})
}

func TestARM32(t *testing.T) {
	for _, lib := range []string{"testdata/arm32-arm.so", "testdata/arm32-thumb.so"} {
		t.Run(strings.TrimSuffix(lib[len("testdata/arm32-"):], ".so"), func(t *testing.T) {
			e := boot32(t, lib, nil)
			for _, fn := range []string{"constructors", "kernel_helpers", "thread_locals", "threads", "exceptions", "linker", "device", "system_calls", "old_calls"} {
				for range 2 { // nothing is left behind
					if got := callInt(t, e, fn); got != 1 {
						t.Errorf("%s: check %d failed", fn, -got)
					}
				}
			}
			if u := e.UnimplementedSyscalls(); len(u) != 0 {
				t.Errorf("unimplemented system calls: %v", u)
			}
			if h := e.StubHits(); len(h) != 0 {
				t.Errorf("functions that are not there: %v", h)
			}
			at, _ := e.Sym("device")
			if got := e.NearestSym(at &^ 1); !strings.HasSuffix(got, "!device+0x0") {
				t.Errorf("device is at %s", got)
			}
			// mixed(a, int64 b, c, d, int64 e, char f): b goes in R2 and R3, and e
			// on the stack, after c and d, where it needs no gap.
			minusTwo := ^uint64(1) & 0xffffffff
			if got, err := e.CallSymbol("mixed", 1, 0, minusTwo, 0xffffffff, 3, 4, 5, 0, 6); err != nil || uint32(got) != 83456 {
				t.Errorf("mixed = %d, %v", int32(got), err)
			}
		})
	}
}

// The libraries of the system are the real ones: their results are known.
func TestARM32SystemLibraries(t *testing.T) {
	e := boot32(t, "", nil)
	for _, name := range []string{"libz.so", "libcrypto.so", "libssl.so", "liblog.so", "libcpp.so"} {
		if _, err := e.LoadLibrary("../assets/android/sdk23/lib/" + name); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []int{0, 1, 55, 56, 63, 64, 65, 1000, 100000} {
		data := make([]byte, n)
		for i := range data {
			data[i] = byte(i*7 + i>>8)
		}
		in, out := e.WriteScratch(data), e.Malloc(32)
		if _, err := e.CallSymbol("SHA256", in, uint64(n), out); err != nil {
			t.Fatal(err)
		}
		got, _ := e.ReadBytes(out, 32)
		if want := sha256.Sum256(data); string(got) != string(want[:]) {
			t.Errorf("SHA-256 of %d bytes = %x, want %x", n, got, want)
		}
	}
	in := e.WriteScratch([]byte("123456789"))
	if got, err := e.CallSymbol("crc32", 0, in, 9); err != nil || got != 0xcbf43926 {
		t.Errorf("crc32 = %#x, %v", got, err)
	}
	if u := e.UnimplementedSyscalls(); len(u) != 0 {
		t.Errorf("unimplemented system calls: %v", u)
	}
}

func TestARM32Selection(t *testing.T) {
	// The library decides, unless the configuration does.
	e := bootWith(t, "", func(c *Config) { c.SOPath = "testdata/arm32-thumb.so" })
	if e.PointerSize() != 4 || e.Engine() != "interp" {
		t.Errorf("pointers of %d bytes on %s", e.PointerSize(), e.Engine())
	}
	for name, tc := range map[string]struct {
		mod  func(*Config)
		want string
	}{
		"64-bit library in a 32-bit process": {func(c *Config) { c.ABI = "armeabi-v7a" }, "EM_AARCH64, in a process that runs armeabi-v7a"},
		"32-bit library in a 64-bit process": {func(c *Config) { c.ABI, c.SOPath = "arm64-v8a", "testdata/arm32-arm.so" }, "EM_ARM, in a process that runs arm64-v8a"},
		"unknown ABI":                        {func(c *Config) { c.ABI = "x86" }, `unknown ABI "x86"`},
		"another engine":                     {func(c *Config) { c.ABI, c.Engine = "armeabi-v7a", "unicorn" }, "only interp does"},
	} {
		cfg := Config{SOPath: "../examples/native/native.so", AssetRoot: "../assets"}
		tc.mod(&cfg)
		if e, err := New(cfg); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
			if e != nil {
				_ = e.Close()
			}
		}
	}
}

// What is for later stages says so, instead of giving wrong results.
func TestARM32NotYet(t *testing.T) {
	e := boot32(t, "testdata/arm32-thumb.so", nil)
	_, disasm := e.Disasm(e.MainModule().Base, 1)
	_, debugger := e.NewDebugger()
	_, insns := e.Trace(e.MainModule().Base, e.MainModule().Base+4)
	_, trace := e.TraceWith(new(strings.Builder), TraceConfig{})
	for name, err := range map[string]error{"Disasm": disasm, "NewDebugger": debugger, "TraceWith": trace, "Trace": insns} {
		if err == nil || !strings.Contains(err.Error(), errNot32.Error()) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Functions can be replaced and put back in both kinds of code.
func TestARM32Replace(t *testing.T) {
	for _, lib := range []string{"testdata/arm32-arm.so", "testdata/arm32-thumb.so"} {
		e := boot32(t, lib, nil)
		if err := e.ReplaceSymbol("device", func(h *Hook) uint64 { return 1234 }); err != nil {
			t.Fatal(err)
		}
		if got := callInt(t, e, "device"); got != 1234 {
			t.Errorf("%s: replaced = %d", lib, got)
		}
		if err := e.UnreplaceSymbol("device"); err != nil {
			t.Fatal(err)
		}
		if got := callInt(t, e, "device"); got != 1 {
			t.Errorf("%s: put back = %d", lib, got)
		}
		// strlen, which the library calls through its PLT.
		if err := e.ReplaceSymbol("getenv", func(h *Hook) uint64 { return 0 }); err != nil {
			t.Fatal(err)
		}
		if got := callInt(t, e, "device"); got != -5 {
			t.Errorf("%s: without getenv = %d", lib, got)
		}
	}
}

// A snapshot rewinds a 32-bit process as it does a 64-bit one.
func TestARM32Snapshot(t *testing.T) {
	e := boot32(t, "testdata/arm32-thumb.so", nil)
	s, err := e.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		for _, fn := range []string{"system_calls", "thread_locals", "exceptions"} {
			if got := callInt(t, e, fn); got != 1 {
				t.Errorf("%s: check %d failed", fn, -got)
			}
		}
		if err := e.Restore(s); err != nil {
			t.Fatal(err)
		}
	}
}

// Addresses run out at 4 GiB, and what does not fit is refused.
func TestARM32AddressSpace(t *testing.T) {
	e := boot32(t, "", nil)
	var last uint64
	for range 64 {
		a := e.Malloc(256 << 20)
		if a == 0 {
			break
		}
		if last = a; a+256<<20 > kuserPage {
			t.Fatalf("allocated %#x", a)
		}
	}
	if last == 0 || e.Malloc(256<<20) != 0 {
		t.Errorf("no end: the last one is at %#x", last)
	}
	if a := e.Malloc(4096); a == 0 || a+4096 > kuserPage {
		t.Errorf("a page more: %#x", a)
	}
}

// A hook sees the arguments of a function, those on the stack too, and can change them.
func TestARM32Hooks(t *testing.T) {
	for _, lib := range []string{"testdata/arm32-arm.so", "testdata/arm32-thumb.so"} {
		e := boot32(t, lib, nil)
		call := func() int32 { // see TestARM32
			return callInt(t, e, "mixed", 1, 0, 0xfffffffe, 0xffffffff, 3, 4, 5, 0, 6)
		}
		var saw []uint64
		remove, err := e.HookSymbol("mixed", func(h *Hook) {
			saw = nil
			for i := range 8 {
				saw = append(saw, h.Arg(i))
			}
			h.SetArg(0, 2)
			h.SetArg(4, 7)
		})
		if err != nil {
			t.Fatal(err)
		}
		plain := int32(83456)
		if got := call(); got != 187456 {
			t.Errorf("%s: with a = 2 and c = 7 = %d", lib, got)
		}
		if want := []uint64{1, 0, 0xfffffffe, 0xffffffff, 3, 4, 5, 0}; !slices.Equal(saw, want) {
			t.Errorf("%s: the hook saw %#x, want %#x", lib, saw, want)
		}
		remove()
		saw = nil
		if got := call(); got != plain || saw != nil {
			t.Errorf("%s: without the hook = %d, seen %v", lib, got, saw)
		}
		at, _ := e.Sym("mixed")
		steps := 0
		remove, err = e.HookRange(at, at&^1+2, func(*Hook, uint64) { steps++ })
		if err != nil {
			t.Fatal(err)
		}
		if call(); steps != 1 {
			t.Errorf("%s: HookRange over one instruction ran %d times", lib, steps)
		}
		remove()
	}
}
