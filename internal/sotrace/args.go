package sotrace

import (
	"fmt"
	"slices"
	"strings"

	"github.com/suelsilva/gonidbg/dvm"
	"github.com/suelsilva/gonidbg/emulator"
)

// Arg é um parâmetro de um método Java, já lido do texto.
type Arg struct {
	Object *ObjectArg // obj:, ou o objeto a que Ref se refere
	Ref    string     // @nome: o mesmo objeto de uma chamada anterior
	text   string
	value  *javaValue // nil com Object nil é nulo
}

// ParseArg lê um parâmetro: "int:1", "str:abc", "int[]:[1,2]", "obj:pacote/Classe{...}", "@nome" ou "nulo".
func ParseArg(text string) (*Arg, error) {
	a := &Arg{text: text}
	kind, raw, _ := strings.Cut(text, ":")
	switch {
	case text == "nulo":
		return a, nil
	case strings.HasPrefix(text, "@"):
		if a.Ref = text[1:]; a.Ref == "" {
			return nil, fmt.Errorf("falta o nome do objeto depois de @")
		}
		return a, nil
	case kind == "obj" || strings.HasPrefix(kind, "obj#"):
		var err error
		a.Object, err = ParseObjectArg(text)
		return a, err
	case strings.HasSuffix(kind, "[]"):
		s := &scanner{text}
		v, err := s.value("")
		if err == nil && s.rest != "" {
			err = fmt.Errorf("sobrou %q depois da lista", s.rest)
		}
		a.value = &v
		return a, err
	}
	v, err := parseScalar(kind, raw) // solto, o texto vale como está, com vírgulas e aspas
	a.value = &v
	return a, err
}

// ParseArgs lê os parâmetros de um método e confere a quantidade e o tipo de cada um com a assinatura.
func ParseArgs(sig string, texts []string) ([]*Arg, error) {
	params, _, err := SplitSignature(sig)
	if err != nil {
		return nil, err
	}
	if len(texts) != len(params) {
		return nil, fmt.Errorf("a assinatura %s pede %d parâmetro(s), e vieram %d", sig, len(params), len(texts))
	}
	args := make([]*Arg, len(texts))
	for i, text := range texts {
		if args[i], err = ParseArg(text); err != nil {
			return nil, fmt.Errorf("parâmetro %d: %w", i+1, err)
		}
		if !args[i].fits(params[i]) {
			return nil, fmt.Errorf("parâmetro %d: a assinatura pede %s, e %q não é", i+1, params[i], text)
		}
	}
	return args, nil
}

func (a *Arg) fits(param string) bool {
	object := param[0] == 'L'
	switch {
	case a.Object != nil || a.Ref != "": // a classe pode ser filha da pedida; quem sabe é quem escreveu
		return object && param != stringSig
	case a.value == nil:
		return object || param[0] == '['
	case param == "Ljava/lang/Object;":
		return len(a.value.sig) > 1
	case a.value.sig == stringSig:
		return slices.Contains([]string{stringSig, "Ljava/lang/CharSequence;"}, param)
	case param == "[Ljava/lang/Object;":
		return a.value.sig == "["+stringSig
	}
	return a.value.sig == param
}

// Java devolve o parâmetro pronto para o gonidbg.
func (a *Arg) Java(t *Tracer) emulator.JavaArg {
	if a.Object != nil {
		return emulator.ArgObject(t.Object(a.Object))
	}
	if a.value == nil {
		return emulator.ArgRef(0)
	}
	switch v := a.value.boxed(t.e.VM()).(type) {
	case bool:
		return emulator.ArgBool(v)
	case int8:
		return emulator.ArgInt(int32(v))
	case int16:
		return emulator.ArgInt(int32(v))
	case uint16:
		return emulator.ArgInt(int32(v))
	case int32:
		return emulator.ArgInt(v)
	case int64:
		return emulator.ArgLong(v)
	case float32:
		return emulator.ArgFloat(v)
	case float64:
		return emulator.ArgDouble(v)
	case string:
		return emulator.ArgString(v)
	case *dvm.Object:
		return emulator.ArgObject(v)
	}
	panic("sotrace: tipo sem conversão em " + a.text)
}

// SplitSignature separa uma assinatura JNI, como (ILjava/lang/String;)[B, nos parâmetros e no retorno.
func SplitSignature(sig string) (params []string, ret string, err error) {
	bad := fmt.Errorf("assinatura inválida: %q (exemplo: (Ljava/lang/String;I)[B)", sig)
	inner, ret, ok := strings.Cut(strings.TrimPrefix(sig, "("), ")")
	if !ok || !strings.HasPrefix(sig, "(") {
		return nil, "", bad
	}
	for inner != "" {
		n := typeLen(inner)
		if n == 0 {
			return nil, "", bad
		}
		params, inner = append(params, inner[:n]), inner[n:]
	}
	if ret != "V" && (ret == "" || typeLen(ret) != len(ret)) {
		return nil, "", bad
	}
	return params, ret, nil
}

// typeLen é o tamanho do primeiro tipo JNI de s; 0 se não houver um válido.
func typeLen(s string) int {
	n := len(s) - len(strings.TrimLeft(s, "["))
	switch {
	case n == len(s):
		return 0
	case strings.IndexByte("ZBCSIJFD", s[n]) >= 0:
		return n + 1
	case s[n] == 'L':
		if end := strings.IndexByte(s, ';'); end > n+1 {
			return end + 1
		}
	}
	return 0
}
