package arm32

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"testing"

	"github.com/suelsilva/gonidbg/internal/arm32/ref"
)

// What came after ARMv8.0, with every bit that is not of the encoding at random. The
// loads and stores are in TestHalfMemory.
var newerForms = []string{
	"1110 1110 .... .... .... 1001 .1.0 ....", // VFP on half precision
	"1110 1110 0... .... .... 1001 ...0 ....",
	"1110 1110 1.00 .... .... 1001 .0.0 ....",
	"1110 1110 1.01 .... .... 1001 ...0 ....",
	"1110 1110 1.10 .... .... 1001 ...0 ....",
	"1110 1110 1.11 .... .... 1001 0000 ....",
	"1110 1110 1.11 0... .... 1001 .1.0 ....",
	"1110 1110 1.11 1... .... 1001 .1.0 ....",
	"1110 1110 1.11 0011 .... 1001 .1.0 ....", // to BF16
	"1110 1110 1.11 1001 .... 1011 11.0 ....", // VJCVT
	"1110 1110 1.11 1001 .... 1011 11.0 ....",
	"1110 1110 000. .... 00.. 1001 .001 0000",
	"1111 1110 .... .... .... 1001 ...0 ....",
	"1111 1110 1.11 1... .... 1001 .1.0 ....",
	"1111 1110 1.11 0000 .... 1010 .1.0 ....", // VMOVX, VINS

	"1111 0010 0..1 .... .... 11.. ...0 ....", // NEON on half precision
	"1111 0010 0..1 .... .... 11.. ...1 ....",
	"1111 0011 0..1 .... .... 11.. ...0 ....",
	"1111 0011 0..1 .... .... 11.. ...1 ....",
	"1111 0011 1.11 0101 .... 01.. ...0 ....",
	"1111 0011 1.11 0110 .... 01.. ...0 ....",
	"1111 0011 1.11 0111 .... 0... ...0 ....",
	"1111 0011 1.11 0111 .... 0101 ...0 ....",
	"1111 001. 1.01 .... .... 0001 .1.0 ....",
	"1111 001. 1.01 .... .... 0101 .1.0 ....",
	"1111 001. 1.01 .... .... 1001 .1.0 ....",
	"1111 001. 1.11 .... .... 1100 0..1 ....",
	"1111 001. 1.11 .... .... 1101 0..1 ....",
	"1111 0011 0... .... .... 1011 ...1 ....", // VQRDMLAH, VQRDMLSH
	"1111 0011 0... .... .... 1100 ...1 ....",
	"1111 001. 1... .... .... 111. .1.0 ....",
	"1111 0011 1.11 0110 .... 0110 01.0 ....", // to BF16

	"1111 110. .... .... .... 1000 ...0 ....", // complex numbers
	"1111 110. .... .... .... 1000 ...0 ....",
	"1111 1110 .... .... .... 1000 ...0 ....",
	"1111 1100 .... .... .... 1000 ...1 ....", // VFMAL and its kin
	"1111 1100 0.11 .... .... 1000 ...1 ....",
	"1111 1110 .... .... .... 1000 ...1 ....",
	"1111 1110 0.11 .... .... 1000 ...1 ....",
	"1111 1100 .... .... .... 1101 .... ....", // dot products
	"1111 1100 0.00 .... .... 1101 ...0 ....",
	"1111 1110 .... .... .... 1101 .... ....",
	"1111 1110 0.00 .... .... 1101 ...0 ....",
	"1111 1100 .... .... .... 1100 .1.. ....",
	"1111 1100 0.00 .... .... 1100 .1.0 ....",
}

var (
	halves = []uint16{0, 0x8000, 1, 0x8001, 0x3ff, 0x400, 0x8400, 0x3c00, 0xbc00, 0x3800, 0x3e00, 0x4000, 0x4200, 0x7bff, 0xfbff, 0x7c00, 0xfc00, 0x7e00, 0x7c01, 0xfd55, 0x200, 0x100, 0xff, 0x7800, 0x5640}
	words  = []uint32{0, 0x80000000, 1, 0x3f800000, 0xbf800000, 0x3fc00000, 0x7f800000, 0xff800000, 0x7fc00000, 0x7f800001, 0x477ff000, 0x387fc000, 0x33000000, 0x7f7fffff, 0x807fffff, 0x3f808000, 0x3f818000}
	longs  = []uint64{0, 1 << 63, 1, 0x3ff0000000000000, 0xbff8000000000000, 0x41e0000000000000, 0xc1e0000000000000, 0xc1e0000000200000, 0x41dfffffffc00000, 0x4330000000000001, 0x43f0000000000001, 0x7ff0000000000000, 0x7ff8000000000000, 0x47e0000000000000, 0x41f0000000300000}
)

// newerCase makes an instruction and the state that it finds.
func newerCase(r *rand.Rand, form string) (raw uint32, in Context) {
	for _, bit := range strings.ReplaceAll(form, " ", "") {
		raw <<= 1
		if bit == '1' || bit == '.' && r.IntN(2) == 0 {
			raw |= 1
		}
	}
	lane := func() uint16 {
		switch r.IntN(4) {
		case 0:
			return halves[r.IntN(len(halves))]
		case 1: // of a middling size
			return uint16(r.Uint32())&0x8fff | 0x3000
		}
		return uint16(r.Uint32())
	}
	kind := r.IntN(4)
	for k := range in.d {
		switch {
		case kind == 0 && r.IntN(3) == 0:
			in.d[k] = longs[r.IntN(len(longs))]
		case kind == 0:
			in.d[k] = uint64(0x3ff+r.IntN(80))<<52 | r.Uint64()>>12 | r.Uint64()&(1<<63)
		case kind == 1:
			w := func() uint64 {
				if r.IntN(2) == 0 {
					return uint64(words[r.IntN(len(words))])
				}
				return uint64(r.Uint32()&0x8fffffff | 0x30000000)
			}
			in.d[k] = w()<<32 | w()
		default:
			in.d[k] = uint64(lane())<<48 | uint64(lane())<<32 | uint64(lane())<<16 | uint64(lane())
		}
	}
	for k := range 4 {
		in.r[k] = r.Uint32()
	}
	if r.IntN(3) != 0 {
		in.fpscr = uint32(r.IntN(4)) << 22
	}
	for _, bit := range []uint32{fpscrFZ, fpscrDN, fpscrFZH, fpscrAHP} {
		if r.IntN(4) == 0 {
			in.fpscr |= bit
		}
	}
	return raw, in
}

const newerEach = 300

// QEMU's processor does the same (testdata/newer.txt.gz). To make it again, with the
// program that is described there: GONIDBG_NEWER=file writes what to give it.
func TestNewer(t *testing.T) {
	r := rand.New(rand.NewPCG(8, 2))
	if path := os.Getenv("GONIDBG_NEWER"); path != "" {
		var b bytes.Buffer
		for _, form := range newerForms {
			for range newerEach {
				raw, in := newerCase(r, form)
				_ = binary.Write(&b, binary.LittleEndian, struct {
					Raw, FPSCR uint32
					R          [4]uint32
					D          [32]uint64
				}{raw, in.fpscr, [4]uint32(in.r[:4]), in.d})
			}
		}
		if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	f, err := os.Open("testdata/newer.txt.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(z)
	c, n, bad := New(), 0, 0
	for _, form := range newerForms {
		wrong := 0
		for range newerEach {
			raw, in := newerCase(r, form)
			if !lines.Scan() {
				t.Fatal("the file is too short")
			}
			n++
			want := lines.Text()
			if fixed := raw&0x0fba0f50 == 0x0eba0940; fixed && raw>>28 == 14 && 16<<(raw>>7&1) < raw&15<<1|raw>>5&1 {
				continue // more bits after the point than there are is unpredictable
			}
			if raw&0xff000f50 == 0xfe000800 {
				continue // VCMLA by an element, of D registers: QEMU writes the next one too
			}
			got := runNewer(c, raw, in)
			if raw&0x0fbf0fd0 == 0x0eb90bc0 && got != want && in.fpscr&fpscrFZ != 0 {
				want = strings.Replace(want, " 4", " ", 1) // VJCVT of a denormal: the manual says that zero is not it
			}
			if got != want {
				if bad++; wrong < 3 {
					t.Errorf("%s fpscr=%x\n got %s\nwant %s", disasm(raw, 0, false), in.fpscr, got, want)
				}
				wrong++
			}
		}
		if wrong != 0 {
			t.Errorf("%s: %d wrong", form, wrong)
		}
	}
	if bad != 0 {
		t.Errorf("%d of %d are wrong", bad, n)
	}
}

func runNewer(c *CPU, raw uint32, in Context) string {
	var i inst
	h, _ := decodeARM(&i, raw, 8)
	if h == nil {
		return fmt.Sprintf("%08x sig4", raw)
	}
	i.n = 4
	copy(c.R[:4], in.r[:4])
	c.D, c.FPSCR, c.NZCV = in.d, in.fpscr, in.r[3]&0xf0000000
	h(c, &i)
	s := fmt.Sprintf("%08x %x", raw, c.FPSCR)
	for k := range 4 {
		if c.R[k] != in.r[k] {
			s += fmt.Sprintf(" r%d=%x", k, c.R[k])
		}
	}
	for k, v := range c.D {
		if v != in.d[k] {
			s += fmt.Sprintf(" d%d=%x", k, v)
		}
	}
	return s
}

// The only ones of half precision that go to memory.
func TestHalfMemory(t *testing.T) {
	c := boot(t, "0119d8ed"+"021948ed", false) // vldr.16 s3, [r8, #2]; vstr.16 s3, [r8, #-4]
	want := word(t, c, ref.Base) >> 16
	c.D[1] = ^uint64(0)
	c.mustRun(t, 2)
	if got := word(t, c, ref.Base-4); c.D[1] != uint64(want)<<32|0xffffffff || got&0xffff != want || want == 0 {
		t.Errorf("d1 = %#x, memory = %#x, want %#x", c.D[1], got, want)
	}
}
