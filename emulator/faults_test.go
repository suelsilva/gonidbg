package emulator

import (
	"os"
	"strings"
	"testing"

	"github.com/suelsilva/gonidbg/internal/arm64"
	"github.com/suelsilva/gonidbg/internal/emu"
)

// What a program finds after the end of a mapped file, against what Linux prints
// (testdata/faults.c).
func TestFaultsAfterTheEnd(t *testing.T) {
	for _, lib := range []string{"faults.so", "faults-arm32.so"} {
		asLinux(t, lib, "faults", nil)
	}
}

func sameAs(t *testing.T, what, got, reference string) {
	t.Helper()
	b, err := os.ReadFile("testdata/" + reference)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(got, "\n")
	for i, want := range strings.Split(string(b), "\n") {
		if i >= len(lines) || lines[i] != want {
			t.Errorf("%s, line %d is\n%s\nand not\n%s", what, i+1, append(lines, make([]string, i+1)...)[i], want)
		}
	}
}

// Atomic accesses that are not aligned, by processors before and after Armv8.4, against
// QEMU; and those of 32 bits that have to be.
func TestAlignment(t *testing.T) {
	for features, reference := range map[arm64.Features]string{arm64.AllFeatures &^ arm64.HasUSCAT: "aligned.txt", arm64.AllFeatures: "aligned-lse2.txt"} {
		e := bootNDK(t, "faults.so", nil)
		e.be.(emu.ProcessorNamer).SetFeatures(features)
		sameAs(t, reference, callText(t, e, "aligned"), reference)
	}
	sameAs(t, "32 bits", callText(t, bootNDK(t, "faults-arm32.so", nil), "aligned"), "aligned-arm32.txt")
}

// Where an indirect branch may land in a guarded page (BTI), against QEMU, which gives the
// signal another code than Linux.
func TestLanding(t *testing.T) {
	e := bootNDK(t, "faults.so", nil)
	e.be.(emu.ProcessorNamer).SetFeatures(arm64.AllFeatures)
	e.kctx.HasBTI = false
	if got, _ := e.CallSymbol("landing", 1); !strings.HasPrefix(cstr(e, got), "protect -22\n") {
		t.Errorf("a processor without it: %s", cstr(e, got))
	}
	e.kctx.HasBTI = true
	sameAs(t, "landing", strings.ReplaceAll(callText(t, e, "landing", 1), "[4 1 ", "[4 2 "), "landing.txt")
	if got := callText(t, e, "landing", 0); strings.Contains(got, "[4") {
		t.Errorf("pages that are not guarded:\n%s", got)
	}
}

func cstr(e *Emulator, at uint64) string {
	s, _ := e.ReadCStr(at)
	return s
}
