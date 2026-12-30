package emulator

import "testing"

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
