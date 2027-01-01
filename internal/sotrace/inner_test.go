package sotrace

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/suelsilva/gonidbg/emulator"
)

func runInner(e *emulator.Emulator) error {
	r, err := e.CallSymbol("run", 1)
	if err == nil && int32(r) != 809523 {
		err = fmt.Errorf("run(1) = %d", int32(r))
	}
	return err
}

func innerReport(t *testing.T) *Report {
	t.Helper()
	tr, err := New(Config{SOPath: libs + "inner.so"})
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	if err := tr.Load(); err != nil {
		t.Fatal(err)
	}
	if err := tr.Do(runInner); err != nil {
		t.Fatal(err)
	}
	return tr.Report()
}

func TestInnerCalls(t *testing.T) { onBothABIs(t, testInnerCalls) }

func testInnerCalls(t *testing.T) {
	r := innerReport(t)
	got := map[string]int{}
	origins := map[string]bool{}
	for _, c := range r.Inner {
		got[string(c.Kind)+" "+c.Name] += c.Count
		origins[c.From] = true
		for _, at := range []string{c.From, c.To} {
			if !strings.HasPrefix(at, "inner.so+0x") {
				t.Errorf("fora da .so: %+v", c)
			}
		}
	}
	// A atoi é de fora e a exported passa pela PLT. Os destinos sem nome são o meio de thin e de hidden_call.
	want := map[string]int{
		"chamada direct": 3, "chamada calculada first": 3, "chamada calculada second": 2, "chamada exported": 4,
		"chamada thin": 2, "chamada hidden_call": 1, "desvio calculado ": 2, "volta disfarçada ": 1,
	}
	if !maps.Equal(got, want) {
		t.Errorf("anotou %v, e foram %v", got, want)
	}
	if len(origins) != 7 {
		t.Errorf("saíram de %d lugares, e não de 7: %+v", len(origins), r.Inner)
	}

	var text, js bytes.Buffer
	if err := r.WriteText(&text); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"== CHAMADAS INTERNAS: 8 ==", "chamada calculada: 2 (ao todo, 5x)", " first  x3\n", " exported  x4\n"} {
		if !strings.Contains(text.String(), s) {
			t.Errorf("o texto não tem %q:\n%s", s, text.String())
		}
	}
	if err := r.WriteJSON(&js); err != nil {
		t.Fatal(err)
	}
	var back struct {
		Inner []Inner `json:"chamadas_internas"`
	}
	if err := json.Unmarshal(js.Bytes(), &back); err != nil || fmt.Sprint(back.Inner) != fmt.Sprint(r.Inner) {
		t.Errorf("o JSON tem outra lista: %v, %v", back.Inner, err)
	}
}

// As contagens são as do gonidbg, medidas sem o sotrace: cada origem rodou tantas vezes quanto foi anotado, e cada destino
// também, porque nesta .so só se chega a eles assim.
func TestInnerCallsCountLikeTheEmulator(t *testing.T) {
	onBothABIs(t, func(t *testing.T) {
		ran := map[string]int{}
		e, err := emulator.New(emulator.Config{ABI: abiOf(libs + "inner.so"), API: apiLevels[defaultAndroid]})
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		m, err := e.LoadLibrary(libs + "inner.so")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.HookRange(m.Base, m.End(), func(_ *emulator.Hook, pc uint64) {
			ran[fmt.Sprintf("%s+0x%x", filepath.Base(m.Name), pc-m.Base)]++
		}); err != nil {
			t.Fatal(err)
		}
		if err := runInner(e); err != nil {
			t.Fatal(err)
		}
		from, to := map[string]int{}, map[string]int{}
		for _, c := range innerReport(t).Inner {
			from[c.From] += c.Count
			to[c.To] += c.Count
		}
		for _, counted := range []map[string]int{from, to} {
			for at, n := range counted {
				if ran[at] != n {
					t.Errorf("%s rodou %d vezes, e foram anotadas %d", at, ran[at], n)
				}
			}
		}
	})
}

// A última chamada do método vai a uma função de fora por dois trampolins seguidos: nada disso é da .so.
func TestInnerCallsLeaveOutTheLinker(t *testing.T) {
	tr, err := New(Config{SOPath: "testdata/arm32/jumps.so"})
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	if err := tr.Load(); err != nil {
		t.Fatal(err)
	}
	before := fmt.Sprint(tr.Inner())
	if err := tr.Do(func(e *emulator.Emulator) error {
		_, err := e.CallNativeStatic("com/example/Jumps", "lastThroughVeneer", "()I")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if after := fmt.Sprint(tr.Inner()); after != before || find(tr.Report(), KindOther, "atoi", "") == nil && find(tr.Report(), KindText, "atoi", "") == nil {
		t.Errorf("antes %s, depois %s", before, after)
	}
}
