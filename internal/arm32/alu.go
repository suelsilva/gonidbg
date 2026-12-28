package arm32

import "math/bits"

const (
	flagN = 1 << 31
	flagZ = 1 << 30
	flagC = 1 << 29
	flagV = 1 << 28
	flagQ = 1 << 27
)

// condTab[cond] has bit f set when cond holds for NZCV value f.
var condTab [16]uint16

func init() {
	for f := range 16 {
		n, z, c, v := f&8 != 0, f&4 != 0, f&2 != 0, f&1 != 0
		for i, holds := range [8]bool{z, c, n, v, c && !z, n == v, !z && n == v, true} {
			if holds || i == 7 {
				condTab[2*i] |= 1 << f
			}
			if !holds || i == 7 {
				condTab[2*i+1] |= 1 << f
			}
		}
	}
}

// Shift types. An amount of 32 is as such; RRX is not ROR #0.
const (
	shLSL = iota
	shLSR
	shASR
	shROR
	shRRX
)

// setShift takes an immediate shift as encoded, where 0 may mean 32 or RRX.
func (i *inst) setShift(typ, amt uint32) {
	i.typ, i.amt = uint8(typ), uint8(amt)
	if amt == 0 {
		switch typ {
		case shLSR, shASR:
			i.amt = 32
		case shROR:
			i.typ, i.amt = shRRX, 1
		}
	}
}

// shift returns a value shifted by 0 to 255 and the carry out, as bit 29.
func (c *CPU) shift(v uint32, typ uint8, by uint32) (r, carry uint32) {
	if by == 0 {
		return v, c.NZCV & flagC
	}
	switch typ {
	case shLSL:
		w := uint64(v) << min(by, 33)
		return uint32(w), uint32(w>>32&1) << 29
	case shLSR:
		return uint32(uint64(v) >> by), uint32(uint64(v)<<1>>by&1) << 29
	case shASR:
		w := int64(int32(v))
		return uint32(w >> by), uint32(w<<1>>by&1) << 29
	case shROR:
		r = bits.RotateLeft32(v, -int(by&31))
		return r, r >> 31 << 29
	default:
		return v>>1 | c.NZCV&flagC<<2, v & 1 << 29
	}
}

func (c *CPU) shifted(i *inst) uint32 {
	if i.typ == shLSL {
		return c.R[i.rm] << i.amt
	}
	v, _ := c.shift(c.R[i.rm], i.typ, uint32(i.amt))
	return v
}

func nz(r uint32) uint32 {
	if r == 0 {
		return flagZ
	}
	return r & flagN
}

// add returns a + b + carry (0 or 1) and the flags. a - b is add(a, ^b, 1).
func add(a, b, carry uint32) (r, nzcv uint32) {
	w := uint64(a) + uint64(b) + uint64(carry)
	r = uint32(w)
	return r, nz(r) | uint32(w>>32)<<29 | (a^r)&(b^r)>>31<<28
}

// ALU operations, numbered as in ARM's opcode field. ORN is only in Thumb.
const (
	aluAND = iota
	aluEOR
	aluSUB
	aluRSB
	aluADD
	aluADC
	aluSBC
	aluRSC
	aluTST
	aluTEQ
	aluCMP
	aluCMN
	aluORR
	aluMOV
	aluBIC
	aluMVN
	aluORN
)

// imm2 of an ALU instruction: the operation, whether it sets the flags, and where
// the second operand comes from.
const (
	aluOp      = 0x1f
	aluS       = 1 << 5
	aluImm     = 1 << 6 // imm, which leaves C alone
	aluImmC    = 1 << 7 // imm, whose bit 31 goes to C
	aluByReg   = 1 << 8 // rm shifted by ra
	aluCompare = 1 << 9 // no result
)

// decodeALU picks the handler for an operation whose operands are filled in.
func decodeALU(in *inst, op uint32, s bool, kind uint32) handler {
	if op >= aluTST && op <= aluCMN {
		kind |= aluCompare
		s = true
	}
	plain := kind == 0 && in.typ == shLSL && in.amt == 0
	if in.rd != rPC && kind&^(aluCompare|aluImm) == 0 && (kind&aluImm != 0 || plain) {
		var h handler
		imm := kind&aluImm != 0
		if s {
			h = fastS[op][b2i(imm)]
		} else {
			h = fast[op][b2i(imm)]
		}
		if h != nil {
			return h
		}
	}
	in.imm2 = op | kind
	if s {
		in.imm2 |= aluS
	}
	return opALU
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// The common ones: a register or an immediate that leaves C alone.
var fast = [17][2]handler{
	aluAND: {opAndR, opAndI}, aluEOR: {opEorR, opEorI}, aluSUB: {opSubR, opSubI}, aluRSB: {nil, opRsbI}, aluADD: {opAddR, opAddI},
	aluORR: {opOrrR, opOrrI}, aluMOV: {opMovR, opMovI}, aluBIC: {opBicR, opBicI}, aluMVN: {opMvnR, opMvnI},
}

var fastS = [17][2]handler{
	aluAND: {opAndsR, opAndsI}, aluSUB: {opSubsR, opSubsI}, aluADD: {opAddsR, opAddsI}, aluTST: {opTstR, opTstI},
	aluCMP: {opCmpR, opCmpI}, aluMOV: {opMovsR, opMovsI}, aluORR: {opOrrsR, nil}, aluEOR: {opEorsR, nil},
}

func (c *CPU) logic(r uint32) uint32 {
	c.NZCV = c.NZCV&(flagC|flagV) | nz(r)
	return r
}

func opAndR(c *CPU, i *inst) { c.R[i.rd] = c.R[i.rn] & c.R[i.rm]; c.PC += uint64(i.n) }
func opAndI(c *CPU, i *inst) { c.R[i.rd] = c.R[i.rn] & i.imm; c.PC += uint64(i.n) }
func opEorR(c *CPU, i *inst) { c.R[i.rd] = c.R[i.rn] ^ c.R[i.rm]; c.PC += uint64(i.n) }
func opEorI(c *CPU, i *inst) { c.R[i.rd] = c.R[i.rn] ^ i.imm; c.PC += uint64(i.n) }
func opSubR(c *CPU, i *inst) { c.R[i.rd] = c.R[i.rn] - c.R[i.rm]; c.PC += uint64(i.n) }
func opSubI(c *CPU, i *inst) { c.R[i.rd] = c.R[i.rn] - i.imm; c.PC += uint64(i.n) }
func opRsbI(c *CPU, i *inst) { c.R[i.rd] = i.imm - c.R[i.rn]; c.PC += uint64(i.n) }
func opAddR(c *CPU, i *inst) { c.R[i.rd] = c.R[i.rn] + c.R[i.rm]; c.PC += uint64(i.n) }
func opAddI(c *CPU, i *inst) { c.R[i.rd] = c.R[i.rn] + i.imm; c.PC += uint64(i.n) }
func opOrrR(c *CPU, i *inst) { c.R[i.rd] = c.R[i.rn] | c.R[i.rm]; c.PC += uint64(i.n) }
func opOrrI(c *CPU, i *inst) { c.R[i.rd] = c.R[i.rn] | i.imm; c.PC += uint64(i.n) }
func opBicR(c *CPU, i *inst) { c.R[i.rd] = c.R[i.rn] &^ c.R[i.rm]; c.PC += uint64(i.n) }
func opBicI(c *CPU, i *inst) { c.R[i.rd] = c.R[i.rn] &^ i.imm; c.PC += uint64(i.n) }
func opMovR(c *CPU, i *inst) { c.R[i.rd] = c.R[i.rm]; c.PC += uint64(i.n) }
func opMovI(c *CPU, i *inst) { c.R[i.rd] = i.imm; c.PC += uint64(i.n) }
func opMvnR(c *CPU, i *inst) { c.R[i.rd] = ^c.R[i.rm]; c.PC += uint64(i.n) }
func opMvnI(c *CPU, i *inst) { c.R[i.rd] = ^i.imm; c.PC += uint64(i.n) }

func opAndsR(c *CPU, i *inst) { c.R[i.rd] = c.logic(c.R[i.rn] & c.R[i.rm]); c.PC += uint64(i.n) }
func opAndsI(c *CPU, i *inst) { c.R[i.rd] = c.logic(c.R[i.rn] & i.imm); c.PC += uint64(i.n) }
func opOrrsR(c *CPU, i *inst) { c.R[i.rd] = c.logic(c.R[i.rn] | c.R[i.rm]); c.PC += uint64(i.n) }
func opEorsR(c *CPU, i *inst) { c.R[i.rd] = c.logic(c.R[i.rn] ^ c.R[i.rm]); c.PC += uint64(i.n) }
func opMovsR(c *CPU, i *inst) { c.R[i.rd] = c.logic(c.R[i.rm]); c.PC += uint64(i.n) }
func opMovsI(c *CPU, i *inst) { c.R[i.rd] = c.logic(i.imm); c.PC += uint64(i.n) }
func opTstR(c *CPU, i *inst)  { c.logic(c.R[i.rn] & c.R[i.rm]); c.PC += uint64(i.n) }
func opTstI(c *CPU, i *inst)  { c.logic(c.R[i.rn] & i.imm); c.PC += uint64(i.n) }
func opAddsR(c *CPU, i *inst) {
	c.R[i.rd], c.NZCV = add(c.R[i.rn], c.R[i.rm], 0)
	c.PC += uint64(i.n)
}
func opAddsI(c *CPU, i *inst) { c.R[i.rd], c.NZCV = add(c.R[i.rn], i.imm, 0); c.PC += uint64(i.n) }
func opSubsR(c *CPU, i *inst) {
	c.R[i.rd], c.NZCV = add(c.R[i.rn], ^c.R[i.rm], 1)
	c.PC += uint64(i.n)
}
func opSubsI(c *CPU, i *inst) { c.R[i.rd], c.NZCV = add(c.R[i.rn], ^i.imm, 1); c.PC += uint64(i.n) }
func opCmpR(c *CPU, i *inst)  { _, c.NZCV = add(c.R[i.rn], ^c.R[i.rm], 1); c.PC += uint64(i.n) }
func opCmpI(c *CPU, i *inst)  { _, c.NZCV = add(c.R[i.rn], ^i.imm, 1); c.PC += uint64(i.n) }

// opALU does all of them.
func opALU(c *CPU, i *inst) {
	how := i.imm2
	var b, carry uint32
	switch {
	case how&aluImm != 0:
		b, carry = i.imm, c.NZCV&flagC
	case how&aluImmC != 0:
		b, carry = i.imm, i.imm>>31<<29
	case how&aluByReg != 0:
		b, carry = c.shift(c.R[i.rm], i.typ, c.R[i.ra]&0xff)
	default:
		b, carry = c.shift(c.R[i.rm], i.typ, uint32(i.amt))
	}
	a, cin := c.R[i.rn], c.NZCV>>29&1
	var r, f uint32
	switch how & aluOp {
	case aluAND, aluTST:
		r = a & b
	case aluEOR, aluTEQ:
		r = a ^ b
	case aluORR:
		r = a | b
	case aluMOV:
		r = b
	case aluBIC:
		r = a &^ b
	case aluMVN:
		r = ^b
	case aluORN:
		r = a | ^b
	case aluSUB, aluCMP:
		r, f = add(a, ^b, 1)
	case aluRSB:
		r, f = add(^a, b, 1)
	case aluADD, aluCMN:
		r, f = add(a, b, 0)
	case aluADC:
		r, f = add(a, b, cin)
	case aluSBC:
		r, f = add(a, ^b, cin)
	case aluRSC:
		r, f = add(^a, b, cin)
	}
	if how&aluS != 0 {
		switch how & aluOp {
		case aluAND, aluTST, aluEOR, aluTEQ, aluORR, aluMOV, aluBIC, aluMVN, aluORN:
			f = nz(r) | carry | c.NZCV&flagV
		}
		c.NZCV = f
	}
	if how&aluCompare == 0 {
		if i.rd == rPC {
			if c.Thumb {
				c.jump(r)
			} else {
				c.exchange(r)
			}
			return
		}
		c.R[i.rd] = r
	}
	c.PC += uint64(i.n)
}

func opMovt(c *CPU, i *inst) {
	c.R[i.rd] = c.R[i.rd]&0xffff | i.imm<<16
	c.PC += uint64(i.n)
}

// ---- status

func opMRS(c *CPU, i *inst) {
	c.R[i.rd] = c.NZCV | c.Q | c.GE
	c.PC += uint64(i.n)
}

// opMSR writes APSR: imm2 bit 1 for the flags, bit 0 for GE. The value is rn, or
// imm when rn is rZero.
func opMSR(c *CPU, i *inst) {
	v := c.R[i.rn] | i.imm
	if i.imm2&2 != 0 {
		c.NZCV, c.Q = v&0xf0000000, v&flagQ
	}
	if i.imm2&1 != 0 {
		c.GE = v & 0xf0000
	}
	c.PC += uint64(i.n)
}

func opReadTP(c *CPU, i *inst) {
	if i.imm != 0 {
		c.R[i.rd] = c.TPIDRURW
	} else {
		c.R[i.rd] = c.TPIDRURO
	}
	c.PC += uint64(i.n)
}

func opWriteTP(c *CPU, i *inst) {
	c.TPIDRURW = c.R[i.rd]
	c.PC += uint64(i.n)
}

// opReadCounter is CNTVCT. As in arm64, it counts instructions.
func opReadCounter(c *CPU, i *inst) {
	c.R[i.rd], c.R[i.rn] = uint32(c.icount), uint32(c.icount>>32)
	c.PC += uint64(i.n)
}
