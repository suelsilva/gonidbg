package dvm

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/binary"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"
)

// ---- strings in UTF-16 -----------------------------------------------------

// A Java string may hold half a surrogate pair. In the Go string of its payload that is
// the three bytes that UTF-8 would have for it.

func isSurrogate(u uint16) bool     { return u&0xf800 == 0xd800 }
func isHighSurrogate(u uint16) bool { return u&0xfc00 == 0xd800 }
func isLowSurrogate(u uint16) bool  { return u&0xfc00 == 0xdc00 }

// nextRune is utf8.DecodeRuneInString that knows the halves.
func nextRune(s string) (rune, int) {
	r, n := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError && n == 1 && len(s) >= 3 && s[0] == 0xed && s[1]&0xe0 == 0xa0 && s[2]&0xc0 == 0x80 {
		return 0xd000 | rune(s[1]&0x3f)<<6 | rune(s[2]&0x3f), 3
	}
	return r, n
}

func appendRune(b []byte, r rune) []byte {
	if r&^0x7ff == 0xd800 {
		return append(b, 0xed, byte(r>>6)&0x3f|0x80, byte(r)&0x3f|0x80)
	}
	return utf8.AppendRune(b, r)
}

func runeText(r rune) string { return string(appendRune(nil, r)) }

// JavaChars returns s in UTF-16, as String.toCharArray does.
func JavaChars(s string) []uint16 {
	out := make([]uint16, 0, len(s))
	for i := 0; i < len(s); {
		if c := s[i]; c < utf8.RuneSelf {
			out = append(out, uint16(c))
			i++
			continue
		}
		r, n := nextRune(s[i:])
		if r < 0x10000 {
			out = append(out, uint16(r))
		} else {
			hi, lo := utf16.EncodeRune(r)
			out = append(out, uint16(hi), uint16(lo))
		}
		i += n
	}
	return out
}

// JavaString is the opposite of JavaChars.
func JavaString(u []uint16) string {
	b := make([]byte, 0, len(u))
	for i := 0; i < len(u); i++ {
		r := rune(u[i])
		if isHighSurrogate(u[i]) && i+1 < len(u) && isLowSurrogate(u[i+1]) {
			r = utf16.DecodeRune(r, rune(u[i+1]))
			i++
		}
		b = appendRune(b, r)
	}
	return string(b)
}

func units(s string) []uint16 { return JavaChars(s) }

func unitLen(s string) int {
	n := 0
	for i := 0; i < len(s); {
		if s[i] < utf8.RuneSelf {
			i++
			n++
			continue
		}
		r, w := nextRune(s[i:])
		if i, n = i+w, n+1; r >= 0x10000 {
			n++
		}
	}
	return n
}

// codePointAt is Character.codePointAt within u.
func codePointAt(u []uint16, i int) rune {
	if isHighSurrogate(u[i]) && i+1 < len(u) && isLowSurrogate(u[i+1]) {
		return utf16.DecodeRune(rune(u[i]), rune(u[i+1]))
	}
	return rune(u[i])
}

func codePointBefore(u []uint16, i int) rune {
	if isLowSurrogate(u[i-1]) && i >= 2 && isHighSurrogate(u[i-2]) {
		return utf16.DecodeRune(rune(u[i-2]), rune(u[i-1]))
	}
	return rune(u[i-1])
}

func codePointsIn(u []uint16) int {
	n := 0
	for i := 0; i < len(u); n++ {
		i += charCount(codePointAt(u, i))
	}
	return n
}

func charCount(r rune) int {
	if r >= 0x10000 {
		return 2
	}
	return 1
}

// offsetByCodePoints walks n code points from i; ok is false past either end.
func offsetByCodePoints(u []uint16, i, n int) (int, bool) {
	for ; n > 0; n-- {
		if i >= len(u) {
			return 0, false
		}
		i += charCount(codePointAt(u, i))
	}
	for ; n < 0; n++ {
		if i <= 0 {
			return 0, false
		}
		i -= charCount(codePointBefore(u, i))
	}
	return i, true
}

// ---- java.lang.Character ---------------------------------------------------

//go:embed java_chars.gz
var charData []byte // testdata/Chars.java writes it

// charInfo is what Character knows of the code points from first on.
type charInfo struct {
	first               rune
	kind                int32
	direction           int32
	flags               uint32
	number              int32
	lower, upper, title int32
}

const (
	charMirrored = 1 << iota
	charAlphabetic
	charIdeographic
	charJavaStart
	charJavaPart
	charUnicodeStart
	charUnicodePart
	charIgnorable
	charWhitespace
	charLower
	charUpper
	charEmoji
	charEmojiPresentation
	charEmojiModifier
	charEmojiModifierBase
	charEmojiComponent
	charPictographic
)

// The values of Character.getType.
const (
	typeUppercase = 1
	typeLowercase = 2
	typeTitlecase = 3
	typeLetter    = 5 // OTHER_LETTER, the last one
	typeDigit     = 9
	typeSpace     = 12 // SPACE_, LINE_ and PARAGRAPH_SEPARATOR
)

var charTable = sync.OnceValues(func() ([]charInfo, map[rune]string) {
	z, err := gzip.NewReader(bytes.NewReader(charData))
	if err != nil {
		panic(err)
	}
	b, err := io.ReadAll(z)
	if err != nil {
		panic(err)
	}
	u := func() uint32 { v, n := binary.Uvarint(b); b = b[n:]; return uint32(v) }
	s := func() int32 { v := u(); return int32(v>>1) ^ -int32(v&1) }
	var table []charInfo
	for at := rune(0); ; {
		n := u()
		if n == 0 {
			break
		}
		table = append(table, charInfo{at, int32(u()), s(), u(), s(), s(), s(), s()})
		at += rune(n)
	}
	expand := map[rune]string{}
	for len(b) > 0 {
		c := rune(u())
		var to []byte
		for n := u(); n > 0; n-- {
			to = appendRune(to, rune(u()))
		}
		expand[c] = string(to)
	}
	return table, expand
})

func charOf(r rune) charInfo {
	if r < 0 || r > utf8.MaxRune {
		return charInfo{first: r, direction: -1, number: -1}
	}
	table, _ := charTable()
	c := table[sort.Search(len(table), func(i int) bool { return table[i].first > r })-1]
	if c.number >= 0 {
		c.number += int32(r - c.first)
	}
	return c
}

func (c charInfo) is(flag uint32) bool { return c.flags&flag != 0 }
func (c charInfo) letter() bool        { return c.kind >= typeUppercase && c.kind <= typeLetter }

func toLower(r rune) rune {
	if r < utf8.RuneSelf {
		if r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		return r
	}
	return r + rune(charOf(r).lower)
}

func toUpper(r rune) rune {
	if r < utf8.RuneSelf {
		if r >= 'a' && r <= 'z' {
			r -= 'a' - 'A'
		}
		return r
	}
	return r + rune(charOf(r).upper)
}

// lowerString and upperString are toLowerCase and toUpperCase of a String, where a
// character may become several.
func lowerString(s string) string {
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); {
		r, n := nextRune(s[i:])
		switch r {
		case 0x130:
			b = append(b, "i\u0307"...)
		case 0x3a3: // sigma, at the end of a word
			if finalSigma(s[:i], s[i+n:]) {
				b = append(b, "ς"...)
			} else {
				b = append(b, "σ"...)
			}
		default:
			b = appendRune(b, toLower(r))
		}
		i += n
	}
	return string(b)
}

func finalSigma(before, after string) bool {
	cased := func(r rune) (cased, ignorable bool) {
		c := charOf(r)
		switch c.kind {
		case 6, 7, 16, 4, 27: // marks, formats and modifiers
			return false, true
		}
		return c.is(charLower|charUpper) || c.kind == typeTitlecase, strings.ContainsRune("'.:·’‧", r)
	}
	found := false
	u := units(before)
	for i := len(u); i > 0 && !found; {
		r := codePointBefore(u, i)
		i -= charCount(r)
		is, skip := cased(r)
		if !is && !skip {
			return false
		}
		found = is
	}
	if !found {
		return false
	}
	for i := 0; i < len(after); {
		r, n := nextRune(after[i:])
		if is, skip := cased(r); is {
			return false
		} else if !skip {
			return true
		}
		i += n
	}
	return true
}

func upperString(s string) string {
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); {
		r, n := nextRune(s[i:])
		if r >= utf8.RuneSelf {
			_, expand := charTable()
			if to, ok := expand[r]; ok {
				b = append(b, to...)
				i += n
				continue
			}
		}
		b = appendRune(b, toUpper(r))
		i += n
	}
	return string(b)
}

// charDigit is Character.digit.
func charDigit(r rune, radix int) int32 {
	if radix < 2 || radix > 36 {
		return -1
	}
	v := int32(-1)
	switch {
	case r >= '0' && r <= '9':
		v = r - '0'
	case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z':
		v = r | 0x20 - 'a' + 10
	case r >= 0xff21 && r <= 0xff3a: // full width letters
		v = r - 0xff21 + 10
	case r >= 0xff41 && r <= 0xff5a:
		v = r - 0xff41 + 10
	case r >= utf8.RuneSelf:
		if c := charOf(r); c.kind == typeDigit {
			v = c.number
		}
	}
	if v >= int32(radix) {
		return -1
	}
	return v
}

func init() {
	const S = "Ljava/lang/String;"
	const CS = "Ljava/lang/CharSequence;"
	const cls = "java/lang/Character"
	at := func(c *call) rune { return c.args.GetIntArg(0) }
	both := func(name, result string, f func(r rune) any) { // for a char and for a code point
		statics[cls+"->"+name+"(I)"+result] = func(c *call) any { return f(at(c)) }
		statics[cls+"->"+name+"(C)"+result] = func(c *call) any { return f(rune(uint16(at(c)))) }
	}
	is := func(name string, f func(r rune, c charInfo) bool) {
		both(name, "Z", func(r rune) any { return f(r, charOf(r)) })
	}
	for name, flag := range map[string]uint32{"isMirrored": charMirrored, "isAlphabetic": charAlphabetic, "isIdeographic": charIdeographic,
		"isJavaIdentifierStart": charJavaStart, "isJavaLetter": charJavaStart, "isJavaIdentifierPart": charJavaPart, "isJavaLetterOrDigit": charJavaPart,
		"isUnicodeIdentifierStart": charUnicodeStart, "isUnicodeIdentifierPart": charUnicodePart, "isIdentifierIgnorable": charIgnorable,
		"isWhitespace": charWhitespace, "isLowerCase": charLower, "isUpperCase": charUpper, "isEmoji": charEmoji,
		"isEmojiPresentation": charEmojiPresentation, "isEmojiModifier": charEmojiModifier, "isEmojiModifierBase": charEmojiModifierBase,
		"isEmojiComponent": charEmojiComponent, "isExtendedPictographic": charPictographic} {
		is(name, func(_ rune, c charInfo) bool { return c.is(flag) })
	}
	is("isTitleCase", func(_ rune, c charInfo) bool { return c.kind == typeTitlecase })
	is("isDigit", func(_ rune, c charInfo) bool { return c.kind == typeDigit })
	is("isDefined", func(_ rune, c charInfo) bool { return c.kind != 0 })
	is("isLetter", func(_ rune, c charInfo) bool { return c.letter() })
	is("isLetterOrDigit", func(_ rune, c charInfo) bool { return c.letter() || c.kind == typeDigit })
	is("isSpaceChar", func(_ rune, c charInfo) bool { return c.kind >= typeSpace && c.kind <= typeSpace+2 })
	is("isISOControl", func(r rune, _ charInfo) bool { return r >= 0 && r <= 0x1f || r >= 0x7f && r <= 0x9f })
	statics[cls+"->isSpace(C)Z"] = func(c *call) any { return strings.ContainsRune("\t\n\f\r ", rune(uint16(at(c)))) }
	turn := func(name string, f func(r rune) rune) {
		statics[cls+"->"+name+"(I)I"] = func(c *call) any { return f(at(c)) }
		statics[cls+"->"+name+"(C)C"] = func(c *call) any { return uint16(f(rune(uint16(at(c))))) }
	}
	turn("toLowerCase", func(r rune) rune { return r + charOf(r).lower })
	turn("toUpperCase", func(r rune) rune { return r + charOf(r).upper })
	turn("toTitleCase", func(r rune) rune { return r + charOf(r).title })
	both("getNumericValue", "I", func(r rune) any { return charOf(r).number })
	both("getType", "I", func(r rune) any { return charOf(r).kind })
	both("getDirectionality", "B", func(r rune) any { return int8(charOf(r).direction) })

	outside := func(c *call, i, n int) any {
		c.vm.Throw("java/lang/IndexOutOfBoundsException", "")
		return nil
	}
	valid := func(r rune) bool { return r >= 0 && r <= utf8.MaxRune }
	badPoint := func(c *call, r rune) any {
		c.vm.Throw("java/lang/IllegalArgumentException", "Not a valid Unicode code point: 0x"+strings.ToUpper(strconv.FormatUint(uint64(uint32(r)), 16)))
		return nil
	}
	ch := func(c *call, i int) uint16 { return uint16(c.int(i)) }
	seq := func(c *call) []uint16 { return units(c.str(0)) }
	past := func(c *call, i, n int) any { // of a String, or of an array
		if _, array := c.obj(0).Value.([]uint16); array {
			return c.arrayIndex(i, n)
		}
		return c.outOfRange(i, n)
	}
	pointAt := func(c *call, u []uint16, i int) any {
		if c.threw() {
			return nil
		}
		if i < 0 || i >= len(u) {
			return past(c, i, len(u))
		}
		return codePointAt(u, i)
	}
	pointBefore := func(c *call, u []uint16, i int) any {
		if c.threw() {
			return nil
		}
		if i <= 0 || i > len(u) {
			return past(c, i-1, len(u))
		}
		return codePointBefore(u, i)
	}
	defineStatic(cls, map[string]javaFunc{
		"isValidCodePoint(I)Z":         func(c *call) any { return valid(at(c)) },
		"isBmpCodePoint(I)Z":           func(c *call) any { return uint32(at(c)) < 0x10000 },
		"isSupplementaryCodePoint(I)Z": func(c *call) any { return at(c) >= 0x10000 && valid(at(c)) },
		"isHighSurrogate(C)Z":          func(c *call) any { return isHighSurrogate(ch(c, 0)) },
		"isLowSurrogate(C)Z":           func(c *call) any { return isLowSurrogate(ch(c, 0)) },
		"isSurrogate(C)Z":              func(c *call) any { return isSurrogate(ch(c, 0)) },
		"isSurrogatePair(CC)Z":         func(c *call) any { return isHighSurrogate(ch(c, 0)) && isLowSurrogate(ch(c, 1)) },
		"charCount(I)I":                func(c *call) any { return int32(charCount(at(c))) },
		"toCodePoint(CC)I": func(c *call) any {
			return int32(ch(c, 0))<<10 + int32(ch(c, 1)) + 0x10000 - 0xd800<<10 - 0xdc00
		},
		"highSurrogate(I)C":             func(c *call) any { return uint16(uint32(at(c))>>10 + 0xd800 - 0x10000>>10) },
		"lowSurrogate(I)C":              func(c *call) any { return uint16(at(c)&0x3ff + 0xdc00) },
		"reverseBytes(C)C":              func(c *call) any { return ch(c, 0)<<8 | ch(c, 0)>>8 },
		"compare(CC)I":                  func(c *call) any { return int32(ch(c, 0)) - int32(ch(c, 1)) },
		"digit(CI)I":                    func(c *call) any { return charDigit(rune(ch(c, 0)), c.int(1)) },
		"digit(II)I":                    func(c *call) any { return charDigit(at(c), c.int(1)) },
		"codePointAt(" + CS + "I)I":     func(c *call) any { u := seq(c); return pointAt(c, u, c.int(1)) },
		"codePointAt([CI)I":             func(c *call) any { u := c.chars(0); return pointAt(c, u, c.int(1)) },
		"codePointBefore(" + CS + "I)I": func(c *call) any { u := seq(c); return pointBefore(c, u, c.int(1)) },
		"codePointBefore([CI)I":         func(c *call) any { u := c.chars(0); return pointBefore(c, u, c.int(1)) },
		"codePointAt([CII)I": func(c *call) any {
			u, i, end := c.chars(0), c.int(1), c.int(2)
			if i >= end || i < 0 || end < 0 || end > len(u) {
				return outside(c, i, end)
			}
			return codePointAt(u[:end], i)
		},
		"codePointBefore([CII)I": func(c *call) any {
			u, i, start := c.chars(0), c.int(1), c.int(2)
			if i <= start || start < 0 || i > len(u) {
				c.null = c.null && i > start && start >= 0
				return outside(c, i, len(u))
			}
			return codePointBefore(u[start:], i-start)
		},
		"codePointCount(" + CS + "II)I": func(c *call) any {
			u, from, to := seq(c), c.int(1), c.int(2)
			if from < 0 || to > len(u) || from > to {
				return outside(c, from, len(u))
			}
			return int32(codePointsIn(u[from:to]))
		},
		"codePointCount([CII)I": func(c *call) any {
			u, from, n := c.chars(0), c.int(1), c.int(2)
			if n > len(u)-from || from < 0 || n < 0 {
				return outside(c, from, len(u))
			}
			return int32(codePointsIn(u[from : from+n]))
		},
		"offsetByCodePoints(" + CS + "II)I": func(c *call) any {
			u, i := seq(c), c.int(1)
			if i < 0 || i > len(u) {
				return outside(c, i, len(u))
			}
			to, ok := offsetByCodePoints(u, i, c.int(2))
			if !ok {
				return outside(c, i, len(u))
			}
			return int32(to)
		},
		"offsetByCodePoints([CIIII)I": func(c *call) any {
			u, start, n, i := c.chars(0), c.int(1), c.int(2), c.int(3)
			if n > len(u)-start || start < 0 || n < 0 || i < start || i > start+n {
				return outside(c, i, len(u))
			}
			to, ok := offsetByCodePoints(u[start:start+n], i-start, c.int(4))
			if !ok {
				return outside(c, i, len(u))
			}
			return int32(start + to)
		},
		"toChars(I)[C": func(c *call) any {
			if !valid(at(c)) {
				return badPoint(c, at(c))
			}
			return c.vm.object("[C", units(runeText(at(c))))
		},
		"toChars(I[CI)I": func(c *call) any {
			u, i := c.chars(1), c.int(2)
			if !valid(at(c)) {
				return badPoint(c, at(c))
			}
			w := units(runeText(at(c)))
			if c.threw() {
				return nil
			}
			if i < 0 || i+len(w) > len(u) {
				if len(w) == 2 {
					i++ // the second is stored first
				}
				return c.arrayIndex(i, len(u))
			}
			copy(u[i:], w)
			return int32(len(w))
		},
		"toString(I)" + S: func(c *call) any {
			if !valid(at(c)) {
				return badPoint(c, at(c))
			}
			return c.vm.str(runeText(at(c)))
		},
		"forDigit(II)C": func(c *call) any {
			d, radix := c.int(0), c.int(1)
			if radix < 2 || radix > 36 || d < 0 || d >= radix {
				return uint16(0)
			}
			return uint16("0123456789abcdefghijklmnopqrstuvwxyz"[d])
		},
	})
}

// arrayIndex throws what an access outside of an array does.
func (c *call) arrayIndex(i, n int) any {
	return c.throwf("java/lang/ArrayIndexOutOfBoundsException", "length=%d; index=%d", n, i)
}
