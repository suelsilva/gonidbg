package arm32

import "math"

// NEON on single-precision numbers. It ignores the modes of FPSCR: it rounds to
// nearest, flushes denormals and gives the default NaN. The exceptions do go there.

const (
	fADD = iota
	fSUB
	fMUL
	fMLA // rounds twice
	fMLS
	fFMA
	fFMS
	fABD
	fMAX
	fMIN
	fACGE
	fACGT
	fRECPS
	fRSQRTS
	fMAXNM
	fMINNM

	fCGT // with zero, in opNeonFP1
	fCGE
	fCEQ
	fCLE
	fCLT
	fABS
	fNEG
	fRECPE
	fRSQRTE
	fRECPEU // of integers, as the next one
	fRSQRTEU
	fFROMINT // imm: fraction bits
	fTOINT
	fRINT   // imm: the rounding; typ: whether it is an exception to change the number
	fTOINTM // imm: the rounding
)

func standard() fpu { return fpu{fz: true, dn: true} }

func decodeNEON3FP(in *inst, raw uint32) handler {
	if raw&(1<<20) != 0 { // the other size is ARMv8's half precision
		return nil
	}
	high := raw >> 21 & 1
	in.amt, in.imm = 32, 0
	pair := false
	switch raw>>7&0x1e | raw>>4&1 | raw>>19&0x20 { // op, bit 4, and U above
	case 25:
		in.imm2 = fFMA + high
	case 26:
		in.imm2 = fADD + high
	case 26 | 32:
		in.imm2, pair = fADD, high == 0
		if high != 0 {
			in.imm2 = fABD
		}
	case 27:
		in.imm2 = fMLA + high
	case 27 | 32:
		in.imm2 = fMUL
		if high != 0 {
			return nil
		}
	case 28:
		in.imm2 = fCEQ
		if high != 0 {
			return nil
		}
	case 28 | 32:
		in.imm2 = fCGE - high
	case 29 | 32:
		in.imm2 = fACGE + high
	case 30:
		in.imm2 = fMAX + high
	case 30 | 32:
		in.imm2, pair = fMAX+high, true
	case 31:
		in.imm2 = fRECPS + high
	case 31 | 32:
		in.imm2 = fMAXNM + high
	default:
		return nil
	}
	if pair {
		if in.ra != 1 {
			return nil
		}
		return opNeonFPPair
	}
	return opNeonFP3
}

const (
	oneHalf32   = 0x3f000000
	two32       = 0x40000000
	oneAndHalf  = 0x3fc00000
	three32     = 0x40400000
	sign32      = 0x80000000
	infinity32  = 0x7f800000
	allOnes32   = 0xffffffff
	tooLarge32  = 0x7e800000 // 2^126, whose reciprocal is a denormal
	exponent32  = 0x7f800000
	notASign32  = 0x7fffffff
	defaultNaNs = 0x7fc00000
)

// lane32 is an operation on two lanes, d being what the result had.
func (c *CPU) lane32(p *fpu, op uint32, a, b, d uint64) uint64 {
	switch op {
	case fADD, fSUB, fMUL:
		if r, ok := c.hard([3]uint32{vADD, vSUB, vMUL}[op], a, b, single); ok {
			return r
		}
	}
	switch op {
	case fADD:
		return p.add(a, b, single)
	case fSUB:
		return p.sub(a, b, single)
	case fMUL:
		return p.mul(a, b, single)
	case fMLA:
		return p.add(d, p.mul(a, b, single), single)
	case fMLS:
		return p.sub(d, p.mul(a, b, single), single)
	case fFMA:
		return p.fma(d, a, b, single)
	case fFMS:
		return p.fma(d, a^sign32, b, single)
	case fABD:
		return p.sub(a, b, single) &^ sign32
	case fMAX, fMIN:
		return p.extreme(a, b, op == fMAX, single)
	case fMAXNM, fMINNM:
		return p.extremeNum(a, b, op == fMAXNM, single)
	case fCEQ:
		return ones(p.compare(a, b, false, single)&flagZ != 0)
	case fCGE:
		return ones(p.atLeast(a, b, false))
	case fCGT:
		return ones(p.atLeast(a, b, true))
	case fCLE:
		return ones(p.atLeast(b, a, false))
	case fCLT:
		return ones(p.atLeast(b, a, true))
	case fACGE:
		return ones(p.atLeast(a&^sign32, b&^sign32, false))
	case fACGT:
		return ones(p.atLeast(a&^sign32, b&^sign32, true))
	case fRECPS, fRSQRTS: // 2 - a*b; (3 - a*b) / 2
		x, y := p.unpack(a, single), p.unpack(b, single)
		if x.kind == isInf && y.kind == isZero || x.kind == isZero && y.kind == isInf {
			if op == fRECPS {
				return two32
			}
			return oneAndHalf
		}
		if op == fRECPS {
			return p.sub(two32, p.mul(a, b, single), single)
		}
		return p.mul(p.sub(three32, p.mul(a, b, single), single), oneHalf32, single)
	}
	return 0
}

// atLeast is a >= b, or a > b. It is invalid with any NaN.
func (p *fpu) atLeast(a, b uint64, more bool) bool {
	flags := p.compare(a, b, true, single)
	if flags&flagV != 0 {
		return false
	}
	return flags&flagC != 0 && !(more && flags&flagZ != 0)
}

func (p *fpu) extreme(a, b uint64, largest bool, f format) uint64 {
	x, y := p.unpack(a, f), p.unpack(b, f)
	if x.kind >= isNaN || y.kind >= isNaN {
		return p.nan(f, x, y)
	}
	value := func(n number) uint64 { // flushed
		if n.kind == isZero {
			return n.raw & f.sign()
		}
		return n.raw
	}
	a, b = value(x), value(y)
	// As integers these go up with the numbers, -0 being just below 0.
	key := func(v uint64) int64 {
		if v&f.sign() != 0 {
			return -int64(v&^f.sign()) - 1
		}
		return int64(v)
	}
	if (key(a) >= key(b)) == largest {
		return a
	}
	return b
}

func opNeonFP3(c *CPU, i *inst) {
	p := standard()
	scalar := c.scalar(i)
	for k := range i.ra {
		d := &c.D[(i.rd+k)&31]
		n, m := c.D[(i.rn+k)&31], c.D[(i.rm+k)&31]
		if i.imm != 0 {
			m = scalar
		}
		lo := c.lane32(&p, i.imm2, n&allOnes32, m&allOnes32, *d&allOnes32)
		hi := c.lane32(&p, i.imm2, n>>32, m>>32, *d>>32)
		*d = lo&allOnes32 | hi<<32
	}
	c.FPSCR |= p.exc
	c.PC += uint64(i.n)
}

func opNeonFPPair(c *CPU, i *inst) {
	p := standard()
	n, m := c.D[i.rn&31], c.D[i.rm&31]
	lo := c.lane32(&p, i.imm2, n&allOnes32, n>>32, 0)
	hi := c.lane32(&p, i.imm2, m&allOnes32, m>>32, 0)
	c.D[i.rd&31] = lo&allOnes32 | hi<<32
	c.FPSCR |= p.exc
	c.PC += uint64(i.n)
}

func opNeonFP1(c *CPU, i *inst) {
	p := standard()
	for k := range i.ra {
		m := c.D[(i.rm+k)&31]
		lo := c.unary32(&p, i, m&allOnes32)
		hi := c.unary32(&p, i, m>>32)
		c.D[(i.rd+k)&31] = lo&allOnes32 | hi<<32
	}
	c.FPSCR |= p.exc
	c.PC += uint64(i.n)
}

func (c *CPU) unary32(p *fpu, i *inst, a uint64) uint64 {
	switch i.imm2 {
	case fABS:
		return a &^ sign32
	case fNEG:
		return a ^ sign32
	case fRECPE:
		return p.recipEstimate(a)
	case fRSQRTE:
		return p.sqrtEstimate(a)
	case fRECPEU:
		if a>>31 == 0 {
			return allOnes32
		}
		return uint64(recipTable(float64(a)/(1<<32)) * (1 << 31))
	case fRSQRTEU:
		if a>>30 == 0 {
			return allOnes32
		}
		return uint64(sqrtTable(float64(a)/(1<<32)) * (1 << 31))
	case fFROMINT:
		return p.fromInt(extend(a, 32, i.typ), int(i.imm), toNearest, single)
	case fTOINT:
		return p.toInt(a, int(i.imm), 32, i.typ != 0, toZero, single)
	case fRINT:
		return p.roundInt(a, i.imm, i.typ != 0, single)
	case fTOINTM:
		return p.toInt(a, 0, 32, i.typ != 0, i.imm, single)
	}
	return c.lane32(p, i.imm2, a, 0, 0)
}

// The estimates are defined by these computations: a in [0.5, 1) gives 1/a, and in
// [0.25, 1) its inverse square root, to 8 bits.
func recipTable(a float64) float64 {
	q := math.Floor(a * 512)
	return math.Floor(256*(1/((q+0.5)/512))+0.5) / 256
}

func sqrtTable(a float64) float64 {
	unit := 512.0
	if a >= 0.5 {
		unit = 256
	}
	q := math.Floor(a * unit)
	return math.Floor(256*(1/math.Sqrt((q+0.5)/unit))+0.5) / 256
}

func (p *fpu) recipEstimate(a uint64) uint64 {
	n := p.unpack(a, single)
	switch {
	case n.kind >= isNaN:
		return p.nan(single, n)
	case n.kind == isInf:
		return a & sign32
	case n.kind == isZero:
		p.exc |= excDZ
		return a&sign32 | infinity32
	case a&notASign32 >= tooLarge32:
		p.exc |= excUF
		return a & sign32
	}
	frac, exp := math.Frexp(float64(math.Float32frombits(uint32(a &^ sign32))))
	return a&sign32 | uint64(math.Float32bits(float32(math.Ldexp(recipTable(frac), -exp))))
}

func (p *fpu) sqrtEstimate(a uint64) uint64 {
	n := p.unpack(a, single)
	switch {
	case n.kind >= isNaN:
		return p.nan(single, n)
	case n.kind == isZero:
		p.exc |= excDZ
		return a&sign32 | infinity32
	case n.neg:
		return p.invalid(single)
	case n.kind == isInf:
		return 0
	}
	frac, exp := math.Frexp(float64(math.Float32frombits(uint32(a))))
	if exp&1 != 0 {
		frac, exp = frac/2, exp+1
	}
	return uint64(math.Float32bits(float32(math.Ldexp(sqrtTable(frac), -exp/2))))
}

// ---- half precision

func opNeonToHalf(c *CPU, i *inst) {
	p := standard()
	var r uint64
	for k := range uint8(4) {
		v := c.D[(i.rm+k/2)&31] >> (k % 2 * 32) & allOnes32
		r |= uint64(p.toHalf(v, c.FPSCR&fpscrAHP != 0, single)) << (16 * k)
	}
	c.D[i.rd&31] = r
	c.FPSCR |= p.exc
	c.PC += uint64(i.n)
}

func opNeonFromHalf(c *CPU, i *inst) {
	p := standard()
	m := c.D[i.rm&31]
	for k := range uint8(2) {
		lo := p.fromHalf(uint16(m>>(32*k)), c.FPSCR&fpscrAHP != 0, single)
		hi := p.fromHalf(uint16(m>>(32*k+16)), c.FPSCR&fpscrAHP != 0, single)
		c.D[(i.rd+k)&31] = lo | hi<<32
	}
	c.FPSCR |= p.exc
	c.PC += uint64(i.n)
}
