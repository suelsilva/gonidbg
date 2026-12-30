package emulator

import (
	"os"
	"strings"
	"testing"
)

// What two mappings of a file, and read and write, see of each other, against what Linux
// prints (testdata/mappings.c).
func TestMappingsAsLinux(t *testing.T) {
	want, err := os.ReadFile("testdata/mappings.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, lib := range []string{"mappings.so", "mappings-arm32.so"} {
		got := strings.Split(ndkText(t, bootNDK(t, lib, nil), "mappings"), "\n")
		for i, line := range strings.Split(string(want), "\n") {
			if i >= len(got) {
				got = append(got, "nothing")
			}
			if got[i] != line {
				t.Errorf("%s, line %d: %q, want %q", lib, i+1, got[i], line)
			}
		}
	}
}

// A page at two addresses is still that after going back to a snapshot, whatever was done
// to it or to its mappings in between, and the code decoded from it is the right one.
func TestSharedPagesAndSnapshots(t *testing.T) {
	for _, lib := range []string{"mappings.so", "mappings-arm32.so"} {
		e := bootNDK(t, lib, nil)
		call := func(name string, want int32, args ...uint64) {
			t.Helper()
			if got := callInt(t, e, name, args...); got != want {
				t.Errorf("%s: %s%v = %d, want %d", lib, name, args, got, want)
			}
		}
		before, err := e.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		call("two_views", 5)
		during, err := e.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		restore := func(s *Snapshot) {
			t.Helper()
			if err := e.Restore(s); err != nil {
				t.Fatal(err)
			}
		}
		for round := range 3 {
			call("change", 40, 40)
			restore(during)
			call("same", 5)
			call("change", 41, 41)
			call("drop", 0)
			restore(during) // with one of the two gone
			call("same", 5)
			call("change", 42, 42)
			call("same", 42)
			restore(before) // from before there was a page
			call("two_views", 5)
			call("change", int32(50+round), uint64(50+round))
			restore(during)
			call("same", 5)
		}
	}
}

// The bytes of a file that was mapped are in the snapshot as well.
func TestMappedFilesAndSnapshots(t *testing.T) {
	for _, lib := range []string{"mappings.so", "mappings-arm32.so"} {
		e := bootNDK(t, lib, nil)
		if got := callInt(t, e, "region"); got != 'r' {
			t.Errorf("%s: ashmem mapped again has %d", lib, got)
		}
		callInt(t, e, "poke", 1)
		snap, err := e.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		for round := range 2 {
			if got := callInt(t, e, "peek"); got != 1 {
				t.Errorf("%s, round %d: %d", lib, round, got)
			}
			callInt(t, e, "poke", 2)
			if got := callInt(t, e, "peek"); got != 2 {
				t.Errorf("%s, round %d: %d after writing 2", lib, round, got)
			}
			if err := e.Restore(snap); err != nil {
				t.Fatal(err)
			}
		}
		callInt(t, e, "hold")
		if got := callInt(t, e, "put", 3); got != 3 {
			t.Errorf("%s: %d through a mapping", lib, got)
		}
		if snap, err = e.Snapshot(); err != nil {
			t.Fatal(err)
		}
		callInt(t, e, "put", 4)
		callInt(t, e, "let_go")
		if err := e.Restore(snap); err != nil {
			t.Fatal(err)
		}
		if got := callInt(t, e, "peek"); got != 3 {
			t.Errorf("%s: %d, want what was mapped", lib, got)
		}
		if got := callInt(t, e, "put", 5); got != 5 {
			t.Errorf("%s: the mapping is back, and the file has %d", lib, got)
		}
	}
}
