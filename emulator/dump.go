package emulator

import (
	"errors"
	"os"
	"strings"

	"github.com/suelsilva/gonidbg/internal/loader"
)

// DumpModule writes a library to a file as it is in memory, for one that decrypts itself
// once it is loaded. It can be disassembled, or loaded again: what the linker changed is as
// in the original.
func (e *Emulator) DumpModule(m *Module, path string) error {
	b, err := e.ModuleBytes(m)
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

// ModuleBytes is what DumpModule writes.
func (e *Emulator) ModuleBytes(m *Module) ([]byte, error) {
	if m == nil || m.Img == nil {
		return nil, errors.New("no module")
	}
	raw, err := e.moduleFile(m)
	if err != nil {
		return nil, err
	}
	img, err := loader.ParseBytes(m.Name, raw)
	if err != nil {
		return nil, err
	}
	return img.Rebuild(func(s loader.Segment, into []byte) error {
		// A page may have been left without permissions: its bytes stay those of the file.
		at := m.Base + s.Vaddr
		for len(into) > 0 {
			n := min(uint64(len(into)), 0x1000-at&0xfff)
			if b, err := e.be.MemRead(at, n); err == nil {
				copy(into, b)
			}
			into, at = into[n:], at+n
		}
		return nil
	})
}

// moduleFile reads the file that a library came from.
func (e *Emulator) moduleFile(m *Module) ([]byte, error) {
	if m.file != nil {
		return m.file, nil
	}
	if entry, inAPK := strings.CutPrefix(m.path, apkPath); inAPK {
		return e.vm.ReadAPK(entry)
	}
	return os.ReadFile(m.path)
}
