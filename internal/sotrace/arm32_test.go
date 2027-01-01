package sotrace

import (
	"testing"

	"github.com/suelsilva/gonidbg/emulator"
)

// TestJumpsLikeTheProcessor compara, a cada instrução, o que o sotrace diz do desvio com o que o processador fez logo depois.
func TestJumpsLikeTheProcessor(t *testing.T) {
	const so = "testdata/arm32/jumps.so"
	e, err := emulator.New(emulator.Config{ABI: abiOf(so)})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	tr := &Tracer{e: e, ptr: 4}
	var last struct { // a instrução anterior e o que se esperava dela
		pc, next, lr uint64
		op           uint32
		jump         jump
		ok, runs     bool
		valid        bool
	}
	taken := map[bool]int{}
	if _, err := e.HookRange(1, 0, func(h *emulator.Hook, pc uint64) {
		tr.prev, tr.now = tr.now, h.PC()
		if last.valid && t.Failed() {
			return
		}
		if last.valid {
			lr := h.LR() &^ 1
			switch {
			case last.ok && last.jump.to != pc:
				t.Errorf("0x%x (%08x): foi para 0x%x, e o previsto era 0x%x", last.pc, last.op, pc, last.jump.to)
			case last.ok && last.jump.sp != h.SP():
				t.Errorf("0x%x (%08x): a pilha ficou em 0x%x, e o previsto era 0x%x", last.pc, last.op, h.SP(), last.jump.sp)
			case last.ok && last.jump.link != 0 && last.jump.link != lr, last.ok && last.jump.link == 0 && last.lr != lr:
				t.Errorf("0x%x (%08x): a volta é 0x%x, e o previsto era 0x%x", last.pc, last.op, lr, last.jump.link)
			case last.ok && last.jump.ret && last.jump.r != [2]uint64{h.Reg(0), h.Reg(1)}:
				t.Errorf("0x%x (%08x): r0 e r1 ficaram em 0x%x e 0x%x, e o previsto era %x", last.pc, last.op, h.Reg(0), h.Reg(1), last.jump.r)
			case !last.runs && pc != last.next:
				t.Errorf("0x%x (%08x): a condição valia, e o previsto era que não", last.pc, last.op)
			case !last.ok && last.runs && pc != last.next && !staysInside(last.op, tr.prev&1 != 0):
				t.Errorf("0x%x (%08x): foi para 0x%x, e não se viu desvio", last.pc, last.op, pc)
			}
			if last.ok {
				taken[tr.prev&1 != 0]++
				if j := last.jump; j.direct && tr.jumpedTo(h, pc) == j.ret {
					t.Errorf("0x%x (%08x): confundiu o desvio com uma volta", last.pc, last.op)
				}
			}
		}
		if got := (&pendingMRS{rd: []int{0, 1}}).value(h); got != h.Reg(0)|h.Reg(1)<<32 {
			t.Errorf("r0 e r1 juntos deram 0x%x", got)
		}
		thumb := tr.now&1 != 0
		op, size := tr.insn32(pc, thumb)
		last.pc, last.next, last.lr, last.op, last.valid = pc, pc+size, h.LR()&^1, op, true
		last.runs = runs32(op, thumb, uint32(h.Reg(33)))
		last.jump, last.ok = tr.jumpAt(h, pc)
		if e.ModuleAt(pc) == nil || last.ok && e.ModuleAt(last.jump.to) == nil {
			last.valid = false // a volta para o gonidbg, e os pedidos que ele atende
		}
	}); err != nil {
		t.Fatal(err)
	}
	m, err := e.LoadLibrary(so)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]uint64{"arm_jumps": 28, "thumb_jumps": 30} {
		last.valid = false
		if got, err := e.CallFunc(m.Base + m.Img.Exports[name]); err != nil || got != want {
			t.Errorf("%s: deu %d (%v), e são %d", name, got, err, want)
		}
	}
	if taken[false] < 150 || taken[true] < 250 {
		t.Errorf("poucos desvios conferidos: %v", taken)
	}
}

// TestConditions confere a condição de uma instrução qualquer, que em Thumb vem do IT de antes dela.
func TestConditions(t *testing.T) {
	const z, first, second = 1 << 30, 1 << 10, 1 << 11 // onde o CPSR guarda quantas faltam no IT
	for _, c := range []struct {
		op    uint32
		thumb bool
		cpsr  uint32
		want  bool
	}{
		{0xdf00, true, 0, true}, {0xdf00, true, second, false}, {0xdf00, true, second | z, true},
		{0xdf00, true, first, false}, {0xdf00, true, 1 << 26, false}, {0xdf00, true, 1 << 25, false}, // itt, ittt e itttt eq
		{0xdf00, true, 1<<12 | second, true}, {0xdf00, true, 1<<12 | second | z, false}, {0xdf00, true, 0xe<<12 | second, true}, // ne e al
		{0x0f000000, false, 0, false}, {0x0f000000, false, z, true}, {0x1f000000, false, z, false}, {0xef000000, false, 0, true}, {0xfa000000, false, 0, true},
	} {
		if got := runs32(c.op, c.thumb, c.cpsr); got != c.want {
			t.Errorf("%+v: deu %v", c, got)
		}
	}
}

// staysInside reconhece os desvios que jump32 deixa de lado de propósito, porque não saem da função: os condicionais curtos
// do Thumb e as tabelas de switch.
func staysInside(op uint32, thumb bool) bool {
	if thumb {
		return op>>12 == 13 || op&0xfffff500 == 0xb100 || op&0xffffff87 == 0x4487 || op&0xfff0ffe0 == 0xe8d0f000 // B condicional, CBZ, ADD pc, TBB
	}
	return op&0x0fe0f010 == 0x0080f000 || op&0x0c50f000 == 0x0410f000 // ADD pc, LDR pc com outro deslocamento
}
