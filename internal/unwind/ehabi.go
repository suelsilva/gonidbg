package unwind

import (
	"encoding/binary"
	"errors"
	"math/bits"
)

// ErrLast is returned for a function that says that nobody called it.
var ErrLast = errors.New("the first function")

// EHABI goes from a function of 32 bits to who called it. index is where .ARM.exidx is, of n
// entries.
func EHABI(read Reader, index, n uint64, s *State) error {
	addr := s.lookup()
	c := cursor{read: read}
	prel := func(at uint64) uint64 { // 31 bits, from where it is
		c.at = at
		return (at + uint64(int64(int32(c.u32()<<1))>>1)) & 0xffffffff
	}
	low, high := uint64(0), n
	for low < high && c.err == nil {
		if mid := low + (high-low)/2; prel(index+8*mid) <= addr {
			low = mid + 1
		} else {
			high = mid
		}
	}
	if c.err != nil {
		return c.err
	}
	if low == 0 {
		return ErrNoEntry
	}
	at := index + 8*(low-1) + 4
	c.at = at
	word := c.u32()
	const cannotUnwind = 1
	switch {
	case c.err != nil:
		return c.err
	case word == cannotUnwind:
		return ErrLast
	case word>>31 == 0:
		at = prel(at)
		c.at = at
		word = c.u32()
	}
	// The instructions, a byte at a time from the top of each word.
	var code []byte
	more := uint64(0)
	switch {
	case word>>31 == 0: // it has a routine of its own: that of C++, and then as below
		c.at = at + 4
		word = c.u32()
		more = word >> 24
		code = append(code, byte(word>>16), byte(word>>8), byte(word))
	case word>>24&15 == 0:
		code = append(code, byte(word>>16), byte(word>>8), byte(word))
	case word>>24&15 <= 2:
		more = word >> 16 & 0xff
		code = append(code, byte(word>>8), byte(word))
	default:
		return errors.New("compact model of an unknown kind")
	}
	for range more {
		code = binary.BigEndian.AppendUint32(code, uint32(c.u32()))
	}
	if c.err != nil {
		return c.err
	}
	return s.execute(read, code)
}

func (s *State) execute(read Reader, code []byte) error {
	sp := s.R[SP]
	var loadErr error
	reg := func(i int) *uint64 { // of the 16
		switch i {
		case 13:
			return &s.R[SP]
		case 14:
			return &s.R[LR]
		case 15:
			return &s.R[PC]
		}
		return &s.R[i]
	}
	pop := func(mask uint32) {
		newSP, setSP := uint64(0), false
		for ; mask != 0; mask &= mask - 1 {
			b, err := read(sp, 4)
			if err != nil {
				loadErr = err
				return
			}
			v := uint64(binary.LittleEndian.Uint32(b))
			if i := bits.TrailingZeros32(mask); i == 13 {
				newSP, setSP = v, true
			} else {
				*reg(i) = v
			}
			sp += 4
		}
		if setSP {
			sp = newSP
		}
	}
	at := 0
	next := func() uint32 {
		if at >= len(code) {
			return 0xb0
		}
		at++
		return uint32(code[at-1])
	}
	gotPC := false
loop:
	for loadErr == nil {
		if at >= len(code) {
			break
		}
		switch op := next(); {
		case op < 0x40:
			sp += uint64(op&0x3f*4 + 4)
		case op < 0x80:
			sp -= uint64(op&0x3f*4 + 4)
		case op < 0x90:
			mask := op&15<<8 | next()
			if mask == 0 {
				return ErrLast // "refuse to unwind"
			}
			pop(mask << 4)
			gotPC = gotPC || mask>>11 != 0
		case op < 0xa0:
			if op == 0x9d || op == 0x9f {
				return errors.New("reserved instruction")
			}
			sp = *reg(int(op & 15))
		case op < 0xb0:
			mask := (uint32(1)<<(op&7+1) - 1) << 4 // from r4
			if op&8 != 0 {
				mask |= 1 << 14
			}
			pop(mask)
		case op == 0xb0:
			break loop
		case op == 0xb1:
			mask := next()
			if mask == 0 || mask > 15 {
				return errors.New("reserved instruction")
			}
			pop(mask)
		case op == 0xb2:
			v, shift := uint64(0), 0
			for {
				b := next()
				v |= uint64(b&0x7f) << shift
				if shift += 7; b < 0x80 || shift > 28 {
					break
				}
			}
			sp += 0x204 + v<<2
		case op == 0xb3: // D registers, as FSTMFDX puts them, with a word more
			sp += uint64(next()&15+1)*8 + 4
		case op == 0xb4: // the authentication code of the return address, in M profile
			sp += 4
		case op >= 0xb8 && op < 0xc0:
			sp += uint64(op&7+1)*8 + 4
		case op == 0xc8, op == 0xc9:
			sp += uint64(next()&15+1) * 8
		case op >= 0xd0 && op < 0xd8:
			sp += uint64(op&7+1) * 8
		default:
			return errors.New("reserved instruction")
		}
	}
	if loadErr != nil {
		return loadErr
	}
	s.R[SP] = sp & 0xffffffff
	if !gotPC {
		s.R[PC] = s.R[LR]
	}
	s.Thumb = s.R[PC]&1 != 0
	s.R[PC] &^= 1
	s.Entered = false
	return nil
}
