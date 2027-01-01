package emulator

import (
	"fmt"
	"testing"

	"github.com/suelsilva/gonidbg/dvm"
)

type stackJNI struct {
	dvm.AbstractJni
	asked func()
}

func (j *stackJNI) CallStaticObjectMethodV(vm *dvm.VM, _ *dvm.Class, _ string, _ *dvm.VaList) *dvm.Object {
	j.asked()
	return nil
}

// The stack of Java has the native methods that are running, the last one first, also when one
// fails; and that of a thread which the guest made has nothing.
func TestJavaStack(t *testing.T) {
	j := &stackJNI{}
	e, err := New(Config{SOPath: "testdata/contas.so", JNI: j})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	call := func() error {
		_, err := e.CallNativeStatic("com/exemplo/Lib", "token", "()Ljava/lang/String;")
		return err
	}
	var seen []string
	look := func() {
		frames, known := e.javaStack()
		seen = append(seen, fmt.Sprint(len(frames), known))
		for _, f := range frames {
			if f != dvm.NativeFrame("com/exemplo/Lib", "token") || f.Class != "com.exemplo.Lib" {
				t.Errorf("%+v", f)
			}
		}
	}
	depth := 0
	j.asked = func() {
		look()
		if depth++; depth < 3 {
			if err := call(); err != nil {
				t.Error(err)
			}
			look()
		}
	}
	look()
	if err := call(); err != nil {
		t.Fatal(err)
	}
	j.asked = func() { e.vm.Throw("java/lang/IllegalStateException", "no") }
	if call() == nil {
		t.Error("the exception is lost")
	}
	look()
	e.slice.fiber = &fiber{}
	look()
	e.slice.fiber = nil
	if got, want := fmt.Sprint(seen), "[0 false 1 true 2 true 3 true 2 true 1 true 0 false 0 true]"; got != want {
		t.Errorf("%s, want %s", got, want)
	}
}
