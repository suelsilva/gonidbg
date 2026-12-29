package emulator

import (
	"fmt"
	"os"
	"testing"
)

// testdata/kernel.so on both kinds of clock: the host's, where the time that
// waits skip does not show, and a pinned one, where it does.
func TestSystemCalls(t *testing.T) {
	for _, abi := range []*abi{arm64ABI, arm32ABI} {
		t.Run(abi.name, func(t *testing.T) { testSystemCalls(t, kernelLibs[abi]) })
	}
}

// The same source for both kinds of code.
var kernelLibs = map[*abi]string{arm64ABI: "testdata/kernel.so", arm32ABI: "testdata/kernel-arm32.so"}

func testSystemCalls(t *testing.T, lib string) {
	for _, epoch := range []int64{0, 1700000000} {
		for _, fn := range []string{"read_blocks", "eventfds", "epoll_modes", "descriptors", "timerfds", "posix_timers", "timer_thread", "signalfds",
			"suspends", "threads", "socketpairs", "files", "directories", "memory", "identity"} {
			if epoch == 0 && (fn == "timerfds" || fn == "signalfds") {
				continue // they measure how long they waited
			}
			t.Run(fmt.Sprintf("%s/epoch=%d", fn, epoch), func(t *testing.T) {
				e := bootWith(t, "interp", func(c *Config) { c.SOPath, c.Epoch = lib, epoch })
				e.kctx.SetSigMask(0) // an application of Android 14 has some blocked
				snap, err := e.Snapshot()
				if err != nil {
					t.Fatal(err)
				}
				for range 2 {
					if got := callInt(t, e, fn); got != 1 {
						t.Fatalf("%s: check %d failed", fn, -got)
					}
					if err := e.Restore(snap); err != nil {
						t.Fatal(err)
					}
				}
				if u := e.UnimplementedSyscalls(); len(u) > 0 {
					t.Errorf("unimplemented system calls: %v", u)
				}
			})
		}
	}
}

func TestPinnedClockMovesInThreads(t *testing.T) {
	e := bootWith(t, "interp", func(c *Config) { c.SOPath, c.Epoch = "testdata/kernel.so", 1700000000 })
	if got := callInt(t, e, "thread_clock"); got < 50 || got > 52 {
		t.Errorf("a thread that slept 50 ms saw %d ms pass", got)
	}
	// But running threads is not waiting.
	e = bootWith(t, "interp", func(c *Config) { c.SOPath, c.Epoch = "testdata/kernel.so", 1700000000 })
	before := e.kctx.Now()
	if got := callInt(t, e, "read_blocks_none"); got != 1 {
		t.Fatalf("thread returned %d", got)
	}
	if now := e.kctx.Now(); now != before {
		t.Errorf("the pinned clock moved by %v while threads ran", now.Sub(before))
	}
}

// A library built for the newest Android runs on the bundled, older libc.
func TestNewerLibcFunctions(t *testing.T) {
	for _, lib := range []string{"testdata/compat.so", "testdata/compat-arm32.so"} {
		t.Run(lib[len("testdata/"):], func(t *testing.T) { testNewerLibcFunctions(t, lib) })
	}
}

func testNewerLibcFunctions(t *testing.T, lib string) {
	e := bootWith(t, "interp", func(c *Config) { c.SOPath, c.Epoch = lib, 1700000000 })
	for fn, want := range map[string]int32{"strings": 1, "system_calls": 1, "waits": 1, "elf_tls": 606} {
		if got := callInt(t, e, fn); got != want {
			t.Errorf("%s = %d, want %d", fn, got, want)
		}
	}
	if hits := e.StubHits(); len(hits) > 0 {
		t.Errorf("called functions nobody provides: %v", hits)
	}
}

// Two libraries with thread-local variables do not share them.
func TestThreadLocalsOfSeveralLibraries(t *testing.T) {
	raw, err := os.ReadFile("testdata/compat.so")
	if err != nil {
		t.Fatal(err)
	}
	e := bootWith(t, "interp", func(c *Config) { c.SOPath = "" })
	var libs []*Module
	for _, name := range []string{"liba.so", "libb.so"} {
		m, err := e.LoadModuleBytes(raw, name)
		if err != nil {
			t.Fatal(err)
		}
		libs = append(libs, m)
	}
	for _, m := range libs {
		fn, _ := m.Sym("elf_tls")
		if r, err := e.CallFunc(fn); err != nil || int32(r) != 606 {
			t.Errorf("%s: %d, %v; want 606", m.Name, int32(r), err)
		}
	}
}
