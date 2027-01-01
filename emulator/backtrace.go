package emulator

import (
	"fmt"
	"math/bits"
	"strings"

	"github.com/suelsilva/gonidbg/internal/arm64"
	"github.com/suelsilva/gonidbg/internal/emu"
	"github.com/suelsilva/gonidbg/internal/loader"
	"github.com/suelsilva/gonidbg/internal/unwind"
)

// StackFrame is a function that has not returned yet.
type StackFrame struct {
	// PC is where it is: the next instruction to run of the innermost one, and where the
	// call that it made returns to of the others. It is without the Thumb bit.
	PC uint64
	SP uint64
	// Symbol is PC as module!name+0x12.
	Symbol string
	// Signal is true if it did not call the one before: a signal came.
	Signal bool
}

func (f StackFrame) String() string { return fmt.Sprintf("0x%08x  %s", f.PC, f.Symbol) }

// maxFrames ends the search in a stack that goes round in circles.
const maxFrames = 256

// Backtrace gives the functions that the running thread is in, the innermost first. It is
// for hooks and for functions of the host. They come from the tables for exceptions of the
// libraries, and from the frame records where a library has no table for a function.
func (e *Emulator) Backtrace() []StackFrame {
	var out []StackFrame
	e.unwindStack(func(s *unwind.State, signal bool) {
		at := s.R[unwind.PC]
		f := StackFrame{PC: at, SP: s.R[unwind.SP], Signal: signal, Symbol: e.NearestSym(at)}
		if name, inStubs := e.stubs[at]; inStubs {
			f.Symbol = name
		}
		if !s.Entered { // the call may be the last instruction of its function
			if m, n := e.ModuleAt(at-1), 0; m != nil {
				f.Symbol = e.NearestSym(at - 1)
				if i := strings.LastIndex(f.Symbol, "+0x"); i >= 0 {
					if _, err := fmt.Sscanf(f.Symbol[i:], "+0x%x", &n); err == nil {
						f.Symbol = fmt.Sprintf("%s+0x%x", f.Symbol[:i], n+1)
					}
				}
			}
		}
		out = append(out, f)
	})
	return out
}

// unwindStack goes up the stack. signal says that the frame before is of a handler.
func (e *Emulator) unwindStack(visit func(s *unwind.State, signal bool)) {
	regs, err := e.be.ReadGPRegs()
	if err != nil {
		return
	}
	s := &unwind.State{Entered: true}
	copy(s.R[:], regs[:33])
	if e.abi.ptr == 4 {
		s.Thumb = e.codeState().Thumb
	}
	s.R[unwind.PC] = e.abi.plain(s.R[unwind.PC])
	signal := false
	for range maxFrames {
		visit(s, signal)
		signal = false
		sp, pc := s.R[unwind.SP], s.R[unwind.PC]
		if !s.Entered && e.sigFrames[sp] != nil {
			if !e.interruptedBy(sp, s) {
				return
			}
			signal = true
		} else if !e.callerOf(s) {
			return
		}
		at := s.R[unwind.PC]
		if at == 0 || at == e.abi.plain(sentinel) || at == pc && s.R[unwind.SP] == sp {
			return
		}
		if _, inStubs := e.stubs[at]; !inStubs && e.ModuleAt(at) == nil {
			return
		}
	}
}

// callerOf goes to the function that called one.
func (e *Emulator) callerOf(s *unwind.State) bool {
	pc := s.R[unwind.PC]
	if _, inStubs := e.stubs[pc]; inStubs {
		return e.returnTo(s, s.R[unwind.LR])
	}
	m := e.ModuleAt(pc)
	if m == nil {
		return s.Entered && e.returnTo(s, s.R[unwind.LR]) // a jump to nowhere, or code made on the go
	}
	if e.abi.ptr == 4 && s.Entered && e.atEntry(m, pc) { // the tables are only right from the first call on
		return e.returnTo(s, s.R[unwind.LR])
	}
	if s.Guessed && e.byRecord(m, s) {
		return true
	}
	err := unwind.ErrNoEntry
	next := *s
	if m.Img.EhFrameHdrAddr != 0 { // in 32 bits there is one for functions in assembly, whose .ARM.exidx says little
		strip := arm64.StripPAC
		if e.abi.ptr == 4 {
			strip = func(p uint64) uint64 { return p }
		}
		err = unwind.DWARF(e.be.MemRead, m.Base+m.Img.EhFrameHdrAddr, e.abi.ptr, &next, strip)
	}
	if err != nil && m.Img.ExidxSize != 0 {
		next = *s
		err = unwind.EHABI(e.be.MemRead, m.Base+m.Img.ExidxAddr, m.Img.ExidxSize/8, &next)
	}
	if err == nil && next.R[unwind.PC] != 0 {
		*s = next
		return true
	}
	if err == nil {
		return false
	}
	// ErrLast is also what a compiler writes for C code that no exception goes through.
	return e.abi.ptr == 4 && !s.Guessed && e.byPrologue(m, s) || e.byRecord(m, s)
}

func (e *Emulator) atEntry(m *Module, pc uint64) bool {
	sym, ok := m.Img.SymAt(pc - m.Base)
	return ok && sym.Offset == pc-m.Base
}

// contains says whether an address is of the function before it. Those in assembly often do
// not say how long they are.
func contains(sym loader.AddrSym, at uint64) bool {
	size := sym.Size
	if size == 0 {
		size = 256
	}
	return at >= sym.Offset && at-sym.Offset < size
}

func (e *Emulator) returnTo(s *unwind.State, to uint64) bool {
	if e.abi.ptr == 8 {
		to = arm64.StripPAC(to)
	}
	s.Thumb = e.abi.isThumb(to)
	s.R[unwind.PC], s.Entered = e.abi.plain(to), false
	return to != 0
}

// byPrologue goes on without a table where a function of 32 bits begins by saving LR, as the
// ones written in assembly do: it reads how much they took from the stack.
func (e *Emulator) byPrologue(m *Module, s *unwind.State) bool {
	pc := s.R[unwind.PC]
	sym, ok := m.Img.SymAt(pc - m.Base)
	if !ok || sym.Thumb != s.Thumb || !contains(sym, pc-m.Base) {
		return false
	}
	taken, lr := uint64(0), uint64(0) // both from SP at the entry; lr is 0 until it is saved
	push := func(list uint32) {
		n := uint64(bits.OnesCount32(list))
		if list>>14&1 != 0 {
			lr = taken + 4*(n-uint64(bits.OnesCount32(list&0x3fff)))
		}
		taken += 4 * n
	}
	const most = 24
	at, skip := m.Base+sym.Offset, uint64(0) // where a condition would have gone
prologue:
	for n := 0; n < most && at < pc; n++ {
		insn, err := e.ReadU32(at)
		if err != nil {
			return false
		}
		size := uint64(4)
		wide := insn // as the manual writes it
		if s.Thumb {
			half := insn & 0xffff
			if wide = insn<<16 | insn>>16; half>>11 < 0x1d {
				wide, size = 0, 2
			}
			v := wide>>15&0x800 | wide>>4&0x700 | wide&0xff
			switch {
			case size == 2 && half>>9 == 0x5a: // push {..., lr}
				push(half&0xff | half&0x100<<6)
			case size == 2 && half>>7 == 0x161: // sub sp, #n
				taken += uint64(half&0x7f) * 4
			case wide>>16 == 0xe92d: // push.w
				push(wide & 0x5fff)
			case wide&0xffff0fff == 0xf84d0d04: // push.w {r}
				push(1 << (wide >> 12 & 15))
			case wide&0xfbff8f00 == 0xf1ad0d00: // sub.w sp, sp, #n
				if v>>10 != 0 {
					v = bits.RotateLeft32(0x80|v&0x7f, -int(v>>7))
				}
				taken += uint64(v)
			case wide&0xfbff8f00 == 0xf2ad0d00:
				taken += uint64(v)
			case size == 2 && (half>>12 == 13 || half>>11 == 0x1c || half>>8 == 0x47), wide>>27 == 0x1e && wide&0x8000 != 0:
				break prologue
			}
		} else {
			target := at + 8 + uint64(int64(int32(insn<<8)>>6))
			switch {
			case insn>>16 == 0xe92d:
				push(insn & 0x7fff)
			case insn&0xffff0fff == 0xe52d0004: // push {r}
				push(1 << (insn >> 12 & 15))
			case insn&0xfffff000 == 0xe24dd000: // sub sp, sp, #n
				taken += uint64(bits.RotateLeft32(insn&0xff, -int(insn>>7&30)))
			case insn>>24&15 == 10 && insn>>28 < 14 && target > at:
				skip = target
			case insn>>24 == 0xea && skip > at && skip <= pc:
				at = skip
				continue
			case insn>>25&7 == 5 || insn&0x0ffffff0 == 0x012fff10:
				break prologue
			}
		}
		if wide&0xffbf0f00 == 0xed2d0b00 { // vpush
			taken += uint64(wide&0xff) * 4
		}
		at += size
	}
	entry := s.R[unwind.SP] + taken
	if lr == 0 {
		return s.Entered && e.returnTo(s, s.R[unwind.LR])
	}
	ret, err := e.ReadPointer(entry - lr)
	if err != nil || ret != sentinel && e.ModuleAt(ret) == nil {
		return false
	}
	s.R[unwind.SP], s.R[unwind.LR] = entry, ret
	return e.returnTo(s, ret)
}

// byRecord goes on without a table: to LR while it has not been used for another call, or
// else by the frame record that most functions make.
func (e *Emulator) byRecord(m *Module, s *unwind.State) bool {
	pc, lr := s.R[unwind.PC], s.R[unwind.LR]
	if e.abi.ptr == 8 {
		lr = arm64.StripPAC(lr)
	}
	fp := &s.R[emu.RegFP-emu.RegX0]
	if e.abi.ptr == 4 {
		fp = &s.R[framePointer32(s.Thumb)-emu.RegX0]
	}
	record := func(at uint64) (next, ret uint64, ok bool) {
		if at == 0 || at&(e.abi.ptr-1) != 0 {
			return 0, 0, false
		}
		next, err1 := e.ReadPointer(at)
		ret, err2 := e.ReadPointer(at + e.abi.ptr)
		if e.abi.ptr == 8 {
			ret = arm64.StripPAC(ret)
		}
		return next, ret, err1 == nil && err2 == nil && (ret == sentinel || e.ModuleAt(ret) != nil)
	}
	next, ret, ok := record(*fp)
	if s.Entered {
		own := false // LR is from a call that it made itself
		if e.ModuleAt(lr) == m {
			here, _ := m.Img.SymAt(pc - m.Base)
			own = contains(here, pc-m.Base) && contains(here, e.abi.plain(lr)-m.Base) && pc-m.Base != here.Offset
		}
		if !own && !(ok && ret == lr) && (lr == sentinel || e.ModuleAt(lr) != nil) {
			return e.returnTo(s, lr)
		}
	}
	if !ok || *fp < s.R[unwind.SP] && !s.Guessed {
		return false
	}
	s.R[unwind.SP], s.Guessed = *fp+2*e.abi.ptr, true // but for what it took before the record
	*fp = next
	s.R[unwind.LR] = ret
	return e.returnTo(s, ret)
}

// interruptedBy takes the registers of what a signal interrupted out of its frame.
func (e *Emulator) interruptedBy(frame uint64, s *unwind.State) bool {
	uc := frame + siginfoSize
	at, order := uc+mcRegs, []int(nil)
	if e.abi.ptr == 4 {
		at, order = uc+ucRegs32, []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, unwind.SP, unwind.LR, unwind.PC}
	}
	n := 33
	if order != nil {
		n = len(order)
	}
	b, err := e.be.MemRead(at, uint64(n)*e.abi.ptr)
	if err != nil {
		return false
	}
	for i := range n {
		r := i
		if order != nil {
			r = order[i]
		}
		s.R[r] = e.abi.pointer(b[uint64(i)*e.abi.ptr:])
	}
	if e.abi.ptr == 4 {
		cpsr, _ := e.ReadU32(uc + ucCPSR32)
		s.Thumb = cpsr&cpsrThumb != 0
	}
	s.Entered, s.Guessed = true, false
	return true
}
