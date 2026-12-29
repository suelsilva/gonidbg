package arm32

import (
	"math"
	"math/big"
	"math/rand/v2"
	"testing"
)

// The expected values here come from exact arithmetic (math/big), rounded once by
// expected: how the manual says it, and nothing in common with softfloat.go.

const enough = 5000 // bits: more than the largest and smallest double are apart

func exact(v uint64, f format) *big.Float {
	e, m := int(v>>f.frac)&f.expMax(), v&(1<<f.frac-1)
	if e != 0 {
		m |= 1 << f.frac
	} else {
		e = 1
	}
	x := new(big.Float).SetPrec(enough).SetUint64(m)
	x.SetMantExp(x, e-f.bias()-int(f.frac))
	if v&f.sign() != 0 {
		x.Neg(x)
	}
	return x
}

// expected rounds x, or what is just beyond it if more is set.
func expected(x *big.Float, more bool, f format, mode uint32, fz bool) (v uint64, exc uint32) {
	neg := x.Signbit()
	a := new(big.Float).SetPrec(enough).Abs(x)
	e := a.MantExp(nil) - 1 // a is in [2^e, 2^(e+1))
	minExp := 1 - f.bias()
	tiny := e < minExp
	if tiny && fz {
		return signed(neg, 0, f), excUF
	}
	ulp := max(e, minExp) - int(f.frac)
	scaled := new(big.Float).SetPrec(enough).SetMantExp(a, -ulp)
	n, _ := scaled.Int(nil)
	rest := new(big.Float).SetPrec(enough).Sub(scaled, new(big.Float).SetPrec(enough).SetInt(n))
	inexact := rest.Sign() != 0 || more
	m := n.Uint64()
	up := false
	switch half := rest.Cmp(big.NewFloat(0.5)); mode {
	case toNearest:
		up = half > 0 || half == 0 && (more || m&1 != 0)
	case toPlusInf:
		up = inexact && !neg
	case toMinusInf:
		up = inexact && neg
	}
	if up {
		m++
	}
	if inexact {
		exc |= excIX
		if tiny {
			exc |= excUF
		}
	}
	if !tiny {
		m += uint64(e-minExp) << f.frac
	}
	if m >= f.inf() {
		exc |= excOF | excIX
		m = f.inf()
		if mode == toZero || mode == toPlusInf && neg || mode == toMinusInf && !neg {
			m = f.largest()
		}
	}
	return signed(neg, m, f), exc
}

// operand returns a finite number, often one that makes trouble.
func operand(r *rand.Rand, f format, near uint64) uint64 {
	v := r.Uint64() & (1<<f.width - 1)
	switch r.IntN(8) {
	case 0: // denormal
		v &= f.sign() | 1<<f.frac - 1
	case 1: // few bits
		v &^= 1<<(f.frac-3) - 1
	case 2, 3, 4: // close to the other one, so that they cancel
		d := uint64(r.IntN(4)) << f.frac
		v = near&^(1<<f.frac-1) + d | v&(1<<f.frac-1)
	case 5:
		v = near + uint64(r.IntN(5)) - 2
	case 6:
		v = []uint64{0, 1, f.largest(), 1 << f.frac, 1<<f.frac - 1, uint64(f.bias()) << f.frac, uint64(f.bias()-1) << f.frac}[r.IntN(7)] | v&f.sign()
	}
	v &= 1<<f.width - 1
	if v&^f.sign() >= f.inf() {
		v &^= 1 << f.frac * 2
	}
	return v
}

func TestArithmeticIsExact(t *testing.T) {
	r := rand.New(rand.NewPCG(32, 1))
	for k := range 60000 {
		f := single
		if k%2 != 0 {
			f = double
		}
		a := operand(r, f, uint64(f.bias())<<f.frac)
		b := operand(r, f, a)
		d := operand(r, f, a)
		p := fpu{mode: r.Uint32N(4), fz: r.IntN(4) == 0}
		if r.IntN(3) == 0 { // what is left of a product and its own rounding
			near := fpu{mode: r.Uint32N(4)}
			if v := near.mul(a, b, f) ^ f.sign(); v&^f.sign() < f.inf() {
				d = v
			}
		}
		flushed := uint32(0)
		flush := func(v uint64) uint64 {
			if p.fz && v&^f.sign() != 0 && v&^f.sign() < 1<<f.frac {
				flushed = excID
				return v & f.sign()
			}
			return v
		}
		op := []string{"add", "sub", "mul", "div", "sqrt", "fma", "narrow", "widen"}[r.IntN(8)]
		x, y, z := exact(flush(a), f), new(big.Float), new(big.Float)
		if op != "sqrt" && op != "narrow" && op != "widen" {
			y = exact(flush(b), f)
		}
		if op == "fma" {
			z = exact(flush(d), f)
		}
		res := new(big.Float).SetPrec(enough)
		more := false
		to := f
		var got uint64
		q := p
		switch op {
		case "add":
			got = q.add(a, b, f)
			res.Add(x, y)
		case "sub":
			got = q.sub(a, b, f)
			res.Sub(x, y)
		case "mul":
			got = q.mul(a, b, f)
			res.Mul(x, y)
		case "fma":
			got = q.fma(d, a, b, f)
			res.Add(res.Mul(x, y), z)
		case "div":
			got = q.div(a, b, f)
			if x.Sign() == 0 || y.Sign() == 0 {
				continue // TestSpecialOperands
			}
			res.SetMode(big.ToZero).Quo(x, y)
			more = res.Acc() != big.Exact
		case "sqrt":
			if a&f.sign() != 0 || x.Sign() == 0 {
				continue
			}
			got = q.sqrt(a, f)
			res.SetPrec(300).Sqrt(x) // to nearest: step below the root if it is above
			for new(big.Float).SetPrec(700).Mul(res, res).Cmp(x) > 0 {
				res.SetMode(big.ToZero).Sub(res, new(big.Float).SetMantExp(res, -299))
			}
			more = new(big.Float).SetPrec(700).Mul(res, res).Cmp(x) != 0
		case "narrow":
			if f != double {
				continue
			}
			to = single
			got = q.convert(a, f, to)
			res.Set(x)
		case "widen":
			if f != single {
				continue
			}
			to = double
			got = q.convert(a, f, to)
			res.Set(x)
		}
		if res.Sign() == 0 {
			if got&^to.sign() != 0 || q.exc != flushed {
				t.Fatalf("%s %x %x %x mode %d: %x exc %x, want zero", op, a, b, d, p.mode, got, q.exc)
			}
			continue
		}
		want, exc := expected(res, more, to, p.mode, p.fz)
		if got != want || q.exc != exc|flushed {
			t.Fatalf("%s %x %x %x mode %d fz %v width %d: %x exc %x, want %x exc %x", op, a, b, d, p.mode, p.fz, f.width, got, q.exc, want, exc|flushed)
		}
	}
}

func TestIntegerConversions(t *testing.T) {
	r := rand.New(rand.NewPCG(32, 2))
	for k := range 40000 {
		f := []format{single, double}[k%2]
		mode, unsigned := r.Uint32N(4), r.IntN(2) == 0
		n, scale := []uint{16, 32}[r.IntN(2)], r.IntN(33)
		// To an integer: numbers around the size of one.
		v := uint64(f.bias()-40+r.IntN(80))<<f.frac | r.Uint64()&(1<<f.frac-1)
		if r.IntN(3) == 0 {
			v &^= 1<<(f.frac-4) - 1
		}
		v |= r.Uint64() & f.sign()
		p := fpu{mode: mode}
		got := p.toInt(v, scale, n, unsigned, mode, f)
		x := exact(v, f)
		x.SetMantExp(x, scale)
		i, _ := x.Int(nil) // towards zero
		rest := new(big.Float).SetPrec(enough).Sub(x, new(big.Float).SetPrec(enough).SetInt(i))
		half := new(big.Float).Abs(rest).Cmp(big.NewFloat(0.5))
		away := mode == toNearest && (half > 0 || half == 0 && i.Bit(0) == 1) || mode == toPlusInf && rest.Sign() > 0 || mode == toMinusInf && rest.Sign() < 0
		if away {
			i.Add(i, big.NewInt(int64(x.Sign())))
		}
		lo, hi := big.NewInt(-1<<(n-1)), big.NewInt(1<<(n-1)-1)
		if unsigned {
			lo, hi = big.NewInt(0), big.NewInt(1<<n-1)
		}
		exc := uint32(0)
		if rest.Sign() != 0 {
			exc = excIX
		}
		if i.Cmp(lo) < 0 {
			i, exc = lo, excIO
		} else if i.Cmp(hi) > 0 {
			i, exc = hi, excIO
		}
		if want := uint64(i.Int64()) & (1<<n - 1); got != want || p.exc != exc {
			t.Fatalf("%x * 2^%d to %d bits, unsigned %v, mode %d: %x exc %x, want %x exc %x", v, scale, n, unsigned, mode, got, p.exc, want, exc)
		}

		w := int64(int32(r.Uint32())) >> r.IntN(31)
		if unsigned {
			w = int64(uint32(w))
		}
		if w == 0 {
			continue
		}
		p = fpu{}
		got = p.fromInt(w, scale, mode, f)
		x = new(big.Float).SetPrec(enough).SetInt64(w)
		x.SetMantExp(x, -scale)
		if want, exc := expected(x, false, f, mode, false); got != want || p.exc != exc {
			t.Fatalf("%d * 2^-%d, mode %d: %x exc %x, want %x exc %x", w, scale, mode, got, p.exc, want, exc)
		}
	}
}

// One root in 2048 has nothing but zeros where a double ends, and is not exact.
func TestSquareRootIsInexact(t *testing.T) {
	r := rand.New(rand.NewPCG(32, 5))
	for range 100000 {
		x := 1 + 3*r.Float64()
		p := fpu{mode: toZero}
		root := math.Float64frombits(p.sqrt(math.Float64bits(x), double))
		if exact := math.FMA(root, root, -x) == 0; exact == (p.exc == excIX) {
			t.Fatalf("root of %x is %x: exc %x", x, root, p.exc)
		}
	}
}

// Every half-precision number, there and back, in both formats.
func TestHalfPrecision(t *testing.T) {
	for v := range uint32(1 << 16) {
		for _, alt := range []bool{false, true} {
			p := fpu{}
			s := p.fromHalf(uint16(v), alt, single)
			back := p.toHalf(s, alt, single)
			want := uint16(v)
			if !alt && v&0x7fff > 0x7c00 {
				want |= 0x200 // quiet
			}
			if back != want {
				t.Fatalf("%#x (alternative %v) gives %#x and back %#x", v, alt, s, back)
			}
			if x := uint32(v & 0x7fff); (alt || x < 0x7c00) && exact(s, single).Cmp(exactHalf(v)) != 0 {
				t.Fatalf("%#x is not %#x", v, s)
			}
		}
	}
	// Rounded to half, against the exact rule; and past the largest.
	r := rand.New(rand.NewPCG(32, 3))
	for range 30000 {
		v := uint64(127-26+r.IntN(44))<<23 | r.Uint64()&0x7fffff | r.Uint64()&(1<<31)
		p := fpu{mode: r.Uint32N(4)}
		want, exc := expected(exact(v, single), false, half, p.mode, false)
		if got := p.toHalf(v, false, single); uint64(got) != want || p.exc != exc {
			t.Fatalf("%#x mode %d to half: %#x exc %x, want %#x exc %x", v, p.mode, got, p.exc, want, exc)
		}
	}
	for v, want := range map[uint64][2]uint32{
		0x47ffe000: {0x7fff, 0}, 0x47fff000: {0x7fff, excIO}, 0x47ffe800: {0x7fff, excIX}, 0x477ff000: {0x7c00, excIX},
		0x7f800000: {0x7fff, excIO}, 0xff800000: {0xffff, excIO}, 0x7fc00000: {0, excIO}, 0xffc00000: {0x8000, excIO}, 0x47800000: {0x7c00, 0},
	} {
		p := fpu{}
		if got := p.toHalf(v, true, single); uint32(got) != want[0] || p.exc != want[1] {
			t.Errorf("%#x to the alternative format: %#x exc %x, want %#x exc %x", v, got, p.exc, want[0], want[1])
		}
	}
}

// exactHalf reads a half as the alternative format, which agrees with IEEE's
// where that has numbers.
func exactHalf(v uint32) *big.Float {
	e, m := int(v>>10&31), uint64(v&0x3ff)
	if e != 0 {
		m |= 0x400
	} else {
		e = 1
	}
	x := new(big.Float).SetUint64(m)
	x.SetMantExp(x, e-25)
	if v>>15 != 0 {
		x.Neg(x)
	}
	return x
}

// Infinities, zeros and NaNs, worked out by hand from the manual's pseudocode.
func TestSpecialOperands(t *testing.T) {
	const (
		one, two     = 0x3f800000, 0x40000000
		inf, minf    = 0x7f800000, 0xff800000
		zero, mzero  = 0, 0x80000000
		def          = 0x7fc00000
		q1, q2       = 0x7fc00001, 0xffc00002 // quiet
		s1, s2       = 0x7f800001, 0xff800002 // signalling
		quietS1      = 0x7fc00001
		quietS2      = 0xffc00002
		tiny, mtiny  = 0x00000001, 0x80000001
		add, sub     = 'a', 's'
		mul, div     = 'm', 'd'
		fma, root    = 'f', 'r'
		cmp, cmpe    = 'c', 'e'
		wide, minNrm = 'w', 0x00800000
	)
	for _, c := range []struct {
		op      rune
		a, b, d uint64
		p       fpu
		want    uint64
		exc     uint32
	}{
		{op: add, a: inf, b: minf, want: def, exc: excIO}, {op: add, a: inf, b: inf, want: inf}, {op: sub, a: inf, b: inf, want: def, exc: excIO},
		{op: add, a: zero, b: mzero, want: zero}, {op: add, a: mzero, b: mzero, want: mzero}, {op: add, a: zero, b: mzero, p: fpu{mode: toMinusInf}, want: mzero},
		{op: sub, a: one, b: one, want: zero}, {op: sub, a: one, b: one, p: fpu{mode: toMinusInf}, want: mzero}, {op: sub, a: mzero, b: zero, want: mzero},
		{op: mul, a: inf, b: zero, want: def, exc: excIO}, {op: mul, a: minf, b: two, want: minf}, {op: mul, a: mzero, b: two, want: mzero},
		{op: div, a: one, b: zero, want: inf, exc: excDZ}, {op: div, a: one, b: mzero, want: minf, exc: excDZ}, {op: div, a: zero, b: zero, want: def, exc: excIO},
		{op: div, a: inf, b: inf, want: def, exc: excIO}, {op: div, a: inf, b: zero, want: inf}, {op: div, a: one, b: minf, want: mzero},
		{op: root, a: 0xbf800000, want: def, exc: excIO}, {op: root, a: mzero, want: mzero}, {op: root, a: inf, want: inf}, {op: root, a: minf, want: def, exc: excIO},
		// The first signalling NaN goes before a quiet one, and comes out quiet.
		{op: add, a: q1, b: q2, want: q1}, {op: add, a: q2, b: s1, want: quietS1, exc: excIO}, {op: add, a: s2, b: s1, want: quietS2, exc: excIO}, {op: add, a: one, b: q2, want: q2},
		{op: sub, a: one, b: q2, want: q2}, {op: sub, a: q1, b: s2, want: quietS2, exc: excIO},
		{op: add, a: q1, b: q2, p: fpu{dn: true}, want: def}, {op: mul, a: s2, b: one, p: fpu{dn: true}, want: def, exc: excIO},
		{op: root, a: s2, want: quietS2, exc: excIO}, {op: root, a: q2, want: q2},
		// Of a fused d + a*b, the addend is looked at first.
		{op: fma, d: q2, a: q1, b: one, want: q2}, {op: fma, d: q2, a: s1, b: one, want: quietS1, exc: excIO}, {op: fma, d: q2, a: inf, b: zero, want: def, exc: excIO},
		{op: fma, d: s2, a: inf, b: zero, want: quietS2, exc: excIO}, {op: fma, d: one, a: zero, b: inf, want: def, exc: excIO},
		{op: fma, d: minf, a: inf, b: one, want: def, exc: excIO}, {op: fma, d: inf, a: one, b: one, want: inf}, {op: fma, d: mzero, a: mzero, b: one, want: mzero},
		{op: fma, d: zero, a: mzero, b: one, want: zero}, {op: fma, d: zero, a: mzero, b: one, p: fpu{mode: toMinusInf}, want: mzero}, {op: fma, d: one, a: zero, b: two, want: one},
		// Flushed operands and results.
		{op: add, a: tiny, b: one, p: fpu{fz: true}, want: one, exc: excID}, {op: add, a: mtiny, b: mtiny, p: fpu{fz: true}, want: mzero, exc: excID},
		{op: mul, a: minNrm, b: 0x3f000000, p: fpu{fz: true}, want: zero, exc: excUF}, {op: mul, a: minNrm, b: 0x3f000000, want: 0x00400000},
		{op: div, a: one, b: tiny, p: fpu{fz: true}, want: inf, exc: excDZ | excID},
		{op: cmp, a: one, b: two, want: flagN}, {op: cmp, a: two, b: one, want: flagC}, {op: cmp, a: zero, b: mzero, want: flagZ | flagC}, {op: cmp, a: minf, b: inf, want: flagN},
		{op: cmp, a: mtiny, b: tiny, want: flagN}, {op: cmp, a: mtiny, b: tiny, p: fpu{fz: true}, want: flagZ | flagC, exc: excID}, {op: cmp, a: 0xc0000000, b: 0xbf800000, want: flagN},
		{op: cmp, a: q1, b: one, want: flagC | flagV}, {op: cmp, a: s1, b: one, want: flagC | flagV, exc: excIO}, {op: cmpe, a: one, b: q1, want: flagC | flagV, exc: excIO},
		{op: wide, a: s2, want: 0xfff8000040000000, exc: excIO}, {op: wide, a: q1, want: 0x7ff8000020000000}, {op: wide, a: q1, p: fpu{dn: true}, want: 0x7ff8000000000000},
		{op: wide, a: minf, want: 0xfff0000000000000}, {op: wide, a: mzero, want: 1 << 63},
	} {
		p := c.p
		var got uint64
		switch c.op {
		case add:
			got = p.add(c.a, c.b, single)
		case sub:
			got = p.sub(c.a, c.b, single)
		case mul:
			got = p.mul(c.a, c.b, single)
		case div:
			got = p.div(c.a, c.b, single)
		case fma:
			got = p.fma(c.d, c.a, c.b, single)
		case root:
			got = p.sqrt(c.a, single)
		case cmp, cmpe:
			got = uint64(p.compare(c.a, c.b, c.op == cmpe, single))
		case wide:
			got = p.convert(c.a, single, double)
		}
		if got != c.want || p.exc != c.exc {
			t.Errorf("%c a=%x b=%x d=%x %+v: %x exc %x, want %x exc %x", c.op, c.a, c.b, c.d, c.p, got, p.exc, c.want, c.exc)
		}
	}
}

// The host's arithmetic is only a short cut.
func TestHardMatchesSoft(t *testing.T) {
	r := rand.New(rand.NewPCG(32, 4))
	c, used := New(), 0
	c.FPSCR = excIX
	for k := range 200000 {
		f := []format{single, double}[k%2]
		a := operand(r, f, uint64(f.bias())<<f.frac)
		b := operand(r, f, a)
		if r.IntN(8) == 0 {
			a &= f.sign()
		}
		if r.IntN(8) == 0 {
			b &= f.sign()
		}
		op := []uint32{vADD, vSUB, vMUL, vDIV}[r.IntN(4)]
		got, ok := c.hard(op, a, b, f)
		if !ok {
			continue
		}
		used++
		p := fpu{}
		want := uint64(0)
		switch op {
		case vADD:
			want = p.add(a, b, f)
		case vSUB:
			want = p.sub(a, b, f)
		case vMUL:
			want = p.mul(a, b, f)
		case vDIV:
			want = p.div(a, b, f)
		}
		if got != want || p.exc&^excIX != 0 {
			t.Fatalf("op %d %x %x: %x, want %x exc %x", op, a, b, got, want, p.exc)
		}
	}
	if used < 50000 {
		t.Errorf("used only %d times", used)
	}
	for _, status := range []uint32{0, excIX | toPlusInf<<22, excIX | toMinusInf<<22, excIX | toZero<<22} {
		c.FPSCR = status
		if _, ok := c.hard(vADD, 0x3f800000, 0x3f800000, single); ok {
			t.Errorf("used with FPSCR = %#x", status)
		}
	}
}
