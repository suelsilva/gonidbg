package emulator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMain runs the tests on Android 14 if GONIDBG_TEST_API is 34, all but those that
// name another version.
func TestMain(m *testing.M) {
	if os.Getenv("GONIDBG_TEST_API") == "34" {
		a, _ := chooseAndroid(34)
		if a.assets = os.Getenv("GONIDBG_ANDROID14"); a.assets == "" {
			panic("GONIDBG_TEST_API needs GONIDBG_ANDROID14")
		}
		defaultAPI = 34
	}
	os.Exit(m.Run())
}

// either is what to expect of the version that the tests run on.
func either[T any](six, fourteen T) T {
	if defaultAPI == 34 {
		return fourteen
	}
	return six
}

func TestChoosingTheVersion(t *testing.T) {
	if defaultAPI != 23 {
		t.Skip("it is about the usual one")
	}
	for _, api := range []int{0, 23} {
		e, err := New(Config{API: api, AssetRoot: "../assets"})
		if err != nil {
			t.Fatal(err)
		}
		if e.API() != 23 {
			t.Errorf("Config.API = %d runs %d", api, e.API())
		}
		e.Close()
	}
	if _, err := New(Config{API: 29}); err == nil || !strings.Contains(err.Error(), "29") || !strings.Contains(err.Error(), "[23 34]") {
		t.Errorf("API 29: %v", err)
	}

	// Each version has its directory, and each kind of code its own in it.
	root := t.TempDir()
	for _, lib := range []string{"lib64", "lib"} {
		_, err := New(Config{API: 34, AssetRoot: root, ABI: map[string]string{"lib64": "arm64-v8a", "lib": "armeabi-v7a"}[lib]})
		if want := filepath.Join(root, "android", "sdk34", lib, "libc.so"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("without libraries: %v, and %s is what is missing", err, want)
		}
	}

	// A version that is Android 6 in another directory, with another layout: what is
	// seen is that those are the ones used.
	other := *androids[0]
	other.api, other.dir, other.threads = 99, "sdk99", map[uint64]threadLayout{}
	for ptr, layout := range androids[0].threads {
		layout.slots = 0x800
		other.threads[ptr] = layout
	}
	androids = append(androids, &other)
	defer func() { androids = androids[:len(androids)-1] }()
	if err := os.CopyFS(filepath.Join(root, "android", "sdk99"), os.DirFS("../assets/android/sdk23")); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []*abi{arm64ABI, arm32ABI} {
		e, err := New(Config{API: 99, AssetRoot: root, ABI: kind.name})
		if err != nil {
			t.Fatalf("%s: %v", kind.name, err)
		}
		if dir := filepath.Join(root, "android", "sdk99", kind.lib); e.API() != 99 || filepath.Dir(e.modules[0].path) != dir {
			t.Errorf("%s: API %d, and libc is %s", kind.name, e.API(), e.modules[0].path)
		}
		if b, err := e.fs.Read("/system/" + kind.lib + "/libm.so"); err != nil || len(b) == 0 {
			t.Errorf("%s: the guest does not see its libraries: %v", kind.name, err)
		}
		self, err := e.CallSymbol("pthread_self")
		if tid, err2 := e.CallSymbol("gettid"); err != nil || err2 != nil || self != mainThread || tid != uint64(e.kctx.Pid) {
			t.Errorf("%s: pthread_self = 0x%x, gettid = %d (%v, %v)", kind.name, self, tid, err, err2)
		}
		if at, err := e.CallSymbol("__get_tls"); kind.ptr == 4 && (err != nil || at != mainThread+0x800) {
			t.Errorf("%s: the slots are at 0x%x (%v)", kind.name, at, err)
		}
		e.Close()
	}
}

// android14 is the configuration to run the libraries of Android 14, which are not in
// the repository yet: $GONIDBG_ANDROID14 is a directory with android/sdk34 in it.
func android14(t *testing.T, kind *abi) Config {
	t.Helper()
	root := os.Getenv("GONIDBG_ANDROID14")
	if root == "" {
		t.Skip("no libraries of Android 14: set GONIDBG_ANDROID14")
	}
	return Config{API: 34, AssetRoot: root, ABI: kind.name}
}

// Its string functions are IFUNCs, in 64 bits nine and in 32 bits eleven of them.
func TestStringsOfAndroid14(t *testing.T) {
	for _, kind := range []*abi{arm64ABI, arm32ABI} {
		t.Run(kind.name, func(t *testing.T) {
			e := orderEmulator(t, "", android14(t, kind))
			str := e.WriteCStringAlloc
			ptr := func(v uint64) uint64 { return v & kind.allOnes() }
			s := str("hello, world")
			for _, c := range []struct {
				name string
				args []uint64
				want uint64
			}{
				{"strlen", []uint64{s}, 12}, {"strnlen", []uint64{s, 5}, 5}, {"strchr", []uint64{s, 'o'}, s + 4},
				{"strrchr", []uint64{s, 'o'}, s + 8}, {"strchrnul", []uint64{s, 'x'}, s + 12}, {"memchr", []uint64{s, 'w', 12}, s + 7},
				{"strcmp", []uint64{s, str("hello, world")}, 0}, {"strncmp", []uint64{s, str("hello!"), 5}, 0}, {"strstr", []uint64{s, str("wor")}, s + 7},
				{"strtol", []uint64{str("-1234"), 0, 10}, ptr(^uint64(1233))}, {"atoi", []uint64{str("42")}, 42},
			} {
				if got, err := e.CallSymbol(c.name, c.args...); err != nil || ptr(got) != c.want {
					t.Errorf("%s = 0x%x (%v), want 0x%x", c.name, got, err, c.want)
				}
			}
			to := str(strings.Repeat("-", 40))
			for _, name := range []string{"strcpy", "stpcpy"} {
				if _, err := e.CallSymbol(name, to, s); err != nil {
					t.Error(name, err)
				}
				if got, _ := e.ReadCStr(to); got != "hello, world" {
					t.Errorf("%s copied %q", name, got)
				}
			}
			if _, err := e.CallSymbol("memcpy", to+20, s, 13); err != nil {
				t.Error(err)
			}
			if got, _ := e.ReadCStr(to + 20); got != "hello, world" {
				t.Errorf("memcpy copied %q", got)
			}
		})
	}
}
