package emulator

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/des"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/rc4"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"hash"
	"io"
	"math"
	"math/big"
	mrand "math/rand"
	"net"
	"path/filepath"
	"testing"
	"time"
)

// The libraries of the system are real ones, with assembly of their own: what they
// compute is compared with Go.

// guestLib calls functions of 64- and 32-bit libraries alike.
type guestLib struct {
	*Emulator
	t *testing.T
}

func bootReal(t *testing.T, a *abi, cfg Config) guestLib {
	e := bootWith(t, "interp", func(c *Config) {
		c.SOPath, c.ABI = "", a.name
		if cfg.API != 0 {
			c.API, c.AssetRoot = cfg.API, cfg.AssetRoot
		}
	})
	for _, name := range []string{"libz.so", "libm.so", "libcrypto.so", "libssl.so"} {
		if _, err := e.LoadLibrary(filepath.Join(e.sysLibDir(), name)); err != nil {
			t.Fatal(err)
		}
	}
	return guestLib{e, t}
}

// call takes integers and pointers of a word each, and []byte for a pointer to a copy.
func (g guestLib) call(name string, args ...any) uint64 {
	g.t.Helper()
	var words []uint64
	for _, a := range args {
		switch v := a.(type) {
		case int:
			words = append(words, uint64(v))
		case uint64:
			words = append(words, v)
		case []byte:
			p := g.WriteScratch(append(bytes.Clone(v), 0))
			defer g.Free(p)
			words = append(words, p)
		default:
			g.t.Fatalf("%s: argument %T", name, a)
		}
	}
	r, err := g.CallSymbol(name, words...)
	if err != nil {
		g.t.Fatalf("%s: %v", name, err)
	}
	return r
}

func (g guestLib) bytes(at uint64, n int) []byte {
	g.t.Helper()
	b, err := g.ReadBytes(at, uint64(n))
	if err != nil {
		g.t.Fatal(err)
	}
	return b
}

func (g guestLib) equal(what string, got, want []byte) {
	g.t.Helper()
	if !bytes.Equal(got, want) {
		g.t.Errorf("%s = %.40x, want %.40x", what, got, want)
	}
}

func onRealLibs(t *testing.T, fn func(g guestLib)) {
	for _, a := range []*abi{arm64ABI, arm32ABI} {
		t.Run(a.name, func(t *testing.T) {
			t.Parallel()
			fn(bootReal(t, a, Config{}))
		})
		t.Run(a.name+" on Android 14", func(t *testing.T) {
			cfg := android14(t, a)
			t.Parallel()
			fn(bootReal(t, a, cfg))
		})
	}
}

func testData(n int, seed int64) []byte {
	b := make([]byte, n)
	mrand.New(mrand.NewSource(seed)).Read(b)
	return b
}

func TestRealHashes(t *testing.T) {
	onRealLibs(t, func(g guestLib) {
		out := g.Malloc(64)
		sum := func(h hash.Hash, b []byte) []byte { h.Write(b); return h.Sum(nil) }
		for _, n := range []int{0, 1, 55, 56, 63, 64, 111, 112, 127, 128, 1000, 9000} {
			d := testData(n, int64(n))
			for name, h := range map[string]func() hash.Hash{"MD5": md5.New, "SHA1": sha1.New, "SHA256": sha256.New, "SHA512": sha512.New} {
				g.call(name, d, n, out)
				g.equal(name, g.bytes(out, h().Size()), sum(h(), d))
			}
			for name, h := range map[string]func() hash.Hash{"EVP_sha1": sha1.New, "EVP_sha384": sha512.New384, "EVP_sha512": sha512.New} {
				key := testData(n%150+1, 5)
				g.call("HMAC", g.call(name), key, len(key), d, n, out, 0)
				g.equal("HMAC with "+name, g.bytes(out, h().Size()), sum(hmac.New(h, key), d))
			}
		}
	})
}

func TestRealCiphers(t *testing.T) {
	onRealLibs(t, func(g guestLib) {
		t := g.t
		if g.abi.ptr == 4 { // that it uses the instructions there are for it
			if g.android.api == 23 {
				if g.call("CRYPTO_is_NEON_capable") != 1 {
					t.Error("it does not use its NEON code")
				}
			} else if caps, _ := g.ReadU32(g.call("OPENSSL_get_armcap_pointer_for_test")); caps != 0x3d { // NEON, AES, SHA1, SHA256, PMULL
				t.Errorf("it uses the instructions %#x", caps)
			}
		}
		ctx, out, size := g.Malloc(1024), g.Malloc(8192), g.Malloc(8)
		run := func(name string, key, iv, in []byte, enc int) []byte {
			g.call("EVP_CIPHER_CTX_init", ctx)
			if g.call("EVP_CipherInit_ex", ctx, g.call(name), 0, key, iv, enc) != 1 {
				t.Fatalf("%s: no", name)
			}
			g.call("EVP_CIPHER_CTX_set_padding", ctx, 0)
			var all []byte
			for _, part := range [][]byte{in[:len(in)/64*16], in[len(in)/64*16:]} { // in two pieces
				g.call("EVP_CipherUpdate", ctx, out, size, part, len(part))
				n, _ := g.ReadU32(size)
				all = append(all, g.bytes(out, int(n))...)
			}
			g.call("EVP_CipherFinal_ex", ctx, out, size)
			if name[len(name)-3:] == "gcm" && enc == 1 {
				g.call("EVP_CIPHER_CTX_ctrl", ctx, 0x10, 16, out) // GET_TAG
				all = append(all, g.bytes(out, 16)...)
			}
			g.call("EVP_CIPHER_CTX_cleanup", ctx)
			return all
		}
		for _, n := range []int{16, 64, 128, 144, 1024, 4096} {
			in, iv := testData(n, 1), testData(16, 2)
			for bits, name := range map[int]string{128: "EVP_aes_128_", 192: "EVP_aes_192_", 256: "EVP_aes_256_"} {
				key := testData(bits/8, 3)
				b, _ := aes.NewCipher(key)
				want := make([]byte, n)
				cipher.NewCBCEncrypter(b, iv).CryptBlocks(want, in)
				g.equal(name+"cbc", run(name+"cbc", key, iv, in, 1), want)
				g.equal(name+"cbc back", run(name+"cbc", key, iv, want, 0), in)
				cipher.NewCTR(b, iv).XORKeyStream(want, in)
				g.equal(name+"ctr", run(name+"ctr", key, iv, in, 1), want)
				a, _ := cipher.NewGCM(b)
				g.equal(name+"gcm", run(name+"gcm", key, iv, in, 1), a.Seal(nil, iv[:12], in, nil))
			}
			key := testData(24, 4)
			d, _ := des.NewTripleDESCipher(key)
			want := make([]byte, n)
			cipher.NewCBCEncrypter(d, iv[:8]).CryptBlocks(want, in)
			g.equal("3DES", run("EVP_des_ede3_cbc", key, iv, in, 1), want)
			r, _ := rc4.NewCipher(key[:16])
			r.XORKeyStream(want, in)
			g.equal("RC4", run("EVP_rc4", key[:16], iv, in, 1), want)

			// ChaCha20-Poly1305 has a nonce of 8 bytes there, which Go has not: it opens
			// what it sealed, and nothing else.
			aead := g.call("EVP_aead_chacha20_poly1305")
			g.call("EVP_AEAD_CTX_init", ctx, aead, testData(32, 6), 32, 0, 0)
			nonce := int(g.call("EVP_AEAD_nonce_length", aead))
			if g.call("EVP_AEAD_CTX_seal", ctx, out, size, 8192, iv, nonce, in, n, key, 24) != 1 {
				t.Fatal("ChaCha20-Poly1305 does not seal")
			}
			sealed := g.bytes(out, n+16)
			if g.call("EVP_AEAD_CTX_open", ctx, out, size, 8192, iv, nonce, sealed, n+16, key, 24) != 1 {
				t.Error("ChaCha20-Poly1305 does not open")
			}
			g.equal("ChaCha20-Poly1305", g.bytes(out, n), in)
			sealed[n/2] ^= 1
			if g.call("EVP_AEAD_CTX_open", ctx, out, size, 8192, iv, nonce, sealed, n+16, key, 24) != 0 {
				t.Error("ChaCha20-Poly1305 opens what was changed")
			}
			g.call("ERR_clear_error")
		}
	})
}

func TestRealBigNumbers(t *testing.T) {
	onRealLibs(t, func(g guestLib) {
		t := g.t
		ctx, out := g.call("BN_CTX_new"), g.Malloc(1024)
		bn := func(v *big.Int) uint64 { b := v.Bytes(); return g.call("BN_bin2bn", b, len(b), 0) }
		value := func(p uint64) *big.Int {
			return new(big.Int).SetBytes(g.bytes(out, int(int32(g.call("BN_bn2bin", p, out)))))
		}
		check := func(what string, got, want *big.Int) {
			t.Helper()
			if got.Cmp(want) != 0 {
				t.Errorf("%s = %x, want %x", what, got, want)
			}
		}
		for i, bits := range []int{31, 64, 256, 521, 1024} {
			a, b := new(big.Int).SetBytes(testData(bits/8+1, int64(i))), new(big.Int).SetBytes(testData(bits/8, int64(i+20)))
			m := new(big.Int).SetBytes(testData(bits/8, int64(i+40)))
			m.SetBit(m, 0, 1)
			pa, pb, pm, r, rem := bn(a), bn(b), bn(m), g.call("BN_new"), g.call("BN_new")
			g.call("BN_mul", r, pa, pb, ctx)
			check("BN_mul", value(r), new(big.Int).Mul(a, b))
			g.call("BN_sqr", r, pa, ctx)
			check("BN_sqr", value(r), new(big.Int).Mul(a, a))
			g.call("BN_div", r, rem, pa, pm, ctx)
			q, k := new(big.Int).QuoRem(a, m, new(big.Int))
			check("BN_div", value(r), q)
			check("BN_div's remainder", value(rem), k)
			g.call("BN_mod_exp", r, pa, pb, pm, ctx)
			check("BN_mod_exp", value(r), new(big.Int).Exp(a, b, m))
			if inv := new(big.Int).ModInverse(a, m); inv != nil {
				g.call("BN_mod_inverse", r, pa, pm, ctx)
				check("BN_mod_inverse", value(r), inv)
			}
		}
	})
}

func TestRealSignatures(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	curves := map[int]elliptic.Curve{415: elliptic.P256(), 715: elliptic.P384()} // by NID
	onRealLibs(t, func(g guestLib) {
		t := g.t
		out, size, sum := g.Malloc(1024), g.Malloc(8), sha256.Sum256([]byte("message"))
		der := x509.MarshalPKCS1PrivateKey(key)
		at := g.Malloc(8)
		_ = g.WritePointer(at, g.WriteScratch(der))
		k := g.call("d2i_RSAPrivateKey", 0, at, len(der))
		if k == 0 || g.call("RSA_sign", 672, sum[:], 32, out, size, k) != 1 { // NID_sha256
			t.Fatal("RSA_sign failed")
		}
		want, _ := rsa.SignPKCS1v15(nil, key, crypto.SHA256, sum[:])
		g.equal("RSA_sign", g.bytes(out, 256), want)
		if g.call("RSA_verify", 672, sum[:], 32, want, 256, k) != 1 {
			t.Error("RSA_verify does not take a good signature")
		}
		want[9] ^= 1
		if g.call("RSA_verify", 672, sum[:], 32, want, 256, k) == 1 {
			t.Error("RSA_verify takes a bad signature")
		}
		for nid, curve := range curves {
			name := curve.Params().Name
			priv, _ := ecdsa.GenerateKey(curve, rand.Reader)
			group := g.call("EC_GROUP_new_by_curve_name", nid)
			d := priv.D.Bytes()
			point := g.call("EC_POINT_new", group)
			ctx := g.call("BN_CTX_new")
			g.call("EC_POINT_mul", group, point, g.call("BN_bin2bn", d, len(d), 0), 0, 0, ctx)
			pub, _ := priv.PublicKey.ECDH()
			n := int(g.call("EC_POINT_point2oct", group, point, 4, out, 1024, ctx))
			g.equal("the public key on "+name, g.bytes(out, n), pub.Bytes())

			ek := g.call("EC_KEY_new_by_curve_name", nid)
			g.call("EC_KEY_set_public_key", ek, point)
			g.call("EC_KEY_set_private_key", ek, g.call("BN_bin2bn", d, len(d), 0))
			sig, _ := ecdsa.SignASN1(rand.Reader, priv, sum[:])
			if g.call("ECDSA_verify", 0, sum[:], 32, sig, len(sig), ek) != 1 {
				t.Errorf("%s: ECDSA_verify does not take a signature of Go's", name)
			}
			if g.call("ECDSA_sign", 0, sum[:], 32, out, size, ek) != 1 {
				t.Fatalf("%s: ECDSA_sign failed", name)
			}
			length, _ := g.ReadU32(size)
			sig = g.bytes(out, int(length))
			if !ecdsa.VerifyASN1(&priv.PublicKey, sum[:], sig) {
				t.Errorf("%s: Go does not take the signature of ECDSA_sign", name)
			}
		}
	})
}

func TestRealZlib(t *testing.T) {
	onRealLibs(t, func(g guestLib) {
		t := g.t
		in := bytes.Repeat([]byte("the quick brown fox "), 500)
		in = append(in, testData(20000, 1)...)
		for i := range 20000 {
			in = append(in, "aabbbcd "[i*i%7])
		}
		out, size := g.Malloc(1<<17), g.Malloc(8)
		for level := range 10 {
			_ = g.WritePointer(size, 1<<17)
			if r := int32(g.call("compress2", out, size, in, len(in), level)); r != 0 {
				t.Fatalf("compress2 = %d", r)
			}
			n, _ := g.ReadPointer(size)
			packed := g.bytes(out, int(n))
			z, err := zlib.NewReader(bytes.NewReader(packed))
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(z)
			if err != nil || !bytes.Equal(got, in) {
				t.Errorf("level %d: Go does not get back what was compressed: %v", level, err)
			}
		}
		var b bytes.Buffer
		w := zlib.NewWriter(&b)
		_, _ = w.Write(in)
		_ = w.Close()
		_ = g.WritePointer(size, 1<<17)
		if r := int32(g.call("uncompress", out, size, b.Bytes(), b.Len())); r != 0 {
			t.Fatalf("uncompress = %d", r)
		}
		g.equal("uncompress", g.bytes(out, len(in)), in)
	})
}

// real calls a function of doubles.
func (g guestLib) real(name string, args ...float64) float64 {
	g.t.Helper()
	fn, _ := g.Sym(name)
	call := guestArgs{fpRet: true}
	if g.abi.ptr == 4 {
		call = guestArgs{wideRet: true}
	}
	for _, a := range args {
		if b := math.Float64bits(a); g.abi.ptr == 4 {
			call.x = append(call.x, b&0xffffffff, b>>32)
		} else {
			call.d = append(call.d, b)
		}
	}
	r, err := g.callFunc(context.Background(), fn, call)
	if err != nil {
		g.t.Fatalf("%s%v: %v", name, args, err)
	}
	return math.Float64frombits(r)
}

func TestRealMath(t *testing.T) {
	one := map[string]func(float64) float64{"sin": math.Sin, "cos": math.Cos, "tan": math.Tan, "asin": math.Asin, "acos": math.Acos, "atan": math.Atan,
		"sinh": math.Sinh, "cosh": math.Cosh, "tanh": math.Tanh, "exp": math.Exp, "exp2": math.Exp2, "expm1": math.Expm1, "log": math.Log, "log10": math.Log10,
		"log1p": math.Log1p, "log2": math.Log2, "sqrt": math.Sqrt, "cbrt": math.Cbrt, "floor": math.Floor, "ceil": math.Ceil, "trunc": math.Trunc, "rint": math.RoundToEven,
		"erf": math.Erf, "tgamma": math.Gamma}
	exact := map[string]bool{"sqrt": true, "floor": true, "ceil": true, "trunc": true, "rint": true, "fmod": true, "fma": true}
	near := func(name string, got, want float64) bool {
		switch {
		case math.IsNaN(want) || math.IsNaN(got):
			return math.IsNaN(want) && math.IsNaN(got)
		case got == want:
			return true
		case exact[name]:
			return false
		}
		return math.Abs(got-want) <= 1e-13*math.Abs(want)+1e-300
	}
	onRealLibs(t, func(g guestLib) {
		t := g.t
		values := []float64{0, math.Copysign(0, -1), 1, -1, 0.5, 1e-10, 5e-324, 1e300, -1e300, math.Inf(1), math.Inf(-1), math.NaN(), 3.5, 2.5, -2.5, 4503599627370497.5}
		rnd := mrand.New(mrand.NewSource(1))
		for range 60 {
			values = append(values, rnd.NormFloat64(), rnd.NormFloat64()*20)
		}
		for name, fn := range one {
			for _, v := range values {
				if name == "tgamma" && (v < 0 || v > 100) || (name == "sin" || name == "cos" || name == "tan") && math.Abs(v) > 1e9 || name[:2] == "lo" && math.Abs(v) < 1e-300 {
					continue // where Go's own is not good enough
				}
				if got, want := g.real(name, v), fn(v); !near(name, got, want) {
					t.Errorf("%s(%v) = %v, want %v", name, v, got, want)
				}
			}
		}
		for i, v := range values {
			w := values[(i*7+3)%len(values)]
			for name, fn := range map[string]func(a, b float64) float64{"pow": math.Pow, "atan2": math.Atan2, "fmod": math.Mod, "hypot": math.Hypot} {
				if got, want := g.real(name, v, w), fn(v, w); !near(name, got, want) {
					t.Errorf("%s(%v, %v) = %v, want %v", name, v, w, got, want)
				}
			}
		}
	})
}

// A TLS connection between the real libssl and Go.
func TestRealTLS(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"}, NotAfter: time.Now().Add(time.Hour)}
	cert, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	onRealLibs(t, func(g guestLib) {
		t := g.t
		client, server := net.Pipe()
		defer client.Close()
		deadline := time.Now().Add(30 * time.Second)
		_, _ = client.SetDeadline(deadline), server.SetDeadline(deadline)
		served := make(chan error, 1)
		go func() {
			s := tls.Server(server, &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{cert}, PrivateKey: key}}})
			b := make([]byte, 5)
			_, err := io.ReadFull(s, b)
			if err == nil {
				_, err = s.Write(append([]byte("hello "), b...))
			}
			served <- err
		}()

		g.call("SSL_library_init")
		ctx := g.call("SSL_CTX_new", g.call("SSLv23_client_method"))
		ssl := g.call("SSL_new", ctx)
		in, out := g.call("BIO_new", g.call("BIO_s_mem")), g.call("BIO_new", g.call("BIO_s_mem"))
		g.call("SSL_set_bio", ssl, in, out)
		g.call("SSL_set_connect_state", ssl)
		buf := g.Malloc(1 << 15)
		// step repeats a call until it is done, carrying what goes each way.
		step := func(name string, args ...any) int32 {
			for range 50 {
				r := int32(g.call(name, append([]any{ssl}, args...)...))
				for {
					n := int32(g.call("BIO_read", out, buf, 1<<15))
					if n <= 0 {
						break
					}
					if _, err := client.Write(g.bytes(buf, int(n))); err != nil {
						t.Fatal(err)
					}
				}
				if r > 0 {
					return r
				}
				if e := g.call("SSL_get_error", ssl, int(r)); uint32(e) != 2 { // WANT_READ
					t.Fatalf("%s: SSL_get_error = %d, %#x", name, int32(e), g.call("ERR_get_error"))
				}
				record := make([]byte, 1<<15)
				n, err := client.Read(record)
				if err != nil {
					t.Fatal(err)
				}
				g.call("BIO_write", in, record[:n], n)
			}
			t.Fatalf("%s goes on forever", name)
			return 0
		}
		step("SSL_do_handshake")
		version, _ := g.ReadCStr(g.call("SSL_get_version", ssl))
		if want := map[int]string{23: "TLSv1.2", 34: "TLSv1.3"}[g.android.api]; version != want {
			t.Errorf("speaks %s", version)
		}
		step("SSL_write", []byte("world"), 5)
		n := step("SSL_read", buf, 100)
		g.equal("the answer", g.bytes(buf, int(n)), []byte("hello world"))
		if err := <-served; err != nil {
			t.Error(err)
		}
	})
}
