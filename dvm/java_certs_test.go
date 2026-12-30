package dvm

import (
	"bufio"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// readRef reads the lines of a reference, "case<TAB>value".
func readRef(t *testing.T, file string, each func(fields []string)) {
	t.Helper()
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	s.Buffer(nil, 1<<20)
	for s.Scan() {
		each(strings.Split(s.Text(), "\t"))
	}
}

var escapeRef = strings.NewReplacer("\\", "\\\\", "\n", "\\n", "\r", "\\r", "\t", "\\t", "\x00", "\\0")

const (
	tX500  = "Ljavax/security/auth/x500/X500Principal;"
	x500C  = "javax/security/auth/x500/X500Principal"
	x509C  = "java/security/cert/X509Certificate"
	tBig   = "Ljava/math/BigInteger;"
	certF  = "java/security/cert/CertificateFactory"
	tInput = "Ljava/io/InputStream;"
)

func (j java) certificate(pemOrDER []byte) *Object {
	f := j.call(nil, certF+"->getInstance("+tS+")L"+certF+";", "X.509").(*Object)
	r := j.call(f, certF+"->generateCertificate("+tInput+")Ljava/security/cert/Certificate;", NewInputStream(j.vm, pemOrDER))
	o, _ := r.(*Object)
	return o
}

func (j java) principal(o *Object, what string) string {
	switch what {
	case "text":
		return j.show(j.call(o, "java/lang/Object->toString()"+tS))
	case "rfc2253":
		return j.show(j.call(o, x500C+"->getName()"+tS))
	case "rfc1779":
		return j.show(j.call(o, x500C+"->getName("+tS+")"+tS, "RFC1779"))
	case "hash":
		return j.show(j.call(o, "java/lang/Object->hashCode()I"))
	case "der":
		return j.show(j.call(o, x500C+"->getEncoded()[B"))
	}
	return "?"
}

// TestCertificatesAsJVM reads certificates of many kinds, and compares all that a JVM says
// of them, of names, and of keys (testdata/RefCerts.java).
func TestCertificatesAsJVM(t *testing.T) {
	j := java{t, NewVM()}
	j.vm.SetHost(Host{API: 34, Random: func(b []byte) { clear(b); b[len(b)-1] = 5 }})
	var cert, name *Object
	keys := map[string]*Object{}
	key := func(der string, private bool, alg string) *Object {
		b, _ := hex.DecodeString(der)
		kf := j.call(nil, "java/security/KeyFactory->getInstance("+tS+")Ljava/security/KeyFactory;", alg).(*Object)
		if private {
			return j.call(kf, "java/security/KeyFactory->generatePrivate(Ljava/security/spec/KeySpec;)Ljava/security/PrivateKey;", j.make("java/security/spec/PKCS8EncodedKeySpec", "([B)V", b)).(*Object)
		}
		return j.call(kf, "java/security/KeyFactory->generatePublic(Ljava/security/spec/KeySpec;)Ljava/security/PublicKey;", j.make("java/security/spec/X509EncodedKeySpec", "([B)V", b)).(*Object)
	}
	const (
		aKey   = "Ljava/security/Key;"
		sig    = "java/security/Signature"
		params = "Ljava/security/spec/ECParameterSpec;"
	)
	last := ""
	readRef(t, "testdata/java_ref_certs.txt", func(f []string) {
		p, want, got := strings.Split(f[0], "."), f[1], ""
		str := func(o *Object, sig string, args ...any) string { return j.show(j.call(o, sig, args...)) }
		none := func(o *Object, sig string, args ...any) string {
			if r := j.call(o, sig, args...); r != nil {
				return j.show(r)
			}
			return "-"
		}
		set := func(sig string) string {
			r, _ := j.call(cert, sig).(*Object)
			if r == nil {
				return "null"
			}
			var all []string
			for _, o := range r.Value.(*Map).keys() {
				all = append(all, o.Value.(string))
			}
			slices.Sort(all)
			return "[" + strings.Join(all, ", ") + "]"
		}
		switch p[0] {
		case "cert":
			at := x509C + "->"
			switch p[2] {
			case "encoded":
				der, _ := hex.DecodeString(want)
				cert = j.certificate(der)
				got = str(cert, at+"getEncoded()[B")
				text := []byte("a line before\n-----BEGIN CERTIFICATE-----\n" + base64.StdEncoding.EncodeToString(der) + "\n-----END CERTIFICATE-----\n")
				if again := j.certificate(text); !javaEquals(cert, again) {
					t.Errorf("%s from PEM is another one", f[0])
				}
			case "version":
				got = str(cert, at+"getVersion()I")
			case "serial":
				got = str(cert, at+"getSerialNumber()"+tBig)
			case "notBefore", "notAfter":
				got = str(j.call(cert, at+"get"+strings.ToUpper(p[2][:1])+p[2][1:]+"()Ljava/util/Date;").(*Object), "java/util/Date->getTime()J")
			case "tbs":
				got = str(cert, at+"getTBSCertificate()[B")
			case "signature":
				got = str(cert, at+"getSignature()[B")
			case "sigOid":
				got = str(cert, at+"getSigAlgOID()"+tS)
			case "sigName":
				got = str(cert, at+"getSigAlgName()"+tS)
			case "usage":
				got = "null"
				if r, _ := j.call(cert, at+"getKeyUsage()[Z").(*Object); r != nil {
					got = strings.ReplaceAll(fmt.Sprint(r.Value), " ", ", ")
				}
			case "eku":
				got = none(cert, at+"getExtendedKeyUsage()Ljava/util/List;")
				got = strings.Replace(got, "-", "null", 1)
			case "basic":
				got = str(cert, at+"getBasicConstraints()I")
			case "san", "ian":
				got = "null"
				r, _ := j.call(cert, at+map[string]string{"san": "getSubject", "ian": "getIssuer"}[p[2]]+"AlternativeNames()Ljava/util/Collection;").(*Object)
				if r != nil {
					got = ""
					for _, l := range r.Value.(*List).items {
						i := l.Value.(*List).items
						got += j.vm.text(i[0]) + "=" + j.show(i[1]) + ";"
					}
				}
			case "critical":
				got = set(at + "getCriticalExtensionOIDs()Ljava/util/Set;")
			case "others":
				got = set(at + "getNonCriticalExtensionOIDs()Ljava/util/Set;")
			case "ext17", "ext99":
				got = none(cert, at+"getExtensionValue("+tS+")[B", "2.5.29."+p[2][3:])
			case "hash":
				got = str(cert, "java/lang/Object->hashCode()I")
			case "type":
				got = str(cert, "java/security/cert/Certificate->getType()"+tS)
			case "key":
				k := j.call(cert, "java/security/cert/Certificate->getPublicKey()Ljava/security/PublicKey;").(*Object)
				got = str(k, "java/security/Key->getEncoded()[B")
				if r := j.call(cert, at+"verify(Ljava/security/PublicKey;)V", k); r != nil {
					t.Errorf("%s does not verify with its own key: %s", f[0], j.show(r))
				}
				bad := slices.Clone([]byte(cert.Value.(certificate)))
				bad[len(bad)-40]++
				if r := j.call(j.certificate(bad), at+"verify(Ljava/security/PublicKey;)V", k); r == nil {
					t.Errorf("%s verifies when it is not itself", f[0])
				}
			case "subject", "issuer":
				who := map[string]string{"subject": "getSubjectX500Principal", "issuer": "getIssuerX500Principal"}[p[2]]
				n := j.call(cert, at+who+"()"+tX500).(*Object)
				if got = j.principal(n, p[3]); p[3] == "canonical" {
					got = n.Value.(x500Name).canonical(j.vm)
				}
			}
		case "name":
			text := f[0][5:strings.LastIndexByte(f[0], '.')]
			if what := p[len(p)-1]; what == "text" || text != last {
				last, name = text, j.make(x500C, "("+tS+")V", text)
			}
			if _, bad := name.Value.(Exception); bad {
				got = "!"
			} else if what := p[len(p)-1]; what == "canonical" {
				got = name.Value.(x500Name).canonical(j.vm)
			} else {
				got = j.principal(name, what)
			}
		case "dsa":
			switch p[1] {
			case "public", "private":
				keys[p[1]] = key(want, p[1] == "private", "DSA")
				got = str(keys[p[1]], "java/security/Key->getEncoded()[B")
			case "y":
				got = str(keys["public"], "java/security/interfaces/DSAPublicKey->getY()"+tBig)
			case "q":
				got = str(j.call(keys["public"], "java/security/interfaces/DSAKey->getParams()Ljava/security/interfaces/DSAParams;").(*Object), "java/security/interfaces/DSAParams->getQ()"+tBig)
			case "sign":
				s := j.call(nil, sig+"->getInstance("+tS+")L"+sig+";", p[2]+"withDSA").(*Object)
				verify := func(b []byte) string {
					j.call(s, sig+"->initVerify(Ljava/security/PublicKey;)V", keys["public"])
					j.call(s, sig+"->update([B)V", refMessage(33))
					return j.show(j.call(s, sig+"->verify([B)Z", b))
				}
				theirs, _ := hex.DecodeString(want)
				j.call(s, sig+"->initSign(Ljava/security/PrivateKey;)V", keys["private"])
				j.call(s, sig+"->update([B)V", refMessage(33))
				ours := j.call(s, sig+"->sign()[B").(*Object).Value.([]byte)
				if got = want; verify(theirs) != "true" || verify(ours) != "true" {
					got = "signatures that do not verify"
				}
				if theirs[len(theirs)-1]++; verify(theirs) == "true" {
					got = "one that verifies and should not"
				}
			}
		case "agree":
			ka := j.call(nil, "javax/crypto/KeyAgreement->getInstance("+tS+")Ljavax/crypto/KeyAgreement;", p[1]).(*Object)
			if r := j.call(ka, "javax/crypto/KeyAgreement->init("+aKey+")V", key(p[4], true, p[2])); r != nil {
				t.Errorf("%s: %s", f[0], j.show(r))
			}
			if r := j.call(ka, "javax/crypto/KeyAgreement->doPhase("+aKey+"Z)"+aKey, key(p[5], false, p[2]), 1); r != nil {
				t.Errorf("%s: %s", f[0], j.show(r))
			}
			got = str(ka, "javax/crypto/KeyAgreement->generateSecret()[B")
		case "ec":
			const at = "java/security/"
			if p[1] == "public" {
				keys["ec"] = key(want, false, "EC")
				got = str(keys["ec"], "java/security/Key->getEncoded()[B")
				break
			}
			w := j.call(keys["ec"], at+"interfaces/ECPublicKey->getW()Ljava/security/spec/ECPoint;").(*Object)
			s := j.call(keys["ec"], at+"interfaces/ECKey->getParams()"+params).(*Object)
			curve := j.call(s, at+"spec/ECParameterSpec->getCurve()Ljava/security/spec/EllipticCurve;").(*Object)
			switch p[1] {
			case "x", "y":
				got = str(w, at+"spec/ECPoint->getAffine"+strings.ToUpper(p[1])+"()"+tBig)
			case "point":
				got = str(w, "java/lang/Object->hashCode()I")
			case "order":
				got = str(s, at+"spec/ECParameterSpec->getOrder()"+tBig)
			case "cofactor":
				got = str(s, at+"spec/ECParameterSpec->getCofactor()I")
			case "a", "b":
				got = str(curve, at+"spec/EllipticCurve->get"+strings.ToUpper(p[1])+"()"+tBig)
			case "p":
				got = str(j.call(curve, at+"spec/EllipticCurve->getField()Ljava/security/spec/ECField;").(*Object), at+"spec/ECFieldFp->getP()"+tBig)
			case "gx":
				got = str(j.call(s, at+"spec/ECParameterSpec->getGenerator()Ljava/security/spec/ECPoint;").(*Object), at+"spec/ECPoint->getAffineX()"+tBig)
			}
		}
		if got = escapeRef.Replace(got); got != want {
			t.Errorf("%.200s = %s, want %s", f[0], got, want)
		}
	})
}

// The names of Android 6 are written by other code (Harmony's, run on a JVM).
func TestNamesAsAndroid6(t *testing.T) {
	j := java{t, NewVM()}
	j.vm.SetHost(Host{API: 23})
	n := 0
	readRef(t, "testdata/java_ref_names6.txt", func(f []string) {
		n++
		if f[1] == "parse" {
			if got := hex.EncodeToString(j.make(x500C, "("+tS+")V", f[0]).Value.(x500Name)); got != f[2] {
				t.Errorf("%s is %s, want %s", f[0], got, f[2])
			}
			return
		}
		der, _ := hex.DecodeString(f[0])
		o := j.make(x500C, "([B)V", der)
		if got := j.show(j.call(o, x500C+"->getName("+tS+")"+tS, f[1])); got != f[2] {
			t.Errorf("%s = %s, want %s", f[1], got, f[2])
		}
	})
	if n < 30 {
		t.Errorf("only %s cases", strconv.Itoa(n))
	}
}

// What does not fit is refused, with the exception that Android has for it.
func TestKeysThatDoNotFit(t *testing.T) {
	j := java{t, NewVM()}
	seed := byte(0)
	j.vm.SetHost(Host{API: 34, Random: func(b []byte) {
		for i := range b {
			seed += 37
			b[i] = seed
		}
	}})
	const (
		KPG = "java/security/KeyPairGenerator"
		KA  = "javax/crypto/KeyAgreement"
		K   = "Ljava/security/Key;"
	)
	pair := func(alg string, bits int) (public, private *Object) {
		g := j.call(nil, KPG+"->getInstance("+tS+")L"+KPG+";", alg).(*Object)
		if bits != 0 {
			j.call(g, KPG+"->initialize(I)V", bits)
		}
		p := j.call(g, KPG+"->generateKeyPair()Ljava/security/KeyPair;").(*Object)
		return j.call(p, "java/security/KeyPair->getPublic()Ljava/security/PublicKey;").(*Object), j.call(p, "java/security/KeyPair->getPrivate()Ljava/security/PrivateKey;").(*Object)
	}
	thrown := func(what string, r any, class string) {
		t.Helper()
		o, _ := r.(*Object)
		if o == nil || o.Class.Name != class {
			t.Errorf("%s: %s, want %s", what, j.show(r), class)
		}
	}
	p256, s256 := pair("EC", 256)
	p384, _ := pair("EC", 384)
	x, sx := pair("XDH", 0)
	ecdh := j.call(nil, KA+"->getInstance("+tS+")L"+KA+";", "ECDH").(*Object)
	thrown("no key", j.call(ecdh, KA+"->doPhase("+K+"Z)"+K, p256, 1), exIllegalState)
	thrown("a public key", j.call(ecdh, KA+"->init("+K+")V", p256), exKey)
	thrown("a key of X25519", j.call(ecdh, KA+"->init("+K+")V", sx), exKey)
	j.call(ecdh, KA+"->init("+K+")V", s256)
	thrown("no other key", j.call(ecdh, KA+"->generateSecret()[B"), exIllegalState)
	thrown("another curve", j.call(ecdh, KA+"->doPhase("+K+"Z)"+K, p384, 1), exKey)
	thrown("another kind", j.call(ecdh, KA+"->doPhase("+K+"Z)"+K, x, 1), exKey)
	if r := j.call(ecdh, KA+"->doPhase("+K+"Z)"+K, p256, 1); r != nil {
		t.Errorf("with its own public key: %s", j.show(r))
	}
	thrown("too little room", j.call(ecdh, KA+"->generateSecret([BI)I", make([]byte, 40), 9), "javax/crypto/ShortBufferException")
	if n := j.call(ecdh, KA+"->generateSecret([BI)I", make([]byte, 41), 9); n != int32(32) {
		t.Errorf("the secret has %v bytes", n)
	}
	thrown("a name that is none", j.make(x500C, "([B)V", []byte{2, 1, 5}), exIllegal)
	thrown("a name that is cut", j.make(x500C, "([B)V", []byte{0x30, 9, 5}), exIllegal)
	thrown("no name", j.make(x500C, "([B)V", nil), exIllegal)

	// Providers, as objects and by name.
	const Prov = "Ljava/security/Provider;"
	p := j.call(nil, "java/security/Security->getProvider("+tS+")"+Prov, "BC").(*Object)
	c := j.call(nil, "javax/crypto/Cipher->getInstance("+tS+Prov+")Ljavax/crypto/Cipher;", "AES/CBC/PKCS5Padding", p).(*Object)
	if got := j.show(j.call(j.call(c, "javax/crypto/Cipher->getProvider()"+Prov).(*Object), "java/security/Provider->getName()"+tS)); got != "BC" {
		t.Errorf("a cipher asked of BC is of %s", got)
	}
	c = j.call(nil, "javax/crypto/Cipher->getInstance("+tS+")Ljavax/crypto/Cipher;", "AES/CBC/PKCS5Padding").(*Object)
	if got := j.show(j.call(c, "javax/crypto/Cipher->getProvider()"+Prov)); got != "AndroidOpenSSL version 1.0" {
		t.Errorf("a cipher is of %s", got)
	}
	if r := j.call(nil, "java/security/Security->getProvider("+tS+")"+Prov, "SunJCE"); r != nil {
		t.Errorf("there is a provider %s", j.show(r))
	}
}
