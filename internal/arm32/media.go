package arm32

import "math/bits"

// Multiplies and the "media" instructions: everything on general registers that
// is not in alu.go. imm2 says which; the names are ARM's.
const (
	mMUL = iota // rd = ra + rn*rm. S in amt
	mMLS
	mUMAAL // rd low, ra high, for this and the next ones
	mUMULL
	mUMLAL
	mSMULL
	mSMLAL
	mSDIV
	mUDIV

	mSMULxy  // typ: 1 the top half of rn, 2 of rm
	mSMLAxy  // rd = ra + ...
	mSMLALxy // rd, ra
	mSMULWy
	mSMLAWy
	mSMLAD // typ: 1 swaps the halves of rm, 2 subtracts
	mSMUAD
	mSMLALD
	mSMMLA // typ: 1 rounds, 2 subtracts; ra may be rZero
	mUSADA8

	mQADD // rd = rm op rn
	mQSUB
	mQDADD
	mQDSUB
	mPAR // typ: the kind; amt: the operation
	mSEL
	mPKHBT
	mPKHTB
	mSSAT // imm: bits
	mUSAT
	mSSAT16
	mUSAT16
	mSXTB // rm rotated by amt, plus rn, which may be rZero
	mSXTH
	mSXTB16
	mUXTB
	mUXTH
	mUXTB16
	mSBFX // imm: lsb; amt: width
	mUBFX
	mBFI // rn may be rZero
	mCLZ
	mRBIT
	mREV
	mREV16
	mREVSH
)

// The kinds and operations of mPAR.
const (
	parS = iota + 1
	parQ
	parSH
	parU = iota + 2
	parUQ
	parUH
)

const (
	parADD16 = iota
	parASX
	parSAX
	parSUB16
	parADD8
	parSUB8 = 7
)

func ror(v uint32, by uint8) uint32 { return bits.RotateLeft32(v, -int(by)) }

func halfOf(v uint32, top bool) int64 {
	if top {
		return int64(int32(v) >> 16)
	}
	return int64(int16(v))
}

func (c *CPU) saturate(v int64, lo, hi int64) uint32 {
	if v < lo {
		c.Q = flagQ
		return uint32(lo)
	}
	if v > hi {
		c.Q = flagQ
		return uint32(hi)
	}
	return uint32(v)
}

const (
	minInt32 = -1 << 31
	maxInt32 = 1<<31 - 1
)

// long writes a 64-bit result to rd and ra.
func (c *CPU) long(i *inst, v uint64) {
	c.R[i.rd], c.R[i.ra] = uint32(v), uint32(v>>32)
}

func opMedia(c *CPU, i *inst) {
	n, m, a := c.R[i.rn], c.R[i.rm], c.R[i.ra]
	acc := uint64(a)<<32 | uint64(c.R[i.rd])
	r := uint32(0)
	switch i.imm2 {
	case mMUL:
		r = a + n*m
		if i.amt != 0 {
			c.logic(r)
		}
	case mMLS:
		r = a - n*m
	case mUMAAL:
		c.long(i, uint64(n)*uint64(m)+uint64(a)+uint64(c.R[i.rd]))
		c.PC += uint64(i.n)
		return
	case mUMULL, mUMLAL, mSMULL, mSMLAL:
		v := uint64(n) * uint64(m)
		if i.imm2 >= mSMULL {
			v = uint64(int64(int32(n)) * int64(int32(m)))
		}
		if i.imm2 == mUMLAL || i.imm2 == mSMLAL {
			v += acc
		}
		c.long(i, v)
		if i.amt != 0 {
			c.NZCV &= flagC | flagV
			if v == 0 {
				c.NZCV |= flagZ
			}
			c.NZCV |= uint32(v>>32) & flagN
		}
		c.PC += uint64(i.n)
		return
	case mSDIV:
		if m != 0 {
			r = uint32(int64(int32(n)) / int64(int32(m)))
		}
	case mUDIV:
		if m != 0 {
			r = n / m
		}

	case mSMULxy:
		r = uint32(halfOf(n, i.typ&1 != 0) * halfOf(m, i.typ&2 != 0))
	case mSMLAxy:
		r = c.accumulate(halfOf(n, i.typ&1 != 0)*halfOf(m, i.typ&2 != 0), a)
	case mSMLALxy:
		c.long(i, acc+uint64(halfOf(n, i.typ&1 != 0)*halfOf(m, i.typ&2 != 0)))
		c.PC += uint64(i.n)
		return
	case mSMULWy:
		r = uint32(int64(int32(n)) * halfOf(m, i.typ&2 != 0) >> 16)
	case mSMLAWy:
		r = c.accumulate(int64(int32(n))*halfOf(m, i.typ&2 != 0)>>16, a)
	case mSMLAD, mSMUAD, mSMLALD:
		if i.typ&1 != 0 {
			m = ror(m, 16)
		}
		v := halfOf(n, false) * halfOf(m, false)
		if hi := halfOf(n, true) * halfOf(m, true); i.typ&2 != 0 {
			v -= hi
		} else {
			v += hi
		}
		switch i.imm2 {
		case mSMLAD:
			r = c.accumulate(v, a)
		case mSMUAD:
			r = c.accumulate(v, 0)
		default:
			c.long(i, acc+uint64(v))
			c.PC += uint64(i.n)
			return
		}
	case mSMMLA:
		v := int64(int32(n)) * int64(int32(m))
		if i.typ&2 != 0 {
			v = -v
		}
		v += int64(a) << 32
		if i.typ&1 != 0 {
			v += 1 << 31
		}
		r = uint32(v >> 32)
	case mUSADA8:
		r = a
		for s := 0; s < 32; s += 8 {
			d := int32(n>>s&0xff) - int32(m>>s&0xff)
			r += uint32(max(d, -d))
		}

	case mQADD, mQSUB, mQDADD, mQDSUB:
		b := int64(int32(n))
		if i.imm2 >= mQDADD {
			b = int64(int32(c.saturate(2*b, minInt32, maxInt32)))
		}
		if i.imm2 == mQSUB || i.imm2 == mQDSUB {
			b = -b
		}
		r = c.saturate(int64(int32(m))+b, minInt32, maxInt32)
	case mPAR:
		r = c.parallel(i.typ, i.amt, n, m)
	case mSEL:
		for k := range 4 {
			from := m
			if c.GE>>(16+k)&1 != 0 {
				from = n
			}
			r |= from & (0xff << (8 * k))
		}
	case mPKHBT:
		r = n&0xffff | c.shifted(i)&0xffff0000
	case mPKHTB:
		r = n&0xffff0000 | c.shifted(i)&0xffff
	case mSSAT:
		r = c.saturate(int64(int32(c.shifted(i))), -1<<(i.imm-1), 1<<(i.imm-1)-1)
	case mUSAT:
		r = c.saturate(int64(int32(c.shifted(i))), 0, 1<<i.imm-1)
	case mSSAT16:
		r = c.saturate(halfOf(m, false), -1<<(i.imm-1), 1<<(i.imm-1)-1)&0xffff | c.saturate(halfOf(m, true), -1<<(i.imm-1), 1<<(i.imm-1)-1)<<16
	case mUSAT16:
		r = c.saturate(halfOf(m, false), 0, 1<<i.imm-1) | c.saturate(halfOf(m, true), 0, 1<<i.imm-1)<<16
	case mSXTB:
		r = n + uint32(int8(ror(m, i.amt)))
	case mSXTH:
		r = n + uint32(int16(ror(m, i.amt)))
	case mUXTB:
		r = n + ror(m, i.amt)&0xff
	case mUXTH:
		r = n + ror(m, i.amt)&0xffff
	case mSXTB16:
		v := ror(m, i.amt)
		r = (n+uint32(int8(v)))&0xffff | (n>>16+uint32(int8(v>>16)))<<16
	case mUXTB16:
		v := ror(m, i.amt)
		r = (n+v&0xff)&0xffff | (n>>16+v>>16&0xff)<<16
	case mSBFX:
		r = uint32(int32(n<<(32-uint32(i.amt)-i.imm)) >> (32 - i.amt))
	case mUBFX:
		r = n << (32 - uint32(i.amt) - i.imm) >> (32 - i.amt)
	case mBFI:
		mask := uint32(1<<i.amt-1) << i.imm
		r = c.R[i.rd]&^mask | n<<i.imm&mask
	case mCLZ:
		r = uint32(bits.LeadingZeros32(m))
	case mRBIT:
		r = bits.Reverse32(m)
	case mREV:
		r = bits.ReverseBytes32(m)
	case mREV16:
		r = ror(bits.ReverseBytes32(m), 16)
	case mREVSH:
		r = uint32(int16(bits.ReverseBytes16(uint16(m))))
	}
	c.R[i.rd] = r
	c.PC += uint64(i.n)
}

// accumulate adds a register to a product. Overflow sets Q, but wraps.
func (c *CPU) accumulate(v int64, a uint32) uint32 {
	v += int64(int32(a))
	if v != int64(int32(v)) {
		c.Q = flagQ
	}
	return uint32(v)
}

// parallel is the family of additions and subtractions on two or four lanes.
func (c *CPU) parallel(kind, op uint8, n, m uint32) uint32 {
	width := 16
	if op == parADD8 || op == parSUB8 {
		width = 8
	}
	mask := uint32(1)<<width - 1
	var r, ge uint32
	for k := range 32 / width {
		at := k * width
		mat, add := at, op == parADD16 || op == parADD8
		if op == parASX || op == parSAX { // the halves of m change places
			mat = 16 - at
			add = (k == 1) == (op == parASX)
		}
		x, y := int32(n>>at&mask), int32(m>>mat&mask)
		if kind < parU {
			x, y = x<<(32-width)>>(32-width), y<<(32-width)>>(32-width)
		}
		v := x + y
		if !add {
			v = x - y
		}
		switch kind {
		case parS, parU:
			if kind == parU && add && v > int32(mask) || (kind == parS || !add) && v >= 0 {
				ge |= (1<<(width/8) - 1) << (at / 8)
			}
		case parSH, parUH:
			v >>= 1
		case parQ:
			v = min(max(v, -1<<(width-1)), 1<<(width-1)-1)
		case parUQ:
			v = min(max(v, 0), int32(mask))
		}
		r |= uint32(v) & mask << at
	}
	if kind == parS || kind == parU {
		c.GE = ge << 16
	}
	return r
}
