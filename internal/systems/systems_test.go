package systems

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/suelsilva/gonidbg/assets"
)

// Every device of the catalogue has its list, and there is no other.
func TestEveryDeviceHasOne(t *testing.T) {
	devices, err := fs.Glob(assets.Devices, "devices/*.json")
	if err != nil || len(devices) == 0 {
		t.Fatal(err, len(devices))
	}
	lists, _ := fs.Glob(assets.Systems, "systems/*.gz")
	if len(lists) != len(devices)+1 { // and the paths
		t.Errorf("%d lists for %d devices", len(lists)-1, len(devices))
	}
	for _, p := range devices {
		name := strings.TrimSuffix(strings.TrimPrefix(p, "devices/"), ".json")
		m, err := Of(name)
		if m == nil || err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		// What no Android is without.
		for _, p := range []string{"/system/framework/framework.jar", "/system/framework/framework-res.apk", "/system/framework/services.jar", "/system/framework/ext.jar",
			"/system/lib64/libandroid_runtime.so", "/system/lib64/libmedia_jni.so", "/system/lib64/libbinder.so", "/system/lib64/libutils.so", "/system/bin/app_process64", "/system/bin/sh", "/system/bin/toybox"} {
			if f, there, known := m.Find(p); !there || !known || f.Size < 1000 {
				t.Errorf("%s: %s is %+v, %v", name, p, f, there)
			}
		}
		for _, lib := range []string{"libc.so", "libm.so", "libdl.so"} {
			if f, _, _ := m.Find("/system/lib64/" + lib); f.Link != "/apex/com.android.runtime/lib64/bionic/"+lib {
				t.Errorf("%s: %s is %+v", name, lib, f)
			}
		}
		for _, p := range []string{"/system/lib64/libnone.so", "/system/framework/none.jar", "/system/lib/libnone.so"} {
			if _, there, known := m.Find(p); there || !known {
				t.Errorf("%s: %s is there %v, known %v", name, p, there, known)
			}
		}
		if _, there, known := m.Find("/system/etc/hosts"); there || known {
			t.Errorf("%s: it says something of /system/etc", name)
		}
		// Who unpacked a system may have left the links as they were on that machine, or as
		// files with where they lead to inside.
		for p, to := range m.Links() {
			if strings.HasPrefix(to, "/") && !slices.ContainsFunc([]string{"/apex/com.android.", "/system", "/product"}, func(at string) bool { return strings.HasPrefix(to, at) }) {
				t.Errorf("%s: %s leads to %s", name, p, to)
			}
		}
		if f, _, _ := m.Find("/system/bin/app_process"); f.Link != "app_process64" {
			t.Errorf("%s: app_process is %+v", name, f)
		}
		for i := 0; i < len(Roots); i += 2 {
			a, _, _ := m.Find(Roots[i])
			b, _, _ := m.Find(Roots[i+1])
			if a.Dir == b.Dir || a.Link+b.Link != Roots[i] && a.Link+b.Link != Roots[i+1] {
				t.Errorf("%s: %s is %+v and %s is %+v", name, Roots[i], a, Roots[i+1], b)
			}
		}
	}
}

// What is packed again is the same, and what is not of these directories is refused.
func TestPack(t *testing.T) {
	from, to := t.TempDir(), t.TempDir()
	want := map[string]string{"/system/framework/a b.jar": "=12", "/system/lib64/libnew.so": "=0", "/system/lib64/hw": "/", "/system/lib/libc.so": ">/apex/x/libc.so", "/product": "/", "/system/product": ">/product"}
	var text strings.Builder
	for p, what := range want {
		text.WriteString(p + "\t" + what + "\n")
	}
	if err := os.WriteFile(filepath.Join(from, "new-phone.txt"), []byte(text.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if names, err := Pack(from, to); err != nil || !slices.Equal(names, []string{"new-phone"}) {
		t.Fatal(names, err)
	}
	read := func(name string) files {
		p, err := os.Open(filepath.Join(to, "paths.gz"))
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		paths, err := readPaths(p)
		if err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(filepath.Join(to, name+".gz"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		of, err := readFiles(f, paths)
		if err != nil {
			t.Fatal(err)
		}
		return of
	}
	got := map[string]string{}
	for p, f := range read("new-phone") {
		got[p] = formatFile(f)
	}
	if !maps.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	old, err := filesOf("galaxy-a55")
	if err != nil || !maps.Equal(old, read("galaxy-a55")) {
		t.Errorf("one that was there is another: %v", err)
	}
	for _, bad := range []string{"/data/x\t=1", "/system/bin/su\t=1", "/system/lib/a\t1", "/system/lib/a\t=x", "/system/lib/a"} {
		if err := os.WriteFile(filepath.Join(from, "new-phone.txt"), []byte(bad+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Pack(from, to); err == nil {
			t.Errorf("%q is taken", bad)
		}
	}
}
