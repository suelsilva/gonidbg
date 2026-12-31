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

// genericProps are the properties of a device that is nobody's: AOSP's own product
// aosp_arm64, of the sources of android14-release (build/make: target/product/aosp_arm64.mk,
// core/build_id.mk, core/version_defaults.mk), and what init sets for any. A real
// device's are for the user to give, in Config.Properties.
var genericProps = map[string]string{
	"ro.build.version.sdk": "34", "ro.build.version.release": "14", "ro.build.version.release_or_codename": "14", "ro.build.version.release_or_preview_display": "14",
	"ro.build.version.codename": "REL", "ro.build.version.all_codenames": "REL", "ro.build.version.incremental": "eng.generic.20231105",
	"ro.build.version.security_patch": "2023-11-01", "ro.build.version.preview_sdk": "0", "ro.build.version.preview_sdk_fingerprint": "REL",
	"ro.build.version.base_os": "", "ro.build.version.min_supported_target_sdk": "28",
	"ro.build.id": "UP1A.231105.003", "ro.build.display.id": "aosp_arm64-userdebug 14 UP1A.231105.003 eng.generic.20231105 test-keys",
	"ro.build.type": "userdebug", "ro.build.tags": "test-keys", "ro.build.user": "generic", "ro.build.host": "generic",
	"ro.build.date": "Sun Nov  5 00:00:00 UTC 2023", "ro.build.date.utc": "1699142400", "ro.build.flavor": "aosp_arm64-userdebug", "ro.build.product": "generic_arm64",
	"ro.build.characteristics": "default", "ro.build.description": "aosp_arm64-userdebug 14 UP1A.231105.003 eng.generic.20231105 test-keys",
	"ro.build.fingerprint": genericFingerprint, "ro.system.build.fingerprint": genericFingerprint, "ro.vendor.build.fingerprint": genericFingerprint,
	"ro.product.model": "AOSP on ARM64", "ro.product.brand": "Android", "ro.product.name": "aosp_arm64", "ro.product.device": "generic_arm64",
	"ro.product.manufacturer": "unknown", "ro.product.locale": "en-US", "ro.product.first_api_level": "34",
	"ro.product.cpu.abi": "arm64-v8a", "ro.product.cpu.abilist": "arm64-v8a,armeabi-v7a,armeabi", "ro.product.cpu.abilist32": "armeabi-v7a,armeabi",
	"ro.product.cpu.abilist64": "arm64-v8a", "ro.system.build.version.sdk": "34", "ro.vendor.build.version.sdk": "34", "ro.vndk.version": "34",
	"ro.bootloader": "unknown", "ro.baseband": "unknown", "ro.hardware": "unknown", "ro.bootmode": "unknown", "ro.boot.veritymode": "enforcing",
	"ro.debuggable": "1", "ro.secure": "1", "ro.adb.secure": "1", "ro.crypto.state": "encrypted", "ro.crypto.type": "file", "ro.treble.enabled": "true",
	"ro.apex.updatable": "true", "ro.zygote": "zygote64_32", "ro.opengles.version": "196610", "ro.dalvik.vm.native.bridge": "0",
	"dalvik.vm.isa.arm64.variant": "generic", "dalvik.vm.heapsize": "512m", "dalvik.vm.heapgrowthlimit": "192m", "persist.sys.timezone": "GMT",
	"init.svc.zygote": "running", "sys.boot_completed": "1", "dev.bootcomplete": "1", "debug.atrace.tags.enableflags": "0",
}

const genericFingerprint = "Android/aosp_arm64/generic_arm64:14/UP1A.231105.003/eng.generic.20231105:userdebug/test-keys"

func genericProperties() map[string]string {
	props := maps.Clone(genericProps)
	for _, what := range []string{"model", "brand", "name", "device", "manufacturer"} { // each partition says it again
		for _, partition := range []string{"system", "vendor", "odm", "product", "system_ext"} {
			props["ro.product."+partition+"."+what] = props["ro.product."+what]
		}
	}
	return props
}

func (e *Emulator) loadProperties() {
	if d := e.cfg.Device; d != nil {
		e.baseProps = maps.Clone(d.Properties)
		for _, name := range d.Hidden {
			delete(e.baseProps, name)
		}
	} else {
		area, _ := e.fs.Read("/dev/__properties__")
		e.baseProps = parsePropertyArea(area)
	}
	for name := range e.baseProps {
		// The serial number of the device the area was taken from is nobody's
		// business, and would be every emulator's.
		if strings.HasSuffix(name, "serialno") {
			delete(e.baseProps, name)
		}
	}
	e.addCarrier()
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
