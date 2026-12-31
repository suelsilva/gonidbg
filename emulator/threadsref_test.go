package emulator

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// testdata/threads.so against what the same source answers on a real Android: threads,
// signals, files that are not plain and the calls of newer kernels.

// olderLibc has what Android 6's libc does otherwise by itself, by the line of the
// reference. The reference is Android 12's.
var olderLibc = strings.NewReplacer(
	"\nstack 992\n", "\nstack 1016\n", // of a new thread: less was left out for signals
	"\nstack 1008\n", "\nstack 1016\n",
	// Neither did mutexes have priority inheritance, nor was a recursive one in use.
	"type 1 pi 0: 0 0 lock 0 try 0 again 0 other: 16110110 unlock by other 1 unlock 0 0 0 more 1 sum 1200 destroy busy 16",
	"type 1 pi 0: 0 0 lock 0 try 0 again 0 other: 16110110 unlock by other 1 unlock 0 0 0 more 1 sum 1200 destroy busy 0",
	"type 1 pi 1: 0 0 lock 0 try 0 again 0 other: 16110110 unlock by other 1 unlock 0 0 0 more 1 sum 1200 destroy busy 16",
	"type 1 pi 1: 0 0 lock 0 try 0 again 0 other: 16110110 unlock by other 1 unlock 0 0 0 more 1 sum 1200 destroy busy 0",
	"type 2 pi 1: 0 0 lock 0 try 35", "type 2 pi 1: 0 0 lock 0 try 16",
	"past 110 bad 22", "past 110 bad 110", // a time that is none, to a condition variable
	"rt 41 64", "rt 35 64", "rt 42 64", "rt 35 64", // signals that libc keeps for itself
	"9 19 33 34 35 36 37 38 39 40 not", "9 19 not", "9 19 33 34 35 36 37 38 39 40 41 not", "9 19 not",
	"read -4 sem_wait -4", "read -4 sem_wait 0", // sem_wait goes on after a signal
	"there 1 interrupted 1 1", "there 1 interrupted 0 0",
	"a timer wakes -4 posted 0", "a timer wakes 0 posted -11",
)

func TestThreadsAgainstAndroid(t *testing.T) {
	for _, kind := range []*abi{arm64ABI, arm32ABI} {
		suffix := map[*abi]string{arm32ABI: "-arm32"}[kind]
		raw, err := os.ReadFile("testdata/threads" + map[*abi]string{arm32ABI: "-32"}[kind] + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		for _, api := range []int{23, 34, 35, 36} {
			t.Run(fmt.Sprintf("%s/%d", kind.name, api), func(t *testing.T) {
				cfg := Config{API: 23, AssetRoot: "../assets"}
				reference := string(raw)
				switch {
				case api != 23:
					cfg = newer(api, kind)
					// The reference of 32 bits has a newer libc, and that of 64 an older one.
					reference = strings.NewReplacer("rt 42 64", "rt 41 64", "39 40 41 not", "39 40 not").Replace(reference)
					if api == 36 { // what it keeps blocked is still as in Android 15
						reference = strings.Replace(reference, "rt 41 64", "rt 42 64", 1)
					}
				default:
					reference = olderLibc.Replace(reference)
				}
				cfg.SOPath, cfg.Engine, cfg.Epoch = "testdata/threads"+suffix+".so", "interp", 1700000000
				for i, want := range strings.Split(reference, "== ")[1:] {
					name, _, _ := strings.Cut(want, "\n")
					t.Run(name, func(t *testing.T) {
						t.Parallel()
						threadsProbe(t, cfg, i, want)
					})
				}
			})
		}
	}
}

func threadsProbe(t *testing.T, cfg Config, i int, want string) {
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.kctx.SetSigMask(0) // the reference is of a program, not of an application
	at, err := e.CallSymbol("probe", uint64(i), e.WriteCStringAlloc("/data/local/tmp/dir"))
	if err != nil {
		t.Fatal(err)
	}
	got, expected := strings.Split(strings.TrimPrefix(readText(e, at), "== "), "\n"), strings.Split(want, "\n")
	for k := range max(len(got), len(expected)) {
		g, w := "", ""
		if k < len(got) {
			g = got[k]
		}
		if k < len(expected) {
			w = expected[k]
		}
		if g != w {
			t.Errorf("got  %s\nwant %s", g, w)
		}
	}
	if u := e.UnimplementedSyscalls(); len(u) > 0 {
		t.Errorf("unimplemented system calls: %v", u)
	}
	if h := e.StubHits(); len(h) > 0 {
		t.Errorf("functions that are not there: %v", h)
	}
}
