package sotrace

import (
	"debug/elf"
	"encoding/binary"
	"fmt"
	"math/bits"

	"github.com/suelsilva/gonidbg/emulator"
)

// O que só vale para .so de 32 bits. Nela convivem dois tipos de código, ARM e Thumb, e o bit 0 de um endereço de função
// diz qual é. Aqui os endereços andam sem esse bit, como os ganchos os dão: ver plain.

// abiOf descobre pelo arquivo se o processo tem de ser de 32 bits. Se não der para ler, a carga diz o porquê.
func abiOf(path string) string {
	f, err := elf.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if f.Machine == elf.EM_ARM {
		return "armeabi-v7a"
	}
	return ""
}

func (t *Tracer) is32() bool { return t.ptr == 4 }

// plain é o endereço sem o bit do Thumb.
func (t *Tracer) plain(a uint64) uint64 {
	if t.is32() {
		return a &^ 1
	}
	return a
}

// word lê um ponteiro, ou um long, no começo de b.
func (t *Tracer) word(b []byte) uint64 {
	if t.is32() {
		return uint64(binary.LittleEndian.Uint32(b))
	}
	return binary.LittleEndian.Uint64(b)
}

// signed é um long como número.
func (t *Tracer) signed(v uint64) int64 {
	if t.is32() {
		return int64(int32(v))
	}
	return int64(v)
}

// insn32 lê a instrução em pc. Numa Thumb de 4 bytes, a primeira metade fica em cima.
func (t *Tracer) insn32(pc uint64, thumb bool) (op uint32, size uint64) {
	if !thumb {
		op, err := t.e.ReadU32(pc)
		if err != nil {
			return 0, 0
		}
		return op, 4
	}
	first, err := t.e.ReadU16(pc)
	if err != nil {
		return 0, 0
	}
	if first>>11 < 0x1d {
		return uint32(first), 2
	}
	second, err := t.e.ReadU16(pc + 2)
	if err != nil {
		return 0, 0
	}
	return uint32(first)<<16 | uint32(second), 4
}

// condHolds diz se a condição vale com os sinalizadores que estão no topo do CPSR.
func condHolds(cond, cpsr uint32) bool {
	n, z, c, v := cpsr>>31&1 != 0, cpsr>>30&1 != 0, cpsr>>29&1 != 0, cpsr>>28&1 != 0
	ok := [8]bool{z, c, n, v, c && !z, n == v, !z && n == v, true}[cond>>1&7]
	if cond < 14 && cond&1 != 0 {
		return !ok
	}
	return ok
}

// runs32 diz se a instrução em curso faz alguma coisa: em ARM quase toda instrução tem condição, e em Thumb ela vem do IT.
func runs32(op uint32, thumb bool, cpsr uint32) bool {
	cond := op >> 28
	if thumb {
		cond = 14
		if it := cpsr>>25&3 | cpsr>>8&0xfc; it != 0 {
			cond = it >> 4
		}
	}
	return cond >= 14 || condHolds(cond, cpsr)
}

func isSVC32(op uint32, size uint64, thumb bool) bool {
	if thumb {
		return size == 2 && op>>8 == 0xdf
	}
	return op>>28 != 15 && op>>24&15 == 15
}

// jump32 interpreta os desvios que podem sair de uma função: chamadas, voltas e os que passam pela PLT. ok é falso para o
// resto, inclusive tabelas de switch, que não saem dela.
func (t *Tracer) jump32(h *emulator.Hook, pc uint64, op uint32, size uint64, thumb bool) (j jump, ok bool) {
	reg := func(i uint32) uint64 {
		switch i & 15 {
		case 13:
			return h.SP()
		case 14:
			return h.LR()
		case 15:
			if thumb {
				return (pc + 4) &^ 3
			}
			return pc + 8
		}
		return h.Reg(int(i & 15))
	}
	j.sp, j.r = h.SP(), [2]uint64{h.Reg(0), h.Reg(1)}
	next := pc + size
	byReg := func(r uint32) (jump, bool) {
		r &= 15
		j.to, j.ret, j.veneer = reg(r)&^1, r == 14, r == 12
		return j, true
	}
	// load é um LDR ou LDM cujo destino é o PC. Tirar da pilha é voltar.
	load := func(at uint64, rn uint32, sp uint64) (jump, bool) {
		v, err := t.e.ReadU32(at & 0xffffffff)
		if err != nil {
			return j, false
		}
		j.to, j.ret, j.veneer = uint64(v)&^1, rn == 13, rn == 12 || rn == 15
		if rn == 13 {
			j.sp = sp
		}
		return j, true
	}
	// loadList é um LDM com o PC, que é o último da lista: at é onde ele está. A mesma instrução pode trazer o resultado,
	// como na memcpy, que termina em "pop {r0, pc}".
	loadList := func(at uint64, list, rn uint32, sp uint64) (jump, bool) {
		first := at - 4*uint64(bits.OnesCount32(list&0xffff)-1)
		for i := range j.r {
			if list>>i&1 != 0 {
				if v, err := t.e.ReadU32(first & 0xffffffff); err == nil {
					j.r[i] = uint64(v)
				}
				first += 4
			}
		}
		return load(at, rn, sp)
	}
	relative := func(base uint64, off int32) uint64 { return uint64(uint32(base) + uint32(off)) }

	switch {
	case !thumb && op>>25 == 0x7d: // BLX para código Thumb
		j.to, j.link, j.direct = relative(pc+8, int32(op<<8)>>6+int32(op>>23&2)), next, true
		return j, true
	case !thumb && op>>28 == 15:
		return j, false
	case !thumb && op&0x0e000000 == 0x0a000000: // B, BL
		j.to, j.direct = relative(pc+8, int32(op<<8)>>6), true
		if op&(1<<24) != 0 {
			j.link = next
		}
		return j, true
	case !thumb && op&0x0ffffff0 == 0x012fff10, !thumb && op&0x0ffffff0 == 0x01a0f000: // BX, MOV pc
		return byReg(op)
	case !thumb && op&0x0ffffff0 == 0x012fff30: // BLX
		j.to, j.link = reg(op)&^1, next
		return j, true
	case !thumb && op&0x0c50f000 == 0x0410f000 && op&0x02000010 != 0x02000010: // LDR pc
		rn, off := op>>16&15, uint64(op&0xfff)
		if op&(1<<25) != 0 {
			if op&0x60 != 0 { // só o deslocamento para a esquerda é usado para isso
				return j, false
			}
			off = reg(op) << (op >> 7 & 31)
		}
		if op&(1<<23) == 0 {
			off = -off
		}
		at, after := reg(rn), reg(rn)
		if op&(1<<24) != 0 {
			if at += off; op&(1<<21) != 0 {
				after = at
			}
		} else {
			after += off
		}
		return load(at, rn, after&0xffffffff)
	case !thumb && op&0x0e108000 == 0x08108000: // LDM com o PC, que é o último da lista
		rn, n := op>>16&15, uint64(bits.OnesCount32(op&0xffff))
		at, after := reg(rn), reg(rn)+4*n
		switch op >> 23 & 3 {
		case 1: // IA, o POP
			at += 4 * (n - 1)
		case 3: // IB
			at += 4 * n
		case 2: // DB
			at, after = at-4, at-4*n
		default: // DA
			after = at - 4*n
		}
		if op&(1<<21) == 0 {
			after = reg(rn)
		}
		return loadList(at, op, rn, after)
	case !thumb:
		return j, false

	case size == 2 && op&0xff87 == 0x4700, size == 2 && op&0xff87 == 0x4687: // BX, MOV pc
		return byReg(op >> 3)
	case size == 2 && op&0xff87 == 0x4780: // BLX
		j.to, j.link = reg(op>>3)&^1, next
		return j, true
	case size == 2 && op>>11 == 0x1c: // B
		j.to, j.direct = relative(pc+4, int32(op<<21)>>20), true
		return j, true
	case size == 2 && op>>8 == 0xbd: // POP {..., pc}
		n := uint64(bits.OnesCount32(op & 0xff))
		return loadList(h.SP()+4*n, op&0xff|1<<15, 13, h.SP()+4*n+4)
	case size == 2:
		return j, false
	case op&0xf8008000 == 0xf0008000: // B, BL, BLX
		s := op >> 26 & 1
		i1, i2 := op>>13&1^s^1, op>>11&1^s^1
		off := int32(s<<31|i1<<30|i2<<29|op>>16&0x3ff<<19|op&0x7ff<<8) >> 7
		j.to, j.direct = relative(pc+4, off), true
		switch op >> 12 & 5 {
		case 5:
			j.link = next
		case 4: // para código ARM
			j.to, j.link = j.to&^3, next
		case 0:
			if cond := op >> 22 & 15; cond >= 14 || !condHolds(cond, uint32(h.Reg(33))) { // MSR, DMB e outras, ou a condição não vale
				return j, false
			}
			off = int32(s<<31|op>>11&1<<30|op>>13&1<<29|op>>16&0x3f<<23|op&0x7ff<<12) >> 11
			j.to = relative(pc+4, off)
		}
		return j, true
	case op&0xffd08000 == 0xe8908000, op&0xffd08000 == 0xe9108000: // LDM com o PC
		rn, n := op>>16&15, uint64(bits.OnesCount32(op&0xffff))
		at, after := reg(rn)+4*(n-1), reg(rn)+4*n
		if op&(1<<24) != 0 {
			at, after = reg(rn)-4, reg(rn)-4*n
		}
		if op&(1<<21) == 0 {
			after = reg(rn)
		}
		return loadList(at, op, rn, after)
	case op&0xff70f000 == 0xf850f000: // LDR pc
		rn := op >> 16 & 15
		at, after, off := reg(rn), reg(rn), uint64(op&0xff)
		switch {
		case rn == 15:
			if off = uint64(op & 0xfff); op&(1<<23) == 0 {
				off = -off
			}
			at += off
		case op&(1<<23) != 0:
			at += uint64(op & 0xfff)
		case op&0x800 == 0:
			at += reg(op) << (op >> 4 & 3)
		default:
			if op&0x200 == 0 {
				off = -off
			}
			if op&0x400 != 0 {
				at += off
			}
			if op&0x100 != 0 {
				after += off
			}
		}
		return load(at, rn, after)
	}
	return j, false
}

// jumpedTo diz se foi a instrução anterior que trouxe a execução a pc sem ser uma volta. Em 32 bits o LR não serve para
// saber, porque a volta costuma tirar o PC direto da pilha.
func (t *Tracer) jumpedTo(h *emulator.Hook, pc uint64) bool {
	thumb := t.prev&1 != 0
	op, size := t.insn32(t.prev&^1, thumb)
	if size == 0 {
		return false
	}
	j, ok := t.jump32(h, t.prev&^1, op, size, thumb)
	return ok && !j.ret && j.to == pc
}

// callSite é a chamada que volta para ret.
func (t *Tracer) callSite(ret uint64) uint64 {
	if t.is32() {
		if op, err := t.e.ReadU16(ret - 2); err == nil && op&0xff87 == 0x4780 { // BLX de um registrador, em Thumb
			return ret - 2
		}
	}
	return ret - 4
}

// cpuRead32 é uma leitura do coprocessador 15, com o nome que o ARM dá e os registradores que a recebem.
func cpuRead32(op uint32) (name, what string, rd []int, ok bool) {
	switch {
	case op&0x0ff00f00 == 0x0c500f00: // MRRC, de 64 bits
		rd = []int{int(op >> 12 & 15), int(op >> 16 & 15)}
		switch [2]uint32{op & 15, op >> 4 & 15} {
		case [2]uint32{14, 0}:
			return "cntpct", "relógio do processador", rd, true
		case [2]uint32{14, 1}:
			return "cntvct", "relógio do processador", rd, true
		}
		return fmt.Sprintf("cp15 %d, c%d", op>>4&15, op&15), "", rd, true
	case op&0x0f100f10 == 0x0e100f10: // MRC
		rd = []int{int(op >> 12 & 15)}
		opc1, crn, crm, opc2 := op>>21&7, op>>16&15, op&15, op>>5&7
		switch [4]uint32{opc1, crn, crm, opc2} {
		case [4]uint32{0, 0, 0, 0}:
			return "midr", "modelo do processador", rd, true
		case [4]uint32{0, 0, 0, 1}:
			return "ctr", "tamanho das linhas de cache", rd, true
		case [4]uint32{0, 0, 0, 5}:
			return "mpidr", "núcleo em uso", rd, true
		case [4]uint32{0, 9, 13, 0}:
			return "pmccntr", "contador de ciclos", rd, true
		case [4]uint32{0, 14, 0, 0}:
			return "cntfrq", "frequência do relógio", rd, true
		case [4]uint32{0, 13, 0, 2}, [4]uint32{0, 13, 0, 3}: // onde ficam as variáveis de cada thread
			return "", "", nil, false
		}
		return fmt.Sprintf("cp15 %d, c%d, c%d, %d", opc1, crn, crm, opc2), "", rd, true
	}
	return "", "", nil, false
}

// ---- kernel

var schedSyscalls32 = map[uint64]string{1: "exit", 240: "futex", 162: "nanosleep", 265: "clock_nanosleep", 158: "sched_yield"}

// syscall32 põe os parâmetros no lugar em que ficam em 64 bits: o gonidbg escreve o nome da chamada de 64 que faz o mesmo,
// mas nos registradores estão os da que a .so pediu. As que faltam aqui não precisam: o texto do gonidbg já diz tudo.
func (t *Tracer) syscall32(name string, a [6]uint64) (string, [6]uint64) {
	const cwd = 0xffffff9c
	pair := func(i int) uint64 { return a[i] | a[i+1]<<32 } // um número de 64 bits ocupa dois
	switch t.hook.Reg(7) {
	case 5, 85, 15: // open, readlink, chmod
		a = [6]uint64{cwd, a[0], a[1], a[2]}
	case 8: // creat
		a = [6]uint64{cwd, a[0], 0o1101, a[1]}
	case 195, 196: // stat64, lstat64
		a = [6]uint64{cwd, a[0], a[1]}
	case 38: // rename
		a = [6]uint64{cwd, a[0], cwd, a[1]}
	case 289, 291: // send, recv
		a[4], a[5] = 0, 0
	case 180, 181: // pread64, pwrite64
		a[3] = pair(4)
	case 194: // ftruncate64
		a[1] = pair(2)
	case 19: // lseek
		a[1] = uint64(int64(int32(a[1])))
	case 140: // _llseek
		return "lseek", [6]uint64{a[0], a[1]<<32 | a[2], a[4]}
	case 221:
		return "fcntl", a
	case 266, 267: // statfs64, fstatfs64: o tamanho vem antes do destino
		return map[bool]string{true: "statfs", false: "fstatfs"}[t.hook.Reg(7) == 266], [6]uint64{a[0], a[2]}
	case 239:
		return "sendfile", a
	}
	return name, a
}

// ---- o que não rodou

// direct32 procura, no código que não rodou, os pedidos diretos ao kernel e as leituras do processador. A .so não diz
// onde há código Thumb, código ARM ou dados: um SVC só conta se o número da chamada é posto em r7 logo antes.
func (t *Tracer) direct32(m *emulator.Module, cm *codeMap, r *Report) {
	code := make([]byte, m.Size())
	for a := uint64(0); a < m.Size(); a += 0x1000 {
		if !executable(m, m.Base+a) {
			continue
		}
		if page, err := t.e.ReadBytes(m.Base+a, min(0x1000, m.Size()-a)); err == nil {
			copy(code[a:], page)
		}
	}
	half := func(at int) uint32 {
		if at < 0 || at+2 > len(code) {
			return 0
		}
		return uint32(binary.LittleEndian.Uint16(code[at:]))
	}
	word := func(at int) uint32 { return half(at) | half(at+2)<<16 }
	for at := 0; at+2 <= len(code); at += 2 {
		if cm.exec[at/2] || !executable(m, m.Base+uint64(at)) {
			continue
		}
		where := t.where(m.Base + uint64(at))
		first := half(at)
		switch arm := word(at); {
		case first == 0xdf00 && numberInR7(at, half), at%4 == 0 && arm == 0xef000000 && numberInR7ARM(at, word):
			r.Gaps.SVC = append(r.Gaps.SVC, where)
		case at%4 == 0 && arm>>28 == 14 && isCPURead32(arm):
			name, _, _, _ := cpuRead32(arm)
			r.Gaps.MRS = append(r.Gaps.MRS, where+" "+name)
			at += 2 // a segunda metade não começa outra instrução
		case isCPURead32(first<<16 | half(at+2)):
			name, _, _, _ := cpuRead32(first<<16 | half(at+2))
			r.Gaps.MRS = append(r.Gaps.MRS, where+" "+name)
			at += 2
		}
	}
}

// isCPURead32 só aceita as leituras que têm nome: entre os dados, as outras apareceriam por acaso.
func isCPURead32(op uint32) bool {
	return op>>28 == 14 && (op&0x0fff0f1f == 0x0e100f10 || op&0x0ff00fef == 0x0c500f0e || op&0x0fff0fff == 0x0e190f1d || op&0x0fff0fff == 0x0e1e0f10)
}

func numberInR7(at int, half func(int) uint32) bool {
	for back := 2; back <= 16; back += 2 {
		op := half(at - back)
		if op == 0xdf00 || op == 0x4770 || op>>8 == 0xbd {
			return false // outro pedido, ou o fim de uma função: o número de antes não é para este
		}
		if op>>8 == 0x27 || op>>8 == 0x4f || op>>8 == 0x9f || op&0xff87 == 0x4607 || // movs, ldr, ldr da pilha, mov
			(op == 0xf04f || op&0xfbf0 == 0xf240) && half(at-back+2)>>8&15 == 7 { // mov.w, movw
			return true
		}
	}
	return false
}

func numberInR7ARM(at int, word func(int) uint32) bool {
	for back := 4; back <= 32; back += 4 {
		op := word(at - back)
		if op == 0xef000000 || op == 0xe12fff1e {
			return false
		}
		if op>>12&15 == 7 && (op&0x0fff0000 == 0x03a00000 || op&0x0ff00000 == 0x03000000 || op&0x0fff0ff0 == 0x01a00000 || op&0x0f7f0000 == 0x051f0000) {
			return true
		}
	}
	return false
}
