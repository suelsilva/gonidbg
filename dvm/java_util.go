package dvm

import (
	"cmp"
	"crypto/md5"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// NewBox makes the java.lang object for a Go value: bool, int8, int16, uint16 (a
// char), int32, int64, float32, float64, string or []byte.
func NewBox(vm *VM, v any) *Object {
	class := ""
	switch v.(type) {
	case bool:
		class = "Boolean"
	case int8:
		class = "Byte"
	case int16:
		class = "Short"
	case uint16:
		class = "Character"
	case int32:
		class = "Integer"
	case int64:
		class = "Long"
	case float32:
		class = "Float"
	case float64:
		class = "Double"
	case string:
		class = "String"
	case []byte:
		return vm.byteArray(v.([]byte))
	default:
		return nil
	}
	return vm.object("java/lang/"+class, v)
}

func (c *call) items(i int) []*Object {
	o := c.obj(i)
	if o == nil {
		c.null = true
		return nil
	}
	items, ok := c.vm.itemsOf(o)
	c.unknown = c.unknown || !ok
	return items
}

// The codes of languages that changed, both ways.
var (
	languageThen = map[string]string{"he": "iw", "yi": "ji", "id": "in"}
	languageNow  = map[string]string{"iw": "he", "ji": "yi", "in": "id"}
)

func init() {
	const S = "Ljava/lang/String;"
	// ---- UUID, Date, Locale, Base64, CRC32 ----
	defineStatic("java/util/UUID", map[string]javaFunc{
		"<init>(JJ)V": func(c *call) any {
			var u UUID
			binary.BigEndian.PutUint64(u[:], uint64(c.args.GetLongArg(0)))
			binary.BigEndian.PutUint64(u[8:], uint64(c.args.GetLongArg(1)))
			return u
		},
		"randomUUID()Ljava/util/UUID;": func(c *call) any {
			var u UUID
			if c.vm.host.Random == nil {
				c.unknown = true
				return nil
			}
			c.vm.host.Random(u[:])
			u[6], u[8] = u[6]&0x0f|0x40, u[8]&0x3f|0x80
			return c.vm.object("java/util/UUID", u)
		},
		"nameUUIDFromBytes([B)Ljava/util/UUID;": func(c *call) any {
			u := UUID(md5.Sum(c.bytes(0)))
			u[6], u[8] = u[6]&0x0f|0x30, u[8]&0x3f|0x80
			return c.vm.object("java/util/UUID", u)
		},
		"fromString(" + S + ")Ljava/util/UUID;": func(c *call) any {
			var a, b, d, e, f uint64
			s := c.str(0)
			if n, err := fmt.Sscanf(s, "%x-%x-%x-%x-%x", &a, &b, &d, &e, &f); !c.threw() && (n != 5 || err != nil) {
				c.vm.Throw("java/lang/IllegalArgumentException", "Invalid UUID string: "+s)
				return nil
			}
			var u UUID
			binary.BigEndian.PutUint64(u[:], a<<32|b&0xffff<<16|d&0xffff)
			binary.BigEndian.PutUint64(u[8:], e<<48|f&0xffffffffffff)
			return c.vm.object("java/util/UUID", u)
		},
	})
	define("UUID", map[string]javaFunc{
		"version()I": func(c *call) any { return int32(c.recv.Value.(UUID)[6] >> 4) },
		"variant()I": func(c *call) any {
			switch v := c.recv.Value.(UUID)[8]; {
			case v < 0x80:
				return int32(0)
			case v < 0xc0:
				return int32(2)
			default:
				return int32(v >> 5)
			}
		},
		"timestamp()J": func(c *call) any {
			u := c.recv.Value.(UUID)
			if u[6]>>4 != 1 {
				return c.throwf(exUnsupported, "Not a time-based UUID")
			}
			h := uint64(u.high())
			return int64(h&0xfff<<48 | h>>16&0xffff<<32 | h>>32)
		},
		"clockSequence()I": func(c *call) any {
			u := c.recv.Value.(UUID)
			if u[6]>>4 != 1 {
				return c.throwf(exUnsupported, "Not a time-based UUID")
			}
			return int32(u[8]&0x3f)<<8 | int32(u[9])
		},
		"node()J": func(c *call) any {
			u := c.recv.Value.(UUID)
			if u[6]>>4 != 1 {
				return c.throwf(exUnsupported, "Not a time-based UUID")
			}
			return u.low() & (1<<48 - 1)
		},
		"getMostSignificantBits()J":  func(c *call) any { return c.recv.Value.(UUID).high() },
		"getLeastSignificantBits()J": func(c *call) any { return c.recv.Value.(UUID).low() },
	})
	defineStatic("java/util/Date", map[string]javaFunc{
		"<init>()V":  func(c *call) any { return Date(c.vm.now().UnixMilli()) },
		"<init>(J)V": func(c *call) any { return Date(c.args.GetLongArg(0)) },
	})
	date := func(c *call) Date { return c.recv.Value.(Date) }
	other := func(c *call) Date {
		o := c.obj(0)
		if o == nil {
			c.null = true
			return 0
		}
		d, ok := o.Value.(Date)
		c.unknown = !ok
		return d
	}
	const DT = "Ljava/util/Date;"
	define("Date", map[string]javaFunc{
		"getTime()J":                func(c *call) any { return int64(date(c)) },
		"setTime(J)V":               func(c *call) any { c.recv.Value = Date(c.long(0)); return nil },
		"before(" + DT + ")Z":       func(c *call) any { return date(c) < other(c) },
		"after(" + DT + ")Z":        func(c *call) any { return date(c) > other(c) },
		"compareTo(" + DT + ")I":    func(c *call) any { return int32(cmp.Compare(date(c), other(c))) },
		"clone()Ljava/lang/Object;": func(c *call) any { return c.vm.object("java/util/Date", date(c)) },
		"getYear()I":                func(c *call) any { return int32(date(c).in(c.vm).Year() - 1900) },
		"getMonth()I":               func(c *call) any { return int32(date(c).in(c.vm).Month() - 1) },
		"getDate()I":                func(c *call) any { return int32(date(c).in(c.vm).Day()) },
		"getDay()I":                 func(c *call) any { return int32(date(c).in(c.vm).Weekday()) },
		"getHours()I":               func(c *call) any { return int32(date(c).in(c.vm).Hour()) },
		"getMinutes()I":             func(c *call) any { return int32(date(c).in(c.vm).Minute()) },
		"getSeconds()I":             func(c *call) any { return int32(date(c).in(c.vm).Second()) },
		"getTimezoneOffset()I": func(c *call) any {
			_, off := date(c).in(c.vm).Zone()
			return int32(-off / 60)
		},
		"toGMTString()" + S: func(c *call) any {
			return c.vm.str(time.UnixMilli(int64(date(c))).UTC().Format("2 Jan 2006 15:04:05") + " GMT")
		},
	})

	defineStatic("java/util/Locale", map[string]javaFunc{
		"getDefault()Ljava/util/Locale;": func(c *call) any { return c.vm.object("java/util/Locale", c.vm.locale()) },
	})
	newLocale := func(c *call) any {
		var p [3]string
		for i := range c.args.Len() {
			if p[i] = c.str(i); c.threw() {
				return nil
			}
		}
		l := Locale{Language: mapASCII(p[0], toLower), Country: mapASCII(p[1], toUpper)}
		c.unknown = p[2] != ""
		if old := languageThen[l.Language]; old != "" && !c.vm.since15() {
			l.Language = old
		} else if now := languageNow[l.Language]; now != "" && c.vm.since15() {
			l.Language = now
		}
		return l
	}
	defineStatic("java/util/Locale", map[string]javaFunc{"<init>(" + S + ")V": newLocale, "<init>(" + S + S + ")V": newLocale, "<init>(" + S + S + S + ")V": newLocale})
	loc := func(f func(l Locale) string) javaFunc {
		return func(c *call) any { return c.vm.str(f(c.recv.Value.(Locale))) }
	}
	define("Locale", map[string]javaFunc{
		"getLanguage()" + S: loc(func(l Locale) string { return l.Language }),
		"getCountry()" + S:  loc(func(l Locale) string { return l.Country }),
		"toString()" + S:    loc(func(l Locale) string { return strings.TrimSuffix(l.Language+"_"+l.Country, "_") }),
		"toLanguageTag()" + S: loc(func(l Locale) string {
			return strings.TrimSuffix(cmp.Or(languageNow[l.Language], l.Language)+"-"+l.Country, "-")
		}),
	})

	defineStatic("android/util/Base64", map[string]javaFunc{
		"encodeToString([BI)" + S: func(c *call) any { return c.vm.str(encodeBase64(c.bytes(0), c.int(1))) },
		"encode([BI)[B":           func(c *call) any { return c.vm.byteArray([]byte(encodeBase64(c.bytes(0), c.int(1)))) },
		"decode(" + S + "I)[B":    func(c *call) any { return c.decodeBase64(c.str(0), c.int(1)) },
		"decode([BI)[B":           func(c *call) any { return c.decodeBase64(string(c.bytes(0)), c.int(1)) },
	})
	defineStatic("java/util/zip/CRC32", map[string]javaFunc{"<init>()V": func(*call) any { return &Checksum{} }})
	define("CRC32", map[string]javaFunc{
		"getValue()J": func(c *call) any { return int64(c.recv.Value.(*Checksum).v) },
		"reset()V":    func(c *call) any { c.recv.Value.(*Checksum).v = 0; return nil },
	})
}

// UUID is the payload of a java.util.UUID.
type UUID [16]byte

func (UUID) javaKind() string { return "UUID" }
func (u UUID) high() int64    { return int64(binary.BigEndian.Uint64(u[:])) }
func (u UUID) low() int64     { return int64(binary.BigEndian.Uint64(u[8:])) }
func (u UUID) String() string {
	return fmt.Sprintf("%x-%x-%x-%x-%x", u[:4], u[4:6], u[6:8], u[8:10], u[10:])
}

// mapASCII changes the case of the letters of ASCII only.
func mapASCII(s string, f func(rune) rune) string {
	return strings.Map(func(r rune) rune {
		if r < 0x80 {
			return f(r)
		}
		return r
	}, s)
}

// Date is the payload of a java.util.Date: milliseconds since 1970.
type Date int64

func (Date) javaKind() string       { return "Date" }
func (d Date) in(vm *VM) time.Time  { return time.UnixMilli(int64(d)).In(vm.zone()) }
func (d Date) javaHash(*VM) int32   { return int32(d) ^ int32(int64(d)>>32) }
func (d Date) javaEqual(o any) bool { return d == o }
func (d Date) javaText(vm *VM) string {
	t := d.in(vm)
	return t.Format("Mon Jan 02 15:04:05 ") + zoneName(t) + " " + strconv.Itoa(t.Year())
}

// zoneName is the short name of a time zone: that of its hours if it has none.
func zoneName(t time.Time) string {
	name, off := t.Zone()
	if name == "" || name[0] == '+' || name[0] == '-' {
		sign := '+'
		if off < 0 {
			sign, off = '-', -off
		}
		return fmt.Sprintf("GMT%c%02d:%02d", sign, off/3600, off/60%60)
	}
	return name
}

// NewDate makes a java.util.Date.
func NewDate(vm *VM, t time.Time) *Object { return vm.object("java/util/Date", Date(t.UnixMilli())) }

// Locale is the payload of a java.util.Locale.
type Locale struct{ Language, Country string }

func (Locale) javaKind() string       { return "Locale" }
func (l Locale) javaText(*VM) string  { return strings.TrimSuffix(l.Language+"_"+l.Country, "_") }
func (l Locale) javaEqual(o any) bool { return l == o }
func (l Locale) javaHash(vm *VM) int32 {
	return (HashString(l.Language)*31*31*31 + HashString(l.Country)*31) // of nothing but these two
}

// Locale is the language and the country that the device is set to.
func (vm *VM) Locale() (language, country string) {
	l := vm.locale()
	return l.Language, l.Country
}

func (vm *VM) locale() Locale {
	lang, country, _ := strings.Cut(vm.property("persist.sys.locale", vm.property("ro.product.locale", "en-US")), "-")
	return Locale{lang, country}
}

// Checksum is the payload of a java.util.zip.CRC32.
type Checksum struct{ v uint32 }

func (*Checksum) javaKind() string       { return "CRC32" }
func (s *Checksum) cloneWith(cloner) any { c := *s; return &c }

// android.util.Base64 flags.
const (
	b64NoPadding = 1
	b64NoWrap    = 2
	b64CRLF      = 4
	b64URL       = 8
)

func base64Of(flags int) *base64.Encoding {
	e := base64.StdEncoding
	if flags&b64URL != 0 {
		e = base64.URLEncoding
	}
	if flags&b64NoPadding != 0 {
		e = e.WithPadding(base64.NoPadding)
	}
	return e
}

func encodeBase64(b []byte, flags int) string {
	s := base64Of(flags).EncodeToString(b)
	if flags&b64NoWrap != 0 || s == "" {
		return s
	}
	eol := "\n"
	if flags&b64CRLF != 0 {
		eol = "\r\n"
	}
	var out strings.Builder
	for len(s) > 76 {
		out.WriteString(s[:76] + eol)
		s = s[76:]
	}
	return out.String() + s + eol
}

func (c *call) decodeBase64(s string, flags int) any {
	if c.threw() {
		return nil
	}
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune(" \t\r\n", r) {
			return -1
		}
		return r
	}, s)
	if !strings.Contains(s, "=") || len(s)%4 == 0 {
		s = strings.TrimRight(s, "=")
	}
	b, err := base64Of(flags | b64NoPadding).DecodeString(s)
	if err != nil {
		c.vm.Throw("java/lang/IllegalArgumentException", "bad base-64")
		return nil
	}
	return c.vm.byteArray(b)
}
