package dvm

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/subtle"
	"encoding/asn1"
	"encoding/binary"
	"errors"
	"hash"
	"math/big"
)

// The arithmetic behind Cipher and Signature. It is not crypto/rsa because that one
// refuses the short keys old applications have, and draws its random numbers in a way
// that does not repeat from run to run (Config.RandSeed).

// RSAKey is the payload of an RSA key, and of a KeySpec made of its numbers. It does
// not change. A private one may lack all but n and d.
type RSAKey struct {
	private            bool
	n, e, d            *big.Int
	p, q, dp, dq, qinv *big.Int
}

// size is that of the modulus in bytes: of a block of ciphertext, or a signature.
func (k *RSAKey) size() int { return (k.n.BitLen() + 7) / 8 }

var errTooLarge = errors.New("DATA_TOO_LARGE_FOR_MODULUS")

// crypt is the operation without any padding.
func (k *RSAKey) crypt(m []byte) ([]byte, error) {
	x := new(big.Int).SetBytes(m)
	if x.Cmp(k.n) >= 0 {
		return nil, errTooLarge
	}
	exp := k.e
	if k.private {
		exp = k.d
	}
	return x.Exp(x, exp, k.n).FillBytes(make([]byte, k.size())), nil
}

var errPadding = errors.New("PKCS_DECODING_ERROR")

// padPKCS1 fills a block of size bytes around m, which has to be at least 11 shorter.
// random is nil for the padding of the private key (type 1), which has none.
func padPKCS1(m []byte, size int, random func([]byte)) []byte {
	out := make([]byte, size)
	pad := out[2 : size-len(m)-1]
	if out[1] = 1; random == nil {
		for i := range pad {
			pad[i] = 0xff
		}
	} else {
		out[1] = 2
		random(pad)
		for i := range pad {
			for pad[i] == 0 {
				random(pad[i : i+1])
			}
		}
	}
	copy(out[size-len(m):], m)
	return out
}

func unpadPKCS1(b []byte, private bool) ([]byte, error) {
	kind := byte(1)
	if private { // what the public key encrypted
		kind = 2
	}
	if len(b) < 11 || b[0] != 0 || b[1] != kind {
		return nil, errPadding
	}
	i := bytes.IndexByte(b[2:], 0)
	if i < 8 || kind == 1 && bytes.Count(b[2:2+i], []byte{0xff}) != i {
		return nil, errPadding
	}
	return b[2+i+1:], nil
}

// xorMGF1 applies to b the mask that MGF1 makes out of seed.
func xorMGF1(b, seed []byte, h hash.Hash) {
	for n := uint32(0); len(b) > 0; n++ {
		h.Reset()
		h.Write(seed)
		h.Write(binary.BigEndian.AppendUint32(nil, n))
		b = b[subtle.XORBytes(b, b, h.Sum(nil)):]
	}
}

func digestOf(h hash.Hash, b []byte) []byte {
	h.Reset()
	h.Write(b)
	return h.Sum(nil)
}

// padOAEP is for a message of at most size-2*h.Size()-2 bytes.
func padOAEP(m []byte, size int, h, mgf hash.Hash, label []byte, random func([]byte)) []byte {
	out := make([]byte, size)
	seed, db := out[1:1+h.Size()], out[1+h.Size():]
	copy(db, digestOf(h, label))
	db[len(db)-len(m)-1] = 1
	copy(db[len(db)-len(m):], m)
	random(seed)
	xorMGF1(db, seed, mgf)
	xorMGF1(seed, db, mgf)
	return out
}

func unpadOAEP(b []byte, h, mgf hash.Hash, label []byte) ([]byte, error) {
	n := h.Size()
	if len(b) < 2*n+2 || b[0] != 0 {
		return nil, errors.New("data wrong")
	}
	b = bytes.Clone(b)
	seed, db := b[1:1+n], b[1+n:]
	xorMGF1(seed, db, mgf)
	xorMGF1(db, seed, mgf)
	rest := bytes.TrimLeft(db[n:], "\x00")
	if !bytes.Equal(db[:n], digestOf(h, label)) {
		return nil, errors.New("data hash wrong")
	}
	if len(rest) == 0 || rest[0] != 1 {
		return nil, errors.New("data start wrong")
	}
	return rest[1:], nil
}

// padPSS makes the block to sign for a digest made with h, or nil if it does not fit.
func padPSS(digest []byte, bits int, h, mgf hash.Hash, salt []byte) []byte {
	size, n := (bits+7)/8, h.Size()
	if size < n+len(salt)+2 {
		return nil
	}
	out := make([]byte, size)
	db := out[:size-n-1]
	copy(out[len(db):], digestOf(h, bytes.Join([][]byte{make([]byte, 8), digest, salt}, nil)))
	out[size-1] = 0xbc
	db[len(db)-len(salt)-1] = 1
	copy(db[len(db)-len(salt):], salt)
	xorMGF1(db, out[len(db):size-1], mgf)
	out[0] &= 0xff >> (8*size - bits)
	return out
}

func verifyPSS(digest, block []byte, bits int, h, mgf hash.Hash, saltLen int) bool {
	size, n := (bits+7)/8, h.Size()
	if len(block) > size { // the modulus is one bit longer than a whole number of bytes
		if block[0] != 0 {
			return false
		}
		block = block[1:]
	}
	if size < n+saltLen+2 || block[size-1] != 0xbc {
		return false
	}
	db, sum := bytes.Clone(block[:size-n-1]), block[size-n-1:size-1]
	if db[0]&^(0xff>>(8*size-bits)) != 0 {
		return false
	}
	xorMGF1(db, sum, mgf)
	db[0] &= 0xff >> (8*size - bits)
	start := len(db) - saltLen - 1
	if db[start] != 1 || bytes.Count(db[:start], []byte{0}) != start {
		return false
	}
	return bytes.Equal(sum, digestOf(h, bytes.Join([][]byte{make([]byte, 8), digest, db[start+1:]}, nil)))
}

// randomBelow draws a number from 1 to n-1.
func randomBelow(n *big.Int, random func([]byte)) *big.Int {
	b := make([]byte, (n.BitLen()+7)/8+8) // the eight more even it out
	random(b)
	x := new(big.Int).SetBytes(b)
	one := big.NewInt(1)
	return x.Add(x.Mod(x, new(big.Int).Sub(n, one)), one)
}

func generateRSA(bits int, e *big.Int, random func([]byte)) *RSAKey {
	one := big.NewInt(1)
	prime := func(bits int) *big.Int {
		b := make([]byte, (bits+7)/8)
		for {
			random(b)
			p := new(big.Int).SetBytes(b)
			p.Rsh(p, uint(len(b)*8-bits))
			p.SetBit(p, bits-1, 1).SetBit(p, bits-2, 1).SetBit(p, 0, 1) // two such have a product of the full length
			if p.ProbablyPrime(20) && new(big.Int).GCD(nil, nil, new(big.Int).Sub(p, one), e).Cmp(one) == 0 {
				return p
			}
		}
	}
	for {
		p, q := prime((bits+1)/2), prime(bits/2)
		if p.Cmp(q) == 0 {
			continue
		}
		if p.Cmp(q) < 0 {
			p, q = q, p
		}
		p1, q1 := new(big.Int).Sub(p, one), new(big.Int).Sub(q, one)
		d := new(big.Int).ModInverse(e, new(big.Int).Mul(p1, q1))
		return &RSAKey{private: true, n: new(big.Int).Mul(p, q), e: e, d: d, p: p, q: q,
			dp: new(big.Int).Mod(d, p1), dq: new(big.Int).Mod(d, q1), qinv: new(big.Int).ModInverse(q, p)}
	}
}

// ECKey is the payload of an elliptic curve key, on one of NIST's curves. d is nil in
// a public one.
type ECKey struct {
	pub *ecdsa.PublicKey
	d   *big.Int
}

func generateEC(curve elliptic.Curve, random func([]byte)) *ECKey {
	d := randomBelow(curve.Params().N, random)
	x, y := curve.ScalarBaseMult(d.Bytes())
	return &ECKey{pub: &ecdsa.PublicKey{Curve: curve, X: x, Y: y}, d: d}
}

func (k *ECKey) sign(digest []byte, random func([]byte)) []byte {
	order := k.pub.Curve.Params().N
	e := new(big.Int).SetBytes(digest)
	if extra := 8*len(digest) - order.BitLen(); extra > 0 {
		e.Rsh(e, uint(extra))
	}
	for {
		nonce := randomBelow(order, random)
		r, _ := k.pub.Curve.ScalarBaseMult(nonce.Bytes())
		r.Mod(r, order)
		s := new(big.Int).Mul(r, k.d)
		s.Mul(s.Add(s, e), nonce.ModInverse(nonce, order)).Mod(s, order)
		if r.Sign() != 0 && s.Sign() != 0 {
			sig, _ := asn1.Marshal(struct{ R, S *big.Int }{r, s})
			return sig
		}
	}
}
