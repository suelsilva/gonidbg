package emulator

import (
	"strings"
	"testing"
)

func property(t *testing.T, e *Emulator, name string) string {
	t.Helper()
	buf := e.Malloc(92)
	n, err := e.CallSymbol("__system_property_get", e.WriteCStringAlloc(name), buf)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := e.ReadCString(buf)
	if int(int32(n)) != len(s) {
		t.Errorf("%s: %d, and %q", name, int32(n), s)
	}
	return s
}

// Each version is a phone that has it, unless another is asked for.
func TestDeviceOfEachVersion(t *testing.T) {
	for api, release := range map[int]string{34: "14", 35: "15", 36: "16"} {
		for _, kind := range []*abi{arm64ABI, arm32ABI} {
			e := orderEmulator(t, "", newer(api, kind))
			if m, r := property(t, e, "ro.product.model"), property(t, e, "ro.build.version.release"); m != "motorola edge 50 pro" || r != release {
				t.Errorf("%d %s is %q with %s", api, kind.name, m, r)
			}
			path := callText(t, e, "getenv", "PATH")
			if strings.Contains(path, "com.android.virt") != (api == 36) {
				t.Errorf("%d: PATH=%s", api, path)
			}
		}
	}
	d, err := KnownDevice("motorola-edge-50-pro-android16")
	if err != nil {
		t.Fatal(err)
	}
	if e := orderEmulator(t, "", Config{Device: d, AssetRoot: "../assets"}); e.API() != 36 {
		t.Errorf("a phone of Android 16 runs %d", e.API())
	}
}

// What the phone does not let an application read is not there, however it asks, unless
// who runs it says what it is.
func TestHiddenProperties(t *testing.T) {
	for name, hidden := range map[string]bool{"galaxy-a55": true, "motorola-edge-50-pro": false} {
		d, err := KnownDevice(name)
		if err != nil {
			t.Fatal(err)
		}
		cfg := Config{Device: d, AssetRoot: "../assets"}
		e := orderEmulator(t, "", cfg)
		if d.Properties["ro.debuggable"] != "0" {
			t.Errorf("%s: ro.debuggable is %q", name, d.Properties["ro.debuggable"])
		}
		got := property(t, e, "ro.debuggable")
		found, err := e.CallSymbol("__system_property_find", e.WriteCStringAlloc("ro.debuggable"))
		if want := map[bool]string{false: "0"}[hidden]; got != want || err != nil || (found == 0) != hidden {
			t.Errorf("%s: an application reads ro.debuggable = %q, and finds it at %#x (%v)", name, got, found, err)
		}
		cfg.Properties = map[string]string{"ro.debuggable": "1"}
		if got := property(t, orderEmulator(t, "", cfg), "ro.debuggable"); got != "1" {
			t.Errorf("%s: what the caller says is %q", name, got)
		}
	}
}
