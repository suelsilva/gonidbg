// Package arm32 is a pure-Go user-mode CPU for 32-bit Android libraries: ARM and
// Thumb-2 with VFPv4 and NEON, of ARMv7-A and what ARMv8-A added to it. It is the
// sibling of package arm64 and works the same way, a page of decoded instructions at a
// time, over the same Memory.
//
// Where the architecture leaves a result undefined, it does whatever is simplest.
// What it must do is checked against package ref, recorded outside it.
package arm32

import (
	"encoding/binary"
	"fmt"
	"sync/atomic"

	"github.com/suelsilva/gonidbg/internal/arm64"
)

// Register slots. R has 256 so that a uint8 index needs no bounds check.
const (
	rSP   = 13
	rLR   = 14
	rPC   = 15 // what an instruction reads as PC, set for those that do
	rZero = 16 // always 0
)

// CPU is one hardware thread. Its address space is Mem, below 4 GiB.
type CPU struct {
	R     [256]uint32 // R0 to R12, SP, LR. See PC for the program counter
	PC    uint64      // address of the next instruction, without the Thumb bit
	Thumb bool
	NZCV  uint32 // bits 31..28
	Q     uint32 // bit 27, saturation happened
	GE    uint32 // bits 19..16
	FPSCR uint32
	D     [32]uint64

	TPIDRURO uint32 // the thread pointer, where bionic keeps its TLS
	TPIDRURW uint32

	Mem *arm64.Memory

	it     uint8 // ITSTATE: condition and mask of the IT block being run, or 0
	itPrev uint8 // what it was before the instruction being run

	excl struct { // exclusive monitor, as in arm64: address and value must match
		addr uint32
		val  uint64
		size int // 0: none
	}

	icount   uint64
	batchEnd uint64

	arm      *[arm64.PageSize / 4]inst // the page being executed
	thumb    *[arm64.PageSize / 2]inst
	pages    [64]cachedPage
	pagesGen uint64

	stopReq     atomic.Bool
	running     int
	codeHooks   []*codeHook
	intrHooks   []*intrHook
	fetchHooked bool // some code hook covers the page being executed
}

// decoded is what this package keeps in an arm64.CodePage.
type decoded struct {
	arm   *[arm64.PageSize / 4]inst
	thumb *[arm64.PageSize / 2]inst
}

type cachedPage struct {
	vpn  uint64
	code *decoded
}

type handler func(*CPU, *inst)

// inst is one decoded instruction, 32 bytes. What the fields mean is up to the
// handler. fn is what the run loop calls: the handler itself, or something that
// has to happen before fn2, the handler.
type inst struct {
	fn, fn2        handler
	imm, imm2      uint32
	rd, rn, rm, ra uint8
	typ, amt       uint8 // shift of rm
	cond           uint8 // itSlot: decoded for its place in an IT block
	n              uint8 // bytes
}

const itSlot = 0xff

// Context is the register state.
type Context struct {
	r                  [15]uint32
	pc                 uint64
	thumb              bool
	nzcv, q, ge, fpscr uint32
	d                  [32]uint64
	tpidruro, tpidrurw uint32
	it                 uint8
	excl               struct {
		addr uint32
		val  uint64
		size int
	}
	icount uint64
}

type codeHook struct {
	begin, end uint64
	fn         func(addr uint64, size uint32)
}

type intrHook struct{ fn func(intno uint32) }

// New returns a CPU with an empty address space.
func New() *CPU {
	c := &CPU{}
	c.Mem = arm64.NewMemory(&c.PC)
	return c
}

func (c *CPU) SaveContext() *Context {
	x := &Context{pc: c.PC, thumb: c.Thumb, nzcv: c.NZCV, q: c.Q, ge: c.GE, fpscr: c.FPSCR, d: c.D,
		tpidruro: c.TPIDRURO, tpidrurw: c.TPIDRURW, it: c.it, excl: c.excl, icount: c.icount}
	copy(x.r[:], c.R[:15])
	return x
}

func (c *CPU) RestoreContext(x *Context) {
	copy(c.R[:15], x.r[:])
	c.PC, c.Thumb, c.NZCV, c.Q, c.GE, c.FPSCR, c.D = x.pc, x.thumb, x.nzcv, x.q, x.ge, x.fpscr, x.d
	c.TPIDRURO, c.TPIDRURW, c.it, c.excl, c.icount = x.tpidruro, x.tpidrurw, x.it, x.excl, x.icount
	c.batchEnd = 0
}

// CPSR as the kernel shows it, with the mode, Thumb and IT bits.
func (c *CPU) CPSR() uint32 {
	v := c.NZCV | c.Q | c.GE | 0x10
	if c.Thumb {
		v |= 1 << 5
	}
	return v | uint32(c.it&3)<<25 | uint32(c.it>>2)<<10
}

func (c *CPU) SetCPSR(v uint32) {
	c.NZCV, c.Q, c.GE = v&0xf0000000, v&(1<<27), v&0xf0000
	c.Thumb = v&(1<<5) != 0
	c.it = uint8(v>>25&3 | v>>10&0x3f<<2)
	c.batchEnd = 0
}

// At is PC with the Thumb bit, as a function pointer has it.
func (c *CPU) At() uint32 {
	if c.Thumb {
		return uint32(c.PC) | 1
	}
	return uint32(c.PC)
}

// GoTo makes a pointer like that the next instruction. Going to where it already is
// changes nothing, not even in the middle of an IT block.
func (c *CPU) GoTo(to uint32) {
	if to == c.At() {
		return
	}
	c.it = 0
	c.exchange(to)
}

func (c *CPU) InsnCount() uint64 { return c.icount }

// Stop asks a running Run to return before the next instruction.
func (c *CPU) Stop() { c.stopReq.Store(true) }

// Release drops the address space, the decoded instructions and every hook.
func (c *CPU) Release() {
	c.Mem.Reset()
	c.arm, c.thumb, c.pages, c.pagesGen = nil, nil, [64]cachedPage{}, 0
	c.codeHooks, c.intrHooks = nil, nil
}

// AddCodeHook calls fn before each instruction in [begin, end] (begin > end:
// every instruction). If fn changes PC or calls Stop, that one is not executed.
func (c *CPU) AddCodeHook(begin, end uint64, fn func(addr uint64, size uint32)) func() {
	h := &codeHook{begin, end, fn}
	c.codeHooks = append(c.codeHooks, h)
	c.batchEnd = 0
	c.Mem.StopExecuting()
	return func() {
		c.codeHooks = without(c.codeHooks, h)
		c.Mem.StopExecuting()
	}
}

// AddInterruptHook calls fn for SVC (arm64.ExcpSWI, PC past it) and BKPT
// and HLT (arm64.ExcpBKPT and ExcpHLT, PC on it).
func (c *CPU) AddInterruptHook(fn func(intno uint32)) func() {
	h := &intrHook{fn}
	c.intrHooks = append(c.intrHooks, h)
	return func() { c.intrHooks = without(c.intrHooks, h) }
}

// without returns a copy, since a hook may remove itself while the list is used.
func without[T comparable](list []T, one T) []T {
	out := make([]T, 0, len(list))
	for _, x := range list {
		if x != one {
			out = append(out, x)
		}
	}
	return out
}

type stopSignal struct{}

// Error is an exception nothing handles.
type Error struct{ msg string }

func (e *Error) Error() string { return e.msg }

// stopCheckBatch is how many instructions run between reads of the stop flag.
const stopCheckBatch = 512

// Run executes from PC until PC == until, count instructions have retired
// (count > 0), Stop is called, or an error occurs. A hook may call it again.
func (c *CPU) Run(until, count uint64) (err error) {
	c.stopReq.Store(false)
	c.running++
	c.itPrev = c.it
	defer func() {
		c.running--
		if c.running > 0 {
			c.stopReq.Store(false)
		}
		if r := recover(); r != nil {
			switch e := r.(type) {
			case *arm64.Fault:
				err = e
			case *arm64.UndefinedError:
				err = e
			case *Error:
				err = e
			case stopSignal:
				return
			default:
				panic(r)
			}
			c.it = c.itPrev // the instruction that failed has not run
		}
	}()
	limit := ^uint64(0)
	if count != 0 && c.icount+count > c.icount {
		limit = c.icount + count
	}
	for !c.stopReq.Load() {
		c.batchEnd = min(c.icount+stopCheckBatch, limit)
		c.Mem.StopExecuting() // the mode may have changed
		var done bool
		switch {
		case len(c.codeHooks) != 0 || c.it != 0:
			done = c.step(until)
		case c.Thumb:
			done = c.runThumb(until)
		default:
			done = c.runARM(until)
		}
		if done || c.icount >= limit {
			return nil
		}
	}
	return nil
}

func (c *CPU) runARM(until uint64) bool {
	m := c.Mem
	for c.icount < c.batchEnd {
		pc := c.PC
		if pc == until {
			return true
		}
		if !m.Executing(pc >> arm64.PageBits) {
			c.fetch(pc)
		}
		in := &c.arm[pc>>2&(arm64.PageSize/4-1)]
		in.fn(c, in)
		c.icount++
	}
	return false
}

func (c *CPU) runThumb(until uint64) bool {
	m := c.Mem
	for c.icount < c.batchEnd {
		pc := c.PC
		if pc == until {
			return true
		}
		if !m.Executing(pc >> arm64.PageBits) {
			c.fetch(pc)
		}
		in := &c.thumb[pc>>1&(arm64.PageSize/2-1)]
		in.fn(c, in)
		c.icount++
	}
	return false
}

// step is the slow loop: one instruction at a time, in any mode, with code hooks
// and inside IT blocks.
func (c *CPU) step(until uint64) bool {
	for c.icount < c.batchEnd {
		pc := c.PC
		if pc == until {
			return true
		}
		if len(c.codeHooks) == 0 && c.it == 0 {
			return false // back to the fast ones
		}
		c.Mem.StopExecuting() // the mode may have changed, and hooks do anything
		c.fetch(pc)
		if c.fetchHooked {
			size := uint32(4)
			if c.Thumb && !wide(c.half(pc)) {
				size = 2
			}
			thumb := c.Thumb
			for _, h := range c.codeHooks {
				if h.begin > h.end || pc >= h.begin && pc <= h.end {
					h.fn(pc, size)
				}
			}
			if c.stopReq.Load() {
				return true
			}
			if c.PC != pc || c.Thumb != thumb {
				continue
			}
			c.Mem.StopExecuting()
			c.fetch(pc)
		}
		batch := c.batchEnd
		switch {
		case c.it != 0:
			c.stepIT()
		case c.Thumb:
			in := &c.thumb[pc>>1&(arm64.PageSize/2-1)]
			in.fn(c, in)
		default:
			in := &c.arm[pc>>2&(arm64.PageSize/4-1)]
			in.fn(c, in)
		}
		c.batchEnd = batch
		c.icount++
	}
	return false
}

// fetch makes arm or thumb the page of pc.
func (c *CPU) fetch(pc uint64) {
	vpn := pc >> arm64.PageBits
	c.fetchHooked = false
	for _, h := range c.codeHooks {
		if h.begin > h.end || h.begin <= pc|(arm64.PageSize-1) && h.end >= vpn<<arm64.PageBits {
			c.fetchHooked = true
			break
		}
	}
	if gen := c.Mem.CodeGen(); gen != c.pagesGen {
		c.pages, c.pagesGen = [64]cachedPage{}, gen
	}
	e := &c.pages[vpn%64]
	if e.code == nil || e.vpn != vpn {
		cp := c.Mem.Execute(pc, 4)
		d, ok := cp.Decoded.(*decoded)
		if !ok {
			d = &decoded{}
			cp.Decoded = d
		}
		*e = cachedPage{vpn, d}
	}
	c.Mem.Resume(vpn)
	d := e.code
	if c.Thumb && d.thumb == nil {
		d.thumb = new([arm64.PageSize / 2]inst)
		*d.thumb = blankThumb
	} else if !c.Thumb && d.arm == nil {
		d.arm = new([arm64.PageSize / 4]inst)
		*d.arm = blankARM
	}
	c.arm, c.thumb = d.arm, d.thumb
}

var (
	blankARM   [arm64.PageSize / 4]inst
	blankThumb [arm64.PageSize / 2]inst
)

func init() {
	for i := range blankARM {
		blankARM[i].fn = opDecodeARM
	}
	for i := range blankThumb {
		blankThumb[i].fn = opDecodeThumb
	}
}

// half reads a halfword of code. It leaves Memory executing the page of c.PC.
func (c *CPU) half(pc uint64) uint16 {
	b := c.Mem.Execute(pc, 2).Bytes()
	c.Mem.Resume(c.PC >> arm64.PageBits)
	return binary.LittleEndian.Uint16(b[pc&(arm64.PageSize-1):])
}

func (c *CPU) word(pc uint64) uint32 { return uint32(c.half(pc)) | uint32(c.half(pc+2))<<16 }

// wide reports whether hw is the first half of a 32-bit Thumb instruction.
func wide(hw uint16) bool { return hw>>11 >= 0b11101 }

func opDecodeARM(c *CPU, in *inst) {
	pc := c.PC
	raw := c.word(pc)
	*in = inst{n: 4}
	h, readsPC := decodeARM(in, raw, uint32(pc))
	if h == nil {
		h = opUndef
	}
	cond := uint8(raw >> 28)
	switch {
	case cond < 14 && in.cond == 0:
		in.cond, in.fn, in.fn2 = cond, opCond, h
	case readsPC:
		in.fn, in.fn2 = opWithPC, h
	default:
		in.fn = h
	}
	in.fn(c, in)
}

// opCond runs fn2 if the condition holds.
func opCond(c *CPU, i *inst) {
	if condTab[i.cond&15]>>(c.NZCV>>28)&1 == 0 {
		c.PC += 4
		return
	}
	c.R[rPC] = uint32(c.PC) + 8
	i.fn2(c, i)
}

// opWithPC runs fn2, which reads PC as a register.
func opWithPC(c *CPU, i *inst) {
	c.R[rPC] = uint32(c.PC) + 8
	i.fn2(c, i)
}

func opWithPCThumb(c *CPU, i *inst) {
	c.R[rPC] = uint32(c.PC) + 4
	i.fn2(c, i)
}

func opDecodeThumb(c *CPU, in *inst) {
	var across inst
	if c.PC&(arm64.PageSize-1) == arm64.PageSize-2 {
		in = &across // may depend on the next page: decoded every time
	}
	h, readsPC := c.decodeThumbAt(in, false)
	in.fn = h
	if readsPC {
		in.fn, in.fn2 = opWithPCThumb, h
	}
	in.fn(c, in)
}

func (c *CPU) decodeThumbAt(in *inst, inIT bool) (h handler, readsPC bool) {
	pc := c.PC
	hw := c.half(pc)
	if wide(hw) {
		*in = inst{n: 4}
		h, readsPC = decodeThumb32(in, uint32(hw)<<16|uint32(c.half(pc+2)), uint32(pc))
	} else {
		*in = inst{n: 2}
		h, readsPC = decodeThumb16(in, uint32(hw), uint32(pc), inIT)
	}
	if h == nil {
		h = opUndef
	}
	return h, readsPC
}

// opIT starts an IT block, and runs it if nothing has to happen in between.
func opIT(c *CPU, i *inst) {
	c.it = uint8(i.imm)
	c.PC += 2
	if len(c.codeHooks) != 0 || c.icount+5 > c.batchEnd {
		c.batchEnd = 0 // step takes over
		return
	}
	for c.it != 0 {
		if !c.Mem.Executing(c.PC >> arm64.PageBits) {
			c.fetch(c.PC)
		}
		c.stepIT()
		c.icount++
	}
}

// stepIT runs the next instruction of an IT block. There it may mean another
// thing than outside: most 16-bit ones do not set flags. So its slot is decoded
// for one of the two, and says which.
func (c *CPU) stepIT() {
	in := &c.thumb[c.PC>>1&(arm64.PageSize/2-1)]
	if in.cond != itSlot {
		var across inst
		if c.PC&(arm64.PageSize-1) == arm64.PageSize-2 {
			in = &across
		}
		h, _ := c.decodeThumbAt(in, true)
		in.fn, in.fn2, in.cond = opDecodeThumb, h, itSlot
	}
	c.itPrev = c.it
	cond := c.it >> 4
	if c.it&7 == 0 {
		c.it = 0
	} else {
		c.it = c.it&0xe0 | c.it<<1&0x1f
	}
	if condTab[cond]>>(c.NZCV>>28)&1 == 0 {
		c.PC += uint64(in.n)
	} else {
		c.R[rPC] = uint32(c.PC) + 4
		in.fn2(c, in)
	}
	c.itPrev = c.it
}

func opUndef(c *CPU, _ *inst) {
	raw := uint32(0)
	if !c.Thumb {
		raw = c.word(c.PC)
	} else if raw = uint32(c.half(c.PC)); wide(uint16(raw)) {
		raw = raw<<16 | uint32(c.half(c.PC+2))
	}
	panic(&arm64.UndefinedError{PC: c.PC, Insn: raw})
}

// raise delivers an exception to the interrupt hooks.
func (c *CPU) raise(intno uint32) {
	if len(c.intrHooks) == 0 {
		panic(&Error{fmt.Sprintf("unhandled exception %d at pc=0x%x", intno, c.PC)})
	}
	thumb := c.Thumb
	for _, h := range c.intrHooks {
		h.fn(intno)
	}
	c.Mem.StopExecuting()
	if c.Thumb != thumb {
		c.batchEnd = 0
	}
	if c.stopReq.Load() {
		panic(stopSignal{})
	}
}

// ---- branches

// jump goes to an address in the current mode.
func (c *CPU) jump(to uint32) {
	if c.Thumb {
		c.PC = uint64(to &^ 1)
	} else {
		c.PC = uint64(to &^ 3)
	}
}

// exchange goes to an address whose bit 0 says the mode.
func (c *CPU) exchange(to uint32) {
	if thumb := to&1 != 0; thumb != c.Thumb {
		c.Thumb = thumb
		c.batchEnd = 0 // on to the other loop
	}
	c.jump(to)
}

// next is the address after this instruction, as BL leaves it in LR.
func (c *CPU) next(i *inst) uint32 {
	to := uint32(c.PC) + uint32(i.n)
	if c.Thumb {
		to |= 1
	}
	return to
}

func opB(c *CPU, i *inst) { c.PC = uint64(i.imm) }

func opBcond(c *CPU, i *inst) {
	if condTab[i.cond&15]>>(c.NZCV>>28)&1 != 0 {
		c.PC = uint64(i.imm)
		return
	}
	c.PC += uint64(i.n)
}

func opBL(c *CPU, i *inst) {
	c.R[rLR] = c.next(i)
	c.PC = uint64(i.imm)
}

// opBLXimm always changes mode; imm has the Thumb bit.
func opBLXimm(c *CPU, i *inst) {
	c.R[rLR] = c.next(i)
	c.exchange(i.imm)
}

func opBX(c *CPU, i *inst) { c.exchange(c.R[i.rm]) }

func opBLXreg(c *CPU, i *inst) {
	to := c.R[i.rm]
	c.R[rLR] = c.next(i)
	c.exchange(to)
}

func opCBZ(c *CPU, i *inst) {
	if (c.R[i.rn] == 0) == (i.imm2 == 0) {
		c.PC = uint64(i.imm)
		return
	}
	c.PC += 2
}

// opTableBranch is TBB and TBH.
func opTableBranch(c *CPU, i *inst) {
	var n uint32
	if i.imm != 0 {
		n = uint32(c.Mem.Read16(uint64(c.R[i.rn] + c.R[i.rm]<<1)))
	} else {
		n = uint32(c.Mem.Read8(uint64(c.R[i.rn] + c.R[i.rm])))
	}
	c.PC = uint64(uint32(c.PC) + 4 + 2*n)
}

func opSVC(c *CPU, i *inst) {
	c.PC += uint64(i.n)
	c.raise(arm64.ExcpSWI)
}

func opBKPT(c *CPU, _ *inst) { c.raise(arm64.ExcpBKPT) }

func opNop(c *CPU, i *inst) { c.PC += uint64(i.n) }

func opClrex(c *CPU, i *inst) {
	c.excl.size = 0
	c.PC += uint64(i.n)
}
