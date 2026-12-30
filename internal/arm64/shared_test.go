package arm64

import (
	"bytes"
	"testing"
)

const tOther = 0x40000 // apart from tCode and tData, and with other places in the caches

func newShared(t *testing.T, n int) (*Memory, []*SharedPage) {
	t.Helper()
	pages := make([]*SharedPage, n)
	for i := range pages {
		pages[i] = &SharedPage{}
	}
	return &newTest(t).Mem, pages
}

func mapAt(t *testing.T, m *Memory, addr uint64, pages []*SharedPage, prot int, private bool) {
	t.Helper()
	if err := m.MapShared(addr, prot, pages, private); err != nil {
		t.Fatal(err)
	}
}

func TestSharedPageAtTwoAddresses(t *testing.T) {
	m, pages := newShared(t, 2)
	const a, b, c = tOther, tOther + 0x10000, tOther + 0x21000
	mapAt(t, m, a, pages, ProtRead|ProtWrite, false)
	mapAt(t, m, b, pages, ProtRead|ProtWrite, false)
	mapAt(t, m, c, pages, ProtRead|ProtWrite, true)
	for _, p := range []uint64{a, b, c} { // the page of zeros is in the caches
		if v := m.Read64(p + 8); v != 0 {
			t.Fatalf("%#x has %#x", p, v)
		}
	}
	m.Write64(a+8, 1)
	m.Write64(b+16, 2)
	m.Write64(a+PageSize-4, 0x1122334455667788) // over two pages
	for _, p := range []uint64{a, b, c} {
		if x, y, z := m.Read64(p+8), m.Read64(p+16), m.Read64(p+PageSize-4); x != 1 || y != 2 || z != 0x1122334455667788 {
			t.Errorf("%#x has %#x, %#x, %#x", p, x, y, z)
		}
	}
	m.Write64(c+8, 9) // its own from now on, that page alone
	m.Write64(b+8, 3)
	m.Write64(b+PageSize+64, 4)
	if x, y, z := m.Read64(a+8), m.Read64(c+8), m.Read64(c+PageSize+64); x != 3 || y != 9 || z != 4 {
		t.Errorf("after writing to the private one: %d, %d, %d", x, y, z)
	}
	if v := m.Read64(c + 16); v != 2 {
		t.Errorf("the copy lost what there was: %d", v)
	}
	if err := m.WriteShared(pages[0], 8, []byte{7}); err != nil || m.Read64(a+8) != 7 || m.Read64(b+8) != 7 || m.Read64(c+8) != 9 {
		t.Errorf("from outside: %v, %d, %d, %d", err, m.Read64(a+8), m.Read64(b+8), m.Read64(c+8))
	}
	if m.WriteShared(pages[0], PageSize-1, []byte{1, 2}) == nil {
		t.Error("written beyond the page")
	}
	if err := m.Unmap(a, 2*PageSize); err != nil || !m.SharedMapped(pages[0]) {
		t.Fatal(err)
	}
	if err := m.Unmap(b, 2*PageSize); err != nil || m.SharedMapped(pages[0]) || !m.SharedMapped(pages[1]) {
		t.Errorf("%v: still somewhere: %v, %v", err, m.SharedMapped(pages[0]), m.SharedMapped(pages[1]))
	}
	got := make([]byte, 4)
	if pages[0].Read(8, got); !bytes.Equal(got, []byte{7, 0, 0, 0}) {
		t.Errorf("what is in it: %v", got)
	}
}

// Code that ran at one address and is changed at the other, with both in the caches.
func TestSharedCode(t *testing.T) {
	c := newTest(t)
	m, pages := &c.Mem, []*SharedPage{{}}
	const w, x = tOther, tOther + 0x10000
	mapAt(t, m, w, pages, ProtRead|ProtWrite, false)
	mapAt(t, m, x, pages, ProtRead|ProtExec, false)
	for i := range uint32(50) {
		m.Write32(w, 0x52800000|i<<5) // mov w0, #i
		m.Write32(w+64, i)            // data, which goes through the caches
		c.PC = x
		if err := c.Run(0, 1); err != nil || c.R[0] != uint64(i) {
			t.Fatalf("%d: %d, %v", i, c.R[0], err)
		}
		if v := m.Read32(x + 64); v != i {
			t.Fatalf("%d: %d at the other", i, v)
		}
	}
}

func TestSharedPagesInSnapshots(t *testing.T) {
	m, pages := newShared(t, 1)
	const a, b, p = tOther, tOther + 0x10000, tOther + 0x20000
	mapAt(t, m, a, pages, ProtRead|ProtWrite, false)
	mapAt(t, m, b, pages, ProtRead|ProtWrite, false)
	mapAt(t, m, p, pages, ProtRead|ProtWrite, true)
	empty := m.SnapshotPages()
	m.Write8(a, 1)
	one := m.SnapshotPages()
	check := func(when string, x, y, z uint8) {
		t.Helper()
		if i, j, k := m.Read8(a), m.Read8(b), m.Read8(p); i != x || j != y || k != z {
			t.Errorf("%s: %d, %d, %d, want %d, %d, %d", when, i, j, k, x, y, z)
		}
	}
	for range 2 {
		m.Write8(b, 2)
		m.Write8(p, 3)
		check("written", 2, 2, 3)
		m.RestorePages(one)
		check("one", 1, 1, 1)
		m.Write8(a, 4)
		check("still together", 4, 4, 4)
		if err := m.Unmap(a, PageSize); err != nil {
			t.Fatal(err)
		}
		if err := m.Map(a, PageSize, ProtRead|ProtWrite); err != nil { // a page of nobody else
			t.Fatal(err)
		}
		m.Write8(a, 5)
		check("another there", 5, 4, 4)
		m.RestorePages(empty)
		check("empty", 0, 0, 0)
		m.Write8(b, 6)
		check("together again", 6, 6, 6)
		m.RestorePages(one)
		check("one again", 1, 1, 1)
	}
}

func TestSharingAPageThatWasNot(t *testing.T) {
	m, _ := newShared(t, 0)
	m.Write8(tData+3, 7)
	before := m.SnapshotPages()
	pages, err := m.Share(tData, 2)
	if err != nil {
		t.Fatal(err)
	}
	mapAt(t, m, tOther, pages, ProtRead, false)
	m.Write8(tData+PageSize, 8) // never written before
	if x, y := m.Read8(tOther+3), m.Read8(tOther+PageSize); x != 7 || y != 8 {
		t.Errorf("%d, %d", x, y)
	}
	m.RestorePages(before)
	m.Write8(tData+3, 9)
	if m.Mapped(tOther) || m.SharedMapped(pages[0]) || m.Read8(tData+PageSize) != 0 {
		t.Error("the snapshot did not undo it")
	}
	got := make([]byte, 1)
	if pages[0].Read(3, got); got[0] == 9 {
		t.Error("the page is still what is in memory")
	}
	if _, err := m.Share(tOther, 1); err == nil {
		t.Error("shared what is not mapped")
	}
}
