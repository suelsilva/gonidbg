package emulator

import (
	"debug/elf"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/sisi0318/gonidbg/internal/emu"
)

// What is only for 32-bit code. See ARM32.md for what does not work yet.

var arm32ABI = &abi{
	name: "armeabi-v7a", machine: elf.EM_ARM, ptr: 4, lib: "lib", appLib: "arm",
	platform: "v8l", hwcap: arm32HWCap, phent: 32,
	regArgs: 4, slot: 4,
	stub:   [8]byte{0x00, 0x00, 0x00, 0xef, 0x1e, 0xff, 0x2f, 0xe1}, // svc #0 ; bx lr
	thread: threadLayout{tid: 0x08, attr: 0x10, attrSize: 24, result: 0x38, slots: 0x48},
}

// arm32HWCap is half thumb fastmult vfp edsp neon vfpv3 tls vfpv4 idiva idivt vfpd32
// lpae evtstrm, what a 64-bit kernel tells a 32-bit process.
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
