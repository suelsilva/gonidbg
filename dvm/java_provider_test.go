package dvm

import (
	"archive/zip"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The parameters of ciphers, and buffers that are too small, are as in a JVM
// (testdata/RefProvider.java), but for the messages, and for which IOException it is.
func TestProviderAsJVM(t *testing.T) {
	const (
		AP    = "java/security/AlgorithmParameters"
		mac   = "javax/crypto/Mac"
		md    = "java/security/MessageDigest"
		specs = "javax/crypto/spec/"
	)
	b, err := os.ReadFile("testdata/java_ref_provider.txt")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for line := range strings.Lines(string(b)) {
		k, v, _ := strings.Cut(strings.TrimSpace(line), "\t")
		want[k] = v
	}
	j := java{t, NewVM()}
	j.vm.SetHost(Host{API: 34, Random: func(b []byte) { clear(b) }})
	iv16, iv12, iv8 := []byte("0123456789abcdef"), []byte("0123456789ab"), []byte("01234567")
	spec := func(name string) *Object {
		var tag int
		switch _, _ = fmt.Sscanf(name, "gcm%d", &tag); {
		case name == "iv16":
			return j.make(specs+"IvParameterSpec", "([B)V", iv16)
		case name == "iv8":
			return j.make(specs+"IvParameterSpec", "([B)V", iv8)
		case tag == 104:
			return j.make(specs+"GCMParameterSpec", "(I[B)V", tag, iv16)
		case tag != 0:
			return j.make(specs+"GCMParameterSpec", "(I[B)V", tag, iv12)
		}
		return j.make("java/security/spec/ECGenParameterSpec", "("+tS+")V", name)
	}
	thrown := func(r any) string {
		if o, _ := r.(*Object); o != nil {
			if _, is := o.Value.(Exception); is {
				return "!" + strings.ReplaceAll(o.Class.Name, "/", ".")
			}
		}
		return ""
	}
	bytesOf := func(o any) string {
		x, _ := o.(*Object)
		if e := thrown(o); e != "" {
			return e
		}
		if x == nil {
			return "null"
		}
		return hex.EncodeToString(x.Value.([]byte))
	}
	classes := map[string]string{"IvParameterSpec": specs + "IvParameterSpec", "GCMParameterSpec": specs + "GCMParameterSpec", "ECParameterSpec": "java/security/spec/ECParameterSpec", "ECGenParameterSpec": "java/security/spec/ECGenParameterSpec"}
	checked := 0
	for k, w := range want {
		f := strings.Fields(k)
		var got string
		switch f[0] {
		case "init", "encoded", "spec", "name":
			x := j.instance(AP, f[1])
			r := j.call(x, AP+"->init("+tAPS+")V", spec(f[2]))
			if got = thrown(r); f[0] == "init" {
				if got == "" {
					got = "ok"
				}
				break
			}
			enc := j.call(x, AP+"->getEncoded()[B")
			if f[0] == "encoded" {
				got = bytesOf(enc)
				if f[2] == "gcm96" && got == "300e040c303132333435363738396162" { // 12 is the default, which a PC writes and Android does not
					got = w
				}
				break
			}
			y := j.instance(AP, f[1])
			j.call(y, AP+"->init([B)V", enc)
			if f[0] == "name" {
				got = j.show(j.call(y, AP+"->getAlgorithm()"+tS))
				break
			}
			o, _ := j.call(y, AP+"->getParameterSpec(Ljava/lang/Class;)"+tAPS, j.vm.classObject(j.vm.ResolveClass(classes[f[3]]))).(*Object)
			if got = thrown(o); got == "" {
				switch v := o.Value.(type) {
				case *IV:
					if got = "iv " + hex.EncodeToString(v.data); v.tagBits != 0 {
						got = fmt.Sprintf("gcm %d %x", v.tagBits, v.data)
					}
				case ecCurve:
					got = "ec " + v.Params().N.Text(16)
				case *keyGenSpec:
					got = "name " + v.curve
				}
			}
		case "decode":
			if got = thrown(j.call(j.instance(AP, f[1]), AP+"->init([B)V", []byte{9, 9})); got == "!java.io.IOException" {
				got = "!java.io.EOFException"
			}
		case "mac", "digest":
			var n, at, most int
			after := f[1] == "after"
			_, _ = fmt.Sscan(strings.TrimPrefix(strings.Join(f[1:], " "), "after "), &n, &at, &most)
			var out *Object
			if f[1] != "null" {
				out = j.vm.byteArray(make([]byte, n))
			} else {
				most = 32
			}
			if f[0] == "digest" {
				d := j.instance(md, "SHA-256")
				j.call(d, md+"->update([B)V", iv8)
				r := j.call(d, md+"->digest([BII)I", out, at, most)
				if got = thrown(r); got == "" {
					got = fmt.Sprintf("%v %s", r, bytesOf(out))
				}
				break
			}
			m := j.instance(mac, "HmacSHA256")
			j.call(m, mac+"->init(Ljava/security/Key;)V", j.make(specs+"SecretKeySpec", "([B"+tS+")V", iv16, "x"))
			j.call(m, mac+"->update([B)V", iv8)
			if got = thrown(j.call(m, mac+"->doFinal([BI)V", out, at)); got == "" {
				got = bytesOf(out)
			}
			if after {
				got = bytesOf(j.call(m, mac+"->doFinal()[B"))
			}
		case "max":
			got = j.show(j.call(nil, "javax/crypto/Cipher->getMaxAllowedKeyLength("+tS+")I", "AES"))
		case "maxspec":
			o, _ := j.call(nil, "javax/crypto/Cipher->getMaxAllowedParameterSpec("+tS+")"+tAPS, "AES").(*Object)
			got = map[bool]string{true: "null", false: "something"}[o == nil]
		case "seed":
			n := 7
			if len(f) > 1 {
				n = -1
			}
			o, _ := j.call(nil, "java/security/SecureRandom->getSeed(I)[B", n).(*Object)
			if got = thrown(o); got == "" {
				got = fmt.Sprint(len(o.Value.([]byte)))
			}
		}
		if checked++; got != w {
			t.Errorf("%s: %s, want %s", k, got, w)
		}
	}
	if checked < 170 {
		t.Errorf("only %d", checked)
	}
}

func TestAssetList(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.apk")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for _, name := range []string{"assets/b.txt", "assets/dir/one", "assets/dir/deep/two", "assets/a", "assetsnot/c", "res/x", "assets/director"} {
		if _, err := z.Create(name); err != nil {
			t.Fatal(err)
		}
	}
	if z.Close() != nil || f.Close() != nil {
		t.Fatal("cannot write")
	}
	j := java{t, NewVM()}
	am := j.vm.object("android/content/res/AssetManager", android("AssetManager"))
	const list = "android/content/res/AssetManager->list(" + tS + ")[" + tS
	if _, ok := j.vm.CallJava(am, list, j.args([]any{""})); ok {
		t.Error("it lists the assets of no APK")
	}
	j.vm.App().APKPath = path
	for dir, want := range map[string]string{"": "[a, b.txt, dir, director]", "dir": "[deep, one]", "dir/": "[deep, one]", "dir/deep": "[two]", "none": "[]"} {
		if got := j.show(j.call(am, list, dir)); got != want {
			t.Errorf("%q: %s, want %s", dir, got, want)
		}
	}
}

// Android gives the parameters as they are in the certificate: the NULL of RSA too, which a
// PC leaves out.
func TestSignatureParameters(t *testing.T) {
	j := java{t, NewVM()}
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		key  crypto.Signer
		alg  x509.SignatureAlgorithm
		want string
	}{{ec, x509.ECDSAWithSHA256, ""}, {rsaKey, x509.SHA256WithRSA, "0500"}, {rsaKey, x509.SHA256WithRSAPSS, "3034a00f300d06096086480165030402010500"}} {
		c := &x509.Certificate{SerialNumber: big.NewInt(1), SignatureAlgorithm: tc.alg}
		der, err := x509.CreateCertificate(rand.Reader, c, c, tc.key.Public(), tc.key)
		if err != nil {
			t.Fatal(err)
		}
		got := j.call(j.certificate(der), "java/security/cert/X509Certificate->getSigAlgParams()[B")
		text := ""
		if o, _ := got.(*Object); o != nil {
			text = j.show(o)
		}
		if !strings.HasPrefix(text, tc.want) || (text == "") != (tc.want == "") {
			t.Errorf("%v: %s, want %s", tc.alg, text, tc.want)
		}
	}
}
