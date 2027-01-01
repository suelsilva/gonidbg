package sotrace

import (
	"strings"
	"testing"

	"github.com/suelsilva/gonidbg/emulator"
)

// O que uma .so pergunta sobre o próprio app: com a conta e o APK, o emulador responde tudo; sem eles, o relatório diz o
// que falta dar.
func TestAsksAboutTheApp(t *testing.T) { onBothABIs(t, testAsksAboutTheApp) }

func testAsksAboutTheApp(t *testing.T) {
	const apk = "../../emulator/testdata/app-v2.apk"
	for _, c := range []struct {
		name          string
		cfg           Config
		missing       int // no Android 14 ou mais novo
		result, hints string
	}{
		{"conta e APK", Config{Unit: "conta 1", DexPath: apk}, 0, "por=com.android.vending;origem=nulo;nome=Test;", ""},
		{"conta", Config{Unit: "conta 1", ProcessName: "com.example.app"}, 1, "por=com.android.vending;origem=nulo;", "-apk"},
		{"só o app", Config{ProcessName: "com.example.app"}, 6, "0;0;por=nulo;", "-unidade -apk"},
		{"nada", Config{}, 9, "0;0;por=nulo;", "-processo -unidade -apk"},
	} {
		c.cfg.SOPath, c.cfg.Follow, c.cfg.Epoch = libs+"asks.so", true, 1767225600
		tr, err := New(c.cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer tr.Close()
		if err := tr.Load(); err != nil {
			t.Fatal(err)
		}
		var out string
		if err := tr.Do(func(e *emulator.Emulator) error {
			h, err := e.CallNativeStatic("com/example/Asks", "app", "(Landroid/content/Context;)Ljava/lang/String;", emulator.ArgObject(e.VM().Application()))
			if err == nil {
				out, _ = e.NativeObject(h).Value.(string)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(out, ";pilha=com.example.Asks.app(Native Method);") {
			t.Errorf("%s: a pilha não é a do método: %s", c.name, out)
		}
		r, missing := tr.Report(), 0
		for _, ev := range r.Events {
			if ev.Status == StatusMissing {
				missing++
			}
		}
		if defaultAndroid >= 14 && (missing != c.missing || !strings.Contains(out, c.result)) {
			t.Errorf("%s: faltaram %d, e não %d: %s", c.name, missing, c.missing, out)
		}
		for _, option := range []string{"-processo", "-unidade", "-apk"} {
			if strings.Contains(r.Hint, option) != strings.Contains(c.hints, option) {
				t.Errorf("%s: a dica é %q", c.name, r.Hint)
			}
		}
		var text strings.Builder
		if err := r.WriteText(&text); err != nil || strings.Contains(text.String(), "  DICA: ") != (missing > 0 && r.Hint != "") {
			t.Errorf("%s: %v\n%s", c.name, err, text.String())
		}
	}
}
