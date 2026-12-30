package sotrace

import (
	"bytes"
	"fmt"
	"io"
	"slices"
	"strings"
)

// Kind é o tipo de pedido.
type Kind string

const (
	KindJava     Kind = "java"
	KindProp     Kind = "propriedade"
	KindFile     Kind = "arquivo"
	KindCPU      Kind = "processador"
	KindMemory   Kind = "memoria"
	KindMemWrite Kind = "escrita-memoria"
	KindSystem   Kind = "sistema"
	KindTime     Kind = "hora"
	KindRandom   Kind = "aleatorio"
	KindLoader   Kind = "bibliotecas"
	KindProcess  Kind = "processo"
	KindNetwork  Kind = "rede"
	KindSensor   Kind = "sensores"
	KindCompare  Kind = "comparacao"
	KindText     Kind = "texto"
	KindKernel   Kind = "kernel"
	KindUnknown  Kind = "desconhecida"
	KindLibFile  Kind = "funcao-de-arquivo"
	KindLookup   Kind = "java-procurou"
	KindJavaAux  Kind = "java-auxiliar"
	KindOther    Kind = "outra-funcao"
	KindLog      Kind = "log"
	KindResult   Kind = "retorno"
)

// Status diz se o pedido teve resposta.
type Status string

const (
	StatusOK      Status = "ok"
	StatusMissing Status = "falta"
	StatusCheck   Status = "conferir" // voltou zero ou nulo do código: pode ser de propósito
	StatusDefault Status = "padrao"   // respondido pelo gonidbg com um valor dele, que não é o do seu aparelho
)

// Event é um pedido. Os repetidos, com os mesmos parâmetros, somam em Count.
type Event struct {
	Seq    int    `json:"ordem"`
	Phase  string `json:"fase"`
	Kind   Kind   `json:"tipo"`
	Name   string `json:"nome"`
	Args   string `json:"parametros,omitempty"`
	Result string `json:"resultado,omitempty"`
	Caller string `json:"quem_chamou,omitempty"`
	Status Status `json:"situacao"`
	Count  int    `json:"vezes"`
	// O que a função gravou na memória que recebeu por ponteiro (da primeira chamada assim).
	Wrote []string `json:"gravou,omitempty"`
	// O que mudou nas repetições, sem repetir valores.
	MoreResults []string `json:"outros_resultados,omitempty"`
	MoreCallers []string `json:"outros_chamadores,omitempty"`
	Cut         bool     `json:"lista_cortada,omitempty"` // havia mais que maxVariants: ver -linha
}

// setWrote guarda o que a função gravou, sem apagar o da primeira chamada quando o pedido se repete.
func (ev *Event) setWrote(wrote []string) {
	if len(wrote) > 0 && ev.Wrote == nil {
		ev.Wrote = wrote
	}
}

// maxEvents limita os pedidos diferentes guardados de cada tipo; o que passar é contado em dropped.
const maxEvents = 5000

// maxVariants limita quantos resultados e chamadores diferentes um pedido guarda.
const maxVariants = 50

// maxOther limita as combinações de parâmetros de cada função sem descrição em funcs: memcpy e parecidas são
// chamadas milhares de vezes. As seguintes se somam numa linha só; -linha mostra todas.
const maxOther = 8

const otherArgs = "outros parâmetros"

// maxOcc limita as ocorrências guardadas em ordem (para o -ordem); passando disso, o resto é contado em occCut.
const maxOcc = 500_000

// Occurrence é um pedido isolado, na ordem exata em que aconteceu e com o seu próprio resultado. Ao contrário de
// Event, não junta repetições: é o que permite comparar dois ambientes chamada a chamada e achar a primeira diferença.
type Occurrence struct {
	Seq    int      `json:"ordem"`
	Phase  string   `json:"fase"`
	Kind   Kind     `json:"tipo"`
	Name   string   `json:"nome"`
	Args   string   `json:"parametros,omitempty"`
	Result string   `json:"resultado,omitempty"`
	Status Status   `json:"situacao"`
	Wrote  []string `json:"gravou,omitempty"`
}

type eventLog struct {
	phase    string
	timeline io.Writer
	seq      int
	list     []*Event
	index    map[string]*Event
	perKind  map[Kind]int
	dropped  map[Kind]int
	perName  map[string]int // só de KindOther
	wantOcc  bool
	occ      []*Occurrence
	cur      *Occurrence // a última ocorrência criada, para o resultado síncrono
	occCut   int
}

func newEventLog(timeline io.Writer) *eventLog {
	return &eventLog{timeline: timeline, index: map[string]*Event{}, perKind: map[Kind]int{}, dropped: map[Kind]int{}, perName: map[string]int{}}
}

func (l *eventLog) add(k Kind, name, args, caller string, st Status) *Event {
	l.seq++
	if l.timeline != nil {
		fmt.Fprintf(l.timeline, "%6d %-18s %s(%s)  %s\n", l.seq, k, name, args, caller)
	}
	l.cur = nil
	if l.wantOcc {
		if len(l.occ) < maxOcc {
			l.cur = &Occurrence{Seq: l.seq, Phase: l.phase, Kind: k, Name: name, Args: args, Status: st}
			l.occ = append(l.occ, l.cur)
		} else {
			l.occCut++
		}
	}
	if k == KindOther && l.full(name) {
		args = otherArgs
	}
	key := strings.Join([]string{string(k), name, args, string(st)}, "\x00")
	if ev := l.index[key]; ev != nil {
		ev.Count++
		ev.vary(&ev.MoreCallers, ev.Caller, caller)
		return ev
	}
	ev := &Event{Seq: l.seq, Phase: l.phase, Kind: k, Name: name, Args: args, Caller: caller, Status: st, Count: 1}
	if l.perKind[k] >= maxEvents {
		l.dropped[k]++
		return ev
	}
	l.perKind[k]++
	if k == KindOther {
		l.perName[name]++
	}
	l.index[key] = ev
	l.list = append(l.list, ev)
	return ev
}

// result fecha o pedido síncrono recém-aberto (o caso comum: add seguido de result na mesma linha de código).
func (l *eventLog) result(ev *Event, res string) { l.resultOf(ev, l.cur, res) }

// resultOf fecha um pedido cujo resultado só veio depois (uma função que retornou), usando a ocorrência guardada na
// chamada em aberto, para o resultado cair na ocorrência certa mesmo com outras no meio.
func (l *eventLog) resultOf(ev *Event, occ *Occurrence, res string) {
	if l.timeline != nil && res != "" {
		fmt.Fprintf(l.timeline, "%6s %-18s   = %s\n", "", "", res)
	}
	if occ != nil {
		occ.Result, occ.Status = res, ev.Status
	}
	if ev.Result == "" {
		ev.Result = res
		return
	}
	ev.vary(&ev.MoreResults, ev.Result, res)
}

// lastOcc devolve a ocorrência do add mais recente, para a chamada guardar e preencher o resultado na volta.
func (l *eventLog) lastOcc() *Occurrence { return l.cur }

// full diz se a função já tem combinações demais de parâmetros.
func (l *eventLog) full(name string) bool { return l.perName[name] >= maxOther }

func (ev *Event) vary(list *[]string, first, v string) {
	switch {
	case v == "" || v == first || slices.Contains(*list, v):
	case len(*list) >= maxVariants:
		ev.Cut = true
	default:
		*list = append(*list, v)
	}
}

// lineWriter entrega a uma função cada linha escrita. O gonidbg escreve uma linha inteira por vez.
type lineWriter func(string)

func (w lineWriter) Write(p []byte) (int, error) {
	for _, line := range bytes.Split(bytes.TrimRight(p, "\n"), []byte("\n")) {
		w(string(line))
	}
	return len(p), nil
}
