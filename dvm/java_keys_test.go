package dvm

import (
	"bufio"
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	cryptorand "crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/hex"
	"math/big"
	"math/rand"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	tB    = "Ljava/math/BigInteger;"
	tKey  = "Ljava/security/Key;"
	tPub  = "Ljava/security/PublicKey;"
	tPriv = "Ljava/security/PrivateKey;"
	tSpec = "Ljava/security/spec/KeySpec;"
	tAPS  = "Ljava/security/spec/AlgorithmParameterSpec;"
	tRnd  = "Ljava/security/SecureRandom;"
)

func keyVM(t *testing.T) java {
	vm := NewVM()
	r := rand.New(rand.NewSource(1))
	vm.SetHost(Host{Random: func(b []byte) { r.Read(b) }})
	return java{t, vm}
}

func (j java) instance(class, name string) *Object {
	j.t.Helper()
	return j.call(nil, class+"->getInstance("+tS+")L"+class+";", name).(*Object)
}

func (j java) key(alg string, private bool, der []byte) *Object {
	j.t.Helper()
	f := j.instance("java/security/KeyFactory", alg)
	if private {
		return j.call(f, "java/security/KeyFactory->generatePrivate("+tSpec+")"+tPriv, j.make("java/security/spec/PKCS8EncodedKeySpec", "([B)V", der)).(*Object)
	}
	return j.call(f, "java/security/KeyFactory->generatePublic("+tSpec+")"+tPub, j.make("java/security/spec/X509EncodedKeySpec", "([B)V", der)).(*Object)
}

func (j java) crypt(name string, mode int, key *Object, spec *Object, in []byte) *Object {
	j.t.Helper()
	c := j.instance("javax/crypto/Cipher", name)
	if spec != nil {
		if x := j.call(c, "javax/crypto/Cipher->init(I"+tKey+tAPS+")V", mode, key, spec); x != nil {
			return x.(*Object)
		}
	} else if x := j.call(c, "javax/crypto/Cipher->init(I"+tKey+")V", mode, key); x != nil {
		return x.(*Object)
	}
	return j.call(c, "javax/crypto/Cipher->doFinal([B)[B", in).(*Object)
}

func (j java) sign(name string, key, spec *Object, m []byte) *Object {
	j.t.Helper()
	s := j.instance("java/security/Signature", name)
	if spec != nil {
		j.call(s, "java/security/Signature->setParameter("+tAPS+")V", spec)
	}
	if x := j.call(s, "java/security/Signature->initSign("+tPriv+")V", key); x != nil {
		return x.(*Object)
	}
	j.call(s, "java/security/Signature->update([BII)V", m, 0, len(m)/2)
	j.call(s, "java/security/Signature->update([B)V", m[len(m)/2:])
	return j.call(s, "java/security/Signature->sign()[B").(*Object)
}

func (j java) verify(name string, key, spec *Object, m, sig []byte) any {
	j.t.Helper()
	s := j.instance("java/security/Signature", name)
	if spec != nil {
		j.call(s, "java/security/Signature->setParameter("+tAPS+")V", spec)
	}
	if x := j.call(s, "java/security/Signature->initVerify("+tPub+")V", key); x != nil {
		return x
	}
	j.call(s, "java/security/Signature->update([B)V", m)
	return j.call(s, "java/security/Signature->verify([B)Z", sig)
}

// result is the bytes in hexadecimal, or "!" for an exception, as the reference has it.
func result(o *Object) string {
	if b, ok := o.Value.([]byte); ok {
		return hex.EncodeToString(b)
	}
	return "!"
}

func (j java) oaep(digest, mgf, label string) *Object {
	return j.make("javax/crypto/spec/OAEPParameterSpec", "("+tS+tS+tAPS+"Ljavax/crypto/spec/PSource;)V", digest, "MGF1",
		j.make("java/security/spec/MGF1ParameterSpec", "("+tS+")V", mgf), j.make("javax/crypto/spec/PSource$PSpecified", "([B)V", []byte(label)))
}

func (j java) pss(digest, mgf string, salt int) *Object {
	return j.make("java/security/spec/PSSParameterSpec", "("+tS+tS+tAPS+"II)V", digest, "MGF1",
		j.make("java/security/spec/MGF1ParameterSpec", "("+tS+")V", mgf), salt, 1)
}

func readKeyReference(t *testing.T) (names []string, values map[string]string) {
	t.Helper()
	return readReference(t, "java_ref_crypto.txt")
}

func readReference(t *testing.T, file string) (names []string, values map[string]string) {
	t.Helper()
	f, err := os.Open("testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	values = map[string]string{}
	for s := bufio.NewScanner(f); s.Scan(); {
		name, v, _ := strings.Cut(s.Text(), "\t")
		names, values[name] = append(names, name), v
	}
	return names, values
}

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Keys, ciphers and signatures against a real JVM (testdata/RefCrypto.java): what is
// the same every time has to be equal, and what is drawn is taken back the other way.
func TestKeysAgainstJVM(t *testing.T) {
	checked := againstKeys(t, keyVM(t), "java_ref_crypto.txt")
	for what, n := range map[string]int{"sign": 120, "private": 30, "public": 30, "raw": 25, "oaep": 250, "pss": 140, "wrap": 5} {
		if checked[what] < n {
			t.Errorf("only %d cases of %s", checked[what], what)
		}
	}
	t.Run("14", func(t *testing.T) {
		againstKeys(t, androidVM(t), "java_ref_crypto.txt")
		againstKeys(t, androidVM(t), "java_ref_crypto_android.txt")
	})
}

func againstKeys(t *testing.T, j java, file string) map[string]int {
	names, ref := readReference(t, file)
	keys := map[string]*Object{}
	checked := map[string]int{}
	for _, name := range names {
		want := ref[name]
		group, rest, _ := strings.Cut(name, ".")
		if group == "big" {
			continue
		}
		alg := "RSA"
		if strings.HasPrefix(group, "ec") {
			alg = "EC"
		}
		equal := func(got string) {
			t.Helper()
			if got != want {
				t.Errorf("%s = %s, want %s", name, got, want)
			}
		}
		pub, priv := keys[group+".public"], keys[group+".private"]
		what, rest, _ := strings.Cut(rest, ".")
		p := strings.Split(rest, ".")
		num := func(i int) int { n, _ := strconv.Atoi(p[i]); return n }
		number := func(method string) string { return j.show(j.call(priv, "java/security/Key->"+method+"()"+tB)) }
		if checked[what]++; what == "public" && rest == "" || what == "private" && rest == "" {
			k := j.key(alg, what == "private", unhex(t, want))
			keys[group+"."+what] = k
			if der := j.call(k, "java/security/Key->getEncoded()[B").(*Object); alg == "RSA" || what == "public" {
				equal(result(der)) // a PC leaves the public key out of a private one
			} else if back := j.key(alg, true, der.Value.([]byte)); !javaEquals(back, k) {
				t.Errorf("%s: its own encoding gives another key", name)
			}
			continue
		}
		switch what {
		case "modulus":
			equal(number("getModulus"))
			equal(j.show(j.call(pub, "java/security/interfaces/RSAPublicKey->getModulus()"+tB)))
		case "exponent":
			equal(number("getPrivateExponent"))
		case "crt":
			equal(number("getCrtCoefficient"))
		case "s":
			equal(number("getS"))
		case "sign":
			m := refMessage(num(1))
			if alg == "RSA" {
				equal(result(j.sign(p[0], priv, nil, m)))
			}
			if want == "!" {
				continue
			}
			sig := unhex(t, want)
			if ok := j.verify(p[0], pub, nil, m, sig); ok != true {
				t.Errorf("%s: not verified: %v", name, j.show(ok))
			}
			own := j.sign(p[0], priv, nil, m)
			if ok := j.verify(p[0], pub, nil, m, own.Value.([]byte)); ok != true {
				t.Errorf("%s: its own is not verified: %v", name, j.show(ok))
			}
			for _, i := range []int{0, len(sig) / 2, len(sig) - 1} {
				bad := bytes.Clone(sig)
				bad[i] ^= 1
				if ok := j.verify(p[0], pub, nil, m, bad); ok == true {
					t.Errorf("%s: verified with byte %d changed", name, i)
				}
			}
			if ok := j.verify(p[0], pub, nil, append(m, 1), sig); ok == true {
				t.Errorf("%s: verified for another message", name)
			}
		case "private", "public", "raw": // which key encrypted
			k, other := priv, pub
			if what != "private" {
				k, other = pub, priv
			}
			m := refMessage(num(1))
			if what == "raw" && num(1) == j.keySize(pub) {
				m[0] = 0
			}
			got := j.crypt(p[0], 1, k, nil, m)
			if what != "public" || want == "!" {
				equal(result(got))
			}
			if want == "!" {
				continue
			}
			if what == "raw" { // comes back with the zeros
				m = append(make([]byte, j.keySize(pub)-len(m)), m...)
			}
			for _, in := range [][]byte{unhex(t, want), got.Value.([]byte)} {
				if back := j.crypt(p[0], 2, other, nil, in); result(back) != hex.EncodeToString(m) {
					t.Errorf("%s: decrypts to %s", name, j.show(back))
				}
			}
		case "oaep":
			m := refMessage(num(2))
			got := j.crypt("RSA/ECB/OAEPPadding", 1, pub, j.oaep(p[0], p[1], p[3]), m)
			if (result(got) == "!") != (want == "!") {
				t.Errorf("%s: %s", name, j.show(got))
			}
			if want == "!" {
				continue
			}
			for _, in := range [][]byte{unhex(t, want), got.Value.([]byte)} {
				if back := j.crypt("RSA/ECB/OAEPPadding", 2, priv, j.oaep(p[0], p[1], p[3]), in); result(back) != hex.EncodeToString(m) {
					t.Errorf("%s: decrypts to %s", name, j.show(back))
				}
			}
			if back := j.crypt("RSA/ECB/OAEPPadding", 2, priv, j.oaep(p[0], p[1], "other"), unhex(t, want)); back.Class.Name != "javax/crypto/BadPaddingException" {
				t.Errorf("%s: with another label it gives %s", name, j.show(back))
			}
		case "pss":
			spec, m := j.pss(p[0], p[1], num(2)), refMessage(20)
			got := j.sign("SHA256withRSA/PSS", priv, spec, m)
			if (result(got) == "!") != (want == "!") {
				t.Errorf("%s: %s", name, j.show(got))
			}
			if want == "!" {
				continue
			}
			for _, sig := range [][]byte{unhex(t, want), got.Value.([]byte)} {
				if ok := j.verify("SHA256withRSA/PSS", pub, spec, m, sig); ok != true {
					t.Errorf("%s: not verified: %v", name, j.show(ok))
				}
				if ok := j.verify("SHA256withRSA/PSS", pub, j.pss(p[0], p[1], num(2)+1), m, sig); ok == true {
					t.Errorf("%s: verified with another salt", name)
				}
				if ok := j.verify("SHA256withRSA/PSS", pub, spec, m[1:], sig); ok == true {
					t.Errorf("%s: verified for another message", name)
				}
			}
		case "wrap":
			c := j.instance("javax/crypto/Cipher", "RSA/ECB/PKCS1Padding")
			j.call(c, "javax/crypto/Cipher->init(I"+tKey+")V", 4, priv)
			k := j.call(c, "javax/crypto/Cipher->unwrap([B"+tS+"I)"+tKey, unhex(t, want), "AES", 3).(*Object)
			if got := j.call(k, "java/security/Key->getEncoded()[B").(*Object); result(got) != hex.EncodeToString(refMessage(16)) {
				t.Errorf("%s: unwraps to %s", name, j.show(got))
			}
		default:
			t.Fatalf("case %q is not understood", name)
		}
	}
	return checked
}

var k256 = elliptic.P256().Params()

func (j java) keySize(k *Object) int { return k.Value.(*RSAKey).size() }

func TestBigIntegerAgainstJVM(t *testing.T) {
	names, ref := readKeyReference(t)
	j, checked := keyVM(t), 0
	number := func(s string) *Object { return j.make("java/math/BigInteger", "("+tS+")V", s) }
	m := new(big.Int).Mul(big.NewInt(1<<63-1), big.NewInt(1000003))
	m.Add(m, big.NewInt(2))
	for _, name := range names {
		p := strings.Split(name, ".")
		if p[0] != "big" {
			continue
		}
		x, y := number(p[1]), number(p[2])
		do := func(sig string, args ...any) string {
			o := j.call(x, "java/math/BigInteger->"+sig, args...)
			if e, ok := o.(*Object); ok && e.Class.Name == "java/lang/ArithmeticException" {
				return "!"
			}
			return j.show(o)
		}
		n := 0
		if len(p) > 4 {
			n, _ = strconv.Atoi(p[4])
		}
		var got string
		switch op := p[3]; op {
		case "bytes":
			got = do("toByteArray()[B")
			if back := j.make("java/math/BigInteger", "([B)V", unhex(t, got)); !javaEquals(back, x) {
				t.Errorf("%s: back from bytes it is %s", name, j.show(back))
			}
		case "bitLength", "signum":
			got = do(op + "()I")
		case "int":
			got = do("intValue()I")
		case "long":
			got = do("longValue()J")
		case "hex", "r36":
			radix := map[string]int{"hex": 16, "r36": 36}[op]
			got = do("toString(I)"+tS, radix)
			if back := j.make("java/math/BigInteger", "("+tS+"I)V", got, radix); !javaEquals(back, x) {
				t.Errorf("%s: back from text it is %s", name, j.show(back))
			}
		case "left":
			got = do("shiftLeft(I)"+tB, n)
		case "right":
			got = do("shiftRight(I)"+tB, n)
		case "bit":
			got = do("testBit(I)Z", n)
		case "pow":
			got = do("pow(I)"+tB, 3)
		case "compareTo":
			got = do("compareTo("+tB+")I", y)
		case "modPow":
			got = do("modPow("+tB+tB+")"+tB, y, j.vm.bigInteger(m))
		default:
			got = do(op+"("+tB+")"+tB, y)
		}
		if got != ref[name] {
			t.Errorf("%s = %s, want %s", name, got, ref[name])
		}
		checked++
	}
	if checked < 1300 {
		t.Errorf("only %d cases", checked)
	}

	// Android's own hashCode: 0x1_00000002 is the words 2 and 1.
	for s, want := range map[string]int32{"0": 0, "5": 5, "-5": -5, "4294967298": 2*33 + 1, "-4294967298": -(2*33 + 1), "4294967295": -1} {
		if got := j.call(number(s), tO+"->hashCode()I"); got != want {
			t.Errorf("hash of %s = %v, want %d", s, got, want)
		}
	}
	for _, s := range []string{"", "1_0", "0x10", "abc", " 1"} {
		if o := number(s); o.Class.Name != "java/lang/NumberFormatException" {
			t.Errorf("BigInteger(%q) = %s", s, j.show(o))
		}
	}
	if o := j.make("java/math/BigInteger", "(I[B)V", -1, []byte{0xff}); j.show(o) != "-255" {
		t.Errorf("with a sign: %s", j.show(o))
	}
}

// What is made here is taken by an implementation that has nothing to do with it.
func TestKeysAgainstGo(t *testing.T) {
	_, ref := readKeyReference(t)
	j, m := keyVM(t), refMessage(20)
	for _, group := range []string{"rsa1024", "rsa1025", "rsa2048"} {
		public := j.key("RSA", false, unhex(t, ref[group+".public"]))
		private := j.key("RSA", true, unhex(t, ref[group+".private"]))
		parsed, err := x509.ParsePKCS8PrivateKey(unhex(t, ref[group+".private"]))
		if err != nil {
			t.Fatal(err)
		}
		k := parsed.(*rsa.PrivateKey)
		if got, err := rsa.DecryptPKCS1v15(nil, k, j.crypt("RSA/None/PKCS1Padding", 1, public, nil, m).Value.([]byte)); err != nil || !bytes.Equal(got, m) {
			t.Errorf("%s PKCS #1: %x (%v)", group, got, err)
		}
		// By name, the mask has the digest of the data.
		if got, err := rsa.DecryptOAEP(sha256.New(), nil, k, j.crypt("RSA/ECB/OAEPWithSHA-256AndMGF1Padding", 1, public, nil, m).Value.([]byte), nil); err != nil || !bytes.Equal(got, m) {
			t.Errorf("%s OAEP, SHA-256: %x (%v)", group, got, err)
		}
		if got, err := rsa.DecryptOAEP(sha1.New(), nil, k, j.crypt("RSA/ECB/OAEPPadding", 1, public, nil, m).Value.([]byte), nil); err != nil || !bytes.Equal(got, m) {
			t.Errorf("%s OAEP: %x (%v)", group, got, err)
		}
		sum := sha256.Sum256(m)
		if err := rsa.VerifyPSS(&k.PublicKey, crypto.SHA256, sum[:], j.sign("SHA256withRSAandMGF1", private, nil, m).Value.([]byte), &rsa.PSSOptions{SaltLength: 32}); err != nil {
			t.Errorf("%s PSS: %v", group, err)
		}
	}
	for _, group := range []string{"ec256", "ec384", "ec521"} {
		private := j.key("EC", true, unhex(t, ref[group+".private"]))
		k, _ := x509.ParsePKIXPublicKey(unhex(t, ref[group+".public"]))
		for range 20 {
			sum := sha512.Sum512(m) // longer than the order of two of them
			if !ecdsa.VerifyASN1(k.(*ecdsa.PublicKey), sum[:], j.sign("SHA512withECDSA", private, nil, m).Value.([]byte)) {
				t.Errorf("%s: not verified", group)
			}
		}
	}

	// Pairs made here.
	for _, c := range []struct {
		alg  string
		bits int
	}{{"RSA", 512}, {"RSA", 1023}, {"RSA", 1024}, {"EC", 0}, {"EC", 224}, {"EC", 521}} {
		g := j.instance("java/security/KeyPairGenerator", c.alg)
		if c.bits != 0 {
			j.call(g, "java/security/KeyPairGenerator->initialize(I)V", c.bits)
		}
		pair := j.call(g, "java/security/KeyPairGenerator->generateKeyPair()Ljava/security/KeyPair;").(*Object)
		public := j.call(pair, "java/security/KeyPair->getPublic()"+tPub).(*Object)
		private := j.call(pair, "java/security/KeyPair->getPrivate()"+tPriv).(*Object)
		der := j.call(private, "java/security/Key->getEncoded()[B").(*Object).Value.([]byte)
		k, err := x509.ParsePKCS8PrivateKey(der)
		if err != nil {
			t.Fatalf("%v: %v", c, err)
		}
		switch k := k.(type) {
		case *rsa.PrivateKey:
			if err := k.Validate(); err != nil && c.bits >= 1024 || k.N.BitLen() != c.bits || k.E != 65537 {
				t.Errorf("%v: %v, %d bits, exponent %d", c, err, k.N.BitLen(), k.E)
			}
		case *ecdsa.PrivateKey:
			if want := map[int]int{0: 256}[c.bits] + c.bits; k.Curve.Params().BitSize != want {
				t.Errorf("%v: a curve of %d bits", c, k.Curve.Params().BitSize)
			}
		}
		name := map[string]string{"RSA": "SHA1withRSA", "EC": "SHA1withECDSA"}[c.alg]
		if ok := j.verify(name, public, nil, m, j.sign(name, private, nil, m).Value.([]byte)); ok != true {
			t.Errorf("%v: %v", c, ok)
		}
		if again := j.key(c.alg, true, der); !javaEquals(again, private) || javaEquals(again, public) || j.vm.hash(again) != j.vm.hash(private) {
			t.Errorf("%v: the key read back is another", c)
		}
	}
	// With the exponent 3, a third of the primes do not serve.
	r := rand.New(rand.NewSource(2))
	full := false
	for range 20 {
		k := generateRSA(512, big.NewInt(3), func(b []byte) { r.Read(b) })
		public := &RSAKey{n: k.n, e: k.e}
		if c, err := k.crypt(m); err != nil || k.d == nil {
			t.Fatalf("exponent 3: %v", err)
		} else if k.p.Cmp(k.q) <= 0 {
			t.Error("the first prime is not the larger")
		} else if back, _ := public.crypt(c); !bytes.Equal(bytes.TrimLeft(back, "\x00"), m) {
			t.Error("exponent 3: does not come back")
		}
		order := k256.N
		x := randomBelow(order, func(b []byte) { r.Read(b) })
		if x.Sign() <= 0 || x.Cmp(order) >= 0 {
			t.Errorf("%s is not below %s", x, order)
		}
		full = full || x.BitLen() == order.BitLen()
	}
	if !full {
		t.Error("the numbers drawn are all short")
	}
}

// Which exception comes when, as Android 6's providers have it.
func TestKeyExceptions(t *testing.T) {
	_, ref := readKeyReference(t)
	j := keyVM(t)
	public, private := j.key("RSA", false, unhex(t, ref["rsa1024.public"])), j.key("RSA", true, unhex(t, ref["rsa1024.private"]))
	ec := j.key("EC", true, unhex(t, ref["ec256.private"]))
	secret := j.make("javax/crypto/spec/SecretKeySpec", "([B"+tS+")V", refMessage(16), "AES")
	n := public.Value.(*RSAKey).n
	above := new(big.Int).Add(n, big.NewInt(1)).Bytes()
	const p1, raw, plain, oaep = "RSA/ECB/PKCS1Padding", "RSA/ECB/NoPadding", "RSA", "RSA/ECB/OAEPWithSHA-1AndMGF1Padding"
	for _, c := range []struct {
		name string
		mode int
		key  *Object
		in   []byte
		want string
	}{
		{p1, 1, public, refMessage(117), ""},
		{p1, 1, public, refMessage(118), "java/lang/RuntimeException"},
		{p1, 1, public, refMessage(129), "javax/crypto/IllegalBlockSizeException"},
		{p1, 2, private, refMessage(128), "javax/crypto/BadPaddingException"},
		{p1, 2, private, refMessage(127), "java/lang/RuntimeException"},
		{p1, 2, private, above, "javax/crypto/IllegalBlockSizeException"},
		{p1, 2, private, j.crypt(p1, 1, private, nil, nil).Value.([]byte), "javax/crypto/BadPaddingException"},
		{raw, 1, public, n.Bytes(), "java/security/SignatureException"},
		{p1, 1, secret, nil, "java/security/InvalidKeyException"},
		{p1, 1, ec, nil, "java/security/InvalidKeyException"},
		{raw, 1, public, above, "java/security/SignatureException"},
		{raw, 1, public, refMessage(129), "javax/crypto/IllegalBlockSizeException"},
		{plain, 1, public, above, "com/android/org/bouncycastle/crypto/DataLengthException"},
		{plain, 1, public, refMessage(129), "java/lang/ArrayIndexOutOfBoundsException"},
		{oaep, 1, public, refMessage(86), ""},
		{oaep, 1, public, refMessage(87), "java/lang/ArrayIndexOutOfBoundsException"},
		{oaep, 2, private, refMessage(128), "javax/crypto/BadPaddingException"},
		{"AES", 1, private, nil, "AES with an RSA key"},
	} {
		if strings.HasPrefix(c.name, "AES") {
			x := j.instance("javax/crypto/Cipher", c.name)
			if _, ok := j.vm.CallJava(x, "javax/crypto/Cipher->init(I"+tKey+")V", j.args([]any{1, c.key})); ok {
				t.Errorf("%s was answered", c.want)
			}
			continue
		}
		got := j.crypt(c.name, c.mode, c.key, nil, c.in)
		if _, ok := got.Value.([]byte); ok != (c.want == "") || !ok && got.Class.Name != c.want {
			t.Errorf("%s, mode %d, %d bytes: %s, want %q", c.name, c.mode, len(c.in), j.show(got), c.want)
		}
	}

	// Plain "RSA" is without padding, and gives back what it took without zeros in front.
	in := []byte{0, 0, 5, 6}
	if got := j.crypt(plain, 2, private, nil, j.crypt(plain, 1, public, nil, in).Value.([]byte)); result(got) != "0506" {
		t.Errorf("plain RSA gives back %s", result(got))
	}

	thrown := func(what string, got any, want string) {
		t.Helper()
		if o, ok := got.(*Object); !ok || o.Class.Name != want {
			t.Errorf("%s: %v, want %s", what, got, want)
		}
	}
	const badSpec, badKey, badSig = "java/security/spec/InvalidKeySpecException", "java/security/InvalidKeyException", "java/security/SignatureException"
	thrown("not a key", j.key("RSA", false, []byte("not a key")), badSpec)
	thrown("an EC key as RSA", j.key("RSA", true, unhex(t, ref["ec256.private"])), badSpec)
	thrown("an RSA key as EC", j.key("EC", false, unhex(t, ref["rsa1024.public"])), badSpec)
	fromSpec := func(alg, method string, spec *Object) any {
		return j.call(j.instance("java/security/KeyFactory", alg), "java/security/KeyFactory->"+method, spec)
	}
	const generatePublic, generatePrivate = "generatePublic(" + tSpec + ")" + tPub, "generatePrivate(" + tSpec + ")" + tPriv
	one := j.vm.bigInteger(big.NewInt(1))
	numbers := j.make("java/security/spec/RSAPrivateKeySpec", "("+tB+tB+")V", one, one)
	thrown("a private encoding as public", fromSpec("RSA", generatePublic, j.make("java/security/spec/PKCS8EncodedKeySpec", "([B)V", unhex(t, ref["rsa1024.private"]))), badSpec)
	thrown("a public encoding as private", fromSpec("RSA", generatePrivate, j.make("java/security/spec/X509EncodedKeySpec", "([B)V", unhex(t, ref["rsa1024.public"]))), badSpec)
	thrown("private numbers as public", fromSpec("RSA", generatePublic, numbers), badSpec)
	thrown("RSA numbers as EC", fromSpec("EC", generatePrivate, numbers), badSpec)
	thrown("no KeySpec", fromSpec("RSA", generatePublic, nil), badSpec)
	thrown("signing with a public EC key", j.sign("SHA256withECDSA", j.key("EC", false, unhex(t, ref["ec256.public"])), nil, nil), badKey)
	thrown("an RSA key for ECDSA", j.sign("SHA256withECDSA", private, nil, nil), badKey)
	thrown("signing with a public key", j.sign("SHA256withRSA", public, nil, nil), badKey)
	thrown("signing with an EC key", j.sign("SHA256withRSA", ec, nil, nil), badKey)
	thrown("verifying with a private key", j.verify("SHA256withRSA", private, nil, nil, nil), badKey)
	thrown("too long for NONEwithRSA", j.sign("NONEwithRSA", private, nil, refMessage(118)), badSig)
	thrown("NONEwithRSA, a longer signature", j.verify("NONEwithRSA", public, nil, nil, refMessage(129)), badSig)
	if ok := j.verify("SHA256withRSA", public, nil, nil, refMessage(129)); ok != false {
		t.Errorf("SHA256withRSA, a longer signature: %v", ok)
	}
	s := j.instance("java/security/Signature", "SHA256withRSA")
	thrown("update before init", j.call(s, "java/security/Signature->update([B)V", []byte("a")), badSig)
	j.call(s, "java/security/Signature->initSign("+tPriv+")V", private)
	thrown("verify while signing", j.call(s, "java/security/Signature->verify([B)Z", []byte("a")), badSig)
	// A signature takes back what it was given.
	j.call(s, "java/security/Signature->update([B)V", []byte("a"))
	j.call(s, "java/security/Signature->sign()[B")
	if got := result(j.call(s, "java/security/Signature->sign()[B").(*Object)); got != ref["rsa1024.sign.SHA256withRSA.0"] {
		t.Errorf("the second signature is not of nothing: %s", got)
	}
	j.call(s, "java/security/Signature->initVerify("+tPub+")V", public)
	thrown("sign while verifying", j.call(s, "java/security/Signature->sign()[B"), badSig)
	for _, name := range []string{"NONEwithRSA/PSS", "MD5withRSAandMGF1", "MD5withECDSA", "SHA256withECDSA/PSS", "SHA3withRSA"} {
		if newSigner(name) != nil {
			t.Errorf("there is no %s", name)
		}
	}
	const cipherOf = "javax/crypto/Cipher->getInstance(" + tS + tS + ")Ljavax/crypto/Cipher;"
	for provider, want := range map[string]string{"BC": "java/lang/ArrayIndexOutOfBoundsException", "AndroidOpenSSL": "java/lang/RuntimeException"} {
		c := j.call(nil, cipherOf, p1, provider).(*Object)
		j.call(c, "javax/crypto/Cipher->init(I"+tKey+")V", 1, public)
		thrown("too much for "+provider, j.call(c, "javax/crypto/Cipher->doFinal([B)[B", refMessage(118)), want)
	}
	c := j.instance("javax/crypto/Cipher", p1)
	j.call(c, "javax/crypto/Cipher->init(I"+tKey+")V", 1, public)
	thrown("wrapping while encrypting", j.call(c, "javax/crypto/Cipher->wrap("+tKey+")[B", secret), "java/lang/IllegalStateException")
	c = j.instance("javax/crypto/Cipher", p1)
	thrown("before init", j.call(c, "javax/crypto/Cipher->doFinal([B)[B", []byte("a")), "java/lang/IllegalStateException")

	for _, sig := range []string{"java/security/Signature->getInstance(" + tS + ")Ljava/security/Signature;", "java/security/KeyFactory->getInstance(" + tS + ")Ljava/security/KeyFactory;"} {
		if _, ok := j.vm.CallJava(nil, sig, j.args([]any{"SHA1withDSA"})); ok {
			t.Errorf("%s answers for DSA", sig)
		}
	}
	const withProvider = "java/security/KeyPairGenerator->getInstance(" + tS + tS + ")Ljava/security/KeyPairGenerator;"
	if _, ok := j.vm.CallJava(nil, withProvider, j.args([]any{"RSA", "AndroidKeyStore"})); ok {
		t.Error("a key of the hardware's is the handler's")
	}
	if _, ok := j.vm.CallJava(nil, withProvider, j.args([]any{"RSA", "BC"})); !ok {
		t.Error("BouncyCastle has RSA")
	}
}

// The calls around the operations.
func TestKeyObjects(t *testing.T) {
	_, ref := readKeyReference(t)
	j := keyVM(t)
	private := j.key("RSA", true, unhex(t, ref["rsa1024.private"]))
	k := private.Value.(*RSAKey)
	n, e, d := j.vm.bigInteger(k.n), j.vm.bigInteger(k.e), j.vm.bigInteger(k.d)
	f := j.instance("java/security/KeyFactory", "RSA")
	public := j.call(f, "java/security/KeyFactory->generatePublic("+tSpec+")"+tPub, j.make("java/security/spec/RSAPublicKeySpec", "("+tB+tB+")V", n, e)).(*Object)
	if got := result(j.call(public, "java/security/Key->getEncoded()[B").(*Object)); got != ref["rsa1024.public"] {
		t.Errorf("from its numbers: %s", got)
	}
	// With nothing but the modulus and the exponent it still works, and has no encoding.
	short := j.call(f, "java/security/KeyFactory->generatePrivate("+tSpec+")"+tPriv, j.make("java/security/spec/RSAPrivateKeySpec", "("+tB+tB+")V", n, d)).(*Object)
	if got := result(j.sign("SHA1withRSA", short, nil, refMessage(20))); got != ref["rsa1024.sign.SHA1withRSA.20"] {
		t.Errorf("signed by the short key: %s", got)
	}
	if _, ok := j.vm.CallJava(short, "java/security/Key->getEncoded()[B", j.args(nil)); ok {
		t.Error("the short key has an encoding")
	}
	for o, want := range map[*Object]string{public: "RSA X.509", private: "RSA PKCS#8", j.key("EC", false, unhex(t, ref["ec256.public"])): "EC X.509"} {
		if got := j.show(j.call(o, "java/security/Key->getAlgorithm()"+tS)) + " " + j.show(j.call(o, "java/security/Key->getFormat()"+tS)); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	implements := func(o *Object, name string) bool {
		return slices.ContainsFunc(o.Class.Interfaces, func(c *Class) bool { return c.Name == "java/security/"+name })
	}
	if !implements(public, "PublicKey") || implements(public, "PrivateKey") || !implements(private, "interfaces/RSAPrivateCrtKey") || implements(short, "interfaces/RSAPrivateCrtKey") {
		t.Error("the classes of the keys say something else")
	}
	spec := j.call(f, "java/security/KeyFactory->getKeySpec("+tKey+"Ljava/lang/Class;)"+tSpec, public, j.vm.classObject(j.vm.ResolveClass("java/security/spec/RSAPublicKeySpec"))).(*Object)
	if got := j.show(j.call(spec, "java/security/spec/RSAPublicKeySpec->getModulus()"+tB)); got != ref["rsa1024.modulus"] {
		t.Errorf("the modulus in the spec is %s", got)
	}

	// Wrapping, there and back, by both kinds of cipher.
	secret := j.make("javax/crypto/spec/SecretKeySpec", "([B"+tS+")V", refMessage(16), "AES")
	for _, c := range []struct {
		name    string
		in, out *Object
		key     *Object
		alg     string
		kind    int
	}{{"RSA/ECB/PKCS1Padding", public, private, secret, "AES", 3}, {"AES/ECB/PKCS5Padding", secret, secret, public, "RSA", 1}, {"AES/ECB/PKCS5Padding", secret, secret, private, "RSA", 2}} {
		x := j.instance("javax/crypto/Cipher", c.name)
		j.call(x, "javax/crypto/Cipher->init(I"+tKey+tRnd+")V", 3, c.in, j.make("java/security/SecureRandom", "()V"))
		wrapped := j.call(x, "javax/crypto/Cipher->wrap("+tKey+")[B", c.key).(*Object).Value.([]byte)
		j.call(x, "javax/crypto/Cipher->init(I"+tKey+")V", 4, c.out)
		back := j.call(x, "javax/crypto/Cipher->unwrap([B"+tS+"I)"+tKey, wrapped, c.alg, c.kind).(*Object)
		got, want := j.call(back, "java/security/Key->getEncoded()[B").(*Object), j.call(c.key, "java/security/Key->getEncoded()[B").(*Object)
		if result(got) != result(want) {
			t.Errorf("%s: unwraps to %s", c.name, result(got))
		}
	}

	c := j.instance("javax/crypto/Cipher", "RSA/ECB/PKCS1Padding")
	j.call(c, "javax/crypto/Cipher->init(I"+tKey+")V", 1, public)
	if got := j.show(j.call(c, "javax/crypto/Cipher->getBlockSize()I")) + " " + j.show(j.call(c, "javax/crypto/Cipher->getOutputSize(I)I", 5)); got != "117 128" {
		t.Errorf("sizes %s", got)
	}
	if iv := j.call(c, "javax/crypto/Cipher->getIV()[B"); iv != nil {
		t.Errorf("getIV gave %v", iv)
	}
	if got := j.call(c, "javax/crypto/Cipher->update([B)[B", []byte("ab")).(*Object); result(got) != "" {
		t.Errorf("update gave %s", result(got))
	}
	out := j.call(c, "javax/crypto/Cipher->doFinal([B)[B", []byte("cd")).(*Object).Value.([]byte)
	if got := j.crypt("RSA/ECB/PKCS1Padding", 2, private, nil, out); string(got.Value.([]byte)) != "abcd" {
		t.Errorf("in two parts: %s", result(got))
	}

	r := j.make("java/security/SecureRandom", "()V")
	for range 200 {
		if v := j.call(r, "java/security/SecureRandom->nextInt(I)I", 10).(int32); v < 0 || v > 9 {
			t.Fatalf("nextInt(10) = %d", v)
		}
	}
}

// The same seed gives the same keys, signatures and ciphertexts, and a Restore takes
// objects in the middle of something back.
func TestKeysRepeat(t *testing.T) {
	_, ref := readKeyReference(t)
	run := func() string {
		j := keyVM(t)
		g := j.instance("java/security/KeyPairGenerator", "RSA")
		j.call(g, "java/security/KeyPairGenerator->initialize(I)V", 1024)
		pair := j.call(g, "java/security/KeyPairGenerator->genKeyPair()Ljava/security/KeyPair;").(*Object).Value.(*keyPair)
		ec := j.key("EC", true, unhex(t, ref["ec256.private"]))
		return result(j.crypt("RSA/ECB/PKCS1Padding", 1, pair.public, nil, []byte("a"))) + result(j.sign("SHA256withECDSA", ec, nil, []byte("a")))
	}
	if a := run(); a != run() {
		t.Error("two runs with one seed differ")
	}

	j := keyVM(t)
	s, c := j.instance("java/security/Signature", "SHA1withRSA"), j.instance("javax/crypto/Cipher", "RSA/ECB/NoPadding")
	private := j.key("RSA", true, unhex(t, ref["rsa1024.private"]))
	j.call(s, "java/security/Signature->initSign("+tPriv+")V", private)
	j.call(s, "java/security/Signature->update([B)V", refMessage(20)[:7])
	refs := []Ref{j.vm.Box(s), j.vm.Box(c)}
	snap := j.vm.Snapshot()
	for range 2 {
		s, c := j.vm.Deref(refs[0]), j.vm.Deref(refs[1])
		j.call(s, "java/security/Signature->update([B)V", refMessage(20)[7:])
		if got := result(j.call(s, "java/security/Signature->sign()[B").(*Object)); got != ref["rsa1024.sign.SHA1withRSA.20"] {
			t.Errorf("signed %s", got)
		}
		if x := j.call(c, "javax/crypto/Cipher->doFinal([B)[B", []byte("a")).(*Object); x.Class.Name != "java/lang/IllegalStateException" {
			t.Errorf("the cipher was started already: %s", j.show(x))
		}
		j.call(c, "javax/crypto/Cipher->init(I"+tKey+")V", 1, private)
		j.vm.Restore(snap)
	}

	// Another key after the snapshot does not stay.
	c = j.vm.Deref(refs[1])
	j.call(c, "javax/crypto/Cipher->init(I"+tKey+")V", 1, private)
	snap = j.vm.Snapshot()
	j.call(c, "javax/crypto/Cipher->init(I"+tKey+")V", 1, j.key("RSA", false, unhex(t, ref["rsa2048.public"])))
	j.vm.Restore(snap)
	if out := j.call(j.vm.Deref(refs[1]), "javax/crypto/Cipher->doFinal([B)[B", []byte("a")).(*Object); len(out.Value.([]byte)) != 128 {
		t.Errorf("after Restore the cipher has the later key")
	}
}

func TestKeyOfACertificate(t *testing.T) {
	_, ref := readKeyReference(t)
	j := keyVM(t)
	for _, group := range []string{"rsa1024", "rsa2048", "ec256"} {
		alg := "RSA"
		if group == "ec256" {
			alg = "EC"
		}
		parsed, err := x509.ParsePKCS8PrivateKey(unhex(t, ref[group+".private"]))
		if err != nil {
			t.Fatal(err)
		}
		signer := parsed.(crypto.Signer)
		template := &x509.Certificate{SerialNumber: big.NewInt(5), NotAfter: time.Unix(2e9, 0)}
		der, err := x509.CreateCertificate(cryptorand.Reader, template, template, signer.Public(), signer)
		if err != nil {
			t.Fatal(err)
		}
		f := j.instance("java/security/cert/CertificateFactory", "X.509")
		cert := j.call(f, "java/security/cert/CertificateFactory->generateCertificate(Ljava/io/InputStream;)Ljava/security/cert/Certificate;",
			j.make("java/io/ByteArrayInputStream", "([B)V", der)).(*Object)
		public := j.call(cert, "java/security/cert/Certificate->getPublicKey()"+tPub).(*Object)
		if got := result(j.call(public, "java/security/Key->getEncoded()[B").(*Object)); got != ref[group+".public"] {
			t.Errorf("%s: the key of the certificate is %s", group, got)
		}
		private := j.key(alg, true, unhex(t, ref[group+".private"]))
		name := map[string]string{"RSA": "SHA256withRSA", "EC": "SHA256withECDSA"}[alg]
		s := j.instance("java/security/Signature", name)
		j.call(s, "java/security/Signature->initVerify(Ljava/security/cert/Certificate;)V", cert)
		j.call(s, "java/security/Signature->update([B)V", []byte("m"))
		if ok := j.call(s, "java/security/Signature->verify([B)Z", j.sign(name, private, nil, []byte("m")).Value.([]byte)); ok != true {
			t.Errorf("%s: %v", group, ok)
		}
		if alg == "RSA" {
			c := j.instance("javax/crypto/Cipher", "RSA/ECB/PKCS1Padding")
			j.call(c, "javax/crypto/Cipher->init(ILjava/security/cert/Certificate;)V", 1, cert)
			in := j.call(c, "javax/crypto/Cipher->doFinal([B)[B", []byte("m")).(*Object).Value.([]byte)
			if got := j.crypt("RSA/ECB/PKCS1Padding", 2, private, nil, in); result(got) != "6d" {
				t.Errorf("%s: %s", group, result(got))
			}
		}
		// Damage is an error, or a key that works or not, but never a crash.
		r := rand.New(rand.NewSource(3))
		for _, der := range [][]byte{der, unhex(t, ref[group+".public"]), unhex(t, ref[group+".private"])} {
			for i := range 1500 {
				bad := bytes.Clone(der)
				for range 1 + r.Intn(3) {
					bad[r.Intn(len(bad))] = []byte{0, 0xff, 0x80, byte(r.Int())}[r.Intn(4)]
				}
				bad = bad[:len(bad)-r.Intn(2)*r.Intn(len(bad))]
				_, _ = certificateKey(bad)
				for _, private := range []bool{false, true} {
					if k, err := parseKey(bad, private); err == nil {
						encodeKey(k)
						s := &Signer{digest: "SHA256", signing: private}
						if s.rsa, _ = k.(*RSAKey); i%10 == 0 && s.rsa != nil && s.rsa.n.BitLen() < 4096 {
							_, _ = s.sign(func([]byte) {})
							_, _ = s.verify(refMessage(s.rsa.size()))
						}
					}
				}
			}
		}
	}
}

// Blocks that are almost right. They are made without padding and taken apart with it.
func TestPaddingThatIsWrong(t *testing.T) {
	_, ref := readKeyReference(t)
	j := keyVM(t)
	public, private := j.key("RSA", false, unhex(t, ref["rsa1025.public"])), j.key("RSA", true, unhex(t, ref["rsa1025.private"]))
	const size = 129
	block := func(kind, fill byte, pad int, rest string) []byte {
		b := append([]byte{0, kind}, bytes.Repeat([]byte{fill}, pad)...)
		return append(b, rest...)
	}
	message := strings.Repeat("m", size-2-8-1)
	for name, c := range map[string]struct {
		block    []byte
		byPublic bool // it was the private key that encrypted
		want     string
	}{
		"right":                  {block(2, 5, 8, "\x00"+message), false, message},
		"right, private":         {block(1, 0xff, 8, "\x00"+message), true, message},
		"empty":                  {block(2, 5, size-3, "\x00"), false, ""},
		"seven bytes":            {block(2, 5, 7, "\x00m"+message), false, "!"},
		"seven bytes, private":   {block(1, 0xff, 7, "\x00m"+message), true, "!"},
		"no end":                 {block(2, 5, size-2, ""), false, "!"},
		"the other kind":         {block(1, 0xff, 8, "\x00"+message), false, "!"},
		"the other, private":     {block(2, 0xff, 8, "\x00"+message), true, "!"},
		"not all ff":             {block(1, 0xfe, 8, "\x00"+message), true, "!"},
		"something at the start": {append([]byte{1}, block(2, 5, 8, "\x00"+message)[1:]...), false, "!"},
	} {
		from, to := public, private
		if c.byPublic {
			from, to = private, public
		}
		if name == "something at the start" && new(big.Int).SetBytes(c.block).Cmp(public.Value.(*RSAKey).n) >= 0 {
			t.Fatal("the block does not fit the key")
		}
		got := j.crypt("RSA/ECB/PKCS1Padding", 2, to, nil, j.crypt("RSA/ECB/NoPadding", 1, from, nil, c.block).Value.([]byte))
		if b, ok := got.Value.([]byte); ok != (c.want != "!") || ok && string(b) != c.want {
			t.Errorf("%s: %s", name, j.show(got))
		} else if !ok && got.Class.Name != "javax/crypto/BadPaddingException" {
			t.Errorf("%s: %s", name, got.Class.Name)
		}
	}

	h, m := sha256.New(), refMessage(5)
	good := padOAEP(m, size, h, sha1.New(), []byte("l"), func(b []byte) { copy(b, refMessage(len(b))) })
	open := func() (seed, db []byte) { // what is under the masks
		seed, db = bytes.Clone(good[1:33]), bytes.Clone(good[33:])
		xorMGF1(seed, db, sha1.New())
		xorMGF1(db, seed, sha1.New())
		return seed, db
	}
	for name, change := range map[string]func(db []byte){
		"right": func([]byte) {}, "hash": func(db []byte) { db[31] ^= 1 }, "zeros": func(db []byte) { db[32] = 2 },
		"start": func(db []byte) { db[len(db)-6] = 2 }, "nothing": func(db []byte) { clear(db[32:]) },
	} {
		seed, db := open()
		change(db)
		xorMGF1(db, seed, sha1.New())
		xorMGF1(seed, db, sha1.New())
		got, err := unpadOAEP(append(append([]byte{0}, seed...), db...), h, sha1.New(), []byte("l"))
		if right := name == "right"; right != (err == nil) || right && !bytes.Equal(got, m) {
			t.Errorf("OAEP, %s: %x (%v)", name, got, err)
		}
	}

	// PSS, in a block that is not a whole number of bytes, and in one that is.
	digest := digestOf(h, m)
	for _, bits := range []int{1023, 1024} {
		salt := refMessage(9)
		good := padPSS(digest, bits, h, sha1.New(), salt)
		if !verifyPSS(digest, good, bits, h, sha1.New(), 9) || !verifyPSS(digest, append([]byte{0}, good...), bits, h, sha1.New(), 9) {
			t.Fatalf("PSS of %d bits is not verified", bits)
		}
		db, sum := bytes.Clone(good[:len(good)-33]), good[len(good)-33:]
		xorMGF1(db, sum[:32], sha1.New())
		db[0] &= 0xff >> (8*len(good) - bits)
		for name, change := range map[string]func(b []byte) []byte{
			"front":     func(b []byte) []byte { return append([]byte{1}, b...) },
			"last byte": func(b []byte) []byte { b[len(b)-1] = 0xbb; return b },
			"start": func(b []byte) []byte {
				x := bytes.Clone(db)
				x[len(x)-10] = 3
				xorMGF1(x, sum[:32], sha1.New())
				x[0] &= 0xff >> (8*len(good) - bits)
				return append(x, sum...)
			},
			"zeros": func(b []byte) []byte { b[20] ^= 1; return b },
			"top bit": func(b []byte) []byte {
				if bits%8 == 0 {
					return nil
				}
				b[0] |= 0x80
				return b
			},
		} {
			if bad := change(bytes.Clone(good)); bad != nil && verifyPSS(digest, bad, bits, h, sha1.New(), 9) {
				t.Errorf("PSS of %d bits, %s: verified", bits, name)
			}
		}
	}

	// The padding has no zeros, however many are drawn.
	zeros := 0
	b := padPKCS1([]byte("m"), 40, func(b []byte) {
		for i := range b {
			if zeros++; zeros%3 != 0 {
				b[i] = 0
			} else {
				b[i] = 7
			}
		}
	})
	if got, err := unpadPKCS1(b, true); err != nil || string(got) != "m" {
		t.Errorf("with zeros drawn: %x (%v)", b, err)
	}
}
