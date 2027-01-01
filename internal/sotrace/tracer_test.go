package sotrace

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/suelsilva/gonidbg/dvm"
	"github.com/suelsilva/gonidbg/emulator"
)

// TestMain roda tudo no Android 14 na versão que SOTRACE_ANDROID diz: 14, 15 ou 16.
func TestMain(m *testing.M) {
	if v, err := strconv.Atoi(os.Getenv("SOTRACE_ANDROID")); err == nil {
		defaultAndroid = v
	}
	os.Exit(m.Run())
}

// no14 escolhe o que esperar em cada versão do Android.
func no14(six, fourteen string) string {
	if defaultAndroid >= 14 {
		return fourteen
	}
	return six
}

// libs é a pasta das .so do teste em curso: as mesmas fontes, compiladas para 64 ou para 32 bits.
var libs string

func onBothABIs(t *testing.T, fn func(*testing.T)) {
	t.Helper()
	for name, dir := range map[string]string{"64 bits": "testdata/", "32 bits": "testdata/arm32/"} {
		t.Run(name, func(t *testing.T) {
			libs = dir
			fn(t)
		})
	}
}

// in32 diz se o teste em curso é o de 32 bits.
func in32() bool { return libs != "testdata/" }

// runProbe carrega probe.so, que faz um pedido de cada tipo, e chama o método dela.
func runProbe(t *testing.T, cfg Config) (*Report, string) {
	t.Helper()
	cfg.SOPath = libs + "probe.so"
	tr, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := tr.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := tr.Load(); err != nil {
		t.Fatal(err)
	}
	var out string
	err = tr.Do(func(e *emulator.Emulator) error {
		h, err := e.CallNativeStatic("com/example/App", "sign", "(Ljava/lang/String;)Ljava/lang/String;", emulator.ArgString("abc"))
		if err != nil {
			return err
		}
		out, _ = e.NativeObject(h).Value.(string)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tr.Report(), out
}

func find(r *Report, k Kind, name, args string) *Event {
	for _, ev := range r.Events {
		if ev.Kind == k && strings.HasPrefix(ev.Name, name) && strings.Contains(ev.Args, args) {
			return ev
		}
	}
	return nil
}

func TestSeesEveryKindOfRequest(t *testing.T) { onBothABIs(t, testSeesEveryKindOfRequest) }

func testSeesEveryKindOfRequest(t *testing.T) {
	r, _ := runProbe(t, Config{Follow: true})
	for _, c := range []struct {
		kind       Kind
		name, args string
		status     Status
		phase      string
	}{
		{KindProp, "__system_property_get", "ro.carga.teste", StatusMissing, "carga"},
		{KindJava, "JavaVM->GetEnv", "", StatusOK, "carga"},
		{KindJava, "com/example/App->getDeviceId()", "", StatusMissing, "chamada"},
		{KindJava, "android/content/Context->getContentResolver()", "", StatusOK, "chamada"},
		{KindJava, "android/provider/Settings$Secure->getString(", "android_id", StatusMissing, "chamada"},
		{KindJava, "android/os/Build->MODEL:", "", StatusDefault, "chamada"},
		{KindProp, "__system_property_get", "ro.product.model", StatusDefault, "chamada"},
		{KindProp, "__system_property_find", "ro.teste.find", StatusMissing, "chamada"},
		{KindFile, "openat", "/proc/cpuinfo", StatusOK, "chamada"},
		{KindFile, "openat", `"/system/xbin/teste-direto", direto`, StatusMissing, "chamada"},
		{KindCPU, map[bool]string{true: "cntvct", false: "midr_el1"}[in32()], "", StatusOK, "chamada"},
		{KindCPU, "cntvct", "relógio", StatusOK, "chamada"},
		{KindMemory, "leu o código de libc.so!gettid", "", StatusOK, "chamada"},
		{KindMemory, "rodou código gerado na memória", "", StatusOK, "chamada"},
		{KindSystem, "getpid", "", StatusOK, "chamada"}, // chamada pelo código gerado na memória
		{KindSystem, "uname", "", StatusOK, "chamada"},
		{KindSystem, "getauxval", "16", StatusOK, "chamada"},
		{KindTime, "clock_gettime", "0", StatusOK, "chamada"},
		{KindRandom, "arc4random", "", StatusOK, "chamada"},
		{KindLoader, "dlopen", "libnaoexiste.so", StatusMissing, "chamada"},
		{KindLoader, "dlsym", "gettid", StatusOK, "chamada"},
		{KindCompare, "strstr", "procurado", StatusOK, "chamada"},
	} {
		ev := find(r, c.kind, c.name, c.args)
		switch {
		case ev == nil:
			t.Errorf("não viu %s %s (%s)", c.kind, c.name, c.args)
		case ev.Status != c.status || ev.Phase != c.phase:
			t.Errorf("%s %s: situação %q na %q, queria %q na %q", c.kind, c.name, ev.Status, ev.Phase, c.status, c.phase)
		}
	}
	if len(r.Code) != 1 || r.Code[0].Executed == 0 {
		t.Errorf("não viu a leitura do próprio código: %+v", r.Code)
	}
	if len(r.Gaps.SVC) != 1 || len(r.Gaps.MRS) != 1 || !strings.Contains(strings.Join(r.Gaps.Imports, " "), "rename") {
		t.Errorf("o que não rodou saiu errado: %+v", r.Gaps)
	}
}

func TestAnswersFile(t *testing.T) { onBothABIs(t, testAnswersFile) }

func testAnswersFile(t *testing.T) {
	a, err := ReadAnswers("testdata/respostas.json")
	if err != nil {
		t.Fatal(err)
	}
	r, out := runProbe(t, Config{Follow: true, Answers: a})
	if out != "aparelho-de-teste" {
		t.Errorf("a resposta não chegou à .so: %q", out)
	}
	for _, c := range []struct {
		kind               Kind
		name, args, result string
	}{
		{KindJava, "android/provider/Settings$Secure->getString(", "android_id", `"0123456789abcdef"`},
		{KindProp, "__system_property_get", "ro.product.model", `"Modelo Teste"`},
		{KindProp, "__system_property_read", "", `"achada"`},
		{KindFile, "openat", "teste-direto", "abriu"},
	} {
		if ev := find(r, c.kind, c.name, c.args); ev == nil || ev.Status != StatusOK || !strings.Contains(ev.Result, c.result) {
			t.Errorf("%s (%s) = %+v, queria %s", c.name, c.args, ev, c.result)
		}
	}
	// O campo ficou em PREENCHER, mas a propriedade de que ele sai no Android foi respondida.
	if ev := find(r, KindJava, "android/os/Build->MODEL:", ""); ev == nil || ev.Status != StatusOK || ev.Result != `"Modelo Teste"` {
		t.Errorf("Build.MODEL não acompanhou a propriedade: %+v", ev)
	}
	next := r.Template(a)
	if next.Properties["ro.product.model"] != "Modelo Teste" || next.Properties["ro.carga.teste"] != fillMe {
		t.Errorf("modelo errado: %+v", next.Properties)
	}
}

type codeJNI struct{ dvm.AbstractJni }

func (codeJNI) CallStaticObjectMethodV(vm *dvm.VM, _ *dvm.Class, sig string, _ *dvm.VaList) *dvm.Object {
	if sig == "com/example/App->getDeviceId()Ljava/lang/String;" {
		return &dvm.Object{Class: vm.ResolveClass("java/lang/String"), Value: "do código"}
	}
	return nil
}

func TestAnswersFromCode(t *testing.T) { onBothABIs(t, testAnswersFromCode) }

func testAnswersFromCode(t *testing.T) {
	r, out := runProbe(t, Config{JNI: codeJNI{}})
	if out != "do código" {
		t.Errorf("a resposta em Go não chegou à .so: %q", out)
	}
	if ev := find(r, KindJava, "android/os/Build->MODEL:", ""); ev == nil || ev.Status != StatusDefault || ev.Result != no14(`"Nexus 5X"`, `"motorola edge 50 pro"`) {
		t.Errorf("o modelo é o do emulador, e o relatório precisa dizer: %+v", ev)
	}
	if ev := find(r, KindJava, "com/example/App->context()", ""); ev == nil || ev.Status != StatusCheck {
		t.Errorf("nulo vindo do código deveria pedir conferência: %+v", ev)
	}
	// Sem Follow, context() volta nulo, e o que depende dele precisa aparecer mesmo assim.
	if ev := find(r, KindJava, "CallObjectMethod", "nulo"); ev == nil || ev.Status != StatusMissing {
		t.Errorf("não avisou da chamada em objeto nulo: %+v", ev)
	}
}

// finalJNI diz que o Build.MODEL nulo é a resposta mesmo.
type finalJNI struct{ dvm.AbstractJni }

func (finalJNI) GetStaticObjectField(vm *dvm.VM, _ *dvm.Class, _ string) *dvm.Object {
	vm.Answered()
	return nil
}

func TestNullFromCodeCanBeFinal(t *testing.T) { onBothABIs(t, testNullFromCodeCanBeFinal) }

func testNullFromCodeCanBeFinal(t *testing.T) {
	r, _ := runProbe(t, Config{JNI: finalJNI{}})
	if ev := find(r, KindJava, "android/os/Build->MODEL:", ""); ev == nil || ev.Status != StatusOK || ev.Result != "nulo" {
		t.Errorf("o nulo confirmado pelo código não valeu: %+v", ev)
	}
}

func TestTracingDoesNotChangeTheResult(t *testing.T) {
	onBothABIs(t, testTracingDoesNotChangeTheResult)
}

func testTracingDoesNotChangeTheResult(t *testing.T) {
	e, err := emulator.New(emulator.Config{SOPath: libs + "probe.so", JNI: codeJNI{}, API: apiLevels[defaultAndroid]})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	h, err := e.CallNativeStatic("com/example/App", "sign", "(Ljava/lang/String;)Ljava/lang/String;", emulator.ArgString("abc"))
	if err != nil {
		t.Fatal(err)
	}
	if _, traced := runProbe(t, Config{JNI: codeJNI{}}); traced != e.NativeObject(h).Value {
		t.Errorf("com o rastreio %q, sem ele %q", traced, e.NativeObject(h).Value)
	}
}

func TestReportFormats(t *testing.T) { onBothABIs(t, testReportFormats) }

func testReportFormats(t *testing.T) {
	var line bytes.Buffer
	r, _ := runProbe(t, Config{Follow: true, Timeline: &line})
	var text, js bytes.Buffer
	if err := r.WriteText(&text); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteJSON(&js); err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string]string{"texto": text.String(), "json": js.String(), "linha": line.String()} {
		if !strings.Contains(b, map[bool]string{true: "cntvct", false: "midr_el1"}[in32()]) || !strings.Contains(b, "getDeviceId") {
			t.Errorf("%s incompleto", name)
		}
	}
}

const bytesSig = "([B)[B"

func runValues(t *testing.T, cfg Config) *Report {
	r, _ := runValuesFull(t, cfg)
	return r
}

func runValuesFull(t *testing.T, cfg Config) (*Report, []*Occurrence) {
	t.Helper()
	a, err := ReadAnswers("testdata/valores.json")
	if err != nil {
		t.Fatal(err)
	}
	cfg.SOPath, cfg.Answers, cfg.Epoch, cfg.RandSeed = libs+"values.so", a, 1700000000, 1
	tr, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	if err := errors.Join(tr.Load(), tr.Do(callValues)); err != nil {
		t.Fatal(err)
	}
	return tr.Report(), tr.Ordered()
}

func callValues(e *emulator.Emulator) error {
	h, err := e.CallNativeStatic("com/example/Values", "run", bytesSig, emulator.ArgBytes([]byte{10, 11, 12}))
	if err != nil {
		return err
	}
	if b, _ := e.NativeObject(h).Value.([]byte); !bytes.Equal(b, []byte{0xde, 0xad, 0xbe, 0xef}) {
		return fmt.Errorf("a .so devolveu %x", b)
	}
	return nil
}

func TestShowsTheValues(t *testing.T) { onBothABIs(t, testShowsTheValues) }

func testShowsTheValues(t *testing.T) {
	r := runValues(t, Config{})
	for _, c := range []struct {
		kind               Kind
		name, args, result string
	}{
		{KindFile, "read", "/data/teste.txt", `"conteudo do arquivo"`},
		{KindFile, "fstat", "/data/teste.txt", "19 bytes"},
		{KindFile, "faccessat", "/thread-da-carga", "ENOENT"}, // de uma thread criada na carga
		{KindFile, "readlinkat", "/proc/self/exe", map[bool]string{true: `"/system/bin/app_process32"`, false: `"/system/bin/app_process64"`}[in32()]},
		{KindKernel, "uname", "", map[bool]string{true: `"armv8l"`, false: `"aarch64"`}[in32()]},
		{KindKernel, "sysinfo", "", "memória " + no14("4294967296", "11846995968")},
		{KindKernel, "prctl", `15, "fio-de-teste"`, "0"}, // feita por outra thread
		{KindKernel, "prctl", "16, ", `"com.gonidbg.app"`},
		{KindKernel, "sys_999", "0x1, 0x2, 0x3, direto", "ENOSYS"},
		{KindTime, "kernel: clock_gettime", "", "1700000000.000000000 s"},
		{KindTime, "gmtime", "", "1970-01-02 00:00:00"},
		{KindRandom, "kernel: getrandom", "16 bytes, direto", "16 bytes: "},
		{KindNetwork, "kernel: connect", "192.0.2.7:8080", "EBADF"},
		{KindText, "snprintf", "chave=%d&modo=%s", `"chave=42&modo=teste"`},
		{KindCompare, "memcmp", "61626301, 4 bytes: 61626302", "-1"},
		{KindMemory, "leu dados de libc.so!environ", "", "0x"},
		{KindUnknown, "funcao_que_nao_existe", map[bool]string{true: `r0="parametro", r1=7`, false: `x0="parametro", x1=7`}[in32()], "0"},
		{KindOther, "strtol", `"1234", 0x0, 10`, "1234"},
		{KindOther, "atoi", `"77"`, "77"}, // chamada com RET
		{KindOther, "labs", otherArgs, ""},
		{KindOther, "pthread_join", "", "0"},
		{KindJava, "com/example/Values->mistura", `1234567890123, 2.5, true, "texto -> com seta", 3 bytes: 0a0b0c`, "987654321012"},
		{KindJava, "escreveu com/example/Values->contador", "55", ""},
		{KindJava, "com/example/Values->contador", "", "55"},
		{KindJavaAux, "GetByteArrayRegion", "a partir de 0, 2 itens", "0a0b0c"},
		{KindJavaAux, "GetByteArrayElements", "", "0a0b0c"},
		{KindJavaAux, "SetIntArrayRegion", "", "[10 20 30]"},
		{KindJavaAux, "GetStringUTFChars", "", `"texto -> com seta"`},
		{KindJavaAux, "SetByteArrayRegion", "", "deadbeef"},
	} {
		if ev := find(r, c.kind, c.name, c.args); ev == nil {
			t.Errorf("não viu %s %s (%s)", c.kind, c.name, c.args)
		} else if !strings.Contains(ev.Result, c.result) {
			t.Errorf("%s = %q, queria %q", c.name, ev.Result, c.result)
		}
	}
	if ev := find(r, KindOther, "labs", otherArgs); ev != nil && ev.Count != 40-maxOther {
		t.Errorf("labs somou %d, queria %d", ev.Count, 40-maxOther)
	}
}

// TestLosesNoCall confere as contagens com as do gonidbg, medidas sem o sotrace.
func TestLosesNoCall(t *testing.T) { onBothABIs(t, testLosesNoCall) }

func testLosesNoCall(t *testing.T) {
	answers, err := ReadAnswers("testdata/valores.json")
	if err != nil {
		t.Fatal(err)
	}
	syscalls, jni, imports := map[string]int{}, map[string]int{}, map[string]int{}
	names := func(into map[string]int) lineWriter {
		return func(line string) {
			into[strings.FieldsFunc(line, func(r rune) bool { return r == ' ' || r == '(' })[1]]++
		}
	}
	e, err := emulator.New(emulator.Config{
		ABI: abiOf(libs + "values.so"), API: apiLevels[defaultAndroid], JNI: valuesJNI{}, FileResolver: answers.file, Epoch: 1700000000, RandSeed: 1, Strace: names(syscalls), JNITrace: names(jni),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	clear(syscalls) // os da libc do 14, que se prepara antes de a .so existir
	m, err := e.LoadModule(libs+"values.so", "values.so")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range m.Img.Imports {
		a, ok := e.Sym(name)
		if !ok {
			continue // a que não existe é conferida em TestShowsTheValues
		}
		if _, err := e.HookAddr(a, func(h *emulator.Hook) {
			if e.ModuleAt(h.LR()) == m {
				imports[name]++
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.LoadLibrary(libs + "values.so"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.RunThreads(); err != nil {
		t.Fatal(err)
	}
	if err := callValues(e); err != nil {
		t.Fatal(err)
	}

	gotSys, gotJNI, gotLib := map[string]int{}, 0, map[string]int{}
	for _, ev := range runValues(t, Config{}).Events {
		name, kernel := strings.CutPrefix(ev.Name, "kernel: ")
		switch {
		case kernel, ev.Kind == KindFile, ev.Kind == KindKernel:
			gotSys[name] += ev.Count
		case ev.Kind == KindJava && !strings.HasPrefix(name, "JavaVM"), ev.Kind == KindJavaAux, ev.Kind == KindLookup:
			gotJNI += ev.Count
		case ev.Kind != KindMemory && ev.Kind != KindUnknown:
			gotLib[name] += ev.Count
		}
	}
	wantJNI := 0
	for _, n := range jni {
		wantJNI += n
	}
	if gotJNI != wantJNI || wantJNI == 0 {
		t.Errorf("JNI: anotou %d chamadas, e foram %d: %v", gotJNI, wantJNI, jni)
	}
	// A libc pede blocos alinhados: conforme o endereço que recebe, devolve as sobras ou pede de novo. O endereço não é o
	// mesmo nas duas medições, então a quantidade destas pode mudar.
	for _, name := range []string{"mmap", "munmap", "prctl"} {
		if (gotSys[name] == 0) != (syscalls[name] == 0) {
			t.Errorf("%s: anotou %d, e foram %d", name, gotSys[name], syscalls[name])
		}
		delete(gotSys, name)
		delete(syscalls, name)
	}
	if !maps.Equal(gotSys, syscalls) || len(syscalls) == 0 {
		t.Errorf("kernel: anotou %v, e foram %v", gotSys, syscalls)
	}
	if in32() && defaultAndroid == 6 {
		imports["strtol"]-- // a atoi termina desviando para ela, e a medição não distingue isso de uma chamada da .so
	}
	if !maps.Equal(gotLib, imports) || len(imports) == 0 {
		t.Errorf("bibliotecas: anotou %v, e foram %v", gotLib, imports)
	}
}

type valuesJNI struct{ dvm.AbstractJni }

func (valuesJNI) CallStaticLongMethodV(*dvm.VM, *dvm.Class, string, *dvm.VaList) int64 {
	return 987654321012
}

func TestShowsWhatFunctionsWrite(t *testing.T) { onBothABIs(t, testShowsWhatFunctionsWrite) }

func testShowsWhatFunctionsWrite(t *testing.T) {
	r := runValues(t, Config{WriteWindow: 256, MemWrites: true})
	// Função desconhecida que grava por ponteiro: inet_pton escreve o IP em binário no terceiro parâmetro.
	if ev := find(r, KindOther, "inet_pton", ""); ev == nil {
		t.Fatal("não viu inet_pton")
	} else if len(ev.Wrote) != 1 || !strings.Contains(ev.Wrote[0], "c0000207") {
		t.Errorf("inet_pton gravou %v, queria o IP 192.0.2.7 (c0000207)", ev.Wrote)
	}
	// Função conhecida não repete o buffer em hexadecimal: já sai decodificada.
	if ev := find(r, KindKernel, "uname", ""); ev != nil && len(ev.Wrote) > 0 {
		t.Errorf("uname não deveria ter 'gravou': %v", ev.Wrote)
	}
	// -mem: a .so escreve sem parar na global 'sink'; tem de aparecer uma vez, somada. Em 32 bits ela é gravada em duas partes.
	var sink *Event
	for _, ev := range r.Events {
		if ev.Kind == KindMemWrite && !(in32() && strings.HasSuffix(ev.Name, "!sink+0x4")) {
			if sink != nil {
				t.Errorf("escritas na mesma global deveriam somar numa linha, achei outra: %s", ev.Name)
			}
			sink = ev
		}
	}
	if sink == nil || sink.Count < 40 {
		t.Errorf("não somou as escritas na global: %+v", sink)
	}
}

func TestWriteWindowOff(t *testing.T) { onBothABIs(t, testWriteWindowOff) }

func testWriteWindowOff(t *testing.T) {
	r := runValues(t, Config{WriteWindow: -1})
	for _, ev := range r.Events {
		if len(ev.Wrote) > 0 {
			t.Errorf("com a janela desligada, %q não deveria ter 'gravou'", ev.Name)
		}
	}
}

func TestParseArg(t *testing.T) {
	for _, bad := range []string{
		"obj:Sem", "obj:{a=int:1}", "obj:C{a}", "obj:C{a=foo:1}", "obj#:C{}", "obj:C{a=int:1,a=int:2}", `obj:C{a=str:"x}`, `obj:C{a=str:"x"y}`,
		"obj:C{a=int:1,}", "obj:C{a=int[]:[1,2}", "int:", "int:3000000000", "byte:200", "short:40000", "char:AB", "bool:talvez", "float:x", "hex:0",
		"int[]:1,2", "int[]:[1,2", "int[]:[1,x]", "int[]:[1]2", "hex[]:[00]", "foo:1", "abc", "@", "",
	} {
		if a, err := ParseArg(bad); err == nil {
			t.Errorf("%q deveria falhar, deu %+v", bad, a.value)
		}
	}
	for text, want := range map[string]javaValue{
		"int:-1": {"I", int32(-1)}, "long:0x10": {"J", int64(16)}, "byte:-128": {"B", int8(-128)}, "short:-1": {"S", int16(-1)},
		"char:A": {"C", uint16('A')}, "char:é": {"C", uint16('é')}, "char:7": {"C", uint16('7')}, "char:65": {"C", uint16(65)},
		"float:1.5": {"F", float32(1.5)}, "double:-2": {"D", -2.0}, `str:a, "b"`: {stringSig, `a, "b"`}, "str:": {stringSig, ""},
		"int[]:[]": {"[I", []int32{}}, "byte[]:[-1,2]": {"[B", []byte{255, 2}}, "bool[]:[true,false]": {"[Z", []bool{true, false}},
		`str[]:[a,"b, ]\"c",]`: {}, `str[]:[a,"b, ]\"c"]`: {"[" + stringSig, []string{"a", `b, ]"c`}},
	} {
		a, err := ParseArg(text)
		if want.sig == "" {
			// Um item vazio no fim é um texto vazio, e não um erro.
			if err != nil || len(a.value.v.([]string)) != 3 {
				t.Errorf("%s: %v", text, err)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(*a.value, want) {
			t.Errorf("%s = %+v, %v; queria %+v", text, a, err, want)
		}
	}
	oa, err := ParseObjectArg(`obj#ctx:a/b/C{n=int:1, s=str:"oi, {x}",d=hex:0a0b,l=int[]:[1,2],vazio=str:,fim=str:a}b}`)
	if err != nil || oa.Name != "ctx" || oa.Class != "a/b/C" || len(oa.fields) != 6 || oa.fields[1].init.v != "oi, {x}" || oa.fields[5].init.v != "a}b" {
		t.Fatalf("objeto = %+v, %v", oa, err)
	}
}

func TestParseNativeName(t *testing.T) {
	for symbol, want := range map[string]ExportedNative{
		"Java_a_b_C_run":                     {Class: "a/b/C", Method: "run"},
		"Java_a_C_1x_do_1it":                 {Class: "a/C_x", Method: "do_it"},
		"Java_a_C__1run":                     {Class: "a/C", Method: "_run"},
		"Java_a_C_f__":                       {Class: "a/C", Method: "f", Params: "()"},
		"Java_a_C_f___3BLjava_lang_String_2": {Class: "a/C", Method: "f", Params: "([BLjava/lang/String;)"},
		"Java_a_C_a_000e7_000e3o":            {Class: "a/C", Method: "ação"},
	} {
		if got, ok := parseNativeName(symbol); !ok || got != want {
			t.Errorf("%s = %+v, %v; queria %+v", symbol, got, ok, want)
		}
	}
	for _, bad := range []string{"JNI_OnLoad", "Java_", "Java_x", "Java_a_", "Java_a_C_0zz"} {
		if got, ok := parseNativeName(bad); ok {
			t.Errorf("%s não é um método, deu %+v", bad, got)
		}
	}
}

func TestSplitSignature(t *testing.T) {
	params, ret, err := SplitSignature("(ILa/B;[[J[Lc/D;Z)[B")
	if want := []string{"I", "La/B;", "[[J", "[Lc/D;", "Z"}; err != nil || !slices.Equal(params, want) || ret != "[B" {
		t.Errorf("%v %q %v", params, ret, err)
	}
	for _, bad := range []string{"", "I)V", "(I", "(I)", "(Q)V", "(La/B)V", "([)V", "(L;)V", "()VV", "()II"} {
		if _, _, err := SplitSignature(bad); err == nil {
			t.Errorf("%q deveria falhar", bad)
		}
	}
}

func TestOrderedKeepsRealArgs(t *testing.T) { onBothABIs(t, testOrderedKeepsRealArgs) }

func testOrderedKeepsRealArgs(t *testing.T) {
	// labs é chamada 40x com parâmetros diferentes; o -ordem não pode resumir nenhuma como "outros parâmetros".
	_, occ := runValuesFull(t, Config{Ordered: true})
	n := 0
	for _, o := range occ {
		if o.Name == "labs" {
			n++
			if o.Args == otherArgs || !strings.HasPrefix(o.Args, "-10") {
				t.Errorf("labs na ordem perdeu os parâmetros: %q", o.Args)
			}
		}
	}
	if n != 40 {
		t.Errorf("labs apareceu %dx na ordem, queria 40", n)
	}
}

func TestCompareOrdered(t *testing.T) {
	occ := func(k Kind, args, result string) *Occurrence {
		return &Occurrence{Kind: k, Name: "f", Args: args, Result: result, Status: StatusOK}
	}
	wrote := func(s string) *Occurrence {
		return &Occurrence{Kind: KindOther, Name: "f", Status: StatusOK, Wrote: []string{s}}
	}
	const equal, address, leftover, diverge = "igual", "endereço", "sobra", "diverge"
	for name, c := range map[string]struct {
		base, got *Occurrence
		want      string
	}{
		"mesmo valor":               {occ(KindOther, "x0=1", "2"), occ(KindOther, "x0=1", "2"), equal},
		"pilha":                     {occ(KindOther, "x0=0xc07ff100", "0"), occ(KindOther, "x0=0xc07ff900", "0"), address},
		"mmap":                      {occ(KindKernel, "", "0x40006000"), occ(KindKernel, "", "0x40007000"), address},
		"marca do baseline":         {occ(KindOther, "x0=<endereço>", "0"), occ(KindOther, "x0=0xc07ff900", "0"), address},
		"processador":               {occ(KindCPU, "", "0x410fd083"), occ(KindCPU, "", "0x412fd050"), diverge},
		"número fora da memória":    {occ(KindOther, "", "0x9c7a1796"), occ(KindOther, "", "0x9c7a1797"), diverge},
		"endereço virou número":     {occ(KindOther, "", "0x40006000"), occ(KindOther, "", "0x9c7a1797"), diverge},
		"tamanho":                   {occ(KindKernel, "len=0x40000", ""), occ(KindKernel, "len=0x7f000", ""), diverge},
		"número dentro de um texto": {occ(KindJava, "", `"id 0x40006000"`), occ(KindJava, "", `"id 0x40007000"`), diverge},
		"deslocamento":              {occ(KindOther, "lib.so+0x12000010", ""), occ(KindOther, "lib.so+0x12000020", ""), diverge},
		"função conhecida":          {occ(KindOther, `"abc"`, "3"), occ(KindOther, `"abd"`, "3"), diverge},
		"sobra":                     {occ(KindOther, "x0=1, x1=2", "3"), occ(KindOther, "x0=1, x1=5", "3"), leftover},
		"sobra e retorno":           {occ(KindOther, "x0=1, x1=2", "3"), occ(KindOther, "x0=1, x1=5", "4"), diverge},
		"gravou outra coisa":        {wrote("parâmetro 1: 2 bytes: 0a0b"), wrote("parâmetro 1: 2 bytes: 0a0c"), diverge},
	} {
		// Outra numeração e outra fase não contam.
		c.got.Seq, c.got.Phase = 99, "chamada 9"
		r := CompareOrdered([]*Occurrence{c.base}, []*Occurrence{c.got})
		got := equal
		if r.Divergence != nil {
			got = diverge
		} else if len(r.Addresses) > 0 {
			got = address
		} else if len(r.Leftovers) > 0 {
			got = leftover
		}
		if got != c.want {
			t.Errorf("%s: %s, queria %s", name, got, c.want)
		}
		var text bytes.Buffer
		if err := r.WriteText(&text); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(text.String(), "iguais") != (c.want == equal) {
			t.Errorf("%s: o texto diz %q", name, text.String())
		}
	}

	a, b := occ(KindOther, "", "1"), occ(KindOther, "", "2")
	if r := CompareOrdered([]*Occurrence{a, b}, []*Occurrence{a}); r.Divergence == nil || r.Divergence.Got != nil || r.Matched != 1 {
		t.Errorf("baseline mais longo: %+v", r)
	}
	if r := CompareOrdered([]*Occurrence{a}, []*Occurrence{a, b}); r.Divergence == nil || r.Divergence.Base != nil || r.Matched != 1 {
		t.Errorf("execução mais longa: %+v", r)
	}
}

// TestAndroid14 confere, sem precisar de SOTRACE_ANDROID, o que só essa versão tem: funções que a libc escolhe pelo
// processador, bibliotecas noutra pasta e o preparo da libc, que não é pedido da .so.
func TestAndroid14(t *testing.T) { onBothABIs(t, testAndroid14) }

func testAndroid14(t *testing.T) {
	r := runValues(t, Config{Android: 14})
	if ev := find(r, KindCompare, "memcmp", "61626301, 4 bytes: 61626302"); ev == nil || ev.Result != "-1" {
		t.Errorf("a memcmp do 14 não foi reconhecida: %+v", ev)
	}
	for _, ev := range r.Events {
		if strings.HasPrefix(ev.Caller, "libc.so") || ev.Phase == "" {
			t.Errorf("pedido que não é da .so: %+v", ev)
		}
	}
	r, _ = runProbe(t, Config{Android: 14, Follow: true})
	if ev := find(r, KindJava, "android/os/Build->MODEL:", ""); ev == nil || ev.Status != StatusDefault || ev.Result != `"motorola edge 50 pro"` {
		t.Errorf("modelo: %+v", ev)
	}
}

func TestUnknownAndroid(t *testing.T) {
	if _, err := New(Config{SOPath: "testdata/probe.so", Android: 9}); err == nil || !strings.Contains(err.Error(), "escolha 6, 14, 15 ou 16") {
		t.Errorf("aceitou o Android 9: %v", err)
	}
}

// TestMasksAddressesOfBothVersions: os endereços do Android 14 passam de 4 GB e vêm marcados pelo malloc.
func TestMasksAddressesOfBothVersions(t *testing.T) {
	for in, want := range map[string]string{
		"0x12000000": AddressMark, "0x1400197b0": AddressMark, "0xb4000001400197b0": AddressMark, "0xb400000040001000": AddressMark,
		"0x60100000": "0x60100000", "0xffffffff": "0xffffffff", "0x400000000": "0x400000000", // números quaisquer
		"0xb41234567890abcd": "0xb41234567890abcd", "0xb3000001400197b0": "0xb3000001400197b0", "0x100000000": AddressMark,
	} {
		if got := maskAddresses("x0=" + in); got != "x0="+want {
			t.Errorf("%s virou %s", in, got)
		}
	}
}

// O que descreve o aparelho pelo Java também é do emulador, e não do aparelho de quem usa.
func TestDeviceDefaultInJava(t *testing.T) {
	tr := &Tracer{}
	for sig, want := range map[string]bool{
		"android/hardware/Sensor->getName()Ljava/lang/String;": true, "android/util/DisplayMetrics->widthPixels:I": true,
		"android/content/res/Configuration->densityDpi:I": true, "java/lang/String->length()I": false,
	} {
		if got := tr.deviceDefault(sig, "0"); got != want {
			t.Errorf("%s: %v", sig, got)
		}
	}
	if tr.deviceDefault("android/hardware/SensorManager->getDefaultSensor(I)Landroid/hardware/Sensor;", "nulo") {
		t.Error("um sensor que não existe não é valor do emulador")
	}
}
