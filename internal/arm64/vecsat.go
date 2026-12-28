package arm64

import (
	"math"
	"math/bits"
)

// The saturating and rounding half of AdvSIMD, the pairwise long additions, the
// reciprocal estimates and the fixed-point conversions. Saturation is recorded in
// FPSR.QC.

const fpsrQC = 1 << 27

// Selectors of this file's handlers.
const (
	satADD = iota
	satSUB
	satSHL   // SQSHL, UQSHL (register)
	satRSHL  // SRSHL, URSHL
	satQRSHL // SQRSHL, UQRSHL
	satDMULH
	satRDMULH
	satDMLAL
	satDMLSL
	satDMULL
	satABS
	satNEG
	satUQADD // SUQADD, USQADD: the operand of the other signedness
	satRSHR
	satRSRA
	satSHLU
	satSHLI // SQSHL, UQSHL (immediate)
	satXTN  // narrowing, SQXTN and the shifts: signed to signed or unsigned to unsigned
	satXTUN // narrowing, signed to unsigned
	satRECPE
	satRSQRTE
	satRECPX
	satXTNODD // FCVTXN
)

// decodeSIMDSat decodes this file's instructions. It reports false, leaving in as
// it was given, for the rest.
func decodeSIMDSat(in *inst, raw uint32) bool {
	if decodeSat(in, raw) {
		return true
	}
	*in = inst{}
	return false
}

func decodeSat(in *inst, raw uint32) bool {
	scalar := raw&0xdf000000 == 0x5e000000 || raw&0xdf000000 == 0x5f000000
	if !scalar && raw&0x9e000000 != 0x0e000000 {
		return false
	}
	u, q, size := raw>>29&1, raw>>30&1, raw>>22&3
	in.rd, in.rn, in.rm = uint8(raw&31), uint8(raw>>5&31), uint8(raw>>16&31)
	in.ra = 0xff // no element index
	in.imm = uint64(u) << 8
	// geom sets the lanes of an operation on whole vectors, longs those of one
	// that widens or narrows, whose "2" form uses the high half.
	geom := func(size uint32) bool {
		in.sz, in.amt = uint8(size), uint8(int(8<<q)>>size)
		if scalar {
			in.amt = 1
		}
		return scalar || size != 3 || q == 1
	}
	longs := func(size uint32) bool {
		in.sz, in.amt, in.sh = uint8(size), uint8(8>>size), uint8(q)
		if scalar {
			in.amt, in.sh = 1, 0
		}
		return size != 3
	}
	use := func(ok bool, op uint64, fn func(*CPU, *inst)) bool {
		if ok {
			in.imm |= op
			in.fn = fn
		}
		return ok
	}
	if raw>>24&1 == 1 {
		if raw>>10&1 == 1 {
			return raw>>23&1 == 0 && raw>>19&15 != 0 && decodeSatShift(in, raw, u, scalar, geom, longs, use)
		}
		// by element
		if u != 0 || (size != 1 && size != 2) {
			return false
		}
		l, m, h := raw>>21&1, raw>>20&1, raw>>11&1
		in.rm, in.ra = uint8(m<<4|raw>>16&15), uint8(h<<1|l)
		if size == 1 {
			in.rm, in.ra = uint8(raw>>16&15), uint8(h<<2|l<<1|m)
		}
		switch raw >> 12 & 15 {
		case 0b1100:
			return use(geom(size), satDMULH, opSatSame)
		case 0b1101:
			return use(geom(size), satRDMULH, opSatSame)
		case 0b0011:
			return use(longs(size), satDMLAL, opSatLong)
		case 0b0111:
			return use(longs(size), satDMLSL, opSatLong)
		case 0b1011:
			return use(longs(size), satDMULL, opSatLong)
		}
		return false
	}
	if raw>>21&1 == 0 {
		return false
	}
	switch raw >> 10 & 3 {
	case 0b00: // three different
		if u != 0 || (size != 1 && size != 2) {
			return false
		}
		switch raw >> 12 & 15 {
		case 0b1001:
			return use(longs(size), satDMLAL, opSatLong)
		case 0b1011:
			return use(longs(size), satDMLSL, opSatLong)
		case 0b1101:
			return use(longs(size), satDMULL, opSatLong)
		}
		return false
	case 0b10: // two-register misc
		if raw>>17&15 != 0 {
			return false
		}
		return decodeSatMisc(in, raw, u, size, scalar, geom, longs, use)
	}
	// three same
	switch raw >> 11 & 31 {
	case 0b00001:
		return use(geom(size), satADD, opSatSame)
	case 0b00101:
		return use(geom(size), satSUB, opSatSame)
	case 0b01001:
		return use(geom(size), satSHL, opSatSame)
	case 0b01010:
		return use(geom(size) && (!scalar || size == 3), satRSHL, opSatSame)
	case 0b01011:
		return use(geom(size), satQRSHL, opSatSame)
	case 0b10110:
		return use(geom(size) && (size == 1 || size == 2), satDMULH+uint64(u), opSatSame)
	}
	return false
}

func decodeSatMisc(in *inst, raw, u, size uint32, scalar bool, geom, longs func(uint32) bool,
	use func(bool, uint64, func(*CPU, *inst)) bool) bool {
	switch raw >> 12 & 31 {
	case 0b00010, 0b00110: // SADDLP, UADDLP; SADALP, UADALP
		return use(!scalar && size != 3 && geom(size), uint64(raw>>14&1), opAddLongPair)
	case 0b00011:
		return use(geom(size), satUQADD, opSatMisc)
	case 0b00111:
		return use(geom(size), satABS+uint64(u), opSatMisc)
	case 0b10100:
		return use(longs(size), satXTN, opSatNarrow)
	case 0b10010:
		return use(u == 1 && longs(size), satXTUN, opSatNarrow)
	case 0b11100: // URECPE, URSQRTE
		return use(!scalar && size == 2 && geom(2), satRECPE+uint64(u), opSatMisc)
	case 0b11101: // FRECPE, FRSQRTE
		return use(size >= 2 && geom(size), satRECPE+uint64(u), opFPEstimate)
	case 0b11111: // FRECPX
		return use(scalar && u == 0 && size >= 2 && geom(size), satRECPX, opFPEstimate)
	case 0b10110: // FCVTXN
		return use(u == 1 && size == 1 && longs(2), satXTNODD, opFcvtxn)
	}
	return false
}

func decodeSatShift(in *inst, raw, u uint32, scalar bool, geom, longs func(uint32) bool,
	use func(bool, uint64, func(*CPU, *inst)) bool) bool {
	immh, amount := raw>>19&15, raw>>16&127
	size := uint32(bits.Len32(immh) - 1)
	left, right := amount-8<<size, 16<<size-amount
	in.imm2 = uint64(right)
	switch raw >> 11 & 31 {
	case 0b00100:
		return use(geom(size) && (!scalar || size == 3), satRSHR, opSatShift)
	case 0b00110:
		return use(geom(size) && (!scalar || size == 3), satRSRA, opSatShift)
	case 0b01100:
		in.imm2 = uint64(left)
		return use(u == 1 && geom(size), satSHLU, opSatShift)
	case 0b01110:
		in.imm2 = uint64(left)
		return use(geom(size), satSHLI, opSatShift)
	case 0b10000, 0b10001: // SQSHRUN, SQRSHRUN (U == 0 is SHRN, RSHRN)
		in.cond = uint8(raw >> 11 & 1)
		return use(u == 1 && longs(size), satXTUN, opSatNarrow)
	case 0b10010, 0b10011:
		in.cond = uint8(raw >> 11 & 1)
		return use(longs(size), satXTN, opSatNarrow)
	case 0b11100: // SCVTF, UCVTF (fixed-point)
		return use(size >= 2 && geom(size), 0, opSimdCvtfFixed)
	case 0b11111: // FCVTZS, FCVTZU (fixed-point)
		return use(size >= 2 && geom(size), 0, opSimdFcvtzFixed)
	}
	return false
}

// ---- lane arithmetic -------------------------------------------------------

func (c *CPU) satS(v int64, n uint) uint64 {
	r := satS(v, n)
	if int64(sext(r, n)) != v {
		c.FPSR |= fpsrQC
	}
	return r
}

// satU clamps a signed value to n unsigned bits.
func (c *CPU) satU(v int64, n uint) uint64 {
	if v < 0 {
		c.FPSR |= fpsrQC
		return 0
	}
	return c.satUU(uint64(v), n)
}

func (c *CPU) satUU(v uint64, n uint) uint64 {
	if v > mask(n) {
		c.FPSR |= fpsrQC
		return mask(n)
	}
	return v
}

func (c *CPU) satAdd(a, b int64, n uint) uint64 {
	if n < 64 {
		return c.satS(a+b, n)
	}
	r := satAddS64(a, b)
	if r != uint64(a+b) {
		c.FPSR |= fpsrQC
	}
	return r
}

func (c *CPU) satSub(a, b int64, n uint) uint64 {
	if n < 64 {
		return c.satS(a-b, n)
	}
	r := satSubS64(a, b)
	if r != uint64(a-b) {
		c.FPSR |= fpsrQC
	}
	return r
}

// shiftRight is a right shift by 1 or more, rounding to nearest if asked.
func shiftRight(v uint64, by uint, signed, round bool) uint64 {
	var r, last uint64
	if signed {
		r, last = uint64(int64(v)>>by), uint64(int64(v)>>(by-1))&1
	} else {
		r, last = v>>by, v>>(by-1)&1
	}
	if round {
		r += last
	}
	return r
}

// satShiftLeft shifts a lane (already extended to 64 bits) left, clamping to n
// bits: unsigned ones if toU, signed ones otherwise.
func (c *CPU) satShiftLeft(v uint64, by, n uint, signed, toU bool) uint64 {
	if v == 0 {
		return 0
	}
	if signed && int64(v) < 0 {
		if toU {
			c.FPSR |= fpsrQC
			return 0
		}
		if by >= n || int64(v)<<by>>by != int64(v) {
			c.FPSR |= fpsrQC
			return 1 << (n - 1)
		}
		return c.satS(int64(v)<<by, n)
	}
	width := n
	if !toU {
		width--
	}
	if by >= n || uint(bits.Len64(v))+by > width {
		c.FPSR |= fpsrQC
		return mask(width)
	}
	return v << by
}

func ext(v uint64, n uint, unsigned bool) uint64 {
	if unsigned {
		return v
	}
	return sext(v, n)
}

// ---- handlers --------------------------------------------------------------

// opSatSame covers the three-same group and its by-element forms.
func opSatSame(c *CPU, i *inst) {
	esize, u, op := 1<<i.sz, i.imm>>8 != 0, i.imm&0xff
	nb := uint(esize) * 8
	n, m := c.V[i.rn], c.V[i.rm]
	var out Vec
	for l := range int(i.amt) {
		at := l
		if i.ra != 0xff {
			at = int(i.ra)
		}
		a, b := getLane(n, esize, l), getLane(m, esize, at)
		var r uint64
		switch op {
		case satADD:
			if !u {
				r = c.satAdd(sxLane(a, esize), sxLane(b, esize), nb)
			} else if r = a + b; r > mask(nb) || r < a {
				r = mask(nb)
				c.FPSR |= fpsrQC
			}
		case satSUB:
			if !u {
				r = c.satSub(sxLane(a, esize), sxLane(b, esize), nb)
			} else if a >= b {
				r = a - b
			} else {
				c.FPSR |= fpsrQC
			}
		case satDMULH, satRDMULH:
			p := sxLane(a, esize) * sxLane(b, esize)
			if op == satRDMULH {
				p += 1 << (nb - 2)
			}
			r = c.satS(p>>(nb-1), nb)
		default: // shifts by a signed amount in the low byte of each lane
			v, by := ext(a, nb, u), int(int8(b))
			switch {
			case by < 0:
				r = shiftRight(v, uint(-by), !u, op != satSHL)
			case op == satRSHL:
				r = v << by
			default:
				r = c.satShiftLeft(v, uint(by), nb, !u, u)
			}
		}
		setLane(&out, esize, l, r)
	}
	c.V[i.rd] = out
	c.PC += 4
}

// opSatLong covers SQDMULL, SQDMLAL and SQDMLSL, by vector and by element.
func opSatLong(c *CPU, i *inst) {
	esize, op := 1<<i.sz, i.imm&0xff
	wide := uint(esize) * 16
	base := int(i.sh) * int(i.amt)
	n, m, d := c.V[i.rn], c.V[i.rm], c.V[i.rd]
	var out Vec
	for l := range int(i.amt) {
		at := base + l
		if i.ra != 0xff {
			at = int(i.ra)
		}
		p := sxLane(getLane(n, esize, base+l), esize) * sxLane(getLane(m, esize, at), esize)
		r := c.satAdd(p, p, wide)
		switch acc := sxLane(getLane(d, esize*2, l), esize*2); op {
		case satDMLAL:
			r = c.satAdd(acc, sxLane(r, esize*2), wide)
		case satDMLSL:
			r = c.satSub(acc, sxLane(r, esize*2), wide)
		}
		setLane(&out, esize*2, l, r)
	}
	c.V[i.rd] = out
	c.PC += 4
}

func opSatMisc(c *CPU, i *inst) {
	esize, u, op := 1<<i.sz, i.imm>>8 != 0, i.imm&0xff
	nb := uint(esize) * 8
	n, d := c.V[i.rn], c.V[i.rd]
	var out Vec
	for l := range int(i.amt) {
		a := getLane(n, esize, l)
		s := sxLane(a, esize)
		var r uint64
		switch op {
		case satABS:
			if r = uint64(s); s < 0 {
				r = c.satSub(0, s, nb)
			}
		case satNEG:
			r = c.satSub(0, s, nb)
		case satUQADD:
			acc := getLane(d, esize, l)
			if u { // USQADD: unsigned accumulator, signed operand
				lo, carry := bits.Add64(acc, uint64(s), 0)
				switch hi := uint64(s>>63) + carry; {
				case hi == 0:
					r = c.satUU(lo, nb)
				case s < 0:
					c.FPSR |= fpsrQC
				default:
					c.FPSR |= fpsrQC
					r = mask(nb)
				}
			} else { // SUQADD
				x := uint64(sxLane(acc, esize))
				lo, carry := bits.Add64(x, a, 0)
				hi := uint64(int64(x)>>63) + carry
				if r = lo; hi == 1 || hi == 0 && lo > mask(nb-1) {
					c.FPSR |= fpsrQC
					r = mask(nb - 1)
				}
			}
		case satRECPE:
			if r = math.MaxUint32; a>>31 != 0 {
				r = recipEstimate(a>>23) << 23
			}
		case satRSQRTE:
			if r = math.MaxUint32; a>>30 != 0 {
				r = rsqrtEstimate(a>>23) << 23
			}
		}
		setLane(&out, esize, l, r)
	}
	c.V[i.rd] = out
	c.PC += 4
}

func opSatShift(c *CPU, i *inst) {
	esize, u, op, by := 1<<i.sz, i.imm>>8 != 0, i.imm&0xff, uint(i.imm2)
	nb := uint(esize) * 8
	n, d := c.V[i.rn], c.V[i.rd]
	var out Vec
	for l := range int(i.amt) {
		a := getLane(n, esize, l)
		var r uint64
		switch op {
		case satRSHR:
			r = shiftRight(ext(a, nb, u), by, !u, true)
		case satRSRA:
			r = getLane(d, esize, l) + shiftRight(ext(a, nb, u), by, !u, true)
		case satSHLU:
			r = c.satShiftLeft(sext(a, nb), by, nb, true, true)
		case satSHLI:
			r = c.satShiftLeft(ext(a, nb, u), by, nb, !u, u)
		}
		setLane(&out, esize, l, r)
	}
	c.V[i.rd] = out
	c.PC += 4
}

// opSatNarrow covers SQXTN, UQXTN, SQXTUN (a shift of 0) and the saturating
// right shifts that narrow.
func opSatNarrow(c *CPU, i *inst) {
	esize, u, op, by := 1<<i.sz, i.imm>>8 != 0, i.imm&0xff, uint(i.imm2)
	nb := uint(esize) * 8
	n := c.V[i.rn]
	var out Vec
	if i.sh == 1 {
		out[0] = c.V[i.rd][0]
	}
	u = u && op == satXTN
	for l := range int(i.amt) {
		v := ext(getLane(n, esize*2, l), nb*2, u)
		if by != 0 {
			v = shiftRight(v, by, !u, i.cond != 0)
		}
		var r uint64
		switch {
		case op == satXTUN:
			r = c.satU(int64(v), nb)
		case u:
			r = c.satUU(v, nb)
		default:
			r = c.satS(int64(v), nb)
		}
		setLane(&out, esize, int(i.sh)*int(i.amt)+l, r)
	}
	c.V[i.rd] = out
	c.PC += 4
}

// opAddLongPair covers SADDLP, UADDLP and, with accumulation, SADALP, UADALP.
func opAddLongPair(c *CPU, i *inst) {
	esize, u := 1<<i.sz, i.imm>>8 != 0
	nb := uint(esize) * 8
	n := c.V[i.rn]
	var out Vec
	for l := range int(i.amt) / 2 {
		r := ext(getLane(n, esize, 2*l), nb, u) + ext(getLane(n, esize, 2*l+1), nb, u)
		if i.imm&1 != 0 {
			r += getLane(c.V[i.rd], esize*2, l)
		}
		setLane(&out, esize*2, l, r)
	}
	c.V[i.rd] = out
	c.PC += 4
}

func opSimdCvtfFixed(c *CPU, i *inst) {
	esize, u := 1<<i.sz, i.imm>>8 != 0
	o := fpTypes[ftSingle]
	if esize == 8 {
		o = fpTypes[ftDouble]
	}
	n := c.V[i.rn]
	var out Vec
	for l := range int(i.amt) {
		v := intToFP(getLane(n, esize, l), u, esize == 8, esize == 4)
		setLane(&out, esize, l, o.put(v/math.Ldexp(1, int(i.imm2))))
	}
	c.V[i.rd] = out
	c.PC += 4
}

func opSimdFcvtzFixed(c *CPU, i *inst) {
	esize, u := 1<<i.sz, i.imm>>8 != 0
	o := fpTypes[ftSingle]
	if esize == 8 {
		o = fpTypes[ftDouble]
	}
	n := c.V[i.rn]
	var out Vec
	for l := range int(i.amt) {
		v := math.Ldexp(o.get(getLane(n, esize, l)), int(i.imm2))
		setLane(&out, esize, l, fpToInt(v, !u, uint(esize)*8, rmZero))
	}
	c.V[i.rd] = out
	c.PC += 4
}

// opFcvtxn narrows double to single rounding to odd: inexact results keep their
// last bit set, so that rounding them again gives what rounding once would.
func opFcvtxn(c *CPU, i *inst) {
	n := c.V[i.rn]
	var out Vec
	if i.sh == 1 {
		out[0] = c.V[i.rd][0]
	}
	for l := range int(i.amt) {
		v := quietNaN(f64(getLane(n, 8, l)))
		r := b32(v)
		if back := f32(r); back != v && v == v {
			if math.Abs(back) > math.Abs(v) {
				r--
			}
			r |= 1
		}
		setLane(&out, 4, int(i.sh)*2+l, r)
	}
	c.V[i.rd] = out
	c.PC += 4
}

// ---- reciprocal estimates --------------------------------------------------

// recipEstimate and rsqrtEstimate are the architecture's 8-bit estimates, by its
// own integer definition. a is a fraction in units of 1/512, and so is the result.
func recipEstimate(a uint64) uint64 {
	return ((1<<19)/(a*2+1) + 1) / 2
}

func rsqrtEstimate(a uint64) uint64 {
	if a < 256 {
		a = a*2 + 1
	} else {
		a = (a&^1 + 1) * 2
	}
	b := uint64(512)
	for a*(b+1)*(b+1) < 1<<28 {
		b++
	}
	return (b + 1) / 2
}

func opFPEstimate(c *CPU, i *inst) {
	esize, op := 1<<i.sz, i.imm&0xff
	n := c.V[i.rn]
	var out Vec
	for l := range int(i.amt) {
		setLane(&out, esize, l, fpEstimate(getLane(n, esize, l), esize == 8, op))
	}
	c.V[i.rd] = out
	c.PC += 4
}

func fpEstimate(v uint64, double bool, op uint64) uint64 {
	expBits, fracBits := uint(8), uint(23)
	if double {
		expBits, fracBits = 11, 52
	}
	maxExp := int64(mask(expBits))
	sign := v >> (expBits + fracBits) << (expBits + fracBits)
	exp, frac := int64(v>>fracBits)&maxExp, v&mask(fracBits)
	inf := uint64(maxExp) << fracBits
	if exp == maxExp && frac != 0 {
		return v | 1<<(fracBits-1) // quiet NaN
	}
	if op == satRECPX {
		if exp == 0 {
			return sign | uint64(maxExp-1)<<fracBits
		}
		return sign | (uint64(^exp)&uint64(maxExp))<<fracBits
	}
	if exp == 0 && frac == 0 {
		return sign | inf
	}
	if op == satRSQRTE && sign != 0 {
		return inf | 1<<(fracBits-1) // the default NaN
	}
	if exp == maxExp {
		if op == satRECPE {
			return sign
		}
		return 0
	}
	top := uint64(1) << (fracBits - 1)
	if op == satRECPE {
		if exp == 0 {
			if frac>>(fracBits-2) == 0 {
				return sign | inf // too small: its reciprocal overflows
			}
			if frac&top == 0 {
				exp--
				frac <<= 1
			}
			frac = frac << 1 & mask(fracBits)
		}
		est := recipEstimate(256 | frac>>(fracBits-8))
		exp = maxExp - 2 - exp
		frac = (est & 0xff) << (fracBits - 8)
		switch exp {
		case 0:
			frac = top | frac>>1
		case -1:
			frac = top>>1 | frac>>2
			exp = 0
		}
		return sign | uint64(exp)<<fracBits | frac
	}
	if exp == 0 {
		for frac&top == 0 {
			frac <<= 1
			exp--
		}
		frac = frac << 1 & mask(fracBits)
	}
	scaled := 256 | frac>>(fracBits-8)
	if exp&1 != 0 {
		scaled = 128 | frac>>(fracBits-7)
	}
	est := rsqrtEstimate(scaled)
	exp = (3*(maxExp>>1) - 1 - exp) >> 1
	return uint64(exp)<<fracBits | (est&0xff)<<(fracBits-8)
}
