package sotrace

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/suelsilva/gonidbg/dvm"
)

// fillMe marca, no arquivo de respostas, o que ainda não foi preenchido: conta como sem resposta.
const fillMe = "PREENCHER"

// Answers são as respostas dadas à .so, lidas de um arquivo JSON.
type Answers struct {
	// Java usa a assinatura como chave: "com/example/App->getId()Ljava/lang/String;". Para responder conforme o
	// primeiro texto recebido, acrescentar "|texto". O valor segue o tipo devolvido: número, true/false, texto, lista
	// ([1, 2] ou ["a", "b"]), "hex:0a0b" para byte[], "obj:a/b/C{campo=int:1}" para um objeto com campos,
	// {"classe": "a/b/C"} para um vazio, ou null, quando a resposta é nulo mesmo.
	Java map[string]any `json:"java"`
	// Properties são as propriedades do sistema, como ro.product.model.
	Properties map[string]string `json:"propriedades"`
	// Files dá o conteúdo de um arquivo do Android; "@caminho" lê de um arquivo desta máquina.
	Files map[string]string `json:"arquivos"`
}

// ReadAnswers lê um arquivo de respostas e confere cada uma com o tipo que a pergunta devolve.
func ReadAnswers(path string) (*Answers, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var a Answers
	dec := json.NewDecoder(f)
	dec.UseNumber()
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		return nil, fmt.Errorf("ler %s: %w", path, err)
	}
	for key, v := range a.Java {
		if err := checkAnswer(key, v); err != nil {
			return nil, fmt.Errorf("ler %s: %s: %w", path, key, err)
		}
	}
	return &a, nil
}

func checkAnswer(key string, v any) error {
	sig, _, _ := strings.Cut(key, "|")
	typ := answerType(sig)
	if !strings.Contains(sig, "->") || typeLen(typ) == 0 || typeLen(typ) != len(typ) {
		return fmt.Errorf("a chave precisa ser como a/b/C->metodo()I ou a/b/C->campo:I, com o tipo devolvido")
	}
	if v == fillMe {
		return nil
	}
	var err error
	switch typ {
	case "Z":
		_, err = toBool(v)
	case "B":
		_, err = toInt[int8](v)
	case "S":
		_, err = toInt[int16](v)
	case "C":
		_, err = toInt[uint16](v)
	case "I":
		_, err = toInt[int32](v)
	case "J":
		_, err = toInt[int64](v)
	case "F", "D":
		_, err = toFloat[float64](v)
	default:
		_, err = objectAnswer(typ, v)
	}
	return err
}

// answerType tira de uma assinatura o tipo do valor: depois do ")" num método, ou do ":" num campo.
func answerType(sig string) string { return sig[strings.LastIndexAny(sig, "):")+1:] }

// objectAnswer lê a resposta de quem devolve texto, lista ou objeto.
func objectAnswer(typ string, v any) (*Arg, error) {
	a := &Arg{text: fmt.Sprint(v)}
	var err error
	switch x := v.(type) {
	case nil:
		return a, nil
	case string:
		// Quem devolve texto recebe o texto como está, ainda que pareça outra coisa.
		text := typ == stringSig || typ == "Ljava/lang/CharSequence;"
		if typ == "Ljava/lang/Object;" {
			text = !strings.HasPrefix(x, "obj:") && !strings.HasPrefix(x, "hex:")
		}
		if text {
			a.value = &javaValue{stringSig, x}
		} else if a, err = ParseArg(x); err != nil {
			return nil, err
		}
	case []any:
		a.value, err = listAnswer(typ, x)
	case map[string]any:
		class, ok := x["classe"].(string)
		if !ok || len(x) != 1 {
			return nil, fmt.Errorf(`%v não serve: para um objeto com campos, use "obj:a/b/C{campo=int:1}"`, v)
		}
		a.Object = &ObjectArg{Class: class}
	}
	switch {
	case err != nil:
		return nil, err
	case a.Ref != "" || a.Object == nil && a.value == nil || !a.fits(typ):
		return nil, fmt.Errorf("%v não serve para %s", v, typ)
	}
	return a, nil
}

var listKinds = map[string]string{
	"[I": "int", "[J": "long", "[S": "short", "[B": "byte", "[C": "char", "[Z": "bool", "[F": "float", "[D": "double",
	"[" + stringSig: "str", "[Ljava/lang/Object;": "str",
}

func listAnswer(typ string, list []any) (*javaValue, error) {
	kind := listKinds[typ]
	if kind == "" {
		return nil, fmt.Errorf("não sei montar uma lista para %s", typ)
	}
	items := make([]javaValue, len(list))
	for i, it := range list {
		if _, text := it.(string); text != (kind == "str") && kind != "char" {
			return nil, fmt.Errorf("item %d: %v não serve para %s", i+1, it, kind)
		}
		var err error
		if items[i], err = parseScalar(kind, fmt.Sprint(it)); err != nil {
			return nil, fmt.Errorf("item %d: %w", i+1, err)
		}
	}
	v, err := newList(kind, items)
	return &v, err
}

func (a *Answers) java(sig, firstText string) (any, bool) {
	if a == nil {
		return nil, false
	}
	for _, k := range []string{sig + "|" + firstText, sig} {
		if v, ok := a.Java[k]; ok && v != fillMe {
			return v, true
		}
	}
	return nil, false
}

func (a *Answers) file(path string) ([]byte, bool, error) {
	v, ok := a.Files[path]
	if !ok || v == fillMe {
		return nil, false, nil
	}
	if local, isPath := strings.CutPrefix(v, "@"); isPath {
		b, err := os.ReadFile(local)
		return b, true, err
	}
	return []byte(v), true, nil
}

// toObject monta a resposta. Um "obj:" é sempre o mesmo objeto, com o que a .so já gravou nele; o resto é novo a cada vez.
func (r *jniRecorder) toObject(sig string) func(any) (*dvm.Object, error) {
	return func(v any) (*dvm.Object, error) {
		vm := r.t.e.VM()
		if b, ok := v.([]byte); ok { // de builtin
			return &dvm.Object{Class: vm.ResolveClass("[B"), Value: b}, nil
		}
		key := fmt.Sprint(sig, "|", v)
		if oa := r.t.answered[key]; oa != nil {
			return r.t.Object(oa), nil
		}
		a, err := objectAnswer(answerType(sig), v)
		switch {
		case err != nil:
			return nil, err
		case a.Object != nil:
			if _, text := v.(string); text {
				r.t.answered[key] = a.Object
			}
			return r.t.Object(a.Object), nil
		case a.value == nil:
			return nil, nil
		}
		if o, ok := a.value.boxed(vm).(*dvm.Object); ok {
			return o, nil
		}
		return &dvm.Object{Class: vm.ResolveClass("java/lang/String"), Value: a.value.v}, nil
	}
}

func toBool(v any) (bool, error) {
	if b, ok := v.(bool); ok {
		return b, nil
	}
	return false, fmt.Errorf("%v não é true nem false", v)
}

func toInt[T int8 | int16 | uint16 | int32 | int64](v any) (T, error) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, fmt.Errorf("%v não é número", v)
	}
	i, err := n.Int64()
	if err == nil && int64(T(i)) != i {
		err = fmt.Errorf("%d não cabe no tipo", i)
	}
	return T(i), err
}

func toFloat[T float32 | float64](v any) (T, error) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, fmt.Errorf("%v não é número", v)
	}
	f, err := n.Float64()
	return T(f), err
}
