package dvm

import (
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// JNI's "UTF" functions use modified UTF-8: NUL takes two bytes, and a character
// outside the basic plane is written as its two surrogates, three bytes each.

// EncodeMUTF8 returns the bytes GetStringUTFChars gives for s.
func EncodeMUTF8(s string) []byte {
	if !strings.ContainsFunc(s, func(r rune) bool { return r == 0 || r > 0xffff }) {
		return []byte(s)
	}
	var b []byte
	for _, r := range s {
		switch {
		case r == 0:
			b = append(b, 0xc0, 0x80)
		case r > 0xffff:
			hi, lo := utf16.EncodeRune(r)
			for _, u := range []rune{hi, lo} {
				b = append(b, 0xe0|byte(u>>12), 0x80|byte(u>>6)&0x3f, 0x80|byte(u)&0x3f)
			}
		default:
			b = utf8.AppendRune(b, r)
		}
	}
	return b
}

// DecodeMUTF8 is the string NewStringUTF makes of b. Plain UTF-8 is accepted
// too, as ART does for four-byte sequences.
func DecodeMUTF8(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	unit := func(b []byte) (rune, bool) { // one surrogate
		if len(b) < 3 || b[0] != 0xed || b[1]&0xe0 != 0xa0 || b[2]&0xc0 != 0x80 {
			return 0, false
		}
		return 0xd000 | rune(b[1]&0x3f)<<6 | rune(b[2]&0x3f), true
	}
	var out strings.Builder
	for len(b) > 0 {
		if len(b) >= 2 && b[0] == 0xc0 && b[1] == 0x80 {
			out.WriteByte(0)
			b = b[2:]
			continue
		}
		if hi, ok := unit(b); ok {
			if lo, ok := unit(b[3:]); ok {
				if r := utf16.DecodeRune(hi, lo); r != utf8.RuneError {
					out.WriteRune(r)
					b = b[6:]
					continue
				}
			}
		}
		r, n := utf8.DecodeRune(b)
		if r == utf8.RuneError && n == 1 {
			out.WriteByte(b[0]) // keep what is not text as it is
		} else {
			out.WriteRune(r)
		}
		b = b[n:]
	}
	return out.String()
}
