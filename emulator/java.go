package emulator

import (
	"fmt"
	"maps"
	"strings"

	"github.com/suelsilva/gonidbg/dvm"
)

// Who answers a Java call. The Jni handler goes first. If it says null, 0 or
// false, and not that this is the answer (dvm.VM.Answered), the VM's built-in
// library (dvm.VM.CallJava) gets its turn. If that has nothing to say either, the
// guest is told null, 0 or false, and the call is noted.

// UnansweredError is what Config.StrictJNI stops a call with.
type UnansweredError struct {
	Signature string // "class->method(args)result" or "class->field:type"
}

func (x *UnansweredError) Error() string {
	return "nothing answers the Java member " + x.Signature
}

// JNIUnanswered lists the Java methods and fields that got null, 0 or false for
// want of an answer, with how many times. That includes what a handler returned
// such a value for on purpose, unless it called dvm.VM.Answered.
func (e *Emulator) JNIUnanswered() map[string]int { return maps.Clone(e.unanswered) }

// answer services a Java call or field read: handler returns what the Jni handler
// says, in register form, and lib what the library knows. kind is one of
// ckObject...ckVoid, which the field kinds share.
func (e *Emulator) answer(sig string, kind int, handler func() (uint64, bool), lib func() (any, bool)) (ret uint64, fp bool) {
	said := e.vm.Ask(func() { ret, fp = handler() })
	if said.Thrown != nil {
		e.jni().exc = said.Thrown
		return 0, fp
	}
	if ret != 0 || said.Answered {
		return ret, fp
	}
	var v any
	var ok bool
	if x := e.vm.Ask(func() { v, ok = lib() }).Thrown; x != nil {
		e.jni().exc = x
		return 0, fp
	}
	switch {
	case !ok:
		if said.Deferred || kind != ckVoid {
			e.noAnswer(sig, said.Deferred)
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
	var o *dvm.Object
	said := e.vm.Ask(func() { o = e.vm.Jni().NewObjectV(e.vm, cls, sig, args) })
	x := said.Thrown
	if o == nil && x == nil && !said.Answered {
		known := false
		x = e.vm.Ask(func() { o, known = e.vm.NewJava(cls, sig, args) }).Thrown
		if !known {
			e.noAnswer(sig, said.Deferred)
			o = &dvm.Object{Class: cls}
		}
	}
	if x != nil {
		e.jni().exc = x
		return 0
	}
	return e.local(e.vm.Box(o)) // null for nil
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
	return e.LoadLibrary(apkPath + "lib/" + e.abi.name + "/" + name)
}

func checkJNIVersion(v uint64) error {
	switch uint32(v) {
	case 0x00010002, 0x00010004, 0x00010006:
		return nil
	}
	return fmt.Errorf("bad JNI version %#x: the library refused to load", uint32(v))
}
