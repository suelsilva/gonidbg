package arm64

import "testing"

// Two address spaces with a page in common: what one writes the other sees, and what was
// decoded from it is not used again, at any of its addresses.
func TestAddressSpaces(t *testing.T) {
	const a, b, own = 0x10000, 0x20000, 0x30000
	pc := uint64(0)
	m := NewMemory(&pc)
	if err := m.Map(own, PageSize, ProtRead|ProtWrite); err != nil {
		t.Fatal(err)
	}
	m.Write64(own, 1)
	first := m.Space()
	page := &SharedPage{} // nobody wrote to it yet
	share := func(at uint64) {
		t.Helper()
		if err := m.MapShared(at, ProtAll, []*SharedPage{page}, false); err != nil {
			t.Fatal(err)
		}
	}
	share(a)
	second := m.Copy(first)
	see := func(what string, at, want uint64) {
		t.Helper()
		if got := m.Read64(at); got != want {
			t.Errorf("%s: %d, want %d", what, got, want)
		}
	}
	m.Write64(a, 5)
	m.Write64(own, 2)
	snap := m.SnapshotPages()
	m.Switch(second)
	see("first written in the other", a, 5)
	see("its own", own, 1)
	share(b)
	see("at another address", b, 5)

	decoded := m.Execute(b, 4)
	m.Write64(a, 6) // through the other address
	if m.Execute(b, 4) == decoded {
		t.Error("what was decoded before a write is still there")
	}
	decoded = m.Execute(b, 4)
	m.Switch(first)
	see("written while away", a, 6)
	see("own of the first", own, 2)
	m.Write64(a, 7)
	m.Switch(second)
	if m.Execute(b, 4) == decoded {
		t.Error("what was decoded before a write in the other space is still there")
	}
	decoded = m.Execute(b, 4)
	m.Write64(a, 8)
	if m.Execute(b, 4) == decoded {
		t.Error("coming back, a write at one address does not reach the other")
	}

	m.Switch(first)
	m.RestorePages(snap) // which has what the page was then, not what the other left
	see("after going back", a, 5)

	m.Switch(second)
	m.Write64(a, 9)
	m.Switch(first)
	m.RestorePages(snap) // nothing was written from here
	see("after going back again", a, 5)

	if err := m.Unmap(a, PageSize); err != nil {
		t.Fatal(err)
	}
	if !m.SharedMapped(page) {
		t.Error("the other space still has the page")
	}
	m.Drop(second)
	if m.SharedMapped(page) {
		t.Error("nobody has the page")
	}
}
