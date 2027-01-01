package sotrace

import (
	"fmt"
	"strings"

	"github.com/suelsilva/gonidbg/dvm"
)

// ObjectArg é um objeto Java montado para passar a um método nativo, ou para ser o this dele: a classe e os campos
// iniciais. Depois da chamada, Dump mostra o estado final de cada campo, inclusive os que o método gravou de volta.
type ObjectArg struct {
	Class  string
	Name   string // para reusar o mesmo objeto em outra chamada; vazio se não tem
	fields []*objectField
	obj    *dvm.Object
}

type objectField struct {
	name string
	init javaValue
	// keys são os nomes com que o gonidbg guarda este campo, "Classe->nome:tipo". O primeiro é o da classe do objeto; os
	// outros, das classes mãe por onde a .so o procurou.
	keys []string
}

// ParseObjectArg lê "obj:pacote/Classe{campo=int:1,outro=str:abc,lista=int[]:[1,2]}". Com "obj#nome:" o objeto ganha um
// nome. Texto com vírgula ou aspas vai entre aspas: str:"a, b".
func ParseObjectArg(spec string) (*ObjectArg, error) {
	head, body, ok := strings.Cut(spec, ":")
	kind, name, named := strings.Cut(head, "#")
	if !ok || kind != "obj" || named && name == "" {
		return nil, fmt.Errorf("objeto deve começar com obj: ou obj#nome:, veio %q", spec)
	}
	class, inner, ok := strings.Cut(body, "{")
	if !ok || !strings.HasSuffix(inner, "}") {
		return nil, fmt.Errorf("objeto sem {campos}: %q", spec)
	}
	if class == "" {
		return nil, fmt.Errorf("objeto sem classe: %q", spec)
	}
	oa := &ObjectArg{Class: class, Name: name}
	s := &scanner{strings.TrimSpace(strings.TrimSuffix(inner, "}"))}
	for s.rest != "" {
		if len(oa.fields) > 0 && !s.take(",") {
			return nil, fmt.Errorf("falta uma vírgula antes de %q", s.rest)
		}
		field, rest, ok := strings.Cut(s.rest, "=")
		if field = strings.TrimSpace(field); !ok || field == "" || strings.ContainsAny(field, `,:"`) {
			return nil, fmt.Errorf("campo sem nome=valor em %q (texto com vírgula vai entre aspas)", s.rest)
		}
		s.rest = strings.TrimSpace(rest)
		v, err := s.value(",")
		if err != nil {
			return nil, fmt.Errorf("campo %s: %w", field, err)
		}
		for _, f := range oa.fields {
			if f.name == field {
				return nil, fmt.Errorf("campo %s repetido", field)
			}
		}
		oa.fields = append(oa.fields, &objectField{name: field, init: v, keys: []string{class + "->" + field + ":" + v.sig}})
	}
	return oa, nil
}

// Object devolve o objeto na VM. É criado uma vez: usado de novo, traz o que as chamadas anteriores gravaram nele.
func (t *Tracer) Object(oa *ObjectArg) *dvm.Object {
	if oa.obj != nil {
		return oa.obj
	}
	oa.obj = &dvm.Object{Class: t.e.VM().ResolveClass(oa.Class)}
	for _, f := range oa.fields {
		oa.obj.SetField(f.keys[0], f.init.boxed(t.e.VM()))
	}
	t.objects[oa.obj] = oa
	for _, key := range t.fieldKeys { // procurados antes de o objeto existir, como em JNI_OnLoad
		oa.alias(key)
	}
	return oa.obj
}

// foundField recebe cada campo que a .so procura. Quando ela o procura pela classe mãe, o gonidbg o guarda com o nome da
// mãe, e o valor dado no objeto não seria encontrado.
func (t *Tracer) foundField(detail string) {
	class, field, ok := strings.Cut(detail, ".")
	key := class + "->" + field
	if !ok || t.fieldSeen[key] {
		return
	}
	t.fieldSeen[key] = true
	t.fieldKeys = append(t.fieldKeys, key)
	for _, oa := range t.objects {
		oa.alias(key)
	}
}

func (oa *ObjectArg) alias(key string) {
	class, field, _ := strings.Cut(key, "->")
	for _, f := range oa.fields {
		if class != oa.Class && field == f.name+":"+f.init.sig {
			v, _ := oa.obj.Field(f.keys[0])
			oa.obj.SetField(key, v)
			f.keys = append(f.keys, key)
		}
	}
}

// wroteField leva para os outros nomes do campo o que a .so acabou de gravar por um deles.
func (t *Tracer) wroteField(o *dvm.Object, key string) {
	oa := t.objects[o]
	if oa == nil {
		return
	}
	v, _ := o.Field(key)
	for _, f := range oa.fields {
		for _, k := range f.keys {
			if k == key {
				for _, other := range f.keys {
					o.SetField(other, v)
				}
				return
			}
		}
	}
}

// FieldDump é o estado final de um campo depois da chamada.
type FieldDump struct {
	Label string // Classe->nome:tipo
	Value string
}

// Dump lê o estado de cada campo declarado: o valor inicial se o método não mexeu, ou o que ele gravou de volta.
// Um campo que o método escreve mas não é declarado aqui não aparece no dump, mas sim nos eventos "escreveu".
func (t *Tracer) Dump(oa *ObjectArg) []FieldDump {
	out := make([]FieldDump, 0, len(oa.fields))
	for _, f := range oa.fields {
		v, _ := t.Object(oa).Field(f.keys[0])
		text := ""
		if raw, wrote := v.(uint64); !wrote {
			text = describe(v)
		} else if sig := f.init.sig; len(sig) == 1 {
			text = javaNumber(sig[0], raw)
		} else { // texto, lista ou outro objeto: o que ficou gravado é a referência
			text = describe(t.e.NativeObject(raw))
		}
		out = append(out, FieldDump{Label: f.keys[0], Value: text})
	}
	return out
}
