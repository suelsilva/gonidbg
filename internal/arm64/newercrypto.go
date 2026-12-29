package arm64

import "math/bits"

// SHA-512, SHA-3, SM3 and SM4.

func decodeNewerCrypto(in *inst, raw uint32) Features {
	if raw>>24 != 0xce {
		return 0
	}
	in.rd, in.rn, in.rm, in.ra = uint8(raw&31), uint8(raw>>5&31), uint8(raw>>16&31), uint8(raw>>10&31)
	in.sh = uint8(raw >> 12 & 3) // the index of SM3TT1A and its kin
	switch raw & 0xffe08000 {
	case 0xce000000:
		in.fn = opEor3
		return HasSHA3
	case 0xce200000:
		in.fn = opBcax
		return HasSHA3
	case 0xce400000:
		in.fn = opSm3ss1
		return HasSM3
	}
	if raw&0xffe00000 == 0xce800000 {
		in.amt = uint8(raw >> 10 & 63)
		in.fn = opXar
		return HasSHA3
	}
	if raw&0xffe0c000 == 0xce408000 {
		in.fn = opSm3tt
		in.imm = uint64(raw >> 10 & 3)
		return HasSM3
	}
	switch raw & 0xffe0fc00 {
	case 0xce608000:
		in.fn = opSha512h
		return HasSHA512
	case 0xce608400:
		in.fn = opSha512h2
		return HasSHA512
	case 0xce608800:
		in.fn = opSha512su1
		return HasSHA512
	case 0xce608c00:
		in.fn = opRax1
		return HasSHA3
	case 0xce60c000:
		in.fn = opSm3partw1
		return HasSM3
	case 0xce60c400:
		in.fn = opSm3partw2
		return HasSM3
	case 0xce60c800:
		in.fn = opSm4ekey
		return HasSM4
	}
	switch raw & 0xfffffc00 {
	case 0xcec08000:
		in.fn = opSha512su0
		return HasSHA512
	case 0xcec08400:
		in.fn = opSm4e
		return HasSM4
	}
	return 0
}

// ---- SHA-3 -----------------------------------------------------------------

func opEor3(c *CPU, i *inst) {
	n, m, a := c.V[i.rn], c.V[i.rm], c.V[i.ra]
	c.V[i.rd] = Vec{n[0] ^ m[0] ^ a[0], n[1] ^ m[1] ^ a[1]}
	c.PC += 4
}

func opBcax(c *CPU, i *inst) {
	n, m, a := c.V[i.rn], c.V[i.rm], c.V[i.ra]
	c.V[i.rd] = Vec{n[0] ^ m[0]&^a[0], n[1] ^ m[1]&^a[1]}
	c.PC += 4
}

func opRax1(c *CPU, i *inst) {
	n, m := c.V[i.rn], c.V[i.rm]
	c.V[i.rd] = Vec{n[0] ^ bits.RotateLeft64(m[0], 1), n[1] ^ bits.RotateLeft64(m[1], 1)}
	c.PC += 4
}

func opXar(c *CPU, i *inst) {
	n, m := c.V[i.rn], c.V[i.rm]
	c.V[i.rd] = Vec{bits.RotateLeft64(n[0]^m[0], -int(i.amt)), bits.RotateLeft64(n[1]^m[1], -int(i.amt))}
	c.PC += 4
}

// ---- SHA-512 ---------------------------------------------------------------

func ror64(v uint64, a, b, c int) uint64 {
	return bits.RotateLeft64(v, -a) ^ bits.RotateLeft64(v, -b) ^ bits.RotateLeft64(v, -c)
}

func opSha512h(c *CPU, i *inst) {
	x, y, w := c.V[i.rn], c.V[i.rm], c.V[i.rd]
	hi := y[1]&x[0] ^ ^y[1]&x[1]
	hi += ror64(y[1], 14, 18, 41) + w[1]
	t := hi + y[0]
	lo := t&y[1] ^ ^t&x[0]
	c.V[i.rd] = Vec{lo + ror64(t, 14, 18, 41) + w[0], hi}
	c.PC += 4
}

func opSha512h2(c *CPU, i *inst) {
	x, y, w := c.V[i.rn][0], c.V[i.rm], c.V[i.rd]
	hi := x&y[1] ^ x&y[0] ^ y[1]&y[0]
	hi += ror64(y[0], 28, 34, 39) + w[1]
	lo := hi&y[0] ^ hi&y[1] ^ y[1]&y[0]
	c.V[i.rd] = Vec{lo + ror64(hi, 28, 34, 39) + w[0], hi}
	c.PC += 4
}

func opSha512su0(c *CPU, i *inst) {
	x, w := c.V[i.rn], c.V[i.rd]
	sig := func(v uint64) uint64 { return bits.RotateLeft64(v, -1) ^ bits.RotateLeft64(v, -8) ^ v>>7 }
	c.V[i.rd] = Vec{w[0] + sig(w[1]), w[1] + sig(x[0])}
	c.PC += 4
}

func opSha512su1(c *CPU, i *inst) {
	x, y, w := c.V[i.rn], c.V[i.rm], c.V[i.rd]
	sig := func(v uint64) uint64 { return bits.RotateLeft64(v, -19) ^ bits.RotateLeft64(v, -61) ^ v>>6 }
	c.V[i.rd] = Vec{w[0] + sig(x[0]) + y[0], w[1] + sig(x[1]) + y[1]}
	c.PC += 4
}

// ---- SM3 -------------------------------------------------------------------

func opSm3ss1(c *CPU, i *inst) {
	n, m, a := vecWords(c.V[i.rn]), vecWords(c.V[i.rm]), vecWords(c.V[i.ra])
	c.V[i.rd] = wordsVec([4]uint32{3: bits.RotateLeft32(bits.RotateLeft32(n[3], 12)+m[3]+a[3], 7)})
	c.PC += 4
}

func opSm3tt(c *CPU, i *inst) {
	d, n, w := vecWords(c.V[i.rd]), vecWords(c.V[i.rn]), vecWords(c.V[i.rm])[i.sh]
	var t uint32
	switch i.imm {
	case 0, 2: // SM3TT1A, SM3TT2A
		t = d[1] ^ d[3] ^ d[2]
	case 1: // SM3TT1B
		t = d[3]&d[1] | d[3]&d[2] | d[1]&d[2]
	default: // SM3TT2B
		t = d[3]&d[2] | ^d[3]&d[1]
	}
	t += d[0] + w
	if i.imm < 2 {
		t += n[3] ^ bits.RotateLeft32(d[3], 12)
		c.V[i.rd] = wordsVec([4]uint32{d[1], bits.RotateLeft32(d[2], 9), d[3], t})
	} else {
		t += n[3]
		t ^= bits.RotateLeft32(t, 9) ^ bits.RotateLeft32(t, 17)
		c.V[i.rd] = wordsVec([4]uint32{d[1], bits.RotateLeft32(d[2], 19), d[3], t})
	}
	c.PC += 4
}

func sm3P1(v uint32) uint32 { return v ^ bits.RotateLeft32(v, 15) ^ bits.RotateLeft32(v, 23) }

func opSm3partw1(c *CPU, i *inst) {
	d, n, m := vecWords(c.V[i.rd]), vecWords(c.V[i.rn]), vecWords(c.V[i.rm])
	var out [4]uint32
	for k := range 4 {
		next := out[0]
		if k < 3 {
			next = m[k+1]
		}
		out[k] = sm3P1(d[k] ^ n[k] ^ bits.RotateLeft32(next, 15))
	}
	c.V[i.rd] = wordsVec(out)
	c.PC += 4
}

func opSm3partw2(c *CPU, i *inst) {
	d, n, m := vecWords(c.V[i.rd]), vecWords(c.V[i.rn]), vecWords(c.V[i.rm])
	var t [4]uint32
	for k := range 4 {
		t[k] = n[k] ^ bits.RotateLeft32(m[k], 7)
		d[k] ^= t[k]
	}
	d[3] ^= sm3P1(bits.RotateLeft32(t[0], 15))
	c.V[i.rd] = wordsVec(d)
	c.PC += 4
}

// ---- SM4 -------------------------------------------------------------------

var sm4SBox = [256]byte{
	0xd6, 0x90, 0xe9, 0xfe, 0xcc, 0xe1, 0x3d, 0xb7, 0x16, 0xb6, 0x14, 0xc2, 0x28, 0xfb, 0x2c, 0x05,
	0x2b, 0x67, 0x9a, 0x76, 0x2a, 0xbe, 0x04, 0xc3, 0xaa, 0x44, 0x13, 0x26, 0x49, 0x86, 0x06, 0x99,
	0x9c, 0x42, 0x50, 0xf4, 0x91, 0xef, 0x98, 0x7a, 0x33, 0x54, 0x0b, 0x43, 0xed, 0xcf, 0xac, 0x62,
	0xe4, 0xb3, 0x1c, 0xa9, 0xc9, 0x08, 0xe8, 0x95, 0x80, 0xdf, 0x94, 0xfa, 0x75, 0x8f, 0x3f, 0xa6,
	0x47, 0x07, 0xa7, 0xfc, 0xf3, 0x73, 0x17, 0xba, 0x83, 0x59, 0x3c, 0x19, 0xe6, 0x85, 0x4f, 0xa8,
	0x68, 0x6b, 0x81, 0xb2, 0x71, 0x64, 0xda, 0x8b, 0xf8, 0xeb, 0x0f, 0x4b, 0x70, 0x56, 0x9d, 0x35,
	0x1e, 0x24, 0x0e, 0x5e, 0x63, 0x58, 0xd1, 0xa2, 0x25, 0x22, 0x7c, 0x3b, 0x01, 0x21, 0x78, 0x87,
	0xd4, 0x00, 0x46, 0x57, 0x9f, 0xd3, 0x27, 0x52, 0x4c, 0x36, 0x02, 0xe7, 0xa0, 0xc4, 0xc8, 0x9e,
	0xea, 0xbf, 0x8a, 0xd2, 0x40, 0xc7, 0x38, 0xb5, 0xa3, 0xf7, 0xf2, 0xce, 0xf9, 0x61, 0x15, 0xa1,
	0xe0, 0xae, 0x5d, 0xa4, 0x9b, 0x34, 0x1a, 0x55, 0xad, 0x93, 0x32, 0x30, 0xf5, 0x8c, 0xb1, 0xe3,
	0x1d, 0xf6, 0xe2, 0x2e, 0x82, 0x66, 0xca, 0x60, 0xc0, 0x29, 0x23, 0xab, 0x0d, 0x53, 0x4e, 0x6f,
	0xd5, 0xdb, 0x37, 0x45, 0xde, 0xfd, 0x8e, 0x2f, 0x03, 0xff, 0x6a, 0x72, 0x6d, 0x6c, 0x5b, 0x51,
	0x8d, 0x1b, 0xaf, 0x92, 0xbb, 0xdd, 0xbc, 0x7f, 0x11, 0xd9, 0x5c, 0x41, 0x1f, 0x10, 0x5a, 0xd8,
	0x0a, 0xc1, 0x31, 0x88, 0xa5, 0xcd, 0x7b, 0xbd, 0x2d, 0x74, 0xd0, 0x12, 0xb8, 0xe5, 0xb4, 0xb0,
	0x89, 0x69, 0x97, 0x4a, 0x0c, 0x96, 0x77, 0x7e, 0x65, 0xb9, 0xf1, 0x09, 0xc5, 0x6e, 0xc6, 0x84,
	0x18, 0xf0, 0x7d, 0xec, 0x3a, 0xdc, 0x4d, 0x20, 0x79, 0xee, 0x5f, 0x3e, 0xd7, 0xcb, 0x39, 0x48,
}

func sm4Sub(v uint32) uint32 {
	return uint32(sm4SBox[v>>24])<<24 | uint32(sm4SBox[v>>16&255])<<16 | uint32(sm4SBox[v>>8&255])<<8 | uint32(sm4SBox[v&255])
}

func opSm4e(c *CPU, i *inst) {
	s, keys := vecWords(c.V[i.rd]), vecWords(c.V[i.rn])
	for _, k := range keys {
		t := sm4Sub(s[3] ^ s[2] ^ s[1] ^ k)
		t ^= bits.RotateLeft32(t, 2) ^ bits.RotateLeft32(t, 10) ^ bits.RotateLeft32(t, 18) ^ bits.RotateLeft32(t, 24)
		s = [4]uint32{s[1], s[2], s[3], s[0] ^ t}
	}
	c.V[i.rd] = wordsVec(s)
	c.PC += 4
}

func opSm4ekey(c *CPU, i *inst) {
	s, consts := vecWords(c.V[i.rn]), vecWords(c.V[i.rm])
	for _, k := range consts {
		t := sm4Sub(s[3] ^ s[2] ^ s[1] ^ k)
		t ^= bits.RotateLeft32(t, 13) ^ bits.RotateLeft32(t, 23)
		s = [4]uint32{s[1], s[2], s[3], s[0] ^ t}
	}
	c.V[i.rd] = wordsVec(s)
	c.PC += 4
}
