package dvm

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
)

// The cryptography of newer versions of Android gives the same results and other
// exceptions: conscrypt does more of it, BouncyCastle less, and BoringSSL's errors come
// out as they are. testdata/java_android.txt has what an application gets.

// modern reports whether the VM is of one of those.
func (vm *VM) modern() bool { return vm.host.API >= 31 }

// since15 reports whether the application gets what changed in Android 15 for those that
// are for it: codes of languages, String.format's indexes, what Arrays.asList gives back.
func (vm *VM) since15() bool {
	return vm.host.API >= 35 && (vm.app.TargetSDK == 0 || vm.app.TargetSDK >= 35)
}

// failure is an exception: its class and its message.
type failure struct {
	class string
	error
	header bool // of a file: it is found when it is opened
}

func fail(class, format string, args ...any) *failure {
	return &failure{class: class, error: fmt.Errorf(format, args...)}
}

var errShort = errors.New("data too short")

const (
	exBlockSize = "javax/crypto/IllegalBlockSizeException"
	exPadding   = "javax/crypto/BadPaddingException"
	exTag       = "javax/crypto/AEADBadTagException"
	exKey       = "java/security/InvalidKeyException"
	exParameter = "java/security/InvalidAlgorithmParameterException"
	exSignature = "java/security/SignatureException"
	bouncy      = "com/android/org/bouncycastle/"
)

// boring is an error of BoringSSL's as conscrypt passes it on.
func boring(class string, code uint32, reason string) *failure {
	library := map[uint32]string{0x04: "RSA routines", 0x1e: "Cipher functions"}[code>>24]
	return fail(class, "error:%08x:%s:OPENSSL_internal:%s", code, library, reason)
}

// asked is a transformation as an exception writes it: [AES, CBC, PKCS5Padding].
func asked(name string) string {
	p := append(strings.Split(name, "/"), "null", "null")
	return "[" + strings.Join(p[:3], ", ") + "]"
}

// noProvider is what Cipher.init says of a key that no provider takes.
func noProvider(name string, key *Object) *failure {
	alg, format := "", "RAW"
	switch k := key.Value.(type) {
	case *Key:
		alg = k.alg
	case *RSAKey:
		alg = "RSA"
	case *ECKey:
		alg = "EC"
	}
	if f, _, ok := encodeKey(key.Value); ok {
		format = f
	}
	return fail(exKey, "No provider offers %s for %s key of class %s and export format %s", asked(name), alg, strings.ReplaceAll(key.Class.Name, "/", "."), format)
}

// finishModern is finish on those versions. keep tells that the cipher is left with the
// data that it could not decrypt.
func (r *rsaCipher) finishModern(in []byte, encrypt bool, random func([]byte)) (out []byte, keep bool, err *failure) {
	size, room := r.key.size(), r.room(encrypt)
	if r.bc {
		if r.pad == "" && !encrypt {
			if len(in) > size {
				return nil, false, fail(bouncy+"crypto/DataLengthException", "input too large for RSA cipher.")
			}
		} else if len(in) > room {
			return nil, false, fail("java/lang/ArrayIndexOutOfBoundsException", "too much data for RSA block")
		}
	} else {
		switch {
		case len(in) > size:
			return nil, false, fail(exBlockSize, "input must be under %d bytes", size)
		case encrypt && r.pad == "OAEP" && room < 0:
			return nil, false, boring(exPadding, 0x0400007e, "KEY_SIZE_TOO_SMALL")
		case encrypt && len(in) > room && r.key.private:
			return nil, false, boring(exPadding, 0x04000076, "DIGEST_TOO_BIG_FOR_RSA_KEY")
		case encrypt && len(in) > room:
			return nil, false, boring(exBlockSize, 0x04000072, "DATA_TOO_LARGE_FOR_KEY_SIZE")
		case !encrypt && r.pad != "" && len(in) != size:
			return nil, true, boring(exPadding, 0x04000070, "DATA_LEN_NOT_EQUAL_TO_MOD_LEN")
		}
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
	}
	out, cause := r.key.crypt(in)
	if cause != nil {
		if r.bc {
			return nil, false, fail(bouncy+"crypto/DataLengthException", "input too large for RSA cipher.")
		}
		return nil, !encrypt, boring(exBlockSize, 0x04000073, "DATA_TOO_LARGE_FOR_MODULUS")
	}
	if encrypt {
		return out, false, nil
	}
	switch {
	case r.pad == "PKCS1":
		plain, cause := unpadPKCS1(out, r.key.private)
		switch {
		case cause == nil:
			return plain, false, nil
		case r.key.private:
			return nil, true, boring(exPadding, 0x04000089, "PKCS_DECODING_ERROR")
		case len(out) > 1 && (out[0] != 0 || out[1] != 1):
			return nil, true, boring(exPadding, 0x0400006b, "BLOCK_TYPE_IS_NOT_01")
		}
		return nil, true, boring(exPadding, 0x04000067, "BAD_FIXED_HEADER_DECRYPT")
	case r.pad == "OAEP":
		plain, cause := unpadOAEP(out, newHash(r.digest)(), newHash(r.mgf)(), r.label)
		switch {
		case cause == nil:
			return plain, false, nil
		case r.bc:
			return nil, false, fail(bouncy+"jcajce/provider/util/BadBlockException", "unable to decrypt block")
		}
		return nil, true, boring(exPadding, 0x04000085, "OAEP_DECODING_ERROR")
	case r.bc:
		out = bytes.TrimLeft(out, "\x00")
	}
	return out, false, nil
}

// provider chooses who does a transformation of RSA with a key: BouncyCastle has plain
// "RSA", and of OAEP what conscrypt does not: digests by another name, and encrypting
// with the private key.
func (r *rsaCipher) provider(name string, encrypt bool) {
	r.bc = r.ofBC(name) || r.pad == "OAEP" && encrypt == r.key.private
}

// ofBC reports whether only BouncyCastle has it.
func (r *rsaCipher) ofBC(name string) bool {
	return !strings.Contains(name, "/") || r.pad == "OAEP" && r.odd
}

// symmetricBC reports whether BouncyCastle does a symmetric cipher.
func (x *Cipher) symmetricBC() bool {
	if x.alg == "ARC4" || x.alg == "CHACHA20" {
		return false
	}
	return !strings.Contains(x.name, "/") || x.alg != "AES" && !(x.alg == "DESEDE" && x.mode == "CBC") || x.mode != "ECB" && x.mode != "CBC" && x.mode != "CTR" && x.mode != "GCM" ||
		x.pad != "NOPADDING" && x.pad != "PKCS5PADDING" && x.pad != "PKCS7PADDING"
}

// badData is the exception for an input that does not have the size of whole blocks, or
// that does not end as it should.
func (x *Cipher) badData(size bool) *failure {
	switch {
	case x.mode == "GCM" && x.gcmOfBC() && size:
		return fail(exTag, "data too short")
	case x.mode == "GCM" && x.gcmOfBC():
		return fail(exTag, "mac check in GCM failed")
	case x.mode == "GCM":
		return boring(exTag, 0x1e000065, "BAD_DECRYPT")
	case x.symmetricBC() && size && x.encrypt:
		return fail(exBlockSize, "data not block size aligned")
	case x.symmetricBC() && size:
		return fail(exBlockSize, "last block incomplete in decryption")
	case x.symmetricBC():
		return fail(exPadding, "pad block corrupted")
	case size && (x.encrypt || x.pad == "NOPADDING"):
		return boring(exBlockSize, 0x1e00006a, "DATA_NOT_MULTIPLE_OF_BLOCK_LENGTH")
	case size:
		return boring(exBlockSize, 0x1e00007b, "WRONG_FINAL_BLOCK_LENGTH")
	}
	return boring(exPadding, 0x1e000065, "BAD_DECRYPT")
}

// startModern is Cipher.init for a symmetric cipher.
func (x *Cipher) startModern(key *Object, spec *Object, random func([]byte)) *failure {
	bc := x.symmetricBC()
	if key == nil {
		if bc {
			return fail(exKey, "Key for algorithm null not suitable for symmetric enryption.")
		}
		return fail(exKey, "Only SecretKey is supported")
	}
	k, ok := key.Value.(*Key)
	if !ok {
		return noProvider(x.name, key)
	}
	if x.key = k.data; x.alg == "AES" {
		switch n := len(k.data); {
		case n == 16 || n == 24 || n == 32:
		case bc:
			return fail(bouncy+"jcajce/provider/symmetric/util/BaseWrapCipher$InvalidKeyOrParametersException", "Key length not 128/192/256 bits.")
		case x.mode == "GCM":
			return fail(exKey, "Unsupported key size: %d bytes (must be 16 or 32)", n)
		default:
			return fail(exKey, "Unsupported key size: %d bytes", n)
		}
	}
	b, err := x.block()
	if err != nil {
		return fail(exKey, "%s", err)
	}
	size := b.BlockSize()
	if x.mode == "GCM" {
		size = 12
	}
	if spec == nil {
		switch {
		case x.mode == "ECB":
			x.iv = nil
		case !x.encrypt:
			return fail("java/lang/RuntimeException", "java.security.InvalidAlgorithmParameterException: IV must be specified in %s mode", x.mode)
		default:
			x.iv = make([]byte, size)
			random(x.iv)
		}
		return nil
	}
	iv, ok := spec.Value.(*IV)
	if !ok {
		return fail(exParameter, "unknown parameter type: %s", strings.ReplaceAll(spec.Class.Name, "/", "."))
	}
	switch {
	case x.mode == "ECB" && iv.tagBits != 0 && bc:
		return fail(exParameter, "GCMParameterSpec can only be used with AEAD modes.")
	case x.mode == "ECB" && iv.tagBits == 0 && !bc:
		return fail(exParameter, "IV not used in ECB mode")
	case x.mode == "ECB":
		return nil
	case x.mode == "GCM" && iv.tagBits%8 != 0:
		return fail(exParameter, "Tag length must be a multiple of 8; was %d", iv.tagBits)
	case x.mode == "GCM" && (len(iv.data) == 0 || iv.tagBits > 128): // and what BouncyCastle would not take either
		switch {
		case len(x.key) == 24:
			return fail(exKey, "Unsupported key size: 24 bytes (must be 16 or 32)")
		case len(iv.data) != 12:
			return fail(exParameter, "Expected IV length of 12 but was %d", len(iv.data))
		}
		return boring("java/lang/RuntimeException", 0x1e000074, "TAG_TOO_LARGE")
	case x.mode != "ECB" && x.mode != "GCM" && x.mode != "CTR" && len(iv.data) != size:
		return fail(exParameter, "expected IV length of %d but was %d", size, len(iv.data))
	}
	if x.iv = iv.data; x.mode == "CTR" { // with zeros up to its size
		x.iv = append(bytes.Clone(iv.data), make([]byte, size)...)[:size]
	}
	if x.tagBits = 128; iv.tagBits != 0 {
		x.tagBits = iv.tagBits
	}
	return nil
}

// reused reports whether a cipher that encrypted with GCM is being used again without a
// new IV, which those versions refuse.
func (x *Cipher) reused(c *call) bool {
	if !x.modern || !x.spent {
		return false
	}
	why := "Cannot re-use same key and IV for multiple encryptions"
	if x.gcmOfBC() {
		why = "GCM cipher cannot be reused for encryption"
	}
	c.vm.Throw("java/lang/IllegalStateException", why)
	return true
}

// gcmOfBC reports whether BouncyCastle does GCM: conscrypt has neither keys of 24 bytes
// nor IVs that are not of 12.
func (x *Cipher) gcmOfBC() bool { return len(x.key) == 24 || len(x.iv) != 12 }

// checkProvider answers for a provider that is asked for by its name. It returns false
// if there is an exception. BouncyCastle has little more than ciphers left, and the
// provider "Crypto" is gone.
func (c *call) checkProvider(class, alg, provider string) bool {
	if !c.vm.modern() {
		return true
	}
	cipher := class == "javax/crypto/Cipher"
	throw := func(class, message string) bool { c.vm.Throw(class, message); return false }
	switch {
	case provider == "" && cipher:
		return throw("java/lang/IllegalArgumentException", "Missing provider")
	case provider == "":
		return throw("java/lang/IllegalArgumentException", "missing provider")
	case provider == "Crypto" && cipher:
		return throw("java/security/NoSuchProviderException", "No such provider: Crypto")
	case provider == "Crypto":
		return throw("java/security/NoSuchProviderException", "no such provider: Crypto")
	case provider != "BC" || cipher:
		return true
	case strings.HasPrefix(class, "java/security/Key"):
		return throw("java/security/NoSuchAlgorithmException", fmt.Sprintf("The BC provider no longer provides an implementation for %s.%s.  Please see https://android-developers.googleblog.com/2018/03/cryptography-changes-in-android-p.html for more details.", class[len("java/security/"):], alg))
	}
	return throw("java/security/NoSuchAlgorithmException", "no such algorithm: "+alg+" for provider BC")
}

// otherKey is what a Signature says of a key of the other kind.
func (s *Signer) otherKey() string {
	switch {
	case s.digest == "" && s.ec:
		return "Non-EC key used to initialize EC signature."
	case s.digest == "":
		return "unknown key type passed to RSA"
	case s.ec:
		return "Signature initialized as EC (not EC)"
	}
	return "Signature initialized as RSA (not RSA)"
}
