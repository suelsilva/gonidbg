package arm64

import (
	"fmt"
	"slices"
)

// SharedPage is a page of memory that can be at several addresses at once, as those of a
// file mapped with MAP_SHARED: what is written at one is there at the others, and what was
// decoded from any of them is dropped. Each address has its own protection.
type SharedPage struct {
	data *[PageSize]byte // nil until first written, like that of a page
	at   []uint64        // the page numbers it was given; some may have another page by now

	beyond bool     // it is after the end of the file: nobody can use it
	copied []uint64 // where a private mapping had it, and has a copy of its own
}

// Beyond reports whether the page is after the end of its file.
func (s *SharedPage) Beyond() bool { return s.beyond }

// SetBeyond says that a page is after the end of its file, or no longer. Then nothing is
// left in it, nor in the copies that private mappings have made of it.
func (m *Memory) SetBeyond(s *SharedPage, beyond bool) {
	if s.beyond == beyond {
		return
	}
	s.beyond = beyond
	if beyond {
		for _, vpn := range s.copied {
			if p := m.lookup(vpn); p != nil && p.from == s {
				m.markDirty(vpn, p)
				p.shared, p.cow, p.from, p.data = s, true, nil, s.data
				s.isAt(vpn)
			}
		}
		s.copied = nil
		if s.data != nil {
			clear(m.writableShared(s)[:])
		}
	}
	m.sharers(s, func(vpn uint64, p *page) { m.dropCode(vpn, p) })
	m.flushTLB()
}

// Beyond reports whether an access to addr is of a page after the end of a file.
func (m *Memory) Beyond(addr uint64) bool {
	p := m.lookup(untag(addr) >> PageBits)
	return p != nil && p.beyond()
}

func (p *page) beyond() bool { return p.shared != nil && p.shared.beyond }

// Read copies what the page has from off on.
func (s *SharedPage) Read(off int, dst []byte) {
	if s.data == nil {
		clear(dst)
		return
	}
	copy(dst, s.data[off:])
}

// sharers calls fn for each place where s is.
func (m *Memory) sharers(s *SharedPage, fn func(vpn uint64, p *page)) {
	s.at = slices.DeleteFunc(s.at, func(vpn uint64) bool {
		p := m.lookup(vpn)
		if p == nil || p.shared != s {
			return true
		}
		fn(vpn, p)
		return false
	})
}

func (s *SharedPage) isAt(vpn uint64) {
	if !slices.Contains(s.at, vpn) {
		s.at = append(s.at, vpn)
	}
}

// SharedMapped reports whether s is anywhere.
func (m *Memory) SharedMapped(s *SharedPage) bool {
	n := 0
	m.sharers(s, func(uint64, *page) { n++ })
	for _, other := range m.spaces {
		if other != m.space && other.hasShared && n == 0 {
			eachPage(&other.l1, func(_ uint64, p *page) {
				if p.shared == s {
					n++
				}
			})
		}
	}
	return n != 0
}

// unshare gives p, at vpn, a copy of its own of what it shows. The caller marks it dirty.
func (m *Memory) unshare(vpn uint64, p *page) {
	if p.data != nil {
		own := *p.data
		p.data = &own
	}
	p.from = p.shared
	p.from.copied = append(p.from.copied, vpn)
	p.shared, p.cow = nil, false
	if e := &m.rtlb[vpn&tlbMask]; e.vpn == vpn {
		e.vpn = noVPN
	}
}

// MapShared is Map with pages that may be elsewhere already. With private, each shows
// what is written to it at the other addresses until it is written to at this one.
func (m *Memory) MapShared(addr uint64, prot int, pages []*SharedPage, private bool) error {
	if err := m.Map(addr, uint64(len(pages))*PageSize, prot); err != nil {
		return err
	}
	m.hasShared = true
	for i, s := range pages {
		vpn := addr>>PageBits + uint64(i)
		p := m.lookup(vpn)
		p.shared, p.data, p.cow = s, s.data, private
		s.isAt(vpn)
	}
	return nil
}

// Share gives the pages at addr, to map them at another address too.
func (m *Memory) Share(addr uint64, n int) ([]*SharedPage, error) {
	lo, hi, err := m.checkMapped("share", addr, uint64(n)*PageSize)
	if err != nil {
		return nil, err
	}
	m.hasShared = true
	pages := make([]*SharedPage, 0, n)
	for vpn := lo; vpn < hi; vpn++ {
		p := m.lookup(vpn)
		if p.cow {
			m.unshare(vpn, p)
		}
		if p.image { // others show it too, and they are not to see what is written
			m.ownImage(vpn, p)
		}
		if p.shared == nil {
			m.markDirty(vpn, p) // a snapshot has it as a page like the others
			p.shared = &SharedPage{data: p.data, at: []uint64{vpn}}
		}
		pages = append(pages, p.shared)
	}
	return pages, nil
}

// WriteShared changes s everywhere, whatever the protection.
func (m *Memory) WriteShared(s *SharedPage, off int, src []byte) error {
	if off < 0 || off+len(src) > PageSize {
		return fmt.Errorf("mem write of %d bytes at %d of a page", len(src), off)
	}
	if s.data == nil && isAllZero(src) {
		return nil
	}
	copy(m.writableShared(s)[off:], src)
	return nil
}

// writableShared is writable for a shared page.
func (m *Memory) writableShared(s *SharedPage) *[PageSize]byte {
	fresh := s.data == nil
	if fresh {
		s.data = new([PageSize]byte)
	}
	m.sharers(s, func(vpn uint64, p *page) {
		m.markDirty(vpn, p)
		p.data = s.data
		if e := &m.rtlb[vpn&tlbMask]; fresh && e.vpn == vpn {
			e.vpn = noVPN // it had the page of zeros
		}
		if p.code != nil || p.other != nil {
			m.dropCode(vpn, p)
		}
	})
	return s.data
}

// decoding is to be called before anything decoded from p is kept: the stores to it, at
// any of its addresses, must drop that.
func (m *Memory) decoding(vpn uint64, p *page) {
	forget := func(vpn uint64) {
		if e := &m.wtlb[vpn&tlbMask]; e.vpn == vpn {
			e.vpn = noVPN
		}
	}
	forget(vpn)
	if p.shared != nil {
		m.sharers(p.shared, func(vpn uint64, _ *page) { forget(vpn) })
	}
}

// restore makes p, at vpn, what it was in a snapshot.
func (m *Memory) restore(vpn uint64, p *page, was snapPage) {
	p.prot, p.dirty, p.cow = was.prot, false, was.cow
	if was.image {
		if !p.image || p.data != was.data {
			p.shared, p.data, p.image = nil, was.data, true
			p.dropDecoded()
		}
		p.from = nil
		return
	}
	if p.image { // what it shows is not its own to write to
		p.data, p.image = nil, false
		p.dropDecoded()
	}
	if p.shared != was.shared {
		p.shared, p.data = was.shared, nil
		p.dropDecoded()
	}
	if s := p.shared; s != nil {
		m.hasShared = true
		s.isAt(vpn)
		p.data = s.data
	}
	switch {
	case was.data != nil && p.data != nil:
		if *p.data == *was.data {
			return
		}
		*p.data = *was.data
	case was.data != nil:
		p.data = new([PageSize]byte)
		*p.data = *was.data
	case p.data == nil:
		return
	case p.shared != nil: // the others look at the same bytes
		clear(p.data[:])
	default:
		p.data = nil
	}
	p.dropDecoded()
	if s := p.shared; s != nil {
		s.data = p.data
		m.sharers(s, func(_ uint64, q *page) {
			q.data = s.data
			q.dropDecoded()
		})
	}
}
