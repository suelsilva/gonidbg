package emulator

import (
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/sisi0318/gonidbg/internal/emu"
	"github.com/sisi0318/gonidbg/internal/kernel"
)

// What is only for 32-bit code. See ARM32.md for what does not work yet.

var arm32ABI = &abi{
	name: "armeabi-v7a", machine: elf.EM_ARM, ptr: 4, lib: "lib", appLib: "arm",
	platform: "v8l", hwcap: arm32HWCap, phent: 32,
	regArgs: 4, slot: 4,
	stub:   [8]byte{0x00, 0x00, 0x00, 0xef, 0x1e, 0xff, 0x2f, 0xe1}, // svc #0 ; bx lr
	thread: threadLayout{tid: 0x08, attr: 0x10, attrSize: 24, result: 0x38, slots: 0x48},
}

// arm32CPUFeatures is what a 64-bit kernel tells a 32-bit process.
const arm32CPUFeatures = "half thumb fastmult vfp edsp neon vfpv3 tls vfpv4 idiva idivt vfpd32 lpae evtstrm"

// arm32HWCap is the same as bits.
const arm32HWCap = 1<<1 | 1<<2 | 1<<4 | 1<<6 | 1<<7 | 1<<12 | 1<<13 | 1<<15 | 1<<16 | 1<<17 | 1<<18 | 1<<19 | 1<<20 | 1<<21

// thumbTrap is abi.stub for Thumb functions.
var thumbTrap = []byte{0x00, 0xdf, 0x70, 0x47} // svc #0 ; bx lr

var errNot32 = errors.New("not available for 32-bit libraries yet")

// chooseABI goes by Config.ABI or else by what Config.SOPath is.
func chooseABI(cfg *Config) (*abi, error) {
	switch cfg.ABI {
	case arm64ABI.name:
		return arm64ABI, nil
	case arm32ABI.name:
		return arm32ABI, nil
	case "":
	default:
		return nil, fmt.Errorf("unknown ABI %q: want %q or %q", cfg.ABI, arm64ABI.name, arm32ABI.name)
	}
	if cfg.SOPath != "" {
		if f, err := elf.Open(cfg.SOPath); err == nil { // if not, loading it will say why
			defer f.Close()
			if f.Machine == elf.EM_ARM {
				return arm32ABI, nil
			}
		}
	}
	return arm64ABI, nil
}

// newBackend builds the CPU for cfg's code. For 32 bits there is only "interp".
func (a *abi) newBackend(name string) (engine string, be emu.Backend, err error) {
	if a.ptr == 4 {
		if name != "" && !strings.EqualFold(name, "interp") {
			return "", nil, fmt.Errorf("engine %q does not run %s code: only interp does", name, a.name)
		}
		return "interp", emu.NewARM32(), nil
	}
	if engine, err = emu.Resolve(name); err != nil {
		return "", nil, fmt.Errorf("backend: %w", err)
	}
	if be, err = emu.NewNamed(engine); err != nil {
		return "", nil, fmt.Errorf("backend(%s): %w", engine, err)
	}
	return engine, be, nil
}

// The page of code that the kernel gives every 32-bit process. Libraries for ARMv5
// and ARMv6 call into it for what those processors differ in.
const (
	kuserPage    = 0xffff0000
	kuserVersion = 5 // how many of the functions there are
)

var kuserHelpers = map[uint64]string{
	// __kuser_cmpxchg64: push {r4-r7}; ldrd r4, r5, [r0]; ldrd r6, r7, [r1];
	// 1: ldrexd r0, r1, [r2]; eors r3, r0, r4; eorseq r3, r1, r5;
	// strexdeq r3, r6, r7, [r2]; teqeq r3, #1; beq 1b; rsbs r0, r3, #0;
	// pop {r4-r7}; bx lr
	0xf60: "f0002de9d040c0e1d060c1e19f0fb2e1043030e005303100963fa20101003303f9ffff0a000073e2f000bde81eff2fe1",
	// __kuser_memory_barrier: dmb ish; bx lr
	0xfa0: "5bf07ff51eff2fe1",
	// __kuser_cmpxchg: 1: ldrex r3, [r2]; subs r3, r3, r0; strexeq r3, r1, [r2];
	// teqeq r3, #1; beq 1b; rsbs r0, r3, #0; bx lr
	0xfc0: "9f3f92e1003053e0913f820101003303faffff0a000073e21eff2fe1",
	// __kuser_get_tls: mrc p15, 0, r0, c13, c0, 3; bx lr
	0xfe0: "700f1dee1eff2fe1",
}

func (e *Emulator) mapKuserPage() error {
	page := make([]byte, 0x1000)
	for at, code := range kuserHelpers {
		if _, err := hex.Decode(page[at:], []byte(code)); err != nil {
			return err
		}
	}
	page[0xffc] = kuserVersion
	if err := e.be.MemMap(kuserPage, 0x1000, emu.ProtRead|emu.ProtExec); err != nil {
		return err
	}
	return e.be.MemWrite(kuserPage, page)
}

// hostFindExidx implements dl_unwind_find_exidx(pc, &count): where the exception
// index of the library that pc is in starts, and its number of entries. C++ finds
// its catch through it. The one in Android 6's libdl.so is a placeholder that the
// linker takes the place of.
func hostFindExidx(e *Emulator, b emu.Backend) {
	var at, size uint64
	if m := e.ModuleAt(e.arg(b, 0)); m != nil && m.Img.ExidxSize != 0 {
		at, size = m.Base+m.Img.ExidxAddr, m.Img.ExidxSize
	}
	_ = e.WriteU32(e.arg(b, 1), uint32(size/8))
	_ = b.RegWrite(emu.RegX0, at)
}

// Layout of ARM's ucontext_t. The registers, R0 to CPSR, are in a row; the space at
// the end holds the VFP ones.
const (
	ucStack32   = 8
	ucRegs32    = 32
	ucCPSR32    = ucRegs32 + 16*4
	ucFault32   = ucCPSR32 + 4
	ucSigmask32 = ucFault32 + 4
	ucSpace32   = 232
	ucSize32    = 744

	vfpMagic = 0x56465001
	vfpSize  = 288
)

// ucontext32 is ucontext64 for 32-bit code.
func (e *Emulator) ucontext32(regs *[34]uint64, fault, mask uint64, alt kernel.AltStack) []byte {
	le := binary.LittleEndian
	u := make([]byte, ucSize32)
	copy(u[ucStack32:], e.abi.appendPointer(e.abi.appendPointer(e.abi.appendPointer(nil, alt.Base), 0), alt.Size))
	var row []byte
	for _, v := range regs[:13] {
		row = le.AppendUint32(row, uint32(v))
	}
	for _, v := range []uint64{regs[31], regs[30], regs[32] &^ 1, regs[33], fault} { // SP, LR, PC, CPSR
		row = le.AppendUint32(row, uint32(v))
	}
	copy(u[ucRegs32:], row)
	le.PutUint64(u[ucSigmask32:], mask)
	if vr, ok := e.be.(emu.VecReader); ok {
		if vecs, err := vr.ReadVecRegs(); err == nil {
			v := u[ucSpace32:]
			le.PutUint32(v, vfpMagic)
			le.PutUint32(v[4:], vfpSize)
			for i, q := range vecs[:16] {
				le.PutUint64(v[8+i*16:], q[0])
				le.PutUint64(v[16+i*16:], q[1])
			}
			fpscr, _ := e.be.RegRead(emu.RegFPSCR)
			le.PutUint32(v[8+32*8:], uint32(fpscr))
		}
	}
	return u
}

// leaveSignal32 puts back what a handler may have edited.
func (e *Emulator) leaveSignal32(b emu.Backend, u []byte) {
	le := binary.LittleEndian
	reg := func(i int) uint64 { return uint64(le.Uint32(u[ucRegs32+i*4:])) }
	for i := range 13 {
		_ = b.RegWrite(emu.RegX0+emu.Reg(i), reg(i))
	}
	_ = b.RegWrite(emu.RegSP, reg(13))
	_ = b.RegWrite(emu.RegLR, reg(14))
	cpsr := reg(16)
	_ = b.RegWrite(emu.RegPC, reg(15)&^1|cpsr>>5&1) // the Thumb bit is in the CPSR
	_ = b.RegWrite(emu.RegNZCV, cpsr)               // last: going elsewhere clears the IT bits
	e.kctx.SetSigMask(le.Uint64(u[ucSigmask32:]))
}
