package dvm

import (
	"bytes"
	"encoding/asn1"
	"slices"
	"strings"
	"sync"
)

// The providers of java.security as objects, and AlgorithmParameters.

// provider is the payload of a java.security.Provider: its name.
type provider string

func (provider) javaKind() string { return "Provider" }
func (p provider) javaText(vm *VM) string {
	return string(p) + " version " + javaFloat(p.version(vm), 64)
}
func (p provider) javaHash(vm *VM) int32 { return vm.identityHash(nil) }
func (p provider) javaEqual(o any) bool  { return p == o }

func (p provider) version(vm *VM) float64 {
	switch {
	case p != "BC":
		return 1
	case vm.host.API >= 36:
		return 1.77
	case vm.modern():
		return 1.68
	}
	return 1.52
}

// providers are those that an app finds, in their order.
func (vm *VM) providers() []string {
	if vm.modern() {
		return []string{"AndroidNSSP", "AndroidOpenSSL", "CertPathProvider", "AndroidKeyStoreBCWorkaround", "BC", "HarmonyJSSE", "AndroidKeyStore"}
	}
	return []string{"AndroidOpenSSL", "AndroidKeyStoreBCWorkaround", "BC", "Crypto", "HarmonyJSSE", "AndroidKeyStore"}
}

func (vm *VM) provider(name string) *Object {
	return vm.constant("provider "+name, "java/security/Provider", provider(name))
}

// provided is a payload that remembers the provider it was asked of.
type provided interface{ from() *string }

func (x *Cipher) from() *string           { return &x.provider }
func (d *Digest) from() *string           { return &d.provider }
func (s *Signer) from() *string           { return &s.provider }
func (g *keyPairGenerator) from() *string { return &g.provider }
func (g *keyGenerator) from() *string     { return &g.provider }
func (k *keyAgreement) from() *string     { return &k.provider }

// providerOf is who answers when nobody was asked for.
func (vm *VM) providerOf(v any) string {
	const conscrypt = "AndroidOpenSSL"
	if p, ok := v.(provided); ok && *p.from() != "" {
		return *p.from()
	}
	bc := false
	switch v := v.(type) {
	case *Cipher:
		bc = v.rsa == nil && !v.openSSL()
	case *Signer:
		bc = v.isDSA
	case *keyPairGenerator:
		bc = v.other == "DSA"
	case *keyAgreement:
		bc = v.kind == "DH"
	case keyFactory:
		alg := algorithmOfFactory(string(v))
		bc = alg == "DSA" || alg == "DH"
	case *keyGenerator:
		alg := strings.ToUpper(v.alg)
		bc = !vm.modern() || alg == "DES" || alg == "BLOWFISH" || alg == "RC2"
	case secretFactory:
		alg := strings.ToUpper(string(v))
		bc = !vm.modern() || alg != "DESEDE" && alg != "TDEA"
	}
	if bc {
		return "BC"
	}
	return conscrypt
}

// withProviders adds, once, a getInstance that takes a Provider for each that takes the
// name of one, and makes both remember it.
var withProviders = sync.OnceFunc(func() {
	const S, two = "Ljava/lang/String;", "->getInstance(Ljava/lang/String;Ljava/lang/String;)"
	for sig, fn := range statics {
		class, result, ok := strings.Cut(sig, two)
		if !ok {
			continue
		}
		get := func(c *call) any {
			r := fn(c)
			if o, ok := r.(*Object); ok && o != nil && !c.threw() {
				if p, ok := o.Value.(provided); ok {
					*p.from() = c.str(1)
				}
			}
			return r
		}
		statics[sig] = get
		statics[class+"->getInstance("+S+"Ljava/security/Provider;)"+result] = func(c *call) any {
			if c.obj(1) == nil {
				return c.throwf(exIllegal, "missing provider")
			}
			return get(c)
		}
	}
})

// algorithmParams is the payload of a java.security.AlgorithmParameters.
type algorithmParams struct {
	alg  string
	spec *Object
}

func (*algorithmParams) javaKind() string { return "AlgorithmParameters" }
func (a *algorithmParams) cloneWith(c cloner) any {
	return &algorithmParams{a.alg, c.object(a.spec)}
}

type gcmParams struct {
	IV  []byte
	Tag int `asn1:"optional,default:12"`
}

func init() {
	const (
		S    = "Ljava/lang/String;"
		Prov = "Ljava/security/Provider;"
		AP   = "Ljava/security/AlgorithmParameters;"
		APS  = "Ljava/security/spec/AlgorithmParameterSpec;"
		Key_ = "Ljava/security/Key;"
		Rnd  = "Ljava/security/SecureRandom;"
		sec  = "java/security/"
		exPS = "java/security/spec/InvalidParameterSpecException"
	)
	define("Provider", map[string]javaFunc{
		"getName()" + S:       func(c *call) any { return c.vm.str(string(c.recv.Value.(provider))) },
		"getVersion()D":       func(c *call) any { return c.recv.Value.(provider).version(c.vm) },
		"getVersionStr()" + S: func(c *call) any { return c.vm.str(javaFloat(c.recv.Value.(provider).version(c.vm), 64)) },
		"getInfo()" + S: func(c *call) any {
			switch p := c.recv.Value.(provider); p {
			case "AndroidOpenSSL":
				return c.vm.str("Android's OpenSSL-backed security provider")
			case "BC":
				return c.vm.str("BouncyCastle Security Provider v" + javaFloat(p.version(c.vm), 64))
			}
			c.unknown = true
			return nil
		},
	})
	get := func(c *call) any {
		name := c.str(0)
		if c.threw() || !slices.Contains(c.vm.providers(), name) {
			return nil
		}
		return c.vm.provider(name)
	}
	defineStatic(sec+"Security", map[string]javaFunc{
		"getProvider(" + S + ")" + Prov: get,
		"getProviders()[" + Prov: func(c *call) any {
			var all []*Object
			for _, name := range c.vm.providers() {
				all = append(all, c.vm.provider(name))
			}
			return c.vm.object("["+Prov, all)
		},
	})
	for _, kind := range []string{"Cipher", "Mac", "MessageDigest", "Signer", "KeyFactory", "KeyPairGenerator", "KeyGenerator", "SecretKeyFactory", "KeyAgreement",
		"CertificateFactory", "SecureRandom"} {
		methods[kind+".getProvider()"+Prov] = func(c *call) any { return c.vm.provider(c.vm.providerOf(c.recv.Value)) }
	}

	// ---- AlgorithmParameters
	known := map[string]bool{"AES": true, "DES": true, "DESEDE": true, "BLOWFISH": true, "RC2": true, "GCM": true, "EC": true, "CHACHA20": true}
	instance := func(c *call) any {
		name := c.str(0)
		if c.threw() {
			return nil
		}
		if c.unknown = !known[strings.ToUpper(name)]; c.unknown {
			return nil
		}
		return c.vm.object(sec+"AlgorithmParameters", &algorithmParams{alg: name})
	}
	statics[sec+"AlgorithmParameters->getInstance("+S+")"+AP] = instance
	statics[sec+"AlgorithmParameters->getInstance("+S+S+")"+AP] = instance
	params := func(c *call) *algorithmParams { return c.recv.Value.(*algorithmParams) }
	encode := func(c *call) any {
		p := params(c)
		if p.spec == nil {
			c.unknown = true
			return nil
		}
		var der []byte
		switch v := p.spec.Value.(type) {
		case *IV:
			if strings.EqualFold(p.alg, "GCM") {
				if v.tagBits == 96 { // the default is left out
					der, _ = asn1.Marshal(struct{ IV []byte }{v.data})
				} else {
					der, _ = asn1.Marshal(struct {
						IV  []byte
						Tag int
					}{v.data, v.tagBits / 8})
				}
			} else {
				der, _ = asn1.Marshal(v.data)
			}
		case ecCurve:
			der, _ = asn1.Marshal(curveOIDs[v.Params().Name])
		}
		c.unknown = der == nil
		return c.vm.byteArray(der)
	}
	decode := func(c *call) any {
		p, b := params(c), c.bytes(0)
		if c.threw() {
			return nil
		}
		bad := func() any { return c.throwf("java/io/IOException", "Error reading ASN.1 encoding") }
		switch strings.ToUpper(p.alg) {
		case "GCM":
			var g gcmParams
			if _, err := asn1.Unmarshal(b, &g); err != nil {
				return bad()
			}
			p.spec = c.vm.object("javax/crypto/spec/GCMParameterSpec", &IV{data: g.IV, tagBits: 8 * g.Tag})
		case "EC":
			var oid asn1.ObjectIdentifier
			if _, err := asn1.Unmarshal(b, &oid); err != nil {
				return bad()
			}
			for name, o := range curveOIDs {
				if o.Equal(oid) {
					p.spec = c.vm.object(sec+"spec/ECParameterSpec", ecCurve{curves[name]})
				}
			}
			c.unknown = p.spec == nil
		default:
			var iv []byte
			if _, err := asn1.Unmarshal(b, &iv); err != nil {
				return bad()
			}
			p.spec = c.vm.object("javax/crypto/spec/IvParameterSpec", &IV{data: iv})
		}
		return nil
	}
	define("AlgorithmParameters", map[string]javaFunc{
		"getAlgorithm()" + S:   func(c *call) any { return c.vm.str(params(c).alg) },
		"getProvider()" + Prov: func(c *call) any { return c.vm.provider("AndroidOpenSSL") },
		"init(" + APS + ")V": func(c *call) any {
			p, o := params(c), c.obj(0)
			ok := false
			if o != nil {
				switch v := o.Value.(type) {
				case *IV:
					ok = !strings.EqualFold(p.alg, "EC") && strings.EqualFold(p.alg, "GCM") == (v.tagBits != 0)
				case ecCurve:
					ok = strings.EqualFold(p.alg, "EC")
				case *keyGenSpec:
					if e := curves[v.curve]; e != nil && strings.EqualFold(p.alg, "EC") {
						o, ok = c.vm.object(sec+"spec/ECParameterSpec", ecCurve{e}), true
					}
				}
			}
			if !ok {
				return c.throwf(exPS, "Only %s is supported", map[bool]string{true: "GCMParameterSpec", false: "IvParameterSpec"}[strings.EqualFold(p.alg, "GCM")])
			}
			p.spec = o
			return nil
		},
		"init([B)V":               decode,
		"init([B" + S + ")V":      decode,
		"getEncoded()[B":          encode,
		"getEncoded(" + S + ")[B": encode,
		"getParameterSpec(Ljava/lang/Class;)" + APS: func(c *call) any {
			c.null = c.obj(0) == nil
			if c.threw() {
				return nil
			}
			class, _ := c.obj(0).Value.(*Class)
			p := params(c)
			if c.unknown = class == nil || p.spec == nil; c.unknown {
				return nil
			}
			if class.Name == p.spec.Class.Name || class.Name == sec+"spec/AlgorithmParameterSpec" {
				return p.spec
			}
			if e, ok := p.spec.Value.(ecCurve); ok && class.Name == sec+"spec/ECGenParameterSpec" {
				return c.vm.object(class.Name, &keyGenSpec{curve: curveOIDs[e.Params().Name].String()})
			}
			return c.throwf(exPS, "Incompatible AlgorithmParametersSpec class: %s", strings.ReplaceAll(class.Name, "/", "."))
		},
	})
	methods["KeyGenParameterSpec.getName()"+S] = func(c *call) any { return c.vm.str(c.recv.Value.(*keyGenSpec).curve) }
	methods["Cipher.getParameters()"+AP] = func(c *call) any {
		x := c.recv.Value.(*Cipher)
		if c.unknown = x.rsa != nil || x.pbe != nil; c.unknown || len(x.iv) == 0 {
			return nil
		}
		if x.mode == "GCM" {
			return c.vm.object(sec+"AlgorithmParameters", &algorithmParams{"GCM", c.vm.object("javax/crypto/spec/GCMParameterSpec", &IV{data: bytes.Clone(x.iv), tagBits: x.tagBits})})
		}
		return c.vm.object(sec+"AlgorithmParameters", &algorithmParams{x.alg, c.vm.object("javax/crypto/spec/IvParameterSpec", &IV{data: bytes.Clone(x.iv)})})
	}
	bySpec := func(c *call) any {
		var spec *Object
		if o := c.obj(2); o != nil {
			p, ok := o.Value.(*algorithmParams)
			if c.unknown = !ok || p.spec == nil; c.unknown {
				return nil
			}
			spec = p.spec
		}
		return c.invoke(c.recv, "init(I"+Key_+APS+")V", c.int(0), c.obj(1), spec)
	}
	methods["Cipher.init(I"+Key_+AP+")V"], methods["Cipher.init(I"+Key_+AP+Rnd+")V"] = bySpec, bySpec
	methods["Cipher.init(ILjava/security/cert/Certificate;"+Rnd+")V"] = func(c *call) any {
		return c.invoke(c.recv, "init(ILjava/security/cert/Certificate;)V", c.int(0), c.obj(1))
	}
	methods["Cipher.getExemptionMechanism()Ljavax/crypto/ExemptionMechanism;"] = func(*call) any { return nil }
	limit := func(r any) javaFunc {
		return func(c *call) any {
			c.null = c.obj(0) == nil
			return r
		}
	}
	statics["javax/crypto/Cipher->getMaxAllowedKeyLength("+S+")I"] = limit(int32(1<<31 - 1))
	statics["javax/crypto/Cipher->getMaxAllowedParameterSpec("+S+")"+APS] = limit(nil)
	methods["Mac.init("+Key_+APS+")V"] = func(c *call) any {
		if c.obj(1) != nil {
			return c.throwf(exParameter, "unknown parameter type")
		}
		return c.invoke(c.recv, "init("+Key_+")V", c.obj(0))
	}
	// The MAC goes on as it was if there is no room for it; a digest starts anew.
	methods["Mac.doFinal([BI)V"] = func(c *call) any {
		out, at, d := []byte(nil), c.int(1), c.recv.Value.(*Digest)
		if c.obj(0) != nil {
			out = c.bytes(0)
		}
		if at < 0 || len(out)-at < newHash(d.alg[4:])().Size() {
			return c.throwf("javax/crypto/ShortBufferException", "Cannot store MAC in output buffer")
		}
		if sum, _ := c.invoke(c.recv, "doFinal()[B").(*Object); sum != nil {
			copy(out[at:], sum.Value.([]byte))
		}
		return nil
	}
	methods["MessageDigest.digest([BII)I"] = func(c *call) any {
		if c.obj(0) == nil {
			return c.throwf(exIllegal, "No output buffer given")
		}
		out, at, most := c.bytes(0), c.int(1), c.int(2)
		if len(out)-at < most {
			return c.throwf(exIllegal, "Output buffer too small for specified offset and length")
		}
		sum, _ := c.invoke(c.recv, "digest()[B").(*Object)
		if sum == nil {
			return nil
		}
		switch n := len(sum.Value.([]byte)); {
		case most < n:
			return c.throwf("java/security/DigestException", "partial digests not returned")
		case at < 0 || len(out)-at < n:
			return c.throwf("java/security/DigestException", "insufficient space in the output buffer to store the digest")
		}
		return int32(copy(out[at:], sum.Value.([]byte)))
	}

	// ---- SecureRandom
	statics[sec+"SecureRandom->getInstance("+S+S+")"+Rnd] = func(c *call) any { return statics[sec+"SecureRandom->getInstance("+S+")"+Rnd](c) }
	statics[sec+"SecureRandom->getInstanceStrong()"+Rnd] = func(c *call) any { return c.vm.object(sec+"SecureRandom", android("SecureRandom")) }
	statics[sec+"SecureRandom->getSeed(I)[B"] = func(c *call) any {
		n := c.int(0)
		if c.unknown = c.vm.host.Random == nil; c.unknown {
			return nil
		}
		if n < 0 {
			class := exIllegal
			if c.vm.app.api < 24 {
				class = "java/lang/NegativeArraySizeException"
			}
			return c.throwf(class, "numBytes cannot be negative")
		}
		b := make([]byte, n)
		c.vm.host.Random(b)
		return c.vm.byteArray(b)
	}
}

var curveOIDs = map[string]asn1.ObjectIdentifier{"P-224": {1, 3, 132, 0, 33}, "P-256": {1, 2, 840, 10045, 3, 1, 7}, "P-384": {1, 3, 132, 0, 34}, "P-521": {1, 3, 132, 0, 35}}
