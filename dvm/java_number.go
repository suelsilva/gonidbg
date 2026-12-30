package dvm

import (
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"strconv"
	"strings"
)

// throwf throws and returns what a function that threw returns.
func (c *call) throwf(class, format string, args ...any) any {
	if len(args) > 0 {
		format = fmt.Sprintf(format, args...)
	}
	c.vm.Throw(class, format)
	return nil
}

func (c *call) long(i int) int64     { return c.args.GetLongArg(i) }
func (c *call) double(i int) float64 { return c.args.GetDoubleArg(i) }
func (c *call) float(i int) float32  { return c.args.GetFloatArg(i) }

// primitives reads an argument of each primitive type.
var primitives = map[string]func(c *call, i int) any{
	"I": func(c *call, i int) any { return c.args.GetIntArg(i) },
	"J": func(c *call, i int) any { return c.args.GetLongArg(i) },
	"Z": func(c *call, i int) any { return c.args.GetBooleanArg(i) },
	"C": func(c *call, i int) any { return uint16(c.args.GetIntArg(i)) },
	"S": func(c *call, i int) any { return int16(c.args.GetIntArg(i)) },
	"B": func(c *call, i int) any { return int8(c.args.GetIntArg(i)) },
	"F": func(c *call, i int) any { return c.args.GetFloatArg(i) },
	"D": func(c *call, i int) any { return c.args.GetDoubleArg(i) },
}

var wrappers = map[string]string{"I": "Integer", "J": "Long", "Z": "Boolean", "C": "Character", "S": "Short", "B": "Byte", "F": "Float", "D": "Double"}

func boxText(vm *VM, v any) string { return vm.text(&Object{Value: v}) }

const badNumberClass = "java/lang/NumberFormatException"

// parseInteger is Long.parseLong and what is like it, for bits of 8 to 64. ok is false
// if it threw.
func (c *call) parseInteger(o *Object, s string, radix, size int) (int64, bool) {
	old := c.vm.host.API < 24 // Android had its own classes until then
	v, err := int64(0), error(nil)
	if radix >= 2 && radix <= 36 {
		v, err = strconv.ParseInt(asciiDigits(s, radix), radix, max(size, 32))
	}
	name := map[int]string{8: "byte", 16: "short", 32: "int", 64: "long"}[size]
	switch {
	case old && (radix < 2 || radix > 36):
		c.throwf(badNumberClass, "Invalid radix: %d", radix)
	case o == nil && !old: // before the radix, which it is found to be without
		c.throwf(badNumberClass, "s == null")
	case radix < 2:
		c.throwf(badNumberClass, "radix %d less than Character.MIN_RADIX", radix)
	case radix > 36:
		c.throwf(badNumberClass, "radix %d greater than Character.MAX_RADIX", radix)
	case err != nil && old:
		c.throwf(badNumberClass, `Invalid %s: "%s"`, map[bool]string{true: "long", false: "int"}[size == 64], s)
	case err != nil:
		c.vm.Throw(badNumberClass, c.vm.badNumber(s, radix))
	case size < 32 && v != v<<(64-size)>>(64-size):
		if radix == 10 && old {
			c.throwf(badNumberClass, `Value out of range for %s: "%s"`, name, s)
		} else {
			c.throwf(badNumberClass, `Value out of range. Value:"%s" Radix:%d`, s, radix)
		}
	default:
		return v, true
	}
	return 0, false
}

// asciiDigits writes the digits of other scripts as those Go knows, and spoils what Go
// takes and Java does not.
func asciiDigits(s string, radix int) string {
	plain := true
	for i := 0; i < len(s); i++ {
		plain = plain && s[i] < 0x80 && s[i] != '_'
	}
	if plain {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if d := charDigit(r, radix); d >= 0 {
			b.WriteString(strconv.FormatInt(int64(d), radix))
		} else if r < 0x80 && r != '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('?')
		}
	}
	return b.String()
}

// parseUnsigned is Long.parseUnsignedLong.
func (c *call) parseUnsigned(o *Object, s string, radix, size int) (uint64, bool) {
	switch {
	case o == nil:
		c.throwf(badNumberClass, "Cannot parse null string: null")
		return 0, false
	case strings.HasPrefix(s, "-"):
		c.throwf(badNumberClass, `Illegal leading minus sign on unsigned string %s.`, s)
		return 0, false
	}
	if radix >= 2 && radix <= 36 {
		v, err := strconv.ParseUint(asciiDigits(strings.TrimPrefix(s, "+"), radix), radix, size)
		if err == nil {
			return v, true
		}
		if err.(*strconv.NumError).Err == strconv.ErrRange {
			c.throwf(badNumberClass, "String value %s exceeds range of unsigned %s.", s, map[int]string{32: "int", 64: "long"}[size])
			return 0, false
		}
	}
	_, ok := c.parseInteger(o, s, radix, size)
	return 0, ok
}

// decodeInteger is Integer.decode: with a sign, and 0x, # or 0 before the digits.
func (c *call) decodeInteger(size int) (int64, bool) {
	s := c.str(0)
	if c.threw() {
		return 0, false
	}
	if s == "" {
		c.throwf(badNumberClass, "Zero length string")
		return 0, false
	}
	rest, sign, radix := s, "", 10
	if rest[0] == '-' || rest[0] == '+' {
		sign, rest = strings.TrimPrefix(rest[:1], "+"), rest[1:]
	}
	switch {
	case strings.HasPrefix(rest, "0x"), strings.HasPrefix(rest, "0X"):
		rest, radix = rest[2:], 16
	case strings.HasPrefix(rest, "#"):
		rest, radix = rest[1:], 16
	case strings.HasPrefix(rest, "0") && len(rest) > 1:
		rest, radix = rest[1:], 8
	}
	if strings.HasPrefix(rest, "-") || strings.HasPrefix(rest, "+") {
		c.throwf(badNumberClass, "Sign character in wrong position")
		return 0, false
	}
	v, ok := c.parseInteger(c.obj(0), sign+rest, radix, max(size, 32))
	if ok && size < 32 && v != v<<(64-size)>>(64-size) {
		c.throwf(badNumberClass, "Value %d out of range from input %s", v, s)
		return 0, false
	}
	return v, ok
}

// parseFloating is Double.parseDouble.
func (c *call) parseFloating(size int) (float64, bool) {
	if c.obj(0) == nil {
		if size == 32 && !c.vm.modern() || c.vm.modern() {
			c.null = true
		}
		c.null = true
		return 0, false
	}
	s := c.str(0)
	if c.threw() {
		return 0, false
	}
	t := trimJava(s)
	if t == "" {
		if c.vm.modern() {
			c.throwf(badNumberClass, "empty String")
		} else {
			c.throwf(badNumberClass, `Invalid %s: "%s"`, map[int]string{32: "float", 64: "double"}[size], s)
		}
		return 0, false
	}
	sign := t[:1]
	body := strings.TrimLeft(t[:1], "+-") + t[1:]
	switch body {
	case "NaN":
		return math.NaN(), true
	case "Infinity":
		if sign == "-" {
			return math.Inf(-1), true
		}
		return math.Inf(1), true
	}
	hex := strings.HasPrefix(body, "0x") || strings.HasPrefix(body, "0X")
	number := body
	if n := len(number); n > 1 && strings.IndexByte("fFdD", number[n-1]) >= 0 && (!hex || strings.ContainsAny(number, "pP")) {
		number = number[:n-1]
	}
	allowed := "0123456789.eE+-"
	if hex {
		allowed = "0123456789abcdefABCDEF.xXpP+-"
	}
	if strings.Trim(number, allowed) == "" && (!hex || strings.ContainsAny(number, "pP")) && number != "" && !strings.ContainsAny(number[:1], "+-") {
		v, err := strconv.ParseFloat(number, size)
		if err == nil || err.(*strconv.NumError).Err == strconv.ErrRange {
			if sign == "-" {
				v = -v
			}
			return v, true
		}
	}
	if c.vm.modern() {
		c.throwf(badNumberClass, `For input string: "%s"`, s)
	} else {
		c.throwf(badNumberClass, `Invalid %s: "%s"`, map[int]string{32: "float", 64: "double"}[size], s)
	}
	return 0, false
}

// hexFloat is Double.toHexString.
func hexFloat(v float64, size int) string {
	switch {
	case math.IsNaN(v):
		return "NaN"
	case math.IsInf(v, 0):
		return javaFloat(v, size)
	case v == 0:
		return map[bool]string{true: "-0x0.0p0", false: "0x0.0p0"}[math.Signbit(v)]
	}
	sign := ""
	if math.Signbit(v) {
		sign = "-"
	}
	lead, exp, frac := 1, 0, uint64(0)
	if size == 32 {
		b := math.Float32bits(float32(v))
		exp, frac = int(b>>23&0xff)-127, uint64(b&(1<<23-1))<<29
		if exp == -127 {
			lead, exp = 0, -126
		}
	} else {
		b := math.Float64bits(v)
		exp, frac = int(b>>52&0x7ff)-1023, b&(1<<52-1)
		if exp == -1023 {
			lead, exp = 0, -1022
		}
	}
	digits := strings.TrimRight(fmt.Sprintf("%013x", frac), "0")
	if digits == "" {
		digits = "0"
	}
	return fmt.Sprintf("%s0x%d.%sp%d", sign, lead, digits, exp)
}

func compareFloats(a, b float64) int32 {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	rank := func(v float64) int { // -0 before 0, and NaN after everything
		switch {
		case v != v:
			return 2
		case v == 0 && math.Signbit(v):
			return 0
		}
		return 1
	}
	return int32(sign(rank(a) - rank(b)))
}

func sign[T int | int32 | int64](v T) int32 {
	switch {
	case v < 0:
		return -1
	case v > 0:
		return 1
	}
	return 0
}

// compareBoxes is Comparable.compareTo. ok is false for objects that have none, or none
// with each other.
func compareBoxes(a, b any) (int32, bool) {
	switch x := a.(type) {
	case string:
		if y, ok := b.(string); ok {
			return compareUnits(x, y), true
		}
	case bool:
		if y, ok := b.(bool); ok {
			return b2i(x) - b2i(y), true
		}
	case int8:
		if y, ok := b.(int8); ok {
			return int32(x) - int32(y), true
		}
	case int16:
		if y, ok := b.(int16); ok {
			return int32(x) - int32(y), true
		}
	case uint16:
		if y, ok := b.(uint16); ok {
			return int32(x) - int32(y), true
		}
	case int32:
		if y, ok := b.(int32); ok {
			return sign(int64(x) - int64(y)), true
		}
	case int64:
		if y, ok := b.(int64); ok {
			switch {
			case x < y:
				return -1, true
			case x > y:
				return 1, true
			}
			return 0, true
		}
	case float32:
		if y, ok := b.(float32); ok {
			return compareFloats(float64(x), float64(y)), true
		}
	case float64:
		if y, ok := b.(float64); ok {
			return compareFloats(x, y), true
		}
	case *big.Int:
		if y, ok := b.(*big.Int); ok {
			return int32(x.Cmp(y)), true
		}
	case *Decimal:
		if y, ok := b.(*Decimal); ok {
			return int32(x.cmp(y)), true
		}
	case UUID:
		if y, ok := b.(UUID); ok {
			if x.high() != y.high() {
				return map[bool]int32{true: -1, false: 1}[x.high() < y.high()], true
			}
			return sign(b2i64(x.low() > y.low()) - b2i64(x.low() < y.low())), true
		}
	case Date:
		if y, ok := b.(Date); ok {
			return sign(b2i64(x > y) - b2i64(x < y)), true
		}
	case Enum:
		if y, ok := b.(Enum); ok && x.class == y.class {
			return int32(x.ordinal - y.ordinal), true
		}
	case File:
		if y, ok := b.(File); ok {
			return compareUnits(string(x), string(y)), true
		}
	}
	return 0, false
}

func b2i(b bool) int32 {
	if b {
		return 1
	}
	return 0
}

func b2i64(b bool) int64 { return int64(b2i(b)) }

func compress[T uint32 | uint64](v, mask T) T {
	var out T
	for at := 0; mask != 0; at++ {
		low := mask & -mask
		if v&low != 0 {
			out |= 1 << at
		}
		mask &^= low
	}
	return out
}

func expandBits[T uint32 | uint64](v, mask T) T {
	var out T
	for at := 0; mask != 0; at++ {
		low := mask & -mask
		if v>>at&1 != 0 {
			out |= low
		}
		mask &^= low
	}
	return out
}

// halfToFloat and floatToHalf are Float.float16ToFloat and its opposite.
func halfToFloat(h uint16) float32 {
	sign, exp, frac := uint32(h>>15)<<31, int(h>>10&0x1f), uint32(h&0x3ff)
	switch exp {
	case 0:
		v := math.Ldexp(float64(frac), -24)
		if sign != 0 {
			v = -v
			if frac == 0 {
				return math.Float32frombits(sign)
			}
		}
		return float32(v)
	case 31:
		return math.Float32frombits(sign | 0xff<<23 | frac<<13)
	}
	return math.Float32frombits(sign | uint32(exp-15+127)<<23 | frac<<13)
}

func floatToHalf(f float32) uint16 {
	b := math.Float32bits(f)
	sign := uint16(b >> 16 & 0x8000)
	a := math.Abs(float64(f))
	switch {
	case a != a:
		return sign | 0x7c00 | uint16(b>>13&0x3f0) | uint16(b>>4&0xf) | uint16(b&0xf)
	case a >= 65520:
		return sign | 0x7c00
	case a < math.Ldexp(1, -14):
		return sign | uint16(math.RoundToEven(math.Ldexp(a, 24)))
	}
	_, e := math.Frexp(a)
	m := uint16(math.RoundToEven(math.Ldexp(a, 11-e))) // 1024 to 2048
	return sign | uint16(e+13)<<10 + m
}

func init() {
	const S = "Ljava/lang/String;"
	const CS = "Ljava/lang/CharSequence;"
	const O = "Ljava/lang/Object;"

	// The types that read a number from a string.
	for p, size := range map[string]int{"B": 8, "S": 16, "I": 32, "J": 64} {
		name := wrappers[p]
		cls := "java/lang/" + name
		parseName := map[string]string{"B": "parseByte", "S": "parseShort", "I": "parseInt", "J": "parseLong"}[p]
		as := func(v int64) any {
			switch p {
			case "B":
				return int8(v)
			case "S":
				return int16(v)
			case "I":
				return int32(v)
			}
			return v
		}
		parse := func(withRadix bool) func(c *call) (int64, bool) {
			return func(c *call) (int64, bool) {
				o, s, radix := c.obj(0), "null", 10
				if o != nil {
					s = c.str(0)
				}
				if withRadix {
					radix = c.int(1)
				}
				if c.unknown {
					return 0, false
				}
				return c.parseInteger(o, s, radix, size)
			}
		}
		value := func(f func(c *call) (int64, bool)) javaFunc {
			return func(c *call) any {
				if v, ok := f(c); ok {
					return as(v)
				}
				return nil
			}
		}
		box := func(f func(c *call) (int64, bool)) javaFunc {
			return func(c *call) any {
				if v, ok := f(c); ok {
					return c.vm.object(cls, as(v))
				}
				return nil
			}
		}
		decode := func(c *call) (int64, bool) { return c.decodeInteger(size) }
		defineStatic(cls, map[string]javaFunc{
			parseName + "(" + S + ")" + p:      value(parse(false)),
			parseName + "(" + S + "I)" + p:     value(parse(true)),
			"valueOf(" + S + ")L" + cls + ";":  box(parse(false)),
			"valueOf(" + S + "I)L" + cls + ";": box(parse(true)),
			"decode(" + S + ")L" + cls + ";":   box(decode),
			"<init>(" + S + ")V":               box(parse(false)),
			"compare(" + p + p + ")I":          func(c *call) any { r, _ := compareBoxes(primitives[p](c, 0), primitives[p](c, 1)); return r },
			"compareUnsigned(" + p + p + ")I": func(c *call) any {
				a, b := unsigned(primitives[p](c, 0)), unsigned(primitives[p](c, 1))
				if size < 32 {
					return int32(a) - int32(b)
				}
				return sign(b2i64(a > b) - b2i64(a < b))
			},
			"toUnsignedInt(" + p + ")I":  func(c *call) any { return int32(unsigned(primitives[p](c, 0))) },
			"toUnsignedLong(" + p + ")J": func(c *call) any { return int64(unsigned(primitives[p](c, 0))) },
		})
	}
	statics["java/lang/Short->reverseBytes(S)S"] = func(c *call) any { return int16(bits.ReverseBytes16(uint16(c.int(0)))) }

	// int and long, which have the same methods.
	for p, size := range map[string]int{"I": 32, "J": 64} {
		cls := "java/lang/" + wrappers[p]
		get := func(c *call, i int) int64 {
			if size == 32 {
				return int64(int32(c.int(i)))
			}
			return c.long(i)
		}
		uget := func(c *call, i int) uint64 {
			if size == 32 {
				return uint64(uint32(c.int(i)))
			}
			return uint64(c.long(i))
		}
		as := func(v uint64) any {
			if size == 32 {
				return int32(v)
			}
			return int64(v)
		}
		in := func(base int) javaFunc {
			return func(c *call) any { return c.vm.str(strconv.FormatUint(uget(c, 0), base)) }
		}
		rangeOf := func(c *call) (string, bool) { // of a CharSequence
			u := units(c.str(0))
			from, to := c.int(1), c.int(2)
			if c.threw() {
				return "", false
			}
			if from < 0 || from > to || to > len(u) {
				c.throwf("java/lang/IndexOutOfBoundsException", "Range [%d, %d) out of bounds for length %d", from, to, len(u))
				return "", false
			}
			return JavaString(u[from:to]), true
		}
		word := map[int]string{32: "Int", 64: "Long"}[size]
		zero := func(c *call) bool {
			if get(c, 1) == 0 {
				c.throwf("java/lang/ArithmeticException", "/ by zero")
				return true
			}
			return false
		}
		U := cls + ";"
		defineStatic(cls, map[string]javaFunc{
			"toHexString(" + p + ")" + S:      in(16),
			"toOctalString(" + p + ")" + S:    in(8),
			"toBinaryString(" + p + ")" + S:   in(2),
			"toUnsignedString(" + p + ")" + S: in(10),
			"toUnsignedString(" + p + "I)" + S: func(c *call) any {
				return c.vm.str(strconv.FormatUint(uget(c, 0), c.radix(1)))
			},
			"toString(" + p + "I)" + S: func(c *call) any { return c.vm.str(strconv.FormatInt(get(c, 0), c.radix(1))) },
			"parse" + word + "(" + CS + "III)" + p: func(c *call) any {
				if s, ok := rangeOf(c); ok {
					if v, ok := c.parseInteger(c.obj(0), s, c.int(3), size); ok {
						return as(uint64(v))
					}
				}
				return nil
			},
			"parseUnsigned" + word + "(" + CS + "III)" + p: func(c *call) any {
				if s, ok := rangeOf(c); ok {
					if v, ok := c.parseUnsigned(c.obj(0), s, c.int(3), size); ok {
						return as(v)
					}
				}
				return nil
			},
			"parseUnsigned" + word + "(" + S + ")" + p: func(c *call) any {
				if v, ok := c.parseUnsigned(c.obj(0), c.strOrNull(0), 10, size); ok {
					return as(v)
				}
				return nil
			},
			"parseUnsigned" + word + "(" + S + "I)" + p: func(c *call) any {
				if v, ok := c.parseUnsigned(c.obj(0), c.strOrNull(0), c.int(1), size); ok {
					return as(v)
				}
				return nil
			},
			"divideUnsigned(" + p + p + ")" + p: func(c *call) any {
				if zero(c) {
					return nil
				}
				return as(uget(c, 0) / uget(c, 1))
			},
			"remainderUnsigned(" + p + p + ")" + p: func(c *call) any {
				if zero(c) {
					return nil
				}
				return as(uget(c, 0) % uget(c, 1))
			},
			"highestOneBit(" + p + ")" + p: func(c *call) any {
				if v := uget(c, 0); v != 0 {
					return as(1 << (bits.Len64(v) - 1))
				}
				return as(0)
			},
			"lowestOneBit(" + p + ")" + p:       func(c *call) any { v := uget(c, 0); return as(v & -v) },
			"numberOfLeadingZeros(" + p + ")I":  func(c *call) any { return int32(size - bits.Len64(uget(c, 0))) },
			"numberOfTrailingZeros(" + p + ")I": func(c *call) any { return int32(min(size, bits.TrailingZeros64(uget(c, 0)))) },
			"bitCount(" + p + ")I":              func(c *call) any { return int32(bits.OnesCount64(uget(c, 0))) },
			"rotateLeft(" + p + "I)" + p:        func(c *call) any { return as(rotate(uget(c, 0), c.int(1), size)) },
			"rotateRight(" + p + "I)" + p:       func(c *call) any { return as(rotate(uget(c, 0), -c.int(1), size)) },
			"reverse(" + p + ")" + p:            func(c *call) any { return as(bits.Reverse64(uget(c, 0)) >> (64 - size)) },
			"reverseBytes(" + p + ")" + p:       func(c *call) any { return as(bits.ReverseBytes64(uget(c, 0)) >> (64 - size)) },
			"compress(" + p + p + ")" + p:       func(c *call) any { return as(compress(uget(c, 0), uget(c, 1))) },
			"expand(" + p + p + ")" + p:         func(c *call) any { return as(expandBits(uget(c, 0), uget(c, 1))) },
			"signum(" + p + ")I":                func(c *call) any { return sign(get(c, 0)) },
			"sum(" + p + p + ")" + p:            func(c *call) any { return as(uint64(get(c, 0) + get(c, 1))) },
			"max(" + p + p + ")" + p:            func(c *call) any { return as(uint64(max(get(c, 0), get(c, 1)))) },
			"min(" + p + p + ")" + p:            func(c *call) any { return as(uint64(min(get(c, 0), get(c, 1)))) },
		})
		getter := func(def func(c *call) any) javaFunc { // Integer.getInteger: of a system property
			return func(c *call) any {
				if c.obj(0) != nil && c.str(0) != "" {
					if s, ok := c.vm.systemProperty(c.str(0)); ok {
						sub := &call{vm: c.vm, args: NewVaList(c.vm, []uint64{uint64(uint32(c.vm.Box(c.vm.str(s))))})}
						if v, ok := sub.decodeInteger(size); ok {
							return c.vm.object(cls, as(uint64(v)))
						}
						c.vm.reply.Thrown = nil
					}
				}
				return def(c)
			}
		}
		statics[cls+"->get"+wrappers[p]+"("+S+")L"+U] = getter(func(c *call) any { return nil })
		statics[cls+"->get"+wrappers[p]+"("+S+p+")L"+U] = getter(func(c *call) any { return c.vm.object(cls, as(uint64(get(c, 1)))) })
		statics[cls+"->get"+wrappers[p]+"("+S+"L"+U+")L"+U] = getter(func(c *call) any { return c.obj(1) })
	}

	// float and double.
	for p, size := range map[string]int{"F": 32, "D": 64} {
		cls := "java/lang/" + wrappers[p]
		get := func(c *call, i int) float64 {
			if size == 32 {
				return float64(c.float(i))
			}
			return c.double(i)
		}
		as := func(v float64) any {
			if size == 32 {
				return float32(v)
			}
			return v
		}
		box := func(c *call) any {
			if v, ok := c.parseFloating(size); ok {
				return c.vm.object(cls, as(v))
			}
			return nil
		}
		defineStatic(cls, map[string]javaFunc{
			"toHexString(" + p + ")" + S:      func(c *call) any { return c.vm.str(hexFloat(get(c, 0), size)) },
			"valueOf(" + S + ")L" + cls + ";": box,
			"<init>(" + S + ")V":              box,
			"parse" + wrappers[p] + "(" + S + ")" + p: func(c *call) any {
				if v, ok := c.parseFloating(size); ok {
					return as(v)
				}
				return nil
			},
			"isNaN(" + p + ")Z":       func(c *call) any { return math.IsNaN(get(c, 0)) },
			"isInfinite(" + p + ")Z":  func(c *call) any { return math.IsInf(get(c, 0), 0) },
			"isFinite(" + p + ")Z":    func(c *call) any { return !math.IsInf(get(c, 0), 0) && !math.IsNaN(get(c, 0)) },
			"compare(" + p + p + ")I": func(c *call) any { return compareFloats(get(c, 0), get(c, 1)) },
			"sum(" + p + p + ")" + p:  func(c *call) any { return as(get(c, 0) + get(c, 1)) },
			"max(" + p + p + ")" + p:  func(c *call) any { return as(jMax(get(c, 0), get(c, 1))) },
			"min(" + p + p + ")" + p:  func(c *call) any { return as(jMin(get(c, 0), get(c, 1))) },
		})
	}
	defineStatic("java/lang/Float", map[string]javaFunc{
		"<init>(D)V": func(c *call) any { return float32(c.double(0)) },
		"floatToIntBits(F)I": func(c *call) any {
			if f := c.float(0); f != f {
				return int32(0x7fc00000)
			}
			return c.args.GetIntArg(0)
		},
		"floatToRawIntBits(F)I": func(c *call) any { return c.args.GetIntArg(0) },
		"intBitsToFloat(I)F":    func(c *call) any { return c.float(0) },
		"float16ToFloat(S)F":    func(c *call) any { return halfToFloat(uint16(c.int(0))) },
		"floatToFloat16(F)S":    func(c *call) any { return int16(floatToHalf(c.float(0))) },
	})
	defineStatic("java/lang/Double", map[string]javaFunc{
		"doubleToLongBits(D)J": func(c *call) any {
			if f := c.double(0); f != f {
				return int64(0x7ff8000000000000)
			}
			return c.long(0)
		},
		"doubleToRawLongBits(D)J": func(c *call) any { return c.long(0) },
		"longBitsToDouble(J)D":    func(c *call) any { return c.double(0) },
	})
	floating := func(f func(v float64) bool) javaFunc {
		return func(c *call) any {
			switch v := c.recv.Value.(type) {
			case float32:
				return f(float64(v))
			case float64:
				return f(v)
			}
			c.unknown = true
			return nil
		}
	}
	define("Box", map[string]javaFunc{
		"isNaN()Z":      floating(math.IsNaN),
		"isInfinite()Z": floating(func(v float64) bool { return math.IsInf(v, 0) }),
	})

	truth := func(c *call) bool { return c.obj(0) != nil && strings.EqualFold(c.str(0), "true") }
	defineStatic("java/lang/Boolean", map[string]javaFunc{
		"<init>(" + S + ")V":                    func(c *call) any { return truth(c) },
		"valueOf(" + S + ")Ljava/lang/Boolean;": func(c *call) any { return c.vm.object("java/lang/Boolean", truth(c)) },
		"getBoolean(" + S + ")Z": func(c *call) any {
			if c.obj(0) == nil {
				return false
			}
			v, _ := c.vm.systemProperty(c.str(0))
			return strings.EqualFold(v, "true")
		},
		"compare(ZZ)I":    func(c *call) any { return b2i(c.args.GetBooleanArg(0)) - b2i(c.args.GetBooleanArg(1)) },
		"logicalAnd(ZZ)Z": func(c *call) any { return c.args.GetBooleanArg(0) && c.args.GetBooleanArg(1) },
		"logicalOr(ZZ)Z":  func(c *call) any { return c.args.GetBooleanArg(0) || c.args.GetBooleanArg(1) },
		"logicalXor(ZZ)Z": func(c *call) any { return c.args.GetBooleanArg(0) != c.args.GetBooleanArg(1) },
	})

	// Comparable, of everything that has an order.
	compare := func(c *call) any {
		o := c.obj(0)
		if o == nil {
			c.null = true
			return nil
		}
		r, ok := compareBoxes(c.recv.Value, o.Value)
		if !ok {
			if _, self := compareBoxes(c.recv.Value, c.recv.Value); self && o.Value != nil {
				return c.badCast(o, c.recv)
			}
			c.unknown = true
		}
		return r
	}
	methods["Object.compareTo("+O+")I"] = compare
	for _, cls := range []string{"Byte", "Short", "Integer", "Long", "Float", "Double", "Boolean", "Character"} {
		methods["Object.compareTo(Ljava/lang/"+cls+";)I"] = compare
	}
}

// badCast throws what casting o to the class of like does.
func (c *call) badCast(o, like *Object) any {
	name := func(o *Object) string {
		if o.Class == nil {
			return "java.lang.Object"
		}
		return strings.ReplaceAll(o.Class.Name, "/", ".")
	}
	return c.throwf("java/lang/ClassCastException", "%s cannot be cast to %s", name(o), name(like))
}

func (c *call) strOrNull(i int) string {
	if c.obj(i) == nil {
		return "null"
	}
	return c.str(i)
}

func unsigned(v any) uint64 {
	switch v := v.(type) {
	case int8:
		return uint64(uint8(v))
	case int16:
		return uint64(uint16(v))
	case int32:
		return uint64(uint32(v))
	case int64:
		return uint64(v)
	}
	return 0
}

func rotate(v uint64, by, size int) uint64 {
	if size == 32 {
		return uint64(bits.RotateLeft32(uint32(v), by))
	}
	return bits.RotateLeft64(v, by)
}

// Enum is the payload of a constant of an enum of the library.
type Enum struct {
	class   string
	name    string
	ordinal int
}

func (Enum) javaKind() string { return "Enum" }

// enums are the constants of the enums that the library knows, in order.
var enums = map[string][]string{
	"java/math/RoundingMode":        {"UP", "DOWN", "CEILING", "FLOOR", "HALF_UP", "HALF_DOWN", "HALF_EVEN", "UNNECESSARY"},
	"java/nio/ByteOrder":            {"BIG_ENDIAN", "LITTLE_ENDIAN"},
	"java/util/concurrent/TimeUnit": {"NANOSECONDS", "MICROSECONDS", "MILLISECONDS", "SECONDS", "MINUTES", "HOURS", "DAYS"},
}

func (vm *VM) enum(class string, ordinal int) *Object {
	key := class + "." + enums[class][ordinal]
	vm.mu.Lock()
	o := vm.constants[key]
	vm.mu.Unlock()
	if o == nil { // there is one object of each, which == compares
		o = vm.object(class, Enum{class, enums[class][ordinal], ordinal})
		vm.mu.Lock()
		if vm.constants == nil {
			vm.constants = map[string]*Object{}
		}
		vm.constants[key] = o
		vm.mu.Unlock()
	}
	return o
}

func init() {
	const S = "Ljava/lang/String;"
	for cls, names := range enums {
		defineStatic(cls, map[string]javaFunc{
			"values()[L" + cls + ";": func(c *call) any {
				out := make([]*Object, len(names))
				for i := range names {
					out[i] = c.vm.enum(cls, i)
				}
				return c.vm.object("[L"+cls+";", out)
			},
			"valueOf(" + S + ")L" + cls + ";": func(c *call) any {
				if c.obj(0) == nil {
					return c.throwf("java/lang/NullPointerException", "Name is null")
				}
				for i, n := range names {
					if n == c.str(0) {
						return c.vm.enum(cls, i)
					}
				}
				return c.throwf("java/lang/IllegalArgumentException", "No enum constant %s.%s", strings.ReplaceAll(cls, "/", "."), c.str(0))
			},
		})
	}
	define("Enum", map[string]javaFunc{
		"name()" + S:                           func(c *call) any { return c.vm.str(c.recv.Value.(Enum).name) },
		"ordinal()I":                           func(c *call) any { return int32(c.recv.Value.(Enum).ordinal) },
		"getDeclaringClass()Ljava/lang/Class;": func(c *call) any { return c.vm.classObject(c.recv.Class) },
	})
}
