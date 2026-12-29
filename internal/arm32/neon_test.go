package arm32

import (
	"errors"
	"math/rand/v2"
	"testing"

	"github.com/sisi0318/gonidbg/internal/arm32/ref"
	"github.com/sisi0318/gonidbg/internal/arm64"
)

// What the reference leaves out of NEON's floating point, worked out by hand from
// the manual: NaNs, denormals, exceptions, and that FPSCR's modes do not count.
func TestNEONSpecialOperands(t *testing.T) {
	const (
		vadd, vsub, vmul     = "020d01f2", "020d21f2", "120d01f3"
		vmla, vmls           = "120d01f2", "120d21f2"
		vfma, vfms           = "120c01f2", "120c21f2"
		vabd, vmax, vmin     = "020d21f3", "020f01f2", "020f21f2"
		vceq, vcge, vcgt     = "020e01f2", "020e01f3", "020e21f3"
		vacge, vacgt         = "120e01f3", "120e21f3"
		vcle0, vclt0, vceq0  = "8105b9f3", "0106b9f3", "0105b9f3"
		vrecps, vrsqrts      = "120f01f2", "120f21f2"
		vrecpe, vrsqrte      = "0105bbf3", "8105bbf3"
		vneg, vabs           = "8107b9f3", "0107b9f3"
		toS32, toU32         = "0107bbf3", "8107bbf3"
		fromS32, fromU32x16  = "0106bbf3", "110ebcf3"
		one, two, three      = 0x3f800000, 0x40000000, 0x40400000
		minus                = 0x80000000
		inf, def             = 0x7f800000, 0x7fc00000
		quiet, signalling    = 0xffc12345, 0xff812345
		tiny, smallest       = 0x00000001, 0x00800000
		yes                  = 0xffffffff
		almost, almostSquare = 0x3f800800, 0x3f801000 // 1 + 2^-12, and its square rounded
	)
	for _, tc := range []struct {
		name, code string
		a, b, d    uint32
		want       uint32
		exc        uint32
	}{
		{"to nearest", vadd, one, 0x33800000, 0, one, excIX},
		{"quiet", vadd, one, quiet, 0, def, 0},
		{"signalling", vadd, signalling, one, 0, def, excIO},
		{"flushed operands", vadd, tiny, tiny, 0, 0, excID},
		{"flushed keeps its sign", vadd, minus | tiny, minus, 0, minus, excID},
		{"flushed result", vsub, smallest + 1, smallest, 0, 0, excUF},
		{"flushed negative result", vmul, minus | smallest, 0x3f000000, 0, minus, excUF},
		{"inf - inf", vsub, inf, inf, 0, def, excIO},
		{"inf * 0", vmul, inf, 0, 0, def, excIO},
		{"overflow", vmul, 0x7f000000, two, 0, inf, excOF | excIX},
		{"rounds twice", vmla, almost, almost, 0x17800000, almostSquare, excIX},
		{"rounds twice", vmls, almost, almost, 0x97800000, minus | almostSquare, excIX},
		{"fused", vfma, almost, almost, 0x17800000, almostSquare + 1, excIX},
		{"fused", vfms, almost, almost, 0x97800000, minus | almostSquare + 1, excIX},
		{"fused NaN", vfma, one, one, quiet, def, 0},
		{"difference", vabd, one, three, 0, two, 0},
		{"difference", vabd, inf, inf, 0, def, excIO},
		{"max of zeros", vmax, 0, minus, 0, 0, 0},
		{"max of zeros", vmax, minus, 0, 0, 0, 0},
		{"min of zeros", vmin, 0, minus, 0, minus, 0},
		{"min of zeros", vmin, minus, 0, 0, minus, 0},
		{"max with NaN", vmax, one, quiet, 0, def, 0},
		{"min with NaN", vmin, signalling, one, 0, def, excIO},
		{"max with a NaN", vmax, quiet, one, 0, def, 0},
		{"max with a NaN", vmax, one, quiet, 0, def, 0},
		{"min with a NaN", vmin, signalling, one, 0, def, excIO},
		{"max of a denormal", vmax, tiny, minus | one, 0, 0, excID},
		{"max of negatives", vmax, minus | one, minus | two, 0, minus | one, 0},
		{"min of negatives", vmin, minus | one, minus | two, 0, minus | two, 0},
		{"= quiet", vceq, quiet, one, 0, 0, 0},
		{"= signalling", vceq, signalling, one, 0, 0, excIO},
		{"= flushed", vceq, tiny, 0, 0, yes, excID},
		{">= quiet", vcge, quiet, one, 0, 0, excIO},
		{">= zeros", vcge, minus, 0, 0, yes, 0},
		{"> zeros", vcgt, 0, minus, 0, 0, 0},
		{"> negatives", vcgt, minus | one, minus | two, 0, yes, 0},
		{"|a| >= |b|", vacge, minus | two, one, 0, yes, 0},
		{"|a| > |b|", vacgt, minus | one, one, 0, 0, 0},
		{"<= 0", vcle0, minus | one, 0, 0, yes, 0},
		{"<= 0", vcle0, minus, 0, 0, yes, 0},
		{"< 0", vclt0, minus | tiny, 0, 0, 0, excID},
		{"< 0", vclt0, quiet, 0, 0, 0, excIO},
		{"= 0", vceq0, minus, 0, 0, yes, 0},
		{"step", vrecps, two, 0x3f000000, 0, one, 0},
		{"step of inf and 0", vrecps, inf, minus, 0, two, 0},
		{"step of NaN", vrecps, quiet, 0, 0, def, 0},
		{"root step", vrsqrts, one, one, 0, one, 0},
		{"root step of 0 and inf", vrsqrts, 0, minus | inf, 0, 0x3fc00000, 0},
		{"1/1", vrecpe, one, 0, 0, 0x3f7f8000, 0},
		{"1/0", vrecpe, minus, 0, 0, minus | inf, excDZ},
		{"1/denormal", vrecpe, tiny, 0, 0, inf, excDZ | excID},
		{"1/inf", vrecpe, minus | inf, 0, 0, minus, 0},
		{"1/2^126", vrecpe, 0x7e800000, 0, 0, 0, excUF},
		{"1/almost 2^126", vrecpe, 0x7e7fffff, 0, 0, smallest, 0},
		{"1/NaN", vrecpe, signalling, 0, 0, def, excIO},
		{"root of 1", vrsqrte, one, 0, 0, 0x3f7f8000, 0},
		{"root of 4", vrsqrte, 0x40800000, 0, 0, 0x3eff8000, 0},
		{"root of -0", vrsqrte, minus, 0, 0, minus | inf, excDZ},
		{"root of -1", vrsqrte, minus | one, 0, 0, def, excIO},
		{"root of inf", vrsqrte, inf, 0, 0, 0, 0},
		{"root of -inf", vrsqrte, minus | inf, 0, 0, def, excIO},
		{"-NaN", vneg, signalling, 0, 0, signalling &^ minus, 0},
		{"|NaN|", vabs, signalling, 0, 0, signalling &^ minus, 0},
		{"-denormal", vneg, tiny, 0, 0, minus | tiny, 0},
		{"1.9 to integer", toS32, 0x3ff33333, 0, 0, 1, excIX},
		{"-1.9 to integer", toS32, 0xbff33333, 0, 0, 0xffffffff, excIX},
		{"NaN to integer", toS32, quiet, 0, 0, 0, excIO},
		{"2^31 to integer", toS32, 0x4f000000, 0, 0, 0x7fffffff, excIO},
		{"2^31 to unsigned", toU32, 0x4f000000, 0, 0, 0x80000000, 0},
		{"-1 to unsigned", toU32, minus | one, 0, 0, 0, excIO},
		{"denormal to integer", toS32, tiny, 0, 0, 0, excID},
		{"from integer", fromS32, 0x01000001, 0, 0, 0x4b800000, excIX},
		{"from -1", fromS32, 0xffffffff, 0, 0, minus | one, 0},
		{"from fixed point", fromU32x16, 0xffffffff, 0, 0, 0x4d800000, excIX},
	} {
		for _, lane := range []int{0, 32} {
			for _, before := range []uint32{0, toPlusInf << 22, toZero<<22 | excIX} {
				c := boot(t, tc.code, false)
				c.FPSCR = before
				// The other lane is 1 op 1, which is exact.
				other := uint64(one) << (32 - lane)
				c.D[1], c.D[2], c.D[0] = other|uint64(tc.a)<<lane, other|uint64(tc.b)<<lane, other|uint64(tc.d)<<lane
				c.mustRun(t, 1)
				if got := uint32(c.D[0] >> lane); got != tc.want || c.FPSCR != before|tc.exc {
					t.Errorf("%s (%s) of %#x and %#x, fpscr %#x: %#x exc %#x, want %#x exc %#x", tc.name, tc.code, tc.a, tc.b, before, got, c.FPSCR&^before, tc.want, tc.exc)
				}
			}
		}
	}
}

// Q registers, scalars, pairs and half precision, one case each.
func TestNEONShapes(t *testing.T) {
	c := boot(t, "540c02f2", false) // vfma.f32 q0, q1, q2
	for k := range 4 {
		c.setS(uint8(k), 0x3f800000)
		c.setS(uint8(4+k), 0x40000000)
		c.setS(uint8(8+k), 0x40400000)
	}
	c.setS(7, 0x3f800000)
	if c.mustRun(t, 1); c.D[0] != 0x40e00000_40e00000 || c.D[1] != 0x40800000_40e00000 {
		t.Errorf("vfma q: %#x %#x", c.D[0], c.D[1])
	}
	c = boot(t, "6201a1f2", false) // vmla.f32 d0, d1, d2[1]
	c.D[0], c.D[1], c.D[2] = 0x3f800000_00000000, 0x40000000_3f800000, 0x40400000_7fc00000
	if c.mustRun(t, 1); c.D[0] != 0x40e00000_40400000 {
		t.Errorf("vmla by a scalar: %#x", c.D[0])
	}
	c = boot(t, "020f01f3", false) // vpmax.f32 d0, d1, d2
	c.D[1], c.D[2] = 0x3f800000_40000000, 0x7fc00000_40000000
	if c.mustRun(t, 1); c.D[0] != 0x7fc00000_40000000 {
		t.Errorf("vpmax: %#x", c.D[0])
	}
	c = boot(t, "0107b6f3", false) // vcvt.f32.f16 q0, d1
	c.D[1] = 0xfc01_7c00_0001_3c00
	if c.mustRun(t, 1); c.D[0] != 0x33800000_3f800000 || c.D[1] != 0x7fc00000_7f800000 || c.FPSCR != excIO {
		t.Errorf("from half: %#x %#x, fpscr %#x", c.D[0], c.D[1], c.FPSCR)
	}
	c = boot(t, "0206b6f3", false) // vcvt.f16.f32 d0, q1
	c.D[2], c.D[3] = 0x33800000_3f800000, 0xc7800000_00000001
	if c.mustRun(t, 1); c.D[0] != 0xfc00_0000_0001_3c00 || c.FPSCR != excID|excOF|excIX {
		t.Errorf("to half: %#x, fpscr %#x", c.D[0], c.FPSCR)
	}
	c = boot(t, "0107b6f3", false) // the alternative format has no infinity
	c.D[1], c.FPSCR = 0x7c00, fpscrAHP
	if c.mustRun(t, 1); c.D[0] != 0x47800000 || c.FPSCR != fpscrAHP {
		t.Errorf("alternative half: %#x, fpscr %#x", c.D[0], c.FPSCR)
	}
}

// The host's arithmetic takes part when IXC is set. It must not show.
func TestNEONHardMatchesSoft(t *testing.T) {
	r := rand.New(rand.NewPCG(32, 6))
	for _, code := range []string{"020d01f2", "020d21f2", "120d01f3"} { // vadd, vsub, vmul
		soft, hard := boot(t, code, false), boot(t, code, false)
		for range 20000 {
			var d [3]uint64
			for k := range d {
				d[k] = operand(r, single, 0x3f800000) | operand(r, single, d[0]>>32)<<32
			}
			for _, c := range []*CPU{soft, hard} {
				copy(c.D[:], d[:])
				c.PC, c.FPSCR = ref.Slot, 0
			}
			hard.FPSCR = excIX
			soft.mustRun(t, 1)
			hard.mustRun(t, 1)
			if soft.D != hard.D || soft.FPSCR|excIX != hard.FPSCR {
				t.Fatalf("%s of %x: %#x exc %#x, want %#x exc %#x", code, d, hard.D[0], hard.FPSCR, soft.D[0], soft.FPSCR)
			}
		}
	}
}

// A load or a store of structures that faults does nothing.
func TestNEONFaults(t *testing.T) {
	for name, code := range map[string]string{
		"vld1": "0d0228f4", "vld4": "4d0028f4", "vld3 lane": "2d02a8f4", "vld1 all": "ad0ca8f4",
		"vst1": "0d0208f4", "vst4": "4d0008f4", "vst3 lane": "8d0a88f4",
	} {
		c := boot(t, code, false)
		c.R[8] = ref.Window + ref.WinLen - 2
		for k := range c.D {
			c.D[k] = uint64(k) * 0x0101010101010101
		}
		r, d := c.R, c.D
		var f *arm64.Fault
		if err := c.Run(0, 1); !errors.As(err, &f) || f.PC != ref.Slot {
			t.Errorf("%s: %v", name, err)
		}
		mem := make([]byte, ref.WinLen)
		if err := c.Mem.HostRead(ref.Window, mem); err != nil {
			t.Fatal(err)
		}
		if c.R != r || c.D != d || string(mem) != string(ref.Memory()) {
			t.Errorf("%s: something changed", name)
		}
	}
}

// Encodings one bit away from an instruction that LLVM does not know either: odd
// numbers for Q registers, sizes an operation has not, alignments.
func TestNEONUndefined(t *testing.T) {
	for _, raw := range undefinedNEON {
		var in inst
		if h, _ := decodeARM(&in, raw, 0); h != nil {
			t.Errorf("%#x is defined", raw)
		}
	}
}

var undefinedNEON = []uint32{
	0xf3b11c41,                                                                                                                         // vdup.8 to an odd Q
	0xf3b01300, 0xf3b00301, 0xf3b40300, 0xf2001c40, 0xf2010c40, 0xf2000c41, 0xf2000c00, 0xf3300c40, 0xf3b912c0, 0xf3b90280, 0xf3ba1380, // odd ones of AES and SHA
	0xf2a01e00, 0xf3a00e00, 0xf2900e00, 0xf3ba1440, 0xf3ba0600, 0xf3ba0700, 0xf3b60400, 0xf3b70000, 0xf3bb1040, // of vmull.p64, vrint and vcvt
	0xf2020f6f, 0xf2072de6, 0xf2074ca7, 0xf20beacd, 0xf20eeae6, 0xf20f2df4, 0xf211715a, 0xf2130d24, 0xf2209be4, 0xf22641d7,
	0xf22cffda, 0xf22fc26c, 0xf232fba5, 0xf23381fa, 0xf2389566, 0xf23ce37e, 0xf244015b, 0xf24a8475, 0xf24c917b, 0xf24cafd7,
	0xf24e3e3d, 0xf252eefe, 0xf25a08f3, 0xf25a2e7c, 0xf25ad751, 0xf265844e, 0xf265a07e, 0xf26858f0, 0xf26b8dee, 0xf26c7772,
	0xf26f2fd6, 0xf2798db4, 0xf27d200d, 0xf2837d4b, 0xf28604e4, 0xf286c627, 0xf289ce5c, 0xf28a2369, 0xf28ad953, 0xf28d5b34,
	0xf28e4a9b, 0xf28f2837, 0xf28f29b8, 0xf293efe3, 0xf295a672, 0xf295bbe3, 0xf29ba40b, 0xf2a2ad54, 0xf2a32681, 0xf2a904a5,
	0xf2ad867e, 0xf2ae90a7, 0xf2ae9bbb, 0xf2b1024c, 0xf2b62163, 0xf2bc6b2d, 0xf2bcac6d, 0xf2bf20df, 0xf2c3ef7f, 0xf2c3efdf,
	0xf2c8ac36, 0xf2c8e8bd, 0xf2ce0987, 0xf2d2bc7a, 0xf2d78327, 0xf2d78f27, 0xf2d8fca4, 0xf2e0bc52, 0xf2e6a627, 0xf2f08a2c,
	0xf2f1480b, 0xf2f7c363, 0xf2f82569, 0xf2fcea2a, 0xf30041ff, 0xf30051fe, 0xf30466e7, 0xf3067976, 0xf30ccdc5, 0xf30dab26,
	0xf3191ca8, 0xf31bc170, 0xf31fa574, 0xf320699e, 0xf3269dee, 0xf3281918, 0xf330274a, 0xf33420ca, 0xf335d79d, 0xf33607c2,
	0xf33b47e0, 0xf3422afc, 0xf34460e3, 0xf344c97d, 0xf3512e25, 0xf352427f, 0xf3524a7e, 0xf35d41f2,
	0xf36a6d50, 0xf36c7e50, 0xf36dc0ea, 0xf36e03ef, 0xf36fae76, 0xf3707623, 0xf370e166, 0xf3714c03, 0xf372731a, 0xf374720f,
	0xf3766324, 0xf378910e, 0xf37eeec8, 0xf37f415e, 0xf37fa392, 0xf3829abb, 0xf388eab6, 0xf388fa37, 0xf38aa685, 0xf38d8189,
	0xf38ebd74, 0xf38f775e, 0xf3917ae8, 0xf392da3b, 0xf39488b4, 0xf394a3ee, 0xf3978440, 0xf39fc368, 0xf3a7ef8e, 0xf3a948e3,
	0xf3a9e4a8, 0xf3aa3183, 0xf3ad462d, 0xf3af56a6, 0xf3b0a0cb, 0xf3b0f384, 0xf3b167cc, 0xf3b1f50a, 0xf3b26568,
	0xf3b42185, 0xf3b45063, 0xf3b4c469, 0xf3b5c468, 0xf3b5e4c4, 0xf3b62283, 0xf3b7f244, 0xf3b84526, 0xf3b86e62, 0xf3b9e6e0,
	0xf3b9f7e0, 0xf3ba7263, 0xf3ba822b, 0xf3bc2283, 0xf3bc5023, 0xf3bcb835, 0xf3bd558e, 0xf3c0b52c,
	0xf3c89e3c, 0xf3cae160, 0xf3d28c70, 0xf3d580c5, 0xf3d621c4, 0xf3d6d074, 0xf3d76273, 0xf3d83b0f, 0xf3d9f070, 0xf3d9f860,
	0xf3db64e2, 0xf3dc9819, 0xf3e1daee, 0xf3e25c28, 0xf3e4a95d, 0xf3e648d2, 0xf3e7e12b, 0xf3e8a4ad, 0xf3ecad56, 0xf3ed2180,
	0xf3f0d0ea, 0xf3f1872b, 0xf3f1e740, 0xf3f1ee8a, 0xf3f21144, 0xf3f25425, 0xf3f36540, 0xf3f444e9, 0xf3f64044, 0xf3f872cc,
	0xf3f997cd, 0xf3f9cd2c, 0xf3fa060e, 0xf3fa90ca, 0xf3fd51a7, 0xf3fde740,
	0xf4080d8f, 0xf408152d, 0xf40835ad, 0xf4083b8f, 0xf418364d, 0xf4280b8f, 0xf4280c6f, 0xf4280e4f, 0xf42815cf, 0xf4580209,
	0xf4880d2d, 0xf48836b9, 0xf4983b8d, 0xf4a8096f, 0xf4a80fcf, 0xf4b80f09,
}
