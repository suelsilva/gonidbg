package sotrace

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ReadOrdered lê um arquivo de ordem gravado antes (o baseline), para comparar.
func ReadOrdered(path string) ([]*Occurrence, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var occ []*Occurrence
	if err := json.Unmarshal(b, &occ); err != nil {
		return nil, fmt.Errorf("ler %s: %w", path, err)
	}
	if i := slices.Index(occ, nil); i >= 0 {
		return nil, fmt.Errorf("ler %s: o pedido %d está vazio", path, i+1)
	}
	return occ, nil
}

// AddressMark é como um baseline vindo de outra ferramenta escreve um endereço de memória: vale por qualquer endereço
// do emulador. Os do aparelho ficam em outras faixas e, sem a marca, contam como diferença.
const AddressMark = "<endereço>"

// addressRanges são as faixas em que o gonidbg põe bibliotecas, heap e mmap, entradas das funções dele, pilha e TLS. A
// última é do Android 14, que reserva mais de 8 GB de uma vez.
var addressRanges = [][2]uint64{{0x12000000, 0x60100000}, {0xC0000000, 0xC0800000}, {0xD0000000, 0xD0010000}, {0x100000000, 0x400000000}}

// heapMark é o que o malloc do Android 11 em diante põe no byte de cima dos endereços, em 64 bits.
const heapMark = 0xb4

// hexOrText casa também os textos entre aspas, para não mexer dentro deles, e o "+0x..." de um deslocamento.
var hexOrText = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|\+?0x[0-9a-fA-F]+`)

// maskAddresses troca por AddressMark os números que caem na memória do emulador.
func maskAddresses(s string) string {
	return hexOrText.ReplaceAllStringFunc(s, func(m string) string {
		if m[0] == '"' || m[0] == '+' {
			return m
		}
		n, err := strconv.ParseUint(m[2:], 16, 64)
		if err != nil {
			return m
		}
		if n>>56 == heapMark {
			n &= 1<<56 - 1
		}
		for _, r := range addressRanges {
			if n >= r[0] && n < r[1] {
				return AddressMark
			}
		}
		return m
	})
}

// key junta o que deve ser igual entre dois ambientes. Ficam de fora a numeração e a fase, que é só um rótulo.
func (o *Occurrence) key() string {
	return strings.Join(append([]string{string(o.Kind), o.Name, o.Args, o.Result, string(o.Status)}, o.Wrote...), "\x1f")
}

// match é o quanto dois pedidos se parecem.
type match int

const (
	matchNo       match = iota
	matchLeftover       // só mudaram registradores de uma função que não se sabe quantos parâmetros usa
	matchAddress        // só mudaram números que parecem endereços
	matchEqual
)

func compare(a, b *Occurrence) match {
	x, y := a.key(), b.key()
	switch {
	case x == y:
		return matchEqual
	case a.Kind == KindCPU: // o que se lê do processador nunca é endereço, mesmo quando o número cai na faixa
		return matchNo
	case maskAddresses(x) == maskAddresses(y):
		return matchAddress
	}
	unknown := func(o *Occurrence) bool { return strings.HasPrefix(o.Args, "x0=") || strings.HasPrefix(o.Args, "r0=") } // como rawArgs escreve
	if unknown(a) && unknown(b) {
		c, d := *a, *b
		c.Args, d.Args = "", ""
		if maskAddresses(c.key()) == maskAddresses(d.key()) {
			return matchLeftover
		}
	}
	return matchNo
}

// Pair é o mesmo pedido nos dois lados; nil quando aquele lado acabou antes.
type Pair struct{ Base, Got *Occurrence }

// Comparison é o resultado de comparar duas listas ordenadas.
type Comparison struct {
	Matched    int   // pedidos que bateram, do começo até a divergência
	Divergence *Pair // a primeira diferença; nil se não houve
	// Addresses são os pedidos que só bateram porque a diferença parece ser um endereço. Um valor de verdade pode cair
	// na mesma faixa, então eles são mostrados, e nunca escondidos.
	Addresses []Pair
	// Leftovers são os que só bateram porque a diferença está nos registradores de uma função desconhecida: pode ser um
	// parâmetro de verdade, ou a sobra de outra chamada.
	Leftovers []Pair
	Partial   bool // algum lado chegou ao limite de pedidos guardados: o que veio depois não foi comparado
}

// CompareOrdered acha a primeira divergência entre o baseline e esta execução, pedido a pedido.
func CompareOrdered(base, got []*Occurrence) *Comparison {
	c := &Comparison{Partial: len(base) >= maxOcc || len(got) >= maxOcc}
	for i := range max(len(base), len(got)) {
		var p Pair
		if i < len(base) {
			p.Base = base[i]
		}
		if i < len(got) {
			p.Got = got[i]
		}
		if p.Base == nil || p.Got == nil {
			c.Divergence = &p
			return c
		}
		switch compare(p.Base, p.Got) {
		case matchNo:
			c.Divergence = &p
			return c
		case matchAddress:
			c.Addresses = append(c.Addresses, p)
		case matchLeftover:
			c.Leftovers = append(c.Leftovers, p)
		}
		c.Matched++
	}
	return c
}

// maxDoubts é quantos pedidos de cada motivo de CONFERIR aparecem no texto.
const maxDoubts = 5

// WriteText descreve o resultado. Só diz "iguais" quando nenhum valor mudou.
func (c *Comparison) WriteText(w io.Writer) error {
	b := &strings.Builder{}
	pair := func(p Pair) {
		for _, side := range []struct {
			name string
			o    *Occurrence
		}{{"baseline", p.Base}, {"agora   ", p.Got}} {
			if side.o == nil {
				fmt.Fprintf(b, "  %s: (acabou antes)\n", side.name)
				continue
			}
			fmt.Fprintf(b, "  %s: %s\n", side.name, side.o.line())
		}
	}
	switch {
	case c.Divergence != nil:
		fmt.Fprintf(b, "PRIMEIRA DIVERGÊNCIA, no pedido %d (os %d anteriores bateram):\n", c.Matched+1, c.Matched)
		pair(*c.Divergence)
		if p := c.Divergence; p.Base != nil && p.Got != nil && p.Base.line() == p.Got.line() {
			was, now := excerpts(p.Base.key(), p.Got.key())
			fmt.Fprintf(b, "  a diferença está no trecho cortado acima:\n    baseline: %s\n    agora   : %s\n", was, now)
		}
	case len(c.Addresses)+len(c.Leftovers) == 0:
		fmt.Fprintf(b, "iguais: %d pedidos, na mesma ordem, com os mesmos valores.\n", c.Matched)
	default:
		fmt.Fprintf(b, "sem divergência certa: %d pedidos, na mesma ordem, com pontos a conferir.\n", c.Matched)
	}
	doubts := func(why string, pairs []Pair) {
		if len(pairs) == 0 {
			return
		}
		fmt.Fprintf(b, "\nCONFERIR: em %d pedido(s) mudou %s:\n", len(pairs), why)
		for _, p := range pairs[:min(len(pairs), maxDoubts)] {
			pair(p)
		}
		if n := len(pairs) - maxDoubts; n > 0 {
			fmt.Fprintf(b, "  ... e mais %d\n", n)
		}
	}
	doubts("um número que parece endereço de memória. Se for um valor, é divergência", c.Addresses)
	doubts("um registrador de uma função desconhecida. Se ela usar esse parâmetro, é divergência; se não, é sobra", c.Leftovers)
	if c.Partial {
		fmt.Fprintf(b, "\nATENÇÃO: a comparação é parcial. A ordem guarda só os primeiros %d pedidos.\n", maxOcc)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// excerpts corta dois textos em volta do primeiro ponto em que diferem.
func excerpts(a, b string) (string, string) {
	x, y := []rune(a), []rune(b)
	i := 0
	for i < len(x) && i < len(y) && x[i] == y[i] {
		i++
	}
	cut := func(r []rune) string {
		return "..." + strings.ReplaceAll(string(r[max(0, i-20):min(len(r), i+60)]), "\x1f", " ")
	}
	return cut(x), cut(y)
}

func (o *Occurrence) line() string {
	s := fmt.Sprintf("[%s] %s", o.Kind, o.Name)
	if o.Args != "" {
		s += "  (" + short(o.Args) + ")"
	}
	if o.Result != "" {
		s += "  -> " + short(o.Result)
	}
	for _, w := range o.Wrote {
		s += "; gravou " + short(w)
	}
	return s + fmt.Sprintf("  {%s, %s}", o.Status, o.Phase)
}
