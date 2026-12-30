package sotrace

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

// ExportedNative é um método nativo que a .so oferece pelo nome da função, Java_pacote_Classe_metodo.
type ExportedNative struct {
	Class, Method string
	Params        string // os tipos dos parâmetros, quando o nome os traz (método com o mesmo nome de outro)
	Where         string
}

// ExportedNatives lista os métodos Java_ da .so e das bibliotecas que vieram com ela. O nome não diz a assinatura: ela
// está na declaração do método, no código Java do app.
func (t *Tracer) ExportedNatives() []ExportedNative {
	var out []ExportedNative
	for _, m := range t.e.Modules() {
		if isSystem(m) {
			continue
		}
		for symbol, off := range m.Img.Exports {
			if n, ok := parseNativeName(symbol); ok {
				n.Where = t.where(t.plain(m.Base + off))
				out = append(out, n)
			}
		}
	}
	slices.SortFunc(out, func(a, b ExportedNative) int {
		return cmp.Or(cmp.Compare(a.Class, b.Class), cmp.Compare(a.Method, b.Method), cmp.Compare(a.Params, b.Params))
	})
	return out
}

// parseNativeName desfaz o nome que o JNI dá: "/" vira "_", e "_", ";", "[" e os outros caracteres viram _1, _2, _3 e _0xxxx.
func parseNativeName(symbol string) (ExportedNative, bool) {
	rest, ok := strings.CutPrefix(symbol, "Java_")
	if !ok {
		return ExportedNative{}, false
	}
	var parts [2]strings.Builder // nome completo e parâmetros
	part, overloaded := 0, false
	for i := 0; i < len(rest); i++ {
		next := func(n int) string { return rest[min(i+1, len(rest)):min(i+1+n, len(rest))] }
		switch {
		case rest[i] != '_':
			parts[part].WriteByte(rest[i])
		case next(1) == "1":
			parts[part].WriteByte('_')
			i++
		case next(1) == "2":
			parts[part].WriteByte(';')
			i++
		case next(1) == "3":
			parts[part].WriteByte('[')
			i++
		case next(1) == "0":
			code, err := strconv.ParseUint(strings.TrimPrefix(next(5), "0"), 16, 16)
			if err != nil {
				return ExportedNative{}, false
			}
			parts[part].WriteRune(rune(code))
			i += 5
		case part == 0 && next(1) == "_" && !strings.ContainsAny(rest[min(i+2, len(rest)):min(i+3, len(rest))], "0123"):
			part, overloaded = 1, true
			i++
		default:
			parts[part].WriteByte('/')
		}
	}
	full := parts[0].String()
	i := strings.LastIndexByte(full, '/')
	if i <= 0 || i == len(full)-1 {
		return ExportedNative{}, false
	}
	n := ExportedNative{Class: full[:i], Method: full[i+1:]}
	if overloaded {
		n.Params = "(" + parts[1].String() + ")"
	}
	return n, true
}
