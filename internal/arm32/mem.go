package arm32

import (
	"encoding/binary"
	"math/bits"
)

// imm2 of a load or store: what is moved, and how the address is made. The offset
// is imm (already negative when subtracted), or rm shifted.
const (
	memWord = iota
	memByte
	memHalf
	memSByte
	memSHalf
	memDual // rd and ra
	memKind = 7

	memStore = 1 << 3
	memPost  = 1 << 4 // the address is rn alone
	memWback = 1 << 5
	memReg   = 1 << 6
	memSub   = 1 << 7
)

func decodeMem(in *inst, how uint32) handler {
	if how&^(memKind|memStore) == 0 && in.rd != rPC {
		if h := fastMem[how]; h != nil {
			return h
		}
	}
	if how&^(memKind|memStore) == memReg && in.typ == shLSL && in.rd != rPC {
		if h := fastMemReg[how&(memKind|memStore)]; h != nil {
			return h
		}
	}
	in.imm2 = how
	return opMem
}

var fastMem = [16]handler{
	memWord: opLdr, memByte: opLdrb, memHalf: opLdrh, memSByte: opLdrsb, memSHalf: opLdrsh,
	memStore | memWord: opStr, memStore | memByte: opStrb, memStore | memHalf: opStrh,
}

var fastMemReg = [16]handler{
	memWord: opLdrR, memByte: opLdrbR, memHalf: opLdrhR, memStore | memWord: opStrR, memStore | memByte: opStrbR,
}

func opLdr(c *CPU, i *inst) { c.R[i.rd] = c.Mem.Read32(uint64(c.R[i.rn] + i.imm)); c.PC += uint64(i.n) }
func opLdrb(c *CPU, i *inst) {
	c.R[i.rd] = uint32(c.Mem.Read8(uint64(c.R[i.rn] + i.imm)))
	c.PC += uint64(i.n)
}
func opLdrh(c *CPU, i *inst) {
	c.R[i.rd] = uint32(c.Mem.Read16(uint64(c.R[i.rn] + i.imm)))
	c.PC += uint64(i.n)
}
func opLdrsb(c *CPU, i *inst) {
	c.R[i.rd] = uint32(int8(c.Mem.Read8(uint64(c.R[i.rn] + i.imm))))
	c.PC += uint64(i.n)
}
func opLdrsh(c *CPU, i *inst) {
	c.R[i.rd] = uint32(int16(c.Mem.Read16(uint64(c.R[i.rn] + i.imm))))
	c.PC += uint64(i.n)
}
func opStr(c *CPU, i *inst) { c.Mem.Write32(uint64(c.R[i.rn]+i.imm), c.R[i.rd]); c.PC += uint64(i.n) }
func opStrb(c *CPU, i *inst) {
	c.Mem.Write8(uint64(c.R[i.rn]+i.imm), uint8(c.R[i.rd]))
	c.PC += uint64(i.n)
}
func opStrh(c *CPU, i *inst) {
	c.Mem.Write16(uint64(c.R[i.rn]+i.imm), uint16(c.R[i.rd]))
	c.PC += uint64(i.n)
}
func opLdrR(c *CPU, i *inst) {
	c.R[i.rd] = c.Mem.Read32(uint64(c.R[i.rn] + c.R[i.rm]<<i.amt))
	c.PC += uint64(i.n)
}
func opLdrbR(c *CPU, i *inst) {
	c.R[i.rd] = uint32(c.Mem.Read8(uint64(c.R[i.rn] + c.R[i.rm]<<i.amt)))
	c.PC += uint64(i.n)
}
func opLdrhR(c *CPU, i *inst) {
	c.R[i.rd] = uint32(c.Mem.Read16(uint64(c.R[i.rn] + c.R[i.rm]<<i.amt)))
	c.PC += uint64(i.n)
}
func opStrR(c *CPU, i *inst) {
	c.Mem.Write32(uint64(c.R[i.rn]+c.R[i.rm]<<i.amt), c.R[i.rd])
	c.PC += uint64(i.n)
}
func opStrbR(c *CPU, i *inst) {
	c.Mem.Write8(uint64(c.R[i.rn]+c.R[i.rm]<<i.amt), uint8(c.R[i.rd]))
	c.PC += uint64(i.n)
}

// opMem does all of them. Nothing changes if the access faults.
func opMem(c *CPU, i *inst) {
	how, off := i.imm2, i.imm
	if how&memReg != 0 {
		off = c.shifted(i)
		if how&memSub != 0 {
			off = -off
		}
	}
	base := c.R[i.rn]
	at := uint64(base)
	if how&memPost == 0 {
		at = uint64(base + off)
	}
	if how&memStore != 0 {
		v := c.R[i.rd]
		switch how & memKind {
		case memWord:
			c.Mem.Write32(at, v)
		case memByte:
			c.Mem.Write8(at, uint8(v))
		case memHalf:
			c.Mem.Write16(at, uint16(v))
		case memDual:
			c.writePair(at, v, c.R[i.ra])
		}
		if how&memWback != 0 {
			c.R[i.rn] = base + off
		}
		c.PC += uint64(i.n)
		return
	}
	var v, v2 uint32
	switch how & memKind {
	case memWord:
		v = c.Mem.Read32(at)
	case memByte:
		v = uint32(c.Mem.Read8(at))
	case memHalf:
		v = uint32(c.Mem.Read16(at))
	case memSByte:
		v = uint32(int8(c.Mem.Read8(at)))
	case memSHalf:
		v = uint32(int16(c.Mem.Read16(at)))
	case memDual:
		w := c.readPair(at)
		v, v2 = uint32(w), uint32(w>>32)
	}
	if how&memWback != 0 {
		c.R[i.rn] = base + off
	}
	if how&memKind == memDual {
		c.R[i.ra] = v2
	}
	if i.rd == rPC {
		c.exchange(v)
		return
	}
	c.R[i.rd] = v
	c.PC += uint64(i.n)
}

// Pairs are two accesses of a word, as memory hooks see them on a device, except
// that the second one wraps at 4 GiB.
func (c *CPU) readPair(at uint64) uint64 {
	c.aligned(uint32(at), 4)
	return c.readTwo(at)
}

func (c *CPU) writePair(at uint64, lo, hi uint32) {
	c.aligned(uint32(at), 4)
	c.writeTwo(at, lo, hi)
}

func (c *CPU) readTwo(at uint64) uint64 {
	if b := c.Mem.Readable(at, 8); b != nil {
		return binary.LittleEndian.Uint64(b)
	}
	lo := c.Mem.Read32(at)
	return uint64(lo) | uint64(c.Mem.Read32(uint64(uint32(at)+4)))<<32
}

func (c *CPU) writeTwo(at uint64, lo, hi uint32) {
	if b := c.Mem.Writable(at, 8); b != nil {
		binary.LittleEndian.PutUint64(b, uint64(lo)|uint64(hi)<<32)
		return
	}
	next := uint64(uint32(at) + 4)
	c.Mem.CheckWrite(next, 4)
	c.Mem.Write32(at, lo)
	c.Mem.Write32(next, hi)
}

// decodeMulti is LDM and STM. imm is the list; imm2 the distance from rn to the
// first word; ra what is added to rn afterwards, in words.
func decodeMulti(in *inst, list uint32, load, up, before, wback bool) (handler, bool) {
	n := uint32(bits.OnesCount32(list))
	if n == 0 {
		return nil, false
	}
	in.imm = list
	in.ra = uint8(n)
	switch {
	case up && before:
		in.imm2 = 4
	case !up && before:
		in.imm2 = -(4 * n)
	case !up:
		in.imm2 = 4 - 4*n
	}
	if !up {
		in.ra = -in.ra
	}
	if !wback {
		in.ra = 0
	}
	if load {
		return opLdm, false
	}
	return opStm, list>>rPC != 0
}

func opLdm(c *CPU, i *inst) {
	base := c.R[i.rn]
	at := base + i.imm2
	c.aligned(at, 4)
	var got [16]uint32
	if b := c.Mem.Readable(uint64(at), 4*uint32(bits.OnesCount32(i.imm))); b != nil {
		for list := i.imm; list != 0 && len(b) >= 4; list &= list - 1 {
			got[bits.TrailingZeros32(list)&15] = binary.LittleEndian.Uint32(b)
			b = b[4:]
		}
	} else {
		for list := i.imm; list != 0; list &= list - 1 {
			got[bits.TrailingZeros32(list)&15] = c.Mem.Read32(uint64(at))
			at += 4
		}
	}
	if i.ra != 0 {
		c.R[i.rn] = base + uint32(int8(i.ra))*4
	}
	for list := i.imm & 0x7fff; list != 0; list &= list - 1 {
		r := bits.TrailingZeros32(list) & 15
		c.R[r] = got[r]
	}
	if i.imm>>rPC != 0 {
		c.exchange(got[rPC])
		return
	}
	c.PC += uint64(i.n)
}

func opStm(c *CPU, i *inst) {
	base := c.R[i.rn]
	at := base + i.imm2
	c.aligned(at, 4)
	n := uint32(bits.OnesCount32(i.imm))
	if b := c.Mem.Writable(uint64(at), 4*n); b != nil {
		for list := i.imm; list != 0 && len(b) >= 4; list &= list - 1 {
			binary.LittleEndian.PutUint32(b, c.R[bits.TrailingZeros32(list)&15])
			b = b[4:]
		}
	} else {
		c.Mem.CheckWrite(uint64(at), 4)
		c.Mem.CheckWrite(uint64(at+4*(n-1)), 4)
		for list := i.imm; list != 0; list &= list - 1 {
			c.Mem.Write32(uint64(at), c.R[bits.TrailingZeros32(list)&15])
			at += 4
		}
	}
	if i.ra != 0 {
		c.R[i.rn] = base + uint32(int8(i.ra))*4
	}
	c.PC += uint64(i.n)
}

// ---- exclusive accesses. amt is the size in bytes.

// aligned faults for an access that has to be aligned to n bytes, and is not.
func (c *CPU) aligned(at uint32, n uint32) {
	if at&(n-1) != 0 {
		c.Mem.Unaligned(uint64(at), int(n))
	}
}

func opLdrex(c *CPU, i *inst) {
	at := c.R[i.rn] + i.imm
	c.aligned(at, uint32(i.amt))
	var v uint64
	if i.amt == 8 {
		v = c.Mem.Read64(uint64(at))
		c.R[i.ra] = uint32(v >> 32)
	} else {
		v = c.Mem.ReadN(uint64(at), int(i.amt))
	}
	c.R[i.rd] = uint32(v)
	c.excl.addr, c.excl.val, c.excl.size = at, v, int(i.amt)
	c.PC += uint64(i.n)
}

// opStrex puts 0 in rm if it stored rd (and ra), 1 if not.
func opStrex(c *CPU, i *inst) {
	at := c.R[i.rn] + i.imm
	fail := uint32(1)
	c.aligned(at, uint32(i.amt))
	c.Mem.CheckWrite(uint64(at), int(i.amt))
	if c.excl.size == int(i.amt) && c.excl.addr == at && c.Mem.ReadN(uint64(at), int(i.amt)) == c.excl.val {
		c.Mem.WriteN(uint64(at), int(i.amt), uint64(c.R[i.ra])<<32|uint64(c.R[i.rd]))
		fail = 0
	}
	c.excl.size = 0
	c.R[i.rm] = fail
	c.PC += uint64(i.n)
}

func opSwp(c *CPU, i *inst) {
	at := uint64(c.R[i.rn])
	c.aligned(uint32(at), uint32(i.amt))
	v := c.Mem.ReadN(at, int(i.amt))
	c.Mem.WriteN(at, int(i.amt), uint64(c.R[i.rm]))
	c.R[i.rd] = uint32(v)
	c.PC += uint64(i.n)
}
