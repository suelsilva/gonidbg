package emulator

import (
	"os"
	"strings"
	"testing"
)

// testdata/latest.txt is what testdata/latest.so prints on Android 16's emulator image.
// Here Android 16 says the same, and the others what is theirs of it: who looks for a
// function with dlsym finds those of the version, and no other.
func TestLatestFunctionsAgainstAndroid(t *testing.T) {
	raw, err := os.ReadFile("testdata/latest.txt")
	if err != nil {
		t.Fatal(err)
	}
	// What begins the lines of each function that Android 15 has not.
	only16 := map[string]bool{"sort": true, "signal": true, "name": true, "affinity": true, "lchmod": true}
	for _, kind := range []*abi{arm64ABI, arm32ABI} {
		for api, name := range map[int]string{34: "14", 35: "15", 36: "16"} {
			t.Run(kind.name+"/"+name, func(t *testing.T) {
				e := orderEmulator(t, "testdata/latest"+map[*abi]string{arm32ABI: "-arm32"}[kind]+".so", Config{API: api, AssetRoot: "../assets", ABI: kind.name, Engine: "interp", Epoch: 1700000000})
				at, err := e.CallSymbol("probe", e.WriteCStringAlloc("/data/local/tmp"))
				if err != nil {
					t.Fatal(err)
				}
				got := strings.Split(strings.TrimSpace(readText(e, at)), "\n")
				var want []string
				for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
					f := strings.Fields(l)
					switch {
					case f[0] == "there" && api < 36 && !setOf(adds34)[f[1]] && !(api == 35 && setOf(adds35)[f[1]]):
						l = "there " + f[1] + " 0"
					case f[0] == "SIGRTMIN" && api < 36:
						l = "SIGRTMIN 41"
					case api < 35 && (l == "gmtime UTC" || l == "TZ '' UTC UTC" || l == "TZ 'Nope/Nope' UTC UTC"):
						l = strings.ReplaceAll(l, "UTC", "GMT")
					case f[0] == "libc":
						l = "libc " + map[int]string{34: "0 0", 35: "1 0", 36: "1 1"}[api]
					case api < 36 && only16[f[0]], api < 35 && (f[0] == "zone" || f[0] == "odd" || f[0] == "others" || f[0] == "none" || f[0] == "epoll"):
						continue
					}
					want = append(want, l)
				}
				for i := range max(len(got), len(want)) {
					if i >= len(got) || i >= len(want) {
						t.Fatalf("%d lines, want %d", len(got), len(want))
					}
					if got[i] != want[i] {
						t.Errorf("line %d\n got  %s\n want %s", i+1, got[i], want[i])
					}
				}
				if u, h := e.UnimplementedSyscalls(), e.StubHits(); len(u)+len(h) > 0 {
					t.Errorf("not there: %v %v", u, h)
				}
			})
		}
	}
}

// A library that needs libcompat.so for one function does not find with dlsym the others
// that its version of Android has not.
func TestCompatIsNotSeen(t *testing.T) {
	for api, there := range map[int]bool{23: false, 34: false, 35: false, 36: true} {
		e := orderEmulator(t, "", Config{API: api, AssetRoot: "../assets"})
		if _, ok := e.compatSym("strerrorname_np"); !ok || e.FindModule(compatLib) == nil {
			t.Fatal("libcompat.so was not found")
		}
		at, err := e.CallSymbol("dlsym", 0, e.WriteCStringAlloc("qsort_r"))
		if err != nil || (at != 0) != there {
			t.Errorf("%d: qsort_r is at %#x (%v)", api, at, err)
		}
	}
}
