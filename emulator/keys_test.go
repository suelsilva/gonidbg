package emulator

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"testing"
)

// Native code that has Java encrypt and sign for it, with no handler to answer
// (testdata/keys.c).
func TestKeysThroughJNI(t *testing.T) {
	k, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	private, _ := x509.MarshalPKCS8PrivateKey(k)
	public, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	message := []byte("key=0123456789abcdef&ts=1700000000")
	const encrypt, decrypt = 1, 2

	for _, so := range []string{"testdata/keys.so", "testdata/keys-arm32.so"} {
		t.Run(so, func(t *testing.T) {
			boot := func(seed int64) (func(name, sig string, args ...JavaArg) []byte, *Emulator) {
				e := orderEmulator(t, so, Config{StrictJNI: true, RandSeed: seed})
				return func(name, sig string, args ...JavaArg) []byte {
					t.Helper()
					ret, err := e.CallNativeStatic("com/example/Keys", name, sig, args...)
					if err != nil {
						t.Fatalf("%s: %v", name, err)
					}
					if sig[len(sig)-1] != 'B' {
						return []byte{byte(ret)}
					}
					return e.NativeObject(ret).Value.([]byte)
				}, e
			}
			call, e := boot(5)
			secret := call("crypt", "(I[BZ[B)[B", ArgInt(encrypt), ArgBytes(public), ArgBool(false), ArgBytes(message))
			if got, err := rsa.DecryptPKCS1v15(nil, k, secret); err != nil || !bytes.Equal(got, message) {
				t.Errorf("what the library encrypted: %q (%v)", got, err)
			}
			if got := call("crypt", "(I[BZ[B)[B", ArgInt(decrypt), ArgBytes(private), ArgBool(true), ArgBytes(secret)); !bytes.Equal(got, message) {
				t.Errorf("what it decrypted: %q", got)
			}
			sig := call("sign", "([B[B)[B", ArgBytes(private), ArgBytes(message))
			sum := sha256.Sum256(message)
			if err := rsa.VerifyPKCS1v15(&k.PublicKey, crypto.SHA256, sum[:], sig); err != nil {
				t.Errorf("what it signed: %v", err)
			}
			for m, want := range map[string]byte{string(message): 1, "another": 0} {
				if got := call("verify", "([B[B[B)Z", ArgBytes(public), ArgBytes([]byte(m)), ArgBytes(sig)); got[0] != want {
					t.Errorf("verify(%q) = %d", m, got[0])
				}
			}
			if got := call("checks", "([B[B)I", ArgBytes(public), ArgBytes(private)); got[0] != 15 {
				t.Errorf("checks = %04b", got[0])
			}
			if u := e.JNIUnanswered(); len(u) > 0 {
				t.Errorf("unanswered: %v", u)
			}

			for seed, same := range map[int64]bool{5: true, 6: false} {
				call, _ := boot(seed)
				if again := call("crypt", "(I[BZ[B)[B", ArgInt(encrypt), ArgBytes(public), ArgBool(false), ArgBytes(message)); bytes.Equal(again, secret) != same {
					t.Errorf("with the seed %d: the same ciphertext is %v", seed, !same)
				}
			}
		})
	}
}
