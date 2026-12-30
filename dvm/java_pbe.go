package dvm

import (
	"bytes"
	"slices"
	"strings"
)

// The secret keys of javax.crypto: KeyGenerator, SecretKeyFactory and their
// specifications.

// pbeSpec is the payload of a PBEKeySpec, or of a PBEParameterSpec.
type pbeSpec struct {
	key      bool
	password []uint16
	cleared  bool
	salt     []byte
	count    int
	bits     int
	iv       *Object
}

func (p *pbeSpec) javaKind() string {
	if p.key {
		return "PBEKeySpec"
	}
	return "PBEParameterSpec"
}
func (p *pbeSpec) cloneWith(c cloner) any { cp := *p; cp.iv = c.object(p.iv); return &cp }

// desSpec is the payload of a DESKeySpec or a DESedeKeySpec.
type desSpec struct {
	data   []byte
	triple bool
}

func (*desSpec) javaKind() string { return "DESKeySpec" }

func oddParity(b []byte) []byte {
	out := bytes.Clone(b)
	for i, v := range out {
		n := 0
		for x := v >> 1; x != 0; x >>= 1 {
			n += int(x & 1)
		}
		out[i] = v&^1 | byte(n&1^1)
	}
	return out
}

// weakDES are the keys that DESKeySpec.isWeak knows.
var weakDES = [][]byte{
	{1, 1, 1, 1, 1, 1, 1, 1}, {0xfe, 0xfe, 0xfe, 0xfe, 0xfe, 0xfe, 0xfe, 0xfe}, {0x1f, 0x1f, 0x1f, 0x1f, 0x0e, 0x0e, 0x0e, 0x0e}, {0xe0, 0xe0, 0xe0, 0xe0, 0xf1, 0xf1, 0xf1, 0xf1},
	{0x01, 0xfe, 0x01, 0xfe, 0x01, 0xfe, 0x01, 0xfe}, {0x1f, 0xe0, 0x1f, 0xe0, 0x0e, 0xf1, 0x0e, 0xf1}, {0x01, 0xe0, 0x01, 0xe0, 0x01, 0xf1, 0x01, 0xf1}, {0x1f, 0xfe, 0x1f, 0xfe, 0x0e, 0xfe, 0x0e, 0xfe},
	{0x01, 0x1f, 0x01, 0x1f, 0x01, 0x0e, 0x01, 0x0e}, {0xe0, 0xfe, 0xe0, 0xfe, 0xf1, 0xfe, 0xf1, 0xfe}, {0xfe, 0x01, 0xfe, 0x01, 0xfe, 0x01, 0xfe, 0x01}, {0xe0, 0x1f, 0xe0, 0x1f, 0xf1, 0x0e, 0xf1, 0x0e},
	{0xe0, 0x01, 0xe0, 0x01, 0xf1, 0x01, 0xf1, 0x01}, {0xfe, 0x1f, 0xfe, 0x1f, 0xfe, 0x0e, 0xfe, 0x0e}, {0x1f, 0x01, 0x1f, 0x01, 0x0e, 0x01, 0x0e, 0x01}, {0xfe, 0xe0, 0xfe, 0xe0, 0xfe, 0xf1, 0xfe, 0xf1}}

// keyGenerator is the payload of a javax.crypto.KeyGenerator.
type keyGenerator struct {
	provider string
	alg      string
	bits     int
}

func (*keyGenerator) javaKind() string       { return "KeyGenerator" }
func (g *keyGenerator) cloneWith(cloner) any { c := *g; return &c }

// secretFactory is the payload of a SecretKeyFactory: its algorithm.
type secretFactory string

func (secretFactory) javaKind() string { return "SecretKeyFactory" }

// keySizes are those that a KeyGenerator begins with, in bits.
var keySizes = map[string]int{"AES": 128, "DES": 56, "DESEDE": 168, "TRIPLEDES": 168, "ARC4": 128, "RC4": 128, "BLOWFISH": 128, "CHACHA20": 256, "RC2": 128,
	"HMACMD5": 128, "HMACSHA1": 160, "HMACSHA224": 224, "HMACSHA256": 256, "HMACSHA384": 384, "HMACSHA512": 512}

func init() {
	const (
		S    = "Ljava/lang/String;"
		SR   = "Ljava/security/SecureRandom;"
		APS  = "Ljava/security/spec/AlgorithmParameterSpec;"
		SK   = "Ljavax/crypto/SecretKey;"
		KS   = "Ljava/security/spec/KeySpec;"
		exSp = "java/security/spec/InvalidKeySpecException"
		exNo = "java/security/NoSuchAlgorithmException"
	)
	// ---- specifications
	pbe := func(c *call) *pbeSpec { return c.recv.Value.(*pbeSpec) }
	defineStatic("javax/crypto/spec/PBEKeySpec", map[string]javaFunc{
		"<init>([C)V": func(c *call) any {
			if c.obj(0) == nil {
				return &pbeSpec{key: true}
			}
			return &pbeSpec{key: true, password: slices.Clone(c.chars(0))}
		},
		"<init>([C[BI)V":  func(c *call) any { return newPBEKeySpec(c) },
		"<init>([C[BII)V": func(c *call) any { return newPBEKeySpec(c) },
	})
	define("PBEKeySpec", map[string]javaFunc{
		"clearPassword()V": func(c *call) any { pbe(c).password, pbe(c).cleared = nil, true; return nil },
		"getPassword()[C": func(c *call) any {
			if pbe(c).cleared {
				return c.throwf(exIllegalState, "password has been cleared")
			}
			return c.vm.object("[C", slices.Clone(pbe(c).password))
		},
		"getSalt()[B": func(c *call) any {
			if pbe(c).salt == nil {
				return nil
			}
			return c.vm.byteArray(bytes.Clone(pbe(c).salt))
		},
		"getIterationCount()I": func(c *call) any { return int32(pbe(c).count) },
		"getKeyLength()I":      func(c *call) any { return int32(pbe(c).bits) },
	})
	params := func(c *call) any {
		if c.obj(0) == nil {
			c.null = true
			return nil
		}
		p := &pbeSpec{salt: bytes.Clone(c.bytes(0)), count: c.int(1)}
		if c.args.Len() > 2 {
			p.iv = c.obj(2)
		}
		return p
	}
	defineStatic("javax/crypto/spec/PBEParameterSpec", map[string]javaFunc{"<init>([BI)V": params, "<init>([BI" + APS + ")V": params})
	define("PBEParameterSpec", map[string]javaFunc{
		"getSalt()[B":              func(c *call) any { return c.vm.byteArray(bytes.Clone(pbe(c).salt)) },
		"getIterationCount()I":     func(c *call) any { return int32(pbe(c).count) },
		"getParameterSpec()" + APS: func(c *call) any { return pbe(c).iv },
	})
	desKey := func(size int, name string) javaFunc {
		return func(c *call) any {
			b, at := c.bytes(0), 0
			if c.args.Len() > 1 {
				at = c.int(1)
			}
			if c.threw() {
				return nil
			}
			if len(b)-at < size {
				return c.throwf(exKey, "Wrong key size")
			}
			return &desSpec{bytes.Clone(b[at : at+size]), size == 24}
		}
	}
	defineStatic("javax/crypto/spec/DESKeySpec", map[string]javaFunc{"<init>([B)V": desKey(8, "DES"), "<init>([BI)V": desKey(8, "DES"),
		"isParityAdjusted([BI)Z": func(c *call) any { return parityAdjusted(c, 8) },
		"isWeak([BI)Z": func(c *call) any {
			b, at := c.bytes(0), c.int(1)
			if c.threw() {
				return nil
			}
			if len(b)-at < 8 {
				return c.throwf(exKey, "Wrong key size")
			}
			for _, w := range weakDES {
				if bytes.Equal(w, b[at:at+8]) {
					return true
				}
			}
			return false
		},
	})
	defineStatic("javax/crypto/spec/DESedeKeySpec", map[string]javaFunc{"<init>([B)V": desKey(24, "DESede"), "<init>([BI)V": desKey(24, "DESede"),
		"isParityAdjusted([BI)Z": func(c *call) any { return parityAdjusted(c, 24) }})
	define("DESKeySpec", map[string]javaFunc{"getKey()[B": func(c *call) any { return c.vm.byteArray(bytes.Clone(c.recv.Value.(*desSpec).data)) }})
	statics["javax/crypto/spec/GCMParameterSpec-><init>(I[BII)V"] = func(c *call) any {
		iv := c.region(1)
		if c.threw() {
			return nil
		}
		return &IV{data: bytes.Clone(iv), tagBits: c.int(0)}
	}
	statics["javax/crypto/spec/ChaCha20ParameterSpec-><init>([BI)V"] = func(c *call) any {
		if len(c.bytes(0)) != 12 && !c.threw() {
			return c.throwf(exIllegal, "Nonce must be 12-bytes in length")
		}
		return &IV{data: bytes.Clone(c.bytes(0)), counter: uint32(c.int(1))}
	}
	methods["IV.getTLen()I"] = func(c *call) any { return int32(c.recv.Value.(*IV).tagBits) }

	// ---- KeyGenerator
	getInstance := func(class string, make func(c *call, name string) any) {
		get := func(c *call) any {
			name := c.str(0)
			if c.threw() {
				return nil
			}
			v := make(c, name)
			if c.threw() {
				return nil
			}
			if v == nil {
				return c.throwf(exNo, "%s %s not available", name, class[strings.LastIndexByte(class, '/')+1:])
			}
			return c.vm.object(class, v)
		}
		statics[class+"->getInstance("+S+")L"+class+";"] = get
		statics[class+"->getInstance("+S+S+")L"+class+";"] = func(c *call) any {
			if c.unknown = !knownProvider(c.str(1)); c.unknown || !c.checkProvider("javax/crypto/Cipher", c.str(0), c.str(1)) {
				return nil
			}
			return get(c)
		}
	}
	getInstance("javax/crypto/KeyGenerator", func(_ *call, name string) any {
		key := strings.ReplaceAll(strings.ToUpper(name), "-", "")
		if n := keySizes[strings.Replace(key, "HMAC/", "HMAC", 1)]; n > 0 {
			return &keyGenerator{alg: name, bits: n}
		}
		return nil
	})
	size := func(c *call) any {
		g, n := c.recv.Value.(*keyGenerator), c.int(0)
		bad := false
		switch strings.ToUpper(g.alg) {
		case "AES":
			bad = n != 128 && n != 192 && n != 256
		case "DES":
			bad = n != 56 && n != 64
		case "DESEDE":
			bad = n != 112 && n != 168 && n != 128 && n != 192
		case "CHACHA20":
			bad = n != 256
		default:
			bad = n <= 0
		}
		if bad {
			return c.throwf("java/security/InvalidParameterException", "Key size must be either 128, 192, or 256 bits")
		}
		g.bits = n
		return nil
	}
	nothing := func(*call) any { return nil }
	bySpec := func(c *call) any {
		return c.throwf(exParameter, "No KeyGenerator implementation for given AlgorithmParameterSpec")
	}
	define("KeyGenerator", map[string]javaFunc{
		"init(I)V": size, "init(I" + SR + ")V": size, "init(" + SR + ")V": nothing, "init(" + APS + ")V": bySpec, "init(" + APS + SR + ")V": bySpec,
		"getAlgorithm()" + S: func(c *call) any { return c.vm.str(c.recv.Value.(*keyGenerator).alg) },
		"generateKey()" + SK: func(c *call) any {
			g := c.recv.Value.(*keyGenerator)
			if c.unknown = c.vm.host.Random == nil; c.unknown {
				return nil
			}
			n := (g.bits + 7) / 8
			switch strings.ToUpper(g.alg) {
			case "DES":
				n = 8
			case "DESEDE", "TRIPLEDES":
				n = 24
			}
			b := make([]byte, n)
			c.vm.host.Random(b)
			if n := strings.ToUpper(g.alg); n == "DES" || n == "DESEDE" || n == "TRIPLEDES" {
				if b = oddParity(b); g.bits == 112 || g.bits == 128 {
					copy(b[16:], b[:8])
				}
			}
			return c.vm.object("javax/crypto/spec/SecretKeySpec", &Key{alg: g.alg, data: b})
		},
	})

	// ---- SecretKeyFactory
	getInstance("javax/crypto/SecretKeyFactory", func(c *call, name string) any {
		switch up := strings.ToUpper(name); {
		case up == "DES" || up == "DESEDE" || up == "TRIPLEDES" || strings.HasPrefix(up, "PBKDF2WITHHMACSHA") && newHash(up[len("PBKDF2WITHHMAC"):]) != nil && (c.vm.modern() || up == "PBKDF2WITHHMACSHA1"):
			return secretFactory(name)
		case up == "PBKDF2WITHHMACSHA1AND8BIT" || up == "PBKDF2WITH8BIT" || up == "PBKDF2WITHHMACSHA1ANDUTF8" || up == "PBKDF2WITHASCII" || up == "PBKDF2WITHUTF8" || up == "PBKDF2WITHHMACMD5":
			return secretFactory(name)
		default:
			if s, ok := pbeSchemes[up]; ok && s.alg != "" {
				return secretFactory(name)
			}
			c.unknown = strings.HasPrefix(up, "PBE")
		}
		return nil
	})
	object := func(c *call, k *Key) any { return c.vm.object("javax/crypto/spec/SecretKeySpec", k) }
	define("SecretKeyFactory", map[string]javaFunc{
		"getAlgorithm()" + S: func(c *call) any { return c.vm.str(string(c.recv.Value.(secretFactory))) },
		"translateKey(" + SK + ")" + SK: func(c *call) any {
			if c.obj(0) == nil {
				return c.throwf(exKey, "Key is null")
			}
			return c.obj(0)
		},
		"generateSecret(" + KS + ")" + SK: func(c *call) any {
			name, o := string(c.recv.Value.(secretFactory)), c.obj(0)
			up := strings.ToUpper(name)
			if o == nil {
				return c.throwf(exSp, "Invalid KeySpec")
			}
			switch spec := o.Value.(type) {
			case *desSpec:
				if spec.triple == (up == "DES") {
					return c.throwf(exSp, "Invalid KeySpec")
				}
				return object(c, &Key{alg: name, data: bytes.Clone(spec.data)}) // a PC's makes the parity odd
			case *Key:
				if up == "DES" || up == "DESEDE" {
					return object(c, &Key{alg: name, data: bytes.Clone(spec.data)})
				}
			case *pbeSpec:
				if spec.cleared {
					return c.throwf(exIllegalState, "password has been cleared")
				}
				password := JavaString(spec.password)
				digest, isKDF := strings.CutPrefix(up, "PBKDF2WITH")
				if !isKDF {
					pass, _ := encodeCharset("US-ASCII", password)
					return object(c, &Key{alg: name, data: pass, pbe: true, password: password})
				}
				switch {
				case spec.salt == nil:
					return c.throwf(exSp, "missing required salt")
				case spec.count <= 0:
					return c.throwf(exSp, "positive iteration count required: %d", spec.count)
				case spec.bits <= 0:
					return c.throwf(exSp, "positive key length required: %d", spec.bits)
				case len(spec.password) == 0 && !c.vm.modern():
					return c.throwf(exIllegal, "password empty")
				}
				pass, _ := encodeCharset("UTF-8", password)
				hash := strings.TrimPrefix(digest, "HMAC")
				if strings.HasSuffix(digest, "8BIT") || digest == "ASCII" {
					hash, pass = "SHA1", pass[:0]
					for _, u := range spec.password {
						pass = append(pass, byte(u))
					}
				} else if digest == "UTF8" || digest == "HMACSHA1ANDUTF8" {
					hash = "SHA1"
				}
				return object(c, &Key{alg: name, data: pbkdf2(hash, pass, spec.salt, spec.count, (spec.bits+7)/8)})
			}
			return c.throwf(exSp, "Invalid KeySpec")
		},
		"getKeySpec(" + SK + "Ljava/lang/Class;)" + KS: func(c *call) any {
			o, cls := c.obj(0), c.obj(1)
			if o == nil || cls == nil {
				return c.throwf(exSp, "keySpec parameter is null")
			}
			k, ok := o.Value.(*Key)
			class, ok2 := cls.Value.(*Class)
			if c.unknown = !ok || !ok2; c.unknown {
				return nil
			}
			switch class.Name {
			case "javax/crypto/spec/SecretKeySpec":
				return object(c, &Key{alg: string(c.recv.Value.(secretFactory)), data: bytes.Clone(k.data)})
			case "javax/crypto/spec/DESKeySpec":
				return c.vm.object(class.Name, &desSpec{k.data[:8], false})
			case "javax/crypto/spec/DESedeKeySpec":
				return c.vm.object(class.Name, &desSpec{k.data, true})
			}
			return c.throwf(exSp, "Invalid KeySpec")
		},
	})
}

func newPBEKeySpec(c *call) any {
	salt := c.bytes(1)
	if c.obj(1) == nil {
		return c.throwf("java/lang/NullPointerException", "the salt parameter must be non-null")
	}
	p := &pbeSpec{key: true, salt: bytes.Clone(salt), count: c.int(2)}
	if c.obj(0) != nil {
		p.password = slices.Clone(c.chars(0))
	}
	if c.args.Len() > 3 {
		if p.bits = c.int(3); p.bits <= 0 {
			return c.throwf(exIllegal, "invalid keyLength value")
		}
	}
	switch {
	case len(salt) == 0:
		return c.throwf(exIllegal, "the salt parameter must not be empty")
	case p.count <= 0:
		return c.throwf(exIllegal, "invalid iterationCount value")
	}
	return p
}

func parityAdjusted(c *call, size int) any {
	b, at := c.bytes(0), c.int(1)
	if c.obj(0) == nil {
		return c.throwf(exKey, "null key")
	}
	if len(b)-at < size {
		return c.throwf(exKey, "Wrong key size")
	}
	return bytes.Equal(oddParity(b[at:at+size]), b[at:at+size])
}
