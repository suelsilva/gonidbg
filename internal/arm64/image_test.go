package arm64

import (
	"bytes"
	"math/rand/v2"
	"testing"
)

// Two address spaces show one file. What each does is as with copies, and the file stays as
// it was.
func TestMapImage(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	file := make([]byte, 9*PageSize+123)
	for i := range file {
		file[i] = byte(r.Uint32())
	}
	clear(file[3*PageSize : 4*PageSize])
	pristine := bytes.Clone(file)
	const base, size = 0x10000, 12 * PageSize
	const other = 0x100000 // where pages of it are seen too
	var pc uint64
	open := func(image bool) *Memory {
		m := NewMemory(&pc)
		if err := m.Map(base, size, ProtAll); err != nil {
			t.Fatal(err)
		}
		write := m.HostWrite
		if image {
			write = m.MapImage
		}
		if err := write(base+0x80, file); err != nil {
			t.Fatal(err)
		}
		if err := write(base+10*PageSize, file[PageSize:2*PageSize]); err != nil {
			t.Fatal(err)
		}
		return m
	}
	read := func(m *Memory) []byte {
		b := make([]byte, size)
		if err := m.HostRead(base, b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	type pair struct{ image, copied *Memory }
	all := []pair{{open(true), open(false)}, {open(true), open(false)}}
	snaps := make([][][2]*MemSnapshot, 2)
	same := func(what string) {
		t.Helper()
		for i, p := range all {
			if !bytes.Equal(read(p.image), read(p.copied)) {
				t.Fatalf("%s: memory %d is not as with a copy", what, i)
			}
		}
		if !bytes.Equal(file, pristine) {
			t.Fatalf("%s: the file is written to", what)
		}
	}
	same("at first")
	for step := range 4000 {
		i := r.IntN(2)
		p := all[i]
		at := uint64(base + r.IntN(size-8))
		switch r.IntN(13) {
		case 0:
			snaps[i] = append(snaps[i], [2]*MemSnapshot{p.image.SnapshotPages(), p.copied.SnapshotPages()})
		case 1, 2:
			if n := len(snaps[i]); n > 0 {
				s := snaps[i][r.IntN(n)]
				p.image.RestorePages(s[0])
				p.copied.RestorePages(s[1])
			}
		case 3:
			b := make([]byte, r.IntN(3*PageSize))
			b = b[:min(len(b), base+size-int(at))]
			for k := range b {
				b[k] = byte(step)
			}
			_ = p.image.HostWrite(at, b)
			_ = p.copied.HostWrite(at, b)
		case 4: // a child has its own
			a, b := p.image.Copy(p.image.Space()), p.copied.Copy(p.copied.Space())
			was, old := p.image.Space(), p.copied.Space()
			p.image.Switch(a)
			p.copied.Switch(b)
			p.image.Write32(at, uint32(step))
			p.copied.Write32(at, uint32(step))
			same("in a child")
			p.image.Switch(was)
			p.copied.Switch(old)
		case 5: // as shared memory, or a private mapping of it, at another address
			at, private := at&^uint64(PageSize-1), r.IntN(2) == 0
			to := uint64(other) + at - base
			for _, m := range []*Memory{p.image, p.copied} {
				pages, err := m.Share(at, 1)
				if err != nil {
					t.Fatal(err)
				}
				_ = m.Unmap(to, PageSize) // which may have been used before
				if err := m.MapShared(to, ProtAll, pages, private); err != nil {
					t.Fatal(err)
				}
				m.Write32(to+8, uint32(step))
				m.Write32(at+16, uint32(step))
			}
			var a, b [PageSize]byte
			if err := p.image.HostRead(to, a[:]); err != nil {
				t.Fatal(err)
			}
			if err := p.copied.HostRead(to, b[:]); err != nil {
				t.Fatal(err)
			}
			if a != b {
				t.Fatalf("step %d: what is shared is not as with a copy", step)
			}
		default:
			_ = p.image.Read64(at)
			v := r.Uint64()
			p.image.Write64(at, v)
			p.copied.Write64(at, v)
			if got := p.image.Read64(at); got != v {
				t.Fatalf("step %d: %#x, and not %#x", step, got, v)
			}
		}
		if step%40 == 0 {
			same("after some steps")
		}
	}
	same("in the end")
}
