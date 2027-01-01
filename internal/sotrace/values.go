package sotrace

import (
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/suelsilva/gonidbg/dvm"
)

const stringSig = "Ljava/lang/String;"

// javaValue é um valor escrito pelo usuário: o tipo JNI e o valor no tipo Go que o gonidbg entende.
type javaValue struct {
	sig string
	v   any
}

// scalarKinds são os tipos simples aceitos; com [] no fim, menos hex, viram lista.
const scalarKinds = "int, long, bool, byte, short, char, float, double, str, hex"

func parseScalar(kind, raw string) (javaValue, error) {
	var out javaValue
	var err error
	integer := func(bits int) (n int64) {
		n, err = strconv.ParseInt(raw, 0, bits)
		return n
	}
	switch kind {
	case "int":
		out = javaValue{"I", int32(integer(32))}
	case "long":
		out = javaValue{"J", integer(64)}
	case "short":
		out = javaValue{"S", int16(integer(16))}
	case "byte":
		out = javaValue{"B", int8(integer(8))}
	case "char": // um caractere, ou o número dele
		var n uint64
		if r, size := utf8.DecodeRuneInString(raw); size > 0 && size == len(raw) && r <= math.MaxUint16 {
			n = uint64(r)
		} else {
			n, err = strconv.ParseUint(raw, 0, 16)
		}
		out = javaValue{"C", uint16(n)}
	case "bool":
		var b bool
		b, err = strconv.ParseBool(raw)
		out = javaValue{"Z", b}
	case "float":
		var f float64
		f, err = strconv.ParseFloat(raw, 32)
		out = javaValue{"F", float32(f)}
	case "double":
		var f float64
		f, err = strconv.ParseFloat(raw, 64)
		out = javaValue{"D", f}
	case "str":
		out = javaValue{stringSig, raw}
	case "hex":
		var b []byte
		b, err = hex.DecodeString(raw)
		out = javaValue{"[B", b}
	default:
		return out, fmt.Errorf("tipo não entendido: %q (use %s, ou uma lista como int[]:[1,2])", kind, scalarKinds)
	}
	if err != nil {
		return out, fmt.Errorf("%q não serve para %s", raw, kind)
	}
	return out, nil
}

// newList junta os itens numa lista do tipo do item.
func newList(kind string, items []javaValue) (javaValue, error) {
	switch kind {
	case "int":
		return listOf[int32]("[I", items), nil
	case "long":
		return listOf[int64]("[J", items), nil
	case "short":
		return listOf[int16]("[S", items), nil
	case "char":
		return listOf[uint16]("[C", items), nil
	case "bool":
		return listOf[bool]("[Z", items), nil
	case "float":
		return listOf[float32]("[F", items), nil
	case "double":
		return listOf[float64]("[D", items), nil
	case "str":
		return listOf[string]("["+stringSig, items), nil
	case "byte":
		b := make([]byte, len(items))
		for i, it := range items {
			b[i] = byte(it.v.(int8))
		}
		return javaValue{"[B", b}, nil
	}
	return javaValue{}, fmt.Errorf("não há lista de %q", kind)
}

func listOf[T any](sig string, items []javaValue) javaValue {
	out := make([]T, len(items))
	for i, it := range items {
		out[i] = it.v.(T)
	}
	return javaValue{sig, out}
}

// boxed devolve o valor como o gonidbg o guarda. Lista vira um objeto só, para que o que a .so escrever nela apareça.
func (j javaValue) boxed(vm *dvm.VM) any {
	object := func(v any) *dvm.Object { return &dvm.Object{Class: vm.ResolveClass(j.sig), Value: v} }
	if s, ok := j.v.([]string); ok {
		list := make([]*dvm.Object, len(s))
		for i, text := range s {
			list[i] = &dvm.Object{Class: vm.ResolveClass("java/lang/String"), Value: text}
		}
		return object(list)
	}
	if j.sig[0] == '[' {
		return object(j.v)
	}
	return j.v
}

// scanner lê os campos de um objeto e os itens de uma lista. Texto com vírgula, ']' ou aspas vai entre aspas.
type scanner struct{ rest string }

func (s *scanner) take(prefix string) bool {
	var ok bool
	s.rest, ok = strings.CutPrefix(s.rest, prefix)
	return ok
}

// text lê até um dos caracteres de stop, ou um texto entre aspas, com os escapes do Go e do JSON.
func (s *scanner) text(stop string) (string, error) {
	if !strings.HasPrefix(s.rest, `"`) {
		i := strings.IndexAny(s.rest, stop)
		if i < 0 {
			i = len(s.rest)
		}
		out := s.rest[:i]
		s.rest = s.rest[i:]
		return out, nil
	}
	quoted, err := strconv.QuotedPrefix(s.rest)
	if err != nil {
		return "", fmt.Errorf("aspas sem fechar em %s", s.rest)
	}
	s.rest = s.rest[len(quoted):]
	return strconv.Unquote(quoted)
}

// value lê "tipo:valor" ou "tipo[]:[a,b]".
func (s *scanner) value(stop string) (javaValue, error) {
	kind, rest, ok := strings.Cut(s.rest, ":")
	if !ok {
		return javaValue{}, fmt.Errorf("falta o tipo em %q, como int:1", s.rest)
	}
	s.rest = rest
	item, list := strings.CutSuffix(kind, "[]")
	if !list {
		raw, err := s.text(stop)
		if err != nil {
			return javaValue{}, err
		}
		return parseScalar(kind, raw)
	}
	if !s.take("[") {
		return javaValue{}, fmt.Errorf("a lista precisa de colchetes: %s:[...]", kind)
	}
	var items []javaValue
	for !s.take("]") {
		if len(items) > 0 && !s.take(",") {
			return javaValue{}, fmt.Errorf("lista %s sem fechar, ou sem vírgula, antes de %q", kind, s.rest)
		}
		raw, err := s.text(",]")
		if err != nil {
			return javaValue{}, err
		}
		v, err := parseScalar(item, raw)
		if err != nil {
			return javaValue{}, err
		}
		if s.rest == "" {
			return javaValue{}, fmt.Errorf("lista %s sem fechar", kind)
		}
		items = append(items, v)
	}
	return newList(item, items)
}

// javaNumber descreve os bits de um valor simples pelo tipo JNI dele.
func javaNumber(sig byte, raw uint64) string {
	switch sig {
	case 'Z':
		return fmt.Sprint(raw&0xff != 0)
	case 'B':
		return fmt.Sprint(int8(raw))
	case 'S':
		return fmt.Sprint(int16(raw))
	case 'C':
		return fmt.Sprint(uint16(raw))
	case 'I':
		return fmt.Sprint(int32(raw))
	case 'F':
		return fmt.Sprint(math.Float32frombits(uint32(raw)))
	case 'D':
		return fmt.Sprint(math.Float64frombits(raw))
	}
	return fmt.Sprint(int64(raw))
}

// Return descreve o que um método devolveu, pelo tipo de retorno da assinatura.
func (t *Tracer) Return(typ string, raw uint64) string {
	switch typ[0] {
	case 'V':
		return "(void)" // o registrador traz uma sobra, e não um valor
	case 'L', '[':
		o := t.e.NativeObject(raw)
		if o == nil {
			return "nulo"
		}
		if b, ok := o.Value.([]byte); ok {
			return hex.EncodeToString(b)
		}
		return describe(o)
	}
	return javaNumber(typ[0], raw)
}
