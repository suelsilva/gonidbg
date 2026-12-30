package arm32

import "math/bits"

// decodeARM fills in the operands of an ARM instruction and returns its handler,
// or nil if it is undefined. readsPC says that it uses PC as a register.
func decodeARM(in *inst, raw, pc uint32) (h handler, readsPC bool) {
	in.rd, in.rn, in.rm, in.ra = uint8(raw>>12&15), uint8(raw>>16&15), uint8(raw&15), uint8(raw>>8&15)
	if raw>>28 == 15 {
		return decodeUncond(in, raw, pc), false
	}
	switch raw >> 25 & 7 {
	case 0:
		if raw&0x90 == 0x90 {
			if raw&0x60 != 0 {
				return decodeExtraMem(in, raw, pc)
			}
			return decodeMulSync(in, raw), false
		}
		if raw&0x01900000 == 0x01000000 {
			return decodeMisc(in, raw)
		}
		return decodeDP(in, raw)
	case 1:
		if raw&0x01900000 == 0x01000000 {
			return decodeMovwMSR(in, raw), false
		}
		return decodeDP(in, raw)
	case 2:
		return decodeLdrStr(in, raw, pc)
	case 3:
		if raw&0x10 != 0 {
			return decodeMedia(in, raw), false
		}
		return decodeLdrStr(in, raw, pc)
	case 4:
		if raw&(1<<22) != 0 || in.rn == rPC { // the user registers, or an exception return
			return nil, false
		}
		return decodeMulti(in, raw&0xffff, raw&(1<<20) != 0, raw&(1<<23) != 0, raw&(1<<24) != 0, raw&(1<<21) != 0)
	case 5:
		in.imm = pc + 8 + uint32(int32(raw<<8)>>6)
		if raw&(1<<24) != 0 {
			return opBL, false
		}
		if raw>>28 != 14 {
			in.cond = uint8(raw >> 28)
			return opBcond, false
		}
		return opB, false
	}
	if raw&0x0f000000 == 0x0f000000 {
		return opSVC, false
	}
	return decodeCoproc(in, raw, pc+8)
}

func decodeUncond(in *inst, raw, pc uint32) handler {
	switch {
	case raw&0x0e000000 == 0x0a000000: // BLX to Thumb code
		in.imm = pc + 8 + uint32(int32(raw<<8)>>6) + raw>>23&2 | 1
		return opBLXimm
	case raw&0x0f30f000 == 0x0510f000 && in.rn != rPC, raw&0x0f70f000 == 0x0550f000, raw&0x0f70f000 == 0x0450f000, // PLD, PLDW, PLI
		raw&0x0f30f010 == 0x0710f000, raw&0x0f70f010 == 0x0650f000:
		return opNop
	case raw == 0xf57ff01f:
		return opClrex
	case raw&^0xf == 0xf57ff040, raw&^0xf == 0xf57ff050, raw&^0xf == 0xf57ff060, raw == 0xf57ff070: // DSB, DMB, ISB, SB
		return opNop
	case raw == 0xf1010000, raw&0xfff1fe20 == 0xf1000000: // SETEND LE; CPS, which a program cannot
		return opNop
	}
	if raw>>24 == 0xfe {
		return decodeVFPv8(in, raw)
	}
	if raw>>25 == 0x7e {
		return decodeNEONNewer(in, raw)
	}
	return decodeNEON(in, raw)
}

func decodeDP(in *inst, raw uint32) (handler, bool) {
	op, s := raw>>21&15, raw&(1<<20) != 0
	kind := uint32(0)
	readsPC := false
	switch {
	case raw&(1<<25) != 0:
		by := raw >> 8 & 15 * 2
		in.imm = bits.RotateLeft32(raw&0xff, -int(by))
		kind = aluImm
		if by != 0 && s && (op <= aluEOR || op == aluTST || op == aluTEQ || op >= aluORR) {
			kind = aluImmC
		}
	case raw&0x10 != 0:
		in.typ = uint8(raw >> 5 & 3)
		kind = aluByReg
		readsPC = in.rm == rPC
	default:
		in.setShift(raw>>5&3, raw>>7&31)
		readsPC = in.rm == rPC
	}
	if op != aluMOV && op != aluMVN {
		readsPC = readsPC || in.rn == rPC
	}
	if s && in.rd == rPC && (op < aluTST || op > aluCMN) {
		return nil, false // returns from an exception
	}
	if in.rd == rPC && kind == aluByReg && (op < aluTST || op > aluCMN) {
		return nil, false
	}
	return decodeALU(in, op, s, kind), readsPC
}

// The mode bits of CPSR are not a program's to change: MSR leaves them alone.
func decodeMovwMSR(in *inst, raw uint32) handler {
	switch raw >> 20 & 0x1f {
	case 0x10:
		in.imm = raw>>4&0xf000 | raw&0xfff
		return opMovI
	case 0x14:
		in.imm = raw>>4&0xf000 | raw&0xfff
		return opMovt
	case 0x12:
		if raw>>16&15 == 0 { // NOP, YIELD, WFE, WFI, SEV, DBG and those to come
			return opNop
		}
		in.imm = bits.RotateLeft32(raw&0xff, -int(raw>>8&15*2))
		in.imm2 = raw >> 18 & 3
		in.rn = rZero
		return opMSR
	}
	return nil
}

func decodeMisc(in *inst, raw uint32) (handler, bool) {
	op := raw >> 21 & 3
	if raw&0x80 != 0 { // halfword multiplies: rd is at 16, ra at 12
		in.rd, in.rn, in.rm, in.ra = uint8(raw>>16&15), uint8(raw&15), uint8(raw>>8&15), uint8(raw>>12&15)
		in.typ = uint8(raw >> 5 & 3)
		switch op {
		case 0:
			in.imm2 = mSMLAxy
		case 1:
			in.imm2 = mSMLAWy
			if raw&0x20 != 0 {
				in.imm2, in.ra = mSMULWy, rZero
			}
		case 2:
			in.imm2 = mSMLALxy
			in.rd, in.ra = in.ra, in.rd
		default:
			in.imm2, in.ra = mSMULxy, rZero
		}
		return opMedia, false
	}
	switch raw >> 4 & 7 {
	case 0:
		if raw&0x200 != 0 || op&2 != 0 { // banked registers, SPSR
			return nil, false
		}
		if op == 0 {
			return opMRS, false
		}
		in.rn, in.imm2 = in.rm, raw>>18&3
		return opMSR, false
	case 1:
		if op == 1 {
			return opBX, in.rm == rPC
		}
		if op == 3 {
			in.imm2, in.rn, in.ra = mCLZ, rZero, rZero
			return opMedia, false
		}
	case 2:
		if op == 1 { // BXJ, without Jazelle
			return opBX, false
		}
	case 3:
		if op == 1 {
			return opBLXreg, false
		}
	case 4:
		if raw>>28 == 14 && op != 3 {
			in.amt, in.typ = 1<<op, uint8(raw>>9&1)
			return opCRC32, false
		}
	case 5:
		in.imm2 = mQADD + op
		return opMedia, false
	case 7:
		if op == 1 {
			return opBKPT, false
		}
		if op == 0 && raw>>28 == 14 {
			return opHLT, false
		}
	}
	return nil, false
}

func decodeMulSync(in *inst, raw uint32) handler {
	if raw&(1<<24) == 0 {
		in.rd, in.rn, in.rm, in.ra = uint8(raw>>16&15), uint8(raw&15), uint8(raw>>8&15), uint8(raw>>12&15)
		in.amt = uint8(raw >> 20 & 1)
		switch op := raw >> 21 & 7; op {
		case 0:
			in.imm2, in.ra = mMUL, rZero
		case 1:
			in.imm2 = mMUL
		case 3:
			in.imm2 = mMLS
		case 2:
			in.imm2 = mUMAAL
		default:
			in.imm2 = mUMULL + op - 4
		}
		if op := raw >> 21 & 7; (op == 2 || op == 3) && in.amt != 0 {
			return nil
		}
		if raw>>21&7 == 2 || raw>>23&1 != 0 {
			in.rd, in.ra = in.ra, in.rd // RdLo, RdHi
		}
		return opMedia
	}
	op := raw >> 20 & 15
	if raw&(1<<23) != 0 {
		switch raw >> 8 & 15 {
		case 15, 14: // the latter acquires or releases
		case 12:
			load := op&1 != 0
			if !load {
				if in.rd != rPC {
					return nil
				}
				in.rd = in.rm
			}
			return decodeOrdered(in, load, [4]uint8{4, 8, 1, 2}[op>>1&3])
		default:
			return nil
		}
	}
	switch op {
	case 0, 4: // SWP, SWPB
		in.amt = uint8(4 >> (op >> 1))
		if raw&0xf00 != 0 {
			return nil
		}
		return opSwp
	case 1, 2, 3, 5, 6, 7:
		return nil
	}
	in.amt = [4]uint8{4, 8, 1, 2}[op>>1&3]
	in.ra = rZero
	if op&1 != 0 {
		if in.amt == 8 {
			in.ra = in.rd + 1
		}
		return opLdrex
	}
	in.rm, in.rd = in.rd, in.rm // the status goes to rm
	if in.amt == 8 {
		in.ra = in.rd + 1
	}
	return opStrex
}

// decodeAddr fills in the offset of a load or store from its P, U and W bits, and
// returns the flags for imm2 and whether rn, as PC, is read.
func decodeAddr(in *inst, raw, off, pc uint32, reg bool) (how uint32, readsPC bool) {
	in.imm = off
	if reg {
		how |= memReg
	}
	if raw&(1<<23) == 0 {
		in.imm = -off
		if reg {
			how |= memSub
		}
	}
	switch {
	case raw&(1<<24) == 0:
		how |= memPost | memWback
	case raw&(1<<21) != 0:
		how |= memWback
	case in.rn == rPC && !reg:
		in.rn = rZero
		in.imm += pc + 8
	}
	return how, in.rn == rPC
}

func decodeLdrStr(in *inst, raw, pc uint32) (handler, bool) {
	reg := raw&(1<<25) != 0
	how, readsPC := decodeAddr(in, raw, raw&0xfff, pc, reg)
	if reg {
		in.setShift(raw>>5&3, raw>>7&31)
		if in.rm == rPC {
			return nil, false
		}
	}
	if raw&(1<<22) != 0 {
		how |= memByte
	}
	if raw&(1<<20) == 0 {
		how |= memStore
		readsPC = readsPC || in.rd == rPC
	} else if in.rd == rPC && how&memByte != 0 {
		return nil, false
	}
	return decodeMem(in, how), readsPC
}

func decodeExtraMem(in *inst, raw, pc uint32) (handler, bool) {
	reg := raw&(1<<22) == 0
	how, readsPC := decodeAddr(in, raw, raw>>4&0xf0|raw&15, pc, reg)
	load := raw&(1<<20) != 0
	switch op := raw >> 5 & 3; {
	case load:
		how |= [4]uint32{0, memHalf, memSByte, memSHalf}[op]
	case op == 1:
		how |= memHalf | memStore
	default: // LDRD, STRD
		if in.rd&1 != 0 || raw&(1<<24) == 0 && raw&(1<<21) != 0 {
			return nil, false
		}
		in.ra = in.rd + 1
		how |= memDual
		if op == 3 {
			how |= memStore
		}
	}
	return decodeMem(in, how), readsPC || in.rd == rPC
}

func decodeMedia(in *inst, raw uint32) handler {
	op1, op2 := raw>>20&0x1f, raw>>5&7
	n, d := in.rn, in.rd
	in.ra = rZero
	switch {
	case op1 < 8:
		in.typ, in.amt = uint8(op1), uint8(op2)
		if op1&3 == 0 || op2 == 5 || op2 == 6 {
			return nil
		}
		in.imm2 = mPAR
	case op1 < 16:
		switch {
		case op1 == 8 && op2&1 == 0:
			in.imm2 = mPKHBT
			if op2&2 != 0 {
				in.imm2 = mPKHTB
			}
			in.setShift(op2&2, raw>>7&31)
		case op1&2 != 0 && op2&1 == 0:
			in.imm2, in.imm = mSSAT, raw>>16&31+1
			if op1&4 != 0 {
				in.imm2, in.imm = mUSAT, raw>>16&31
			}
			in.setShift(op2&2, raw>>7&31)
		case op2 == 3:
			kind := [8]uint32{mSXTB16, 0, mSXTB, mSXTH, mUXTB16, 0, mUXTB, mUXTH}[op1&7]
			if kind == 0 {
				return nil
			}
			in.imm2, in.amt = kind, uint8(raw>>10&3*8)
			if n == rPC {
				in.rn = rZero
			}
		case op1 == 8 && op2 == 5:
			in.imm2 = mSEL
		case op1 == 10 && op2 == 1:
			in.imm2, in.imm = mSSAT16, raw>>16&15+1
		case op1 == 14 && op2 == 1:
			in.imm2, in.imm = mUSAT16, raw>>16&15
		case op1 == 11 && op2 == 1:
			in.imm2 = mREV
		case op1 == 11 && op2 == 5:
			in.imm2 = mREV16
		case op1 == 15 && op2 == 1:
			in.imm2 = mRBIT
		case op1 == 15 && op2 == 5:
			in.imm2 = mREVSH
		default:
			return nil
		}
	case op1 < 24:
		// rd is at 16, ra at 12
		in.rd, in.rn, in.rm, in.ra = n, uint8(raw&15), uint8(raw>>8&15), d
		in.typ = uint8(op2 & 3)
		switch {
		case op1 == 16 && op2 < 4:
			in.imm2 = mSMLAD
			if d == 15 {
				in.imm2, in.ra = mSMUAD, rZero
			}
		case op1 == 17 && op2 == 0 && d == 15:
			in.imm2 = mSDIV
		case op1 == 19 && op2 == 0 && d == 15:
			in.imm2 = mUDIV
		case op1 == 20 && op2 < 4:
			in.imm2 = mSMLALD
			in.rd, in.ra = d, n
		case op1 == 21 && (op2 < 2 || op2 > 5):
			in.imm2 = mSMMLA
			if d == 15 {
				if op2 > 5 {
					return nil
				}
				in.ra = rZero
			}
		default:
			return nil
		}
	case op1 == 24 && op2 == 0:
		in.rd, in.rn, in.rm, in.ra = n, uint8(raw&15), uint8(raw>>8&15), d
		in.imm2 = mUSADA8
		if d == 15 {
			in.ra = rZero
		}
	case op1 >= 26 && op2&3 == 2 && op1 < 28, op1 >= 30 && op2&3 == 2:
		in.imm2, in.imm, in.amt = mSBFX, raw>>7&31, uint8(raw>>16&31+1)
		in.rn = in.rm
		if op1 >= 30 {
			in.imm2 = mUBFX
		}
		if in.imm+uint32(in.amt) > 32 {
			return nil
		}
	case (op1 == 28 || op1 == 29) && op2&3 == 0:
		lsb, msb := raw>>7&31, raw>>16&31
		if msb < lsb {
			return nil
		}
		in.imm2, in.imm, in.amt = mBFI, lsb, uint8(msb-lsb+1)
		in.rn = in.rm
		if in.rm == rPC {
			in.rn = rZero
		}
	default:
		return nil
	}
	return opMedia
}

// decodeCoproc is the VFP and the few CP15 registers a program can use. Thumb has
// the same encodings, with 14 for a condition. pc is as read, and aligned.
func decodeCoproc(in *inst, raw, pc uint32) (handler, bool) {
	switch raw >> 8 & 15 {
	case 9, 10, 11:
		return decodeVFP(in, raw, pc)
	case 15:
		in.rd = uint8(raw >> 12 & 15)
		if in.rd == rPC {
			return nil, false
		}
		switch raw & 0x0fff0fff {
		case 0x0e1d0f70: // MRC p15, 0, rd, c13, c0, 3
			return opReadTP, false
		case 0x0e1d0f50:
			in.imm = 1
			return opReadTP, false
		case 0x0e0d0f50:
			return opWriteTP, false
		case 0x0e070f95, 0x0e070f9a, 0x0e070fba: // the barriers of ARMv6
			return opNop, false
		}
		if raw&0x0ff00fff == 0x0c500f1e { // MRRC p15, 1, rd, rn, c14: CNTVCT
			in.rn = uint8(raw >> 16 & 15)
			return opReadCounter, false
		}
	}
	return nil, false
}
