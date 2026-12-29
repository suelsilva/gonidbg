package dvm

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Text is the payload of a StringBuilder or StringBuffer.
type Text struct{ s string }

func (t *Text) cloneWith(cloner) any { c := *t; return &c }

// javaFloat is Double.toString (or Float's): shortest digits that read back.
func javaFloat(v float64, bits int) string {
	switch a := math.Abs(v); {
	case math.IsNaN(v):
		return "NaN"
	case math.IsInf(v, 0):
		return map[bool]string{true: "Infinity", false: "-Infinity"}[v > 0]
	case a == 0 || a >= 1e-3 && a < 1e7:
		s := strconv.FormatFloat(v, 'f', -1, bits)
		if !strings.Contains(s, ".") {
			s += ".0"
		}
		return s
	}
	m, e, _ := strings.Cut(strconv.FormatFloat(v, 'e', -1, bits), "e")
	if !strings.Contains(m, ".") { // Java never has fewer than two digits, and takes the nearest
		m, e, _ = strings.Cut(strconv.FormatFloat(v, 'e', 1, bits), "e")
	}
	n, _ := strconv.Atoi(e)
	return m + "E" + strconv.Itoa(n)
}

// charset converts between Java strings and bytes. ok is false for a charset this
// library does not have.
func encodeCharset(name, s string) ([]byte, bool) {
	limit := rune(0)
	switch strings.ToUpper(name) {
	case "UTF-8", "UTF8":
		return []byte(strings.ToValidUTF8(s, "?")), true
	case "US-ASCII", "ASCII":
		limit = 0x7f
	case "ISO-8859-1", "ISO8859-1", "ISO8859_1", "LATIN1":
		limit = 0xff
	case "UTF-16", "UTF-16BE", "UTF-16LE":
		var b []byte
		if strings.EqualFold(name, "UTF-16") && s != "" {
			b = []byte{0xfe, 0xff}
		}
		for _, u := range utf16.Encode([]rune(s)) {
			if strings.EqualFold(name, "UTF-16LE") {
				b = append(b, byte(u), byte(u>>8))
			} else {
				b = append(b, byte(u>>8), byte(u))
			}
		}
		return b, true
	default:
		return nil, false
	}
	b := make([]byte, 0, len(s))
	for _, u := range utf16.Encode([]rune(s)) { // one "?" for each unit, unlike on a PC
		if rune(u) > limit {
			u = '?'
		}
		b = append(b, byte(u))
	}
	return b, true
}

func decodeCharset(name string, b []byte, modern bool) (string, bool) {
	limit := byte(0xff)
	switch strings.ToUpper(name) {
	case "UTF-8", "UTF8":
		return decodeUTF8(b, modern), true
	case "US-ASCII", "ASCII":
		limit = 0x7f
	case "ISO-8859-1", "ISO8859-1", "ISO8859_1", "LATIN1":
	case "UTF-16", "UTF-16BE", "UTF-16LE":
		little := strings.EqualFold(name, "UTF-16LE")
		if strings.EqualFold(name, "UTF-16") && len(b) >= 2 && (b[0] == 0xff && b[1] == 0xfe || b[0] == 0xfe && b[1] == 0xff) {
			little = b[0] == 0xff
			b = b[2:]
		}
		u := make([]uint16, len(b)/2)
		for i := range u {
			if u[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1]); little {
				u[i] = u[i]<<8 | u[i]>>8
			}
		}
		return string(utf16.Decode(u)), true
	default:
		return "", false
	}
	r := make([]rune, len(b))
	for i, x := range b {
		if r[i] = rune(x); x > limit {
			r[i] = utf8.RuneError
		}
	}
	return string(r), true
}

// decodeUTF8 replaces malformed input as Java does: one U+FFFD for each maximal
// piece of a sequence, where Go has one for every byte.
func decodeUTF8(b []byte, modern bool) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var out strings.Builder
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		if r == utf8.RuneError && n == 1 {
			n = badPrefix(b, modern)
		}
		out.WriteRune(r)
		b = b[n:]
	}
	return out.String()
}

// badPrefix is the length of the malformed sequence b starts with.
func badPrefix(b []byte, modern bool) int {
	if !modern && len(b) >= 3 && b[0] == 0xed && b[1]&0xe0 == 0xa0 && b[2]&0xc0 == 0x80 {
		return 3 // an encoded surrogate, as on a PC; newer versions see three wrong bytes
	}
	want, lo, hi := 0, byte(0x80), byte(0xbf)
	switch c := b[0]; {
	case c >= 0xc2 && c <= 0xdf:
		want = 1
	case c >= 0xe0 && c <= 0xef:
		want = 2
		if c == 0xe0 {
			lo = 0xa0
		} else if c == 0xed {
			hi = 0x9f
		}
	case c >= 0xf0 && c <= 0xf4:
		want = 3
		if c == 0xf0 {
			lo = 0x90
		} else if c == 0xf4 {
			hi = 0x8f
		}
	}
	n := 1
	for ; n <= want && n < len(b) && b[n] >= lo && b[n] <= hi; n++ {
		lo, hi = 0x80, 0xbf
	}
	return n
}

// Charset is the payload of a java.nio.charset.Charset.
type Charset string

func (Charset) javaKind() string { return "Charset" }

func (c *call) charset(i int) string {
	o := c.obj(i)
	if o == nil {
		c.null = true
		return ""
	}
	switch v := o.Value.(type) {
	case string:
		return v
	case Charset:
		return string(v)
	}
	c.unknown = true
	return ""
}

func (c *call) newString(b []byte, charset string) any {
	if c.threw() {
		return nil
	}
	s, ok := decodeCharset(charset, b, c.vm.modern())
	if !ok {
		c.vm.Throw("java/io/UnsupportedEncodingException", charset)
		return nil
	}
	return c.vm.str(s)
}

func (c *call) getBytes(charset string) any {
	if c.threw() {
		return nil
	}
	b, ok := encodeCharset(charset, c.recv.Value.(string))
	if !ok {
		c.vm.Throw("java/io/UnsupportedEncodingException", charset)
		return nil
	}
	return c.vm.byteArray(b)
}

func (c *call) chars(i int) []uint16 {
	o := c.obj(i)
	if o == nil {
		c.null = true
		return nil
	}
	u, ok := o.Value.([]uint16)
	c.unknown = c.unknown || !ok
	return u
}

func units(s string) []uint16 { return utf16.Encode([]rune(s)) }

func (c *call) outOfRange(index, length int) any {
	c.vm.Throw("java/lang/StringIndexOutOfBoundsException", fmt.Sprintf("length=%d; index=%d", length, index))
	return nil
}

// sub is substring, in UTF-16 units.
func (c *call) sub(s string, from, to int) any {
	u := units(s)
	if to == -1 {
		to = len(u)
	}
	if from < 0 || to > len(u) || from > to {
		return c.outOfRange(from, len(u))
	}
	return string(utf16.Decode(u[from:to]))
}

// unitIndex converts a byte index into s to one in UTF-16 units.
func unitIndex(s string, at int) int32 {
	if at < 0 {
		return -1
	}
	return int32(len(units(s[:at])))
}

func compareUnits(a, b string) int32 {
	x, y := units(a), units(b)
	for i := range min(len(x), len(y)) {
		if x[i] != y[i] {
			return int32(x[i]) - int32(y[i])
		}
	}
	return int32(len(x) - len(y))
}

// regex compiles a Java pattern if RE2 can express it.
func (c *call) regex(p string) *regexp.Regexp {
	re, err := regexp.Compile(p)
	if err != nil {
		c.unknown = true
		return nil
	}
	return re
}

// replacement converts Java's $1 and \$ to Go's ${1} and $$.
func replacement(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\\' && i+1 < len(s):
			i++
			if s[i] == '$' {
				b.WriteByte('$')
			}
			b.WriteByte(s[i])
		case s[i] == '$' && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9':
			i++
			b.WriteString("${" + s[i:i+1] + "}")
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func (c *call) split(limit int) any {
	s, p := c.recv.Value.(string), c.str(0)
	if c.threw() {
		return nil
	}
	re := c.regex(p)
	if re == nil {
		return nil
	}
	var parts []string
	last := 0
	for _, m := range re.FindAllStringIndex(s, -1) {
		if limit > 0 && len(parts) == limit-1 {
			break
		}
		if m[1] == 0 { // no leading empty string for a zero-width match
			continue
		}
		if m[0] == m[1] && m[0] == len(s) {
			continue
		}
		parts = append(parts, s[last:m[0]])
		last = m[1]
	}
	if last == 0 {
		return c.vm.stringArray([]string{s})
	}
	parts = append(parts, s[last:])
	if limit == 0 {
		for len(parts) > 0 && parts[len(parts)-1] == "" {
			parts = parts[:len(parts)-1]
		}
	}
	return c.vm.stringArray(parts)
}

func trimJava(s string) string { return strings.TrimFunc(s, func(r rune) bool { return r <= ' ' }) }

func init() {
	recv := func(c *call) string { return c.recv.Value.(string) }
	str := func(f func(c *call, s string) any) javaFunc { // results that are strings get boxed
		return func(c *call) any {
			r := f(c, recv(c))
			if s, ok := r.(string); ok {
				return c.vm.str(s)
			}
			return r
		}
	}
	const S = "Ljava/lang/String;"
	const CS = "Ljava/lang/CharSequence;"
	define("String", map[string]javaFunc{
		"length()I":      str(func(c *call, s string) any { return int32(len(units(s))) }),
		"isEmpty()Z":     str(func(c *call, s string) any { return s == "" }),
		"isBlank()Z":     str(func(c *call, s string) any { return strings.TrimSpace(s) == "" }),
		"intern()" + S:   func(c *call) any { return c.recv },
		"toString()" + S: func(c *call) any { return c.recv },
		"charAt(I)C": str(func(c *call, s string) any {
			u, i := units(s), c.int(0)
			if i < 0 || i >= len(u) {
				return c.outOfRange(i, len(u))
			}
			return u[i]
		}),
		"getBytes()[B":                           func(c *call) any { return c.getBytes("UTF-8") },
		"getBytes(" + S + ")[B":                  func(c *call) any { return c.getBytes(c.charset(0)) },
		"getBytes(Ljava/nio/charset/Charset;)[B": func(c *call) any { return c.getBytes(c.charset(0)) },
		"toCharArray()[C":                        str(func(c *call, s string) any { return c.vm.object("[C", units(s)) }),
		"toLowerCase()" + S:                      str(func(c *call, s string) any { return strings.ToLower(s) }),
		"toUpperCase()" + S:                      str(func(c *call, s string) any { return strings.ToUpper(s) }),
		"toLowerCase(Ljava/util/Locale;)" + S:    str(func(c *call, s string) any { return strings.ToLower(s) }),
		"toUpperCase(Ljava/util/Locale;)" + S:    str(func(c *call, s string) any { return strings.ToUpper(s) }),
		"trim()" + S:                             str(func(c *call, s string) any { return trimJava(s) }),
		"concat(" + S + ")" + S:                  str(func(c *call, s string) any { return s + c.str(0) }),
		"substring(I)" + S:                       str(func(c *call, s string) any { return c.sub(s, c.int(0), -1) }),
		"substring(II)" + S: str(func(c *call, s string) any {
			from, to, n := c.int(0), c.int(1), len(units(s))
			if c.vm.modern() && (from < 0 || from > to || to > n) {
				c.vm.Throw("java/lang/StringIndexOutOfBoundsException", fmt.Sprintf("begin %d, end %d, length %d", from, to, n))
				return nil
			}
			return c.sub(s, from, max(to, -2))
		}),
		"startsWith(" + S + ")Z":  str(func(c *call, s string) any { return strings.HasPrefix(s, c.str(0)) }),
		"endsWith(" + S + ")Z":    str(func(c *call, s string) any { return strings.HasSuffix(s, c.str(0)) }),
		"contains(" + CS + ")Z":   str(func(c *call, s string) any { return strings.Contains(s, c.str(0)) }),
		"indexOf(" + S + ")I":     str(func(c *call, s string) any { return unitIndex(s, strings.Index(s, c.str(0))) }),
		"lastIndexOf(" + S + ")I": str(func(c *call, s string) any { return unitIndex(s, strings.LastIndex(s, c.str(0))) }),
		"indexOf(I)I":             str(func(c *call, s string) any { return unitIndex(s, strings.IndexRune(s, rune(c.int(0)))) }),
		"lastIndexOf(I)I":         str(func(c *call, s string) any { return unitIndex(s, strings.LastIndex(s, string(rune(c.int(0))))) }),
		"compareTo(" + S + ")I":   str(func(c *call, s string) any { return compareUnits(s, c.str(0)) }),
		"compareToIgnoreCase(" + S + ")I": str(func(c *call, s string) any {
			return compareUnits(strings.ToLower(strings.ToUpper(s)), strings.ToLower(strings.ToUpper(c.str(0))))
		}),
		"equalsIgnoreCase(" + S + ")Z": str(func(c *call, s string) any {
			return c.obj(0) != nil && strings.EqualFold(s, c.str(0))
		}),
		"contentEquals(" + CS + ")Z":   str(func(c *call, s string) any { return s == c.str(0) }),
		"replace(" + CS + CS + ")" + S: str(func(c *call, s string) any { return strings.ReplaceAll(s, c.str(0), c.str(1)) }),
		"replace(CC)" + S: str(func(c *call, s string) any {
			u := units(s)
			for i := range u {
				if u[i] == uint16(c.int(0)) {
					u[i] = uint16(c.int(1))
				}
			}
			return string(utf16.Decode(u))
		}),
		"replaceAll(" + S + S + ")" + S: str(func(c *call, s string) any {
			p, r := c.str(0), c.str(1)
			if c.threw() {
				return nil
			}
			if re := c.regex(p); re != nil {
				return re.ReplaceAllString(s, replacement(r))
			}
			return nil
		}),
		"matches(" + S + ")Z": str(func(c *call, s string) any {
			if p := c.str(0); !c.threw() {
				if re := c.regex("^(?:" + p + ")$"); re != nil {
					return re.MatchString(s)
				}
			}
			return nil
		}),
		"split(" + S + ")[" + S:  func(c *call) any { return c.split(0) },
		"split(" + S + "I)[" + S: func(c *call) any { return c.split(c.int(1)) },
	})

	defineStatic("java/lang/String", map[string]javaFunc{
		"<init>()V":                               func(c *call) any { return c.vm.str("") },
		"<init>(" + S + ")V":                      func(c *call) any { return c.vm.str(c.str(0)) },
		"<init>([B)V":                             func(c *call) any { return c.newString(c.bytes(0), "UTF-8") },
		"<init>([B" + S + ")V":                    func(c *call) any { return c.newString(c.bytes(0), c.charset(1)) },
		"<init>([BLjava/nio/charset/Charset;)V":   func(c *call) any { return c.newString(c.bytes(0), c.charset(1)) },
		"<init>([BII)V":                           func(c *call) any { return c.newString(c.region(0), "UTF-8") },
		"<init>([BII" + S + ")V":                  func(c *call) any { return c.newString(c.region(0), c.charset(3)) },
		"<init>([BIILjava/nio/charset/Charset;)V": func(c *call) any { return c.newString(c.region(0), c.charset(3)) },
		"<init>([C)V":                             func(c *call) any { return c.vm.str(string(utf16.Decode(c.chars(0)))) },
		"valueOf([C)" + S:                         func(c *call) any { return c.vm.str(string(utf16.Decode(c.chars(0)))) },
		"valueOf(Ljava/lang/Object;)" + S:         func(c *call) any { return c.vm.str(c.vm.text(c.obj(0))) },
	})

	// valueOf, append and friends for every primitive.
	prim := map[string]func(c *call, i int) any{
		"I": func(c *call, i int) any { return c.args.GetIntArg(i) },
		"J": func(c *call, i int) any { return c.args.GetLongArg(i) },
		"Z": func(c *call, i int) any { return c.args.GetBooleanArg(i) },
		"C": func(c *call, i int) any { return uint16(c.args.GetIntArg(i)) },
		"S": func(c *call, i int) any { return int16(c.args.GetIntArg(i)) },
		"B": func(c *call, i int) any { return int8(c.args.GetIntArg(i)) },
		"F": func(c *call, i int) any { return c.args.GetFloatArg(i) },
		"D": func(c *call, i int) any { return c.args.GetDoubleArg(i) },
	}
	boxText := func(vm *VM, v any) string { return vm.text(&Object{Value: v}) }
	wrappers := map[string]string{"I": "Integer", "J": "Long", "Z": "Boolean", "C": "Character", "S": "Short", "B": "Byte", "F": "Float", "D": "Double"}
	for p, get := range prim {
		cls := "java/lang/" + wrappers[p]
		box := func(c *call) any { return c.vm.object(cls, get(c, 0)) }
		defineStatic(cls, map[string]javaFunc{
			"<init>(" + p + ")V":              box,
			"valueOf(" + p + ")L" + cls + ";": box,
			"toString(" + p + ")" + S:         func(c *call) any { return c.vm.str(boxText(c.vm, get(c, 0))) },
			"hashCode(" + p + ")I":            func(c *call) any { return c.vm.hash(&Object{Value: get(c, 0)}) },
		})
		if p != "S" && p != "B" {
			statics["java/lang/String->valueOf("+p+")"+S] = func(c *call) any { return c.vm.str(boxText(c.vm, get(c, 0))) }
			for _, b := range []string{"StringBuilder", "StringBuffer"} {
				methods["Text.append("+p+")Ljava/lang/"+b+";"] = func(c *call) any {
					c.recv.Value.(*Text).s += boxText(c.vm, get(c, 0))
					return c.recv
				}
			}
		}
	}

	number := func(o *Object) (i int64, f float64, ok bool) {
		switch v := o.Value.(type) {
		case int8:
			return int64(v), float64(v), true
		case int16:
			return int64(v), float64(v), true
		case int32:
			return int64(v), float64(v), true
		case int64:
			return v, float64(v), true
		case float32:
			return truncate(float64(v)), float64(v), true
		case float64:
			return truncate(v), v, true
		}
		return 0, 0, false
	}
	num := func(f func(o *Object, i int64, d float64) any) javaFunc {
		return func(c *call) any {
			i, d, ok := number(c.recv)
			c.unknown = !ok
			return f(c.recv, i, d)
		}
	}
	clampInt := func(o *Object, i int64, d float64) int32 { // a double converts to int directly, saturating
		if _, isInt := o.Value.(int64); isInt || d == float64(int32(i)) {
			return int32(i)
		}
		return int32(max(math.MinInt32, min(math.MaxInt32, i)))
	}
	define("Box", map[string]javaFunc{
		"intValue()I":    num(func(o *Object, i int64, d float64) any { return clampInt(o, i, d) }),
		"longValue()J":   num(func(_ *Object, i int64, _ float64) any { return i }),
		"shortValue()S":  num(func(o *Object, i int64, d float64) any { return int16(clampInt(o, i, d)) }),
		"byteValue()B":   num(func(o *Object, i int64, d float64) any { return int8(clampInt(o, i, d)) }),
		"floatValue()F":  num(func(_ *Object, _ int64, d float64) any { return float32(d) }),
		"doubleValue()D": num(func(_ *Object, _ int64, d float64) any { return d }),
		"booleanValue()Z": func(c *call) any {
			v, ok := c.recv.Value.(bool)
			c.unknown = !ok
			return v
		},
		"charValue()C": func(c *call) any {
			v, ok := c.recv.Value.(uint16)
			c.unknown = !ok
			return v
		},
	})
	parse := func(bits int, conv func(int64) any, withRadix bool) javaFunc {
		return func(c *call) any {
			o, radix := c.obj(0), 10
			if withRadix {
				radix = c.int(1)
			}
			s := "null"
			if o != nil {
				s = c.str(0)
			}
			var why string
			v, err := int64(0), error(nil)
			if radix >= 2 && radix <= 36 { // 0 is something else in Go
				v, err = strconv.ParseInt(s, radix, bits)
			}
			old := c.vm.host.API < 24 // Android had its own classes until then
			switch {
			case old && (radix < 2 || radix > 36):
				why = fmt.Sprintf("Invalid radix: %d", radix)
			case radix < 2:
				why = fmt.Sprintf("radix %d less than Character.MIN_RADIX", radix)
			case radix > 36:
				why = fmt.Sprintf("radix %d greater than Character.MAX_RADIX", radix)
			case o == nil && !old:
				why = "s == null"
			case err == nil && !strings.Contains(s, "_"):
				return conv(v)
			case old:
				why = map[int]string{32: "Invalid int: ", 64: "Invalid long: "}[bits] + `"` + s + `"`
			default:
				why = c.vm.badNumber(s, radix)
			}
			c.vm.Throw("java/lang/NumberFormatException", why)
			return nil
		}
	}
	toInt, toLong := func(v int64) any { return int32(v) }, func(v int64) any { return v }
	radix := func(f func(c *call) string) javaFunc { return func(c *call) any { return c.vm.str(f(c)) } }
	defineStatic("java/lang/Integer", map[string]javaFunc{
		"parseInt(" + S + ")I":  parse(32, toInt, false),
		"parseInt(" + S + "I)I": parse(32, toInt, true),
		"valueOf(" + S + ")Ljava/lang/Integer;": func(c *call) any {
			if v, ok := parse(32, toInt, false)(c).(int32); ok {
				return c.vm.object("java/lang/Integer", v)
			}
			return nil
		},
		"toHexString(I)" + S:    radix(func(c *call) string { return strconv.FormatUint(uint64(uint32(c.int(0))), 16) }),
		"toBinaryString(I)" + S: radix(func(c *call) string { return strconv.FormatUint(uint64(uint32(c.int(0))), 2) }),
		"toString(II)" + S:      radix(func(c *call) string { return strconv.FormatInt(int64(c.int(0)), c.radix(1)) }),
	})
	defineStatic("java/lang/Long", map[string]javaFunc{
		"parseLong(" + S + ")J":  parse(64, toLong, false),
		"parseLong(" + S + "I)J": parse(64, toLong, true),
		"valueOf(" + S + ")Ljava/lang/Long;": func(c *call) any {
			if v, ok := parse(64, toLong, false)(c).(int64); ok {
				return c.vm.object("java/lang/Long", v)
			}
			return nil
		},
		"toHexString(J)" + S: radix(func(c *call) string { return strconv.FormatUint(uint64(c.args.GetLongArg(0)), 16) }),
		"toString(JI)" + S:   radix(func(c *call) string { return strconv.FormatInt(c.args.GetLongArg(0), c.radix(1)) }),
	})
	defineStatic("java/lang/Boolean", map[string]javaFunc{
		"parseBoolean(" + S + ")Z": func(c *call) any { return c.obj(0) != nil && strings.EqualFold(c.str(0), "true") },
	})

	for _, b := range []string{"StringBuilder", "StringBuffer"} {
		cls := "java/lang/" + b
		self := ")L" + cls + ";"
		text := func(f func(c *call, t *Text)) javaFunc {
			return func(c *call) any {
				if f(c, c.recv.Value.(*Text)); c.vm.reply.Thrown != nil {
					return nil
				}
				return c.recv
			}
		}
		orNull := func(c *call, i int) string { return c.vm.text(c.obj(i)) }
		defineStatic(cls, map[string]javaFunc{
			"<init>()V":           func(*call) any { return &Text{} },
			"<init>(I)V":          func(*call) any { return &Text{} },
			"<init>(" + S + ")V":  func(c *call) any { return &Text{c.str(0)} },
			"<init>(" + CS + ")V": func(c *call) any { return &Text{c.str(0)} },
		})
		define("Text", map[string]javaFunc{
			"append(" + S + self:                     text(func(c *call, t *Text) { t.s += orNull(c, 0) }),
			"append(" + CS + self:                    text(func(c *call, t *Text) { t.s += orNull(c, 0) }),
			"append(Ljava/lang/Object;" + self:       text(func(c *call, t *Text) { t.s += orNull(c, 0) }),
			"append(Ljava/lang/StringBuffer;" + self: text(func(c *call, t *Text) { t.s += orNull(c, 0) }),
			"append([C" + self:                       text(func(c *call, t *Text) { t.s += string(utf16.Decode(c.chars(0))) }),
			"append(" + CS + "II" + self: text(func(c *call, t *Text) {
				if s, ok := c.sub(orNull(c, 0), c.int(1), c.int(2)).(string); ok {
					t.s += s
				}
			}),
			"insert(I" + S + self: text(func(c *call, t *Text) {
				u, i := units(t.s), c.int(0)
				if i < 0 || i > len(u) {
					c.outOfRange(i, len(u))
					return
				}
				t.s = string(utf16.Decode(slices.Insert(u, i, units(orNull(c, 1))...)))
			}),
			"deleteCharAt(I" + self: text(func(c *call, t *Text) {
				u, i := units(t.s), c.int(0)
				if i < 0 || i >= len(u) {
					c.outOfRange(i, len(u))
					return
				}
				t.s = string(utf16.Decode(slices.Delete(u, i, i+1)))
			}),
			"reverse(" + self: text(func(_ *call, t *Text) {
				r := []rune(t.s)
				slices.Reverse(r)
				t.s = string(r)
			}),
		})
	}
	define("Text", map[string]javaFunc{
		"length()I": func(c *call) any { return int32(len(units(c.recv.Value.(*Text).s))) },
		"setLength(I)V": func(c *call) any {
			t, n := c.recv.Value.(*Text), c.int(0)
			if n < 0 {
				return c.outOfRange(n, len(units(t.s)))
			}
			t.s = string(utf16.Decode(append(units(t.s), make([]uint16, n)...)[:n]))
			return nil
		},
		"charAt(I)C": func(c *call) any {
			u, i := units(c.recv.Value.(*Text).s), c.int(0)
			if i < 0 || i >= len(u) {
				return c.outOfRange(i, len(u))
			}
			return u[i]
		},
	})

	defineStatic("java/nio/charset/Charset", map[string]javaFunc{
		"forName(" + S + ")Ljava/nio/charset/Charset;": func(c *call) any {
			name := c.str(0)
			if _, ok := encodeCharset(name, ""); !ok {
				c.unknown = true
			}
			return c.vm.object("java/nio/charset/Charset", Charset(strings.ToUpper(name)))
		},
		"defaultCharset()Ljava/nio/charset/Charset;": func(c *call) any {
			return c.vm.object("java/nio/charset/Charset", Charset("UTF-8"))
		},
	})
	name := func(c *call) any { return c.vm.str(string(c.recv.Value.(Charset))) }
	define("Charset", map[string]javaFunc{"name()" + S: name, "toString()" + S: name, "displayName()" + S: name})
	defineStatic("android/text/TextUtils", map[string]javaFunc{
		"isEmpty(" + CS + ")Z": func(c *call) any { return c.obj(0) == nil || c.str(0) == "" },
	})
}

// radix is a base argument; Java takes one out of range for 10.
func (c *call) radix(i int) int {
	if r := c.int(i); r >= 2 && r <= 36 {
		return r
	}
	return 10
}

// truncate converts as Java's (long) does: NaN is 0, and the rest saturates.
func truncate(v float64) int64 {
	switch {
	case v != v:
		return 0
	case v >= math.MaxInt64:
		return math.MaxInt64
	case v <= math.MinInt64:
		return math.MinInt64
	}
	return int64(v)
}
