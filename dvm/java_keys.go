package dvm

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"
)

// Asymmetric keys and java.security.Signature. What goes in and out is standard;
// which exception comes when is as in Android 6's own provider (conscrypt), whose
// signatures are of RSA with PKCS #1 and ECDSA. PSS came with later versions.

func (*RSAKey) javaKind() string { return "RSAKey" }
func (*ECKey) javaKind() string  { return "ECKey" }

// encodedKey is the payload of an X509EncodedKeySpec or PKCS8EncodedKeySpec.
type encodedKey struct {
	format string
	data   []byte
}

func (*encodedKey) javaKind() string { return "EncodedKeySpec" }

// keyFactory is the payload of a KeyFactory: the algorithm.
type keyFactory string

func (keyFactory) javaKind() string { return "KeyFactory" }

// keyPairGenerator is the payload of a KeyPairGenerator.
type keyPairGenerator struct {
	provider string
	other    string // XDH, or DSA for that and DH
	params   *dsaParams
	alg      string // as given to getInstance
	bits     int
	e        *big.Int
	curve    elliptic.Curve // nil for RSA
}

func (*keyPairGenerator) javaKind() string       { return "KeyPairGenerator" }
func (g *keyPairGenerator) cloneWith(cloner) any { c := *g; return &c }

type keyPair struct{ public, private *Object }

func (*keyPair) javaKind() string { return "KeyPair" }
func (p *keyPair) cloneWith(c cloner) any {
	return &keyPair{c.object(p.public), c.object(p.private)}
}

// mgfSpec is the payload of an MGF1ParameterSpec: a digest.
type mgfSpec string

func (mgfSpec) javaKind() string { return "MGF1ParameterSpec" }

// paddingSpec is the payload of an OAEPParameterSpec or a PSSParameterSpec.
type paddingSpec struct {
	digest, mgf string
	label       []byte // OAEP
	salt        int    // PSS
	pss         bool
}

func (*paddingSpec) javaKind() string { return "PaddingSpec" }

// pSource is the payload of a PSource.PSpecified, OAEP's label.
type pSource []byte

func (pSource) javaKind() string { return "PSource" }

type keyGenSpec struct {
	bits  int
	e     *big.Int
	curve string
}

func (*keyGenSpec) javaKind() string { return "KeyGenParameterSpec" }

// Signer is the payload of a java.security.Signature. Like Digest, it keeps the
// input.
type Signer struct {
	provider string // asked for by its name
	name     string // as given to getInstance
	digest   string // "" if the input is the digest already
	ec, pss  bool
	isDSA    bool
	dsa      *dsaKey
	mgf      string
	salt     int
	rsa      *RSAKey
	ecKey    *ECKey
	signing  bool
	data     []byte
}

func (*Signer) javaKind() string       { return "Signer" }
func (s *Signer) cloneWith(cloner) any { c := *s; c.data = bytes.Clone(s.data); return &c }

// ---- encodings -------------------------------------------------------------

var (
	oidRSA = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 1}
	oidEC  = asn1.ObjectIdentifier{1, 2, 840, 10045, 2, 1}

	digestOIDs = map[string]asn1.ObjectIdentifier{
		"MD5": {1, 2, 840, 113549, 2, 5}, "SHA1": {1, 3, 14, 3, 2, 26}, "SHA224": {2, 16, 840, 1, 101, 3, 4, 2, 4},
		"SHA256": {2, 16, 840, 1, 101, 3, 4, 2, 1}, "SHA384": {2, 16, 840, 1, 101, 3, 4, 2, 2}, "SHA512": {2, 16, 840, 1, 101, 3, 4, 2, 3},
	}
	curves = map[string]elliptic.Curve{
		"P-224":     elliptic.P224(),
		"secp224r1": elliptic.P224(), "secp256r1": elliptic.P256(), "prime256v1": elliptic.P256(), "P-256": elliptic.P256(),
		"secp384r1": elliptic.P384(), "P-384": elliptic.P384(), "secp521r1": elliptic.P521(), "P-521": elliptic.P521(),
	}

	errKeyType     = errors.New("Unexpected key type")
	errUnsupported = errors.New("neither RSA nor one of NIST's curves")
)

type publicKeyInfo struct {
	Algorithm pkix.AlgorithmIdentifier
	Key       asn1.BitString
}

type privateKeyInfo struct {
	Version   int
	Algorithm pkix.AlgorithmIdentifier
	Key       []byte
}

type rsaPublicNumbers struct{ N, E *big.Int }

type rsaPrivateNumbers struct {
	Version                     int
	N, E, D, P, Q, DP, DQ, QInv *big.Int
}

// parseKey reads the X.509 or PKCS #8 encoding of a key of either algorithm.
func parseKey(der []byte, private bool) (javaKind, error) {
	if private {
		var info privateKeyInfo
		if _, err := asn1.Unmarshal(der, &info); err != nil {
			return nil, err
		}
		switch {
		case info.Algorithm.Algorithm.Equal(oidRSA):
			var k rsaPrivateNumbers
			if _, err := asn1.Unmarshal(info.Key, &k); err != nil {
				return nil, err
			}
			return checkRSA(&RSAKey{true, k.N, k.E, k.D, k.P, k.Q, k.DP, k.DQ, k.QInv})
		case info.Algorithm.Algorithm.Equal(oidEC):
			k, err := x509.ParsePKCS8PrivateKey(der)
			if ec, ok := k.(*ecdsa.PrivateKey); ok {
				return &ECKey{&ec.PublicKey, ec.D}, nil
			}
			return nil, fmt.Errorf("%w: %v", errUnsupported, err)
		case info.Algorithm.Algorithm.Equal(oidDSA), info.Algorithm.Algorithm.Equal(oidDH):
			return parseDSA(info.Algorithm, info.Key, true)
		case info.Algorithm.Algorithm.Equal(oidX25519):
			k, err := x509.ParsePKCS8PrivateKey(der)
			if err != nil {
				return nil, err
			}
			x := k.(*ecdh.PrivateKey)
			return &xdhKey{public: x.PublicKey().Bytes(), private: x.Bytes()}, nil
		}
		return nil, errUnsupported
	}
	var info publicKeyInfo
	rest, err := asn1.Unmarshal(der, &info)
	if err != nil {
		return nil, err
	}
	switch {
	case info.Algorithm.Algorithm.Equal(oidRSA):
		var k rsaPublicNumbers
		if _, err := asn1.Unmarshal(info.Key.RightAlign(), &k); err != nil {
			return nil, err
		}
		return checkRSA(&RSAKey{n: k.N, e: k.E})
	case info.Algorithm.Algorithm.Equal(oidEC):
		k, err := x509.ParsePKIXPublicKey(der[:len(der)-len(rest)])
		if ec, ok := k.(*ecdsa.PublicKey); ok {
			return &ECKey{pub: ec}, nil
		}
		return nil, fmt.Errorf("%w: %v", errUnsupported, err)
	case info.Algorithm.Algorithm.Equal(oidDSA), info.Algorithm.Algorithm.Equal(oidDH):
		return parseDSA(info.Algorithm, info.Key.RightAlign(), false)
	case info.Algorithm.Algorithm.Equal(oidX25519):
		if len(info.Key.Bytes) != 32 {
			return nil, errKeyType
		}
		return &xdhKey{public: info.Key.Bytes}, nil
	}
	return nil, errUnsupported
}

func checkRSA(k *RSAKey) (javaKind, error) {
	if k.n.Sign() <= 0 || k.private && k.d.Sign() <= 0 || !k.private && k.e.Sign() <= 0 {
		return nil, errors.New("a number of the key is not positive")
	}
	return k, nil
}

// encodeKey is getEncoded. ok is false for a key without all its numbers.
func encodeKey(v any) (format string, der []byte, ok bool) {
	var err error
	null := asn1.RawValue{Tag: asn1.TagNull}
	switch k := v.(type) {
	case *Key:
		return "RAW", bytes.Clone(k.data), true
	case *RSAKey:
		switch {
		case !k.private:
			b, _ := asn1.Marshal(rsaPublicNumbers{k.n, k.e})
			der, err = asn1.Marshal(publicKeyInfo{pkix.AlgorithmIdentifier{Algorithm: oidRSA, Parameters: null}, asn1.BitString{Bytes: b, BitLength: 8 * len(b)}})
			return "X.509", der, err == nil
		case k.p != nil && k.e != nil:
			b, _ := asn1.Marshal(rsaPrivateNumbers{0, k.n, k.e, k.d, k.p, k.q, k.dp, k.dq, k.qinv})
			der, err = asn1.Marshal(privateKeyInfo{0, pkix.AlgorithmIdentifier{Algorithm: oidRSA, Parameters: null}, b})
			return "PKCS#8", der, err == nil
		}
		return "PKCS#8", nil, false
	case *ECKey:
		if k.d == nil {
			der, err = x509.MarshalPKIXPublicKey(k.pub)
			return "X.509", der, err == nil
		}
		der, err = x509.MarshalPKCS8PrivateKey(&ecdsa.PrivateKey{PublicKey: *k.pub, D: k.d})
		return "PKCS#8", der, err == nil
	case *dsaKey:
		format, der = k.encode()
		return format, der, true
	case *xdhKey:
		format, der = k.encode()
		return format, der, true
	}
	return "", nil, false
}

// certificateKey is the public key in an X.509 certificate.
func certificateKey(der certificate) (javaKind, error) {
	f, err := der.fields()
	if err != nil {
		return nil, err
	}
	return parseKey(f.key, false)
}

func (vm *VM) implementing(class string, interfaces ...string) *Class {
	c := vm.ResolveClass(class)
	if len(c.Interfaces) == 0 {
		for _, i := range interfaces {
			c.Interfaces = append(c.Interfaces, vm.ResolveClass(i))
		}
	}
	return c
}

// keyObject is a key as Android's provider makes them.
func (vm *VM) keyObject(k javaKind) *Object {
	const conscrypt, security = "com/android/org/conscrypt/OpenSSL", "java/security/"
	var class *Class
	switch k := k.(type) {
	case *RSAKey:
		switch {
		case !k.private:
			class = vm.implementing(conscrypt+"RSAPublicKey", security+"interfaces/RSAPublicKey", security+"interfaces/RSAKey", security+"PublicKey", security+"Key")
		case k.p != nil:
			class = vm.implementing(conscrypt+"RSAPrivateCrtKey", security+"interfaces/RSAPrivateCrtKey", conscrypt+"RSAPrivateKey", security+"interfaces/RSAPrivateKey", security+"interfaces/RSAKey", security+"PrivateKey", security+"Key")
		default:
			class = vm.implementing(conscrypt+"RSAPrivateKey", security+"interfaces/RSAPrivateKey", security+"interfaces/RSAKey", security+"PrivateKey", security+"Key")
		}
	case *ECKey:
		if class = vm.implementing(conscrypt+"ECPublicKey", security+"interfaces/ECPublicKey", security+"interfaces/ECKey", security+"PublicKey", security+"Key"); k.d != nil {
			class = vm.implementing(conscrypt+"ECPrivateKey", security+"interfaces/ECPrivateKey", security+"interfaces/ECKey", security+"PrivateKey", security+"Key")
		}
	case *dsaKey:
		private := k.x != nil
		half := map[bool]string{true: "PrivateKey", false: "PublicKey"}[private]
		const bc = "com/android/org/bouncycastle/jcajce/provider/asymmetric/"
		if k.dh {
			class = vm.implementing(bc+"dh/BCDH"+half, "javax/crypto/interfaces/DH"+half, "javax/crypto/interfaces/DHKey", security+half, security+"Key")
		} else {
			class = vm.implementing(bc+"dsa/BCDSA"+half, security+"interfaces/DSA"+half, security+"interfaces/DSAKey", security+half, security+"Key")
		}
	case *xdhKey:
		half := map[bool]string{true: "PrivateKey", false: "PublicKey"}[k.private != nil]
		class = vm.implementing(conscrypt+"X25519"+half, security+half, security+"Key")
	}
	return &Object{Class: class, Value: k}
}

// ---- Java ------------------------------------------------------------------

var signatureName = regexp.MustCompile(`^(NONE|MD5|SHA-?(?:1|224|256|384|512))(?:WITH|/)(RSA|ECDSA|DSA)(ENCRYPTION|/PSS|ANDMGF1)?$`)

// algorithmOf is the algorithm that a key is of.
func algorithmOf(k any) string {
	switch k := k.(type) {
	case *RSAKey:
		return "RSA"
	case *ECKey:
		return "EC"
	case *xdhKey:
		return "XDH"
	case *dsaKey:
		if k.dh {
			return "DH"
		}
		return "DSA"
	}
	return ""
}

func algorithmOfFactory(name string) string {
	switch name = strings.ToUpper(name); name {
	case "DIFFIEHELLMAN":
		return "DH"
	case "X25519":
		return "XDH"
	}
	return name
}

func newSigner(name string) *Signer {
	s := &Signer{name: name}
	upper := strings.ToUpper(name)
	switch upper {
	case "ECDSA", "ECDSAWITHSHA1":
		upper = "SHA1WITHECDSA"
	case "DSA", "SHA/DSA", "DSS":
		upper = "SHA1WITHDSA"
	}
	m := signatureName.FindStringSubmatch(upper)
	if m == nil {
		return nil
	}
	if s.digest = strings.ReplaceAll(m[1], "-", ""); s.digest == "NONE" {
		s.digest = ""
	}
	s.isDSA = m[2] == "DSA"
	s.ec, s.pss = m[2] == "ECDSA", m[3] == "/PSS" || m[3] == "ANDMGF1"
	if (s.ec || s.isDSA) && (m[3] != "" || s.digest == "MD5") || s.pss && (s.digest == "" || s.digest == "MD5") {
		return nil
	}
	if s.pss {
		s.mgf, s.salt = s.digest, newHash(s.digest)().Size()
	}
	return s
}

// hashed is what the key signs: the digest of the input, with what tells which one if
// it is PKCS #1.
func (s *Signer) hashed() []byte {
	sum := s.data
	if s.digest != "" {
		sum = digestOf(newHash(s.digest)(), s.data)
	}
	if s.ec || s.isDSA || s.pss || s.digest == "" {
		return sum
	}
	b, _ := asn1.Marshal(struct {
		Algorithm pkix.AlgorithmIdentifier
		Digest    []byte
	}{pkix.AlgorithmIdentifier{Algorithm: digestOIDs[s.digest], Parameters: asn1.RawValue{Tag: asn1.TagNull}}, sum})
	return b
}

func (s *Signer) sign(random func([]byte)) ([]byte, error) {
	m := s.hashed()
	if s.ec {
		return s.ecKey.sign(m, random), nil
	} else if s.isDSA {
		return s.dsa.sign(m, random), nil
	}
	size := s.rsa.size()
	if s.pss {
		salt := make([]byte, s.salt)
		random(salt)
		block := padPSS(m, s.rsa.n.BitLen()-1, newHash(s.digest)(), newHash(s.mgf)(), salt)
		if block == nil {
			return nil, errors.New("DATA_TOO_LARGE_FOR_KEY_SIZE")
		}
		return s.rsa.crypt(block)
	}
	if s.digest == "" && len(m) > size {
		return nil, fmt.Errorf("input length %d != %d (modulus size)", len(m), size)
	}
	if len(m) > size-11 {
		return nil, errors.New("DATA_TOO_LARGE_FOR_KEY_SIZE")
	}
	return s.rsa.crypt(padPKCS1(m, size, nil))
}

func (s *Signer) verify(sig []byte) (bool, error) {
	m := s.hashed()
	if s.ec {
		return ecdsa.VerifyASN1(s.ecKey.pub, m, sig), nil
	} else if s.isDSA {
		return s.dsa.verify(m, sig), nil
	}
	size := s.rsa.size()
	if s.digest == "" && len(m) <= size && len(sig) > size {
		return false, fmt.Errorf("Input signature length is too large: %d > %d", len(sig), size)
	}
	if len(sig) != size {
		return false, nil
	}
	block, err := s.rsa.crypt(sig)
	if err != nil {
		if s.digest == "" {
			return false, err
		}
		return false, nil
	}
	if s.pss {
		return verifyPSS(m, block, s.rsa.n.BitLen()-1, newHash(s.digest)(), newHash(s.mgf)(), s.salt), nil
	}
	got, err := unpadPKCS1(block, false)
	return err == nil && bytes.Equal(got, m), nil
}

// knownProvider reports whether a provider answers for what is here. Keys kept in
// hardware are the handler's.
func knownProvider(name string) bool { return name == "BC" || name == "AndroidOpenSSL" }

func init() {
	const (
		S    = "Ljava/lang/String;"
		B    = "Ljava/math/BigInteger;"
		Key_ = "Ljava/security/Key;"
		Pub  = "Ljava/security/PublicKey;"
		Priv = "Ljava/security/PrivateKey;"
		Spec = "Ljava/security/spec/KeySpec;"
		APS  = "Ljava/security/spec/AlgorithmParameterSpec;"
		Rnd  = "Ljava/security/SecureRandom;"
	)
	// instance defines getInstance, by name and by name and provider. create gives nil
	// for what is left to the handler.
	instance := func(class string, create func(c *call, name string) any) {
		get := func(c *call, provider string) any {
			name := c.str(0)
			if c.threw() {
				return nil
			}
			v := create(c, name)
			if c.unknown = c.unknown || v == nil || !knownProvider(provider); c.unknown {
				return nil
			}
			return c.vm.object(class, v)
		}
		statics[class+"->getInstance("+S+")L"+class+";"] = func(c *call) any { return get(c, "BC") }
		statics[class+"->getInstance("+S+S+")L"+class+";"] = func(c *call) any {
			if !c.checkProvider(class, c.str(0), c.str(1)) {
				return nil
			}
			return get(c, c.str(1))
		}
	}
	random := func(c *call) func([]byte) {
		if c.vm.host.Random == nil {
			c.unknown = true
			return func([]byte) {}
		}
		return c.vm.host.Random
	}

	// ---- keys and their specifications ----
	for class, format := range map[string]string{"X509": "X.509", "PKCS8": "PKCS#8"} {
		statics["java/security/spec/"+class+"EncodedKeySpec-><init>([B)V"] = func(c *call) any {
			return &encodedKey{format, bytes.Clone(c.bytes(0))}
		}
	}
	define("EncodedKeySpec", map[string]javaFunc{
		"getEncoded()[B":  func(c *call) any { return c.vm.byteArray(bytes.Clone(c.recv.Value.(*encodedKey).data)) },
		"getFormat()" + S: func(c *call) any { return c.vm.str(c.recv.Value.(*encodedKey).format) },
	})
	statics["java/security/spec/RSAPublicKeySpec-><init>("+B+B+")V"] = func(c *call) any { return &RSAKey{n: c.big(0), e: c.big(1)} }
	statics["java/security/spec/RSAPrivateKeySpec-><init>("+B+B+")V"] = func(c *call) any {
		return &RSAKey{private: true, n: c.big(0), d: c.big(1)}
	}
	statics["java/security/spec/RSAPrivateCrtKeySpec-><init>("+strings.Repeat(B, 8)+")V"] = func(c *call) any {
		return &RSAKey{true, c.big(0), c.big(1), c.big(2), c.big(3), c.big(4), c.big(5), c.big(6), c.big(7)}
	}
	for method, get := range map[string]func(*RSAKey) *big.Int{
		"getModulus": func(k *RSAKey) *big.Int { return k.n }, "getPublicExponent": func(k *RSAKey) *big.Int { return k.e },
		"getPrivateExponent": func(k *RSAKey) *big.Int { return k.d }, "getPrimeP": func(k *RSAKey) *big.Int { return k.p },
		"getPrimeQ": func(k *RSAKey) *big.Int { return k.q }, "getPrimeExponentP": func(k *RSAKey) *big.Int { return k.dp },
		"getPrimeExponentQ": func(k *RSAKey) *big.Int { return k.dq }, "getCrtCoefficient": func(k *RSAKey) *big.Int { return k.qinv },
	} {
		methods["RSAKey."+method+"()"+B] = func(c *call) any { return c.vm.bigInteger(get(c.recv.Value.(*RSAKey))) }
	}
	methods["ECKey.getS()"+B] = func(c *call) any { return c.vm.bigInteger(c.recv.Value.(*ECKey).d) }
	for kind, alg := range map[string]string{"RSAKey": "RSA", "ECKey": "EC"} {
		define(kind, map[string]javaFunc{
			"getEncoded()[B": func(c *call) any {
				_, der, ok := encodeKey(c.recv.Value)
				c.unknown = !ok
				return c.vm.byteArray(der)
			},
			"getFormat()" + S: func(c *call) any {
				format, _, _ := encodeKey(c.recv.Value)
				return c.vm.str(format)
			},
			"getAlgorithm()" + S: func(c *call) any { return c.vm.str(alg) },
		})
	}
	statics["javax/crypto/spec/PSource$PSpecified-><init>([B)V"] = func(c *call) any { return pSource(bytes.Clone(c.bytes(0))) }
	statics["java/security/spec/MGF1ParameterSpec-><init>("+S+")V"] = func(c *call) any { return mgfSpec(c.str(0)) }
	methods["MGF1ParameterSpec.getDigestAlgorithm()"+S] = func(c *call) any { return c.vm.str(string(c.recv.Value.(mgfSpec))) }
	padding := func(c *call, digest, mgf string, params *Object, s *paddingSpec) any {
		if params == nil {
			return s // no parameters of the mask: refused when it is used
		}
		name, ok := params.Value.(mgfSpec)
		c.unknown = c.unknown || !ok || !strings.EqualFold(mgf, "MGF1") || newHash(digest) == nil || newHash(string(name)) == nil
		s.digest, s.mgf = digest, string(name)
		return s
	}
	statics["javax/crypto/spec/OAEPParameterSpec-><init>("+S+S+APS+"Ljavax/crypto/spec/PSource;)V"] = func(c *call) any {
		o := c.obj(3)
		if o == nil {
			c.null = true
			return nil
		}
		label, ok := o.Value.(pSource)
		c.unknown = !ok
		return padding(c, c.str(0), c.str(1), c.obj(2), &paddingSpec{label: label})
	}
	statics["java/security/spec/PSSParameterSpec-><init>("+S+S+APS+"II)V"] = func(c *call) any {
		c.unknown = c.int(4) != 1
		return padding(c, c.str(0), c.str(1), c.obj(2), &paddingSpec{pss: true, salt: c.int(3)})
	}

	// ---- KeyFactory ----
	instance("java/security/KeyFactory", func(c *call, name string) any {
		if alg := strings.ToUpper(name); alg == "RSA" || alg == "EC" || alg == "DSA" || alg == "DH" || alg == "DIFFIEHELLMAN" {
			return keyFactory(name)
		} else if (alg == "XDH" || alg == "X25519") && c.vm.modern() {
			return keyFactory(name)
		}
		return nil
	})
	generate := func(c *call, private bool) any {
		o, alg := c.obj(0), strings.ToUpper(string(c.recv.Value.(keyFactory)))
		fail := func(why string) any { c.vm.Throw("java/security/spec/InvalidKeySpecException", why); return nil }
		if o == nil {
			return fail("keySpec == null")
		}
		var k javaKind
		var err error
		switch spec := o.Value.(type) {
		case *encodedKey:
			if private != (spec.format == "PKCS#8") {
				return fail("Must use another KeySpec; was " + strings.ReplaceAll(o.Class.Name, "/", "."))
			}
			k, err = parseKey(spec.data, private)
		case *RSAKey:
			if spec.private != private || alg != "RSA" {
				return fail("Must use another KeySpec; was " + strings.ReplaceAll(o.Class.Name, "/", "."))
			}
			k, err = checkRSA(spec)
		case *dsaKey:
			if (spec.x != nil) != private || spec.dh == (alg == "DSA") || alg == "RSA" || alg == "EC" {
				return fail("Must use another KeySpec; was " + strings.ReplaceAll(o.Class.Name, "/", "."))
			}
			k = spec
		case *ecSpec:
			if (spec.point == nil) != private || alg != "EC" {
				return fail("Must use another KeySpec; was " + strings.ReplaceAll(o.Class.Name, "/", "."))
			}
			key, why := spec.key()
			if why != "" {
				return fail(why)
			}
			k = key
		default:
			c.unknown = true
			return nil
		}
		if err == nil && algorithmOf(k) != algorithmOfFactory(alg) {
			err = errKeyType
		}
		if c.unknown = errors.Is(err, errUnsupported); c.unknown {
			return nil
		}
		if err != nil {
			why := err.Error()
			if c.vm.modern() && !errors.Is(err, errKeyType) {
				why = "com.android.org.conscrypt.OpenSSLX509CertificateFactory$ParsingException: Error parsing " + map[bool]string{true: "private", false: "public"}[private] + " key"
			}
			return fail(why)
		}
		return c.vm.keyObject(k)
	}
	define("KeyFactory", map[string]javaFunc{
		"generatePublic(" + Spec + ")" + Pub:   func(c *call) any { return generate(c, false) },
		"generatePrivate(" + Spec + ")" + Priv: func(c *call) any { return generate(c, true) },
		"getAlgorithm()" + S:                   func(c *call) any { return c.vm.str(string(c.recv.Value.(keyFactory))) },
		"getKeySpec(" + Key_ + "Ljava/lang/Class;)" + Spec: func(c *call) any {
			o, cls := c.obj(0), c.obj(1)
			if o == nil || cls == nil {
				c.null = true
				return nil
			}
			class, _ := cls.Value.(*Class)
			if class == nil {
				c.unknown = true
				return nil
			}
			format, der, ok := encodeKey(o.Value)
			rsa, _ := o.Value.(*RSAKey)
			switch name := strings.TrimPrefix(class.Name, "java/security/spec/"); {
			case ok && (name == "X509EncodedKeySpec" && format == "X.509" || name == "PKCS8EncodedKeySpec" && format == "PKCS#8"):
				return c.vm.object(class.Name, &encodedKey{format, der})
			case algorithmOf(o.Value) == "EC" && (name == "ECPublicKeySpec" || name == "ECPrivateKeySpec"):
				k := o.Value.(*ECKey)
				spec := &ecSpec{params: c.vm.object("java/security/spec/ECParameterSpec", ecCurve{k.pub.Curve}), s: k.d}
				if name == "ECPublicKeySpec" {
					spec.point = c.vm.object("java/security/spec/ECPoint", &ecPoint{k.pub.X, k.pub.Y})
				} else if c.unknown = k.d == nil; c.unknown {
					return nil
				}
				return c.vm.object(class.Name, spec)
			case algorithmOf(o.Value) == "DSA" || algorithmOf(o.Value) == "DH":
				if c.unknown = strings.HasSuffix(name, "PublicKeySpec") != (o.Value.(*dsaKey).x == nil); c.unknown {
					return nil
				}
				return c.vm.object(class.Name, o.Value)
			case rsa != nil && (name == "RSAPublicKeySpec" && !rsa.private || name == "RSAPrivateKeySpec" && rsa.private || name == "RSAPrivateCrtKeySpec" && rsa.p != nil):
				return c.vm.object(class.Name, rsa)
			}
			c.unknown = true
			return nil
		},
	})
	methods["Certificate.getPublicKey()"+Pub] = func(c *call) any {
		k, err := certificateKey(c.recv.Value.(certificate))
		if c.unknown = err != nil; c.unknown {
			return nil
		}
		return c.vm.keyObject(k)
	}

	// ---- KeyPairGenerator ----
	instance("java/security/KeyPairGenerator", func(c *call, name string) any {
		switch strings.ToUpper(name) {
		case "RSA":
			return &keyPairGenerator{alg: name, bits: 2048, e: big.NewInt(65537)}
		case "EC":
			return &keyPairGenerator{alg: name, bits: 256, curve: elliptic.P256()}
		case "XDH", "X25519":
			if c.vm.modern() {
				return &keyPairGenerator{alg: name, other: "XDH"}
			}
		case "DSA", "DH", "DIFFIEHELLMAN":
			return &keyPairGenerator{alg: name, other: "DSA"}
		}
		return nil
	})
	generator := func(c *call) *keyPairGenerator { return c.recv.Value.(*keyPairGenerator) }
	initialize := func(c *call) any {
		g, bits := generator(c), c.int(0)
		if g.other != "" { // DSA finds primes, which takes long, and nobody can expect which
			c.unknown = g.other != "XDH"
			return nil
		}
		if g.curve == nil {
			if bits < 512 || bits > 16384 {
				c.vm.Throw("java/security/InvalidParameterException", fmt.Sprintf("Invalid key size: %d", bits))
				return nil
			}
			g.bits = bits
			return nil
		}
		curve := map[int]elliptic.Curve{224: elliptic.P224(), 256: elliptic.P256(), 384: elliptic.P384(), 521: elliptic.P521()}[bits]
		if curve == nil {
			c.vm.Throw("java/security/InvalidParameterException", fmt.Sprintf("unknown key size %d", bits))
			return nil
		}
		g.curve = curve
		return nil
	}
	initializeSpec := func(c *call) any {
		o, g := c.obj(0), generator(c)
		if o == nil {
			c.null = true
			return nil
		}
		if p, ok := o.Value.(*dsaParams); ok && g.other == "DSA" {
			g.params = p
			return nil
		}
		if e, ok := o.Value.(ecCurve); ok && g.curve != nil {
			g.curve = e.Curve
			return nil
		}
		spec, ok := o.Value.(*keyGenSpec)
		if c.unknown = !ok || (g.curve == nil) != (spec.curve == ""); c.unknown {
			return nil
		}
		if g.curve == nil {
			g.bits, g.e = spec.bits, spec.e
		} else if g.curve = curves[spec.curve]; g.curve == nil {
			c.unknown = true
			g.curve = elliptic.P256()
		}
		return nil
	}
	statics["java/security/spec/ECGenParameterSpec-><init>("+S+")V"] = func(c *call) any { return &keyGenSpec{curve: c.str(0)} }
	statics["java/security/spec/RSAKeyGenParameterSpec-><init>(I"+B+")V"] = func(c *call) any { return &keyGenSpec{bits: c.int(0), e: c.big(1)} }
	newPair := func(c *call) any {
		g, r := generator(c), random(c)
		if c.unknown = c.unknown || g.other == "DSA" && g.params == nil || g.other == "" && g.curve == nil && (g.bits < 512 || g.bits > 16384 || g.e.Bit(0) == 0 || g.e.BitLen() < 2); c.unknown {
			return nil
		}
		var public, private javaKind
		if g.other == "XDH" {
			k := generateXDH(r)
			public, private = &xdhKey{public: k.public}, k
		} else if g.other == "DSA" {
			k, limit := dsaKey(*g.params), g.params.q
			if limit == nil {
				if limit = new(big.Int).Sub(g.params.p, big.NewInt(2)); g.params.bits > 0 {
					limit = new(big.Int).Lsh(big.NewInt(1), uint(g.params.bits))
				}
			}
			k.x = randomBelow(limit, r)
			p := k
			p.x, p.y = nil, new(big.Int).Exp(k.g, k.x, k.p)
			public, private = &p, &k
		} else if g.curve != nil {
			k := generateEC(g.curve, r)
			public, private = &ECKey{pub: k.pub}, k
		} else {
			k := generateRSA(g.bits, g.e, r)
			public, private = &RSAKey{n: k.n, e: k.e}, k
		}
		return c.vm.object("java/security/KeyPair", &keyPair{c.vm.keyObject(public), c.vm.keyObject(private)})
	}
	define("KeyPairGenerator", map[string]javaFunc{
		"initialize(I)V": initialize, "initialize(I" + Rnd + ")V": initialize,
		"initialize(" + APS + ")V": initializeSpec, "initialize(" + APS + Rnd + ")V": initializeSpec,
		"generateKeyPair()Ljava/security/KeyPair;": newPair, "genKeyPair()Ljava/security/KeyPair;": newPair,
		"getAlgorithm()" + S: func(c *call) any { return c.vm.str(generator(c).alg) },
	})
	methods["KeyFactory.translateKey("+Key_+")"+Key_] = func(c *call) any {
		o := c.obj(0)
		if o == nil {
			return c.throwf(exKey, "key == null")
		}
		if k, ok := o.Value.(javaKind); ok && algorithmOf(k) == algorithmOfFactory(string(c.recv.Value.(keyFactory))) {
			return o
		}
		return c.throwf(exKey, "Key must be %s public or private key; was %s", strings.ToUpper(string(c.recv.Value.(keyFactory))), strings.ReplaceAll(o.Class.Name, "/", "."))
	}
	statics["java/security/KeyPair-><init>("+Pub+Priv+")V"] = func(c *call) any { return &keyPair{c.obj(0), c.obj(1)} }
	define("KeyPair", map[string]javaFunc{
		"getPublic()" + Pub:   func(c *call) any { return c.recv.Value.(*keyPair).public },
		"getPrivate()" + Priv: func(c *call) any { return c.recv.Value.(*keyPair).private },
	})

	// ---- SecureRandom ----
	statics["java/security/SecureRandom-><init>()V"] = func(*call) any { return android("SecureRandom") }
	statics["java/security/SecureRandom-><init>([B)V"] = statics["java/security/SecureRandom-><init>()V"]
	statics["java/security/SecureRandom->getInstance("+S+")"+Rnd] = func(c *call) any {
		if c.unknown = c.str(0) != "SHA1PRNG"; c.unknown {
			return nil
		}
		return c.vm.object("java/security/SecureRandom", android("SecureRandom"))
	}
	draw := func(c *call, n int) []byte {
		b := make([]byte, max(n, 0))
		random(c)(b)
		return b
	}
	draw32 := func(c *call) int32 { return int32(new(big.Int).SetBytes(draw(c, 4)).Uint64()) }
	nothing := func(*call) any { return nil }
	define("SecureRandom", map[string]javaFunc{
		"nextBytes([B)V":     func(c *call) any { b := c.bytes(0); copy(b, draw(c, len(b))); return nil },
		"generateSeed(I)[B":  func(c *call) any { return c.vm.byteArray(draw(c, c.int(0))) },
		"nextInt()I":         func(c *call) any { return draw32(c) },
		"nextLong()J":        func(c *call) any { return int64(new(big.Int).SetBytes(draw(c, 8)).Uint64()) },
		"nextBoolean()Z":     func(c *call) any { return draw(c, 1)[0]&1 != 0 },
		"setSeed(J)V":        nothing, // it only adds to what there is
		"setSeed([B)V":       nothing,
		"getAlgorithm()" + S: func(c *call) any { return c.vm.str("SHA1PRNG") },
		"nextInt(I)I": func(c *call) any {
			n := int32(c.int(0))
			if n <= 0 {
				c.vm.Throw("java/lang/IllegalArgumentException", fmt.Sprintf("n <= 0: %d", n))
				return nil
			}
			for { // java.util.Random's, which gives every number the same chance
				bits := int32(uint32(draw32(c)) >> 1)
				if v := bits % n; bits-v+(n-1) >= 0 || c.unknown {
					return v
				}
			}
		},
	})

	// ---- Signature ----
	instance("java/security/Signature", func(c *call, name string) any {
		if s := newSigner(name); s != nil {
			return s
		}
		// For keys of the AndroidKeyStore, which are not here.
		c.unknown = c.vm.host.API >= 34 && strings.EqualFold(name, "Ed25519")
		return nil
	})
	signer := func(c *call) *Signer { return c.recv.Value.(*Signer) }
	ready := func(c *call, ok bool, what string) bool {
		if !c.threw() && !ok {
			why := "Signature object is not initialized properly"
			if c.vm.modern() {
				why = "object not initialized for " + what
			}
			c.vm.Throw(exSignature, why)
		}
		return !c.threw()
	}
	started := func(s *Signer) bool { return s.rsa != nil || s.ecKey != nil || s.dsa != nil }
	start := func(c *call, k any, signing bool) any {
		s := signer(c)
		rsa, _ := k.(*RSAKey)
		ec, _ := k.(*ECKey)
		if d, _ := k.(*dsaKey); d != nil || s.isDSA {
			if d == nil || d.dh || !s.isDSA || (d.x != nil) != signing {
				what := ": " + strings.ReplaceAll(c.obj(0).Class.Name, "/", ".")
				if signing || !c.vm.modern() {
					what = "."
				}
				c.throwf(exKey, "can't identify DSA %s key%s", map[bool]string{true: "private", false: "public"}[signing], what)
				return nil
			}
			s.dsa, s.signing, s.data = d, signing, nil
			return nil
		}
		if rsa == nil && ec == nil {
			if _, secret := k.(*Key); !secret { // a key of the handler's own
				c.unknown = true
				return nil
			}
		}
		if s.ec != (ec != nil) || rsa != nil && rsa.private != signing || ec != nil && signing && ec.d == nil {
			if c.vm.modern() && s.ec != (ec != nil) {
				c.vm.Throw(exKey, s.otherKey())
				return nil
			}
			c.vm.Throw("java/security/InvalidKeyException", "Need "+map[bool]string{true: "EC ", false: "RSA "}[s.ec]+map[bool]string{true: "private key", false: "public key"}[signing])
			return nil
		}
		s.rsa, s.ecKey, s.signing, s.data = rsa, ec, signing, nil
		return nil
	}
	startKey := func(signing bool) javaFunc {
		return func(c *call) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			return start(c, o.Value, signing)
		}
	}
	update := func(c *call, b []byte) any {
		if s := signer(c); ready(c, started(s), "signature or verification") {
			s.data = append(s.data, b...)
		}
		return nil
	}
	sign := func(c *call) []byte {
		s := signer(c)
		if !ready(c, started(s) && s.signing, "signing") {
			return nil
		}
		r := random(c)
		if c.unknown = c.unknown && (s.ec || s.pss || s.isDSA); c.unknown {
			return nil
		}
		sig, err := s.sign(r)
		if s.data = nil; err != nil {
			why := err.Error()
			if c.vm.modern() && why == "DATA_TOO_LARGE_FOR_KEY_SIZE" {
				why = "javax.crypto.IllegalBlockSizeException: " + boring("", 0x04000072, why).Error()
			}
			c.vm.Throw("java/security/SignatureException", why)
		}
		return sig
	}
	verify := func(c *call, sig []byte) any {
		s := signer(c)
		if !ready(c, started(s) && !s.signing, "verification") {
			return nil
		}
		ok, err := s.verify(sig)
		if s.data = nil; err != nil {
			c.vm.Throw("java/security/SignatureException", err.Error())
		}
		return ok
	}
	define("Signer", map[string]javaFunc{
		"initSign(" + Priv + ")V":       startKey(true),
		"initSign(" + Priv + Rnd + ")V": startKey(true),
		"initVerify(" + Pub + ")V":      startKey(false),
		"initVerify(Ljava/security/cert/Certificate;)V": func(c *call) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			cert, _ := o.Value.(certificate)
			k, err := certificateKey(cert)
			if c.unknown = err != nil; c.unknown {
				return nil
			}
			return start(c, k, false)
		},
		"update([B)V":   func(c *call) any { return update(c, c.bytes(0)) },
		"update([BII)V": func(c *call) any { return update(c, c.region(0)) },
		"update(B)V":    func(c *call) any { return update(c, []byte{byte(c.int(0))}) },
		"sign()[B": func(c *call) any {
			sig := sign(c)
			if c.threw() {
				return nil
			}
			return c.vm.byteArray(sig)
		},
		"sign([BII)I": func(c *call) any {
			out := c.region(0)
			if c.threw() {
				return nil
			}
			sig := sign(c)
			if !c.threw() && len(sig) > len(out) {
				c.vm.Throw("java/security/SignatureException", "output buffer is too small")
			}
			return int32(copy(out, sig))
		},
		"verify([B)Z":        func(c *call) any { return verify(c, c.bytes(0)) },
		"verify([BII)Z":      func(c *call) any { return verify(c, c.region(0)) },
		"getAlgorithm()" + S: func(c *call) any { return c.vm.str(signer(c).name) },
		"setParameter(" + APS + ")V": func(c *call) any {
			s := signer(c)
			if o := c.obj(0); o != nil {
				p, ok := o.Value.(*paddingSpec)
				if c.unknown = !ok || !p.pss || !s.pss || p.digest == "" || p.salt < 0; !c.unknown {
					s.digest, s.mgf, s.salt = strings.ToUpper(p.digest), p.mgf, p.salt
				}
			}
			return nil
		},
	})
}
