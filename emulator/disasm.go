package emulator

import (
	"encoding/binary"
	"fmt"

	"github.com/suelsilva/gonidbg/internal/arm32"
	"github.com/suelsilva/gonidbg/internal/arm64"
	"github.com/suelsilva/gonidbg/internal/emu"
)

// DisasmInsn is one disassembled instruction from guest memory.
type DisasmInsn struct {
	Addr   uint64 // without the Thumb bit
	Raw    uint32 // of a 32-bit Thumb instruction, the first halfword is on top
	Text   string
	Symbol string
	Size   int // in bytes: 4, or 2 for the short ones of Thumb
}

func (d DisasmInsn) String() string {
	return fmt.Sprintf("0x%08x (%s): %s  %s", d.Addr, d.Symbol, d.opcode(), d.Text)
}

func (d *DisasmInsn) opcode() string { return fmt.Sprintf("%0*x", 2*d.Size, d.Raw) }

// Disasm disassembles count instructions starting at guest addr using gonidbg's
// built-in pure-Go disassembler, or fewer if the memory ends.
//
// In 32 bits addr is as function pointers are, with bit 0 set for Thumb code. It is
// not needed inside a function whose symbol says so; see CodeAddr.
func (e *Emulator) Disasm(addr uint64, count int) ([]DisasmInsn, error) {
	if e.closed() {
		return nil, errClosed
	}
	addr = e.CodeAddr(addr)
	return e.disasm(e.abi.plain(addr), count, arm32.Disassembler{Thumb: e.abi.isThumb(addr)})
}

// disasm starts with the state from, which only 32-bit code has.
func (e *Emulator) disasm(addr uint64, count int, from arm32.Disassembler) ([]DisasmInsn, error) {
	var out []DisasmInsn
	for len(out) < count {
		in, err := e.disasmAt(addr, &from)
		if err != nil {
			if len(out) != 0 {
				break
			}
			return nil, err
		}
		out = append(out, in)
		addr += uint64(in.Size)
	}
	return out, nil
}

func (e *Emulator) disasmAt(pc uint64, state *arm32.Disassembler) (DisasmInsn, error) {
	in := DisasmInsn{Addr: pc, Size: 4}
	code, err := e.be.MemRead(pc, 4)
	if err != nil && state.Thumb { // the last halfword that is mapped, perhaps
		code, err = e.be.MemRead(pc, 2)
	}
	if err != nil {
		return in, err
	}
	if e.abi.ptr == 4 {
		in.Text, in.Raw, in.Size = state.Next(code, uint32(pc))
		if in.Size == 0 {
			return in, fmt.Errorf("the instruction at 0x%x is cut", pc)
		}
	} else {
		in.Raw = binary.LittleEndian.Uint32(code)
		in.Text = arm64.Disasm(in.Raw, pc)
	}
	in.Symbol = e.NearestSym(pc)
	return in, nil
}

// codeState is what the instruction about to run is to be disassembled with.
func (e *Emulator) codeState() arm32.Disassembler {
	if e.abi.ptr == 8 {
		return arm32.Disassembler{}
	}
	cpsr, _ := e.be.RegRead(emu.RegNZCV)
	return arm32.Disassembler{Thumb: cpsr&cpsrThumb != 0, IT: arm32.ITState(uint32(cpsr))}
}

// nextInsn is the instruction at pc, for a hook that runs before it.
func (e *Emulator) nextInsn(pc uint64) (DisasmInsn, bool) {
	state := e.codeState()
	in, err := e.disasmAt(pc, &state)
	return in, err == nil
}

// CodeAddr is the address to call, or to jump to, for the code at addr: in 32 bits,
// that of Thumb code has bit 0 set. It goes by the function that contains addr, and
// returns addr as it is if there is no symbol for it, or in 64 bits.
func (e *Emulator) CodeAddr(addr uint64) uint64 {
	if thumb, known := e.thumbAt(addr); known && thumb {
		return addr | 1
	}
	return addr
}

// thumbAt says if the code at addr is Thumb, going by its symbol.
func (e *Emulator) thumbAt(addr uint64) (thumb, known bool) {
	if e.abi.ptr == 8 {
		return false, true
	}
	if m := e.ModuleAt(addr); m != nil {
		rel := addr - m.Base
		if s, ok := m.Img.SymAt(rel); ok && rel < s.Offset+max(s.Size, 2) {
			return s.Thumb, true
		}
	}
	return false, false
}
