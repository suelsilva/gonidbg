package arm32

import (
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

// The disassembler goes by tables of bit patterns, in disasmtab.go. It writes what
// LLVM does, except that numbers are always in hexadecimal, that jumps have the
// address they go to, and that the address a PC-relative operand means comes after
// a ";". What the interpreter does not run is data.

// Disassembler goes through code in order. Its state is what the meaning of an
// instruction depends on besides its bits.
type Disassembler struct {
	Thumb bool
	IT    uint8 // ITSTATE, as in the CPSR but in one piece; see ITState
}

// ITState takes ITSTATE out of a CPSR.
func ITState(cpsr uint32) uint8 { return uint8(cpsr>>25&3 | cpsr>>10&0x3f<<2) }

// Next disassembles the instruction at the start of code, which is at pc, and says
// how long it is: 0 if there is not a whole one. raw has the first halfword of a
// 32-bit Thumb instruction on top, as manuals do.
func (d *Disassembler) Next(code []byte, pc uint32) (text string, raw uint32, size int) {
	le := binary.LittleEndian
	switch {
	case !d.Thumb && len(code) >= 4:
		raw, size = le.Uint32(code), 4
	case d.Thumb && len(code) >= 2:
		raw, size = uint32(le.Uint16(code)), 2
		if wide(uint16(raw)) {
			if len(code) < 4 {
				return "", 0, 0
			}
			raw, size = raw<<16|uint32(le.Uint16(code[2:])), 4
		}
	default:
		return "", 0, 0
	}
	x := operands{raw: raw, pc: pc, thumb: d.Thumb, inIT: d.Thumb && d.IT != 0}
	if x.inIT {
		x.cond = condSuffix[d.IT>>4]
		if d.IT&7 == 0 {
			d.IT = 0
		} else {
			d.IT = d.IT&0xe0 | d.IT<<1&0x1f
		}
	}
	text = x.text(size)
	if d.Thumb && size == 2 && raw&0xff00 == 0xbf00 && raw&15 != 0 && !x.inIT {
		d.IT = uint8(raw)
	}
	return text, raw, size
}

// Flow is what an instruction does that a trace is interested in.
type Flow struct {
	Call   bool   // of a function, at Target
	Target uint32 // with the Thumb bit
	Reg    int    // where Target was, or -1
	SVC    bool
}

// FlowOf says what an instruction that Next returned would do. reg reads R0 to LR,
// and cpsr is the state before it: if its condition does not hold it does nothing.
func FlowOf(raw uint32, size int, pc, cpsr uint32, reg func(int) uint32) (f Flow) {
	thumb := cpsr&(1<<5) != 0
	cond := raw >> 28
	if it := ITState(cpsr); thumb && it != 0 {
		cond = uint32(it >> 4)
	} else if thumb {
		cond = 14
	}
	if cond < 14 && condTab[cond]>>(cpsr>>28)&1 == 0 {
		return f
	}
	f.Reg = -1
	var in inst
	switch {
	case !thumb && cond == 15:
		if raw>>25&7 != 5 {
			return f
		}
		decodeUncond(&in, raw, pc)
		f.Call, f.Target = true, in.imm
	case !thumb && raw>>24&15 == 11:
		f.Call, f.Target = true, pc+8+uint32(int32(raw<<8)>>6)
	case !thumb && raw&0x0ff000f0 == 0x01200030:
		f.Call, f.Reg = true, int(raw&15)
	case !thumb:
		f.SVC = raw>>24&15 == 15
	case size == 2 && raw&0xff80 == 0x4780:
		f.Call, f.Reg = true, int(raw>>3&15)
	case size == 2:
		f.SVC = raw>>8 == 0xdf
	case raw>>27 == 30 && raw&0xc000 == 0xc000:
		decodeThumbBranch(&in, raw, pc)
		f.Call, f.Target = true, in.imm
		if raw&0x1000 != 0 { // stays in Thumb code
			f.Target |= 1
		}
	}
	if f.Reg >= 0 {
		f.Target = reg(f.Reg)
	}
	return f
}

// pattern is an instruction. bits has a character for each: 0, 1, a letter for the
// field it is part of, or "." if it is something else's matter. In text, <...> is an
// operand: see operands.expand.
type pattern struct{ bits, text string }

type compiled struct {
	mask, value uint32
	fields      [256][]uint8 // the positions of a field's bits, the highest first
	text        string
}

func compile(table []pattern) []compiled {
	out := make([]compiled, len(table))
	for i, p := range table {
		s := strings.ReplaceAll(p.bits, " ", "")
		if len(s) != 16 && len(s) != 28 && len(s) != 32 {
			panic("arm32: a pattern of " + strconv.Itoa(len(s)) + " bits: " + p.bits)
		}
		c := &out[i]
		c.text = p.text
		for k, ch := range []byte(s) {
			at := len(s) - 1 - k
			switch ch {
			case '1':
				c.mask, c.value = c.mask|1<<at, c.value|1<<at
			case '0':
				c.mask |= 1 << at
			case '.':
			default:
				c.fields[ch] = append(c.fields[ch], uint8(at))
			}
		}
	}
	return out
}

var tables = sync.OnceValue(func() (t struct{ arm, uncond, thumb16, thumb32, vfp, vfp8, neon, newer []compiled }) {
	t.arm, t.uncond, t.thumb16, t.thumb32 = compile(armTable), compile(uncondTable), compile(thumb16Table), compile(thumb32Table)
	t.vfp, t.vfp8, t.neon, t.newer = compile(vfpTable), compile(vfp8Table), compile(neonTable), compile(newerTable)
	return t
})

// operands is an instruction being written.
type operands struct {
	raw, pc uint32
	thumb   bool
	inIT    bool
	cond    string
	p       *compiled
}

var condSuffix = [16]string{"eq", "ne", "hs", "lo", "mi", "pl", "vs", "vc", "hi", "ls", "ge", "lt", "gt", "le", "", ""}

func (o *operands) text(size int) string {
	t := tables()
	var in inst
	var h handler
	switch raw := o.raw; {
	case size == 2:
		if h, _ = decodeThumb16(&in, raw, o.pc, o.inIT); h != nil {
			return o.find(t.thumb16)
		}
		if raw>>8 == 0xde {
			return "udf" + o.cond + " " + hexNumber(int64(raw&0xff))
		}
		return fmt.Sprintf(".short 0x%04x", raw)
	case o.thumb:
		if h, _ = decodeThumb32(&in, raw, o.pc); h == nil {
			break
		}
		switch {
		case raw>>24&0xef == 0xef: // NEON, and the coprocessors, are ARM's
			o.raw = 0xf2000000 | raw>>28&1<<24 | raw&0xffffff
			return o.find(t.neon)
		case raw>>24 == 0xf9 && raw&(1<<20) == 0:
			o.raw = 0xf4000000 | raw&0xffffff
			return o.find(t.neon)
		case raw>>26 == 0x3b:
			return o.find(t.vfp)
		case raw>>24 == 0xfe && raw&0xc00 == 0x800 && raw&0x300 != 0:
			return o.find(t.vfp8)
		case raw>>26 == 0x3f:
			return o.find(t.newer)
		}
		return o.find(t.thumb32)
	default:
		if h, _ = decodeARM(&in, raw, o.pc); h == nil {
			break
		}
		if raw>>28 == 15 {
			if raw>>25 == 0x79 || raw&0xff100000 == 0xf4000000 {
				return o.find(t.neon)
			}
			if raw>>24 == 0xfe && raw&0xc00 == 0x800 && raw&0x300 != 0 {
				return o.find(t.vfp8)
			}
			if raw>>25 == 0x7e || raw>>24 == 0xfe {
				return o.find(t.newer)
			}
			return o.find(t.uncond)
		}
		o.cond = condSuffix[raw>>28]
		if raw>>26&3 == 3 && raw>>24&15 != 15 {
			return o.find(t.vfp)
		}
		return o.find(t.arm)
	}
	return fmt.Sprintf(".word 0x%08x", o.raw)
}

func (o *operands) find(table []compiled) string {
	for i := range table {
		if p := &table[i]; o.raw&p.mask == p.value {
			o.p = p
			return o.expand(p.text)
		}
	}
	return fmt.Sprintf(".word 0x%08x", o.raw)
}

// expand replaces the operands in a text:
//
//	<n>      a general register, by the letter of its field
//	<#i>     a field as a number; <#i*4> and <#i+1> compute with it
//	<Dn>     a vector register in the fields that VFP and NEON have for d, n and m: S, D
//	         or Q; F for S or D by bit 8, V for D or Q by bit 6, W by bit 24
//	<other>  what verbs has under that name
func (o *operands) expand(text string) string {
	var b strings.Builder
	for {
		from := strings.IndexByte(text, '<')
		if from < 0 {
			b.WriteString(text)
			return b.String()
		}
		to := from + strings.IndexByte(text[from:], '>')
		b.WriteString(text[:from])
		b.WriteString(o.verb(text[from+1 : to]))
		text = text[to+1:]
	}
}

func (o *operands) verb(v string) string {
	if fn := verbs[v]; fn != nil {
		return fn(o)
	}
	switch {
	case len(v) == 1:
		return regName(o.field(v[0]))
	case v[0] == '#':
		n := o.field(v[1])
		if len(v) > 2 {
			by, _ := strconv.Atoi(v[3:])
			if v[2] == '*' {
				n *= uint32(by)
			} else {
				n += uint32(by)
			}
		}
		return hexNumber(int64(n))
	case len(v) == 2:
		return o.vector(v[0], v[1])
	}
	panic("arm32: no operand <" + v + "> in " + o.p.text)
}

func (o *operands) field(name byte) (v uint32) {
	for _, at := range o.p.fields[name] {
		v = v<<1 | o.raw>>at&1
	}
	return v
}

func (o *operands) bit(at uint32) bool { return o.raw>>at&1 != 0 }

func (o *operands) bits(at, n uint32) uint32 { return o.raw >> at & (1<<n - 1) }

var regNames = [16]string{"r0", "r1", "r2", "r3", "r4", "r5", "r6", "r7", "r8", "r9", "r10", "r11", "r12", "sp", "lr", "pc"}

func regName(n uint32) string { return regNames[n&15] }

func hexNumber(v int64) string {
	if v < 0 {
		return fmt.Sprintf("#-0x%x", -v)
	}
	return fmt.Sprintf("#0x%x", v)
}

// vectorAt has where the four bits and the odd one of a vector register are.
var vectorAt = map[byte][2]uint32{'d': {12, 22}, 'n': {16, 7}, 'm': {0, 5}}

func (o *operands) vector(kind, which byte) string {
	at := vectorAt[which]
	switch {
	case kind == 'F' && o.bits(8, 2) == 3, kind == 'V' && !o.bit(6), kind == 'W' && !o.bit(24):
		kind = 'D'
	case kind == 'F':
		kind = 'S'
	case kind == 'V', kind == 'W':
		kind = 'Q'
	}
	switch kind {
	case 'S':
		return "s" + strconv.Itoa(int(sReg(o.raw, at[0], at[1])))
	case 'Q':
		return "q" + strconv.Itoa(int(dReg(o.raw, at[0], at[1])/2))
	}
	return "d" + strconv.Itoa(int(dReg(o.raw, at[0], at[1])))
}

// regList writes the registers of a bit mask.
func regList(mask uint32) string {
	var all []string
	for i, name := range regNames {
		if mask>>i&1 != 0 {
			all = append(all, name)
		}
	}
	return "{" + strings.Join(all, ", ") + "}"
}

// vectorList writes count registers, step apart.
func vectorList(kind string, first, count, step uint32, suffix string) string {
	var all []string
	for i := range count {
		all = append(all, fmt.Sprintf("%s%d%s", kind, first+i*step, suffix))
	}
	return "{" + strings.Join(all, ", ") + "}"
}

var shiftNames = [4]string{"lsl", "lsr", "asr", "ror"}

// shifted is a register shifted by an immediate.
func shifted(rm, typ, by uint32) string {
	switch {
	case by == 0 && typ == shLSL:
		return regName(rm)
	case by == 0 && typ == shROR:
		return regName(rm) + ", rrx"
	case by == 0:
		by = 32
	}
	return fmt.Sprintf("%s, %s #0x%x", regName(rm), shiftNames[typ], by)
}

// address writes a memory operand from the bits P, U and W that all of them have.
// off is without its sign.
func (o *operands) address(rn uint32, off string, zero, before, up, wback bool) string {
	base := regName(rn)
	if !up {
		if off[0] == '#' {
			off = "#-" + off[1:]
		} else {
			off = "-" + off
		}
	}
	switch {
	case !before:
		return fmt.Sprintf("[%s], %s", base, off)
	case wback:
		return fmt.Sprintf("[%s, %s]!", base, off)
	case zero && up:
		return "[" + base + "]"
	}
	return fmt.Sprintf("[%s, %s]", base, off)
}

// wordAddress is that of a word or a byte in ARM code.
func (o *operands) wordAddress(before, up, wback bool) string {
	if o.bit(25) {
		return o.address(o.bits(16, 4), shifted(o.bits(0, 4), o.bits(5, 2), o.bits(7, 5)), false, before, up, wback)
	}
	return o.immAddress(o.bits(16, 4), o.bits(0, 12), before, up, wback)
}

func (o *operands) immAddress(rn, off uint32, before, up, wback bool) string {
	s := o.address(rn, hexNumber(int64(off)), off == 0, before, up, wback)
	if rn == rPC && before && !wback {
		s += o.where(off, up)
	}
	return s
}

// where is a comment with a PC-relative address.
func (o *operands) where(off uint32, up bool) string {
	if !up {
		off = -off
	}
	return fmt.Sprintf(" ; 0x%x", o.ahead()&^3+off)
}

// ahead is what the instruction reads as PC.
func (o *operands) ahead() uint32 {
	if o.thumb {
		return o.pc + 4
	}
	return o.pc + 8
}

func (o *operands) puw() (before, up, wback bool) { return o.bit(24), o.bit(23), o.bit(21) }

func b2s(b bool, yes, no string) string {
	if b {
		return yes
	}
	return no
}

// verbs are the operands that take more than a field.
var verbs map[string]func(o *operands) string

func init() {
	verbs = map[string]func(o *operands) string{
		"c": func(o *operands) string { return o.cond },
		"s": func(o *operands) string { return b2s(o.bit(20), "s", "") },
		// 16-bit instructions set the flags outside IT blocks, or have a condition in them.
		"sc": func(o *operands) string { return b2s(o.inIT, o.cond, "s") },

		// Data processing.
		"dp":    func(o *operands) string { return dpNames[o.bits(21, 4)] },
		"op2":   (*operands).operand2,
		"mov":   (*operands).armMove,
		"imm16": func(o *operands) string { return hexNumber(int64(o.raw>>4&0xf000 | o.raw&0xfff)) },
		"psr":   (*operands).statusFields,
		"hint":  func(o *operands) string { return hintName(o.raw & 0xff) },
		"bfw":   func(o *operands) string { return hexNumber(int64(o.field('w')) - int64(o.field('l')) + 1) },
		"xy":    func(o *operands) string { return b2s(o.bit(5), "t", "b") + b2s(o.bit(6), "t", "b") },
		"y":     func(o *operands) string { return b2s(o.bit(6), "t", "b") },
		"par":   func(o *operands) string { return parNames[o.bits(20, 3)] + parOps[o.bits(5, 3)] },
		"rot": func(o *operands) string {
			if r := o.field('r'); r != 0 {
				return fmt.Sprintf(", ror #0x%x", r*8)
			}
			return ""
		},
		"sh": func(o *operands) string { // ", lsl #1", with the fields y and z
			return strings.TrimPrefix(shifted(0, o.field('y'), o.field('z')), "r0")
		},
		"to": func(o *operands) string { // a jump in ARM code
			return fmt.Sprintf("0x%x", o.pc+8+uint32(int32(o.raw<<8)>>6)+b2u(o.raw>>28 == 15)*(o.raw>>23&2))
		},

		"asr": func(o *operands) string { // of PKHTB, where 0 is 32
			return strings.TrimPrefix(shifted(0, shASR, o.field('z')), "r0")
		},
		"sat": func(o *operands) string { return strings.TrimPrefix(shifted(0, o.field('y')*2, o.field('z')), "r0") },
		"x":   func(o *operands) string { return b2s(o.field('x') != 0, "x", "") },
		"rnd": func(o *operands) string { return b2s(o.field('r') != 0, "r", "") },
		"barrier": func(o *operands) string {
			i := o.field('i')
			if name := barrierNames[i]; name != "" {
				return name
			}
			return hexNumber(int64(i))
		},

		// Loads and stores.
		"pair":   func(o *operands) string { r := o.field('d'); return regName(r) + ", " + regName(r+1) },
		"pairm":  func(o *operands) string { r := o.field('m'); return regName(r) + ", " + regName(r+1) },
		"pld":    func(o *operands) string { return b2s(o.bit(24), b2s(o.bit(22), "pld", "pldw"), "pli") },
		"am":     func(o *operands) string { return [4]string{"da", "", "db", "ib"}[o.bits(23, 2)] },
		"w":      func(o *operands) string { return b2s(o.bit(21), "!", "") },
		"mem":    func(o *operands) string { return o.wordAddress(o.puw()) },
		"hinted": func(o *operands) string { return o.wordAddress(true, o.bit(23), false) }, // P and W tell the hints apart
		"mem8": func(o *operands) string { // of the other sizes
			before, up, wback := o.puw()
			if o.bit(22) {
				return o.immAddress(o.bits(16, 4), o.raw>>4&0xf0|o.raw&15, before, up, wback)
			}
			return o.address(o.bits(16, 4), regName(o.raw), false, before, up, wback)
		},
		"unpriv": func(o *operands) string { return b2s(!o.bit(24) && o.bit(21), "t", "") },
		"list":   func(o *operands) string { return regList(o.raw & 0xffff) },
		"list8":  func(o *operands) string { return regList(o.raw & 0xff) },
		"off4": func(o *operands) string { // ", #4", or nothing
			if v := o.field('i'); v != 0 {
				return fmt.Sprintf(", #0x%x", v*4)
			}
			return ""
		},
		"off2": func(o *operands) string {
			if v := o.field('i'); v != 0 {
				return fmt.Sprintf(", #0x%x", v*2)
			}
			return ""
		},
		"off1": func(o *operands) string {
			if v := o.field('i'); v != 0 {
				return fmt.Sprintf(", #0x%x", v)
			}
			return ""
		},
		"at4": func(o *operands) string { return o.where(o.field('i')*4, true) },

		// Thumb.
		"alu": func(o *operands) string {
			return [16]string{"and", "eor", "lsl", "lsr", "asr", "adc", "sbc", "ror", 12: "orr", 14: "bic"}[o.field('o')]
		},
		"by":     func(o *operands) string { return hexNumber(int64(o.field('i')+31)%32 + 1) }, // 0 is 32
		"hint16": func(o *operands) string { return hintName(o.field('h')) },
		"plain":  (*operands).thumbPlain,
		"t2t": func(o *operands) string {
			return b2s(!o.bit(23) && o.bits(16, 4) != rPC && o.bits(8, 4) == 14, "t", "")
		},
		"shift": func(o *operands) string { return shiftNames[o.field('y')] },
		"txy":   func(o *operands) string { return b2s(o.bit(5), "t", "b") + b2s(o.bit(4), "t", "b") },
		"ty":    func(o *operands) string { return b2s(o.bit(4), "t", "b") },
		"t2par": func(o *operands) string {
			ops := [8]string{"add8", "add16", "asx", "", "sub8", "sub16", "sax", ""}
			return parNames[o.bits(4, 3)+1] + ops[o.bits(20, 3)]
		},
		"wbase":  func(o *operands) string { return b2s(o.raw>>o.bits(8, 3)&1 != 0, "", "!") },
		"push":   func(o *operands) string { return regList(o.raw&0xff | o.raw&0x100<<6) },
		"pop":    func(o *operands) string { return regList(o.raw&0xff | o.raw&0x100<<7) },
		"cc":     func(o *operands) string { return condSuffix[o.field('c')] },
		"b8":     func(o *operands) string { return fmt.Sprintf("0x%x", o.pc+4+uint32(int32(int8(o.raw)))*2) },
		"b11":    func(o *operands) string { return fmt.Sprintf("0x%x", o.pc+4+uint32(int32(o.raw<<21)>>20)) },
		"cbz":    func(o *operands) string { return fmt.Sprintf("0x%x", o.pc+4+o.field('i')*2) },
		"it":     (*operands).itBlock,
		"b20":    func(o *operands) string { return o.wideTarget() },
		"b24":    func(o *operands) string { return o.wideTarget() },
		"t2imm":  func(o *operands) string { v, _ := expandImm(o.raw); return hexNumber(int64(v)) },
		"t2dp":   (*operands).thumbDP,
		"t2sh":   func(o *operands) string { return shifted(o.bits(0, 4), o.bits(4, 2), o.raw>>10&0x1c|o.raw>>6&3) },
		"t2mem":  (*operands).thumbAddress,
		"t2wide": func(o *operands) string { return b2s(o.bit(23) || o.bits(6, 6) == 0 || o.bits(16, 4) == rPC, ".w", "") },
		"t2dual": func(o *operands) string {
			before, up, wback := o.puw()
			return o.immAddress(o.bits(16, 4), o.bits(0, 8)*4, before, up, wback)
		},

		// VFP and NEON.
		"sz":    func(o *operands) string { return [4]string{1: "f16", 2: "f32", 3: "f64"}[o.bits(8, 2)] },
		"nf":    func(o *operands) string { return b2s(o.bits(20, 2)&1 != 0, "f16", "f32") },
		"cf":    func(o *operands) string { return b2s(o.bit(20), "f32", "f16") },
		"cfx":   func(o *operands) string { return b2s(o.bit(23), "f32", "f16") },
		"item":  func(o *operands) string { return fmt.Sprintf("d%d[%d]", o.raw&15, o.raw>>5&1) },
		"half0": func(o *operands) string { return fmt.Sprintf("s%d[%d]", o.raw&7<<1|o.raw>>5&1, o.raw>>3&1) },
		"half1": func(o *operands) string { return fmt.Sprintf("d%d[%d]", o.raw&7, o.raw>>4&2|o.raw>>3&1) },
		"complex": func(o *operands) string {
			if o.bit(23) {
				return fmt.Sprintf("d%d[0]", dReg(o.raw, 0, 5))
			}
			return fmt.Sprintf("d%d[%d]", o.raw&15, o.raw>>5&1)
		},
		"turn":  func(o *operands) string { return hexNumber(int64(o.bits(23, 2)) * 90) },
		"turnx": func(o *operands) string { return hexNumber(int64(o.bits(20, 2)) * 90) },
		"fimm": func(o *operands) string {
			return "#" + strconv.FormatFloat(vfpNumber(o.raw>>12&0xf0|o.raw&15), 'e', 6, 64)
		},
		"fbits": func(o *operands) string {
			return hexNumber(int64(16<<o.bits(7, 1)) - int64(o.raw&15<<1|o.raw>>5&1))
		},
		"rm":     func(o *operands) string { return string("anpm"[o.bits(16, 2)]) },
		"nrm":    func(o *operands) string { return string("anpm"[o.bits(8, 2)]) },
		"crcz":   func(o *operands) string { return string("bhw"[o.bits(21, 2)]) },
		"t2crcz": func(o *operands) string { return string("bhw"[o.bits(4, 2)]) },
		"half":   func(o *operands) string { return b2s(o.bit(16), "u", "s") + b2s(o.bit(7), "32", "16") },
		"vmem":   (*operands).vfpAddress,
		"vlist":  (*operands).vfpList,
		"vlane":  (*operands).moveLane,
		"dupz":   func(o *operands) string { return b2s(o.bit(22), "8", b2s(o.bit(5), "16", "32")) },
		"dupd": func(o *operands) string {
			return b2s(o.bit(21), "q", "d") + strconv.Itoa(int(dReg(o.raw, 16, 7))>>b2u(o.bit(21)))
		},
		"Sm1":    func(o *operands) string { return "s" + strconv.Itoa(int(sReg(o.raw, 0, 5))+1) },
		"vorr":   (*operands).vorr,
		"fs":     func(o *operands) string { return b2s(o.bit(10), "f", "s") },
		"fi":     func(o *operands) string { return b2s(o.bit(10), "f", "i") },
		"mzn":    func(o *operands) string { return hexNumber(8 << o.bits(18, 2)) },
		"u":      func(o *operands) string { return b2s(o.bit(24), "u", "s") },
		"z":      func(o *operands) string { return strconv.Itoa(8 << o.bits(20, 2)) },
		"z2":     func(o *operands) string { return strconv.Itoa(16 << o.bits(20, 2)) },
		"mz":     func(o *operands) string { return strconv.Itoa(8 << o.bits(18, 2)) },
		"mz2":    func(o *operands) string { return strconv.Itoa(16 << o.bits(18, 2)) },
		"iz":     func(o *operands) string { return strconv.Itoa(int(o.shiftSize())) },
		"iz2":    func(o *operands) string { return strconv.Itoa(int(o.shiftSize()) * 2) },
		"shl":    func(o *operands) string { return hexNumber(int64(o.bits(16, 6) & (o.shiftSize() - 1))) },
		"shr":    func(o *operands) string { s := o.shiftSize(); return hexNumber(int64(s - o.bits(16, 6)&(s-1))) },
		"scalar": (*operands).scalarOperand,
		"vimm":   (*operands).neonImmediate,
		"tbl":    func(o *operands) string { return vectorList("d", uint32(dReg(o.raw, 16, 7)), o.bits(8, 2)+1, 1, "") },
		"dup":    (*operands).dupLane,
		"elems":  (*operands).elements,
	}
}

func b2u(b bool) uint32 { return uint32(b2i(b)) }

var dpNames = [16]string{"and", "eor", "sub", "rsb", "add", "adc", "sbc", "rsc", "tst", "teq", "cmp", "cmn", "orr", "mov", "bic", "mvn"}

func (o *operands) operand2() string {
	switch {
	case o.bit(25):
		by := o.bits(8, 4) * 2
		v := o.raw & 0xff
		return hexNumber(int64(v>>by | v<<(32-by)))
	case o.bit(4):
		return fmt.Sprintf("%s, %s %s", regName(o.raw), shiftNames[o.bits(5, 2)], regName(o.bits(8, 4)))
	}
	return shifted(o.bits(0, 4), o.bits(5, 2), o.bits(7, 5))
}

// armMove is a MOV of a register. Those that shift have names of their own.
func (o *operands) armMove() string {
	flags, rd, rm := b2s(o.bit(20), "s", "")+o.cond, regName(o.bits(12, 4)), regName(o.raw)
	typ, by := o.bits(5, 2), o.bits(7, 5)
	switch {
	case o.bit(4):
		return fmt.Sprintf("%s%s %s, %s, %s", shiftNames[typ], flags, rd, rm, regName(o.bits(8, 4)))
	case by == 0 && typ == shLSL:
		return fmt.Sprintf("mov%s %s, %s", flags, rd, rm)
	case by == 0 && typ == shROR:
		return fmt.Sprintf("rrx%s %s, %s", flags, rd, rm)
	case by == 0:
		by = 32
	}
	return fmt.Sprintf("%s%s %s, %s, #0x%x", shiftNames[typ], flags, rd, rm, by)
}

func (o *operands) statusFields() string {
	mask := o.field('f')
	switch mask {
	case 8:
		return "apsr_nzcvq"
	case 4:
		return "apsr_g"
	case 12:
		return "apsr_nzcvqg"
	}
	s := "cpsr_"
	for i, f := range []string{"f", "s", "x", "c"} {
		if mask>>(3-i)&1 != 0 {
			s += f
		}
	}
	return s
}

var barrierNames = [16]string{2: "oshst", 3: "osh", 6: "nshst", 7: "nsh", 10: "ishst", 11: "ish", 14: "st", 15: "sy"}

func hintName(n uint32) string {
	if n>>4 == 15 {
		return fmt.Sprintf("dbg #0x%x", n&15)
	}
	if names := [...]string{"nop", "yield", "wfe", "wfi", "sev", "sevl"}; int(n) < len(names) {
		return names[n]
	}
	return fmt.Sprintf("hint #0x%x", n)
}

var (
	parNames = [8]string{1: "s", 2: "q", 3: "sh", 5: "u", 6: "uq", 7: "uh"}
	parOps   = [8]string{"add16", "asx", "sax", "sub16", "add8", "", "", "sub8"}
)

// ---- Thumb

func (o *operands) itBlock() string {
	cond, mask := o.bits(4, 4), o.bits(0, 4)
	s := "it"
	for at := uint32(3); mask&(1<<at-1) != 0; at-- {
		s += b2s(mask>>at&1 == cond&1, "t", "e")
	}
	return s + " " + b2s(cond == 14, "al", condSuffix[cond])
}

func (o *operands) wideTarget() string {
	var in inst
	decodeThumbBranch(&in, o.raw, o.pc)
	return fmt.Sprintf("0x%x", in.imm&^1)
}

// thumbDP is a data-processing instruction of 32 bits, with an immediate or with a
// shifted register.
func (o *operands) thumbDP() string {
	op, rn, rd := o.bits(21, 4), o.bits(16, 4), o.bits(8, 4)
	imm := !o.bit(27) || o.raw>>28 == 15
	name := [16]string{"and", "bic", "orr", "orn", "eor", "", "", "", "add", "", "adc", "sbc", "", "sub", "rsb", ""}[op]
	src := o.verb("t2sh")
	if imm {
		src = o.verb("t2imm")
	}
	flags := b2s(o.bit(20), "s", "") + o.cond
	switch {
	case rd == rPC:
		name = map[uint32]string{0: "tst", 4: "teq", 8: "cmn", 13: "cmp"}[op]
		return fmt.Sprintf("%s%s.w %s, %s", name, o.cond, regName(rn), src)
	case rn == rPC && op == 2 && !imm:
		typ, by := o.bits(4, 2), o.raw>>10&0x1c|o.raw>>6&3
		if by == 0 && typ == shROR {
			return fmt.Sprintf("rrx%s %s, %s", flags, regName(rd), regName(o.raw))
		}
		if by != 0 || typ != shLSL {
			return fmt.Sprintf("%s%s.w %s, %s", shiftNames[typ], flags, regName(rd), strings.Replace(src, " "+shiftNames[typ], "", 1))
		}
		return fmt.Sprintf("mov%s.w %s, %s", flags, regName(rd), src)
	case rn == rPC && op == 2:
		return fmt.Sprintf("mov%s.w %s, %s", flags, regName(rd), src)
	case rn == rPC && op == 3:
		return fmt.Sprintf("mvn%s%s %s, %s", flags, b2s(imm, "", ".w"), regName(rd), src)
	case !imm && op != 3 && op != 14, imm && (op == 8 || op >= 13): // where there is a short one
		flags += ".w"
	}
	return fmt.Sprintf("%s%s %s, %s, %s", name, flags, regName(rd), regName(rn), src)
}

// thumbPlain is the rest of what has an immediate.
func (o *operands) thumbPlain() string {
	if !o.bit(25) {
		return o.thumbDP()
	}
	rn, rd := o.bits(16, 4), regName(o.bits(8, 4))
	n := regName(rn)
	imm12 := o.raw>>15&0x800 | o.raw>>4&0x700 | o.raw&0xff
	lsb, low := o.raw>>10&0x1c|o.raw>>6&3, o.bits(0, 5)
	op := o.bits(20, 5)
	switch op {
	case 0, 10:
		if rn == rPC {
			s := hexNumber(int64(imm12))
			if op == 10 {
				s = "#-" + s[1:]
			}
			return fmt.Sprintf("adr%s.w %s, %s%s", o.cond, rd, s, o.where(imm12, op == 0))
		}
		return fmt.Sprintf("%s%s %s, %s, #0x%x", b2s(op == 0, "addw", "subw"), o.cond, rd, n, imm12)
	case 4, 12:
		return fmt.Sprintf("%s%s %s, #0x%x", b2s(op == 4, "movw", "movt"), o.cond, rd, rn<<12|imm12)
	case 16, 18, 24, 26:
		name, to := "ssat", low+1
		if op >= 24 {
			name, to = "usat", low
		}
		if op&2 != 0 && lsb == 0 {
			return fmt.Sprintf("%s16%s %s, #0x%x, %s", name, o.cond, rd, to, n)
		}
		return fmt.Sprintf("%s%s %s, #0x%x, %s", name, o.cond, rd, to, shifted(rn, op&2, lsb))
	case 20, 28:
		return fmt.Sprintf("%s%s %s, %s, #0x%x, #0x%x", b2s(op == 20, "sbfx", "ubfx"), o.cond, rd, n, lsb, low+1)
	}
	if rn == rPC {
		return fmt.Sprintf("bfc%s %s, #0x%x, #0x%x", o.cond, rd, lsb, low-lsb+1)
	}
	return fmt.Sprintf("bfi%s %s, %s, #0x%x, #0x%x", o.cond, rd, n, lsb, low-lsb+1)
}

func (o *operands) thumbAddress() string {
	rn := o.bits(16, 4)
	switch {
	case rn == rPC:
		return o.immAddress(rn, o.bits(0, 12), true, o.bit(23), false)
	case o.bit(23):
		return o.immAddress(rn, o.bits(0, 12), true, true, false)
	case o.bit(11):
		return o.immAddress(rn, o.bits(0, 8), o.bit(10), o.bit(9), o.bit(8))
	}
	return fmt.Sprintf("[%s, %s]", regName(rn), shifted(o.bits(0, 4), shLSL, o.bits(4, 2)))
}

// ---- VFP and NEON

func vfpNumber(imm8 uint32) float64 {
	v := float64(16+imm8&15) / 16
	if e := int(imm8 >> 4 & 7); e < 4 {
		v *= float64(int(2) << e)
	} else {
		v /= float64(int(1) << (7 - e))
	}
	if imm8&0x80 != 0 {
		return -v
	}
	return v
}

func (o *operands) vfpAddress() string {
	scale := uint32(4)
	if o.bits(8, 2) == 1 {
		scale = 2
	}
	return o.immAddress(o.bits(16, 4), o.bits(0, 8)*scale, true, o.bit(23), false)
}

func (o *operands) vfpList() string {
	n := o.bits(0, 8)
	if o.bit(8) {
		return vectorList("d", uint32(dReg(o.raw, 12, 22)), n/2, 1, "")
	}
	return vectorList("s", uint32(sReg(o.raw, 12, 22)), n, 1, "")
}

// moveLane is the ".16 d1[2]" of a VMOV of a lane, in two parts: see the table.
func (o *operands) moveLane() string {
	lane := o.bits(21, 2)<<2 | o.bits(5, 2)
	size, at := "32", lane>>2
	switch {
	case lane&8 != 0:
		size, at = "8", lane&7
	case lane&1 != 0:
		size, at = "16", lane>>1&3
	}
	reg := fmt.Sprintf("d%d[%d]", dReg(o.raw, 16, 7), at)
	if !o.bit(20) {
		return fmt.Sprintf(".%s %s, %s", size, reg, regName(o.bits(12, 4)))
	}
	if size != "32" {
		size = b2s(o.bit(23), "u", "s") + size
	}
	return fmt.Sprintf(".%s %s, %s", size, regName(o.bits(12, 4)), reg)
}

// shiftSize is the size of the lanes of a shift by an immediate.
func (o *operands) shiftSize() uint32 {
	switch {
	case o.bit(7):
		return 64
	case o.bit(21):
		return 32
	case o.bit(20):
		return 16
	}
	return 8
}

func (o *operands) scalarOperand() string {
	m := uint32(dReg(o.raw, 0, 5))
	if o.bits(20, 2) == 1 {
		return fmt.Sprintf("d%d[%d]", m&7, m>>3)
	}
	return fmt.Sprintf("d%d[%d]", m&15, m>>4)
}

// vorr of a register with itself is how one is copied.
func (o *operands) vorr() string {
	d, n, m := o.vector('V', 'd'), o.vector('V', 'n'), o.vector('V', 'm')
	if n == m {
		return fmt.Sprintf("vmov%s %s, %s", o.cond, d, m)
	}
	return fmt.Sprintf("vorr%s %s, %s, %s", o.cond, d, n, m)
}

func (o *operands) dupLane() string {
	lane, size := o.bits(16, 4), uint32(8)
	for lane&1 == 0 {
		lane, size = lane>>1, size*2
	}
	return fmt.Sprintf(".%d %s, d%d[%d]", size, o.vector('V', 'd'), dReg(o.raw, 0, 5), lane>>1)
}

func (o *operands) neonImmediate() string {
	v := uint64(o.raw>>17&0x80 | o.raw>>12&0x70 | o.raw&15)
	mode, op := o.bits(8, 4), o.bit(5)
	name, size := b2s(op, "vmvn", "vmov"), "i32"
	if mode < 12 && mode&1 != 0 {
		name = b2s(op, "vbic", "vorr")
	}
	switch {
	case mode < 8:
		v <<= mode >> 1 * 8
	case mode < 12:
		v, size = v<<(mode>>1&1*8), "i16"
	case mode < 14:
		s := (mode&1 + 1) * 8
		v = v<<s | (1<<s - 1)
	case mode == 14 && !op:
		size = "i8"
	case mode == 14:
		name, size = "vmov", "i64"
		bits := v
		v = 0
		for k := range 8 {
			v |= bits >> k & 1 * 0xff << (8 * k)
		}
	default:
		return fmt.Sprintf("vmov%s.f32 %s, #%s", o.cond, o.vector('V', 'd'), strconv.FormatFloat(vfpNumber(uint32(v)), 'e', 6, 64))
	}
	return fmt.Sprintf("%s%s.%s %s, #0x%x", name, o.cond, size, o.vector('V', 'd'), v)
}

// elements is VLD1 to VLD4, and VST.
func (o *operands) elements() string {
	name := b2s(o.bit(21), "vld", "vst")
	first := uint32(dReg(o.raw, 12, 22))
	var count, regs, step, size, align uint32
	suffix := ""
	switch {
	case !o.bit(23): // whole registers
		how := map[uint32][3]uint32{0: {4, 4, 1}, 1: {4, 4, 2}, 4: {3, 3, 1}, 5: {3, 3, 2}, 8: {2, 2, 1}, 9: {2, 2, 2}, 3: {2, 4, 1},
			7: {1, 1, 1}, 10: {1, 2, 1}, 6: {1, 3, 1}, 2: {1, 4, 1}}[o.bits(8, 4)]
		count, regs, step = how[0], how[1], how[2]
		size = 8 << o.bits(6, 2)
		if a := o.bits(4, 2); a != 0 {
			align = 32 << a
		}
	case o.bits(10, 2) == 3: // one element to all lanes
		count, suffix = o.bits(8, 2)+1, "[]"
		size, step = 8<<o.bits(6, 2), 1+o.bits(5, 1)
		regs = count
		if count == 1 {
			regs, step = step, 1
		}
		if o.bit(4) {
			align = size * count
			if count == 4 && size == 32 {
				align = 64
			}
		}
		if size == 64 {
			size, align = 32, 128
		}
	default: // one lane
		count = o.bits(8, 2) + 1
		regs = count
		z, ia := o.bits(10, 2), o.bits(4, 4)
		size = 8 << z
		suffix = fmt.Sprintf("[%d]", ia>>(z+1))
		step = 1
		if z != 0 {
			step += ia >> z & 1
		}
		switch {
		case count == 1 && z == 2:
			align = ia & 3 / 3 * 32
		case count == 4 && z == 2:
			if ia&3 != 0 {
				align = 32 << (ia & 3)
			}
		case ia&1 != 0:
			align = size * count
		}
	}
	base := regName(o.bits(16, 4))
	if align != 0 {
		base += fmt.Sprintf(":%d", align)
	}
	after := ""
	switch rm := o.bits(0, 4); rm {
	case 13:
		after = "!"
	case 15:
	default:
		after = ", " + regName(rm)
	}
	return fmt.Sprintf("%s%d%s.%d %s, [%s]%s", name, count, o.cond, size, vectorList("d", first, regs, step, suffix), base, after)
}
