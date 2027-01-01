package emulator

import (
	"fmt"
	"strings"
	"testing"

	"github.com/suelsilva/gonidbg/internal/emu"
)

// A process reads and writes its own memory by /proc/self/mem, also where it may not
// write, but not where there is nothing.
func TestOwnMemory(t *testing.T) {
	for _, kind := range []*abi{arm64ABI, arm32ABI} {
		for _, api := range []int{23, 34, 35, 36} {
			t.Run(fmt.Sprintf("%s/%d", kind.name, api), func(t *testing.T) {
				cfg := Config{API: 23, AssetRoot: "../assets", ABI: kind.name}
				if api != 23 {
					cfg = newer(api, kind)
				}
				e := orderEmulator(t, "", cfg)
				read := func(at uint64) string { s, _ := e.ReadCString(at); return s }
				call := func(name string, args ...uint64) int32 {
					at, ok := e.Sym(name)
					if !ok {
						t.Fatal("no", name)
					}
					v, err := e.CallFunc(at, args...)
					if err != nil {
						t.Fatal(name, err)
					}
					return int32(v)
				}
				offset := func(args []uint64, at uint64) []uint64 { // in 32 bits, 64 of them begin at an even register
					if kind.ptr == 4 {
						return append(args, 0, at, 0)
					}
					return append(args, at)
				}
				fd := uint64(call("open", e.WriteCStringAlloc("/proc/self/mem"), 2))
				text, buf := e.WriteCStringAlloc("what is there"), e.Malloc(64)
				if n := call("pread64", offset([]uint64{fd, buf, 13}, text)...); n != 13 || read(buf) != "what is there" {
					t.Errorf("pread gives %d %q", n, read(buf))
				}
				page := e.Alloc(4096, ProtRead)
				if n := call("pwrite64", offset([]uint64{fd, text, 4}, page)...); n != 4 || read(page) != "what" {
					t.Errorf("pwrite on a page to read gives %d %q", n, read(page))
				}
				if n := call("pread64", offset([]uint64{fd, buf, 4}, 16)...); n != -1 {
					t.Errorf("at an address with nothing it gives %d", n)
				}
			})
		}
	}
}

// Once a library is linked, what the linker filled in is no longer to be written.
func TestRelroIsReadOnly(t *testing.T) {
	cfg := Config{SOPath: "testdata/system.so", AssetRoot: "../assets"}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	checked := 0
	for _, m := range e.modules {
		lo, hi := m.Base+m.Img.RelroAddr&^0xfff, m.Base+m.Img.RelroEnd&^0xfff
		if hi <= lo {
			continue
		}
		checked++
		for line := range strings.Lines(e.formatMaps()) {
			var from, to uint64
			var prot string
			if fmt.Sscanf(line, "%x-%x %s", &from, &to, &prot); from <= lo && lo < to && prot != "r--p" {
				t.Errorf("%s: %s", m.Img.Path, line)
			}
		}
	}
	if checked < 3 {
		t.Error("only", checked, "libraries")
	}
}

// In Android 14 a library that asks everywhere for a symbol is told of its own and of
// those loaded with it, in their order, and not of another that the application loaded.
func TestLookingEverywhere(t *testing.T) {
	onBothKinds(t, func(t *testing.T, dir string) {
		kind, other := arm64ABI, "testdata/system.so"
		if strings.Contains(dir, "arm32") {
			kind, other = arm32ABI, "testdata/system-arm32.so"
		}
		for _, target := range []int{34, 22} {
			e := orderEmulator(t, dir+"root.so", android14(kind))
			e.VM().App().TargetSDK = int32(target)
			root := e.MainModule()
			ask := func(name string) int32 {
				v, err := e.CallFunc(mustSym(t, e, "by_default"), e.WriteCStringAlloc(name))
				if err != nil {
					t.Fatal(name, err)
				}
				return int32(v)
			}
			for name, want := range map[string]int32{"atoi": 4201, "getauxval": 777, "only_root": 1, "shared": 100} {
				if got := ask(name); got != want {
					t.Errorf("%s: %d, want %d", name, got, want)
				}
			}
			m, err := e.LoadLibrary(other)
			if err != nil {
				t.Fatal(err)
			}
			found := func(name string) bool { a, _ := e.librarySym(root, 0, name); return a != 0 }
			if got := found("probe"); got != (target == 22) {
				t.Errorf("for version %d, what another library has: %v", target, got)
			}
			if !found("getpid") {
				t.Error("libc's symbols are not found")
			}
			if h, err := e.CallSymbol("dlopen", e.WriteCStringAlloc("libssl.so"), 2); err != nil || e.FindModule("libssl.so") == nil {
				t.Fatal(h, err)
			}
			if found("SSL_new") {
				t.Error("a private library's symbols are")
			}
			m.global = true
			if !found("probe") {
				t.Error("one opened for all is not found")
			}
		}
	})
}

// What dlopen tells a library of the application, besides what testdata/system.txt has.
func TestOpeningForAnApplication(t *testing.T) {
	onBothKinds(t, func(t *testing.T, dir string) {
		kind := arm64ABI
		if strings.Contains(dir, "arm32") {
			kind = arm32ABI
		}
		e := orderEmulator(t, dir+"root.so", android14(kind))
		root, before := e.MainModule(), len(e.modules)
		const lib = "libwithbroken.so"
		if h, why := e.libraryOpen(root, lib, 2|4); h != 0 || why != `dlopen failed: library "`+lib+`" not found` || len(e.modules) != before {
			t.Errorf("only asked, it was opened: %#x %q", h, why)
		}
		if h, why := e.libraryOpen(root, lib, 2); h == 0 || why != "" || e.FindModule(lib) == nil {
			t.Errorf("one of the application's: %#x %q", h, why)
		}
		e.AddFile("/data/local/tmp/text.so", []byte("text"))
		if h, why := e.libraryOpen(root, "/data/local/tmp/text.so", 2); h != 0 || why != `dlopen failed: "/data/local/tmp/text.so" has bad ELF magic: 74657874` {
			t.Errorf("a text: %#x %q", h, why)
		}
		for _, m := range []*Module{root, e.FindModule("libc.so")} {
			if err := e.be.RegWrite(emu.RegLR, m.Base+m.Img.Exports["atoi"]); err != nil {
				t.Fatal(err)
			}
			if held := e.restricted(e.be) != nil; held == m.sysLib {
				t.Errorf("%s is held to a namespace: %v", m.Name, held)
			}
		}
	})
}
