package sotrace

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/suelsilva/gonidbg/dvm"
)

// jniRecorder fica entre a .so e as respostas: anota cada pergunta ao Java e se alguém a respondeu.
type jniRecorder struct {
	t *Tracer
}

func (r *jniRecorder) inner() dvm.Jni { return r.t.cfg.JNI }

func (r *jniRecorder) AcceptMethod(vm *dvm.VM, c *dvm.Class, sig string, static bool) bool {
	return r.inner() == nil || r.inner().AcceptMethod(vm, c, sig, static)
}

// javaAsk é uma pergunta sem resposta no arquivo nem no código. Quem responde então é a biblioteca Java do gonidbg, que
// roda depois do jniRecorder: o que a .so recebeu mesmo só se sabe em onJNILine.
type javaAsk struct {
	sig, args string
	status    Status // se ninguém responder
	result    string
	misses    int  // quantas vezes o gonidbg já tinha ficado sem resposta para ela
	threw     bool // já havia uma exceção pendente
}

func (t *Tracer) ask(sig, args string, status Status, result string) *javaAsk {
	return &javaAsk{sig, args, status, result, t.e.JNIUnanswered()[sig], t.e.PendingException() != nil}
}

// answer procura a resposta no arquivo e, depois, no código.
func answer[T any](r *jniRecorder, sig string, self *dvm.Object, a *dvm.VaList, conv func(any) (T, error), inner func(dvm.Jni) T) T {
	r.t.jniSeen = true
	args, first := describeArgs(sig, a)
	var out T
	status, result := StatusMissing, "nada"
	if v, ok := r.t.cfg.Answers.java(sig, first); ok {
		got, err := conv(v)
		if err != nil {
			result = "resposta inválida: " + err.Error()
		} else {
			out, status, result = got, StatusOK, describe(got)
			r.t.e.VM().Answered() // vale também quando é zero, falso ou nulo
		}
	} else if r.inner() != nil {
		// Não dá para saber se o código respondeu zero de propósito.
		out = inner(r.inner())
		result = describe(out)
		if !isZero(out) {
			status = StatusOK
		} else {
			status = StatusCheck
		}
	}
	library := false // o objeto veio da biblioteca do gonidbg
	if status != StatusOK && r.t.cfg.Follow {
		if o, ok := any(&out).(**dvm.Object); ok && *o == nil {
			library = r.libraryObject(sig, self, a, o)
			if cls := returnClass(sig); cls != "" && !library {
				*o = &dvm.Object{Class: r.t.e.VM().ResolveClass(cls)}
				if result == "nada" || result == "nulo" {
					result = ""
				} else {
					result += "; "
				}
				result += "objeto vazio, só para seguir em frente"
			}
		}
	}
	r.t.jniSeen = true // o código das respostas pode ter chamado a .so de volta
	if isZero(out) || library {
		r.t.asked = r.t.ask(sig, args, status, result)
		return out
	}
	r.t.log.result(r.t.log.add(KindJava, sig, args, r.t.lastCaller, status), result)
	return out
}

// libraryObject pergunta à biblioteca do gonidbg antes de inventar um objeto vazio, e diz se ela conhece a pergunta. O que
// muda uma coleção ou um iterador fica para o gonidbg chamar, porque não pode acontecer duas vezes.
func (r *jniRecorder) libraryObject(sig string, self *dvm.Object, a *dvm.VaList, out **dvm.Object) bool {
	if self != nil {
		switch self.Value.(type) {
		case *dvm.Map, *dvm.List, *dvm.Iterator:
			return true
		}
	}
	var v any
	var ok bool
	if a == nil {
		v, ok = r.t.e.VM().JavaField(self, sig)
	} else {
		v, ok = r.t.e.VM().CallJava(self, sig, a)
	}
	*out, _ = v.(*dvm.Object)
	return ok
}

// finishAsk anota a pergunta em curso com o que o gonidbg acabou entregando à .so.
func (t *Tracer) finishAsk(result string) {
	q := t.asked
	t.asked = nil
	if q == nil {
		return
	}
	status, value := q.status, q.result
	switch x := t.e.PendingException(); {
	case t.e.JNIUnanswered()[q.sig] > q.misses:
	case x != nil && !q.threw:
		status, value = StatusOK, "exceção "+x.Class
		if x.Message != "" {
			value += ": " + quote(x.Message)
		}
	case strings.Contains(q.sig, "-><init>"):
		value = t.jniResult(result)
	case strings.HasSuffix(q.sig, ")V"):
		status, value = StatusOK, ""
	default:
		status, value = StatusOK, t.typedResult(q.sig, result)
		if t.deviceDefault(q.sig, value) {
			status = StatusDefault
		}
	}
	t.log.result(t.log.add(KindJava, q.sig, q.args, t.lastCaller, status), value)
}

// typedResult descreve o resultado de uma linha do JNITrace pelo tipo que a assinatura diz.
func (t *Tracer) typedResult(sig, result string) string {
	typ := sig[strings.LastIndexAny(sig, "):")+1:]
	if raw, err := strconv.ParseUint(result, 0, 64); err == nil {
		if len(typ) == 1 {
			return javaNumber(typ[0], raw)
		}
		if raw == 0 {
			return "nulo"
		}
	}
	return t.jniResult(result)
}

// deviceName é o modelo que o emulador diz ser.
func (t *Tracer) deviceName() string {
	brand, _ := t.e.GetProperty("ro.product.brand")
	model, _ := t.e.GetProperty("ro.product.model")
	if strings.HasPrefix(strings.ToLower(model), strings.ToLower(brand)) {
		return model
	}
	return brand + " " + model
}

// deviceDefault diz se o valor descreve o aparelho e saiu dos padrões do gonidbg, e não das respostas.
func (t *Tracer) deviceDefault(sig, value string) bool {
	switch class, _, _ := strings.Cut(sig, "->"); class {
	case "android/os/Build", "android/os/Build$VERSION", "android/os/SystemProperties":
	case "android/hardware/SensorManager", "android/hardware/SystemSensorManager", "android/hardware/Sensor", "android/util/DisplayMetrics",
		"android/content/res/Configuration":
		return value != "nulo"
	default:
		return sig == "java/util/Locale->getDefault()Ljava/util/Locale;"
	}
	if t.cfg.Answers != nil {
		for _, v := range t.cfg.Answers.Properties {
			if v != fillMe && (value == quote(v) || value == v) {
				return false
			}
		}
	}
	return value != `""` && value != "nulo" && value != "0"
}

// returnClass dá a classe devolvida, menos texto e lista: inventar esses esconderia a falta da resposta.
func returnClass(sig string) string {
	ret := sig[strings.LastIndexAny(sig, "):")+1:]
	if !strings.HasPrefix(ret, "L") || ret == "Ljava/lang/String;" {
		return ""
	}
	return strings.TrimSuffix(ret[1:], ";")
}

func isZero(v any) bool {
	switch x := v.(type) {
	case *dvm.Object:
		return x == nil
	case bool:
		return !x
	}
	return fmt.Sprint(v) == "0"
}

func describe(v any) string {
	if s, ok := v.(string); ok {
		return quote(s)
	}
	o, ok := v.(*dvm.Object)
	if !ok {
		return fmt.Sprint(v)
	}
	if o == nil {
		return "nulo"
	}
	switch x := o.Value.(type) {
	case string:
		return quote(x)
	case []byte:
		return describeBytes(x)
	case *dvm.Class:
		return "classe " + x.Name
	case *dvm.Map, *dvm.List, *dvm.Text, *dvm.Entry, dvm.File, dvm.UUID, bool, int8, int16, uint16, int32, int64, float32, float64:
		return short("<" + simpleClass(o) + "> " + javaText(o))
	case []*dvm.Object:
		items := make([]string, len(x))
		for i, it := range x {
			if it != nil && reflect.ValueOf(it.Value).Kind() == reflect.Slice {
				items[i] = "lista" // sem abrir listas dentro de listas, que podem dar volta
			} else {
				items[i] = describe(it)
			}
		}
		s := fmt.Sprintf("%d itens: [%s", len(x), strings.Join(items[:min(len(items), 50)], " "))
		if len(items) > 50 {
			return s + " ...]" + fingerprint(fmt.Append(nil, items))
		}
		return s + "]"
	}
	if v := reflect.ValueOf(o.Value); v.Kind() == reflect.Slice {
		if _, refs := o.Value.([]dvm.Ref); refs {
			return fmt.Sprintf("lista de %d objetos", v.Len())
		}
		s := fmt.Sprintf("%d itens: %v", v.Len(), v.Slice(0, min(v.Len(), 200)))
		if v.Len() > 200 {
			s += "..." + fingerprint(fmt.Append(nil, o.Value))
		}
		return s
	}
	if o.Class != nil {
		return "<" + o.Class.Name + ">"
	}
	return "<objeto>"
}

func describeBytes(b []byte) string {
	if len(b) > maxValue/2 {
		return fmt.Sprintf("%d bytes: %x...", len(b), b[:maxValue/2]) + fingerprint(b)
	}
	return fmt.Sprintf("%d bytes: %x", len(b), b)
}

func simpleClass(o *dvm.Object) string {
	if o.Class == nil {
		return "objeto"
	}
	return o.Class.Name
}

// javaText é o toString() de um objeto da biblioteca do gonidbg.
func javaText(o *dvm.Object) string {
	if r, ok := dvm.NewVM().CallJava(o, "java/lang/Object->toString()Ljava/lang/String;", nil); ok {
		if s, ok := r.(*dvm.Object); ok {
			return fmt.Sprint(s.Value)
		}
	}
	return ""
}

// describeArgs escreve os parâmetros conforme os tipos da assinatura e devolve o primeiro texto entre eles.
func describeArgs(sig string, a *dvm.VaList) (all, firstText string) {
	open, end := strings.IndexByte(sig, '('), strings.IndexByte(sig, ')')
	if a == nil || open < 0 || end < open {
		return "", ""
	}
	var out []string
	params := sig[open+1 : end]
	for i := 0; len(params) > 0; i++ {
		n := 0
		for n < len(params)-1 && params[n] == '[' {
			n++
		}
		if params[n] == 'L' {
			n = strings.IndexByte(params, ';')
			if n < 0 {
				break
			}
		}
		kind := params[0]
		params = params[n+1:]
		switch kind {
		case 'L', '[':
			o := a.GetObjectArg(i)
			out = append(out, describe(o))
			if o != nil && firstText == "" {
				firstText, _ = o.Value.(string)
			}
		case 'Z':
			out = append(out, fmt.Sprint(a.GetBooleanArg(i)))
		case 'J':
			out = append(out, fmt.Sprint(a.GetLongArg(i)))
		case 'F', 'D':
			// O gonidbg já entrega os reais convertidos para a largura do tipo declarado.
			if kind == 'F' {
				out = append(out, fmt.Sprint(a.GetFloatArg(i)))
			} else {
				out = append(out, fmt.Sprint(a.GetDoubleArg(i)))
			}
		default:
			out = append(out, fmt.Sprint(a.GetIntArg(i)))
		}
	}
	return strings.Join(out, ", "), firstText
}

// onJNILine recebe toda chamada JNI, depois de atendida, e anota as que não passaram pelo jniRecorder: procurar classe
// ou método, criar texto, ler lista, ler um campo que já tinha valor etc.
func (t *Tracer) onJNILine(line string) {
	seen := t.jniSeen
	t.jniSeen = false
	defer func() { t.asked = nil }()
	name, rest, _ := strings.Cut(strings.TrimSpace(strings.TrimPrefix(line, "[jni]")), " ")
	detail, result, ok := strings.Cut(" "+strings.TrimSpace(rest), " -> ")
	if seen {
		t.finishAsk(result)
		return
	}
	if !ok {
		return
	}
	detail = strings.TrimSpace(detail)
	switch {
	case strings.HasPrefix(name, "Call"), strings.HasSuffix(name, "Field") && detail != "", strings.HasPrefix(name, "Get") && strings.HasSuffix(name, "Field"):
		if detail == "" {
			t.log.result(t.log.add(KindJava, name, "num objeto ou método nulo: falta responder à pergunta anterior", t.lastCaller, StatusMissing), "nada")
			return
		}
		if strings.HasPrefix(name, "Set") {
			t.log.add(KindJava, "escreveu "+detail, t.writtenField(detail), t.lastCaller, StatusOK)
			return
		}
		value := t.jniResult(result)
		if typ := detail[strings.LastIndexAny(detail, "):")+1:]; len(typ) == 1 {
			value = t.typedResult(detail, result)
		}
		t.log.result(t.log.add(KindJava, detail, "", t.lastCaller, StatusOK), value)
	case detail == "(unhandled)":
		t.log.add(KindUnknown, "JNI "+name, "", t.lastCaller, StatusMissing)
	case name == "FindClass", strings.HasSuffix(name, "MethodID"), strings.HasSuffix(name, "FieldID"):
		status := StatusOK
		if result == "0x0" {
			status = StatusMissing
		} else if name == "GetFieldID" {
			t.foundField(detail)
		}
		t.log.add(KindLookup, name, detail, t.lastCaller, status)
	case name == "RegisterNatives":
		for _, m := range t.nativeMethods() {
			t.log.add(KindJavaAux, name, m, t.lastCaller, StatusOK)
		}
	default:
		args, value := t.jniValues(name, detail, result)
		t.log.result(t.log.add(KindJavaAux, name, args, t.lastCaller, StatusOK), value)
	}
}

// writtenField é o valor de um Set<Tipo>Field: os reais vêm num registrador próprio.
func (t *Tracer) writtenField(sig string) string {
	typ := sig[strings.LastIndexByte(sig, ':')+1:]
	if t.is32() && typ[0] != 'L' && typ[0] != '[' { // sem registrador próprio, e os de 64 bits em dois
		v := t.hook.Arg(3)
		if typ[0] == 'J' || typ[0] == 'D' {
			v = t.hook.Arg(4) | t.hook.Arg(5)<<32
		}
		return javaNumber(typ[0], v)
	}
	switch typ[0] {
	case 'F', 'D':
		return javaNumber(typ[0], t.hook.FReg(0))
	case 'L', '[':
		return describe(t.e.NativeObject(t.hook.Arg(3)))
	default:
		return javaNumber(typ[0], t.hook.Arg(3))
	}
}

// jniResult troca a referência, que muda a cada vez, pelo conteúdo do objeto: o gonidbg só mostra o começo de um texto
// e o tamanho de um byte[].
func (t *Tracer) jniResult(s string) string {
	if ref, ok := strings.CutPrefix(s, "ref="); ok {
		ref, preview, _ := strings.Cut(ref, " ")
		if n, err := strconv.ParseUint(ref, 0, 64); err == nil {
			if o := t.e.NativeObject(n); o != nil {
				return describe(o)
			}
		}
		return preview
	}
	if n, err := strconv.ParseUint(s, 0, 64); err == nil {
		return fmt.Sprint(int64(n))
	}
	number, _, _ := strings.Cut(s, " (") // "3.5 (S0)": o registrador em que veio não interessa
	return number
}

// jniValues mostra o conteúdo do texto ou da lista em que uma operação auxiliar mexeu.
func (t *Tracer) jniValues(name, detail, result string) (args, value string) {
	object := func(i int) string { return describe(t.e.NativeObject(t.hook.Arg(i))) }
	number := func(i int) string { return fmt.Sprint(int32(t.hook.Arg(i))) }
	value = t.jniResult(result)
	switch {
	case detail != "":
		return detail, value
	case strings.HasPrefix(name, "NewString"):
		return "", value
	case name == "NewObjectArray":
		return number(1), ""
	case strings.HasPrefix(name, "New") && strings.HasSuffix(name, "Array"):
		return number(1), ""
	case strings.HasSuffix(name, "Region"):
		return "a partir de " + number(2) + ", " + number(3) + " itens", object(1)
	case strings.HasSuffix(name, "Chars"), strings.HasSuffix(name, "Elements"), strings.HasSuffix(name, "Critical"):
		return "", object(1)
	case name == "GetObjectArrayElement":
		return number(2), value
	case name == "SetObjectArrayElement":
		return number(2), object(3)
	case name == "IsInstanceOf", name == "IsSameObject", name == "IsAssignableFrom":
		return object(1) + ", " + object(2), value
	case strings.HasPrefix(name, "Exception"), name == "GetVersion", name == "PushLocalFrame", name == "EnsureLocalCapacity", name == "GetJavaVM":
		return "", value
	}
	args = object(1)
	if strings.HasSuffix(name, "Ref") {
		value = "" // só um número interno
	}
	return args, value
}

// nativeMethods lê a lista passada a RegisterNatives.
func (t *Tracer) nativeMethods() []string {
	class := describe(t.e.NativeObject(t.hook.Arg(1)))
	var out []string
	for i := uint64(0); i < uint64(uint32(t.hook.Arg(3))); i++ {
		b, ok := t.mem(t.hook.Arg(2)+i*3*t.ptr, 3*t.ptr)
		if !ok {
			break
		}
		name, _ := t.text(t.word(b))
		sig, _ := t.text(t.word(b[t.ptr:]))
		out = append(out, fmt.Sprintf("%s, %s%s, %s", class, name, sig, t.where(t.plain(t.word(b[2*t.ptr:])))))
	}
	return out
}
