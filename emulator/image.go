package emulator

import (
	"path"

	"github.com/suelsilva/gonidbg/internal/systems"
)

// setupImage puts in place what the system of this device has.
func (e *Emulator) setupImage() error {
	d := e.cfg.Device
	if d == nil {
		return nil
	}
	m, err := systems.Of(d.Name)
	if m == nil || err != nil {
		return err
	}
	e.fs.Image = m
	links := m.Links()
	for _, p := range systems.Programs { // a phone that runs one kind of process may have one zygote
		if _, there, _ := m.Find(p); !there {
			delete(e.fs.Sealed, p)
		}
	}
	for _, p := range systems.Roots {
		if f, there, _ := m.Find(p); there && f.Dir {
			e.fs.Dirs[p] = true
		} else {
			delete(e.fs.Dirs, p)
		}
	}
	links["/system/vendor"] = "/vendor"
	e.kctx.SetLinks(links)
	return nil
}

// inImage reports whether the system of the phone has a library, by its path.
func (e *Emulator) inImage(p string) bool {
	_, there, _ := e.fs.Image.Find(path.Clean(p))
	return there
}
