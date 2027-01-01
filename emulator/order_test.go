package emulator

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/suelsilva/gonidbg/internal/loader"
)

// The libraries of testdata/order share names among them and with Android's.

func onBothKinds(t *testing.T, test func(t *testing.T, dir string)) {
	for _, kind := range []string{"arm64", "arm32"} {
		t.Run(kind, func(t *testing.T) { test(t, "testdata/order/"+kind+"/lib") })
	}
}

func orderEmulator(t *testing.T, so string, cfg Config) *Emulator {
	t.Helper()
	cfg.SOPath = so
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e
}

// Android's libraries do not see the application's, whenever they are loaded.
func TestAndroidsLibrariesKeepToThemselves(t *testing.T) {
	onBothKinds(t, func(t *testing.T, dir string) {
		e := orderEmulator(t, dir+"root.so", Config{})
		for _, lib := range []string{"libcrypto.so", "libssl.so"} {
			if h, err := e.CallSymbol("dlopen", e.WriteCStringAlloc(lib), 2); err != nil || h == 0 {
				t.Fatalf("dlopen(%s) = 0x%x (%v)", lib, h, err)
			}
		}
		crypto, ssl := e.FindModule("libcrypto.so"), e.FindModule("libssl.so")
		want, _ := crypto.Sym("SHA1_Init")
		if got, ok := e.resolver(ssl)(loader.Sym{Name: "SHA1_Init"}, loader.Import); !ok || got != want {
			t.Errorf("libssl uses the SHA1_Init at 0x%x, and libcrypto's is at 0x%x", got, want)
		}
		for name, ref := range map[string]loader.Ref{"SHA1_Init": loader.Defined, "nobody_has_it": loader.WeakImport} {
			if got, ok := e.resolver(crypto)(loader.Sym{Name: name}, ref); ok {
				t.Errorf("libcrypto was given another %s, at 0x%x", name, got)
			}
		}
		root := e.MainModule()
		own, _ := root.Sym("shared")
		if got, ok := e.resolver(root)(loader.Sym{Name: "shared"}, loader.CopySource); !ok || got == own || e.ModuleAt(got) != e.FindModule("libfirst.so") {
			t.Errorf("a COPY relocation of root's would take the variable at 0x%x", got)
		}
	})
}

// What is done in Go stands for the functions of liblog even if it is loaded as the
// application's own library.
func TestLiblogLoadedByPath(t *testing.T) {
	var log []string
	e := orderEmulator(t, "", Config{Logcat: func(_ int, tag, msg string) { log = append(log, tag+": "+msg) }})
	m, err := e.LoadLibrary("../assets/android/sdk23/lib64/liblog.so")
	if err != nil {
		t.Fatal(err)
	}
	addr, _ := m.Sym("__android_log_write")
	if _, err := e.CallFunc(addr, 4, e.WriteCStringAlloc("a"), e.WriteCStringAlloc("b")); err != nil || !slices.Equal(log, []string{"a: b"}) {
		t.Errorf("logged %q (%v)", log, err)
	}
}

func wantCalls(t *testing.T, e *Emulator, m *Module, want map[string]int32) {
	t.Helper()
	for name, v := range want {
		addr, ok := m.Sym(name)
		if !ok {
			t.Errorf("%s: %s does not have it", name, m.Name)
		} else if got, err := e.CallFunc(addr); err != nil || int32(got) != v {
			t.Errorf("%s: got %d (%v), want %d", name, int32(got), err, v)
		}
	}
}

func TestSymbolsAreSearchedInAndroidsOrder(t *testing.T) {
	onBothKinds(t, func(t *testing.T, dir string) {
		var log []string
		e := orderEmulator(t, dir+"root.so", Config{Logcat: func(_ int, tag, msg string) { log = append(log, tag+": "+msg) }})
		root := e.MainModule()
		wantCalls(t, e, root, map[string]int32{
			"from_first":             4201, // a dependency before libc
			"from_libc":              7,    // libc before a dependency's dependency
			"from_who":               1,    // the first of two dependencies
			"first_uses_mine":        100,  // the library loaded before those it needs, although they have it
			"first_uses_my_variable": 100,
			"second_uses_its_own":    102, // -Bsymbolic
			"first_uses_libc":        7,   // from the library that was loaded, not from the one that asks
			"auxval":                 777, // a dependency before a function done in Go
		})

		var names []string
		for _, m := range breadthFirst(root) {
			names = append(names, m.Name)
		}
		if want := []string{"libroot.so", "libfirst.so", "libsecond.so", "liblog.so", "libdl.so", "libc.so", "libthird.so"}; !slices.Equal(names, want) {
			t.Errorf("the order is %v", names)
		}
		// Its own, although a library after it has the name too.
		wantCalls(t, e, e.FindModule("libfirst.so"), map[string]int32{"first_calls_who": 1})

		// liblog calls libc's vsnprintf, not the application's.
		if _, err := e.CallFunc(mustSym(t, e, "say")); err != nil || !slices.Equal(log, []string{"order: said 5"}) {
			t.Errorf("logged %q (%v)", log, err)
		}

		str := func(s string) uint64 { return e.WriteCStringAlloc(s) }
		for _, c := range []struct {
			lib, name string
			want      int32
		}{
			{"libfirst.so", "atol", 4203}, // its dependency before libc
			{"libfirst.so", "shared", 101},
			{"libsecond.so", "atoi", 7},
			{"libsecond.so", "getauxval", 777},
			{"libthird.so", "who", 1}, // back around the circle
			{"libroot.so", "atol", 7},
			{"libroot.so", "atoi", 4201},
			{"libroot.so", "maybe", -1},
			{"", "atoi", either[int32](7, 4201)}, // in all that is loaded, or in what came with who asks
			{"", "getauxval", either[int32](0, 777)},
			{"", "only_root", 1},
			{"", "shared", 100},
		} {
			fn, args := "by_handle", []uint64{str(c.lib), str(c.name)}
			if c.lib == "" {
				fn, args = "by_default", args[1:]
			}
			if c.want < 0 {
				if a, ok := e.dlsym(root.Base, c.name); ok {
					t.Errorf("dlsym(%s, %s) found it, at 0x%x", c.lib, c.name, a)
				}
			} else if got, err := e.CallFunc(mustSym(t, e, fn), args...); err != nil || int32(got) != c.want {
				t.Errorf("dlsym(%q, %q)() = %d (%v), want %d", c.lib, c.name, int32(got), err, c.want)
			}
		}

		// RTLD_NEXT, from libfirst: what comes after it in the same order, and never itself.
		for name, want := range map[string]int32{"atoi": 7, "shared": 102, "not_in_first": 103, "only_root": 1, "first_reads": -1, "getauxval": 777} {
			if got, err := e.CallFunc(mustSym(t, e, "first_next"), str(name)); err != nil || int32(got) != want {
				t.Errorf("dlsym(RTLD_NEXT, %s)() = %d (%v), want %d", name, int32(got), err, want)
			}
		}

		// By name, from Go and from Java.
		for name, want := range map[string]int32{"atoi": 7, "shared": 100, "atol": 7, "who": 1} {
			if got, err := e.CallSymbol(name, str("7")); err != nil || int32(got) != want {
				t.Errorf("CallSymbol(%s) = %d (%v), want %d", name, int32(got), err, want)
			}
		}
		if at, _ := e.Sym("__android_log_bswrite"); e.ModuleAt(at) != e.FindModule("liblog.so") {
			t.Errorf("Sym gave another __android_log_bswrite before Android's, at 0x%x", at)
		}
		if got, err := e.CallNativeStatic("com/example/Order", "twice", "()I"); err != nil || got != 100 {
			t.Errorf("the native method gave %d (%v), want the one of the library loaded, 100", got, err)
		}
	})
}

// Loaded by itself, a library is where the search starts, and its own dependency
// comes before libc.
func TestTheSearchStartsAtTheLibraryLoaded(t *testing.T) {
	onBothKinds(t, func(t *testing.T, dir string) {
		e := orderEmulator(t, dir+"first.so", Config{})
		wantCalls(t, e, e.MainModule(), map[string]int32{"first_calls_shared": 101, "first_calls_atol": 4203, "first_reads": 101})

		// Those already linked stay as they are when another library needs them.
		root, err := e.LoadLibrary(dir + "root.so")
		if err != nil {
			t.Fatal(err)
		}
		wantCalls(t, e, root, map[string]int32{"first_uses_mine": 101, "first_uses_libc": 4203, "from_first": 4201, "from_libc": 7, "from_who": 1})
		if n := len(e.Modules()); n != 9 { // libc, libm, libdl, liblog, libcompat and the four of the test
			t.Errorf("%d modules", n)
		}
	})
}

// A dependency that does not link is left out, and nothing stays bound to it.
func TestADependencyThatDoesNotLink(t *testing.T) {
	onBothKinds(t, func(t *testing.T, dir string) {
		e := orderEmulator(t, "", Config{ABI: map[bool]string{true: "armeabi-v7a", false: "arm64-v8a"}[strings.Contains(dir, "arm32")]})
		before := len(e.Modules())
		m, err := e.LoadLibrary(dir + "withbroken.so")
		if err != nil {
			t.Fatal(err)
		}
		wantCalls(t, e, m, map[string]int32{"through_third": 0})
		if e.StubHits()["maybe"] != 1 {
			t.Errorf("maybe should have been a stub: %v", e.StubHits())
		}
		if e.FindModule("libbroken.so") != nil || len(e.Modules()) != before+4 { // withbroken, third, first and libcompat
			t.Errorf("modules: %d, and libbroken is %v", len(e.Modules()), e.FindModule("libbroken.so"))
		}

		// By itself it is an error, and leaves nothing.
		maps := e.formatMaps()
		if _, err := e.LoadLibrary(dir + "broken.so"); err == nil {
			t.Error("libbroken.so loaded")
		}
		if e.formatMaps() != maps || e.FindModule("libbroken.so") != nil {
			t.Error("the library that did not link is still there")
		}
		if _, err := e.ReadU32(e.nextBase - 0x100000 - 0x1000); err == nil {
			t.Error("its memory is still mapped")
		}
	})
}

// Loading and restoring go together: the libraries come and go with their symbols.
func TestRestoreForgetsTheOrder(t *testing.T) {
	onBothKinds(t, func(t *testing.T, dir string) {
		e := orderEmulator(t, "", Config{ABI: map[bool]string{true: "armeabi-v7a", false: "arm64-v8a"}[strings.Contains(dir, "arm32")]})
		snap, err := e.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		for i := range 2 {
			root, err := e.LoadLibrary(dir + "root.so")
			if err != nil {
				t.Fatal(fmt.Errorf("round %d: %w", i, err))
			}
			wantCalls(t, e, root, map[string]int32{"from_first": 4201, "first_uses_mine": 100})
			if err := e.Restore(snap); err != nil {
				t.Fatal(err)
			}
			if _, ok := e.Sym("who"); ok {
				t.Error("a symbol of a library that is gone")
			}
		}
	})
}

// The functions that a library chooses when it is loaded, by what the processor has.
func TestIFuncs(t *testing.T) {
	onBothKinds(t, func(t *testing.T, dir string) {
		for hwcap, pick := range map[uint64]int32{0xff: 1, 1<<30 | 1: 2} {
			e := orderEmulator(t, dir+"chosen.so", Config{Auxv: map[uint64]uint64{atHWCap: hwcap, atHWCap2: 0}})
			chooser := e.FindModule("libchooser.so")
			wantCalls(t, e, e.MainModule(), map[string]int32{"from_outside": pick * 11})
			wantCalls(t, e, chooser, map[string]int32{"direct": pick, "by_table": pick*100 + 10, "inside": 10, "pick": pick, "mistakes": 0})
			if n, err := e.CallSymbol("resolved"); err != nil || n < 2 {
				t.Errorf("%d resolvers were called (%v)", n, err)
			}
			if got, err := e.CallSymbol("pick"); err != nil || int32(got) != pick {
				t.Errorf("by name: %d (%v)", got, err)
			}
			if a, ok := e.dlsym(chooser.Base, "pick"); !ok {
				t.Error("dlsym did not find it")
			} else if got, err := e.CallFunc(a); err != nil || int32(got) != pick {
				t.Errorf("by dlsym: %d (%v)", got, err)
			}
		}

		e := orderEmulator(t, "", Config{ABI: map[bool]string{true: "armeabi-v7a", false: "arm64-v8a"}[strings.Contains(dir, "arm32")]})
		if _, err := e.LoadLibrary(dir + "undecided.so"); err == nil || !strings.Contains(err.Error(), "pick") {
			t.Errorf("a resolver that chooses nothing: %v", err)
		}
	})
}

// Asked for before its library is relocated, as happens when a dependency uses what
// the library that needs it has, a function is chosen then.
func TestIFuncBeforeItsLibrary(t *testing.T) {
	e := orderEmulator(t, "", Config{Auxv: map[uint64]uint64{atHWCap: 0xff, atHWCap2: 0}})
	m, err := e.parseModule("testdata/order/arm64/libchooser.so", "libchooser.so", false)
	if err != nil {
		t.Fatal(err)
	}
	g := &linkGroup{}
	if err := e.place(g, m, false); err != nil {
		t.Fatal(err)
	}
	if err := m.Img.Map(e.be, m.Base); err != nil {
		t.Fatal(err)
	}
	a, ok := e.symOf(m, "pick")
	if !ok || len(m.Img.IFuncs) != 0 || e.ifuncErr != nil {
		t.Fatalf("0x%x, %v, still to be chosen: %v, %v", a, ok, m.Img.IFuncs, e.ifuncErr)
	}
	if got, err := e.CallFunc(a); err != nil || got != 1 {
		t.Errorf("the function chosen gives %d (%v)", got, err)
	}
}
