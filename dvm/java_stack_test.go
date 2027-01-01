package dvm

import (
	"os"
	"testing"
)

// The name of an application is that of its manifest, and if it has none that of its class or
// of its package, as in PackageItemInfo.loadLabel.
func TestLabel(t *testing.T) {
	const AI, PM, CS = "android/content/pm/ApplicationInfo->", "android/content/pm/PackageManager->", ")Ljava/lang/CharSequence;"
	apk, err := os.ReadFile("testdata/resources.apk")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		why, want string
		set       func(a *App)
	}{
		{"a text", " Some name", func(a *App) { a.Label = " Some name" }},
		{"in the resources", "An app", func(a *App) {}},
		{"its class", "com.example.res.Main", func(a *App) { a.LabelRes, a.ClassName = 0, "com.example.res.Main" }},
		{"no class either", "com.example.res", func(a *App) { a.LabelRes, a.ClassName = 0, "" }},
		{"a resource that is not there", "com.example.res", func(a *App) { a.LabelRes, a.ClassName = 0x7f7f0001, "" }},
		{"of the system", "", func(a *App) { a.LabelRes = 0x01040000 }},
		{"no manifest", "", func(a *App) { *a = App{PackageName: "com.example.res"} }},
	} {
		j := java{t, NewVM()}
		j.vm.SetHost(Host{API: 34, Configuration: func() Configuration { return Configuration{Density: 440} }, Property: func(n string) (string, bool) { return "en-US", n == "persist.sys.locale" }})
		_, _ = j.vm.LoadApk(apk) // it has no classes
		a := j.vm.App()
		a.APKPath = "testdata/resources.apk"
		if c.why == "in the resources" {
			res := j.call(j.vm.Application(), tCtx+"getResources()Landroid/content/res/Resources;").(*Object)
			a.LabelRes = uint32(j.call(res, tRes+"getIdentifier("+tS+tS+tS+")I", "string/name", nil, "com.example.res").(int32))
		}
		c.set(a)
		pm := j.call(j.vm.Application(), tCtx+"getPackageManager()Landroid/content/pm/PackageManager;").(*Object)
		info := j.call(j.vm.Application(), tCtx+"getApplicationInfo()Landroid/content/pm/ApplicationInfo;").(*Object)
		args := func(o *Object) *VaList {
			return NewVaList(j.vm, []uint64{uint64(uint32(j.vm.NewObject(o.Class, o.Value)))})
		}
		one, ok1 := j.vm.CallJava(info, AI+"loadLabel(Landroid/content/pm/PackageManager;"+CS, args(pm))
		two, ok2 := j.vm.CallJava(pm, PM+"getApplicationLabel(Landroid/content/pm/ApplicationInfo;"+CS, args(info))
		if known := c.want != ""; ok1 != known || ok2 != known || known && (j.show(one) != c.want || j.show(two) != c.want) {
			t.Errorf("%s: %v (%v) and %v (%v), want %q", c.why, j.show(one), ok1, j.show(two), ok2, c.want)
		}
	}
}

func TestStackTraceElement(t *testing.T) {
	const E = "java/lang/StackTraceElement->"
	for _, c := range []struct {
		api  int
		f    StackFrame
		want string
	}{
		{34, NativeFrame("com/example/App", "sign"), "com.example.App.sign(Native Method)"},
		{34, StackFrame{"a.B$C", "m", "B.java", 12}, "a.B$C.m(B.java:12)"},
		{34, StackFrame{"a.B", "m", "B.java", -1}, "a.B.m(B.java)"},
		{34, StackFrame{"a.B", "m", "", 7}, "a.B.m(Unknown Source:7)"},
		{23, StackFrame{"a.B", "m", "", 7}, "a.B.m(Unknown Source)"},
		{34, StackFrame{"a.B", "m", "", -1}, "a.B.m(Unknown Source)"},
	} {
		j := java{t, NewVM()}
		j.vm.SetHost(Host{API: c.api, Stack: func() ([]StackFrame, bool) { return []StackFrame{c.f}, true }})
		x := j.vm.NewObject(j.vm.ResolveClass("java/lang/IllegalStateException"), Exception{})
		trace := j.call(j.vm.Deref(x), "java/lang/Throwable->getStackTrace()[Ljava/lang/StackTraceElement;").(*Object).Value.([]*Object)
		if got := j.show(j.call(trace[0], E+"toString()"+tS)); len(trace) != 1 || got != c.want {
			t.Errorf("%d: %q, want %q", c.api, got, c.want)
		}
		if n := j.call(trace[0], E+"getLineNumber()I"); n != c.f.Line {
			t.Errorf("line %v, want %d", n, c.f.Line)
		}
	}
}
