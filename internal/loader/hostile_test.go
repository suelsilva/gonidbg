package loader

import (
	"bytes"
	"encoding/binary"
	"math/rand/v2"
	"os"
	"strconv"
	"testing"
	"time"
)

// Libraries that were damaged, in the headers most of all, are read or refused.
// GONIDBG_ROUNDS is for a longer run.
func TestDamagedLibraries(t *testing.T) {
	n, seed := 300, uint64(1)
	if v, err := strconv.Atoi(os.Getenv("GONIDBG_ROUNDS")); err == nil {
		n, seed = v, uint64(time.Now().UnixNano())
	}
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 3))
	odd := []uint64{0, 1, 0x7fffffff, 0x80000000, 0xffffffff, 1 << 62, 1 << 63, ^uint64(0), ^uint64(0) - 0xfff, 0x1000}
	for _, name := range []string{"debugged.so", "debugged-arm32.so"} {
		good, err := os.ReadFile("../../emulator/testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		read := 0
		for range n {
			raw := bytes.Clone(good)
			for range 1 + r.IntN(4) {
				at := r.IntN(len(raw) - 8)
				if r.IntN(3) != 0 {
					at = r.IntN(0x240) // the header, and those of the segments
				}
				switch r.IntN(3) {
				case 0:
					raw[at] = byte(r.Uint32())
				case 1:
					binary.LittleEndian.PutUint32(raw[at&^3:], uint32(odd[r.IntN(len(odd))]))
				default:
					binary.LittleEndian.PutUint64(raw[at&^7:], odd[r.IntN(len(odd))])
				}
			}
			if r.IntN(10) == 0 {
				raw = raw[:r.IntN(len(raw))]
			}
			begin := time.Now()
			func() {
				defer func() {
					if x := recover(); x != nil {
						t.Fatalf("%s: %v", name, x)
					}
				}()
				img, err := ParseBytes(name, raw)
				if err != nil {
					return
				}
				read++
				_, _ = img.Rebuild(func(Segment, []byte) error { return nil })
				_, _ = img.SymAt(r.Uint64())
			}()
			if d := time.Since(begin); d > time.Second {
				t.Errorf("%s takes %v", name, d)
			}
		}
		if read == 0 {
			t.Errorf("%s: none was read", name)
		}
	}
}
