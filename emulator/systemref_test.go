package emulator

import (
	"os"
	"strings"
	"testing"
)

// testdata/system.so against what the same source tells an application on a real
// Android: which files it sees, which libraries it may open, what is said of the process.
// It is about newer versions; Android 6 let applications see nearly everything.
func TestSystemAgainstAndroid(t *testing.T) {
	name := "testdata/system.txt"
	if v := os.Getenv("GONIDBG_SYSTEM_REF"); v != "" { // one without marks, to make the file with
		name = v
	}
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []*abi{arm64ABI, arm32ABI} {
		cfg := android14(kind)
		var err error // the reference is of an emulator image, which nobody locked either
		if cfg.Device, err = KnownDevice("generic"); err != nil {
			t.Fatal(err)
		}
		cfg.SOPath, cfg.Engine, cfg.Epoch, cfg.ProcessName = "testdata/system"+map[*abi]string{arm32ABI: "-arm32"}[kind]+".so", "interp", 1700000000, "com.example.probe"
		for i, want := range strings.Split("\n"+string(raw), "\n== ")[1:] {
			name, _, _ := strings.Cut(want, "\n")
			t.Run(kind.name+"/"+name, func(t *testing.T) {
				t.Parallel()
				systemProbe(t, cfg, i, want)
			})
		}
	}
}

func systemProbe(t *testing.T, cfg Config, i int, want string) {
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.VM().App().TargetSDK = 34
	at, err := e.CallSymbol("probe", uint64(i))
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]int{}
	text := readText(e, at)
	for line := range strings.Lines(strings.TrimPrefix(text, "== ")) {
		have[strings.TrimSpace(line)]++
	}
	same := 0
	for line := range strings.Lines(want) {
		if line = strings.TrimSpace(line); line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if have[line]--; have[line] < 0 {
			t.Errorf("not the same: %s", line)
			continue
		}
		same++
	}
	if same < 5 {
		t.Errorf("only %d lines", same)
	}
	if u := e.UnimplementedSyscalls(); len(u) > 0 {
		t.Errorf("unimplemented system calls: %v", u)
	}
	if h := e.StubHits(); len(h) > 0 {
		t.Errorf("functions that are not there: %v", h)
	}
}

// readText reads a string of any length.
func readText(e *Emulator, at uint64) string {
	var text []byte
	for {
		b, err := e.ReadBytes(at+uint64(len(text)), 1)
		if err != nil || b[0] == 0 {
			return string(text)
		}
		text = append(text, b[0])
	}
}
