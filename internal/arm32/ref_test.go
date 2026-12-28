package arm32

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/sisi0318/gonidbg/internal/arm32/ref"
	"github.com/sisi0318/gonidbg/internal/arm64"
)

// newRef returns a CPU laid out as the reference's runner was.
func newRef(t testing.TB) *CPU {
	t.Helper()
	c := New()
	for _, m := range [][2]uint64{{ref.Slot &^ 0xfff, 0x2000}, {ref.Window, ref.WinLen}} {
		if err := c.Mem.Map(m[0], m[1], arm64.ProtAll); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

func setState(c *CPU, s ref.State) {
	copy(c.R[:15], s.R[:])
	c.NZCV, c.Q, c.GE = s.CPSR&0xf0000000, s.CPSR&flagQ, s.CPSR&0xf0000
	c.FPSCR, c.D = s.FPSCR, s.D
}

func getState(c *CPU) (s ref.State) {
	copy(s.R[:], c.R[:15])
	s.CPSR, s.FPSCR, s.D = c.NZCV|c.Q|c.GE, c.FPSCR, c.D
	return s
}

// runCode executes code at the slot, and returns the state and memory after it.
func runCode(c *CPU, code []byte, thumb bool, in ref.State) (ref.State, []byte, error) {
	mem := make([]byte, ref.WinLen)
	if err := c.Mem.HostWrite(ref.Window, ref.Memory()); err != nil {
		return in, mem, err
	}
	if err := c.Mem.HostWrite(ref.Slot, code); err != nil {
		return in, mem, err
	}
	setState(c, in)
	c.PC, c.Thumb, c.it, c.excl.size = ref.Slot, thumb, 0, 0
	err := c.Run(ref.Slot+uint64(len(code)), 1000)
	if err == nil && c.PC != ref.Slot+uint64(len(code)) {
		err = fmt.Errorf("stopped at %#x", c.PC)
	}
	if e := c.Mem.HostRead(ref.Window, mem); e != nil {
		return in, mem, e
	}
	return getState(c), mem, err
}

// pending tells the instructions of NEON, which are not here yet.
func pending(asm string) bool {
	if !vector.MatchString(asm) {
		return false
	}
	return !scalar.MatchString(asm)
}

var (
	vector = regexp.MustCompile(`(^|; )v`)
	scalar = regexp.MustCompile(`^(vldr|vstr|vldm|vstm|vpush|vpop|vmrs|vmsr|movw r1)|^v[a-z]+[.\w]* (s\d|r\d|lr)|\.f64|^vmov(\.32|\.16|\.8)? d\d+(\[\d\])?, (r|lr)|^vdup\.\d+ [dq]\d+, (r|lr)`)
)

func TestAgainstReference(t *testing.T) {
	codes, err := ref.Instructions()
	if err != nil {
		t.Fatal(err)
	}
	c := newRef(t)
	bad := map[string]int{}
	ran := 0
	for _, code := range codes {
		if pending(code.Asm) {
			continue
		}
		for _, r := range code.Runs {
			ran++
			got, mem, err := runCode(c, code.Bytes, code.Thumb, ref.Input(r.Class, r.Seed))
			d := r.Diff(got, mem)
			if err != nil {
				d = err.Error()
			}
			if d == "" {
				continue
			}
			name, _, _ := strings.Cut(code.Asm, " ")
			if bad[name]++; bad[name] <= 2 {
				t.Errorf("thumb=%v %x %s, %c%d: %s", code.Thumb, code.Bytes, code.Asm, r.Class, r.Seed, d)
			}
		}
	}
	names := make([]string, 0, len(bad))
	for n, k := range bad {
		names = append(names, fmt.Sprintf("%s:%d", n, k))
	}
	sort.Strings(names)
	t.Logf("%d runs; failing: %v", ran, names)
}
