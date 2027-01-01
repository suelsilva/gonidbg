// Package loader parses an Android ELF shared object, for ARM64 or ARM, into a backend-
// agnostic load plan: segments to map, relocations to apply, symbols to
// export/import, and init functions to run. It is the data layer of the
// dynamic linker — applying the plan against guest memory lives in the linker
// once a CPU backend is wired up. Pure stdlib (debug/elf), no cgo.
package loader

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"fmt"
	"os"
	"sort"
)

// Segment is one PT_LOAD region copied into guest memory at Vaddr+base.
type Segment struct {
	Vaddr   uint64
	FileSz  uint64
	MemSz   uint64 // MemSz>FileSz => zero-fill (.bss)
	Off     uint64
	Flags   elf.ProgFlag // R/W/X
	Aligned uint64       // page-aligned size
}

// Reloc is one dynamic relocation entry, with its addend wherever it was.
type Reloc struct {
	Offset uint64 // where to patch (image-relative)
	Type   uint32 // R_AARCH64_* or R_ARM_*, by Image.Machine
	Sym    uint32 // index into dynamic symbol table (0 = none)
	Addend int64
}

// Sym is a dynamic symbol (imported when Undef, else exported).
type Sym struct {
	Version string // that it was linked with, or that it defines; "" if none
	Name    string
	Value   uint64
	Size    uint64
	Undef   bool
	// Absolute marks SHN_ABS symbols, whose Value is a literal constant rather
	// than an image-relative address — adding the load bias to one is wrong.
	// Version pseudo-symbols ("LIBC", "LIBC_PRIVATE") are the common case.
	Absolute bool
	Bind     elf.SymBind
	Type     elf.SymType
}

// AddrSym is a pre-sorted address-to-symbol entry used for O(log N)
// deterministic reverse lookup (including local .symtab symbols when present).
type AddrSym struct {
	Offset  uint64
	Size    uint64
	Name    string
	Thumb   bool // a function in Thumb code
	bind    elf.SymBind
	dynamic bool // of the table that the linker reads, unlike what only a debugger does
}

// Image is the parsed, ready-to-map representation of one .so.
type Image struct {
	Path          string
	Machine       elf.Machine
	Segments      []Segment
	Relocs        []Reloc
	Syms          []Sym // indexed identically to ELF .dynsym
	AddrSyms      []AddrSym
	widest        uint64 // the size of the largest of them
	Imports       []string
	Exports       map[string]uint64 // name -> image-relative addr
	IFuncs        map[string]bool   // those of Exports that are the address of a resolver (Linking.Choose)
	InitArray     []uint64          // RAW .init_array contents (often all 0 on AArch64 — RELA addends hold the real pointers; read post-relocation from memory instead)
	InitArrayAddr uint64            // image-relative vaddr of .init_array
	InitArrayLen  int               // number of entries
	Init          uint64            // DT_INIT (0 if none)
	Soname        string            // DT_SONAME (if present)
	Needed        []string
	Symbolic      bool   // linked with -Bsymbolic: its own symbols come first
	LoadSpan      uint64 // total virtual span to reserve

	// PT_TLS: the initial contents (image-relative) and size of the thread-local
	// block. TLSMemSz is 0 if there is none.
	TLSAddr, TLSFileSz, TLSMemSz, TLSAlign uint64

	// PT_ARM_EXIDX: the index of the exception tables, image-relative. 32 bits only.
	ExidxAddr, ExidxSize uint64

	// PT_GNU_EH_FRAME: the table that finds the entries of .eh_frame, image-relative.
	EhFrameHdrAddr uint64

	// PT_GNU_RELRO: what is only written while linking, image-relative.
	RelroAddr, RelroEnd uint64

	// Hidden has those of Exports that only who asks for their version may have.
	Hidden      map[string]bool
	versions    map[string]uint16 // the index of each version that it defines
	definitions map[string][]definition

	// The dynamic section and the program headers, image-relative.
	Dynamic                  map[elf.DynTag]uint64 // the first of each tag
	DynamicAddr, HeadersAddr uint64
	HeadersCount             int
	GuardedCode              bool // GNU_PROPERTY_AARCH64_FEATURE_1_BTI

	raw    []byte // cached file image to avoid re-reading on Map
	sealed bool   // nobody can write to raw, which others have too
}

// exportable reports whether a defined dynamic symbol belongs in Exports, i.e.
// whether its Value is an image-relative address another module may bind to.
//
// Three kinds get filtered out, all of which used to be exported and then had
// the load bias added to them:
//
//   - SHN_ABS: version pseudo-symbols like "LIBC"/"LIBC_PRIVATE", whose value is
//     a constant (usually 0, so they registered as base+0);
//   - STB_LOCAL: not externally visible by definition;
//   - STT_TLS: the value is an offset into the TLS block, not the image.
func exportable(bind elf.SymBind, typ elf.SymType, absolute bool) bool {
	if absolute || typ == elf.STT_TLS {
		return false
	}
	return bind == elf.STB_GLOBAL || bind == elf.STB_WEAK
}

// Parse reads the ELF from disk and builds the Image. base is not applied here;
// all addresses are image-relative (load bias added at map time).
func Parse(path string) (*Image, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseBytes(path, raw)
}

// ParseBytes parses an ELF shared object from an in-memory byte slice.
func ParseBytes(path string, raw []byte) (img *Image, err error) {
	defer func() { // debug/elf says of itself that it is not for files that somebody made to break it
		if x := recover(); x != nil {
			img, err = nil, fmt.Errorf("%s is damaged: %v", path, x)
		}
	}()
	return parseBytes(path, raw)
}

func parseBytes(path string, raw []byte) (*Image, error) {
	f, err := elf.NewFile(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer f.Close()

	img := &Image{
		Path:    path,
		Machine: f.Machine,
		Exports: map[string]uint64{},
		raw:     raw,
	}
	dynInfo, err := newDynInfo(f)
	if err != nil {
		return nil, err
	}
	img.Needed = dynInfo.strings(elf.DT_NEEDED)
	img.Symbolic = len(dynInfo.values(elf.DT_SYMBOLIC)) > 0 || dynInfo.value(elf.DT_FLAGS)&uint64(elf.DF_SYMBOLIC) != 0
	if sn := dynInfo.strings(elf.DT_SONAME); len(sn) > 0 {
		img.Soname = sn[0]
	}

	img.Dynamic = dynInfo.all()
	img.HeadersAddr, img.HeadersCount = headersOf(raw, f)

	var maxEnd uint64
	for _, p := range f.Progs {
		if p.Type == elf.PT_TLS {
			img.TLSAddr, img.TLSFileSz, img.TLSMemSz, img.TLSAlign = p.Vaddr, p.Filesz, p.Memsz, max(p.Align, 1)
		}
		if p.Type == elf.PT_DYNAMIC {
			img.DynamicAddr = p.Vaddr
		}
		if p.Type == ptGNUProperty && f.Machine == elf.EM_AARCH64 {
			img.GuardedCode = guardedCode(p)
		}
		if p.Type == elf.PT_GNU_EH_FRAME {
			img.EhFrameHdrAddr = p.Vaddr
		}
		if p.Type == elf.PT_GNU_RELRO {
			img.RelroAddr, img.RelroEnd = p.Vaddr, p.Vaddr+p.Memsz
		}
		if p.Type == ptARMExidx {
			img.ExidxAddr, img.ExidxSize = p.Vaddr, p.Filesz
		}
		if p.Type != elf.PT_LOAD {
			continue
		}
		seg := Segment{
			Vaddr: p.Vaddr, FileSz: p.Filesz, MemSz: p.Memsz,
			Off: p.Off, Flags: p.Flags, Aligned: pageUp(p.Vaddr+p.Memsz) - pageDown(p.Vaddr),
		}
		img.Segments = append(img.Segments, seg)
		if end := p.Vaddr + p.Memsz; end > maxEnd {
			maxEnd = end
		}
	}
	img.LoadSpan = pageUp(maxEnd)

	// Dynamic symbols (index-aligned with relocation r_sym).
	dyn, err := dynInfo.symbols()
	if dynInfo.fromPT && err != nil {
		return nil, err
	}
	if err == nil {
		// debug/elf drops the null symbol at index 0; r_sym indexes the real
		// table, so prepend a placeholder to realign.
		img.Syms = append(img.Syms, Sym{Name: ""})
		for _, s := range dyn {
			undef := s.Section == elf.SHN_UNDEF
			bind, typ := elf.ST_BIND(s.Info), elf.ST_TYPE(s.Info)
			abs := s.Section == elf.SHN_ABS
			img.Syms = append(img.Syms, Sym{
				Name: s.Name, Value: s.Value, Size: s.Size, Undef: undef,
				Absolute: abs, Bind: bind, Type: typ,
			})
			switch {
			case s.Name == "":
			case undef:
				img.Imports = append(img.Imports, s.Name)
			case exportable(bind, typ, abs):
				img.Exports[s.Name] = s.Value
				if typ == sttGNUIfunc {
					if img.IFuncs == nil {
						img.IFuncs = map[string]bool{}
					}
					img.IFuncs[s.Name] = true
				}
				d := addrSym(f, s)
				d.dynamic = true
				img.AddrSyms = append(img.AddrSyms, d)
			}
		}
	}
	// Also harvest local function/object symbols from .symtab when unstripped,
	// strictly for reverse diagnostics (Exports stays strictly .dynsym).
	if symtab, err := f.Symbols(); err == nil {
		for _, s := range symtab {
			if s.Name == "" || s.Section == elf.SHN_UNDEF || s.Section == elf.SHN_ABS {
				continue
			}
			typ := elf.ST_TYPE(s.Info)
			if typ != elf.STT_FUNC && typ != elf.STT_OBJECT && typ != elf.STT_NOTYPE {
				continue
			}
			// Filter the mapping symbols ($x, $a, $t, $d, $x.1, ...).
			if s.Name[0] == '$' {
				continue
			}
			img.AddrSyms = append(img.AddrSyms, addrSym(f, s))
		}
	}
	img.readVersions(dynInfo)
	img.AddrSyms = dedupeAddrSyms(img.AddrSyms)
	for _, s := range img.AddrSyms {
		img.widest = max(img.widest, s.Size)
	}

	// Relocations: parse each section manually (we need r_sym + type). Beyond
	// plain SHT_RELA this must cover the compressed encodings the NDK emits by
	// default — see packed.go. Skipping them is silent: the library loads with
	// its relative relocations unapplied.
	c, implicit := classOf(f), implicitAddendFunc(f)
	for _, sec := range f.Sections {
		switch sec.Type {
		case elf.SHT_RELA, elf.SHT_REL, shtAndroidRela, shtAndroidRel, shtRelr, shtAndroidRelr:
		default:
			continue // don't pay sec.Data() on .text and friends
		}
		data, err := sec.Data()
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", sec.Name, err)
		}
		switch sec.Type {
		case elf.SHT_RELA:
			img.Relocs = append(img.Relocs, c.relocs(data, true, nil)...)
		case shtAndroidRela, shtAndroidRel:
			var impl func(uint64) int64
			if sec.Type == shtAndroidRel {
				impl = implicit
			}
			rs, err := c.decodeAPS2(data, impl)
			if err != nil {
				return nil, fmt.Errorf("read %s: %w", sec.Name, err)
			}
			img.Relocs = append(img.Relocs, rs...)
		case shtRelr, shtAndroidRelr:
			img.Relocs = append(img.Relocs, c.decodeRELR(data, implicit)...)
		case elf.SHT_REL:
			img.Relocs = append(img.Relocs, c.relocs(data, false, implicit)...)
		}
	}
	// Fallback for section-header-stripped ELFs: read relocation tables from PT_DYNAMIC.
	if len(img.Relocs) == 0 {
		if err := parseDynamicRelocs(dynInfo, img, implicit); err != nil {
			return nil, err
		}
	}

	// init_array
	img.Init = dynInfo.value(elf.DT_INIT)
	for _, sec := range f.Sections {
		if sec.Type == elf.SHT_INIT_ARRAY {
			img.InitArrayAddr = sec.Addr
			img.InitArrayLen = int(sec.Size) / c.word
			data, err := sec.Data()
			if err != nil {
				return nil, err
			}
			img.InitArray = c.words(data)
		}
	}
	// Fallback for section-header-stripped ELFs: DT_INIT_ARRAY + DT_INIT_ARRAYSZ.
	if img.InitArrayLen == 0 {
		if va, sz := dynInfo.value(elf.DT_INIT_ARRAY), dynInfo.value(elf.DT_INIT_ARRAYSZ); va != 0 && sz >= uint64(c.word) {
			img.InitArrayAddr = va
			img.InitArrayLen = int(sz) / c.word
			img.InitArray = c.words(readVaddr(f, va, sz))
		}
	}
	return img, nil
}

const ptGNUProperty = elf.PT_LOOS + 0x474e553

// guardedCode reports whether a note says that the code has BTI where branches land.
func guardedCode(p *elf.Prog) bool {
	b := make([]byte, min(p.Filesz, 4096))
	if _, err := p.ReadAt(b, 0); err != nil || len(b) < 16 {
		return false
	}
	le := binary.LittleEndian
	const property, feature, bti = 5, 0xc0000000, 1
	if le.Uint32(b) != 4 || le.Uint32(b[8:]) != property || string(b[12:16]) != "GNU\x00" {
		return false
	}
	for b = b[16:min(len(b), 16+int(le.Uint32(b[4:])))]; len(b) >= 12; {
		n := int(le.Uint32(b[4:]))
		if le.Uint32(b) == feature && n == 4 {
			return le.Uint32(b[8:])&bti != 0
		}
		b = b[min(len(b), 8+(n+7)&^7):]
	}
	return false
}

// headersOf is where the program headers are once the library is loaded.
func headersOf(raw []byte, f *elf.File) (at uint64, n int) {
	off := uint64(binary.LittleEndian.Uint32(raw[28:]))
	if f.Class == elf.ELFCLASS64 {
		off = binary.LittleEndian.Uint64(raw[32:])
	}
	for _, p := range f.Progs {
		if p.Type == elf.PT_LOAD && off >= p.Off && off < p.Off+p.Filesz {
			return p.Vaddr + off - p.Off, len(f.Progs)
		}
	}
	return 0, len(f.Progs)
}

// ptARMExidx is PT_ARM_EXIDX. The number means something else in other machines.
const ptARMExidx = elf.PT_LOPROC + 1

func (c class) words(data []byte) (out []uint64) {
	for ; len(data) >= c.word; data = data[c.word:] {
		out = append(out, c.uint(data))
	}
	return out
}

func bindRank(b elf.SymBind) int {
	switch b {
	case elf.STB_GLOBAL:
		return 0
	case elf.STB_WEAK:
		return 1
	default:
		return 2
	}
}

// addrSym says where a symbol is: the value of a Thumb function has bit 0 set.
func addrSym(f *elf.File, s elf.Symbol) AddrSym {
	a := AddrSym{Offset: s.Value, Size: s.Size, Name: s.Name, bind: elf.ST_BIND(s.Info)}
	if f.Machine == elf.EM_ARM && elf.ST_TYPE(s.Info) == elf.STT_FUNC {
		a.Offset, a.Thumb = s.Value&^1, s.Value&1 != 0
	}
	return a
}

func dedupeAddrSyms(in []AddrSym) []AddrSym {
	if len(in) == 0 {
		return nil
	}
	sort.Slice(in, func(i, j int) bool {
		if in[i].Offset != in[j].Offset {
			return in[i].Offset < in[j].Offset
		}
		if in[i].dynamic != in[j].dynamic {
			return in[i].dynamic
		}
		ri, rj := bindRank(in[i].bind), bindRank(in[j].bind)
		if ri != rj {
			return ri < rj
		}
		return in[i].Name < in[j].Name
	})
	out := in[:0]
	for _, s := range in {
		if len(out) > 0 && out[len(out)-1].Offset == s.Offset {
			continue
		}
		out = append(out, s)
	}
	return out
}

// SymAt finds the nearest symbol at or before image-relative offset rel in O(log N)
// time.
func (img *Image) SymAt(rel uint64) (s AddrSym, ok bool) {
	if len(img.AddrSyms) == 0 {
		// Fallback for manually-constructed Images in unit tests.
		for n, off := range img.Exports {
			if off <= rel && (!ok || off > s.Offset || (off == s.Offset && n < s.Name)) {
				s, ok = AddrSym{Name: n, Offset: off}, true
			}
		}
		return s, ok
	}
	idx := sort.Search(len(img.AddrSyms), func(i int) bool {
		return img.AddrSyms[i].Offset > rel
	})
	if idx == 0 {
		return s, false
	}
	return img.AddrSyms[idx-1], true
}

// SymWith finds the exported symbol that has the image-relative address rel in it, which
// is what dladdr names: neither the one before it nor one that was not exported.
func (img *Image) SymWith(rel uint64) (AddrSym, bool) {
	i := sort.Search(len(img.AddrSyms), func(i int) bool { return img.AddrSyms[i].Offset > rel })
	for i--; i >= 0 && rel-img.AddrSyms[i].Offset < img.widest; i-- {
		if s := img.AddrSyms[i]; s.dynamic && rel-s.Offset < s.Size {
			return s, true
		}
	}
	return AddrSym{}, false
}

func readVaddr(f *elf.File, vaddr, size uint64) []byte {
	if size == 0 || size > 64<<20 {
		return nil
	}
	for _, p := range f.Progs {
		if p.Type != elf.PT_LOAD || vaddr < p.Vaddr || vaddr+size > p.Vaddr+p.Filesz {
			continue
		}
		buf := make([]byte, size)
		if _, err := p.ReadAt(buf, int64(vaddr-p.Vaddr)); err != nil {
			return nil
		}
		return buf
	}
	return nil
}

const (
	dtAndroidRel    elf.DynTag = 0x6000000f
	dtAndroidRelSz  elf.DynTag = 0x60000010
	dtAndroidRela   elf.DynTag = 0x60000011
	dtAndroidRelaSz elf.DynTag = 0x60000012
	dtAndroidRelr   elf.DynTag = 0x6fffe000
	dtAndroidRelrSz elf.DynTag = 0x6fffe001
	dtRelr          elf.DynTag = 36
	dtRelrSz        elf.DynTag = 35
)

func parseDynamicRelocs(di *dynInfo, img *Image, implicit func(uint64) int64) error {
	dynRange := func(addrTag, szTag elf.DynTag) []byte {
		a, s := di.value(addrTag), di.value(szTag)
		if a == 0 || s == 0 {
			return nil
		}
		return readVaddr(di.f, a, s)
	}
	c := di.c
	if d := dynRange(elf.DT_RELA, elf.DT_RELASZ); len(d) > 0 {
		img.Relocs = append(img.Relocs, c.relocs(d, true, nil)...)
	}
	if d := dynRange(elf.DT_REL, elf.DT_RELSZ); len(d) > 0 {
		img.Relocs = append(img.Relocs, c.relocs(d, false, implicit)...)
	}
	if d := dynRange(dtAndroidRela, dtAndroidRelaSz); len(d) > 0 {
		rs, err := c.decodeAPS2(d, nil)
		if err != nil {
			return err
		}
		img.Relocs = append(img.Relocs, rs...)
	}
	if d := dynRange(dtAndroidRel, dtAndroidRelSz); len(d) > 0 {
		rs, err := c.decodeAPS2(d, implicit)
		if err != nil {
			return err
		}
		img.Relocs = append(img.Relocs, rs...)
	}
	if d := dynRange(dtRelr, dtRelrSz); len(d) > 0 {
		img.Relocs = append(img.Relocs, c.decodeRELR(d, implicit)...)
	}
	if d := dynRange(dtAndroidRelr, dtAndroidRelrSz); len(d) > 0 {
		img.Relocs = append(img.Relocs, c.decodeRELR(d, implicit)...)
	}
	if d := dynRange(elf.DT_JMPREL, elf.DT_PLTRELSZ); len(d) > 0 {
		if elf.DynTag(di.value(elf.DT_PLTREL)) == elf.DT_REL {
			img.Relocs = append(img.Relocs, c.relocs(d, false, implicit)...)
		} else {
			img.Relocs = append(img.Relocs, c.relocs(d, true, nil)...)
		}
	}
	return nil
}

// RelocName is the name of a relocation type of this image's machine.
func (img *Image) RelocName(typ uint32) string {
	if img.Machine == elf.EM_ARM {
		return elf.R_ARM(typ).String()
	}
	return elf.R_AARCH64(typ).String()
}

// RelocHistogram counts relocations by type — the linker only needs to
// implement the types that actually appear.
func (img *Image) RelocHistogram() map[uint32]int {
	h := map[uint32]int{}
	for _, r := range img.Relocs {
		h[r.Type]++
	}
	return h
}

// SymbolReloc reports relocations that require resolving an imported symbol
// (GLOB_DAT/JUMP_SLOT/ABS64 with a named undef symbol). These are the only
// ones whose count is bounded by the import surface.
func (img *Image) SymbolRelocCount() int {
	n := 0
	for _, r := range img.Relocs {
		if r.Sym != 0 && int(r.Sym) < len(img.Syms) && img.Syms[r.Sym].Undef {
			n++
		}
	}
	return n
}

func pageUp(x uint64) uint64   { return (x + 0xfff) &^ 0xfff }
func pageDown(x uint64) uint64 { return x &^ 0xfff }
