package emulator

import (
	"errors"
	"image"
	"image/color"
	"os"
	"strings"
	"testing"

	"github.com/sisi0318/gonidbg/dvm"
)

const jstr = "Ljava/lang/String;"

func bootApp(t *testing.T, apk string, mod func(*Config)) *Emulator {
	t.Helper()
	e := bootWith(t, "interp", func(c *Config) {
		c.SOPath, c.DexPath = "", "testdata/"+apk
		if mod != nil {
			mod(c)
		}
	})
	if _, err := e.LoadAPKLibrary("app"); err != nil {
		t.Fatal(err)
	}
	return e
}

func callApp(t *testing.T, e *Emulator, name, sig string, args ...JavaArg) string {
	t.Helper()
	r, err := e.CallNativeStatic("t/App", name, sig, args...)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	o := e.NativeObject(r)
	if o == nil {
		return "<null>"
	}
	return o.Value.(string)
}

// Everything about the app comes from the APK, whichever way it was signed, with
// no handler at all.
func TestAPK(t *testing.T) {
	sum, err := os.ReadFile("testdata/app-cert.sha256")
	if err != nil {
		t.Fatal(err)
	}
	want := "com.example.app|1.2.3-beta|321|1234|" + strings.TrimSpace(string(sum))
	for _, apk := range []string{"app-v1.apk", "app-v2.apk", "app-v3.apk"} {
		e := bootApp(t, apk, func(c *Config) { c.StrictJNI = true })
		if a := e.VM().App(); a.Err != nil || a.MinSDK != 21 || a.TargetSDK != 34 || !a.Debuggable {
			t.Errorf("%s: %+v", apk, a)
		}
		if got := callApp(t, e, "describe", "(Landroid/content/Context;)"+jstr, ArgObject(e.VM().Application())); got != want {
			t.Errorf("%s: %s, want %s", apk, got, want)
		}
		if u := e.JNIUnanswered(); len(u) > 0 {
			t.Errorf("%s: unanswered: %v", apk, u)
		}
	}
}

func TestBuiltInJavaLibrary(t *testing.T) {
	e := bootApp(t, "app-v2.apk", nil)
	snap, err := e.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		params := dvm.NewStringMap(e.VM(), "uid", "7", "app", "x", "ts", "é")
		if got := callApp(t, e, "sign", "(Ljava/util/Map;J)"+jstr, ArgObject(params), ArgLong(1700000000123)); got != "app=x&ts=é&uid=7&1700000000123" {
			t.Errorf("sign = %q", got)
		}
		if err := e.Restore(snap); err != nil {
			t.Fatal(err)
		}
	}
	mgr := ArgObject(e.VM().AssetManager())
	const sig = "(Landroid/content/res/AssetManager;" + jstr + ")" + jstr
	if got := callApp(t, e, "asset", sig, mgr, ArgString("hello.txt")); got != "11:hel:hello asset:a,b," {
		t.Errorf("asset = %q", got)
	}
	if got := callApp(t, e, "asset", sig, mgr, ArgString("missing")); got != "<null>" {
		t.Errorf("missing asset = %q", got)
	}
	img := image.NewRGBA(image.Rect(0, 0, 3, 2))
	img.Set(2, 1, color.RGBA{10, 20, 30, 255})
	bmp := dvm.NewBitmap(e.VM(), img)
	if r, err := e.CallNativeStatic("t/App", "invert", "(Landroid/graphics/Bitmap;)I", ArgObject(bmp)); err != nil || r != 302 {
		t.Fatalf("invert = %d, %v", int32(r), err)
	}
	if got := bmp.Value.(*dvm.Bitmap).Image().RGBAAt(2, 1); got != (color.RGBA{245, 235, 225, 255}) {
		t.Errorf("pixel = %v", got)
	}
	for fn, want := range map[string]uint64{"build": 23, "opens": 1} {
		if r, err := e.CallNativeStatic("t/App", fn, "()I"); err != nil || r != want {
			t.Errorf("%s = %d, %v; want %d", fn, r, err, want)
		}
	}
}

const secureGet = "android/provider/Settings$Secure->getString(Landroid/content/ContentResolver;" + jstr + ")" + jstr

type appJni struct {
	dvm.AbstractJni
	throw bool
}

func (j appJni) CallStaticObjectMethodV(vm *dvm.VM, cls *dvm.Class, sig string, va *dvm.VaList) *dvm.Object {
	if sig == secureGet {
		if j.throw {
			vm.Throw("java/lang/SecurityException", "no")
			return nil
		}
		return dvm.NewBox(vm, "0123")
	}
	return j.AbstractJni.CallStaticObjectMethodV(vm, cls, sig, va)
}

func (j appJni) CallObjectMethodV(vm *dvm.VM, obj *dvm.Object, sig string, va *dvm.VaList) *dvm.Object {
	if strings.HasSuffix(sig, "->getPackageName()"+jstr) {
		return dvm.NewBox(vm, "from.handler")
	}
	return nil // without saying that it has no answer
}

func TestWhoAnswersJava(t *testing.T) {
	const sig = "(Landroid/content/Context;)I"
	run := func(e *Emulator) (uint64, error) {
		return e.CallNativeStatic("t/App", "unknown", sig, ArgObject(e.VM().Application()))
	}
	// Nobody: null, on record; or an error naming it.
	e := bootApp(t, "app-v2.apk", nil)
	if r, err := run(e); err != nil || r != 2 || e.JNIUnanswered()[secureGet] != 1 || len(e.JNIUnanswered()) != 1 {
		t.Errorf("unanswered call: %d, %v, %v", r, err, e.JNIUnanswered())
	}
	e = bootApp(t, "app-v2.apk", func(c *Config) { c.StrictJNI = true })
	var u *UnansweredError
	if _, err := run(e); !errors.As(err, &u) || u.Signature != secureGet {
		t.Errorf("strict: %v", err)
	}
	if r, err := e.CallNativeStatic("t/App", "build", "()I"); err != nil || r != 23 {
		t.Errorf("after the strict error: %d, %v", r, err)
	}
	// The handler, which also goes before the library.
	e = bootApp(t, "app-v2.apk", func(c *Config) { c.StrictJNI, c.JNI = true, appJni{} })
	if r, err := run(e); err != nil || r != 1 {
		t.Errorf("handler: %d, %v", r, err)
	}
	if got := callApp(t, e, "sign", "(Ljava/util/Map;J)"+jstr, ArgObject(dvm.NewStringMap(e.VM(), "a", "b")), ArgLong(1)); got != "a=b&1" {
		t.Errorf("the library does not answer behind a handler that returns nil: %q", got)
	}
	name, _ := e.dispatchInstanceCall(e.VM().Application(), "android/content/Context->getPackageName()"+jstr, dvm.NewVaList(e.VM(), nil), ckObject)
	if o := e.NativeObject(name); o == nil || o.Value != "from.handler" {
		t.Errorf("the library answered before the handler: %v", o)
	}
	e = bootApp(t, "app-v2.apk", func(c *Config) { c.JNI = appJni{throw: true} })
	var x *JavaException
	if _, err := run(e); !errors.As(err, &x) || x.Class != "java/lang/SecurityException" || x.Message != "no" {
		t.Errorf("an exception from the handler: %v", err)
	}
}

func TestJNIOnLoadVersion(t *testing.T) {
	for v, ok := range map[uint64]bool{0x10006: true, 0x10004: true, 0xffffffff: false, 0: false, 0x10008: false} {
		if err := checkJNIVersion(v); (err == nil) != ok {
			t.Errorf("version %#x: %v", v, err)
		}
	}
}
