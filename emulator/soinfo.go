package emulator

import (
	"debug/elf"
	"encoding/binary"
	"maps"
	"slices"

	"github.com/suelsilva/gonidbg/internal/emu"
	"github.com/suelsilva/gonidbg/internal/memory"
)

// What the linker keeps in memory about the libraries, for a program that looks there
// instead of asking: the list for debuggers (r_debug), which the main program's DT_DEBUG
// leads to, and on Android 6 its own, whose elements are what dlopen returns.

// linkRecords is where they are.
type linkRecords struct {
	program uint64            // the image of app_process
	rdebug  uint64            // struct r_debug
	maps    map[string]uint64 // struct link_map, by the path of the library; "" is the program
	infos   map[string]uint64 // struct soinfo, on Android 6
}

func (r linkRecords) clone() linkRecords {
	r.maps, r.infos = maps.Clone(r.maps), maps.Clone(r.infos)
	return r
}

const (
	dtDebug = 21

	soinfoLinked, soinfoGNUHash, soinfoNew = 1, 0x40, 0x40000000
	soinfoSize                             = 512
)

// fields writes a structure: numbers of the size of a pointer, unless they have another.
type fields struct {
	abi *abi
	b   []byte
}

func (f *fields) ptr(v ...uint64) *fields {
	for _, x := range v {
		if len(f.b)%int(f.abi.ptr) != 0 {
			f.b = append(f.b, make([]byte, int(f.abi.ptr)-len(f.b)%int(f.abi.ptr))...)
		}
		f.b = f.abi.appendPointer(f.b, x)
	}
	return f
}

func (f *fields) u32(v ...uint32) *fields {
	for _, x := range v {
		f.b = append(f.b, make([]byte, -len(f.b)&3)...)
		f.b = binary.LittleEndian.AppendUint32(f.b, x)
	}
	return f
}

func (f *fields) flag(v bool) *fields {
	n := byte(0)
	if v {
		n = 1
	}
	f.b = append(f.b, n)
	return f
}

// programImage puts what a debugger, or getauxval, finds of the main program: headers, and
// a dynamic section with DT_DEBUG.
func (e *Emulator) programImage() {
	r := &e.records
	r.maps, r.infos = map[string]uint64{}, map[string]uint64{}
	path := "/system/bin/app_process64"
	class, machine, headers, entry := byte(elf.ELFCLASS64), elf.EM_AARCH64, 64, 56
	if e.abi.ptr == 4 {
		path, class, machine, headers, entry = "/system/bin/app_process32", byte(elf.ELFCLASS32), elf.EM_ARM, 52, 32
	}
	const size, dynamic, code = 0x1000, 0x200, 0x400
	at := e.Alloc(size, emu.ProtRead|emu.ProtWrite)
	if at == 0 {
		return
	}
	r.program, r.rdebug = at, e.Alloc(uint64(5*e.abi.ptr), emu.ProtRead|emu.ProtWrite)
	f := &fields{abi: e.abi, b: []byte{0x7f, 'E', 'L', 'F', class, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0}}
	half := func(v ...uint16) {
		for _, x := range v {
			f.b = binary.LittleEndian.AppendUint16(f.b, x)
		}
	}
	const count = 3
	half(uint16(elf.ET_DYN), uint16(machine))
	f.u32(1).ptr(code, uint64(headers), 0).u32(0)
	half(uint16(headers), uint16(entry), count, 0, 0, 0)
	program := func(kind elf.ProgType, flags elf.ProgFlag, from, n, align uint64) {
		if e.abi.ptr == 8 {
			f.u32(uint32(kind), uint32(flags)).ptr(from, from, from, n, n, align)
		} else {
			f.u32(uint32(kind)).ptr(from, from, from, n, n).u32(uint32(flags)).ptr(align)
		}
	}
	program(elf.PT_PHDR, elf.PF_R, uint64(headers), uint64(count*entry), uint64(e.abi.ptr))
	program(elf.PT_LOAD, elf.PF_R|elf.PF_X, 0, size, 0x1000)
	program(elf.PT_DYNAMIC, elf.PF_R|elf.PF_W, dynamic, uint64(4*e.abi.ptr), uint64(e.abi.ptr))
	f.b = append(f.b, make([]byte, dynamic-len(f.b))...)
	f.ptr(dtDebug, r.rdebug, 0, 0)
	_ = e.be.MemWrite(at, f.b)
	_ = e.be.MemProtect(at, size, emu.ProtRead)
	e.mem.SetFile(at, memory.File{Path: path})
	for k, v := range map[uint64]uint64{3: at + uint64(headers), 5: count, 9: at + code} { // AT_PHDR, AT_PHNUM, AT_ENTRY
		if _, asked := e.cfg.Auxv[k]; !asked {
			e.auxv[k] = v
		}
	}
	e.publish()
}

// linkMap is where the link_map of a library is, or of the program.
func (e *Emulator) linkMap(path string) uint64 {
	if at := e.records.maps[path]; at != 0 {
		return at
	}
	n := uint64(5 * e.abi.ptr)
	at := uint64(0)
	if e.android.api < 24 && path != "" { // inside the soinfo
		info := e.Alloc(soinfoSize, emu.ProtRead|emu.ProtWrite)
		e.records.infos[path] = info
		at = info + e.soinfoMap()
	} else {
		at = e.Alloc(n, emu.ProtRead|emu.ProtWrite)
	}
	e.records.maps[path] = at
	return at
}

// soinfoMap is where a soinfo has its link_map.
func (e *Emulator) soinfoMap() uint64 {
	if e.abi.ptr == 4 {
		return 128 + 4*(5+1+1+2+1+1+2+4+1+4+8+2+1)
	}
	return 8 * (5 + 1 + 1 + 1 + 2 + 4 + 4 + 8 + 1)
}

// soinfo is where that of a library is; 0 since Android 7, where it is nobody's business.
func (e *Emulator) soinfo(m *Module) uint64 { return e.records.infos[e.recordOf(m)] }

func (e *Emulator) recordOf(m *Module) string {
	if m.path != "" {
		return m.path
	}
	return "memory:" + m.Name
}

// publish writes the lists as the libraries are now.
func (e *Emulator) publish() {
	r := &e.records
	if r.program == 0 {
		return
	}
	stop := e.ensureHostStub("rtld_db_dlactivity", func(*Emulator, emu.Backend) {})
	keep := map[string]bool{"": true}
	names := []string{""}
	for _, m := range e.modules {
		name := e.recordOf(m)
		if !keep[name] {
			keep[name] = true
			names = append(names, name)
		}
	}
	for name := range r.maps {
		if !keep[name] {
			delete(r.maps, name)
			delete(r.infos, name)
		}
	}
	place := func(i int) uint64 {
		if i < 0 || i >= len(names) {
			return 0
		}
		return e.linkMap(names[i])
	}
	for i, name := range names {
		load, path, dynamic := r.program, "/system/bin/app_process64", r.program+0x200
		if e.abi.ptr == 4 {
			path = "/system/bin/app_process32"
		}
		var m *Module
		if name != "" {
			m = e.modules[slices.IndexFunc(e.modules, func(m *Module) bool { return e.recordOf(m) == name })]
			load, path, dynamic = m.Base, m.guestPath(e.vm.App()), m.Base+m.Img.DynamicAddr
		}
		f := &fields{abi: e.abi}
		_ = e.be.MemWrite(place(i), f.ptr(load, e.internDlStr(path), dynamic, place(i+1), place(i-1)).b)
		if at := r.infos[name]; at != 0 {
			next := uint64(0)
			if i+1 < len(names) {
				next = place(i+1) - e.soinfoMap()
			}
			e.writeSoinfo(at, m, next)
		}
	}
	d := &fields{abi: e.abi}
	_ = e.be.MemWrite(r.rdebug, d.u32(1).ptr(place(0), stop).u32(0).ptr(0).b)
}

// writeSoinfo writes a struct soinfo of Android 6, but for what is C++'s own at its end.
// The link_map in the middle is written by publish.
func (e *Emulator) writeSoinfo(at uint64, m *Module, next uint64) {
	d := m.Img.Dynamic
	address := func(tag elf.DynTag) uint64 {
		if v := d[tag]; v != 0 {
			return m.Base + v
		}
		return 0
	}
	word := uint64(e.abi.ptr)
	flags := uint32(soinfoLinked | soinfoNew)
	var hash [4]uint32 // DT_HASH: nbucket and nchain; DT_GNU_HASH has what is after the soname
	if t := address(elf.DT_HASH); t != 0 {
		if b, err := e.be.MemRead(t, 8); err == nil {
			hash[0], hash[1] = binary.LittleEndian.Uint32(b), binary.LittleEndian.Uint32(b[4:])
		}
	}
	if d[elf.DT_GNU_HASH] != 0 {
		flags |= soinfoGNUHash
	}
	f := &fields{abi: e.abi}
	old := e.abi.ptr == 4
	if old {
		name := make([]byte, 128)
		copy(name[:127], m.Name)
		f.b = name
	}
	f.ptr(m.Base+m.Img.HeadersAddr, uint64(m.Img.HeadersCount), 0, m.Base, m.Size())
	if old {
		f.u32(0)
	}
	f.ptr(m.Base + m.Img.DynamicAddr)
	if old {
		f.u32(0, 0)
	}
	f.ptr(next).u32(flags)
	bucket := address(elf.DT_HASH)
	if bucket != 0 {
		bucket += 8
	}
	f.ptr(address(elf.DT_STRTAB), address(elf.DT_SYMTAB), uint64(hash[0]), uint64(hash[1]), bucket)
	if bucket != 0 {
		bucket += 4 * uint64(hash[0])
	}
	f.ptr(bucket)
	if old {
		f.ptr(address(elf.DT_PLTGOT)).ptr(address(elf.DT_JMPREL), d[elf.DT_PLTRELSZ]/8, address(elf.DT_REL), d[elf.DT_RELSZ]/8)
	} else {
		f.ptr(address(elf.DT_JMPREL), d[elf.DT_PLTRELSZ]/24, address(elf.DT_RELA), d[elf.DT_RELASZ]/24)
	}
	for _, t := range [][2]elf.DynTag{{elf.DT_PREINIT_ARRAY, elf.DT_PREINIT_ARRAYSZ}, {elf.DT_INIT_ARRAY, elf.DT_INIT_ARRAYSZ}, {elf.DT_FINI_ARRAY, elf.DT_FINI_ARRAYSZ}} {
		f.ptr(address(t[0]), d[t[1]]/word)
	}
	f.ptr(address(elf.DT_INIT), address(elf.DT_FINI))
	if old {
		exidx := uint64(0)
		if m.Img.ExidxSize != 0 {
			exidx = m.Base + m.Img.ExidxAddr
		}
		f.ptr(exidx, m.Img.ExidxSize/8)
	}
	f.ptr(1) // the references
	_ = e.be.MemWrite(at, f.b)
	after := &fields{abi: e.abi}
	after.flag(true).ptr(m.Base)
	if old {
		after.flag(false)
	}
	after.flag(m.Img.Symbolic).u32(2) // the version of the structure
	_ = e.be.MemWrite(at+uint64(len(f.b))+5*word, after.b)
}
