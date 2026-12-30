package arm64

import "math"

// The newer instructions of the vector registers: half precision, and the ones that
// multiply for a purpose. The hashes and the cipher are in newercrypto.go.

func decodeNewerSIMD(in *inst, raw uint32) Features {
	if need := decodeNewerCrypto(in, raw); in.fn != nil {
		return need
	}
	in.rd, in.rn, in.rm = uint8(raw&31), uint8(raw>>5&31), uint8(raw>>16&31)
	switch {
	case raw&0xfffffc00 == 0x1e7e0000:
		in.rd = xw(raw)
		in.fn = opFjcvtzs
		return HasJSCVT
	case raw&0xfffffc00 == 0x1e634000: // BFCVT
		in.fn = opBfcvt
		return HasBF16
	case raw&0xffbe7c00 == 0x1e284000: // FRINT32Z, FRINT32X, FRINT64Z, FRINT64X
		in.sz, in.amt = uint8(2+raw>>22&1), 1
		in.imm, in.imm2 = uint64(raw>>15&1), 32<<(raw>>16&1)
		in.fn = opFrintN
		return HasFRINT
	case raw&0xbffffc00 == 0x0ea16800: // BFCVTN, BFCVTN2
		in.sh = uint8(raw >> 30 & 1)
		in.fn = opBfcvtn
		return HasBF16
	case raw&0x9fbfec00 == 0x0e21e800: // FRINT32Z and the others, of vectors
		if raw>>22&1 == 1 && raw>>30&1 == 0 {
			return 0
		}
		simdGeom(in, raw, false, 2+raw>>22&1)
		in.imm, in.imm2 = uint64(raw>>29&1), 32<<(raw>>12&1)
		in.fn = opFrintN
		return HasFRINT
	case raw&0x9f208400 == 0x0e008400, raw&0xdf208400 == 0x5e008400:
		return decodeSame2(in, raw)
	case raw&0xbf60fc00 == 0x0e20ec00, raw&0xbf60fc00 == 0x2e20cc00: // FMLAL, FMLSL and their "2"
		return longHalves(in, raw, raw>>23&1, raw>>29&1)
	case raw&0x9f000400 == 0x0f000000, raw&0xdf000400 == 0x5f000000:
		if need := decodeNewerIndexed(in, raw); in.fn != nil {
			return need
		}
	}
	return decodeHalf(in, raw)
}

// decodeSame2 is the second table of three equal vectors, "three same extra".
func decodeSame2(in *inst, raw uint32) Features {
	u, q, size, op := raw>>29&1, raw>>30&1, raw>>22&3, raw>>11&15
	scalar := raw>>28&1 == 1
	in.ra = 0xff // no index
	if op <= 1 && u == 1 && (size == 1 || size == 2) {
		simdGeom(in, raw, scalar, size)
		in.imm = uint64(op)
		in.fn = opRdmla
		return HasASIMDRDM
	}
	if scalar {
		return 0
	}
	switch simdGeom(in, raw, false, 2); {
	case op == 0b0010 && size == 2:
		in.imm, in.fn = dotSigns(u == 0, u == 0), opDot
		return HasASIMDDP
	case op == 0b0011 && size == 2 && u == 0: // USDOT
		in.imm, in.fn = dotSigns(false, true), opDot
		return HasI8MM
	case op == 0b0100 && size == 2 && q == 1: // SMMLA, UMMLA
		in.imm, in.fn = dotSigns(u == 0, u == 0), opMmla
		return HasI8MM
	case op == 0b0101 && size == 2 && q == 1 && u == 0: // USMMLA
		in.imm, in.fn = dotSigns(false, true), opMmla
		return HasI8MM
	case u == 1 && op&8 != 0 && op&0b101 != 0b101 && size != 0 && (size != 3 || q == 1): // FCMLA, FCADD
		in.sz, in.amt = uint8(size), uint8(8<<q>>size)
		in.imm, in.fn = uint64(op&3), opFcmla
		if op&4 != 0 {
			in.imm, in.fn = uint64(op>>1&1), opFcadd
		}
		if size == 1 {
			return HasFCMA | HasASIMDHP
		}
		return HasFCMA
	case u == 1 && op == 0b1111 && size == 1:
		in.fn = opBfdot
		return HasBF16
	case u == 1 && op == 0b1101 && size == 1 && q == 1:
		in.fn = opBfmmla
		return HasBF16
	case u == 1 && op == 0b1111 && size == 3: // BFMLALB, BFMLALT
		in.sh, in.fn = uint8(q), opBfmlal
		return HasBF16
	}
	return 0
}

func decodeNewerIndexed(in *inst, raw uint32) Features {
	u, q, size, op := raw>>29&1, raw>>30&1, raw>>22&3, raw>>12&15
	h, l, m := raw>>11&1, raw>>21&1, raw>>20&1
	scalar := raw>>28&1 == 1
	half := func() { in.rm, in.ra = uint8(raw>>16&15), uint8(h<<2|l<<1|m) } // the index of a half
	in.ra = uint8(h<<1 | l)
	if op|2 == 0b1111 && u == 1 && (size == 1 || size == 2) { // SQRDMLAH, SQRDMLSH
		simdGeom(in, raw, scalar, size)
		if size == 1 {
			half()
		}
		in.imm, in.fn = uint64(op>>1&1), opRdmla
		return HasASIMDRDM
	}
	if scalar {
		return 0
	}
	switch {
	case op == 0b1110 && size == 2:
		simdGeom(in, raw, false, 2)
		in.imm, in.fn = dotSigns(u == 0, u == 0), opDot
		return HasASIMDDP
	case op == 0b1111 && u == 0 && (size == 0 || size == 2): // SUDOT, USDOT
		simdGeom(in, raw, false, 2)
		in.imm, in.fn = dotSigns(size == 0, size == 2), opDot
		return HasI8MM
	case op == 0b1111 && u == 0 && size == 1:
		simdGeom(in, raw, false, 2)
		in.fn = opBfdot
		return HasBF16
	case op == 0b1111 && u == 0 && size == 3:
		half()
		in.sh, in.fn = uint8(q), opBfmlal
		return HasBF16
	case op&0b1001 == 0b0001 && u == 1 && (size == 1 && (q == 1 || h == 0) || size == 2 && q == 1 && l == 0): // FCMLA
		simdGeom(in, raw, false, size)
		if size == 2 {
			in.ra = uint8(h)
		}
		in.imm, in.fn = uint64(op>>1&3), opFcmla
		if size == 1 {
			return HasFCMA | HasASIMDHP
		}
		return HasFCMA
	case size == 2 && op&0b1011 == u<<3: // FMLAL, FMLSL
		need := longHalves(in, raw, op>>2&1, u)
		half()
		return need
	}
	return 0
}

// ---- half precision --------------------------------------------------------

// decodeHalf finds an instruction on halves by the one that does the same to singles:
// the handlers are one, and take the size from in.sz.
func decodeHalf(in *inst, raw uint32) Features {
	*in = inst{}
	q := raw >> 30 & 1
	scalarFP := func(need Features) Features {
		in.sz = ftHalf
		return need
	}
	vector := func(scalar bool) Features {
		in.sz, in.amt = 1, uint8(4<<q)
		if scalar {
			in.amt = 1
		}
		return HasASIMDHP
	}
	switch {
	case raw&0x7fe00000 == 0x1ee00000: // scalar
		if raw&0x7c00 == 0x4000 && raw>>15&63>>2 == 1 { // FCVT, which every CPU has
			return 0
		}
		return decodeHalfScalar(in, raw, scalarFP)
	case raw&0x5fe00000 == 0x1ec00000: // fixed point
		decodeFPFixed(in, raw&^(3<<22))
		return scalarFP(HasFPHP)
	case raw&0x5fc00000 == 0x1fc00000: // FMADD and its kin
		decodeFP3(in, raw&^(3<<22))
		return scalarFP(HasFPHP)
	case raw&0xdf60c400 == 0x5e400400, raw&0x9f60c400 == 0x0e400400: // three same
		scalar := raw>>28&1 == 1
		decodeSIMD3Same(in, raw&^(1<<22)|1<<21|3<<14, scalar)
		return vector(scalar)
	case raw&0xdf7e0c00 == 0x5e780800, raw&0x9f7e0c00 == 0x0e780800: // two-register misc
		scalar, op, a := raw>>28&1 == 1, raw>>12&31, raw>>23&1
		switch {
		case op < 0b01100, op >= 0b10010 && op <= 0b10100, op == 0b10110, op == 0b10111, op == 0b11100 && a == 1:
			return 0 // not of floating point, or between sizes
		}
		decodeSIMDFP(in, raw&^(0x3f<<17)|0x10<<17)
		return vector(scalar)
	case raw&0xbf7ecc00 == 0x0e30c800: // across lanes
		decodeSIMDAcross(in, raw|1<<29|1<<30)
		return vector(false)
	case raw&0xff7e0c00 == 0x5e300800: // a pair to a scalar
		decodeSIMDPairScalar(in, raw|1<<29)
		return vector(true)
	case raw&0xffc00400 == 0x5f000000, raw&0xffc00400 == 0x7f000000,
		raw&0xbfc00400 == 0x0f000000, raw&0xbfc00400 == 0x2f000000: // by element
		scalar, op := raw>>28&1 == 1, raw>>12&15
		if op != 9 && (raw>>29&1 != 0 || op&0b1011 != 1) {
			return 0
		}
		decodeSIMDIndexed(in, raw|2<<22, scalar)
		in.rm, in.ra = uint8(raw>>16&15), uint8(raw>>11&1<<2|raw>>20&3) // H:L:M
		return vector(scalar)
	case raw&0xbff8fc00 == 0x0f00fc00: // FMOV (vector, immediate)
		imm := vfpExpandImm(uint64(raw>>16&7<<5|raw>>5&31), ftHalf)
		in.rd, in.sh, in.imm = uint8(raw&31), uint8(q), imm*0x0001000100010001
		in.fn = opSimdMovImm
		return HasASIMDHP
	case raw&0xdff00400 == 0x5f100400, raw&0x9ff00400 == 0x0f100400: // fixed point, of vectors
		in.rd, in.rn = uint8(raw&31), uint8(raw>>5&31)
		in.imm, in.imm2 = uint64(raw>>29&1)<<8, uint64(32-raw>>16&31)
		switch raw >> 11 & 31 {
		case 0b11100:
			in.fn = opSimdCvtfFixed
		case 0b11111:
			in.fn = opSimdFcvtzFixed
		}
		return vector(raw>>28&1 == 1)
	}
	return 0
}

func decodeHalfScalar(in *inst, raw uint32, scalarFP func(Features) Features) Features {
	if raw&0xfc00 == 0 {
		in.rd, in.rn, in.sh = uint8(raw&31), uint8(raw>>5&31), uint8(raw>>31)
		switch raw >> 16 & 31 {
		case 0b00110:
			in.rd = xw(raw)
			in.fn = opFmovHalfToGen
			return HasFPHP
		case 0b00111:
			in.rn = xr(raw >> 5)
			in.fn = opFmovHalfFromGen
			return HasFPHP
		case 0b01110, 0b01111: // of the high half of a vector: only with type 10
			return 0
		}
	}
	decodeFP(in, raw&^(3<<22))
	if raw&0x1c00 == 0x1000 {
		in.imm = vfpExpandImm(uint64(raw>>13&0xff), ftHalf)
	}
	return scalarFP(HasFPHP)
}

func opFmovHalfToGen(c *CPU, i *inst)   { c.R[i.rd] = c.V[i.rn][0] & 0xffff; c.PC += 4 }
func opFmovHalfFromGen(c *CPU, i *inst) { c.V[i.rd] = Vec{c.R[i.rn] & 0xffff, 0}; c.PC += 4 }

// longHalves is FMLAL and its kin, which multiply halves and add to singles.
func longHalves(in *inst, raw, sub, high uint32) Features {
	simdGeom(in, raw, false, 2)
	in.ra = 0xff
	in.imm, in.sh = uint64(sub), uint8(high)
	in.fn = opFmlal
	return HasASIMDFHM
}

func opFmlal(c *CPU, i *inst) {
	n, m, d := c.V[i.rn], c.V[i.rm], c.V[i.rd]
	var out Vec
	for l := range int(i.amt) {
		at := l + int(i.sh)*int(i.amt)
		a, b := getLane(n, 2, at), getLane(m, 2, i.element(at))
		if i.imm != 0 {
			a = signLane(a, 16, true)
		}
		setLane(&out, 4, l, b32(fma(f16(a), f16(b), f32(getLane(d, 4, l)), fpTypes[ftSingle])))
	}
	c.V[i.rd] = out
	c.PC += 4
}

// element is the lane of the second operand: the one of the index, if there is one.
func (i *inst) element(lane int) int {
	if i.ra != 0xff {
		return int(i.ra)
	}
	return lane
}

// ---- integers --------------------------------------------------------------

func opRdmla(c *CPU, i *inst) {
	esize := 1 << i.sz
	nb := uint(esize) * 8
	n, m, d := c.V[i.rn], c.V[i.rm], c.V[i.rd]
	var out Vec
	for l := range int(i.amt) {
		p := sxLane(getLane(n, esize, l), esize) * sxLane(getLane(m, esize, i.element(l)), esize)
		if i.imm != 0 {
			p = -p
		}
		// Half of what the architecture writes, so that it always fits 64 bits.
		acc := sxLane(getLane(d, esize, l), esize)<<(nb-1) + p + 1<<(nb-2)
		setLane(&out, esize, l, c.satS(acc>>(nb-1), nb))
	}
	c.V[i.rd] = out
	c.PC += 4
}

func dotSigns(a, b bool) uint64 { return boolLane(a, 1) | boolLane(b, 1)<<1 }

// dot8 multiplies n pairs of bytes and adds them up.
func dot8(a, b Vec, atA, atB, n int, signs uint64) uint64 {
	var sum int64
	for k := range n {
		x, y := getLane(a, 1, atA+k), getLane(b, 1, atB+k)
		sum += int64(ext(x, 8, signs&1 == 0)) * int64(ext(y, 8, signs&2 == 0))
	}
	return uint64(sum)
}

func opDot(c *CPU, i *inst) {
	n, m, d := c.V[i.rn], c.V[i.rm], c.V[i.rd]
	var out Vec
	for l := range int(i.amt) {
		setLane(&out, 4, l, getLane(d, 4, l)+dot8(n, m, 4*l, 4*i.element(l), 4, i.imm))
	}
	c.V[i.rd] = out
	c.PC += 4
}

func opMmla(c *CPU, i *inst) {
	n, m, d := c.V[i.rn], c.V[i.rm], c.V[i.rd]
	var out Vec
	for l := range 4 {
		setLane(&out, 4, l, getLane(d, 4, l)+dot8(n, m, 8*(l/2), 8*(l%2), 8, i.imm))
	}
	c.V[i.rd] = out
	c.PC += 4
}

// ---- complex numbers -------------------------------------------------------

func opFcmla(c *CPU, i *inst) {
	esize := 1 << i.sz
	nb := uint(esize) * 8
	o := fpOf(esize)
	n, m, d := c.V[i.rn], c.V[i.rm], c.V[i.rd]
	var out Vec
	for p := range int(i.amt) / 2 {
		at := 2 * i.element(p)
		re, im := getLane(m, esize, at), getLane(m, esize, at+1)
		by := getLane(n, esize, 2*p+int(i.imm&1))
		var x, y uint64 // what multiplies it, for the real part and for the imaginary one
		switch i.imm {
		case 0:
			x, y = re, im
		case 1:
			x, y = signLane(im, nb, true), re
		case 2:
			x, y = signLane(re, nb, true), signLane(im, nb, true)
		default:
			x, y = im, signLane(re, nb, true)
		}
		for k, e := range [2]uint64{x, y} {
			setLane(&out, esize, 2*p+k, o.put(fma(o.get(by), o.get(e), o.get(getLane(d, esize, 2*p+k)), o)))
		}
	}
	c.V[i.rd] = out
	c.PC += 4
}

func opFcadd(c *CPU, i *inst) {
	esize := 1 << i.sz
	nb := uint(esize) * 8
	o := fpOf(esize)
	n, m := c.V[i.rn], c.V[i.rm]
	var out Vec
	for p := range int(i.amt) / 2 {
		re, im := getLane(m, esize, 2*p), getLane(m, esize, 2*p+1)
		if i.imm == 0 {
			im = signLane(im, nb, true)
		} else {
			re = signLane(re, nb, true)
		}
		setLane(&out, esize, 2*p, o.put(fpAdd(o.get(getLane(n, esize, 2*p)), o.get(im), o)))
		setLane(&out, esize, 2*p+1, o.put(fpAdd(o.get(getLane(n, esize, 2*p+1)), o.get(re), o)))
	}
	c.V[i.rd] = out
	c.PC += 4
}

// ---- brain floating point --------------------------------------------------

// bf16 is a single with only its upper half.
func bf16(v uint64) float64 { return f32(v << 16) }

// toBF16 rounds a single, by its bits.
func toBF16(v uint64) uint64 {
	if v&0x7fffffff > 0x7f800000 { // a NaN, quiet
		return v>>16 | 0x40
	}
	r, rest := v>>16, v&0xffff
	if rest > 0x8000 || rest == 0x8000 && r&1 == 1 {
		r++ // up to infinity, if it comes to that
	}
	return r
}

func opBfcvt(c *CPU, i *inst) {
	c.V[i.rd] = Vec{toBF16(c.V[i.rn][0] & 0xffffffff), 0}
	c.PC += 4
}

func opBfcvtn(c *CPU, i *inst) {
	n := c.V[i.rn]
	var out Vec
	if i.sh == 1 {
		out[0] = c.V[i.rd][0]
	}
	for l := range 4 {
		setLane(&out, 2, 4*int(i.sh)+l, toBF16(getLane(n, 4, l)))
	}
	c.V[i.rd] = out
	c.PC += 4
}

// bfRound gives the exact v+rest as a single, in the way of BFDOT and BFMMLA: to odd, a
// denormal is zero, and a NaN is the default one. rest only tells that v is not exact,
// and to which side.
func bfRound(v, rest float64) float64 {
	if math.IsNaN(v) {
		return defaultNaN
	}
	u := math.Float64bits(v)
	if rest != 0 && rest > 0 != (v > 0) { // the exact one is nearer to zero
		u--
	}
	const drop = 52 - 23
	if u&(1<<drop-1) != 0 || rest != 0 {
		u |= 1 << drop
	}
	v = math.Float64frombits(u &^ (1<<drop - 1))
	switch a := math.Abs(v); {
	case a < 0x1p-126:
		return math.Copysign(0, v)
	case a >= 0x1p128:
		return math.Inf(int(math.Copysign(1, v)))
	}
	return v
}

// bfFlush reads an operand: a denormal is zero.
func bfFlush(v float64) float64 {
	if math.Abs(v) < 0x1p-126 {
		return math.Copysign(0, v)
	}
	return v
}

func bfAdd(a, b float64) float64 {
	a, b = bfFlush(a), bfFlush(b)
	s := a + b
	if math.IsInf(s, 0) || math.IsNaN(s) {
		return bfRound(s, 0)
	}
	v := s - a
	return bfRound(s, (a-(s-v))+(b-v))
}

func bfMul(a, b uint64) float64 { return bfRound(bfFlush(bf16(a))*bfFlush(bf16(b)), 0) }

// bfDot adds to a single the product of two pairs.
func bfDot(acc uint64, n, m Vec, atN, atM int) uint64 {
	p := bfAdd(bfMul(getLane(n, 2, atN), getLane(m, 2, atM)), bfMul(getLane(n, 2, atN+1), getLane(m, 2, atM+1)))
	return b32(bfAdd(f32(acc), p))
}

// BFDot is bfDot of the two lowest lanes of n and m, for 32-bit code.
func BFDot(acc, n, m uint64) uint64 { return bfDot(acc, Vec{n}, Vec{m}, 0, 0) }

func opBfdot(c *CPU, i *inst) {
	n, m, d := c.V[i.rn], c.V[i.rm], c.V[i.rd]
	var out Vec
	for l := range int(i.amt) {
		setLane(&out, 4, l, bfDot(getLane(d, 4, l), n, m, 2*l, 2*i.element(l)))
	}
	c.V[i.rd] = out
	c.PC += 4
}

func opBfmmla(c *CPU, i *inst) {
	n, m, d := c.V[i.rn], c.V[i.rm], c.V[i.rd]
	var out Vec
	for l := range 4 {
		row, col := 4*(l/2), 4*(l%2)
		setLane(&out, 4, l, bfDot(bfDot(getLane(d, 4, l), n, m, row, col), n, m, row+2, col+2))
	}
	c.V[i.rd] = out
	c.PC += 4
}

func opBfmlal(c *CPU, i *inst) {
	n, m, d := c.V[i.rn], c.V[i.rm], c.V[i.rd]
	var out Vec
	for l := range 4 {
		at := 2*l + int(i.sh)
		r := fma(bf16(getLane(n, 2, at)), bf16(getLane(m, 2, i.element(at))), f32(getLane(d, 4, l)), fpTypes[ftSingle])
		setLane(&out, 4, l, b32(r))
	}
	c.V[i.rd] = out
	c.PC += 4
}
