package dvm

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// What String, StringBuilder and Objects have besides the common part (java_text.go).

// indexUnits is String.indexOf(String, int).
func indexUnits(u, v []uint16, from int) int {
	from = max(from, 0)
	if from > len(u) {
		from = len(u)
	}
	for ; from+len(v) <= len(u); from++ {
		if slices.Equal(u[from:from+len(v)], v) {
			return from
		}
	}
	return -1
}

func lastIndexUnits(u, v []uint16, from int) int {
	for from = min(from, len(u)-len(v)); from >= 0; from-- {
		if slices.Equal(u[from:from+len(v)], v) {
			return from
		}
	}
	return -1
}

func equalFold(a, b string) bool {
	if a == b {
		return true
	}
	x, y := units(a), units(b)
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if foldUnit(x[i]) != foldUnit(y[i]) {
			return false
		}
	}
	return true
}

func foldUnit(u uint16) uint16 { return uint16(toLower(toUpper(rune(u)))) }

func stripLeft(s string) string  { return strings.TrimLeftFunc(s, isJavaSpace) }
func stripRight(s string) string { return strings.TrimRightFunc(s, isJavaSpace) }

func isJavaSpace(r rune) bool { return charOf(r).is(charWhitespace) }

// javaLines is String.lines.
func javaLines(s string) []string {
	var out []string
	for s != "" {
		i := strings.IndexAny(s, "\r\n")
		if i < 0 {
			return append(out, s)
		}
		out = append(out, s[:i])
		if s[i] == '\r' && i+1 < len(s) && s[i+1] == '\n' {
			i++
		}
		s = s[i+1:]
	}
	return out
}

func leadingSpaces(s string) int { return unitLen(s) - unitLen(stripLeft(s)) }

func dropUnits(s string, n int) string { return JavaString(units(s)[min(n, unitLen(s)):]) }

func stripIndent(s string) string {
	if s == "" {
		return ""
	}
	lines := javaLines(s)
	last := s[len(s)-1]
	optOut := last == '\n' || last == '\r'
	n := 1 << 30
	for i, l := range lines {
		if stripLeft(l) != "" || i == len(lines)-1 {
			n = min(n, leadingSpaces(l))
		}
	}
	if optOut {
		n = 0
	}
	for i, l := range lines {
		if stripLeft(l) == "" {
			lines[i] = ""
		} else {
			lines[i] = stripRight(dropUnits(l, n))
		}
	}
	out := strings.Join(lines, "\n")
	if optOut {
		out += "\n"
	}
	return out
}

// builderBounds is AbstractStringBuilder's check of a range; the end is cut to size first
// where the method does so.
func (c *call) bounds(from, to, n int) bool {
	if from < 0 || from > to || to > n {
		c.throwf("java/lang/StringIndexOutOfBoundsException", "start %d, end %d, length %d", from, to, n)
		return false
	}
	return true
}

func init() {
	const (
		S  = "Ljava/lang/String;"
		CS = "Ljava/lang/CharSequence;"
		O  = "Ljava/lang/Object;"
		L  = "Ljava/util/Locale;"
	)
	recv := func(c *call) string { return c.recv.Value.(string) }
	u := func(c *call) []uint16 { s, _ := textOf(c.recv); return units(s) }
	badIndex := func(c *call, i, n int) any {
		if c.vm.modern() {
			return c.throwf("java/lang/StringIndexOutOfBoundsException", "index %d, length %d", i, n)
		}
		return c.outOfRange(i, n)
	}
	str := func(f func(s string) string) javaFunc { return func(c *call) any { return c.vm.str(f(recv(c))) } }
	sub := func(c *call) any {
		v, from, to := u(c), c.int(0), c.int(1)
		if from < 0 || from > to || to > len(v) {
			if _, builder := c.recv.Value.(*Text); builder {
				return c.throwf("java/lang/StringIndexOutOfBoundsException", "start %d, end %d, length %d", from, to, len(v))
			} else if c.vm.modern() {
				return c.throwf("java/lang/StringIndexOutOfBoundsException", "begin %d, end %d, length %d", from, to, len(v))
			}
			return c.outOfRange(from, len(v))
		}
		return c.vm.str(JavaString(v[from:to]))
	}
	getChars := func(c *call) any {
		v, from, to, dst, at := u(c), c.int(0), c.int(1), c.chars(2), c.int(3)
		if c.threw() {
			return nil
		}
		if from < 0 || from > to || to > len(v) {
			return c.throwf("java/lang/StringIndexOutOfBoundsException", "begin %d, end %d, length %d", from, to, len(v))
		}
		if at < 0 || at+to-from > len(dst) {
			return c.throwf("java/lang/ArrayIndexOutOfBoundsException", "offset %d, count %d, length %d", at, to-from, len(dst))
		}
		copy(dst[at:], v[from:to])
		return nil
	}
	points := map[string]javaFunc{ // the same in a String and in a builder
		"codePointAt(I)I": func(c *call) any {
			v, i := u(c), c.int(0)
			if i < 0 || i >= len(v) {
				return badIndex(c, i, len(v))
			}
			return codePointAt(v, i)
		},
		"codePointBefore(I)I": func(c *call) any {
			v, i := u(c), c.int(0)
			if i < 1 || i > len(v) {
				return badIndex(c, i, len(v))
			}
			return codePointBefore(v, i)
		},
		"codePointCount(II)I": func(c *call) any {
			v, from, to := u(c), c.int(0), c.int(1)
			if from < 0 || from > to || to > len(v) {
				return c.throwf("java/lang/IndexOutOfBoundsException", "")
			}
			return int32(codePointsIn(v[from:to]))
		},
		"offsetByCodePoints(II)I": func(c *call) any {
			v, i := u(c), c.int(0)
			to, ok := 0, false
			if i >= 0 && i <= len(v) {
				to, ok = offsetByCodePoints(v, i, c.int(1))
			}
			if !ok {
				return c.throwf("java/lang/IndexOutOfBoundsException", "")
			}
			return int32(to)
		},
		"subSequence(II)" + CS:     sub,
		"substring(II)" + S:        sub,
		"getChars(II[CI)V":         getChars,
		"indexOf(" + S + ")I":      func(c *call) any { return int32(indexUnits(u(c), units(c.str(0)), 0)) },
		"indexOf(" + S + "I)I":     func(c *call) any { return int32(indexUnits(u(c), units(c.str(0)), c.int(1))) },
		"lastIndexOf(" + S + ")I":  func(c *call) any { return int32(lastIndexUnits(u(c), units(c.str(0)), 1<<31-1)) },
		"lastIndexOf(" + S + "I)I": func(c *call) any { return int32(lastIndexUnits(u(c), units(c.str(0)), c.int(1))) },
	}
	define("String", points)
	define("Text", points)

	point := func(c *call) []uint16 { // indexOf(int)
		if r := c.int(0); r >= 0 && r <= utf8.MaxRune {
			return units(runeText(rune(r)))
		}
		return []uint16{0, 0xffff, 0, 0xffff} // nothing has it
	}
	region := func(fold bool, first int) javaFunc {
		return func(c *call) any {
			a, at, b, from, n := u(c), c.int(first), units(c.str(first+1)), c.int(first+2), c.int(first+3)
			if c.threw() || from < 0 || at < 0 || at > len(a)-n || from > len(b)-n {
				return false
			}
			if n <= 0 {
				return true
			}
			x, y := a[at:at+n], b[from:from+n]
			if fold && (first == 0 || c.args.GetBooleanArg(0)) {
				return slices.EqualFunc(x, y, func(p, q uint16) bool { return foldUnit(p) == foldUnit(q) })
			}
			return slices.Equal(x, y)
		}
	}
	format := func(c *call, l *Locale, f string, args int) any {
		if c.obj(args) == nil {
			c.null = false
		}
		var items []*Object
		if c.obj(args) != nil {
			items = c.items(args)
		}
		if c.threw() {
			return nil
		}
		s, err := c.vm.format(l, f, items)
		if err != nil {
			return c.throwf(err.class, "%s", err.Error())
		}
		return c.vm.str(s)
	}
	deviceLocale := func(c *call) *Locale { l := c.vm.locale(); return &l }
	repeat := func(c *call, s string, n int) (string, bool) {
		if n < 0 {
			c.throwf("java/lang/IllegalArgumentException", "count is negative: %d", n)
			return "", false
		}
		if c.unknown = len(s)*n > maxBigBits; c.unknown {
			return "", false
		}
		return strings.Repeat(s, n), true
	}
	define("String", map[string]javaFunc{
		"length()I":        func(c *call) any { return int32(unitLen(recv(c))) },
		"indexOf(I)I":      func(c *call) any { return int32(indexUnits(u(c), point(c), 0)) },
		"indexOf(II)I":     func(c *call) any { return int32(indexUnits(u(c), point(c), c.int(1))) },
		"lastIndexOf(I)I":  func(c *call) any { return int32(lastIndexUnits(u(c), point(c), 1<<31-1)) },
		"lastIndexOf(II)I": func(c *call) any { return int32(lastIndexUnits(u(c), point(c), c.int(1))) },
		"indexOf(III)I": func(c *call) any {
			v := u(c)
			return int32(indexUnits(v[:max(min(c.int(2), len(v)), 0)], point(c), c.int(1)))
		},
		"indexOf(" + S + "II)I": func(c *call) any {
			v, w, from, to := u(c), units(c.str(0)), c.int(1), c.int(2)
			if !c.threw() && c.bounds2(from, to, len(v)) {
				return int32(indexUnits(v[:to], w, from))
			}
			return nil
		},
		"startsWith(" + S + "I)Z": func(c *call) any {
			v, w, at := u(c), units(c.str(0)), c.int(1)
			return at >= 0 && at <= len(v)-len(w) && slices.Equal(v[at:at+len(w)], w)
		},
		"regionMatches(I" + S + "II)Z":             region(false, 0),
		"regionMatches(ZI" + S + "II)Z":            region(true, 1),
		"contentEquals(Ljava/lang/StringBuffer;)Z": func(c *call) any { return recv(c) == c.str(0) },
		"equalsIgnoreCase(" + S + ")Z":             func(c *call) any { return c.obj(0) != nil && equalFold(recv(c), c.str(0)) },
		"getBytes(II[BI)V": func(c *call) any {
			v, from, to, dst, at := u(c), c.int(0), c.int(1), c.bytes(2), c.int(3)
			if c.obj(2) == nil && (from < 0 || from > to || to > len(v)) {
				c.null = false
			}
			if c.null || c.unknown {
				return nil
			}
			if from < 0 || from > to || to > len(v) {
				return c.throwf("java/lang/StringIndexOutOfBoundsException", "begin %d, end %d, length %d", from, to, len(v))
			}
			if at < 0 || at+to-from > len(dst) {
				return c.throwf("java/lang/ArrayIndexOutOfBoundsException", "offset %d, count %d, length %d", at, to-from, len(dst))
			}
			for i, x := range v[from:to] {
				dst[at+i] = byte(x)
			}
			return nil
		},
		"strip()" + S:         str(func(s string) string { return stripLeft(stripRight(s)) }),
		"stripLeading()" + S:  str(stripLeft),
		"stripTrailing()" + S: str(stripRight),
		"stripIndent()" + S:   str(stripIndent),
		"isBlank()Z":          func(c *call) any { return stripLeft(recv(c)) == "" },
		"indent(I)" + S: func(c *call) any {
			s, n := recv(c), c.int(0)
			if s == "" {
				return c.vm.str("")
			}
			lines := javaLines(s)
			for i, l := range lines {
				if n > 0 {
					lines[i] = strings.Repeat(" ", n) + l
				} else if n < 0 {
					lines[i] = dropUnits(l, min(-n, leadingSpaces(l)))
				}
			}
			return c.vm.str(strings.Join(lines, "\n") + "\n")
		},
		"translateEscapes()" + S: func(c *call) any { return c.translateEscapes(recv(c)) },
		"repeat(I)" + S: func(c *call) any {
			if s, ok := repeat(c, recv(c), c.int(0)); ok {
				return c.vm.str(s)
			}
			return nil
		},
		"formatted([" + O + ")" + S: func(c *call) any { return format(c, deviceLocale(c), recv(c), 0) },
		"compareToIgnoreCase(" + S + ")I": func(c *call) any {
			a, b := []rune(recv(c)), []rune(c.str(0))
			for i := range min(len(a), len(b)) {
				if x, y := toLower(toUpper(a[i])), toLower(toUpper(b[i])); x != y {
					return x - y
				}
			}
			return int32(unitLen(recv(c)) - unitLen(c.str(0)))
		},
	})
	points2 := func(c *call) any {
		var out []byte
		v, ok := []int32(nil), false
		o := c.obj(0)
		if o == nil {
			c.null = true
			return nil
		}
		if v, ok = o.Value.([]int32); !ok {
			c.unknown = true
			return nil
		}
		from, n := c.int(1), c.int(2)
		if from < 0 || n < 0 || from > len(v)-n {
			return c.throwf("java/lang/StringIndexOutOfBoundsException", "offset %d, count %d, length %d", from, n, len(v))
		}
		for _, r := range v[from : from+n] {
			if r < 0 || r > utf8.MaxRune {
				return c.throwf("java/lang/IllegalArgumentException", "%d", r)
			}
			out = appendRune(out, r)
		}
		return c.vm.str(string(out))
	}
	chars := func(c *call) any {
		v, from, n := c.chars(0), c.int(1), c.int(2)
		if c.threw() {
			return nil
		}
		if from < 0 || n < 0 || from > len(v)-n {
			return c.throwf("java/lang/StringIndexOutOfBoundsException", "offset %d, count %d, length %d", from, n, len(v))
		}
		return c.vm.str(JavaString(v[from : from+n]))
	}
	join := func(c *call) any {
		sep := c.str(0)
		o := c.obj(1)
		if o == nil {
			c.null = true
			return nil
		}
		items := c.items(1)
		if c.threw() {
			return nil
		}
		parts := make([]string, len(items))
		for i, it := range items {
			parts[i] = c.vm.text(it)
		}
		return c.vm.str(strings.Join(parts, sep))
	}
	copyOf := func(c *call) any { return c.vm.str(c.str(0)) }
	defineStatic("java/lang/String", map[string]javaFunc{
		"<init>([CII)V":                            chars,
		"valueOf([CII)" + S:                        chars,
		"copyValueOf([CII)" + S:                    chars,
		"copyValueOf([C)" + S:                      func(c *call) any { return c.vm.str(JavaString(c.chars(0))) },
		"<init>([III)V":                            points2,
		"<init>(Ljava/lang/StringBuffer;)V":        copyOf,
		"<init>(Ljava/lang/StringBuilder;)V":       copyOf,
		"join(" + CS + "[" + CS + ")" + S:          join,
		"join(" + CS + "Ljava/lang/Iterable;)" + S: join,
		"format(" + S + "[" + O + ")" + S: func(c *call) any {
			f := c.str(0)
			if c.null {
				return nil
			}
			return format(c, deviceLocale(c), f, 1)
		},
		"format(" + L + S + "[" + O + ")" + S: func(c *call) any {
			f := c.str(1)
			if c.null {
				return nil
			}
			var l *Locale
			if o := c.obj(0); o != nil {
				v, ok := o.Value.(Locale)
				if c.unknown = !ok; !ok {
					return nil
				}
				l = &v
			}
			return format(c, l, f, 2)
		},
		"<init>([BI)V": func(c *call) any { // each byte with a high part
			v := make([]uint16, len(c.bytes(0)))
			for i, b := range c.bytes(0) {
				v[i] = uint16(c.int(1))<<8 | uint16(b)
			}
			return c.vm.str(JavaString(v))
		},
		"<init>([BIII)V": func(c *call) any {
			b, from, n := c.bytes(0), c.int(2), c.int(3)
			if c.threw() {
				return nil
			}
			if from < 0 || n < 0 || from > len(b)-n {
				return c.throwf("java/lang/StringIndexOutOfBoundsException", "offset %d, count %d, length %d", from, n, len(b))
			}
			v := make([]uint16, n)
			for i := range v {
				v[i] = uint16(c.int(1))<<8 | uint16(b[from+i])
			}
			return c.vm.str(JavaString(v))
		},
	})

	// ---- StringBuilder and StringBuffer
	t := func(c *call) *Text { return c.recv.Value.(*Text) }
	const self = ")Ljava/lang/StringBuilder;" // the one of a StringBuffer is found by its arguments
	insert := func(c *call, s string) any {
		v, i := u(c), c.int(0)
		if i < 0 || i > len(v) {
			return c.throwf("java/lang/StringIndexOutOfBoundsException", "offset %d, length %d", i, len(v))
		}
		t(c).set(JavaString(slices.Insert(v, i, units(s)...)))
		return c.recv
	}
	// insertSeq puts a CharSequence in. One that is the builder itself is read while its
	// characters have moved already.
	insertSeq := func(c *call, from, to int) any {
		if c.obj(1) != c.recv {
			return insert(c, JavaString(units(c.vm.text(c.obj(1)))[from:to]))
		}
		v, i, n := u(c), c.int(0), to-from
		w := slices.Concat(v[:i], v[i:min(i+n, len(v))], make([]uint16, max(i+n-len(v), 0)), v[i:])
		for k := range n {
			w[i+k] = w[from+k]
		}
		t(c).set(JavaString(w))
		return c.recv
	}
	charRange := func(c *call, i int) (string, bool) {
		v, from, n := c.chars(i), c.int(i+1), c.int(i+2)
		if c.threw() {
			return "", false
		}
		if from < 0 || n < 0 || from > len(v)-n {
			class := exBounds
			if i == 1 { // insert
				class = "java/lang/StringIndexOutOfBoundsException"
			}
			c.throwf(class, "Range [%d, %d + %d) out of bounds for length %d", from, from, n, len(v))
			return "", false
		}
		return JavaString(v[from : from+n]), true
	}
	seqRange := func(c *call, i int) (string, bool) {
		v, from, to := units(c.vm.text(c.obj(i))), c.int(i+1), c.int(i+2)
		if from < 0 || from > to || to > len(v) {
			c.throwf("java/lang/IndexOutOfBoundsException", "Range [%d, %d) out of bounds for length %d", from, to, len(v))
			return "", false
		}
		return JavaString(v[from:to]), true
	}
	for p, get := range primitives {
		if p != "B" && p != "S" {
			methods["Text.insert(I"+p+self] = func(c *call) any { return insert(c, boxText(c.vm, get(c, 1))) }
		}
	}
	define("Text", map[string]javaFunc{
		"isEmpty()Z":          func(c *call) any { return t(c).s == "" },
		"insert(I" + S + self: func(c *call) any { return insert(c, c.vm.text(c.obj(1))) },
		"insert(I" + O + self: func(c *call) any { return insert(c, c.vm.text(c.obj(1))) },
		"insert(I" + CS + self: func(c *call) any {
			if i := c.int(0); i < 0 || i > unitLen(t(c).s) {
				return insert(c, "")
			}
			return insertSeq(c, 0, unitLen(c.vm.text(c.obj(1))))
		},
		"insert(I[C" + self: func(c *call) any {
			s := JavaString(c.chars(1))
			if n := unitLen(t(c).s); c.null && (c.int(0) < 0 || c.int(0) > n) {
				c.null = false
				return insert(c, "")
			} else if c.threw() {
				return nil
			}
			return insert(c, s)
		},
		"insert(I[CII" + self: func(c *call) any {
			if n := unitLen(t(c).s); c.int(0) < 0 || c.int(0) > n {
				return insert(c, "")
			}
			if s, ok := charRange(c, 1); ok {
				return insert(c, s)
			}
			return nil
		},
		"insert(I" + CS + "II" + self: func(c *call) any {
			if n := unitLen(t(c).s); c.int(0) < 0 || c.int(0) > n {
				return insert(c, "")
			}
			if _, ok := seqRange(c, 1); ok {
				return insertSeq(c, c.int(2), c.int(3))
			}
			return nil
		},
		"append([CII" + self: func(c *call) any {
			if s, ok := charRange(c, 0); ok {
				t(c).add(s)
				return c.recv
			}
			return nil
		},
		"append(" + CS + "II" + self: func(c *call) any {
			if s, ok := seqRange(c, 0); ok {
				t(c).add(s)
				return c.recv
			}
			return nil
		},
		"appendCodePoint(I" + self: func(c *call) any {
			r := c.args.GetIntArg(0)
			if r < 0 || r > utf8.MaxRune {
				return c.throwf("java/lang/IllegalArgumentException", "Not a valid Unicode code point: 0x%X", uint32(r))
			}
			t(c).add(runeText(r))
			return c.recv
		},
		"delete(II" + self: func(c *call) any {
			v, from, to := u(c), c.int(0), c.int(1)
			if to = min(to, len(v)); !c.bounds(from, to, len(v)) {
				return nil
			}
			t(c).set(JavaString(slices.Delete(v, from, to)))
			return c.recv
		},
		"replace(II" + S + self: func(c *call) any {
			v, from, to := u(c), c.int(0), c.int(1)
			if to = min(to, len(v)); !c.bounds(from, to, len(v)) {
				return nil
			}
			w := units(c.str(2))
			if c.threw() {
				return nil
			}
			t(c).set(JavaString(slices.Concat(v[:from], w, v[to:])))
			return c.recv
		},
		"deleteCharAt(I" + self: func(c *call) any {
			v, i := u(c), c.int(0)
			if i < 0 || i >= len(v) {
				return badBuilderIndex(c, i, len(v))
			}
			t(c).set(JavaString(slices.Delete(v, i, i+1)))
			return c.recv
		},
		"reverse(" + self: func(c *call) any {
			var out []byte
			v := u(c)
			for i := len(v); i > 0; {
				r := codePointBefore(v, i)
				out = appendRune(out, r)
				i -= charCount(r)
			}
			t(c).set(JavaString(units(string(out))))
			return c.recv
		},
		"repeat(II" + self: func(c *call) any {
			r := c.args.GetIntArg(0)
			if c.int(1) >= 0 && (r < 0 || r > utf8.MaxRune) {
				return c.throwf("java/lang/IllegalArgumentException", "codePoint is 0x%x", uint32(r))
			}
			if s, ok := repeat(c, runeText(r), c.int(1)); ok {
				t(c).add(s)
				return c.recv
			}
			return nil
		},
		"repeat(" + CS + "I" + self: func(c *call) any {
			if s, ok := repeat(c, c.vm.text(c.obj(0)), c.int(1)); ok {
				t(c).add(s)
				return c.recv
			}
			return nil
		},
		"length()I": func(c *call) any { return int32(unitLen(t(c).s)) },
		"charAt(I)C": func(c *call) any {
			v, i := u(c), c.int(0)
			if i < 0 || i >= len(v) {
				return badBuilderIndex(c, i, len(v))
			}
			return v[i]
		},
		"setCharAt(IC)V": func(c *call) any {
			v, i := u(c), c.int(0)
			if i < 0 || i >= len(v) {
				return badBuilderIndex(c, i, len(v))
			}
			v[i] = uint16(c.int(1))
			t(c).set(JavaString(v))
			return nil
		},
		"setLength(I)V": func(c *call) any {
			v, n := u(c), c.int(0)
			if n < 0 {
				return c.throwf("java/lang/StringIndexOutOfBoundsException", "String index out of range: %d", n)
			}
			if c.unknown = n > maxBigBits; c.unknown {
				return nil
			}
			t(c).set(JavaString(append(v, make([]uint16, n)...)[:n]))
			t(c).ensure(n)
			return nil
		},
		"substring(I)" + S: func(c *call) any {
			v, from := u(c), c.int(0)
			if !c.bounds(from, len(v), len(v)) {
				return nil
			}
			return c.vm.str(JavaString(v[from:]))
		},
		"capacity()I": func(c *call) any { t(c).ensure(unitLen(t(c).s)); return int32(t(c).room) },
		"ensureCapacity(I)V": func(c *call) any {
			if n := c.int(0); n > 0 {
				t(c).ensure(n)
			}
			return nil
		},
		"trimToSize()V":                         func(c *call) any { t(c).room = unitLen(t(c).s); return nil },
		"compareTo(Ljava/lang/StringBuilder;)I": func(c *call) any { return compareUnits(t(c).s, c.str(0)) },
		"compareTo(Ljava/lang/StringBuffer;)I":  func(c *call) any { return compareUnits(t(c).s, c.str(0)) },
	})
	statics["java/lang/CharSequence->compare("+CS+CS+")I"] = func(c *call) any { return compareUnits(c.str(0), c.str(1)) }

	// ---- Objects
	require := func(c *call, why string) any {
		if c.obj(0) == nil {
			return c.throwf("java/lang/NullPointerException", "%s", why)
		}
		return c.obj(0)
	}
	check := func(c *call, ok bool, format string, args ...any) any {
		if !ok {
			return c.throwf("java/lang/IndexOutOfBoundsException", format, args...)
		}
		return args[0]
	}
	ranges := func(p string, get func(c *call, i int) int64, as func(int64) any) {
		defineStatic("java/util/Objects", map[string]javaFunc{
			"checkIndex(" + p + p + ")" + p: func(c *call) any {
				i, n := get(c, 0), get(c, 1)
				return check(c, i >= 0 && i < n, "Index %d out of bounds for length %d", as(i), n)
			},
			"checkFromToIndex(" + p + p + p + ")" + p: func(c *call) any {
				from, to, n := get(c, 0), get(c, 1), get(c, 2)
				return check(c, from >= 0 && from <= to && to <= n, "Range [%d, %d) out of bounds for length %d", as(from), to, n)
			},
			"checkFromIndexSize(" + p + p + p + ")" + p: func(c *call) any {
				from, size, n := get(c, 0), get(c, 1), get(c, 2)
				return check(c, from|size|n >= 0 && size <= n-from, "Range [%d, %[1]d + %d) out of bounds for length %d", as(from), size, n)
			},
		})
	}
	ranges("I", func(c *call, i int) int64 { return int64(c.int(i)) }, func(v int64) any { return int32(v) })
	ranges("J", (*call).long, func(v int64) any { return v })
	defineStatic("java/util/Objects", map[string]javaFunc{
		"equals(" + O + O + ")Z":     func(c *call) any { return javaEquals(c.obj(0), c.obj(1)) },
		"deepEquals(" + O + O + ")Z": func(c *call) any { return deepEquals(c.vm, c.obj(0), c.obj(1)) },
		"hashCode(" + O + ")I":       func(c *call) any { return c.vm.hash(c.obj(0)) },
		"hash([" + O + ")I": func(c *call) any {
			if c.obj(0) == nil {
				return int32(0)
			}
			return c.vm.hashItems(c.items(0))
		},
		"toString(" + O + ")" + S: func(c *call) any { return c.vm.str(c.vm.text(c.obj(0))) },
		"toString(" + O + S + ")" + S: func(c *call) any {
			if c.obj(0) == nil {
				return c.obj(1)
			}
			return c.vm.str(c.vm.text(c.obj(0)))
		},
		"toIdentityString(" + O + ")" + S: func(c *call) any {
			if c.obj(0) == nil {
				c.null = true
				return nil
			}
			return c.vm.str(c.vm.identityText(c.obj(0)))
		},
		"requireNonNull(" + O + ")" + O:     func(c *call) any { return require(c, "") },
		"requireNonNull(" + O + S + ")" + O: func(c *call) any { return require(c, c.strOrEmpty(1)) },
		"requireNonNullElse(" + O + O + ")" + O: func(c *call) any {
			if c.obj(0) != nil {
				return c.obj(0)
			}
			if c.obj(1) == nil {
				return c.throwf("java/lang/NullPointerException", "defaultObj")
			}
			return c.obj(1)
		},
		"isNull(" + O + ")Z":  func(c *call) any { return c.obj(0) == nil },
		"nonNull(" + O + ")Z": func(c *call) any { return c.obj(0) != nil },
	})
	nothing := func(*call) any { return nil }
	define("Object", map[string]javaFunc{"notify()V": nothing, "notifyAll()V": nothing})
}

func badBuilderIndex(c *call, i, n int) any {
	if c.vm.modern() {
		return c.throwf("java/lang/StringIndexOutOfBoundsException", "index %d,length %d", i, n)
	}
	return c.outOfRange(i, n)
}

// bounds2 is String's check of a range.
func (c *call) bounds2(from, to, n int) bool {
	if from < 0 || from > to || to > n {
		c.throwf("java/lang/StringIndexOutOfBoundsException", "begin %d, end %d, length %d", from, to, n)
		return false
	}
	return true
}

func (c *call) strOrEmpty(i int) string {
	if c.obj(i) == nil {
		return ""
	}
	return c.str(i)
}

func (t *Text) add(s string) { t.set(t.s + s) }

func (t *Text) set(s string) {
	t.s = s
	t.ensure(unitLen(s))
}

// ensure makes room for n characters, as much as Java's builder would make.
func (t *Text) ensure(n int) {
	if n > t.room {
		t.room = max(n, t.room*2+2)
	}
}

func (vm *VM) hashItems(items []*Object) int32 {
	h := int32(1)
	for _, o := range items {
		h = 31*h + vm.hash(o)
	}
	return h
}

// translateEscapes is String.translateEscapes.
func (c *call) translateEscapes(s string) any {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		i++
		if i >= len(s) {
			return c.throwf("java/lang/IllegalArgumentException", `Invalid escape sequence: \%%c \\u%%04X`)
		}
		switch e := s[i]; e {
		case 'b', 'f', 'n', 'r', 't', 's':
			b.WriteByte("\b\f\n\r\t "[strings.IndexByte("bfnrts", e)])
		case '\'', '"', '\\':
			b.WriteByte(e)
		case '0', '1', '2', '3', '4', '5', '6', '7':
			v, most := 0, 2
			if e <= '3' {
				most = 3
			}
			for n := 0; n < most && i < len(s) && s[i] >= '0' && s[i] <= '7'; n++ {
				v = v<<3 | int(s[i]-'0')
				i++
			}
			i--
			b.WriteRune(rune(v))
		case '\n':
		case '\r':
			if i+1 < len(s) && s[i+1] == '\n' {
				i++
			}
		default:
			r, _ := nextRune(s[i:])
			return c.throwf("java/lang/IllegalArgumentException", `Invalid escape sequence: \%c \\u%04X`, r, units(string(r))[0])
		}
	}
	return c.vm.str(b.String())
}
