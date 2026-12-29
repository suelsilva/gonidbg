package main

// A template is assembly with holes, one per line:
//
//	$a $b $c $d  any register, maybe the same    $A $B $C $D  different ones
//	$l $m $n     R0 to R7                        $S  "" and "s"   $?  a condition
//	$s0..$s3  $d0..$d3  $q0..$q3                 vector registers
//	<x|y|z>  one of these    <1..31>  a number in the range
//
// ";" separates instructions. R8 is an address, R9 a small index, SP a stack.
// What the assembler refuses in one of the two modes is only run in the other.
//
// Not here because the translator that made the current file does not know them:
// strt, strbt, strht in Thumb, fldmiax, fstmiax and the half-precision vcvt.
// Nor NEON's vfma and vfms, which it rounds twice; nor what ARMv8 has besides lda and stl.
type group struct {
	class string // the inputs to use, one letter each (see ref.Input)
	lines string
	v8    bool // they came with ARMv8
}

const shift = `<|, lsl #<1..31>|, lsr #<1..32>|, asr #<1..32>|, ror #<1..31>|, rrx>`
const bits = `<0|1|7|255|0xff0|0xff000000|0x80000000|0x3fc|0x00ff00ff|0xff00ff00|0x01010101>`

var groups = []group{
	{"i", `
<add|sub|adc|sbc|rsb|and|orr|eor|bic|orn>$S$? $a, $b, #` + bits + `
<add|sub|adc|sbc|rsb|rsc>$S$? $a, $b, #` + bits + `
<add|sub|adc|sbc|rsb|and|orr|eor|bic|orn|rsc>$S$? $a, $b, $c` + shift + `
<add|sub|adc|sbc>$S$? $a, $b, $c` + shift + `
<and|orr|eor|bic|orn>s $a, $b, $c` + shift + `
<and|orr|eor|bic|orn>s $a, $b, #` + bits + `
<add|sub|adc|sbc|rsb|rsc|and|orr|eor|bic>$S$? $a, $b, $c, <lsl|lsr|asr|ror> $d
<adds|subs> $l, $m, <$n|#<0..7>>
<adds|subs> $l, #<0..255>
<adcs|sbcs|ands|orrs|eors|bics|muls|mvns|rsbs> $l, $m, $l
<adcs|sbcs|ands|orrs|eors|bics> $l, $m
rsbs $l, $m, #0
<add|mov> $a, $b
<add|sub> $a, $b, #<0..4095>
<addw|subw> $a, $b, #<0..4095>
<mov|mvn>$S$? $a, #` + bits + `
<mov|mvn>$S$? $a, $b` + shift + `
<mov|mvn>$S$? $a, $b, <lsl|lsr|asr|ror> $c
<lsl|lsr|asr>$S$? $a, $b, #<1..31>
<lsr|asr>s $a, $b, #32
<lsl|lsr|asr|ror>$S$? $a, $b, $c
<lsls|lsrs|asrs|rors> $l, $m
<lsls|lsrs|asrs> $l, $m, #<1..31>
rrx$S $a, $b
<movw|movt>$? $a, #<0..65535>
movs $l, #<0..255>
<cmp|cmn|tst|teq>$? $a, #` + bits + `
<cmp|cmn|tst|teq>$? $a, $b` + shift + `
<cmp|cmn|tst|teq> $a, $b, <lsl|lsr|asr|ror> $c
<cmp|cmn|tst> $l, $m
cmp $l, #<0..255>
mul$S $a, $b, $c
mla$S $a, $b, $c, $d
mls $a, $b, $c, $d
<umull|smull|umlal|smlal>$S $A, $B, $c, $d
umaal $A, $B, $c, $d
<sdiv|udiv>$? $a, $b, $c
smul<b|t><b|t> $a, $b, $c
smla<b|t><b|t> $a, $b, $c, $d
smlal<b|t><b|t> $A, $B, $c, $d
smulw<b|t> $a, $b, $c
smlaw<b|t> $a, $b, $c, $d
<smuad|smusd><|x> $a, $b, $c
<smlad|smlsd><|x> $a, $b, $c, $d
<smlald|smlsld><|x> $A, $B, $c, $d
smmul<|r> $a, $b, $c
<smmla|smmls><|r> $a, $b, $c, $d
<qadd|qsub|qdadd|qdsub> $a, $b, $c
<s|q|sh><add8|sub8|add16|sub16|asx|sax> $a, $b, $c
<u|uq|uh><add8|sub8|add16|sub16|asx|sax> $a, $b, $c
<sadd8|uadd8|ssub8|usub8|sadd16|usub16|uasx|ssax> $a, $b, $c; sel $d, $b, $c
sel $a, $b, $c
usad8 $a, $b, $c
usada8 $a, $b, $c, $d
pkhbt $a, $b, $c<|, lsl #<1..31>>
pkhtb $a, $b, $c<|, asr #<1..32>>
ssat $a, #<1..32>, $b<|, lsl #<1..31>|, asr #<1..31>>
usat $a, #<0..31>, $b<|, lsl #<1..31>|, asr #<1..31>>
ssat16 $a, #<1..16>, $b
usat16 $a, #<0..15>, $b
<sxtb|sxth|uxtb|uxth|sxtb16|uxtb16>$? $a, $b<|, ror #8|, ror #16|, ror #24>
<sxtb|sxth|uxtb|uxth> $l, $m
<sxtab|sxtah|uxtab|uxtah|sxtab16|uxtab16> $a, $b, $c<|, ror #8|, ror #16|, ror #24>
<sbfx|ubfx> $a, $b, #<0..15>, #<1..16>
<sbfx|ubfx> $a, $b, #<16..31>, #1
bfi $a, $b, #<0..15>, #<1..16>
bfc $a, #<0..15>, #<1..16>
<clz|rbit|rev|rev16|revsh>$? $a, $b
<rev|rev16|revsh> $l, $m
mrs $a, apsr
msr apsr_<nzcvq|g|nzcvqg>, $a
msr apsr_nzcvq, #<0|0xf0000000|0x20000000>
<nop|yield|dmb ish|dsb sy|isb|dmb ishst|clrex>
<nop.w|pld [r8, #16]|pli [r8]>
`, false},
	// Conditions and jumps.
	{"i", `
cmp $a, $b; add$? $c, $d, #1
cmp $a, $b; ite lt; movlt $c, $a; movge $c, $b
cmp $a, #0; ittee eq; addeq $l, $l, #1; moveq $m, #7; subne $l, $l, #1; movne $m, #9
cmp $a, $b; itett hi; addhi $l, $m; mvnls $a, $b; strhi $c, [r8]; ldrhi $d, [r8, #4]
cmp $a, $b; itttt eq; addeq $l, $l, #1; moveq $m, #7; eoreq $a, $b, $c; ldreq $d, [r8]
cmp $a, $b; iteee lo; addlo $l, $l, #1; movhs $m, #7; eorhs $a, $b, $c; ldrhs $d, [r8]
cmp $a, $b; ittte pl; addpl $l, $l, #1; movpl $m, #7; eorpl $a, $b, $c; ldrmi $d, [r8]
cmp $a, $b; itete vs; addvs $l, $l, #1; movvc $m, #7; eorvs $a, $b, $c; ldrvc $d, [r8]
cmp $a, $b; iteet gt; addgt $l, $l, #1; movle $m, #7; eorle $a, $b, $c; ldrgt $d, [r8]
cmp $a, $b; ittet ne; addne $l, $l, #1; movne $m, #7; eoreq $a, $b, $c; ldrne $d, [r8]
cmp $a, $b; itet le; addle $l, $l, #1; movgt $m, #7; eorle $a, $b, $c
cmp $a, $b; itte hs; addhs $l, $l, #1; movhs $m, #7; eorlo $a, $b, $c
cmp $a, $b; itee mi; addmi $l, $l, #1; movpl $m, #7; eorpl $a, $b, $c
cmp $a, $b; ittt ne; cmpne $c, $d; addne $a, $b, $c; ldrbne $d, [r8, r9]
cmp $a, $b; itt eq; moveq $c, #1; beq 1f; mov $c, #2; 1: add $c, $c, #1
<add|sub|and|mov>$? $a, $b
cmp $a, $b; b<eq|ne|hs|lo|mi|pl|vs|vc|hi|ls|ge|lt|gt|le> 1f; mov $c, #1; 1: mvn $d, $c
b<eq|ne|hs|lo|mi|pl|vs|vc|hi|ls|ge|lt|gt|le>.w 1f; mov $a, #1; 1: nop
b 1f; mov $a, #1; 1: nop
mov r0, #<1..9>; mov r1, #0; 1: add r1, r1, r0; subs r0, r0, #1; bne 1b
bl 1f; mov r0, #1; 1: mov r1, lr
<cbz|cbnz> $l, 1f; movs $m, #1; 1: nop
adr r0, 1f; .if THUMB; orr r0, r0, #1; .endif; bx r0; mov r1, #1; .balign 4; 1: nop
adr r0, 1f; .if THUMB; orr r0, r0, #1; .endif; blx r0; mov r1, #1; .balign 4; 1: mov r2, lr
adr r0, 1f; .if THUMB; orr r0, r0, #1; .endif; push {r0}; pop {pc}; mov r1, #1; .balign 4; 1: nop
adr r0, 1f; .if THUMB; orr r0, r0, #1; .endif; push {r0}; ldr pc, [sp], #4; mov r1, #1; .balign 4; 1: nop
adr r0, 1f; .if THUMB; orr r0, r0, #1; .endif; push {r0-r3}; ldm sp!, {r4-r6, r7}; mov pc, r0; .balign 4; 1: nop
add r0, pc, #8; mov r1, pc; adr r2, 1f; .balign 4; 1: nop
ldr r0, 1f; ldrh r1, 1f; ldrsb r2, 1f+3; ldrd r4, r5, 1f; b 2f; .balign 4; 1: .word 0x89abcdef, 0x01234567; 2: nop
mov r0, #<0..2>; tbb [pc, r0]; 1: .byte (2f-1b)/2, (3f-1b)/2, (4f-1b)/2, 0; 2: movs r1, #2; 3: movs r2, #3; 4: movs r3, #4
mov r0, #<0..2>; tbh [pc, r0, lsl #1]; 1: .short (2f-1b)/2, (3f-1b)/2, (4f-1b)/2; 2: movs r1, #2; 3: movs r2, #3; 4: movs r3, #4
adr r0, 1f; mov r1, #1; bx r0; mov r1, #2; .balign 4; 1: .if THUMB; .arm; mov r2, pc; add r3, pc, #1; bx r3; .thumb; .endif; nop
.if THUMB; bx pc; nop; .arm; add r0, r1, r2, lsl #3; blx 1f; .thumb; .balign 4; 1: mov r3, lr; .endif; nop
.if THUMB==0; blx 1f; b 2f; .thumb; .balign 4; 1: adds r0, r1, r2; bx lr; .balign 4; .arm; 2:; .endif; nop
`, false},
	// Memory.
	{"i", `
<ldr|ldrb|ldrh|ldrsb|ldrsh|str|strb|strh>$? $a, [r8<|, #<0..255>|, #-<1..255>>]
<ldr|ldrb|str|strb|ldrh|strh|ldrsb|ldrsh> $a, [r8, #<256..2000>]
<ldr|ldrb|ldrh|ldrsb|ldrsh|str|strb|strh> $a, [r8, <|->r9]
<ldr|ldrb|str|strb> $a, [r8, <|->r9, <lsl #<1..3>|lsr #<1..32>|asr #<1..32>>]
mov r6, #64; <ldr|ldrb|str|strb> $a, [r8, r6, ror #<1..6>]
mvn r6, #<0..255>; <ldr|ldrb|str|strb> $a, [r8, r6, <asr #<1..32>|lsl #1>]
mov r6, #64; adds r6, r6, #0; <ldr|ldrb|str|strb> $a, [r8, r6, rrx]
<ldr|ldrb|ldrh|ldrsb|ldrsh|str|strb|strh> $a, [r8, r9, lsl #<1..3>]
<ldr|ldrb|ldrh|ldrsb|ldrsh|str|strb|strh> $a, [r8, #<|-><1..255>]!
<ldr|ldrb|ldrh|ldrsb|ldrsh|str|strb|strh> $a, [r8], #<|-><1..255>
<ldr|ldrb|ldrh|ldrsb|ldrsh|str|strb|strh> $a, [r8, <|->r9]!
<ldr|ldrb|ldrh|ldrsb|ldrsh|str|strb|strh> $a, [r8], <|->r9
<ldr|str> $a, [r8, r9, lsl #2]!
<ldr|str> $a, [r8], r9, asr #1
<ldrt|ldrbt> $a, [r8]
<ldrht|ldrsbt|ldrsht|strht> $a, [r8]
mov r6, r8; <ldr|ldrb|ldrh|str|strb|strh> $l, [r6, #<0|4|8|16|24>]
mov r6, r8; mov r5, r9; <ldr|ldrb|ldrh|ldrsb|ldrsh|str|strb|strh> $l, [r6, r5]
<ldr|str> $l, [sp, #<0|4|16|1000>]
add $l, sp, #<0|4|16|1000>
add sp, sp, #<4|16|256>
sub sp, sp, #<4|16|256>
add sp, sp, r9
<ldrd|strd> r<0, r1|2, r3|4, r5|6, r7|10, r11>, [r8<|, #<1..63>*4|, #-<1..63>*4>]<|!>
<ldrd|strd> r<0, r1|2, r3|4, r5|6, r7|10, r11>, [r8], #<|-><1..63>*4
<ldrd|strd> r<0, r1|2, r3|4, r5|6, r7|10, r11>, [r8, <|->r9]<|!>
<ldrd|strd> r<0, r1|2, r3|4>, [r8], r9
<ldrd|strd> $A, $B, [r8, #<0..63>*4]
<ldm|ldmdb|stm|stmdb> r8<|!>, {<r0, r1|r1-r7|r0, r3, r5, r12|r4, lr|r2-r7, r9-r12, lr>}
<ldmib|ldmda|stmib|stmda> r8<|!>, {<r0, r1|r1-r7|r0, r3, r5, r12|r4, lr|r2-r7, r9-r12, lr>}
<ldm|stm> r8, {r0-r12}
mov r7, r8; <ldm|stm> r7!, {<r0|r0, r1|r1-r6|r0, r3, r5>}
<push|pop> {<r0|r12|r0, r1|r4-r7, lr|r4-r11, lr|r0-r12, lr>}
push {<r0-r3|r4, r5, lr>}; pop {<r4-r7|r0, r2, lr>}
ldrex $a, [r8]
ldrex $A, [r8]; strex $B, $C, [r8]
strex $A, $B, [r8]
ldrex $A, [r8]; clrex; strex $B, $C, [r8]
<ldrexb $A, [r8]; strexb|ldrexh $A, [r8]; strexh> $B, $C, [r8]
ldrexd r0, r1, [r8]; strexd r4, r2, r3, [r8]
swp $A, $B, [r8]
`, false},
	// VFP: loads, stores and moves.
	{"id", `
<vldr|vstr> $s0, [r8, #<0|4|1020|-4|-1020>]
<vldr|vstr> $d0, [r8, #<0|4|1020|-8|-1020>]
<vldmia|vstmia> r8<|!>, {<s0-s3|s5|s16-s31|d0-d3|d7|d16-d31|d8-d15>}
<vldmdb|vstmdb> r8!, {<s0-s3|s5|s16-s31|d0-d3|d7|d16-d31|d8-d15>}
<vpush|vpop> {<s0-s3|d8-d15|d0>}
vmov $a, $s0
vmov $s0, $a
vmov $A, $B, $d0
vmov $d0, $a, $b
vmov $A, $B, s<2, s3|5, s6|30, s31>
vmov s<2, s3|5, s6|30, s31>, $a, $b
vmov.32 $a, $d0[<0|1>]
vmov.<s|u>8 $a, $d0[<0..7>]
vmov.<s|u>16 $a, $d0[<0..3>]
vmov.32 $d0[<0|1>], $a
vmov.8 $d0[<0..7>], $a
vmov.16 $d0[<0..3>], $a
vmrs $a, fpscr
movw r1, #0x9f; movt r1, #0xf7c0; and r0, r0, r1; vmsr fpscr, r0; vmrs $b, fpscr
vmrs apsr_nzcv, fpscr
`, false},
	// VFP arithmetic. What only moves bits goes with 'i', where a NaN has to come
	// out as it was; what the translator rounds its own way, with 'S' and 'D'.
	{"iS", `
v<abs|neg>$?.f32 $s0, $s1
v<abs|neg>$?.f64 $d0, $d1
v<abs|neg>.f32 <$d0, $d1|$q0, $q1>
vmov$?.f32 $s0, <$s1|#1.0|#-0.125|#31.0>
vmov$?.f64 $d0, <$d1|#1.0|#-0.125|#31.0>
vmov.f32 <$d0|$q0>, #<1.0|-0.125|31.0>
vcvt.f32.u32 $s0, $s1
vcvt.f32.<s|u>32 $s0, $s0, #<1..32>
vcvt.f32.<s|u>16 $s0, $s0, #<1..16>
vcvt.f64.<s|u>32 $d0, $d0, #<1..32>
vcvt.f64.<s|u>16 $d0, $d0, #<1..16>
`, false},
	{"DD", `v<fma|fms|fnma|fnms>.f64 $d0, $d1, $d2`, false},
	{"ss", `
v<add|sub|mul|div|nmul>$?.f32 $s0, $s1, $s2
v<mla|mls|nmla|nmls|fma|fms|fnma|fnms>.f32 $s0, $s1, $s2
vsqrt$?.f32 $s0, $s1
v<cmp|cmpe>.f32 $s0, <$s1|#0>
v<cmp|cmpe>.f32 $s0, $s1; vmrs apsr_nzcv, fpscr; mov<eq|ne|gt|ge|lt|le|vs|hi|ls|mi|pl> $a, $b
vcvt.f64.f32 $d0, $s0
vcvt<|r>.<s|u>32.f32 $s0, $s1
vcvt.f32.s32 $s0, $s1
vcvt.<s|u>32.f32 $s0, $s0, #<1..32>
vcvt.<s|u>16.f32 $s0, $s0, #<1..16>
`, false},
	{"dd", `
v<add|sub|mul|div|nmul>$?.f64 $d0, $d1, $d2
v<mla|mls|nmla|nmls>.f64 $d0, $d1, $d2
vsqrt$?.f64 $d0, $d1
v<cmp|cmpe>.f64 $d0, <$d1|#0>
vcvt.f32.f64 $s0, $d0
vcvt<|r>.<s|u>32.f64 $s0, $d0
vcvt.<s|u>32.f64 $d0, $d0, #<1..32>
`, false},
	{"i", `vcvt.f64.<s|u>32 $d0, $s0`, false},
	// NEON integers.
	{"ii", `
v<add|sub|ceq|tst>.i<8|16|32> <$d0, $d1, $d2|$q0, $q1, $q2>
v<add|sub>.i64 <$d0, $d1, $d2|$q0, $q1, $q2>
vtst.<8|16|32> <$d0, $d1, $d2|$q0, $q1, $q2>
v<mul|mla|mls>.i<8|16|32> <$d0, $d1, $d2|$q0, $q1, $q2>
v<mul|mla|mls>.i<16|32> <$d0, $d1, d3[1]|$q0, $q1, d2[0]>
v<hadd|hsub|rhadd|max|min|abd|aba|cge|cgt>.<s|u><8|16|32> <$d0, $d1, $d2|$q0, $q1, $q2>
v<qadd|qsub>.<s|u><8|16|32|64> <$d0, $d1, $d2|$q0, $q1, $q2>
v<shl|rshl|qshl|qrshl>.<s|u><8|16|32|64> <$d0, $d1, $d2|$q0, $q1, $q2>
v<and|orr|eor|bic|orn|bsl|bit|bif> <$d0, $d1, $d2|$q0, $q1, $q2>
v<addl|subl|abdl|abal|mull|mlal|mlsl>.<s|u><8|16|32> $q0, $d1, $d2
v<addw|subw>.<s|u><8|16|32> $q0, $q1, $d2
v<mull|mlal|mlsl>.<s|u><16 $q0, $d1, d3[2]|32 $q0, $d1, d3[1]>
vmull.p8 $q0, $d1, $d2
vmul.p8 <$d0, $d1, $d2|$q0, $q1, $q2>
v<qdmull|qdmlal|qdmlsl>.s<16 $q0, $d1, $d2|32 $q0, $d1, $d2|16 $q0, $d1, d3[2]|32 $q0, $d1, d3[1]>
v<qdmulh|qrdmulh>.s<16|32> <$d0, $d1, $d2|$q0, $q1, $q2|$d0, $d1, d3[1]>
v<addhn|subhn|raddhn|rsubhn>.i<16|32|64> $d0, $q1, $q2
vpadd.i<8|16|32> $d0, $d1, $d2
v<pmax|pmin>.<s|u><8|16|32> $d0, $d1, $d2
v<paddl|padal>.<s|u><8|16|32> <$d0, $d1|$q0, $q1>
v<abs|neg|qabs|qneg|cls>.s<8|16|32> <$d0, $d1|$q0, $q1>
vclz.i<8|16|32> <$d0, $d1|$q0, $q1>
vcnt.8 <$d0, $d1|$q0, $q1>
v<ceq|cge|cgt|cle|clt>.<i|s><8|16|32> <$d0, $d1|$q0, $q1>, #0
vrev16.8 <$d0, $d1|$q0, $q1>
vrev32.<8|16> <$d0, $d1|$q0, $q1>
vrev64.<8|16|32> <$d0, $d1|$q0, $q1>
vswp <$d0, $d1|$q0, $q1>
v<trn|uzp|zip>.<8|16|32> <d2, d5|d17, d4|q1, q3|q9, q2>
vext.8 <$d0, $d1, $d2, #<0..7>|$q0, $q1, $q2, #<0..15>>
vdup.<8|16|32> <$d0|$q0>, $a
vdup.<8 $d0, $d1[<0..7>]|16 $q0, $d1[<0..3>]|32 $q0, $d1[<0|1>]>
v<tbl|tbx>.8 $d0, {<d1|d1, d2|d17-d19|d4-d7>}, $d1
vmovl.<s|u><8|16|32> $q0, $d1
vmovn.i<16|32|64> $d0, $q1
vqmovn.<s|u><16|32|64> $d0, $q1
vqmovun.s<16|32|64> $d0, $q1
v<mov|mvn> <$d0, $d1|$q0, $q1>
v<mov|mvn>.i32 <$d0|$q0>, #<0xff|0xff00|0xff0000|0xff000000|0x12ff|0x12ffff>
v<mov|mvn>.i16 <$d0|$q0>, #<0xab|0xab00>
vmov.i<8 $d0, #0x5a|64 $q0, #0xff00ff0000ffff00>
v<orr|bic>.i<32 $d0, #0xab00|16 $q0, #0xcd>
v<shr|rshr|sra|rsra>.<s|u><8 $d0, $d1, #<1..8>|16 $q0, $q1, #<1..16>|32 $q0, $q1, #<1..32>|64 $d0, $d1, #<1..64>>
vsri.<8 $d0, $d1, #<1..8>|16 $q0, $q1, #<1..16>|32 $q0, $q1, #<1..32>|64 $d0, $d1, #<1..64>>
vsli.<8 $d0, $d1, #<0..7>|16 $q0, $q1, #<0..15>|32 $q0, $q1, #<0..31>|64 $d0, $d1, #<0..63>>
vshl.i<8 $d0, $d1, #<0..7>|16 $q0, $q1, #<0..15>|32 $q0, $q1, #<0..31>|64 $d0, $d1, #<0..63>>
vqshl.<s|u><8 $d0, $d1, #<0..7>|16 $q0, $q1, #<0..15>|32 $q0, $q1, #<0..31>|64 $d0, $d1, #<0..63>>
vqshlu.s<8 $d0, $d1, #<0..7>|16 $q0, $q1, #<0..15>|32 $q0, $q1, #<0..31>|64 $d0, $d1, #<0..63>>
vshll.<s|u><8 $q0, $d1, #<1..7>|16 $q0, $d1, #<1..15>|32 $q0, $d1, #<1..31>>
vshll.i<8 $q0, $d1, #8|16 $q0, $d1, #16|32 $q0, $d1, #32>
v<shrn|rshrn>.i<16 $d0, $q1, #<1..8>|32 $d0, $q1, #<1..16>|64 $d0, $q1, #<1..32>>
v<qshrn|qrshrn>.<s|u><16 $d0, $q1, #<1..8>|32 $d0, $q1, #<1..16>|64 $d0, $q1, #<1..32>>
v<qshrun|qrshrun>.s<16 $d0, $q1, #<1..8>|32 $d0, $q1, #<1..16>|64 $d0, $q1, #<1..32>>
v<recpe|rsqrte>.u32 <$d0, $d1|$q0, $q1>
`, false},
	// NEON loads and stores.
	{"i", `
<vld1|vst1>.<8|16|32|64> {<d0|d0, d1|d3-d5|d16-d19>}, [r8]<|!|, r9>
<vld2|vst2>.<8|16|32> {<d0, d1|d0, d2|d16-d19>}, [r8]<|!|, r9>
<vld3|vst3>.<8|16|32> {<d0-d2|d1, d3, d5>}, [r8]<|!|, r9>
<vld4|vst4>.<8|16|32> {<d0-d3|d16, d18, d20, d22>}, [r8]<|!|, r9>
<vld1|vst1>.<8 {d3[<0..7>]}|16 {d3[<0..3>]}|32 {d3[<0|1>]}>, [r8]<|!|, r9>
<vld2|vst2>.<8 {d3[5], d4[5]}|16 {d3[2], d5[2]}|32 {d3[1], d4[1]}>, [r8]<|!|, r9>
<vld3|vst3>.<8 {d3[5], d4[5], d5[5]}|16 {d3[2], d5[2], d7[2]}|32 {d3[1], d4[1], d5[1]}>, [r8]<|!|, r9>
<vld4|vst4>.<8 {d3[5], d4[5], d5[5], d6[5]}|16 {d1[2], d3[2], d5[2], d7[2]}|32 {d3[1], d4[1], d5[1], d6[1]}>, [r8]<|!|, r9>
vld1.<8|16|32> {<d0[]|d0[], d1[]>}, [r8]<|!|, r9>
vld2.<8|16|32> {<d0[], d1[]|d0[], d2[]>}, [r8]<|!|, r9>
vld3.<8|16|32> {<d0[], d1[], d2[]|d0[], d2[], d4[]>}, [r8]<|!|, r9>
vld4.<8|16|32> {<d0[], d1[], d2[], d3[]|d0[], d2[], d4[], d6[]>}, [r8]<|!|, r9>
add r8, r8, #<1|2|3>; <vld1|vst1>.<8|16|32|64> {d0, d1}, [r8]!
`, false},
	// NEON floating point.
	{"nn", `
v<add|sub|mul|mla|mls>.f32 <$d0, $d1, $d2|$q0, $q1, $q2>
v<mul|mla|mls>.f32 <$d0, $d1, d3[1]|$q0, $q1, d2[0]>
v<max|min|abd|ceq|cge|cgt|acge|acgt>.f32 <$d0, $d1, $d2|$q0, $q1, $q2>
v<max|min>.f32 <$d0, $d1, $d2|$q0, $q1, $q2>
v<padd|pmax|pmin>.f32 $d0, $d1, $d2
v<ceq|cge|cgt|cle|clt>.f32 <$d0, $d1|$q0, $q1>, #0
v<recpe|rsqrte>.f32 <$d0, $d1|$q0, $q1>
v<recps|rsqrts>.f32 <$d0, $d1, $d2|$q0, $q1, $q2>
vcvt.<s|u>32.f32 <$d0, $d1|$q0, $q1>
vcvt.<s|u>32.f32 <$d0, $d1|$q0, $q1>, #<1..32>
`, false},
	{"i", `
vcvt.f32.<s|u>32 <$d0, $d1|$q0, $q1>
vcvt.f32.<s|u>32 <$d0, $d1|$q0, $q1>, #<1..32>
`, false},
	{"i", `
lda<|b|h>$? $a, [r8]
stl<|b|h>$? $a, [r8]
ldaex<|b|h>$? $a, [r8]
ldaexd r4, r5, [r8]
ldaex $A, [r8]; add $A, $A, #1; stlex $B, $A, [r8]
ldaexb $A, [r8]; add $A, $A, #1; stlexb $B, $A, [r8]
ldaexh $A, [r8]; add $A, $A, #1; stlexh $B, $A, [r8]
ldaexd r4, r5, [r8]; stlexd $A, r6, r7, [r8]
stlex<|b|h> $A, $B, [r8]
`, true},
}
