package dvm

import (
	"bytes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/subtle"
	"encoding/binary"
	"math/big"
	"math/bits"
	"slices"
	"strings"
	"sync"
)

// The ciphers that Go's standard library has not, and the modes of operation, which here
// go on from one update to the next.

// ---- Blowfish --------------------------------------------------------------

type blowfish struct {
	p [18]uint32
	s [4][256]uint32
}

// The tables of Blowfish are the digits of pi after the point.
var blowfishStart = sync.OnceValue(func() *blowfish {
	const words = 18 + 4*256
	const size = words*32 + 64
	arctan := func(inverse int64) *big.Int {
		term := new(big.Int).Quo(new(big.Int).Lsh(big.NewInt(1), size), big.NewInt(inverse))
		sum, square := new(big.Int).Set(term), big.NewInt(inverse*inverse)
		for k := int64(3); term.Sign() != 0; k += 2 {
			term.Quo(term, square)
			if t := new(big.Int).Quo(term, big.NewInt(k)); k%4 == 3 {
				sum.Sub(sum, t)
			} else {
				sum.Add(sum, t)
			}
		}
		return sum
	}
	pi := arctan(5)
	pi.Lsh(pi, 4).Sub(pi, new(big.Int).Lsh(arctan(239), 2))
	pi.Sub(pi, new(big.Int).Lsh(big.NewInt(3), size)).Rsh(pi, size-words*32)
	b := pi.FillBytes(make([]byte, words*4))
	next := func() uint32 { v := binary.BigEndian.Uint32(b); b = b[4:]; return v }
	c := &blowfish{}
	for i := range c.p {
		c.p[i] = next()
	}
	for i := range c.s {
		for j := range c.s[i] {
			c.s[i][j] = next()
		}
	}
	return c
})

func newBlowfish(key []byte) *blowfish {
	c := *blowfishStart()
	at := 0
	for i := range c.p {
		var v uint32
		for range 4 {
			v = v<<8 | uint32(key[at])
			at = (at + 1) % len(key)
		}
		c.p[i] ^= v
	}
	var l, r uint32
	for i := 0; i < len(c.p); i += 2 {
		l, r = c.encrypt(l, r)
		c.p[i], c.p[i+1] = l, r
	}
	for i := range c.s {
		for j := 0; j < 256; j += 2 {
			l, r = c.encrypt(l, r)
			c.s[i][j], c.s[i][j+1] = l, r
		}
	}
	return &c
}

func (c *blowfish) f(x uint32) uint32 {
	return (c.s[0][x>>24] + c.s[1][x>>16&0xff] ^ c.s[2][x>>8&0xff]) + c.s[3][x&0xff]
}

func (c *blowfish) encrypt(l, r uint32) (uint32, uint32) {
	for i := range 16 {
		l ^= c.p[i]
		r ^= c.f(l)
		l, r = r, l
	}
	l, r = r, l
	return l ^ c.p[17], r ^ c.p[16]
}

func (c *blowfish) decrypt(l, r uint32) (uint32, uint32) {
	for i := 17; i > 1; i-- {
		l ^= c.p[i]
		r ^= c.f(l)
		l, r = r, l
	}
	l, r = r, l
	return l ^ c.p[0], r ^ c.p[1]
}

func (*blowfish) BlockSize() int { return 8 }
func (c *blowfish) Encrypt(dst, src []byte) {
	l, r := c.encrypt(binary.BigEndian.Uint32(src), binary.BigEndian.Uint32(src[4:]))
	binary.BigEndian.PutUint32(dst, l)
	binary.BigEndian.PutUint32(dst[4:], r)
}
func (c *blowfish) Decrypt(dst, src []byte) {
	l, r := c.decrypt(binary.BigEndian.Uint32(src), binary.BigEndian.Uint32(src[4:]))
	binary.BigEndian.PutUint32(dst, l)
	binary.BigEndian.PutUint32(dst[4:], r)
}

// ---- RC2 (RFC 2268) --------------------------------------------------------

const rc2Pi = "\xd9\x78\xf9\xc4\x19\xdd\xb5\xed\x28\xe9\xfd\x79\x4a\xa0\xd8\x9d\xc6\x7e\x37\x83\x2b\x76\x53\x8e\x62\x4c\x64\x88\x44\x8b\xfb\xa2" +
	"\x17\x9a\x59\xf5\x87\xb3\x4f\x13\x61\x45\x6d\x8d\x09\x81\x7d\x32\xbd\x8f\x40\xeb\x86\xb7\x7b\x0b\xf0\x95\x21\x22\x5c\x6b\x4e\x82" +
	"\x54\xd6\x65\x93\xce\x60\xb2\x1c\x73\x56\xc0\x14\xa7\x8c\xf1\xdc\x12\x75\xca\x1f\x3b\xbe\xe4\xd1\x42\x3d\xd4\x30\xa3\x3c\xb6\x26" +
	"\x6f\xbf\x0e\xda\x46\x69\x07\x57\x27\xf2\x1d\x9b\xbc\x94\x43\x03\xf8\x11\xc7\xf6\x90\xef\x3e\xe7\x06\xc3\xd5\x2f\xc8\x66\x1e\xd7" +
	"\x08\xe8\xea\xde\x80\x52\xee\xf7\x84\xaa\x72\xac\x35\x4d\x6a\x2a\x96\x1a\xd2\x71\x5a\x15\x49\x74\x4b\x9f\xd0\x5e\x04\x18\xa4\xec" +
	"\xc2\xe0\x41\x6e\x0f\x51\xcb\xcc\x24\x91\xaf\x50\xa1\xf4\x70\x39\x99\x7c\x3a\x85\x23\xb8\xb4\x7a\xfc\x02\x36\x5b\x25\x55\x97\x31" +
	"\x2d\x5d\xfa\x98\xe3\x8a\x92\xae\x05\xdf\x29\x10\x67\x6c\xba\xc9\xd3\x00\xe6\xcf\xe1\x9e\xa8\x2c\x63\x16\x01\x3f\x58\xe2\x89\xa9" +
	"\x0d\x38\x34\x1b\xab\x33\xff\xb0\xbb\x48\x0c\x5f\xb9\xb1\xcd\x2e\xc5\xf3\xdb\x47\xe5\xa5\x9c\x77\x0a\xa6\x20\x68\xfe\x7f\xc1\xad"

type rc2 [64]uint16

func newRC2(key []byte, effective int) *rc2 {
	var l [128]byte
	n := copy(l[:], key)
	for i := n; i < 128; i++ {
		l[i] = rc2Pi[l[i-1]+l[i-n]]
	}
	t8 := (effective + 7) / 8
	l[128-t8] = rc2Pi[l[128-t8]&(0xff>>(8*t8-effective))]
	for i := 127 - t8; i >= 0; i-- {
		l[i] = rc2Pi[l[i+1]^l[i+t8]]
	}
	var k rc2
	for i := range k {
		k[i] = binary.LittleEndian.Uint16(l[2*i:])
	}
	return &k
}

func (*rc2) BlockSize() int { return 8 }

var rc2Shift = [4]int{1, 2, 3, 5}

func (k *rc2) Encrypt(dst, src []byte) {
	var r [4]uint16
	for i := range r {
		r[i] = binary.LittleEndian.Uint16(src[2*i:])
	}
	for round := range 16 {
		for i := range r {
			r[i] = bits.RotateLeft16(r[i]+k[4*round+i]+r[(i+3)&3]&r[(i+2)&3]+^r[(i+3)&3]&r[(i+1)&3], rc2Shift[i])
		}
		if round == 4 || round == 10 {
			for i := range r {
				r[i] += k[r[(i+3)&3]&63]
			}
		}
	}
	for i := range r {
		binary.LittleEndian.PutUint16(dst[2*i:], r[i])
	}
}

func (k *rc2) Decrypt(dst, src []byte) {
	var r [4]uint16
	for i := range r {
		r[i] = binary.LittleEndian.Uint16(src[2*i:])
	}
	for round := 15; round >= 0; round-- {
		if round == 4 || round == 10 {
			for i := 3; i >= 0; i-- {
				r[i] -= k[r[(i+3)&3]&63]
			}
		}
		for i := 3; i >= 0; i-- {
			r[i] = bits.RotateLeft16(r[i], -rc2Shift[i]) - k[4*round+i] - r[(i+3)&3]&r[(i+2)&3] - ^r[(i+3)&3]&r[(i+1)&3]
		}
	}
	for i := range r {
		binary.LittleEndian.PutUint16(dst[2*i:], r[i])
	}
}

// ---- ChaCha20 and Poly1305 (RFC 8439) --------------------------------------

func chachaBlock(key, nonce []byte, counter uint32) []byte {
	var s [16]uint32
	copy(s[:], []uint32{0x61707865, 0x3320646e, 0x79622d32, 0x6b206574})
	for i := range 8 {
		s[4+i] = binary.LittleEndian.Uint32(key[4*i:])
	}
	s[12] = counter
	for i := range 3 {
		s[13+i] = binary.LittleEndian.Uint32(nonce[4*i:])
	}
	w := s
	quarter := func(a, b, c, d int) {
		w[a] += w[b]
		w[d] = bits.RotateLeft32(w[d]^w[a], 16)
		w[c] += w[d]
		w[b] = bits.RotateLeft32(w[b]^w[c], 12)
		w[a] += w[b]
		w[d] = bits.RotateLeft32(w[d]^w[a], 8)
		w[c] += w[d]
		w[b] = bits.RotateLeft32(w[b]^w[c], 7)
	}
	for range 10 {
		quarter(0, 4, 8, 12)
		quarter(1, 5, 9, 13)
		quarter(2, 6, 10, 14)
		quarter(3, 7, 11, 15)
		quarter(0, 5, 10, 15)
		quarter(1, 6, 11, 12)
		quarter(2, 7, 8, 13)
		quarter(3, 4, 9, 14)
	}
	out := make([]byte, 64)
	for i := range w {
		binary.LittleEndian.PutUint32(out[4*i:], w[i]+s[i])
	}
	return out
}

func chacha(key, nonce []byte, counter uint32, in []byte) []byte {
	out := make([]byte, len(in))
	for i := 0; i < len(in); i += 64 {
		subtle.XORBytes(out[i:], in[i:], chachaBlock(key, nonce, counter)[:min(64, len(in)-i)])
		counter++
	}
	return out
}

func poly1305(key, msg []byte) []byte {
	le := func(b []byte) *big.Int { b = slices.Clone(b); slices.Reverse(b); return new(big.Int).SetBytes(b) }
	mask, _ := new(big.Int).SetString("0ffffffc0ffffffc0ffffffc0fffffff", 16)
	r, s := le(key[:16]), le(key[16:32])
	r.And(r, mask)
	p := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 130), big.NewInt(5))
	acc := new(big.Int)
	for len(msg) > 0 {
		n := min(16, len(msg))
		acc.Add(acc, le(append(slices.Clone(msg[:n]), 1)))
		acc.Mod(acc.Mul(acc, r), p)
		msg = msg[n:]
	}
	acc.Add(acc, s)
	acc.And(acc, new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 128), big.NewInt(1)))
	out := acc.FillBytes(make([]byte, 16))
	slices.Reverse(out)
	return out
}

func chachaTag(key, nonce, aad, data []byte) []byte {
	pad := func(b []byte) []byte { return append(slices.Clone(b), make([]byte, (16-len(b)%16)%16)...) }
	m := append(pad(aad), pad(data)...)
	m = binary.LittleEndian.AppendUint64(m, uint64(len(aad)))
	m = binary.LittleEndian.AppendUint64(m, uint64(len(data)))
	return poly1305(chachaBlock(key, nonce, 0)[:32], m)
}

// ---- key wrapping (RFC 3394) -----------------------------------------------

func wrapKey(b cipher.Block, in []byte) []byte {
	n := len(in) / 8
	a := bytes.Repeat([]byte{0xa6}, 8)
	r := slices.Clone(in)
	block := make([]byte, 16)
	for j := range 6 {
		for i := range n {
			copy(block, a)
			copy(block[8:], r[8*i:8*i+8])
			b.Encrypt(block, block)
			binary.BigEndian.PutUint64(a, binary.BigEndian.Uint64(block)^uint64(n*j+i+1))
			copy(r[8*i:], block[8:])
		}
	}
	return append(a, r...)
}

func unwrapKey(b cipher.Block, in []byte) ([]byte, bool) {
	n := len(in)/8 - 1
	a, r := slices.Clone(in[:8]), slices.Clone(in[8:])
	block := make([]byte, 16)
	for j := 5; j >= 0; j-- {
		for i := n - 1; i >= 0; i-- {
			binary.BigEndian.PutUint64(block, binary.BigEndian.Uint64(a)^uint64(n*j+i+1))
			copy(block[8:], r[8*i:8*i+8])
			b.Decrypt(block, block)
			copy(a, block)
			copy(r[8*i:], block[8:])
		}
	}
	return r, bytes.Equal(a, bytes.Repeat([]byte{0xa6}, 8))
}

// ---- modes that go on ------------------------------------------------------

// chain is where a mode of operation is between two updates.
type chain struct {
	reg []byte // the last block of ciphertext, or the counter
	ks  []byte // the block that is being mixed in
	at  int    // used of it
	pos int    // of a stream cipher, bytes so far
}

func (h chain) clone() chain {
	h.reg, h.ks = bytes.Clone(h.reg), bytes.Clone(h.ks)
	return h
}

// streams reports whether each byte in gives one out.
func (x *Cipher) streams() bool {
	switch x.mode {
	case "CTR", "STREAM":
		return true
	case "CFB", "CFB8", "OFB":
		return x.pad == "NOPADDING"
	}
	return false
}

// run takes in through the cipher from where it is. For the modes of blocks it is whole
// ones.
func (x *Cipher) run(in []byte) []byte {
	h := &x.chain
	out := make([]byte, len(in))
	if x.mode == "STREAM" {
		if x.alg == "CHACHA20" {
			skip := h.pos % 64
			copy(out, chacha(x.key, x.iv, x.counter+uint32(h.pos/64), append(make([]byte, skip), in...))[skip:])
		} else {
			all := make([]byte, h.pos+len(in)) // RC4 has no other way to get there
			copy(all[h.pos:], in)
			rc4(x.key, all)
			copy(out, all[h.pos:])
		}
		h.pos += len(in)
		return out
	}
	b, err := x.block()
	if err != nil {
		return nil
	}
	size := b.BlockSize()
	if h.reg == nil {
		h.reg, h.ks = bytes.Clone(x.iv), make([]byte, size)
	}
	switch x.mode {
	case "ECB":
		for i := 0; i < len(in); i += size {
			if x.encrypt {
				b.Encrypt(out[i:], in[i:])
			} else {
				b.Decrypt(out[i:], in[i:])
			}
		}
	case "CBC":
		if len(in) == 0 {
			break
		}
		if x.encrypt {
			cipher.NewCBCEncrypter(b, h.reg).CryptBlocks(out, in)
			copy(h.reg, out[len(out)-size:])
		} else {
			cipher.NewCBCDecrypter(b, h.reg).CryptBlocks(out, in)
			copy(h.reg, in[len(in)-size:])
		}
	case "CFB8":
		for i, v := range in {
			b.Encrypt(h.ks, h.reg)
			out[i] = v ^ h.ks[0]
			if x.encrypt {
				v = out[i]
			}
			h.reg = append(h.reg[1:], v)
		}
	default:
		i := 0
		if x.mode == "CTR" && h.at == 0 && len(in) >= size { // the whole ones at once
			i = len(in) / size * size
			cipher.NewCTR(b, h.reg).XORKeyStream(out[:i], in[:i])
			addCounter(h.reg, i/size)
		}
		for ; i < len(in); i++ {
			if h.at == 0 {
				b.Encrypt(h.ks, h.reg)
				if x.mode == "OFB" {
					copy(h.reg, h.ks)
				} else if x.mode == "CTR" {
					addCounter(h.reg, 1)
				}
			}
			out[i] = in[i] ^ h.ks[h.at]
			if x.mode == "CFB" {
				if h.reg[h.at] = out[i]; !x.encrypt {
					h.reg[h.at] = in[i]
				}
			}
			h.at = (h.at + 1) % size
		}
	}
	return out
}

func addCounter(b []byte, n int) {
	for i := len(b) - 1; i >= 0 && n > 0; i-- {
		n += int(b[i])
		b[i] = byte(n)
		n >>= 8
	}
}

func rc4(key, data []byte) {
	var s [256]byte
	for i := range s {
		s[i] = byte(i)
	}
	j := byte(0)
	for i := range s {
		j += s[i] + key[i%len(key)]
		s[i], s[j] = s[j], s[i]
	}
	i, j := byte(0), byte(0)
	for k := range data {
		i++
		j += s[i]
		s[i], s[j] = s[j], s[i]
		data[k] ^= s[s[i]+s[j]]
	}
}

// more is how many of the n bytes that wait can go through now.
func (x *Cipher) more(n int) int {
	switch {
	case x.streams():
		return n
	case x.aead() || x.mode == "WRAP":
		return 0
	}
	b, err := x.block()
	if err != nil {
		return 0
	}
	size := b.BlockSize()
	if x.pad != "NOPADDING" && (!x.encrypt || !x.openSSL()) {
		n-- // the last one waits: it may have the padding, or need it
	}
	if x.pad == "CTS" {
		n -= size
	}
	return max(n, 0) / size * size
}

func (x *Cipher) aead() bool { return x.mode == "GCM" || x.mode == "POLY1305" || x.mode == "CCM" }

// openSSL reports whether conscrypt does a cipher, and not BouncyCastle.
func (x *Cipher) openSSL() bool {
	if x.modern {
		return !x.symmetricBC()
	}
	return (x.alg == "AES" || x.alg == "DESEDE") && (x.mode == "CBC" || x.mode == "ECB" || x.mode == "CTR" || x.mode == "CFB" || x.mode == "OFB") && strings.Contains(x.name, "/") && x.pad != "ISO10126PADDING" || x.alg == "ARC4"
}

// update is Cipher.update: what comes out for in, now.
func (x *Cipher) update(in []byte) []byte {
	x.data = append(x.data, in...)
	if x.mode == "GCM" && !x.openSSL() { // as many whole blocks as there are, with the tag still to come
		n := len(x.data)
		if !x.encrypt {
			n -= x.tagBits / 8
		}
		n = max(n, 0) / 16 * 16
		if n <= x.given {
			return nil
		}
		b, err := x.block()
		if err != nil {
			return nil
		}
		g, err := cipher.NewGCMWithNonceSize(b, len(x.iv))
		if err != nil {
			return nil
		}
		out := g.Seal(nil, x.iv, x.data[:n], nil)[x.given:n]
		x.given = n
		return out
	}
	n := x.more(len(x.data))
	out := x.run(x.data[:n])
	x.data = x.data[n:]
	return out
}

// ---- PBE -------------------------------------------------------------------

// pbeScheme is one of the names that begin with PBE.
type pbeScheme struct {
	digest string
	alg    string // of the cipher
	mode   string
	key    int  // bytes of the key
	pkcs12 bool // how the key is made: PKCS #12, or PKCS #5
	hmac   bool // with PBKDF2
}

var pbeSchemes = map[string]pbeScheme{
	"PBEWITHMD5ANDDES": {"MD5", "DES", "CBC", 8, false, false}, "PBEWITHSHA1ANDDES": {"SHA1", "DES", "CBC", 8, false, false},
	"PBEWITHMD5ANDRC2": {"MD5", "RC2", "CBC", 8, false, false}, "PBEWITHSHA1ANDRC2": {"SHA1", "RC2", "CBC", 8, false, false},
	"PBEWITHSHA1ANDDESEDE": {"SHA1", "DESEDE", "CBC", 24, true, false}, "PBEWITHSHAAND3-KEYTRIPLEDES-CBC": {"SHA1", "DESEDE", "CBC", 24, true, false},
	"PBEWITHSHAAND2-KEYTRIPLEDES-CBC": {"SHA1", "DESEDE", "CBC", 16, true, false},
	"PBEWITHSHA1ANDRC2_40":            {"SHA1", "RC2", "CBC", 5, true, false}, "PBEWITHSHAAND40BITRC2-CBC": {"SHA1", "RC2", "CBC", 5, true, false},
	"PBEWITHSHA1ANDRC2_128": {"SHA1", "RC2", "CBC", 16, true, false}, "PBEWITHSHAAND128BITRC2-CBC": {"SHA1", "RC2", "CBC", 16, true, false},
	"PBEWITHSHA1ANDRC4_40": {"SHA1", "ARC4", "STREAM", 5, true, false}, "PBEWITHSHAAND40BITRC4": {"SHA1", "ARC4", "STREAM", 5, true, false},
	"PBEWITHSHA1ANDRC4_128": {"SHA1", "ARC4", "STREAM", 16, true, false}, "PBEWITHSHAAND128BITRC4": {"SHA1", "ARC4", "STREAM", 16, true, false},
	"PBEWITHSHAAND128BITAES-CBC-BC": {"SHA1", "AES", "CBC", 16, true, false}, "PBEWITHSHAAND192BITAES-CBC-BC": {"SHA1", "AES", "CBC", 24, true, false},
	"PBEWITHSHAAND256BITAES-CBC-BC": {"SHA1", "AES", "CBC", 32, true, false}, "PBEWITHSHA256AND128BITAES-CBC-BC": {"SHA256", "AES", "CBC", 16, true, false},
	"PBEWITHSHA256AND192BITAES-CBC-BC": {"SHA256", "AES", "CBC", 24, true, false}, "PBEWITHSHA256AND256BITAES-CBC-BC": {"SHA256", "AES", "CBC", 32, true, false},
	"PBEWITHSHAANDTWOFISH-CBC": {}, // there is one, which this library has not
}

func init() {
	for _, d := range []string{"SHA1", "SHA224", "SHA256", "SHA384", "SHA512"} {
		pbeSchemes["PBEWITHHMAC"+d+"ANDAES_128"] = pbeScheme{d, "AES", "CBC", 16, false, true}
		pbeSchemes["PBEWITHHMAC"+d+"ANDAES_256"] = pbeScheme{d, "AES", "CBC", 32, false, true}
	}
}

func pbkdf2(digest string, password, salt []byte, count, size int) []byte {
	var out []byte
	for block := uint32(1); len(out) < size; block++ {
		mac := hmac.New(newHash(digest), password)
		mac.Write(binary.BigEndian.AppendUint32(bytes.Clone(salt), block))
		u := mac.Sum(nil)
		t := bytes.Clone(u)
		for range count - 1 {
			mac.Reset()
			mac.Write(u)
			u = mac.Sum(u[:0])
			subtle.XORBytes(t, t, u)
		}
		out = append(out, t...)
	}
	return out[:size]
}

// pkcs12Key is the derivation of PKCS #12, appendix B.
func pkcs12Key(digest string, id byte, password string, salt []byte, count, size int) []byte {
	h := newHash(digest)
	u, v := h().Size(), h().BlockSize()
	var pass []byte
	for _, x := range append(units(password), 0) {
		pass = append(pass, byte(x>>8), byte(x))
	}
	fill := func(b []byte) []byte {
		if len(b) == 0 {
			return nil
		}
		n := (len(b) + v - 1) / v * v
		return bytes.Repeat(b, n/len(b)+1)[:n]
	}
	d := bytes.Repeat([]byte{id}, v)
	in := append(fill(salt), fill(pass)...)
	var out []byte
	for len(out) < size {
		a := digestOf(h(), append(bytes.Clone(d), in...))
		for range count - 1 {
			a = digestOf(h(), a)
		}
		out = append(out, a...)
		b := new(big.Int).SetBytes(bytes.Repeat(a, v/u+1)[:v])
		b.Add(b, big.NewInt(1))
		mod := new(big.Int).Lsh(big.NewInt(1), uint(8*v))
		for i := 0; i < len(in); i += v {
			x := new(big.Int).SetBytes(in[i : i+v])
			x.Mod(x.Add(x, b), mod).FillBytes(in[i : i+v])
		}
	}
	return out[:size]
}

// pbeStart makes the key and the IV of a password.
func (x *Cipher) pbeStart(password string, salt []byte, count int, iv []byte) {
	s := x.pbe
	b, _ := (&Cipher{alg: s.alg, key: make([]byte, max(s.key, 16))}).blockOrNil()
	size := 0
	if b != nil {
		size = b.BlockSize()
	}
	switch {
	case s.hmac:
		pass, _ := encodeCharset("UTF-8", password)
		x.key, x.iv = pbkdf2(s.digest, pass, salt, count, s.key), iv
	case s.pkcs12:
		x.key = pkcs12Key(s.digest, 1, password, salt, count, s.key)
		if x.iv = pkcs12Key(s.digest, 2, password, salt, count, size); s.key == 16 && s.alg == "DESEDE" {
			x.key = append(x.key, x.key[:8]...)
		}
	default:
		pass := make([]byte, 0, len(password))
		for _, u := range units(password) {
			pass = append(pass, byte(u)&0x7f)
		}
		d := append(pass, salt...)
		for range count {
			d = digestOf(newHash(s.digest)(), d)
		}
		x.key, x.iv = d[:8], d[8:16]
	}
}

func (x *Cipher) blockOrNil() (cipher.Block, error) {
	if x.alg == "ARC4" || x.alg == "CHACHA20" {
		return nil, nil
	}
	if x.alg == "DES" {
		x.key = x.key[:8]
	} else if x.alg == "DESEDE" {
		x.key = make([]byte, 24)
	}
	return x.block()
}
