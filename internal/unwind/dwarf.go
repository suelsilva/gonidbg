// Package unwind finds who called a function, from the tables that compilers leave for
// exceptions: .eh_frame in 64-bit code, and .ARM.exidx in 32-bit code. It reads them where
// the program has them, in memory.
package unwind

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// Reader gives n bytes of the program's memory.
type Reader func(addr, n uint64) ([]byte, error)

// Registers of a State. In 32 bits R0 to R12 are the first ones, and LR, SP and PC are here
// too.
const (
	LR = 30
	SP = 31
	PC = 32
)

// State has the registers of a function: of those that are not known any more, whatever
// they were in the one that it called.
type State struct {
	R [33]uint64
	// Entered is true for a function that is running, or that a signal interrupted: PC is
	// its next instruction, and not the return address of a call.
	Entered bool
	// Guessed is true if SP may not be right, since a table did not give it.
	Guessed bool
	// Thumb is of 32-bit code.
	Thumb bool
}

// ErrNoEntry is returned for code that no table tells of.
var ErrNoEntry = errors.New("no unwind information")

// lookup is an address inside the instruction that a function is at.
func (s *State) lookup() uint64 {
	if s.Entered {
		return s.R[PC]
	}
	return s.R[PC] - 1
}

// cursor reads tables.
type cursor struct {
	read Reader
	at   uint64
	err  error
}

// Tables are the library's: nothing in them is to be trusted. These are more than any that a
// compiler writes.
const (
	maxBytes  = 1 << 12 // of an expression
	maxSteps  = 1 << 16 // instructions of an entry
	maxStates = 64      // that an entry remembers
)

func (c *cursor) take(n uint64) []byte {
	if c.err == nil && n > maxBytes {
		c.fail("%d bytes at once", n)
	}
	if c.err != nil {
		return make([]byte, 8) // enough for any number
	}
	b, err := c.read(c.at, n)
	if err != nil {
		c.err = err
		return make([]byte, 8)
	}
	c.at += n
	return b
}

func (c *cursor) u8() uint64  { return uint64(c.take(1)[0]) }
func (c *cursor) u16() uint64 { return uint64(binary.LittleEndian.Uint16(c.take(2))) }
func (c *cursor) u32() uint64 { return uint64(binary.LittleEndian.Uint32(c.take(4))) }
func (c *cursor) u64() uint64 { return binary.LittleEndian.Uint64(c.take(8)) }

func (c *cursor) uleb() (v uint64) {
	for shift := uint(0); c.err == nil && shift < 70; shift += 7 {
		b := c.u8()
		v |= b & 0x7f << shift
		if b < 0x80 {
			break
		}
	}
	return v
}

func (c *cursor) sleb() int64 {
	var v int64
	shift := uint(0)
	for c.err == nil && shift < 70 {
		b := c.u8()
		v |= int64(b&0x7f) << shift
		if shift += 7; b < 0x80 {
			if b&0x40 != 0 && shift < 64 {
				v |= -1 << shift
			}
			break
		}
	}
	return v
}

// pointer reads one with a DW_EH_PE_* encoding. base is for those relative to the data.
func (c *cursor) pointer(enc byte, base uint64) uint64 {
	const omit, indirect = 0xff, 0x80
	if enc == omit {
		return 0
	}
	from := c.at
	var v uint64
	switch enc & 15 {
	case 0, 4, 12:
		v = c.u64()
	case 1:
		v = c.uleb()
	case 2:
		v = c.u16()
	case 3:
		v = c.u32()
	case 9:
		v = uint64(c.sleb())
	case 10:
		v = uint64(int16(c.u16()))
	case 11:
		v = uint64(int32(c.u32()))
	default:
		c.fail("pointer encoding %#x", enc)
	}
	if v == 0 {
		return 0
	}
	switch enc >> 4 & 7 {
	case 0:
	case 1:
		v += from
	case 3:
		v += base
	default:
		c.fail("pointer encoding %#x", enc)
	}
	if enc&indirect != 0 && c.err == nil {
		p := cursor{read: c.read, at: v}
		v, c.err = p.u64(), p.err
	}
	return v
}

func (c *cursor) fail(format string, args ...any) {
	if c.err == nil {
		c.err = fmt.Errorf(format, args...)
	}
}

// ---- finding the entry of a function

// entry is a FDE with its CIE.
type entry struct {
	start, size         uint64
	codeAlign           uint64
	dataAlign           int64
	ra                  uint64
	signal              bool
	begin, middle       cursor // the instructions of both
	beginEnd, middleEnd uint64
}

// find looks for an address in the table of .eh_frame_hdr, at hdr.
func find(read Reader, hdr, addr uint64) (*entry, error) {
	c := cursor{read: read, at: hdr}
	b := c.take(4)
	if c.err != nil {
		return nil, c.err
	}
	version, ptrEnc, countEnc, tableEnc := b[0], b[1], b[2], b[3]
	const sorted = 0x3b // relative to hdr, two words each
	c.pointer(ptrEnc, hdr)
	n := c.pointer(countEnc, hdr)
	if version != 1 || tableEnc != sorted {
		c.fail("table of encoding %#x", tableEnc)
	}
	if c.err != nil {
		return nil, c.err
	}
	at := func(i uint64) (start, fde uint64) {
		t := cursor{read: read, at: c.at + 8*i}
		start, fde = t.pointer(tableEnc, hdr), t.pointer(tableEnc, hdr)
		if t.err != nil {
			c.err = t.err
		}
		return start, fde
	}
	low, high := uint64(0), n // the last that starts at addr or before
	for low < high && c.err == nil {
		mid := low + (high-low)/2
		if start, _ := at(mid); start <= addr {
			low = mid + 1
		} else {
			high = mid
		}
	}
	if c.err != nil {
		return nil, c.err
	}
	if low == 0 {
		return nil, ErrNoEntry
	}
	_, fde := at(low - 1)
	if c.err != nil {
		return nil, c.err
	}
	e, err := parse(read, fde)
	if err == nil && addr-e.start >= e.size {
		return nil, ErrNoEntry
	}
	return e, err
}

func parse(read Reader, fde uint64) (*entry, error) {
	c := cursor{read: read, at: fde}
	n := c.u32()
	end := c.at + n
	cieAt := c.at
	cieAt -= c.u32()
	if c.err != nil || n == 0 || n == 0xffffffff {
		return nil, errors.Join(c.err, ErrNoEntry)
	}

	e := &entry{}
	cie := cursor{read: read, at: cieAt}
	cn := cie.u32()
	e.beginEnd = cie.at + cn
	if id := cie.u32(); id != 0 {
		return nil, fmt.Errorf("%#x is no CIE", cieAt)
	}
	version := cie.u8()
	var augmentation []byte
	for b := cie.u8(); b != 0 && cie.err == nil && len(augmentation) < 32; b = cie.u8() {
		augmentation = append(augmentation, byte(b))
	}
	e.codeAlign, e.dataAlign = cie.uleb(), cie.sleb()
	if version == 1 {
		e.ra = cie.u8()
	} else {
		e.ra = cie.uleb()
	}
	var enc byte
	sized := false
	for i, ch := range augmentation {
		switch {
		case ch == 'z' && i == 0:
			sized = true
			size := cie.uleb()
			e.begin.at = cie.at + size
		case ch == 'L':
			cie.u8()
		case ch == 'P':
			p := byte(cie.u8())
			cie.pointer(p&^0x80, 0) // what it is does not matter
		case ch == 'R':
			enc = byte(cie.u8())
		case ch == 'S':
			e.signal = true
		case ch == 'B', ch == 'G': // signed with the other key; tagged
		default:
			return nil, fmt.Errorf("augmentation %q", augmentation)
		}
	}
	if cie.err != nil {
		return nil, cie.err
	}
	if !sized {
		e.begin.at = cie.at
	}
	e.begin.read = read

	e.start = c.pointer(enc, 0)
	e.size = c.pointer(enc&15, 0)
	if sized {
		size := c.uleb()
		c.at += size
	}
	e.middle, e.middleEnd = c, end
	return e, c.err
}

// ---- the rules

const (
	ruleSame = iota // it was not touched
	ruleUndefined
	ruleOffset    // saved at CFA + n
	ruleValOffset // is CFA + n
	ruleRegister  // is in the register n
	ruleExpr      // saved where an expression says
	ruleValExpr   // is what it gives
)

type rule struct {
	kind int
	n    int64
	expr []byte
}

type row struct {
	cfaReg  uint64
	cfaOff  int64
	cfaExpr []byte
	regs    [33]rule
}

// run follows the instructions until the row of an address.
func (e *entry) run(c cursor, end uint64, r *row, initial *row, addr uint64) error {
	loc := e.start
	var stack []row
	set := func(reg uint64, v rule) {
		if reg < uint64(len(r.regs)) {
			r.regs[reg] = v
		}
	}
	block := func() []byte { return c.take(c.uleb()) }
	advance := func(n uint64) bool { // true: that is past the address
		loc += n * e.codeAlign
		return loc > addr
	}
	for steps := 0; c.at < end && c.err == nil; steps++ {
		if steps > maxSteps {
			return errors.New("an entry without an end")
		}
		op := c.u8()
		low := op & 0x3f
		switch op >> 6 {
		case 1:
			if advance(low) {
				return nil
			}
			continue
		case 2:
			set(low, rule{kind: ruleOffset, n: int64(c.uleb()) * e.dataAlign})
			continue
		case 3:
			set(low, initial.regs[min(low, 32)])
			continue
		}
		switch op {
		case 0: // nop
		case 1: // set_loc
			loc = c.u64()
			if loc > addr {
				return nil
			}
		case 2:
			if advance(c.u8()) {
				return nil
			}
		case 3:
			if advance(c.u16()) {
				return nil
			}
		case 4:
			if advance(c.u32()) {
				return nil
			}
		case 5: // offset_extended
			reg := c.uleb()
			set(reg, rule{kind: ruleOffset, n: int64(c.uleb()) * e.dataAlign})
		case 6: // restore_extended
			reg := c.uleb()
			set(reg, initial.regs[min(reg, 32)])
		case 7:
			set(c.uleb(), rule{kind: ruleUndefined})
		case 8:
			set(c.uleb(), rule{})
		case 9:
			reg := c.uleb()
			set(reg, rule{kind: ruleRegister, n: int64(c.uleb())})
		case 10: // remember_state
			if len(stack) == maxStates {
				return errors.New("an entry that remembers too much")
			}
			stack = append(stack, *r)
		case 11:
			if len(stack) == 0 {
				return errors.New("restore_state without a state")
			}
			*r, stack = stack[len(stack)-1], stack[:len(stack)-1]
		case 12: // def_cfa
			r.cfaReg, r.cfaOff, r.cfaExpr = c.uleb(), int64(c.uleb()), nil
		case 13:
			r.cfaReg, r.cfaExpr = c.uleb(), nil
		case 14:
			r.cfaOff = int64(c.uleb())
		case 15:
			r.cfaExpr = block()
		case 16:
			reg := c.uleb()
			set(reg, rule{kind: ruleExpr, expr: block()})
		case 17:
			reg := c.uleb()
			set(reg, rule{kind: ruleOffset, n: c.sleb() * e.dataAlign})
		case 18: // def_cfa_sf
			r.cfaReg, r.cfaOff, r.cfaExpr = c.uleb(), c.sleb()*e.dataAlign, nil
		case 19:
			r.cfaOff = c.sleb() * e.dataAlign
		case 20:
			reg := c.uleb()
			set(reg, rule{kind: ruleValOffset, n: int64(c.uleb()) * e.dataAlign})
		case 21:
			reg := c.uleb()
			set(reg, rule{kind: ruleValOffset, n: c.sleb() * e.dataAlign})
		case 22:
			reg := c.uleb()
			set(reg, rule{kind: ruleValExpr, expr: block()})
		case 0x2d: // AARCH64_negate_ra_state: strip does as well without it
		case 0x2e: // GNU_args_size
			c.uleb()
		default:
			return fmt.Errorf("instruction %#x", op)
		}
	}
	return c.err
}

// place is where a State has a register, by its number in the tables; -1 if it does not.
func place(reg int, word uint64) int {
	if word == 8 {
		return reg
	}
	switch {
	case reg == 13:
		return SP
	case reg == 14:
		return LR
	case reg == 15:
		return PC
	case reg > 15:
		return -1
	}
	return reg
}

// DWARF goes from a function to who called it. hdr is where .eh_frame_hdr is, and word the
// size of an address. strip takes the signature out of a return address.
func DWARF(read Reader, hdr, word uint64, s *State, strip func(uint64) uint64) error {
	addr := s.lookup()
	e, err := find(read, hdr, addr)
	if err != nil {
		return err
	}
	var r row
	if err := e.run(e.begin, e.beginEnd, &r, &row{}, addr); err != nil {
		return err
	}
	initial := r
	if err := e.run(e.middle, e.middleEnd, &r, &initial, addr); err != nil {
		return err
	}
	var old [33]uint64 // by the numbers of the tables
	for i := range old {
		if at := place(i, word); at >= 0 {
			old[i] = s.R[at]
		}
	}
	var cfa uint64
	switch {
	case r.cfaExpr != nil:
		if cfa, err = evaluate(read, r.cfaExpr, &old, nil); err != nil {
			return err
		}
	case r.cfaReg < uint64(len(old)):
		cfa = old[r.cfaReg] + uint64(r.cfaOff)
	default:
		return fmt.Errorf("the frame is in register %d", r.cfaReg)
	}
	load := func(at uint64) (uint64, error) {
		b, err := read(at, word)
		if err != nil {
			return 0, err
		}
		return binary.LittleEndian.Uint64(append(append([]byte(nil), b...), 0, 0, 0, 0, 0, 0, 0, 0)), nil
	}
	known := true // where it returns to
	s.R[SP] = cfa
	for i, x := range r.regs {
		var v uint64
		switch x.kind {
		case ruleSame:
			continue
		case ruleUndefined:
			known = known && uint64(i) != e.ra
			continue
		case ruleOffset:
			v, err = load(cfa + uint64(x.n))
		case ruleValOffset:
			v = cfa + uint64(x.n)
		case ruleRegister:
			v = old[min(uint64(x.n), 32)]
		case ruleExpr:
			if v, err = evaluate(read, x.expr, &old, &cfa); err == nil {
				v, err = load(v)
			}
		case ruleValExpr:
			v, err = evaluate(read, x.expr, &old, &cfa)
		}
		if err != nil {
			return err
		}
		if at := place(i, word); at >= 0 {
			s.R[at] = v
		}
	}
	if ra := place(int(min(e.ra, 32)), word); !known || ra < 0 || ra == PC {
		s.R[PC] = 0
	} else {
		s.R[PC] = strip(s.R[ra])
	}
	if word == 4 {
		s.Thumb = s.R[PC]&1 != 0
		s.R[PC] &^= 1
	}
	s.Entered = e.signal
	return nil
}

// evaluate runs a DWARF expression: the part of the language that unwind tables use.
func evaluate(read Reader, expr []byte, regs *[33]uint64, first *uint64) (uint64, error) {
	c := cursor{read: func(at, n uint64) ([]byte, error) {
		if at+n > uint64(len(expr)) {
			return nil, errors.New("expression ends too soon")
		}
		return expr[at : at+n], nil
	}}
	var stack []uint64
	if first != nil {
		stack = append(stack, *first)
	}
	push := func(v uint64) { stack = append(stack, v) }
	pop := func() uint64 {
		if len(stack) == 0 {
			c.fail("expression with nothing on its stack")
			return 0
		}
		v := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		return v
	}
	load := func(at, n uint64) uint64 {
		b, err := read(at, n)
		if err != nil {
			c.fail("%v", err)
			return 0
		}
		return binary.LittleEndian.Uint64(append(append([]byte(nil), b...), make([]byte, 8)...))
	}
	truth := map[bool]uint64{true: 1}
	steps := 0
	for c.at < uint64(len(expr)) && c.err == nil {
		if steps++; steps > 1000 {
			return 0, errors.New("expression without an end")
		}
		op := c.u8()
		switch {
		case op >= 0x30 && op <= 0x4f: // lit
			push(op - 0x30)
			continue
		case op >= 0x70 && op <= 0x8f: // breg
			push(regs[op-0x70] + uint64(c.sleb()))
			continue
		case op >= 0x50 && op <= 0x6f: // reg
			push(regs[op-0x50])
			continue
		}
		switch op {
		case 0x03, 0x0e, 0x0f:
			push(c.u64())
		case 0x06:
			push(load(pop(), 8))
		case 0x08:
			push(c.u8())
		case 0x09:
			push(uint64(int8(c.u8())))
		case 0x0a:
			push(c.u16())
		case 0x0b:
			push(uint64(int16(c.u16())))
		case 0x0c:
			push(c.u32())
		case 0x0d:
			push(uint64(int32(c.u32())))
		case 0x10:
			push(c.uleb())
		case 0x11:
			push(uint64(c.sleb()))
		case 0x12, 0x14, 0x15: // dup, over, pick
			n := map[uint64]uint64{0x14: 1}[op]
			if op == 0x15 {
				n = c.u8()
			}
			if n >= uint64(len(stack)) {
				return 0, errors.New("expression with nothing on its stack")
			}
			push(stack[uint64(len(stack))-1-n])
		case 0x13:
			pop()
		case 0x16:
			b, a := pop(), pop()
			push(b)
			push(a)
		case 0x19:
			if v := int64(pop()); v < 0 {
				push(uint64(-v))
			} else {
				push(uint64(v))
			}
		case 0x1f:
			push(-pop())
		case 0x20:
			push(^pop())
		case 0x23:
			push(pop() + c.uleb())
		case 0x1a, 0x1b, 0x1c, 0x1d, 0x1e, 0x21, 0x22, 0x24, 0x25, 0x26, 0x27, 0x29, 0x2a, 0x2b, 0x2c, 0x2d, 0x2e:
			b, a := pop(), pop()
			if (op == 0x1b || op == 0x1d) && b == 0 {
				return 0, errors.New("expression divides by zero")
			}
			switch op {
			case 0x1a:
				a &= b
			case 0x1b:
				a = uint64(int64(a) / int64(b))
			case 0x1c:
				a -= b
			case 0x1d:
				a %= b
			case 0x1e:
				a *= b
			case 0x21:
				a |= b
			case 0x22:
				a += b
			case 0x24:
				a <<= b
			case 0x25:
				a >>= b
			case 0x26:
				a = uint64(int64(a) >> b)
			case 0x27:
				a ^= b
			case 0x29:
				a = truth[a == b]
			case 0x2a:
				a = truth[int64(a) >= int64(b)]
			case 0x2b:
				a = truth[int64(a) > int64(b)]
			case 0x2c:
				a = truth[int64(a) <= int64(b)]
			case 0x2d:
				a = truth[int64(a) < int64(b)]
			case 0x2e:
				a = truth[a != b]
			}
			push(a)
		case 0x28, 0x2f: // bra, skip
			by := uint64(int16(c.u16()))
			if op == 0x2f || pop() != 0 {
				c.at += by
			}
		case 0x92: // bregx
			reg := c.uleb()
			push(regs[min(reg, 32)] + uint64(c.sleb()))
		case 0x94: // deref_size
			n := c.u8()
			if n == 0 || n > 8 {
				return 0, errors.New("expression reads a strange size")
			}
			push(load(pop(), n))
		case 0x96:
		default:
			return 0, fmt.Errorf("expression with %#x", op)
		}
	}
	v := pop()
	return v, c.err
}
