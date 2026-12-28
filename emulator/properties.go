package emulator

import (
	"encoding/binary"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// System properties. The base is /dev/__properties__, the shared memory the
// property service of a device fills in; the one bundled is a Nexus 5X's, as in
// unidbg. What Config and SetProperty say goes on top, and /system/build.prop is
// written from the result, so that both ways of looking agree.

const propertyAreaMagic = 0x504f5250

// parsePropertyArea reads the trie of a property area.
func parsePropertyArea(d []byte) map[string]string {
	const header = 128
	out := map[string]string{}
	le := binary.LittleEndian
	if len(d) < header+20 || le.Uint32(d[8:]) != propertyAreaMagic {
		return out
	}
	// at bounds-checks an offset, which is relative to the end of the header.
	at := func(off uint32, n int) []byte {
		if i := header + int(off); i+n <= len(d) {
			return d[i : i+n]
		}
		return nil
	}
	cstr := func(b []byte) string { s, _, _ := strings.Cut(string(b), "\x00"); return s }
	seen := map[uint32]bool{}
	var walk func(off uint32, prefix string)
	walk = func(off uint32, prefix string) {
		node := at(off, 20)
		if node == nil || seen[off] {
			return
		}
		seen[off] = true
		name := at(off+20, int(node[0]))
		if name == nil {
			return
		}
		full := prefix + string(name)
		prop, left, right, children := le.Uint32(node[4:]), le.Uint32(node[8:]), le.Uint32(node[12:]), le.Uint32(node[16:])
		if left != 0 {
			walk(left, prefix)
		}
		if prop != 0 {
			if v := at(prop+4, propValueMax); v != nil {
				out[full] = cstr(v)
			}
		}
		if children != 0 {
			walk(children, full+".")
		}
		if right != 0 {
			walk(right, prefix)
		}
	}
	if children := le.Uint32(d[header+16:]); children != 0 {
		walk(children, "")
	}
	return out
}

func (e *Emulator) loadProperties() {
	area, _ := e.fs.Read("/dev/__properties__")
	e.baseProps = parsePropertyArea(area)
	for name := range e.baseProps {
		// The serial number of the device the area was taken from is nobody's
		// business, and would be every emulator's.
		if strings.HasSuffix(name, "serialno") {
			delete(e.baseProps, name)
		}
	}
	e.fs.SetGen("/system/build.prop", func() []byte {
		var b strings.Builder
		b.WriteString("# begin build properties\n")
		for _, name := range e.propertyNames() {
			if v, ok := e.GetProperty(name); ok && (strings.HasPrefix(name, "ro.build.") || strings.HasPrefix(name, "ro.product.")) {
				fmt.Fprintf(&b, "%s=%s\n", name, v)
			}
		}
		b.WriteString("# end build properties\n")
		return []byte(b.String())
	})
}

func (e *Emulator) propertyNames() []string {
	names := map[string]bool{}
	for _, m := range []map[string]string{e.baseProps, e.cfg.Properties, e.props} {
		for name := range m {
			names[name] = true
		}
	}
	return slices.Sorted(maps.Keys(names))
}
