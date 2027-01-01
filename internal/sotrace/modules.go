package sotrace

import (
	"debug/elf"
	"fmt"
	"path/filepath"
	"regexp"

	"github.com/suelsilva/gonidbg/emulator"
)

type modRange struct {
	lo, hi uint64
	ours   bool
	mod    *emulator.Module
}

// Faixa em que o gonidbg põe as entradas das funções que ele mesmo atende.
const stubLo, stubHi = 0x60000000, 0x60100000

// indexStubs descobre a que função corresponde cada entrada atendida pelo gonidbg.
func (t *Tracer) indexStubs() error {
	table := func(ptr uint64, n int, put func(i int, addr uint64)) error {
		base, err := t.e.ReadPointer(ptr)
		if err != nil {
			return err
		}
		for i := 0; i < n; i++ {
			a, err := t.e.ReadPointer(base + uint64(i)*t.ptr)
			if err != nil {
				return err
			}
			put(i, a)
		}
		return nil
	}
	if err := table(t.e.JNIEnv(), 233, func(_ int, a uint64) { t.jniStubs[a] = true }); err != nil {
		return fmt.Errorf("ler a tabela JNI: %w", err)
	}
	vm := map[int]string{3: "DestroyJavaVM", 4: "AttachCurrentThread", 5: "DetachCurrentThread", 6: "GetEnv"}
	if err := table(t.e.JavaVM(), 8, func(i int, a uint64) {
		if n := vm[i]; n != "" {
			t.vmStubs[a] = n
		}
	}); err != nil {
		return fmt.Errorf("ler a tabela JavaVM: %w", err)
	}
	for name, f := range funcs {
		if a, ok := t.e.Sym(name); ok && f.watch {
			t.watch[t.plain(a)] = name
		}
	}
	// As que o gonidbg atende em Go no lugar da biblioteca do Android têm a entrada fora dela.
	for _, m := range t.e.Modules() {
		for name := range m.Img.Exports {
			if a, ok := t.e.Sym(name); ok && a >= stubLo && a < stubHi {
				t.hostStubs[a] = name
			}
		}
	}
	return nil
}

// kuserPage é a página de rotinas que o kernel dá a todo processo de 32 bits.
const kuserPage = 0xffff0000

// sdkDir é a pasta das bibliotecas de cada versão do Android: android/sdk23/lib64, android/sdk34/lib...
var sdkDir = regexp.MustCompile(`(^|/)android/sdk\d+/lib(64)?$`)

// isSystem separa as bibliotecas do Android, que só atendem, das que vieram com a .so.
func isSystem(m *emulator.Module) bool {
	if p := m.Path(); p != "" {
		return sdkDir.MatchString(filepath.ToSlash(filepath.Dir(p)))
	}
	switch m.Name {
	case "libc.so", "libm.so", "libdl.so", "liblog.so", "libz.so", "libc++.so", "libstdc++.so", "libcrypto.so", "libssl.so", "libandroid.so":
		return true
	}
	return false
}

func (t *Tracer) rangeOf(pc uint64) modRange {
	if pc >= t.last.lo && pc < t.last.hi {
		return t.last
	}
	r := modRange{lo: pc &^ 0xfff, hi: pc&^0xfff + 0x1000, ours: true} // fora de módulo: código gerado na memória
	if pc >= stubLo && pc < stubHi {
		r = modRange{lo: stubLo, hi: stubHi}
	} else if t.is32() && r.lo == kuserPage {
		r.ours = false
	} else if m := t.e.ModuleAt(pc); m != nil {
		r = modRange{lo: m.Base, hi: m.End(), ours: !isSystem(m), mod: m}
	}
	t.last = r
	return r
}

// where escreve um endereço como biblioteca+deslocamento, do jeito que se procura no IDA ou no Ghidra.
func (t *Tracer) where(pc uint64) string {
	if m := t.e.ModuleAt(pc); m != nil {
		return fmt.Sprintf("%s+0x%x", m.Name, pc-m.Base)
	}
	return fmt.Sprintf("memória 0x%x", pc)
}

// exports dá o nome de cada função de outro módulo. Se ela tem vários, prefere os que têm descrição em funcs e, depois, os
// que a .so usa: em 32 bits, abs e labs são a mesma função.
func (t *Tracer) exports(m *emulator.Module) map[uint64]string {
	if n, ok := t.names[m.Name]; ok {
		return n
	}
	used := map[string]bool{}
	if t.main != nil {
		for _, name := range t.main.Img.Imports {
			used[name] = true
		}
	}
	out := make(map[uint64]string, len(m.Img.Exports))
	for name, off := range m.Img.Exports {
		off = t.plain(off)
		old, dup := out[off]
		rank := func(name string) (n int) {
			if _, known := funcs[name]; known {
				n = 2
			}
			if used[name] {
				n++
			}
			return n
		}
		if a, b := rank(name), rank(old); !dup || a > b || a == b && (len(name) < len(old) || len(name) == len(old) && name < old) {
			out[off] = name
		}
	}
	t.names[m.Name] = out
	return out
}

func executable(m *emulator.Module, addr uint64) bool {
	off := addr - m.Base
	for _, s := range m.Img.Segments {
		if s.Flags&elf.PF_X != 0 && off >= s.Vaddr && off < s.Vaddr+s.MemSz {
			return true
		}
	}
	return false
}
