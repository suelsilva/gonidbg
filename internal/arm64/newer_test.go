package arm64

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func unzip(t *testing.T, name string) []byte {
	t.Helper()
	f, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// newerCase is one instruction with what it finds: a record of testdata/newer.bin.gz is
// one, and after it the same exclusive-or what QEMU 8.2 leaves. All records come column
// by column. The instruction has registers 0 to 3 for d, n, m and a, and X4 for address.
type newerCase [160]byte

const newerBit = 1 // of the flags: X4 is an address in the data page

func (r *newerCase) insn() uint32 { return binary.LittleEndian.Uint32(r[:]) }

func newerCases(t *testing.T) (in, out []newerCase) {
	b := unzip(t, "testdata/newer.bin.gz")
	n := len(b) / 320
	in, out = make([]newerCase, n), make([]newerCase, n)
	for i := range n {
		for k := range 160 {
			in[i][k] = b[k*n+i]
			out[i][k] = b[(160+k)*n+i]
			if k >= 8 {
				out[i][k] ^= in[i][k]
			}
		}
	}
	return in, out
}

// run executes a case and gives what it leaves, in the same shape: of FPSR, only QC.
func (r *newerCase) run(t *testing.T, f Features) (out newerCase, err error) {
	le := binary.LittleEndian
	c := newTest(t, r.insn())
	c.SetFeatures(f)
	if err := c.Mem.HostWrite(tData, r[128:]); err != nil {
		t.Fatal(err)
	}
	flags := le.Uint64(r[8:])
	c.FPCR, c.NZCV = le.Uint32(r[4:]), uint32(flags)&^newerBit
	var base uint64
	if flags&newerBit != 0 {
		base = tData
	}
	for k := range 6 {
		c.R[k] = le.Uint64(r[16+8*k:])
	}
	c.R[4] += base
	for k := range 4 {
		c.V[k] = loadVec(r[64+16*k:])
	}
	c.PC = tCode
	err = c.Run(0, 1)
	c.R[4] -= base
	le.PutUint32(out[4:], c.FPSR&fpsrQC)
	le.PutUint64(out[8:], uint64(c.NZCV))
	for k := range 6 {
		le.PutUint64(out[16+8*k:], c.R[k])
	}
	for k := range 4 {
		putVec(out[64+16*k:], c.V[k])
	}
	if err := c.Mem.HostRead(tData, out[128:]); err != nil {
		t.Fatal(err)
	}
	return out, err
}

func TestNewerAsQEMU(t *testing.T) {
	in, out := newerCases(t)
	if len(in) < 4000 {
		t.Fatalf("%d cases", len(in))
	}
	wrong := map[string]int{}
	for i := range in {
		got, err := in[i].run(t, AllFeatures)
		if err == nil && got == out[i] {
			continue
		}
		text := Disasm(in[i].insn(), 0)
		if wrong[strings.Fields(text)[0]]++; wrong[strings.Fields(text)[0]] == 1 {
			t.Errorf("%08x %s: %v\n in   %x\n got  %x\n want %x", in[i].insn(), text, err, in[i], got, out[i])
		}
	}
	if len(wrong) > 0 {
		t.Errorf("wrong: %v", wrong)
	}
}

// To a CPU without what an instruction needs, it is not one.
func TestNewerNeedsItsFeature(t *testing.T) {
	in, _ := newerCases(t)
	seen := Features(0)
	for i := range in {
		need := Needs(in[i].insn())
		if seen&need == need {
			continue
		}
		seen |= need
		for _, f := range []Features{BaseFeatures, AllFeatures &^ need} {
			var undefined *UndefinedError
			if _, err := in[i].run(t, f); !errors.As(err, &undefined) {
				t.Errorf("%s without %s: %v", Disasm(in[i].insn(), 0), need, err)
			}
		}
		if _, err := in[i].run(t, need); err != nil {
			t.Errorf("%s with only %s: %v", Disasm(in[i].insn(), 0), need, err)
		}
	}
	if want := ParseFeatures("atomics fphp asimdhp asimdrdm jscvt fcma lrcpc sha3 sm3 sm4 asimddp sha512 asimdfhm ilrcpc flagm flagm2 frint i8mm bf16"); seen != want {
		t.Errorf("tried %s", seen)
	}
}

// testdata/newer.txt.gz has words that LLVM reads only with the newer extensions, and
// others that it does not read at all ("-"). Where the text is the same here, it is
// there; "*" is where Disasm does not go into detail.
func TestNewerAsLLVM(t *testing.T) {
	n := 0
	for line := range strings.Lines(string(unzip(t, "testdata/newer.txt.gz"))) {
		word, want, _ := strings.Cut(strings.TrimSpace(line), " ")
		v, err := strconv.ParseUint(word, 16, 32)
		if err != nil {
			t.Fatal(err)
		}
		raw := uint32(v)
		need, got := Needs(raw), Disasm(raw, 0)
		switch {
		case want == "-":
			if need != 0 || Decodable(raw) {
				t.Errorf("%s is not an instruction, and here it is %s (%s)", word, got, need)
			}
		case need == 0:
			t.Errorf("%s is %s, and here it is not an instruction", word, want)
		case want != "*" && hexNumber.ReplaceAllStringFunc(got, decimal) != want:
			t.Errorf("%s: %s, want %s", word, got, want)
		}
		n++
	}
	if n < 5000 {
		t.Errorf("%d words", n)
	}
}

var hexNumber = regexp.MustCompile(`0x[0-9a-f]+`)

func decimal(s string) string {
	v, _ := strconv.ParseUint(s, 0, 64)
	return fmt.Sprint(v)
}

func TestSignedPointers(t *testing.T) {
	const (
		pacia, autia, autib, xpaci = 0xdac10020, 0xdac11020, 0xdac11420, 0xdac143e0 // x0, x1
		pacda, autda               = 0xdac10820, 0xdac11820
		pacga                      = 0x9ac13000 // x0, x0, x1
	)
	run := func(x0, x1 uint64, prog ...uint32) (uint64, error) {
		c := newTest(t, prog...)
		c.SetFeatures(AllFeatures)
		c.R[0], c.R[1] = x0, x1
		err := c.Run(0, uint64(len(prog)))
		return c.R[0], err
	}
	for _, p := range []uint64{0, 0x7123456780, 0xb400007123456780, 1<<39 - 1, 0xffffff8000001000} {
		signed, err := run(p, 5, pacia)
		if err != nil || signed == p || (signed^p)&^pacBits != 0 {
			t.Errorf("%#x signed is %#x, %v", p, signed, err)
		}
		for name, prog := range map[string][]uint32{"autia": {pacia, autia}, "xpaci": {pacia, xpaci}, "autda": {pacda, autda}} {
			if v, err := run(p, 5, prog...); err != nil || v != p {
				t.Errorf("%s of %#x: %#x, %v", name, p, v, err)
			}
		}
		var undefined *UndefinedError
		if _, err := run(p, 5, pacia, autib); !errors.As(err, &undefined) || undefined.Insn != autib {
			t.Errorf("with another key: %v", err)
		}
		if _, err := run(signed, 6, autia); !errors.As(err, &undefined) {
			t.Errorf("with another modifier: %v", err)
		}
	}
	if v, err := run(1, 2, pacga); err != nil || v == 0 || v<<32 != 0 {
		t.Errorf("pacga: %#x, %v", v, err)
	}

	// Calls and returns, and a load, through signed addresses.
	c := newTest(t,
		0xdac123e0, // paciza x0
		0xd63f081f, // blraaz x0
		0xd4200000, // brk
		0xd503201f, // nop; here x0 leads
		0xd503233f, // paciasp
		0xaa1e03e2, // mov x2, x30
		0xd65f0bff, // retaa
	)
	c.SetFeatures(AllFeatures)
	c.R[0], c.R[rSP] = tCode+12, tData+64
	if err := c.Run(tCode+8, 0); err != nil || c.PC != tCode+8 || c.R[30] == c.PC || StripPAC(c.R[2]) != tCode+8 {
		t.Errorf("a call and its return: %v, pc %#x, lr %#x", err, c.PC, c.R[30])
	}
	c = newTest(t, 0xdac12be1, 0xf8201c22) // pacdza x1; ldraa x2, [x1, #8]!
	c.SetFeatures(AllFeatures)
	c.R[1] = tData
	if err := c.Mem.HostWrite(tData+8, []byte{42}); err != nil {
		t.Fatal(err)
	}
	if err := c.Run(0, 2); err != nil || c.R[2] != 42 || c.R[1] != tData+8 {
		t.Errorf("ldraa: %v, %d, %#x", err, c.R[2], c.R[1])
	}
	// Without the feature, a hint does nothing.
	c = newTest(t, 0xd503233f)
	c.R[30] = 0x1234
	if err := c.Run(0, 1); err != nil || c.R[30] != 0x1234 {
		t.Errorf("paciasp on a Cortex-A72: %v, %#x", err, c.R[30])
	}
}

func TestCASPOfTheLastPair(t *testing.T) { // x30 and xzr
	c := newTest(t, 0x487e7c80) // casp x30, xzr, x0, x1, [x4]
	c.SetFeatures(AllFeatures)
	old := append(binary.LittleEndian.AppendUint64(nil, 7), make([]byte, 8)...)
	if err := c.Mem.HostWrite(tData, old); err != nil {
		t.Fatal(err)
	}
	c.R[30], c.R[0], c.R[1], c.R[4], c.R[rSP] = 7, 8, 9, tData, 99
	b := make([]byte, 16)
	if err := c.Run(0, 1); err != nil || c.Mem.HostRead(tData, b) != nil || !bytes.Equal(b, append(binary.LittleEndian.AppendUint64(nil, 8), 9, 0, 0, 0, 0, 0, 0, 0)) || c.R[rSP] != 99 || c.R[rZR] != 0 {
		t.Errorf("%v, %x, sp %d", err, b, c.R[rSP])
	}
}

func TestFeatures(t *testing.T) {
	if f := ParseFeatures(AllFeatures.String()); f != AllFeatures {
		t.Errorf("read back: %s", f)
	}
	if f := ParseFeatures("fp sve fphp neverland"); f != HasFP|HasFPHP {
		t.Errorf("of names there is nothing for: %s", f)
	}
	if a, b := (HasBTI | HasATOMICS).HWCap(); a != 1<<8 || b != 1<<17 {
		t.Errorf("%#x, %#x", a, b)
	}
	// What Linux lets a program read of a processor with all of them. The values are
	// those QEMU gives, but for what is not here, and for the newest, which are of the documentation.
	for reg, want := range map[uint32]uint64{0xd5380400: 0x0001000000110011, 0xd5380420: 0x21, 0xd5380600: 0x1021111110212120,
		0xd5380620: 0x0011101101211052, 0xd5380700: 1<<60 | 0xff000000, 0xd5380740: 1 << 32, 0xd5380640: 1<<4 | 2, 0xd5380720: 1 << 44, 0xd53800a0: 1 << 31} {
		c := newTest(t, reg)
		c.SetFeatures(AllFeatures)
		if err := c.Run(0, 1); err != nil || c.R[0] != want {
			t.Errorf("%s: %#x, %v, want %#x", Disasm(reg, 0), c.R[0], err, want)
		}
	}
	// PSTATE.DIT and SSBS keep what is written, thread by thread.
	c := newTest(t, 0xd503415f, 0xd503403f, 0xd53b42a0, 0xd53b42c1) // msr dit, #1; msr ssbs, #0; mrs x0, dit; mrs x1, ssbs
	c.SetFeatures(AllFeatures)
	before := c.SaveContext()
	if err := c.Run(0, 4); err != nil || c.R[0] != 1<<24 || c.R[1] != 0 {
		t.Errorf("%v: dit %#x, ssbs %#x", err, c.R[0], c.R[1])
	}
	c.RestoreContext(before)
	c.PC = tCode + 8
	if err := c.Run(0, 2); err != nil || c.R[0] != 0 || c.R[1] != 1<<12 {
		t.Errorf("%v: dit %#x, ssbs %#x, in another thread", err, c.R[0], c.R[1])
	}
}

// What each instruction needs, by its name.
func TestNewerNeeds(t *testing.T) {
	needs := map[string]string{
		"cas": "atomics", "ld[acesu]|st[acesu]|swp": "atomics", "ldapr": "lrcpc", "ldapur|stlur": "ilrcpc", "ldra": "paca",
		"pac|aut|xpac|b[lr]*a[ab]|reta": "paca", "pacga": "pacg", "eor3|rax1|xar|bcax": "sha3", "sha512": "sha512", "sm3": "sm3", "sm4": "sm4",
		"sqrdml": "asimdrdm", "[su]dot": "asimddp", "usdot|sudot|[su]+mmla": "i8mm", "bf": "bf16", "fml[as]l": "asimdfhm",
		"fcmla|fcadd": "fcma", "frint(32|64)": "frint", "fjcvtzs": "jscvt", "cfinv|rmif|setf": "flagm", "[xa]+flag": "flagm2",
	}
	names := map[*regexp.Regexp]Features{}
	for re, f := range needs {
		names[regexp.MustCompile("^("+re+")")] = ParseFeatures(f)
	}
	n := 0
	for line := range strings.Lines(string(unzip(t, "testdata/newer.txt.gz"))) {
		word, text, _ := strings.Cut(strings.TrimSpace(line), " ")
		if text == "*" || text == "-" {
			continue
		}
		name, rest, _ := strings.Cut(text, " ")
		var want Features
		longest := 0
		for re, f := range names {
			if m := re.FindString(name); len(m) > longest {
				longest, want = len(m), f
			}
		}
		if want == HasFCMA && strings.Contains(rest, "h") {
			want |= HasASIMDHP
		}
		v, _ := strconv.ParseUint(word, 16, 32)
		if longest == 0 { // msr dit, of halves
			continue
		}
		if got := Needs(uint32(v)); got != want {
			t.Errorf("%s needs %s, want %s", text, got, want)
		}
		n++
	}
	for raw, want := range map[uint32]Features{
		0xd503415f: HasDIT, 0xd53b42a0: HasDIT, 0xd503403f: HasSSBS, 0xd53b42c0: HasSSBS, 0xd65f0bff: HasPACA,
		0xd500401f: HasFLAGM, 0xd500403f: HasFLAGM2, 0xd500405f: HasFLAGM2, 0x1ee22820: HasFPHP, 0x4e421420: HasASIMDHP,
		0xd53b2400: HasRNG, 0xd53b2420: HasRNG, 0xd51b2400: 0, 0xd53be0a0: HasECV, 0xd53be0c0: HasECV, 0xd51be0c0: 0,
		0xd5031003: HasWFXT, 0xd5031023: HasWFXT, 0xd5031043: 0, 0xd50320df: 0, // wfet x3, wfit x3, none, dgh
		0xd53342a0: 0, 0xd5180600: 0, 0xd503233f: 0, // mrs s2_3_c4_c2_5, a write to an identification register, a hint
	} {
		if got := Needs(raw); got != want {
			t.Errorf("%s needs %s, want %s", Disasm(raw, 0), got, want)
		}
	}
	if n < 5000 {
		t.Errorf("%d words", n)
	}
}

// Conversions at their edges, with the values of the architecture's definition.
func TestNewerConversions(t *testing.T) {
	for v, want := range map[float64]struct {
		r     uint64
		exact bool
	}{
		0: {0, true}, 5: {5, true}, -5: {0xfffffffb, true}, 1.5: {1, false}, -1.5: {0xffffffff, false},
		math.MinInt32: {0x80000000, true}, math.MaxInt32: {0x7fffffff, true}, math.MaxInt32 + 1: {0x80000000, false},
		-(1 << 33) - 3: {0xfffffffd, false}, 1e300: {0, false}, math.Inf(1): {0, false},
	} {
		if r, z := javaScript(t, v); r != want.r || z != want.exact {
			t.Errorf("fjcvtzs of %v: %#x, %v", v, r, z)
		}
	}
	for _, v := range []float64{math.Copysign(0, -1), math.NaN()} {
		if r, z := javaScript(t, v); r != 0 || z {
			t.Errorf("fjcvtzs of %v: %#x, %v", v, r, z)
		}
	}
	for v, want := range map[uint64]uint64{
		0x3f808000: 0x3f80, 0x3f818000: 0x3f82, 0x3f828000: 0x3f82, 0x3f808001: 0x3f81, 0x7f7fffff: 0x7f80, 0x80000001: 0x8000,
		0x7f800001: 0x7fc0, 0xffc10000: 0xffc1,
	} {
		if got := toBF16(v); got != want {
			t.Errorf("%#x to bf16: %#x, want %#x", v, got, want)
		}
	}
}

func javaScript(t *testing.T, v float64) (uint64, bool) {
	c := newTest(t, 0x1e7e0020) // fjcvtzs w0, d1
	c.SetFeatures(AllFeatures)
	c.V[1][0], c.NZCV = math.Float64bits(v), 0xf0000000
	if err := c.Run(0, 1); err != nil {
		t.Fatal(err)
	}
	return c.R[0], c.NZCV == flagZ
}

// An invalid product is the default NaN, but if what is added to it is a signaling one.
func TestInvalidProductPlusNaN(t *testing.T) {
	quiet, signaling := math.Float64frombits(0xfff8000040000000), math.Float64frombits(0xfff0000040000000)
	for ft, o := range fpTypes {
		if o.sz == 0 {
			continue
		}
		if r := fma(math.Inf(1), 0, quiet, o); math.Float64bits(r) != 0x7ff8000000000000 {
			t.Errorf("type %d: %#x", ft, math.Float64bits(r))
		}
		if r := fma(0, math.Inf(-1), signaling, o); math.Float64bits(r) != 0xfff8000040000000 {
			t.Errorf("type %d, signaling: %#x", ft, math.Float64bits(r))
		}
		if r := fma(2, 0, quiet, o); math.Float64bits(r) != 0xfff8000040000000 {
			t.Errorf("type %d, of a valid product: %#x", ft, math.Float64bits(r))
		}
	}
}

func TestSignedCalls(t *testing.T) {
	const modifier = 77
	for raw, key := range map[uint32]uint8{
		0xd71f0801: pacIA, 0xd71f0c01: pacIB, 0xd73f0801: pacIA, 0xd73f0c01: pacIB, // braa, brab, blraa, blrab x0, x1
	} {
		c := newTest(t, raw)
		c.SetFeatures(AllFeatures)
		c.R[0], c.R[1], c.R[30] = tCode+64, modifier, 5
		c.R[0] ^= pacOf(c.R[0], modifier, key) & pacBits
		link := uint64(5)
		if raw>>21&1 == 1 {
			link = tCode + 4
		}
		if err := c.Run(0, 1); err != nil || c.PC != tCode+64 || c.R[30] != link {
			t.Errorf("%s: %v, pc %#x, lr %#x", Disasm(raw, 0), err, c.PC, c.R[30])
		}
		if c.PC, c.R[1] = tCode, modifier+1; c.Run(0, 1) == nil {
			t.Errorf("%s with another modifier went on", Disasm(raw, 0))
		}
	}
	// Each hint is the instruction with its operands spelled out.
	for _, p := range [][2]uint32{
		{0xd503211f, 0xdac10211}, {0xd503215f, 0xdac10611}, // pacia1716, pacib1716
		{0xd503231f, 0xdac123fe}, {0xd503235f, 0xdac127fe}, // paciaz, pacibz
		{0xd503233f, 0xdac103fe}, {0xd503237f, 0xdac107fe}, // paciasp, pacibsp
	} {
		var got [2]uint64
		for k, raw := range p {
			c := newTest(t, raw)
			c.SetFeatures(AllFeatures)
			c.R[16], c.R[17], c.R[30], c.R[rSP] = 1, 0x1000, 0x2000, 0x3000
			if err := c.Run(0, 1); err != nil {
				t.Fatal(err)
			}
			got[k] = c.R[17] ^ c.R[30]
		}
		if got[0] != got[1] || got[0] == 0x3000 {
			t.Errorf("%s is not %s: %#x", Disasm(p[0], 0), Disasm(p[1], 0), got)
		}
	}
	// The signature takes all the bits there are for it, and no other.
	all := uint64(0)
	for m := range uint64(64) {
		c := newTest(t, 0xdac10020)
		c.SetFeatures(AllFeatures)
		c.R[0], c.R[1] = 0x1234, m
		if err := c.Run(0, 1); err != nil {
			t.Fatal(err)
		}
		all |= c.R[0] ^ 0x1234
	}
	if all != 0x007fff8000000000 {
		t.Errorf("the signature is in %#x", all)
	}
	c := newTest(t, 0x9adf3000) // pacga x0, x0, sp
	c.SetFeatures(AllFeatures)
	c.R[0], c.R[rSP] = 9, 0x5000
	if err := c.Run(0, 1); err != nil || c.R[0] != pacOf(9, 0x5000, pacGA)&^0xffffffff {
		t.Errorf("pacga with sp: %v, %#x", err, c.R[0])
	}
}

// Processors with a part of them: the fields that count up, and the numbers of Linux.
func TestSomeFeatures(t *testing.T) {
	for list, want := range map[string][2]uint64{
		"flagm dcpop lrcpc": {1<<52 | 0x11120, 1<<20 | 1}, "sha512 flagm flagm2": {2<<52 | 0x12120, 0}, "lrcpc ilrcpc dcpop dcpodp": {0x11120, 2<<20 | 2},
	} {
		for k, raw := range []uint32{0xd5380600, 0xd5380620} {
			c := newTest(t, raw)
			c.SetFeatures(ParseFeatures(list + " cpuid"))
			if err := c.Run(0, 1); err != nil || c.R[0] != want[k] {
				t.Errorf("%s of %s: %#x, %v, want %#x", Disasm(raw, 0), list, c.R[0], err, want[k])
			}
		}
	}
	for name, f := range map[string]Features{"sb": HasSB, "pacg": HasPACG, "dcpodp": 1 << 32, "flagm2": HasFLAGM2, "frint": HasFRINT, "i8mm": HasI8MM, "bf16": HasBF16, "bti": HasBTI, "dgh": 1 << 47, "rng": 1 << 48, "ecv": 1 << 51, "afp": 1 << 52, "rpres": 1 << 53, "wfxt": 1 << 63, "asimdfhm": HasASIMDFHM} {
		if got := ParseFeatures(name); got != f || got == 0 {
			t.Errorf("%s is %#x", name, uint64(got))
		}
	}
}

// The Oryon of a Snapdragon 8 Elite: what a Galaxy S25+ says in /proc/cpuinfo
// (github.com/hrw/arm-socs-table, 115), against ID_AA64ISAR0_EL1 as read in a OnePlus Ace 6
// (github.com/SUlTlUS/hackios-oneplus-ace6-plq110), without the field that Linux hides: TLB.
const oryon = "fp asimd evtstrm aes pmull sha1 sha2 crc32 atomics fphp asimdhp cpuid asimdrdm jscvt fcma lrcpc dcpop sha3 sm3 sm4 asimddp sha512 " +
	"asimdfhm dit uscat ilrcpc flagm ssbs sb paca pacg dcpodp flagm2 frint i8mm bf16 rng bti ecv afp rpres"

func TestOryon(t *testing.T) {
	f := ParseFeatures(oryon)
	if f.String() != oryon {
		t.Errorf("not all that it says: %s", f)
	}
	for raw, want := range map[uint32]uint64{
		0xd5380600: 0x1221111110212120 &^ (0xf << 56),                           // id_aa64isar0_el1
		0xd5380640: 1 << 4, 0xd5380720: 1 << 44, 0xd5380700: 1<<60 | 0xff000000, // isar2, mmfr1, mmfr0
	} {
		c := newTest(t, raw)
		c.SetFeatures(f)
		if err := c.Run(0, 1); err != nil || c.R[0] != want {
			t.Errorf("%s: %#x, %v, want %#x", Disasm(raw, 0), c.R[0], err, want)
		}
	}

	words := []uint32{
		0xd53b2400,             // mrs x0, rndr
		0xd53b2421,             // mrs x1, rndrrs
		0xd53be0a2, 0xd53be0c3, // mrs x2, cntpctss_el0; mrs x3, cntvctss_el0
		0xd51b4404, 0xd53b4405, // msr fpcr, x4; mrs x5, fpcr
	}
	c := newTest(t, words...)
	c.SetFeatures(f)
	c.R[4] = 0xffffffff
	n := byte(0)
	c.Random = func(b []byte) {
		for i := range b {
			n++
			b[i] = n
		}
	}
	c.NZCV = 0xf0000000
	if err := c.Run(0, 6); err != nil || c.R[0] != 0x0807060504030201 || c.R[1] != 0x100f0e0d0c0b0a09 || c.NZCV != 0 {
		t.Errorf("%v: %#x, %#x, flags %#x", err, c.R[0], c.R[1], c.NZCV)
	}
	if c.R[2] == 0 || c.R[3] != c.R[2]+1 {
		t.Errorf("the counter: %d, %d", c.R[2], c.R[3])
	}
	if c.R[5] != fpcrMask|fpcrAFP {
		t.Errorf("fpcr %#x", c.R[5])
	}

	c = newTest(t, words[0]) // with no numbers ready
	c.SetFeatures(f)
	c.R[0] = 9
	if err := c.Run(0, 1); err != nil || c.R[0] != 0 || c.NZCV != 1<<30 {
		t.Errorf("%v: %#x, flags %#x", err, c.R[0], c.NZCV)
	}
	for _, raw := range words[:4] { // which a processor of before does not have
		c = newTest(t, raw)
		c.SetFeatures(f &^ (HasRNG | HasECV))
		if err := c.Run(0, 1); err == nil {
			t.Errorf("%s runs without its feature", Disasm(raw, 0))
		}
	}
	c = newTest(t, words[4], words[5])
	c.SetFeatures(f &^ HasAFP)
	c.R[4] = 7
	if err := c.Run(0, 2); err != nil || c.R[5] != 0 {
		t.Errorf("fpcr without afp: %v, %#x", err, c.R[5])
	}
}
