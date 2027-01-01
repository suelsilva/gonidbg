package emulator

import (
	"debug/elf"
	"encoding/binary"
	"fmt"

	"github.com/suelsilva/gonidbg/internal/emu"
	"github.com/suelsilva/gonidbg/internal/kernel"
)

// abi is what the emulator has to know about the kind of code it runs: arm64-v8a,
// or armeabi-v7a. One emulator has one, as an Android process does.
type abi struct {
	name     string // of the directory in an APK
	machine  elf.Machine
	ptr      uint64 // bytes in a pointer
	lib      string // the directory of system libraries: "lib64"
	appLib   string // and that of an installed app: "arm64"
	platform string // AT_PLATFORM
	hwcap    uint64 // AT_HWCAP: what the engines implement for any device
	hwcap2   uint64 // AT_HWCAP2
	phent    uint64 // AT_PHENT

	regArgs int    // arguments of a call that go in registers
	slot    uint64 // bytes of each of the others, on the stack
	stub    [8]byte
}

var arm64ABI = &abi{
	name: "arm64-v8a", machine: elf.EM_AARCH64, ptr: 8, lib: "lib64", appLib: "arm64",
	platform: "aarch64", hwcap: defaultHWCap, phent: 56,
	regArgs: 8, slot: 8,
	stub: [8]byte{0x01, 0x00, 0x00, 0xd4, 0xc0, 0x03, 0x5f, 0xd6}, // svc #0 ; ret
}

// allOnes is (void*)-1.
// callReg has the number of a system call.
func (a *abi) callReg() emu.Reg {
	if a.ptr == 4 {
		return emu.RegX7
	}
	return emu.RegX8
}

func (a *abi) allOnes() uint64 { return ^uint64(0) >> (64 - 8*a.ptr) }

// pointer reads a pointer at the start of b, and appendPointer adds one.
func (a *abi) pointer(b []byte) uint64 {
	if a.ptr == 4 {
		return uint64(binary.LittleEndian.Uint32(b))
	}
	return binary.LittleEndian.Uint64(b)
}

// long is pointer for a signed number.
func (a *abi) long(b []byte) int64 {
	if a.ptr == 4 {
		return int64(int32(binary.LittleEndian.Uint32(b)))
	}
	return int64(binary.LittleEndian.Uint64(b))
}

func (a *abi) appendPointer(b []byte, v uint64) []byte {
	if a.ptr == 4 {
		return binary.LittleEndian.AppendUint32(b, uint32(v))
	}
	return binary.LittleEndian.AppendUint64(b, v)
}

// PointerSize is the size of a guest pointer in bytes: 8, or 4 for armeabi-v7a.
func (e *Emulator) PointerSize() int { return int(e.abi.ptr) }

// ReadPointer reads a guest pointer.
func (e *Emulator) ReadPointer(addr uint64) (uint64, error) {
	b, err := e.be.MemRead(addr, e.abi.ptr)
	if err != nil {
		return 0, err
	}
	return e.abi.pointer(b), nil
}

// WritePointer writes a guest pointer.
func (e *Emulator) WritePointer(addr, v uint64) error {
	return e.WriteBytes(addr, e.abi.appendPointer(nil, v))
}

// putPtr is WritePointer for the emulator's own structures.
func (e *Emulator) putPtr(addr, v uint64) { _ = e.be.MemWrite(addr, e.abi.appendPointer(nil, v)) }

// trap is the code that makes the function at addr call the emulator: an SVC and a
// return. at is where to write it. In 32 bits addr has the Thumb bit, as every
// address of code that the guest or the engine gives; svcAt gives it back.
func (a *abi) trap(addr uint64) (at uint64, code []byte) {
	if a.isThumb(addr) {
		return addr &^ 1, thumbTrap
	}
	return addr, a.stub[:]
}

func (a *abi) isThumb(addr uint64) bool { return a.ptr == 4 && addr&1 != 0 }

// plain is the address of code without the Thumb bit: where its bytes are, and how
// hooks give it.
func (a *abi) plain(addr uint64) uint64 {
	if a.isThumb(addr) {
		return addr - 1
	}
	return addr
}

// svcAt is the address of the SVC that PC, as the engine reports it, is just past.
func (e *Emulator) svcAt(b emu.Backend) uint64 {
	pc, _ := b.RegRead(emu.RegPC)
	if e.abi.isThumb(pc) {
		return pc - 2
	}
	return pc - 4
}

// afterCall is where the function at addr goes on after its first call through a
// register, or 0. size is the function's.
func (e *Emulator) afterCall(addr, size uint64) uint64 {
	if !e.abi.isThumb(addr) {
		blr, mask := uint32(0xd63f0000), uint32(0xfffffc1f)
		if e.abi.ptr == 4 {
			blr, mask = 0xe12fff30, 0xfffffff0 // blx
		}
		for at := addr; at < addr+size; at += 4 {
			if op, ok := e.insnAt(at); ok && op&mask == blr {
				return at + 4
			}
		}
		return 0
	}
	for at := addr &^ 1; at < addr+size; {
		op, err := e.ReadU16(at)
		switch {
		case err != nil:
			return 0
		case op&0xff87 == 0x4780: // blx
			return at + 3 // 2, and the Thumb bit
		case op>>11 >= 0x1d:
			at += 4
		default:
			at += 2
		}
	}
	return 0
}

// arg is argument i of the call a host function is servicing, an integer or a
// pointer, before the function changes any register.
func (e *Emulator) arg(b emu.Backend, i int) uint64 {
	if i < e.abi.regArgs {
		v, _ := b.RegRead(emu.RegX0 + emu.Reg(i))
		return v
	}
	sp, _ := b.RegRead(emu.RegSP)
	raw, err := e.be.MemRead(sp+uint64(i-e.abi.regArgs)*e.abi.slot, e.abi.slot)
	if err != nil {
		return 0
	}
	return e.abi.pointer(raw)
}

// intArgs places integer and pointer arguments.
func (a *abi) intArgs(args []uint64) guestArgs {
	n := min(len(args), a.regArgs)
	return guestArgs{x: args[:n], stack: args[n:]}
}

func (a *abi) wrongMachine(name string, m elf.Machine) error {
	return fmt.Errorf("load %s: built for %v, in a process that runs %s", name, m, a.name)
}

// untag takes away the mark that an allocator leaves in the top byte of an address of
// data, which a 64-bit processor does not look at. Whoever only reads or writes there
// need not: the engine does it.
func (a *abi) untag(addr uint64) uint64 {
	if a.ptr == 8 && addr>>55&1 == 0 {
		return addr & (1<<56 - 1)
	}
	return addr
}

// untagArgs does that to the addresses that a system call compares or looks up, as the
// kernel does.
func (a *abi) untagArgs(num uint64, args *[6]uint64) {
	switch num {
	case kernel.SYS_futex:
		args[0], args[4] = a.untag(args[0]), a.untag(args[4])
	case kernel.SYS_munmap, kernel.SYS_mremap, kernel.SYS_mprotect, kernel.SYS_msync, kernel.SYS_mlock, kernel.SYS_munlock,
		kernel.SYS_mincore, kernel.SYS_madvise, kernel.SYS_mlock2:
		args[0] = a.untag(args[0])
	}
}
