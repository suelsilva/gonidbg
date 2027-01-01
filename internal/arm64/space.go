package arm64

import "slices"

// AddressSpace is the pages of a process. One at a time is in use; the hooks see all.
type AddressSpace struct {
	l1        [1 << (vpnBits - 24)]*ptL2
	hasShared bool // there may be shared pages in it

	trackDirty bool
	snapGen    uint64
	dirtyVPNs  []uint64
}

// each calls fn for every page of a table.
func eachPage(l1 *[1 << (vpnBits - 24)]*ptL2, fn func(vpn uint64, p *page)) {
	for i1, l2 := range l1 {
		if l2 == nil {
			continue
		}
		for i2, l3 := range l2 {
			if l3 == nil {
				continue
			}
			for i3, p := range l3 {
				if p != nil {
					fn(uint64(i1)<<24|uint64(i2)<<12|uint64(i3), p)
				}
			}
		}
	}
}

// Space is the address space in use.
func (m *Memory) Space() *AddressSpace {
	if m.space == nil {
		m.space = &AddressSpace{}
		m.spaces = []*AddressSpace{m.space}
	}
	return m.space
}

// Switch puts another address space in use.
func (m *Memory) Switch(to *AddressSpace) {
	from := m.Space()
	if from == to {
		return
	}
	from.l1, from.hasShared = m.l1, m.hasShared
	from.trackDirty, from.snapGen, from.dirtyVPNs = m.trackDirty, m.snapGen, m.dirtyVPNs
	m.l1, m.hasShared = to.l1, to.hasShared
	m.trackDirty, m.snapGen, m.dirtyVPNs = to.trackDirty, to.snapGen, to.dirtyVPNs
	m.space = to
	if m.hasShared {
		// They may have changed meanwhile, and nobody knew where they are here.
		eachPage(&m.l1, func(vpn uint64, p *page) {
			if s := p.shared; s != nil {
				s.isAt(vpn)
				m.markDirty(vpn, p)
				p.data = s.data
				p.dropDecoded()
			}
		})
	}
	m.flushTLB()
}

// Copy makes a copy of an address space, as fork does: what is shared goes on being so,
// and the rest is the copy's own.
func (m *Memory) Copy(from *AddressSpace) *AddressSpace {
	l1 := &from.l1
	if from == m.Space() {
		l1 = &m.l1
	}
	to := &AddressSpace{}
	var last3 *ptL3
	at := noVPN
	eachPage(l1, func(vpn uint64, p *page) {
		q := &page{prot: p.prot, shared: p.shared, cow: p.cow, from: p.from, guarded: p.guarded, image: p.image}
		switch s := p.shared; {
		case p.image:
			q.data = p.data
		case s != nil:
			q.data, to.hasShared = s.data, true
		case p.data != nil:
			d := *p.data
			q.data = &d
		}
		if vpn>>12 != at {
			l2 := to.l1[vpn>>24]
			if l2 == nil {
				l2 = new(ptL2)
				to.l1[vpn>>24] = l2
			}
			last3, at = new(ptL3), vpn>>12
			l2[vpn>>12&0xfff] = last3
		}
		last3[vpn&0xfff] = q
	})
	m.spaces = append(m.spaces, to)
	return to
}

// Drop forgets an address space that is not in use.
func (m *Memory) Drop(s *AddressSpace) {
	m.spaces = slices.DeleteFunc(m.spaces, func(x *AddressSpace) bool { return x == s && s != m.space })
}

// SharedContents are the bytes of the shared pages of an address space.
func (m *Memory) SharedContents(from *AddressSpace) map[*SharedPage][]byte {
	out := map[*SharedPage][]byte{}
	l1, has := &from.l1, from.hasShared
	if from == m.Space() {
		l1, has = &m.l1, m.hasShared
	}
	if has {
		eachPage(l1, func(_ uint64, p *page) {
			if s := p.shared; s != nil && s.data != nil && out[s] == nil {
				out[s] = slices.Clone(s.data[:])
			}
		})
	}
	return out
}

// SharedAt is the page at addr, if what is written there is seen from other places.
func (m *Memory) SharedAt(addr uint64) *SharedPage {
	if p := m.lookup(untag(addr) >> PageBits); p != nil && !p.cow {
		return p.shared
	}
	return nil
}
