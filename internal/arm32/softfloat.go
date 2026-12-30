package arm32

import (
	"math"
	"math/bits"
)

// Floating point as the ARM manual writes it: every rounding mode, exception
// bits, flush-to-zero, default NaNs. It is integer arithmetic, since Go gives
// neither the modes nor the exceptions of the host's; see hard for the short cut.

// Exception bits, as in FPSCR.
const (
	excIO = 1 << 0 // invalid
	excDZ = 1 << 1 // division by zero
	excOF = 1 << 2
	excUF = 1 << 3
	excIX = 1 << 4 // inexact
	excID = 1 << 7 // a denormal operand was flushed
)

const (
	fpscrDN  = 1 << 25
	fpscrFZ  = 1 << 24
	fpscrFZH = 1 << 19 // FZ16
	fpscrAHP = 1 << 26
	fpscrQC  = 1 << 27
)

// Rounding modes, as in FPSCR.
const (
	toNearest = iota
	toPlusInf
	toMinusInf
	toZero
	toAway // to nearest, and halves away from zero: only in instructions of ARMv8
)

// format is an IEEE 754 binary format.
type format struct{ width, frac uint }

var (
	half   = format{16, 10}
	brain  = format{16, 7} // BF16
	single = format{32, 23}
	double = format{64, 52}
)

func (f format) expMax() int     { return 1<<(f.width-1-f.frac) - 1 }
func (f format) bias() int       { return f.expMax() >> 1 }
func (f format) sign() uint64    { return 1 << (f.width - 1) }
func (f format) inf() uint64     { return uint64(f.expMax()) << f.frac }
func (f format) quiet() uint64   { return 1 << (f.frac - 1) }
func (f format) defNaN() uint64  { return f.inf() | f.quiet() }
func (f format) largest() uint64 { return f.inf() - 1 }

// fpu is the part of FPSCR that operations read and write.
type fpu struct {
	mode   uint32
	fz, dn bool
	fz16   bool // of half precision, but for conversions to it and from it
	exc    uint32
}

// flushes says that denormals are zero.
func (p *fpu) flushes(f format) bool {
	if f == half {
		return p.fz16
	}
	return p.fz
}

func (c *CPU) fpu() fpu {
	return fpu{mode: c.FPSCR >> 22 & 3, fz: c.FPSCR&fpscrFZ != 0, dn: c.FPSCR&fpscrDN != 0}
}

const (
	isZero = iota
	isNumber
	isInf
	isNaN
	isSNaN
)

// number is an operand taken apart. A number is sig * 2^exp, sig having bit 63.
type number struct {
	kind int
	neg  bool
	exp  int
	sig  uint64
	raw  uint64
}

func (p *fpu) unpack(v uint64, f format) number {
	n := number{raw: v, neg: v&f.sign() != 0}
	e, m := int(v>>f.frac)&f.expMax(), v&(1<<f.frac-1)
	switch {
	case e == f.expMax() && m == 0:
		n.kind = isInf
	case e == f.expMax():
		n.kind = isNaN
		if m&f.quiet() == 0 {
			n.kind = isSNaN
		}
	case e == 0 && m == 0:
	case e == 0 && p.flushes(f):
		if f != half {
			p.exc |= excID
		}
	default:
		n.kind = isNumber
		if e == 0 {
			e = 1
		} else {
			m |= 1 << f.frac
		}
		lz := bits.LeadingZeros64(m)
		n.sig = m << lz
		n.exp = e - f.bias() - int(f.frac) - lz
	}
	return n
}

func (p *fpu) invalid(f format) uint64 {
	p.exc |= excIO
	return f.defNaN()
}

// nan is the result when some operand is a NaN: the first signalling one, or else
// the first. The caller knows there is one.
func (p *fpu) nan(f format, ops ...number) uint64 {
	var pick *number
	for i := range ops {
		if ops[i].kind == isSNaN {
			p.exc |= excIO
			pick = &ops[i]
			break
		}
		if ops[i].kind == isNaN && pick == nil {
			pick = &ops[i]
		}
	}
	if p.dn {
		return f.defNaN()
	}
	return pick.raw | f.quiet()
}

func signed(neg bool, v uint64, f format) uint64 {
	if neg {
		return v | f.sign()
	}
	return v
}

// round makes the result of (hi, lo) * 2^exp, where hi has bit 63 and lo is only
// what is left over.
func (p *fpu) round(neg bool, exp int, hi, lo uint64, f format) uint64 {
	e := exp + 63 + f.bias() // the biased exponent
	if e >= f.expMax() {
		p.exc |= excOF | excIX
		if p.mode == toZero || p.mode == toPlusInf && neg || p.mode == toMinusInf && !neg {
			return signed(neg, f.largest(), f)
		}
		return signed(neg, f.inf(), f)
	}
	drop := 63 - f.frac // bits of hi that do not fit
	tiny := e <= 0
	if tiny {
		if p.flushes(f) {
			p.exc |= excUF
			return signed(neg, 0, f)
		}
		drop += uint(min(1-e, 64))
	}
	var m uint64
	var halfway, more bool
	switch {
	case drop < 64:
		m = hi >> drop
		rest := hi << (64 - drop)
		halfway, more = rest>>63 != 0, rest<<1|lo != 0
	case drop == 64:
		halfway, more = true, hi<<1|lo != 0
	default:
		more = true
	}
	if !tiny {
		m = m&(1<<f.frac-1) | uint64(e)<<f.frac
	}
	if !halfway && !more {
		return signed(neg, m, f)
	}
	p.exc |= excIX
	if tiny {
		p.exc |= excUF
	}
	up := false
	switch p.mode {
	case toNearest:
		up = halfway && (more || m&1 != 0)
	case toPlusInf:
		up = !neg
	case toMinusInf:
		up = neg
	}
	if up {
		m++ // a carry out of the fraction goes to the exponent by itself
		if m == f.inf() {
			p.exc |= excOF
		}
	}
	return signed(neg, m, f)
}

// normalize rounds a 128-bit magnitude times 2^exp, exp being that of hi's bit 0.
func (p *fpu) normalize(neg bool, exp int, hi, lo uint64, f format) uint64 {
	if hi == 0 {
		hi, lo, exp = lo, 0, exp-64
	}
	lz := bits.LeadingZeros64(hi)
	if lz != 0 {
		hi, lo = hi<<lz|lo>>(64-lz), lo<<lz
	}
	return p.round(neg, exp-lz, hi, lo, f)
}

// sum adds two magnitudes of 128 bits, whose hi has bit 63 or 62.
func (p *fpu) sum(an bool, ae int, ah, al uint64, bn bool, be int, bh, bl uint64, f format) uint64 {
	if ae < be || ae == be && (ah < bh || ah == bh && al < bl) {
		an, ae, ah, al, bn, be, bh, bl = bn, be, bh, bl, an, ae, ah, al
	}
	// Room for a carry. The last bits are free: products have 106, at the top.
	al, ah, ae = al>>1|ah<<63, ah>>1, ae+1
	bl, bh, be = bl>>1|bh<<63, bh>>1, be+1
	if by := uint(ae - be); by != 0 { // what falls off b stays as its last bit
		var lost uint64
		switch {
		case by < 64:
			lost = bl << (64 - by)
			bl, bh = bl>>by|bh<<(64-by), bh>>by
		case by < 128:
			lost = bl | bh<<(127-by)<<1
			bl, bh = bh>>(by-64), 0
		default:
			lost, bl, bh = bl|bh, 0, 0
		}
		if lost != 0 {
			bl |= 1
		}
	}
	var carry uint64
	if an == bn {
		al, carry = bits.Add64(al, bl, 0)
		ah, _ = bits.Add64(ah, bh, carry)
	} else {
		al, carry = bits.Sub64(al, bl, 0)
		ah, carry = bits.Sub64(ah, bh, carry)
		if carry != 0 { // same exponent, not normalized the same
			al, carry = bits.Sub64(0, al, 0)
			ah, _ = bits.Sub64(0, ah, carry)
			an = !an
		}
	}
	if ah|al == 0 {
		return signed(p.mode == toMinusInf, 0, f)
	}
	return p.normalize(an, ae, ah, al, f)
}

func (p *fpu) add(a, b uint64, f format) uint64 {
	x, y := p.unpack(a, f), p.unpack(b, f)
	switch {
	case x.kind >= isNaN || y.kind >= isNaN:
		return p.nan(f, x, y)
	case x.kind == isInf && y.kind == isInf && x.neg != y.neg:
		return p.invalid(f)
	case x.kind == isInf:
		return signed(x.neg, f.inf(), f)
	case y.kind == isInf:
		return signed(y.neg, f.inf(), f)
	case x.kind == isZero && y.kind == isZero:
		return signed(x.neg && (y.neg || p.mode == toMinusInf) || y.neg && p.mode == toMinusInf, 0, f)
	case x.kind == isZero:
		return p.round(y.neg, y.exp, y.sig, 0, f)
	case y.kind == isZero:
		return p.round(x.neg, x.exp, x.sig, 0, f)
	}
	return p.sum(x.neg, x.exp, x.sig, 0, y.neg, y.exp, y.sig, 0, f)
}

// sub is a + (-b), except that a NaN keeps its sign.
func (p *fpu) sub(a, b uint64, f format) uint64 {
	if b&^f.sign() <= f.inf() {
		b ^= f.sign()
	}
	return p.add(a, b, f)
}

func (p *fpu) mul(a, b uint64, f format) uint64 {
	x, y := p.unpack(a, f), p.unpack(b, f)
	neg := x.neg != y.neg
	switch {
	case x.kind >= isNaN || y.kind >= isNaN:
		return p.nan(f, x, y)
	case x.kind == isInf || y.kind == isInf:
		if x.kind == isZero || y.kind == isZero {
			return p.invalid(f)
		}
		return signed(neg, f.inf(), f)
	case x.kind == isZero || y.kind == isZero:
		return signed(neg, 0, f)
	}
	hi, lo := bits.Mul64(x.sig, y.sig)
	return p.normalize(neg, x.exp+y.exp+64, hi, lo, f)
}

func (p *fpu) div(a, b uint64, f format) uint64 {
	x, y := p.unpack(a, f), p.unpack(b, f)
	neg := x.neg != y.neg
	switch {
	case x.kind >= isNaN || y.kind >= isNaN:
		return p.nan(f, x, y)
	case x.kind == isInf && y.kind == isInf, x.kind == isZero && y.kind == isZero:
		return p.invalid(f)
	case x.kind == isInf:
		return signed(neg, f.inf(), f)
	case y.kind == isZero:
		p.exc |= excDZ
		return signed(neg, f.inf(), f)
	case x.kind == isZero || y.kind == isInf:
		return signed(neg, 0, f)
	}
	exp := x.exp - y.exp - 64
	hi, lo := x.sig, uint64(0)
	if hi >= y.sig {
		hi, lo, exp = hi>>1, hi<<63, exp+1
	}
	q, r := bits.Div64(hi, lo, y.sig)
	return p.normalize(neg, exp, q, r, f)
}

// fma is d + a*b rounded once. The caller changes the signs of a and d.
func (p *fpu) fma(d, a, b uint64, f format) uint64 {
	return p.fused(p.unpack(d, f), p.unpack(a, f), p.unpack(b, f), f)
}

// fmaLong is with two numbers of half precision, and a single to add to. It is for NEON,
// where a NaN has no payload to keep.
func (p *fpu) fmaLong(d, a, b uint64) uint64 {
	return p.fused(p.unpack(d, single), p.unpack(a, half), p.unpack(b, half), single)
}

func (p *fpu) fused(z, x, y number, f format) uint64 {
	neg := x.neg != y.neg
	noProduct := x.kind == isInf && y.kind == isZero || x.kind == isZero && y.kind == isInf
	switch {
	case z.kind == isNaN && noProduct:
		return p.invalid(f)
	case z.kind >= isNaN || x.kind >= isNaN || y.kind >= isNaN:
		return p.nan(f, z, x, y)
	case noProduct:
		return p.invalid(f)
	case x.kind == isInf || y.kind == isInf:
		if z.kind == isInf && z.neg != neg {
			return p.invalid(f)
		}
		return signed(neg, f.inf(), f)
	case z.kind == isInf:
		return signed(z.neg, f.inf(), f)
	case x.kind == isZero || y.kind == isZero:
		if z.kind == isZero {
			if z.neg != neg {
				neg = p.mode == toMinusInf
			}
			return signed(neg, 0, f)
		}
		return p.round(z.neg, z.exp, z.sig, 0, f)
	}
	hi, lo := bits.Mul64(x.sig, y.sig)
	exp := x.exp + y.exp + 64
	if z.kind == isZero {
		return p.normalize(neg, exp, hi, lo, f)
	}
	return p.sum(neg, exp, hi, lo, z.neg, z.exp, z.sig, 0, f)
}

func (p *fpu) sqrt(a uint64, f format) uint64 {
	x := p.unpack(a, f)
	switch {
	case x.kind >= isNaN:
		return p.nan(f, x)
	case x.kind == isZero:
		return signed(x.neg, 0, f)
	case x.neg:
		return p.invalid(f)
	case x.kind == isInf:
		return f.inf()
	}
	// The root of sig * 2^64, or of half that when the exponent would be odd.
	hi, lo, exp := x.sig, uint64(0), x.exp-64
	if exp&1 != 0 {
		hi, lo, exp = hi>>1, hi<<63, exp+1
	}
	var root, rh, rl uint64 // root so far; remainder
	for range 64 {
		rh, rl = rh<<2|rl>>62, rl<<2|hi>>62
		hi, lo = hi<<2|lo>>62, lo<<2
		// Try to put a 1 after root: that takes 4*root + 1 from the remainder.
		th, tl := root>>62, root<<2|1
		dl, borrow := bits.Sub64(rl, tl, 0)
		dh, borrow := bits.Sub64(rh, th, borrow)
		root <<= 1
		if borrow == 0 {
			rh, rl = dh, dl
			root |= 1
		}
	}
	return p.normalize(false, exp/2, root, rh|rl, f)
}

// compare returns the flags, and is invalid with quiet NaNs too if all is set.
func (p *fpu) compare(a, b uint64, all bool, f format) uint32 {
	x, y := p.unpack(a, f), p.unpack(b, f)
	if x.kind >= isNaN || y.kind >= isNaN {
		if all || x.kind == isSNaN || y.kind == isSNaN {
			p.exc |= excIO
		}
		return flagC | flagV
	}
	if x.kind == isZero && y.kind == isZero {
		return flagZ | flagC
	}
	// Flushed or not, the order of the encodings is that of the numbers.
	order := func(n number) int64 {
		if n.kind == isZero {
			return 0
		}
		m := int64(n.raw &^ f.sign())
		if n.neg {
			return -m
		}
		return m
	}
	switch m, n := order(x), order(y); {
	case m == n:
		return flagZ | flagC
	case m < n:
		return flagN
	}
	return flagC
}

// convert changes the format.
func (p *fpu) convert(v uint64, from, to format) uint64 {
	x := p.unpack(v, from)
	switch x.kind {
	case isZero:
		return signed(x.neg, 0, to)
	case isInf:
		return signed(x.neg, to.inf(), to)
	case isNumber:
		return p.round(x.neg, x.exp, x.sig, 0, to)
	}
	if x.kind == isSNaN {
		p.exc |= excIO
	}
	if p.dn {
		return to.defNaN()
	}
	m := v & (1<<from.frac - 1)
	if to.frac > from.frac {
		m <<= to.frac - from.frac
	} else {
		m >>= from.frac - to.frac
	}
	return signed(x.neg, to.inf()|to.quiet()|m, to)
}

// toInt converts v * 2^scale to an integer of n bits, which saturates.
func (p *fpu) toInt(v uint64, scale int, n uint, unsigned bool, mode uint32, f format) uint64 {
	x := p.unpack(v, f)
	low, high := uint64(1)<<(n-1), uint64(1)<<(n-1)-1 // the largest magnitudes
	if unsigned {
		low, high = 0, 1<<n-1
	}
	limit := high
	if x.neg {
		limit = low
	}
	var m uint64
	halfway, more := false, false
	switch x.kind {
	case isZero:
		return 0
	case isNaN, isSNaN:
		p.exc |= excIO
		return 0
	case isInf:
		m = ^uint64(0)
	default:
		switch e := x.exp + scale; {
		case e > -1:
			m = ^uint64(0)
		case e > -64:
			m = x.sig >> -e
			rest := x.sig << (64 + e)
			halfway, more = rest>>63 != 0, rest<<1 != 0
		case e == -64:
			halfway, more = true, x.sig<<1 != 0
		default:
			more = true
		}
	}
	up := false
	switch mode {
	case toNearest:
		up = halfway && (more || m&1 != 0)
	case toAway:
		up = halfway
	case toPlusInf:
		up = (halfway || more) && !x.neg
	case toMinusInf:
		up = (halfway || more) && x.neg
	}
	if up {
		m++
	}
	if m > limit {
		p.exc |= excIO
		m = limit
	} else if halfway || more {
		p.exc |= excIX
	}
	if x.neg {
		m = -m
	}
	return m & (1<<n - 1)
}

// fromInt converts an integer times 2^-scale.
func (p *fpu) fromInt(v int64, scale int, mode uint32, f format) uint64 {
	if v == 0 {
		return 0
	}
	m := uint64(v)
	if v < 0 {
		m = -m
	}
	q := *p
	q.mode = mode
	r := q.normalize(v < 0, -scale, m, 0, f)
	p.exc = q.exc
	return r
}

// hard computes a common case with the host's arithmetic: rounding to nearest, on
// zeros and normal numbers, with a result of the same kind. What it cannot tell is
// whether that was exact, so it is only for when IXC, which stays set until the
// program clears it, is set already. ok says it was such a case.
func (c *CPU) hard(op uint32, a, b uint64, f format) (r uint64, ok bool) {
	if c.FPSCR&(3<<22|excIX) != excIX || !f.plain(a) || !f.plain(b) {
		return 0, false
	}
	if f == single {
		x, y := math.Float32frombits(uint32(a)), math.Float32frombits(uint32(b))
		var z float32
		switch op {
		case vADD:
			z = x + y
		case vSUB:
			z = x - y
		case vMUL:
			z = x * y
		case vDIV:
			z = x / y
		}
		r = uint64(math.Float32bits(z))
	} else {
		x, y := math.Float64frombits(a), math.Float64frombits(b)
		var z float64
		switch op {
		case vADD:
			z = x + y
		case vSUB:
			z = x - y
		case vMUL:
			z = x * y
		case vDIV:
			z = x / y
		}
		r = math.Float64bits(z)
	}
	if r&^f.sign() == 0 { // a sum, or a product or quotient of zero; or it was too small
		return r, op == vADD || op == vSUB || a&^f.sign() == 0 || op == vMUL && b&^f.sign() == 0
	}
	return r, f.plain(r)
}

// plain says that v is zero or a normal number. The smallest one is left out:
// rounding may have made it.
func (f format) plain(v uint64) bool {
	e := v >> f.frac & uint64(f.expMax())
	return e > 1 && e < uint64(f.expMax()) || v&^f.sign() == 0
}
