package arm32

import (
	"math"

	"github.com/suelsilva/gonidbg/internal/arm64"
)

// What came to 32-bit code after ARMv8.0: half precision (FP16), its products with a
// single result (FHM), complex numbers, dot products, BF16, and a conversion for
// JavaScript. As with the rest of ARMv8, every processor here has them: Linux only tells
// 32-bit programs about them since 6.2.

// ---- VFP

// decodeHalf is the VFP on half precision, as coprocessor 9.
func decodeHalf(in *inst, raw, pc uint32) handler {
	switch {
	case raw&0x0f000010 == 0x0e000000:
		return decodeVFPData(in, raw)
	case raw&0x0fe00f7f == 0x0e000910: // VMOV with a general register
		in.rm, in.rd = uint8(raw>>12&15), sReg(raw, 16, 7)
		if in.rm == rPC {
			return nil
		}
		if raw&(1<<20) != 0 {
			return opVmovHalfToR
		}
		return opVmovHalfFromR
	case raw&0x0f200000 == 0x0d000000:
		in.rn, in.rd = uint8(raw>>16&15), sReg(raw, 12, 22)
		in.imm = raw & 0xff * 2
		if raw&(1<<23) == 0 {
			in.imm = -in.imm
		}
		if in.rn == rPC {
			in.rn = rZero
			in.imm += pc
		}
		if raw&(1<<20) != 0 {
			return opVldrH
		}
		return opVstrH
	}
	return nil
}

func opVmovHalfToR(c *CPU, i *inst) {
	c.R[i.rm] = uint32(c.s(i.rd) & 0xffff)
	c.PC += uint64(i.n)
}

func opVmovHalfFromR(c *CPU, i *inst) {
	c.setS(i.rd, uint64(c.R[i.rm]&0xffff))
	c.PC += uint64(i.n)
}

func opVldrH(c *CPU, i *inst) {
	at := c.R[i.rn] + i.imm
	c.aligned(at, 2)
	c.setS(i.rd, uint64(c.Mem.Read16(uint64(at))))
	c.PC += uint64(i.n)
}

func opVstrH(c *CPU, i *inst) {
	at := c.R[i.rn] + i.imm
	c.aligned(at, 2)
	c.Mem.Write16(uint64(at), uint16(c.s(i.rd)))
	c.PC += uint64(i.n)
}

// opHalfHigh is VMOVX, which takes the high half of a register, and VINS, which puts one
// there.
func opHalfHigh(c *CPU, i *inst) {
	m := c.s(i.rm)
	if i.imm != 0 {
		c.setS(i.rd, c.s(i.rd)&0xffff|m<<16)
	} else {
		c.setS(i.rd, m>>16)
	}
	c.PC += uint64(i.n)
}

// opVjcvt converts as JavaScript does: modulo 2^32, with Z telling whether the integer is
// the number itself.
func opVjcvt(c *CPU, i *inst) {
	p := c.fpu()
	x := p.unpack(c.D[i.rm&31], double)
	var r, flags uint32
	switch x.kind {
	case isZero:
		if !x.neg && p.exc == 0 { // nor was it a denormal
			flags = flagZ
		}
	case isNumber:
		v := math.Float64frombits(x.raw)
		t := math.Trunc(v)
		r = uint32(int64(math.Mod(t, 1<<32)))
		switch {
		case t < math.MinInt32 || t > math.MaxInt32:
			p.exc |= excIO
		case t != v:
			p.exc |= excIX
		default:
			flags = flagZ
		}
	default:
		p.exc |= excIO
	}
	c.setS(i.rd, uint64(r))
	c.FPSCR = c.FPSCR&0x0fffffff | flags | p.exc
	c.PC += uint64(i.n)
}

// ---- NEON on half precision

func (c *CPU) standardHalf() fpu {
	p := standard()
	p.fz16 = c.FPSCR&fpscrFZH != 0
	return p
}

func opNeonHalf3(c *CPU, i *inst) {
	p := c.standardHalf()
	scalar := c.scalar(i)
	for k := range i.ra {
		d := &c.D[(i.rd+k)&31]
		n, m := c.D[(i.rn+k)&31], c.D[(i.rm+k)&31]
		if i.imm != 0 {
			m = scalar
		}
		var r uint64
		for at := 0; at < 64; at += 16 {
			r |= p.lane(i.imm2, n>>at&0xffff, m>>at&0xffff, *d>>at&0xffff, half) & 0xffff << at
		}
		*d = r
	}
	c.FPSCR |= p.exc
	c.PC += uint64(i.n)
}

func opNeonHalfPair(c *CPU, i *inst) {
	p := c.standardHalf()
	var r uint64
	for k, v := range [2]uint64{c.D[i.rn&31], c.D[i.rm&31]} {
		for at := range 2 {
			pair := v >> (32 * at)
			r |= p.lane(i.imm2, pair&0xffff, pair>>16&0xffff, 0, half) & 0xffff << (32*k + 16*at)
		}
	}
	c.D[i.rd&31] = r
	c.FPSCR |= p.exc
	c.PC += uint64(i.n)
}

func opNeonHalf1(c *CPU, i *inst) {
	p := c.standardHalf()
	for k := range i.ra {
		m := c.D[(i.rm+k)&31]
		var r uint64
		for at := 0; at < 64; at += 16 {
			r |= p.unaryHalf(i, m>>at&0xffff) & 0xffff << at
		}
		c.D[(i.rd+k)&31] = r
	}
	c.FPSCR |= p.exc
	c.PC += uint64(i.n)
}

func (p *fpu) unaryHalf(i *inst, a uint64) uint64 {
	switch i.imm2 {
	case fABS:
		return a &^ half.sign()
	case fNEG:
		return a ^ half.sign()
	case fRECPE:
		return p.recipHalf(a)
	case fRSQRTE:
		return p.sqrtHalf(a)
	case fFROMINT:
		return p.fromInt(extend(a, 16, i.typ), int(i.imm), toNearest, half)
	case fTOINT:
		return p.toInt(a, int(i.imm), 16, i.typ != 0, toZero, half)
	case fRINT:
		return p.roundInt(a, i.imm, i.typ != 0, half)
	case fTOINTM:
		return p.toInt(a, 0, 16, i.typ != 0, i.imm, half)
	}
	return p.lane(i.imm2, a, 0, 0, half)
}

// The estimates of half precision: as those of single, but denormals count.
func (p *fpu) recipHalf(a uint64) uint64 {
	n := p.unpack(a, half)
	switch {
	case n.kind >= isNaN:
		return p.nan(half, n)
	case n.kind == isInf:
		return signed(n.neg, 0, half)
	case n.kind == isZero:
		p.exc |= excDZ
		return signed(n.neg, half.inf(), half)
	case n.exp+63 < -16: // its reciprocal is too large
		p.exc |= excOF | excIX
		return signed(n.neg, half.inf(), half)
	case p.fz16 && n.exp+63 >= 14:
		p.exc |= excUF
		return signed(n.neg, 0, half)
	}
	q := fpu{}
	return q.normalize(n.neg, -8-(n.exp+64), uint64(recipTable(mantissa(n))*256), 0, half)
}

func (p *fpu) sqrtHalf(a uint64) uint64 {
	n := p.unpack(a, half)
	switch {
	case n.kind >= isNaN:
		return p.nan(half, n)
	case n.kind == isZero:
		p.exc |= excDZ
		return signed(n.neg, half.inf(), half)
	case n.neg:
		return p.invalid(half)
	case n.kind == isInf:
		return 0
	}
	frac, exp := mantissa(n), n.exp+64
	if exp&1 != 0 {
		frac, exp = frac/2, exp+1
	}
	q := fpu{}
	return q.normalize(false, -8-exp/2, uint64(sqrtTable(frac)*256), 0, half)
}

// mantissa is a number divided by a power of two, from 0.5 to 1.
func mantissa(n number) float64 { return math.Ldexp(float64(n.sig>>11), -53) }

// ---- the rest of NEON

// Operations of opNeonDot and opNeonMatrix, in imm2: whether the bytes of n, and of m, are
// unsigned; or BF16.
const (
	dotSigned   = 0
	dotUnsigned = 3
	dotMixed    = 1 // those of n are; and the next one, those of m
	dotBF16     = 4
)

// decodeNEONNewer takes what has 1111 110 on top, or 1111 1110 and is not of the VFP.
func decodeNEONNewer(in *inst, raw uint32) handler {
	in.rd, in.rn, in.rm = dReg(raw, 12, 22), dReg(raw, 16, 7), dReg(raw, 0, 5)
	in.ra = uint8(raw>>6&1) + 1
	in.imm, in.typ, in.amt = 0, 0, 32
	u := raw >> 4 & 1
	indexed := raw>>24 == 0xfe
	vm, m := uint8(raw&15), raw>>5&1
	kind := raw >> 20 & 0x1b // but D
	switch raw >> 8 & 15 {
	case 13: // dot products
		if !indexed {
			if in.imm2 = dotKind(kind, u); in.imm2 > dotBF16 || !in.even(in.rd|in.rn|in.rm) {
				return nil
			}
			return opNeonDot
		}
		in.rm, in.imm = vm, m+1
		switch {
		case !in.even(in.rd | in.rn):
			return nil
		case kind == 2:
			in.imm2 = dotUnsigned * u
		case kind == 8:
			in.imm2 = dotMixed + u
		case kind == 0 && u == 0:
			in.imm2 = dotBF16
		default:
			return nil
		}
		return opNeonDot
	case 12: // products of matrices
		if in.imm2 = dotKind(kind, u); indexed || in.imm2 > dotBF16 || in.ra != 2 || !in.even(in.rd|in.rn|in.rm) {
			return nil
		}
		return opNeonMatrix
	case 8:
		if u != 0 {
			return decodeNEONHalfLong(in, raw, kind, indexed)
		}
		return decodeNEONComplex(in, raw, indexed)
	}
	return nil
}

// dotKind is the operation, by the bits of an instruction without an index.
func dotKind(kind, u uint32) uint32 {
	switch {
	case kind == 2:
		return dotUnsigned * u
	case kind == 10 && u == 0:
		return dotMixed
	case kind == 0 && u == 0:
		return dotBF16
	}
	return dotBF16 + 1
}

// ---- sums of products

func (c *CPU) q(r uint8) [2]uint64 { return [2]uint64{c.D[r&31], c.D[(r+1)&31]} }

func dotBytes(n, m uint64, count int, signs uint32) (sum uint64) {
	for k := range count {
		x, y := n>>(8*k)&0xff, m>>(8*k)&0xff
		sum += uint64(extend(x, 8, uint8(signs&1)) * extend(y, 8, uint8(signs>>1&1)))
	}
	return sum
}

func opNeonDot(c *CPU, i *inst) {
	scalar := c.scalar(i)
	for k := range i.ra {
		d := &c.D[(i.rd+k)&31]
		n, m := c.D[(i.rn+k)&31], c.D[(i.rm+k)&31]
		if i.imm != 0 {
			m = scalar
		}
		var r uint64
		for at := 0; at < 64; at += 32 {
			old := *d >> at & allOnes32
			if i.imm2 == dotBF16 {
				r |= arm64.BFDot(old, n>>at, m>>at) << at
			} else {
				r |= (old + dotBytes(n>>at, m>>at, 4, i.imm2)) & allOnes32 << at
			}
		}
		*d = r
	}
	c.PC += uint64(i.n)
}

func opNeonMatrix(c *CPU, i *inst) {
	n, m, d := c.q(i.rn), c.q(i.rm), c.q(i.rd)
	var r [2]uint64
	for l := range 4 {
		v := d[l/2] >> (l % 2 * 32) & allOnes32
		if i.imm2 == dotBF16 {
			v = arm64.BFDot(arm64.BFDot(v, n[l/2], m[l%2]), n[l/2]>>32, m[l%2]>>32)
		} else {
			v = (v + dotBytes(n[l/2], m[l%2], 8, i.imm2)) & allOnes32
		}
		r[l/2] |= v << (l % 2 * 32)
	}
	c.D[i.rd&31], c.D[(i.rd+1)&31] = r[0], r[1]
	c.PC += uint64(i.n)
}

// ---- products of half precision, or BF16, added to single

// decodeNEONHalfLong is VFMAL and VFMSL, and VFMAB and VFMAT of BF16. imm2: subtracts, or
// which of each two lanes.
func decodeNEONHalfLong(in *inst, raw, kind uint32, indexed bool) handler {
	vm, m, q := raw&15, raw>>5&1, raw>>6&1
	in.amt = 16
	if kind == 3 { // of BF16
		in.imm2 = q
		if indexed {
			in.rm, in.imm = uint8(vm&7), (m<<1|vm>>3)+1
		}
		if (in.rd|in.rn)&1 != 0 || !indexed && in.rm&1 != 0 {
			return nil
		}
		return opNeonBFLong
	}
	switch {
	case indexed && kind < 2:
		in.imm2 = kind
		if q != 0 {
			in.rm, in.imm = uint8(vm&7), (m<<1|vm>>3)+1
		} else {
			in.rm, in.imm = uint8(vm&7<<1|m), vm>>3+1
		}
	case !indexed && (kind == 2 || kind == 10):
		in.imm2 = kind >> 3
		if q == 0 {
			in.rm = sReg(raw, 0, 5)
		}
	default:
		return nil
	}
	if q == 0 {
		in.rn = sReg(raw, 16, 7)
	} else if in.rd&1 != 0 {
		return nil
	}
	return opNeonHalfLong
}

func opNeonHalfLong(c *CPU, i *inst) {
	n, m := c.s(i.rn), c.s(i.rm)
	if i.ra == 2 {
		n, m = c.D[i.rn&31], c.D[i.rm&31]
	}
	if i.imm != 0 {
		m = fill(m>>(16*(i.imm-1)), 16)
	}
	p := c.standardHalf()
	d := c.q(i.rd)
	var r [2]uint64
	for l := range 2 * int(i.ra) {
		a := n >> (16 * l) & 0xffff
		if i.imm2 != 0 {
			a ^= half.sign()
		}
		r[l/2] |= p.fmaLong(d[l/2]>>(l%2*32)&allOnes32, a, m>>(16*l)&0xffff) << (l % 2 * 32)
	}
	c.D[i.rd&31] = r[0]
	if i.ra == 2 {
		c.D[(i.rd+1)&31] = r[1]
	}
	c.FPSCR |= p.exc
	c.PC += uint64(i.n)
}

func opNeonBFLong(c *CPU, i *inst) {
	n, m, d := c.q(i.rn), c.q(i.rm), c.q(i.rd)
	if i.imm != 0 {
		v := fill(m[0]>>(16*(i.imm-1)), 16)
		m = [2]uint64{v, v}
	}
	p := standard()
	var r [2]uint64
	for l := range 4 {
		at := l%2*32 + int(i.imm2)*16
		// BF16 is the top of a single.
		a, b := n[l/2]>>at&0xffff<<16, m[l/2]>>at&0xffff<<16
		r[l/2] |= p.fma(d[l/2]>>(l%2*32)&allOnes32, a, b, single) << (l % 2 * 32)
	}
	c.D[i.rd&31], c.D[(i.rd+1)&31] = r[0], r[1]
	c.FPSCR |= p.exc
	c.PC += uint64(i.n)
}

// ---- complex numbers

// decodeNEONComplex is VCADD and VCMLA. imm2 is the rotation, in quarters of a turn; amt
// the size of the parts.
func decodeNEONComplex(in *inst, raw uint32, indexed bool) handler {
	product := raw&(1<<21) != 0
	switch {
	case indexed:
		product = true
		in.imm2 = raw >> 20 & 3
		in.imm = 1
		if raw&(1<<23) == 0 {
			in.amt, in.rm, in.imm = 16, uint8(raw&15), raw>>5&1+1
		}
	case product:
		in.imm2 = raw >> 23 & 3
	case raw&(1<<23) != 0:
		in.imm2 = raw>>24&1*2 + 1
	default:
		return nil
	}
	if !indexed && raw&(1<<20) == 0 {
		in.amt = 16
	}
	if !in.even(in.rd|in.rn) || !indexed && !in.even(in.rm) {
		return nil
	}
	if product {
		return opNeonCmla
	}
	return opNeonCadd
}

func (i *inst) complexFormat() format {
	if i.amt == 16 {
		return half
	}
	return single
}

func opNeonCadd(c *CPU, i *inst) {
	p, f, size := c.standardHalf(), i.complexFormat(), i.amt
	mask := laneMask(size)
	for k := range i.ra {
		n, m := c.D[(i.rn+k)&31], c.D[(i.rm+k)&31]
		var r uint64
		for at := uint8(0); at < 64; at += 2 * size {
			re, im := m>>at&mask, m>>(at+size)&mask
			if i.imm2 == 1 {
				im ^= f.sign()
			} else {
				re ^= f.sign()
			}
			r |= p.add(n>>at&mask, im, f)<<at | p.add(n>>(at+size)&mask, re, f)<<(at+size)
		}
		c.D[(i.rd+k)&31] = r
	}
	c.FPSCR |= p.exc
	c.PC += uint64(i.n)
}

func opNeonCmla(c *CPU, i *inst) {
	p, f, size := c.standardHalf(), i.complexFormat(), i.amt
	mask := laneMask(size)
	one := c.D[i.rm&31]
	for k := range i.ra {
		d := &c.D[(i.rd+k)&31]
		n, m := c.D[(i.rn+k)&31], c.D[(i.rm+k)&31]
		var r uint64
		for at := uint8(0); at < 64; at += 2 * size {
			pair := m >> at
			if i.imm != 0 {
				pair = one >> (uint8(i.imm-1) * 2 * size)
			}
			a, re, im := n>>at&mask, pair&mask, pair>>size&mask
			if i.imm2&1 != 0 {
				a, re, im = n>>(at+size)&mask, im, re
			}
			if i.imm2 == 1 || i.imm2 == 2 {
				re ^= f.sign()
			}
			if i.imm2 >= 2 {
				im ^= f.sign()
			}
			r |= p.fma(*d>>at&mask, a, re, f)<<at | p.fma(*d>>(at+size)&mask, a, im, f)<<(at+size)
		}
		*d = r
	}
	c.FPSCR |= p.exc
	c.PC += uint64(i.n)
}
