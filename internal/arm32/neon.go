package arm32

import (
	"math/bits"

	"github.com/suelsilva/gonidbg/internal/arm64"
)

// NEON (Advanced SIMD) on integers. Loads and stores are in neonmem.go, floating
// point in neonfp.go.
//
// In a decoded instruction rd, rn and rm are D registers; ra says how many of them
// the operation covers, 1 or 2; amt is the size of a lane in bits, the narrow one
// when there are two; typ is 1 for unsigned; imm2 is the operation.

const (
	// Bit by bit.
	nAND = iota
	nBIC
	nORR
	nORN
	nEOR
	nBSL
	nBIT
	nBIF

	// Lane by lane: lane3.
	nHADD
	nRHADD
	nHSUB
	nCGT
	nCGE
	nCEQ
	nCLE
	nCLT
	nTST
	nMAX
	nMIN
	nABD
	nABA
	nMUL
	nMLA
	nMLS
	nPMUL
	nQDMULH
	nQRDMULH
	nQRDMLAH
	nQRDMLSH
	nQADD
	nQSUB
	nADD
	nSUB
	nSHL // by a register, and the next three
	nQSHL
	nRSHL
	nQRSHL

	// Two registers and an immediate shift.
	nSHR
	nSRA
	nRSHR
	nRSRA
	nSRI
	nSLI
	nSHLI
	nQSHLI
	nQSHLU

	// Of one register.
	nREV // imm: the size of the groups
	nPADDL
	nPADAL
	nCLS
	nCLZ
	nCNT
	nMVN
	nQABS
	nQNEG
	nABS
	nNEG

	nSWP
	nTRN
	nUZP
	nZIP

	// Between lanes of two sizes.
	nADDL
	nSUBL
	nABDL
	nABAL
	nMULL
	nMLAL
	nMLSL
	nPMULL
	nQDMULL
	nQDMLAL
	nQDMLSL
)

func laneMask(size uint8) uint64 { return ^uint64(0) >> (64 - size) }

// extend is a lane as a number.
func extend(v uint64, size, unsigned uint8) int64 {
	if unsigned != 0 {
		return int64(v)
	}
	return int64(v<<(64-size)) >> (64 - size)
}

// decodeNEON takes an Advanced SIMD instruction in its ARM encoding.
func decodeNEON(in *inst, raw uint32) handler {
	if raw&0xff100000 == 0xf4000000 {
		return decodeNEONMem(in, raw)
	}
	if raw&0xfe000000 != 0xf2000000 {
		return nil
	}
	in.rd, in.rn, in.rm = dReg(raw, 12, 22), dReg(raw, 16, 7), dReg(raw, 0, 5)
	in.typ = uint8(raw >> 24 & 1)
	in.ra = uint8(raw>>6&1) + 1
	in.amt = 8 << (raw >> 20 & 3)
	switch {
	case raw&(1<<23) == 0:
		return decodeNEON3(in, raw)
	case raw&0x10 != 0:
		if raw&0x00380080 == 0 {
			return decodeNEONImm(in, raw)
		}
		return decodeNEONShift(in, raw)
	case raw>>20&3 != 3:
		if raw&0x40 == 0 {
			return decodeNEONLong(in, raw)
		}
		return decodeNEONScalar(in, raw)
	case raw&(1<<24) == 0:
		in.imm = raw >> 8 & 15
		if in.ra == 1 && in.imm > 7 || !in.even(in.rd|in.rn|in.rm) {
			return nil
		}
		return opNeonExt
	case raw&0x800 == 0:
		return decodeNEONMisc(in, raw)
	case raw&0x400 == 0:
		in.imm = raw >> 8 & 3
		if int(in.rn)+int(in.imm) > 31 {
			return nil
		}
		in.typ = uint8(raw >> 6 & 1) // VTBX
		return opNeonTbl
	case raw&0xf80 == 0xc00:
		return decodeNEONDup(in, raw)
	}
	return nil
}

// even says that registers, or'ed together, can be Q ones if they have to.
func (i *inst) even(regs uint8) bool { return i.ra == 1 || regs&1 == 0 }

func decodeNEON3(in *inst, raw uint32) handler {
	if !in.even(in.rd | in.rn | in.rm) {
		return nil
	}
	op, b, u := raw>>8&15, raw>>4&1, raw>>24&1
	size := raw >> 20 & 3
	if op == 1 && b == 1 {
		if u == 0 {
			in.imm2 = nAND + size
		} else {
			in.imm2 = nEOR + size
		}
		return opNeonLogic
	}
	if op == 12 && b == 0 { // SHA1C, SHA1P, SHA1M, SHA1SU0; SHA256H, SHA256H2, SHA256SU1
		if in.imm2 = u<<2 | size; in.ra != 2 || in.imm2 == 7 {
			return nil
		}
		return opCrypto
	}
	if u != 0 && b != 0 && (op == 11 || op == 12) { // VQRDMLAH, VQRDMLSH
		in.imm2, in.typ = nQRDMLAH+op-11, 0
		if size == 0 || size == 3 {
			return nil
		}
		return opNeon3
	}
	if op >= 12 {
		return decodeNEON3FP(in, raw)
	}
	wide := false // has 64-bit lanes
	pair := false
	switch op<<1 | b {
	case 0:
		in.imm2 = nHADD
	case 1:
		in.imm2, wide = nQADD, true
	case 2:
		in.imm2 = nRHADD
	case 4:
		in.imm2 = nHSUB
	case 5:
		in.imm2, wide = nQSUB, true
	case 6:
		in.imm2 = nCGT
	case 7:
		in.imm2 = nCGE
	case 8, 9, 10, 11:
		in.imm2, wide = nSHL+(op<<1|b)-8, true
		in.rn, in.rm = in.rm, in.rn
	case 12:
		in.imm2 = nMAX
	case 13:
		in.imm2 = nMIN
	case 14:
		in.imm2 = nABD
	case 15:
		in.imm2 = nABA
	case 16:
		in.imm2 = nADD + u
		return opNeonAdd
	case 17:
		in.imm2 = nTST
		if u != 0 {
			in.imm2 = nCEQ
		}
	case 18:
		in.imm2 = nMLA + u
	case 19:
		in.imm2 = nMUL
		if u != 0 {
			in.imm2 = nPMUL
			if size != 0 {
				return nil
			}
		}
	case 20:
		in.imm2, pair = nMAX, true
	case 21:
		in.imm2, pair = nMIN, true
	case 22:
		in.imm2 = nQDMULH + u
		in.typ = 0
		if size == 0 {
			return nil
		}
	case 23:
		in.imm2, pair = nADD, true
		if u != 0 {
			return nil
		}
	}
	if size == 3 && !wide || pair && in.ra != 1 {
		return nil
	}
	if pair {
		return opNeonPair
	}
	return opNeon3
}

// opNeonLogic combines whole registers.
func opNeonLogic(c *CPU, i *inst) {
	for k := range i.ra {
		d := &c.D[(i.rd+k)&31]
		n, m := c.D[(i.rn+k)&31], c.D[(i.rm+k)&31]
		switch i.imm2 {
		case nAND:
			*d = n & m
		case nBIC:
			*d = n &^ m
		case nORR:
			*d = n | m
		case nORN:
			*d = n | ^m
		case nEOR:
			*d = n ^ m
		case nBSL:
			*d = n&*d | m&^*d
		case nBIT:
			*d = n&m | *d&^m
		case nBIF:
			*d = n&^m | *d&m
		}
	}
	c.PC += uint64(i.n)
}

// addLanes and subLanes keep the carries inside the lanes. top has their high bits.
func topBits(size uint8) uint64 { return lowBits(size, 1) << (size - 1) }

// lowBits has the n low bits of every lane.
func lowBits(size uint8, n uint32) uint64 { return laneBits[size>>4&7][n&127] }

var laneBits = func() (t [8][128]uint64) { // by size/16, which is 0 for 8 bits
	for size := uint32(8); size <= 64; size *= 2 {
		for n := range size + 1 {
			for at := uint32(0); at < 64; at += size {
				t[size/16][n] |= (1<<n - 1) << at
			}
		}
	}
	return t
}()

func addLanes(a, b, top uint64) uint64 { return (a&^top + b&^top) ^ (a^b)&top }
func subLanes(a, b, top uint64) uint64 { return (a | top - b&^top) ^ (a^^b)&top }

func opNeonAdd(c *CPU, i *inst) {
	top := topBits(i.amt)
	for k := range i.ra {
		n, m := c.D[(i.rn+k)&31], c.D[(i.rm+k)&31]
		if i.imm2 == nADD {
			c.D[(i.rd+k)&31] = addLanes(n, m, top)
		} else {
			c.D[(i.rd+k)&31] = subLanes(n, m, top)
		}
	}
	c.PC += uint64(i.n)
}

// opNeon3 goes lane by lane. If imm is not 0, all of rm is its lane imm-1.
func opNeon3(c *CPU, i *inst) {
	size, mask := i.amt, laneMask(i.amt)
	scalar := c.scalar(i)
	for k := range i.ra {
		d := &c.D[(i.rd+k)&31]
		n, m := c.D[(i.rn+k)&31], c.D[(i.rm+k)&31]
		if i.imm != 0 {
			m = scalar
		}
		var r uint64
		for at := uint8(0); at < 64; at += size {
			r |= c.lane3(i.imm2, n>>at&mask, m>>at&mask, *d>>at&mask, size, i.typ) & mask << at
		}
		*d = r
	}
	c.PC += uint64(i.n)
}

// scalar is a register full of lane imm-1 of rm.
func (c *CPU) scalar(i *inst) uint64 {
	if i.imm == 0 {
		return 0
	}
	return fill(c.D[i.rm&31]>>(uint8(i.imm-1)*i.amt), i.amt)
}

func fill(v uint64, size uint8) uint64 {
	return v & laneMask(size) * lowBits(size, 1)
}

func ones(b bool) uint64 {
	if b {
		return ^uint64(0)
	}
	return 0
}

// lane3 is an operation on lanes a and b, d being what the result had. Bits past
// the lane are of no matter.
func (c *CPU) lane3(op uint32, a, b, d uint64, size, unsigned uint8) uint64 {
	switch op { // the ones with 64-bit lanes
	case nADD:
		return a + b
	case nSUB:
		return a - b
	case nQADD, nQSUB:
		return c.saturating(op == nQSUB, a, b, size, unsigned)
	case nSHL, nQSHL, nRSHL, nQRSHL:
		return c.shiftLane(a, int(int8(b)), size, unsigned, op == nRSHL || op == nQRSHL, op == nQSHL || op == nQRSHL)
	}
	x, y := extend(a, size, unsigned), extend(b, size, unsigned)
	switch op {
	case nHADD:
		return uint64((x + y) >> 1)
	case nRHADD:
		return uint64((x + y + 1) >> 1)
	case nHSUB:
		return uint64((x - y) >> 1)
	case nCGT:
		return ones(x > y)
	case nCGE:
		return ones(x >= y)
	case nCEQ:
		return ones(x == y)
	case nCLE:
		return ones(x <= y)
	case nCLT:
		return ones(x < y)
	case nTST:
		return ones(a&b != 0)
	case nMAX:
		return uint64(max(x, y))
	case nMIN:
		return uint64(min(x, y))
	case nABD:
		return uint64(max(x-y, y-x))
	case nABA:
		return d + uint64(max(x-y, y-x))
	case nMUL:
		return a * b
	case nMLA:
		return d + a*b
	case nMLS:
		return d - a*b
	case nPMUL:
		return polyMul(a, b)
	case nQDMULH, nQRDMULH:
		v := 2 * x * y // of 32 bits it may be 2^63, which saturates
		if x == y && x == -1<<(size-1) {
			c.FPSCR |= fpscrQC
			return laneMask(size) >> 1
		}
		if op == nQRDMULH {
			// The largest product is 2^63 - 2^32: there is room.
			v += 1 << (size - 1)
		}
		return uint64(v >> size)
	case nQRDMLAH, nQRDMLSH:
		v := x * y
		if op == nQRDMLSH {
			v = -v
		}
		// Half of what the architecture writes, so that it always fits 64 bits.
		v = (extend(d, size, 0)<<(size-1) + v + 1<<(size-2)) >> (size - 1)
		if most := int64(laneMask(size) >> 1); v > most || v < -most-1 {
			c.FPSCR |= fpscrQC
			v = min(max(v, -most-1), most)
		}
		return uint64(v)
	}
	return 0
}

func polyMul(a, b uint64) (r uint64) {
	for ; b != 0; b &= b - 1 {
		r ^= a << bits.TrailingZeros64(b)
	}
	return r
}

// clamp saturates a number that was computed without overflow.
func (c *CPU) clamp(v int64, size, unsigned uint8) uint64 {
	lo, hi := int64(-1)<<(size-1), int64(1)<<(size-1)-1
	if unsigned != 0 {
		lo, hi = 0, int64(laneMask(size)) // of 32 bits at most
	}
	if v < lo {
		c.FPSCR |= fpscrQC
		return uint64(lo)
	}
	if v > hi {
		c.FPSCR |= fpscrQC
		return uint64(hi)
	}
	return uint64(v)
}

// saturating adds or subtracts lanes of any size.
func (c *CPU) saturating(sub bool, a, b uint64, size, unsigned uint8) uint64 {
	if size < 64 {
		x, y := extend(a, size, unsigned), extend(b, size, unsigned)
		if sub {
			y = -y
		}
		return c.clamp(x+y, size, unsigned)
	}
	var r, carry uint64
	if sub {
		r, carry = bits.Sub64(a, b, 0)
	} else {
		r, carry = bits.Add64(a, b, 0)
	}
	if unsigned != 0 {
		if carry == 0 {
			return r
		}
		c.FPSCR |= fpscrQC
		return ones(!sub)
	}
	if sub {
		b = ^b
	}
	if (a^r)&(b^r)>>63 == 0 {
		return r
	}
	c.FPSCR |= fpscrQC
	return 1<<63 - 1 + a>>63 // away from where it came
}

// shiftRight shifts a number of 64 bits or less, extended, by 1 or more.
func shiftRight(v uint64, by uint, unsigned uint8, round bool) uint64 {
	var r, last uint64
	if unsigned != 0 {
		r, last = v>>by, v>>(by-1)&1
	} else {
		r, last = uint64(int64(v)>>by), uint64(int64(v)>>(by-1))&1
	}
	if round {
		r += last
	}
	return r
}

// shiftLane shifts to the left by -128 to 127.
func (c *CPU) shiftLane(a uint64, by int, size, unsigned uint8, round, saturate bool) uint64 {
	v := uint64(extend(a, size, unsigned))
	if by < 0 {
		return shiftRight(v, uint(-by), unsigned, round)
	}
	if !saturate {
		return a << by
	}
	return c.shiftSat(v, uint(by), size, unsigned)
}

// shiftSat shifts an extended lane to the left. The result has the same sign.
func (c *CPU) shiftSat(v uint64, by uint, size, unsigned uint8) uint64 {
	if v == 0 {
		return 0
	}
	if unsigned != 0 {
		if by >= uint(size) || v>>(uint(size)-by) != 0 {
			c.FPSCR |= fpscrQC
			return laneMask(size)
		}
		return v << by
	}
	if s := int64(v); extend(v<<by&laneMask(size), size, 0)>>by != s {
		c.FPSCR |= fpscrQC
		return laneMask(size)>>1 + v>>63
	}
	return v << by
}

// opNeonPair takes the lanes of rn and rm two by two.
func opNeonPair(c *CPU, i *inst) {
	size, mask := i.amt, laneMask(i.amt)
	n, m := c.D[i.rn&31], c.D[i.rm&31]
	var r uint64
	for at := uint8(0); at < 32; at += size {
		r |= c.lane3(i.imm2, n>>(2*at)&mask, n>>(2*at+size)&mask, 0, size, i.typ) & mask << at
		r |= c.lane3(i.imm2, m>>(2*at)&mask, m>>(2*at+size)&mask, 0, size, i.typ) & mask << (at + 32)
	}
	c.D[i.rd&31] = r
	c.PC += uint64(i.n)
}

// ---- immediates

func decodeNEONImm(in *inst, raw uint32) handler {
	if !in.even(in.rd) {
		return nil
	}
	v := uint64(raw>>17&0x80 | raw>>12&0x70 | raw&15)
	mode, op := raw>>8&15, raw>>5&1
	in.imm2 = nORR
	if op != 0 {
		in.imm2 = nBIC // with VMOV it is VMVN
	}
	switch {
	case mode < 8:
		v = fill(v<<(mode>>1*8), 32)
	case mode < 12:
		v = fill(v<<(mode>>1&1*8), 16)
	case mode < 14:
		s := (mode&1 + 1) * 8
		v = fill(v<<s|(1<<s-1), 32)
	case mode == 14 && op == 0:
		v = fill(v, 8)
	case mode == 14: // its bits are bytes
		in.imm = uint32(v)
		return opNeonMovI64
	case op == 0:
		v = fill(uint64(expandFP(uint32(v), raSingle)), 32)
	default:
		return nil
	}
	in.imm = uint32(v) // the other half is the same
	if mode < 12 && mode&1 != 0 {
		return opNeonOrrImm
	}
	return opNeonMovImm
}

func opNeonMovImm(c *CPU, i *inst) {
	v := uint64(i.imm) | uint64(i.imm)<<32
	if i.imm2 == nBIC {
		v = ^v
	}
	for k := range i.ra {
		c.D[(i.rd+k)&31] = v
	}
	c.PC += uint64(i.n)
}

func opNeonMovI64(c *CPU, i *inst) {
	var v uint64
	for k := range 8 {
		v |= uint64(i.imm) >> k & 1 * 0xff << (8 * k)
	}
	for k := range i.ra {
		c.D[(i.rd+k)&31] = v
	}
	c.PC += uint64(i.n)
}

func opNeonOrrImm(c *CPU, i *inst) {
	v := uint64(i.imm) | uint64(i.imm)<<32
	for k := range i.ra {
		if i.imm2 == nBIC {
			c.D[(i.rd+k)&31] &^= v
		} else {
			c.D[(i.rd+k)&31] |= v
		}
	}
	c.PC += uint64(i.n)
}

// ---- shifts by an immediate, in imm

func decodeNEONShift(in *inst, raw uint32) handler {
	by := raw >> 16 & 63
	size := uint32(64)
	if raw&0x80 == 0 {
		size = 1 << (bits.Len32(by) - 1) // 8 at least: see decodeNEON
	}
	left, right := by&(size-1), size-by&(size-1)
	in.amt = uint8(size)
	op, u, q := raw>>8&15, raw>>24&1, raw>>6&1
	if op < 8 || op >= 12 {
		if !in.even(in.rd | in.rm) {
			return nil
		}
	}
	in.imm = right
	switch op {
	case 0, 1, 2, 3:
		in.imm2 = nSHR + op
		if u != 0 && op < 2 {
			return opNeonShiftWhole
		}
		return opNeonShift
	case 4:
		in.imm2 = nSRI
		if u == 0 {
			return nil
		}
		return opNeonShiftWhole
	case 5, 6, 7:
		in.imm = left
		switch {
		case op == 5:
			in.imm2 = nSHLI
			if u != 0 {
				in.imm2 = nSLI
			}
			return opNeonShiftWhole
		case op == 7:
			in.imm2 = nQSHLI
		case u == 0:
			return nil
		default:
			in.imm2 = nQSHLU
		}
		return opNeonShift
	case 8, 9:
		if size == 64 || in.rm&1 != 0 {
			return nil
		}
		// typ: the lanes of the operand are unsigned; rn: those of the result
		// are, or 2 if they do not saturate; imm2: rounds.
		in.imm2, in.rn = q, uint8(u)
		if op == 8 {
			in.typ = 0
			if u == 0 {
				in.rn = 2
			}
		}
		return opNeonNarrow
	case 10:
		if size == 64 || q != 0 || in.rd&1 != 0 {
			return nil
		}
		in.imm = left
		return opNeonWiden
	case 12, 13, 14, 15:
		if size != 32 || op < 14 && by < 48 {
			return nil
		}
		if in.imm2 = fFROMINT + op&1; op < 14 {
			in.amt = 16
		}
		return opNeonFP1
	}
	return nil
}

// opNeonShiftWhole is for shifts that need no sign: the bits that come from the next
// lane are taken out afterwards.
func opNeonShiftWhole(c *CPU, i *inst) {
	size, by := i.amt, i.imm
	for k := range i.ra {
		d, m := &c.D[(i.rd+k)&31], c.D[(i.rm+k)&31]
		switch i.imm2 {
		case nSHR:
			*d = m >> by & lowBits(size, uint32(size)-by)
		case nSRA:
			*d = addLanes(*d, m>>by&lowBits(size, uint32(size)-by), topBits(size))
		case nSRI:
			stay := lowBits(size, uint32(size)-by)
			*d = *d&^stay | m>>by&stay
		case nSHLI:
			*d = m << by &^ lowBits(size, by)
		case nSLI:
			stay := lowBits(size, by)
			*d = *d&stay | m<<by&^stay
		}
	}
	c.PC += uint64(i.n)
}

func opNeonShift(c *CPU, i *inst) {
	size, mask, by := i.amt, laneMask(i.amt), uint(i.imm)
	for k := range i.ra {
		d := &c.D[(i.rd+k)&31]
		m, old := c.D[(i.rm+k)&31], *d
		var r uint64
		for at := uint8(0); at < 64; at += size {
			a := m >> at & mask
			x := uint64(extend(a, size, i.typ))
			var v uint64
			switch i.imm2 {
			case nSHR: // the unsigned ones are opNeonShiftWhole's
				v = shiftRight(x, by, i.typ, false)
			case nSRA:
				v = old>>at + shiftRight(x, by, i.typ, false)
			case nRSHR:
				v = shiftRight(x, by, i.typ, true)
			case nRSRA:
				v = old>>at + shiftRight(x, by, i.typ, true)
			case nQSHLI:
				v = c.shiftSat(x, by, size, i.typ)
			case nQSHLU: // from signed to unsigned
				if x = uint64(extend(a, size, 0)); int64(x) < 0 {
					c.FPSCR |= fpscrQC
				} else {
					v = c.shiftSat(x, by, size, 1)
				}
			}
			r |= v & mask << at
		}
		*d = r
	}
	c.PC += uint64(i.n)
}

// opNeonNarrow halves the lanes of a Q register, shifted right by imm.
func opNeonNarrow(c *CPU, i *inst) {
	size, wide := i.amt, 2*i.amt
	var r uint64
	for at := uint8(0); at < 64; at += size {
		m := c.D[(i.rm+at/32)&31] >> (at % 32 * 2) & laneMask(wide)
		v := uint64(extend(m, wide, i.typ))
		if i.imm != 0 {
			v = shiftRight(v, uint(i.imm), i.typ, i.imm2 != 0)
		}
		if i.rn < 2 {
			if i.typ != 0 && v>>63 != 0 {
				c.FPSCR |= fpscrQC
				v = laneMask(size)
			} else {
				v = c.clamp(int64(v), size, i.rn)
			}
		}
		r |= v & laneMask(size) << at
	}
	c.D[i.rd&31] = r
	c.PC += uint64(i.n)
}

// opNeonWiden doubles the lanes of a D register, shifted left by imm.
func opNeonWiden(c *CPU, i *inst) {
	m := c.D[i.rm&31]
	size, wide := i.amt, 2*i.amt
	var r [2]uint64
	for at := uint8(0); at < 64; at += size {
		v := uint64(extend(m>>at&laneMask(size), size, i.typ)) << i.imm
		r[at/32] |= v & laneMask(wide) << (at % 32 * 2)
	}
	c.D[i.rd&31], c.D[(i.rd+1)&31] = r[0], r[1]
	c.PC += uint64(i.n)
}

// ---- lanes of two sizes

func decodeNEONLong(in *inst, raw uint32) handler {
	op, u := raw>>8&15, raw>>24&1
	in.imm = 0
	switch op {
	case 0, 1, 2, 3: // op 1 and 3 have rn as wide as the result
		in.imm2 = nADDL + op>>1
		in.ra = uint8(op & 1)
		if in.rd&1 != 0 || op&1 != 0 && in.rn&1 != 0 {
			return nil
		}
		return opNeonLong
	case 4, 6:
		in.imm2 = nADD + op>>1&1
		if in.rn&1 != 0 || in.rm&1 != 0 {
			return nil
		}
		return opNeonHigh
	case 5:
		in.imm2 = nABAL
	case 7:
		in.imm2 = nABDL
	case 8:
		in.imm2 = nMLAL
	case 10:
		in.imm2 = nMLSL
	case 12:
		in.imm2 = nMULL
	case 9, 11, 13:
		in.imm2 = [3]uint32{nQDMLAL, nQDMLSL, nQDMULL}[(op-9)>>1]
		if u != 0 || in.amt == 8 {
			return nil
		}
	case 14:
		in.imm2 = nPMULL
		if u == 0 && in.amt == 32 && in.rd&1 == 0 { // of 64 bits, whatever the size says
			return opPolyMul64
		}
		if u != 0 || in.amt != 8 {
			return nil
		}
	default:
		return nil
	}
	in.ra = 0
	if in.rd&1 != 0 {
		return nil
	}
	return opNeonLong
}

// opNeonLong has lanes of amt bits in rm and of twice that in the result. ra is 1
// if those of rn are like the latter. imm is as in opNeon3.
func opNeonLong(c *CPU, i *inst) {
	size, wide, u := i.amt, 2*i.amt, i.typ
	n := [2]uint64{c.D[i.rn&31], c.D[(i.rn+1)&31]}
	m := c.D[i.rm&31]
	if i.imm != 0 {
		m = c.scalar(i)
	}
	var r [2]uint64
	for at := uint8(0); at < 64; at += size {
		half, up := at/32, at%32*2
		var x int64
		if i.ra != 0 {
			x = extend(n[half]>>up&laneMask(wide), wide, u)
		} else {
			x = extend(n[0]>>at&laneMask(size), size, u)
		}
		y := extend(m>>at&laneMask(size), size, u)
		old := c.D[(i.rd+half)&31] >> up & laneMask(wide)
		var v uint64
		switch i.imm2 {
		case nADDL:
			v = uint64(x + y)
		case nSUBL:
			v = uint64(x - y)
		case nABDL:
			v = uint64(max(x-y, y-x))
		case nABAL:
			v = old + uint64(max(x-y, y-x))
		case nMULL:
			v = uint64(x * y)
		case nMLAL:
			v = old + uint64(x*y)
		case nMLSL:
			v = old - uint64(x*y)
		case nPMULL:
			v = polyMul(uint64(x)&0xff, uint64(y)&0xff)
		case nQDMULL, nQDMLAL, nQDMLSL:
			v = uint64(2 * x * y)
			if x == y && x == -1<<(size-1) {
				c.FPSCR |= fpscrQC
				v = laneMask(wide) >> 1
			}
			if i.imm2 != nQDMULL {
				v = c.saturating(i.imm2 == nQDMLSL, old, v&laneMask(wide), wide, 0)
			}
		}
		r[half] |= v & laneMask(wide) << up
	}
	c.D[i.rd&31], c.D[(i.rd+1)&31] = r[0], r[1]
	c.PC += uint64(i.n)
}

// opNeonHigh adds or subtracts Q registers and keeps the high half of each lane.
func opNeonHigh(c *CPU, i *inst) {
	size, wide := i.amt, 2*i.amt
	top := topBits(wide)
	var r uint64
	for k := range uint8(2) {
		v := c.D[(i.rn+k)&31]
		if i.imm2 == nADD {
			v = addLanes(v, c.D[(i.rm+k)&31], top)
		} else {
			v = subLanes(v, c.D[(i.rm+k)&31], top)
		}
		if i.typ != 0 { // rounds
			v = addLanes(v, fill(1<<(size-1), wide), top)
		}
		for at := uint8(0); at < 64; at += wide {
			r |= v >> (at + size) & laneMask(size) << (at/2 + 32*k)
		}
	}
	c.D[i.rd&31] = r
	c.PC += uint64(i.n)
}

func decodeNEONScalar(in *inst, raw uint32) handler {
	op, u := raw>>8&15, raw>>24&1
	vm := raw & 15
	switch in.amt {
	case 16:
		in.rm, in.imm = uint8(vm&7), (raw>>5&1<<1|vm>>3)+1
	case 32:
		in.rm, in.imm = uint8(vm), raw>>5&1+1
	default:
		return nil
	}
	in.ra = uint8(u) + 1 // for those that are not long
	switch op {
	case 0, 4, 8:
		in.imm2 = [3]uint32{nMLA, nMLS, nMUL}[op>>2]
	case 12, 13:
		in.imm2, in.typ = nQDMULH+op-12, 0
	case 1, 5, 9:
		if !in.even(in.rd | in.rn) {
			return nil
		}
		in.imm2 = [3]uint32{fMLA, fMLS, fMUL}[op>>2]
		return neonFP3(in)
	case 14, 15:
		in.imm2, in.typ = nQRDMLAH+op-14, 0
	case 2, 6, 10, 3, 7, 11:
		in.ra = 0
		in.imm2 = [3]uint32{nMLAL, nMLSL, nMULL}[op>>2]
		if op&1 != 0 {
			in.imm2 = [3]uint32{nQDMLAL, nQDMLSL, nQDMULL}[op>>2]
			if u != 0 {
				return nil
			}
		}
		if in.rd&1 != 0 {
			return nil
		}
		return opNeonLong
	default:
		return nil
	}
	if !in.even(in.rd | in.rn) {
		return nil
	}
	return opNeon3
}

// ---- two registers

func decodeNEONMisc(in *inst, raw uint32) handler {
	size := raw >> 18 & 3
	in.amt = 8 << size
	op := raw >> 7 & 15
	in.typ = 0
	narrows := raw>>16&3 == 2 && op >= 4
	if !narrows && !in.even(in.rd|in.rm) {
		return nil
	}
	switch raw >> 16 & 3 {
	case 0:
		if size == 3 {
			return nil
		}
		switch op {
		case 0, 1, 2:
			in.imm2, in.imm = nREV, 64>>op
			if op+size >= 3 {
				return nil
			}
		case 4, 5:
			in.imm2, in.typ = nPADDL, uint8(op&1)
		case 12, 13:
			in.imm2, in.typ = nPADAL, uint8(op&1)
		case 8:
			in.imm2 = nCLS
		case 9:
			in.imm2 = nCLZ
		case 10, 11:
			in.imm2 = nCNT + op - 10
			if size != 0 {
				return nil
			}
		case 14, 15:
			in.imm2 = nQABS + op - 14
		case 6, 7:
			in.imm2 = uint32(arm64.AESE) + (op-6)*2 + raw>>6&1
			if size != 0 || (in.rd|in.rm)&1 != 0 {
				return nil
			}
			return opCrypto
		default:
			return nil
		}
		return opNeon1
	case 1:
		if op == 5 && size == 2 && in.ra == 2 {
			in.imm2 = uint32(arm64.SHA1H)
			return opCrypto
		}
		if size == 3 || op&7 == 5 {
			return nil
		}
		if op&8 != 0 {
			if size == 0 {
				return nil
			}
			in.imm2 = [8]uint32{fCGT, fCGE, fCEQ, fCLE, fCLT, 0, fABS, fNEG}[op&7]
			return opNeonFP1
		}
		if op < 5 {
			in.imm2 = [5]uint32{nCGT, nCGE, nCEQ, nCLE, nCLT}[op]
			return opNeonCmp0
		}
		in.imm2 = nABS + op - 6
		return opNeon1
	case 2:
		return decodeNEONMix(in, raw, size, op)
	}
	if size != 2 && size != 1 || size == 1 && (op == 8 || op == 9) {
		return nil
	}
	if op < 8 {
		in.imm2, in.imm, in.typ = fTOINTM, uint32(roundings[op>>1]), uint8(op&1)
		return opNeonFP1
	}
	if op >= 12 {
		in.typ = uint8(op & 1)
		in.imm, in.imm2 = 0, fFROMINT+op>>1&1
		return opNeonFP1
	}
	in.imm2 = [4]uint32{fRECPEU, fRSQRTEU, fRECPE, fRSQRTE}[op&3]
	return opNeonFP1
}

// decodeNEONMix is what moves lanes around, or changes their size.
func decodeNEONMix(in *inst, raw, size, op uint32) handler {
	low := raw >> 6 & 1
	if size == 2 && op >= 7 || size == 1 && op >= 8 && op != 12 && op != 14 {
		if op == 7 { // SHA1SU1, SHA256SU0
			in.imm2 = uint32(arm64.SHA1SU1) + low
			if (in.rd|in.rm)&1 != 0 {
				return nil
			}
			return opCrypto
		}
		var ok bool
		in.imm2 = fRINT
		in.imm, ok = map[uint32]uint32{8: toNearest, 9: toNearest, 10: toAway, 11: toZero, 13: toMinusInf, 15: toPlusInf}[op]
		if in.typ = uint8(b2i(op == 9)); !ok || !in.even(in.rd|in.rm) {
			return nil
		}
		return opNeonFP1
	}
	switch op {
	case 0:
		in.imm2 = nSWP
		if size != 0 {
			return nil
		}
		return opNeonMix
	case 1, 2, 3:
		in.imm2 = nSWP + op
		if size == 3 || op != 1 && in.ra == 1 && size == 2 {
			return nil
		}
		return opNeonMix
	case 4, 5: // VMOVN, VQMOVUN; VQMOVN, signed and unsigned
		if size == 3 || in.rm&1 != 0 {
			return nil
		}
		in.imm, in.imm2 = 0, 0
		switch op<<1&2 | low {
		case 0:
			in.rn = 2
		case 1:
			in.rn = 1
		case 2:
			in.rn = 0
		case 3:
			in.typ, in.rn = 1, 1
		}
		return opNeonNarrow
	case 6: // VSHLL by the size
		if size == 3 || low != 0 || in.rd&1 != 0 {
			return nil
		}
		in.imm = uint32(in.amt)
		return opNeonWiden
	case 12:
		if size != 1 || in.rm&1 != 0 {
			return nil
		}
		in.typ = uint8(low) // to BF16
		return opNeonToHalf
	case 14:
		if size != 1 || low != 0 || in.rd&1 != 0 {
			return nil
		}
		return opNeonFromHalf
	}
	return nil
}

func opNeonCmp0(c *CPU, i *inst) {
	size, mask := i.amt, laneMask(i.amt)
	for k := range i.ra {
		m := c.D[(i.rm+k)&31]
		var r uint64
		for at := uint8(0); at < 64; at += size {
			r |= c.lane3(i.imm2, m>>at&mask, 0, 0, size, 0) & mask << at
		}
		c.D[(i.rd+k)&31] = r
	}
	c.PC += uint64(i.n)
}

func opNeon1(c *CPU, i *inst) {
	size, mask := i.amt, laneMask(i.amt)
	for k := range i.ra {
		d := &c.D[(i.rd+k)&31]
		m := c.D[(i.rm+k)&31]
		var r uint64
		switch i.imm2 {
		case nMVN:
			r = ^m
		case nREV:
			// Bytes from end to end, then back inside each lane and each group.
			r = bits.ReverseBytes64(m)
			switch size {
			case 16:
				r = r>>8&0x00ff00ff00ff00ff | r&0x00ff00ff00ff00ff<<8
			case 32:
				r = r>>24&0x000000ff000000ff | r>>8&0x0000ff000000ff00 | r&0x0000ff000000ff00<<8 | r&0x000000ff000000ff<<24
			}
			switch i.imm {
			case 32:
				r = r>>32 | r<<32
			case 16:
				r = r>>48 | r>>16&0xffff0000 | r&0xffff0000<<16 | r<<48
			}
		case nPADDL, nPADAL:
			for at := uint8(0); at < 64; at += 2 * size {
				v := uint64(extend(m>>at&mask, size, i.typ) + extend(m>>(at+size)&mask, size, i.typ))
				if i.imm2 == nPADAL {
					v += *d >> at
				}
				r |= v & laneMask(2*size) << at
			}
		default:
			for at := uint8(0); at < 64; at += size {
				a := m >> at & mask
				x := extend(a, size, 0)
				var v uint64
				switch i.imm2 {
				case nCLS:
					v = uint64(bits.LeadingZeros64(uint64(x^x>>63))) - 65 + uint64(size)
				case nCLZ:
					v = uint64(bits.LeadingZeros64(a)) - 64 + uint64(size)
				case nCNT:
					v = uint64(bits.OnesCount64(a))
				case nABS:
					v = uint64(max(x, -x))
				case nNEG:
					v = uint64(-x)
				case nQABS:
					v = c.clamp(max(x, -x), size, 0)
				case nQNEG:
					v = c.clamp(-x, size, 0)
				}
				r |= v & mask << at
			}
		}
		*d = r
	}
	c.PC += uint64(i.n)
}

// opNeonMix changes both of its registers.
func opNeonMix(c *CPU, i *inst) {
	n := int(i.ra)
	var a, b, x, y [2]uint64
	for k := range n {
		a[k], b[k] = c.D[(int(i.rd)+k)&31], c.D[(int(i.rm)+k)&31]
	}
	size, mask := int(i.amt), laneMask(i.amt)
	per := 64 / size
	get := func(v *[2]uint64, k int) uint64 { return v[k/per&1] >> (k % per * size) & mask }
	put := func(v *[2]uint64, k int, l uint64) { v[k/per&1] |= l << (k % per * size) }
	lanes := per * n
	switch i.imm2 {
	case nSWP:
		x, y = b, a
	case nTRN:
		for k := 0; k < lanes; k += 2 {
			put(&x, k, get(&a, k))
			put(&x, k+1, get(&b, k))
			put(&y, k, get(&a, k+1))
			put(&y, k+1, get(&b, k+1))
		}
	case nUZP:
		for k := range lanes / 2 {
			put(&x, k, get(&a, 2*k))
			put(&x, k+lanes/2, get(&b, 2*k))
			put(&y, k, get(&a, 2*k+1))
			put(&y, k+lanes/2, get(&b, 2*k+1))
		}
	case nZIP:
		for k := range lanes / 2 {
			put(&x, 2*k, get(&a, k))
			put(&x, 2*k+1, get(&b, k))
			put(&y, 2*k, get(&a, k+lanes/2))
			put(&y, 2*k+1, get(&b, k+lanes/2))
		}
	}
	for k := range n {
		c.D[(int(i.rd)+k)&31] = x[k]
		c.D[(int(i.rm)+k)&31] = y[k]
	}
	c.PC += uint64(i.n)
}

// opNeonExt takes bytes from the middle of rn and rm, one after the other.
func opNeonExt(c *CPU, i *inst) {
	n := int(i.ra)
	var v [5]uint64
	for k := range n {
		v[k], v[n+k] = c.D[(int(i.rn)+k)&31], c.D[(int(i.rm)+k)&31]
	}
	word, by := int(i.imm/8), i.imm%8*8
	for k := range n {
		c.D[(int(i.rd)+k)&31] = v[word+k]>>by | v[word+k+1]<<(64-by)
	}
	c.PC += uint64(i.n)
}

// opNeonTbl looks bytes up in imm+1 registers from rn.
func opNeonTbl(c *CPU, i *inst) {
	idx := c.D[i.rm&31]
	var r uint64
	for at := 0; at < 64; at += 8 {
		k := uint32(idx >> at & 0xff)
		if k < 8*(i.imm+1) {
			r |= c.D[(uint32(i.rn)+k/8)&31] >> (k % 8 * 8) & 0xff << at
		} else if i.typ != 0 {
			r |= c.D[i.rd&31] & (0xff << at)
		}
	}
	c.D[i.rd&31] = r
	c.PC += uint64(i.n)
}

func decodeNEONDup(in *inst, raw uint32) handler {
	sel := raw >> 16 & 15
	if sel&7 == 0 || !in.even(in.rd) {
		return nil
	}
	z := uint32(bits.TrailingZeros32(sel))
	in.amt = 8 << z
	in.imm = sel>>(z+1) + 1
	return opNeonDup
}

func opNeonDup(c *CPU, i *inst) {
	v := c.scalar(i)
	for k := range i.ra {
		c.D[(i.rd+k)&31] = v
	}
	c.PC += uint64(i.n)
}
