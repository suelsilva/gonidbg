package kernel

import (
	"maps"
	"sort"
	"strings"

	"github.com/suelsilva/gonidbg/internal/emu"
	"github.com/suelsilva/gonidbg/internal/memory"
)

// Mappings of files: those with MAP_SHARED of one file see each other, and read and write
// see them. One with MAP_PRIVATE sees them until it is written to, page by page.
//
// A file of the overlay is a []byte, and what is mapped of it is pages of the engine. The
// pages are right while they are mapped: whoever is to read the bytes gets them from
// there first (pull), and whoever changes the bytes puts them there too (push). On an
// engine that cannot have a page at two addresses, each mapping is a copy.

const (
	mapShared = 0x01
	pageSize  = memory.PageSize
)

// filePages are the pages of a file that are mapped, by their number in it.
type filePages map[uint64]*emu.SharedPage

func (c *Context) mapper() emu.SharedMapper {
	m, _ := c.B.(emu.SharedMapper)
	return m
}

// mapPages maps length bytes of the file of key, from offset on.
func (c *Context) mapPages(key string, addr, length, offset uint64, prot int, private bool) error {
	have := c.shared[key]
	if have == nil {
		have = filePages{}
	}
	c.extent(key)
	data := c.wfiles[key]
	pages := make([]*emu.SharedPage, 0, length/pageSize)
	for n := offset / pageSize; n < (offset+length)/pageSize; n++ {
		p := have[n]
		if p == nil {
			p = &emu.SharedPage{}
			have[n] = p
			c.mapper().SetBeyond(p, n*pageSize >= uint64(len(data)))
			if at := n * pageSize; at < uint64(len(data)) {
				if err := c.mapper().WriteShared(p, 0, data[at:min(at+pageSize, uint64(len(data)))]); err != nil {
					return err
				}
			}
		}
		pages = append(pages, p)
	}
	if err := c.mapper().MapShared(addr, prot, pages, private); err != nil {
		return err
	}
	if c.shared == nil {
		c.shared = map[string]filePages{}
	}
	c.shared[key] = have
	return nil
}

// extent marks the mapped pages that are after the end of a file, which a program that uses
// them is told with SIGBUS, and those that no longer are.
func (c *Context) extent(key string) {
	size := uint64(len(c.wfiles[key]))
	for n, p := range c.shared[key] {
		c.mapper().SetBeyond(p, n*pageSize >= size)
	}
}

// mapBeyond maps what a private mapping of a file has after its end.
func (c *Context) mapBeyond(addr, length uint64, prot int) error {
	if c.nowhere == nil {
		c.nowhere = &emu.SharedPage{}
		c.mapper().SetBeyond(c.nowhere, true)
	}
	pages := make([]*emu.SharedPage, length/pageSize)
	for i := range pages {
		pages[i] = c.nowhere
	}
	return c.mapper().MapShared(addr, prot, pages, true)
}

// pull brings to the bytes of a file what was written through its mappings. What is
// beyond the end of the file is of nobody.
func (c *Context) pull(key string) {
	data := c.wfiles[key]
	for n, p := range c.shared[key] {
		if at := n * pageSize; at < uint64(len(data)) {
			p.Read(0, data[at:min(at+pageSize, uint64(len(data)))])
		}
	}
}

// push takes to the mappings of a file its bytes from one position to another. There are
// zeros after its end.
func (c *Context) push(key string, from, to int64) {
	if len(c.shared[key]) > 0 {
		c.extent(key)
	}
	data := c.wfiles[key]
	for n, p := range c.shared[key] {
		lo, hi := max(from, int64(n*pageSize)), min(to, int64(n+1)*pageSize)
		if lo >= hi {
			continue
		}
		b := make([]byte, hi-lo)
		if lo < int64(len(data)) {
			copy(b, data[lo:])
		}
		_ = c.mapper().WriteShared(p, int(lo-int64(n*pageSize)), b)
	}
}

// moveShared follows a file to another key of the overlay.
func (c *Context) moveShared(from, to string) {
	if pages, ok := c.shared[from]; ok {
		delete(c.shared, from)
		c.shared[to] = pages
	}
}

// beforeUnmap and afterUnmap go around any unmapping: what the pages have must reach the
// file while they still can be found, and those that are nowhere are forgotten.
func (c *Context) beforeUnmap() {
	for key := range c.shared {
		c.pull(key)
	}
}

// hasFile reports whether something in a range may be of c.shared.
func (c *Context) hasFile(addr, end uint64) bool {
	if len(c.shared) == 0 || c.Mem == nil {
		return len(c.shared) != 0
	}
	regs := c.Mem.Regions()
	i := sort.Search(len(regs), func(i int) bool { return regs[i].End() > addr })
	for ; i < len(regs) && regs[i].Addr < end; i++ {
		if regs[i].File.Path != "" {
			return true
		}
	}
	return false
}

func (c *Context) afterUnmap() {
	for key, pages := range c.shared {
		maps.DeleteFunc(pages, func(_ uint64, p *emu.SharedPage) bool { return !c.mapper().SharedMapped(p) })
		if len(pages) == 0 {
			delete(c.shared, key)
		}
	}
}

func copyShared(in map[string]filePages) map[string]filePages {
	if in == nil {
		return nil
	}
	out := make(map[string]filePages, len(in))
	for key, pages := range in {
		out[key] = maps.Clone(pages)
	}
	return out
}

// keyOf finds the file that a page is of.
func (c *Context) keyOf(p *emu.SharedPage) (key string, n uint64, ok bool) {
	for key, pages := range c.shared {
		for n, q := range pages {
			if q == p {
				return key, n, true
			}
		}
	}
	return "", 0, false
}

// mapped is what a mapping of f shows of it in /proc/self/maps, and the accesses that
// mprotect cannot give it.
func (f *openFile) mapped(shared bool, offset uint64) memory.File {
	path := f.name()
	if f.isAshmem() {
		path = "/dev/ashmem"
		if f.ashName != "" {
			path += "/" + f.ashName
		}
		path += " (deleted)"
	}
	m := memory.File{Path: path, Offset: offset, Shared: shared, Denied: f.ashTaken}
	if shared && f.flags&(oWRONLY|oRDWR) == 0 {
		m.Denied |= emu.ProtWrite
	}
	return m
}

func (f *openFile) isAshmem() bool {
	return f.unlinkedFrom == "/dev/ashmem" && strings.HasPrefix(f.path, orphanPrefix)
}

// remapShared is mremap for shared pages: the pages go, or stay as well if the old size
// was 0. It reports false for a mapping that is not shared.
func (c *Context) remapShared(addr, oldLen, newLen uint64, mayMove bool) (int64, bool) {
	if c.Mem == nil || c.mapper() == nil {
		return 0, false
	}
	r, ok := c.Mem.Find(addr)
	if !ok || !r.File.Shared {
		return 0, false
	}
	if !mayMove {
		return -ENOMEM, true
	}
	have := min(max(oldLen, pageSize), r.End()-addr)
	if oldLen == 0 {
		have = min(newLen, r.End()-addr)
	}
	pages, err := c.mapper().Share(addr, int(have/pageSize))
	if err != nil {
		return -EFAULT, true
	}
	key, first, ofFile := c.keyOf(pages[0])
	at := c.Mem.Mmap(newLen, r.Prot, r.Desc)
	if at == 0 {
		return -ENOMEM, true
	}
	if ofFile {
		err = c.mapPages(key, at, newLen, first*pageSize, r.Prot, false)
	} else {
		for uint64(len(pages)) < newLen/pageSize {
			pages = append(pages, &emu.SharedPage{})
		}
		err = c.mapper().MapShared(at, r.Prot, pages, false)
	}
	if err != nil {
		c.Mem.Munmap(at, newLen)
		return -ENOMEM, true
	}
	file := r.File
	file.Offset += addr - r.Addr
	c.Mem.SetFile(at, file)
	c.unmapRange(addr, oldLen)
	return int64(at), true
}
