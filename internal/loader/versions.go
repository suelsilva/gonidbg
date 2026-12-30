package loader

import (
	"debug/elf"
	"encoding/binary"
)

// Versions of symbols: a library can define a symbol more than once, each with the name of
// a version, and who refers to it says which it was linked with.

// definition is one of a symbol's.
type definition struct {
	index  uint16 // of its version; 1 has no name
	hidden bool   // only for who asks for that version
	value  uint64
}

const (
	dtVersym     = elf.DynTag(0x6ffffff0)
	dtVerdef     = elf.DynTag(0x6ffffffc)
	dtVerdefnum  = elf.DynTag(0x6ffffffd)
	dtVerneed    = elf.DynTag(0x6ffffffe)
	dtVerneednum = elf.DynTag(0x6fffffff)

	versionGlobal = 1
	versionHidden = 0x8000
)

// readVersions gives the symbols of img their versions, if the library has any.
func (img *Image) readVersions(d *dynInfo) {
	at := d.value(dtVersym)
	if at == 0 || len(img.Syms) == 0 {
		return
	}
	table := readVaddr(d.f, at, uint64(2*len(img.Syms)))
	if table == nil {
		return
	}
	le := binary.LittleEndian
	names := map[uint16]string{}
	img.versions = map[string]uint16{}
	text := d.str
	if !d.fromPT {
		strtab := readVaddr(d.f, d.value(elf.DT_STRTAB), d.value(elf.DT_STRSZ))
		text = (&dynInfo{strtab: strtab}).str
	}
	for p, n := d.value(dtVerdef), d.value(dtVerdefnum); p != 0 && n > 0; n-- {
		def := readVaddr(d.f, p, 20)
		if def == nil {
			break
		}
		index := le.Uint16(def[4:])
		if aux := readVaddr(d.f, p+uint64(le.Uint32(def[12:])), 4); aux != nil {
			name := text(uint64(le.Uint32(aux)))
			names[index&^versionHidden] = name
			if le.Uint16(def[2:])&1 == 0 { // VER_FLG_BASE is the library itself
				img.versions[name] = index &^ versionHidden
			}
		}
		next := uint64(le.Uint32(def[16:]))
		if next == 0 {
			break
		}
		p += next
	}
	for p, n := d.value(dtVerneed), d.value(dtVerneednum); p != 0 && n > 0; n-- {
		need := readVaddr(d.f, p, 16)
		if need == nil {
			break
		}
		a := p + uint64(le.Uint32(need[8:]))
		for k := le.Uint16(need[2:]); k > 0; k-- {
			aux := readVaddr(d.f, a, 16)
			if aux == nil {
				break
			}
			names[le.Uint16(aux[6:])&^versionHidden] = text(uint64(le.Uint32(aux[8:])))
			next := uint64(le.Uint32(aux[12:]))
			if next == 0 {
				break
			}
			a += next
		}
		next := uint64(le.Uint32(need[12:]))
		if next == 0 {
			break
		}
		p += next
	}
	img.definitions = map[string][]definition{}
	for i := range img.Syms {
		s, v := &img.Syms[i], le.Uint16(table[2*i:])
		if index := v &^ versionHidden; index > versionGlobal {
			s.Version = names[index]
		}
		if s.Undef || s.Name == "" || !exportable(s.Bind, s.Type, s.Absolute) {
			continue
		}
		img.definitions[s.Name] = append(img.definitions[s.Name], definition{v &^ versionHidden, v&versionHidden != 0, s.Value})
	}
	// What Exports has is what is meant when no version is asked for.
	for name, defs := range img.definitions {
		if v, _, ok := img.Find(name, ""); ok {
			img.Exports[name] = v
			continue
		}
		if img.Hidden == nil {
			img.Hidden = map[string]bool{}
		}
		img.Hidden[name] = true
		img.Exports[name] = defs[0].value
	}
}

// Find is where a symbol is, image-relative, for who asks for a version of it, or for none.
// usual says that it is the one of Exports.
func (img *Image) Find(name, version string) (at uint64, usual, ok bool) {
	if img.definitions == nil { // it has no versions: any will do
		v, ok := img.Exports[name]
		return v, true, ok
	}
	want, ok := img.versions[version]
	if !ok {
		want = versionGlobal
	}
	for _, d := range img.definitions[name] {
		if version == "" && !d.hidden || version != "" && d.index == want {
			return d.value, !d.hidden, true
		}
	}
	return 0, false, false
}
