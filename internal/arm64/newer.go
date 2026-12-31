package arm64

import (
	"encoding/binary"
	"math"
	"math/bits"
)

// The instructions that came after the first ARMv8. A CPU has those its Features say,
// and to one without them they are undefined, as on a real one.

// decodeNewer decodes one of them, and says what the CPU must have for it to exist. If
// raw is not one, in.fn is nil.
func (c *CPU) decodeNewer(in *inst, raw uint32) Features {
	switch raw >> 25 & 0xf {
	case 0b0100, 0b0110, 0b1100, 0b1110:
		return decodeNewerLdSt(in, raw)
	case 0b0101, 0b1101:
		return decodeNewerDPReg(in, raw)
	case 0b0111, 0b1111:
		return decodeNewerSIMD(in, raw)
	case 0b1010, 0b1011:
		return c.decodeNewerSys(in, raw)
	}
	return 0
}

// ---- memory ----------------------------------------------------------------

func decodeNewerLdSt(in *inst, raw uint32) Features {
	size := raw >> 30
	in.rn, in.rm, in.rd = xsp(raw>>5), xr(raw>>16), xw(raw)
	in.sz = uint8(1 << size)
	switch {
	case raw&0x3fa07c00 == 0x08a07c00: // CAS: Rs is both the value to compare and the old one
		in.rd, in.ra = xr(raw), xw(raw>>16)
		in.fn = opCas
		return HasATOMICS
	case raw&0xbfa07c00 == 0x08207c00: // CASP
		if raw>>16&1 != 0 || raw&1 != 0 {
			return 0
		}
		in.rd, in.sz = uint8(raw&31), 4<<(raw>>30&1)
		in.rm = uint8(raw >> 16 & 31)
		in.fn = opCasp
		return HasATOMICS
	case raw&0x3ffffc00 == 0x38bfc000: // LDAPR
		in.cond, in.sh = modeOff, extZero
		in.fn = opLoadAcquire
		return HasLRCPC
	case raw&0x3f208c00 == 0x38200000: // LDADD and the rest
		in.sh = uint8(raw >> 12 & 7)
		in.fn = opLdAtomic
		return HasATOMICS
	case raw&0x3f20fc00 == 0x38208000:
		in.fn = opSwp
		return HasATOMICS
	case raw&0x3f200c00 == 0x19000000: // LDAPUR, STLUR
		opc := raw >> 22 & 3
		bytes, ext, load, prfm, ok := ldstKind(size, opc, false)
		if !ok || prfm {
			return 0
		}
		in.sz, in.sh, in.cond = uint8(bytes), ext, modeOff
		in.imm = sext(uint64(raw>>12&0x1ff), 9)
		in.fn = opLoadAcquire
		if !load {
			in.rd, in.fn = xr(raw), opStoreRelease
		}
		return HasILRCPC
	case raw&0xff200400 == 0xf8200400: // LDRAA, LDRAB
		in.imm = sext(uint64(raw>>22&1<<9|raw>>12&0x1ff), 10) << 3
		in.sh = uint8(pacDA + raw>>23&1)
		in.cond = uint8(raw >> 11 & 1)
		in.fn = opLdra
		return HasPACA
	}
	return 0
}

func opCas(c *CPU, i *inst) {
	addr := c.R[i.rn]
	c.aligned(addr, int(i.sz))
	old := c.Mem.ReadN(addr, int(i.sz))
	if old == c.R[i.rm]&mask(uint(i.sz)*8) {
		c.Mem.WriteN(addr, int(i.sz), c.R[i.rd])
	}
	c.R[i.ra] = old
	c.PC += 4
}

func opCasp(c *CPU, i *inst) {
	addr, n := c.R[i.rn], int(i.sz)
	m := mask(uint(n) * 8)
	c.aligned(addr, 2*n)
	c.Mem.guestPage(MemRead, addr, 2*n, 0)
	lo, hi := c.Mem.ReadN(addr, n), c.Mem.ReadN(addr+uint64(n), n)
	if lo == c.R[i.rm]&m && hi == c.R[i.rm+1]&m { // R[31] is XZR
		c.Mem.CheckWrite(addr, 2*n)
		c.Mem.WriteN(addr, n, c.R[i.rd])
		c.Mem.WriteN(addr+uint64(n), n, c.R[i.rd+1])
	}
	c.R[i.rm], c.R[xw(uint32(i.rm)+1)] = lo, hi
	c.PC += 4
}

func opSwp(c *CPU, i *inst) {
	addr := c.R[i.rn]
	c.aligned(addr, int(i.sz))
	old := c.Mem.ReadN(addr, int(i.sz))
	c.Mem.WriteN(addr, int(i.sz), c.R[i.rm])
	c.R[i.rd] = old
	c.PC += 4
}

func opLdAtomic(c *CPU, i *inst) {
	addr := c.R[i.rn]
	n := uint(i.sz) * 8
	c.aligned(addr, int(i.sz))
	old := c.Mem.ReadN(addr, int(i.sz))
	s := c.R[i.rm]
	v := old
	switch i.sh {
	case 0:
		v = old + s
	case 1:
		v = old &^ s
	case 2:
		v = old ^ s
	case 3:
		v = old | s
	case 4: // LDSMAX
		if int64(sext(old, n)) < int64(sext(s, n)) {
			v = s
		}
	case 5: // LDSMIN
		if int64(sext(old, n)) > int64(sext(s, n)) {
			v = s
		}
	case 6: // LDUMAX
		if old < s&mask(n) {
			v = s
		}
	default: // LDUMIN
		if old > s&mask(n) {
			v = s
		}
	}
	c.Mem.WriteN(addr, int(i.sz), v)
	c.R[i.rd] = old
	c.PC += 4
}

// ---- data processing (register), flags -------------------------------------

func decodeNewerDPReg(in *inst, raw uint32) Features {
	in.rd, in.rn, in.rm = xw(raw), xr(raw>>5), xr(raw>>16)
	switch {
	case raw&0xffe07c10 == 0xba000400: // RMIF
		in.amt, in.sh = uint8(raw>>15&63), uint8(raw&15)
		in.fn = opRmif
		return HasFLAGM
	case raw&0xffffbc1f == 0x3a00080d: // SETF8, SETF16
		in.sz = uint8(8 << (raw >> 14 & 1))
		in.fn = opSetf
		return HasFLAGM
	case raw&0xffe0fc00 == 0x9ac03000: // PACGA
		in.rm = xsp(raw >> 16)
		in.fn = opPacga
		return HasPACG
	case raw&0xffff0000 == 0xdac10000:
		op := raw >> 10 & 63
		in.rn, in.ra = xsp(raw>>5), xr(raw) // the pointer is the destination
		in.sh = uint8(op & 3)
		switch {
		case op < 16: // PACIA..PACDB, AUTIA..AUTDB, and from 8 on with a zero for modifier
			if op >= 8 {
				if raw>>5&31 != 31 {
					return 0
				}
				in.rn = rZR
			}
			in.fn = opPac
			if op&4 != 0 {
				in.fn = opAut
			}
			return HasPACA
		case op < 18 && raw>>5&31 == 31: // XPACI, XPACD
			in.fn = opXpac
			return HasPACA
		}
	}
	return 0
}

func (c *CPU) setFlags(n, z, carry, v bool) {
	c.NZCV = 0
	for _, f := range [...]struct {
		on  bool
		bit uint32
	}{{n, flagN}, {z, flagZ}, {carry, flagC}, {v, flagV}} {
		if f.on {
			c.NZCV |= f.bit
		}
	}
}

func opRmif(c *CPU, i *inst) {
	m := uint32(i.sh)
	c.NZCV = c.NZCV&^(m<<28) | uint32(bits.RotateLeft64(c.R[i.rn], -int(i.amt)))&m<<28
	c.PC += 4
}

func opSetf(c *CPU, i *inst) {
	v, n := c.R[i.rn], uint(i.sz)
	c.setFlags(v>>(n-1)&1 != 0, v&mask(n) == 0, c.NZCV&flagC != 0, (v>>n^v>>(n-1))&1 != 0)
	c.PC += 4
}

func opCfinv(c *CPU, _ *inst) { c.NZCV ^= flagC; c.PC += 4 }

// opXaflag and opAxflag change between Arm's way of telling how two floating-point
// numbers compare and another one.
func opXaflag(c *CPU, _ *inst) {
	z, carry := c.NZCV&flagZ != 0, c.NZCV&flagC != 0
	c.setFlags(!carry && !z, z && carry, carry || z, !carry && z)
	c.PC += 4
}

func opAxflag(c *CPU, _ *inst) {
	z, carry, v := c.NZCV&flagZ != 0, c.NZCV&flagC != 0, c.NZCV&flagV != 0
	c.setFlags(false, z || v, carry && !v, false)
	c.PC += 4
}

// ---- branches and system ---------------------------------------------------

var (
	regDIT  = sysreg(3, 3, 4, 2, 5)
	regSSBS = sysreg(3, 3, 4, 2, 6)

	regRNDR     = sysreg(3, 3, 2, 4, 0)
	regRNDRRS   = sysreg(3, 3, 2, 4, 1)
	regCNTPCTSS = sysreg(3, 3, 14, 0, 5)
	regCNTVCTSS = sysreg(3, 3, 14, 0, 6)
)

func (c *CPU) decodeNewerSys(in *inst, raw uint32) Features {
	switch {
	case raw&0xff9ff800 == 0xd61f0800: // BRAAZ, BLRAAZ, RETAA and those with B
		link, ret := raw>>21&3 == 1, raw>>21&3 == 2
		in.rn, in.rm, in.sh = xr(raw>>5), rZR, uint8(pacIA+raw>>10&1)
		if raw&31 != 31 || raw>>21&3 == 3 {
			return 0
		}
		if ret {
			if raw>>5&31 != 31 {
				return 0
			}
			in.rn, in.rm, in.imm = rLR, rSP, 1 // a return may land anywhere
		}
		in.fn = opBra
		if link {
			in.fn = opBlra
		}
		return HasPACA
	case raw&0xffdff800 == 0xd71f0800: // BRAA, BLRAA
		in.rn, in.rm, in.sh = xr(raw>>5), xsp(raw), uint8(pacIA+raw>>10&1)
		in.fn = opBra
		if raw>>21&1 == 1 {
			in.fn = opBlra
		}
		return HasPACA
	case raw&0xfffff01f == 0xd503201f: // hints
		op := raw >> 5 & 127
		in.rd, in.ra = 17, 17
		switch op {
		case 7: // XPACLRI
			in.rd, in.ra = rLR, rLR
			in.fn = opXpac
			return HasPACA
		case 8, 10, 12, 14: // PACIA1716 and the others: X17, with X16
			in.rn = 16
		case 24, 26, 28, 30: // PACIAZ
			in.rd, in.ra, in.rn = rLR, rLR, rZR
		case 25, 27, 29, 31: // PACIASP
			in.rd, in.ra, in.rn = rLR, rLR, rSP
		default:
			return 0
		}
		in.sh = uint8(pacIA + op>>1&1)
		in.fn = opPac
		if op&4 != 0 {
			in.fn = opAut
		}
		return HasPACA
	case raw&0xffffffc0 == 0xd5031000: // WFET and WFIT: an event may always come
		in.fn = opNop
		return HasWFXT
	case raw == 0xd500401f:
		in.fn = opCfinv
		return HasFLAGM
	case raw == 0xd500403f:
		in.fn = opXaflag
		return HasFLAGM2
	case raw == 0xd500405f:
		in.fn = opAxflag
		return HasFLAGM2
	case raw&0xfffff0ff == 0xd503405f, raw&0xfffff0ff == 0xd503403f: // MSR DIT, #imm and SSBS
		in.rn, in.imm2 = rZR, uint64(raw>>8&1)
		if raw>>5&7 == 2 {
			in.imm = uint64(regDIT)
			in.fn = opMsrState
			return HasDIT
		}
		in.imm = uint64(regSSBS)
		in.fn = opMsrState
		return HasSSBS
	case raw&0xffc00000 == 0xd5000000 && raw>>19&3 == 3:
		reg := sysreg(3, raw>>16&7, raw>>12&15, raw>>8&15, raw>>5&7)
		read := raw>>21&1 == 1
		in.imm, in.rd = uint64(reg), xw(raw)
		switch reg {
		case regDIT, regSSBS:
			in.rn = xr(raw)
			in.fn = opMsrState
			if read {
				in.fn = opMrsState
			}
			if reg == regDIT {
				return HasDIT
			}
			return HasSSBS
		case regRNDR, regRNDRRS:
			if read {
				in.fn = opRndr
				return HasRNG
			}
			return 0
		case regCNTPCTSS, regCNTVCTSS: // the counter, which here is always in order
			if read {
				in.imm = uint64(regCNTVCT)
				in.fn = opMrs
				return HasECV
			}
			return 0
		}
		if v, ok := c.idRegister(reg); ok && read {
			in.imm2 = v
			in.fn = opMovImm2
			return HasCPUID
		}
	}
	return 0
}

// opRndr gives 8 random bytes and clears the flags. With no source of them it fails as
// the architecture has it: zero, and Z.
func opRndr(c *CPU, i *inst) {
	v, flags := uint64(0), uint32(1<<30)
	if c.Random != nil {
		var b [8]byte
		c.Random(b[:])
		v, flags = binary.LittleEndian.Uint64(b[:]), 0
	}
	c.R[i.rd], c.NZCV = v, flags
	c.PC += 4
}

// The bits of the state that DIT and SSBS are read in. Neither changes what a program
// computes.
func (c *CPU) stateBit(reg uint32) (*bool, uint) {
	if reg == regDIT {
		return &c.dit, 24
	}
	return &c.noSSBS, 12
}

func opMrsState(c *CPU, i *inst) {
	p, at := c.stateBit(uint32(i.imm))
	c.R[i.rd] = 0
	if *p == (uint32(i.imm) == regDIT) {
		c.R[i.rd] = 1 << at
	}
	c.PC += 4
}

func opMsrState(c *CPU, i *inst) {
	p, at := c.stateBit(uint32(i.imm))
	on := (c.R[i.rn]>>at|i.imm2)&1 != 0
	*p = on == (uint32(i.imm) == regDIT)
	c.PC += 4
}

// ---- pointer authentication ------------------------------------------------

// The keys. PACGA has one of its own.
const (
	pacIA = iota
	pacIB
	pacDA
	pacDB
	pacGA
)

// A pointer has its signature in the bits that addresses do not use: 39 bits is what
// Android's kernel gives a process, bit 55 says which half of memory it is, and the top
// byte belongs to the program.
const pacBits = (1<<55 - 1) &^ (1<<39 - 1)

// pacOf is the signature. A real processor has another function, with keys that the
// kernel draws for each process: no program can know what to expect of it.
func pacOf(ptr, modifier uint64, key uint8) uint64 {
	h := uint64(key)*0x9e3779b97f4a7c15 + 0xa0761d6478bd642f
	for _, v := range [...]uint64{ptr, modifier} {
		h ^= v
		h = (h ^ h>>30) * 0xbf58476d1ce4e5b9
		h = (h ^ h>>27) * 0x94d049bb133111eb
		h ^= h >> 31
	}
	return h
}

// StripPAC takes the signature of a pointer, if there is one, without checking it.
func StripPAC(p uint64) uint64 {
	if p>>55&1 != 0 {
		return p | pacBits
	}
	return p &^ pacBits
}

func opPac(c *CPU, i *inst) {
	p := c.R[i.ra]
	c.R[i.rd] = p ^ pacOf(StripPAC(p), c.R[i.rn], i.sh)&pacBits
	c.PC += 4
}

// authenticate takes the signature of a pointer. If it is not the right one, the
// instruction is a fault, as on the processors that have FEAT_FPAC.
func (c *CPU) authenticate(p, modifier uint64, key uint8) uint64 {
	plain := StripPAC(p)
	if p^pacOf(plain, modifier, key)&pacBits != plain {
		opUndef(c, nil)
	}
	return plain
}

func opAut(c *CPU, i *inst) {
	c.R[i.rd] = c.authenticate(c.R[i.ra], c.R[i.rn], i.sh)
	c.PC += 4
}

func opXpac(c *CPU, i *inst) { c.R[i.rd] = StripPAC(c.R[i.ra]); c.PC += 4 }

func opPacga(c *CPU, i *inst) {
	c.R[i.rd] = pacOf(c.R[i.rn], c.R[i.rm], pacGA) &^ 0xffffffff
	c.PC += 4
}

func opBra(c *CPU, i *inst) {
	to := c.authenticate(c.R[i.rn], c.R[i.rm], i.sh)
	if c.Mem.hasGuarded && i.imm == 0 {
		c.land(to, c.jump(i.rn))
	}
	c.PC = to
}

func opBlra(c *CPU, i *inst) {
	to := c.authenticate(c.R[i.rn], c.R[i.rm], i.sh)
	c.R[rLR] = c.PC + 4
	if c.Mem.hasGuarded {
		c.land(to, byCall)
	}
	c.PC = to
}

func opLdra(c *CPU, i *inst) {
	addr := c.authenticate(c.R[i.rn], 0, i.sh) + i.imm
	v := c.Mem.ReadN(addr, 8)
	if i.cond != 0 {
		c.R[i.rn] = addr
	}
	c.R[i.rd] = v
	c.PC += 4
}

// ---- conversions -----------------------------------------------------------

// opFjcvtzs converts as JavaScript does: modulo 2^32, with Z telling whether the
// integer is the number itself.
func opFjcvtzs(c *CPU, i *inst) {
	v := f64(c.V[i.rn][0])
	var r uint64
	exact := false
	if t := math.Trunc(v); !math.IsNaN(v) && !math.IsInf(v, 0) {
		r = uint64(int64(math.Mod(t, 1<<32))) & 0xffffffff
		exact = t == v && t >= math.MinInt32 && t <= math.MaxInt32 && !(v == 0 && math.Signbit(v))
	}
	c.R[i.rd] = r
	c.setFlags(false, exact, false, false)
	c.PC += 4
}

// roundToInt is FRINT32Z and its kin: a number that does not fit an integer of n bits
// becomes the lowest one, as in x86.
func roundToInt(v float64, n uint, mode int) float64 {
	r, limit := roundFP(v, mode), math.Ldexp(1, int(n)-1)
	if !(r >= -limit && r < limit) {
		return -limit
	}
	return r
}

func opFrintN(c *CPU, i *inst) {
	esize, mode := 1<<i.sz, rmZero
	if i.imm&1 != 0 {
		mode = fpcrRMode(c.FPCR)
	}
	o := fpOf(esize)
	n := c.V[i.rn]
	var out Vec
	for l := range int(i.amt) {
		setLane(&out, esize, l, o.put(roundToInt(o.get(getLane(n, esize, l)), uint(i.imm2), mode)))
	}
	c.V[i.rd] = out
	c.PC += 4
}
