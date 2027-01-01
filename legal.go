// Package gonidbg has the licence of the project and the notices that whoever distributes
// it, or a program made with it, has to pass on. What runs libraries is in emulator.
package gonidbg

import (
	_ "embed"
	"io"
	"io/fs"

	"github.com/suelsilva/gonidbg/assets"
)

//go:embed LICENSE
var license string

//go:embed NOTICE
var notice string

// WriteLicenses writes the licence, the notice and those of the bundled libraries.
func WriteLicenses(w io.Writer) error {
	const line = "\n================================================================================\n\n"
	if _, err := io.WriteString(w, notice+line+license); err != nil {
		return err
	}
	return fs.WalkDir(assets.Licenses, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		text, err := assets.Licenses.ReadFile(p)
		if err != nil {
			return err
		}
		_, err = io.WriteString(w, line+"assets/"+p+"\n\n"+string(text))
		return err
	})
}
