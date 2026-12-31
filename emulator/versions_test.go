package emulator

import (
	"encoding/binary"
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

// The disk is the device's: how large it is, and the types of its file systems, by statfs
// and by the table of mounts. Without a device it is as it always was.
func TestDiskOfTheDevice(t *testing.T) {
	d, err := KnownDevice("motorola-edge-50-pro")
	if err != nil {
		t.Fatal(err)
	}
	mine := *d
	mine.StorageGB, mine.FileSystems = 256, map[string]string{"/": "erofs", "/data": "f2fs"}
	for _, kind := range []*abi{arm64ABI, arm32ABI} {
		for _, c := range []struct {
			device  *Device
			at      string
			typ     uint64
			blocks  uint64
			free    bool
			mounted string
		}{
			{&mine, "/data", 0xf2f52010, (256_000_000_000 - 14_000_000_000) / 4096, true, "/dev/block/dm-2 /data f2fs rw,"}, {&mine, "/system", 0xe0f5e1e2, 1 << 18, false, "/dev/block/dm-0 / erofs ro,"},
			{&mine, "/vendor", 0xef53, 1 << 18, false, "/dev/block/dm-1 /vendor ext4 ro,"}, {nil, "/data", 0xef53, 16 << 18, true, ""},
		} {
			cfg := newer(34, kind)
			if cfg.Device = c.device; c.device == nil {
				cfg.API = 23
			}
			e := orderEmulator(t, "", cfg)
			buf := e.Malloc(128)
			if r, err := e.CallSymbol("statfs64", e.WriteCStringAlloc(c.at), buf); err != nil || int32(r) != 0 {
				t.Fatal(int32(r), err)
			}
			b, _ := e.be.MemRead(buf, 48)
			le := binary.LittleEndian
			typ, blocks, free := le.Uint64(b), le.Uint64(b[16:]), le.Uint64(b[24:])
			if kind == arm32ABI {
				typ, blocks, free = uint64(le.Uint32(b)), le.Uint64(b[8:]), le.Uint64(b[16:])
			}
			if typ != c.typ || blocks != c.blocks || (free != 0) != c.free || free > blocks {
				t.Errorf("%s %s: type %#x, %d blocks and %d free", kind.name, c.at, typ, blocks, free)
			}
			if mounts := e.procMounts(false); !strings.Contains("\n"+mounts, "\n"+c.mounted) {
				t.Errorf("%s is not in %s", c.mounted, mounts)
			}
		}
	}
}

// What /proc says that depends on the version and on the kernel.
func TestProcOfEachVersion(t *testing.T) {
	d, err := KnownDevice("motorola-edge-50-pro-android16")
	if err != nil {
		t.Fatal(err)
	}
	for release, want := range map[string]bool{"5.15.189-android13": false, "6.6.50-android15": false, "6.6.66-android15": true, "6.12.1": true} {
		phone := *d
		phone.KernelRelease = release
		e := orderEmulator(t, "", Config{API: 36, Device: &phone, AssetRoot: "../assets"})
		b, err := e.fs.Read("/proc/self/status")
		if err != nil || strings.Contains(string(b), "\nKthread:\t0\n") != want {
			t.Errorf("%s: %s (%v)", release, b, err)
		}
	}
	for api, want := range map[int]string{34: "\n0::/uid_", 35: "\n0::/uid_", 36: "\n0::/apps/uid_"} {
		if b, err := orderEmulator(t, "", newer(api, arm64ABI)).fs.Read("/proc/self/cgroup"); err != nil || !strings.Contains(string(b), want) {
			t.Errorf("%d: %s (%v)", api, b, err)
		}
	}
}
