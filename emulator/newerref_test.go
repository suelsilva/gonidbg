package emulator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newerLibc has what the libc of Android 15 and 16 says otherwise, as Android 16's
// emulator image does.
var newerLibc = strings.NewReplacer("mallopt -104 0", "mallopt -104 1", "120 1 124-0", "120 1 124-59", "18 Sunday 29", "20 Thursday 29",
	"ZipArchive;native object of unknown type;", "ZipArchive;native_handle_t;", "ZipArchive;native object;", "ZipArchive;native_handle_t;")

// testdata/newer.txt is what testdata/newer.so prints with Android 14's own libc. Android
// 6's, with libcompat.so for what it does not have, has to print the same. Of what that
// libc of 14 does not have either (strerrorname_np, memset_explicit, close_range,
// copy_file_range, epoll_pwait2, timespec_getres) libcompat.so answers in both.
func TestNewerFunctionsAgainstAndroid(t *testing.T) {
	for _, kind := range []*abi{arm64ABI, arm32ABI} {
		suffix := map[*abi]string{arm32ABI: "-32"}[kind]
		file := "testdata/newer" + suffix + ".txt"
		for _, api := range []int{23, 34, 35, 36} {
			t.Run(kind.name+map[int]string{23: "/6", 34: "/14", 35: "/15", 36: "/16"}[api], func(t *testing.T) {
				cfg := Config{API: 23, AssetRoot: "../assets", ABI: kind.name}
				if api != 23 {
					cfg = newer(api, kind)
				}
				cfg.SOPath, cfg.Engine, cfg.Epoch = "testdata/newer"+map[*abi]string{arm32ABI: "-arm32"}[kind]+".so", "interp", 1700000000
				var all strings.Builder
				for i := range 10 {
					e := orderEmulator(t, cfg.SOPath, cfg)
					e.kctx.SetSigMask(0)
					at, err := e.CallSymbol("probe", uint64(i), e.WriteCStringAlloc("/data/local/tmp/d"))
					if err != nil {
						t.Fatal(i, err)
					}
					all.WriteString(readText(e, at))
					u, h := e.UnimplementedSyscalls(), e.StubHits()
					if len(u)+len(h) > 0 {
						t.Errorf("not there: %v %v", u, h)
					}
				}
				got := all.String()
				if api == 23 { // the clocks that Android 15 gave a name to are there too
					got = strings.Replace(got, "base 2 2 2;base 3 3 3;base 4 4 4;", "base 2 0 2;base 3 0 3;base 4 0 4;", 1)
				}
				if dir := os.Getenv("GONIDBG_RECORD"); dir != "" && api == 34 {
					_ = os.WriteFile(filepath.Join(dir, filepath.Base(file)), []byte(got), 0o644)
				}
				raw, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				want := string(raw)
				if api >= 35 {
					want = newerLibc.Replace(want)
				}
				g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
				for i := range min(len(g), len(w)) {
					if g[i] != w[i] {
						t.Errorf("line %d\n got  %s\n want %s", i+1, g[i], w[i])
					}
				}
				if len(g) != len(w) || len(g) < 350 {
					t.Errorf("%d lines, want %d", len(g), len(w))
				}
			})
		}
	}
}
