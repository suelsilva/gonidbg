package emulator

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/suelsilva/gonidbg/dvm"
)

var jniLibs = []string{"testdata/jni.so", "testdata/jni-arm32.so"}

// typesJni is the Java side of testdata/jni.so. It writes down what it is given.
type typesJni struct {
	dvm.AbstractJni
	e     *Emulator
	str   *dvm.Object
	calls []string
}

// note adds a call, with the arguments as the types in the signature have them.
func (j *typesJni) note(sig string, a *dvm.VaList) {
	member := sig[strings.Index(sig, "->")+2:]
	kinds, _ := jniParamKinds(member[strings.IndexByte(member, '('):])
	var b strings.Builder
	b.WriteString(member[:strings.IndexByte(member, '(')])
	for i, k := range kinds {
		var v any
		switch k {
		case 'Z':
			v = a.GetBooleanArg(i)
		case 'J':
			v = a.GetLongArg(i)
		case 'F':
			v = a.GetFloatArg(i)
		case 'D':
			v = a.GetDoubleArg(i)
		case 'L':
			v = a.GetStringArg(i)
		default: // the small types come as an int
			v = a.GetIntArg(i)
		}
		fmt.Fprint(&b, " ", v)
	}
	j.calls = append(j.calls, b.String())
}

func (j *typesJni) CallBooleanMethodV(_ *dvm.VM, _ *dvm.Object, s string, a *dvm.VaList) bool {
	j.note(s, a)
	return true
}
func (j *typesJni) CallByteMethodV(_ *dvm.VM, _ *dvm.Object, s string, a *dvm.VaList) int8 {
	j.note(s, a)
	return -2
}
func (j *typesJni) CallCharMethodV(_ *dvm.VM, _ *dvm.Object, s string, a *dvm.VaList) uint16 {
	j.note(s, a)
	return 0xfedc
}
func (j *typesJni) CallShortMethodV(_ *dvm.VM, _ *dvm.Object, s string, a *dvm.VaList) int16 {
	j.note(s, a)
	return -300
}
func (j *typesJni) CallIntMethodV(_ *dvm.VM, _ *dvm.Object, s string, a *dvm.VaList) int32 {
	j.note(s, a)
	return -70000
}
func (j *typesJni) CallLongMethodV(_ *dvm.VM, _ *dvm.Object, s string, a *dvm.VaList) int64 {
	j.note(s, a)
	return -1 << 40
}
func (j *typesJni) CallFloatMethodV(_ *dvm.VM, _ *dvm.Object, s string, a *dvm.VaList) float32 {
	j.note(s, a)
	return 1.5
}
func (j *typesJni) CallDoubleMethodV(_ *dvm.VM, _ *dvm.Object, s string, a *dvm.VaList) float64 {
	j.note(s, a)
	return -1e300
}
func (j *typesJni) CallVoidMethodV(_ *dvm.VM, _ *dvm.Object, s string, a *dvm.VaList) { j.note(s, a) }
func (j *typesJni) CallObjectMethodV(_ *dvm.VM, _ *dvm.Object, s string, a *dvm.VaList) *dvm.Object {
	j.note(s, a)
	return j.str
}

func (j *typesJni) CallStaticBooleanMethodV(vm *dvm.VM, _ *dvm.Class, s string, a *dvm.VaList) bool {
	return j.CallBooleanMethodV(vm, nil, s, a)
}
func (j *typesJni) CallStaticByteMethodV(vm *dvm.VM, _ *dvm.Class, s string, a *dvm.VaList) int8 {
	return j.CallByteMethodV(vm, nil, s, a)
}
func (j *typesJni) CallStaticCharMethodV(vm *dvm.VM, _ *dvm.Class, s string, a *dvm.VaList) uint16 {
	return j.CallCharMethodV(vm, nil, s, a)
}
func (j *typesJni) CallStaticShortMethodV(vm *dvm.VM, _ *dvm.Class, s string, a *dvm.VaList) int16 {
	return j.CallShortMethodV(vm, nil, s, a)
}
func (j *typesJni) CallStaticIntMethodV(vm *dvm.VM, _ *dvm.Class, s string, a *dvm.VaList) int32 {
	switch {
	case strings.Contains(s, "->wide("):
		return int32(a.GetLongArg(0) >> 33)
	case strings.Contains(s, "->after("):
		return a.GetIntArg(0)*1000 + int32(a.GetLongArg(1)>>33)*100
	case strings.HasSuffix(s, "->odd?"):
		return a.GetIntArg(0)*1000 + a.GetIntArg(6)
	case strings.Contains(s, "->none("):
		return 10000
	}
	return j.CallIntMethodV(vm, nil, s, a)
}
func (j *typesJni) CallStaticLongMethodV(vm *dvm.VM, _ *dvm.Class, s string, a *dvm.VaList) int64 {
	if strings.Contains(s, "->again(") {
		r, err := j.e.CallNativeStatic("t/Types", "inner", "(J)J", ArgLong(a.GetLongArg(0)))
		if err != nil {
			return 0
		}
		return int64(r)
	}
	return j.CallLongMethodV(vm, nil, s, a)
}
func (j *typesJni) CallStaticFloatMethodV(vm *dvm.VM, _ *dvm.Class, s string, a *dvm.VaList) float32 {
	return j.CallFloatMethodV(vm, nil, s, a)
}
func (j *typesJni) CallStaticDoubleMethodV(vm *dvm.VM, _ *dvm.Class, s string, a *dvm.VaList) float64 {
	return j.CallDoubleMethodV(vm, nil, s, a)
}
func (j *typesJni) CallStaticVoidMethodV(_ *dvm.VM, _ *dvm.Class, s string, a *dvm.VaList) {
	j.note(s, a)
}
func (j *typesJni) CallStaticObjectMethodV(vm *dvm.VM, _ *dvm.Class, s string, a *dvm.VaList) *dvm.Object {
	return j.CallObjectMethodV(vm, nil, s, a)
}
func (j *typesJni) NewObjectV(_ *dvm.VM, c *dvm.Class, s string, a *dvm.VaList) *dvm.Object {
	j.note(s, a)
	return &dvm.Object{Class: c}
}

// The fields have a value before native code sets another.
func (j *typesJni) GetObjectField(*dvm.VM, *dvm.Object, string) *dvm.Object      { return j.str }
func (j *typesJni) GetBooleanField(*dvm.VM, *dvm.Object, string) bool            { return true }
func (j *typesJni) GetIntField(*dvm.VM, *dvm.Object, string) int32               { return 1 }
func (j *typesJni) GetLongField(*dvm.VM, *dvm.Object, string) int64              { return 1 << 32 }
func (j *typesJni) GetFloatField(*dvm.VM, *dvm.Object, string) float32           { return 1 }
func (j *typesJni) GetDoubleField(*dvm.VM, *dvm.Object, string) float64          { return 1 }
func (j *typesJni) GetStaticObjectField(*dvm.VM, *dvm.Class, string) *dvm.Object { return j.str }
func (j *typesJni) GetStaticBooleanField(*dvm.VM, *dvm.Class, string) bool       { return true }
func (j *typesJni) GetStaticIntField(*dvm.VM, *dvm.Class, string) int32          { return 1 }
func (j *typesJni) GetStaticLongField(*dvm.VM, *dvm.Class, string) int64         { return 1 << 32 }
func (j *typesJni) GetStaticFloatField(*dvm.VM, *dvm.Class, string) float32      { return 1 }
func (j *typesJni) GetStaticDoubleField(*dvm.VM, *dvm.Class, string) float64     { return 1 }

// Every type, both ways, in 64 and in 32 bits.
func TestJNITypes(t *testing.T) {
	// The trace shows a floating-point result as a number, and where it went.
	for i, want := range [][2]string{{" 1.5 (S0)\n", " -1e+300 (D0)\n"}, {" 1.5 (R0)\n", " -1e+300 (R0:R1)\n"}} {
		var trace strings.Builder
		j := &typesJni{}
		e := bootWith(t, "interp", func(c *Config) { c.SOPath, c.JNI, c.JNITrace = jniLibs[i], j, &trace })
		j.e, j.str = e, &dvm.Object{Class: e.vm.ResolveClass("java/lang/String"), Value: "answer"}
		o := ArgObject(&dvm.Object{Class: e.vm.ResolveClass("t/Types")})
		if _, err := e.CallNativeStatic("t/Types", "calls", "(Lt/Types;Ljava/lang/String;)I", o, ArgString("héllo")); err != nil {
			t.Fatal(err)
		}
		for _, w := range want {
			if n := strings.Count(trace.String(), w); n != 9 {
				t.Errorf("%s: %q is %d times in the trace, want 9", jniLibs[i], w, n)
			}
		}
	}
	for i, abi := range []*abi{arm64ABI, arm32ABI} {
		t.Run(abi.name, func(t *testing.T) { testJNITypes(t, jniLibs[i]) })
	}
}

// Positions of 32 and of 64 bits in a file of the APK.
func TestAssetPositions(t *testing.T) {
	for _, lib := range jniLibs {
		e := bootWith(t, "interp", func(c *Config) { c.SOPath, c.DexPath = lib, "testdata/app-v2.apk" })
		r, err := e.CallNativeStatic("t/Types", "assets", "(Landroid/content/res/AssetManager;)I", ArgObject(e.vm.AssetManager()))
		if err != nil || int32(r) != 1 {
			t.Errorf("%s: check %d, %v", lib, -int32(r), err)
		}
	}
}

const (
	typesSig  = "(ZBCSIJFDLjava/lang/String;JIDFJ)"
	typesArgs = " true -5 65534 -300 -70000 -1250999896491 1.5 -2.25 héllo 4611686018427387904 7 1e+300 -0.5 -1"
)

func testJNITypes(t *testing.T, lib string) {
	j := &typesJni{}
	e := bootWith(t, "interp", func(c *Config) { c.SOPath, c.JNI = lib, j })
	j.e, j.str = e, &dvm.Object{Class: e.vm.ResolveClass("java/lang/String"), Value: "answer"}
	cls := e.vm.ResolveClass("t/Types")
	obj, str := ArgObject(&dvm.Object{Class: cls}), ArgString("héllo")
	call := func(name, sig string, args ...JavaArg) uint64 {
		t.Helper()
		r, err := e.CallNativeStatic("t/Types", name, sig, args...)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return r
	}
	const o, s = "Lt/Types;", "Ljava/lang/String;"

	snap, err := e.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second time after Restore
		j.calls = nil
		if r := int32(call("calls", "("+o+s+")I", obj, str)); r != 1 {
			t.Errorf("calls: check %d", -r)
		}
		want := map[string]int{"<init>" + typesArgs: 3}
		for _, k := range []string{"Boolean", "Byte", "Char", "Short", "Int", "Long", "Float", "Double", "Object", "Void"} {
			want["i"+k+typesArgs], want["s"+k+typesArgs] = 6, 3
		}
		for _, c := range j.calls {
			want[c]--
		}
		for c, n := range want {
			if n != 0 {
				t.Errorf("%d calls missing of %s", n, c)
			}
		}
		for name, w := range map[string]struct {
			sig  string
			args []JavaArg
			want int32
		}{
			"first":      {"()I", nil, 1 + 1200 + 10000 + 3 + 4500},
			"fields":     {"(" + o + s + ")I", []JavaArg{obj, str}, 1},
			"arrays":     {"()I", nil, 1},
			"strings":    {"(" + s + ")I", []JavaArg{str}, 1},
			"references": {"(" + o + ")I", []JavaArg{obj}, 1},
			"thread":     {"()I", nil, 6},
			"nested":     {"(J)I", []JavaArg{ArgLong(5 << 40)}, 1},
			"other":      {"()I", nil, 77},
			"odd":        {"()I", nil, 1007 + 10080},
		} {
			if r := int32(call(name, w.sig, w.args...)); r != w.want {
				t.Errorf("%s = %d, want %d", name, r, w.want)
			}
		}
		if err := e.Restore(snap); err != nil {
			t.Fatal(err)
		}
	}

	r := call("all", typesSig+"J", ArgBool(true), ArgInt(-5), ArgInt(0xfffe), ArgInt(-300), ArgInt(-70000), ArgLong(-0x123456789ab), ArgFloat(1.5), ArgDouble(-2.25),
		str, ArgLong(1<<62), ArgInt(7), ArgDouble(1e300), ArgFloat(-0.5), ArgLong(-1))
	if r != 0x1122334455667788 {
		t.Errorf("all = %#x", r)
	}
	if r := int64(call("wideFirst", "(JIJ)J", ArgLong(1<<40), ArgInt(3), ArgLong(1<<50))); r != -1<<50 {
		t.Errorf("wideFirst = %#x", r)
	}
	if r := int64(call("wideSecond", "(IJ)J", ArgInt(3), ArgLong(1<<50))); r != -1<<50 {
		t.Errorf("wideSecond = %#x", r)
	}
	if r := int64(call("registered", "(IJ)J", ArgInt(3), ArgLong(1))); r != -2 {
		t.Errorf("registered = %d", r)
	}
	if r := math.Float32frombits(uint32(call("retFloat", "(F)F", ArgFloat(-0.75)))); r != -1.5 {
		t.Errorf("retFloat = %v", r)
	}
	if r := math.Float64frombits(call("retDouble", "(ID)D", ArgInt(1), ArgDouble(1e200))); r != 2e200 {
		t.Errorf("retDouble = %v", r)
	}
	for name, want := range map[string]int32{"retBoolean()Z": 1, "retByte()B": -3, "retChar()C": 0xfff0, "retShort()S": -4} {
		n := strings.IndexByte(name, '(')
		if r := int32(call(name[:n], name[n:])); r != want {
			t.Errorf("%s = %d, want %d", name, r, want)
		}
	}
	this := e.vm.Box(&dvm.Object{Class: cls})
	if r, err := e.CallNativeInstance(this, "t/Types", "retThis", "()Ljava/lang/Object;"); err != nil || e.NativeObject(r) != e.vm.Deref(this) {
		t.Errorf("retThis = %#x, %v", r, err)
	}
}
