package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/suelsilva/gonidbg/dvm"
	"github.com/suelsilva/gonidbg/emulator"

	"github.com/suelsilva/gonidbg/internal/sotrace"
)

// callSpec descreve uma chamada, vinda da linha de comando ou de uma entrada do -script.
type callSpec struct {
	Class    string   `json:"classe"`
	Method   string   `json:"metodo"`
	Sig      string   `json:"assinatura"`
	Instance bool     `json:"instancia"`
	Symbol   string   `json:"funcao"`
	This     string   `json:"this"`
	Args     []string `json:"args"`

	// Preenchidos por prepare.
	args []*sotrace.Arg
	this *sotrace.ObjectArg
	ret  string
}

func (c callSpec) label() string {
	if c.Symbol != "" {
		return c.Symbol
	}
	return c.Class + "." + c.Method
}

// prepare lê e confere tudo antes de carregar a .so: um erro na última chamada não pode aparecer só depois das outras.
func prepare(calls []callSpec) error {
	named := map[string]*sotrace.ObjectArg{}
	for i := range calls {
		if err := calls[i].prepare(named); err != nil {
			return fmt.Errorf("chamada %d (%s): %w", i+1, calls[i].label(), err)
		}
	}
	return nil
}

func (c *callSpec) prepare(named map[string]*sotrace.ObjectArg) error {
	switch {
	case c.Symbol != "" && (c.Class != "" || c.Method != "" || c.Sig != "" || c.This != "" || c.Instance):
		return errors.New("use funcao OU classe, metodo e assinatura, não os dois")
	case c.Symbol != "":
		return nil
	case c.Class == "" || c.Method == "" || c.Sig == "":
		return errors.New("um método precisa de classe, metodo e assinatura")
	}
	var err error
	if _, c.ret, err = sotrace.SplitSignature(c.Sig); err != nil {
		return err
	}
	if c.args, err = sotrace.ParseArgs(c.Sig, c.Args); err != nil {
		return err
	}
	all := c.args
	if c.This != "" {
		this, err := sotrace.ParseArg(c.This)
		if err != nil {
			return fmt.Errorf("this: %w", err)
		}
		if this.Object == nil && this.Ref == "" {
			return fmt.Errorf("this precisa ser um obj: ou @nome, veio %q", c.This)
		}
		c.Instance = true
		all = append([]*sotrace.Arg{this}, c.args...)
	}
	for _, a := range all {
		if a.Ref != "" {
			if a.Object = named[a.Ref]; a.Object == nil {
				return fmt.Errorf("@%s não foi criado antes, com obj#%s:...", a.Ref, a.Ref)
			}
		} else if a.Object != nil && a.Object.Name != "" {
			if named[a.Object.Name] != nil {
				return fmt.Errorf("já existe um objeto com o nome %s", a.Object.Name)
			}
			named[a.Object.Name] = a.Object
		}
	}
	if c.This != "" {
		c.this = all[0].Object
	}
	return nil
}

func readScript(path string) ([]callSpec, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var script []callSpec
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&script); err != nil {
		return nil, fmt.Errorf("ler %s: %w", path, err)
	}
	if len(script) == 0 {
		return nil, fmt.Errorf("%s: nenhuma chamada", path)
	}
	return script, prepare(script)
}

// session guarda o this de cada classe entre as chamadas: é criado uma vez e reusado, para que o que um método gravar
// nele siga nas chamadas seguintes.
type session struct {
	t         *sotrace.Tracer
	instances map[string]receiver
}

type receiver struct {
	ref    dvm.Ref
	object *sotrace.ObjectArg // nil se foi criado sem campos
}

func newSession(t *sotrace.Tracer) *session {
	return &session{t: t, instances: map[string]receiver{}}
}

func (s *session) this(c callSpec) receiver {
	vm := s.t.Emulator().VM()
	r, ok := s.instances[c.Class]
	switch {
	case c.this != nil:
		r = receiver{vm.Box(s.t.Object(c.this)), c.this}
	case !ok:
		r = receiver{ref: vm.NewObject(vm.ResolveClass(c.Class), nil)}
	}
	s.instances[c.Class] = r
	return r
}

// run roda uma chamada e registra, na ordem, o estado final de cada objeto que ela usou e o valor de retorno.
func (s *session) run(c callSpec) (string, error) {
	t := s.t
	var out string
	var objects []*sotrace.ObjectArg
	use := func(oa *sotrace.ObjectArg) {
		if oa != nil && !slices.Contains(objects, oa) {
			objects = append(objects, oa)
		}
	}
	err := t.Do(func(e *emulator.Emulator) (err error) {
		if c.Symbol != "" {
			out, err = callSymbol(e, c.Symbol, c.Args)
			return err
		}
		args := make([]emulator.JavaArg, len(c.args))
		for i, a := range c.args {
			args[i] = a.Java(t)
			use(a.Object)
		}
		var ret uint64
		if c.Instance {
			this := s.this(c)
			use(this.object)
			ret, err = e.CallNativeInstance(this.ref, c.Class, c.Method, c.Sig, args...)
		} else {
			ret, err = e.CallNativeStatic(c.Class, c.Method, c.Sig, args...)
		}
		if err != nil {
			return err
		}
		out = t.Return(c.ret, ret)
		return nil
	})
	// Depois da chamada e das threads que ela criou.
	for _, oa := range objects {
		for _, f := range t.Dump(oa) {
			t.Note(sotrace.KindJava, "campo final "+f.Label, f.Value)
		}
	}
	if err != nil && out == "" {
		out = "erro: " + err.Error()
	}
	t.Note(sotrace.KindResult, "retorno de "+c.label(), out)
	return out, err
}
