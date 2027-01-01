package sotrace

import (
	"fmt"
	"strings"

	"github.com/suelsilva/gonidbg/emulator"
)

type pendingMRS struct {
	ev *Event
	rd []int  // quem recebe o valor; dois em 32 bits, quando ele tem 64
	pc uint64 // a instrução seguinte
}

func (p *pendingMRS) value(h *emulator.Hook) (v uint64) {
	for i, rd := range p.rd {
		v |= h.Reg(rd) << (32 * i)
	}
	return v
}

// jump é um desvio que pode sair da função.
type jump struct {
	to, link uint64    // link é para onde uma chamada volta; 0 se não é uma chamada
	ret      bool      // tem a forma de uma volta
	direct   bool      // o destino está na própria instrução
	veneer   bool      // usa o registrador que só a PLT e os trampolins do linker usam
	sp       uint64    // a pilha depois dele
	r        [2]uint64 // os dois registradores do resultado depois dele
}

// jump64 interpreta a instrução como um desvio.
func jump64(h *emulator.Hook, pc uint64, op uint32) (j jump, ok bool) {
	j.sp, j.r = h.SP(), [2]uint64{h.Reg(0), h.Reg(1)}
	reg := func() uint64 { return h.Reg(int(op >> 5 & 31)) }
	switch {
	case op&0xfc000000 == 0x94000000, op&0xfc000000 == 0x14000000: // BL, B
		j.to, j.direct = uint64(int64(pc)+int64(int32(op<<6)>>6)*4), true
		if op>>31 == 1 {
			j.link = pc + 4
		}
	case op&0xfffffc1f == 0xd63f0000: // BLR
		j.to, j.link = reg(), pc+4
	case op&0xfffffc1f == 0xd61f0000: // BR
		j.to, j.veneer = reg(), op>>6&15 == 8 // X16 ou X17
	case op&0xfffffc1f == 0xd65f0000: // RET
		j.to, j.ret = reg(), true
	default:
		return j, false
	}
	return j, true
}

// jumpAt interpreta a instrução em pc, que está para rodar.
func (t *Tracer) jumpAt(h *emulator.Hook, pc uint64) (jump, bool) {
	if !t.is32() {
		op, err := t.e.ReadU32(pc)
		if err != nil {
			return jump{}, false
		}
		return jump64(h, pc, op)
	}
	thumb := t.now&1 != 0
	op, size := t.insn32(pc, thumb)
	if size == 0 || !runs32(op, thumb, uint32(h.Reg(33))) {
		return jump{}, false
	}
	return t.jump32(h, pc, op, size, thumb)
}

// onInsn roda antes de cada instrução.
func (t *Tracer) onInsn(h *emulator.Hook, pc uint64) {
	t.hook = h
	if t.is32() {
		t.prev, t.now = t.now, h.PC()
	}
	if p := t.mrs; p != nil { // a leitura do processador já terminou: pega o valor
		t.mrs = nil
		if pc == p.pc {
			if p.rd[0] < 31 {
				t.log.result(p.ev, fmt.Sprintf("0x%x", p.value(h)))
			}
		}
	}
	r := t.rangeOf(pc)
	t.pc, t.inOurs = pc, r.ours
	if !r.ours {
		t.left, t.directSVC = true, false
		if name, ok := t.watch[pc]; ok {
			// As da própria .so já foram anotadas na saída, e uma função chamar outra da mesma biblioteca é assunto dela.
			lr := t.plain(h.LR())
			if from := t.e.ModuleAt(lr); from != nil && isSystem(from) && from != t.e.ModuleAt(pc) && from.Name != "libc.so" {
				t.open(h, name, "", lr, h.SP(), t.where(lr))
			}
		}
		t.landed(h, pc)
		if t.calls.outside > 0 {
			// A última coisa do método foi chamar esta função. O compilador troca isso por um desvio, e ela volta direto
			// para o gonidbg, sem passar por mais nenhuma instrução da .so: o resultado só pode ser lido na volta dela.
			if j, ok := t.jumpAt(h, pc); ok && j.ret && t.e.ModuleAt(j.to) == nil {
				t.closeCalls(h, j.to, j.sp, j.r)
			}
		}
		return
	}
	if t.left || r.mod != t.mod { // voltou de fora, ou de uma biblioteca que veio junto
		t.left, t.mod = false, r.mod
		t.landed(h, pc)
	}
	size := uint64(4)
	t.directSVC = false
	if t.is32() {
		op, n := t.insn32(pc, t.now&1 != 0)
		if n == 0 {
			return
		}
		size = n
		if runs32(op, t.now&1 != 0, uint32(h.Reg(33))) {
			if isSVC32(op, n, t.now&1 != 0) {
				t.onDirectSVC(h, pc)
			} else if name, what, rd, ok := cpuRead32(op); ok && n == 4 && op>>28 != 15 {
				t.mrs = &pendingMRS{t.log.add(KindCPU, name, what, t.where(pc), StatusOK), rd, pc + n}
			}
		}
	} else if op, err := t.e.ReadU32(pc); err != nil {
		return
	} else if isSVC(op) {
		t.onDirectSVC(h, pc)
	} else if op&0xfff00000 == 0xd5300000 {
		t.onMRS(pc, op)
	}
	if cm := t.codeOf(r.mod); cm != nil {
		mark(cm.exec, pc-r.lo, size, cm.unit)
	}
	j, ok := t.jumpAt(h, pc)
	if !ok {
		return
	}
	t.onInner(r, pc, j)
	lr := t.plain(h.LR())
	if j.ret && !t.isEntry(j.to) { // código ofuscado também usa a volta como chamada
		// Aqui volta também a função de fora que terminou chamando uma nossa: quem retorna por ela é a nossa.
		t.closeCalls(h, j.to, j.sp, j.r)
		return
	}
	if j.link != 0 {
		lr = j.link
		t.abandon(t.calls.take(lr, h.SP()))
	}
	if j.direct {
		t.jump = [2]uint64{pc, j.to}
	} else if t.is32() && j.veneer && pc-t.jump[1] < pltEntry && j.to >= r.lo && j.to < r.hi {
		t.jump[1] = j.to // um trampolim do linker: quem desviou foi a instrução de antes
	}
	t.onBranch(h, pc, j, lr)
}

// landed completa as chamadas que voltaram para pc. Depois de um RET, o LR ainda é o próprio pc (em 32 bits, ver
// jumpedTo). Se não for, a execução chegou aqui de outro jeito: quando a última instrução de uma função chama algo que
// nunca volta, como abort ou o throw do C++, o endereço de volta é o começo da função seguinte, que pode rodar por conta
// própria.
func (t *Tracer) landed(h *emulator.Hook, pc uint64) {
	if t.is32() && !t.jumpedTo(h, pc) || !t.is32() && h.LR() == pc {
		t.closeCalls(h, pc, h.SP(), [2]uint64{h.Reg(0), h.Reg(1)})
	}
}

// isSVC reconhece o pedido direto ao kernel. O número junto da instrução não muda nada para o kernel, e há .so que o
// troca só para fugir de quem procura por SVC #0.
func isSVC(op uint32) bool { return op&0xffe0001f == 0xd4000001 }

// isEntry diz se o endereço é o começo de uma função de fora, e não a volta de uma chamada.
func (t *Tracer) isEntry(a uint64) bool {
	if a >= stubLo && a < stubHi {
		return true
	}
	m := t.e.ModuleAt(a)
	return m != nil && m != t.last.mod && t.exports(m)[a-m.Base] != ""
}

// pltEntry é o tamanho máximo de uma entrada da PLT.
const pltEntry = 24

// onBranch anota o desvio quando ele sai do código da .so.
func (t *Tracer) onBranch(h *emulator.Hook, pc uint64, j jump, lr uint64) {
	to := j.to
	if to >= t.last.lo && to < t.last.hi { // o caso comum: continua no mesmo módulo
		return
	}
	saved := t.last
	r := t.rangeOf(to)
	t.last = saved
	if r.ours && (r.mod == nil || t.last.mod == nil) {
		if r.mod == nil && t.last.mod != nil && to < 0xffffff00 {
			t.log.add(KindMemory, "rodou código gerado na memória", fmt.Sprintf("página 0x%x", to&^0xfff), t.where(pc), StatusOK)
		}
		return
	}
	if r.mod == t.main {
		return // uma biblioteca chamou de volta uma função da .so: não é um pedido dela
	}
	// Pela PLT quem chamou de verdade é a instrução antes do retorno ou, na última chamada do método, o desvio até a PLT.
	caller := pc
	if j.link == 0 && t.e.ModuleAt(lr) != nil {
		caller = t.callSite(lr)
	} else if j.link == 0 && pc-t.jump[1] < pltEntry {
		caller = t.jump[0]
	}
	at := t.where(caller)
	t.lastCaller = at
	switch {
	case t.jniStubs[to]:
		return // anotado por onJNILine e jniRecorder, já com os nomes
	case t.vmStubs[to] != "":
		t.log.add(KindJava, "JavaVM->"+t.vmStubs[to], "", at, StatusOK)
	case t.hostStubs[to] != "":
		t.open(h, t.hostStubs[to], "", lr, j.sp, at)
	case to >= stubLo && to < stubHi:
		p := &openCall{sp: j.sp, stub: true, args: t.readArgs(h, j.sp), reals: t.readReals(h)}
		p.snaps = t.snapshotArgs(p.args, j.sp, funcSpec{})
		p.ev = &Event{Caller: at}
		// A ocorrência só nasce quando o nome aparecer (no closeCalls), então aqui ela ainda não existe.
		t.push(lr, p)
	case r.mod == nil: // as rotinas que o kernel empresta a todo processo de 32 bits
	default:
		name := t.exports(r.mod)[to-r.mod.Base]
		if name == "" {
			name = strings.TrimPrefix(strings.TrimSuffix(t.e.NearestSym(to), "+0x0"), r.mod.Name)
			name = strings.TrimPrefix(name, "!")
		}
		t.open(h, name, r.mod.Name, lr, j.sp, at)
	}
}

// Chamadas ao kernel que o gonidbg resolve no escalonador e, por isso, não passam pelo Strace.
var schedSyscalls = map[uint64]string{93: "exit", 98: "futex", 101: "nanosleep", 115: "clock_nanosleep", 124: "sched_yield"}

func (t *Tracer) onDirectSVC(h *emulator.Hook, pc uint64) {
	t.directSVC, t.lastCaller = true, t.where(pc)
	name := schedSyscalls[h.Reg(8)]
	if t.is32() {
		name = schedSyscalls32[h.Reg(7)]
	}
	if name != "" {
		t.log.add(KindKernel, name, "direto, sem passar pela libc", t.lastCaller, StatusOK)
	}
}

func (t *Tracer) onMRS(pc uint64, op uint32) {
	name := fmt.Sprintf("registrador 0x%x", op>>5&0x7fff)
	if d, err := t.e.Disasm(pc, 1); err == nil && len(d) == 1 {
		if _, reg, ok := strings.Cut(d[0].Text, ","); ok {
			name = strings.TrimSpace(reg)
		}
	}
	if routineRegister(name) {
		return
	}
	args := cpuRegisters[strings.ToLower(name)]
	ev := t.log.add(KindCPU, name, args, t.where(pc), StatusOK)
	t.mrs = &pendingMRS{ev: ev, rd: []int{int(op & 31)}, pc: pc + 4}
}

// routineRegister separa o que todo programa compilado lê o tempo todo e não diz nada do aparelho.
func routineRegister(name string) bool {
	switch strings.ToLower(name) {
	case "tpidr_el0", "tpidrro_el0", "nzcv", "fpcr", "fpsr":
		return true
	}
	return false
}
