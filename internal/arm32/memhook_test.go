package arm32

import (
	"fmt"
	"strings"
	"testing"

	"github.com/suelsilva/gonidbg/internal/arm32/ref"
)

// Hooks on memory see every access, a word at a time where a device has a word at a
// time, and also when the page was in use before they came.
func TestMemoryHooks(t *testing.T) {
	const base = ref.Base
	for code, want := range map[string]string{
		"0f0098e8": "r0:4 r4:4 r8:4 r12:4", // ldm r8, {r0-r3}
		"0f0088e8": "w0:4 w4:4 w8:4 w12:4", // stm
		"d800c8e1": "r8:4 r12:4",           // ldrd r0, r1, [r8, #8]
		"f800c8e1": "w8:4 w12:4",           // strd
		"0f0a28f4": "r0:4 r4:4 r8:4 r12:4", // vld1.8 {d0, d1}, [r8]
		"0f0a08f4": "w0:4 w4:4 w8:4 w12:4", // vst1.8
		"040b98ec": "r0:4 r4:4 r8:4 r12:4", // vldmia r8, {d0, d1}
		"020b98ed": "r8:4 r12:4",           // vldr d0, [r8, #8]
		"8f0888f4": "w0:4",                 // vst1.32 {d0[1]}, [r8]
	} {
		c := boot(t, code, false)
		c.mustRun(t, 1) // the page is known
		var saw []string
		note := func(kind string) func(addr uint64, size int, _ int64) {
			return func(addr uint64, size int, _ int64) { saw = append(saw, fmt.Sprintf("%s%d:%d", kind, addr-base, size)) }
		}
		noRead := c.Mem.AddReadHook(base, base+0xff, note("r"))
		noWrite := c.Mem.AddWriteHook(base, base+0xff, note("w"))
		c.PC = ref.Slot
		c.mustRun(t, 1)
		if got := strings.Join(saw, " "); got != want {
			t.Errorf("%s: %s, want %s", code, got, want)
		}
		noRead()
		noWrite()
		saw, c.PC = nil, ref.Slot
		if c.mustRun(t, 1); saw != nil {
			t.Errorf("%s: %s after the hooks were removed", code, saw)
		}
	}
}
