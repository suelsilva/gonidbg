package arm64

import (
	"bufio"
	"fmt"
	"math"
	"math/big"
	"math/rand/v2"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The reference for this file's instructions: testdata/neon_sat.txt pairs each
// encoding with the assembly text LLVM prints for it, and the expected result is
// computed from that text by definition, in arbitrary precision. Nothing is shared
// with the implementation, neither the decoding nor the arithmetic.

type refOperand struct {
	reg, esize, lanes int // esize in bits
	index             int // -1 unless a single element
}

var refReg = regexp.MustCompile(`^(?:v(\d+)\.(\d*)([bhsd])(?:\[(\d)\])?|([bhsd])(\d+))$`)

func parseRef(s string) (o refOperand, ok bool) {
	m := refReg.FindStringSubmatch(s)
	if m == nil {
		return o, false
	}
	bits := map[string]int{"b": 8, "h": 16, "s": 32, "d": 64}
	o.index = -1
	if m[5] != "" {
		o.reg, _ = strconv.Atoi(m[6])
		o.esize, o.lanes = bits[m[5]], 1
		return o, true
	}
	o.reg, _ = strconv.Atoi(m[1])
	o.esize = bits[m[3]]
	if m[4] != "" {
		o.index, _ = strconv.Atoi(m[4])
	} else {
		o.lanes, _ = strconv.Atoi(m[2])
	}
	return o, true
}

func bigLane(v Vec, esize, l int, signed bool) *big.Int {
	x := new(big.Int).SetUint64(getLane(v, esize/8, l))
	if signed && x.Bit(esize-1) == 1 {
		x.Sub(x, new(big.Int).Lsh(big.NewInt(1), uint(esize)))
	}
	return x
}

// clamp saturates v to n bits and reports whether that changed it.
func clamp(v *big.Int, n int, unsigned bool) (*big.Int, bool) {
	lo, hi := new(big.Int), new(big.Int).Lsh(big.NewInt(1), uint(n))
	if !unsigned {
		hi.Rsh(hi, 1)
		lo.Neg(hi)
	}
	hi.Sub(hi, big.NewInt(1))
	if v.Cmp(lo) < 0 {
		return lo, true
	}
	if v.Cmp(hi) > 0 {
		return hi, true
	}
	return v, false
}

// shiftBig is floor(v * 2^by), or the nearest integer (ties up) if round.
func shiftBig(v *big.Int, by int, round bool) *big.Int {
	if by >= 0 {
		return new(big.Int).Lsh(v, uint(by))
	}
	x := new(big.Int).Set(v)
	if round {
		x.Add(x, new(big.Int).Lsh(big.NewInt(1), uint(-by-1)))
	}
	return x.Rsh(x, uint(-by)) // floors
}

func reference(text string, regs [32]Vec) (rd int, want Vec, qc bool, err error) {
	name, rest, _ := strings.Cut(text, " ")
	var ops []refOperand
	imm := 0
	for _, f := range strings.Split(rest, ", ") {
		if o, ok := parseRef(f); ok {
			ops = append(ops, o)
		} else if v, e := strconv.ParseInt(strings.TrimPrefix(f, "#"), 0, 32); e == nil {
			imm = int(v)
		} else {
			return 0, want, false, fmt.Errorf("operand %q", f)
		}
	}
	d, n := ops[0], ops[1]
	high := 0
	base := strings.TrimSuffix(name, "2")
	if base != name {
		high = 1
	}
	unsigned := name[0] == 'u'
	old := regs[d.reg]
	put := func(l int, v *big.Int) {
		m := new(big.Int).And(v, new(big.Int).SetUint64(mask(uint(d.esize)))) // two's complement
		setLane(&want, d.esize/8, l, m.Uint64())
	}
	sat := func(v *big.Int, n int, unsigned bool) *big.Int {
		r, hit := clamp(v, n, unsigned)
		qc = qc || hit
		return r
	}
	second := func(l int, signed bool) *big.Int {
		o := ops[2]
		if o.index >= 0 {
			l = o.index
		}
		return bigLane(regs[o.reg], o.esize, l, signed)
	}
	lanes := d.lanes
	switch {
	case d.esize < n.esize: // narrowing
		lanes = n.lanes
		if high == 1 {
			want[0] = old[0]
		}
	case d.esize > n.esize && high == 1:
		high = n.lanes / 2
	default:
		high = 0
	}
	for l := range lanes {
		signed := !unsigned
		switch base {
		case "sqadd", "uqadd", "sqsub", "uqsub":
			a, b := bigLane(regs[n.reg], n.esize, l, signed), second(l, signed)
			if strings.HasSuffix(base, "sub") {
				b.Neg(b)
			}
			put(l, sat(a.Add(a, b), d.esize, unsigned))
		case "suqadd", "usqadd":
			a, b := bigLane(old, d.esize, l, base == "suqadd"), bigLane(regs[n.reg], n.esize, l, base == "usqadd")
			put(l, sat(a.Add(a, b), d.esize, base == "usqadd"))
		case "sqabs":
			a := bigLane(regs[n.reg], n.esize, l, true)
			put(l, sat(a.Abs(a), d.esize, false))
		case "sqneg":
			a := bigLane(regs[n.reg], n.esize, l, true)
			put(l, sat(a.Neg(a), d.esize, false))
		case "sqdmulh", "sqrdmulh":
			a := bigLane(regs[n.reg], n.esize, l, true)
			a.Mul(a, second(l, true)).Lsh(a, 1)
			put(l, sat(shiftBig(a, -d.esize, base == "sqrdmulh"), d.esize, false))
		case "sqdmull", "sqdmlal", "sqdmlsl":
			a := bigLane(regs[n.reg], n.esize, high+l, true)
			p := sat(a.Mul(a, second(high+l, true)).Lsh(a, 1), d.esize, false)
			acc := bigLane(old, d.esize, l, true)
			switch base {
			case "sqdmlal":
				p = sat(acc.Add(acc, p), d.esize, false)
			case "sqdmlsl":
				p = sat(acc.Sub(acc, p), d.esize, false)
			}
			put(l, p)
		case "sqshl", "uqshl", "srshl", "urshl", "sqrshl", "uqrshl", "sqshlu":
			by := imm
			if len(ops) == 3 {
				by = int(int8(second(l, false).Uint64()))
			}
			r := shiftBig(bigLane(regs[n.reg], n.esize, l, signed), by, strings.Contains(base, "r"))
			if base[1] == 'q' {
				r = sat(r, d.esize, unsigned || base == "sqshlu")
			}
			put(l, r)
		case "srshr", "urshr", "srsra", "ursra":
			r := shiftBig(bigLane(regs[n.reg], n.esize, l, signed), -imm, true)
			if strings.HasSuffix(base, "sra") {
				r.Add(r, bigLane(old, d.esize, l, false))
			}
			put(l, r)
		case "sqxtn", "uqxtn", "sqxtun", "sqshrn", "uqshrn", "sqrshrn", "uqrshrn", "sqshrun", "sqrshrun":
			v := bigLane(regs[n.reg], n.esize, l, signed)
			if imm != 0 {
				v = shiftBig(v, -imm, strings.Contains(base, "qr"))
			}
			put(high*n.lanes+l, sat(v, d.esize, unsigned || strings.HasSuffix(base, "un")))
			if name != base { // the high half
				put(n.lanes+l, new(big.Int).SetUint64(getLane(want, d.esize/8, high*n.lanes+l)))
				if high == 0 {
					want[0] = old[0]
				}
			}
		case "saddlp", "uaddlp", "sadalp", "uadalp":
			a := bigLane(regs[n.reg], n.esize, 2*l, signed)
			a.Add(a, bigLane(regs[n.reg], n.esize, 2*l+1, signed))
			if strings.HasSuffix(base, "dalp") {
				a.Add(a, bigLane(old, d.esize, l, false))
			}
			put(l, a)
		case "scvtf", "ucvtf":
			x := new(big.Float).SetPrec(200).SetInt(bigLane(regs[n.reg], n.esize, l, signed))
			x.SetMantExp(x, -imm)
			if d.esize == 32 {
				f, _ := x.Float32()
				setLane(&want, 4, l, uint64(math.Float32bits(f)))
			} else {
				f, _ := x.Float64()
				setLane(&want, 8, l, math.Float64bits(f))
			}
		case "fcvtzs", "fcvtzu":
			bits := getLane(regs[n.reg], n.esize/8, l)
			f := math.Float64frombits(bits)
			if n.esize == 32 {
				f = float64(math.Float32frombits(uint32(bits)))
			}
			var v *big.Int
			switch u := base == "fcvtzu"; {
			case math.IsNaN(f):
				v = new(big.Int)
			case math.IsInf(f, 0):
				v, _ = clamp(new(big.Int).Lsh(big.NewInt(int64(math.Copysign(1, f))), 100), d.esize, u)
			default:
				x := new(big.Float).SetPrec(2200).SetFloat64(f)
				v, _ = x.SetMantExp(x, imm).Int(nil)
				v, _ = clamp(v, d.esize, u)
			}
			put(l, v)
		default:
			return 0, want, false, fmt.Errorf("no reference for %q", name)
		}
	}
	return d.reg, want, qc, nil
}

func neonCases(t *testing.T) (words []uint32, texts []string) {
	t.Helper()
	f, err := os.Open("testdata/neon_sat.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for s := bufio.NewScanner(f); s.Scan(); {
		w, text, _ := strings.Cut(s.Text(), " ")
		v, err := strconv.ParseUint(w, 16, 32)
		if err != nil {
			t.Fatal(err)
		}
		words, texts = append(words, uint32(v)), append(texts, text)
	}
	return words, texts
}

// randomVec leans on the values where saturation and rounding go wrong.
func randomVec(r *rand.Rand) Vec {
	edges := []uint64{0, 1, 0x7f, 0x80, 0xff, 0x7fff, 0x8000, 0xffff, 0x7fffffff, 0x80000000, 0xffffffff, 1 << 63, 1<<63 - 1, math.MaxUint64,
		0x8000800080008000, 0x8000000080000000, 0x7fff7fff7fff7fff, 0x3f800000bf800000, 0x3ff0000000000000, 0x0102030405060708, 0xfffefdfcfbfaf9f8}
	var v Vec
	for i := range v {
		switch r.IntN(4) {
		case 0:
			v[i] = r.Uint64()
		case 1:
			v[i] = edges[r.IntN(len(edges))]
		case 2:
			v[i] = edges[r.IntN(len(edges))] + uint64(r.IntN(5)) - 2
		default:
			v[i] = r.Uint64() >> r.IntN(64)
		}
	}
	return v
}

func TestSaturatingNEON(t *testing.T) {
	words, texts := neonCases(t)
	r := rand.New(rand.NewPCG(1, 2))
	checked := 0
	for k, w := range words {
		if strings.HasPrefix(texts[k], "f") && !strings.HasPrefix(texts[k], "fcvtz") || strings.HasPrefix(texts[k], "ur") && strings.Contains(texts[k], "e") {
			continue // estimates: TestReciprocalEstimates
		}
		c := newTest(t, w)
		for range 40 {
			for i := range c.V {
				c.V[i] = randomVec(r)
			}
			before := c.V
			c.PC, c.FPSR = tCode, 0
			run(t, c, 1)
			rd, want, qc, err := reference(texts[k], before)
			if err != nil {
				t.Fatalf("%08x %s: %v", w, texts[k], err)
			}
			if c.V[rd] != want || (c.FPSR&fpsrQC != 0) != qc {
				t.Errorf("%08x %s = %x (QC %v), want %x (QC %v)", w, texts[k], c.V[rd], c.FPSR&fpsrQC != 0, want, qc)
				break
			}
			for i := range c.V {
				if i != rd && c.V[i] != before[i] {
					t.Fatalf("%08x %s changed v%d", w, texts[k], i)
				}
			}
			checked++
		}
	}
	if checked < 40000 {
		t.Errorf("only %d checks", checked)
	}
}

// The estimates have few significant bits, but the architecture defines them
// exactly: 1/x and 1/sqrt(x) at the middle of a 1/512 (or 1/256) wide interval,
// rounded to 8 fraction bits.
func TestReciprocalEstimates(t *testing.T) {
	est := func(w uint32, in float64) float64 {
		c := newTest(t, w)
		c.V[1] = Vec{math.Float64bits(in), 0}
		run(t, c, 1)
		return math.Float64frombits(c.V[0][0])
	}
	const frecpe, frsqrte, frecpx = 0x5ee1d820, 0x7ee1d820, 0x5ee1f820 // d0, d1
	for k := range 512 {
		x := 1 + (float64(k)+0.3)/512
		mid := 1 + (math.Floor(float64(k)/2)+0.5)/256
		want := math.Floor(512/mid+0.5) / 512
		if got := est(frecpe, x); got != want {
			t.Fatalf("frecpe(%v) = %v, want %v", x, got, want)
		}
		for _, scale := range []float64{1, 2} {
			y := x * scale
			// 128 intervals for each parity of the exponent
			mid := (1 + (math.Floor(float64(k)/4)+0.5)/128) * scale
			if scale == 1 {
				mid = 1 + (math.Floor(float64(k)/4)+0.5)/128
			}
			got := est(frsqrte, y)
			if got*256*scale != math.Trunc(got*256*scale) && got*512 != math.Trunc(got*512) {
				t.Fatalf("frsqrte(%v) = %v has more than 9 bits", y, got)
			}
			if rel := math.Abs(got*math.Sqrt(mid) - 1); rel > 1.0/256 {
				t.Fatalf("frsqrte(%v) = %v, off by %v", y, got, rel)
			}
		}
	}
	inf, nan := math.Inf(1), math.NaN()
	for _, tc := range []struct {
		w        uint32
		in, want float64
	}{
		{frecpe, 0, inf}, {frecpe, math.Copysign(0, -1), -inf}, {frecpe, inf, 0}, {frecpe, nan, nan}, {frecpe, -4, -0.2495117187500},
		{frecpe, 5e-324, inf}, {frsqrte, 0, inf}, {frsqrte, -1, nan}, {frsqrte, inf, 0}, {frecpx, 0, math.Float64frombits(0x7fe << 52)},
		{frecpx, 1, math.Float64frombits(0x400 << 52)}, {frecpx, -8, -math.Float64frombits(0x3fd << 52)},
	} {
		if tc.in == -4 {
			tc.want = -(math.Floor(512/(1+0.5/256)+0.5) / 512) / 4
		}
		if got := est(tc.w, tc.in); math.Float64bits(got) != math.Float64bits(tc.want) && !(got != got && tc.want != tc.want) {
			t.Errorf("%#x(%v) = %v, want %v", tc.w, tc.in, got, tc.want)
		}
	}
}

// Newton steps from the estimate converge, which is what they are for, over the
// whole range of exponents and in single precision too.
func TestReciprocalIterations(t *testing.T) {
	// frecpe s0,s1 ; frecps s2,s1,s0 ; fmul s0,s0,s2 ; frecps ; fmul
	// frsqrte s4,s1 ; fmul s5,s4,s4 ; frsqrts s5,s1,s5 ; fmul s4,s4,s5 ; again
	prog := []uint32{0x5ea1d820, 0x5e20fc22, 0x1e220800, 0x5e20fc22, 0x1e220800,
		0x7ea1d824, 0x1e240885, 0x5ea5fc25, 0x1e250884, 0x1e240885, 0x5ea5fc25, 0x1e250884}
	r := rand.New(rand.NewPCG(3, 4))
	for range 2000 {
		x := math.Float32frombits(uint32(1+r.IntN(252))<<23 | r.Uint32()>>9)
		c := newTest(t, prog...)
		c.V[1] = Vec{uint64(math.Float32bits(x)), 0}
		run(t, c, uint64(len(prog)))
		rec, rsq := math.Float32frombits(uint32(c.V[0][0])), math.Float32frombits(uint32(c.V[4][0]))
		if e := math.Abs(float64(rec)*float64(x) - 1); e > 1e-6 {
			t.Fatalf("1/%v = %v (error %g)", x, rec, e)
		}
		if e := math.Abs(float64(rsq)*math.Sqrt(float64(x)) - 1); e > 1e-6 {
			t.Fatalf("1/sqrt(%v) = %v (error %g)", x, rsq, e)
		}
	}
}

func TestIntegerEstimatesAndRoundToOdd(t *testing.T) {
	// urecpe v0.4s,v1.4s ; ursqrte v2.4s,v1.4s
	c := newTest(t, 0x4ea1c820, 0x6ea1c822)
	c.V[1] = Vec{0x80000000_7fffffff, 0xffffffff_3fffffff}
	run(t, c, 2)
	if want := (Vec{0xff800000_ffffffff, 0x80000000_ffffffff}); c.V[0] != want {
		t.Errorf("urecpe = %x, want %x", c.V[0], want)
	}
	if want := (Vec{0xb4800000_b5000000, 0x80000000_ffffffff}); c.V[2] != want {
		t.Errorf("ursqrte = %x, want %x", c.V[2], want)
	}
	// fcvtxn s0, d1
	for in, want := range map[float64]float32{
		1: 1, 1 + 0x1p-40: 1 + 0x1p-23, 1 + 0x1p-23 + 0x1p-40: 1 + 0x1p-23, -(1 + 0x1.8p-23): -(1 + 0x1p-23),
		1e300: math.MaxFloat32, -1e300: -math.MaxFloat32, 1e-300: math.SmallestNonzeroFloat32, math.Inf(1): float32(math.Inf(1)),
	} {
		c := newTest(t, 0x7e616820)
		c.V[1] = Vec{math.Float64bits(in), 7}
		run(t, c, 1)
		if got := math.Float32frombits(uint32(c.V[0][0])); got != want || c.V[0][0]>>32 != 0 || c.V[0][1] != 0 {
			t.Errorf("fcvtxn(%v) = %v, want %v", in, got, want)
		}
	}
}
