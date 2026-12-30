package dvm

import (
	"crypto/md5"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"hash/crc32"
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
		"getMostSignificantBits()J":  func(c *call) any { return c.recv.Value.(UUID).high() },
		"getLeastSignificantBits()J": func(c *call) any { return c.recv.Value.(UUID).low() },
	})
	defineStatic("java/util/Date", map[string]javaFunc{
		"<init>()V":  func(c *call) any { return Date(c.vm.now().UnixMilli()) },
		"<init>(J)V": func(c *call) any { return Date(c.args.GetLongArg(0)) },
	})
	define("Date", map[string]javaFunc{"getTime()J": func(c *call) any { return int64(c.recv.Value.(Date)) }})

	defineStatic("java/util/Locale", map[string]javaFunc{
		"getDefault()Ljava/util/Locale;": func(c *call) any { return c.vm.object("java/util/Locale", c.vm.locale()) },
	})
	loc := func(f func(l Locale) string) javaFunc {
		return func(c *call) any { return c.vm.str(f(c.recv.Value.(Locale))) }
	}
	define("Locale", map[string]javaFunc{
		"getLanguage()" + S:   loc(func(l Locale) string { return l.Language }),
		"getCountry()" + S:    loc(func(l Locale) string { return l.Country }),
		"toString()" + S:      loc(func(l Locale) string { return strings.TrimSuffix(l.Language+"_"+l.Country, "_") }),
		"toLanguageTag()" + S: loc(func(l Locale) string { return strings.TrimSuffix(l.Language+"-"+l.Country, "-") }),
	})

	defineStatic("android/util/Base64", map[string]javaFunc{
		"encodeToString([BI)" + S: func(c *call) any { return c.vm.str(encodeBase64(c.bytes(0), c.int(1))) },
		"encode([BI)[B":           func(c *call) any { return c.vm.byteArray([]byte(encodeBase64(c.bytes(0), c.int(1)))) },
		"decode(" + S + "I)[B":    func(c *call) any { return c.decodeBase64(c.str(0), c.int(1)) },
		"decode([BI)[B":           func(c *call) any { return c.decodeBase64(string(c.bytes(0)), c.int(1)) },
	})
	enc := func(flags int) javaFunc {
		return func(c *call) any { return c.vm.object("java/util/Base64$Encoder", base64Codec(flags)) }
	}
	dec := func(flags int) javaFunc {
		return func(c *call) any { return c.vm.object("java/util/Base64$Decoder", base64Codec(flags)) }
	}
	defineStatic("java/util/Base64", map[string]javaFunc{
		"getEncoder()Ljava/util/Base64$Encoder;":    enc(b64NoWrap),
		"getUrlEncoder()Ljava/util/Base64$Encoder;": enc(b64NoWrap | b64URL),
		"getDecoder()Ljava/util/Base64$Decoder;":    dec(0),
		"getUrlDecoder()Ljava/util/Base64$Decoder;": dec(b64URL),
	})
	codec := func(c *call) int { return int(c.recv.Value.(base64Codec)) }
	define("Base64", map[string]javaFunc{
		"encodeToString([B)" + S: func(c *call) any { return c.vm.str(encodeBase64(c.bytes(0), codec(c))) },
		"encode([B)[B":           func(c *call) any { return c.vm.byteArray([]byte(encodeBase64(c.bytes(0), codec(c)))) },
		"decode(" + S + ")[B":    func(c *call) any { return c.decodeBase64(c.str(0), codec(c)) },
		"decode([B)[B":           func(c *call) any { return c.decodeBase64(string(c.bytes(0)), codec(c)) },
	})

	defineStatic("java/util/zip/CRC32", map[string]javaFunc{"<init>()V": func(*call) any { return &Checksum{} }})
	sum := func(c *call, b []byte) any {
		s := c.recv.Value.(*Checksum)
		s.v = crc32.Update(s.v, crc32.IEEETable, b)
		return nil
	}
	define("CRC32", map[string]javaFunc{
		"update([B)V":   func(c *call) any { return sum(c, c.bytes(0)) },
		"update([BII)V": func(c *call) any { return sum(c, c.region(0)) },
		"update(I)V":    func(c *call) any { return sum(c, []byte{byte(c.int(0))}) },
		"getValue()J":   func(c *call) any { return int64(c.recv.Value.(*Checksum).v) },
		"reset()V":      func(c *call) any { c.recv.Value.(*Checksum).v = 0; return nil },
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

// Date is the payload of a java.util.Date: milliseconds since 1970.
type Date int64

func (Date) javaKind() string { return "Date" }

// NewDate makes a java.util.Date.
func NewDate(vm *VM, t time.Time) *Object { return vm.object("java/util/Date", Date(t.UnixMilli())) }

// Locale is the payload of a java.util.Locale.
type Locale struct{ Language, Country string }

func (Locale) javaKind() string { return "Locale" }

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

type base64Codec int

func (base64Codec) javaKind() string { return "Base64" }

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
