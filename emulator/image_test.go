package emulator

import (
	"encoding/binary"
	"fmt"
	"strings"
	"testing"
)

// The files that the makers add to Android, through the calls that a library asks with: each
// phone has those of its own maker, where its system has them, and none of another's.
func TestFilesOfTheMaker(t *testing.T) {
	const samsung, motorola, motorola2 = "/system/framework/com.samsung.device.jar", "/system/framework/com.motorola.motosignature.jar", "/system/framework/com.motorola.frameworks.core.addon.jar"
	const xiaomi, zygote32, lib32 = "/system_ext/framework/miui-framework.jar", "/system/bin/app_process32", "/system/lib/libandroid_runtime.so"
	all := []string{samsung, motorola, motorola2, xiaomi, zygote32, lib32, "/system/lib64/libsamsungvad.so", "/system/lib/libsamsungvad.so"}
	for name, has := range map[string][]string{
		"galaxy-a25":           {samsung, zygote32, lib32, "/system/lib64/libsamsungvad.so"},
		"galaxy-s25-android16": {samsung, "/system/lib64/libsamsungvad.so"}, // it runs 64 bits only
		"moto-g84":             {motorola, motorola2, zygote32, lib32},
		"moto-g04":             {motorola, zygote32, lib32},
		"redmi-12":             {xiaomi, zygote32, lib32},
		"redmi-a3x":            {zygote32, lib32}, // without MIUI
		"pixel-8-android15":    {},
		"pixel-7-android15":    {zygote32, lib32}, // no application of 32 bits runs, but they are there
	} {
		d, err := KnownDevice(name)
		if err != nil {
			t.Fatal(err)
		}
		e, err := New(Config{Device: d, Unit: "a", ProcessName: "com.example.app"})
		if err != nil {
			t.Fatal(err)
		}
		at := e.Alloc(256, ProtRead|ProtWrite)
		call := func(fn string, args ...uint64) int32 {
			t.Helper()
			r, err := e.CallSymbol(fn, args...)
			if err != nil {
				t.Fatal(err)
			}
			return int32(r)
		}
		for _, p := range append(all, "/system/bin/app_process", "/system/bin/app_process64", "/system/framework/services.jar") {
			path, want := e.WriteCStringAlloc(p), int32(-1)
			if strings.Contains(strings.Join(has, " ")+" ", p+" ") || !strings.Contains(strings.Join(all, " ")+" ", p+" ") {
				want = 0
			}
			const cwd = ^uint64(99) // AT_FDCWD
			got := []int32{call("access", path, 0), call("access", path, 4), call("faccessat", cwd, path, 0, 0), call("stat", path, at), call("fstatat", cwd, path, at, 0)}
			if fmt.Sprint(got) != fmt.Sprint([]int32{want, want, want, want, want}) {
				t.Errorf("%s: %s answers %v, want %d", name, p, got, want)
			}
			if want == 0 {
				b, _ := e.ReadBytes(at, 128)
				if size := binary.LittleEndian.Uint64(b[48:]); size < 500 || binary.LittleEndian.Uint32(b[16:])>>12 != 8 {
					t.Errorf("%s: %s has %d bytes", name, p, size)
				}
			}
		}
		// A link to the directory above: both are the same file.
		var sizes [2]uint64
		for i, p := range []string{"/system/framework/arm64/boot-ext.vdex", "/system/framework/boot-ext.vdex"} {
			if call("stat", e.WriteCStringAlloc(p), at) == 0 {
				b, _ := e.ReadBytes(at, 128)
				sizes[i] = binary.LittleEndian.Uint64(b[48:])
			}
		}
		if sizes[0] != sizes[1] {
			t.Errorf("%s: boot-ext.vdex has %v bytes", name, sizes)
		}
		_ = e.Close()
	}
}

// A device that is not of the catalogue, and a file that the host gives, are as before.
func TestImageGivesWay(t *testing.T) {
	d, err := KnownDevice("redmi-12")
	if err != nil {
		t.Fatal(err)
	}
	const added, resolved = "/system/framework/com.samsung.device.jar", "/system/lib64/libmedia_jni.so"
	e, err := New(Config{Device: d, FileResolver: func(p string) ([]byte, bool, error) { return []byte("resolved"), p == resolved, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.AddFile(added, []byte("added"))
	for p, want := range map[string]string{added: "added", resolved: "resolved"} {
		fd, err := e.CallSymbol("open", e.WriteCStringAlloc(p), 0)
		if err != nil || int32(fd) < 0 {
			t.Errorf("%s: open gives %d, %v", p, int32(fd), err)
			continue
		}
		buf := e.Alloc(64, ProtRead|ProtWrite)
		n, _ := e.CallSymbol("read", fd, buf, 64)
		if b, _ := e.ReadBytes(buf, 64); string(b[:min(64, max(0, int32(n)))]) != want {
			t.Errorf("%s: %q", p, b[:8])
		}
	}
	if r, _ := e.CallSymbol("open", e.WriteCStringAlloc("/system/framework/services.jar"), 0); int32(r) != -1 {
		t.Errorf("what is not here is opened: %d", int32(r))
	}
	d.Name = "mine"
	own, err := New(Config{Device: d})
	if err != nil {
		t.Fatal(err)
	}
	defer own.Close()
	if r, _ := own.CallSymbol("access", own.WriteCStringAlloc("/system/framework/framework.jar"), 0); int32(r) != 0 {
		t.Error("a device of one's own has no framework.jar")
	}
}
