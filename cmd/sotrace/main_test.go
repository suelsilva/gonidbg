package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/suelsilva/gonidbg/internal/sotrace"
)

// no14 escolhe o que esperar em cada versão do Android.
func no14(six, fourteen string) string {
	if os.Getenv("SOTRACE_ANDROID") != "" {
		return fourteen
	}
	return six
}

// libs é a pasta das .so do teste em curso: as mesmas fontes, compiladas para 64 ou para 32 bits.
var libs string

const testdata = "../../internal/sotrace/testdata/"

func onBothABIs(t *testing.T, fn func(*testing.T)) {
	t.Helper()
	for name, dir := range map[string]string{"64 bits": testdata, "32 bits": testdata + "arm32/"} {
		t.Run(name, func(t *testing.T) {
			libs = dir
			fn(t)
		})
	}
}

// in32 diz se o teste em curso é o de 32 bits.
func in32() bool { return libs != testdata }

// regs troca os nomes dos registradores pelos do teste em curso.
func regs(s string) string {
	if in32() {
		return strings.ReplaceAll(s, "x", "r")
	}
	return s
}

func so(name string) string { return libs + name + ".so" }

// sotraceCmd roda o comando como no terminal e devolve o que ele escreveu na saída.
func sotraceCmd(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if v := os.Getenv("SOTRACE_ANDROID"); v != "" {
		args = append([]string{"-android", v}, args...)
	}
	err := run(args, &stdout, &stderr)
	return stdout.String(), err
}

func writeScript(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "chamadas.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func ordered(t *testing.T, path string) []*sotrace.Occurrence {
	t.Helper()
	occ, err := sotrace.ReadOrdered(path)
	if err != nil {
		t.Fatal(err)
	}
	return occ
}

func wantInOrder(t *testing.T, out string, lines ...string) {
	t.Helper()
	rest := out
	for _, l := range lines {
		_, after, ok := strings.Cut(rest, l)
		if !ok {
			t.Fatalf("faltou %q, ou saiu fora de ordem, em:\n%s", l, out)
		}
		rest = after
	}
}

const sessionScript = `[
  {"classe":"com/example/Session","metodo":"setup","assinatura":"(I)V","args":["int:100"]},
  {"classe":"com/example/Session","metodo":"add","assinatura":"(I)V","args":["int:5"]},
  {"classe":"com/example/Session","metodo":"add","assinatura":"(I)V","args":["int:3"]},
  {"classe":"com/example/Session","metodo":"finish","assinatura":"(Lcom/example/Ctx;)Ljava/lang/String;",
   "args":["obj:com/example/Ctx{usuario=str:bob,nonce=int:7,assinatura=str:,total=int:0}"]}
]`

func TestScriptKeepsStateAndRecordsEachCall(t *testing.T) {
	onBothABIs(t, testScriptKeepsStateAndRecordsEachCall)
}

func testScriptKeepsStateAndRecordsEachCall(t *testing.T) {
	order := filepath.Join(t.TempDir(), "ordem.json")
	out, err := sotraceCmd(t, "-script", writeScript(t, sessionScript), "-ordem", order, so("session"))
	if err != nil {
		t.Fatal(err)
	}
	// 115 = 5 + 3 (os dois add) + 100 (setup) + 7 (campo nonce): só sai com o estado das chamadas anteriores.
	wantInOrder(t, out, "[1] com/example/Session.setup -> (void)", "[2] com/example/Session.add -> (void)",
		"[3] com/example/Session.add -> (void)", `[4] com/example/Session.finish -> "ok:115"`)

	var got []string
	last := 0
	for _, o := range ordered(t, order) {
		if o.Seq <= last {
			t.Errorf("pedido %d fora de ordem", o.Seq)
		}
		last = o.Seq
		if o.Kind == sotrace.KindResult || strings.Contains(o.Name, "com/example/Ctx->") {
			got = append(got, o.Phase[:len("chamada 1")]+" | "+o.Name+" | "+o.Args+" | "+o.Result)
		}
	}
	want := []string{
		"chamada 1 | retorno de com/example/Session.setup |  | (void)",
		"chamada 2 | retorno de com/example/Session.add |  | (void)",
		"chamada 3 | retorno de com/example/Session.add |  | (void)",
		`chamada 4 | com/example/Ctx->usuario:Ljava/lang/String; |  | "bob"`,
		"chamada 4 | com/example/Ctx->nonce:I |  | 7",
		`chamada 4 | escreveu com/example/Ctx->assinatura:Ljava/lang/String; | "bob:100:115" | `,
		"chamada 4 | escreveu com/example/Ctx->total:I | 115 | ",
		`chamada 4 | campo final com/example/Ctx->usuario:Ljava/lang/String; |  | "bob"`,
		"chamada 4 | campo final com/example/Ctx->nonce:I |  | 7",
		`chamada 4 | campo final com/example/Ctx->assinatura:Ljava/lang/String; |  | "bob:100:115"`,
		"chamada 4 | campo final com/example/Ctx->total:I |  | 115",
		`chamada 4 | retorno de com/example/Session.finish |  | "ok:115"`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("na ordem saiu:\n%s\nqueria:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestScriptReusesTheInstance(t *testing.T) { onBothABIs(t, testScriptReusesTheInstance) }

func testScriptReusesTheInstance(t *testing.T) {
	bump := `{"classe":"com/example/Session","metodo":"bump","assinatura":"()I","instancia":true}`
	out, err := sotraceCmd(t, "-script", writeScript(t, "["+bump+","+bump+","+bump+"]"), so("session"))
	if err != nil {
		t.Fatal(err)
	}
	// Com um objeto novo a cada chamada sairia 1, 1, 1.
	wantInOrder(t, out, "[1] com/example/Session.bump -> 1\n", "[2] com/example/Session.bump -> 2\n", "[3] com/example/Session.bump -> 3\n")
}

func TestScriptStopsAtTheFirstFailure(t *testing.T) { onBothABIs(t, testScriptStopsAtTheFirstFailure) }

func testScriptStopsAtTheFirstFailure(t *testing.T) {
	script := writeScript(t, `[
	  {"classe":"com/example/Session","metodo":"setup","assinatura":"(I)V","args":["int:1"]},
	  {"classe":"com/example/Session","metodo":"naoExiste","assinatura":"()V"},
	  {"classe":"com/example/Session","metodo":"add","assinatura":"(I)V","args":["int:1"]}
	]`)
	out, err := sotraceCmd(t, "-script", script, so("session"))
	if err == nil || !strings.Contains(err.Error(), "chamada 2 (com/example/Session.naoExiste)") {
		t.Errorf("erro = %v, queria o da chamada 2", err)
	}
	wantInOrder(t, out, "RELATÓRIO DE", "[1] com/example/Session.setup -> (void)", "[2] com/example/Session.naoExiste -> erro: ")
	if strings.Contains(out, "[3]") {
		t.Error("seguiu depois da falha")
	}
}

func TestScriptMixesExportedFunctions(t *testing.T) { onBothABIs(t, testScriptMixesExportedFunctions) }

func testScriptMixesExportedFunctions(t *testing.T) {
	out, err := sotraceCmd(t, "-script", writeScript(t, `[{"funcao":"integrity_target","args":["int:4"]}]`), so("probe"))
	if err != nil {
		t.Fatal(err)
	}
	wantInOrder(t, out, "[1] integrity_target -> 13 (0xd)") // 4*3+1
}

// -aparelhos lista e sai, sem precisar de uma .so.
func TestListsThePhonesOfACountry(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run([]string{"-aparelhos", "BR"}, &stdout, &stderr); err != nil || !strings.Contains(stdout.String(), "moto-g84") || strings.Contains(stdout.String(), "pixel") {
		t.Errorf("%v\n%s", err, stdout.String())
	}
	stdout.Reset()
	if err := run([]string{"-aparelhos", "todos"}, &stdout, &stderr); err != nil || !strings.Contains(stdout.String(), "pixel") {
		t.Errorf("%v\n%s", err, stdout.String())
	}
	if err := run([]string{"-aparelhos", "ZZ"}, &stdout, &stderr); err == nil {
		t.Error("não há aparelhos desse país")
	}
}

func TestSingleCall(t *testing.T) { onBothABIs(t, testSingleCall) }

func testSingleCall(t *testing.T) {
	out, err := sotraceCmd(t, "-classe", "com/example/Session", "-metodo", "finish", "-assinatura", "(Lcom/example/Ctx;)Ljava/lang/String;",
		so("session"), "obj:com/example/Ctx{usuario=str:ana,nonce=int:7,total=int:0}")
	if err != nil {
		t.Fatal(err)
	}
	wantInOrder(t, out, `com/example/Ctx->usuario:Ljava/lang/String;  -> "ana"`, "campo final com/example/Ctx->total:I  -> 7", `RESULTADO DA CHAMADA: "ok:7"`)
}

func TestCompareWithSavedOrder(t *testing.T) { onBothABIs(t, testCompareWithSavedOrder) }

func testCompareWithSavedOrder(t *testing.T) {
	base := filepath.Join(t.TempDir(), "base.json")
	if _, err := sotraceCmd(t, "-script", writeScript(t, sessionScript), "-ordem", base, so("session")); err != nil {
		t.Fatal(err)
	}
	out, err := sotraceCmd(t, "-script", writeScript(t, sessionScript), "-comparar", base, so("session"))
	if err != nil {
		t.Fatal(err)
	}
	wantInOrder(t, out, "iguais:")

	other := strings.Replace(sessionScript, "nonce=int:7", "nonce=int:8", 1)
	if out, err = sotraceCmd(t, "-script", writeScript(t, other), "-comparar", base, so("session")); err != nil {
		t.Fatal(err)
	}
	wantInOrder(t, out, "PRIMEIRA DIVERGÊNCIA", "baseline: [java] com/example/Ctx->nonce:I  -> 7", "agora   : [java] com/example/Ctx->nonce:I  -> 8")
}

// TestCompareNeverHidesADifference muda um valor por vez entre o baseline e a execução.
func TestCompareNeverHidesADifference(t *testing.T) { onBothABIs(t, testCompareNeverHidesADifference) }

func testCompareNeverHidesADifference(t *testing.T) {
	long := strings.Repeat("a", 3000)
	call := func(method, sig, arg string) []string {
		return []string{"-classe", "com/example/Session", "-metodo", method, "-assinatura", sig, so("session"), arg}
	}
	finish := "(Lcom/example/Ctx;)Ljava/lang/String;"
	for name, c := range map[string]struct {
		base, got []string
		want      string
	}{
		"fim de um texto longo": {call("finish", finish, "obj:com/example/Ctx{usuario=str:"+long+"x,nonce=int:1}"),
			call("finish", finish, "obj:com/example/Ctx{usuario=str:"+long+"y,nonce=int:1}"), "a diferença está no trecho cortado"},
		"conteúdo de um byte[]": {call("peek", "(Lcom/example/Ctx;)I", "obj:com/example/Ctx{dados=hex:0a0b}"),
			call("peek", "(Lcom/example/Ctx;)I", "obj:com/example/Ctx{dados=hex:0a0c}"), "[java] com/example/Ctx->dados:[B  -> 2 bytes: 0a0c"},
	} {
		base := filepath.Join(t.TempDir(), "base.json")
		if _, err := sotraceCmd(t, append([]string{"-ordem", base}, c.base...)...); err != nil {
			t.Fatal(err)
		}
		out, err := sotraceCmd(t, append([]string{"-comparar", base}, c.got...)...)
		if err != nil {
			t.Fatal(err)
		}
		_, diff, ok := strings.Cut(out, "PRIMEIRA DIVERGÊNCIA")
		if !ok || !strings.Contains(diff, c.want) {
			t.Errorf("%s: não apontou a diferença: %.600s", name, diff)
		}
	}
}

func TestCompareSeesAnotherProcessor(t *testing.T) { onBothABIs(t, testCompareSeesAnotherProcessor) }

func testCompareSeesAnotherProcessor(t *testing.T) {
	base := filepath.Join(t.TempDir(), "base.json")
	args := []string{"-hora", "1700000000", "-semente", "1", "-classe", "com/example/App", "-metodo", "sign",
		"-assinatura", "(Ljava/lang/String;)Ljava/lang/String;", so("probe"), "str:abc"}
	if _, err := sotraceCmd(t, append([]string{"-ordem", base}, args...)...); err != nil {
		t.Fatal(err)
	}
	out, err := sotraceCmd(t, append([]string{"-comparar", base}, args...)...)
	if err != nil {
		t.Fatal(err)
	}
	wantInOrder(t, out, "iguais:") // sem mudar nada, nem os endereços mudam

	b, err := os.ReadFile(base)
	if err != nil {
		t.Fatal(err)
	}
	name, value := "midr_el1", no14("0x410fd083", "0x411fd461")
	if in32() { // só o relógio pode ser lido, e o valor dele não muda com a hora fixa
		name = "cntvct"
		_, rest, _ := strings.Cut(out, "cntvct  (relógio do processador)  -> ")
		value, _, _ = strings.Cut(rest, " ")
	}
	// Mesma faixa numérica dos endereços do emulador, e mesmo assim é um valor.
	if b = bytes.Replace(b, []byte(`"`+value+`"`), []byte(`"0x412fd050"`), 1); os.WriteFile(base, b, 0o600) != nil {
		t.Fatal("não gravou o baseline")
	}
	// Com -ordem no mesmo arquivo: o baseline tem de ser lido antes de ser trocado.
	if out, err = sotraceCmd(t, append([]string{"-comparar", base, "-ordem", base}, args...)...); err != nil {
		t.Fatal(err)
	}
	wantInOrder(t, out, "PRIMEIRA DIVERGÊNCIA", name, "0x412fd050", name, value)
}

func types(t *testing.T, method, sig string, more ...string) string {
	t.Helper()
	return call(t, so("types"), "com/example/Types", method, sig, more...)
}

func last(t *testing.T, method, sig string, more ...string) string {
	t.Helper()
	return call(t, so("last"), "com/example/Last_Call", method, sig, more...)
}

// line é a primeira linha do relatório com o texto.
func line(out, text string) string {
	for l := range strings.Lines(out) {
		if strings.Contains(l, text) {
			return l
		}
	}
	return ""
}

func call(t *testing.T, so, class, method, sig string, more ...string) string {
	t.Helper()
	args := []string{"-classe", class, "-metodo", method, "-assinatura", sig}
	i := slices.Index(more, "--") // antes dele, opções; depois, parâmetros
	args = append(append(append(args, more[:max(i, 0)]...), so), more[i+1:]...)
	out, err := sotraceCmd(t, args...)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	return out
}

func TestReturnsEveryType(t *testing.T) { onBothABIs(t, testReturnsEveryType) }

func testReturnsEveryType(t *testing.T) {
	for _, c := range []struct{ method, sig, want string }{
		{"retInt", "()I", "-5"}, {"retLong", "()J", "-5000000000"}, {"retShort", "()S", "-300"}, {"retByte", "()B", "-2"},
		{"retChar", "()C", "65"}, {"retBool", "()Z", "true"}, {"retFloat", "()F", "1.5"}, {"retDouble", "()D", "-2.25"},
	} {
		wantInOrder(t, types(t, c.method, c.sig), "RESULTADO DA CHAMADA: "+c.want+"\n")
	}
}

func TestPassesEveryType(t *testing.T) { onBothABIs(t, testPassesEveryType) }

func testPassesEveryType(t *testing.T) {
	// 9e12 (pilha) + 8e10 + 7e8 + 1e7 + 5e4 (char 5) + 4000 + 300 + 20 + 1
	out := types(t, "mix", "(BFSDCZJII)D", "--", "byte:1", "float:2", "short:3", "double:4", "char:0x5", "bool:true", "long:7", "int:8", "int:9")
	wantInOrder(t, out, "RESULTADO DA CHAMADA: 9.080710054321e+12\n")
	out = types(t, "mix", "(BFSDCZJII)D", "--", "byte:-1", "float:-0.5", "short:-3", "double:0", "char:0x0", "bool:false", "long:0", "int:0", "int:0")
	wantInOrder(t, out, "RESULTADO DA CHAMADA: -306\n")

	wantInOrder(t, types(t, "sum", "([I)I", "--", "int[]:[5,-20,3]"), "GetIntArrayElements  -> 3 itens: [5 -20 3]",
		"ReleaseIntArrayElements  -> 3 itens: [-12 -20 3]", "RESULTADO DA CHAMADA: -12\n")
	wantInOrder(t, types(t, "second", "([Ljava/lang/String;)Ljava/lang/String;", "--", `str[]:[a,"b, c"]`), `RESULTADO DA CHAMADA: "b, c"`)
}

func TestThisKeepsItsFields(t *testing.T) { onBothABIs(t, testThisKeepsItsFields) }

func testThisKeepsItsFields(t *testing.T) {
	out := types(t, "accumulate", "(I)I", "-this", "obj:com/example/Types{total=int:-10,lista=int[]:[0,1]}", "--", "int:3")
	wantInOrder(t, out, "com/example/Types->total:I  -> -10", "campo final com/example/Types->total:I  -> -7",
		"campo final com/example/Types->lista:[I  -> 2 itens: [-7 1]", "RESULTADO DA CHAMADA: -7\n")

	call := func(more string) string {
		return `{"classe":"com/example/Types","metodo":"accumulate","assinatura":"(I)I","args":["int:1"],` + more + `}`
	}
	out, err := sotraceCmd(t, "-script", writeScript(t, "["+strings.Join([]string{
		call(`"this":"obj#a:com/example/Types{total=int:10}"`),
		call(`"instancia":true`), // continua no mesmo
		call(`"this":"obj:com/example/Types{total=int:50}"`),
		call(`"this":"@a"`), // volta ao primeiro
	}, ",")+"]"), so("types"))
	if err != nil {
		t.Fatal(err)
	}
	wantInOrder(t, out, ".accumulate -> 11\n", ".accumulate -> 12\n", ".accumulate -> 51\n", ".accumulate -> 13\n")
}

func TestScriptReusesANamedObject(t *testing.T) { onBothABIs(t, testScriptReusesANamedObject) }

func testScriptReusesANamedObject(t *testing.T) {
	inherited := func(arg string) string {
		return `{"classe":"com/example/Types","metodo":"inherited","assinatura":"(Lcom/example/Base;)I","args":["` + arg + `"]}`
	}
	// O campo é procurado pela classe mãe: tem de achar o valor, e a gravação tem de valer pelos dois nomes.
	out, err := sotraceCmd(t, "-script", writeScript(t, "["+inherited("obj#o:com/example/Filha{n=int:1}")+","+inherited("@o")+","+
		inherited("@o")+"]"), so("types"))
	if err != nil {
		t.Fatal(err)
	}
	wantInOrder(t, out, "com/example/Base->n:I  -> 1 | 0 | -1", "campo final com/example/Filha->n:I  -> 0 | -1 | -2",
		"[1] com/example/Types.inherited -> 0\n", "[2] com/example/Types.inherited -> -1\n", "[3] com/example/Types.inherited -> -2\n")
}

func TestScreenShowsWhatWasWritten(t *testing.T) { onBothABIs(t, testScreenShowsWhatWasWritten) }

func testScreenShowsWhatWasWritten(t *testing.T) {
	wantInOrder(t, types(t, "copy", "()V"), "  memcpy  (", "\n      gravou parâmetro 1: 3 bytes: 010203\n")
}

func TestSVCWithANumberIsDirect(t *testing.T) { onBothABIs(t, testSVCWithANumberIsDirect) }

func testSVCWithANumberIsDirect(t *testing.T) {
	out := types(t, "svc", "()I")
	wantInOrder(t, out, "getpid  (direto, sem passar pela libc)", "types.so+0x", "RESULTADO DA CHAMADA: 28859")
}

func TestCompareIgnoresLeftovers(t *testing.T) { onBothABIs(t, testCompareIgnoresLeftovers) }

func testCompareIgnoresLeftovers(t *testing.T) {
	for method, want := range map[string]string{"leftover": "iguais:", "leftoverUnknown": "CONFERIR: em 1 pedido(s) mudou um registrador"} {
		base := filepath.Join(t.TempDir(), "base.json")
		types(t, method, "(I)V", "-ordem", base, "--", "int:1")
		wantInOrder(t, types(t, method, "(I)V", "-comparar", base, "--", "int:2"), want)
	}
}

func TestLastCallOfTheMethodIsComplete(t *testing.T) {
	onBothABIs(t, testLastCallOfTheMethodIsComplete)
}

func testLastCallOfTheMethodIsComplete(t *testing.T) {
	callers := map[string]string{"number": "0xc34", "copy": "0xc54", "fill": "0xc64"}
	if in32() {
		callers = map[string]string{"number": "0x7e0", "copy": "0x7fc", "fill": "0x816"}
	}
	wantInOrder(t, last(t, "number", "()I"), `atoi  ("4321")  -> 4321  [last.so+`+callers["number"]+",")
	if to, back, _ := strings.Cut(line(last(t, "copy", "(I)V", "--", "int:1"), "memcpy  ("), ", "); !strings.Contains(back, "-> "+strings.TrimPrefix(to, "  memcpy  (")+"  [") {
		t.Errorf("a memcpy devolve o destino, %s, e não %s", to, back)
	}
	for _, c := range []struct{ method, name string }{{"copy", "memcpy"}, {"fill", "libcompanion.so!companion_fill"}} {
		// Sem a semente, o que sobra num registrador muda e, de vez em quando, parece um número.
		base := filepath.Join(t.TempDir(), "base.json")
		wantInOrder(t, last(t, c.method, "(I)V", "-semente", "1", "-hora", "1700000000", "-ordem", base, "--", "int:1"), c.name+"  (", "[last.so+"+callers[c.method]+",", "gravou parâmetro 1: 1 bytes: 01")
		wantInOrder(t, last(t, c.method, "(I)V", "-semente", "1", "-hora", "1700000000", "-comparar", base, "--", "int:1"), "iguais:")
		wantInOrder(t, last(t, c.method, "(I)V", "-semente", "1", "-hora", "1700000000", "-comparar", base, "--", "int:2"), "PRIMEIRA DIVERGÊNCIA", c.name, "bytes: 01", c.name, "bytes: 02")
	}
}

func TestNoReturnFunctionDoesNotReturn(t *testing.T) {
	onBothABIs(t, testNoReturnFunctionDoesNotReturn)
}

func testNoReturnFunctionDoesNotReturn(t *testing.T) {
	out := last(t, "noreturn", "()I")
	// companion_jump terminou chamando uma função da .so, e é ela que volta: o resultado tem de aparecer.
	wantInOrder(t, out, "setjmp  (", "libcompanion.so!companion_leave  (", "libcompanion.so!companion_jump  (", ")  -> 7", "RESULTADO DA CHAMADA: 8\n")
	for line := range strings.Lines(out) {
		if strings.Contains(line, "companion_leave") && !strings.Contains(line, "-> não voltou") {
			t.Errorf("pareceu que voltou: %s", line)
		}
	}
	if strings.Contains(out, "after_leave") {
		t.Error("uma chamada de volta apareceu como pedido da .so")
	}
}

func TestSeesTheLibrariesThatCameAlong(t *testing.T) {
	onBothABIs(t, testSeesTheLibrariesThatCameAlong)
}

func testSeesTheLibrariesThatCameAlong(t *testing.T) {
	out := last(t, "companion", "()I")
	wantInOrder(t, out, "libcompanion.so!companion_sum  ("+regs("x0=2, x1=3"), ")  -> 5  [last.so+", "libcompanion.so!index  ("+regs("x0=4, x1=5"), ")  -> 45",
		"RESULTADO DA CHAMADA: 51\n")
	_, uncalled, _ := strings.Cut(out, "funções importadas não chamadas")
	if strings.Contains(uncalled, "companion_sum") || strings.Contains(uncalled, "index") || !strings.Contains(uncalled, "companion_fill") {
		t.Errorf("a lista do que não foi chamado está errada: %s", uncalled)
	}
}

func TestAnswersWithListsAndObjects(t *testing.T) { onBothABIs(t, testAnswersWithListsAndObjects) }

func testAnswersWithListsAndObjects(t *testing.T) {
	out := last(t, "answers", "()I", "-respostas", testdata+"listas.json", "--")
	// 7 da lista; 41 e 42 do campo, que só sobe se o objeto for o mesmo nas duas; 7 letras do segundo texto.
	wantInOrder(t, out, "nums()[I  -> 2 itens: [7 8]", `-> 2 itens: ["um" "três, 3"]`, "RESULTADO DA CHAMADA: 741427\n")

	for name, c := range map[string]struct{ key, value, want string }{
		"lista com item errado": {"a/B->n()[I", `[1,"x"]`, "item 2"},
		"número grande demais":  {"a/B->n()I", "3000000000", "não cabe"},
		"texto para objeto":     {"a/B->o()La/C;", `"abc"`, "abc"},
		"objeto malformado":     {"a/B->o()La/C;", `"obj:a/C{v}"`, "nome=valor"},
		"objeto de outro jeito": {"a/B->o()La/C;", `{"classe":"a/C","campos":{}}`, "use \"obj:"},
		"lista para texto":      {"a/B->s()Ljava/lang/String;", `["a"]`, "lista"},
		"chave sem o tipo":      {"a/B->s", `"a"`, "a chave precisa"},
	} {
		path := writeScript(t, `{"java":{"`+c.key+`":`+c.value+`}}`)
		if _, err := sotraceCmd(t, "-respostas", path, so("last")); err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), c.key) {
			t.Errorf("%s: erro = %v, queria algo com %q", name, err, c.want)
		}
	}
}

func TestListsWhatCanBeCalled(t *testing.T) { onBothABIs(t, testListsWhatCanBeCalled) }

func testListsWhatCanBeCalled(t *testing.T) {
	out, err := sotraceCmd(t, so("last"))
	if err != nil {
		t.Fatal(err)
	}
	wantInOrder(t, out, "MÉTODOS NATIVOS EXPORTADOS", "com/example/Last_Call answers  [last.so+0x", "com/example/Last_Call number  [last.so+"+map[bool]string{true: "0x7d4", false: "0xc2c"}[in32()],
		"com/example/Last_Call twice (I) [last.so+0x", "com/example/Last_Call twice (Ljava/lang/String;[B) [last.so+0x")
	if strings.Contains(out, "REGISTRADOS") {
		t.Error("mostrou uma lista vazia de métodos registrados")
	}
	if out, err = sotraceCmd(t, so("libcompanion")); err != nil {
		t.Fatal(err)
	}
	wantInOrder(t, out, "NENHUM MÉTODO NATIVO")
}

// Os bytes de um emoji são os do Android: 6 dele e 2 do acento.
func TestEmojiHasTheBytesOfADevice(t *testing.T) { onBothABIs(t, testEmojiHasTheBytesOfADevice) }

func testEmojiHasTheBytesOfADevice(t *testing.T) {
	wantInOrder(t, last(t, "bytes", "(Ljava/lang/String;)I", "--", "str:á😀"), `GetStringUTFLength  ("á😀")  -> 8`)
}

func reals(t *testing.T, method, sig string, more ...string) string {
	t.Helper()
	return call(t, so("reals"), "com/example/Reals", method, sig, more...)
}

func TestShowsReals(t *testing.T) { onBothABIs(t, testShowsReals) }

func testShowsReals(t *testing.T) {
	wantInOrder(t, reals(t, "math", "(D)D", "--", "double:0.5"), "sin  (0.5)  -> 0.479425538604203 ", "pow  (0.5, 3)  -> 0.125 ", "ldexp  (0.5, 4)  -> 8 ",
		"frexp  (0.5, 0x", ")  -> 0.5 ", `atof  ("2.75")  -> 2.75 `, "fma  (0.5, 2, 1)  -> 2 ", "sqrtf  (2.25)  -> 1.5 ", "atan2f  (1, 0)  -> 1.5707964 ",
		`strtof  ("-0.5", 0x0)  -> -0.5 `, "lround  (0.5)  -> 1 ", "RESULTADO DA CHAMADA: 17.42522202831978")
	// De uma função desconhecida, só os que a .so preparou para ela.
	out := reals(t, "unknown", "()D")
	if in32() { // vão nos registradores comuns, e o tipo deles não se sabe
		wantInOrder(t, out, "companion_scale  (r0=0, r1=0x3ff80000, r2=3, r3=0x3e800000)", "companion_plain  (r0=41, ", "-> 42 ")
	} else {
		wantInOrder(t, out, "companion_scale  (x0=3, ", ", d0=1.5, d1=0.25)", ", d0=4.75 ", "companion_plain  (x0=41, ", "-> 42 ")
	}
	if _, plain, _ := strings.Cut(out, "companion_plain  ("); strings.Contains(plain[:strings.Index(plain, "\n")], "d0=") {
		t.Errorf("mostrou reais numa função que não recebe nenhum: %s", plain)
	}
	wantInOrder(t, reals(t, "fields", "()V"), "Reals->f:F  (1.25)", "Reals->d:D  (-2.5)", "Reals->b:B  (-7)")
}

func TestRealsOfAnExportedFunction(t *testing.T) { onBothABIs(t, testRealsOfAnExportedFunction) }

func testRealsOfAnExportedFunction(t *testing.T) {
	for _, c := range []struct{ symbol, want string }{
		{"mixed int:3 double:1.5 str:abcd float:0.25", "se ela devolve float ou double: 8.75"},
		{"half float:3", "se ela devolve float ou double: 1.5"},
	} {
		f := strings.Fields(c.symbol)
		out, err := sotraceCmd(t, append([]string{"-funcao", f[0], so("reals")}, f[1:]...)...)
		if err != nil {
			t.Fatal(err)
		}
		if in32() { // o tamanho do que voltou diz qual dos dois
			c.want = strings.Replace(c.want, "float ou double", map[string]string{"mixed": "double", "half": "float"}[f[0]], 1)
		}
		wantInOrder(t, out, "RESULTADO DA CHAMADA", c.want)
	}
	if _, err := sotraceCmd(t, "-funcao", "half", so("reals"), "float:x"); err == nil {
		t.Error("aceitou float:x")
	}
}

// Quem responde o que falta é a biblioteca Java do gonidbg, e o relatório mostra o que a .so recebeu dela.
func TestShowsWhatTheLibraryAnswered(t *testing.T) { onBothABIs(t, testShowsWhatTheLibraryAnswered) }

func testShowsWhatTheLibraryAnswered(t *testing.T) {
	const sig, ctx = "(Landroid/content/Context;)Ljava/lang/Object;", "obj:android/app/Application{}"
	for _, follow := range [][]string{nil, {"-seguir=false"}} { // ela também vem antes do objeto vazio de -seguir
		out := reals(t, "library", sig, append(slices.Clone(follow), "--", ctx)...)
		missing, rest, _ := strings.Cut(out, "== VEIO DO EMULADOR, E NÃO DO SEU APARELHO (ele diz ser um "+no14("google Nexus 5X", "motorola edge 50 pro")+"): 1 ==")
		wantInOrder(t, missing, "FALTA RESPONDER: 2", "getPackageName", "App->nobody")
		wantInOrder(t, rest, "SDK_INT:I  -> "+map[string]string{"": "23", "14": "34", "15": "35", "16": "36"}[os.Getenv("SOTRACE_ANDROID")], "== JAVA (JNI)", "HashMap-><init>()V  -> <java/util/HashMap> {}", `("k", "v1")  -> nulo`, `("k", "v2")  -> "v1"`,
			"isEmpty()Z  -> false", `("x")  -> exceção java/lang/NumberFormatException: "`+no14("Invalid int: ", "For input string: ")+`\"x\""`, "RESULTADO DA CHAMADA: <java/util/HashMap> {k=v2}")
	}
	// O modelo de respostas pede também o que veio do emulador.
	model := filepath.Join(t.TempDir(), "modelo.json")
	reals(t, "library", sig, "-modelo", model, "--", ctx)
	b, err := os.ReadFile(model)
	if err != nil {
		t.Fatal(err)
	}
	wantInOrder(t, string(b), "VERSION->SDK_INT:I", "PREENCHER")
	// Uma resposta zero, falsa ou nula vale, mesmo onde a biblioteca sabe outra coisa.
	answers := filepath.Join(t.TempDir(), "respostas.json")
	if err := os.WriteFile(answers, []byte(`{"java":{"android/os/Build$VERSION->SDK_INT:I":0,"com/example/App->nobody()Ljava/lang/String;":null,"java/util/HashMap->isEmpty()Z":false,
		"java/util/Map->put(Ljava/lang/Object;Ljava/lang/Object;)Ljava/lang/Object;":null}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out := reals(t, "library", sig, "-respostas", answers, "--", ctx)
	wantInOrder(t, out, "== JAVA (JNI)", `("k", "v1")  -> nulo`, `("k", "v2")  -> nulo`, "isEmpty()Z  -> false", "SDK_INT:I  -> 0 ", "App->nobody()Ljava/lang/String;  -> nulo",
		"RESULTADO DA CHAMADA: <java/util/HashMap> {}") // nada foi posto no mapa: quem respondeu foi o arquivo
	for _, unwanted := range []string{"VEIO DO EMULADOR", "CONFERIR", "App->nobody()Ljava/lang/String;  -> nada"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("sobrou %q em:\n%s", unwanted, out)
		}
	}
}

// kernel chama um método de testdata/kernel.so e devolve cada pedido como "nome | parâmetros | resultado".
func kernel(t *testing.T, method string) string {
	t.Helper()
	return kernelOf(t, so("kernel"), "com/example/Kernel", method, "()I")
}

func kernelOf(t *testing.T, so, class, method, sig string) string {
	t.Helper()
	order := filepath.Join(t.TempDir(), "ordem.json")
	call(t, so, class, method, sig, "-hora", "1700000000", "-semente", "1", "-respostas", testdata+"kernel.json", "-ordem", order, "--")
	var b strings.Builder
	for _, o := range ordered(t, order) {
		if o.Kind != sotrace.KindLibFile && o.Kind != sotrace.KindOther {
			b.WriteString(strings.Join([]string{o.Name, o.Args, o.Result}, " | ") + "\n")
		}
	}
	return b.String()
}

func TestKernelRequests(t *testing.T) { onBothABIs(t, testKernelRequests) }

func testKernelRequests(t *testing.T) {
	renamed := "renameat"
	if v := os.Getenv("SOTRACE_ANDROID"); v == "15" || v == "16" { // the only call that newer kernels have
		renamed = "renameat2"
	}
	wantInOrder(t, kernel(t, "files"),
		`openat | "/data/a.txt" | abriu`, `dup | "/data/a.txt" | 4`, `read | "/data/a.txt" | "0123"`,
		`lseek | "/data/a.txt", 0 a partir do começo | 0`, `pread64 | "/data/a.txt", a partir de 2 | "234"`, `pread64 | "/data/a.txt", a partir de 5000000000 | vazio`, `readv | "/data/a.txt" | "01" + "234"`,
		`fcntl | "/data/a.txt", 0x0, 0x32 | 50`, `read | "/data/a.txt" | "56"`, // pelos descritores duplicados
		`newfstatat | "/data/a.txt" | modo 100644, dono 10000, 10 bytes`, `statfs | "/data" | tipo `+no14("0xef53", "0xf2f52010"), `faccessat | "/nao/existe" | ENOENT`,
		`openat | "/data/local/tmp/novo.txt", para escrever, criando | abriu`, `write | "/data/local/tmp/novo.txt" | escreveu "gravado"`,
		`writev | "/data/local/tmp/novo.txt" | "um" + "dois"`, `ftruncate | "/data/local/tmp/novo.txt", 3 bytes | 0`,
		renamed+` | "/data/local/tmp/novo.txt" para "/data/local/tmp/outro.txt" | 0`, `unlinkat | "/data/local/tmp/outro.txt" | 0`,
		`getdents64 | "/proc/self" | . .. `+no14("auxv", "attr auxv"), `getdents64 | "/proc/self" | vazio`, `getcwd |  | "/"`)
	wantInOrder(t, kernel(t, "net"), "connect | fd 7, [2001:db8::1]:443 | EBADF", `connect | fd 7, unix "/dev/socket/x" | EBADF`,
		`bind | fd 7, unix "\x00abs" | EBADF`, `sendto | fd 7, 192.0.2.1:53, "dado" | EBADF`, "connect | fd 7, sem endereço | EBADF")
	cores := "8 bytes: ff00000000000000" // um long
	if in32() {
		cores = "4 bytes: ff000000"
	}
	wantInOrder(t, kernel(t, "misc"), "gettimeofday |  | 1700000000.000000 s", "sched_getaffinity | ", cores,
		"getrandom | 1500 bytes | 1500 bytes: ", " [ao todo 1500 bytes, sha256 ", "clock_getres | relógio 0 | 0.000000001 s", "ptrace | 0, 0, 0 | 0")
}

func TestJavaAnswersOfEveryType(t *testing.T) { onBothABIs(t, testJavaAnswersOfEveryType) }

func testJavaAnswersOfEveryType(t *testing.T) {
	const k, p = "com/example/Kernel->", "com/example/Pessoa->"
	wantInOrder(t, kernel(t, "java"),
		k+"mz()Z |  | true", k+"mb()B |  | -1", k+"mc()C |  | 65", k+"ms()S |  | -2", k+"mi()I |  | -3", k+"mj()J |  | -4", k+"mf()F |  | 1.25", k+"md()D |  | -2.5",
		k+"fz:Z |  | true", k+"fb:B |  | -1", k+"fc:C |  | 65", k+"fs:S |  | -2", k+"fi:I |  | -3", k+"fj:J |  | -4", k+"ff:F |  | 1.25", k+"fd:D |  | -2.5",
		k+"fo:[D |  | 2 itens: [1.5 -2]", "escreveu "+k+"fi:I | -7", k+"fi:I |  | -7", p+"<init>(IF)V | -3, 2.5", p+"go(S)V | -4", p+"nv()I |  | -9")
}

// Em 32 bits, um double ou um número de 64 bits ocupa duas palavras, a primeira par.
func TestWideNumbers(t *testing.T) { onBothABIs(t, testWideNumbers) }

func testWideNumbers(t *testing.T) {
	out, err := sotraceCmd(t, "-funcao", "mixed", so("reals"), "int:-3", "double:1.5", "str:abcd", "float:0.25")
	if err != nil {
		t.Fatal(err)
	}
	wantInOrder(t, out, "se ela devolve ", "double: -0.25") // -4.5 + 4 + 0.25
	wantInOrder(t, reals(t, "wide", "()J"), "[kernel] lseek  (fd -1, 5000000000 a partir do começo)", `atoll  ("-5000000000")  -> -5000000000 `, "llabs  (", ")  -> 5000000000 ", `strtoll  ("7000000000", 0x0, 10)  -> 7000000000 `,
		"llround  (3e+09)  -> 3000000000 ", "lseek64  (-1, ", ", 0)  -> -1 ", "RESULTADO DA CHAMADA: 14999999999\n")
}

// Só em 32 bits: as rotinas que o kernel empresta não são código da .so, e o trampolim do linker não é quem chamou.
func TestKernelHelpersAndVeneers(t *testing.T) {
	const lib = testdata + "arm32/jumps.so"
	out := call(t, lib, "com/example/Jumps", "kernelHelpers", "()I")
	if wantInOrder(t, out, `atoi  ("12")  -> 12  [jumps.so+0x1b44`, "RESULTADO DA CHAMADA: 12\n"); strings.Contains(out, "gerado") {
		t.Errorf("tomou a rotina do kernel por código gerado:\n%s", out)
	}
	wantInOrder(t, call(t, lib, "com/example/Jumps", "lastThroughVeneer", "()I"), `atoi  ("34")  -> 34  [jumps.so+0x1b5c`, "RESULTADO DA CHAMADA: 34\n")
	wantInOrder(t, call(t, lib, "com/example/Jumps", "byRegister", "()I"), `atoi  ("56")  -> 56  [jumps.so+0x1cae`, "RESULTADO DA CHAMADA: 57\n")
}

func TestOldKernelCalls(t *testing.T) {
	out := kernelOf(t, testdata+"arm32/jumps.so", "com/example/Jumps", "oldCalls", "()V")
	wantInOrder(t, out, `openat | "/data/a.txt" | abriu`, `lseek | "/data/a.txt", -4 a partir do fim | 6`, `lseek | "/data/a.txt", 4294967301 a partir do começo | `,
		`ftruncate | "/data/a.txt", 4294967303 bytes | `, "mmap | 0x0, len=0x1000, prot=0x1, flags=0x2, fd=3, off=0x3000 | 0x",
		`newfstatat | "/data/a.txt" | modo 100644`, `faccessat | "/nao/existe" | ENOENT`, `readlinkat | "/nao/existe" | ENOENT`,
		`openat | "/data/local/tmp/novo.txt", para escrever, criando | abriu`, `fchmodat | "/data/local/tmp/novo.txt", modo 640 | 0`,
		`renameat | "/data/local/tmp/novo.txt" para "/data/local/tmp/outro.txt" | 0`, `unlinkat | "/data/local/tmp/outro.txt" | 0`,
		`mkdirat | "/data/local/tmp/pasta" | 0`, `unlinkat | "/data/local/tmp/pasta" | 0`, `sendto | fd 3, sem endereço, "dado" | ENOTSOCK`)
}

// O que não rodou aparece sem o que só parece ser um pedido, e o relógio sai inteiro.
func TestIdleCodeAndClock(t *testing.T) {
	const lib = testdata + "arm32/jumps.so"
	out := call(t, lib, "com/example/Jumps", "clock", "()J")
	wantInOrder(t, out, "chamadas diretas ao kernel: 2\n", "jumps.so+0x1ad6, jumps.so+0x1b1c\n", "leituras do processador: 2\n", "jumps.so+0x1ad8 midr, jumps.so+0x1b20 cntvct\n")
	if strings.Contains(out, "guard") {
		t.Error("mostrou a leitura da proteção da pilha")
	}
	_, v, _ := strings.Cut(line(out, "cntvct  ("), "-> ")
	v, _, _ = strings.Cut(v, " ")
	got, err := strconv.ParseInt(v, 0, 64)
	if _, res, _ := strings.Cut(out, "RESULTADO DA CHAMADA: "); err != nil || strconv.FormatInt(got, 10) != strings.TrimSpace(res) {
		t.Errorf("o relógio saiu %s (%v), e a .so recebeu %s", v, err, res)
	}
}

func TestMemShowsTheNewValue(t *testing.T) { onBothABIs(t, testMemShowsTheNewValue) }

func testMemShowsTheNewValue(t *testing.T) {
	out := call(t, so("kernel"), "com/example/Kernel", "mem", "(I)I", "-mem", "--", "int:-5")
	if in32() {
		wantInOrder(t, out, "ESCRITAS", `escreveu em kernel.so!text  (4 bytes)  -> "novi"`, "escreveu em kernel.so!numbers+0x4  (4 bytes)  -> 0xfffffffb")
		return
	}
	wantInOrder(t, out, "ESCRITAS", `escreveu em kernel.so!text  (8 bytes)  -> "novivo!!"`, "escreveu em kernel.so!numbers+0x8  (8 bytes)  -> 0xfffffffffffffffb")
}

func TestRejectsBadUsage(t *testing.T) {
	libs = testdata
	ok := writeScript(t, sessionScript)
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"sem .so":               {nil, "falta a .so"},
		"opção desconhecida":    {[]string{"-naoexiste", so("session")}, "naoexiste"},
		"método sem classe":     {[]string{"-metodo", "x", so("session")}, "-classe e -assinatura"},
		"script com método":     {[]string{"-script", ok, "-funcao", "x", so("session")}, "-script não combina"},
		"script vazio":          {[]string{"-script", writeScript(t, `[]`), so("session")}, "nenhuma chamada"},
		"script com campo":      {[]string{"-script", writeScript(t, `[{"clase":"x"}]`), so("session")}, "clase"},
		"script sem assinatura": {[]string{"-script", writeScript(t, `[{"classe":"C","metodo":"m"}]`), so("session")}, "C.m"},
		"script que não existe": {[]string{"-script", "nao-existe.json", so("session")}, "nao-existe.json"},
		".so que não existe":    {[]string{"nao-existe.so"}, "nao-existe.so"},
		"parâmetro a menos":     {[]string{"-classe", "C", "-metodo", "m", "-assinatura", "(I)V", so("session")}, "pede 1 parâmetro(s), e vieram 0"},
		"parâmetro a mais":      {[]string{"-classe", "C", "-metodo", "m", "-assinatura", "()V", so("session"), "int:1"}, "pede 0 parâmetro(s), e vieram 1"},
		"tipo trocado":          {[]string{"-classe", "C", "-metodo", "m", "-assinatura", "(Ljava/lang/String;)V", so("session"), "int:1"}, "pede Ljava/lang/String;"},
		"assinatura errada":     {[]string{"-classe", "C", "-metodo", "m", "-assinatura", "(Q)V", so("session"), "int:1"}, "assinatura inválida"},
		"this sem objeto":       {[]string{"-classe", "C", "-metodo", "m", "-assinatura", "()V", "-this", "int:1", so("session")}, "this precisa"},
		"this sem método":       {[]string{"-this", "obj:C{}", so("session")}, "só valem com -metodo"},
		"objeto sem nome antes": {[]string{"-script", writeScript(t, `[{"classe":"C","metodo":"m","assinatura":"(LX;)V","args":["@x"]}]`), so("session")}, "@x não foi criado"},
		"nome repetido": {[]string{"-script", writeScript(t, `[{"classe":"C","metodo":"m","assinatura":"(LX;LX;)V","args":["obj#x:X{}","obj#x:X{}"]}]`), so("session")},
			"já existe um objeto"},
		"objeto malformado":       {[]string{"-classe", "C", "-metodo", "m", "-assinatura", "(LX;)V", so("session"), "obj:X{a}"}, "nome=valor"},
		"baseline que não existe": {[]string{"-comparar", "nao-existe.json", so("session")}, "nao-existe.json"},
	} {
		if _, err := sotraceCmd(t, c.args...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: erro = %v, queria algo com %q", name, err, c.want)
		}
	}
}

func TestChoosesTheAndroid(t *testing.T) {
	t.Setenv("SOTRACE_ANDROID", "")
	libs = testdata
	model := func(args ...string) string {
		out, err := sotraceCmd(t, append(args, "-classe", "com/example/App", "-metodo", "sign", "-assinatura", "(Ljava/lang/String;)Ljava/lang/String;", so("probe"), "str:abc")...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	wantInOrder(t, model(), "Build->MODEL", `"Nexus 5X"`)
	wantInOrder(t, model("-android", "14"), "Build->MODEL", `"motorola edge 50 pro"`)
	for _, dir := range []string{testdata, testdata + "arm32/"} { // a libc do 14 tem várias strlen e escolhe uma ao carregar
		out, err := sotraceCmd(t, "-android", "14", "-funcao", "mixed", dir+"reals.so", "int:2", "double:1.5", "str:abcde", "float:0.5")
		if err != nil {
			t.Fatal(err)
		}
		wantInOrder(t, out, `strlen  ("abcde")  -> 5`)
	}
	wantInOrder(t, model("-aparelho", "generic"), "ele diz ser um Android AOSP on ARM64", "Build->MODEL", `"AOSP on ARM64"`) // e, sozinho, já escolhe o 14
	file := filepath.Join(t.TempDir(), "meu.json")
	if err := os.WriteFile(file, []byte(`{"properties":{"ro.product.model":"Meu","ro.product.brand":"Marca","ro.build.version.sdk":"23","ro.build.fingerprint":"f"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	wantInOrder(t, model("-aparelho", file), "ele diz ser um Marca Meu", "Build->MODEL", `"Meu"`)
	for _, name := range []string{"nenhum", file + ".x"} {
		if _, err := sotraceCmd(t, "-aparelho", name, so("probe")); err == nil || !strings.Contains(err.Error(), "motorola-edge-50-pro") {
			t.Errorf("aceitou o aparelho %s: %v", name, err)
		}
	}
	if _, err := sotraceCmd(t, "-android", "9", so("probe")); err == nil || !strings.Contains(err.Error(), "escolha 6, 14, 15 ou 16") {
		t.Errorf("aceitou o Android 9: %v", err)
	}
}

func TestShowsTheSensors(t *testing.T) { onBothABIs(t, testShowsTheSensors) }

func testShowsTheSensors(t *testing.T) {
	out, err := sotraceCmd(t, "-hora", "1700000000", "-funcao", "ask", so("sensors"))
	if err != nil {
		t.Fatal(err)
	}
	accel, first := no14("BMI160 accelerometer", "icm4x6xx Accelerometer Non-wakeup"), no14("RPR0521 Proximity Sensor", "icm4x6xx Accelerometer Non-wakeup")
	density, count := no14("420", "450"), no14("24", "38")
	wantInOrder(t, out, "VEIO DO EMULADOR", "[sensores] ASensorManager_getSensorList  -> "+count, `ASensorManager_getDefaultSensor  (1)  -> "`+accel+`"`,
		"ASensorEventQueue_getEvents  -> 8, tipo 5: ", ", tipo 1: 0.0", ", ...  [", "AConfiguration_getDensity  -> "+density)
	wantInOrder(t, out, "== SENSORES E TELA (NDK)", `ASensorManager_getInstanceForPackage  ("com.example")  -> achou`, `ASensor_getName  ("`+first+`")  -> "`+first+`"`,
		`ASensor_getResolution  ("`+accel+`")  -> 0.0023`, "ASensorManager_getDefaultSensor  (21)  -> nenhum", `ASensorEventQueue_registerSensor  ("`+accel+`", 20000)  -> 0`,
		`AConfiguration_getLanguage  -> "`+no14("en", "pt")+`"`, "ALooper_pollOnce  (1000)  -> -3")
	if strings.Contains(out, "FALTA RESPONDER") || strings.Contains(out, "leu dados de libandroid") {
		t.Errorf("sobrou o que não é da .so:\n%s", out)
	}
}
