package dvm

import (
	"math"
	"math/big"
	"math/bits"
	"sync"
)

// java.lang.Math and StrictMath. The functions that have no exact answer are those of
// fdlibm, which StrictMath is defined by, to the last bit. (Go's own are other algorithms,
// whose last bit is another.) The C library of a device, which its Math asks, differs from
// them in a last bit now and then.

func hiWord(x float64) int32  { return int32(math.Float64bits(x) >> 32) }
func loWord(x float64) uint32 { return uint32(math.Float64bits(x)) }
func withHi(x float64, hi int32) float64 {
	return math.Float64frombits(uint64(uint32(hi))<<32 | uint64(loWord(x)))
}
func withLo(x float64, lo uint32) float64 {
	return math.Float64frombits(math.Float64bits(x)&^0xffffffff | uint64(lo))
}
func fromWords(hi int32, lo uint32) float64 {
	return math.Float64frombits(uint64(uint32(hi))<<32 | uint64(lo))
}

const (
	two54  = 1.80143985094819840000e+16
	twom54 = 5.55111512312578270212e-17
)

// The conversions to float64 around products keep the compiler from fusing them with a
// sum, which it does on some machines and which gives another last bit.

func kSin(x, y float64, iy int) float64 {
	const (
		s1 = -1.66666666666666324348e-01
		s2 = 8.33333333332248946124e-03
		s3 = -1.98412698298579493134e-04
		s4 = 2.75573137070700676789e-06
		s5 = -2.50507602534068634195e-08
		s6 = 1.58969099521155010221e-10
	)
	if hiWord(x)&0x7fffffff < 0x3e400000 && int(x) == 0 {
		return x
	}
	z := x * x
	v := z * x
	r := s2 + float64(z*(s3+float64(z*(s4+float64(z*(s5+float64(z*s6)))))))
	if iy == 0 {
		return x + float64(v*(s1+float64(z*r)))
	}
	return x - ((float64(z*(float64(0.5*y)-float64(v*r))) - y) - float64(v*s1))
}

func kCos(x, y float64) float64 {
	const (
		c1 = 4.16666666666666019037e-02
		c2 = -1.38888888888741095749e-03
		c3 = 2.48015872894767294178e-05
		c4 = -2.75573143513906633035e-07
		c5 = 2.08757232129817482790e-09
		c6 = -1.13596475577881948265e-11
	)
	ix := hiWord(x) & 0x7fffffff
	if ix < 0x3e400000 && int(x) == 0 {
		return 1
	}
	z := x * x
	r := z * (c1 + float64(z*(c2+float64(z*(c3+float64(z*(c4+float64(z*(c5+float64(z*c6))))))))))
	if ix < 0x3fd33333 {
		return 1 - (float64(0.5*z) - (float64(z*r) - float64(x*y)))
	}
	qx := 0.28125
	if ix <= 0x3fe90000 {
		qx = fromWords(ix-0x00200000, 0)
	}
	hz := float64(0.5*z) - qx
	a := 1 - qx
	return a - (hz - (float64(z*r) - float64(x*y)))
}

func kTan(x, y float64, iy int) float64 {
	const (
		pio4   = 7.85398163397448278999e-01
		pio4lo = 3.06161699786838301793e-17
	)
	t := [...]float64{3.33333333333334091986e-01, 1.33333333333201242699e-01, 5.39682539762260521377e-02, 2.18694882948595424599e-02,
		8.86323982359930005737e-03, 3.59207910759131235356e-03, 1.45620945432529025516e-03, 5.88041240820264096874e-04,
		2.46463134818469906812e-04, 7.81794442939557092300e-05, 7.14072491382608190305e-05, -1.85586374855275456654e-05, 2.59073051863633712884e-05}
	hx := hiWord(x)
	ix := hx & 0x7fffffff
	if ix < 0x3e300000 && int(x) == 0 {
		if uint32(ix)|loWord(x)|uint32(iy+1) == 0 {
			return 1 / math.Abs(x)
		}
		if iy == 1 {
			return x
		}
		w := x + y
		z := withLo(w, 0)
		v := y - (z - x)
		a := -1 / w
		tt := withLo(a, 0)
		s := 1 + float64(tt*z)
		return tt + float64(a*(s+float64(tt*v)))
	}
	if ix >= 0x3FE59428 {
		if hx < 0 {
			x, y = -x, -y
		}
		z := pio4 - x
		w := pio4lo - y
		x, y = z+w, 0
	}
	z := x * x
	w := z * z
	r := t[1] + float64(w*(t[3]+float64(w*(t[5]+float64(w*(t[7]+float64(w*(t[9]+float64(w*t[11])))))))))
	v := z * (t[2] + float64(w*(t[4]+float64(w*(t[6]+float64(w*(t[8]+float64(w*(t[10]+float64(w*t[12]))))))))))
	s := z * x
	r = y + float64(z*(float64(s*(r+v))+y))
	r += float64(t[0] * s)
	w = x + r
	if ix >= 0x3FE59428 {
		v = float64(iy)
		return float64(1-(hx>>30)&2) * (v - float64(2.0*(x-(float64(w*w/(w+v))-r))))
	}
	if iy == 1 {
		return w
	}
	z = withLo(w, 0)
	v = r - (z - x)
	a := -1.0 / w
	tt := withLo(a, 0)
	s = 1.0 + float64(tt*z)
	return tt + float64(a*(s+float64(tt*v)))
}

const (
	invpio2 = 6.36619772367581382433e-01
	pio2_1  = 1.57079632673412561417e+00
	pio2_1t = 6.07710050650619224932e-11
	pio2_2  = 6.07710050630396597660e-11
	pio2_2t = 2.02226624879595063154e-21
	pio2_3  = 2.02226624871116645580e-21
	pio2_3t = 8.47842766036889956997e-32
)

// remPio2 is x less the nearest multiple n of pi/2, in two parts.
func remPio2(x float64) (n int, y0, y1 float64) {
	hx := hiWord(x)
	ix := hx & 0x7fffffff
	if ix <= 0x3fe921fb {
		return 0, x, 0
	}
	if ix < 0x4002d97c { // |x| < 3pi/4
		s, n := 1.0, 1
		if hx < 0 {
			s, n = -1, -1
		}
		z := x - float64(s*pio2_1)
		if ix != 0x3ff921fb {
			y0 = z - float64(s*pio2_1t)
			y1 = (z - y0) - float64(s*pio2_1t)
		} else {
			z -= float64(s * pio2_2)
			y0 = z - float64(s*pio2_2t)
			y1 = (z - y0) - float64(s*pio2_2t)
		}
		return n, y0, y1
	}
	if ix <= 0x413921fb { // |x| <= 2^19*(pi/2)
		t := math.Abs(x)
		n = int(float64(t*invpio2) + 0.5)
		fn := float64(n)
		r := t - float64(fn*pio2_1)
		w := fn * pio2_1t
		y0 = r - w
		j := ix >> 20
		if n >= 32 || ix == hiWord(fn*pio2Hi) { // close to a multiple
			if i := j - (hiWord(y0)>>20)&0x7ff; i > 16 {
				t = r
				w = fn * pio2_2
				r = t - w
				w = float64(fn*pio2_2t) - ((t - r) - w)
				y0 = r - w
				if i = j - (hiWord(y0)>>20)&0x7ff; i > 49 {
					t = r
					w = fn * pio2_3
					r = t - w
					w = float64(fn*pio2_3t) - ((t - r) - w)
					y0 = r - w
				}
			}
		}
		y1 = (r - y0) - w
		if hx < 0 {
			return -n, -y0, -y1
		}
		return n, y0, y1
	}
	if ix >= 0x7ff00000 {
		return 0, x - x, x - x
	}
	return remPio2Large(x)
}

// remPio2Large does with whole numbers what fdlibm does with pieces of floating ones:
// both are the true remainder, rounded to a double and what is left of it.
func remPio2Large(x float64) (n int, y0, y1 float64) {
	const prec = 1400
	f := new(big.Float).SetPrec(prec).SetFloat64(math.Abs(x))
	half := new(big.Float).SetPrec(prec).Quo(bigPi(), big.NewFloat(2))
	q, _ := new(big.Float).SetPrec(prec).Add(new(big.Float).SetPrec(prec).Quo(f, half), big.NewFloat(0.5)).Int(nil)
	n = int(new(big.Int).And(q, big.NewInt(7)).Int64())
	r := new(big.Float).SetPrec(prec).Sub(f, new(big.Float).SetPrec(prec).Mul(new(big.Float).SetPrec(prec).SetInt(q), half))
	y0, _ = r.Float64()
	y1, _ = new(big.Float).SetPrec(prec).Sub(r, new(big.Float).SetPrec(prec).SetFloat64(y0)).Float64()
	if x < 0 {
		return -n, -y0, -y1
	}
	return n, y0, y1
}

// bigPi is pi to 1400 bits, by Machin's formula.
var bigPi = sync.OnceValue(func() *big.Float {
	const size = 1500
	arctan := func(inverse int64) *big.Int {
		one := new(big.Int).Lsh(big.NewInt(1), size)
		term := new(big.Int).Quo(one, big.NewInt(inverse))
		sum, square := new(big.Int).Set(term), big.NewInt(inverse*inverse)
		for k := int64(3); term.Sign() != 0; k += 2 {
			term.Quo(term, square)
			if t := new(big.Int).Quo(term, big.NewInt(k)); k%4 == 3 {
				sum.Sub(sum, t)
			} else {
				sum.Add(sum, t)
			}
		}
		return sum
	}
	pi := arctan(5)
	pi.Lsh(pi, 4).Sub(pi, new(big.Int).Lsh(arctan(239), 2))
	return new(big.Float).SetPrec(1400).SetMantExp(new(big.Float).SetPrec(1400).SetInt(pi), -size)
})

func jSin(x float64) float64 {
	if hiWord(x)&0x7fffffff <= 0x3fe921fb {
		return kSin(x, 0, 0)
	}
	n, y0, y1 := remPio2(x)
	switch n & 3 {
	case 0:
		return kSin(y0, y1, 1)
	case 1:
		return kCos(y0, y1)
	case 2:
		return -kSin(y0, y1, 1)
	}
	return -kCos(y0, y1)
}

func jCos(x float64) float64 {
	if hiWord(x)&0x7fffffff <= 0x3fe921fb {
		return kCos(x, 0)
	}
	n, y0, y1 := remPio2(x)
	switch n & 3 {
	case 0:
		return kCos(y0, y1)
	case 1:
		return -kSin(y0, y1, 1)
	case 2:
		return -kCos(y0, y1)
	}
	return kSin(y0, y1, 1)
}

func jTan(x float64) float64 {
	if hiWord(x)&0x7fffffff <= 0x3fe921fb {
		return kTan(x, 0, 1)
	}
	n, y0, y1 := remPio2(x)
	return kTan(y0, y1, 1-(n&1)<<1)
}

const (
	pio2Hi = 1.57079632679489655800e+00
	pio2Lo = 6.12323399573676603587e-17
	pio4Hi = 7.85398163397448278999e-01
)

func asinRatio(t float64) float64 {
	const (
		pS0 = 1.66666666666666657415e-01
		pS1 = -3.25565818622400915405e-01
		pS2 = 2.01212532134862925881e-01
		pS3 = -4.00555345006794114027e-02
		pS4 = 7.91534994289814532176e-04
		pS5 = 3.47933107596021167570e-05
		qS1 = -2.40339491173441421878e+00
		qS2 = 2.02094576023350569471e+00
		qS3 = -6.88283971605453293030e-01
		qS4 = 7.70381505559019352791e-02
	)
	p := t * (pS0 + float64(t*(pS1+float64(t*(pS2+float64(t*(pS3+float64(t*(pS4+float64(t*pS5))))))))))
	q := 1 + float64(t*(qS1+float64(t*(qS2+float64(t*(qS3+float64(t*qS4)))))))
	return p / q
}

func jAsin(x float64) float64 {
	hx := hiWord(x)
	ix := hx & 0x7fffffff
	if ix >= 0x3ff00000 {
		if uint32(ix-0x3ff00000)|loWord(x) == 0 {
			return float64(x*pio2Hi) + float64(x*pio2Lo)
		}
		return (x - x) / (x - x)
	}
	if ix < 0x3fe00000 {
		if ix < 0x3e400000 {
			return x
		}
		return x + float64(x*asinRatio(x*x))
	}
	w := 1 - math.Abs(x)
	t := w * 0.5
	r := asinRatio(t)
	s := math.Sqrt(t)
	if ix >= 0x3FEF3333 {
		t = pio2Hi - (float64(2.0*(s+float64(s*r))) - pio2Lo)
	} else {
		w = withLo(s, 0)
		c := (t - float64(w*w)) / (s + w)
		p := float64(float64(2.0*s)*r) - (pio2Lo - float64(2.0*c))
		q := pio4Hi - float64(2.0*w)
		t = pio4Hi - (p - q)
	}
	if hx > 0 {
		return t
	}
	return -t
}

func jAcos(x float64) float64 {
	hx := hiWord(x)
	ix := hx & 0x7fffffff
	if ix >= 0x3ff00000 {
		if uint32(ix-0x3ff00000)|loWord(x) == 0 {
			if hx > 0 {
				return 0
			}
			return math.Pi + float64(2.0*pio2Lo)
		}
		return (x - x) / (x - x)
	}
	switch {
	case ix < 0x3fe00000:
		if ix <= 0x3c600000 {
			return pio2Hi + pio2Lo
		}
		return pio2Hi - (x - (pio2Lo - float64(x*asinRatio(x*x))))
	case hx < 0:
		z := (1 + x) * 0.5
		s := math.Sqrt(z)
		w := float64(asinRatio(z)*s) - pio2Lo
		return math.Pi - float64(2.0*(s+w))
	}
	z := (1 - x) * 0.5
	s := math.Sqrt(z)
	df := withLo(s, 0)
	c := (z - float64(df*df)) / (s + df)
	w := float64(asinRatio(z)*s) + c
	return 2.0 * (df + w)
}

func jAtan(x float64) float64 {
	hi := [...]float64{4.63647609000806093515e-01, 7.85398163397448278999e-01, 9.82793723247329054082e-01, 1.57079632679489655800e+00}
	lo := [...]float64{2.26987774529616870924e-17, 3.06161699786838301793e-17, 1.39033110312309984516e-17, 6.12323399573676603587e-17}
	a := [...]float64{3.33333333333329318027e-01, -1.99999999998764832476e-01, 1.42857142725034663711e-01, -1.11111104054623557880e-01,
		9.09088713343650656196e-02, -7.69187620504482999495e-02, 6.66107313738753120669e-02, -5.83357013379057348645e-02,
		4.97687799461593236017e-02, -3.65315727442169155270e-02, 1.62858201153657823623e-02}
	hx := hiWord(x)
	ix := hx & 0x7fffffff
	if ix >= 0x44100000 {
		if x != x {
			return x
		}
		if hx > 0 {
			return hi[3] + lo[3]
		}
		return -hi[3] - lo[3]
	}
	id := -1
	if ix < 0x3fdc0000 {
		if ix < 0x3e200000 {
			return x
		}
	} else {
		x = math.Abs(x)
		switch {
		case ix < 0x3fe60000:
			id, x = 0, (float64(2.0*x)-1)/(2.0+x)
		case ix < 0x3ff30000:
			id, x = 1, (x-1)/(x+1)
		case ix < 0x40038000:
			id, x = 2, (x-1.5)/(1+float64(1.5*x))
		default:
			id, x = 3, -1.0/x
		}
	}
	z := x * x
	w := z * z
	s1 := z * (a[0] + float64(w*(a[2]+float64(w*(a[4]+float64(w*(a[6]+float64(w*(a[8]+float64(w*a[10]))))))))))
	s2 := w * (a[1] + float64(w*(a[3]+float64(w*(a[5]+float64(w*(a[7]+float64(w*a[9]))))))))
	if id < 0 {
		return x - float64(x*(s1+s2))
	}
	z = hi[id] - ((float64(x*(s1+s2)) - lo[id]) - x)
	if hx < 0 {
		return -z
	}
	return z
}

func jAtan2(y, x float64) float64 {
	const (
		tiny = 1.0e-300
		piLo = 1.2246467991473531772e-16
	)
	if x != x || y != y {
		return x + y
	}
	hx, hy := hiWord(x), hiWord(y)
	ix, iy := hx&0x7fffffff, hy&0x7fffffff
	if uint32(hx-0x3ff00000)|loWord(x) == 0 {
		return jAtan(y)
	}
	m := int(hy>>31&1 | hx>>30&2)
	if y == 0 {
		switch m {
		case 0, 1:
			return y
		case 2:
			return math.Pi + tiny
		}
		return -math.Pi - tiny
	}
	if x == 0 {
		if hy < 0 {
			return -pio2Hi - tiny
		}
		return pio2Hi + tiny
	}
	if ix == 0x7ff00000 {
		if iy == 0x7ff00000 {
			return [...]float64{pio4Hi + tiny, -pio4Hi - tiny, 3.0*pio4Hi + tiny, -3.0*pio4Hi - tiny}[m]
		}
		return [...]float64{0, math.Copysign(0, -1), math.Pi + tiny, -math.Pi - tiny}[m]
	}
	if iy == 0x7ff00000 {
		if hy < 0 {
			return -pio2Hi - tiny
		}
		return pio2Hi + tiny
	}
	k := (iy - ix) >> 20
	var z float64
	switch {
	case k > 60:
		z = pio2Hi + float64(0.5*piLo)
	case hx < 0 && k < -60:
		z = 0
	default:
		z = jAtan(math.Abs(y / x))
	}
	switch m {
	case 0:
		return z
	case 1:
		return -z
	case 2:
		return math.Pi - (z - piLo)
	}
	return (z - piLo) - math.Pi
}

const (
	ln2Hi = 6.93147180369123816490e-01
	ln2Lo = 1.90821492927058770002e-10
)

func jExp(x float64) float64 {
	const (
		p1 = 1.66666666666666019037e-01
		p2 = -2.77777777770155933842e-03
		p3 = 6.61375632143793436117e-05
		p4 = -1.65339022054652515390e-06
		p5 = 4.13813679705723846039e-08
	)
	hx := uint32(hiWord(x))
	neg := hx>>31 != 0
	hx &= 0x7fffffff
	if hx >= 0x40862E42 {
		switch {
		case x != x:
			return x
		case math.IsInf(x, 1):
			return x
		case math.IsInf(x, -1):
			return 0
		case x > 7.09782712893383973096e+02:
			return math.Inf(1)
		case x < -7.45133219101941108420e+02:
			return 0
		}
	}
	var hi, lo float64
	k := 0
	if hx > 0x3fd62e42 {
		if hx < 0x3FF0A2B2 {
			if neg {
				hi, lo, k = x+ln2Hi, -ln2Lo, -1
			} else {
				hi, lo, k = x-ln2Hi, ln2Lo, 1
			}
		} else {
			half := 0.5
			if neg {
				half = -0.5
			}
			k = int(float64(1.44269504088896338700e+00*x) + half)
			t := float64(k)
			hi = x - float64(t*ln2Hi)
			lo = t * ln2Lo
		}
		x = hi - lo
	} else if hx < 0x3e300000 {
		return 1 + x
	}
	t := x * x
	c := x - float64(t*(p1+float64(t*(p2+float64(t*(p3+float64(t*(p4+float64(t*p5)))))))))
	if k == 0 {
		return 1 - (float64(x*c)/(c-2.0) - x)
	}
	y := 1 - ((lo - float64(x*c)/(2.0-c)) - hi)
	if k >= -1021 {
		return withHi(y, hiWord(y)+int32(k<<20))
	}
	return withHi(y, hiWord(y)+int32((k+1000)<<20)) * 9.33263618503218878990e-302
}

func jLog(x float64) float64 {
	const (
		lg1 = 6.666666666666735130e-01
		lg2 = 3.999999999940941908e-01
		lg3 = 2.857142874366239149e-01
		lg4 = 2.222219843214978396e-01
		lg5 = 1.818357216161805012e-01
		lg6 = 1.531383769920937332e-01
		lg7 = 1.479819860511658591e-01
	)
	hx, lx := hiWord(x), loWord(x)
	k := int32(0)
	if hx < 0x00100000 {
		if uint32(hx&0x7fffffff)|lx == 0 {
			return math.Inf(-1)
		}
		if hx < 0 {
			return math.NaN()
		}
		k -= 54
		x *= two54
		hx = hiWord(x)
	}
	if hx >= 0x7ff00000 {
		return x + x
	}
	k += hx>>20 - 1023
	hx &= 0x000fffff
	i := (hx + 0x95f64) & 0x100000
	x = withHi(x, hx|(i^0x3ff00000))
	k += i >> 20
	f := x - 1.0
	dk := float64(k)
	if 0x000fffff&(2+hx) < 3 {
		if f == 0 {
			if k == 0 {
				return 0
			}
			return float64(dk*ln2Hi) + float64(dk*ln2Lo)
		}
		r := float64(f*f) * (0.5 - float64(0.33333333333333333*f))
		if k == 0 {
			return f - r
		}
		return float64(dk*ln2Hi) - ((r - float64(dk*ln2Lo)) - f)
	}
	s := f / (2.0 + f)
	z := s * s
	i = hx - 0x6147a
	w := z * z
	j := 0x6b851 - hx
	t1 := w * (lg2 + float64(w*(lg4+float64(w*lg6))))
	t2 := z * (lg1 + float64(w*(lg3+float64(w*(lg5+float64(w*lg7))))))
	i |= j
	r := t2 + t1
	if i > 0 {
		hfsq := float64(0.5*f) * f
		if k == 0 {
			return f - (hfsq - float64(s*(hfsq+r)))
		}
		return float64(dk*ln2Hi) - ((hfsq - (float64(s*(hfsq+r)) + float64(dk*ln2Lo))) - f)
	}
	if k == 0 {
		return f - float64(s*(f-r))
	}
	return float64(dk*ln2Hi) - ((float64(s*(f-r)) - float64(dk*ln2Lo)) - f)
}

func jLog10(x float64) float64 {
	const (
		ivln10  = 4.34294481903251816668e-01
		log10Hi = 3.01029995663611771306e-01
		log10Lo = 3.69423907715893078616e-13
	)
	hx, lx := hiWord(x), loWord(x)
	k := int32(0)
	if hx < 0x00100000 {
		if uint32(hx&0x7fffffff)|lx == 0 {
			return math.Inf(-1)
		}
		if hx < 0 {
			return math.NaN()
		}
		k -= 54
		x *= two54
		hx = hiWord(x)
	}
	if hx >= 0x7ff00000 {
		return x + x
	}
	k += hx>>20 - 1023
	i := int32(uint32(k) & 0x80000000 >> 31)
	hx = hx&0x000fffff | (0x3ff-i)<<20
	y := float64(k + i)
	x = withHi(x, hx)
	z := float64(y*log10Lo) + float64(ivln10*jLog(x))
	return z + float64(y*log10Hi)
}

func jCbrt(x float64) float64 {
	const (
		b1 = 715094163
		b2 = 696219795
		c  = 5.42857142857142815906e-01
		d  = -7.05306122448979611050e-01
		e  = 1.41428571428571436819e+00
		f  = 1.60714285714285720630e+00
		g  = 3.57142857142857150787e-01
	)
	if x != x || math.IsInf(x, 0) || x == 0 {
		return x
	}
	neg := x < 0
	x = math.Abs(x)
	hx := hiWord(x)
	var t float64
	if hx < 0x00100000 {
		t = float64(two54 * x)
		t = withHi(t, int32(uint32(hiWord(t))/3+b2))
	} else {
		t = fromWords(hx/3+b1, 0)
	}
	r := float64(t*t) / x
	s := c + float64(r*t)
	t *= g + float64(f/(s+e+float64(d/s)))
	t = fromWords(hiWord(t)+1, 0)
	s = t * t
	r = x / s
	w := t + t
	r = (r - t) / (w + r)
	t += float64(t * r)
	if neg {
		return -t
	}
	return t
}

func jExpm1(x float64) float64 {
	const (
		q1 = -3.33333333333331316428e-02
		q2 = 1.58730158725481460165e-03
		q3 = -7.93650757867487942473e-05
		q4 = 4.00821782732936239552e-06
		q5 = -2.01099218183624371326e-07
	)
	hx := uint32(hiWord(x))
	neg := hx&0x80000000 != 0
	hx &= 0x7fffffff
	if hx >= 0x4043687A {
		if hx >= 0x40862E42 {
			switch {
			case x != x:
				return x
			case math.IsInf(x, 0):
				if neg {
					return -1
				}
				return x
			case x > 7.09782712893383973096e+02:
				return math.Inf(1)
			}
		}
		if neg {
			return -1
		}
	}
	var c float64
	k := 0
	if hx > 0x3fd62e42 {
		var hi, lo float64
		if hx < 0x3FF0A2B2 {
			if neg {
				hi, lo, k = x+ln2Hi, -ln2Lo, -1
			} else {
				hi, lo, k = x-ln2Hi, ln2Lo, 1
			}
		} else {
			half := 0.5
			if neg {
				half = -0.5
			}
			k = int(float64(1.44269504088896338700e+00*x) + half)
			t := float64(k)
			hi = x - float64(t*ln2Hi)
			lo = t * ln2Lo
		}
		x = hi - lo
		c = (hi - x) - lo
	} else if hx < 0x3c900000 {
		return x
	}
	hfx := 0.5 * x
	hxs := x * hfx
	r1 := 1 + float64(hxs*(q1+float64(hxs*(q2+float64(hxs*(q3+float64(hxs*(q4+float64(hxs*q5)))))))))
	t := 3.0 - float64(r1*hfx)
	e := hxs * ((r1 - t) / (6.0 - float64(x*t)))
	if k == 0 {
		return x - (float64(x*e) - hxs)
	}
	e = float64(x*(e-c)) - c
	e -= hxs
	switch {
	case k == -1:
		return float64(0.5*(x-e)) - 0.5
	case k == 1:
		if x < -0.25 {
			return -2.0 * (e - (x + 0.5))
		}
		return 1 + float64(2.0*(x-e))
	case k <= -2 || k > 56:
		y := 1 - (e - x)
		return withHi(y, hiWord(y)+int32(k<<20)) - 1
	case k < 20:
		t = fromWords(0x3ff00000-(0x200000>>k), 0)
		y := t - (e - x)
		return withHi(y, hiWord(y)+int32(k<<20))
	}
	t = fromWords(int32(0x3ff-k)<<20, 0)
	y := x - (e + t)
	y += 1
	return withHi(y, hiWord(y)+int32(k<<20))
}

func jLog1p(x float64) float64 {
	const (
		lp1 = 6.666666666666735130e-01
		lp2 = 3.999999999940941908e-01
		lp3 = 2.857142874366239149e-01
		lp4 = 2.222219843214978396e-01
		lp5 = 1.818357216161805012e-01
		lp6 = 1.531383769920937332e-01
		lp7 = 1.479819860511658591e-01
	)
	hx := hiWord(x)
	ax := hx & 0x7fffffff
	k, hu := int32(1), int32(0)
	var f, c float64
	if hx < 0x3FDA827A {
		if ax >= 0x3ff00000 {
			if x == -1 {
				return math.Inf(-1)
			}
			return math.NaN()
		}
		if ax < 0x3e200000 {
			if ax < 0x3c900000 {
				return x
			}
			return x - float64(float64(x*x)*0.5)
		}
		if hx > 0 || hx <= -0x402D413D { // 0xbfd2bec3
			k, f, hu = 0, x, 1
		}
	}
	if hx >= 0x7ff00000 {
		return x + x
	}
	if k != 0 {
		var u float64
		if hx < 0x43400000 {
			u = 1 + x
			hu = hiWord(u)
			k = hu>>20 - 1023
			if k > 0 {
				c = 1 - (u - x)
			} else {
				c = x - (u - 1)
			}
			c /= u
		} else {
			u = x
			hu = hiWord(u)
			k = hu>>20 - 1023
		}
		hu &= 0x000fffff
		if hu < 0x6a09e {
			u = withHi(u, hu|0x3ff00000)
		} else {
			k++
			u = withHi(u, hu|0x3fe00000)
			hu = (0x00100000 - hu) >> 2
		}
		f = u - 1
	}
	dk := float64(k)
	hfsq := float64(0.5*f) * f
	if hu == 0 {
		if f == 0 {
			if k == 0 {
				return 0
			}
			c += float64(dk * ln2Lo)
			return float64(dk*ln2Hi) + c
		}
		r := hfsq * (1 - float64(0.66666666666666666*f))
		if k == 0 {
			return f - r
		}
		return float64(dk*ln2Hi) - ((r - (float64(dk*ln2Lo) + c)) - f)
	}
	s := f / (2.0 + f)
	z := s * s
	r := z * (lp1 + float64(z*(lp2+float64(z*(lp3+float64(z*(lp4+float64(z*(lp5+float64(z*(lp6+float64(z*lp7))))))))))))
	if k == 0 {
		return f - (hfsq - float64(s*(hfsq+r)))
	}
	return float64(dk*ln2Hi) - ((hfsq - (float64(s*(hfsq+r)) + (float64(dk*ln2Lo) + c))) - f)
}

func jSinh(x float64) float64 {
	ix := hiWord(x) & 0x7fffffff
	if ix >= 0x7ff00000 {
		return x + x
	}
	h := math.Copysign(0.5, x)
	if ix < 0x40360000 {
		if ix < 0x3e300000 {
			return x
		}
		t := jExpm1(math.Abs(x))
		if ix < 0x3ff00000 {
			return h * (float64(2.0*t) - float64(t*t)/(t+1))
		}
		return h * (t + t/(t+1))
	}
	if ix < 0x40862E42 {
		return h * jExp(math.Abs(x))
	}
	if math.Abs(x) <= 7.10475860073943863426e+02 {
		w := jExp(0.5 * math.Abs(x))
		return float64(h*w) * w
	}
	return x * math.Inf(1)
}

func jCosh(x float64) float64 {
	ix := hiWord(x) & 0x7fffffff
	if ix >= 0x7ff00000 {
		return x * x
	}
	if ix < 0x3fd62e43 {
		t := jExpm1(math.Abs(x))
		w := 1 + t
		if ix < 0x3c800000 {
			return w
		}
		return 1 + float64(t*t)/(w+w)
	}
	if ix < 0x40360000 {
		t := jExp(math.Abs(x))
		return float64(0.5*t) + 0.5/t
	}
	if ix < 0x40862E42 {
		return 0.5 * jExp(math.Abs(x))
	}
	if math.Abs(x) <= 7.10475860073943863426e+02 {
		w := jExp(0.5 * math.Abs(x))
		return float64(0.5*w) * w
	}
	return math.Inf(1)
}

func jTanh(x float64) float64 {
	jx := hiWord(x)
	ix := jx & 0x7fffffff
	if ix >= 0x7ff00000 {
		if jx >= 0 {
			return 1/x + 1
		}
		return 1/x - 1
	}
	var z float64
	if ix < 0x40360000 {
		if ix < 0x3c800000 {
			return x * (1 + x)
		}
		if ix >= 0x3ff00000 {
			t := jExpm1(2 * math.Abs(x))
			z = 1 - 2/(t+2)
		} else {
			t := jExpm1(-2 * math.Abs(x))
			z = -t / (t + 2)
		}
	} else {
		z = 1
	}
	if jx >= 0 {
		return z
	}
	return -z
}

func jHypot(x, y float64) float64 {
	a, b := math.Abs(x), math.Abs(y)
	switch {
	case math.IsInf(a, 0) || math.IsInf(b, 0):
		return math.Inf(1)
	case a != a || b != b:
		return math.NaN()
	}
	if b > a {
		a, b = b, a
	}
	ha, hb := hiWord(a), hiWord(b)
	if ha-hb > 0x3c00000 {
		return a + b
	}
	k := int32(0)
	if ha > 0x5f300000 {
		ha -= 0x25800000
		hb -= 0x25800000
		k += 600
		a, b = withHi(a, ha), withHi(b, hb)
	}
	if hb < 0x20b00000 {
		if hb <= 0x000fffff {
			if b == 0 {
				return a
			}
			b *= 0x1p1022
			a *= 0x1p1022
			k -= 1022
		} else {
			ha += 0x25800000
			hb += 0x25800000
			k -= 600
			a, b = withHi(a, ha), withHi(b, hb)
		}
	}
	w := a - b
	if w > b {
		t1 := fromWords(hiWord(a), 0)
		t2 := a - t1
		w = math.Sqrt(float64(t1*t1) - (float64(b*-b) - float64(t2*(a+t1))))
	} else {
		a = a + a
		y1 := fromWords(hiWord(b), 0)
		y2 := b - y1
		t1 := fromWords(hiWord(a), 0)
		t2 := a - t1
		w = math.Sqrt(float64(t1*y1) - (float64(w*-w) - (float64(t1*y2) + float64(t2*b))))
	}
	if k != 0 {
		return math.Ldexp(1, int(k)) * w
	}
	return w
}

func jPow(x, y float64) float64 {
	const (
		dpH1   = 5.84962487220764160156e-01
		dpL1   = 1.35003920212974897128e-08
		two53  = 9007199254740992.0
		l1     = 5.99999999999994648725e-01
		l2     = 4.28571428578550184252e-01
		l3     = 3.33333329818377432918e-01
		l4     = 2.72728123808534006489e-01
		l5     = 2.30660745775561754067e-01
		l6     = 2.06975017800338417784e-01
		p1     = 1.66666666666666019037e-01
		p2     = -2.77777777770155933842e-03
		p3     = 6.61375632143793436117e-05
		p4     = -1.65339022054652515390e-06
		p5     = 4.13813679705723846039e-08
		lg2    = 6.93147180559945286227e-01
		lg2H   = 6.93147182464599609375e-01
		lg2L   = -1.90465429995776804525e-09
		ovt    = 8.0085662595372944372e-17
		cp     = 9.61796693925975554329e-01
		cpH    = 9.61796700954437255859e-01
		cpL    = -7.02846165095275826516e-09
		ivln2  = 1.44269504088896338700e+00
		ivln2H = 1.44269502162933349609e+00
		ivln2L = 1.92596299112661746887e-08
	)
	switch {
	case y == 0:
		return 1
	case x != x || y != y:
		return math.NaN()
	}
	ax := math.Abs(x)
	switch {
	case y == 2:
		return x * x
	case y == 0.5:
		if x >= -math.MaxFloat64 {
			return math.Sqrt(x + 0.0)
		}
	case math.Abs(y) == 1:
		if y == 1 {
			return x
		}
		return 1 / x
	case math.IsInf(y, 0):
		switch {
		case ax == 1:
			return math.NaN()
		case (ax > 1) == (y > 0):
			return math.Inf(1)
		}
		return 0
	}
	hx, hy := hiWord(x), hiWord(y)
	ix, iy := hx&0x7fffffff, hy&0x7fffffff
	yisint := 0
	if hx < 0 {
		if math.Abs(y) >= two53 {
			yisint = 2
		} else if math.Abs(y) >= 1 {
			if n := int64(math.Abs(y)); float64(n) == math.Abs(y) {
				yisint = 2 - int(n&1)
			}
		}
	}
	if x == 0 || math.IsInf(ax, 0) || ax == 1 {
		z := ax
		if y < 0 {
			z = 1 / z
		}
		if hx < 0 {
			if ix-0x3ff00000|int32(yisint) == 0 {
				z = (z - z) / (z - z)
			} else if yisint == 1 {
				z = -z
			}
		}
		return z
	}
	n := hx>>31 + 1
	if int(n)|yisint == 0 {
		return math.NaN()
	}
	s := 1.0
	if int(n)|(yisint-1) == 0 {
		s = -1
	}
	huge := func(up bool) float64 {
		if up {
			return s * math.Inf(1)
		}
		return s * 0
	}
	var t1, t2 float64
	if iy > 0x41e00000 {
		if ix < 0x3fefffff {
			return huge(hy < 0)
		}
		if ix > 0x3ff00000 {
			return huge(hy > 0)
		}
		t := ax - 1
		w := float64(t*t) * (0.5 - float64(t*(0.3333333333333333333333-float64(t*0.25))))
		u := ivln2H * t
		v := float64(t*ivln2L) - float64(w*ivln2)
		t1 = withLo(u+v, 0)
		t2 = v - (t1 - u)
	} else {
		n := int32(0)
		if ix < 0x00100000 {
			ax *= two53
			n -= 53
			ix = hiWord(ax)
		}
		n += ix>>20 - 0x3ff
		j := ix & 0x000fffff
		ix = j | 0x3ff00000
		k := 0
		switch {
		case j <= 0x3988E:
		case j < 0xBB67A:
			k = 1
		default:
			n++
			ix -= 0x00100000
		}
		ax = withHi(ax, ix)
		bp, dpH, dpL := [...]float64{1, 1.5}[k], [...]float64{0, dpH1}[k], [...]float64{0, dpL1}[k]
		u := ax - bp
		v := 1 / (ax + bp)
		ss := u * v
		sH := withLo(ss, 0)
		tH := fromWords((ix>>1|0x20000000)+0x00080000+int32(k<<18), 0)
		tL := ax - (tH - bp)
		sL := v * ((u - float64(sH*tH)) - float64(sH*tL))
		s2 := ss * ss
		r := float64(s2*s2) * (l1 + float64(s2*(l2+float64(s2*(l3+float64(s2*(l4+float64(s2*(l5+float64(s2*l6))))))))))
		r += float64(sL * (sH + ss))
		s2 = sH * sH
		tH = withLo(3.0+s2+r, 0)
		tL = r - ((tH - 3.0) - s2)
		u = sH * tH
		v = float64(sL*tH) + float64(tL*ss)
		pH := withLo(u+v, 0)
		pL := v - (pH - u)
		zH := cpH * pH
		zL := float64(cpL*pH) + float64(pL*cp) + dpL
		t := float64(n)
		t1 = withLo(((zH+zL)+dpH)+t, 0)
		t2 = zL - (((t1 - t) - dpH) - zH)
	}
	y1 := withLo(y, 0)
	pL := float64((y-y1)*t1) + float64(y*t2)
	pH := y1 * t1
	z := pL + pH
	j, i := hiWord(z), int32(loWord(z))
	if j >= 0x40900000 {
		if j-0x40900000|i != 0 || pL+ovt > z-pH {
			return huge(true)
		}
	} else if j&0x7fffffff >= 0x4090cc00 {
		if uint32(j-int32(-0x3f6f3400))|uint32(i) != 0 || pL <= z-pH {
			return huge(false)
		}
	}
	i = j & 0x7fffffff
	k := i>>20 - 0x3ff
	n = 0
	if i > 0x3fe00000 {
		n = j + 0x00100000>>(k+1)
		k = (n&0x7fffffff)>>20 - 0x3ff
		t := fromWords(n&^(0x000fffff>>k), 0)
		n = (n&0x000fffff | 0x00100000) >> (20 - k)
		if j < 0 {
			n = -n
		}
		pH -= t
	}
	t := withLo(pL+pH, 0)
	u := t * lg2H
	v := float64((pL-(t-pH))*lg2) + float64(t*lg2L)
	z = u + v
	w := v - (z - u)
	t = z * z
	t1 = z - float64(t*(p1+float64(t*(p2+float64(t*(p3+float64(t*(p4+float64(t*p5)))))))))
	r := float64(z*t1)/(t1-2.0) - (w + float64(z*w))
	z = 1 - (r - z)
	j = hiWord(z) + n<<20
	if j>>20 <= 0 {
		z = math.Ldexp(z, int(n))
	} else {
		z = withHi(z, j)
	}
	return s * z
}

// jMax and jMin are Math.max and Math.min: Go's own take an infinity before a NaN.
func jMax(a, b float64) float64 {
	if a != a || b != b {
		return math.NaN()
	}
	return math.Max(a, b)
}

func jMin(a, b float64) float64 {
	if a != a || b != b {
		return math.NaN()
	}
	return math.Min(a, b)
}

// ulp is the distance to the next number of the same size, as Math.ulp.
func ulp64(v float64) float64 {
	v = math.Abs(v)
	switch {
	case v != v || math.IsInf(v, 0):
		return v
	case v == math.MaxFloat64:
		return math.Ldexp(1, 971)
	}
	return math.Nextafter(v, math.Inf(1)) - v
}

func ulp32(v float32) float32 {
	v = float32(math.Abs(float64(v)))
	switch {
	case v != v || math.IsInf(float64(v), 0):
		return v
	case v == math.MaxFloat32:
		return float32(math.Ldexp(1, 104))
	}
	return math.Nextafter32(v, float32(math.Inf(1))) - v
}

func roundHalfUp(v float64) float64 { // Math.round, before it becomes a whole number
	f := math.Floor(v)
	if v-f >= 0.5 {
		f++
	}
	return f
}

func clampLong(v float64, lo, hi int64) int64 { return min(max(truncate(v), lo), hi) }

type integer interface{ int32 | int64 }

func floorDiv[T integer](a, b T) T {
	q := a / b
	if (a^b) < 0 && q*b != a {
		q--
	}
	return q
}

func ceilDiv[T integer](a, b T) T {
	q := a / b
	if (a^b) >= 0 && q*b != a {
		q++
	}
	return q
}

func init() {
	for _, cls := range []string{"java/lang/Math", "java/lang/StrictMath"} {
		m := map[string]javaFunc{}
		for name, f := range map[string]func(float64) float64{"sin": jSin, "cos": jCos, "tan": jTan, "asin": jAsin, "acos": jAcos, "atan": jAtan,
			"exp": jExp, "log": jLog, "log10": jLog10, "sqrt": math.Sqrt, "cbrt": jCbrt, "ceil": math.Ceil, "floor": math.Floor, "rint": math.RoundToEven,
			"sinh": jSinh, "cosh": jCosh, "tanh": jTanh, "expm1": jExpm1, "log1p": jLog1p, "abs": math.Abs, "ulp": ulp64,
			"toRadians": func(v float64) float64 { return v * 0.017453292519943295 },
			"toDegrees": func(v float64) float64 { return v * 57.29577951308232 },
			"signum": func(v float64) float64 {
				if v == 0 || v != v {
					return v
				}
				return math.Copysign(1, v)
			},
			"nextUp":   func(v float64) float64 { return math.Nextafter(v, math.Inf(1)) },
			"nextDown": func(v float64) float64 { return math.Nextafter(v, math.Inf(-1)) },
		} {
			m[name+"(D)D"] = func(c *call) any { return f(c.double(0)) }
		}
		for name, f := range map[string]func(a, b float64) float64{"atan2": jAtan2, "pow": jPow, "hypot": jHypot, "IEEEremainder": math.Remainder,
			"max": jMax, "min": jMin, "copySign": math.Copysign, "nextAfter": math.Nextafter} {
			m[name+"(DD)D"] = func(c *call) any { return f(c.double(0), c.double(1)) }
		}
		both := func(name string, size int, i func(c *call, a, b int32) any, j func(c *call, a, b int64) any) {
			if i != nil {
				m[name+"("+"IIIIII"[:size]+")I"] = func(c *call) any { return i(c, c.args.GetIntArg(0), c.args.GetIntArg(1)) }
			}
			m[name+"("+"JJJJJJ"[:size]+")J"] = func(c *call) any { return j(c, c.long(0), c.long(1)) }
		}
		overflow := func(c *call, size int) any {
			return c.throwf("java/lang/ArithmeticException", map[int]string{32: "integer overflow", 64: "long overflow"}[size])
		}
		int32Of := func(c *call, v int64) any {
			if v != int64(int32(v)) {
				return overflow(c, 32)
			}
			return int32(v)
		}
		add := func(c *call, a, b int64) any {
			if r := a + b; (a^r)&(b^r) >= 0 {
				return r
			}
			return overflow(c, 64)
		}
		subtract := func(c *call, a, b int64) any {
			if r := a - b; (a^b)&(a^r) >= 0 {
				return r
			}
			return overflow(c, 64)
		}
		multiply := func(c *call, a, b int64) any {
			hi, _ := bits.Mul64(uint64(a), uint64(b))
			hi -= uint64(a>>63)&uint64(b) + uint64(b>>63)&uint64(a)
			if r := a * b; int64(hi) == r>>63 {
				return r
			}
			return overflow(c, 64)
		}
		both("addExact", 2, func(c *call, a, b int32) any { return int32Of(c, int64(a)+int64(b)) }, add)
		both("subtractExact", 2, func(c *call, a, b int32) any { return int32Of(c, int64(a)-int64(b)) }, subtract)
		both("multiplyExact", 2, func(c *call, a, b int32) any { return int32Of(c, int64(a)*int64(b)) }, multiply)
		both("incrementExact", 1, func(c *call, a, _ int32) any { return int32Of(c, int64(a)+1) }, func(c *call, a, _ int64) any { return add(c, a, 1) })
		both("decrementExact", 1, func(c *call, a, _ int32) any { return int32Of(c, int64(a)-1) }, func(c *call, a, _ int64) any { return subtract(c, a, 1) })
		both("negateExact", 1, func(c *call, a, _ int32) any { return int32Of(c, -int64(a)) }, func(c *call, a, _ int64) any { return subtract(c, 0, a) })
		m["multiplyExact(JI)J"] = func(c *call) any { return multiply(c, c.long(0), int64(c.int(1))) }
		m["toIntExact(J)I"] = func(c *call) any { return int32Of(c, c.long(0)) }
		m["multiplyFull(II)J"] = func(c *call) any { return int64(c.int(0)) * int64(c.int(1)) }
		m["multiplyHigh(JJ)J"] = func(c *call) any {
			a, b := c.long(0), c.long(1)
			hi, _ := bits.Mul64(uint64(a), uint64(b))
			return int64(hi) - a>>63&b - b>>63&a
		}
		m["unsignedMultiplyHigh(JJ)J"] = func(c *call) any {
			hi, _ := bits.Mul64(uint64(c.long(0)), uint64(c.long(1)))
			return int64(hi)
		}
		zero := func(c *call) any { return c.throwf("java/lang/ArithmeticException", "/ by zero") }
		divide := func(name string, exact bool, i func(a, b int32) int32, j func(a, b int64) int64) {
			both(name, 2, func(c *call, a, b int32) any {
				if b == 0 {
					return zero(c)
				} else if exact && a == math.MinInt32 && b == -1 {
					return overflow(c, 32)
				}
				return i(a, b)
			}, func(c *call, a, b int64) any {
				if b == 0 {
					return zero(c)
				} else if exact && a == math.MinInt64 && b == -1 {
					return overflow(c, 64)
				}
				return j(a, b)
			})
		}
		divide("divideExact", true, func(a, b int32) int32 { return a / b }, func(a, b int64) int64 { return a / b })
		divide("floorDivExact", true, floorDiv[int32], floorDiv[int64])
		divide("ceilDivExact", true, ceilDiv[int32], ceilDiv[int64])
		divide("floorDiv", false, floorDiv[int32], floorDiv[int64])
		divide("ceilDiv", false, ceilDiv[int32], ceilDiv[int64])
		floorMod := func(a, b int64) int64 { return a - floorDiv(a, b)*b }
		ceilMod := func(a, b int64) int64 { return a - ceilDiv(a, b)*b }
		divide("floorMod", false, func(a, b int32) int32 { return int32(floorMod(int64(a), int64(b))) }, floorMod)
		divide("ceilMod", false, func(a, b int32) int32 { return int32(ceilMod(int64(a), int64(b))) }, ceilMod)
		for name, f := range map[string]func(a, b int64) int64{"floorDiv(JI)J": floorDiv[int64], "ceilDiv(JI)J": ceilDiv[int64], "floorMod(JI)I": floorMod, "ceilMod(JI)I": ceilMod} {
			m[name] = func(c *call) any {
				b := int64(c.int(1))
				if b == 0 {
					return zero(c)
				}
				if r := f(c.long(0), b); name[len(name)-1] == 'J' {
					return r
				} else {
					return int32(r)
				}
			}
		}
		both("abs", 1, func(_ *call, a, _ int32) any { return max(a, -a) }, func(_ *call, a, _ int64) any { return max(a, -a) })
		both("absExact", 1, func(c *call, a, _ int32) any {
			if a == math.MinInt32 {
				return c.throwf("java/lang/ArithmeticException", "Overflow to represent absolute value of Integer.MIN_VALUE")
			}
			return max(a, -a)
		}, func(c *call, a, _ int64) any {
			if a == math.MinInt64 {
				return c.throwf("java/lang/ArithmeticException", "Overflow to represent absolute value of Long.MIN_VALUE")
			}
			return max(a, -a)
		})
		both("max", 2, func(_ *call, a, b int32) any { return max(a, b) }, func(_ *call, a, b int64) any { return max(a, b) })
		both("min", 2, func(_ *call, a, b int32) any { return min(a, b) }, func(_ *call, a, b int64) any { return min(a, b) })

		// float
		m["abs(F)F"] = func(c *call) any { return float32(math.Abs(float64(c.float(0)))) }
		m["max(FF)F"] = func(c *call) any { return float32(jMax(float64(c.float(0)), float64(c.float(1)))) }
		m["min(FF)F"] = func(c *call) any { return float32(jMin(float64(c.float(0)), float64(c.float(1)))) }
		m["ulp(F)F"] = func(c *call) any { return ulp32(c.float(0)) }
		m["signum(F)F"] = func(c *call) any {
			v := c.float(0)
			if v == 0 || v != v {
				return v
			}
			return float32(math.Copysign(1, float64(v)))
		}
		m["copySign(FF)F"] = func(c *call) any { return float32(math.Copysign(float64(c.float(0)), float64(c.float(1)))) }
		m["nextUp(F)F"] = func(c *call) any { return math.Nextafter32(c.float(0), float32(math.Inf(1))) }
		m["nextDown(F)F"] = func(c *call) any { return math.Nextafter32(c.float(0), float32(math.Inf(-1))) }
		m["nextAfter(FD)F"] = func(c *call) any {
			v, to := c.float(0), c.double(1)
			switch {
			case float64(v) == to:
				return float32(to)
			case v != v || to != to:
				return float32(math.NaN())
			case float64(v) < to:
				return math.Nextafter32(v, float32(math.Inf(1)))
			}
			return math.Nextafter32(v, float32(math.Inf(-1)))
		}
		m["round(F)I"] = func(c *call) any {
			return int32(clampLong(roundHalfUp(float64(c.float(0))), math.MinInt32, math.MaxInt32))
		}
		m["round(D)J"] = func(c *call) any { return truncate(roundHalfUp(c.double(0))) }
		m["getExponent(F)I"] = func(c *call) any { return int32(math.Float32bits(c.float(0))>>23&0xff) - 127 }
		m["getExponent(D)I"] = func(c *call) any { return int32(math.Float64bits(c.double(0))>>52&0x7ff) - 1023 }
		m["scalb(DI)D"] = func(c *call) any { return math.Ldexp(c.double(0), c.int(1)) }
		m["scalb(FI)F"] = func(c *call) any { return float32(math.Ldexp(float64(c.float(0)), min(max(c.int(1), -278), 278))) }
		m["fma(DDD)D"] = func(c *call) any { return math.FMA(c.double(0), c.double(1), c.double(2)) }
		m["fma(FFF)F"] = func(c *call) any { return fma32(c.float(0), c.float(1), c.float(2)) }
		m["random()D"] = func(c *call) any {
			var b [8]byte
			if c.vm.host.Random == nil {
				c.unknown = true
				return nil
			}
			c.vm.host.Random(b[:])
			return float64(leUint64(b[:])>>11) / (1 << 53)
		}
		badRange := func(c *call, lo, hi any) any {
			return c.throwf("java/lang/IllegalArgumentException", "%s > %s", boxText(c.vm, lo), boxText(c.vm, hi))
		}
		m["clamp(JII)I"] = func(c *call) any {
			v, lo, hi := c.long(0), c.int(1), c.int(2)
			if lo > hi {
				return badRange(c, int32(lo), int32(hi))
			}
			return int32(min(int64(hi), max(v, int64(lo))))
		}
		m["clamp(JJJ)J"] = func(c *call) any {
			v, lo, hi := c.long(0), c.long(1), c.long(2)
			if lo > hi {
				return badRange(c, lo, hi)
			}
			return min(hi, max(v, lo))
		}
		clamp := func(c *call, v, lo, hi float64, as func(float64) any) any {
			switch {
			case lo != lo:
				return c.throwf("java/lang/IllegalArgumentException", "min is NaN")
			case hi != hi:
				return c.throwf("java/lang/IllegalArgumentException", "max is NaN")
			case compareFloats(lo, hi) > 0:
				return badRange(c, as(lo), as(hi))
			}
			return as(jMin(hi, jMax(v, lo)))
		}
		m["clamp(DDD)D"] = func(c *call) any {
			return clamp(c, c.double(0), c.double(1), c.double(2), func(v float64) any { return v })
		}
		m["clamp(FFF)F"] = func(c *call) any {
			return clamp(c, float64(c.float(0)), float64(c.float(1)), float64(c.float(2)), func(v float64) any { return float32(v) })
		}
		defineStatic(cls, m)
	}
}

func leUint64(b []byte) uint64 {
	var v uint64
	for i := range 8 {
		v |= uint64(b[i]) << (8 * i)
	}
	return v
}

// fma32 rounds a*b+c once. The sum in float64 may be rounded already; to odd, that does
// no harm to the second time.
func fma32(a, b, c float32) float32 {
	p := float64(a) * float64(b) // exact
	s := p + float64(c)
	if math.IsNaN(s) || math.IsInf(s, 0) {
		return float32(s)
	}
	bb := s - p
	err := (p - (s - bb)) + (float64(c) - bb)
	if err != 0 && math.Float64bits(s)&1 == 0 {
		if (err > 0) == (s > 0) {
			s = math.Float64frombits(math.Float64bits(s) + 1)
		} else {
			s = math.Float64frombits(math.Float64bits(s) - 1)
		}
	}
	return float32(s)
}
