package loader

import (
	"debug/elf"
	"encoding/binary"
	"fmt"
	"os"

	"github.com/suelsilva/gonidbg/internal/emu"
	"slices"
)

// Resolver maps an imported symbol name to a guest address (e.g. a bionic
// export or an SVC trampoline). ok=false means unresolved.
type Resolver func(s Sym, ref Ref) (addr uint64, ok bool)

// Ref is why the linker asks for a symbol.
type Ref int

const (
	// Import: the library cannot do without it.
	Import Ref = iota
	// WeakImport: ok=false unless there is a genuine definition, so the linker can
	// bind it to 0 as the ABI requires.
	WeakImport
	// Defined: the library has it, but one that is searched before may have it too
	// and then takes its place. ok=false if none does.
	Defined
	// CopySource: the variable a COPY relocation takes its contents from, which is
	// not the one of the library that asks.
	CopySource
)

// DropLinkData frees what only linking needs: the file contents, the relocations
// and the symbol table they index. For a large library that is a good part of
// what a booted emulator would otherwise hold on to, once per instance. Exports
// and AddrSyms, which lookups use, stay.
func (img *Image) DropLinkData() { img.raw, img.Relocs, img.Syms, img.InitArray = nil, nil, nil, nil }

// TLS is where a library's thread-local variables live: Offset bytes above every
// thread's TPIDR_EL0. All of it is static, so all the access models come down to
// knowing the offset.
type TLS struct {
	Offset uint64
	// DescResolver is guest code for TLS descriptors: it returns the second word
	// of the descriptor X0 points to, changing no other register.
	DescResolver uint64
}

// Linking is what Relocate needs from outside the image.
type Linking struct {
	TLS     TLS
	Resolve Resolver
	// Choose calls the resolver of an IFUNC, guest code that says which of several
	// implementations fits the processor, and returns its answer.
	Choose func(resolver uint64) (uint64, error)
}

// sttGNUIfunc marks a symbol whose value is the address of such a resolver.
const sttGNUIfunc = elf.SymType(10)

// in says whether the file has all of the segment.
func (s Segment) in(raw []byte) bool {
	n := uint64(len(raw))
	return s.Off <= n && s.FileSz <= n-s.Off
}

// Map puts the image's PT_LOAD segments into the backend at `base`, writable until
// Relocate is done with them.
func (img *Image) Map(be emu.Backend, base uint64) error {
	raw := img.raw
	if len(raw) == 0 {
		var err error
		raw, err = os.ReadFile(img.Path)
		if err != nil {
			return fmt.Errorf("read %s: %w", img.Path, err)
		}
	}

	// Copy file contents (MemSz>FileSz => .bss zeroed automatically since fresh
	// guest pages read as 0).
	for _, s := range img.Segments {
		va := base + pageDown(s.Vaddr)
		sz := pageUp(s.Vaddr+s.MemSz) - pageDown(s.Vaddr)
		if err := be.MemMap(va, sz, emu.ProtRead|emu.ProtWrite|emu.ProtExec); err != nil {
			return fmt.Errorf("map seg @0x%x: %w", va, err)
		}
		if s.FileSz > 0 {
			if !s.in(raw) {
				return fmt.Errorf("segment @0x%x exceeds file size", s.Vaddr)
			}
			write := be.MemWrite
			if b, ok := be.(emu.ImageMapper); ok && img.sealed {
				write = b.MapImage // and what is not sealed is copied
			}
			if err := write(base+s.Vaddr, raw[s.Off:s.Off+s.FileSz]); err != nil {
				return fmt.Errorf("write seg @0x%x: %w", base+s.Vaddr, err)
			}
		}
	}

	return nil
}

// Relocate performs all dynamic relocations of an image that Map put at `base`.
// After this the module's code/data is live in guest memory; init_array still needs
// to be executed by the caller.
func (img *Image) Relocate(be emu.Backend, base uint64, with Linking) error {
	l := linker{img, be, base, with}
	relocate := l.arm64
	irelative := uint32(rAArch64Irelative)
	if img.Machine == elf.EM_ARM {
		relocate = l.arm32
		irelative = rARMIrelative
	}
	for _, r := range img.Relocs {
		if r.Type == irelative {
			continue
		}
		if err := relocate(r); err != nil {
			return err
		}
	}
	// These run code of the image, which may need any of the others.
	for _, r := range img.Relocs {
		if r.Type != irelative {
			continue
		}
		addr, err := with.Choose(base + uint64(r.Addend))
		if err != nil {
			return err
		}
		put := put64
		if img.Machine == elf.EM_ARM {
			put = func(be emu.Backend, at, v uint64) error { return put32(be, at, uint32(v)) }
		}
		if err := put(be, base+r.Offset, addr); err != nil {
			return err
		}
	}

	// Re-protect segments to their declared permissions.
	for _, s := range img.Segments {
		va := base + pageDown(s.Vaddr)
		sz := pageUp(s.Vaddr+s.MemSz) - pageDown(s.Vaddr)
		if err := be.MemProtect(va, sz, protOf(s.Flags)); err != nil {
			return fmt.Errorf("protect seg @0x%x: %w", va, err)
		}
	}
	return nil
}

// The relocations whose addend is the address of an IFUNC's resolver, for one that has
// no symbol.
const (
	rAArch64Irelative = 1032
	rARMIrelative     = 160
)

// linker is a Relocate in progress.
type linker struct {
	img  *Image
	be   emu.Backend
	base uint64
	Linking
}

func (l *linker) arm64(r Reloc) error {
	target, addend := l.base+r.Offset, uint64(r.Addend)
	switch typ := elf.R_AARCH64(r.Type); typ {
	case elf.R_AARCH64_NONE:
		return nil
	case elf.R_AARCH64_RELATIVE:
		return put64(l.be, target, l.base+addend)
	case elf.R_AARCH64_GLOB_DAT, elf.R_AARCH64_JUMP_SLOT, elf.R_AARCH64_ABS64,
		elf.R_AARCH64_ABS32, elf.R_AARCH64_PREL32, elf.R_AARCH64_PREL64:
		val, err := l.img.symValue(r.Sym, l.base, l.Linking)
		if err != nil {
			return err
		}
		val += addend
		if typ == elf.R_AARCH64_PREL32 || typ == elf.R_AARCH64_PREL64 {
			val -= target
		}
		if typ == elf.R_AARCH64_ABS32 || typ == elf.R_AARCH64_PREL32 {
			return put32(l.be, target, uint32(val))
		}
		return put64(l.be, target, val)
	case elf.R_AARCH64_COPY:
		return l.copyObject(r)
	case elf.R_AARCH64_TLS_TPREL64, elf.R_AARCH64_TLS_DTPREL64, elf.R_AARCH64_TLSDESC:
		off, err := l.img.tlsValue(r)
		if err != nil {
			return err
		}
		if typ != elf.R_AARCH64_TLS_DTPREL64 {
			off += l.TLS.Offset
		}
		if typ == elf.R_AARCH64_TLSDESC {
			if err := put64(l.be, target, l.TLS.DescResolver); err != nil {
				return err
			}
			target += 8
		}
		return put64(l.be, target, off)
	case elf.R_AARCH64_TLS_DTPMOD64:
		// The module number that __tls_get_addr gets back: here, the offset.
		return put64(l.be, target, l.TLS.Offset)
	default:
		return fmt.Errorf("unhandled reloc type %s at 0x%x", typ, r.Offset)
	}
}

// arm32 is for tables without addends (REL): r.Addend is the word that was there.
// As bionic does, that only counts where it means something: a lazily bound
// JUMP_SLOT has the address of the PLT in it.
func (l *linker) arm32(r Reloc) error {
	target, addend := l.base+r.Offset, uint64(r.Addend)
	switch typ := elf.R_ARM(r.Type); typ {
	case elf.R_ARM_NONE:
		return nil
	case elf.R_ARM_RELATIVE:
		return put32(l.be, target, uint32(l.base+addend))
	case elf.R_ARM_GLOB_DAT, elf.R_ARM_JUMP_SLOT, elf.R_ARM_ABS32, elf.R_ARM_REL32:
		val, err := l.img.symValue(r.Sym, l.base, l.Linking)
		if err != nil {
			return err
		}
		if typ == elf.R_ARM_ABS32 || typ == elf.R_ARM_REL32 {
			val += addend
		}
		if typ == elf.R_ARM_REL32 {
			val -= target
		}
		return put32(l.be, target, uint32(val))
	case elf.R_ARM_COPY:
		return l.copyObject(r)
	case elf.R_ARM_TLS_TPOFF32, elf.R_ARM_TLS_DTPOFF32:
		off, err := l.img.tlsValue(r)
		if err != nil {
			return err
		}
		if typ == elf.R_ARM_TLS_TPOFF32 {
			off += l.TLS.Offset
		}
		return put32(l.be, target, uint32(off))
	case elf.R_ARM_TLS_DTPMOD32:
		return put32(l.be, target, uint32(l.TLS.Offset))
	default:
		return fmt.Errorf("unhandled reloc type %s at 0x%x", typ, r.Offset)
	}
}

// copyObject services a COPY relocation: the initial contents of a variable that
// is defined elsewhere.
func (l *linker) copyObject(r Reloc) error {
	if int(r.Sym) >= len(l.img.Syms) || l.Resolve == nil {
		return nil
	}
	s := l.img.Syms[r.Sym]
	src, ok := l.Resolve(s, CopySource)
	if s.Size == 0 || !ok || src == 0 {
		return nil
	}
	data, err := l.be.MemRead(src, s.Size)
	if err != nil {
		return nil
	}
	return l.be.MemWrite(l.base+r.Offset, data)
}

// tlsValue is the offset in the module's TLS block that a relocation refers to.
func (img *Image) tlsValue(r Reloc) (uint64, error) {
	if int(r.Sym) >= len(img.Syms) {
		return uint64(r.Addend), nil
	}
	s := img.Syms[r.Sym]
	if s.Undef && s.Name != "" {
		return 0, fmt.Errorf("thread-local variable %q of another library", s.Name)
	}
	return s.Value + uint64(r.Addend), nil
}

// symValue resolves a relocation's symbol: defined symbols => base+value, unless
// another library takes precedence; imported (undef) => via the resolver.
func (img *Image) symValue(sym uint32, base uint64, with Linking) (uint64, error) {
	resolve := with.Resolve
	if int(sym) >= len(img.Syms) {
		return 0, fmt.Errorf("reloc sym index %d out of range", sym)
	}
	s := img.Syms[sym]
	if !s.Undef {
		if s.Absolute {
			return s.Value, nil // SHN_ABS: not relative to the load bias
		}
		if resolve != nil && !img.Symbolic && s.Name != "" && exportable(s.Bind, s.Type, false) {
			if v, ok := resolve(s, Defined); ok {
				return v, nil
			}
		}
		if s.Type == sttGNUIfunc {
			return with.Choose(base + s.Value)
		}
		return base + s.Value, nil
	}
	weak := s.Bind == elf.STB_WEAK
	if resolve != nil {
		ref := Import
		if weak {
			ref = WeakImport
		}
		if v, ok := resolve(s, ref); ok {
			return v, nil
		}
	}
	// An unresolved *weak* undefined symbol binds to 0 — that is the whole point
	// of a weak reference, and the canonical `if (&sym) sym();` probe depends on
	// it. Failing the link instead breaks libraries that legitimately reference
	// optional libc (__cxa_thread_atexit_impl, getauxval) or the classic
	// __gmon_start__ / _ITM_* stubs nothing ever defines.
	if weak {
		return 0, nil
	}
	return 0, fmt.Errorf("unresolved import %q", s.Name)
}

func put64(be emu.Backend, addr, val uint64) error {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], val)
	return be.MemWrite(addr, b[:])
}

func put32(be emu.Backend, addr uint64, val uint32) error {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], val)
	return be.MemWrite(addr, b[:])
}

func protOf(f elf.ProgFlag) int {
	p := 0
	if f&elf.PF_R != 0 {
		p |= emu.ProtRead
	}
	if f&elf.PF_W != 0 {
		p |= emu.ProtWrite
	}
	if f&elf.PF_X != 0 {
		p |= emu.ProtExec
	}
	return p
}

const rARMTLSDesc = 13 // R_ARM_TLS_DESC

// Rebuild gives the file with the segments as read says that they are in memory, except for
// what the linker writes: that stays as in the file, for it to be linked again.
func (img *Image) Rebuild(read func(s Segment, into []byte) error) ([]byte, error) {
	if len(img.raw) == 0 {
		return nil, fmt.Errorf("%s: its file is no longer at hand", img.Path)
	}
	out := slices.Clone(img.raw)
	for _, s := range img.Segments {
		if !s.in(out) {
			return nil, fmt.Errorf("%s: a segment goes past its end", img.Path)
		}
		if err := read(s, out[s.Off:s.Off+s.FileSz]); err != nil {
			return nil, err
		}
	}
	word := uint64(8)
	if img.Machine == elf.EM_ARM {
		word = 4
	}
	keep := func(at, n uint64) {
		for _, s := range img.Segments {
			if at >= s.Vaddr && at < s.Vaddr+s.FileSz {
				from := s.Off + at - s.Vaddr
				to := min(from+n, s.Off+s.FileSz)
				copy(out[from:to], img.raw[from:to])
			}
		}
	}
	for _, r := range img.Relocs {
		n := word
		if img.Machine == elf.EM_AARCH64 && r.Type == uint32(elf.R_AARCH64_TLSDESC) || img.Machine == elf.EM_ARM && r.Type == rARMTLSDesc {
			n *= 2
		}
		keep(r.Offset, n)
	}
	return out, nil
}
