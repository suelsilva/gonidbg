package arm32

import "math/bits"

// decodeThumb16 decodes a 16-bit instruction. Inside an IT block most of those
// that compute leave the flags alone.
func decodeThumb16(in *inst, raw, pc uint32, inIT bool) (h handler, readsPC bool) {
	s := !inIT
	low := func(at uint32) uint8 { return uint8(raw >> at & 7) }
	in.rd, in.rn, in.rm = low(0), low(3), low(6)
	switch raw >> 11 {
	case 0, 1, 2: // shift by an immediate
		in.rm = low(3)
		in.setShift(raw>>11, raw>>6&31)
		return decodeALU(in, aluMOV, s, 0), false
	case 3:
		op := uint32(aluADD)
		if raw&(1<<9) != 0 {
			op = aluSUB
		}
		if raw&(1<<10) != 0 {
			in.imm = raw >> 6 & 7
			return decodeALU(in, op, s, aluImm), false
		}
		return decodeALU(in, op, s, 0), false
	case 4, 5, 6, 7:
		in.rd, in.rn, in.imm = low(8), low(8), raw&0xff
		op := [4]uint32{aluMOV, aluCMP, aluADD, aluSUB}[raw>>11&3]
		return decodeALU(in, op, s, aluImm), false
	case 8:
		if raw&(1<<10) != 0 {
			return decodeThumbHi(in, raw)
		}
		in.rn, in.rm = low(0), low(3)
		switch op := raw >> 6 & 15; op {
		case 2, 3, 4, 7: // LSL, LSR, ASR, ROR
			in.typ = [8]uint8{2: shLSL, 3: shLSR, 4: shASR, 7: shROR}[op]
			in.rm, in.ra = low(0), low(3)
			return decodeALU(in, aluMOV, s, aluByReg), false
		case 9: // RSB #0
			in.rn = low(3)
			return decodeALU(in, aluRSB, s, aluImm), false
		case 13:
			in.imm2, in.ra, in.amt = mMUL, rZero, uint8(b2i(s))
			return opMedia, false
		default:
			return decodeALU(in, [16]uint32{0: aluAND, 1: aluEOR, 5: aluADC, 6: aluSBC, 8: aluTST, 10: aluCMP, 11: aluCMN, 12: aluORR, 14: aluBIC, 15: aluMVN}[op], s, 0), false
		}
	case 9: // LDR literal
		in.rd, in.rn, in.imm = low(8), rZero, (pc+4)&^3+raw&0xff*4
		return decodeMem(in, memWord), false
	case 10, 11:
		how := [8]uint32{memStore | memWord, memStore | memHalf, memStore | memByte, memSByte, memWord, memHalf, memByte, memSHalf}[raw>>9&7]
		return decodeMem(in, how|memReg), false
	case 12, 13:
		in.imm = raw >> 6 & 31 * 4
		return decodeMem(in, loadBit(raw)|memWord), false
	case 14, 15:
		in.imm = raw >> 6 & 31
		return decodeMem(in, loadBit(raw)|memByte), false
	case 16, 17:
		in.imm = raw >> 6 & 31 * 2
		return decodeMem(in, loadBit(raw)|memHalf), false
	case 18, 19:
		in.rd, in.rn, in.imm = low(8), rSP, raw&0xff*4
		return decodeMem(in, loadBit(raw)|memWord), false
	case 20: // ADR
		in.rd, in.imm = low(8), (pc+4)&^3+raw&0xff*4
		return opMovI, false
	case 21:
		in.rd, in.rn, in.imm = low(8), rSP, raw&0xff*4
		return opAddI, false
	case 22, 23:
		return decodeThumbMisc(in, raw, pc, inIT), false
	case 24, 25:
		rn, list, load := low(8), raw&0xff, raw&(1<<11) != 0
		in.rn = rn
		return decodeMulti(in, list, load, true, false, !load || list>>rn&1 == 0)
	case 26, 27:
		cond := raw >> 8 & 15
		if cond == 15 {
			return opSVC, false
		}
		if cond == 14 || inIT {
			return nil, false // UDF, or not allowed there
		}
		in.cond, in.imm = uint8(cond), pc+4+uint32(int32(int8(raw)))*2
		return opBcond, false
	default: // 28: B
		in.imm = pc + 4 + uint32(int32(raw<<21)>>20)
		return opB, false
	}
}

func loadBit(raw uint32) uint32 {
	if raw&(1<<11) != 0 {
		return 0
	}
	return memStore
}

// decodeThumbHi is what reaches R8 to R15.
func decodeThumbHi(in *inst, raw uint32) (handler, bool) {
	rd, rm := uint8(raw&7|raw>>4&8), uint8(raw>>3&15)
	in.rd, in.rn, in.rm = rd, rd, rm
	readsPC := rm == rPC
	switch raw >> 8 & 3 {
	case 0:
		return decodeALU(in, aluADD, false, 0), readsPC || rd == rPC
	case 1:
		return decodeALU(in, aluCMP, true, 0), readsPC || rd == rPC
	case 2:
		return decodeALU(in, aluMOV, false, 0), readsPC
	}
	if raw&7 != 0 {
		return nil, false
	}
	if raw&0x80 != 0 {
		return opBLXreg, false
	}
	return opBX, readsPC
}

func decodeThumbMisc(in *inst, raw, pc uint32, inIT bool) handler {
	switch op := raw >> 8 & 15; op {
	case 0: // ADD and SUB of SP
		in.rd, in.rn, in.imm = rSP, rSP, raw&0x7f*4
		if raw&0x80 != 0 {
			return opSubI
		}
		return opAddI
	case 1, 3, 9, 11:
		if inIT {
			return nil
		}
		in.rn, in.imm2 = uint8(raw&7), raw>>11&1
		in.imm = pc + 4 + raw>>3&0x1f*2 + raw>>9&1<<6
		return opCBZ
	case 2:
		in.rm, in.rn = uint8(raw>>3&7), rZero
		in.imm2 = [4]uint32{mSXTH, mSXTB, mUXTH, mUXTB}[raw>>6&3]
		return opMedia
	case 4, 5:
		in.rn = rSP
		h, _ := decodeMulti(in, raw&0xff|raw&0x100<<6, false, false, true, true)
		return h
	case 12, 13:
		in.rn = rSP
		h, _ := decodeMulti(in, raw&0xff|raw&0x100<<7, true, true, false, true)
		return h
	case 6:
		if raw == 0xb650 || raw&0xffe8 == 0xb660 { // SETEND LE, CPS
			return opNop
		}
	case 10:
		in.rm = uint8(raw >> 3 & 7)
		switch raw >> 6 & 3 {
		case 0:
			in.imm2 = mREV
		case 1:
			in.imm2 = mREV16
		case 3:
			in.imm2 = mREVSH
		default:
			return opHLT
		}
		return opMedia
	case 14:
		return opBKPT
	case 15:
		if raw&15 == 0 {
			return opNop // and the hints
		}
		if inIT {
			return nil
		}
		in.imm = raw & 0xff
		return opIT
	}
	return nil
}

// expandImm is ThumbExpandImm. rotated says that bit 31 of the result is a carry.
func expandImm(raw uint32) (v uint32, rotated bool) {
	b := raw & 0xff
	how := raw>>15&0x800 | raw>>4&0x700 | raw&0x80 // i, imm3 and the top of imm8, as in imm12
	switch how >> 8 {
	case 0:
		return b, false
	case 1:
		return b | b<<16, false
	case 2:
		return b<<8 | b<<24, false
	case 3:
		return b * 0x01010101, false
	}
	return bits.RotateLeft32(b|0x80, -int(how>>7)), true
}

// decodeThumb32 decodes a 32-bit instruction, the first halfword on top.
func decodeThumb32(in *inst, raw, pc uint32) (h handler, readsPC bool) {
	in.rd, in.rn, in.rm, in.ra = uint8(raw>>8&15), uint8(raw>>16&15), uint8(raw&15), uint8(raw>>12&15)
	switch raw >> 27 & 3 {
	case 1:
		switch {
		case raw&(1<<26) != 0:
			return decodeThumbCoproc(in, raw, pc)
		case raw&(1<<25) != 0:
			return decodeThumbShifted(in, raw), false
		case raw&(1<<22) != 0:
			return decodeThumbDual(in, raw, pc)
		}
		return decodeThumbMulti(in, raw), false
	case 2:
		if raw&0x8000 != 0 {
			return decodeThumbBranch(in, raw, pc), false
		}
		if raw&(1<<25) == 0 {
			return decodeThumbModImm(in, raw), false
		}
		return decodeThumbPlainImm(in, raw, pc), false
	}
	switch {
	case raw&(1<<26) != 0:
		return decodeThumbCoproc(in, raw, pc)
	case raw&(1<<25) == 0:
		if raw&0x01100000 == 0x01000000 { // NEON's loads and stores, as in ARM
			return decodeNEON(in, 0xf4000000|raw&0x00ffffff), false
		}
		return decodeThumbMem(in, raw, pc)
	case raw&(1<<24) == 0:
		return decodeThumbReg(in, raw), false
	case raw&(1<<23) == 0:
		return decodeThumbMul(in, raw), false
	}
	return decodeThumbLong(in, raw), false
}

func decodeThumbCoproc(in *inst, raw, pc uint32) (handler, bool) {
	if raw&0x03000000 == 0x03000000 { // NEON: ARM has the U bit elsewhere
		return decodeNEON(in, 0xf2000000|raw>>28&1<<24|raw&0x00ffffff), false
	}
	if raw&(1<<28) != 0 {
		if raw>>24 == 0xfe {
			return decodeVFPv8(in, raw), false
		}
		return decodeNEONNewer(in, raw), false
	}
	return decodeCoproc(in, raw, (pc+4)&^3)
}

func decodeThumbMulti(in *inst, raw uint32) handler {
	op, load, wback := raw>>23&3, raw&(1<<20) != 0, raw&(1<<21) != 0
	list := raw & 0xffff
	if op == 0 || op == 3 || in.rn == rPC || !load && list>>rPC != 0 {
		return nil
	}
	h, _ := decodeMulti(in, list, load, op == 1, op == 2, wback)
	return h
}

func decodeThumbDual(in *inst, raw, pc uint32) (handler, bool) {
	rt, rt2 := in.ra, in.rd
	if raw&(1<<24) != 0 || raw&(1<<21) != 0 { // LDRD, STRD
		in.rd, in.ra = rt, rt2
		in.imm = raw & 0xff * 4
		if raw&(1<<23) == 0 {
			in.imm = -in.imm
		}
		how := uint32(memDual)
		if raw&(1<<20) == 0 {
			how |= memStore
		}
		if raw&(1<<21) != 0 {
			how |= memWback
		}
		if raw&(1<<24) == 0 {
			how |= memPost
		}
		if in.rn == rPC {
			if how&^memKind != 0 {
				return nil, false
			}
			in.rn = rZero
			in.imm += (pc + 4) &^ 3
		}
		return decodeMem(in, how), false
	}
	load := raw&(1<<20) != 0
	if raw&(1<<23) == 0 { // LDREX, STREX
		in.imm, in.amt = raw&0xff*4, 4
		in.rd, in.rm, in.ra = rt, rt2, rZero
		if load {
			return opLdrex, false
		}
		return opStrex, false
	}
	switch op := raw >> 4 & 15; {
	case op <= 1 && load:
		in.imm = op
		return opTableBranch, in.rn == rPC
	case op == 8, op == 9, op == 10:
		in.rd = rt
		return decodeOrdered(in, load, 1<<(op&3)), false
	case op == 4, op == 5, op == 7, op >= 12: // the last ones acquire or release
		in.amt = uint8(1 << (op & 3))
		in.rd = rt // and the status in rm
		if op&3 == 3 {
			in.ra = rt2
		} else {
			in.ra = rZero
		}
		if load {
			return opLdrex, false
		}
		return opStrex, false
	}
	return nil, false
}

// thumbALU maps the operations of Thumb-2 to ARM's.
func thumbALU(in *inst, op uint32, s bool, kind uint32) handler {
	kinds := [16]uint32{0: aluAND, 1: aluBIC, 2: aluORR, 3: aluORN, 4: aluEOR, 8: aluADD, 10: aluADC, 11: aluSBC, 13: aluSUB, 14: aluRSB}
	alu := kinds[op]
	if alu == aluAND && op != 0 {
		return nil
	}
	if in.rn == rPC {
		switch alu {
		case aluORR:
			alu = aluMOV
		case aluORN:
			alu = aluMVN
		default:
			return nil
		}
	}
	if in.rd == rPC {
		if !s {
			return nil
		}
		switch alu {
		case aluAND:
			alu = aluTST
		case aluEOR:
			alu = aluTEQ
		case aluADD:
			alu = aluCMN
		case aluSUB:
			alu = aluCMP
		default:
			return nil
		}
	}
	return decodeALU(in, alu, s, kind)
}

func decodeThumbShifted(in *inst, raw uint32) handler {
	op := raw >> 21 & 15
	typ := raw >> 4 & 3
	in.setShift(typ, raw>>10&0x1c|raw>>6&3)
	if op == 6 {
		if raw&(1<<20|1<<4) != 0 {
			return nil
		}
		in.imm2 = mPKHBT
		if typ == shASR {
			in.imm2 = mPKHTB
		}
		return opMedia
	}
	return thumbALU(in, op, raw&(1<<20) != 0, 0)
}

func decodeThumbModImm(in *inst, raw uint32) handler {
	v, rotated := expandImm(raw)
	in.imm = v
	op, s := raw>>21&15, raw&(1<<20) != 0
	kind := uint32(aluImm)
	if rotated && s && op <= 4 {
		kind = aluImmC
	}
	return thumbALU(in, op, s, kind)
}

func decodeThumbPlainImm(in *inst, raw, pc uint32) handler {
	imm12 := raw>>15&0x800 | raw>>4&0x700 | raw&0xff
	imm5 := raw>>10&0x1c | raw>>6&3
	switch raw >> 20 & 0x1f {
	case 0, 10:
		in.imm = imm12
		sub := raw&(1<<23) != 0
		if in.rn == rPC { // ADR
			in.imm = (pc+4)&^3 + imm12
			if sub {
				in.imm = (pc+4)&^3 - imm12
			}
			return opMovI
		}
		if sub {
			return opSubI
		}
		return opAddI
	case 4:
		in.imm = raw>>4&0xf000 | imm12
		return opMovI
	case 12:
		in.imm = raw>>4&0xf000 | imm12
		return opMovt
	case 16, 18, 24, 26:
		signed := raw&(1<<23) == 0
		in.rm = in.rn
		in.imm = raw & 31
		if signed {
			in.imm++
		}
		if raw&(1<<21) != 0 && imm5 == 0 {
			if in.imm > 16 {
				return nil
			}
			in.imm2 = mUSAT16
			if signed {
				in.imm2 = mSSAT16
			}
			return opMedia
		}
		in.imm2 = mUSAT
		if signed {
			in.imm2 = mSSAT
		}
		in.setShift(raw>>20&2, imm5)
		return opMedia
	case 20, 28:
		in.imm2, in.imm, in.amt = mSBFX, imm5, uint8(raw&31+1)
		if raw&(1<<23) != 0 {
			in.imm2 = mUBFX
		}
		if imm5+uint32(in.amt) > 32 {
			return nil
		}
		return opMedia
	case 22:
		if raw&31 < imm5 {
			return nil
		}
		in.imm2, in.imm, in.amt = mBFI, imm5, uint8(raw&31-imm5+1)
		if in.rn == rPC {
			in.rn = rZero
		}
		return opMedia
	}
	return nil
}

func decodeThumbBranch(in *inst, raw, pc uint32) handler {
	s := raw >> 26 & 1
	if raw&0x5000 != 0 { // B, BL and BLX, with 25 bits of offset
		i1, i2 := raw>>13&1^s^1, raw>>11&1^s^1
		off := s<<24 | i1<<23 | i2<<22 | raw>>4&0x3ff000 | raw&0x7ff<<1
		in.imm = pc + 4 + uint32(int32(off<<7)>>7)
		switch raw >> 12 & 5 {
		case 1:
			return opB
		case 5:
			return opBL
		}
		if raw&1 != 0 {
			return nil
		}
		in.imm &^= 3
		return opBLXimm
	}
	if raw>>23&7 != 7 {
		in.cond = uint8(raw >> 22 & 15)
		off := s<<20 | raw>>11&1<<19 | raw>>13&1<<18 | raw>>4&0x3f000 | raw&0x7ff<<1
		in.imm = pc + 4 + uint32(int32(off<<11)>>11)
		return opBcond
	}
	if raw&0x2000 != 0 {
		return nil
	}
	switch raw >> 20 & 0x7f {
	case 0x38: // MSR
		if raw&0x20 != 0 {
			return nil
		}
		in.imm2 = raw >> 10 & 3
		return opMSR
	case 0x3a: // the hints
		if raw&0x700 != 0 { // CPS
			return nil
		}
		return opNop
	case 0x3b:
		switch raw >> 4 & 15 {
		case 2:
			return opClrex
		case 4, 5, 6:
			return opNop
		case 7: // SB
			if raw == 0xf3bf8f70 {
				return opNop
			}
		}
	case 0x3c: // BXJ
		in.rm = in.rn
		return opBX
	case 0x3e:
		if raw&0x20 != 0 {
			return nil
		}
		return opMRS
	}
	return nil
}

func decodeThumbMem(in *inst, raw, pc uint32) (handler, bool) {
	size, load, signed := raw>>21&3, raw&(1<<20) != 0, raw&(1<<24) != 0
	rt := in.ra
	in.rd = rt
	if size == 3 || !load && in.rn == rPC || signed && (size == 2 || !load) {
		return nil, false
	}
	how := [3]uint32{memByte, memHalf, memWord}[size]
	if signed {
		how = [2]uint32{memSByte, memSHalf}[size]
	}
	if !load {
		how |= memStore
	}
	hint := load && rt == rPC && size != 2 // PLD, PLI
	switch {
	case in.rn == rPC:
		in.rn = rZero
		in.imm = (pc+4)&^3 + raw&0xfff
		if raw&(1<<23) == 0 {
			in.imm = (pc+4)&^3 - raw&0xfff
		}
	case raw&(1<<23) != 0:
		in.imm = raw & 0xfff
	case raw&0x800 != 0:
		in.imm = raw & 0xff
		if raw&0x200 == 0 {
			in.imm = -in.imm
		}
		switch raw >> 8 & 7 {
		case 0, 2:
			return nil, false
		case 4, 6: // plain, and the unprivileged ones
		case 1, 3:
			how |= memPost | memWback
			hint = false
		default:
			how |= memWback
			hint = false
		}
	case raw&0x7c0 == 0:
		how |= memReg
		in.amt = uint8(raw >> 4 & 3)
	default:
		return nil, false
	}
	if hint {
		return opNop, false
	}
	return decodeMem(in, how), false
}

func decodeThumbReg(in *inst, raw uint32) handler {
	if raw&0xf000 != 0xf000 {
		return nil
	}
	op1, op2 := raw>>20&15, raw>>4&15
	switch {
	case op1 < 8 && op2 == 0:
		in.typ, in.rm, in.ra = uint8(op1>>1), in.rn, in.rm
		return decodeALU(in, aluMOV, op1&1 != 0, aluByReg)
	case op1 < 6 && op2 >= 8:
		in.imm2 = [6]uint32{mSXTH, mUXTH, mSXTB16, mUXTB16, mSXTB, mUXTB}[op1]
		in.amt = uint8(raw >> 4 & 3 * 8)
		if in.rn == rPC {
			in.rn = rZero
		}
		return opMedia
	case op1 >= 8 && op2 < 8:
		ops := [8]uint8{parADD8, parADD16, parASX, 0xff, parSUB8, parSUB16, parSAX, 0xff}
		in.typ, in.amt = uint8(op2+1), ops[op1&7]
		if in.amt == 0xff || op2&3 == 3 {
			return nil
		}
		in.imm2 = mPAR
		return opMedia
	case op1&^1 == 12 && op2 >= 8 && op2 < 11:
		in.amt, in.typ = 1<<(op2&3), uint8(op1&1)
		return opCRC32
	case op1 >= 8 && op1 < 12 && op2 < 12:
		in.ra = rZero
		switch op := op1&3<<2 | op2&3; op {
		case 0, 1, 2, 3:
			in.imm2 = [4]uint32{mQADD, mQDADD, mQSUB, mQDSUB}[op]
		case 4, 5, 6, 7:
			in.imm2 = [4]uint32{mREV, mREV16, mRBIT, mREVSH}[op&3]
		case 8:
			in.imm2 = mSEL
		case 12:
			in.imm2 = mCLZ
		default:
			return nil
		}
		return opMedia
	}
	return nil
}

func decodeThumbMul(in *inst, raw uint32) handler {
	op1, op2 := raw>>20&7, raw>>4&15
	alone := in.ra == rPC // nothing to add
	if alone {
		in.ra = rZero
	}
	if op2 > 3 || op1 != 1 && op2 > 1 || op1 == 7 && op2 != 0 {
		return nil
	}
	switch op1 {
	case 0:
		in.imm2 = mMUL + op2
		if op2 == 1 && alone {
			return nil
		}
	case 1:
		in.imm2 = mSMLAxy
		if alone {
			in.imm2 = mSMULxy
		}
		in.typ = uint8(op2>>1 | op2&1<<1)
	case 2, 4:
		in.imm2 = mSMLAD
		if alone {
			in.imm2 = mSMUAD
		}
		in.typ = uint8(op2 | op1>>1&2)
	case 3:
		in.imm2 = mSMLAWy
		if alone {
			in.imm2 = mSMULWy
		}
		in.typ = uint8(op2 << 1)
	case 5, 6:
		in.imm2 = mSMMLA
		in.typ = uint8(op2 | op1&2)
		if op1 == 6 && alone {
			return nil
		}
	case 7:
		in.imm2 = mUSADA8
	}
	return opMedia
}

func decodeThumbLong(in *inst, raw uint32) handler {
	op1, op2 := raw>>20&7, raw>>4&15
	switch {
	case op1 == 1 && op2 == 15 && in.ra == rPC:
		in.imm2 = mSDIV
		return opMedia
	case op1 == 3 && op2 == 15 && in.ra == rPC:
		in.imm2 = mUDIV
		return opMedia
	}
	in.rd, in.ra = in.ra, in.rd // RdLo, RdHi
	switch {
	case op2 == 0 && op1&1 == 0:
		in.imm2 = [4]uint32{mSMULL, mUMULL, mSMLAL, mUMLAL}[op1>>1]
	case op1 == 6 && op2 == 6:
		in.imm2 = mUMAAL
	case op1 == 4 && op2>>2 == 2:
		in.imm2 = mSMLALxy
		in.typ = uint8(op2>>1&1 | op2&1<<1)
	case (op1 == 4 || op1 == 5) && op2>>1 == 6:
		in.imm2 = mSMLALD
		in.typ = uint8(op2&1 | op1&1<<1)
	default:
		return nil
	}
	return opMedia
}
