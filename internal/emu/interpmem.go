package emu

import (
	"fmt"

	"github.com/suelsilva/gonidbg/internal/arm64"
)

// interpMemory is the memory half of the pure-Go backends, which the interpreters
// of both architectures share.
type interpMemory struct {
	mem   *arm64.Memory
	self  Backend // what hooks are given
	limit uint64  // the end of the address space
}

func (b interpMemory) MemMap(addr, size uint64, prot int) error {
	if addr+size < addr || addr+size > b.limit {
		return fmt.Errorf("mem_map @0x%x+0x%x: outside the address space", addr, size)
	}
	return b.mem.Map(addr, size, prot)
}

// MapImage implements ImageMapper.
func (b interpMemory) MapImage(addr uint64, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	return b.mem.MapImage(addr, data)
}

// MapShared and the others implement SharedMapper.
func (b interpMemory) MapShared(addr uint64, prot int, pages []*SharedPage, private bool) error {
	if end := addr + uint64(len(pages))*arm64.PageSize; end < addr || end > b.limit {
		return fmt.Errorf("mem_map @0x%x: outside the address space", addr)
	}
	return b.mem.MapShared(addr, prot, pages, private)
}

func (b interpMemory) Share(addr uint64, n int) ([]*SharedPage, error) { return b.mem.Share(addr, n) }
func (b interpMemory) SharedMapped(p *SharedPage) bool                 { return b.mem.SharedMapped(p) }
func (b interpMemory) WriteShared(p *SharedPage, off int, src []byte) error {
	return b.mem.WriteShared(p, off, src)
}

func (b interpMemory) SetBeyond(p *SharedPage, beyond bool) { b.mem.SetBeyond(p, beyond) }
func (b interpMemory) Beyond(addr uint64) bool              { return b.mem.Beyond(addr) }

func (b interpMemory) MemUnmap(addr, size uint64) error { return b.mem.Unmap(addr, size) }

func (b interpMemory) MemProtect(addr, size uint64, prot int) error {
	return b.mem.Protect(addr, size, prot)
}

func (b interpMemory) MemWrite(addr uint64, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	return b.mem.HostWrite(addr, data)
}

func (b interpMemory) MemRead(addr uint64, size uint64) ([]byte, error) {
	if size == 0 {
		return nil, nil
	}
	if size > MaxMemReadLen {
		return nil, fmt.Errorf("mem_read @0x%x: size %d exceeds MaxMemReadLen (%d)", addr, size, uint64(MaxMemReadLen))
	}
	buf := make([]byte, size)
	if err := b.mem.HostRead(addr, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func (b interpMemory) HookMemInvalid(fn func(Backend, int, uint64, int, int64) bool) (HookHandle, error) {
	rm := b.mem.AddInvalidHook(func(kind int, addr uint64, size int, value int64) (handled bool) {
		defer guardHook(b.self, "memory")
		return fn(b.self, kind, addr, size, value)
	})
	return funcHook(rm), nil
}

func (b interpMemory) HookMemRead(start, end uint64, fn func(Backend, uint64, int)) (HookHandle, error) {
	rm := b.mem.AddReadHook(start, end, func(addr uint64, size int, _ int64) {
		defer guardHook(b.self, "memory")
		fn(b.self, addr, size)
	})
	return funcHook(rm), nil
}

func (b interpMemory) HookMemWrite(start, end uint64, fn func(Backend, uint64, int, int64)) (HookHandle, error) {
	rm := b.mem.AddWriteHook(start, end, func(addr uint64, size int, value int64) {
		defer guardHook(b.self, "memory")
		fn(b.self, addr, size, value)
	})
	return funcHook(rm), nil
}

// WatchMem implements MemWatcher.
func (b interpMemory) WatchMem(begin, end uint64, reads, writes bool, fn func(addr uint64) bool) HookHandle {
	const widest = 16 // of an access that begins before
	hook := func(addr uint64, size int, _ int64) {
		if addr <= end && addr+uint64(size) > begin && fn(max(addr, begin)) {
			panic(&arm64.Fault{Kind: arm64.MemWatch, Addr: addr, Size: size})
		}
	}
	var handles []func()
	if reads {
		handles = append(handles, b.mem.AddReadHook(begin-min(begin, widest-1), end, hook))
	}
	if writes {
		handles = append(handles, b.mem.AddWriteHook(begin-min(begin, widest-1), end, hook))
	}
	return funcHook(func() {
		for _, remove := range handles {
			remove()
		}
	})
}

// Space and the others implement AddressSpaces.
func (b interpMemory) Space() *Space                                  { return b.mem.Space() }
func (b interpMemory) SwitchSpace(to *Space)                          { b.mem.Switch(to) }
func (b interpMemory) CopySpace(from *Space) *Space                   { return b.mem.Copy(from) }
func (b interpMemory) DropSpace(s *Space)                             { b.mem.Drop(s) }
func (b interpMemory) SharedContents(s *Space) map[*SharedPage][]byte { return b.mem.SharedContents(s) }
func (b interpMemory) SharedAt(addr uint64) *SharedPage               { return b.mem.SharedAt(addr) }

type interpMemSnap struct{ s *arm64.MemSnapshot }

func (m *interpMemSnap) Free() { m.s = nil }

func (b interpMemory) SnapshotMem() (MemSnapshot, error) {
	return &interpMemSnap{s: b.mem.SnapshotPages()}, nil
}

func (b interpMemory) RestoreMem(ms MemSnapshot) error {
	im, ok := ms.(*interpMemSnap)
	if !ok || im.s == nil {
		return fmt.Errorf("emu(interp): invalid memory snapshot")
	}
	b.mem.RestorePages(im.s)
	return nil
}

// FlushCache drops every decoded instruction. The interpreter also drops them
// automatically on any write to the page they came from, so this is only
// needed to match the other backends' contract.
func (b interpMemory) FlushCache() error { b.mem.DropCode(); return nil }
