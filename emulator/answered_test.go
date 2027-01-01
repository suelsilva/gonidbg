package emulator

import (
	"errors"
	"testing"

	"github.com/suelsilva/gonidbg/dvm"
)

// zeroJni returns null, 0 or false for everything, saying that this is the answer
// if final is set. inside, if set, runs in the middle of a handler.
type zeroJni struct {
	dvm.AbstractJni
	final  bool
	throw  bool
	inside func()
}

func (z *zeroJni) say(vm *dvm.VM) {
	if z.throw {
		vm.Throw("java/lang/IllegalStateException", "outer")
	}
	if z.final {
		vm.Answered()
	}
	if f := z.inside; f != nil {
		z.inside = nil
		f()
	}
}

func (z *zeroJni) CallObjectMethodV(vm *dvm.VM, _ *dvm.Object, _ string, _ *dvm.VaList) *dvm.Object {
	z.say(vm)
	return nil
}
func (z *zeroJni) CallBooleanMethodV(vm *dvm.VM, _ *dvm.Object, _ string, _ *dvm.VaList) bool {
	z.say(vm)
	return false
}
func (z *zeroJni) CallByteMethodV(vm *dvm.VM, _ *dvm.Object, _ string, _ *dvm.VaList) int8 {
	z.say(vm)
	return 0
}
func (z *zeroJni) CallCharMethodV(vm *dvm.VM, _ *dvm.Object, _ string, _ *dvm.VaList) uint16 {
	z.say(vm)
	return 0
}
func (z *zeroJni) CallShortMethodV(vm *dvm.VM, _ *dvm.Object, _ string, _ *dvm.VaList) int16 {
	z.say(vm)
	return 0
}
func (z *zeroJni) CallIntMethodV(vm *dvm.VM, _ *dvm.Object, _ string, _ *dvm.VaList) int32 {
	z.say(vm)
	return 0
}
func (z *zeroJni) CallLongMethodV(vm *dvm.VM, _ *dvm.Object, _ string, _ *dvm.VaList) int64 {
	z.say(vm)
	return 0
}
func (z *zeroJni) CallFloatMethodV(vm *dvm.VM, _ *dvm.Object, _ string, _ *dvm.VaList) float32 {
	z.say(vm)
	return 0
}
func (z *zeroJni) CallDoubleMethodV(vm *dvm.VM, _ *dvm.Object, _ string, _ *dvm.VaList) float64 {
	z.say(vm)
	return 0
}
func (z *zeroJni) CallVoidMethodV(vm *dvm.VM, _ *dvm.Object, _ string, _ *dvm.VaList) { z.say(vm) }
func (z *zeroJni) CallStaticObjectMethodV(vm *dvm.VM, _ *dvm.Class, _ string, _ *dvm.VaList) *dvm.Object {
	z.say(vm)
	return nil
}
func (z *zeroJni) CallStaticIntMethodV(vm *dvm.VM, _ *dvm.Class, _ string, _ *dvm.VaList) int32 {
	z.say(vm)
	return 0
}
func (z *zeroJni) GetObjectField(vm *dvm.VM, _ *dvm.Object, _ string) *dvm.Object {
	z.say(vm)
	return nil
}
func (z *zeroJni) GetIntField(vm *dvm.VM, _ *dvm.Object, _ string) int32 { z.say(vm); return 0 }
func (z *zeroJni) GetStaticIntField(vm *dvm.VM, _ *dvm.Class, _ string) int32 {
	z.say(vm)
	return 0
}
func (z *zeroJni) GetStaticObjectField(vm *dvm.VM, _ *dvm.Class, _ string) *dvm.Object {
	z.say(vm)
	return nil
}
func (z *zeroJni) NewObjectV(vm *dvm.VM, _ *dvm.Class, _ string, _ *dvm.VaList) *dvm.Object {
	z.say(vm)
	return nil
}

// Every kind of question has one here that the library answers with something else.
func TestAnsweredIsFinal(t *testing.T) {
	z := &zeroJni{}
	e := bootApp(t, "app-v2.apk", func(c *Config) { c.JNI, c.StrictJNI = z, true })
	vm := e.VM()
	const ctx, num = "android/content/Context->", "java/lang/Number->"
	seven, app := dvm.NewBox(vm, int32(7)), vm.Application()
	args := func(objects ...*dvm.Object) *dvm.VaList {
		raw := make([]uint64, len(objects))
		for i, o := range objects {
			raw[i] = uint64(vm.Box(o))
		}
		return dvm.NewVaList(vm, raw)
	}
	call := func(o *dvm.Object, sig string, kind int) func() uint64 {
		return func() uint64 { r, _ := e.dispatchInstanceCall(o, sig, args(), kind); return r }
	}
	cls := vm.ResolveClass("java/lang/Object")
	info, ok := vm.CallJava(mustCall(t, vm, app, ctx+"getPackageManager()Landroid/content/pm/PackageManager;", args()),
		"android/content/pm/PackageManager->getPackageInfo("+jstr+"I)Landroid/content/pm/PackageInfo;", args(dvm.NewBox(vm, "com.example.app"), nil))
	if !ok {
		t.Fatal("no PackageInfo")
	}
	for name, ask := range map[string]func() uint64{
		"object":  call(app, ctx+"getPackageName()"+jstr, ckObject),
		"boolean": call(dvm.NewBox(vm, ""), "java/lang/String->isEmpty()Z", ckBoolean),
		"byte":    call(seven, num+"byteValue()B", ckByte),
		"char":    call(dvm.NewBox(vm, uint16('A')), "java/lang/Character->charValue()C", ckChar),
		"short":   call(seven, num+"shortValue()S", ckShort),
		"int":     call(seven, num+"intValue()I", ckInt),
		"long":    call(seven, num+"longValue()J", ckLong),
		"float":   call(seven, num+"floatValue()F", ckFloat),
		"double":  call(seven, num+"doubleValue()D", ckDouble),
		"static object": func() uint64 {
			r, _ := e.dispatchStaticCall(cls, "android/app/ActivityThread->currentPackageName()"+jstr, args(), ckObject)
			return r
		},
		"static int": func() uint64 {
			r, _ := e.dispatchStaticCall(cls, "java/lang/Integer->parseInt("+jstr+")I", args(dvm.NewBox(vm, "12")), ckInt)
			return r
		},
		"object field": func() uint64 {
			return e.getField(info.(*dvm.Object), "android/content/pm/PackageInfo->versionName:"+jstr, fkObject)
		},
		"int field": func() uint64 {
			return e.getField(info.(*dvm.Object), "android/content/pm/PackageInfo->versionCode:I", fkInt)
		},
		"static int field":    func() uint64 { return e.getStaticField(cls, "android/os/Build$VERSION->SDK_INT:I", fkInt) },
		"static object field": func() uint64 { return e.getStaticField(cls, "android/os/Build->MODEL:"+jstr, fkObject) },
		"constructor":         func() uint64 { return e.newObject(cls, "java/lang/StringBuilder-><init>()V", args()) },
	} {
		for _, final := range []bool{false, true, false} { // and one answer does not settle the next
			z.final = final
			if got := ask(); (got == 0) != final {
				t.Errorf("%s: got %#x with Answered %v", name, got, final)
			}
		}
	}
	// A void method is done or not done.
	for _, final := range []bool{false, true} {
		z.final = final
		sb, _ := vm.NewJava(vm.ResolveClass("java/lang/StringBuilder"), "java/lang/StringBuilder-><init>("+jstr+")V", args(dvm.NewBox(vm, "abc")))
		e.dispatchInstanceCall(sb, "java/lang/StringBuilder->setLength(I)V", dvm.NewVaList(vm, []uint64{1}), ckVoid)
		text := mustCall(t, vm, sb, "java/lang/StringBuilder->toString()"+jstr, args()).Value
		if want := map[bool]string{false: "a", true: "abc"}[final]; text != want {
			t.Errorf("void with Answered %v left %q, want %q", final, text, want)
		}
	}
	// What nobody else knows is not on record as unanswered once the handler settled it.
	const own = "com/example/App->token()" + jstr
	z.final = true
	e.dispatchStaticCall(cls, own, args(), ckObject)
	if u := e.JNIUnanswered(); len(u) != 0 || e.strictErr != nil {
		t.Errorf("listed as unanswered: %v, %v", u, e.strictErr)
	}
	z.final = false
	e.dispatchStaticCall(cls, own, args(), ckObject)
	if n := e.JNIUnanswered()[own]; n != 1 {
		t.Errorf("counted %d times without Answered", n)
	}
}

func mustCall(t *testing.T, vm *dvm.VM, o *dvm.Object, sig string, va *dvm.VaList) *dvm.Object {
	t.Helper()
	r, ok := vm.CallJava(o, sig, va)
	if !ok {
		t.Fatalf("%s is not answered", sig)
	}
	return r.(*dvm.Object)
}

// A handler that calls the guest, which asks something itself: neither answer
// disturbs the other.
func TestAnswersOfNestedCalls(t *testing.T) {
	z := &zeroJni{}
	e := bootApp(t, "app-v2.apk", func(c *Config) { c.JNI = z })
	app, none := e.VM().Application(), dvm.NewVaList(e.VM(), nil)
	const name = "android/content/Context->getPackageName()" + jstr
	inner := func() {
		z.final, z.throw = false, false
		if r, err := e.CallNativeStatic("t/App", "build", "()I"); err != nil || r != uint64(defaultAPI) {
			t.Errorf("inner call = %d, %v; want what the library says", r, err)
		}
	}
	z.final, z.inside = true, inner
	if r, _ := e.dispatchInstanceCall(app, name, none, ckObject); r != 0 {
		t.Error("the inner call made the outer one forget that it was answered")
	}
	z.throw, z.inside = true, inner
	e.dispatchInstanceCall(app, name, none, ckObject)
	if x := e.PendingException(); x == nil || x.Message != "outer" {
		t.Errorf("exception of the outer handler = %v", x)
	}
	e.ClearException()
	// The other way round: the inner one settles its own question only.
	z.final, z.throw = false, false
	z.inside = func() {
		z.final = true
		r, err := e.CallNativeStatic("t/App", "build", "()I")
		z.final = false
		if err != nil || r != 0 {
			t.Errorf("inner call = %d, %v; want its handler's 0", r, err)
		}
	}
	if r, _ := e.dispatchInstanceCall(app, name, none, ckObject); r == 0 {
		t.Error("the inner answer settled the outer question")
	}
	// An exception that the inner call ends in stays inside.
	z.inside = func() {
		z.throw = true
		_, err := e.CallNativeStatic("t/App", "build", "()I")
		z.throw = false
		var x *JavaException
		if !errors.As(err, &x) || x.Message != "outer" {
			t.Errorf("inner exception: %v", err)
		}
	}
	if r, _ := e.dispatchInstanceCall(app, name, none, ckObject); r == 0 || e.PendingException() != nil {
		t.Errorf("outer call after an inner exception = %#x, pending %v", r, e.PendingException())
	}
}
