package emulator

import (
	"slices"
	"strings"
	"testing"
)

var processLibs = []string{"processes.so", "processes-arm32.so"}

// What processes do and see of each other, against what Linux prints
// (testdata/processes.c).
func TestProcessesAsLinux(t *testing.T) {
	for _, lib := range processLibs {
		asLinux(t, lib, "processes", func(c *Config) { c.Network = &Network{} })
	}
}

// A process goes on by itself while the first waits, and with it to a snapshot and back.
func TestProcessesAndSnapshots(t *testing.T) {
	for _, lib := range processLibs {
		e := bootNDK(t, lib, nil)
		call := func(name string, want func(int32) bool) int32 {
			t.Helper()
			got := callInt(t, e, name)
			if !want(got) {
				t.Errorf("%s: %s = %d", lib, name, got)
			}
			return got
		}
		is := func(n int32) func(int32) bool { return func(got int32) bool { return got == n } }
		more := func(n int32) func(int32) bool { return func(got int32) bool { return got > n } }
		before, err := e.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		call("watch", is(1))
		n := call("counted", more(5))
		during, err := e.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		m := call("counted", more(n))
		for range 3 {
			if err := e.Restore(during); err != nil {
				t.Fatal(err)
			}
			if again := call("counted", more(n)); again > m+2 {
				t.Errorf("%s: it counts from %d after going back: %d", lib, m, again)
			}
			call("finish", is(50))
			if left := len(e.processes) + len(e.fibers); left != 0 {
				t.Errorf("%s: %d are left", lib, left)
			}
			call("finish", is(-10)) // there is none now
			if err := e.Restore(before); err != nil {
				t.Fatal(err)
			}
			if left := len(e.processes) + len(e.fibers); left != 0 {
				t.Errorf("%s: %d were there before", lib, left)
			}
			call("watch", is(1))
			call("finish", more(49))
		}
		// Two that come from the same one do not share what is of each.
		if err := e.Restore(during); err != nil {
			t.Fatal(err)
		}
		call("counted", more(n))
		e.Close()
	}
}

// What a program does comes from Config.Exec; without it there is none.
func TestExec(t *testing.T) {
	for _, lib := range processLibs {
		var asked []Command
		e := bootNDK(t, lib, func(c *Config) {
			c.Exec = func(cmd *Command) bool {
				asked = append(asked, *cmd)
				if cmd.Path != "/system/bin/sh" {
					return false
				}
				switch cmd.Args[len(cmd.Args)-1] {
				case "id":
					cmd.Stdout = []byte("uid=10000\nand more\n")
				case "fails":
					cmd.Stdout, cmd.Status = []byte("oh"), 3
				default:
					cmd.Stdout = []byte(strings.Join(cmd.Args, ","))
				}
				return true
			}
		})
		for _, c := range [][2]string{{"id", "[uid=10000\n][and more\n] 0"}, {"fails", "[oh] 300"}} {
			if got := callText(t, e, "command", c[0]); got != c[1] {
				t.Errorf("%s: %s: %q, want %q", lib, c[0], got, c[1])
			}
		}
		if len(asked) != 2 || asked[0].Args[0] != "sh" || asked[0].Args[1] != "-c" || !slices.ContainsFunc(asked[0].Env, func(v string) bool { return strings.HasPrefix(v, "PATH=") }) || asked[0].Dir != "/" {
			t.Errorf("%s: asked %+v", lib, asked)
		}
		if got := callInt(t, e, "run_system", e.WriteCStringAlloc("fails")); got != 0x300 {
			t.Errorf("%s: system: %#x", lib, got)
		}
		if got := callText(t, e, "spawn", "/system/bin/sh", "/data/local/tmp/out"); got != "0 exit 0 name,one,two words; 0 exit 127 0 exit 127 0 exit 127" {
			t.Errorf("%s: posix_spawn: %s", lib, got)
		}
		if len(asked) < 4 || asked[3].Dir != map[bool]string{true: "/", false: "/system"}[defaultAPI == 34] { // the libc of 14 has no posix_spawn_file_actions_addchdir_np
			t.Errorf("%s: posix_spawn: %+v", lib, asked[3:])
		}

		if got := callInt(t, e, "closes"); got != 19 {
			t.Errorf("%s: what goes to a closed descriptor, and to an open one: %d", lib, got)
		}

		e = bootNDK(t, lib, nil)
		if got := callInt(t, e, "run_system", e.WriteCStringAlloc("id")); got != 127<<8 {
			t.Errorf("%s: system without programs: %#x", lib, got)
		}
		if got := callText(t, e, "command", "id"); got != " 7f00" {
			t.Errorf("%s: popen without programs: %q", lib, got)
		}
	}
}

// Only the first process can go back to where it was called from.
func TestForkThatReturns(t *testing.T) {
	for _, lib := range processLibs {
		if got := callInt(t, bootNDK(t, lib, nil), "comes_back"); got != 0 {
			t.Errorf("%s: %d", lib, got)
		}
	}
}

// There cannot be any number of them, and the page that only a child has goes back with a
// snapshot as well.
func TestManyProcessesAndTheirMemory(t *testing.T) {
	for _, lib := range processLibs {
		e := bootNDK(t, lib, nil)
		if n := callInt(t, e, "distinct"); n != 1 {
			t.Errorf("%s: two processes have the same id", lib)
		}
		if n := callInt(t, e, "same_handles"); n != 11 {
			t.Errorf("%s: threads of two processes: %d", lib, n)
		}
		if n := callInt(t, e, "swarm", 150); n < 50 || n > 64 {
			t.Errorf("%s: %d processes", lib, n)
		}
		if n := callInt(t, e, "tls_of_clone"); n != 9 {
			t.Errorf("%s: CLONE_SETTLS: %d", lib, n)
		}
		callInt(t, e, "alone")
		callInt(t, e, "rest", 30)
		s, err := e.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			callInt(t, e, "rest", 300)
			if err := e.Restore(s); err != nil {
				t.Fatal(err)
			}
			if n := callInt(t, e, "alone_ends"); n < 10 || n > 100 {
				t.Errorf("%s: it had counted to %d", lib, n)
			}
			if err := e.Restore(s); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// What a child loads is not there for its parent, which can load it too.
func TestLibrariesOfAChild(t *testing.T) {
	for _, lib := range processLibs {
		if got := callText(t, bootNDK(t, lib, nil), "loads", "libz.so", "crc32"); got != "exit 1 0 1 1" {
			t.Errorf("%s: %s", lib, got)
		}
	}
}

// A thread that waits for a file goes on waiting for it after a snapshot, any number of
// times.
func TestWaitingThreadsAndSnapshots(t *testing.T) {
	for _, lib := range processLibs {
		e := bootNDK(t, lib, nil)
		callInt(t, e, "reader_starts")
		s, err := e.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		for n := range uint64(3) {
			if got := callInt(t, e, "reader_gets", n+5); got != int32(n+5) {
				t.Errorf("%s: it got %d, want %d", lib, got, n+5)
			}
			if err := e.Restore(s); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// A child that is in a handler of signals can leave it after a snapshot too.
func TestProcessInAHandlerAndSnapshots(t *testing.T) {
	for _, lib := range processLibs {
		e := bootNDK(t, lib, nil)
		callInt(t, e, "in_handler")
		s, err := e.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		for range 3 {
			if got := callInt(t, e, "leaves_handler"); got != 33 {
				t.Errorf("%s: %d", lib, got)
			}
			if err := e.Restore(s); err != nil {
				t.Fatal(err)
			}
		}
		s.Free()
	}
}
