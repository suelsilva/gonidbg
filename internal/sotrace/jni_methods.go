package sotrace

import (
	"strings"

	"github.com/suelsilva/gonidbg/dvm"
)

// Os métodos de dvm.Jni: todos só repassam a pergunta para answer.

func (r *jniRecorder) CallObjectMethodV(vm *dvm.VM, o *dvm.Object, s string, a *dvm.VaList) *dvm.Object {
	return answer(r, s, o, a, r.toObject(s), func(j dvm.Jni) *dvm.Object { return j.CallObjectMethodV(vm, o, s, a) })
}

func (r *jniRecorder) CallStaticObjectMethodV(vm *dvm.VM, c *dvm.Class, s string, a *dvm.VaList) *dvm.Object {
	return answer(r, s, nil, a, r.toObject(s), func(j dvm.Jni) *dvm.Object { return j.CallStaticObjectMethodV(vm, c, s, a) })
}

func (r *jniRecorder) CallBooleanMethodV(vm *dvm.VM, o *dvm.Object, s string, a *dvm.VaList) bool {
	return answer(r, s, o, a, toBool, func(j dvm.Jni) bool { return j.CallBooleanMethodV(vm, o, s, a) })
}

func (r *jniRecorder) CallStaticBooleanMethodV(vm *dvm.VM, c *dvm.Class, s string, a *dvm.VaList) bool {
	return answer(r, s, nil, a, toBool, func(j dvm.Jni) bool { return j.CallStaticBooleanMethodV(vm, c, s, a) })
}

func (r *jniRecorder) CallByteMethodV(vm *dvm.VM, o *dvm.Object, s string, a *dvm.VaList) int8 {
	return answer(r, s, o, a, toInt[int8], func(j dvm.Jni) int8 { return j.CallByteMethodV(vm, o, s, a) })
}

func (r *jniRecorder) CallStaticByteMethodV(vm *dvm.VM, c *dvm.Class, s string, a *dvm.VaList) int8 {
	return answer(r, s, nil, a, toInt[int8], func(j dvm.Jni) int8 { return j.CallStaticByteMethodV(vm, c, s, a) })
}

func (r *jniRecorder) CallCharMethodV(vm *dvm.VM, o *dvm.Object, s string, a *dvm.VaList) uint16 {
	return answer(r, s, o, a, toInt[uint16], func(j dvm.Jni) uint16 { return j.CallCharMethodV(vm, o, s, a) })
}

func (r *jniRecorder) CallStaticCharMethodV(vm *dvm.VM, c *dvm.Class, s string, a *dvm.VaList) uint16 {
	return answer(r, s, nil, a, toInt[uint16], func(j dvm.Jni) uint16 { return j.CallStaticCharMethodV(vm, c, s, a) })
}

func (r *jniRecorder) CallShortMethodV(vm *dvm.VM, o *dvm.Object, s string, a *dvm.VaList) int16 {
	return answer(r, s, o, a, toInt[int16], func(j dvm.Jni) int16 { return j.CallShortMethodV(vm, o, s, a) })
}

func (r *jniRecorder) CallStaticShortMethodV(vm *dvm.VM, c *dvm.Class, s string, a *dvm.VaList) int16 {
	return answer(r, s, nil, a, toInt[int16], func(j dvm.Jni) int16 { return j.CallStaticShortMethodV(vm, c, s, a) })
}

func (r *jniRecorder) CallIntMethodV(vm *dvm.VM, o *dvm.Object, s string, a *dvm.VaList) int32 {
	return answer(r, s, o, a, toInt[int32], func(j dvm.Jni) int32 { return j.CallIntMethodV(vm, o, s, a) })
}

func (r *jniRecorder) CallStaticIntMethodV(vm *dvm.VM, c *dvm.Class, s string, a *dvm.VaList) int32 {
	return answer(r, s, nil, a, toInt[int32], func(j dvm.Jni) int32 { return j.CallStaticIntMethodV(vm, c, s, a) })
}

func (r *jniRecorder) CallLongMethodV(vm *dvm.VM, o *dvm.Object, s string, a *dvm.VaList) int64 {
	return answer(r, s, o, a, toInt[int64], func(j dvm.Jni) int64 { return j.CallLongMethodV(vm, o, s, a) })
}

func (r *jniRecorder) CallStaticLongMethodV(vm *dvm.VM, c *dvm.Class, s string, a *dvm.VaList) int64 {
	return answer(r, s, nil, a, toInt[int64], func(j dvm.Jni) int64 { return j.CallStaticLongMethodV(vm, c, s, a) })
}

func (r *jniRecorder) CallFloatMethodV(vm *dvm.VM, o *dvm.Object, s string, a *dvm.VaList) float32 {
	return answer(r, s, o, a, toFloat[float32], func(j dvm.Jni) float32 { return j.CallFloatMethodV(vm, o, s, a) })
}

func (r *jniRecorder) CallStaticFloatMethodV(vm *dvm.VM, c *dvm.Class, s string, a *dvm.VaList) float32 {
	return answer(r, s, nil, a, toFloat[float32], func(j dvm.Jni) float32 { return j.CallStaticFloatMethodV(vm, c, s, a) })
}

func (r *jniRecorder) CallDoubleMethodV(vm *dvm.VM, o *dvm.Object, s string, a *dvm.VaList) float64 {
	return answer(r, s, o, a, toFloat[float64], func(j dvm.Jni) float64 { return j.CallDoubleMethodV(vm, o, s, a) })
}

func (r *jniRecorder) CallStaticDoubleMethodV(vm *dvm.VM, c *dvm.Class, s string, a *dvm.VaList) float64 {
	return answer(r, s, nil, a, toFloat[float64], func(j dvm.Jni) float64 { return j.CallStaticDoubleMethodV(vm, c, s, a) })
}

func (r *jniRecorder) GetObjectField(vm *dvm.VM, o *dvm.Object, s string) *dvm.Object {
	return answer(r, s, o, nil, r.toObject(s), func(j dvm.Jni) *dvm.Object { return j.GetObjectField(vm, o, s) })
}

func (r *jniRecorder) GetStaticObjectField(vm *dvm.VM, c *dvm.Class, s string) *dvm.Object {
	return answer(r, s, nil, nil, r.toObject(s), func(j dvm.Jni) *dvm.Object { return j.GetStaticObjectField(vm, c, s) })
}

func (r *jniRecorder) SetObjectField(vm *dvm.VM, o *dvm.Object, s string, v *dvm.Object) {
	r.t.wroteField(o, s)
	r.wrote(s, describe(v), func(j dvm.Jni) { j.SetObjectField(vm, o, s, v) })
}

func (r *jniRecorder) SetStaticObjectField(vm *dvm.VM, c *dvm.Class, s string, v *dvm.Object) {
	r.wrote(s, describe(v), func(j dvm.Jni) { j.SetStaticObjectField(vm, c, s, v) })
}

func (r *jniRecorder) GetBooleanField(vm *dvm.VM, o *dvm.Object, s string) bool {
	return answer(r, s, o, nil, toBool, func(j dvm.Jni) bool { return j.GetBooleanField(vm, o, s) })
}

func (r *jniRecorder) GetStaticBooleanField(vm *dvm.VM, c *dvm.Class, s string) bool {
	return answer(r, s, nil, nil, toBool, func(j dvm.Jni) bool { return j.GetStaticBooleanField(vm, c, s) })
}

func (r *jniRecorder) SetBooleanField(vm *dvm.VM, o *dvm.Object, s string, v bool) {
	r.t.wroteField(o, s)
	r.wrote(s, describe(v), func(j dvm.Jni) { j.SetBooleanField(vm, o, s, v) })
}

func (r *jniRecorder) SetStaticBooleanField(vm *dvm.VM, c *dvm.Class, s string, v bool) {
	r.wrote(s, describe(v), func(j dvm.Jni) { j.SetStaticBooleanField(vm, c, s, v) })
}

func (r *jniRecorder) GetIntField(vm *dvm.VM, o *dvm.Object, s string) int32 {
	return answer(r, s, o, nil, toInt[int32], func(j dvm.Jni) int32 { return j.GetIntField(vm, o, s) })
}

func (r *jniRecorder) GetStaticIntField(vm *dvm.VM, c *dvm.Class, s string) int32 {
	return answer(r, s, nil, nil, toInt[int32], func(j dvm.Jni) int32 { return j.GetStaticIntField(vm, c, s) })
}

func (r *jniRecorder) SetIntField(vm *dvm.VM, o *dvm.Object, s string, v int32) {
	r.t.wroteField(o, s)
	r.wrote(s, javaNumber(s[strings.LastIndexByte(s, ':')+1], uint64(v)), func(j dvm.Jni) { j.SetIntField(vm, o, s, v) })
}

func (r *jniRecorder) SetStaticIntField(vm *dvm.VM, c *dvm.Class, s string, v int32) {
	r.wrote(s, javaNumber(s[strings.LastIndexByte(s, ':')+1], uint64(v)), func(j dvm.Jni) { j.SetStaticIntField(vm, c, s, v) })
}

func (r *jniRecorder) GetLongField(vm *dvm.VM, o *dvm.Object, s string) int64 {
	return answer(r, s, o, nil, toInt[int64], func(j dvm.Jni) int64 { return j.GetLongField(vm, o, s) })
}

func (r *jniRecorder) GetStaticLongField(vm *dvm.VM, c *dvm.Class, s string) int64 {
	return answer(r, s, nil, nil, toInt[int64], func(j dvm.Jni) int64 { return j.GetStaticLongField(vm, c, s) })
}

func (r *jniRecorder) SetLongField(vm *dvm.VM, o *dvm.Object, s string, v int64) {
	r.t.wroteField(o, s)
	r.wrote(s, describe(v), func(j dvm.Jni) { j.SetLongField(vm, o, s, v) })
}

func (r *jniRecorder) SetStaticLongField(vm *dvm.VM, c *dvm.Class, s string, v int64) {
	r.wrote(s, describe(v), func(j dvm.Jni) { j.SetStaticLongField(vm, c, s, v) })
}

func (r *jniRecorder) GetFloatField(vm *dvm.VM, o *dvm.Object, s string) float32 {
	return answer(r, s, o, nil, toFloat[float32], func(j dvm.Jni) float32 { return j.GetFloatField(vm, o, s) })
}

func (r *jniRecorder) GetStaticFloatField(vm *dvm.VM, c *dvm.Class, s string) float32 {
	return answer(r, s, nil, nil, toFloat[float32], func(j dvm.Jni) float32 { return j.GetStaticFloatField(vm, c, s) })
}

func (r *jniRecorder) SetFloatField(vm *dvm.VM, o *dvm.Object, s string, v float32) {
	r.t.wroteField(o, s)
	r.wrote(s, describe(v), func(j dvm.Jni) { j.SetFloatField(vm, o, s, v) })
}

func (r *jniRecorder) GetDoubleField(vm *dvm.VM, o *dvm.Object, s string) float64 {
	return answer(r, s, o, nil, toFloat[float64], func(j dvm.Jni) float64 { return j.GetDoubleField(vm, o, s) })
}

func (r *jniRecorder) GetStaticDoubleField(vm *dvm.VM, c *dvm.Class, s string) float64 {
	return answer(r, s, nil, nil, toFloat[float64], func(j dvm.Jni) float64 { return j.GetStaticDoubleField(vm, c, s) })
}

func (r *jniRecorder) SetDoubleField(vm *dvm.VM, o *dvm.Object, s string, v float64) {
	r.t.wroteField(o, s)
	r.wrote(s, describe(v), func(j dvm.Jni) { j.SetDoubleField(vm, o, s, v) })
}

func (r *jniRecorder) CallVoidMethodV(vm *dvm.VM, o *dvm.Object, s string, a *dvm.VaList) {
	r.void(s, a, func(j dvm.Jni) { j.CallVoidMethodV(vm, o, s, a) })
}

func (r *jniRecorder) CallStaticVoidMethodV(vm *dvm.VM, c *dvm.Class, s string, a *dvm.VaList) {
	r.void(s, a, func(j dvm.Jni) { j.CallStaticVoidMethodV(vm, c, s, a) })
}

// NewObjectV deixa para o gonidbg o que o código não cria: ele conhece as classes comuns do Java e, das outras, faz um
// objeto vazio.
func (r *jniRecorder) NewObjectV(vm *dvm.VM, c *dvm.Class, s string, a *dvm.VaList) *dvm.Object {
	args, _ := describeArgs(s, a)
	var o *dvm.Object
	if r.inner() != nil {
		o = r.inner().NewObjectV(vm, c, s, a)
	}
	r.t.jniSeen = true
	if o == nil {
		r.t.asked = r.t.ask(s, args, StatusOK, "<"+c.Name+">")
		return nil
	}
	r.t.log.result(r.t.log.add(KindJava, s, args, r.t.lastCaller, StatusOK), describe(o))
	return o
}

func (r *jniRecorder) void(sig string, a *dvm.VaList, inner func(dvm.Jni)) {
	r.t.jniSeen = true
	args, _ := describeArgs(sig, a)
	r.t.log.add(KindJava, sig, args, r.t.lastCaller, StatusOK)
	if r.inner() != nil {
		inner(r.inner())
	}
}

func (r *jniRecorder) wrote(sig, value string, inner func(dvm.Jni)) {
	r.t.jniSeen = true
	r.t.log.add(KindJava, "escreveu "+sig, value, r.t.lastCaller, StatusOK)
	if r.inner() != nil {
		inner(r.inner())
	}
}
