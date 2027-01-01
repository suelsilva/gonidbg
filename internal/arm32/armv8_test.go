package arm32

import (
	"crypto/aes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"math"
	"math/big"
	"math/rand/v2"
	"testing"

	"github.com/suelsilva/gonidbg/internal/arm64"
)

// The instructions of ARMv8 that the reference's translator does not know. lda and stl
// are among those of TestAgainstReference.

// run1 executes one instruction from a state, in ARM or Thumb.
func run1(t testing.TB, c *CPU, raw uint32, thumb bool) {
	t.Helper()
	var in inst
	h, _ := handler(nil), false
	if thumb {
		h, _ = decodeThumb32(&in, raw, 0)
	} else {
		h, _ = decodeARM(&in, raw, 0)
	}
	if h == nil {
		t.Fatalf("%#x (thumb %v) is undefined", raw, thumb)
	}
	in.n = 4
	h(c, &in)
}

var shared = New()

// blank is a CPU with nothing in it. To make one for each number takes most of the time.
func blank() *CPU {
	shared.R, shared.D, shared.NZCV, shared.FPSCR, shared.PC = [256]uint32{}, [32]uint64{}, 0, 0, 0
	return shared
}

// asThumb is where an instruction of VFP or NEON is in Thumb code.
func asThumb(raw uint32) uint32 {
	if raw>>25 == 0x79 {
		return 0xef000000 | raw&(1<<24)<<4 | raw&0xffffff
	}
	return raw
}

func both(t *testing.T, raw uint32, f func(run func(c *CPU))) {
	t.Helper()
	f(func(c *CPU) { run1(t, c, raw, false) })
	f(func(c *CPU) { run1(t, c, asThumb(raw), true) })
}

// at puts D or S registers in the fields of an instruction.
func at(d, n, m int, dbl bool) uint32 {
	if dbl {
		return uint32(d&15<<12 | d>>4<<22 | n&15<<16 | n>>4<<7 | m&15 | m>>4<<5)
	}
	return uint32(d>>1<<12 | d&1<<22 | n>>1<<16 | n&1<<7 | m>>1 | m&1<<5)
}

func (c *CPU) setQ(q int, b []byte) {
	c.D[q*2], c.D[q*2+1] = binary.LittleEndian.Uint64(b), binary.LittleEndian.Uint64(b[8:])
}

func (c *CPU) getQ(q int) []byte {
	return binary.LittleEndian.AppendUint64(binary.LittleEndian.AppendUint64(nil, c.D[q*2]), c.D[q*2+1])
}

const (
	rawAESE     = 0xf3b00300
	rawAESD     = 0xf3b00340
	rawAESMC    = 0xf3b00380
	rawAESIMC   = 0xf3b003c0
	rawSHA1H    = 0xf3b902c0
	rawSHA1SU1  = 0xf3ba0380
	rawSHA2SU0  = 0xf3ba03c0
	rawSHA1C    = 0xf2000c40
	rawSHA1P    = 0xf2100c40
	rawSHA1M    = 0xf2200c40
	rawSHA1SU0  = 0xf2300c40
	rawSHA256H  = 0xf3000c40
	rawSHA256H2 = 0xf3100c40
	rawSHA2SU1  = 0xf3200c40
)

// AES with the instructions, as libcrypto does it, against Go's.
func TestAES(t *testing.T) {
	r := rand.New(rand.NewPCG(8, 1))
	for n := range 60 {
		key, in := make([]byte, 16), make([]byte, 16)
		for i := range key {
			key[i], in[i] = byte(r.Uint32()), byte(r.Uint32())
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			t.Fatal(err)
		}
		want := make([]byte, 16)
		block.Encrypt(want, in)
		c, thumb := New(), n%2 == 1
		do := func(raw uint32, d, m int) {
			raw |= at(d*2, 0, m*2, true)
			if thumb {
				raw = asThumb(raw)
			}
			run1(t, c, raw, thumb)
		}
		// The key's schedule: AESE without a key is SubBytes and ShiftRows.
		sub := func(w uint32) uint32 {
			b := make([]byte, 16)
			for k := range 4 {
				binary.LittleEndian.PutUint32(b[k*4:], w)
			}
			c.setQ(9, b)
			c.setQ(8, make([]byte, 16))
			do(rawAESE, 9, 8)
			return binary.LittleEndian.Uint32(c.getQ(9))
		}
		var w [44]uint32
		for i := range 4 {
			w[i] = binary.LittleEndian.Uint32(key[i*4:])
		}
		rcon := byte(1)
		for i := 4; i < 44; i++ {
			v := w[i-1]
			if i%4 == 0 {
				v = sub(v>>8|v<<24) ^ uint32(rcon)
				rcon = rcon<<1 ^ rcon>>7*0x1b
			}
			w[i] = w[i-4] ^ v
		}
		round := func(k int) []byte {
			b := make([]byte, 0, 16)
			for i := range 4 {
				b = binary.LittleEndian.AppendUint32(b, w[k*4+i])
			}
			return b
		}
		xor := func(b, k []byte) []byte {
			for i := range k {
				b[i] ^= k[i]
			}
			return b
		}
		c.setQ(3, in)
		for k := range 10 {
			c.setQ(14, round(k))
			do(rawAESE, 3, 14)
			if k < 9 {
				do(rawAESMC, 3, 3)
			}
		}
		out := xor(c.getQ(3), round(10))
		if string(out) != string(want) {
			t.Fatalf("encrypted %x, want %x", out, want)
		}
		c.setQ(3, want)
		for k := 10; k > 0; k-- {
			c.setQ(14, round(k))
			if k < 10 {
				do(rawAESIMC, 14, 14)
			}
			do(rawAESD, 3, 14)
			if k > 1 {
				do(rawAESIMC, 3, 3)
			}
		}
		if out := xor(c.getQ(3), round(0)); string(out) != string(in) {
			t.Fatalf("decrypted %x, want %x", out, in)
		}
	}
}

// One block of SHA-1 and SHA-256 with the instructions, against Go's.
func TestSHA(t *testing.T) {
	r := rand.New(rand.NewPCG(8, 2))
	for n := range 60 {
		msg := make([]byte, r.IntN(56))
		for i := range msg {
			msg[i] = byte(r.Uint32())
		}
		pad := append(append([]byte{}, msg...), 0x80)
		pad = append(pad, make([]byte, 56-len(pad))...)
		pad = binary.BigEndian.AppendUint64(pad, uint64(len(msg)*8))
		var w [16]uint32
		for i := range w {
			w[i] = binary.BigEndian.Uint32(pad[i*4:])
		}
		c, thumb := New(), n%2 == 1
		do := func(raw uint32, d, k, m int) {
			raw |= at(d*2, k*2, m*2, true)
			if thumb {
				raw = asThumb(raw)
			}
			run1(t, c, raw, thumb)
		}
		words := func(q int, v ...uint32) {
			b := []byte{}
			for _, x := range v {
				b = binary.LittleEndian.AppendUint32(b, x)
			}
			c.setQ(q, append(b, make([]byte, 16-len(b))...))
		}
		get := func(q int) (v [4]uint32) {
			for i := range v {
				v[i] = binary.LittleEndian.Uint32(c.getQ(q)[i*4:])
			}
			return v
		}
		load := func() {
			for q := range 4 {
				words(q, w[q*4:q*4+4]...)
			}
		}
		add := func(q int, k [4]uint32) {
			v := get(q)
			words(9, v[0]+k[0], v[1]+k[1], v[2]+k[2], v[3]+k[3])
		}

		load()
		h := [5]uint32{0x67452301, 0xefcdab89, 0x98badcfe, 0x10325476, 0xc3d2e1f0}
		words(12, h[0], h[1], h[2], h[3])
		words(13, h[4])
		for i := range 20 {
			k := [4]uint32{0x5a827999, 0x6ed9eba1, 0x8f1bbcdc, 0xca62c1d6}[i/5]
			add(i%4, [4]uint32{k, k, k, k})
			do(rawSHA1H, 14, 0, 12)
			do([4]uint32{rawSHA1C, rawSHA1P, rawSHA1M, rawSHA1P}[i/5], 12, 13, 9)
			c.setQ(13, c.getQ(14))
			do(rawSHA1SU0, i%4, (i+1)%4, (i+2)%4)
			do(rawSHA1SU1, i%4, 0, (i+3)%4)
		}
		var got []byte
		abcd := get(12)
		for i, v := range abcd {
			got = binary.BigEndian.AppendUint32(got, v+h[i])
		}
		got = binary.BigEndian.AppendUint32(got, get(13)[0]+h[4])
		if want := sha1.Sum(msg); string(got) != string(want[:]) {
			t.Fatalf("sha1 of %x: %x, want %x", msg, got, want)
		}

		load()
		// The fractions of the roots of the first primes.
		var k, h2 []uint32
		for p := 2; len(k) < 64; p++ {
			if big.NewInt(int64(p)).ProbablyPrime(10) {
				k = append(k, fraction(p, 3))
				if len(h2) < 8 {
					h2 = append(h2, fraction(p, 2))
				}
			}
		}
		words(12, h2[:4]...)
		words(13, h2[4:]...)
		for i := range 16 {
			add(i%4, [4]uint32(k[i*4:]))
			c.setQ(14, c.getQ(12))
			do(rawSHA256H, 12, 13, 9)
			do(rawSHA256H2, 13, 14, 9)
			do(rawSHA2SU0, i%4, 0, (i+1)%4)
			do(rawSHA2SU1, i%4, (i+2)%4, (i+3)%4)
		}
		got = got[:0]
		x, y := get(12), get(13)
		for i, v := range append(x[:], y[:]...) {
			got = binary.BigEndian.AppendUint32(got, v+h2[i])
		}
		if want := sha256.Sum256(msg); string(got) != string(want[:]) {
			t.Fatalf("sha256 of %x: %x, want %x", msg, got, want)
		}
	}
}

// fraction is the first 32 bits after the point of a root of p.
func fraction(p, root int) uint32 {
	n := new(big.Int).Lsh(big.NewInt(int64(p)), uint(32*root))
	lo, hi := new(big.Int), new(big.Int).Lsh(big.NewInt(1), 40)
	for one := big.NewInt(1); new(big.Int).Sub(hi, lo).Cmp(one) > 0; {
		mid := new(big.Int).Rsh(new(big.Int).Add(lo, hi), 1)
		if new(big.Int).Exp(mid, big.NewInt(int64(root)), nil).Cmp(n) <= 0 {
			lo = mid
		} else {
			hi = mid
		}
	}
	return uint32(lo.Uint64())
}

func TestPolyMul64(t *testing.T) {
	r := rand.New(rand.NewPCG(8, 3))
	for range 200 {
		a, b := r.Uint64(), r.Uint64()
		want := new(big.Int)
		for i := range 64 {
			if b>>i&1 != 0 {
				want.Xor(want, new(big.Int).Lsh(new(big.Int).SetUint64(a), uint(i)))
			}
		}
		both(t, 0xf2a00e00|at(6, 17, 30, true), func(run func(c *CPU)) {
			c := blank()
			c.D[17], c.D[30] = a, b
			run(c)
			got := new(big.Int).SetUint64(c.D[7])
			if got.Lsh(got, 64).Or(got, new(big.Int).SetUint64(c.D[6])); got.Cmp(want) != 0 {
				t.Fatalf("%#x x %#x = %#x, want %#x", a, b, got, want)
			}
		})
	}
}

// Bit by bit, as in the manual.
func TestCRC32(t *testing.T) {
	r := rand.New(rand.NewPCG(8, 4))
	for range 2000 {
		size, castagnoli := r.IntN(3), r.IntN(2)
		crc, v := r.Uint32(), r.Uint32()
		poly := [2]uint32{0xedb88320, 0x82f63b78}[castagnoli]
		want := crc
		for i := range 8 << size {
			low := (want ^ v>>i) & 1
			want = want>>1 ^ poly*low
		}
		for _, thumb := range []bool{false, true} {
			raw := 0xe1000040 | uint32(size)<<21 | uint32(castagnoli)<<9 | 3<<16 | 5<<12 | 11
			if thumb {
				raw = 0xfac0f080 | uint32(size)<<4 | uint32(castagnoli)<<20 | 3<<16 | 5<<8 | 11
			}
			c := blank()
			c.R[3], c.R[11] = crc, v
			if run1(t, c, raw, thumb); c.R[5] != want {
				t.Fatalf("thumb %v, %d bytes, polynomial %#x: %#x, want %#x", thumb, 1<<size, poly, c.R[5], want)
			}
		}
	}
}

func TestVSEL(t *testing.T) {
	for cc := range 4 {
		for flags := range uint32(16) {
			n, z, v := flags>>3&1 != 0, flags>>2&1 != 0, flags&1 != 0
			holds := [4]bool{z, v, n == v, !z && n == v}[cc]
			for _, dbl := range []bool{false, true} {
				raw := 0xfe000a00 | uint32(cc)<<20 | at(21, 9, 30, dbl) | uint32(b2i(dbl))<<8
				both(t, raw, func(run func(c *CPU)) {
					c := blank()
					for i := range c.D {
						c.D[i] = r64(i)
					}
					c.NZCV = flags << 28
					want := c.D
					switch {
					case dbl && holds:
						want[21] = want[9]
					case dbl:
						want[21] = want[30]
					case holds:
						want[10] = want[10]&allOnes32 | want[4]>>32<<32
					default:
						want[10] = want[10]&allOnes32 | want[15]<<32
					}
					if run(c); c.D != want {
						t.Fatalf("%#x with flags %x: wrong", raw, flags)
					}
				})
			}
		}
	}
}

func r64(i int) uint64 { return uint64(i+1) * 0x9e3779b97f4a7c15 }

// numbers has every kind of double or single: edges, halves, and any bits.
func numbers(r *rand.Rand, f format) uint64 {
	if f == single {
		v := math.Float32bits(float32(r.IntN(4000)-2000) / 4)
		switch r.IntN(4) {
		case 0:
			v = r.Uint32()
		case 1:
			v = math.Float32bits(float32(math.Ldexp(r.Float64()*2-1, r.IntN(70)-20)))
		case 2:
			v = []uint32{0, 1 << 31, 1, 0x807fffff, 0x7f800000, 0xff800000, 0x7fc00001, 0xffc12345, 0x7f800001, 0xffa00000, 0x3effffff, 0x3f000000,
				0x3f000001, 0xbeffffff, 0xbf000000, 0x4effffff, 0x4f000000, 0xcf000000, 0xcf000001, 0x4f7fffff, 0x4f800000, 0x4b000000, 0x4affffff, 0x4b7fffff}[r.IntN(24)]
		}
		return uint64(v)
	}
	switch r.IntN(4) {
	case 0:
		return r.Uint64()
	case 1:
		return math.Float64bits(math.Ldexp(r.Float64()*2-1, r.IntN(90)-20))
	case 2:
		return []uint64{0, 1 << 63, 1, 0x800fffffffffffff, 0x7ff0000000000000, 0xfff0000000000000, 0x7ff8000000000001, 0xfff8000000012345, 0x7ff0000000000001, 0xfff4000000000000,
			0x3fdfffffffffffff, 0x3fe0000000000000, 0x3fe0000000000001, 0xbfe0000000000000, 0x41dfffffffc00000, 0x41dfffffffe00000, 0x41e0000000000000, 0xc1e0000000000000,
			0xc1e0000000100000, 0xc1e0000000200000, 0x41efffffffe00000, 0x41effffffff00000, 0x4330000000000000, 0x432fffffffffffff}[r.IntN(24)]
	}
	return math.Float64bits(float64(r.IntN(4000)-2000) / 4)
}

// value is what bits are as a number.
func value(v uint64, f format) float64 {
	if f == single {
		return float64(math.Float32frombits(uint32(v)))
	}
	return math.Float64frombits(v)
}

func encode(v float64, f format) uint64 {
	if f == single {
		return uint64(math.Float32bits(float32(v)))
	}
	return math.Float64bits(v)
}

func isSignaling(v uint64, f format) bool {
	return math.IsNaN(value(v, f)) && v&(1<<(f.frac-1)) == 0
}

var rounders = map[uint32]func(float64) float64{
	toAway: math.Round, toNearest: math.RoundToEven, toPlusInf: math.Ceil, toMinusInf: math.Floor, toZero: math.Trunc,
}

// VRINT and VCVT with a rounding of their own, against Go's math.
func TestRounding(t *testing.T) {
	r := rand.New(rand.NewPCG(8, 5))
	type form struct {
		raw    uint32
		mode   uint32 // 99: what FPSCR says
		exact  bool
		signed bool
	}
	var rints, ints []form
	for k, mode := range []uint32{toAway, toNearest, toPlusInf, toMinusInf} {
		rints = append(rints, form{raw: 0xfeb80a40 | uint32(k)<<16, mode: mode})
		ints = append(ints, form{raw: 0xfebc0a40 | uint32(k)<<16, mode: mode}, form{raw: 0xfebc0ac0 | uint32(k)<<16, mode: mode, signed: true})
	}
	rints = append(rints, form{raw: 0xeeb60a40, mode: 99}, form{raw: 0xeeb60ac0, mode: toZero}, form{raw: 0xeeb70a40, mode: 99, exact: true})
	for range 40000 {
		f, dbl := single, r.IntN(2) == 1
		if dbl {
			f = double
		}
		v, toInt := numbers(r, f), r.IntN(2) == 1
		x := value(v, f)
		op := rints[r.IntN(len(rints))]
		if toInt {
			op = ints[r.IntN(len(ints))]
		}
		fpscr := uint32(r.IntN(4))<<22 | uint32(r.IntN(2))<<24 | uint32(r.IntN(2))<<25 // RMode, FZ, DN
		mode := op.mode
		if mode == 99 {
			mode = fpscr >> 22 & 3
		}
		wantExc := uint32(0)
		if fpscr&(1<<24) != 0 && x != 0 && v&^f.sign()>>f.frac == 0 {
			x, wantExc = math.Copysign(0, x), excID
		}
		whole := rounders[mode](x)
		var want uint64
		d := 21
		if toInt {
			lo, hi := 0.0, float64(math.MaxUint32)
			if op.signed {
				lo, hi = math.MinInt32, math.MaxInt32
			}
			switch {
			case math.IsNaN(x):
				wantExc |= excIO
			case whole < lo:
				want, wantExc = uint64(uint32(int64(lo))), wantExc|excIO
			case whole > hi:
				want, wantExc = uint64(uint32(int64(hi))), wantExc|excIO
			default:
				if want = uint64(uint32(int64(whole))); whole != x {
					wantExc |= excIX
				}
			}
		} else {
			switch {
			case math.IsNaN(x):
				if want = v | 1<<(f.frac-1); fpscr&(1<<25) != 0 {
					want = 0x7fc00000
					if dbl {
						want = 0x7ff8000000000000
					}
				}
				if isSignaling(v, f) {
					wantExc |= excIO
				}
			default:
				if want = encode(math.Copysign(whole, x), f); op.exact && whole != x {
					wantExc |= excIX
				}
			}
		}
		raw := op.raw | uint32(b2i(dbl))<<8
		if toInt {
			raw |= at(d, 0, 0, false) | at(0, 0, 11, dbl)
		} else {
			raw |= at(d, 0, 11, dbl)
		}
		both(t, raw, func(run func(c *CPU)) {
			c := blank()
			c.FPSCR = fpscr
			if dbl {
				c.D[11] = v
			} else {
				c.D[5] = v << 32
			}
			run(c)
			got := c.D[21]
			if toInt || !dbl {
				got = c.D[10] >> 32
			}
			if got != want || c.FPSCR^fpscr != wantExc {
				t.Fatalf("%#x of %#x (%v) with fpscr %#x: %#x exc %#x, want %#x exc %#x", raw, v, x, fpscr, got, c.FPSCR^fpscr, want, wantExc)
			}
		})
	}
}

func TestNEONRounding(t *testing.T) {
	r := rand.New(rand.NewPCG(8, 6))
	type form struct {
		raw, mode     uint32
		toInt, signed bool
		exact         bool
	}
	forms := []form{{raw: 0xf3ba0400, mode: toNearest}, {raw: 0xf3ba0480, mode: toNearest, exact: true}, {raw: 0xf3ba0500, mode: toAway},
		{raw: 0xf3ba0580, mode: toZero}, {raw: 0xf3ba0680, mode: toMinusInf}, {raw: 0xf3ba0780, mode: toPlusInf}}
	for k, mode := range []uint32{toAway, toNearest, toPlusInf, toMinusInf} {
		forms = append(forms, form{raw: 0xf3bb0000 | uint32(k)<<8, mode: mode, toInt: true, signed: true}, form{raw: 0xf3bb0080 | uint32(k)<<8, mode: mode, toInt: true})
	}
	for range 20000 {
		op := forms[r.IntN(len(forms))]
		q := r.IntN(2)
		var in, want [4]uint32
		exc := uint32(0)
		for k := range 2 + 2*q {
			in[k] = uint32(numbers(r, single))
			x := value(uint64(in[k]), single)
			if x != 0 && in[k]<<1>>24 == 0 { // flushed, always
				x, exc = math.Copysign(0, x), exc|excID
			}
			whole := rounders[op.mode](x)
			switch {
			case math.IsNaN(x) && op.toInt:
				exc |= excIO
			case math.IsNaN(x):
				if want[k] = 0x7fc00000; isSignaling(uint64(in[k]), single) {
					exc |= excIO
				}
			case !op.toInt:
				if want[k] = math.Float32bits(float32(math.Copysign(whole, x))); op.exact && whole != x {
					exc |= excIX
				}
			default:
				lo, hi := 0.0, float64(math.MaxUint32)
				if op.signed {
					lo, hi = math.MinInt32, math.MaxInt32
				}
				if whole < lo || whole > hi {
					whole, exc = max(lo, min(hi, whole)), exc|excIO
				} else if whole != x {
					exc |= excIX
				}
				want[k] = uint32(int64(whole))
			}
		}
		both(t, op.raw|uint32(q)<<6|at(18, 0, 4, true), func(run func(c *CPU)) {
			c := blank()
			c.FPSCR = uint32(r.IntN(4)) << 22 // of no effect
			before := c.FPSCR
			c.D[4], c.D[5] = uint64(in[0])|uint64(in[1])<<32, uint64(in[2])|uint64(in[3])<<32
			run(c)
			if c.D[18] != uint64(want[0])|uint64(want[1])<<32 || c.D[19] != uint64(want[2])|uint64(want[3])<<32 || c.FPSCR^before != exc {
				t.Fatalf("%#x of %x: %x %x exc %#x, want %x exc %#x", op.raw, in, c.D[18], c.D[19], c.FPSCR^before, want, exc)
			}
		})
	}
}

// VMAXNM and VMINNM: as VMAX and VMIN, but for a quiet NaN, which loses to any number.
func TestMaxNum(t *testing.T) {
	r := rand.New(rand.NewPCG(8, 7))
	quiet := func(v uint64, f format) uint64 { return v | 1<<(f.frac-1) }
	for range 40000 {
		f, dbl, neon := single, r.IntN(3) == 0, false
		if dbl {
			f = double
		} else {
			neon = r.IntN(2) == 0
		}
		a, b, least := numbers(r, f), numbers(r, f), r.IntN(2)
		x, y := value(a, f), value(b, f)
		want, exc := uint64(0), uint32(0)
		flushed := func(v uint64) uint64 {
			if neon && v&^f.sign()>>f.frac == 0 && v&^f.sign() != 0 {
				exc |= excID
				return v & f.sign()
			}
			return v
		}
		sa, sb := isSignaling(a, f), isSignaling(b, f)
		a2, b2 := flushed(a), flushed(b)
		switch {
		case sa || sb || math.IsNaN(x) && math.IsNaN(y):
			if want = quiet(a, f); !sa && (sb || !math.IsNaN(x)) {
				want = quiet(b, f)
			}
			if neon {
				want = 0x7fc00000
			}
			if sa || sb {
				exc |= excIO
			}
		case math.IsNaN(x):
			want = b2
		case math.IsNaN(y):
			want = a2
		case least == 1:
			want = encode(math.Min(value(a2, f), value(b2, f)), f)
		default:
			want = encode(math.Max(value(a2, f), value(b2, f)), f)
		}
		if neon {
			both(t, 0xf3000f10|uint32(least)<<21|at(3, 20, 31, true), func(run func(c *CPU)) {
				c := blank()
				c.D[20], c.D[31] = a<<32, b<<32
				if run(c); c.D[3] != want<<32 || c.FPSCR != exc {
					t.Fatalf("neon %d of %#x, %#x: %#x exc %#x, want %#x exc %#x", least, a, b, c.D[3]>>32, c.FPSCR, want, exc)
				}
			})
			continue
		}
		both(t, 0xfe800a00|uint32(least)<<6|uint32(b2i(dbl))<<8|at(3, 20, 31, dbl), func(run func(c *CPU)) {
			c := blank()
			var got uint64
			if dbl {
				c.D[20], c.D[31] = a, b
				run(c)
				got = c.D[3]
			} else {
				c.D[10], c.D[15] = a, b<<32
				run(c)
				got = c.D[1] >> 32
			}
			if got != want || c.FPSCR != exc {
				t.Fatalf("%d of %#x, %#x: %#x exc %#x, want %#x exc %#x", least, a, b, got, c.FPSCR, want, exc)
			}
		})
	}
}

// Half precision from and to double: once, not through single.
func TestHalfOfDouble(t *testing.T) {
	r := rand.New(rand.NewPCG(8, 8))
	for v := range uint32(1 << 16) {
		top := v & 1
		both(t, 0xeeb20b40|top<<7|at(19, 0, 0, true)|at(0, 0, 9, false), func(run func(c *CPU)) {
			c := blank()
			c.D[4] = uint64(v) << (32 + 16*top)
			run(c)
			if v&0x7fff > 0x7c00 {
				if want := uint64(v>>15)<<63 | 0x7ff8<<48 | uint64(v&0x3ff)<<42; c.D[19] != want {
					t.Fatalf("%#x is %#x, want %#x", v, c.D[19], want)
				}
			} else if v&0x7fff == 0x7c00 && math.IsInf(math.Float64frombits(c.D[19]), 1-2*int(v>>15)) {
			} else if v&0x7fff < 0x7c00 && exact(c.D[19], double).Cmp(exactHalf(v)) == 0 && c.D[19]>>63 == uint64(v>>15) {
			} else {
				t.Fatalf("%#x is %#x", v, c.D[19])
			}
		})
	}
	for range 30000 {
		v := uint64(1023-26+r.IntN(44))<<52 | r.Uint64()&(1<<52-1) | r.Uint64()&(1<<63)
		if r.IntN(2) == 0 { // near a half of the last place
			v = v&^(1<<41-1) + uint64(r.IntN(3)-1)
		}
		mode, top := r.Uint32N(4), r.Uint32N(2)
		want, exc := expected(exact(v, double), false, half, mode, false)
		both(t, 0xeeb30b40|top<<7|at(9, 0, 0, false)|at(0, 0, 19, true), func(run func(c *CPU)) {
			c := blank()
			c.FPSCR, c.D[19], c.D[4] = mode<<22, v, 0x1111222233334444
			run(c)
			sh := 32 + 16*top
			if got := c.D[4] >> sh & 0xffff; got != want || c.FPSCR&0xff != exc || c.D[4]&^(0xffff<<sh) != 0x1111222233334444&^(0xffff<<sh) {
				t.Fatalf("%#x mode %d: %#x exc %#x, want %#x exc %#x", v, mode, got, c.FPSCR&0xff, want, exc)
			}
		})
	}
}

func TestHLT(t *testing.T) {
	for _, x := range []struct {
		raw   uint32
		thumb bool
	}{{0xe1000070, false}, {0xba80, true}} {
		c := New()
		var in inst
		var h handler
		if x.thumb {
			h, _ = decodeThumb16(&in, x.raw, 0, false)
		} else {
			h, _ = decodeARM(&in, x.raw, 0)
		}
		if h == nil {
			t.Fatalf("%#x is undefined", x.raw)
		}
		var got uint32
		c.AddInterruptHook(func(kind uint32) { got = kind })
		if h(c, &in); got != arm64.ExcpHLT || c.PC != 0 {
			t.Errorf("%#x raised %d", x.raw, got)
		}
	}
}

// Beside the instructions of ARMv8 and not of it, for LLVM too.
func TestARMv8Undefined(t *testing.T) {
	for _, raw := range []uint32{
		0xe1b01c9f, 0xe1a0fc91, // lda and stl of 64 bits
		0xe180ec91, 0xe1901d9f, 0xe1901b9f, // another register in stl; neither lda nor ldaex
		0xe1600040, 0x01000040, // crc32 of 64 bits, with a condition
		0x01000070,                                                 // hlt with a condition
		0xfe000a40, 0xfeb80a00, 0xfebc0a00, 0xfeb40a40, 0xfe000a10, // of vsel, vrint, vcvt
	} {
		if h, _ := decodeARM(new(inst), raw, 0); h != nil {
			t.Errorf("%#x is defined", raw)
		}
	}
	for _, raw := range []uint32{0xe8d01fbf, 0xe8d01f6f, 0xfac0f0b0, 0xfe000a40, 0xfeb80a00} {
		if h, _ := decodeThumb32(new(inst), raw, 0); h != nil {
			t.Errorf("Thumb %#x is defined", raw)
		}
	}
}
