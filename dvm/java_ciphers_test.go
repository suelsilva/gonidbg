package dvm

import (
	"bufio"
	"encoding/hex"
	"os"
	"strconv"
	"strings"
	"testing"
)

// The ciphers agree with a JVM (testdata/RefCiphers.java), at once and in pieces.
func TestCiphersAsJVM(t *testing.T) {
	t.Run("6", func(t *testing.T) { ciphersAsJVM(t, 23) })
	t.Run("14", func(t *testing.T) { ciphersAsJVM(t, 34) })
}

func ciphersAsJVM(t *testing.T, api int) {
	f, err := os.Open("testdata/java_ref_ciphers.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	j := java{t, NewVM()}
	j.vm.SetHost(Host{API: api, Random: func(b []byte) { clear(b) }})
	const (
		C    = "javax/crypto/Cipher"
		APS  = "Ljava/security/spec/AlgorithmParameterSpec;"
		K    = "Ljava/security/Key;"
		KS   = "Ljava/security/spec/KeySpec;"
		SK   = "Ljavax/crypto/SecretKey;"
		SKF  = "javax/crypto/SecretKeyFactory"
		spec = "javax/crypto/spec/"
	)
	bytesOf := func(r any) []byte {
		if o, ok := r.(*Object); ok && o != nil {
			if b, ok := o.Value.([]byte); ok {
				return b
			}
			return []byte("!" + j.vm.text(o))
		}
		return nil
	}
	msg := refMessage
	key := func(n int, alg string) *Object { return j.make(spec+"SecretKeySpec", "([B"+tS+")V", msg(n), alg) }
	iv := func(n int) *Object { return j.make(spec+"IvParameterSpec", "([B)V", msg(n)) }
	get := func(name string) *Object { return j.call(nil, C+"->getInstance("+tS+")L"+C+";", name).(*Object) }
	start := func(c *Object, mode int, k, s *Object) {
		var r any
		if s == nil {
			r = j.call(c, C+"->init(I"+K+")V", mode, k)
		} else {
			r = j.call(c, C+"->init(I"+K+APS+")V", mode, k, s)
		}
		if r != nil {
			t.Fatalf("init: %s", j.show(r))
		}
	}
	pieces := func(c *Object, in []byte, apart bool) string {
		var s strings.Builder
		sizes := []int{5, 16, 1, 30, 7}
		for i := 0; len(in) > 0; i++ {
			n := min(sizes[i%5], len(in))
			s.WriteString(hex.EncodeToString(bytesOf(j.call(c, C+"->update([BII)[B", in, 0, n))))
			if apart {
				s.WriteByte('|')
			}
			in = in[n:]
		}
		return s.String() + hex.EncodeToString(bytesOf(j.call(c, C+"->doFinal()[B")))
	}
	n := 0
	for s := bufio.NewScanner(f); s.Scan(); n++ {
		name, want, _ := strings.Cut(s.Text(), "\t")
		p := strings.Split(name, ".")
		num := func(i int) int { v, _ := strconv.Atoi(p[i]); return v }
		got := ""
		switch p[0] {
		case "cipher", "pieces", "back":
			x := strings.Split(p[1], "/")
			var v *Object
			if x[1] != "ECB" {
				v = iv(map[bool]int{true: 16, false: 8}[x[0] == "AES"])
			}
			c, k := get(p[1]), key(num(2), x[0])
			start(c, 1, k, v)
			apart := x[1] == "ECB" || x[1] == "CBC"
			// BouncyCastle holds the last block back when it encrypts too
			// and a PC's Java, when it decrypts, more than Android's OpenSSL
			if bc := !c.Value.(*Cipher).openSSL(); apart && (p[0] == "back" || bc && p[0] == "pieces") {
				apart, want = false, strings.ReplaceAll(want, "|", "")
			}
			switch p[0] {
			case "cipher":
				got = hex.EncodeToString(bytesOf(j.call(c, C+"->doFinal([B)[B", msg(num(3)))))
			case "pieces":
				got = pieces(c, msg(num(3)), apart)
			default:
				whole := bytesOf(j.call(c, C+"->doFinal([B)[B", msg(num(3))))
				start(c, 2, k, v)
				got = pieces(c, whole, apart)
			}
		case "stream":
			c := get("ARC4")
			start(c, 1, key(num(2), "ARC4"), nil)
			got = pieces(c, msg(num(3)), false)
		case "chacha":
			c := get("ChaCha20")
			start(c, 1, key(32, "ChaCha20"), j.make(spec+"ChaCha20ParameterSpec", "([BI)V", msg(12), num(1)))
			got = pieces(c, msg(num(2)), false)
		case "poly":
			c := get("ChaCha20/Poly1305/NoPadding")
			start(c, 1, key(32, "ChaCha20"), iv(12))
			j.call(c, C+"->updateAAD([B)V", msg(num(1)))
			got = pieces(c, msg(num(2)), false)
		case "wrap":
			c := get("AESWrap")
			start(c, 3, key(num(1), "AES"), nil)
			w := j.call(c, C+"->wrap("+K+")[B", key(num(2), "AES"))
			got = hex.EncodeToString(bytesOf(w))
			start(c, 4, key(num(1), "AES"), nil)
			back := j.call(c, C+"->unwrap([B"+tS+"I)"+K, bytesOf(w), "AES", 3).(*Object)
			if string(back.Value.(*Key).data) != string(msg(num(2))) {
				t.Errorf("%s does not unwrap: %s", name, j.show(back))
			}
		case "pbkdf2":
			alg := "PBKDF2WithHmac" + p[1]
			if api == 23 && p[1] != "SHA1" {
				continue // there is only this one
			}
			k := j.make(spec+"PBEKeySpec", "([C[BII)V", j.vm.object("[C", JavaChars(p[2])), msg(8), num(4), num(3))
			skf := j.call(nil, SKF+"->getInstance("+tS+")L"+SKF+";", alg).(*Object)
			got = hex.EncodeToString(j.call(skf, SKF+"->generateSecret("+KS+")"+SK, k).(*Object).Value.(*Key).data)
		case "pbe":
			skf := j.call(nil, SKF+"->getInstance("+tS+")L"+SKF+";", p[1]).(*Object)
			k := j.call(skf, SKF+"->generateSecret("+KS+")"+SK, j.make(spec+"PBEKeySpec", "([C)V", j.vm.object("[C", JavaChars(p[2])))).(*Object)
			c, v := get(p[1]), j.make(spec+"PBEParameterSpec", "([BI)V", msg(8), 100)
			if strings.Contains(p[1], "Hmac") {
				v = j.make(spec+"PBEParameterSpec", "([BI"+APS+")V", msg(8), 100, iv(16))
			}
			start(c, 1, k, v)
			sealed := bytesOf(j.call(c, C+"->doFinal([B)[B", msg(num(3))))
			got = hex.EncodeToString(sealed)
			start(c, 2, k, v)
			if back := bytesOf(j.call(c, C+"->doFinal([B)[B", sealed)); string(back) != string(msg(num(3))) {
				t.Errorf("%s does not decrypt: %x", name, back)
			}
		}
		if got != want {
			t.Errorf("%s = %s, want %s", name, got, want)
		}
	}
	if n < 800 {
		t.Errorf("only %d cases", n)
	}
}
