package emulator

import (
	"debug/elf"
	"slices"
	"strings"
	"testing"
)

var versionABIs = []string{"arm64-v8a", "armeabi-v7a"}

// A library gets the version of a function that it was linked with, by the rules of
// Android's linker, and who asks for none the one that is not hidden.
func TestSymbolVersions(t *testing.T) {
	for _, abi := range versionABIs {
		for lib, want := range map[string]int32{"libuses1.so": 1, "libuses2.so": 2, "libuses3.so": 3} {
			e := bootNDK(t, "versions/"+abi+"/"+lib, nil)
			if r, err := e.CallSymbol("uses"); err != nil || int32(r) != want {
				t.Errorf("%s: %s gets %d, %v", abi, lib, int32(r), err)
			}
			if lib == "libuses1.so" {
				if r, err := e.CallSymbol("old"); err != nil || int32(r) != -1 {
					t.Errorf("%s: the function of long ago gives %d, %v", abi, int32(r), err)
				}
			}
			handle, err := e.CallSymbol("dlopen", e.WriteCStringAlloc("libversions.so"), 0)
			if err != nil || handle == 0 {
				t.Fatal(err)
			}
			ask := func(name, version string) int32 {
				at, err := uint64(0), error(nil)
				if version == "" {
					at, err = e.CallSymbol("dlsym", handle, e.WriteCStringAlloc(name))
				} else {
					at, err = e.CallSymbol("dlvsym", handle, e.WriteCStringAlloc(name), e.WriteCStringAlloc(version))
				}
				if err != nil {
					t.Fatal(err)
				}
				if at == 0 {
					return 0
				}
				r, err := e.CallFunc(at)
				if err != nil {
					t.Fatal(err)
				}
				return int32(r)
			}
			for _, c := range []struct {
				name, version string
				want          int32
			}{{"which", "", 2}, {"which", "V1", 1}, {"which", "V2", 2}, {"which", "V3", 3}, {"which", "V9", 0}, {"gone", "", 0}, {"gone", "V1", -1}, {"gone", "V2", 0}} {
				if got := ask(c.name, c.version); got != c.want {
					t.Errorf("%s: %s of version %q is %d, want %d", abi, c.name, c.version, got, c.want)
				}
			}
		}
	}
}

// The lists that the linker keeps in memory, found as a debugger does.
func TestLinkerRecords(t *testing.T) {
	for _, abi := range versionABIs {
		e := bootNDK(t, "versions/"+abi+"/libuses2.so", nil)
		word := uint64(e.abi.ptr)
		ptr := func(at uint64) uint64 {
			t.Helper()
			b, err := e.be.MemRead(at, word)
			if err != nil {
				t.Fatal(err)
			}
			return uint64(e.abi.long(b)) & e.abi.allOnes()
		}
		aux := func(k uint64) uint64 {
			v, err := e.CallSymbol("getauxval", k)
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		headers, count, size := aux(3), aux(5), aux(4)
		debug, load := uint64(0), uint64(0)
		for i := range count {
			h := headers + i*size
			kind, _ := e.be.MemRead(h, 4)
			at := h + 16 // p_vaddr
			if word == 4 {
				at = h + 8
			}
			switch elf.ProgType(kind[0]) {
			case elf.PT_PHDR:
				load = headers - ptr(at)
			case elf.PT_DYNAMIC:
				for d := load + ptr(at); ptr(d) != 0; d += 2 * word {
					if ptr(d) == dtDebug {
						debug = ptr(d + word)
					}
				}
			}
		}
		if debug == 0 {
			t.Fatalf("%s: no DT_DEBUG in the main program", abi)
		}
		names := map[string]uint64{}
		before := uint64(0)
		for m := ptr(debug + word); m != 0; m = ptr(m + 3*word) {
			name, _ := e.ReadCStr(ptr(m + word))
			names[name] = ptr(m)
			if ptr(m+4*word) != before {
				t.Errorf("%s: %s does not lead back", abi, name)
			}
			before = m
		}
		if len(names) != len(e.modules)+1 {
			t.Errorf("%s: %d libraries of %d: %v", abi, len(names)-1, len(e.modules), names)
		}
		for _, m := range e.modules {
			if names[m.guestPath(e.vm.App())] != m.Base {
				t.Errorf("%s: %s is not there", abi, m.Name)
			}
		}

		handle, _ := e.CallSymbol("dlopen", e.WriteCStringAlloc("libversions.so"), 0)
		m := e.FindModule("libversions.so")
		if e.android.api >= 24 {
			if handle != m.Base {
				t.Errorf("%s: dlopen gives %#x", abi, handle)
			}
			continue
		}
		// What programs of Android 6's time did: a handle is a soinfo.
		at := handle
		if word == 4 {
			if name, _ := e.ReadCStr(handle); name != "libversions.so" {
				t.Errorf("%s: the soinfo is of %q", abi, name)
			}
			at += 128
		}
		phdr, phnum, base, span := ptr(at), ptr(at+word), ptr(at+3*word), ptr(at+4*word)
		if base != m.Base || span != m.Size() || phnum != uint64(m.Img.HeadersCount) {
			t.Errorf("%s: the soinfo says %#x+%#x and %d headers", abi, base, span, phnum)
		}
		if b, _ := e.be.MemRead(phdr, 4); elf.ProgType(b[0]) != elf.PT_PHDR && elf.ProgType(b[0]) != elf.PT_LOAD {
			t.Errorf("%s: no headers at %#x", abi, phdr)
		}
		strtab, symtab := uint64(0), uint64(0)
		if word == 8 {
			strtab, symtab = ptr(at+64), ptr(at+72)
		} else {
			strtab, symtab = ptr(at+4*(5+1+1+2+1+1)), ptr(at+4*(5+1+1+2+1+1+1))
		}
		found := []string{}
		symSize := map[uint64]uint64{8: 24, 4: 16}[word]
		for i := range uint64(12) {
			b, _ := e.be.MemRead(symtab+i*symSize, 4)
			name, _ := e.ReadCStr(strtab + uint64(b[0]) + uint64(b[1])<<8)
			found = append(found, name)
		}
		if !slices.Contains(found, "which") {
			t.Errorf("%s: the symbols are %s", abi, strings.Join(found, " "))
		}
		// link_map_head is the same one that r_debug leads to.
		if lm := handle + e.soinfoMap(); ptr(lm) != m.Base || lm != e.records.maps[e.recordOf(m)] {
			t.Errorf("%s: its link_map is of %#x", abi, ptr(lm))
		}
	}
}
