package arm64

import (
	"fmt"
	"strings"
)

// newerNames are the instructions of newer.go and its kin that a pattern tells apart,
// in the order they are to be tried. In the text, these stand for what the encoding has:
//
//	Xd Xn Wd Wn   general registers; Xs and Xo, a modifier in the place of m or of d
//	%d %n %m %a   numbers of vector registers
//	.B .H .S .D   how a vector is divided, by Q; .E by the size of bits 22 and 23
//	.F            the same by bit 22 alone, singles or doubles
//	.h            two or four halves, as many as there are singles
//	e%d           a scalar of that size
//	%i %c %4 %8   what there is for a lane of m, by kind of index; %2 %6 %r %f, numbers
var newerNames = []struct {
	mask, value uint32
	text        string
}{
	{0xfffffc00, 0x1e7e0000, "fjcvtzs Wd, d%n"},
	{0xfffffc00, 0x1e634000, "bfcvt h%d, s%n"},
	{0xfffffc00, 0x1e284000, "frint32z s%d, s%n"},
	{0xfffffc00, 0x1e28c000, "frint32x s%d, s%n"},
	{0xfffffc00, 0x1e294000, "frint64z s%d, s%n"},
	{0xfffffc00, 0x1e29c000, "frint64x s%d, s%n"},
	{0xfffffc00, 0x1e684000, "frint32z d%d, d%n"},
	{0xfffffc00, 0x1e68c000, "frint32x d%d, d%n"},
	{0xfffffc00, 0x1e694000, "frint64z d%d, d%n"},
	{0xfffffc00, 0x1e69c000, "frint64x d%d, d%n"},
	{0xbfbffc00, 0x0e21e800, "frint32z v%d.F, v%n.F"},
	{0xbfbffc00, 0x2e21e800, "frint32x v%d.F, v%n.F"},
	{0xbfbffc00, 0x0e21f800, "frint64z v%d.F, v%n.F"},
	{0xbfbffc00, 0x2e21f800, "frint64x v%d.F, v%n.F"},
	{0xfffffc00, 0x0ea16800, "bfcvtn v%d.4h, v%n.4s"},
	{0xfffffc00, 0x4ea16800, "bfcvtn2 v%d.8h, v%n.4s"},

	{0xffe08000, 0xce000000, "eor3 v%d.16b, v%n.16b, v%m.16b, v%a.16b"},
	{0xffe08000, 0xce200000, "bcax v%d.16b, v%n.16b, v%m.16b, v%a.16b"},
	{0xffe08000, 0xce400000, "sm3ss1 v%d.4s, v%n.4s, v%m.4s, v%a.4s"},
	{0xffe00000, 0xce800000, "xar v%d.2d, v%n.2d, v%m.2d, #%6"},
	{0xffe0fc00, 0xce608c00, "rax1 v%d.2d, v%n.2d, v%m.2d"},
	{0xffe0fc00, 0xce608000, "sha512h q%d, q%n, v%m.2d"},
	{0xffe0fc00, 0xce608400, "sha512h2 q%d, q%n, v%m.2d"},
	{0xffe0fc00, 0xce608800, "sha512su1 v%d.2d, v%n.2d, v%m.2d"},
	{0xfffffc00, 0xcec08000, "sha512su0 v%d.2d, v%n.2d"},
	{0xffe0cc00, 0xce408000, "sm3tt1a v%d.4s, v%n.4s, v%m.s[%2]"},
	{0xffe0cc00, 0xce408400, "sm3tt1b v%d.4s, v%n.4s, v%m.s[%2]"},
	{0xffe0cc00, 0xce408800, "sm3tt2a v%d.4s, v%n.4s, v%m.s[%2]"},
	{0xffe0cc00, 0xce408c00, "sm3tt2b v%d.4s, v%n.4s, v%m.s[%2]"},
	{0xffe0fc00, 0xce60c000, "sm3partw1 v%d.4s, v%n.4s, v%m.4s"},
	{0xffe0fc00, 0xce60c400, "sm3partw2 v%d.4s, v%n.4s, v%m.4s"},
	{0xffe0fc00, 0xce60c800, "sm4ekey v%d.4s, v%n.4s, v%m.4s"},
	{0xfffffc00, 0xcec08400, "sm4e v%d.4s, v%n.4s"},

	{0xbf20fc00, 0x2e008400, "sqrdmlah v%d.E, v%n.E, v%m.E"},
	{0xbf20fc00, 0x2e008c00, "sqrdmlsh v%d.E, v%n.E, v%m.E"},
	{0xff20fc00, 0x7e008400, "sqrdmlah e%d, e%n, e%m"},
	{0xff20fc00, 0x7e008c00, "sqrdmlsh e%d, e%n, e%m"},
	{0xbfe0fc00, 0x0e809400, "sdot v%d.S, v%n.B, v%m.B"},
	{0xbfe0fc00, 0x2e809400, "udot v%d.S, v%n.B, v%m.B"},
	{0xbfe0fc00, 0x0e809c00, "usdot v%d.S, v%n.B, v%m.B"},
	{0xffe0fc00, 0x4e80a400, "smmla v%d.4s, v%n.16b, v%m.16b"},
	{0xffe0fc00, 0x6e80a400, "ummla v%d.4s, v%n.16b, v%m.16b"},
	{0xffe0fc00, 0x4e80ac00, "usmmla v%d.4s, v%n.16b, v%m.16b"},
	{0xbfe0fc00, 0x2e40fc00, "bfdot v%d.S, v%n.H, v%m.H"},
	{0xffe0fc00, 0x6e40ec00, "bfmmla v%d.4s, v%n.8h, v%m.8h"},
	{0xffe0fc00, 0x2ec0fc00, "bfmlalb v%d.4s, v%n.8h, v%m.8h"},
	{0xffe0fc00, 0x6ec0fc00, "bfmlalt v%d.4s, v%n.8h, v%m.8h"},
	{0xbfe0fc00, 0x0e20ec00, "fmlal v%d.S, v%n.h, v%m.h"},
	{0xbfe0fc00, 0x0ea0ec00, "fmlsl v%d.S, v%n.h, v%m.h"},
	{0xbfe0fc00, 0x2e20cc00, "fmlal2 v%d.S, v%n.h, v%m.h"},
	{0xbfe0fc00, 0x2ea0cc00, "fmlsl2 v%d.S, v%n.h, v%m.h"},
	{0xbf20fc00, 0x2e00c400, "fcmla v%d.E, v%n.E, v%m.E, #0"},
	{0xbf20fc00, 0x2e00cc00, "fcmla v%d.E, v%n.E, v%m.E, #90"},
	{0xbf20fc00, 0x2e00d400, "fcmla v%d.E, v%n.E, v%m.E, #180"},
	{0xbf20fc00, 0x2e00dc00, "fcmla v%d.E, v%n.E, v%m.E, #270"},
	{0xbf20fc00, 0x2e00e400, "fcadd v%d.E, v%n.E, v%m.E, #90"},
	{0xbf20fc00, 0x2e00f400, "fcadd v%d.E, v%n.E, v%m.E, #270"},

	{0xbf00f400, 0x2f00d000, "sqrdmlah v%d.E, v%n.E, v%i"},
	{0xbf00f400, 0x2f00f000, "sqrdmlsh v%d.E, v%n.E, v%i"},
	{0xff00f400, 0x7f00d000, "sqrdmlah e%d, e%n, v%i"},
	{0xff00f400, 0x7f00f000, "sqrdmlsh e%d, e%n, v%i"},
	{0xbfc0f400, 0x0f80e000, "sdot v%d.S, v%n.B, v%m.4b[%4]"},
	{0xbfc0f400, 0x2f80e000, "udot v%d.S, v%n.B, v%m.4b[%4]"},
	{0xbfc0f400, 0x0f80f000, "usdot v%d.S, v%n.B, v%m.4b[%4]"},
	{0xbfc0f400, 0x0f00f000, "sudot v%d.S, v%n.B, v%m.4b[%4]"},
	{0xbfc0f400, 0x0f40f000, "bfdot v%d.S, v%n.H, v%m.2h[%4]"},
	{0xffc0f400, 0x0fc0f000, "bfmlalb v%d.4s, v%n.8h, v%8"},
	{0xffc0f400, 0x4fc0f000, "bfmlalt v%d.4s, v%n.8h, v%8"},
	{0xbfc0f400, 0x0f800000, "fmlal v%d.S, v%n.h, v%8"},
	{0xbfc0f400, 0x0f804000, "fmlsl v%d.S, v%n.h, v%8"},
	{0xbfc0f400, 0x2f808000, "fmlal2 v%d.S, v%n.h, v%8"},
	{0xbfc0f400, 0x2f80c000, "fmlsl2 v%d.S, v%n.h, v%8"},
	{0xbf00f400, 0x2f001000, "fcmla v%d.E, v%n.E, v%c, #0"},
	{0xbf00f400, 0x2f003000, "fcmla v%d.E, v%n.E, v%c, #90"},
	{0xbf00f400, 0x2f005000, "fcmla v%d.E, v%n.E, v%c, #180"},
	{0xbf00f400, 0x2f007000, "fcmla v%d.E, v%n.E, v%c, #270"},

	{0xffe07c10, 0xba000400, "rmif Xn, #%r, #%f"},
	{0xfffffc1f, 0x3a00080d, "setf8 Wn"},
	{0xfffffc1f, 0x3a00480d, "setf16 Wn"},
	{0xffffffff, 0xd500401f, "cfinv"},
	{0xffffffff, 0xd500403f, "xaflag"},
	{0xffffffff, 0xd500405f, "axflag"},
	{0xfffff0ff, 0xd503405f, "msr dit, #%8b"},
	{0xfffff0ff, 0xd503403f, "msr ssbs, #%8b"},

	{0xffe0fc00, 0x9ac03000, "pacga Xd, Xn, Xs"},
	{0xffffffe0, 0xdac143e0, "xpaci Xd"},
	{0xffffffe0, 0xdac147e0, "xpacd Xd"},
	{0xffffffff, 0xd50320ff, "xpaclri"},
	{0xffffffff, 0xd65f0bff, "retaa"},
	{0xffffffff, 0xd65f0fff, "retab"},
	{0xfffffc1f, 0xd61f081f, "braaz Xn"},
	{0xfffffc1f, 0xd61f0c1f, "brabz Xn"},
	{0xfffffc1f, 0xd63f081f, "blraaz Xn"},
	{0xfffffc1f, 0xd63f0c1f, "blrabz Xn"},
	{0xfffffc00, 0xd71f0800, "braa Xn, Xo"},
	{0xfffffc00, 0xd71f0c00, "brab Xn, Xo"},
	{0xfffffc00, 0xd73f0800, "blraa Xn, Xo"},
	{0xfffffc00, 0xd73f0c00, "blrab Xn, Xo"},
}

func disasmNewer(raw uint32) string {
	if Needs(raw) == 0 && !isPACHint(raw) {
		return ""
	}
	for _, e := range newerNames {
		if raw&e.mask == e.value {
			return expandNewer(e.text, raw)
		}
	}
	rt, rn, rs := raw&31, raw>>5&31, raw>>16&31
	size := raw >> 30
	wide := size == 3
	order := [4]string{"", "l", "a", "al"}
	width := [4]string{"b", "h", "", ""}[size]
	at := "[" + gpr(rn, true, true) + "]"
	switch {
	case isPACHint(raw):
		op := raw >> 5 & 127
		name := [2]string{"pac", "aut"}[op>>2&1] + [2]string{"ia", "ib"}[op>>1&1]
		if op < 16 {
			return name + "1716"
		}
		return name + [2]string{"z", "sp"}[op&1]
	case raw&0xffff0000 == 0xdac10000:
		op := raw >> 10 & 63
		name := [2]string{"pac", "aut"}[op>>2&1] + [2]string{"i", "d"}[op>>1&1]
		key := [2]string{"a", "b"}[op&1]
		if op >= 8 {
			return fmt.Sprintf("%sz%s %s", name, key, gpr(rt, true, false))
		}
		return fmt.Sprintf("%s%s %s, %s", name, key, gpr(rt, true, false), gpr(rn, true, true))
	case raw&0x3fa07c00 == 0x08a07c00:
		o := order[raw>>22&1<<1|raw>>15&1]
		return fmt.Sprintf("cas%s%s %s, %s, %s", o, width, gpr(rs, wide, false), gpr(rt, wide, false), at)
	case raw&0xbfa07c00 == 0x08207c00:
		o, x := order[raw>>22&1<<1|raw>>15&1], size == 1
		return fmt.Sprintf("casp%s %s, %s, %s, %s, %s", o, gpr(rs, x, false), gpr(rs+1, x, false), gpr(rt, x, false), gpr(rt+1, x, false), at)
	case raw&0x3ffffc00 == 0x38bfc000:
		return fmt.Sprintf("ldapr%s %s, %s", width, gpr(rt, wide, false), at)
	case raw&0x3f200c00 == 0x38200000:
		name := "swp"
		if raw>>15&1 == 0 {
			name = [8]string{"add", "clr", "eor", "set", "smax", "smin", "umax", "umin"}[raw>>12&7]
			if rt == 31 && raw>>23&1 == 0 {
				return fmt.Sprintf("st%s%s%s %s, %s", name, order[raw>>22&1], width, gpr(rs, wide, false), at)
			}
			name = "ld" + name
		}
		return fmt.Sprintf("%s%s%s %s, %s, %s", name, order[raw>>22&3], width, gpr(rs, wide, false), gpr(rt, wide, false), at)
	case raw&0x3f200c00 == 0x19000000:
		off := int64(sext(uint64(raw>>12&0x1ff), 9))
		opc := raw >> 22 & 3
		name, x := "ldapur", wide || opc == 2
		if opc == 0 {
			name = "stlur"
		} else if opc >= 2 {
			name += "s"
		}
		if opc >= 2 && size == 2 {
			width = "w"
		}
		return fmt.Sprintf("%s%s %s, %s", name, width, gpr(rt, x, false), fmtAddrImm(rn, off, 2))
	case raw&0xff200400 == 0xf8200400:
		off := int64(sext(uint64(raw>>22&1<<9|raw>>12&0x1ff), 10)) * 8
		mode := 2 + raw>>11&1 // with "!" or not
		return fmt.Sprintf("ldra%s %s, %s", [2]string{"a", "b"}[raw>>23&1], gpr(rt, true, false), fmtAddrImm(rn, off, mode))
	}
	return ""
}

// isPACHint tells the hints that sign a pointer, or check one: on a processor without
// signatures they do nothing.
func isPACHint(raw uint32) bool {
	op := raw >> 5 & 127
	return raw&0xfffff01f == 0xd503201f && (op >= 24 && op < 32 || op == 8 || op == 10 || op == 12 || op == 14)
}

func expandNewer(text string, raw uint32) string {
	rd, rn, rm := raw&31, raw>>5&31, raw>>16&31
	q, size := raw>>30&1, raw>>22&3
	h, l, m := raw>>11&1, raw>>21&1, raw>>20&1
	num := func(n uint32) string { return fmt.Sprint(n) }
	letter := [4]string{"b", "h", "s", "d"}[size]
	half := num(rm&15) + ".h[" + num(h<<2|l<<1|m) + "]"
	index := num(rm) + ".s[" + num(h<<1|l) + "]"
	complexIndex := num(rm) + ".s[" + num(h) + "]"
	if size == 1 {
		index = half
		complexIndex = num(rm) + ".h[" + num(h<<1|l) + "]"
	}
	lanes := func(log2 uint32) string { return num(8<<q>>log2) + [4]string{"b", "h", "s", "d"}[log2] }
	return strings.NewReplacer(
		"Xd", gpr(rd, true, false), "Xn", gpr(rn, true, false), "Xs", gpr(rm, true, true), "Xo", gpr(rd, true, true),
		"Wd", gpr(rd, false, false), "Wn", gpr(rn, false, false),
		"%8b", num(raw>>8&1), "%d", num(rd), "%n", num(rn), "%m", num(rm), "%a", num(raw>>10&31),
		"%6", num(raw>>10&63), "%2", num(raw>>12&3), "%4", num(h<<1|l), "%8", half, "%i", index, "%c", complexIndex,
		"%r", num(raw>>15&63), "%f", num(raw&15),
		".B", "."+lanes(0), ".H", "."+lanes(1), ".S", "."+lanes(2), ".F", "."+lanes(2+size&1), ".E", "."+lanes(size),
		".h,", "."+num(2<<q)+"h,", "v%m.h", "v"+num(rm)+"."+num(2<<q)+"h", "e%d", letter+num(rd), "e%n", letter+num(rn), "e%m", letter+num(rm),
	).Replace(text)
}
