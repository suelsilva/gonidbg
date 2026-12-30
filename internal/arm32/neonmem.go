package arm32

import "encoding/binary"

// VLD1 to VLD4 and VST1 to VST4. imm2 has the operation; ra is how many bytes are
// moved, which is what [rn]! adds; typ says what happens to rn.

const (
	elemStore = 1 << 0
	elemLane  = 1 << 1 // one lane of each register: imm
	elemAll   = 1 << 2 // one element, to all the lanes
	elemPair  = 1 << 3 // twice: VLD2 of four registers, VLD1 to two
	elemStep  = 1 << 4 // every other register
	elemCount = 8      // shift: registers in a structure
	elemRegs  = 12     // shift: structures one after the other (VLD1)
)

const (
	baseStays = iota
	baseSize  // adds ra
	baseReg   // adds rm
)

func decodeNEONMem(in *inst, raw uint32) handler {
	in.rd, in.rn, in.rm = dReg(raw, 12, 22), uint8(raw>>16&15), uint8(raw&15)
	switch in.rm {
	case 15:
		in.typ = baseStays
	case 13:
		in.typ = baseSize
	default:
		in.typ = baseReg
	}
	if in.rn == rPC {
		return nil
	}
	how := uint32(0)
	if raw&(1<<21) == 0 {
		how = elemStore
	}
	if raw&(1<<23) != 0 {
		return decodeNEONLane(in, raw, how)
	}
	size, align := raw>>6&3, raw>>4&3
	count, regs, step := uint32(0), uint32(1), uint32(0)
	bad := size == 3
	switch raw >> 8 & 15 {
	case 0, 1:
		count, step = 4, raw>>8&1
	case 4, 5:
		count, step = 3, raw>>8&1
		bad = bad || align&2 != 0
	case 8, 9:
		count, step = 2, raw>>8&1
		bad = bad || align == 3
	case 3:
		count, regs, how = 2, 2, how|elemPair
	case 7:
		count, regs, bad = 1, 1, align&2 != 0
	case 10:
		count, regs, bad = 1, 2, align == 3
	case 6:
		count, regs, bad = 1, 3, align&2 != 0
	case 2:
		count, regs, bad = 1, 4, false
	default:
		return nil
	}
	last := uint32(in.rd) + (count-1)*(step+1) + (regs - 1)
	if how&elemPair != 0 {
		last++
	}
	if bad || last > 31 {
		return nil
	}
	if step != 0 {
		how |= elemStep
	}
	in.amt = 8 << size
	in.ra = uint8(count * regs * 8)
	in.imm2 = how | count<<elemCount | regs<<elemRegs
	if align != 0 {
		in.imm = 4 << align
	}
	return opElements
}

func decodeNEONLane(in *inst, raw, how uint32) handler {
	count := raw>>8&3 + 1
	size, ia := raw>>10&3, raw>>4&15
	step := false
	align := uint32(0)
	if size == 3 { // to all lanes
		if how&elemStore != 0 {
			return nil
		}
		size = raw >> 6 & 3
		wide, aligned := raw&0x20 != 0, raw&0x10 != 0
		switch count {
		case 1:
			if size == 3 || size == 0 && aligned {
				return nil
			}
			if wide {
				how |= elemPair
			}
		case 2:
			if size == 3 {
				return nil
			}
		case 3:
			if size == 3 || aligned {
				return nil
			}
		case 4:
			if size == 3 {
				if !aligned {
					return nil
				}
				size = 2 // aligned to 16 bytes
			}
		}
		step = wide && count > 1
		how |= elemAll
		if aligned {
			align = min(count<<(raw>>6&3), 8)
			if raw>>6&3 == 3 {
				align = 16
			}
		}
	} else {
		in.imm = ia >> (size + 1)
		if size != 0 {
			step = ia>>size&1 != 0
		}
		bad := false
		switch count {
		case 1:
			bad = step || size == 0 && ia&1 != 0 || size == 2 && ia&3 != 0 && ia&3 != 3
		case 2:
			bad = size == 2 && ia&2 != 0
		case 3:
			bad = size < 2 && ia&1 != 0 || size == 2 && ia&3 != 0
		case 4:
			bad = size == 2 && ia&3 == 3
		}
		if bad {
			return nil
		}
		how |= elemLane
		switch {
		case count == 1 && (size == 1 && ia&1 != 0 || size == 2 && ia&3 == 3), count == 2 && ia&1 != 0:
			align = count << size
		case count == 4 && size == 2 && ia&3 != 0:
			align = 4 << (ia & 3)
		case count == 4 && size != 2 && ia&1 != 0:
			align = 4 << size
		}
	}
	last := uint32(in.rd) + count - 1
	if step {
		how |= elemStep
		last += count - 1
	}
	if how&elemPair != 0 {
		last++
	}
	if last > 31 {
		return nil
	}
	in.amt = 8 << size
	in.ra = uint8(count << size)
	in.imm2 = how | count<<elemCount
	in.imm |= align << 8
	return opElement
}

func (c *CPU) elemBase(i *inst, base uint32) {
	switch i.typ {
	case baseSize:
		c.R[i.rn] = base + uint32(i.ra)
	case baseReg:
		c.R[i.rn] = base + c.R[i.rm]
	}
	c.PC += uint64(i.n)
}

// opElements moves whole registers. Nothing changes if part of it faults.
func opElements(c *CPU, i *inst) {
	base := c.R[i.rn]
	if i.imm != 0 {
		c.aligned(base, i.imm)
	}
	how, store := i.imm2, i.imm2&elemStore != 0
	count, regs := uint8(how>>elemCount&15), uint8(how>>elemRegs&15)
	if count == 1 && c.wholeRegisters(i, base, regs, store) {
		c.elemBase(i, base)
		return
	}
	step := uint8(1)
	if how&elemStep != 0 || how&elemPair != 0 {
		step = 2 // VLD2 of four: the second structure is in the registers between
	}
	if store {
		c.Mem.CheckWrite(uint64(base), 1)
		c.Mem.CheckWrite(uint64(base+uint32(i.ra)-1), 1)
	}
	if count == 1 { // in order: no need to go lane by lane
		var got [4]uint64
		for k := range regs {
			at := uint64(base + 8*uint32(k))
			if store {
				v := c.D[(i.rd+k)&31]
				c.writeTwo(at, uint32(v), uint32(v>>32))
			} else {
				got[k&3] = c.readTwo(at)
			}
		}
		if !store {
			for k := range regs {
				c.D[(i.rd+k)&31] = got[k&3]
			}
		}
		c.elemBase(i, base)
		return
	}
	size, mask := i.amt, laneMask(i.amt)
	var got [8]uint64
	at := base
	for s := range regs {
		for lane := uint8(0); lane < 64; lane += size {
			for k := range count {
				r := (s + k*step) & 7
				if store {
					c.Mem.WriteN(uint64(at), int(size/8), c.D[(i.rd+r)&31]>>lane&mask)
				} else {
					got[r] |= c.Mem.ReadN(uint64(at), int(size/8)) << lane
				}
				at += uint32(size / 8)
			}
		}
	}
	if !store {
		for s := range regs {
			for k := range count {
				r := (s + k*step) & 7
				c.D[(i.rd+r)&31] = got[r]
			}
		}
	}
	c.elemBase(i, base)
}

// wholeRegisters moves regs registers in one go, if the memory lets it.
func (c *CPU) wholeRegisters(i *inst, base uint32, regs uint8, store bool) bool {
	if store {
		b := c.Mem.Writable(uint64(base), uint32(regs)*8)
		if b == nil {
			return false
		}
		for k := uint8(0); k < regs && len(b) >= 8; k++ {
			binary.LittleEndian.PutUint64(b, c.D[(i.rd+k)&31])
			b = b[8:]
		}
		return true
	}
	b := c.Mem.Readable(uint64(base), uint32(regs)*8)
	if b == nil {
		return false
	}
	for k := uint8(0); k < regs && len(b) >= 8; k++ {
		c.D[(i.rd+k)&31] = binary.LittleEndian.Uint64(b)
		b = b[8:]
	}
	return true
}

// opElement moves one structure, to or from a lane, or to all of them.
func opElement(c *CPU, i *inst) {
	base := c.R[i.rn]
	if n := i.imm >> 8; n != 0 {
		c.aligned(base, n)
	}
	how := i.imm2
	count, step := uint8(how>>elemCount&15), uint8(1)
	if how&elemStep != 0 {
		step = 2
	}
	size, mask := i.amt, laneMask(i.amt)
	lane := uint8(i.imm) * size
	if how&elemStore != 0 {
		c.Mem.CheckWrite(uint64(base), 1)
		c.Mem.CheckWrite(uint64(base+uint32(i.ra)-1), 1)
		for k := range count {
			c.Mem.WriteN(uint64(base+uint32(k*size/8)), int(size/8), c.D[(i.rd+k*step)&31]>>lane&mask)
		}
		c.elemBase(i, base)
		return
	}
	var got [4]uint64
	for k := range count {
		got[k&3] = c.Mem.ReadN(uint64(base+uint32(k*size/8)), int(size/8))
	}
	for k := range count {
		d := &c.D[(i.rd+k*step)&31]
		if how&elemAll != 0 {
			*d = fill(got[k&3], size)
			if how&elemPair != 0 {
				c.D[(i.rd+1)&31] = *d
			}
		} else {
			*d = *d&^(mask<<lane) | got[k&3]<<lane
		}
	}
	c.elemBase(i, base)
}
