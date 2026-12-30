package emulator

import (
	"syscall"
	"testing"
)

var sharingLibs = []string{"sharing.so", "sharing-arm32.so"}

// Descriptors through sockets, locks, filters of system calls, options and limits, against
// what Linux prints (testdata/sharing.c).
func TestSharing(t *testing.T) {
	for _, lib := range sharingLibs {
		asLinux(t, lib, "sharing", func(c *Config) { c.Network = &Network{} })

		e := bootNDK(t, lib, nil)
		callText(t, e, "sharing", "/data/local/tmp")
		want := "strict signal 9 yes exit 4\n" // what Linux prints
		if e.kctx.Sandboxed {
			want = "strict exit 0 no exit 4\n"
		}
		if got := callText(t, e, "strict_mode"); got != want {
			t.Errorf("%s: %q, want %q", lib, got, want)
		}
	}
}

// What is on its way, and who holds what, is as it was when a snapshot is restored.
func TestSharingSnapshot(t *testing.T) {
	for _, lib := range sharingLibs {
		e := bootNDK(t, lib, func(c *Config) { c.Network = &Network{} })
		call := func(name string, args ...uint64) int {
			t.Helper()
			r, err := e.CallSymbol(name, args...)
			if err != nil {
				t.Fatal(err)
			}
			return int(int32(r))
		}
		if r := call("hold", e.WriteCStringAlloc("/data/local/tmp")); r != 0 {
			t.Fatalf("%s: hold gives %d", lib, r)
		}
		s, err := e.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		for range 3 {
			if c := call("taken"); c != 'k' {
				t.Errorf("%s: the file that came says %d", lib, c)
			}
			if c := call("taken"); c != -1 {
				t.Errorf("%s: it came twice", lib)
			}
			if r := call("locked"); r != int(syscall.EAGAIN) {
				t.Errorf("%s: locked is %d", lib, r)
			}
			call("let_go")
			if r := call("locked"); r != 0 {
				t.Errorf("%s: after it let go it is %d", lib, r)
			}
			if err := e.Restore(s); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestOldCallsOfARM(t *testing.T) {
	e := bootNDK(t, "sharing-arm32.so", nil)
	r, err := e.CallSymbol("old_calls", e.WriteCStringAlloc("/data/local/tmp"))
	if err != nil || int32(r) != 0 {
		t.Errorf("%#x, %v", r, err)
	}
}
