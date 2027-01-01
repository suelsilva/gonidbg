package arm32

import (
	"testing"

	"github.com/suelsilva/gonidbg/internal/arm64"
)

// Interpreter throughput, in ns per instruction, as in arm64's benchmarks.
//
//	go test -run X -bench . ./internal/arm32
func benchRun(b *testing.B, thumb bool, body string, back string) {
	b.Helper()
	c := newRef(b)
	if err := c.Mem.Map(0x20000, 0x10000, arm64.ProtAll); err != nil {
		b.Fatal(err)
	}
	code := ""
	for len(code)/2 < 0x3f00 {
		code += body
	}
	poke(b, c, 0x20000, code+back)
	c.AddInterruptHook(func(uint32) { c.PC, c.Thumb = 0x20000, thumb })
	c.PC, c.Thumb = 0x20000, thumb
	c.R[8], c.R[rSP], c.FPSCR = 0x2f000, 0x2f800, excIX
	for k := range c.D {
		c.D[k] = 0x3ff000003f800000 // good as a double and as two singles
	}
	b.ResetTimer()
	if err := c.Run(0, uint64(b.N)); err != nil {
		b.Fatal(err)
	}
}

const svcARM, svcThumb = "000000ef", "00df"

// add r1, r1, #1; subs r2, r2, #1; orr r3, r1, r2; eor r4, r3, r1
func BenchmarkIntALU(b *testing.B) {
	benchRun(b, false, "011081e2012052e2023081e1014023e0", svcARM)
}

// The same in Thumb.
func BenchmarkIntALUThumb(b *testing.B) {
	benchRun(b, true, "0131013a41ea020383ea0104", svcThumb)
}

// ldr r1, [r8]; str r1, [r8, #4]; ldrb r2, [r8, #1]; str r2, [sp]
func BenchmarkLoadStore(b *testing.B) {
	benchRun(b, false, "001098e5041088e50120d8e500208de5", svcARM)
}

// cmp r1, r1; it eq; addeq r1, r1, #1
func BenchmarkITBlock(b *testing.B) { benchRun(b, true, "894208bf0131", svcThumb) }

// vadd.f64 d0, d1, d2; vmul.f64 d3, d1, d2
func BenchmarkVFP(b *testing.B) { benchRun(b, false, "020b31ee023b21ee", svcARM) }

// vadd.i32 q0, q1, q2; veor q0, q1, q2; vld1.8 {d0, d1}, [r8]; vmull.u8 q0, d2, d4
func BenchmarkNEON(b *testing.B) {
	benchRun(b, false, "440822f2540102f30f0a28f4040c82f3", svcARM)
}

// vadd.f32 q0, q1, q2
func BenchmarkNEONFloat(b *testing.B) { benchRun(b, false, "440d02f2", svcARM) }

func BenchmarkDispatchFloor(b *testing.B) { benchRun(b, false, "00f020e3", svcARM) }
