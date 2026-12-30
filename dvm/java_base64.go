package dvm

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"strings"
)

// base64Codec is the payload of a java.util.Base64.Encoder or Decoder. They are stricter
// than android.util.Base64.
type base64Codec struct {
	decoder, url, mime, bare bool // bare: without padding
	line                     int
	eol                      string
}

func (base64Codec) javaKind() string { return "Base64" }

func (b base64Codec) alphabet() *base64.Encoding {
	e := base64.StdEncoding
	if b.url {
		e = base64.URLEncoding
	}
	if b.bare {
		e = e.WithPadding(base64.NoPadding)
	}
	return e
}

func (b base64Codec) encode(in []byte) string {
	s := b.alphabet().EncodeToString(in)
	if b.line == 0 {
		return s
	}
	var out strings.Builder
	for len(s) > b.line {
		out.WriteString(s[:b.line] + b.eol)
		s = s[b.line:]
	}
	return out.String() + s
}

// decode is Decoder.decode0, with its complaints.
func (b base64Codec) decode(in []byte) (out []byte, why string) {
	const std, url = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/", "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	letters := std
	if b.url {
		letters = url
	}
	if len(in) == 1 && !b.mime {
		return nil, "Input byte[] should at least have 2 bytes for base64 bytes"
	}
	bits, shift, i := 0, 18, 0
	for i < len(in) {
		c := in[i]
		i++
		v := letterOf(letters, c)
		if v < 0 {
			if c == '=' {
				if shift == 6 && (i == len(in) || in[i] != '=') || shift == 18 {
					return nil, "Input byte array has wrong 4-byte ending unit"
				}
				if shift == 6 {
					i++
				}
				break
			}
			if b.mime {
				continue
			}
			return nil, fmt.Sprintf("Illegal base64 character %x", int8(c))
		}
		bits |= v << shift
		if shift -= 6; shift < 0 {
			out = append(out, byte(bits>>16), byte(bits>>8), byte(bits))
			bits, shift = 0, 18
		}
	}
	switch shift {
	case 6:
		out = append(out, byte(bits>>16))
	case 0:
		out = append(out, byte(bits>>16), byte(bits>>8))
	case 12:
		return nil, "Last unit does not have enough valid bits"
	}
	for ; i < len(in); i++ {
		if !b.mime {
			return nil, fmt.Sprintf("Input byte array has incorrect ending byte at %d", i)
		} else if letterOf(letters, in[i]) >= 0 {
			return nil, fmt.Sprintf("Input byte array has incorrect ending byte at %d", i+1)
		}
	}
	if out == nil {
		out = []byte{}
	}
	return out, ""
}

func letterOf(letters string, c byte) int { return strings.IndexByte(letters, c) }

func init() {
	const (
		S  = "Ljava/lang/String;"
		B  = "java/util/Base64"
		En = "L" + B + "$Encoder;"
		De = "L" + B + "$Decoder;"
		PB = "Ljava/nio/ByteBuffer;"
		IS = "Ljava/io/InputStream;"
	)
	one := func(b base64Codec) javaFunc {
		return func(c *call) any {
			return c.vm.object(B+map[bool]string{true: "$Decoder", false: "$Encoder"}[b.decoder], b)
		}
	}
	defineStatic(B, map[string]javaFunc{
		"getEncoder()" + En:     one(base64Codec{}),
		"getUrlEncoder()" + En:  one(base64Codec{url: true}),
		"getMimeEncoder()" + En: one(base64Codec{line: 76, eol: "\r\n"}),
		"getDecoder()" + De:     one(base64Codec{decoder: true}),
		"getUrlDecoder()" + De:  one(base64Codec{decoder: true, url: true}),
		"getMimeDecoder()" + De: one(base64Codec{decoder: true, mime: true}),
		"getMimeEncoder(I[B)" + En: func(c *call) any {
			n, eol := c.int(0), c.bytes(1)
			if c.threw() {
				return nil
			}
			for _, b := range eol {
				if letterOf("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/=", b) >= 0 {
					return c.throwf(exIllegal, "Illegal base64 line separator character 0x%x", b)
				}
			}
			if n &^= 3; n <= 0 {
				return c.vm.object(B+"$Encoder", base64Codec{})
			}
			return c.vm.object(B+"$Encoder", base64Codec{line: n, eol: string(eol)})
		},
	})
	codec := func(c *call) base64Codec { return c.recv.Value.(base64Codec) }
	decoded := func(c *call, in []byte) []byte {
		if c.threw() {
			return nil
		}
		out, why := codec(c).decode(in)
		if why != "" {
			c.throwf(exIllegal, "%s", why)
		}
		return out
	}
	array := func(c *call, b []byte) any {
		if c.threw() {
			return nil
		}
		return c.vm.byteArray(b)
	}
	into := func(c *call, b []byte) any {
		if c.threw() {
			return nil
		}
		if out := c.bytes(1); !c.threw() && len(out) >= len(b) {
			return int32(copy(out, b))
		}
		return c.throwf(exIllegal, "%s", map[bool]string{true: "Output byte array is too small for decoding all input bytes", false: "Output byte array is too small for encoding all input bytes"}[codec(c).decoder])
	}
	define("Base64", map[string]javaFunc{
		"encodeToString([B)" + S: func(c *call) any {
			b := c.bytes(0)
			if c.threw() {
				return nil
			}
			return c.vm.str(codec(c).encode(b))
		},
		"encode([B)[B":  func(c *call) any { return array(c, []byte(codec(c).encode(c.bytes(0)))) },
		"encode([B[B)I": func(c *call) any { return into(c, []byte(codec(c).encode(c.bytes(0)))) },
		"decode([B[B)I": func(c *call) any { return into(c, decoded(c, c.bytes(0))) },
		"decode([B)[B":  func(c *call) any { return array(c, decoded(c, c.bytes(0))) },
		"decode(" + S + ")[B": func(c *call) any {
			b, _ := encodeCharset("ISO-8859-1", c.str(0))
			return array(c, decoded(c, b))
		},
		"encode(" + PB + ")" + PB: func(c *call) any {
			b := []byte(codec(c).encode(c.takeBuffer(0)))
			if c.threw() {
				return nil
			}
			return c.wrapped(b)
		},
		"decode(" + PB + ")" + PB: func(c *call) any {
			b := decoded(c, c.takeBuffer(0))
			if c.threw() {
				return nil
			}
			return c.wrapped(b)
		},
		"withoutPadding()" + En: func(c *call) any {
			b := codec(c)
			b.bare = true
			return c.vm.object(B+"$Encoder", b)
		},
		"wrap(" + IS + ")" + IS: func(c *call) any { // all at once: nobody sees when it reads
			b := decoded(c, bytes.TrimSpace(c.pullAll(c.obj(0))))
			if c.threw() {
				return nil
			}
			return NewInputStream(c.vm, b)
		},
	})
}

// wrapped is ByteBuffer.wrap of what a method made.
func (c *call) wrapped(b []byte) any {
	r := c.vm.Box(c.vm.byteArray(b))
	defer c.vm.Release(r)
	o, ok := c.vm.CallJava(nil, "java/nio/ByteBuffer->wrap([B)Ljava/nio/ByteBuffer;", NewVaList(c.vm, []uint64{uint64(uint32(r))}))
	c.unknown = c.unknown || !ok
	return o
}

// Small things that the other files leave out.
func init() {
	const (
		B   = "Ljava/math/BigInteger;"
		S   = "Ljava/lang/String;"
		APS = "Ljava/security/spec/AlgorithmParameterSpec;"
		sp  = "java/security/spec/"
	)
	methods["UUID.compareTo(Ljava/util/UUID;)I"] = func(c *call) any {
		if c.null = c.obj(0) == nil; c.null {
			return nil
		}
		a, b := c.recv.Value.(UUID), UUID{}
		var ok bool
		if b, ok = c.obj(0).Value.(UUID); !ok {
			c.unknown = true
			return nil
		}
		switch {
		case a == b:
			return int32(0)
		case a.high() < b.high() || a.high() == b.high() && a.low() < b.low():
			return int32(-1)
		}
		return int32(1)
	}
	for class, n := range map[string]int{"RSAPublicKeySpec": 2, "RSAPrivateKeySpec": 2, "RSAPrivateCrtKeySpec": 8} {
		plain := sp + class + "-><init>(" + strings.Repeat(B, n) + ")V"
		statics[sp+class+"-><init>("+strings.Repeat(B, n)+APS+")V"] = func(c *call) any {
			if c.unknown = c.obj(n) != nil; c.unknown {
				return nil
			}
			return statics[plain](c)
		}
	}
	methods["RSAKey.getParams()"+APS] = func(*call) any { return nil }
	for class, format := range map[string]string{"X509": "X.509", "PKCS8": "PKCS#8"} {
		statics[sp+class+"EncodedKeySpec-><init>([B"+S+")V"] = func(c *call) any {
			if c.null = c.obj(1) == nil; c.null {
				return nil
			}
			return &encodedKey{format, bytes.Clone(c.bytes(0))}
		}
	}
	valueOf := func(buffer string) {
		statics["java/util/BitSet->valueOf(Ljava/nio/"+buffer+";)Ljava/util/BitSet;"] = func(c *call) any {
			b := c.nio(0)
			if c.threw() {
				return nil
			}
			var raw []byte
			for i := b.pos; i < b.limit; i++ {
				switch v := b.get(c.vm, i).(type) {
				case int8:
					raw = append(raw, byte(v))
				case int64:
					raw = binary.LittleEndian.AppendUint64(raw, uint64(v))
				}
			}
			r := c.vm.Box(c.vm.byteArray(raw))
			defer c.vm.Release(r)
			o, ok := c.vm.CallJava(nil, "java/util/BitSet->valueOf([B)Ljava/util/BitSet;", NewVaList(c.vm, []uint64{uint64(uint32(r))}))
			c.unknown = !ok
			return o
		}
	}
	valueOf("ByteBuffer")
	valueOf("LongBuffer")
}
