package dvm

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509/pkix"
	"encoding/asn1"
	"fmt"
	"math/big"
	"strings"
)

// DSA, the three ways of agreeing on a key, and what describes a curve.

// dsaKey is the payload of a key of DSA or of Diffie-Hellman: x is nil in a public one.
type dsaKey struct {
	dh      bool
	p, q, g *big.Int // q only of DSA
	bits    int      // of x, 0 if not said; only of DH
	y, x    *big.Int
}

func (*dsaKey) javaKind() string { return "DSAKey" }

// dsaParams is the payload of a DSAParameterSpec or a DHParameterSpec.
type dsaParams dsaKey

func (*dsaParams) javaKind() string { return "DSAParams" }

var (
	oidDSA    = asn1.ObjectIdentifier{1, 2, 840, 10040, 4, 1}
	oidDH     = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 3, 1}
	oidX25519 = asn1.ObjectIdentifier{1, 3, 101, 110}
)

func (k *dsaKey) algorithm() pkix.AlgorithmIdentifier {
	oid, params := oidDSA, []byte(nil)
	if k.dh {
		oid = oidDH
		if k.bits > 0 {
			params, _ = asn1.Marshal(struct {
				P, G *big.Int
				L    int
			}{k.p, k.g, k.bits})
		} else {
			params, _ = asn1.Marshal(struct{ P, G *big.Int }{k.p, k.g})
		}
	} else {
		params, _ = asn1.Marshal(struct{ P, Q, G *big.Int }{k.p, k.q, k.g})
	}
	return pkix.AlgorithmIdentifier{Algorithm: oid, Parameters: asn1.RawValue{FullBytes: params}}
}

func (k *dsaKey) encode() (string, []byte) {
	if k.x != nil {
		x, _ := asn1.Marshal(k.x)
		der, _ := asn1.Marshal(privateKeyInfo{0, k.algorithm(), x})
		return "PKCS#8", der
	}
	y, _ := asn1.Marshal(k.y)
	der, _ := asn1.Marshal(publicKeyInfo{k.algorithm(), asn1.BitString{Bytes: y, BitLength: 8 * len(y)}})
	return "X.509", der
}

// parseDSA reads the parameters and the number of a key of either kind.
func parseDSA(alg pkix.AlgorithmIdentifier, number []byte, private bool) (javaKind, error) {
	k := &dsaKey{dh: alg.Algorithm.Equal(oidDH)}
	n := new(big.Int)
	if _, err := asn1.Unmarshal(number, &n); err != nil {
		return nil, err
	}
	if private {
		k.x = n
	} else {
		k.y = n
	}
	if k.dh {
		p := struct {
			P, G *big.Int
			L    int `asn1:"optional"`
		}{}
		if _, err := asn1.Unmarshal(alg.Parameters.FullBytes, &p); err != nil {
			return nil, err
		}
		k.p, k.g, k.bits = p.P, p.G, p.L
		return k, nil
	}
	p := struct{ P, Q, G *big.Int }{}
	if _, err := asn1.Unmarshal(alg.Parameters.FullBytes, &p); err != nil {
		return nil, err
	}
	k.p, k.q, k.g = p.P, p.Q, p.G
	return k, nil
}

func (k *dsaKey) hashed(digest []byte) *big.Int {
	if n := k.q.BitLen() / 8; len(digest) > n {
		digest = digest[:n]
	}
	return new(big.Int).SetBytes(digest)
}

type dsaSignature struct{ R, S *big.Int }

func (k *dsaKey) sign(digest []byte, random func([]byte)) []byte {
	for {
		n := randomBelow(k.q, random)
		r := new(big.Int).Exp(k.g, n, k.p)
		r.Mod(r, k.q)
		s := new(big.Int).Mul(k.x, r)
		s.Add(s, k.hashed(digest)).Mul(s, new(big.Int).ModInverse(n, k.q)).Mod(s, k.q)
		if r.Sign() != 0 && s.Sign() != 0 {
			der, _ := asn1.Marshal(dsaSignature{r, s})
			return der
		}
	}
}

func (k *dsaKey) verify(digest, der []byte) bool {
	var sig dsaSignature
	if rest, err := asn1.Unmarshal(der, &sig); err != nil || len(rest) > 0 {
		return false
	}
	if sig.R.Sign() <= 0 || sig.S.Sign() <= 0 || sig.R.Cmp(k.q) >= 0 || sig.S.Cmp(k.q) >= 0 {
		return false
	}
	w := new(big.Int).ModInverse(sig.S, k.q)
	if w == nil {
		return false
	}
	u1 := new(big.Int).Mul(k.hashed(digest), w)
	u2 := new(big.Int).Mul(sig.R, w)
	v := new(big.Int).Exp(k.g, u1.Mod(u1, k.q), k.p)
	v.Mul(v, new(big.Int).Exp(k.y, u2.Mod(u2, k.q), k.p)).Mod(v, k.p).Mod(v, k.q)
	return v.Cmp(sig.R) == 0
}

// xdhKey is the payload of a key of X25519; private is nil in a public one.
type xdhKey struct{ public, private []byte }

func (*xdhKey) javaKind() string { return "XDHKey" }

func (k *xdhKey) encode() (string, []byte) {
	alg := pkix.AlgorithmIdentifier{Algorithm: oidX25519}
	if k.private != nil {
		inner, _ := asn1.Marshal(k.private)
		der, _ := asn1.Marshal(privateKeyInfo{0, alg, inner})
		return "PKCS#8", der
	}
	der, _ := asn1.Marshal(publicKeyInfo{alg, asn1.BitString{Bytes: k.public, BitLength: 8 * len(k.public)}})
	return "X.509", der
}

// ---- curves ------------------------------------------------------------------

// ecPoint is the payload of an ECPoint. The point at infinity has no x.
type ecPoint struct{ x, y *big.Int }

func (*ecPoint) javaKind() string { return "ECPoint" }
func (p *ecPoint) javaText(vm *VM) string {
	return vm.identityText(&Object{Class: vm.ResolveClass("java/security/spec/ECPoint")})
}
func (p *ecPoint) javaHash(vm *VM) int32 {
	if p.x == nil {
		return 0
	}
	a, b := vm.hash(vm.bigInteger(p.x)), vm.hash(vm.bigInteger(p.y))
	if vm.modern() {
		return a << (uint(5+b) & 31)
	}
	return a*31 + b
}
func (p *ecPoint) javaEqual(o any) bool {
	q, ok := o.(*ecPoint)
	return ok && (p == q || p.x != nil && q.x != nil && p.x.Cmp(q.x) == 0 && p.y.Cmp(q.y) == 0)
}

// ecCurve is the payload of an ECParameterSpec, and ellipticCurve of its curve. They are
// always one of NIST's.
type ecCurve struct{ elliptic.Curve }

func (ecCurve) javaKind() string { return "ECParameterSpec" }

type ellipticCurve struct{ elliptic.Curve }

func (ellipticCurve) javaKind() string     { return "EllipticCurve" }
func (ellipticCurve) javaText(*VM) string  { return "java.security.spec.EllipticCurve" }
func (e ellipticCurve) javaHash(*VM) int32 { return 0 }
func (e ellipticCurve) javaEqual(o any) bool {
	f, ok := o.(ellipticCurve)
	return ok && e.Curve == f.Curve
}

// ecSpec is the payload of an ECPublicKeySpec or an ECPrivateKeySpec.
type ecSpec struct {
	point  *Object
	s      *big.Int
	params *Object
}

func (*ecSpec) javaKind() string         { return "ECKeySpec" }
func (s *ecSpec) cloneWith(c cloner) any { return &ecSpec{c.object(s.point), s.s, c.object(s.params)} }

// key checks the numbers of a specification and makes a key of them.
func (s *ecSpec) key() (*ECKey, string) {
	curve := s.params.Value.(ecCurve).Curve
	if s.point == nil {
		if s.s.Sign() <= 0 || s.s.Cmp(curve.Params().N) >= 0 {
			return nil, "invalid private key"
		}
		x, y := curve.ScalarBaseMult(s.s.Bytes())
		return &ECKey{pub: &ecdsa.PublicKey{Curve: curve, X: x, Y: y}, d: s.s}, ""
	}
	p := s.point.Value.(*ecPoint)
	k := &ecdsa.PublicKey{Curve: curve, X: p.x, Y: p.y}
	if p.x == nil || p.x.Sign() < 0 || p.y.Sign() < 0 {
		return nil, "error:0f00007b:Elliptic curve routines:OPENSSL_internal:POINT_IS_NOT_ON_CURVE"
	} else if _, err := k.ECDH(); err != nil {
		return nil, "error:0f00007b:Elliptic curve routines:OPENSSL_internal:POINT_IS_NOT_ON_CURVE"
	}
	return &ECKey{pub: k}, ""
}

// ---- agreement ---------------------------------------------------------------

// keyAgreement is the payload of a javax.crypto.KeyAgreement.
type keyAgreement struct {
	provider string
	name     string
	kind     string // ECDH, DH or XDH
	key      any
	secret   []byte
}

func (*keyAgreement) javaKind() string       { return "KeyAgreement" }
func (k *keyAgreement) cloneWith(cloner) any { c := *k; return &c }

func agree(private, public any) ([]byte, error) {
	switch k := private.(type) {
	case *ECKey:
		p, ok := public.(*ECKey)
		if !ok || k.pub.Curve != p.pub.Curve {
			return nil, errKeyType
		}
		mine, err := (&ecdsa.PrivateKey{PublicKey: *k.pub, D: k.d}).ECDH()
		if err != nil {
			return nil, err
		}
		theirs, err := p.pub.ECDH()
		if err != nil {
			return nil, err
		}
		return mine.ECDH(theirs)
	case *dsaKey:
		p, ok := public.(*dsaKey)
		if !ok || !p.dh || p.y == nil || p.p.Cmp(k.p) != 0 || p.g.Cmp(k.g) != 0 {
			return nil, errKeyType
		}
		s := new(big.Int).Exp(p.y, k.x, k.p)
		return s.FillBytes(make([]byte, (k.p.BitLen()+7)/8)), nil
	case *xdhKey:
		p, ok := public.(*xdhKey)
		if !ok {
			return nil, errKeyType
		}
		mine, err := ecdh.X25519().NewPrivateKey(k.private)
		if err != nil {
			return nil, err
		}
		theirs, err := ecdh.X25519().NewPublicKey(p.public)
		if err != nil {
			return nil, err
		}
		return mine.ECDH(theirs)
	}
	return nil, errKeyType
}

func init() {
	const (
		S    = "Ljava/lang/String;"
		B    = "Ljava/math/BigInteger;"
		Key_ = "Ljava/security/Key;"
		APS  = "Ljava/security/spec/AlgorithmParameterSpec;"
		Rnd  = "Ljava/security/SecureRandom;"
		Pt   = "Ljava/security/spec/ECPoint;"
		EPS  = "Ljava/security/spec/ECParameterSpec;"
		sp   = "java/security/spec/"
		cs   = "javax/crypto/spec/"
	)
	noNull := func(c *call, n int) bool {
		for i := range n {
			c.null = c.null || c.obj(i) == nil
		}
		return !c.null
	}
	bigs := func(c *call, n int) []*big.Int {
		if !noNull(c, n) {
			return nil
		}
		out := make([]*big.Int, n)
		for i := range out {
			out[i] = c.big(i)
		}
		return out
	}

	// ---- DSA and DH
	spec := func(n int, make func(c *call, v []*big.Int) any) javaFunc {
		return func(c *call) any {
			v := bigs(c, n)
			if c.threw() {
				return nil
			}
			return make(c, v)
		}
	}
	statics[sp+"DSAParameterSpec-><init>("+B+B+B+")V"] = spec(3, func(_ *call, v []*big.Int) any { return &dsaParams{p: v[0], q: v[1], g: v[2]} })
	statics[cs+"DHParameterSpec-><init>("+B+B+")V"] = spec(2, func(_ *call, v []*big.Int) any { return &dsaParams{dh: true, p: v[0], g: v[1]} })
	statics[cs+"DHParameterSpec-><init>("+B+B+"I)V"] = spec(2, func(c *call, v []*big.Int) any {
		return &dsaParams{dh: true, p: v[0], g: v[1], bits: c.int(2)}
	})
	statics[sp+"DSAPublicKeySpec-><init>("+B+B+B+B+")V"] = spec(4, func(_ *call, v []*big.Int) any { return &dsaKey{y: v[0], p: v[1], q: v[2], g: v[3]} })
	statics[sp+"DSAPrivateKeySpec-><init>("+B+B+B+B+")V"] = spec(4, func(_ *call, v []*big.Int) any { return &dsaKey{x: v[0], p: v[1], q: v[2], g: v[3]} })
	statics[cs+"DHPublicKeySpec-><init>("+B+B+B+")V"] = spec(3, func(_ *call, v []*big.Int) any { return &dsaKey{dh: true, y: v[0], p: v[1], g: v[2]} })
	statics[cs+"DHPrivateKeySpec-><init>("+B+B+B+")V"] = spec(3, func(_ *call, v []*big.Int) any { return &dsaKey{dh: true, x: v[0], p: v[1], g: v[2]} })
	for method, get := range map[string]func(*dsaKey) *big.Int{"getP": func(k *dsaKey) *big.Int { return k.p }, "getQ": func(k *dsaKey) *big.Int { return k.q },
		"getG": func(k *dsaKey) *big.Int { return k.g }, "getX": func(k *dsaKey) *big.Int { return k.x }, "getY": func(k *dsaKey) *big.Int { return k.y }} {
		methods["DSAKey."+method+"()"+B] = func(c *call) any { return c.vm.bigInteger(get(c.recv.Value.(*dsaKey))) }
		if method < "getX" {
			methods["DSAParams."+method+"()"+B] = func(c *call) any { return c.vm.bigInteger(get((*dsaKey)(c.recv.Value.(*dsaParams)))) }
		}
	}
	methods["DSAParams.getL()I"] = func(c *call) any { return int32(c.recv.Value.(*dsaParams).bits) }
	params := func(c *call) any {
		k := *c.recv.Value.(*dsaKey)
		if k.x, k.y = nil, nil; k.dh {
			return c.vm.object(cs+"DHParameterSpec", (*dsaParams)(&k))
		}
		return c.vm.object(sp+"DSAParameterSpec", (*dsaParams)(&k))
	}
	encoded := func(kind string, encode func(v any) (string, []byte), alg func(v any) string) {
		define(kind, map[string]javaFunc{
			"getEncoded()[B":     func(c *call) any { _, der := encode(c.recv.Value); return c.vm.byteArray(der) },
			"getFormat()" + S:    func(c *call) any { f, _ := encode(c.recv.Value); return c.vm.str(f) },
			"getAlgorithm()" + S: func(c *call) any { return c.vm.str(alg(c.recv.Value)) },
		})
	}
	encoded("DSAKey", func(v any) (string, []byte) { return v.(*dsaKey).encode() }, func(v any) string {
		if v.(*dsaKey).dh {
			return "DH"
		}
		return "DSA"
	})
	methods["DSAKey.getParams()Ljava/security/interfaces/DSAParams;"] = params
	methods["DSAKey.getParams()Ljavax/crypto/spec/DHParameterSpec;"] = params
	encoded("XDHKey", func(v any) (string, []byte) { return v.(*xdhKey).encode() }, func(any) string { return "XDH" })

	// ---- curves
	statics[sp+"ECPoint-><init>("+B+B+")V"] = func(c *call) any {
		if v := bigs(c, 2); v != nil {
			return &ecPoint{v[0], v[1]}
		}
		return nil
	}
	point := func(c *call) *ecPoint { return c.recv.Value.(*ecPoint) }
	number := func(c *call, n *big.Int) any {
		if n == nil {
			return nil
		}
		return c.vm.bigInteger(n)
	}
	define("ECPoint", map[string]javaFunc{
		"getAffineX()" + B: func(c *call) any { return number(c, point(c).x) },
		"getAffineY()" + B: func(c *call) any { return number(c, point(c).y) },
	})
	curveObject := func(vm *VM, e elliptic.Curve) *Object { return vm.object(sp+"ECParameterSpec", ecCurve{e}) }
	param := func(c *call) *elliptic.CurveParams { return c.recv.Value.(ecCurve).Params() }
	a := func(p *elliptic.CurveParams) *big.Int { return new(big.Int).Sub(p.P, big.NewInt(3)) }
	define("ECParameterSpec", map[string]javaFunc{
		"getCurve()Ljava/security/spec/EllipticCurve;": func(c *call) any {
			return c.vm.object(sp+"EllipticCurve", ellipticCurve{c.recv.Value.(ecCurve).Curve})
		},
		"getGenerator()" + Pt: func(c *call) any { return c.vm.object(sp+"ECPoint", &ecPoint{param(c).Gx, param(c).Gy}) },
		"getOrder()" + B:      func(c *call) any { return c.vm.bigInteger(param(c).N) },
		"getCofactor()I":      func(*call) any { return int32(1) },
	})
	define("EllipticCurve", map[string]javaFunc{
		"getA()" + B:  func(c *call) any { return c.vm.bigInteger(a(c.recv.Value.(ellipticCurve).Params())) },
		"getB()" + B:  func(c *call) any { return c.vm.bigInteger(c.recv.Value.(ellipticCurve).Params().B) },
		"getSeed()[B": func(*call) any { return nil },
		"getField()Ljava/security/spec/ECField;": func(c *call) any {
			return c.vm.object(sp+"ECFieldFp", primeField{c.recv.Value.(ellipticCurve).Params().P})
		},
	})
	methods["ECFieldFp.getP()"+B] = func(c *call) any { return c.vm.bigInteger(c.recv.Value.(primeField).Int) }
	methods["ECFieldFp.getFieldSize()I"] = func(c *call) any { return int32(c.recv.Value.(primeField).BitLen()) }
	methods["ECKey.getParams()"+EPS] = func(c *call) any { return curveObject(c.vm, c.recv.Value.(*ECKey).pub.Curve) }
	methods["ECKey.getW()"+Pt] = func(c *call) any {
		k := c.recv.Value.(*ECKey).pub
		return c.vm.object(sp+"ECPoint", &ecPoint{k.X, k.Y})
	}
	statics[sp+"ECFieldFp-><init>("+B+")V"] = spec(1, func(_ *call, v []*big.Int) any { return primeField{v[0]} })
	// Curves that a program describes itself: known only if they are NIST's.
	statics[sp+"EllipticCurve-><init>(Ljava/security/spec/ECField;"+B+B+")V"] = func(c *call) any {
		if !noNull(c, 3) {
			return nil
		}
		f, _ := c.obj(0).Value.(primeField)
		for _, e := range []elliptic.Curve{elliptic.P224(), elliptic.P256(), elliptic.P384(), elliptic.P521()} {
			if p := e.Params(); f.Int != nil && p.P.Cmp(f.Int) == 0 && p.B.Cmp(c.big(2)) == 0 && a(p).Cmp(c.big(1)) == 0 {
				return ellipticCurve{e}
			}
		}
		c.unknown = true
		return nil
	}
	statics[sp+"ECParameterSpec-><init>(Ljava/security/spec/EllipticCurve;"+Pt+B+"I)V"] = func(c *call) any {
		if !noNull(c, 3) {
			return nil
		}
		e, ok := c.obj(0).Value.(ellipticCurve)
		p, ok2 := c.obj(1).Value.(*ecPoint)
		if c.unknown = !ok || !ok2 || p.x.Cmp(e.Params().Gx) != 0 || c.big(2).Cmp(e.Params().N) != 0 || c.int(3) != 1; c.unknown {
			return nil
		}
		return ecCurve{e.Curve}
	}
	ofCurve := func(c *call) bool {
		if !noNull(c, 2) {
			return false
		}
		_, ok := c.obj(1).Value.(ecCurve)
		c.unknown = !ok
		return ok
	}
	statics[sp+"ECPublicKeySpec-><init>("+Pt+EPS+")V"] = func(c *call) any {
		if !ofCurve(c) {
			return nil
		}
		return &ecSpec{point: c.obj(0), params: c.obj(1)}
	}
	statics[sp+"ECPrivateKeySpec-><init>("+B+EPS+")V"] = func(c *call) any {
		if !ofCurve(c) {
			return nil
		}
		return &ecSpec{s: c.big(0), params: c.obj(1)}
	}
	define("ECKeySpec", map[string]javaFunc{
		"getW()" + Pt:       func(c *call) any { return c.recv.Value.(*ecSpec).point },
		"getS()" + B:        func(c *call) any { return c.vm.bigInteger(c.recv.Value.(*ecSpec).s) },
		"getParams()" + EPS: func(c *call) any { return c.recv.Value.(*ecSpec).params },
	})

	// ---- KeyAgreement
	const KA = "javax/crypto/KeyAgreement"
	get := func(c *call) any {
		name := c.str(0)
		if c.threw() {
			return nil
		}
		kind := map[string]string{"ECDH": "ECDH", "DH": "DH", "DIFFIEHELLMAN": "DH", "XDH": "XDH", "X25519": "XDH"}[strings.ToUpper(name)]
		if kind == "" || kind == "XDH" && !c.vm.modern() {
			return c.throwf("java/security/NoSuchAlgorithmException", "Algorithm %s not available", name)
		}
		return c.vm.object(KA, &keyAgreement{name: name, kind: kind})
	}
	statics[KA+"->getInstance("+S+")L"+KA+";"] = get
	statics[KA+"->getInstance("+S+S+")L"+KA+";"] = func(c *call) any {
		if !c.checkProvider("javax/crypto/Cipher", c.str(0), c.str(1)) {
			return nil
		}
		return get(c)
	}
	start := func(c *call) any {
		k, o := c.recv.Value.(*keyAgreement), c.obj(0)
		if o == nil {
			return c.throwf(exKey, "key == null")
		}
		ok := false
		switch key := o.Value.(type) {
		case *ECKey:
			ok = k.kind == "ECDH" && key.d != nil
		case *dsaKey:
			ok = k.kind == "DH" && key.dh && key.x != nil
		case *xdhKey:
			ok = k.kind == "XDH" && key.private != nil
		}
		if !ok {
			return c.throwf(exKey, "Not a private key: %s", o.Class.Name)
		}
		k.key, k.secret = o.Value, nil
		return nil
	}
	secret := func(c *call) []byte {
		k := c.recv.Value.(*keyAgreement)
		if k.secret == nil {
			c.throwf(exIllegalState, "Key agreement not completed")
			return nil
		}
		s := k.secret
		if k.kind != "ECDH" || !c.vm.modern() {
			k.secret = nil
		}
		return bytes.Clone(s)
	}
	define("KeyAgreement", map[string]javaFunc{
		"getAlgorithm()" + S:              func(c *call) any { return c.vm.str(c.recv.Value.(*keyAgreement).name) },
		"init(" + Key_ + ")V":             start,
		"init(" + Key_ + Rnd + ")V":       start,
		"init(" + Key_ + APS + ")V":       start,
		"init(" + Key_ + APS + Rnd + ")V": start,
		"doPhase(" + Key_ + "Z)" + Key_: func(c *call) any {
			k, o := c.recv.Value.(*keyAgreement), c.obj(0)
			switch {
			case k.key == nil:
				return c.throwf(exIllegalState, "KeyAgreement not initialized")
			case o == nil:
				return c.throwf(exKey, "key == null")
			case !c.args.GetBooleanArg(1):
				if c.unknown = k.kind == "DH"; !c.unknown { // of more than two
					return c.throwf(exIllegalState, "%s only supports two parties", k.kind)
				}
				return nil
			}
			var err error
			if k.secret, err = agree(k.key, o.Value); err != nil {
				return c.throwf(exKey, "%s", err.Error())
			}
			return nil
		},
		"generateSecret()[B": func(c *call) any {
			s := secret(c)
			if c.threw() {
				return nil
			}
			return c.vm.byteArray(s)
		},
		"generateSecret([BI)I": func(c *call) any {
			k := c.recv.Value.(*keyAgreement)
			out, at, was := c.bytes(0), c.int(1), k.secret
			s := secret(c)
			if c.threw() {
				return nil
			}
			if at < 0 || at+len(s) > len(out) {
				k.secret = was
				return c.throwf("javax/crypto/ShortBufferException", "Needed: %d, available: %d", len(s), len(out)-at)
			}
			return int32(copy(out[at:], s))
		},
		"generateSecret(" + S + ")Ljavax/crypto/SecretKey;": func(c *call) any {
			alg := c.str(0)
			s := secret(c)
			if c.threw() {
				return nil
			}
			return c.vm.object(cs+"SecretKeySpec", &Key{alg: alg, data: s})
		},
	})
}

// primeField is the payload of an ECFieldFp.
type primeField struct{ *big.Int }

func (primeField) javaKind() string { return "ECFieldFp" }

func generateXDH(random func([]byte)) *xdhKey {
	k := make([]byte, 32)
	random(k)
	private, err := ecdh.X25519().NewPrivateKey(k)
	if err != nil {
		panic(fmt.Sprintf("X25519: %v", err)) // any 32 bytes are one
	}
	return &xdhKey{public: private.PublicKey().Bytes(), private: k}
}
