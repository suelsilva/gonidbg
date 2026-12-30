package emulator

import (
	"strings"
	"testing"
)

var tracingLibs = []string{"tracing.so", "tracing-arm32.so"}

// ptrace between processes and threads, against what Linux prints
// (testdata/tracing.c).
func TestTracingAsLinux(t *testing.T) {
	for _, lib := range tracingLibs {
		asLinux(t, lib, "tracing", nil)
	}
}

// Hardware breakpoints and watchpoints, the registers for floating point, and a call that
// the tracer has not made. There is no Linux to compare with: this is what
// arch/arm64/kernel/ptrace.c says.
func TestTracingHardware(t *testing.T) {
	const want = "0 264 6 4 set 0 0 bad -22 -22 -22 many -28 -22; stop 5 code 4 function stop 5 code 4 function stop 5 code 4 data before 0 stop 5 code 4 data before 5 exit 3\n" +
		"0 528 1.5 tls 0 1 unknown -22 exit 30\nhalf 0 kept 1 1e15 stop 5 1 1 stop 5 200000001 signal 9\ncall 0 is 1 still 1 exit 33"
	if got := callText(t, bootNDK(t, "tracing.so", nil), "hardware"); got != want {
		t.Errorf("%s\nwant\n%s", got, want)
	}
}

// A child that guards its parent goes on doing so from one call to the next, and through
// snapshots.
func TestTracingAndSnapshots(t *testing.T) {
	for _, lib := range tracingLibs {
		e := bootNDK(t, lib, nil)
		call := func(name string, want int32) {
			t.Helper()
			if got := callInt(t, e, name); got != want {
				t.Errorf("%s: %s = %d, want %d", lib, name, got, want)
			}
		}
		snap := func() *Snapshot {
			t.Helper()
			s, err := e.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			return s
		}
		before := snap()
		call("guard_starts", 0)
		call("guarded", 11)
		during := snap()
		for range 2 {
			call("guarded", 22)
			call("guard_ends", 32) // nobody tells the guard of the last
			if err := e.Restore(during); err != nil {
				t.Fatal(err)
			}
		}
		if err := e.Restore(before); err != nil {
			t.Fatal(err)
		}
		call("trace_me", -1) // only the first time
		if err := e.Restore(before); err != nil {
			t.Fatal(err)
		}
		call("trace_me", -1)
	}
}

// The first process can be traced while nobody calls it.
func TestTracingWhileAway(t *testing.T) {
	for _, lib := range tracingLibs {
		e := bootNDK(t, lib, nil)
		callInt(t, e, "late_guard")
		if _, err := e.RunThreads(); err != nil {
			t.Fatal(err)
		}
		at, _ := e.Sym("late_board")
		board, _ := e.ReadPointer(at)
		if done, err := e.ReadU32(board + 5*4); err != nil || done != 1 { // before the first is called
			t.Errorf("%s: %d, %v", lib, done, err)
		}
		if got := callText(t, e, "late_seen"); got != "0 19 1234 1 0 tracer 1" {
			t.Errorf("%s: %s", lib, got)
		}
	}
}

// Those that the emulator services by itself, and not the kernel package, are in Strace too:
// they are what a library that looks for a debugger does.
func TestStraceOfProcesses(t *testing.T) {
	for _, lib := range []string{"processes.so", "processes-arm32.so"} {
		var out strings.Builder
		e := bootNDK(t, lib, func(c *Config) { c.Strace = &out })
		number := uint64(117)
		if e.abi.ptr == 4 {
			number = 26
		}
		if ret, err := e.CallSymbol("syscall", number, 0, 0, 0, 0); err != nil || ret != 0 {
			t.Fatalf("%s: %#x, %v", lib, ret, err)
		}
		if _, err := e.CallSymbol("syscall", number, 0, 0, 0, 0); err != nil { // it is traced already
			t.Fatal(err)
		}
		if _, err := e.CallSymbol("watch"); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"[strace] ptrace(0x0, 0x0, 0x0) = 0\n", "[strace] ptrace(0x0, 0x0, 0x0) = -1 (-EPERM)", "[strace] clone(0x"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%s: no %q in\n%s", lib, want, out.String()[max(0, out.Len()-900):])
			}
		}
	}
}
