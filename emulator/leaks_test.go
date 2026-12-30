package emulator

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func TestTraceLeaks(t *testing.T) {
	for _, lib := range debuggedLibs {
		e := bootNDK(t, lib, nil)
		if _, err := e.CallSymbol("leaks"); err != nil { // what malloc maps for itself, once
			t.Fatal(err)
		}
		tr, err := e.TraceLeaks()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.TraceLeaks(); err == nil {
			t.Error("two at a time")
		}
		if _, err := e.CallSymbol("leaks"); err != nil {
			t.Fatal(err)
		}
		at := func(i int) uint64 {
			kept, _ := e.Sym("kept")
			v, _ := e.ReadPointer(kept + uint64(i)*e.abi.ptr)
			return v
		}
		want := []string{
			fmt.Sprintf("malloc %#x 11 one,leaks", at(0)), fmt.Sprintf("calloc %#x 12 leaks", at(1)), fmt.Sprintf("realloc %#x 14 leaks", at(2)),
			fmt.Sprintf("posix_memalign %#x 15 leaks", at(3)), fmt.Sprintf("malloc %#x 16 strdup,leaks", at(4)), fmt.Sprintf("malloc %#x 300000 leaks", at(5)),
			fmt.Sprintf("mmap %#x 4096 leaks", at(6)), fmt.Sprintf("mmap %#x 8192 leaks", at(6)+0x2000),
		}
		var got []string
		for _, l := range tr.Stop() {
			var names []string
			for _, f := range l.Stack {
				_, name, _ := strings.Cut(f.Symbol, "!")
				if name, _, _ = strings.Cut(name, "+"); !strings.Contains(name, "mmap") {
					names = append(names, name)
				}
			}
			got = append(got, fmt.Sprintf("%s %#x %d %s", l.Kind, l.Addr, l.Size, strings.Join(names, ",")))
		}
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s:\n got %s\nwant %s", lib, strings.Join(got, "\n     "), strings.Join(want, "\n     "))
		}
		if e.leaks != nil {
			t.Error("it goes on")
		}
	}
}

// Mappings and what is taken out of them, against a page at a time.
func TestLeaksUnmap(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 1))
	for range 300 {
		tr, pages := &LeakTracker{}, map[uint64]int{}
		for id := range 12 {
			at, n := uint64(r.IntN(40)), uint64(1+r.IntN(9))
			tr.unmap(at<<12, n<<12)
			for p := range n {
				delete(pages, at+p)
			}
			if r.IntN(3) != 0 {
				tr.maps = append(tr.maps, Leak{Kind: fmt.Sprint(id), Addr: at << 12, Size: n << 12})
				for p := range n {
					pages[at+p] = id
				}
			}
		}
		got := map[uint64]int{}
		for _, l := range tr.Leaks() {
			for p := l.Addr >> 12; p < (l.Addr+l.Size)>>12; p++ {
				var id int
				_, _ = fmt.Sscan(l.Kind, &id)
				got[p] = id
			}
		}
		if !maps.Equal(got, pages) {
			t.Fatalf("%v, want %v", got, pages)
		}
	}
}
