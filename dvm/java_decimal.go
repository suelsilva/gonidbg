package dvm

import (
	"math"
	"math/big"
	"strconv"
	"strings"
)

// Decimal is the payload of a java.math.BigDecimal: unscaled * 10^-scale.
type Decimal struct {
	unscaled *big.Int
	scale    int
}

func (*Decimal) javaKind() string      { return "BigDecimal" }
func (d *Decimal) javaText(*VM) string { return d.text(false) }
func (d *Decimal) javaEqual(o any) bool {
	e, ok := o.(*Decimal)
	return ok && d.scale == e.scale && d.unscaled.Cmp(e.unscaled) == 0
}
func (d *Decimal) javaHash(vm *VM) int32 {
	if vm.modern() {
		return 31*bigHash(d.unscaled, true) + int32(d.scale)
	}
	if d.unscaled.BitLen() < 64 {
		v := d.unscaled.Int64()
		return 17*(33*int32(v)+int32(v>>32)) + int32(d.scale)
	}
	return 17*bigHash(d.unscaled, false) + int32(d.scale)
}

// roundingMode are the ordinals of java.math.RoundingMode.
type roundingMode int

const (
	roundUp roundingMode = iota
	roundDown
	roundCeiling
	roundFloor
	roundHalfUpMode
	roundHalfDown
	roundHalfEven
	roundUnnecessary
)

// mathContext is the payload of a java.math.MathContext.
type mathContext struct {
	precision int
	mode      roundingMode
}

func (mathContext) javaKind() string { return "MathContext" }
func (m mathContext) javaText(*VM) string {
	return "precision=" + strconv.Itoa(m.precision) + " roundingMode=" + enums["java/math/RoundingMode"][m.mode]
}
func (m mathContext) javaEqual(o any) bool { return m == o }
func (m mathContext) javaHash(vm *VM) int32 {
	return int32(m.precision) + 59*vm.hash(vm.enum("java/math/RoundingMode", int(m.mode)))
}

// arithmeticError is what an ArithmeticException says.
type arithmeticError string

const errRounding = arithmeticError("Rounding necessary")

// errTooBig is of a number with more digits than there is any use for.
const errTooBig = arithmeticError("too big")

func pow10(n int) *big.Int {
	if n > maxBigBits/4 {
		panic(errTooBig)
	}
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil)
}

// divideRounded is a/b, rounded. Failing is a panic with an arithmeticError.
func divideRounded(a, b *big.Int, mode roundingMode) (q *big.Int, exact bool) {
	q, r := new(big.Int).QuoRem(a, b, new(big.Int))
	if r.Sign() == 0 {
		return q, true
	}
	sign := a.Sign() * b.Sign()
	half := new(big.Int).Lsh(r.Abs(r), 1).CmpAbs(b)
	up := false
	switch mode {
	case roundUnnecessary:
		panic(errRounding)
	case roundUp:
		up = true
	case roundCeiling:
		up = sign > 0
	case roundFloor:
		up = sign < 0
	case roundHalfUpMode:
		up = half >= 0
	case roundHalfDown:
		up = half > 0
	case roundHalfEven:
		up = half > 0 || half == 0 && q.Bit(0) == 1
	}
	if up {
		q.Add(q, big.NewInt(int64(sign)))
	}
	return q, false
}

func (d *Decimal) precision() int {
	if d.unscaled.Sign() == 0 {
		return 1
	}
	return len(new(big.Int).Abs(d.unscaled).String())
}

func (d *Decimal) round(m mathContext) *Decimal {
	if m.precision == 0 {
		return d
	}
	for drop := d.precision() - m.precision; drop > 0; drop = d.precision() - m.precision {
		q, _ := divideRounded(d.unscaled, pow10(drop), m.mode)
		d = &Decimal{q, d.scale - drop}
	}
	return d
}

func checkScale(n int) int {
	switch {
	case n > math.MaxInt32:
		panic(arithmeticError("Underflow"))
	case n < math.MinInt32:
		panic(arithmeticError("Overflow"))
	}
	return n
}

func saturate(n int) int { return min(max(n, math.MinInt32), math.MaxInt32) }

func (d *Decimal) setScale(n int, mode roundingMode) *Decimal {
	switch {
	case n == d.scale:
		return d
	case d.unscaled.Sign() == 0:
		return &Decimal{new(big.Int), n}
	case n > d.scale:
		return &Decimal{new(big.Int).Mul(d.unscaled, pow10(checkScale(n-d.scale))), n}
	}
	// what is below a hundredth rounds the same however small it is
	q, _ := divideRounded(d.unscaled, pow10(min(checkScale(d.scale-n), d.precision()+2)), mode)
	return &Decimal{q, n}
}

// strip removes zeros at the end, down to a scale.
func (d *Decimal) strip(to int) *Decimal {
	u, scale := d.unscaled, d.scale
	ten, r := big.NewInt(10), new(big.Int)
	for scale > to && u.CmpAbs(ten) >= 0 {
		q, r := new(big.Int).QuoRem(u, ten, r)
		if r.Sign() != 0 {
			break
		}
		u, scale = q, checkScale(scale-1)
	}
	return &Decimal{u, scale}
}

func align(a, b *Decimal) (x, y *big.Int, scale int) {
	scale = max(a.scale, b.scale)
	return a.setScale(scale, roundUnnecessary).unscaled, b.setScale(scale, roundUnnecessary).unscaled, scale
}

func (d *Decimal) add(e *Decimal) *Decimal {
	x, y, scale := align(d, e)
	return &Decimal{new(big.Int).Add(x, y), scale}
}

func (d *Decimal) neg() *Decimal { return &Decimal{new(big.Int).Neg(d.unscaled), d.scale} }

func (d *Decimal) addIn(e *Decimal, m mathContext) *Decimal {
	if m.precision == 0 {
		return d.add(e)
	}
	zero, zero2 := d.unscaled.Sign() == 0, e.unscaled.Sign() == 0
	if !zero && !zero2 {
		return d.add(e).round(m)
	}
	want := max(d.scale, e.scale)
	if zero && zero2 {
		return &Decimal{new(big.Int), want}
	}
	if zero {
		d = e
	}
	d = d.round(m)
	if d.scale > want {
		return d.strip(want)
	}
	return d.setScale(min(want, d.scale+m.precision-d.precision()), roundUnnecessary)
}

func (d *Decimal) mul(e *Decimal, m mathContext) *Decimal {
	return (&Decimal{new(big.Int).Mul(d.unscaled, e.unscaled), checkScale(d.scale + e.scale)}).round(m)
}

func (d *Decimal) cmp(e *Decimal) int {
	if s, t := d.unscaled.Sign(), e.unscaled.Sign(); s != t || s == 0 {
		return s - t
	}
	if a, b := d.precision()-d.scale, e.precision()-e.scale; a != b {
		if (a > b) == (d.unscaled.Sign() > 0) {
			return 1
		}
		return -1
	}
	x, y, _ := align(d, e)
	return x.Cmp(y)
}

func (d *Decimal) checkDivisor(e *Decimal) {
	if e.unscaled.Sign() == 0 {
		if d.unscaled.Sign() == 0 {
			panic(arithmeticError("Division undefined"))
		}
		panic(arithmeticError("Division by zero"))
	}
}

// divideTo is the quotient with that scale.
func (d *Decimal) divideTo(e *Decimal, scale int, mode roundingMode) (*Decimal, bool) {
	a, b := d.unscaled, e.unscaled
	if n := checkScale(scale + e.scale - d.scale); n > 0 {
		a = new(big.Int).Mul(a, pow10(n))
	} else if n < 0 {
		b = new(big.Int).Mul(b, pow10(min(-n, d.precision()+2)))
	}
	q, exact := divideRounded(a, b, mode)
	return &Decimal{q, scale}, exact
}

func (d *Decimal) quotient(e *Decimal, m mathContext) *Decimal {
	d.checkDivisor(e)
	want := saturate(d.scale - e.scale)
	if d.unscaled.Sign() == 0 {
		return &Decimal{new(big.Int), want}
	}
	if m.precision == 0 {
		m := mathContext{min(d.precision()+(10*e.precision()+2)/3, math.MaxInt32), roundUnnecessary}
		q := func() *Decimal {
			defer func() {
				if r := recover(); r == errRounding {
					panic(arithmeticError("Non-terminating decimal expansion; no exact representable decimal result."))
				} else if r != nil {
					panic(r)
				}
			}()
			return d.quotient(e, m)
		}()
		if want > q.scale {
			return q.setScale(want, roundUnnecessary)
		}
		return q
	}
	x, y := d.precision(), e.precision()
	// as numbers below 1, the greater dividend has a digit more in its quotient
	if (&Decimal{new(big.Int).Abs(d.unscaled), x}).cmp(&Decimal{new(big.Int).Abs(e.unscaled), y}) > 0 {
		y--
	}
	q, exact := d.divideTo(e, checkScale(want+y-x+m.precision), m.mode)
	if exact && q.scale > want {
		q = q.strip(want)
	}
	return q.round(m)
}

func (d *Decimal) absLess(e *Decimal) bool {
	return (&Decimal{new(big.Int).Abs(d.unscaled), d.scale}).cmp(&Decimal{new(big.Int).Abs(e.unscaled), e.scale}) < 0
}

func (d *Decimal) integral(e *Decimal, m mathContext) *Decimal {
	want := saturate(d.scale - e.scale)
	if e.unscaled.Sign() == 0 {
		d.checkDivisor(e)
	}
	if d.absLess(e) {
		return &Decimal{new(big.Int), want}
	}
	if m.precision == 0 {
		q, _ := d.divideTo(e, 0, roundDown)
		if q = q.strip(want); q.scale < want {
			q = q.setScale(want, roundUnnecessary)
		}
		return q
	}
	q := d.quotient(e, mathContext{m.precision, roundDown})
	if q.scale < 0 {
		if !d.add(q.mul(e, mathContext{}).neg()).absLess(e) {
			panic(arithmeticError("Division impossible"))
		}
	} else if q.scale > 0 {
		q = q.setScale(0, roundDown)
	}
	if more := m.precision - q.precision(); want > q.scale && more > 0 {
		return q.setScale(q.scale+min(more, want-q.scale), roundUnnecessary)
	}
	return q.strip(want)
}

func (d *Decimal) pow(n int, m mathContext) *Decimal {
	if m.precision == 0 {
		if n < 0 || n > 999999999 {
			panic(arithmeticError("Invalid operation"))
		}
		if d.unscaled.BitLen() > 1 && d.unscaled.BitLen() > maxBigBits/max(n, 1) {
			panic(errTooBig)
		}
		return &Decimal{new(big.Int).Exp(d.unscaled, big.NewInt(int64(n)), nil), checkScale(d.scale * n)}
	}
	if n < -999999999 || n > 999999999 {
		panic(arithmeticError("Invalid operation"))
	}
	acc := &Decimal{big.NewInt(1), 0}
	if n == 0 {
		return acc
	}
	mag := uint32(max(n, -n))
	digits := len(strconv.Itoa(int(mag)))
	if digits > m.precision {
		panic(arithmeticError("Invalid operation"))
	}
	work := mathContext{m.precision + digits + 1, m.mode}
	seen := false
	for i := 1; ; i++ {
		if mag <<= 1; int32(mag) < 0 {
			seen = true
			acc = acc.mul(d, work)
		}
		if i == 31 {
			break
		}
		if seen {
			acc = acc.mul(acc, work)
		}
	}
	if n < 0 {
		acc = (&Decimal{big.NewInt(1), 0}).quotient(acc, work)
	}
	return acc.round(m)
}

func (d *Decimal) sqrt(m mathContext) *Decimal {
	want := d.scale / 2
	switch d.unscaled.Sign() {
	case -1:
		panic(arithmeticError("Attempted square root of negative BigDecimal"))
	case 0:
		return &Decimal{new(big.Int), want}
	}
	digits := m.precision
	if digits == 0 {
		digits = d.precision()/2 + 1
	}
	digits += 2
	s := d.strip(math.MinInt32)
	scale := digits - (s.precision()-s.scale)/2 + 1 // of the root
	u := new(big.Int).Set(s.unscaled)
	if n := 2*scale - s.scale; n >= 0 {
		u.Mul(u, pow10(n))
	} else {
		q, _ := divideRounded(u, pow10(-n), roundDown)
		u = q
	}
	r := new(big.Int).Sqrt(u)
	root := &Decimal{r, scale}
	exact := root.mul(root, mathContext{}).cmp(d) == 0
	if !exact { // a digit more, which is not 0 or 5, says so to the rounding
		root = &Decimal{new(big.Int).Add(new(big.Int).Mul(r, big.NewInt(10)), big.NewInt(1)), scale + 1}
	}
	if m.precision == 0 || m.mode == roundUnnecessary {
		stripped := root.strip(math.MinInt32)
		if !exact || m.precision != 0 && stripped.precision() > m.precision {
			panic(arithmeticError("Computed square root not exact."))
		}
		root = stripped
	} else {
		root = root.round(m)
	}
	if root.mul(root, mathContext{}).cmp(d) != 0 {
		return root
	}
	root = root.strip(math.MinInt32)
	if root.scale < want {
		n := want
		if m.precision != 0 {
			n = min(want, root.scale+m.precision-root.precision())
		}
		return root.setScale(n, roundUnnecessary)
	}
	return root
}

func (d *Decimal) text(engineering bool) string {
	digits := new(big.Int).Abs(d.unscaled).String()
	sign := ""
	if d.unscaled.Sign() < 0 {
		sign = "-"
	}
	if d.scale == 0 {
		return sign + digits
	}
	exp := len(digits) - 1 - d.scale
	if d.scale >= 0 && exp >= -6 {
		if n := d.scale - len(digits) + 1; n > 0 {
			digits = strings.Repeat("0", n) + digits
		}
		at := len(digits) - d.scale
		return sign + digits[:at] + "." + digits[at:]
	}
	if !engineering {
		if len(digits) > 1 {
			digits = digits[:1] + "." + digits[1:]
		}
	} else {
		lead := exp % 3
		if lead < 0 {
			lead += 3
		}
		exp -= lead
		lead++
		if d.unscaled.Sign() == 0 {
			switch lead {
			case 2:
				digits = "0.00"
				exp += 3
			case 3:
				digits = "0.0"
				exp += 3
			}
		} else if lead >= len(digits) {
			digits += strings.Repeat("0", lead-len(digits))
		} else {
			digits = digits[:lead] + "." + digits[lead:]
		}
	}
	if exp == 0 {
		return sign + digits
	}
	if exp > 0 {
		return sign + digits + "E+" + strconv.Itoa(exp)
	}
	return sign + digits + "E" + strconv.Itoa(exp)
}

func (d *Decimal) plain() string {
	if d.scale > 0 {
		digits := new(big.Int).Abs(d.unscaled).String()
		if n := d.scale - len(digits) + 1; n > 0 {
			digits = strings.Repeat("0", n) + digits
		}
		at := len(digits) - d.scale
		s := digits[:at] + "." + digits[at:]
		if d.unscaled.Sign() < 0 {
			return "-" + s
		}
		return s
	}
	if d.unscaled.Sign() == 0 {
		return "0"
	}
	if -d.scale > maxBigBits {
		panic(errTooBig)
	}
	return d.unscaled.String() + strings.Repeat("0", -d.scale)
}

func parseDecimal(s string) (*Decimal, bool) {
	number, exponent, hasExp := s, "", false
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		number, exponent, hasExp = s[:i], s[i+1:], true
	}
	whole, frac, _ := strings.Cut(number, ".")
	digits := asciiDigits(whole+frac, 10)
	body := strings.TrimPrefix(strings.TrimPrefix(digits, "-"), "+")
	if body == "" || strings.Trim(body, "0123456789") != "" || len(digits)-len(body) > 1 || strings.ContainsAny(frac, "+-") {
		return nil, false
	}
	u, _ := new(big.Int).SetString(strings.TrimPrefix(digits, "+"), 10)
	scale := len([]rune(frac))
	if hasExp {
		e, err := strconv.ParseInt(asciiDigits(exponent, 10), 10, 32)
		if err != nil {
			return nil, false
		}
		scale -= int(e)
	}
	if scale != saturate(scale) {
		return nil, false
	}
	return &Decimal{u, scale}, true
}

// exactDecimal is new BigDecimal(double).
func exactDecimal(v float64) *Decimal {
	frac, exp := math.Frexp(v)
	m, exp := int64(math.Ldexp(frac, 53)), exp-53
	if m == 0 {
		return &Decimal{new(big.Int), 0}
	}
	for m&1 == 0 {
		m >>= 1
		exp++
	}
	u := big.NewInt(m)
	if exp >= 0 {
		return &Decimal{u.Lsh(u, uint(exp)), 0}
	}
	return &Decimal{u.Mul(u, new(big.Int).Exp(big.NewInt(5), big.NewInt(int64(-exp)), nil)), -exp}
}

func (d *Decimal) integer() *big.Int { return d.setScale(0, roundDown).unscaled }

func (c *call) decimal(i int) *Decimal {
	o := c.obj(i)
	if o == nil {
		c.null = true
		return &Decimal{new(big.Int), 0}
	}
	d, ok := o.Value.(*Decimal)
	if !ok {
		c.unknown = true
		return &Decimal{new(big.Int), 0}
	}
	return d
}

func (c *call) context(i int) mathContext {
	o := c.obj(i)
	if o == nil {
		c.null = true
		return mathContext{}
	}
	m, ok := o.Value.(mathContext)
	c.unknown = c.unknown || !ok
	return m
}

func (c *call) rounding(i int) roundingMode {
	o := c.obj(i)
	if o == nil {
		c.null = true
		return 0
	}
	e, ok := o.Value.(Enum)
	c.unknown = c.unknown || !ok
	return roundingMode(e.ordinal)
}

// arithmetic makes a panic with an arithmeticError the exception.
func arithmetic(f javaFunc) javaFunc {
	return func(c *call) (r any) {
		defer func() {
			switch e := recover().(type) {
			case nil:
			case arithmeticError:
				if e == errTooBig {
					c.unknown = true
					return
				}
				r = c.throwf("java/lang/ArithmeticException", "%s", string(e))
			default:
				panic(e)
			}
		}()
		return f(c)
	}
}

func init() {
	const (
		S   = "Ljava/lang/String;"
		cls = "java/math/BigDecimal"
		D   = "Ljava/math/BigDecimal;"
		B   = "Ljava/math/BigInteger;"
		M   = "Ljava/math/MathContext;"
		R   = "Ljava/math/RoundingMode;"
	)
	self := func(c *call) *Decimal { return c.recv.Value.(*Decimal) }
	answer := func(c *call, d *Decimal) any {
		if c.recv != nil && c.recv.Value == any(d) {
			return c.recv
		}
		return c.vm.object(cls, d)
	}
	// op answers with a number, and unless the arguments are not what they should be.
	op := func(f func(c *call) *Decimal) javaFunc {
		return arithmetic(func(c *call) any {
			d := f(c)
			if c.threw() || d == nil {
				return nil
			}
			return answer(c, d)
		})
	}
	made := func(args string, read func(c *call) *Decimal) { // with and without a MathContext
		n := len(splitArgs(args))
		statics[cls+"-><init>("+args+")V"] = op(read)
		statics[cls+"-><init>("+args+M+")V"] = op(func(c *call) *Decimal {
			d, m := read(c), c.context(n)
			if c.threw() || d == nil {
				return nil
			}
			return d.round(m)
		})
	}
	parse := func(c *call, s string) *Decimal {
		if c.threw() {
			return nil
		}
		d, ok := parseDecimal(s)
		if !ok {
			c.throwf(badNumberClass, "")
			return nil
		}
		return d
	}
	exact := func(c *call, v float64) *Decimal {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			c.throwf(badNumberClass, "Infinite or NaN")
			return nil
		}
		return exactDecimal(v)
	}
	made(S, func(c *call) *Decimal { return parse(c, c.str(0)) })
	made("[C", func(c *call) *Decimal { return parse(c, JavaString(c.chars(0))) })
	made("[CII", func(c *call) *Decimal {
		u, from, n := c.chars(0), c.int(1), c.int(2)
		if !c.threw() && (from < 0 || n < 0 || from+n > len(u)) {
			c.throwf(badNumberClass, "Bad offset or len arguments for char[] input.")
			return nil
		}
		if c.threw() {
			return nil
		}
		return parse(c, JavaString(u[from:from+n]))
	})
	made("D", func(c *call) *Decimal { return exact(c, c.double(0)) })
	made("I", func(c *call) *Decimal { return &Decimal{big.NewInt(int64(c.int(0))), 0} })
	made("J", func(c *call) *Decimal { return &Decimal{big.NewInt(c.long(0)), 0} })
	made(B, func(c *call) *Decimal { return &Decimal{c.big(0), 0} })
	made(B+"I", func(c *call) *Decimal { return &Decimal{c.big(0), c.int(1)} })
	defineStatic(cls, map[string]javaFunc{
		"valueOf(J)" + D:  op(func(c *call) *Decimal { return &Decimal{big.NewInt(c.long(0)), 0} }),
		"valueOf(JI)" + D: op(func(c *call) *Decimal { return &Decimal{big.NewInt(c.long(0)), c.int(1)} }),
		"valueOf(D)" + D: op(func(c *call) *Decimal {
			v := c.double(0)
			if math.IsNaN(v) || math.IsInf(v, 0) {
				c.throwf(badNumberClass, "")
				return nil
			}
			return parse(c, javaFloat(v, 64))
		}),
	})

	// The operations that have a form with a MathContext.
	in := func(name, args string, f func(c *call, m mathContext) *Decimal) {
		n := len(splitArgs(args))
		methods["BigDecimal."+name+"("+args+")"+D] = op(func(c *call) *Decimal { return f(c, mathContext{}) })
		methods["BigDecimal."+name+"("+args+M+")"+D] = op(func(c *call) *Decimal {
			m := c.context(n)
			if c.threw() {
				return nil
			}
			return f(c, m)
		})
	}
	with := func(name string, f func(d, e *Decimal, m mathContext) *Decimal) {
		in(name, D, func(c *call, m mathContext) *Decimal {
			e := c.decimal(0)
			if c.threw() {
				return nil
			}
			return f(self(c), e, m)
		})
	}
	remainder := func(d, e *Decimal, m mathContext) (q, r *Decimal) {
		q = d.integral(e, m)
		return q, d.add(q.mul(e, mathContext{}).neg())
	}
	with("add", func(d, e *Decimal, m mathContext) *Decimal { return d.addIn(e, m) })
	with("subtract", func(d, e *Decimal, m mathContext) *Decimal { return d.addIn(e.neg(), m) })
	with("multiply", func(d, e *Decimal, m mathContext) *Decimal { return d.mul(e, m) })
	with("divide", func(d, e *Decimal, m mathContext) *Decimal { return d.quotient(e, m) })
	with("divideToIntegralValue", func(d, e *Decimal, m mathContext) *Decimal { return d.integral(e, m) })
	with("remainder", func(d, e *Decimal, m mathContext) *Decimal { _, r := remainder(d, e, m); return r })
	in("abs", "", func(c *call, m mathContext) *Decimal {
		if d := self(c); d.unscaled.Sign() < 0 {
			return d.neg().round(m)
		}
		return self(c).round(m)
	})
	in("negate", "", func(c *call, m mathContext) *Decimal { return self(c).neg().round(m) })
	in("plus", "", func(c *call, m mathContext) *Decimal { return self(c).round(m) })
	in("pow", "I", func(c *call, m mathContext) *Decimal { return self(c).pow(c.int(0), m) })
	both := arithmetic(func(c *call) any {
		e, m := c.decimal(0), mathContext{}
		if c.args.Len() > 1 {
			m = c.context(1)
		}
		if c.threw() {
			return nil
		}
		q, r := remainder(self(c), e, m)
		return c.vm.object("["+D, []*Object{c.vm.object(cls, q), c.vm.object(cls, r)})
	})
	badMode := func(c *call, n int) bool {
		if n < 0 || n > int(roundUnnecessary) {
			c.throwf("java/lang/IllegalArgumentException", "Invalid rounding mode")
			return true
		}
		return false
	}
	divide := func(c *call, e *Decimal, scale int, mode roundingMode) *Decimal {
		if c.threw() {
			return nil
		}
		if e.unscaled.Sign() == 0 {
			if c.vm.modern() {
				if self(c).unscaled.Sign() == 0 {
					panic(arithmeticError("Division undefined"))
				}
				panic(arithmeticError("Division by zero"))
			}
			panic(arithmeticError("Division by zero"))
		}
		q, _ := self(c).divideTo(e, scale, mode)
		return q
	}
	exactInt := func(size int) javaFunc {
		return arithmetic(func(c *call) any {
			d := self(c)
			if d.precision()-d.scale > 19 && d.unscaled.Sign() != 0 {
				panic(arithmeticError("Overflow"))
			}
			if d.precision()-d.scale <= 0 && d.unscaled.Sign() != 0 {
				panic(errRounding)
			}
			v := d.setScale(0, roundUnnecessary).unscaled
			if v.BitLen() >= size && !(v.Sign() < 0 && new(big.Int).Add(v, big.NewInt(1)).BitLen() < size) {
				panic(arithmeticError("Overflow"))
			}
			return map[int]any{8: int8(v.Int64()), 16: int16(v.Int64()), 32: int32(v.Int64()), 64: v.Int64()}[size]
		})
	}
	pick := func(sign int) javaFunc {
		return func(c *call) any {
			e := c.decimal(0)
			if c.threw() {
				return nil
			}
			if self(c).cmp(e)*sign >= 0 {
				return c.recv
			}
			return c.obj(0)
		}
	}
	low := func(c *call) int64 { return lowBits(self(c).integer()) }
	text := func(f func(d *Decimal) string) javaFunc {
		return arithmetic(func(c *call) any { return c.vm.str(f(self(c))) })
	}
	define("BigDecimal", map[string]javaFunc{
		"divideAndRemainder(" + D + ")[" + D:     both,
		"divideAndRemainder(" + D + M + ")[" + D: both,
		"divide(" + D + "II)" + D: op(func(c *call) *Decimal {
			if e := c.decimal(0); !c.threw() && !badMode(c, c.int(2)) {
				return divide(c, e, c.int(1), roundingMode(c.int(2)))
			}
			return nil
		}),
		"divide(" + D + "I)" + D: op(func(c *call) *Decimal {
			if e := c.decimal(0); !c.threw() && !badMode(c, c.int(1)) {
				return divide(c, e, self(c).scale, roundingMode(c.int(1)))
			}
			return nil
		}),
		"divide(" + D + "I" + R + ")" + D: op(func(c *call) *Decimal { return divide(c, c.decimal(0), c.int(1), c.rounding(2)) }),
		"divide(" + D + R + ")" + D:       op(func(c *call) *Decimal { return divide(c, c.decimal(0), self(c).scale, c.rounding(1)) }),
		"sqrt(" + M + ")" + D: op(func(c *call) *Decimal {
			if m := c.context(0); !c.threw() {
				return self(c).sqrt(m)
			}
			return nil
		}),
		"round(" + M + ")" + D: op(func(c *call) *Decimal { return self(c).round(c.context(0)) }),
		"scale()I":             func(c *call) any { return int32(self(c).scale) },
		"signum()I":            func(c *call) any { return int32(self(c).unscaled.Sign()) },
		"precision()I":         func(c *call) any { return int32(self(c).precision()) },
		"unscaledValue()" + B:  func(c *call) any { return c.vm.bigInteger(self(c).unscaled) },
		"setScale(I)" + D:      op(func(c *call) *Decimal { return self(c).setScale(c.int(0), roundUnnecessary) }),
		"setScale(II)" + D: op(func(c *call) *Decimal {
			if badMode(c, c.int(1)) {
				return nil
			}
			return self(c).setScale(c.int(0), roundingMode(c.int(1)))
		}),
		"setScale(I" + R + ")" + D: op(func(c *call) *Decimal {
			if mode := c.rounding(1); !c.threw() {
				return self(c).setScale(c.int(0), mode)
			}
			return nil
		}),
		"movePointLeft(I)" + D: op(func(c *call) *Decimal {
			if c.int(0) == 0 {
				return self(c)
			}
			d := &Decimal{self(c).unscaled, checkScale(self(c).scale + c.int(0))}
			if d.scale < 0 {
				return d.setScale(0, roundUnnecessary)
			}
			return d
		}),
		"movePointRight(I)" + D: op(func(c *call) *Decimal {
			if c.int(0) == 0 {
				return self(c)
			}
			d := &Decimal{self(c).unscaled, checkScale(self(c).scale - c.int(0))}
			if d.scale < 0 {
				return d.setScale(0, roundUnnecessary)
			}
			return d
		}),
		"scaleByPowerOfTen(I)" + D: op(func(c *call) *Decimal { return &Decimal{self(c).unscaled, checkScale(self(c).scale - c.int(0))} }),
		"stripTrailingZeros()" + D: op(func(c *call) *Decimal {
			if self(c).unscaled.Sign() == 0 {
				return &Decimal{new(big.Int), 0}
			}
			return self(c).strip(math.MinInt32)
		}),
		"compareTo(" + D + ")I":     func(c *call) any { return int32(self(c).cmp(c.decimal(0))) },
		"max(" + D + ")" + D:        pick(1),
		"min(" + D + ")" + D:        pick(-1),
		"toEngineeringString()" + S: text(func(d *Decimal) string { return d.text(true) }),
		"toPlainString()" + S:       text((*Decimal).plain),
		"toBigInteger()" + B:        arithmetic(func(c *call) any { return c.vm.bigInteger(self(c).integer()) }),
		"toBigIntegerExact()" + B: arithmetic(func(c *call) any {
			return c.vm.bigInteger(self(c).setScale(0, roundUnnecessary).unscaled)
		}),
		"longValue()J":       arithmetic(func(c *call) any { return low(c) }),
		"intValue()I":        arithmetic(func(c *call) any { return int32(low(c)) }),
		"shortValue()S":      arithmetic(func(c *call) any { return int16(low(c)) }),
		"byteValue()B":       arithmetic(func(c *call) any { return int8(low(c)) }),
		"longValueExact()J":  exactInt(64),
		"intValueExact()I":   exactInt(32),
		"shortValueExact()S": exactInt(16),
		"byteValueExact()B":  exactInt(8),
		"doubleValue()D":     func(c *call) any { v, _ := strconv.ParseFloat(self(c).text(false), 64); return v },
		"floatValue()F":      func(c *call) any { v, _ := strconv.ParseFloat(self(c).text(false), 32); return float32(v) },
		"ulp()" + D:          op(func(c *call) *Decimal { return &Decimal{big.NewInt(1), self(c).scale} }),
	})

	context := func(c *call, n int, mode roundingMode) any {
		if c.threw() {
			return nil
		}
		if n < 0 {
			return c.throwf("java/lang/IllegalArgumentException", "Digits < 0")
		}
		return mathContext{n, mode}
	}
	defineStatic("java/math/MathContext", map[string]javaFunc{
		"<init>(I)V":          func(c *call) any { return context(c, c.int(0), roundHalfUpMode) },
		"<init>(I" + R + ")V": func(c *call) any { return context(c, c.int(0), c.rounding(1)) },
		"<init>(" + S + ")V": func(c *call) any {
			if c.obj(0) == nil {
				return c.throwf("java/lang/NullPointerException", "null String")
			}
			n, mode, ok := strings.Cut(strings.TrimPrefix(c.str(0), "precision="), " roundingMode=")
			p, err := strconv.Atoi(n)
			for i, name := range enums["java/math/RoundingMode"] {
				if ok && err == nil && p >= 0 && name == mode && strings.HasPrefix(c.str(0), "precision=") {
					return mathContext{p, roundingMode(i)}
				}
			}
			return c.throwf("java/lang/IllegalArgumentException", "bad string format")
		},
	})
	define("MathContext", map[string]javaFunc{
		"getPrecision()I": func(c *call) any { return int32(c.recv.Value.(mathContext).precision) },
		"getRoundingMode()" + R: func(c *call) any {
			return c.vm.enum("java/math/RoundingMode", int(c.recv.Value.(mathContext).mode))
		},
	})
	statics["java/math/RoundingMode->valueOf(I)"+R] = func(c *call) any {
		if n := c.int(0); n >= 0 && n <= int(roundUnnecessary) {
			return c.vm.enum("java/math/RoundingMode", n)
		}
		return c.throwf("java/lang/IllegalArgumentException", "argument out of range")
	}
}

// lowBits is BigInteger.longValue.
func lowBits(x *big.Int) int64 {
	v := new(big.Int).And(new(big.Int).Abs(x), new(big.Int).SetUint64(math.MaxUint64)).Uint64()
	if x.Sign() < 0 {
		v = -v
	}
	return int64(v)
}

// splitArgs takes the arguments of a signature apart.
func splitArgs(s string) []string {
	var out []string
	for i := 0; i < len(s); {
		from := i
		for s[i] == '[' {
			i++
		}
		if s[i] == 'L' {
			i += strings.IndexByte(s[i:], ';')
		}
		i++
		out = append(out, s[from:i])
	}
	return out
}
