package emulator

import (
	"encoding/binary"

	"github.com/suelsilva/gonidbg/internal/emu"
)

// Arguments and results of JNI in 32-bit code. Everything goes in words, R0 to R3 and
// then the stack, floating point too: Android uses the soft-float calling convention
// even with a VFP. A long or a double takes two, the first of them even.

// wideArg32 is the 64-bit argument in words i and i+1.
func (e *Emulator) wideArg32(b emu.Backend, i int) uint64 {
	return e.arg(b, i) | e.arg(b, i+1)<<32
}

// return32 gives a result of up to 64 bits. The caller does not expect R1 to keep its
// value, whatever the type.
func (e *Emulator) return32(b emu.Backend, ret uint64) {
	_ = b.RegWrite(emu.RegX0, ret&0xffffffff)
	_ = b.RegWrite(emu.RegX1, ret>>32)
}

// varArgs32 is callArgs for "..." and for a va_list, which is a pointer to words laid
// out as on the stack.
func (e *Emulator) varArgs32(b emu.Backend, mode callMode, argPtr int, kinds []byte) []uint64 {
	word := func(i int) uint64 { return e.arg(b, i) }
	at := argPtr
	if mode == modeV {
		list := e.jarg(b, argPtr)
		base := list &^ 7 // a pair is aligned in memory, not in the list
		at = int(list-base) / 4
		word = func(i int) uint64 {
			raw, err := e.be.MemRead(base+uint64(i)*4, 4)
			if err != nil {
				return 0
			}
			return uint64(binary.LittleEndian.Uint32(raw))
		}
	}
	out := make([]uint64, len(kinds))
	for i, k := range kinds {
		switch k {
		case 'J', 'D', 'F': // C passes a float to "..." as a double
			at += at & 1
			out[i] = promotedFP(k, word(at)|word(at+1)<<32)
			at += 2
		default:
			out[i] = word(at)
			at++
		}
	}
	return out
}

// nativeArgs32 is nativeArgs64 for 32-bit code.
func (e *Emulator) nativeArgs32(receiver uint64, args []JavaArg) guestArgs {
	words := append(make([]uint64, 0, 8), e.JNIEnv(), receiver)
	for _, a := range args {
		v := e.boxArg(a)
		if a.kind == argLong || a.kind == argDouble {
			if len(words)%2 != 0 {
				words = append(words, 0)
			}
			words = append(words, v&0xffffffff, v>>32)
		} else {
			words = append(words, v&0xffffffff)
		}
	}
	return e.abi.intArgs(words)
}
