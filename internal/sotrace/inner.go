package sotrace

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// InnerKind diz como a .so foi de um lugar a outro dela mesma.
type InnerKind string

const (
	InnerCall       InnerKind = "chamada"           // o destino está na própria instrução: qualquer desmontador mostra
	InnerComputed   InnerKind = "chamada calculada" // o destino estava num registrador: só rodando se sabe
	InnerJump       InnerKind = "desvio calculado"  // idem, sem guardar para onde voltar; um switch também faz isso
	InnerFakeReturn InnerKind = "volta disfarçada"  // um RET para onde nenhuma chamada tinha de voltar
)

// Inner é uma chamada ou um desvio dentro da .so, com quantas vezes aconteceu.
type Inner struct {
	From  string    `json:"de"`
	To    string    `json:"para"`
	Name  string    `json:"nome,omitempty"` // o da função no destino, se a .so o traz
	Kind  InnerKind `json:"tipo"`
	Count int       `json:"vezes"`
}

type innerKey struct {
	from, to uint64
	kind     InnerKind
}

// maxInner limita os pares de origem e destino guardados.
const maxInner = 200_000

// innerMap conta o que acontece dentro da .so.
type innerMap struct {
	count map[innerKey]int
	cut   int             // passaram de maxInner
	backs map[uint64]bool // para onde as chamadas dela voltam
	open  innerKey        // a última chamada, enquanto pode estar num trampolim do linker
	hop   uint64          // onde ela está: o destino ou, num trampolim que leva a outro, o seguinte; 0 se já passou
	arm   uint64          // em 32 bits, onde continua um trampolim que trocou de Thumb para ARM
	hops  map[uint64]bool // o que já se sabe de cada endereço: é um trampolim?
}

func newInnerMap() innerMap {
	return innerMap{count: map[innerKey]int{}, backs: map[uint64]bool{}, hops: map[uint64]bool{}}
}

func (m *innerMap) add(k innerKey) {
	if _, ok := m.count[k]; !ok && len(m.count) >= maxInner {
		m.cut++
		return
	}
	m.count[k]++
}

// drop desfaz o último add de k.
func (m *innerMap) drop(k innerKey) {
	if n, ok := m.count[k]; !ok {
		m.cut--
	} else if n == 1 {
		delete(m.count, k)
	} else {
		m.count[k] = n - 1
	}
}

// inside diz se to é código da própria .so, o que inclui o que ela gera na memória.
func (t *Tracer) inside(r modRange, to uint64) bool {
	if to >= r.lo && to < r.hi {
		return true
	}
	if to >= 0xffffff00 { // por onde se volta ao gonidbg
		return false
	}
	saved := t.last
	o := t.rangeOf(to)
	t.last = saved
	return o.ours && (o.mod == nil || r.mod == nil)
}

// onInner anota o desvio j, que está para acontecer em pc, se ele ficar dentro da .so.
//
// Para chamar uma função de fora, ou uma dela que outra biblioteca pode substituir, a .so passa por um trampolim: a PLT. A
// chamada é anotada com o destino de verdade e, se ele é de fora, sai daqui: ela já está entre os pedidos.
func (t *Tracer) onInner(r modRange, pc uint64, j jump) {
	m := &t.inner
	near := m.hop != 0 && pc-m.hop < pltEntry
	switch {
	case j.link != 0:
		m.hop = 0
		m.backs[j.link] = true
		if t.inside(r, j.to) {
			m.open = innerKey{pc, j.to, InnerCall}
			if !j.direct {
				m.open.kind = InnerComputed
			}
			m.add(m.open)
			m.hop = j.to
		}
	case j.direct: // um laço ou um if, que não interessam, ou um trampolim que leva à PLT
		if near && pc == m.arm {
			m.hop = j.to
		}
	case j.ret:
		m.hop = 0
		if !m.backs[j.to] && t.inside(r, j.to) {
			m.add(innerKey{pc, j.to, InnerFakeReturn})
		}
	case near && j.veneer && t.trampoline(m.hop):
		m.drop(m.open)
		if m.hop = 0; t.inside(r, j.to) {
			m.open.to, m.hop = j.to, j.to
			m.add(m.open)
		}
	case t.is32() && j.to == (pc&^3)+4: // BX PC, que só troca de Thumb para ARM
		m.arm = j.to
	case t.inside(r, j.to):
		m.hop = 0
		from := pc
		if j.veneer && pc-t.jump[1] < pltEntry && t.trampoline(t.jump[1]) {
			from = t.jump[0] // quem foi ao trampolim
		}
		m.open = innerKey{from, j.to, InnerJump}
		m.add(m.open)
		if j.veneer && t.trampoline(j.to) { // um trampolim leva a outro, e este ainda pode sair da .so
			m.hop = j.to
		}
	}
}

// trampoline reconhece, pelas primeiras instruções, o código que o linker gera só para levar a outro lugar. Uma função da
// .so que termina desviando por um desses registradores não é um.
func (t *Tracer) trampoline(a uint64) bool {
	is, known := t.inner.hops[a]
	if !known {
		is = t.looksLikeTrampoline(a)
		t.inner.hops[a] = is
	}
	return is
}

func (t *Tracer) looksLikeTrampoline(a uint64) bool {
	op, err := t.e.ReadU32(a)
	if !t.is32() {
		if err == nil && op == 0xd503245f { // BTI C
			op, err = t.e.ReadU32(a + 4)
		}
		// ADRP ou LDR de uma constante, em X16 ou X17.
		return err == nil && op&0x1e == 0x10 && (op&0x9f000000 == 0x90000000 || op&0xff000000 == 0x58000000)
	}
	if err != nil {
		var half uint16 // pode ser o fim da página
		if half, err = t.e.ReadU16(a); err != nil {
			return false
		}
		op = uint32(half)
	}
	switch {
	case op&0xfffff000 == 0xe28fc000, op&0xfffff000 == 0xe59fc000, op&0xfff0f000 == 0xe300c000: // ADD, LDR e MOVW em r12
		return true
	case op&0xff7ff000 == 0xe51ff000: // LDR pc, [pc, ...]
		return true
	}
	first, second := op&0xffff, op>>16
	return first == 0x4778 || // BX PC
		first&0xfbf0 == 0xf240 && second&0x8f00 == 0x0c00 || // MOVW r12
		first&0xff7f == 0xf85f && second>>12 == 15 // LDR.W pc, [pc, ...]
}

// Inner lista as chamadas internas: primeiro as que um desmontador não mostra e, em cada tipo, as mais repetidas.
func (t *Tracer) Inner() []Inner {
	rank := map[InnerKind]int{InnerComputed: 0, InnerFakeReturn: 1, InnerJump: 2, InnerCall: 3}
	keys := make([]innerKey, 0, len(t.inner.count))
	for k := range t.inner.count {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b innerKey) int {
		return cmp.Or(rank[a.kind]-rank[b.kind], t.inner.count[b]-t.inner.count[a], cmp.Compare(a.from, b.from), cmp.Compare(a.to, b.to))
	})
	out := make([]Inner, len(keys))
	for i, k := range keys {
		out[i] = Inner{From: t.where(k.from), To: t.where(k.to), Name: t.nameOf(k.to), Kind: k.kind, Count: t.inner.count[k]}
	}
	return out
}

// nameOf é o nome da função da .so que começa em a, ou vazio.
func (t *Tracer) nameOf(a uint64) string {
	m := t.e.ModuleAt(a)
	if m == nil {
		return ""
	}
	if name := t.exports(m)[a-m.Base]; name != "" {
		return name
	}
	name, ok := strings.CutSuffix(t.e.NearestSym(a), "+0x0")
	if !ok {
		return ""
	}
	_, name, _ = strings.Cut(name, "!")
	return name
}

// innerShown é quantas chamadas internas de cada tipo aparecem no texto.
const innerShown = 15

func (r *Report) writeInner(b *strings.Builder) {
	if len(r.Inner) == 0 {
		return
	}
	shown, pairs, times := map[InnerKind]int{}, map[InnerKind]int{}, map[InnerKind]int{}
	for _, c := range r.Inner {
		pairs[c.Kind]++
		times[c.Kind] += c.Count
	}
	fmt.Fprintf(b, "\n== CHAMADAS INTERNAS: %d ==\n", len(r.Inner))
	for i, c := range r.Inner {
		if shown[c.Kind]++; shown[c.Kind] == 1 {
			fmt.Fprintf(b, "  %s: %d (ao todo, %dx)\n", c.Kind, pairs[c.Kind], times[c.Kind])
		}
		if shown[c.Kind] <= innerShown {
			to := c.To
			if c.Name != "" {
				to += " " + c.Name
			}
			fmt.Fprintf(b, "    %s -> %s  x%d\n", c.From, to, c.Count)
		}
		if last := i == len(r.Inner)-1 || r.Inner[i+1].Kind != c.Kind; last && shown[c.Kind] > innerShown {
			fmt.Fprintf(b, "    ... e mais %d (todas no -json)\n", shown[c.Kind]-innerShown)
		}
	}
	if r.InnerCut > 0 {
		fmt.Fprintf(b, "  ... e mais %dx de outras, que não couberam\n", r.InnerCut)
	}
}
