package emulator

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// What stat, statfs, statx, /proc and Java say of the files of a phone is one thing, and
// differs from one phone to another only where it does between real ones.
func TestPlacesOfAnOwner(t *testing.T) {
	type file struct{ dev, ino, mode, uid, written, changed uint64 }
	at := time.Date(2027, 1, 4, 18, 0, 0, 0, time.UTC)
	run := func(unit, abi string, at time.Time) (files map[string]file, volumes map[string]uint64) {
		t.Helper()
		d, err := KnownDevice("moto-g84")
		if err != nil {
			t.Fatal(err)
		}
		e, err := New(Config{Device: d, Unit: unit, ProcessName: "com.example.app", ABI: abi, Epoch: at.Unix()})
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		p := e.Alloc(256, ProtRead|ProtWrite)
		u64 := func(off uint64) uint64 { v, _ := e.ReadU64(p + off); return v }
		u32 := func(off uint64) uint64 { v, _ := e.ReadU32(p + off); return uint64(v) }
		call := func(fn string, args ...uint64) int32 {
			t.Helper()
			r, err := e.CallSymbol(fn, args...)
			if err != nil {
				t.Fatalf("%s: %v", fn, err)
			}
			return int32(r)
		}
		info, _ := e.fs.Read("/proc/self/mountinfo")
		dir := e.VM().App().InstallDir()
		files, volumes = map[string]file{}, map[string]uint64{}
		for name, path := range map[string]string{"/system/build.prop": "", "/vendor": "", "/data": "", "/data/app": "", "/data/data": "", "/apex/com.android.art": "", "/storage/emulated/0/Android": "",
			"/sdcard/Download": "", "own": "/data/user/0/com.example.app", "cache": "/data/user/0/com.example.app/cache", "installed": dir} {
			if path == "" {
				path = name
			}
			if r := call("stat", e.WriteCStringAlloc(path), p); r != 0 {
				t.Errorf("%s: %s is not there", abi, path)
				continue
			}
			var f file
			if abi == "" {
				f = file{u64(0), u64(8), u32(16), u32(24), u64(88), u64(104)}
			} else {
				f = file{u64(0), u64(96), u32(16), u32(24), u32(80), u32(88)}
			}
			files[name] = f
			line := fmt.Sprintf(" %d:%d / ", f.dev>>8&0xfff, f.dev&0xff|f.dev>>12&^0xff)
			if !strings.Contains(string(info), line) {
				t.Errorf("%s is on %s, which is not in mountinfo", path, line)
			}
			if abi != "" {
				continue
			}
			if r := call("syscall", 291, uint64(0xffffffffffffff9c), e.WriteCStringAlloc(path), 0, 0xfff, p); r != 0 {
				t.Errorf("statx of %s: %d", path, r)
			} else if got := (file{u32(136)<<8 | u32(140), u64(32), u32(28) & 0xffff, u32(20), u64(112), u64(96)}); got != f {
				t.Errorf("%s: stat %+v, and statx %+v", path, f, got)
			}
			if _, _, modified, ok := e.kctx.FileStat(strings.Replace(strings.Replace(path, "/data/user/0", "/data/data", 1), "/sdcard", "/storage/emulated/0", 1)); !ok || modified.Unix() != int64(f.written) {
				t.Errorf("%s: Java has %s", path, modified)
			}
		}
		if abi == "" {
			for _, path := range []string{"/data", "/system", "/vendor", "/storage/emulated/0"} {
				if r := call("statfs", e.WriteCStringAlloc(path), p); r != 0 {
					t.Fatal(r)
				}
				volumes[path] = u64(56)
				if readOnly := u64(80)&1 != 0; readOnly != (path == "/system" || path == "/vendor") || u64(48) > u64(40) || u64(40) == 0 {
					t.Errorf("%s: flags %#x, %d files and %d free", path, u64(80), u64(40), u64(48))
				}
			}
			maps, _ := e.fs.Read("/proc/self/maps")
			if r := call("stat", e.WriteCStringAlloc("/apex/com.android.runtime/lib64/bionic/libc.so"), p); r != 0 {
				t.Fatal(r)
			}
			if want := fmt.Sprintf(" %02x:%02x %d ", u64(0)>>8, u64(0)&0xff, u64(8)); !strings.Contains(string(maps), want) {
				t.Errorf("libc is not at%sin maps", want)
			}
		}
		call("getresuid", p, p+4, p+8)
		for _, off := range []uint64{0, 4, 8} {
			if u32(off) != uint64(e.kctx.User()) {
				t.Errorf("getresuid: %d, and not %d", u32(off), e.kctx.User())
			}
		}
		// What is written from now on is of now.
		made := "/data/user/0/com.example.app/files/made"
		if fd := call("open", e.WriteCStringAlloc(made), 0o101, 0o600); fd < 0 {
			t.Errorf("%s: a file of its own is not made", abi)
		} else if r := call("stat", e.WriteCStringAlloc(made), p); r != 0 || abi == "" && int64(u64(88)) != at.Unix() {
			t.Errorf("%d, of %s", r, time.Unix(int64(u64(88)), 0))
		}
		o := e.Owner()
		if own, dir := files["own"], files["installed"]; int64(own.written) != o.Self.Installed.Unix() || int64(dir.written) != o.Self.Updated.Unix() || own.uid != uint64(e.kctx.User()) || own.mode != 0o40700 || dir.uid != 1000 {
			t.Errorf("%+v and %+v, installed at %s and updated at %s", own, dir, o.Self.Installed, o.Self.Updated)
		}
		return files, volumes
	}
	one, volume := run("account 1", "", at)
	again, _ := run("account 1", "", at.Add(time.Hour))
	other, volume2 := run("account 2", "", at)
	narrow, _ := run("account 1", "armeabi-v7a", at)
	for name, f := range one {
		if f != again[name] {
			t.Errorf("%s: %+v, and an hour later %+v", name, f, again[name])
		}
		if g := narrow[name]; f != g {
			t.Errorf("%s: %+v, and in 32 bits %+v", name, f, g)
		}
		ofSystem := strings.HasPrefix(name, "/system") || name == "/vendor" || strings.HasPrefix(name, "/apex")
		if g := other[name]; (f == g) != ofSystem {
			t.Errorf("%s of two phones: %+v and %+v", name, f, g)
		}
	}
	if f := one["/system/build.prop"]; f.written != uint64(imageDate.Unix()) {
		t.Errorf("the system is of %d", f.written)
	}
	if volume["/system"] != volume2["/system"] || volume["/data"] == 0 || volume["/system"] == 0 {
		t.Errorf("%x and %x", volume, volume2)
	}
}
