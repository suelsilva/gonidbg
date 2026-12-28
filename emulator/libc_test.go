package emulator

import (
	"os"
	"strings"
	"testing"
)

// testdata/libc.so prints what a real Android system does: numbers in every
// format, 64-bit arithmetic, math, strings and arguments of mixed sizes.
func TestLibcReport(t *testing.T) {
	want, err := os.ReadFile("testdata/libc.txt")
	if err != nil {
		t.Fatal(err)
	}
	e := bootWith(t, "interp", func(c *Config) { c.SOPath = "testdata/libc.so" })
	const room = 1 << 16
	buf := e.Malloc(room)
	defer e.Free(buf)
	n, err := e.CallSymbol("report", buf, room)
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.ReadBytes(buf, n)
	if err != nil {
		t.Fatal(err)
	}
	g, w := strings.Split(string(got), "\n"), strings.Split(string(want), "\n")
	for i := range max(len(g), len(w)) {
		if i >= len(g) || i >= len(w) {
			t.Fatalf("%d lines, want %d", len(g), len(w))
		}
		if g[i] != w[i] {
			t.Errorf("line %d:\n got %s\nwant %s", i+1, g[i], w[i])
		}
	}
}
