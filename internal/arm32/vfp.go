package arm32

// VFPv4, on 32 double registers. S0 to S31 are the halves of D0 to D15.

// Operations of opVFP and opVFPMul, in imm2.
const (
	vMLA = iota
	vMLS
	vNMLS
	vNMLA
	vMUL
	vNMUL
	vADD
	vSUB
	vDIV
	vFNMS
	vFNMA
	vFMA
	vFMS
	vMOV
	vABS
	vNEG
	vSQRT
	vCMP  // amt: E
	vCMPZ // with zero
	vCVTF // between single and double
	vCVTI // to an integer in an S register. typ: unsigned; amt: rounds as FPSCR says
	vCVTU // from one
	vCVTX // to fixed point. imm: fraction bits; amt: size
	vCVTY // from it
	vCVTH // from half precision, in the half amt says
	vCVTG // to it

	vSEL // typ: the condition for rn
	vMAXNM
	vMINNM
	vRINT  // amt: the rounding; typ: rintAsFPSCR, rintExact
	vCVTM  // as vCVTI, with the rounding in amt
	vCVTBF // to BF16, as vCVTG
)

func (c *CPU) s(n uint8) uint64 { return uint64(uint32(c.D[n>>1&31] >> (n & 1 * 32))) }

func (c *CPU) setS(n uint8, v uint64) {
	d := &c.D[n>>1&31]
	if n&1 != 0 {
		*d = *d&0xffffffff | v<<32
	} else {
		*d = *d&^0xffffffff | v&0xffffffff
	}
}

func (c *CPU) vreg(n uint8, f format) uint64 {
	if f.width == 64 {
		return c.D[n&31]
	}
	v := c.s(n)
	if f.width == 16 {
		v &= 0xffff
	}
	return v
}

func (c *CPU) setVreg(n uint8, v uint64, f format) {
	if f.width == 64 {
		c.D[n&31] = v
	} else {
		c.setS(n, v)
	}
}

// Register numbers: four bits, and a fifth one that goes above them for D and Q,
// below for S.
func dReg(raw, at, top uint32) uint8 { return uint8(raw>>at&15 | raw>>top&1<<4) }
func sReg(raw, at, low uint32) uint8 { return uint8(raw>>at&15<<1 | raw>>low&1) }

func vReg(raw, at, bit uint32, dbl bool) uint8 {
	if dbl {
		return dReg(raw, at, bit)
	}
	return sReg(raw, at, bit)
}

// pc is what an instruction reads as PC, aligned.
func decodeVFP(in *inst, raw, pc uint32) (handler, bool) {
	if raw&0xf00 == 0x900 {
		return decodeHalf(in, raw, pc), false
	}
	switch {
	case raw&0x0f000010 == 0x0e000000:
		return decodeVFPData(in, raw), false
	case raw&0x0f000010 == 0x0e000010:
		return decodeVFPMove(in, raw), false
	case raw&0x0fe000d0 == 0x0c400010:
		return decodeVFPMove2(in, raw), false
	}
	return decodeVFPMem(in, raw, pc)
}

// The format of a VFP instruction is in ra.
const (
	raSingle = iota
	raDouble
	raHalf
)

var vfpFormats = [4]format{raSingle: single, raDouble: double, raHalf: half}

// vfpOperands takes the format and the three registers.
func (i *inst) vfpOperands(raw uint32) (dbl bool) {
	i.ra = [4]uint8{1: raHalf, 2: raSingle, 3: raDouble}[raw>>8&3]
	dbl = i.ra == raDouble
	i.rd, i.rn, i.rm = vReg(raw, 12, 22, dbl), vReg(raw, 16, 7, dbl), vReg(raw, 0, 5, dbl)
	return dbl
}

func decodeVFPData(in *inst, raw uint32) handler {
	dbl := in.vfpOperands(raw)
	op := raw >> 6 & 1
	switch raw >> 20 & 0xb {
	case 0:
		in.imm2 = vMLA + op
	case 1:
		in.imm2 = vNMLS + op
	case 2:
		in.imm2 = vMUL + op
	case 3:
		in.imm2 = vADD + op
	case 8:
		if op != 0 {
			return nil
		}
		in.imm2 = vDIV
	case 9:
		in.imm2 = vFNMS + op
	case 10:
		in.imm2 = vFMA + op
	default:
		if op == 0 { // an immediate
			if raw&0xa0 != 0 {
				return nil
			}
			in.imm = expandFP(raw>>12&0xf0|raw&15, in.ra)
			return opVmovImm
		}
		return decodeVFPOther(in, raw, dbl)
	}
	return opVFP
}

// expandFP is VFPExpandImm: the number, or its top half.
func expandFP(imm8 uint32, format uint8) uint32 {
	v := imm8 & 0x80 << 24
	b := imm8 >> 6 & 1
	switch format {
	case raDouble:
		return v | (b^1)<<30 | b*0xff<<22 | imm8&0x3f<<16
	case raHalf:
		return v>>16 | (b^1)<<14 | b*3<<12 | imm8&0x3f<<6
	}
	return v | (b^1)<<30 | b*0x1f<<25 | imm8&0x3f<<19
}

func decodeVFPOther(in *inst, raw uint32, dbl bool) handler {
	top := raw >> 7 & 1
	opc2 := raw >> 16 & 15
	if in.ra == raHalf {
		switch {
		case opc2 == 3: // VCVTB, VCVTT to BF16, from single
			in.imm2, in.amt, in.ra = vCVTBF, uint8(top), raSingle
			return opVFP
		case opc2 == 0 && top == 0, opc2 == 2, opc2 == 7 && top != 0:
			return nil
		}
	}
	switch opc2 {
	case 0:
		in.imm2 = vMOV + top
	case 1:
		in.imm2 = vNEG + top
	case 2, 3:
		// The half-precision side is an S register, whatever the other is.
		in.amt = uint8(top)
		if in.imm2 = vCVTH + opc2&1; opc2 == 2 {
			in.rm = sReg(raw, 0, 5)
		} else {
			in.rd = sReg(raw, 12, 22)
		}
	case 4:
		in.imm2, in.amt = vCMP, uint8(top)
	case 5:
		if raw&0x2f != 0 {
			return nil
		}
		in.imm2, in.amt = vCMPZ, uint8(top)
	case 6: // VRINTR, VRINTZ
		in.imm2, in.amt, in.typ = vRINT, toZero, uint8(top^1)*rintAsFPSCR
	case 7:
		if top == 0 {
			in.imm2, in.typ = vRINT, rintAsFPSCR|rintExact
			break
		}
		in.imm2 = vCVTF
		in.rd = vReg(raw, 12, 22, !dbl)
	case 8:
		in.imm2, in.typ = vCVTU, uint8(top^1)
		in.rm = sReg(raw, 0, 5)
	case 12, 13:
		in.imm2, in.typ, in.amt = vCVTI, uint8(opc2&1^1), uint8(top^1)
		in.rd = sReg(raw, 12, 22)
	case 10, 11, 14, 15:
		in.amt = 16 << top
		frac := int32(in.amt) - int32(raw&15<<1|raw>>5&1)
		if frac < 0 {
			return nil
		}
		in.imm, in.typ = uint32(frac), uint8(opc2&1)
		in.imm2 = vCVTY
		if opc2 >= 14 {
			in.imm2 = vCVTX
		}
	case 9:
		if !dbl || top == 0 {
			return nil
		}
		in.rd = sReg(raw, 12, 22)
		return opVjcvt
	default:
		return nil
	}
	return opVFP
}

func opVmovImm(c *CPU, i *inst) {
	if i.ra == raDouble {
		c.D[i.rd&31] = uint64(i.imm) << 32
	} else {
		c.setS(i.rd, uint64(i.imm))
	}
	c.PC += uint64(i.n)
}

func opVFP(c *CPU, i *inst) {
	op := i.imm2
	common := op >= vMUL && op <= vDIV && op != vNMUL
	if i.ra == raSingle && common {
		if r, ok := c.hard(op, c.s(i.rn), c.s(i.rm), single); ok {
			c.setS(i.rd, r)
			c.PC += uint64(i.n)
			return
		}
	}
	f := vfpFormats[i.ra&3]
	a, b := c.vreg(i.rn, f), c.vreg(i.rm, f)
	if i.ra == raDouble && common {
		if r, ok := c.hard(op, a, b, double); ok {
			c.D[i.rd&31] = r
			c.PC += uint64(i.n)
			return
		}
	}
	p := c.fpu()
	p.fz16 = i.ra == raHalf && c.FPSCR&fpscrFZH != 0
	neg := f.sign()
	var r uint64
	switch op {
	case vMLA, vMLS, vNMLA, vNMLS: // rounds twice
		r, b = c.vreg(i.rd, f), p.mul(a, b, f)
		if op == vMLS || op == vNMLA {
			b ^= neg
		}
		if op == vNMLA || op == vNMLS {
			r ^= neg
		}
		r = p.add(r, b, f)
	case vFMA, vFMS, vFNMA, vFNMS:
		r = c.vreg(i.rd, f)
		if op == vFMS || op == vFNMA {
			a ^= neg
		}
		if op == vFNMA || op == vFNMS {
			r ^= neg
		}
		r = p.fma(r, a, b, f)
	case vMUL:
		r = p.mul(a, b, f)
	case vNMUL:
		r = p.mul(a, b, f) ^ neg
	case vADD:
		r = p.add(a, b, f)
	case vSUB:
		r = p.sub(a, b, f)
	case vDIV:
		r = p.div(a, b, f)
	case vMOV:
		r = b
	case vABS:
		r = b &^ neg
	case vNEG:
		r = b ^ neg
	case vSQRT:
		r = p.sqrt(b, f)
	case vCMP, vCMPZ:
		if op == vCMPZ {
			b = 0
		}
		flags := p.compare(c.vreg(i.rd, f), b, i.amt != 0, f)
		c.FPSCR = c.FPSCR&0x0fffffff | flags | p.exc
		c.PC += uint64(i.n)
		return
	case vCVTF:
		to := single
		if f == single {
			to = double
		}
		r, f = p.convert(b, f, to), to
	case vCVTI:
		mode := uint32(toZero)
		if i.amt != 0 {
			mode = p.mode
		}
		r, f = p.toInt(b, 0, 32, i.typ != 0, mode, f), single
	case vCVTU:
		v := int64(int32(c.s(i.rm)))
		if i.typ != 0 {
			v = int64(c.s(i.rm))
		}
		r = p.fromInt(v, 0, p.mode, f)
	case vCVTX:
		r = p.toInt(c.vreg(i.rd, f), int(i.imm), uint(i.amt), i.typ != 0, toZero, f)
		if i.typ == 0 && r>>(i.amt-1) != 0 { // fills the register
			r |= ^uint64(0) << i.amt
		}
		if f != double {
			r &= 0xffffffff
		}
	case vCVTY:
		v := int64(c.D[i.rd&31])
		if f != double {
			v = int64(c.s(i.rd))
		}
		v <<= 64 - i.amt
		if i.typ != 0 {
			v = int64(uint64(v) >> (64 - i.amt))
		} else {
			v >>= 64 - i.amt
		}
		r = p.fromInt(v, int(i.imm), toNearest, f)
	case vCVTH:
		r = p.fromHalf(uint16(c.s(i.rm)>>(16*i.amt)), c.FPSCR&fpscrAHP != 0, f)
	case vCVTG:
		h := uint64(p.toHalf(b, c.FPSCR&fpscrAHP != 0, f))
		at := 16 * i.amt
		r, f = c.s(i.rd)&^(0xffff<<at)|h<<at, single
	case vCVTBF:
		at := 16 * i.amt
		r = c.s(i.rd)&^(0xffff<<at) | p.convert(b, single, brain)<<at
	case vSEL:
		if r = b; condTab[i.typ&15]>>(c.NZCV>>28)&1 != 0 {
			r = a
		}
	case vMAXNM, vMINNM:
		r = p.extremeNum(a, b, op == vMAXNM, f)
	case vRINT:
		mode := uint32(i.amt)
		if i.typ&rintAsFPSCR != 0 {
			mode = p.mode
		}
		r = p.roundInt(b, mode, i.typ&rintExact != 0, f)
	case vCVTM:
		r, f = p.toInt(b, 0, 32, i.typ != 0, uint32(i.amt), f), single
	}
	c.setVreg(i.rd, r, f)
	c.FPSCR |= p.exc
	c.PC += uint64(i.n)
}

// Half precision. ARM's alternative format has numbers where IEEE's has
// infinities and NaNs.
func (p *fpu) fromHalf(v uint16, alt bool, to format) uint64 {
	if alt && v>>10&31 == 31 {
		n := number{neg: v>>15 != 0, exp: 16 - 63, sig: uint64(v&0x3ff|0x400) << 53}
		return p.round(n.neg, n.exp, n.sig, 0, to)
	}
	return p.convert(uint64(v), half, to)
}

func (p *fpu) toHalf(v uint64, alt bool, from format) uint16 {
	if !alt {
		return uint16(p.convert(v, from, half))
	}
	x := p.unpack(v, from)
	switch x.kind {
	case isNaN, isSNaN:
		p.exc |= excIO
		return uint16(signed(x.neg, 0, half))
	case isInf:
		p.exc |= excIO
		return uint16(signed(x.neg, 0x7fff, half))
	case isZero:
		return uint16(signed(x.neg, 0, half))
	}
	if e := x.exp + 63; e >= 15 { // at the top exponent of IEEE's, or above
		r := p.round(x.neg, x.exp-16, x.sig, 0, half)
		if e > 16 || r>>10&31 > 15 {
			p.exc = excIO
			return uint16(signed(x.neg, 0x7fff, half))
		}
		return uint16(r + 16<<10)
	}
	return uint16(p.round(x.neg, x.exp, x.sig, 0, half))
}

// ---- moves

// decodeVFPMove is what goes between a register and part of a D register, or
// FPSCR. imm is the lane's first bit, amt its size.
func decodeVFPMove(in *inst, raw uint32) handler {
	in.rm = uint8(raw >> 12 & 15) // the general register
	load := raw&(1<<20) != 0      // from the vector
	a, b := raw>>21&7, raw>>5&3
	if raw&0x100 == 0 {
		in.rd = sReg(raw, 16, 7)
		switch {
		case a == 0 && load:
			return opVmovToR
		case a == 0:
			return opVmovFromR
		case a == 7 && raw>>16&15 == 1 && load:
			return opVmrs
		case a == 7 && raw>>16&15 == 1 && in.rm != rPC:
			return opVmsr
		}
		return nil
	}
	in.rd = dReg(raw, 16, 7)
	if !load && a&4 != 0 { // VDUP
		if b&2 != 0 {
			return nil
		}
		switch raw>>21&2 | b { // B and E
		case 0:
			in.amt = 32
		case 1:
			in.amt = 16
		case 2:
			in.amt = 8
		default:
			return nil
		}
		in.ra = uint8(raw >> 21 & 1) // Q
		if in.ra != 0 && in.rd&1 != 0 {
			return nil
		}
		return opVdupR
	}
	lane := a&3<<2 | b
	switch {
	case lane&8 != 0:
		in.amt, in.imm = 8, lane&7*8
	case lane&1 != 0:
		in.amt, in.imm = 16, lane>>1&3*16
	case lane&3 == 0 && (!load || a&4 == 0):
		in.amt, in.imm = 32, lane>>2*32
	default:
		return nil
	}
	if load {
		in.typ = uint8(a >> 2) // unsigned
		return opVmovLaneToR
	}
	return opVmovLaneFromR
}

func opVmovToR(c *CPU, i *inst)   { c.R[i.rm] = uint32(c.s(i.rd)); c.PC += uint64(i.n) }
func opVmovFromR(c *CPU, i *inst) { c.setS(i.rd, uint64(c.R[i.rm])); c.PC += uint64(i.n) }

func opVmrs(c *CPU, i *inst) {
	if i.rm == rPC {
		c.NZCV = c.FPSCR & 0xf0000000
	} else {
		c.R[i.rm] = c.FPSCR
	}
	c.PC += uint64(i.n)
}

// fpscrMask are the bits a program can change: not the vector lengths of VFPv2.
const fpscrMask = 0xf7c8009f

func opVmsr(c *CPU, i *inst) {
	c.FPSCR = c.R[i.rm] & fpscrMask
	c.PC += uint64(i.n)
}

func opVmovLaneToR(c *CPU, i *inst) {
	v := c.D[i.rd&31] >> i.imm << (64 - i.amt)
	if i.typ != 0 {
		c.R[i.rm] = uint32(v >> (64 - i.amt))
	} else {
		c.R[i.rm] = uint32(int64(v) >> (64 - i.amt))
	}
	c.PC += uint64(i.n)
}

func opVmovLaneFromR(c *CPU, i *inst) {
	mask := (uint64(1)<<i.amt - 1) << i.imm
	d := &c.D[i.rd&31]
	*d = *d&^mask | uint64(c.R[i.rm])<<i.imm&mask
	c.PC += uint64(i.n)
}

func opVdupR(c *CPU, i *inst) {
	v := uint64(c.R[i.rm]) & (1<<i.amt - 1)
	for at := i.amt; at < 64; at *= 2 {
		v |= v << at
	}
	c.D[i.rd&31] = v
	if i.ra != 0 {
		c.D[(i.rd+1)&31] = v
	}
	c.PC += uint64(i.n)
}

// decodeVFPMove2 is VMOV between two general registers and D, or two S.
func decodeVFPMove2(in *inst, raw uint32) handler {
	in.rm, in.ra = uint8(raw>>12&15), uint8(raw>>16&15)
	dbl := raw&0x100 != 0
	in.rd = vReg(raw, 0, 5, dbl)
	in.typ = uint8(raw >> 8 & 1)
	if in.rm == rPC || in.ra == rPC || !dbl && in.rd == 31 {
		return nil
	}
	if raw&(1<<20) != 0 {
		return opVmovToRR
	}
	return opVmovFromRR
}

func opVmovToRR(c *CPU, i *inst) {
	if i.typ != 0 {
		c.R[i.rm], c.R[i.ra] = uint32(c.D[i.rd&31]), uint32(c.D[i.rd&31]>>32)
	} else {
		c.R[i.rm], c.R[i.ra] = uint32(c.s(i.rd)), uint32(c.s(i.rd+1))
	}
	c.PC += uint64(i.n)
}

func opVmovFromRR(c *CPU, i *inst) {
	if i.typ != 0 {
		c.D[i.rd&31] = uint64(c.R[i.ra])<<32 | uint64(c.R[i.rm])
	} else {
		c.setS(i.rd, uint64(c.R[i.rm]))
		c.setS(i.rd+1, uint64(c.R[i.ra]))
	}
	c.PC += uint64(i.n)
}

// ---- loads and stores. ra is the number of words; typ is 1 for D registers.

func decodeVFPMem(in *inst, raw, pc uint32) (handler, bool) {
	dbl, load := raw&0x100 != 0, raw&(1<<20) != 0
	up, before, wback := raw&(1<<23) != 0, raw&(1<<24) != 0, raw&(1<<21) != 0
	in.rn = uint8(raw >> 16 & 15)
	in.rd, in.typ = vReg(raw, 12, 22, dbl), uint8(raw>>8&1)
	words := raw & 0xff
	in.imm = words * 4
	if !up {
		in.imm = -in.imm
	}
	if before && !wback { // one register
		if in.rn == rPC {
			in.rn = rZero
			in.imm += pc
		}
		switch {
		case dbl && load:
			return opVldrD, false
		case dbl:
			return opVstrD, false
		case load:
			return opVldrS, false
		}
		return opVstrS, false
	}
	if up == before || words == 0 || in.rn == rPC && wback { // increment after, or decrement before
		return nil, false
	}
	in.ra, in.imm2 = uint8(words), in.imm
	in.imm = 0
	if !up {
		in.imm = in.imm2
	}
	if !wback {
		in.imm2 = 0
	}
	if dbl { // an odd count is FLDMX, which skips the extra word
		in.ra &^= 1
		if words < 2 || words > 33 || uint32(in.rd)+words/2 > 32 {
			return nil, false
		}
	} else if uint32(in.rd)+words > 32 {
		return nil, false
	}
	if load {
		return opVldm, in.rn == rPC
	}
	return opVstm, in.rn == rPC
}

func opVldrD(c *CPU, i *inst) {
	c.D[i.rd&31] = c.readPair(uint64(c.R[i.rn] + i.imm))
	c.PC += uint64(i.n)
}

func opVstrD(c *CPU, i *inst) {
	v := c.D[i.rd&31]
	c.writePair(uint64(c.R[i.rn]+i.imm), uint32(v), uint32(v>>32))
	c.PC += uint64(i.n)
}

func opVldrS(c *CPU, i *inst) {
	at := c.R[i.rn] + i.imm
	c.aligned(at, 4)
	c.setS(i.rd, uint64(c.Mem.Read32(uint64(at))))
	c.PC += uint64(i.n)
}

func opVstrS(c *CPU, i *inst) {
	at := c.R[i.rn] + i.imm
	c.aligned(at, 4)
	c.Mem.Write32(uint64(at), uint32(c.s(i.rd)))
	c.PC += uint64(i.n)
}

// opVldm has the first address at rn + imm, and adds imm2 to rn.
func opVldm(c *CPU, i *inst) {
	var got [64]uint32
	at := c.R[i.rn] + i.imm
	n := int(i.ra & 63)
	c.aligned(at, 4)
	for k := range n {
		got[k] = c.Mem.Read32(uint64(at + uint32(k)*4))
	}
	if i.typ != 0 {
		for k := 0; k < n; k += 2 {
			c.D[(int(i.rd)+k/2)&31] = uint64(got[k]) | uint64(got[k+1])<<32
		}
	} else {
		for k := range n {
			c.setS(i.rd+uint8(k), uint64(got[k]))
		}
	}
	c.R[i.rn] += i.imm2
	c.PC += uint64(i.n)
}

func opVstm(c *CPU, i *inst) {
	at := c.R[i.rn] + i.imm
	n := int(i.ra)
	c.aligned(at, 4)
	if n > 0 {
		c.Mem.CheckWrite(uint64(at), 4)
		c.Mem.CheckWrite(uint64(at+uint32(n-1)*4), 4)
	}
	for k := range n {
		var v uint64
		if i.typ != 0 {
			v = c.D[(int(i.rd)+k/2)&31] >> (k & 1 * 32)
		} else {
			v = c.s(i.rd + uint8(k))
		}
		c.Mem.Write32(uint64(at+uint32(k)*4), uint32(v))
	}
	c.R[i.rn] += i.imm2
	c.PC += uint64(i.n)
}
