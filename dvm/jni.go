package dvm

// AbstractJni is the default JNI handler: AcceptMethod returns true and every
// Java call returns null/0/false. Embed it in your own handler and override
// only the methods your native library actually invokes — matching unidbg's
// AbstractJni pattern.
//
// Reaching these methods, by not overriding one or by calling it from the default
// case of an override, says that the handler has no answer. The Java library then
// gives one if it can (CallJava); otherwise the call is counted as unanswered.
// Returning null, 0 or false gives the library its turn as well, unless the
// handler calls VM.Answered.
type AbstractJni struct{}

func (AbstractJni) AcceptMethod(*VM, *Class, string, bool) bool { return true }

func (AbstractJni) CallObjectMethodV(vm *VM, _ *Object, _ string, _ *VaList) *Object {
	vm.deferTo()
	return nil
}
func (AbstractJni) CallBooleanMethodV(vm *VM, _ *Object, _ string, _ *VaList) bool {
	vm.deferTo()
	return false
}
func (AbstractJni) CallByteMethodV(vm *VM, _ *Object, _ string, _ *VaList) int8 {
	vm.deferTo()
	return 0
}
func (AbstractJni) CallCharMethodV(vm *VM, _ *Object, _ string, _ *VaList) uint16 {
	vm.deferTo()
	return 0
}
func (AbstractJni) CallShortMethodV(vm *VM, _ *Object, _ string, _ *VaList) int16 {
	vm.deferTo()
	return 0
}
func (AbstractJni) CallIntMethodV(vm *VM, _ *Object, _ string, _ *VaList) int32 {
	vm.deferTo()
	return 0
}
func (AbstractJni) CallLongMethodV(vm *VM, _ *Object, _ string, _ *VaList) int64 {
	vm.deferTo()
	return 0
}
func (AbstractJni) CallFloatMethodV(vm *VM, _ *Object, _ string, _ *VaList) float32 {
	vm.deferTo()
	return 0
}
func (AbstractJni) CallDoubleMethodV(vm *VM, _ *Object, _ string, _ *VaList) float64 {
	vm.deferTo()
	return 0
}
func (AbstractJni) CallVoidMethodV(vm *VM, _ *Object, _ string, _ *VaList) {
	vm.deferTo()
}

func (AbstractJni) CallStaticObjectMethodV(vm *VM, _ *Class, _ string, _ *VaList) *Object {
	vm.deferTo()
	return nil
}
func (AbstractJni) CallStaticBooleanMethodV(vm *VM, _ *Class, _ string, _ *VaList) bool {
	vm.deferTo()
	return false
}
func (AbstractJni) CallStaticByteMethodV(vm *VM, _ *Class, _ string, _ *VaList) int8 {
	vm.deferTo()
	return 0
}
func (AbstractJni) CallStaticCharMethodV(vm *VM, _ *Class, _ string, _ *VaList) uint16 {
	vm.deferTo()
	return 0
}
func (AbstractJni) CallStaticShortMethodV(vm *VM, _ *Class, _ string, _ *VaList) int16 {
	vm.deferTo()
	return 0
}
func (AbstractJni) CallStaticIntMethodV(vm *VM, _ *Class, _ string, _ *VaList) int32 {
	vm.deferTo()
	return 0
}
func (AbstractJni) CallStaticLongMethodV(vm *VM, _ *Class, _ string, _ *VaList) int64 {
	vm.deferTo()
	return 0
}
func (AbstractJni) CallStaticFloatMethodV(vm *VM, _ *Class, _ string, _ *VaList) float32 {
	vm.deferTo()
	return 0
}
func (AbstractJni) CallStaticDoubleMethodV(vm *VM, _ *Class, _ string, _ *VaList) float64 {
	vm.deferTo()
	return 0
}
func (AbstractJni) CallStaticVoidMethodV(vm *VM, _ *Class, _ string, _ *VaList) {
	vm.deferTo()
}

func (AbstractJni) GetObjectField(vm *VM, _ *Object, _ string) *Object {
	vm.deferTo()
	return nil
}
func (AbstractJni) GetBooleanField(vm *VM, _ *Object, _ string) bool {
	vm.deferTo()
	return false
}
func (AbstractJni) GetIntField(vm *VM, _ *Object, _ string) int32 {
	vm.deferTo()
	return 0
}
func (AbstractJni) GetLongField(vm *VM, _ *Object, _ string) int64 {
	vm.deferTo()
	return 0
}
func (AbstractJni) GetFloatField(vm *VM, _ *Object, _ string) float32 {
	vm.deferTo()
	return 0
}
func (AbstractJni) GetDoubleField(vm *VM, _ *Object, _ string) float64 {
	vm.deferTo()
	return 0
}
func (AbstractJni) SetObjectField(*VM, *Object, string, *Object) {}
func (AbstractJni) SetBooleanField(*VM, *Object, string, bool)   {}
func (AbstractJni) SetIntField(*VM, *Object, string, int32)      {}
func (AbstractJni) SetLongField(*VM, *Object, string, int64)     {}
func (AbstractJni) SetFloatField(*VM, *Object, string, float32)  {}
func (AbstractJni) SetDoubleField(*VM, *Object, string, float64) {}

func (AbstractJni) GetStaticObjectField(vm *VM, _ *Class, _ string) *Object {
	vm.deferTo()
	return nil
}
func (AbstractJni) GetStaticBooleanField(vm *VM, _ *Class, _ string) bool {
	vm.deferTo()
	return false
}
func (AbstractJni) GetStaticIntField(vm *VM, _ *Class, _ string) int32 {
	vm.deferTo()
	return 0
}
func (AbstractJni) GetStaticLongField(vm *VM, _ *Class, _ string) int64 {
	vm.deferTo()
	return 0
}
func (AbstractJni) GetStaticFloatField(vm *VM, _ *Class, _ string) float32 {
	vm.deferTo()
	return 0
}
func (AbstractJni) GetStaticDoubleField(vm *VM, _ *Class, _ string) float64 {
	vm.deferTo()
	return 0
}
func (AbstractJni) SetStaticObjectField(*VM, *Class, string, *Object) {}
func (AbstractJni) SetStaticBooleanField(*VM, *Class, string, bool)   {}
func (AbstractJni) SetStaticIntField(*VM, *Class, string, int32)      {}
func (AbstractJni) SetStaticLongField(*VM, *Class, string, int64)     {}

func (AbstractJni) NewObjectV(vm *VM, _ *Class, _ string, _ *VaList) *Object {
	vm.deferTo()
	return nil
}

func (vm *VM) deferTo() {
	if vm != nil {
		vm.reply.Deferred = true
	}
}

// Answered says, from within a Jni handler, that what it is about to return is the
// answer, also when that is null, 0 or false. Without it such a value looks like
// that of a handler that does not know the method, and the Java library gets its
// turn. A void method, or a constructor returning nil, is settled by it too: the
// library does not run, and the guest gets null for the object.
func (vm *VM) Answered() { vm.reply.Answered = true }

// Reply is what a Jni handler said besides its return value.
type Reply struct {
	Answered bool    // Answered was called
	Deferred bool    // it fell through to AbstractJni
	Thrown   *Object // the exception given to Throw
}

// Ask runs a handler, or the library, and returns what it said. Handlers may call
// guest code that asks something in turn, so each has a Reply of its own.
func (vm *VM) Ask(handler func()) Reply {
	outer := vm.reply
	vm.reply = Reply{}
	defer func() { vm.reply = outer }()
	handler()
	return vm.reply
}
