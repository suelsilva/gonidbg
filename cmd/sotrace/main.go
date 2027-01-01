// Comando sotrace: mostra tudo o que uma .so ARM de Android, de 64 ou de 32 bits, pede ao rodar.
package main

import (
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/suelsilva/gonidbg/emulator"
	"github.com/suelsilva/gonidbg/internal/sotrace"
)

const usage = `Uso: sotrace [opções] lib.so [parâmetros da chamada]

Só carregar:       sotrace lib.so
Método Java:       sotrace -classe com/example/App -metodo sign -assinatura '(Ljava/lang/String;)[B' lib.so str:abc
Função exportada:  sotrace -funcao add lib.so int:2 int:3

Parâmetros de um método: int:1  long:1  bool:true  byte:1  short:1  char:A  float:1.5  double:1.5  str:texto  hex:0a0b  nulo
  Listas:  int[]:[1,2]  str[]:[a,"b, c"]   (qualquer tipo acima, menos hex)
  Objeto:  obj:pacote/Classe{campo=int:1,nome=str:x,itens=int[]:[1,2]}   (mostra os campos no fim)
Parâmetros de -funcao: int:1  long:1  float:1.5  double:1.5  str:texto  hex:0a0b  nulo  env (JNIEnv)

Sequência:  sotrace -script chamadas.json lib.so   (várias chamadas no mesmo trace)
Diff:       sotrace -ordem ordem.json ...           (grava cada pedido em ordem, com valor, p/ comparar ambientes)

Opções:
`

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "erro:", err)
		os.Exit(1)
	}
}

// run é o comando inteiro. Recebe os argumentos e as saídas para os testes passarem pelo mesmo caminho do terminal.
func run(argv []string, stdout, stderr io.Writer) (err error) {
	flags := flag.NewFlagSet("sotrace", flag.ContinueOnError)
	flags.SetOutput(stderr)
	class := flags.String("classe", "", "classe Java do método, como com/example/App")
	method := flags.String("metodo", "", "método nativo a chamar")
	sig := flags.String("assinatura", "", "assinatura do método, como (Ljava/lang/String;)[B")
	instance := flags.Bool("instancia", false, "o método não é static")
	this := flags.String("this", "", "o objeto em que o método roda, com campos: obj:pacote/Classe{campo=int:1}; já vale por -instancia")
	symbol := flags.String("funcao", "", "função exportada a chamar, em vez de um método Java")
	dex := flags.String("apk", "", "APK ou classes.dex, para conferir classes e métodos")
	android := flags.Int("android", 0, "versão do Android em que a .so roda: 6 (padrão), 14, 15 ou 16")
	device := flags.String("aparelho", "", "aparelho que o emulador diz ser: "+strings.Join(emulator.KnownDevices(), ", ")+" ou um arquivo .json (padrão: Nexus 5X no Android 6, Motorola Edge 50 Pro nos outros)")
	devices := flags.String("aparelhos", "", "lista os aparelhos de -aparelho homologados para venda num país, como BR, ou \"todos\", e sai")
	process := flags.String("processo", "", "nome do pacote do app")
	answersPath := flags.String("respostas", "", "arquivo JSON com as respostas")
	templatePath := flags.String("modelo", "", "grava um arquivo de respostas com o que falta preencher")
	jsonPath := flags.String("json", "", "grava o relatório em JSON")
	linePath := flags.String("linha", "", "grava cada pedido, na ordem")
	follow := flags.Bool("seguir", true, "sem resposta para um objeto, devolve um vazio para a .so seguir em frente")
	timeout := flags.Duration("limite", 60*time.Second, "tempo máximo de cada chamada")
	epoch := flags.Int64("hora", 0, "hora fixa, em segundos desde 1970")
	unit := flags.String("unidade", "", "qual aparelho do modelo é este, qualquer texto: outro vive outros dias (bateria, disco, tempo ligado)")
	seed := flags.Int64("semente", 0, "semente fixa dos números aleatórios")
	window := flags.Int("janela", 256, "bytes a olhar em cada ponteiro, para mostrar o que a função gravou; 0 desliga")
	memWrites := flags.Bool("mem", false, "registra cada escrita que a .so faz nas suas variáveis globais (mais lento)")
	scriptPath := flags.String("script", "", "arquivo JSON com uma sequência de chamadas no mesmo trace")
	orderPath := flags.String("ordem", "", "grava os pedidos em JSON na ordem exata, com o valor de cada um, para comparar ambientes")
	comparePath := flags.String("comparar", "", "compara esta execução com um arquivo -ordem salvo antes e aponta a primeira divergência")
	flags.Usage = func() {
		fmt.Fprint(stderr, usage)
		flags.PrintDefaults()
	}
	if err := flags.Parse(argv); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if *devices != "" {
		country := *devices
		if country == "todos" {
			country = "all"
		}
		return emulator.WriteKnownDevices(stdout, country)
	}
	if flags.NArg() == 0 {
		flags.Usage()
		return errors.New("falta a .so")
	}
	if *method != "" && (*class == "" || *sig == "") {
		return errors.New("-metodo precisa de -classe e -assinatura")
	}
	if *method == "" && (*this != "" || *instance) {
		return errors.New("-this e -instancia só valem com -metodo")
	}
	if *method != "" && *symbol != "" {
		return errors.New("escolha -metodo ou -funcao")
	}
	if *scriptPath != "" && (*method != "" || *symbol != "" || flags.NArg() > 1) {
		return errors.New("-script não combina com -metodo, -funcao ou parâmetros soltos")
	}
	if *scriptPath == "" && *method == "" && *symbol == "" && flags.NArg() > 1 {
		return errors.New("há parâmetros, mas falta dizer o que chamar: -metodo ou -funcao")
	}

	var script []callSpec
	if *scriptPath != "" {
		if script, err = readScript(*scriptPath); err != nil {
			return err
		}
	}
	single := []callSpec{{Class: *class, Method: *method, Sig: *sig, Instance: *instance, This: *this, Symbol: *symbol, Args: flags.Args()[1:]}}
	if *method != "" {
		if err := single[0].prepare(map[string]*sotrace.ObjectArg{}); err != nil {
			return err
		}
	}

	// Lido antes de rodar: -ordem pode gravar por cima do mesmo arquivo.
	var baseline []*sotrace.Occurrence
	if *comparePath != "" {
		if baseline, err = sotrace.ReadOrdered(*comparePath); err != nil {
			return err
		}
	}

	cfg := sotrace.Config{
		SOPath: flags.Arg(0), DexPath: *dex, ProcessName: *process, Follow: *follow, Android: *android, Device: *device,
		CallTimeout: *timeout, Epoch: *epoch, RandSeed: *seed, Unit: *unit, MemWrites: *memWrites,
		Ordered: *orderPath != "" || *comparePath != "",
	}
	if *window == 0 {
		cfg.WriteWindow = -1 // 0 na linha de comando significa "desligar"
	} else {
		cfg.WriteWindow = *window
	}
	if *answersPath != "" {
		if cfg.Answers, err = sotrace.ReadAnswers(*answersPath); err != nil {
			return err
		}
	}
	if *linePath != "" {
		f, ferr := create(*linePath)
		if ferr != nil {
			return ferr
		}
		defer func() { err = errors.Join(err, f.Close()) }()
		cfg.Timeline = f
	}
	t, err := sotrace.New(cfg)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, t.Close()) }()

	runErr := t.Load()
	sess := newSession(t)
	var summary strings.Builder
	switch {
	case runErr != nil:
	case len(script) > 0:
		for i, c := range script {
			t.Phase(fmt.Sprintf("chamada %d: %s", i+1, c.label()))
			out, cerr := sess.run(c)
			fmt.Fprintf(&summary, "\n[%d] %s -> %s\n", i+1, c.label(), out)
			if cerr != nil {
				runErr = fmt.Errorf("chamada %d (%s): %w", i+1, c.label(), cerr)
				break
			}
		}
	case *method != "" || *symbol != "":
		var out string
		out, runErr = sess.run(single[0])
		fmt.Fprintf(&summary, "\nRESULTADO DA CHAMADA: %s\n", out)
	}

	r := t.Report() // mesmo com erro: é quando mais se precisa dele
	if err := r.WriteText(stdout); err != nil {
		return err
	}
	if summary.Len() > 0 {
		fmt.Fprint(stdout, summary.String())
	} else if runErr == nil && len(script) == 0 && *method == "" && *symbol == "" {
		writeNatives(stdout, t)
	}
	if *orderPath != "" {
		f, err := create(*orderPath)
		if err != nil {
			return err
		}
		if err := errors.Join(sotrace.WriteOrdered(f, t.Ordered()), f.Close()); err != nil {
			return err
		}
		if n := t.OrderedCut(); n > 0 {
			fmt.Fprintf(stdout, "(ordem: %d pedidos além do limite não foram guardados)\n", n)
		}
	}
	if *comparePath != "" {
		fmt.Fprintln(stdout)
		if err := sotrace.CompareOrdered(baseline, t.Ordered()).WriteText(stdout); err != nil {
			return err
		}
	}
	if *jsonPath != "" {
		f, err := create(*jsonPath)
		if err != nil {
			return err
		}
		if err := errors.Join(r.WriteJSON(f), f.Close()); err != nil {
			return err
		}
	}
	if *templatePath != "" {
		f, err := create(*templatePath)
		if err != nil {
			return err
		}
		if err := errors.Join(r.Template(cfg.Answers).WriteJSON(f), f.Close()); err != nil {
			return err
		}
	}
	return runErr
}

// writeNatives lista o que dá para chamar.
func writeNatives(w io.Writer, t *sotrace.Tracer) {
	registered, exported := t.Emulator().RegisteredNatives(), t.ExportedNatives()
	if len(registered) > 0 {
		fmt.Fprintln(w, "\nMÉTODOS NATIVOS REGISTRADOS (para usar em -classe, -metodo e -assinatura):")
		for _, n := range registered {
			if t.Emulator().PointerSize() == 4 {
				n.Offset &^= 1 // só diz que é código Thumb
			}
			fmt.Fprintf(w, "  %s %s %s  [%s+0x%x]\n", n.Class, n.Name, n.Sig, n.Module, n.Offset)
		}
	}
	if len(exported) > 0 {
		fmt.Fprintln(w, "\nMÉTODOS NATIVOS EXPORTADOS (para -classe e -metodo; a -assinatura está no código Java do app, na declaração do método):")
		for _, n := range exported {
			fmt.Fprintf(w, "  %s %s %s [%s]\n", n.Class, n.Method, n.Params, n.Where)
		}
	}
	if len(registered)+len(exported) == 0 {
		fmt.Fprintln(w, "\nNENHUM MÉTODO NATIVO encontrado. Uma função exportada pode ser chamada com -funcao.")
	}
}

// create só deixa o dono ler: os registros podem trazer identificadores e tokens.
func create(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
}

func callSymbol(e *emulator.Emulator, name string, raw []string) (string, error) {
	small := e.PointerSize() == 4
	var args, reals []uint64
	// Em 32 bits, um número de 64 ocupa duas palavras, a primeira par.
	wide := func(v uint64) {
		if len(args)%2 != 0 {
			args = append(args, 0)
		}
		args = append(args, v&0xffffffff, v>>32)
	}
	type buffer struct{ param, addr, size uint64 }
	var buffers []buffer
	for i, s := range raw {
		kind, v, _ := strings.Cut(s, ":")
		switch kind {
		case "str":
			args = append(args, e.WriteCStringAlloc(v))
		case "hex":
			b, err := hex.DecodeString(v)
			if err != nil {
				return "", fmt.Errorf("%s: %w", s, err)
			}
			args = append(args, e.WriteScratch(b))
			buffers = append(buffers, buffer{uint64(i) + 1, args[len(args)-1], uint64(len(b))})
		case "int", "long":
			n, err := strconv.ParseInt(v, 0, 64)
			if err != nil {
				return "", err
			}
			switch {
			case small && kind == "long":
				wide(uint64(n))
			case small:
				args = append(args, uint64(uint32(n)))
			default:
				args = append(args, uint64(n))
			}
		case "float", "double":
			bits := map[string]int{"float": 32, "double": 64}[kind]
			f, err := strconv.ParseFloat(v, bits)
			if err != nil {
				return "", fmt.Errorf("%s: %w", s, err)
			}
			if small && bits == 64 {
				wide(math.Float64bits(f))
			} else if small {
				args = append(args, uint64(math.Float32bits(float32(f))))
			} else if bits == 32 {
				reals = append(reals, uint64(math.Float32bits(float32(f))))
			} else {
				reals = append(reals, math.Float64bits(f))
			}
		case "nulo":
			args = append(args, 0)
		case "env":
			args = append(args, e.JNIEnv())
		default:
			return "", fmt.Errorf("parâmetro não entendido: %s", s)
		}
	}
	if len(reals) > 8 {
		return "", errors.New("no máximo 8 parâmetros float ou double")
	}
	// Os reais vão e voltam em registradores próprios, que só um gancho alcança.
	var at *emulator.Hook
	var before uint64
	unhook, err := e.HookSymbol(name, func(h *emulator.Hook) {
		if at != nil {
			return // ela chamou a si mesma
		}
		at = h
		for i, v := range reals {
			h.SetFReg(i, v)
		}
		before = h.FReg(0)
	})
	if err != nil {
		return "", err
	}
	defer unhook()
	ret, err := e.CallSymbol(name, args...)
	if err != nil {
		return "", err
	}
	out := fmt.Sprintf("%d (0x%x)", int64(ret), ret)
	if small {
		out = fmt.Sprintf("%d (0x%x)", int32(ret), uint32(ret))
	}
	if at != nil && small {
		// O retorno de 64 bits usa também o r1, que nas outras funções traz uma sobra.
		both := ret&0xffffffff | at.Reg(1)<<32
		out += fmt.Sprintf("\n  se ela devolve long: %d", int64(both))
		for _, v := range []struct {
			typ  string
			bits uint64
		}{{"float", both & 0xffffffff}, {"double", both}} {
			if s, ok := sotrace.GuessReal(v.bits); ok && (v.typ == "float") == (v.bits>>32 == 0) {
				out += "\n  se ela devolve " + v.typ + ": " + s
			}
		}
	} else if at != nil {
		if s, ok := sotrace.GuessReal(at.FReg(0)); ok && at.FReg(0) != before {
			out += "\n  se ela devolve float ou double: " + s
		}
	}
	for _, buf := range buffers { // muitas funções C devolvem num buffer recebido
		if buf.size > 0 {
			b, err := e.ReadBytes(buf.addr, buf.size)
			if err != nil {
				return "", err
			}
			out += fmt.Sprintf("\n  parâmetro %d depois da chamada: %x", buf.param, b)
		}
	}
	return out, nil
}
