package dvm

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/des"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"errors"
	"fmt"
	"hash"
	"regexp"
	"strings"
)

// Digest is the payload of a MessageDigest, or with a key of a Mac. It keeps the
// input rather than the hash state, which is easy to snapshot.
type Digest struct {
	alg  string
	mac  bool
	key  []byte
	data []byte
}

func (d *Digest) javaKind() string {
	if d.mac {
		return "Mac"
	}
	return "MessageDigest"
}
func (d *Digest) cloneWith(cloner) any { c := *d; c.data = bytes.Clone(d.data); return &c }

func newHash(alg string) func() hash.Hash {
	switch strings.ReplaceAll(strings.ToUpper(alg), "-", "") {
	case "MD5":
		return md5.New
	case "SHA", "SHA1":
		return sha1.New
	case "SHA224":
		return sha256.New224
	case "SHA256":
		return sha256.New
	case "SHA384":
		return sha512.New384
	case "SHA512":
		return sha512.New
	}
	return nil
}

func (d *Digest) sum() []byte {
	h := newHash(strings.TrimPrefix(strings.ToUpper(d.alg), "HMAC"))
	x := h()
	if d.mac {
		x = hmac.New(h, d.key)
	}
	x.Write(d.data)
	d.data = nil
	return x.Sum(nil)
}

// Key is the payload of a SecretKeySpec.
type Key struct {
	alg  string
	data []byte
}

func (*Key) javaKind() string { return "Key" }

// IV is the payload of an IvParameterSpec or GCMParameterSpec.
type IV struct {
	data    []byte
	tagBits int // GCM
}

func (*IV) javaKind() string { return "IV" }

// Cipher is the payload of a javax.crypto.Cipher.
type Cipher struct {
	name            string // as given to getInstance
	alg, mode, pad  string
	encrypt, inited bool
	key, iv         []byte
	tagBits         int
	aad, data       []byte

	opmode int  // as given to init
	modern bool // of a version whose exceptions are those of java_conscrypt.go
	spent  bool // in those, GCM encrypts once with a key and an IV
	rsa    *rsaCipher
}

// rsaCipher is what a Cipher of RSA has instead. PKCS #1 and no padding are of
// Android 6's first provider, conscrypt; OAEP and plain "RSA", which there is without
// padding, of the second, BouncyCastle, and that shows in the exceptions.
type rsaCipher struct {
	bc  bool
	odd bool   // OAEP with a digest by another name than its usual one
	pad string // "", "PKCS1" or "OAEP"
	paddingSpec
	key *RSAKey
}

var oaepName = regexp.MustCompile(`^OAEP(?:WITH(MD5|SHA-?(?:1|224|256|384|512))ANDMGF1)?PADDING$`)

// newRSACipher understands a transformation that starts with RSA.
func newRSACipher(name string, parts []string, provider string) *Cipher {
	r := &rsaCipher{bc: provider == "BC"}
	switch {
	case len(parts) == 1:
		r.bc = true
	case len(parts) != 3 || parts[1] != "ECB" && parts[1] != "NONE":
		return nil
	case parts[2] == "NOPADDING":
	case parts[2] == "PKCS1PADDING":
		r.pad = "PKCS1"
	default:
		m := oaepName.FindStringSubmatch(parts[2])
		if m == nil {
			return nil
		}
		if r.bc, r.pad, r.digest = true, "OAEP", m[1]; r.digest == "" {
			r.digest = "SHA1"
		}
		r.odd = m[1] != "" && !strings.Contains(m[1], "-")
		r.mgf = r.digest // a PC's Java has SHA-1 here, whatever the digest
	}
	return &Cipher{name: name, alg: "RSA", rsa: r}
}

// room is how much one operation takes.
func (r *rsaCipher) room(encrypt bool) int {
	switch size := r.key.size(); {
	case !encrypt || r.pad == "":
		return size
	case r.pad == "OAEP":
		return size - 2*newHash(r.digest)().Size() - 2
	default:
		return size - 11
	}
}

// finish encrypts or decrypts. The error names the Java exception.
func (r *rsaCipher) finish(in []byte, encrypt bool, random func([]byte)) (out []byte, class string, err error) {
	size := r.key.size()
	if room := r.room(encrypt); r.bc && len(in) > room {
		return nil, "java/lang/ArrayIndexOutOfBoundsException", errors.New("too much data for RSA block")
	} else if len(in) > size {
		return nil, "javax/crypto/IllegalBlockSizeException", fmt.Errorf("input must be under %d bytes", size)
	} else if len(in) > room {
		return nil, "java/lang/RuntimeException", errors.New("DATA_TOO_LARGE_FOR_KEY_SIZE")
	}
	tooLarge := "java/security/SignatureException"
	if r.bc {
		tooLarge = "com/android/org/bouncycastle/crypto/DataLengthException"
	}
	if encrypt {
		switch {
		case r.pad == "PKCS1" && r.key.private:
			in = padPKCS1(in, size, nil)
		case r.pad == "PKCS1":
			in = padPKCS1(in, size, random)
		case r.pad == "OAEP":
			in = padOAEP(in, size, newHash(r.digest)(), newHash(r.mgf)(), r.label, random)
		}
		out, err = r.key.crypt(in)
		return out, tooLarge, err
	}
	if len(in) != size && r.pad != "" && !r.bc {
		return nil, "java/lang/RuntimeException", errors.New("DATA_LEN_NOT_EQUAL_TO_MOD_LEN")
	}
	if out, err = r.key.crypt(in); err != nil {
		if !r.bc {
			tooLarge = "javax/crypto/IllegalBlockSizeException"
		}
		return nil, tooLarge, err
	}
	switch {
	case r.pad == "PKCS1":
		out, err = unpadPKCS1(out, r.key.private)
	case r.pad == "OAEP":
		out, err = unpadOAEP(out, newHash(r.digest)(), newHash(r.mgf)(), r.label)
	case r.bc:
		out = bytes.TrimLeft(out, "\x00")
	}
	return out, "javax/crypto/BadPaddingException", err
}

func (*Cipher) javaKind() string { return "Cipher" }
func (x *Cipher) cloneWith(cloner) any {
	c := *x
	c.data, c.aad = bytes.Clone(x.data), bytes.Clone(x.aad)
	return &c
}

func (x *Cipher) block() (cipher.Block, error) {
	switch x.alg {
	case "DES":
		return des.NewCipher(x.key)
	case "DESEDE":
		return des.NewTripleDESCipher(x.key)
	}
	return aes.NewCipher(x.key)
}

// finish runs the whole operation. The error names the Java exception.
func (x *Cipher) finish(random func([]byte)) (out []byte, class string, err error) {
	in := x.data
	x.data = nil
	if x.rsa != nil && x.modern {
		out, keep, wrong := x.rsa.finishModern(in, x.encrypt, random)
		if keep {
			x.data = in
		}
		if wrong != nil {
			return nil, wrong.class, wrong.error
		}
		return out, "", nil
	}
	if x.modern {
		defer func() {
			if err == nil {
				return
			}
			wrong := x.badData(class == exBlockSize || err == errShort)
			out = nil
			class, err = wrong.class, wrong.error
		}()
	}
	if x.rsa != nil {
		return x.rsa.finish(in, x.encrypt, random)
	}
	defer func() { x.aad = nil }()
	b, err := x.block()
	if err != nil {
		return nil, "java/security/InvalidKeyException", err
	}
	if x.mode == "GCM" {
		g, err := cipher.NewGCMWithNonceSize(b, len(x.iv))
		if err != nil {
			return nil, exParameter, err
		}
		tag := x.tagBits / 8 // the first bytes of the whole one
		if x.tagBits < 32 || x.tagBits > 128 || x.tagBits%8 != 0 {
			return nil, exParameter, fmt.Errorf("Invalid value for MAC size: %d", x.tagBits)
		}
		if x.encrypt {
			x.spent = true
			out = g.Seal(nil, x.iv, in, x.aad)
			return out[:len(in)+tag], "", nil
		}
		n := len(in) - tag
		if n < 0 {
			return nil, exTag, errShort
		}
		out = g.Seal(nil, x.iv, in[:n], nil)[:n] // the same operation both ways
		if whole := g.Seal(nil, x.iv, out, x.aad); subtle.ConstantTimeCompare(whole[n:n+tag], in[n:]) == 0 {
			return nil, exTag, errPadding
		}
		return out, "", nil
	}
	size := b.BlockSize()
	if x.modern && len(in) == 0 && !x.encrypt {
		if x.symmetricBC() {
			return nil, exBlockSize, errPadding
		}
		return []byte{}, "", nil
	}
	if x.mode == "CTR" {
		out = make([]byte, len(in))
		cipher.NewCTR(b, x.iv).XORKeyStream(out, in)
		return out, "", nil
	}
	padded := x.pad != "NOPADDING"
	if x.encrypt && padded {
		n := size - len(in)%size
		in = append(bytes.Clone(in), bytes.Repeat([]byte{byte(n)}, n)...)
	}
	if len(in)%size != 0 {
		return nil, "javax/crypto/IllegalBlockSizeException", fmt.Errorf("data not multiple of block length")
	}
	out = make([]byte, len(in))
	switch {
	case x.mode == "ECB":
		for i := 0; i < len(in); i += size {
			if x.encrypt {
				b.Encrypt(out[i:], in[i:])
			} else {
				b.Decrypt(out[i:], in[i:])
			}
		}
	case x.encrypt:
		cipher.NewCBCEncrypter(b, x.iv).CryptBlocks(out, in)
	default:
		cipher.NewCBCDecrypter(b, x.iv).CryptBlocks(out, in)
	}
	if !x.encrypt && padded && len(out) > 0 {
		n := int(out[len(out)-1])
		if n == 0 || n > size || !bytes.Equal(out[len(out)-n:], bytes.Repeat([]byte{byte(n)}, n)) {
			return nil, "javax/crypto/BadPaddingException", fmt.Errorf("pad block corrupted")
		}
		out = out[:len(out)-n]
	}
	return out, "", nil
}

func init() {
	const S = "Ljava/lang/String;"
	digest := func(c *call) *Digest { return c.recv.Value.(*Digest) }
	add := func(c *call, b []byte) any {
		if !c.threw() {
			digest(c).data = append(digest(c).data, b...)
		}
		return nil
	}
	sum := func(c *call) any {
		if c.threw() {
			return nil
		}
		if d := digest(c); d.mac && d.key == nil {
			c.vm.Throw("java/lang/IllegalStateException", "MAC not initialized")
			return nil
		}
		return c.vm.byteArray(digest(c).sum())
	}
	instance := func(class string, mac bool) javaFunc {
		return func(c *call) any {
			alg := c.str(0)
			if c.threw() {
				return nil
			}
			name := strings.ToUpper(alg)
			if c.unknown = mac && c.vm.modern() && (name == "AESCMAC" || strings.HasPrefix(name, "PBEWITHHMAC")); c.unknown {
				return nil // there are these too
			}
			if newHash(strings.TrimPrefix(name, "HMAC")) == nil || strings.HasPrefix(name, "HMAC") != mac {
				why := alg + " " + class[strings.LastIndexByte(class, '/')+1:] + " not available"
				if mac {
					why = "Algorithm " + alg + " not available"
				}
				c.vm.Throw("java/security/NoSuchAlgorithmException", why)
				return nil
			}
			return c.vm.object(class, &Digest{alg: alg, mac: mac})
		}
	}
	statics["java/security/MessageDigest->getInstance("+S+")Ljava/security/MessageDigest;"] = instance("java/security/MessageDigest", false)
	statics["javax/crypto/Mac->getInstance("+S+")Ljavax/crypto/Mac;"] = instance("javax/crypto/Mac", true)
	for class, get := range map[string]javaFunc{"java/security/MessageDigest": instance("java/security/MessageDigest", false), "javax/crypto/Mac": instance("javax/crypto/Mac", true)} {
		statics[class+"->getInstance("+S+S+")L"+class+";"] = func(c *call) any {
			if !c.checkProvider(class, c.str(0), c.str(1)) {
				return nil
			}
			if c.unknown = c.unknown || !knownProvider(c.str(1)); c.unknown {
				return nil
			}
			return get(c)
		}
	}
	statics["java/security/MessageDigest->isEqual([B[B)Z"] = func(c *call) any { return bytes.Equal(c.bytes(0), c.bytes(1)) }
	for _, kind := range []string{"MessageDigest", "Mac"} {
		define(kind, map[string]javaFunc{
			"update([B)V":        func(c *call) any { return add(c, c.bytes(0)) },
			"update([BII)V":      func(c *call) any { return add(c, c.region(0)) },
			"update(B)V":         func(c *call) any { return add(c, []byte{byte(c.int(0))}) },
			"reset()V":           func(c *call) any { digest(c).data = nil; return nil },
			"getAlgorithm()" + S: func(c *call) any { return c.vm.str(digest(c).alg) },
		})
	}
	define("MessageDigest", map[string]javaFunc{
		"digest()[B":         sum,
		"digest([B)[B":       func(c *call) any { add(c, c.bytes(0)); return sum(c) },
		"getDigestLength()I": func(c *call) any { return int32(newHash(digest(c).alg)().Size()) },
	})
	key := func(c *call, i int) *Key {
		o := c.obj(i)
		if o == nil {
			c.null = true
			return &Key{}
		}
		k, ok := o.Value.(*Key)
		if !ok {
			c.unknown = true
			return &Key{}
		}
		return k
	}
	define("Mac", map[string]javaFunc{
		"init(Ljava/security/Key;)V": func(c *call) any {
			if k := key(c, 0); !c.threw() {
				digest(c).key, digest(c).data = k.data, nil
			}
			return nil
		},
		"doFinal()[B":     sum,
		"doFinal([B)[B":   func(c *call) any { add(c, c.bytes(0)); return sum(c) },
		"getMacLength()I": func(c *call) any { return int32(newHash(digest(c).alg[4:])().Size()) },
	})

	defineStatic("javax/crypto/spec/SecretKeySpec", map[string]javaFunc{
		"<init>([B" + S + ")V":   func(c *call) any { return newKey(c, c.bytes(0), c.str(1)) },
		"<init>([BII" + S + ")V": func(c *call) any { return newKey(c, c.region(0), c.str(3)) },
	})
	define("Key", map[string]javaFunc{
		"getEncoded()[B":     func(c *call) any { return c.vm.byteArray(bytes.Clone(c.recv.Value.(*Key).data)) },
		"getAlgorithm()" + S: func(c *call) any { return c.vm.str(c.recv.Value.(*Key).alg) },
		"getFormat()" + S:    func(c *call) any { return c.vm.str("RAW") },
	})
	statics["javax/crypto/spec/IvParameterSpec-><init>([B)V"] = func(c *call) any { return &IV{data: bytes.Clone(c.bytes(0))} }
	statics["javax/crypto/spec/IvParameterSpec-><init>([BII)V"] = func(c *call) any { return &IV{data: bytes.Clone(c.region(0))} }
	statics["javax/crypto/spec/GCMParameterSpec-><init>(I[B)V"] = func(c *call) any {
		return &IV{data: bytes.Clone(c.bytes(1)), tagBits: c.int(0)}
	}
	methods["IV.getIV()[B"] = func(c *call) any { return c.vm.byteArray(bytes.Clone(c.recv.Value.(*IV).data)) }

	getCipher := func(c *call, provider string) any {
		name := c.str(0)
		if c.threw() {
			return nil
		}
		p := strings.Split(strings.ToUpper(name), "/")
		if p[0] == "RSA" {
			if x := newRSACipher(name, p, provider); x != nil {
				x.modern = c.vm.modern()
				return c.vm.object("javax/crypto/Cipher", x)
			}
			c.unknown = true
			return nil
		}
		if len(p) == 1 {
			p = append(p, "ECB", "PKCS5PADDING")
		}
		x := &Cipher{name: name, alg: p[0], tagBits: 128, modern: c.vm.modern()}
		if len(p) == 3 {
			x.mode, x.pad = p[1], p[2]
		}
		known := x.alg == "AES" || x.alg == "DES" || x.alg == "DESEDE"
		switch x.mode {
		case "ECB", "CBC", "CTR":
		case "GCM":
			known = known && x.alg == "AES"
		default:
			known = false
		}
		if !known || x.pad != "NOPADDING" && x.pad != "PKCS5PADDING" && x.pad != "PKCS7PADDING" {
			c.unknown = true // the handler's
			return nil
		}
		return c.vm.object("javax/crypto/Cipher", x)
	}
	statics["javax/crypto/Cipher->getInstance("+S+")Ljavax/crypto/Cipher;"] = func(c *call) any { return getCipher(c, "") }
	statics["javax/crypto/Cipher->getInstance("+S+S+")Ljavax/crypto/Cipher;"] = func(c *call) any {
		provider := c.str(1)
		if !c.checkProvider("javax/crypto/Cipher", c.str(0), provider) {
			return nil
		}
		if c.unknown = c.unknown || !knownProvider(provider); c.threw() {
			return nil
		}
		return getCipher(c, provider)
	}
	startRSA := func(c *call, x *Cipher, key *RSAKey, withSpec bool) any {
		spec := x.rsa.paddingSpec
		if withSpec && c.obj(2) != nil {
			p, ok := c.obj(2).Value.(*paddingSpec)
			if !ok && c.vm.modern() || x.rsa.pad != "OAEP" {
				why := "unknown param type: " + strings.ReplaceAll(c.obj(2).Class.Name, "/", ".")
				switch {
				case !c.vm.modern():
				case x.rsa.ofBC(x.name):
					why = strings.Replace(why, "param", "parameter", 1)
				case x.rsa.pad == "OAEP":
					why = "Only OAEPParameterSpec accepted in OAEP mode"
				}
				c.vm.Throw(exParameter, why)
				return nil
			}
			if c.unknown = !ok || p.pss || p.digest == ""; c.unknown {
				return nil
			}
			spec = *p
		}
		r := *x.rsa // a snapshot may share the old one
		r.key, r.paddingSpec = key, spec
		x.rsa, x.encrypt, x.inited, x.data = &r, x.opmode == 1 || x.opmode == 3, true, nil
		if x.modern {
			r.provider(x.name, x.encrypt)
		}
		return nil
	}
	start := func(c *call, withIV bool) any {
		x := c.recv.Value.(*Cipher)
		x.opmode = c.int(0)
		if x.rsa != nil {
			o := c.obj(1)
			if o == nil {
				c.null = true
				return nil
			}
			switch v := o.Value.(type) {
			case *RSAKey:
				return startRSA(c, x, v, withIV)
			case certificate:
				if k, err := certificateKey(v); err == nil {
					if k, ok := k.(*RSAKey); ok {
						return startRSA(c, x, k, false)
					}
				}
			case *ECKey, *Key:
				if x.modern {
					wrong := noProvider(x.name, o)
					c.vm.Throw(wrong.class, wrong.Error())
					return nil
				}
				c.vm.Throw("java/security/InvalidKeyException", "Need RSA private or public key")
				return nil
			}
			c.unknown = true
			return nil
		}
		if x.modern {
			var spec *Object
			if withIV {
				spec = c.obj(2)
			}
			x.encrypt, x.data, x.aad, x.spent = x.opmode == 1 || x.opmode == 3, nil, nil, false
			if c.unknown = c.vm.host.Random == nil && spec == nil && x.encrypt && x.mode != "ECB"; c.unknown {
				return nil
			}
			if wrong := x.startModern(c.obj(1), spec, c.vm.host.Random); wrong != nil {
				c.vm.Throw(wrong.class, wrong.Error())
				return nil
			}
			x.inited = true
			return nil
		}
		k := key(c, 1)
		if c.threw() {
			return nil
		}
		x.encrypt, x.inited, x.key, x.data, x.aad = x.opmode == 1 || x.opmode == 3, true, k.data, nil, nil
		if b, err := x.block(); err != nil {
			c.vm.Throw("java/security/InvalidKeyException", err.Error())
		} else if x.mode != "ECB" {
			if !withIV { // the provider draws one
				if c.vm.host.Random == nil || !x.encrypt {
					c.unknown = true
					return nil
				}
				if x.iv = make([]byte, b.BlockSize()); x.mode == "GCM" {
					x.iv = x.iv[:12]
				}
				c.vm.host.Random(x.iv)
				return nil
			}
			o := c.obj(2)
			if o == nil {
				c.null = true
				return nil
			}
			iv, ok := o.Value.(*IV)
			if c.unknown = !ok; ok {
				if x.iv = iv.data; iv.tagBits != 0 {
					x.tagBits = iv.tagBits
				}
				if x.mode != "GCM" && len(iv.data) != b.BlockSize() {
					c.vm.Throw("java/security/InvalidAlgorithmParameterException", fmt.Sprintf("expected IV length of %d but was %d", b.BlockSize(), len(iv.data)))
				}
			}
		}
		return nil
	}
	final := func(c *call, b []byte) any {
		x := c.recv.Value.(*Cipher)
		if c.threw() {
			return nil
		}
		if !x.inited {
			c.vm.Throw("java/lang/IllegalStateException", "Cipher not initialized")
			return nil
		}
		if x.reused(c) {
			return nil
		}
		x.data = append(x.data, b...)
		random := c.vm.host.Random
		if r := x.rsa; r != nil && random == nil && x.encrypt && (r.pad == "OAEP" || r.pad == "PKCS1" && !r.key.private) {
			c.unknown = true
			return nil
		}
		out, class, err := x.finish(random)
		if err != nil {
			c.vm.Throw(class, err.Error())
			return nil
		}
		return c.vm.byteArray(out)
	}
	inMode := func(c *call, mode int, why string) bool {
		x := c.recv.Value.(*Cipher)
		if !c.threw() && (!x.inited || x.opmode != mode) {
			c.vm.Throw("java/lang/IllegalStateException", why)
		}
		return !c.threw()
	}
	onlyRSA := func(fn func(c *call, x *Cipher) any) javaFunc {
		return func(c *call) any {
			x := c.recv.Value.(*Cipher)
			if c.unknown = x.rsa == nil && (x.inited || !x.modern); c.unknown {
				return nil
			}
			if !x.inited {
				c.vm.Throw("java/lang/IllegalStateException", "Cipher not initialized")
			}
			if c.threw() {
				return nil
			}
			return fn(c, x)
		}
	}
	update := func(region func(c *call) []byte) javaFunc {
		return onlyRSA(func(c *call, x *Cipher) any {
			b := region(c)
			if c.threw() {
				return nil
			}
			if x.data = append(x.data, b...); !x.rsa.bc {
				return c.vm.byteArray(nil)
			}
			if len(x.data) > x.rsa.room(x.encrypt) {
				c.vm.Throw("java/lang/ArrayIndexOutOfBoundsException", "too much data for RSA block")
			}
			return nil
		})
	}
	define("Cipher", map[string]javaFunc{
		"init(ILjava/security/Key;Ljava/security/SecureRandom;)V":                                            func(c *call) any { return start(c, false) },
		"init(ILjava/security/Key;Ljava/security/spec/AlgorithmParameterSpec;Ljava/security/SecureRandom;)V": func(c *call) any { return start(c, true) },
		"init(ILjava/security/cert/Certificate;)V": func(c *call) any {
			if c.unknown = c.recv.Value.(*Cipher).rsa == nil; c.unknown {
				return nil
			}
			return start(c, false)
		},
		"update([B)[B":   update(func(c *call) []byte { return c.bytes(0) }),
		"update([BII)[B": update(func(c *call) []byte { return c.region(0) }),
		"getOutputSize(I)I": onlyRSA(func(_ *call, x *Cipher) any {
			if x.encrypt || x.rsa.pad == "" {
				return int32(x.rsa.key.size())
			}
			return int32(x.rsa.room(true))
		}),
		"wrap(Ljava/security/Key;)[B": func(c *call) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
			}
			if !inMode(c, 3, "Cipher is not in wrap mode") {
				return nil
			}
			_, der, ok := encodeKey(o.Value)
			if c.unknown = !ok; !ok {
				return nil
			}
			return final(c, der)
		},
		"unwrap([B" + S + "I)Ljava/security/Key;": func(c *call) any {
			in, alg, kind := c.bytes(0), c.str(1), c.int(2)
			if !inMode(c, 4, "Cipher is not in unwrap mode") {
				return nil
			}
			out, _ := final(c, in).(*Object)
			if x := c.vm.reply.Thrown; x != nil {
				c.vm.Throw("java/security/InvalidKeyException", c.vm.text(x))
			}
			if c.threw() {
				return nil
			}
			data := out.Value.([]byte)
			if kind == 3 {
				return c.vm.object("javax/crypto/spec/SecretKeySpec", newKey(c, data, alg))
			}
			k, err := parseKey(data, kind == 2)
			if err != nil {
				c.vm.Throw("java/security/InvalidKeyException", err.Error())
				return nil
			}
			return c.vm.keyObject(k)
		},
		"init(ILjava/security/Key;)V":                                            func(c *call) any { return start(c, false) },
		"init(ILjava/security/Key;Ljava/security/spec/AlgorithmParameterSpec;)V": func(c *call) any { return start(c, true) },
		"doFinal()[B":     func(c *call) any { return final(c, nil) },
		"doFinal([B)[B":   func(c *call) any { return final(c, c.bytes(0)) },
		"doFinal([BII)[B": func(c *call) any { return final(c, c.region(0)) },
		"updateAAD([B)V": func(c *call) any {
			if x := c.recv.Value.(*Cipher); !x.reused(c) {
				x.aad = append(x.aad, c.bytes(0)...)
			}
			return nil
		},
		"getIV()[B": func(c *call) any {
			if iv := c.recv.Value.(*Cipher).iv; iv != nil {
				return c.vm.byteArray(bytes.Clone(iv))
			}
			return nil
		},
		"getBlockSize()I": func(c *call) any {
			x := c.recv.Value.(*Cipher)
			if x.rsa != nil {
				if !x.inited {
					why := "cipher is not initialized"
					if x.modern && x.rsa.ofBC(x.name) {
						why = "RSA Cipher not initialised"
					}
					c.vm.Throw("java/lang/IllegalStateException", why)
					return nil
				}
				return int32(x.rsa.room(x.encrypt))
			}
			return int32(map[bool]int{true: 16, false: 8}[x.alg == "AES"])
		},
		"getAlgorithm()" + S: func(c *call) any { return c.vm.str(c.recv.Value.(*Cipher).name) },
	})

	// ---- byte streams ----
	statics["java/io/ByteArrayOutputStream-><init>()V"] = func(*call) any { return &Buffer{} }
	statics["java/io/ByteArrayOutputStream-><init>(I)V"] = statics["java/io/ByteArrayOutputStream-><init>()V"]
	statics["java/io/ByteArrayInputStream-><init>([B)V"] = func(c *call) any { return &Buffer{input: true, data: bytes.Clone(c.bytes(0))} }
	statics["java/io/ByteArrayInputStream-><init>([BII)V"] = func(c *call) any { return &Buffer{input: true, data: bytes.Clone(c.region(0))} }
	buf := func(c *call) *Buffer { return c.recv.Value.(*Buffer) }
	write := func(c *call, b []byte) any {
		if !c.threw() {
			buf(c).data = append(buf(c).data, b...)
		}
		return nil
	}
	read := func(c *call, dst []byte) any {
		b := buf(c)
		if c.threw() {
			return nil
		}
		if len(dst) > 0 && b.at >= len(b.data) {
			return int32(-1)
		}
		n := copy(dst, b.data[b.at:])
		b.at += n
		return int32(n)
	}
	nothing := func(*call) any { return nil }
	define("Buffer", map[string]javaFunc{
		"write([B)V":      func(c *call) any { return write(c, c.bytes(0)) },
		"write([BII)V":    func(c *call) any { return write(c, c.region(0)) },
		"write(I)V":       func(c *call) any { return write(c, []byte{byte(c.int(0))}) },
		"toByteArray()[B": func(c *call) any { return c.vm.byteArray(bytes.Clone(buf(c).data)) },
		"toString()" + S:  func(c *call) any { return c.newString(buf(c).data, "UTF-8") },
		"size()I":         func(c *call) any { return int32(len(buf(c).data)) },
		"reset()V": func(c *call) any {
			if b := buf(c); b.input {
				b.at = 0
			} else {
				b.data = nil
			}
			return nil
		},
		"flush()V": nothing, "close()V": nothing,
		"available()I": func(c *call) any { return int32(len(buf(c).data) - buf(c).at) },
		"read([B)I":    func(c *call) any { return read(c, c.bytes(0)) },
		"read([BII)I":  func(c *call) any { return read(c, c.region(0)) },
		"read()I": func(c *call) any {
			var b [1]byte
			if read(c, b[:]).(int32) < 0 {
				return int32(-1)
			}
			return int32(b[0])
		},
	})
}

func newKey(c *call, b []byte, alg string) any {
	if !c.threw() && len(b) == 0 {
		c.vm.Throw("java/lang/IllegalArgumentException", "Empty key")
	}
	return &Key{alg, bytes.Clone(b)}
}

// Buffer is the payload of a ByteArrayInputStream or ByteArrayOutputStream.
type Buffer struct {
	data  []byte
	at    int
	input bool
}

func (*Buffer) javaKind() string       { return "Buffer" }
func (b *Buffer) cloneWith(cloner) any { return &Buffer{bytes.Clone(b.data), b.at, b.input} }

// NewInputStream makes a java.io.ByteArrayInputStream over b.
func NewInputStream(vm *VM, b []byte) *Object {
	return vm.object("java/io/ByteArrayInputStream", &Buffer{input: true, data: bytes.Clone(b)})
}
