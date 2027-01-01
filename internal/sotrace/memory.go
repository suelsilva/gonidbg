package sotrace

import (
	"encoding/binary"
	"fmt"
	"slices"
	"strings"

	"github.com/suelsilva/gonidbg/emulator"
)

// mem lê a memória da .so; ok é falso se o endereço não vale.
func (t *Tracer) mem(p, n uint64) ([]byte, bool) {
	if p == 0 || n > maxRead {
		return nil, false
	}
	b, err := t.e.ReadBytes(p, n)
	return b, err == nil && uint64(len(b)) == n
}

// maxValue é quanto de um valor vai para o relatório.
const maxValue = 2000

// maxRead é quanto de um trecho da memória é lido para o relatório.
const maxRead = 1 << 20

// bytes escreve um trecho da memória como texto, quando é texto, ou em hexadecimal.
func (t *Tracer) bytes(p, n uint64) string {
	if n == 0 {
		return "vazio"
	}
	b, ok := t.mem(p, min(n, maxRead))
	if !ok {
		return fmt.Sprintf("%d bytes em 0x%x", n, p)
	}
	s := describeBytes(b)
	if text := strings.TrimRight(string(b), "\x00"); isText(text) {
		s = quote(text)
		if zeros := len(b) - len(text); zeros > 0 {
			s += fmt.Sprintf(" e %d zeros", zeros)
		}
	}
	if n > maxRead {
		s += fmt.Sprintf(" (só o primeiro 1 MB de %d bytes)", n)
	}
	return s
}

// argSnap é a foto de um ponteiro recebido por uma função, tirada na entrada para comparar na saída.
type argSnap struct {
	arg    int
	addr   uint64
	before []byte
}

// codeMap marca o que foi executado e o que foi lido como dado, em unidades do menor tamanho de uma instrução.
type codeMap struct {
	mod        *emulator.Module
	unit       uint64
	exec, read []bool
	readers    map[string]int
}

// snapshotArgs tira a foto de cada parâmetro que aponta para uma área legível, para comparar na saída da função e
// mostrar o que ela gravou.
func (t *Tracer) snapshotArgs(args [8]uint64, sp uint64, f funcSpec) []argSnap {
	win := t.cfg.writeWindow()
	if win == 0 || f.known() && f.kind != KindOther {
		return nil // o que essas devolvem já sai decodificado pela sua descrição
	}
	var out []argSnap
	for i, a := range args {
		if f.known() && i >= len(f.args) || !f.known() && t.is32() && i >= 4 {
			break // sobra de outra chamada ou, na pilha, variáveis de quem chamou
		}
		if a < sp && sp-a < 1<<20 {
			continue // abaixo da pilha não há nada de ninguém: é onde a própria função vai pôr as variáveis dela
		}
		if b, ok := t.writable(a, win); ok {
			out = append(out, argSnap{arg: i, addr: a, before: b})
		}
	}
	return out
}

// writable lê uma janela de memória gravável da .so (fora do código e das tabelas do emulador), para a foto do snapshot.
func (t *Tracer) writable(addr, n uint64) ([]byte, bool) {
	if addr < 0x1000 || addr >= stubLo && addr < stubHi {
		return nil, false
	}
	if m := t.e.ModuleAt(addr); m != nil && executable(m, addr) {
		return nil, false // código não é o que a função "grava"
	}
	b, err := t.e.ReadBytes(addr, n)
	if err != nil {
		// Perto do fim de uma área, a janela inteira não cabe: tenta um pedaço menor.
		for n > 16 {
			n /= 2
			if b, err = t.e.ReadBytes(addr, n); err == nil {
				break
			}
		}
		if err != nil {
			return nil, false
		}
	}
	return b, true
}

// diffWrites compara as fotos dos ponteiros com o que há neles agora e descreve o que a função gravou. Quando a mesma
// gravação cabe na janela de dois ponteiros, vale o que aponta para mais perto dela.
func (t *Tracer) diffWrites(p *openCall) []string {
	type change struct {
		from, to uint64
		off, arg int
		text     string
	}
	var all []change
	for _, s := range p.snaps {
		after, err := t.e.ReadBytes(s.addr, uint64(len(s.before)))
		if err != nil || len(after) != len(s.before) {
			continue
		}
		lo, hi := 0, len(after)
		for lo < hi && after[lo] == s.before[lo] {
			lo++
		}
		for hi > lo && after[hi-1] == s.before[hi-1] {
			hi--
		}
		if lo == hi {
			continue // não mudou nada
		}
		where := fmt.Sprintf("parâmetro %d", s.arg+1)
		if lo > 0 {
			where += fmt.Sprintf(", a partir de +%d", lo)
		}
		all = append(all, change{s.addr + uint64(lo), s.addr + uint64(hi), lo, s.arg, where + ": " + describeBytes(after[lo:hi])})
	}
	var out []string
	for _, c := range all {
		if !slices.ContainsFunc(all, func(o change) bool {
			return o.arg != c.arg && o.from <= c.from && o.to >= c.to && (o.off < c.off || o.off == c.off && o.arg < c.arg)
		}) {
			out = append(out, c.text)
		}
	}
	return out
}

// mark marca as unidades que o trecho toca.
func mark(units []bool, off, size, unit uint64) {
	for i := off / unit; i <= (off+size-1)/unit && i < uint64(len(units)); i++ {
		units[i] = true
	}
}

func (t *Tracer) codeOf(m *emulator.Module) *codeMap {
	if m == nil {
		return nil
	}
	cm := t.code[m.Name]
	if cm == nil {
		unit := t.ptr / 2 // 4 bytes, ou 2 com o Thumb
		n := m.Size()/unit + 1
		cm = &codeMap{mod: m, unit: unit, exec: make([]bool, n), read: make([]bool, n), readers: map[string]int{}}
		t.code[m.Name] = cm
	}
	return cm
}

// onRead roda a cada leitura de memória; interessa a que lê código como se fosse dado.
func (t *Tracer) onRead(_ *emulator.Hook, addr uint64, size int) {
	if !t.inOurs || addr >= stubLo && addr < stubHi {
		return
	}
	m := t.e.ModuleAt(addr)
	if m == nil {
		return
	}
	if addr-m.Base < 0x40 {
		t.log.add(KindMemory, "leu o cabeçalho ELF de "+m.Name, "", t.where(t.pc), StatusOK)
		return
	}
	code := executable(m, addr)
	if m.Name == "libandroid.so" && !code {
		return // a lista de sensores, que ela dá para ler direto
	}
	if isSystem(m) {
		sym := t.e.NearestSym(addr)
		if strings.HasSuffix(sym, "!"+stackGuard+"+0x0") {
			return // a proteção da pilha, que em 32 bits o compilador lê daqui em quase toda função
		}
		name := "leu dados de " + sym
		if i := strings.LastIndex(sym, "+0x"); i > 0 && (code || strings.HasSuffix(sym, "+0x0")) {
			name = "leu dados de " + sym[:i]
			if code {
				name = "leu o código de " + sym[:i]
			}
		}
		ev := t.log.add(KindMemory, name, "", t.where(t.pc), StatusOK)
		if b, ok := t.mem(addr, uint64(size)); ok {
			slices.Reverse(b) // na ordem em que se lê um número
			t.log.result(ev, fmt.Sprintf("0x%x", b))
		}
		return
	}
	if !code {
		return
	}
	cm := t.codeOf(m)
	mark(cm.read, addr-m.Base, uint64(size), cm.unit)
	cm.readers[t.where(t.pc)]++
}

// onWrite roda a cada escrita de memória, só com -mem ligado; registra as que a própria .so faz nas suas variáveis
// globais (fora da pilha e do código). É o estado que uma lib de assinatura guarda entre um passo e outro.
func (t *Tracer) onWrite(_ *emulator.Hook, addr uint64, size int, value int64) {
	if !t.inOurs {
		return
	}
	m := t.e.ModuleAt(addr)
	if m == nil || isSystem(m) || executable(m, addr) {
		return
	}
	// O gancho roda antes da escrita: na memória ainda está o valor antigo.
	b := binary.LittleEndian.AppendUint64(nil, uint64(value))[:min(size, 8)]
	v := fmt.Sprintf("0x%x", uint64(value)&(1<<(8*uint(size))-1))
	if text := strings.TrimRight(string(b), "\x00"); len(text) > 2 && isText(text) {
		v = quote(text)
	}
	where := t.where(addr)
	if sym := t.e.NearestSym(addr); strings.Contains(sym, "!") {
		where = strings.TrimSuffix(sym, "+0x0")
	}
	t.log.result(t.log.add(KindMemWrite, "escreveu em "+where, fmt.Sprintf("%d bytes", size), t.where(t.pc), StatusOK), v)
}
