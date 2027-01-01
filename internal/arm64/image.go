package arm64

// The pages of a file that many address spaces have, such as the code of libc: as the
// kernel does, all show the same memory until one is written to.

// MapImage writes b at addr, which has to be mapped, as HostWrite does, but keeps the whole
// pages of it instead of copying them. b must never change afterwards.
func (m *Memory) MapImage(addr uint64, b []byte) error {
	addr = untag(addr)
	if err := m.hostCheck("write", addr, uint64(len(b))); err != nil {
		return err
	}
	for len(b) > 0 {
		vpn := addr >> PageBits
		p := m.lookup(vpn)
		if n := int(PageSize - addr&pageMask); n != PageSize || len(b) < PageSize || p.data != nil || p.shared != nil || isAllZero(b[:PageSize]) {
			n = min(n, len(b))
			if err := m.HostWrite(addr, b[:n]); err != nil {
				return err
			}
			addr, b = addr+uint64(n), b[n:]
			continue
		}
		m.markDirty(vpn, p)
		p.data, p.image = (*[PageSize]byte)(b), true
		if e := &m.rtlb[vpn&tlbMask]; e.vpn == vpn { // of the page of zeros
			e.vpn = noVPN
		}
		if p.code != nil || p.other != nil {
			m.dropCode(vpn, p)
		}
		addr, b = addr+PageSize, b[PageSize:]
	}
	return nil
}

// ownImage gives p, at vpn, a copy of its own of what it shows.
func (m *Memory) ownImage(vpn uint64, p *page) {
	m.markDirty(vpn, p) // before it changes: a snapshot has to put the image back
	own := *p.data
	p.data, p.image = &own, false
	if e := &m.rtlb[vpn&tlbMask]; e.vpn == vpn {
		e.vpn = noVPN
	}
}
