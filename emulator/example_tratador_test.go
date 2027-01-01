package emulator_test

import (
	"fmt"
	"slices"
	"time"

	"github.com/suelsilva/gonidbg/dvm"
	"github.com/suelsilva/gonidbg/emulator"
)

// Tratador answers what is its own; what it does not, the library does. Of CONTAS.md.
type Tratador struct {
	dvm.AbstractJni // what is not written here has no answer
	Token           string
}

func (t Tratador) CallStaticObjectMethodV(vm *dvm.VM, class *dvm.Class, sig string, args *dvm.VaList) *dvm.Object {
	switch sig {
	case "com/exemplo/Sessao->token()Ljava/lang/String;":
		return vm.Deref(dvm.NewString(vm, t.Token))
	}
	return t.AbstractJni.CallStaticObjectMethodV(vm, class, sig, args) // it is for the library
}

func (t Tratador) CallObjectMethodV(vm *dvm.VM, on *dvm.Object, sig string, args *dvm.VaList) *dvm.Object {
	switch sig {
	case "android/telephony/TelephonyManager->getSimOperatorName()Ljava/lang/String;":
		return vm.Deref(dvm.NewString(vm, "Operadora do teste"))
	}
	return t.AbstractJni.CallObjectMethodV(vm, on, sig, args)
}

func Example_tratador() {
	const conta, aparelho = "0b9d1c52-6f0e-4a57-9c3e-000000000001", "moto-g84"
	run := func(jni dvm.Jni) {
		d, err := emulator.KnownDevice(aparelho)
		if err != nil {
			panic(err)
		}
		e, err := emulator.New(emulator.Config{SOPath: "testdata/contas.so", Device: d, Unit: conta, JNI: jni,
			Epoch: time.Date(2027, 1, 4, 18, 0, 0, 0, time.UTC).Unix()}) // only for this to be always the same
		if err != nil {
			panic(err)
		}
		defer e.Close()
		call := func(method, sig string, args ...emulator.JavaArg) {
			h, err := e.CallNativeStatic("com/exemplo/Lib", method, sig, args...)
			if err != nil {
				panic(err)
			}
			fmt.Printf("%s: %s\n", method, e.NativeObject(h).Value)
		}
		call("info", "(Landroid/content/Context;)Ljava/lang/String;", emulator.ArgObject(e.VM().Application()))
		call("token", "()Ljava/lang/String;")
		var missing []string
		for sig := range e.JNIUnanswered() {
			missing = append(missing, sig)
		}
		slices.Sort(missing)
		fmt.Println("sem resposta:", missing)
	}
	fmt.Println("-- sem tratador")
	run(nil)
	fmt.Println("-- com tratador")
	run(Tratador{Token: "abc123"})
	// Output:
	// -- sem tratador
	// info: e6134dfa60b87e57, TIM, 46%, moto g84 5G
	// token: sem resposta
	// sem resposta: [com/exemplo/Sessao->token()Ljava/lang/String;]
	// -- com tratador
	// info: e6134dfa60b87e57, Operadora do teste, 46%, moto g84 5G
	// token: abc123
	// sem resposta: []
}
