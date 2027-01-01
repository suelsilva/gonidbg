package arm64

import (
	"encoding/binary"
	"fmt"
)

// Guest memory: 4 KiB pages behind a three-level radix table over a 48-bit
// address space, fronted by small direct-mapped TLBs for the hot load/store
// paths.
//
// Two invariants carry the self-modifying-code handling:
//   - a page whose instructions have been decoded (page.code != nil) is never
//     in the write TLB, so every guest store to it takes the slow path, which
//     drops the decoded instructions;
//   - host writes (MemWrite) drop them too.
//
// So unlike Unicorn, patching code never needs an explicit cache flush.
//
// Page contents are allocated on first write; until then a page reads as
// zeros, which keeps large reservations (the 8 MiB stack, mmap arenas) cheap.

const (
	PageBits = 12
	PageSize = 1 << PageBits
	pageMask = PageSize - 1

	ProtRead  = 1
	ProtWrite = 2
	ProtExec  = 4
	ProtAll   = ProtRead | ProtWrite | ProtExec
	ProtBTI   = 0x10 // indirect branches there have to find an instruction that is for them

	vpnBits  = 48 - PageBits
	tlbSize  = 256
	tlbMask  = tlbSize - 1
	ctlbSize = 64
	ctlbMask = ctlbSize - 1
	noVPN    = ^uint64(0)
)

// Memory access kinds, numbered like Unicorn's uc_mem_type so hook callbacks
// see the same values on either engine.
const (
	MemRead          = 16
	MemWrite         = 17
	MemFetch         = 18
	MemReadUnmapped  = 19
	MemWriteUnmapped = 20
	MemFetchUnmapped = 21
	MemWriteProt     = 22
	MemReadProt      = 23
	MemFetchProt     = 24
	MemWatch         = 25 // not an error: somebody waited for the access
	MemUnaligned     = 26 // an access that has to be aligned, and is not
)

var zeroPage [PageSize]byte

type page struct {
	data  *[PageSize]byte // nil until first written: reads as zeros
	prot  uint8
	dirty bool      // modified since the active MemSnapshot
	code  *codePage // decoded instructions, nil until executed
	other *CodePage // the same for a CPU of another package

	shared *SharedPage // not nil if it can be at other addresses too; data is its
	cow    bool        // the first write gets a copy, and shared ends
	from   *SharedPage // the one that it was a copy of

	// image says that data is of a file that other address spaces show too (MapImage):
	// nobody writes there, and the first write here gets a copy.
	image bool

	guarded bool // ProtBTI
}

// CodePage is where a CPU of another package, running from this Memory, keeps
// what it decoded from a page. It lasts until the contents of the page change.
type CodePage struct {
	Decoded any
	pg      *page
}

// Bytes is the page's contents, not to be written.
func (cp *CodePage) Bytes() *[PageSize]byte { return pageData(cp.pg) }

func (p *page) dropDecoded() { p.code, p.other = nil, nil }

type (
	ptL3 [4096]*page
	ptL2 [4096]*ptL3
)

// The zero value of tlbEntry names page 0 with a nil backing array, which
// would nil-dereference on the fast path, so Memory must not be used before
// init has written the noVPN sentinel into every slot. CPU.New and CPU.Release
// are the only places that build one.
type tlbEntry struct {
	vpn  uint64
	data *[PageSize]byte
}

type codeEntry struct {
	vpn  uint64
	code *codePage
}

// MemHookFunc observes a valid guest access. value is the data being stored
// (writes only).
type MemHookFunc func(addr uint64, size int, value int64)

// InvalidHookFunc is consulted on an unmapped or protection-violating guest
// access; returning true retries the access once (e.g. after mapping it).
type InvalidHookFunc func(kind int, addr uint64, size int, value int64) bool

type memHook struct {
	begin, end uint64
	fn         MemHookFunc
}

type invalidHook struct{ fn InvalidHookFunc }

// Memory is a guest address space.
type Memory struct {
	l1   [1 << (vpnBits - 24)]*ptL2
	rtlb [tlbSize]tlbEntry
	wtlb [tlbSize]tlbEntry

	// fetch cache: the code page the CPU is executing from (see CPU.Run).
	fetchVPN  uint64
	fetchCode *codePage
	// ctlb maps recently executed page numbers to their decoded instructions.
	// Code that jumps between pages constantly — an obfuscated dispatch loop,
	// say — would otherwise walk the page table on every page change, which
	// measured at 4% of run time.
	ctlb [ctlbSize]codeEntry

	invalid []*invalidHook
	rhooks  []*memHook
	whooks  []*memHook

	trackDirty bool
	// snapGen identifies the snapshot dirtyVPNs is relative to; snapSeq hands out
	// those identities and only ever counts up. They are separate because
	// RestorePages rewinds snapGen to an older snapshot: numbering new snapshots
	// from snapGen would then reuse a number a live snapshot already holds, and
	// restoring that one would take the dirty-page fast path against the wrong
	// baseline.
	snapGen   uint64
	snapSeq   uint64
	dirtyVPNs []uint64

	pc *uint64 // the CPU's PC, for fault reports

	codeGen uint64 // counts the times decoded code may have been dropped

	space     *AddressSpace   // whose are the pages above; nil while it is the only one
	spaces    []*AddressSpace // all, once there is another
	hasShared bool            // some page may have been given to more than one address

	hasGuarded bool // some page may be guarded
}

// NewMemory returns an empty address space for a CPU of another package. pc is
// where that CPU keeps its PC.
func NewMemory(pc *uint64) *Memory {
	m := &Memory{}
	m.init(pc)
	return m
}

// Reset unmaps everything and drops the hooks.
func (m *Memory) Reset() {
	pc, gen := m.pc, m.codeGen
	*m = Memory{codeGen: gen}
	m.init(pc)
}

// Executing reports whether vpn is the page Execute gave last, and still good.
func (m *Memory) Executing(vpn uint64) bool { return m.fetchVPN == vpn }

// CodeGen changes whenever a CodePage got from Execute may no longer be good.
func (m *Memory) CodeGen() uint64 { return m.codeGen }

// Resume makes a CodePage of this CodeGen the one being executed again.
func (m *Memory) Resume(vpn uint64) { m.fetchVPN = vpn }

// StopExecuting makes Executing false for every page.
func (m *Memory) StopExecuting() { m.fetchVPN = noVPN }

// Execute finds the page an instruction is to be fetched from, or faults.
func (m *Memory) Execute(addr uint64, size int) *CodePage {
	p := m.guestPage(MemFetch, addr, size, 0)
	vpn := addr >> PageBits
	if p.other == nil {
		p.other = &CodePage{pg: p}
		m.decoding(vpn, p)
	}
	m.fetchVPN = vpn
	return p.other
}

func (m *Memory) init(pc *uint64) {
	m.pc = pc
	m.flushTLB()
}

func (m *Memory) flushTLB() {
	for i := range m.rtlb {
		m.rtlb[i].vpn = noVPN
		m.wtlb[i].vpn = noVPN
	}
	for i := range m.ctlb {
		m.ctlb[i] = codeEntry{vpn: noVPN}
	}
	m.fetchVPN = noVPN
	m.fetchCode = nil
	m.codeGen++
}

func (m *Memory) lookup(vpn uint64) *page {
	if vpn>>vpnBits != 0 {
		return nil
	}
	l2 := m.l1[vpn>>24]
	if l2 == nil {
		return nil
	}
	l3 := l2[(vpn>>12)&0xfff]
	if l3 == nil {
		return nil
	}
	return l3[vpn&0xfff]
}

func (m *Memory) setPage(vpn uint64, p *page) {
	l2 := m.l1[vpn>>24]
	if l2 == nil {
		if p == nil {
			return
		}
		l2 = new(ptL2)
		m.l1[vpn>>24] = l2
	}
	l3 := l2[(vpn>>12)&0xfff]
	if l3 == nil {
		if p == nil {
			return
		}
		l3 = new(ptL3)
		l2[(vpn>>12)&0xfff] = l3
	}
	l3[vpn&0xfff] = p
}

// rangeVPNs validates a page-aligned [addr, addr+size) range the way Unicorn
// does and returns its first and one-past-last page numbers.
func rangeVPNs(op string, addr, size uint64) (uint64, uint64, error) {
	if size == 0 || addr&pageMask != 0 || size&pageMask != 0 {
		return 0, 0, fmt.Errorf("%s 0x%x+0x%x: not page aligned", op, addr, size)
	}
	end := addr + size
	if end < addr || (end-1)>>48 != 0 {
		return 0, 0, fmt.Errorf("%s 0x%x+0x%x: outside the 48-bit address space", op, addr, size)
	}
	return addr >> PageBits, end >> PageBits, nil
}

// Map maps [addr, addr+size) with prot. Like Unicorn it rejects unaligned
// ranges and any overlap with an existing mapping.
func (m *Memory) Map(addr, size uint64, prot int) error {
	lo, hi, err := rangeVPNs("map", addr, size)
	if err != nil {
		return err
	}
	if prot&^(ProtAll|ProtBTI) != 0 {
		return fmt.Errorf("map 0x%x: bad prot %#x", addr, prot)
	}
	m.hasGuarded = m.hasGuarded || prot&ProtBTI != 0
	for v := lo; v < hi; v++ {
		if m.lookup(v) != nil {
			return fmt.Errorf("map 0x%x+0x%x: overlaps mapped page 0x%x", addr, size, v<<PageBits)
		}
	}
	for v := lo; v < hi; v++ {
		p := &page{prot: uint8(prot & ProtAll), guarded: prot&ProtBTI != 0}
		if m.trackDirty {
			p.dirty = true
			m.dirtyVPNs = append(m.dirtyVPNs, v)
		}
		m.setPage(v, p)
	}
	return nil
}

func (m *Memory) checkMapped(op string, addr, size uint64) (uint64, uint64, error) {
	lo, hi, err := rangeVPNs(op, addr, size)
	if err != nil {
		return 0, 0, err
	}
	for v := lo; v < hi; v++ {
		if m.lookup(v) == nil {
			return 0, 0, fmt.Errorf("%s 0x%x+0x%x: page 0x%x not mapped", op, addr, size, v<<PageBits)
		}
	}
	return lo, hi, nil
}

// Unmap removes [addr, addr+size), which must be fully mapped.
func (m *Memory) Unmap(addr, size uint64) error {
	lo, hi, err := m.checkMapped("unmap", addr, size)
	if err != nil {
		return err
	}
	for v := lo; v < hi; v++ {
		if m.trackDirty {
			if p := m.lookup(v); p != nil && !p.dirty {
				m.dirtyVPNs = append(m.dirtyVPNs, v)
			}
		}
		m.setPage(v, nil)
	}
	m.flushTLB()
	return nil
}

// Protect changes the protection of [addr, addr+size), which must be mapped.
func (m *Memory) Protect(addr, size uint64, prot int) error {
	if prot&^(ProtAll|ProtBTI) != 0 {
		return fmt.Errorf("protect 0x%x: bad prot %#x", addr, prot)
	}
	m.hasGuarded = m.hasGuarded || prot&ProtBTI != 0
	lo, hi, err := m.checkMapped("protect", addr, size)
	if err != nil {
		return err
	}
	for v := lo; v < hi; v++ {
		p := m.lookup(v)
		m.markDirty(v, p)
		p.prot, p.guarded = uint8(prot&ProtAll), prot&ProtBTI != 0
	}
	m.flushTLB()
	return nil
}

// Mapped reports whether addr is mapped.
func (m *Memory) Mapped(addr uint64) bool { return m.lookup(addr>>PageBits) != nil }

func (m *Memory) markDirty(vpn uint64, p *page) {
	if m.trackDirty && p != nil && !p.dirty {
		p.dirty = true
		m.dirtyVPNs = append(m.dirtyVPNs, vpn)
	}
}

// writable returns p's backing array, allocating it on first use.
func (m *Memory) writable(vpn uint64, p *page) *[PageSize]byte {
	if p.cow {
		m.unshare(vpn, p)
	}
	if p.image {
		m.ownImage(vpn, p)
	}
	if p.shared != nil {
		return m.writableShared(p.shared)
	}
	m.markDirty(vpn, p)
	if p.data == nil {
		p.data = new([PageSize]byte)
		// a read TLB entry may still point at the shared zero page
		if e := &m.rtlb[vpn&tlbMask]; e.vpn == vpn {
			e.vpn = noVPN
		}
	}
	if p.code != nil || p.other != nil {
		m.dropCode(vpn, p)
	}
	return p.data
}

func (m *Memory) dropCode(vpn uint64, p *page) {
	p.dropDecoded()
	m.codeGen++
	// The cache holds the codePage pointer, which would otherwise keep serving
	// the instructions just invalidated.
	if e := &m.ctlb[vpn&ctlbMask]; e.vpn == vpn {
		*e = codeEntry{vpn: noVPN}
	}
	if m.fetchVPN == vpn {
		m.fetchVPN = noVPN
		m.fetchCode = nil
	}
}

// DropCode discards every decoded instruction (Backend.FlushCache).
func (m *Memory) DropCode() {
	for _, l2 := range m.l1 {
		if l2 == nil {
			continue
		}
		for _, l3 := range l2 {
			if l3 == nil {
				continue
			}
			for _, p := range l3 {
				if p != nil {
					p.dropDecoded()
				}
			}
		}
	}
	for i := range m.ctlb {
		m.ctlb[i] = codeEntry{vpn: noVPN}
	}
	m.fetchVPN = noVPN
	m.fetchCode = nil
	m.codeGen++
}

// HostRead copies guest memory into dst, ignoring protection (like
// uc_mem_read). Every touched page must be mapped.
func (m *Memory) HostRead(addr uint64, dst []byte) error {
	addr = untag(addr)
	if err := m.hostCheck("read", addr, uint64(len(dst))); err != nil {
		return err
	}
	for i := 0; i < len(dst); {
		a := addr + uint64(i)
		off := int(a & pageMask)
		n := min(PageSize-off, len(dst)-i)
		if d := m.lookup(a >> PageBits).data; d != nil {
			copy(dst[i:i+n], d[off:])
		} else {
			clear(dst[i : i+n])
		}
		i += n
	}
	return nil
}

// HostWrite copies src into guest memory, ignoring protection (like
// uc_mem_write). Decoded instructions on the touched pages are dropped.
func (m *Memory) HostWrite(addr uint64, src []byte) error {
	addr = untag(addr)
	if err := m.hostCheck("write", addr, uint64(len(src))); err != nil {
		return err
	}
	for i := 0; i < len(src); {
		a := addr + uint64(i)
		off := int(a & pageMask)
		n := min(PageSize-off, len(src)-i)
		vpn := a >> PageBits
		p := m.lookup(vpn)
		chunk := src[i : i+n]
		if p.data == nil && isAllZero(chunk) {
			i += n
			continue
		}
		copy(m.writable(vpn, p)[off:], chunk)
		i += n
	}
	return nil
}

func isAllZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

// ---- dirty-page snapshots --------------------------------------------------

type snapPage struct {
	prot uint8
	data *[PageSize]byte // nil = lazy zero page

	shared  *SharedPage
	cow     bool
	from    *SharedPage
	guarded bool
	image   bool
}

// MemSnapshot is a page-granular image of the entire guest address space.
// Unallocated zero pages cost no backing storage, and restoring the active
// snapshot touches only pages dirtied, mapped, unmapped, or reprotected since
// the snapshot — keeping decoded code pages intact across pooled calls.
type MemSnapshot struct {
	gen   uint64
	pages map[uint64]snapPage
}

// SnapshotPages captures all mapped pages and arms dirty-page tracking.
func (m *Memory) SnapshotPages() *MemSnapshot {
	pages := make(map[uint64]snapPage, 1024)
	for i1, l2 := range m.l1 {
		if l2 == nil {
			continue
		}
		for i2, l3 := range l2 {
			if l3 == nil {
				continue
			}
			for i3, p := range l3 {
				if p == nil {
					continue
				}
				vpn := uint64(i1)<<24 | uint64(i2)<<12 | uint64(i3)
				var d *[PageSize]byte
				if p.image {
					d = p.data // which does not change
				} else if p.data != nil {
					cp := *p.data
					d = &cp
				}
				pages[vpn] = snapPage{image: p.image, prot: p.prot, data: d, shared: p.shared, cow: p.cow, from: p.from, guarded: p.guarded}
				p.dirty = false
			}
		}
	}
	m.snapSeq++
	m.snapGen = m.snapSeq
	m.trackDirty = true
	m.dirtyVPNs = m.dirtyVPNs[:0]
	m.flushTLB()
	return &MemSnapshot{gen: m.snapGen, pages: pages}
}

// RestorePages rewinds the address space to snap. When snap is the active
// generation, only pages recorded in dirtyVPNs are touched (O(dirty)).
func (m *Memory) RestorePages(snap *MemSnapshot) {
	if snap.gen == m.snapGen && m.trackDirty {
		for _, vpn := range m.dirtyVPNs {
			sp, ok := snap.pages[vpn]
			if !ok {
				m.setPage(vpn, nil)
				continue
			}
			p := m.lookup(vpn)
			if p == nil {
				p = &page{}
				m.setPage(vpn, p)
			}
			m.restore(vpn, p, sp)
		}
	} else {
		// Full reconciliation (switching between multiple distinct snapshots).
		for i1, l2 := range m.l1 {
			if l2 == nil {
				continue
			}
			for i2, l3 := range l2 {
				if l3 == nil {
					continue
				}
				for i3, p := range l3 {
					if p == nil {
						continue
					}
					vpn := uint64(i1)<<24 | uint64(i2)<<12 | uint64(i3)
					if _, ok := snap.pages[vpn]; !ok {
						l3[i3] = nil
					}
				}
			}
		}
		for vpn, sp := range snap.pages {
			p := m.lookup(vpn)
			if p == nil {
				p = &page{}
				m.setPage(vpn, p)
			}
			m.restore(vpn, p, sp)
		}
		m.snapGen = snap.gen
	}
	m.trackDirty = true
	m.dirtyVPNs = m.dirtyVPNs[:0]
	m.flushTLB()
}

func (m *Memory) hostCheck(op string, addr, n uint64) error {
	if n == 0 {
		return nil
	}
	if addr+n < addr {
		return fmt.Errorf("mem %s 0x%x+0x%x: wraps", op, addr, n)
	}
	for v := addr >> PageBits; v <= (addr+n-1)>>PageBits; v++ {
		if p := m.lookup(v); p == nil || p.beyond() {
			return fmt.Errorf("mem %s 0x%x+0x%x: unmapped at 0x%x", op, addr, n, max(v<<PageBits, addr))
		}
	}
	return nil
}

// ---- guest accesses --------------------------------------------------------

// untag drops the top byte of an address, which the processor ignores in data
// accesses (TBI, always on for Linux processes) and allocators keep their own marks
// in. Bit 55 tells the kernel's half of the address space, where it stays. The fast
// paths below do not look at it: a tagged address misses the TLB, and is untagged on
// the slow path.
func untag(addr uint64) uint64 {
	if addr>>56 != 0 && addr>>55&1 == 0 {
		return addr & (1<<56 - 1)
	}
	return addr
}

// Fault is a guest memory access the address space could not satisfy.
type Fault struct {
	Kind int // MemReadUnmapped, MemWriteProt, ...
	Addr uint64
	Size int
	PC   uint64
}

func (f *Fault) Error() string {
	what := map[int]string{
		MemUnaligned:    "unaligned access to",
		MemReadUnmapped: "read from unmapped", MemWriteUnmapped: "write to unmapped",
		MemFetchUnmapped: "fetch from unmapped", MemReadProt: "read from non-readable",
		MemWriteProt: "write to non-writable", MemFetchProt: "fetch from non-executable", MemWatch: "access to watched",
	}[f.Kind]
	return fmt.Sprintf("%s memory 0x%x (size %d) at pc=0x%x", what, f.Addr, f.Size, f.PC)
}

// guestPage resolves the page for a guest access of kind (MemRead/MemWrite/
// MemFetch), consulting the invalid-access hooks and panicking with *Fault if
// the access cannot proceed.
func (m *Memory) guestPage(kind int, addr uint64, size int, value int64) *page {
	need, unmapped, prot := uint8(ProtRead), MemReadUnmapped, MemReadProt
	switch kind {
	case MemWrite:
		need, unmapped, prot = ProtWrite, MemWriteUnmapped, MemWriteProt
	case MemFetch:
		need, unmapped, prot = ProtExec, MemFetchUnmapped, MemFetchProt
	}
	if kind != MemFetch {
		addr = untag(addr)
	}
	for retry := 0; ; retry++ {
		p := m.lookup(addr >> PageBits)
		fk := 0
		switch {
		case p == nil:
			fk = unmapped
		case p.prot&need == 0:
			fk = prot
		case p.beyond():
			fk = unmapped
		default:
			return p
		}
		handled := false
		if retry == 0 {
			for _, h := range m.invalid {
				if h.fn(fk, addr, size, value) {
					handled = true
				}
			}
		}
		if !handled {
			panic(&Fault{Kind: fk, Addr: addr, Size: size, PC: *m.pc})
		}
	}
}

// Unaligned faults for an access that has to be aligned.
func (m *Memory) Unaligned(addr uint64, size int) {
	for _, h := range m.invalid {
		h.fn(MemUnaligned, untag(addr), size, 0)
	}
	panic(&Fault{Kind: MemUnaligned, Addr: untag(addr), Size: size, PC: *m.pc})
}

// hooksCoverPage reports whether any hook in hs can fire for an address on
// page vpn. A page no hook watches may be cached in the TLB even while hooks
// exist elsewhere, which is what keeps one narrow hook from putting every load
// in the address space on the slow path.
func hooksCoverPage(hs []*memHook, vpn uint64) bool {
	lo := vpn << PageBits
	hi := lo + PageSize - 1
	for _, h := range hs {
		if h.begin > h.end || (h.begin <= hi && h.end >= lo) {
			return true
		}
	}
	return false
}

func callMemHooks(hs []*memHook, addr uint64, size int, value int64) {
	for _, h := range hs {
		// begin > end means everywhere, matching unicorn's bound check
		if h.begin > h.end || (addr >= h.begin && addr <= h.end) {
			h.fn(addr, size, value)
		}
	}
}

func (m *Memory) readSlow(addr uint64, size int) uint64 {
	if a := untag(addr); a != addr {
		return m.ReadN(a, size)
	}
	off := addr & pageMask
	if off <= PageSize-uint64(size) {
		vpn := addr >> PageBits
		p := m.guestPage(MemRead, addr, size, 0)
		if len(m.rhooks) != 0 && hooksCoverPage(m.rhooks, vpn) {
			callMemHooks(m.rhooks, addr, size, 0)
			// The hook runs arbitrary caller code. It may have written this
			// page for the first time -- in which case the pointer resolved
			// above still aimed at the shared zero page and the read would
			// return a stale zero -- or unmapped or remapped it. Resolve again.
			p = m.guestPage(MemRead, addr, size, 0)
		} else {
			// No hook watches this page, so later accesses to it may take the
			// fast path without missing a callback.
			m.rtlb[vpn&tlbMask] = tlbEntry{vpn, pageData(p)}
		}
		return loadN(pageData(p)[off:], size)
	}
	// crosses a page boundary: check both pages before touching anything
	m.guestPage(MemRead, addr, size, 0)
	m.guestPage(MemRead, (addr|pageMask)+1, size, 0)
	if len(m.rhooks) != 0 {
		callMemHooks(m.rhooks, addr, size, 0)
	}
	var v uint64
	for k := 0; k < size; k++ {
		a := addr + uint64(k)
		// A hook may have unmapped one of the pages after both were validated.
		// The access is already in flight, so the byte reads as zero instead
		// of faulting half way through.
		if p := m.lookup(a >> PageBits); p != nil && p.data != nil {
			v |= uint64(p.data[a&pageMask]) << (8 * k)
		}
	}
	return v
}

// pageData is p's backing array, or the shared zero page when p has never been
// written. Never write through the result.
func pageData(p *page) *[PageSize]byte {
	if p.data == nil {
		return &zeroPage
	}
	return p.data
}

func (m *Memory) writeSlow(addr uint64, size int, v uint64) {
	if a := untag(addr); a != addr {
		m.WriteN(a, size, v)
		return
	}
	off := addr & pageMask
	if off <= PageSize-uint64(size) {
		vpn := addr >> PageBits
		p := m.guestPage(MemWrite, addr, size, int64(v))
		hooked := len(m.whooks) != 0 && hooksCoverPage(m.whooks, vpn)
		if hooked {
			callMemHooks(m.whooks, addr, size, int64(v))
			p = m.guestPage(MemWrite, addr, size, int64(v)) // the hook may have remapped it
		}
		data := m.writable(vpn, p)
		if !hooked {
			m.wtlb[vpn&tlbMask] = tlbEntry{vpn, data}
		}
		storeN(data[off:], size, v)
		return
	}
	m.guestPage(MemWrite, addr, size, int64(v))
	m.guestPage(MemWrite, (addr|pageMask)+1, size, int64(v))
	if len(m.whooks) != 0 {
		callMemHooks(m.whooks, addr, size, int64(v))
	}
	for k := 0; k < size; k++ {
		a := addr + uint64(k)
		vpn := a >> PageBits
		p := m.lookup(vpn)
		if p == nil { // unmapped by a hook mid-access; drop the byte
			continue
		}
		m.writable(vpn, p)[a&pageMask] = byte(v >> (8 * k))
	}
}

func loadN(b []byte, size int) uint64 {
	switch size {
	case 1:
		return uint64(b[0])
	case 2:
		return uint64(binary.LittleEndian.Uint16(b))
	case 4:
		return uint64(binary.LittleEndian.Uint32(b))
	default:
		return binary.LittleEndian.Uint64(b)
	}
}

func storeN(b []byte, size int, v uint64) {
	switch size {
	case 1:
		b[0] = byte(v)
	case 2:
		binary.LittleEndian.PutUint16(b, uint16(v))
	case 4:
		binary.LittleEndian.PutUint32(b, uint32(v))
	default:
		binary.LittleEndian.PutUint64(b, v)
	}
}

// Fast paths: a TLB hit on an access that stays inside one page.

func (m *Memory) Read8(a uint64) uint8 {
	if e := &m.rtlb[(a>>PageBits)&tlbMask]; e.vpn == a>>PageBits {
		return e.data[a&pageMask]
	}
	return uint8(m.readSlow(a, 1))
}

func (m *Memory) Read16(a uint64) uint16 {
	if e := &m.rtlb[(a>>PageBits)&tlbMask]; e.vpn == a>>PageBits && a&pageMask <= PageSize-2 {
		return binary.LittleEndian.Uint16(e.data[a&pageMask:])
	}
	return uint16(m.readSlow(a, 2))
}

func (m *Memory) Read32(a uint64) uint32 {
	if e := &m.rtlb[(a>>PageBits)&tlbMask]; e.vpn == a>>PageBits && a&pageMask <= PageSize-4 {
		return binary.LittleEndian.Uint32(e.data[a&pageMask:])
	}
	return uint32(m.readSlow(a, 4))
}

func (m *Memory) Read64(a uint64) uint64 {
	if e := &m.rtlb[(a>>PageBits)&tlbMask]; e.vpn == a>>PageBits && a&pageMask <= PageSize-8 {
		return binary.LittleEndian.Uint64(e.data[a&pageMask:])
	}
	return m.readSlow(a, 8)
}

func (m *Memory) Write8(a uint64, v uint8) {
	if e := &m.wtlb[(a>>PageBits)&tlbMask]; e.vpn == a>>PageBits {
		e.data[a&pageMask] = v
		return
	}
	m.writeSlow(a, 1, uint64(v))
}

func (m *Memory) Write16(a uint64, v uint16) {
	if e := &m.wtlb[(a>>PageBits)&tlbMask]; e.vpn == a>>PageBits && a&pageMask <= PageSize-2 {
		binary.LittleEndian.PutUint16(e.data[a&pageMask:], v)
		return
	}
	m.writeSlow(a, 2, uint64(v))
}

func (m *Memory) Write32(a uint64, v uint32) {
	if e := &m.wtlb[(a>>PageBits)&tlbMask]; e.vpn == a>>PageBits && a&pageMask <= PageSize-4 {
		binary.LittleEndian.PutUint32(e.data[a&pageMask:], v)
		return
	}
	m.writeSlow(a, 4, uint64(v))
}

func (m *Memory) Write64(a uint64, v uint64) {
	if e := &m.wtlb[(a>>PageBits)&tlbMask]; e.vpn == a>>PageBits && a&pageMask <= PageSize-8 {
		binary.LittleEndian.PutUint64(e.data[a&pageMask:], v)
		return
	}
	m.writeSlow(a, 8, v)
}

// Readable is the memory of the n bytes at a, if they can be read with no more ado:
// in one page, read before, with no hook on reads. Otherwise it is nil.
func (m *Memory) Readable(a uint64, n uint32) []byte {
	if e := &m.rtlb[(a>>PageBits)&tlbMask]; e.vpn == a>>PageBits && a&pageMask+uint64(n) <= PageSize {
		return e.data[a&pageMask:][:n]
	}
	return nil
}

// Writable is Readable for writing.
func (m *Memory) Writable(a uint64, n uint32) []byte {
	if e := &m.wtlb[(a>>PageBits)&tlbMask]; e.vpn == a>>PageBits && a&pageMask+uint64(n) <= PageSize {
		return e.data[a&pageMask:][:n]
	}
	return nil
}

// ReadN / WriteN take the access size at run time (1, 2, 4 or 8 bytes).
func (m *Memory) ReadN(a uint64, size int) uint64 {
	switch size {
	case 1:
		return uint64(m.Read8(a))
	case 2:
		return uint64(m.Read16(a))
	case 4:
		return uint64(m.Read32(a))
	default:
		return m.Read64(a)
	}
}

func (m *Memory) WriteN(a uint64, size int, v uint64) {
	switch size {
	case 1:
		m.Write8(a, uint8(v))
	case 2:
		m.Write16(a, uint16(v))
	case 4:
		m.Write32(a, uint32(v))
	default:
		m.Write64(a, v)
	}
}

// CheckWrite validates a guest store of size bytes at addr without performing
// it, so a multi-part store (pairs, vectors, DC ZVA) can't fault half-way.
func (m *Memory) CheckWrite(addr uint64, size int) {
	m.guestPage(MemWrite, addr, size, 0)
	if last := addr + uint64(size) - 1; last>>PageBits != addr>>PageBits {
		m.guestPage(MemWrite, last, size, 0)
	}
}

// ---- hooks -------------------------------------------------------------------

func (m *Memory) AddInvalidHook(fn InvalidHookFunc) func() {
	h := &invalidHook{fn}
	m.invalid = append(m.invalid, h)
	return func() {
		out := make([]*invalidHook, 0, len(m.invalid))
		for _, x := range m.invalid {
			if x != h {
				out = append(out, x)
			}
		}
		m.invalid = out
	}
}

// AddReadHook / AddWriteHook observe valid accesses in [begin, end]
// (begin > end: everywhere). While any is installed, accesses of that kind
// bypass the TLB so every one reaches the hook.
func (m *Memory) AddReadHook(begin, end uint64, fn MemHookFunc) func() {
	h := &memHook{begin, end, fn}
	m.rhooks = append(m.rhooks, h)
	m.flushTLB()
	return func() { m.rhooks = removeHook(m.rhooks, h) }
}

func (m *Memory) AddWriteHook(begin, end uint64, fn MemHookFunc) func() {
	h := &memHook{begin, end, fn}
	m.whooks = append(m.whooks, h)
	m.flushTLB()
	return func() { m.whooks = removeHook(m.whooks, h) }
}

func removeHook(hs []*memHook, h *memHook) []*memHook {
	out := make([]*memHook, 0, len(hs))
	for _, x := range hs {
		if x != h {
			out = append(out, x)
		}
	}
	return out
}
