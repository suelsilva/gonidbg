package dvm

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Text is the payload of a StringBuilder or StringBuffer.
type Text struct {
	s    string
	room int // capacity, once it was asked for or set
}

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
	if canon, ok := charsetName(name); ok {
		name = canon
	}
	switch name {
	case "UTF-8":
		if !utf8.ValidString(s) { // half a pair, one "?" for each
			var b []byte
			for i := 0; i < len(s); {
				r, n := nextRune(s[i:])
				if r&^0x7ff == 0xd800 {
					r = '?'
				}
				b = utf8.AppendRune(b, r)
				i += n
			}
			return b, true
		}
		return []byte(s), true
	case "US-ASCII":
		limit = 0x7f
	case "ISO-8859-1":
		limit = 0xff
	case "UTF-16", "UTF-16BE", "UTF-16LE":
		var b []byte
		if name == "UTF-16" && s != "" {
			b = []byte{0xfe, 0xff}
		}
		v := units(s)
		for i, u := range v {
			if isHighSurrogate(u) && !(i+1 < len(v) && isLowSurrogate(v[i+1])) || isLowSurrogate(u) && !(i > 0 && isHighSurrogate(v[i-1])) {
				u = 0xfffd
			}
			if name == "UTF-16LE" {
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
	for _, u := range units(s) { // one "?" for each unit, unlike on a PC
		if rune(u) > limit {
			u = '?'
		}
		b = append(b, byte(u))
	}
	return b, true
}

func decodeCharset(name string, b []byte, modern bool) (string, bool) {
	limit := byte(0xff)
	if canon, ok := charsetName(name); ok {
		name = canon
	}
	switch name {
	case "UTF-8":
		return decodeUTF8(b, modern), true
	case "US-ASCII":
		limit = 0x7f
	case "ISO-8859-1":
	case "UTF-16", "UTF-16BE", "UTF-16LE":
		little := name == "UTF-16LE"
		if name == "UTF-16" && len(b) >= 2 && (b[0] == 0xff && b[1] == 0xfe || b[0] == 0xfe && b[1] == 0xff) {
			little = b[0] == 0xff
			b = b[2:]
		}
		u := make([]uint16, len(b)/2)
		for i := range u {
			if u[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1]); little {
				u[i] = u[i]<<8 | u[i]>>8
			}
		}
		out := string(utf16.Decode(u))
		if len(b)%2 != 0 {
			out += "\ufffd"
		}
		return out, true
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

// otherCharsets are some that a device has and this library has not.
var otherCharsets = map[string]bool{"GBK": true, "GB2312": true, "GB18030": true, "BIG5": true, "SHIFT_JIS": true, "EUC-JP": true, "EUC-KR": true, "ISO-2022-JP": true,
	"UTF-32": true, "UTF-32BE": true, "UTF-32LE": true, "UTF-7": true, "KOI8-R": true, "WINDOWS-1250": true, "WINDOWS-1251": true, "WINDOWS-1252": true, "ISO-8859-2": true, "ISO-8859-15": true}

// Charset is the payload of a java.nio.charset.Charset.
type Charset string

func (Charset) singleton()             {}
func (Charset) javaKind() string       { return "Charset" }
func (s Charset) javaText(*VM) string  { return string(s) }
func (s Charset) javaHash(*VM) int32   { return HashString(string(s)) }
func (s Charset) javaEqual(o any) bool { return s == o }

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

// stringRegion is region for the constructors of String.
func (c *call) stringRegion() []byte {
	b, off, n := c.bytes(0), c.int(1), c.int(2)
	if c.args.Len() > 3 { // the charset is looked up first
		if _, ok := encodeCharset(c.charset(3), ""); !ok && !c.threw() {
			return nil
		}
	}
	if c.threw() {
		return nil
	}
	if off < 0 || n < 0 || off > len(b)-n {
		if c.vm.modern() {
			c.throwf("java/lang/StringIndexOutOfBoundsException", "offset %d, count %d, length %d", off, n, len(b))
		} else {
			c.throwf("java/lang/StringIndexOutOfBoundsException", "length=%d; regionStart=%d; regionLength=%d", len(b), off, n)
		}
		return nil
	}
	return b[off : off+n]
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
	return JavaString(u[from:to])
}

// unitIndex converts a byte index into s to one in UTF-16 units.
func unitIndex(s string, at int) int32 {
	if at < 0 {
		return -1
	}
	return int32(unitLen(s[:at]))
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
		"isEmpty()Z":     str(func(c *call, s string) any { return s == "" }),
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
		"toLowerCase()" + S:                      str(func(c *call, s string) any { return lowerString(s) }),
		"toUpperCase()" + S:                      str(func(c *call, s string) any { return upperString(s) }),
		"toLowerCase(Ljava/util/Locale;)" + S:    str(func(c *call, s string) any { return lowerString(s) }),
		"toUpperCase(Ljava/util/Locale;)" + S:    str(func(c *call, s string) any { return upperString(s) }),
		"trim()" + S:                             str(func(c *call, s string) any { return trimJava(s) }),
		"concat(" + S + ")" + S:                  str(func(c *call, s string) any { return s + c.str(0) }),
		"substring(I)" + S:                       str(func(c *call, s string) any { return c.sub(s, c.int(0), -1) }),
		"startsWith(" + S + ")Z":                 str(func(c *call, s string) any { return strings.HasPrefix(s, c.str(0)) }),
		"endsWith(" + S + ")Z":                   str(func(c *call, s string) any { return strings.HasSuffix(s, c.str(0)) }),
		"contains(" + CS + ")Z":                  str(func(c *call, s string) any { return strings.Contains(s, c.str(0)) }),
		"compareTo(" + S + ")I":                  str(func(c *call, s string) any { return compareUnits(s, c.str(0)) }),
		"contentEquals(" + CS + ")Z":             str(func(c *call, s string) any { return s == c.str(0) }),
		"replace(" + CS + CS + ")" + S:           str(func(c *call, s string) any { return strings.ReplaceAll(s, c.str(0), c.str(1)) }),
		"replace(CC)" + S: str(func(c *call, s string) any {
			u := units(s)
			for i := range u {
				if u[i] == uint16(c.int(0)) {
					u[i] = uint16(c.int(1))
				}
			}
			return JavaString(u)
		}),
	})

	defineStatic("java/lang/String", map[string]javaFunc{
		"<init>()V":                               func(c *call) any { return c.vm.str("") },
		"<init>(" + S + ")V":                      func(c *call) any { return c.vm.str(c.str(0)) },
		"<init>([B)V":                             func(c *call) any { return c.newString(c.bytes(0), "UTF-8") },
		"<init>([B" + S + ")V":                    func(c *call) any { return c.newString(c.bytes(0), c.charset(1)) },
		"<init>([BLjava/nio/charset/Charset;)V":   func(c *call) any { return c.newString(c.bytes(0), c.charset(1)) },
		"<init>([BII)V":                           func(c *call) any { return c.newString(c.stringRegion(), "UTF-8") },
		"<init>([BII" + S + ")V":                  func(c *call) any { return c.newString(c.stringRegion(), c.charset(3)) },
		"<init>([BIILjava/nio/charset/Charset;)V": func(c *call) any { return c.newString(c.stringRegion(), c.charset(3)) },
		"<init>([C)V":                             func(c *call) any { return c.vm.str(JavaString(c.chars(0))) },
		"valueOf([C)" + S:                         func(c *call) any { return c.vm.str(JavaString(c.chars(0))) },
		"valueOf(Ljava/lang/Object;)" + S:         func(c *call) any { return c.vm.str(c.vm.text(c.obj(0))) },
	})

	// valueOf, append and friends for every primitive.
	for p, get := range primitives {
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
					c.recv.Value.(*Text).add(boxText(c.vm, get(c, 0)))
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
			if !ok {
				return nil
			}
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
			"<init>()V": func(*call) any { return &Text{room: 16} },
			"<init>(I)V": func(c *call) any {
				if n := c.int(0); n < 0 {
					return c.throwf("java/lang/NegativeArraySizeException", "%d", n)
				}
				return &Text{room: c.int(0)}
			},
			"<init>(" + S + ")V":  func(c *call) any { return &Text{c.str(0), unitLen(c.str(0)) + 16} },
			"<init>(" + CS + ")V": func(c *call) any { return &Text{c.str(0), unitLen(c.str(0)) + 16} },
		})
		define("Text", map[string]javaFunc{
			"append(" + S + self:                     text(func(c *call, t *Text) { t.add(orNull(c, 0)) }),
			"append(" + CS + self:                    text(func(c *call, t *Text) { t.add(orNull(c, 0)) }),
			"append(Ljava/lang/Object;" + self:       text(func(c *call, t *Text) { t.add(orNull(c, 0)) }),
			"append(Ljava/lang/StringBuffer;" + self: text(func(c *call, t *Text) { t.add(orNull(c, 0)) }),
			"append([C" + self:                       text(func(c *call, t *Text) { t.add(JavaString(c.chars(0))) }),
		})
	}
	statics["java/lang/Boolean->parseBoolean("+S+")Z"] = func(c *call) any { return c.obj(0) != nil && strings.EqualFold(c.str(0), "true") }
	const CH = "Ljava/nio/charset/Charset;"
	lookup := func(c *call, name string) (Charset, bool) {
		cs, ok := charsetName(name)
		return Charset(cs), ok
	}
	charsetOf := func(c *call, i int) Charset {
		if c.obj(i) == nil {
			c.null = true
			return ""
		}
		cs, ok := c.obj(i).Value.(Charset)
		c.unknown = c.unknown || !ok
		return cs
	}
	badName := func(name string) bool {
		if name == "" {
			return true
		}
		for i := range len(name) {
			if x := name[i]; !isAlnum(x) && (i == 0 || strings.IndexByte("-+:_.", x) < 0) {
				return true
			}
		}
		return false
	}
	charset := func(c *call, cs Charset) any {
		return c.vm.constant("Charset."+string(cs), "java/nio/charset/Charset", cs)
	}
	forName := func(c *call) any {
		if c.obj(0) == nil {
			return c.throwf(exIllegal, "Null charset name")
		}
		name := c.str(0)
		if cs, ok := lookup(c, name); ok {
			return charset(c, cs)
		}
		if c.args.Len() > 1 {
			return c.obj(1)
		}
		if badName(name) {
			return c.throwf("java/nio/charset/IllegalCharsetNameException", "%s", name)
		}
		if otherCharsets[strings.ToUpper(name)] {
			c.unknown = true
			return nil
		}
		return c.throwf("java/nio/charset/UnsupportedCharsetException", "%s", name)
	}
	defineStatic("java/nio/charset/Charset", map[string]javaFunc{
		"forName(" + S + ")" + CH:      forName,
		"forName(" + S + CH + ")" + CH: forName,
		"defaultCharset()" + CH:        func(c *call) any { return charset(c, "UTF-8") },
		"isSupported(" + S + ")Z": func(c *call) any {
			if c.obj(0) == nil {
				return c.throwf(exIllegal, "Null charset name")
			}
			name := c.str(0)
			if _, ok := lookup(c, name); ok || otherCharsets[strings.ToUpper(name)] {
				return true
			}
			if badName(name) {
				return c.throwf("java/nio/charset/IllegalCharsetNameException", "%s", name)
			}
			return false
		},
	})
	name := func(c *call) any { return c.vm.str(string(c.recv.Value.(Charset))) }
	define("Charset", map[string]javaFunc{"name()" + S: name, "displayName()" + S: name, "displayName(Ljava/util/Locale;)" + S: name,
		"isRegistered()Z": func(*call) any { return true },
		"canEncode()Z":    func(*call) any { return true },
		"compareTo(" + CH + ")I": func(c *call) any {
			return compareFold(string(c.recv.Value.(Charset)), string(charsetOf(c, 0)))
		},
		"contains(" + CH + ")Z": func(c *call) any {
			a, b := c.recv.Value.(Charset), charsetOf(c, 0)
			return strings.HasPrefix(string(a), "UTF") || b == "US-ASCII" || a == b
		},
		"encode(" + S + ")Ljava/nio/ByteBuffer;": func(c *call) any {
			b, _ := encodeCharset(string(c.recv.Value.(Charset)), c.str(0))
			return c.vm.nioObject(&nioBuffer{elem: "B", array: c.vm.byteArray(b), limit: len(b), cap: len(b), mark: -1})
		},
		"encode(Ljava/nio/CharBuffer;)Ljava/nio/ByteBuffer;": func(c *call) any {
			d := c.nio(0)
			if c.threw() {
				return nil
			}
			b, _ := encodeCharset(string(c.recv.Value.(Charset)), d.javaText(c.vm, nil))
			d.pos = d.limit
			return c.vm.nioObject(&nioBuffer{elem: "B", array: c.vm.byteArray(b), limit: len(b), cap: len(b), mark: -1})
		},
		"decode(Ljava/nio/ByteBuffer;)Ljava/nio/CharBuffer;": func(c *call) any {
			b := c.takeBuffer(0)
			if c.threw() {
				return nil
			}
			s, _ := decodeCharset(string(c.recv.Value.(Charset)), b, c.vm.modern())
			u := units(s)
			return c.vm.nioObject(&nioBuffer{elem: "C", array: c.vm.object("[C", u), limit: len(u), cap: len(u), mark: -1})
		},
	})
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
