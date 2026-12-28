package emulator

import (
	"fmt"
	"maps"
	"strings"

	"github.com/sisi0318/gonidbg/dvm"
)

// Who answers a Java call. The Jni handler goes first; if it says null, 0 or
// false, the VM's built-in library (dvm.VM.CallJava) gets its turn; if that has
// nothing to say either, the guest is told null, 0 or false, and the call is noted.

// UnansweredError is what Config.StrictJNI stops a call with.
type UnansweredError struct {
	Signature string // "class->method(args)result" or "class->field:type"
}

func (x *UnansweredError) Error() string {
	return "nothing answers the Java member " + x.Signature
}

// JNIUnanswered lists the Java methods and fields that got null, 0 or false for
// want of an answer, with how many times. A handler that returns such a value on
// purpose is listed too, since it looks the same; one that calls AbstractJni for
// what it does not know, is not mistaken.
func (e *Emulator) JNIUnanswered() map[string]int { return maps.Clone(e.unanswered) }

// answer completes what the handler returned (ret, in register form) with what
// lib knows. kind is one of ckObject...ckVoid, which the field kinds share.
func (e *Emulator) answer(ret uint64, fp bool, sig string, kind int, lib func() (any, bool)) (uint64, bool) {
	deferred := e.vm.TakeDeferred()
	if x := e.vm.TakeThrown(); x != nil {
		e.jni().exc = x
		return 0, fp
	}
	if ret != 0 {
		return ret, fp
	}
	v, ok := lib()
	if x := e.vm.TakeThrown(); x != nil {
		e.jni().exc = x
		return 0, fp
	}
	switch {
	case !ok:
		if deferred || kind != ckVoid {
			e.noAnswer(sig, deferred)
		}
	case v != nil && kind != ckVoid:
		ret = narrowField(e.fieldBits(v, sig, kind), kind)
	}
	return ret, fp
}

func (e *Emulator) noAnswer(sig string, deferred bool) {
	e.unanswered[sig]++
	if e.cfg.StrictJNI && deferred && e.strictErr == nil {
		e.strictErr = &UnansweredError{sig}
		e.stopNote = e.strictErr.Error()
		_ = e.be.Stop()
	}
}

// newObject services NewObject: the handler's object, one of the library's, or an
// empty one.
func (e *Emulator) newObject(cls *dvm.Class, sig string, args *dvm.VaList) uint64 {
	o := e.vm.Jni().NewObjectV(e.vm, cls, sig, args)
	deferred := e.vm.TakeDeferred()
	x := e.vm.TakeThrown()
	if o == nil && x == nil {
		var ok bool
		if o, ok = e.vm.NewJava(cls, sig, args); !ok {
			e.noAnswer(sig, deferred)
			o = &dvm.Object{Class: cls}
		}
		x = e.vm.TakeThrown()
	}
	if x != nil {
		e.jni().exc = x
		return 0
	}
	return e.local(e.vm.Box(o))
}

// apkPath marks a library path inside the APK of Config.DexPath.
const apkPath = "apk:"

// LoadAPKLibrary loads a library from the APK given in Config.DexPath, as
// System.loadLibrary(name) does: "x" is lib/arm64-v8a/libx.so. The libraries it
// needs come from there too.
func (e *Emulator) LoadAPKLibrary(name string) (*Module, error) {
	if !strings.HasSuffix(name, ".so") {
		name = "lib" + name + ".so"
	}
	return e.LoadLibrary(apkPath + "lib/arm64-v8a/" + name)
}

func checkJNIVersion(v uint64) error {
	switch uint32(v) {
	case 0x00010002, 0x00010004, 0x00010006:
		return nil
	}
	return fmt.Errorf("bad JNI version %#x: the library refused to load", uint32(v))
}
