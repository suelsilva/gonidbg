package loader

import (
	"debug/elf"
	"encoding/binary"
)

// class has what differs between the files of 64 and of 32 bits: the sizes of the
// tables' entries, and how relocations are told apart.
type class struct {
	word     int // bytes in an address
	symSize  int
	relative uint32 // R_*_RELATIVE
}

var (
	class64 = class{word: 8, symSize: 24, relative: uint32(elf.R_AARCH64_RELATIVE)}
	class32 = class{word: 4, symSize: 16, relative: uint32(elf.R_ARM_RELATIVE)}
)

func classOf(f *elf.File) class {
	if f.Class == elf.ELFCLASS32 {
		return class32
	}
	return class64
}

func (c class) uint(b []byte) uint64 {
	if c.word == 4 {
		return uint64(binary.LittleEndian.Uint32(b))
	}
	return binary.LittleEndian.Uint64(b)
}

func (c class) int(b []byte) int64 {
	if c.word == 4 {
		return int64(int32(binary.LittleEndian.Uint32(b)))
	}
	return int64(binary.LittleEndian.Uint64(b))
}

// info splits r_info.
func (c class) info(v uint64) (typ, sym uint32) {
	if c.word == 4 {
		return uint32(v & 0xff), uint32(v) >> 8
	}
	return uint32(v), uint32(v >> 32)
}

// relocs decodes a table of Elf_Rel or Elf_Rela.
func (c class) relocs(data []byte, addends bool, implicit func(vaddr uint64) int64) []Reloc {
	size := 2 * c.word
	if addends {
		size += c.word
	}
	out := make([]Reloc, 0, len(data)/size)
	for ; len(data) >= size; data = data[size:] {
		r := Reloc{Offset: c.uint(data)}
		r.Type, r.Sym = c.info(c.uint(data[c.word:]))
		switch {
		case addends:
			r.Addend = c.int(data[2*c.word:])
		case implicit != nil:
			r.Addend = implicit(r.Offset)
		}
		out = append(out, r)
	}
	return out
}

// symbol decodes an Elf_Sym; str looks its name up.
func (c class) symbol(e []byte, str func(uint64) string) elf.Symbol {
	le := binary.LittleEndian
	s := elf.Symbol{Name: str(uint64(le.Uint32(e)))}
	if c.word == 4 {
		s.Value, s.Size = uint64(le.Uint32(e[4:])), uint64(le.Uint32(e[8:]))
		s.Info, s.Other, s.Section = e[12], e[13], elf.SectionIndex(le.Uint16(e[14:]))
		return s
	}
	s.Info, s.Other, s.Section = e[4], e[5], elf.SectionIndex(le.Uint16(e[6:]))
	s.Value, s.Size = le.Uint64(e[8:]), le.Uint64(e[16:])
	return s
}
