package arm32

import (
	"encoding/binary"
	"hash/crc32"

	"github.com/suelsilva/gonidbg/internal/arm64"
)

// What ARMv8 added to 32-bit code. Libraries of Android 7 and later are built with it
// when the device has it, and those of the system always are.

// ---- loads that acquire and stores that release. With one thread at a time they are
// like any other.

// decodeOrdered is for size bytes at rn, without an offset.
func decodeOrdered(in *inst, load bool, size uint8) handler {
	in.imm = 0
	at := 0
	if !load {
		at = 1
	}
	switch size {
	case 1:
		return [2]handler{opLdrb, opStrb}[at]
	case 2:
		return [2]handler{opLdrh, opStrh}[at]
	case 4:
		return [2]handler{opLdr, opStr}[at]
	}
	return nil
}

// ---- checksums

var crcTables = [2]*crc32.Table{crc32.IEEETable, crc32.MakeTable(crc32.Castagnoli)}

// opCRC32 takes amt bytes of rm into the checksum in rn. typ says which polynomial.
func opCRC32(c *CPU, i *inst) {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], c.R[i.rm])
	c.R[i.rd] = ^crc32.Update(^c.R[i.rn], crcTables[i.typ&1], b[:i.amt])
	c.PC += uint64(i.n)
}

func opHLT(c *CPU, _ *inst) { c.raise(arm64.ExcpHLT) }

// ---- VFP

// roundings are those of VRINTA, VRINTN, VRINTP, VRINTM and the conversions like them,
// by their two bits.
var roundings = [4]uint8{toAway, toNearest, toPlusInf, toMinusInf}

// decodeVFPv8 takes the instructions without a condition: 1111 1110 on top.
func decodeVFPv8(in *inst, raw uint32) handler {
	if raw&0xc00 != 0x800 || raw&0x300 == 0 {
		return decodeNEONNewer(in, raw)
	}
	if raw&0x10 != 0 {
		return nil
	}
	if raw&0x00bf0f40 == 0x00b00a40 { // VMOVX, VINS
		in.rd, in.rm, in.imm = sReg(raw, 12, 22), sReg(raw, 0, 5), raw>>7&1
		return opHalfHigh
	}
	in.vfpOperands(raw)
	op := raw >> 6 & 1
	if raw&(1<<23) == 0 {
		in.imm2, in.typ = vSEL, [4]uint8{0, 6, 10, 12}[raw>>20&3] // EQ, VS, GE, GT
		if op != 0 {
			return nil
		}
		return opVFP
	}
	switch raw >> 18 & 15 {
	case 0, 1, 2, 3:
		in.imm2 = vMAXNM + op
	case 14:
		in.imm2, in.amt, in.typ = vRINT, roundings[raw>>16&3], 0
		if raw>>6&3 != 1 {
			return nil
		}
	case 15:
		in.imm2, in.amt, in.typ = vCVTM, roundings[raw>>16&3], uint8(raw>>7&1^1)
		in.rd = sReg(raw, 12, 22)
		if op == 0 {
			return nil
		}
	default:
		return nil
	}
	return opVFP
}

// Of vRINT, in typ.
const (
	rintAsFPSCR = 1 << iota // instead of amt
	rintExact               // VRINTX: it is an exception if that changes the number
)

// roundInt rounds to an integer that is kept as a number.
func (p *fpu) roundInt(v uint64, mode uint32, exact bool, f format) uint64 {
	x := p.unpack(v, f)
	switch x.kind {
	case isNaN, isSNaN:
		return p.nan(f, x)
	case isZero:
		return signed(x.neg, 0, f)
	case isInf:
		return v
	}
	if x.exp >= -int(63-f.frac) { // no bits below the point
		return v
	}
	q := fpu{}
	m := q.toInt(v&^f.sign(), 0, 64, true, awayFrom(mode, x.neg), f)
	if exact {
		p.exc |= q.exc & excIX
	}
	if m == 0 {
		return signed(x.neg, 0, f)
	}
	return q.normalize(x.neg, 0, m, 0, f)
}

// awayFrom is the rounding for the magnitude of a number.
func awayFrom(mode uint32, neg bool) uint32 {
	if neg {
		switch mode {
		case toPlusInf:
			return toZero
		case toMinusInf:
			return toPlusInf
		}
	} else if mode == toMinusInf {
		return toZero
	}
	return mode
}

// extremeNum is maxNum and minNum: a quiet NaN gives way to a number.
func (p *fpu) extremeNum(a, b uint64, largest bool, f format) uint64 {
	x, y := p.unpack(a, f), p.unpack(b, f)
	if x.kind != isSNaN && y.kind != isSNaN && (x.kind == isNaN) != (y.kind == isNaN) {
		if x.kind == isNaN {
			x = y
		}
		if x.kind == isZero {
			return x.raw & f.sign() // flushed
		}
		return x.raw
	}
	return p.extreme(a, b, largest, f)
}

// ---- NEON

// opCrypto works on Q registers.
func opCrypto(c *CPU, i *inst) {
	q := func(r uint8) arm64.Vec { return arm64.Vec{c.D[r&30], c.D[r&30|1]} }
	n, m := q(i.rn), q(i.rm)
	op := arm64.CryptoOp(i.imm2)
	if op > arm64.SHA256SU1 { // of two registers, d and m
		n = m
	}
	v := arm64.Crypto(op, q(i.rd), n, m)
	c.D[i.rd&30], c.D[i.rd&30|1] = v[0], v[1]
	c.PC += uint64(i.n)
}

func opPolyMul64(c *CPU, i *inst) {
	v := arm64.PolyMul64(c.D[i.rn&31], c.D[i.rm&31])
	c.D[i.rd&30], c.D[i.rd&30|1] = v[0], v[1]
	c.PC += uint64(i.n)
}
