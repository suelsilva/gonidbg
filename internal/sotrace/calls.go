package sotrace

import (
	"maps"
	"slices"
	"strings"

	"github.com/suelsilva/gonidbg/emulator"
)

// openCall é uma chamada para fora da .so que ainda não voltou.
type openCall struct {
	ev      *Event
	occ     *Occurrence // a ocorrência ordenada desta chamada, para o resultado cair nela na volta
	fn      funcSpec
	args    [8]uint64
	reals   [8]uint64 // D0 a D7
	sp      uint64
	stub    bool      // função que o gonidbg não tem
	outside bool      // volta para fora de qualquer módulo: foi a última coisa que o método fez
	leaves  bool      // de noReturn
	snaps   []argSnap // conteúdo dos ponteiros recebidos, para ver o que a função gravou
}

// noReturn são as funções que nunca voltam para quem chamou. O tratamento de uma exceção pode começar bem no endereço de
// volta do throw, e pareceria a volta dele.
var noReturn = map[string]bool{
	"__cxa_throw": true, "__cxa_rethrow": true, "_Unwind_Resume": true, "longjmp": true, "_longjmp": true, "siglongjmp": true,
	"__cxa_end_cleanup": true, "abort": true, "exit": true, "_exit": true, "__stack_chk_fail": true, "pthread_exit": true,
}

// openCalls guarda as chamadas abertas pelo endereço para onde voltam. Um endereço pode ter várias: de threads ou níveis
// de recursão diferentes, que se distinguem pelo SP, ou em cadeia, quando uma função termina chamando outra e as duas
// voltam juntas.
type openCalls struct {
	byReturn map[uint64][]*openCall
	outside  int
}

func newOpenCalls() openCalls { return openCalls{byReturn: map[uint64][]*openCall{}} }

func (o *openCalls) push(lr uint64, c *openCall) {
	if c.outside {
		o.outside++
	}
	o.byReturn[lr] = append(o.byReturn[lr], c)
}

// take tira e devolve as que voltam para lr com este SP. Serve à volta e ao ponto de chamada que vai rodar de novo: nesse
// caso, as que ainda estavam abertas ali saíram por longjmp ou exceção e não voltam mais.
func (o *openCalls) take(lr, sp uint64) []*openCall {
	list := o.byReturn[lr]
	if len(list) == 0 {
		return nil
	}
	var taken, keep []*openCall
	for _, c := range list {
		if c.sp != sp {
			keep = append(keep, c)
			continue
		}
		taken = append(taken, c)
		if c.outside {
			o.outside--
		}
	}
	if len(keep) == 0 {
		delete(o.byReturn, lr)
	} else {
		o.byReturn[lr] = keep
	}
	return taken
}

// takeAll tira e devolve todas, numa ordem que não muda de uma execução para outra.
func (o *openCalls) takeAll() []*openCall {
	var all []*openCall
	for _, lr := range slices.Sorted(maps.Keys(o.byReturn)) {
		all = append(all, o.byReturn[lr]...)
	}
	*o = newOpenCalls()
	return all
}

// abandon fecha chamadas que não vão mais voltar.
func (t *Tracer) abandon(calls []*openCall) {
	for _, c := range calls {
		if !c.stub { // de uma que o gonidbg não tem, o nome só apareceria na volta
			t.log.resultOf(c.ev, c.occ, "não voltou")
		}
	}
}

func (t *Tracer) push(lr uint64, c *openCall) {
	c.outside = t.e.ModuleAt(lr) == nil
	t.calls.push(lr, c)
}

func (t *Tracer) open(h *emulator.Hook, name, lib string, lr, sp uint64, at string) {
	f, known := funcs[name]
	if m := t.e.FindModule(lib); known && lib != "" && m != nil && !isSystem(m) && !strings.HasPrefix(name, "_Z") {
		f, known = funcSpec{}, false // uma biblioteca do app pode dar a uma função o nome de outra da libc
	}
	p := &openCall{fn: f, sp: sp, args: t.readArgs(h, sp), reals: t.readReals(h), leaves: noReturn[name]}
	p.snaps = t.snapshotArgs(p.args, sp, f)
	kind, label := f.kind, name
	if !known {
		kind = KindOther
		if lib != "" && lib != "libc.so" {
			label = lib + "!" + name
		}
	}
	// "outros parâmetros" é um resumo só para o relatório agregado de texto; quando guardamos a ordem ou o -linha, a
	// ocorrência precisa dos parâmetros de verdade, então aqui os calculamos sempre que algum desses está ligado.
	args := otherArgs
	if known {
		args = t.formatArgs(f, p.args, p.reals)
	} else if t.log.timeline != nil || t.log.wantOcc || !t.log.full(label) {
		args = t.rawArgs(p.args) + t.guessReals(p.reals)
	}
	p.ev = t.log.add(kind, label, args, at, StatusOK)
	p.occ = t.log.lastOcc()
	t.push(lr, p)
}

// readArgs lê os parâmetros inteiros. Em 32 bits são quatro registradores e, depois, a pilha.
func (t *Tracer) readArgs(h *emulator.Hook, sp uint64) (a [8]uint64) {
	for i := range a {
		if t.is32() && i >= 4 {
			v, _ := t.e.ReadU32(sp + 4*uint64(i-4))
			a[i] = uint64(v)
			continue
		}
		a[i] = h.Arg(i)
	}
	return a
}

// readReals lê os parâmetros reais, que em 32 bits vão junto dos inteiros.
func (t *Tracer) readReals(h *emulator.Hook) (d [8]uint64) {
	if t.is32() {
		return d
	}
	for i := range d {
		d[i] = h.FReg(i)
	}
	return d
}

// closeCalls completa com o resultado, que está em r, as chamadas que voltam para pc.
func (t *Tracer) closeCalls(h *emulator.Hook, pc, sp uint64, r [2]uint64) {
	for _, p := range t.calls.take(pc, sp) {
		if p.leaves {
			t.abandon([]*openCall{p})
			continue
		}
		ret, d0 := r[0], h.FReg(0)
		if t.is32() { // um real, ou um número de 64 bits, volta em r0 e r1
			d0 = ret | r[1]<<32
		}
		t.lastD = t.readReals(h)
		// O que uma função desconhecida devolve pode estar em X0 ou, se for real, em D0.
		real := ""
		if v, ok := GuessReal(d0); ok && !t.is32() && d0 != p.reals[0] {
			real = ", d0=" + v
		}
		wrote := t.diffWrites(p)
		switch {
		case p.stub:
			seen := false
			for name, n := range t.e.StubHits() {
				if n > t.stubHits[name] {
					args := t.rawArgs(p.args)
					if f, ok := funcs[name]; ok {
						args = t.formatArgs(f, p.args, p.reals)
					}
					ev := t.log.add(KindUnknown, name, args, p.ev.Caller, StatusMissing)
					ev.setWrote(wrote)
					t.log.result(ev, "0")
					if occ := t.log.lastOcc(); occ != nil {
						occ.Wrote = wrote
					}
					t.stubHits[name], seen = n, true
				}
			}
			if !seen { // melhor uma linha sem nome que uma chamada perdida
				ev := t.log.add(KindOther, "função sem nome atendida pelo gonidbg", t.rawArgs(p.args), p.ev.Caller, StatusOK)
				ev.setWrote(wrote)
				t.log.result(ev, t.raw(ret))
				if occ := t.log.lastOcc(); occ != nil {
					occ.Wrote = wrote
				}
			}
		case p.fn.known() && (p.ev.Args != otherArgs || t.log.timeline != nil || t.log.wantOcc || len(wrote) > 0):
			// Numa função conhecida o que ela devolve já sai decodificado; o "gravou" seria o mesmo em hexadecimal.
			res, status := t.formatResult(p.fn, p.args, ret, d0)
			if p.fn.kind == KindProp && status == StatusOK && t.defaultProperty(p.ev.Name, p.args) {
				status = StatusDefault
			}
			if p.fn.kind == KindSensor && ret != 0 && describesDevice(p.ev.Name) {
				status = StatusDefault
			}
			p.ev.setWrote(wrote)
			p.ev.Status = status // antes do resultOf, para a ocorrência levar o status certo
			t.log.resultOf(p.ev, p.occ, res)
			if p.occ != nil {
				p.occ.Wrote = wrote
			}
		case !p.fn.known() && (p.ev.Args != otherArgs || t.log.timeline != nil || t.log.wantOcc || len(wrote) > 0):
			p.ev.setWrote(wrote)
			t.log.resultOf(p.ev, p.occ, t.raw(ret)+real)
			if p.occ != nil {
				p.occ.Wrote = wrote
			}
		}
	}
}

// defaultProperty diz se a propriedade que a .so acabou de receber é a que vem com o gonidbg.
func (t *Tracer) defaultProperty(fn string, a [8]uint64) bool {
	at := a[0]
	if fn == "__system_property_read" {
		at = a[1]
	}
	name, ok := t.text(at)
	if !ok || strings.HasPrefix(fn, "__system_property_foreach") {
		return false
	}
	if t.cfg.Answers != nil {
		if v, ok := t.cfg.Answers.Properties[name]; ok && v != fillMe {
			return false
		}
	}
	return true
}
