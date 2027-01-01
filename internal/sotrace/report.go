package sotrace

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/suelsilva/gonidbg/emulator"
)

// Report é tudo o que a .so pediu.
type Report struct {
	Device   string        `json:"aparelho"` // o que o emulador diz ser
	Library  string        `json:"biblioteca"`
	Error    string        `json:"erro,omitempty"`
	Warnings []string      `json:"avisos,omitempty"`
	Hint     string        `json:"dica,omitempty"` // o que daria ao emulador mais respostas próprias
	Events   []*Event      `json:"pedidos"`
	Dropped  map[Kind]int  `json:"nao_guardados,omitempty"`
	Inner    []Inner       `json:"chamadas_internas,omitempty"`
	InnerCut int           `json:"chamadas_internas_nao_guardadas,omitempty"`
	Code     []CodeReading `json:"leitura_do_proprio_codigo,omitempty"`
	Gaps     Gaps          `json:"nao_exercitado"`
}

// Ordered é a lista de pedidos na ordem exata, cada um com o seu resultado; vazia se Config.Ordered for falso.
// É o artefato para comparar dois ambientes chamada a chamada (o -ordem).
func (t *Tracer) Ordered() []*Occurrence { return t.log.occ }

// OrderedCut diz quantas ocorrências passaram do limite e não foram guardadas.
func (t *Tracer) OrderedCut() int { return t.log.occCut }

// WriteOrdered grava a lista ordenada de pedidos em JSON, para o diff contra um baseline.
func WriteOrdered(w io.Writer, occ []*Occurrence) error { return writeJSON(w, occ) }

// CodeReading resume a leitura do próprio código, usada em checagem de integridade.
type CodeReading struct {
	Module   string   `json:"modulo"`
	Read     int      `json:"bytes_lidos"`
	Executed int      `json:"bytes_lidos_que_tambem_rodaram"`
	Readers  []string `json:"quem_leu"`
}

// Gaps é o que existe na .so e não rodou desta vez: pode esconder outros pedidos.
type Gaps struct {
	Imports []string `json:"funcoes_importadas_nao_chamadas"`
	SVC     []string `json:"chamadas_diretas_ao_kernel"`
	MRS     []string `json:"leituras_do_processador"`
}

// hint diz que opções dariam ao emulador as respostas que dependem do app e da conta.
func (t *Tracer) hint() string {
	var give []string
	app := t.e.VM().App()
	if app.PackageName == "" {
		give = append(give, "-processo com o nome do pacote, ou -apk")
	}
	if t.cfg.Unit == "" {
		give = append(give, "-unidade com o ID da conta (datas de instalação, quem instalou, Android ID, operadora, rede...)")
	}
	if app.APKPath == "" && app.Label == "" {
		give = append(give, "-apk com o APK do app (nome, versão, permissões, assinatura)")
	}
	if len(give) == 0 {
		return ""
	}
	return "o emulador responde mais com " + strings.Join(give, "; ")
}

// Report monta o relatório com o que aconteceu até agora.
func (t *Tracer) Report() *Report {
	r := &Report{Library: t.cfg.SOPath, Dropped: t.log.dropped, Device: t.deviceName(), Inner: t.Inner(), InnerCut: t.inner.cut}
	r.Hint = t.hint()
	if t.fail != nil {
		r.Error = t.fail.Error()
	}
	for name, n := range t.e.StubHits() { // chamadas de que a .so não voltou
		if n > t.stubHits[name] {
			t.log.add(KindUnknown, name, "", "", StatusMissing)
			t.stubHits[name] = n
		}
	}
	t.abandon(t.calls.takeAll()) // mostra onde a execução parou, se foi por erro
	r.Events = t.log.list
	for _, m := range t.e.Modules() {
		if isSystem(m) {
			continue
		}
		t.scan(m, r)
	}
	if t.main != nil {
		r.Gaps.Imports = t.uncalledImports()
	}
	return r
}

// scan procura, no código já decifrado na memória, o que não rodou e o que foi lido como dado.
func (t *Tracer) scan(m *emulator.Module, r *Report) {
	cm := t.codeOf(m)
	if t.is32() {
		t.direct32(m, cm, r)
	}
	for a := uint64(0); !t.is32() && a+4 <= m.Size(); a += 0x1000 {
		if !executable(m, m.Base+a) {
			continue
		}
		page, err := t.e.ReadBytes(m.Base+a, 0x1000)
		if err != nil {
			continue
		}
		for i := 0; i+4 <= len(page); i += 4 {
			at := a + uint64(i)
			if cm.exec[at/4] || !executable(m, m.Base+at) {
				continue
			}
			op := binary.LittleEndian.Uint32(page[i:])
			switch {
			case isSVC(op):
				r.Gaps.SVC = append(r.Gaps.SVC, t.where(m.Base+at))
			case op&0xfff00000 == 0xd5300000:
				if d, err := t.e.Disasm(m.Base+at, 1); err == nil && len(d) == 1 {
					_, reg, _ := strings.Cut(d[0].Text, ",")
					if reg = strings.TrimSpace(reg); !routineRegister(reg) {
						r.Gaps.MRS = append(r.Gaps.MRS, t.where(m.Base+at)+" "+reg)
					}
				}
			}
		}
	}
	c := CodeReading{Module: m.Name}
	for i, read := range cm.read {
		if read {
			c.Read += int(cm.unit)
			if cm.exec[i] {
				c.Executed += int(cm.unit)
			}
		}
	}
	if c.Read == 0 {
		return
	}
	for at := range cm.readers {
		c.Readers = append(c.Readers, at)
	}
	sort.Slice(c.Readers, func(i, j int) bool {
		a, b := cm.readers[c.Readers[i]], cm.readers[c.Readers[j]]
		return a > b || a == b && c.Readers[i] < c.Readers[j]
	})
	c.Readers = c.Readers[:min(len(c.Readers), 5)]
	r.Code = append(r.Code, c)
}

// stackGuard é a proteção da pilha. É um dado que o compilador lê em quase toda função, e não um pedido da .so.
const stackGuard = "__stack_chk_guard"

// uncalledImports compara o que a .so declara usar com o que ela chamou.
func (t *Tracer) uncalledImports() []string {
	called := map[string]bool{}
	for _, ev := range t.log.list {
		_, name, ok := strings.Cut(ev.Name, "!")
		if !ok {
			name = ev.Name
		}
		called[name] = true
	}
	var out []string
	for _, name := range t.main.Img.Imports {
		if called[name] || name == stackGuard || t.calledByAlias(name, called) {
			continue
		}
		out = append(out, name)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// calledByAlias cobre funções com mais de um nome para o mesmo endereço, como open e open64.
func (t *Tracer) calledByAlias(name string, called map[string]bool) bool {
	for _, m := range t.e.Modules() {
		if m == t.main {
			continue
		}
		if a, ok := m.Sym(name); ok {
			return called[t.exports(m)[t.plain(a)-m.Base]]
		}
	}
	return false
}

// WriteJSON grava o relatório completo.
func (r *Report) WriteJSON(w io.Writer) error { return writeJSON(w, r) }

// WriteJSON grava as respostas no formato que ReadAnswers lê.
func (a *Answers) WriteJSON(w io.Writer) error { return writeJSON(w, a) }

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false) // senão o "->" das assinaturas vira "-\u003e"
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// Template devolve um arquivo de respostas com as de antes e uma linha para cada pergunta que falta.
func (r *Report) Template(have *Answers) *Answers {
	out := &Answers{Java: map[string]any{}, Properties: map[string]string{}, Files: map[string]string{}}
	if have != nil {
		for k, v := range have.Java {
			out.Java[k] = v
		}
		for k, v := range have.Properties {
			out.Properties[k] = v
		}
		for k, v := range have.Files {
			out.Files[k] = v
		}
	}
	for _, ev := range r.Events {
		if ev.Status != StatusMissing && ev.Status != StatusDefault {
			continue
		}
		text := firstQuoted(ev.Args)
		switch {
		case ev.Kind == KindJava && strings.Contains(ev.Name, "->"):
			key := ev.Name
			if text != "" { // o mesmo método costuma responder coisas diferentes conforme o texto
				key += "|" + text
			}
			setMissing(out.Java, key, any(fillMe))
		case ev.Kind == KindProp && text != "":
			setMissing(out.Properties, text, fillMe)
		case ev.Kind == KindFile && strings.HasPrefix(text, "/"):
			setMissing(out.Files, text, fillMe)
		}
	}
	return out
}

func setMissing[V any](m map[string]V, k string, v V) {
	if _, ok := m[k]; !ok {
		m[k] = v
	}
}

func firstQuoted(s string) string {
	out, err := strconv.Unquote(straceStr.FindString(s))
	if err != nil {
		return ""
	}
	return out
}

// maxPerName é quantas linhas de um mesmo pedido aparecem no texto, nas seções marcadas com brief.
const maxPerName = 5

var sections = []struct {
	kind  Kind
	title string
	brief bool
}{
	{KindJava, "JAVA (JNI)", false},
	{KindProp, "PROPRIEDADES DO SISTEMA", false},
	{KindFile, "ARQUIVOS", true},
	{KindCPU, "LIDO DIRETO DO PROCESSADOR", false},
	{KindMemory, "LIDO DIRETO DA MEMÓRIA", true},
	{KindMemWrite, "ESCRITAS NAS VARIÁVEIS DA .SO (-mem)", true},
	{KindSystem, "DADOS DO SISTEMA E DO PROCESSO", false},
	{KindSensor, "SENSORES E TELA (NDK)", true},
	{KindTime, "HORA", false},
	{KindRandom, "NÚMEROS ALEATÓRIOS", false},
	{KindLoader, "BIBLIOTECAS E SÍMBOLOS PROCURADOS", false},
	{KindProcess, "PROCESSOS, THREADS E PROTEÇÃO DE MEMÓRIA", false},
	{KindNetwork, "REDE E DISPOSITIVOS", false},
	{KindCompare, "COMPARAÇÕES DE TEXTO", false},
	{KindText, "TEXTOS MONTADOS", false},
	{KindUnknown, "FUNÇÕES QUE O GONIDBG NÃO TEM (devolveram zero)", false},
	{KindKernel, "OUTROS PEDIDOS AO KERNEL", true},
	{KindLog, "LOG DA PRÓPRIA .SO", false},
	{KindLookup, "JAVA: O QUE PROCUROU (mesmo sem chamar)", false},
	{KindJavaAux, "JAVA: OPERAÇÕES AUXILIARES", true},
	{KindLibFile, "FUNÇÕES DE ARQUIVO DA LIBC", false},
	{KindOther, "DEMAIS FUNÇÕES CHAMADAS", true},
}

// WriteText escreve o relatório para leitura, começando pelo que falta responder.
func (r *Report) WriteText(w io.Writer) error {
	b := &strings.Builder{}
	fmt.Fprintf(b, "RELATÓRIO DE %s\n", r.Library)
	if r.Error != "" {
		fmt.Fprintf(b, "\nPAROU COM ERRO: %s\nO que vem abaixo só vai até esse ponto.\n", r.Error)
	}
	for _, w := range r.Warnings {
		fmt.Fprintf(b, "\nAVISO: %s\n", w)
	}
	var missing, standard, check []*Event
	for _, ev := range r.Events {
		switch {
		case ev.Kind == KindLibFile: // o mesmo pedido já aparece em ARQUIVOS
		case ev.Status == StatusMissing:
			missing = append(missing, ev)
		case ev.Status == StatusDefault:
			standard = append(standard, ev)
		case ev.Status == StatusCheck:
			check = append(check, ev)
		}
	}
	list := func(title string, evs []*Event) {
		if len(evs) == 0 {
			return
		}
		fmt.Fprintf(b, "\n== %s: %d ==\n", title, len(evs))
		for _, ev := range evs {
			fmt.Fprintf(b, "  [%s] %s\n", ev.Kind, ev.line())
		}
	}
	list("FALTA RESPONDER", missing)
	if len(missing) > 0 && r.Hint != "" {
		fmt.Fprintf(b, "  DICA: %s\n", r.Hint)
	}
	title := "VEIO DO EMULADOR, E NÃO DO SEU APARELHO"
	if len(standard) > 0 && r.Device != "" {
		title += " (ele diz ser um " + r.Device + ")"
	}
	list(title, standard)
	list("CONFERIR (voltou zero, nulo ou erro)", check)
	for _, s := range sections {
		var evs []*Event
		for _, ev := range r.Events {
			if ev.Kind == s.kind {
				evs = append(evs, ev)
			}
		}
		if len(evs) == 0 {
			continue
		}
		fmt.Fprintf(b, "\n== %s: %d ==\n", s.title, len(evs))
		shown, hidden := map[string]int{}, 0
		for _, ev := range evs {
			if shown[ev.Name]++; s.brief && shown[ev.Name] > maxPerName {
				hidden++
				continue
			}
			mark := " "
			if ev.Status != StatusOK {
				mark = "!"
			}
			fmt.Fprintf(b, "%s %s\n", mark, ev.line())
		}
		if hidden > 0 {
			fmt.Fprintf(b, "  ... e mais %d com outros parâmetros (todos no -json)\n", hidden)
		}
		if n := r.Dropped[s.kind]; n > 0 {
			fmt.Fprintf(b, "  ... e mais %d que não couberam; use -linha para ver todos\n", n)
		}
	}
	r.writeInner(b)
	if len(r.Code) > 0 {
		b.WriteString("\n== LEU O PRÓPRIO CÓDIGO COMO DADO ==\n")
		for _, c := range r.Code {
			note := "só trechos que não rodaram: devem ser constantes"
			if c.Executed > 0 {
				note = fmt.Sprintf("%d deles também rodaram: provável checagem de integridade", c.Executed)
			}
			fmt.Fprintf(b, "  %s: %d bytes; %s\n    quem mais leu: %s\n", c.Module, c.Read, note, strings.Join(c.Readers, ", "))
		}
	}
	b.WriteString("\n== EXISTE NA .SO, MAS NÃO RODOU DESTA VEZ ==\n")
	gap := func(title string, items []string) {
		if len(items) == 0 {
			fmt.Fprintf(b, "  %s: nenhuma\n", title)
			return
		}
		shown := items[:min(len(items), 40)]
		fmt.Fprintf(b, "  %s: %d\n    %s\n", title, len(items), strings.Join(shown, ", "))
		if n := len(items) - len(shown); n > 0 {
			fmt.Fprintf(b, "    ... e mais %d (todas no -json)\n", n)
		}
	}
	gap("funções importadas não chamadas", r.Gaps.Imports)
	gap("chamadas diretas ao kernel", r.Gaps.SVC)
	gap("leituras do processador", r.Gaps.MRS)
	_, err := io.WriteString(w, b.String())
	return err
}

func (ev *Event) line() string {
	s := ev.Name
	if ev.Args != "" {
		s += "  (" + short(ev.Args) + ")"
	}
	if ev.Result != "" {
		s += "  -> " + short(ev.Result)
		for _, r := range ev.MoreResults[:min(len(ev.MoreResults), 2)] {
			s += " | " + short(r)
		}
		if n := len(ev.MoreResults) - 2; n > 0 {
			s += fmt.Sprintf(" | e mais %d valores", n)
		}
	}
	if ev.Count > 1 {
		s += fmt.Sprintf("  %dx", ev.Count)
	}
	if ev.Caller != "" {
		s += "  [" + ev.Caller
		if n := len(ev.MoreCallers); n > 0 {
			s += fmt.Sprintf(" e mais %d lugares", n)
		}
		s += ", " + ev.Phase + "]"
	}
	for _, w := range ev.Wrote {
		s += "\n      gravou " + short(w)
	}
	return s
}

// short encurta um valor para a tela; o -json e o -linha trazem até maxValue.
func short(s string) string {
	if r := []rune(s); len(r) > 200 {
		return string(r[:200]) + "..."
	}
	return s
}
