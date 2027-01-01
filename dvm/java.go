package dvm

import (
	"bytes"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// The part of the Java and Android libraries that native code commonly calls,
// implemented here: strings, boxes, collections, digests and ciphers, streams, and
// what a Context tells about its own app. It is consulted when the Jni handler
// gives no answer (null, 0, false), so a handler can always decide otherwise.
//
// Objects are recognized by their Go payload, not by the class the method was
// looked up through: "java/util/Map->size()I" and "java/util/HashMap->size()I"
// are the same method of a *Map. An object with a payload of the handler's own is
// left to the handler.

// Host is what the library needs to know about the device it runs on. Any of the
// functions may be nil.
type Host struct {
	Now      func() time.Time
	Uptime   func() time.Duration
	Random   func([]byte)
	Property func(name string) (string, bool)
	Exists   func(path string) bool
	Is32Bit  bool // the process runs 32-bit code, on a 64-bit device
	API      int  // API level; 0: 23
	Pid      func() int

	Files  Files  // nil: there are no files
	Memory Memory // nil: there are no direct buffers

	// Sensors and Configuration describe the device further.
	Sensors       func() []Sensor
	Configuration func() Configuration
	// Battery, RAM (in bytes), ThermalStatus and Headroom are how it is at the moment.
	Battery       func() Battery
	RAM           func() (total, available, threshold int64)
	ThermalStatus func() int32
	Headroom      func(ahead time.Duration) float32
	// Features are those of PackageManager, with their versions; and Cameras and Codecs what
	// it has of them. One that gives nil says that it is not known.
	Features func() map[string]int32
	Cameras  func() []Camera
	Codecs   func() []Codec
	// Stack is where the running thread is in Java, the last called first; known is false if
	// that is not known.
	Stack func() (frames []StackFrame, known bool)
	// Owner is who has it; nil, or giving nil: that is left to the handler.
	Owner func() *Owner
	// PhoneState is whether the application may read what identifies the phone and its SIM;
	// and Packages are applications that it sees whatever its manifest says.
	PhoneState bool
	Packages   []string
	Granted    []string // permissions that the user gave
	// Refresh is how many times in a second the screen is drawn, and Cores how many the
	// processor has. 0: it is not known.
	Refresh func() int32
	Cores   func() int
	UID     func() int32 // of the application; nil: 10000
	// DRM are its schemes of DRM; nil: ClearKey.
	DRM map[[16]byte]DRM
}

// SetHost connects the VM to the device around it.
func (vm *VM) SetHost(h Host) {
	vm.host = h
	vm.app.api = h.API
}

// SetInstall says which installation of the application it is: any text. Another is in
// another directory (App.InstallDir).
func (vm *VM) SetInstall(salt string) { vm.app.salt = salt }

// uid is the user of the application.
func (vm *VM) uid() int32 {
	if vm.host.UID != nil {
		return vm.host.UID()
	}
	return 10000
}

// SetFiles connects the VM to the files of the device.
func (vm *VM) SetFiles(f Files) { vm.host.Files = f }

func (vm *VM) now() time.Time {
	if vm.host.Now != nil {
		return vm.host.Now()
	}
	return time.Now()
}

// arch is the machine that uname reports.
func (vm *VM) arch() string {
	if vm.host.Is32Bit {
		return "armv8l"
	}
	return "aarch64"
}

// abis is Build's list of ABIs: "", "64" or "32" for all or for one kind.
func (vm *VM) abis(kind string) []string {
	def := map[string]string{"": "arm64-v8a", "64": "arm64-v8a", "32": "armeabi-v7a,armeabi"}[kind]
	return strings.Split(vm.property("ro.product.cpu.abilist"+kind, def), ",")
}

func (vm *VM) property(name, def string) string {
	if vm.host.Property != nil {
		if v, ok := vm.host.Property(name); ok {
			return v
		}
	}
	return def
}

// Throw makes the Java method being serviced throw: a Jni handler calls it and
// returns whatever it likes.
func (vm *VM) Throw(class, message string) {
	vm.reply.Thrown = &Object{Class: vm.ResolveClass(class), Value: Exception{Message: message}}
}

// TakeThrown returns what the last serviced method threw, once.
func (vm *VM) TakeThrown() *Object {
	o := vm.reply.Thrown
	vm.reply.Thrown = nil
	return o
}

// call is one method call being answered.
type call struct {
	vm   *VM
	recv *Object // nil for a static method or a constructor
	cls  *Class  // of a constructor
	args *VaList

	null    bool // an argument that may not be null was
	unknown bool // an object without a payload this library understands
}

type javaFunc func(c *call) any

// CallJava answers a method of the Java library. recv is nil for a static one.
// The result is an *Object, a Go value of the method's primitive type, or nil for
// void and null. ok is false if the library has no answer.
func (vm *VM) CallJava(recv *Object, sig string, args *VaList) (result any, ok bool) {
	class, method, _ := strings.Cut(sig, "->")
	c := &call{vm: vm, recv: recv, args: args}
	if recv == nil {
		return c.run(staticMethod(sig))
	}
	if strings.HasPrefix(method, "<init>") { // on an object from AllocObject
		if o, ok := vm.NewJava(recv.Class, class+"->"+method, args); ok && o != nil {
			recv.Value, recv.fields = o.Value, o.fields
			return nil, true
		}
		return nil, vm.reply.Thrown != nil
	}
	if l, ok := recv.Value.(*List); ok && l.stale() && method != "getClass()Ljava/lang/Class;" {
		vm.Throw("java/util/ConcurrentModificationException", "")
		return nil, true
	}
	kinds := kindsOf(recv)
	if isContext(recv, class) {
		kinds = []string{"Context", "Object"}
	}
	for _, kind := range kinds {
		if fn := instanceMethod(kind + "." + method); fn != nil {
			if r, ok := c.run(fn); ok {
				return r, true
			}
			*c = call{vm: vm, recv: recv, args: args}
		}
	}
	return nil, false
}

// NewJava runs a constructor of the Java library.
func (vm *VM) NewJava(cls *Class, sig string, args *VaList) (*Object, bool) {
	c := &call{vm: vm, cls: cls, args: args}
	r, ok := c.run(staticMethod(sig))
	if !ok && (strings.HasSuffix(cls.Name, "Exception") || strings.HasSuffix(cls.Name, "Error") || cls.Name == "java/lang/Throwable") {
		switch sig[strings.Index(sig, "->")+2:] {
		case "<init>()V":
			r, ok = Exception{}, true
		case "<init>(Ljava/lang/String;)V":
			r, ok = Exception{args.GetStringArg(0)}, true
		case "<init>(Ljava/lang/String;Ljava/lang/Throwable;)V":
			o := &Object{Class: cls, Value: Exception{args.GetStringArg(0)}}
			o.SetField(causeField, args.GetObjectArg(1))
			return o, true
		case "<init>(Ljava/lang/Throwable;)V":
			o := &Object{Class: cls, Value: Exception{}}
			if cause := args.GetObjectArg(0); cause != nil {
				o.Value = Exception{vm.text(cause)}
				o.SetField(causeField, cause)
			}
			return o, true
		}
	}
	if !ok {
		return nil, false
	}
	if o, isObject := r.(*Object); isObject {
		return o, true
	}
	return &Object{Class: cls, Value: r}, true
}

const (
	causeField      = "java/lang/Throwable->cause"
	suppressedField = "java/lang/Throwable->suppressed"
)

func (c *call) run(fn javaFunc) (any, bool) {
	if fn == nil {
		return nil, false
	}
	r := fn(c)
	switch {
	case c.unknown:
		return nil, false
	case c.null:
		c.vm.Throw("java/lang/NullPointerException", "")
		return nil, true
	}
	if o, isObject := r.(*Object); isObject && o == nil {
		return nil, true
	}
	return r, true
}

// methods is keyed "kind.name(sig)", statics (constructors included) by the whole
// signature.
var (
	methods = map[string]javaFunc{}
	statics = map[string]javaFunc{}
)

// The compiler adds a method that returns less for each that returns more than the one it
// overrides, StringBuilder.append of its superclass for one. These are found by their
// arguments.
var covariant = sync.OnceValue(func() map[string]javaFunc {
	out := map[string]javaFunc{}
	for sig, fn := range methods {
		if i := strings.LastIndexByte(sig, ')'); i+1 < len(sig) && (sig[i+1] == 'L' || sig[i+1] == '[') {
			out[sig[:i+1]] = fn
		}
	}
	return out
})

func instanceMethod(sig string) javaFunc {
	if fn := methods[sig]; fn != nil {
		return fn
	}
	if i := strings.LastIndexByte(sig, ')'); i+1 < len(sig) && (sig[i+1] == 'L' || sig[i+1] == '[') {
		return covariant()[sig[:i+1]]
	}
	return nil
}

func staticMethod(sig string) javaFunc {
	withProviders()
	return statics[sig]
}

func define(kind string, m map[string]javaFunc) {
	for sig, fn := range m {
		methods[kind+"."+sig] = fn
	}
}

func defineStatic(class string, m map[string]javaFunc) {
	for sig, fn := range m {
		statics[class+"->"+sig] = fn
	}
}

// kindsOf lists the method tables that apply to o, most specific first.
func kindsOf(o *Object) []string {
	switch v := o.Value.(type) {
	case string:
		return []string{"String", "Object"}
	case *Text:
		return []string{"Text", "Object"}
	case int32, int64, int16, int8, uint16, float32, float64, bool:
		return []string{"Box", "Object"}
	case *Class:
		return []string{"Class", "Object"}
	case *big.Int:
		return []string{"BigInteger", "Object"}
	case *List:
		return v.kinds()
	case *View:
		return []string{"Collection", "Object"}
	case *Map:
		if v.set {
			return []string{"Set", "Collection", "Object"}
		}
		return []string{"Map", "Object"}
	case *Iterator:
		return []string{"Iterator", "Object"}
	case *Entry:
		return []string{"Entry", "Object"}
	case Exception:
		return []string{"Throwable", "Object"}
	case DirectBuffer:
		return []string{"NIO", "Object"}
	case javaKind:
		return []string{v.javaKind(), "Object"}
	}
	return []string{"Object"}
}

// javaKind is implemented by the payloads that have a method table of their own.
type javaKind interface{ javaKind() string }

// cloneable is a mutable payload: Snapshot and Restore copy it.
type cloneable interface{ cloneWith(c cloner) any }

// ---- arguments and results -------------------------------------------------

func (c *call) int(i int) int     { return int(c.args.GetIntArg(i)) }
func (c *call) obj(i int) *Object { return c.args.GetObjectArg(i) }

// str is a String or other CharSequence argument.
func (c *call) str(i int) string {
	o := c.obj(i)
	if o == nil {
		c.null = true
		return ""
	}
	if p, ok := o.Value.(provider); ok { // where its name would do
		return string(p)
	}
	s, ok := textOf(o)
	c.unknown = c.unknown || !ok
	return s
}

func (c *call) bytes(i int) []byte {
	o := c.obj(i)
	if o == nil {
		c.null = true
		return nil
	}
	b, ok := o.Value.([]byte)
	c.unknown = c.unknown || !ok
	return b
}

// region is the byte[] at argument i limited by the offset and length after it.
func (c *call) region(i int) []byte {
	b, off, n := c.bytes(i), c.int(i+1), c.int(i+2)
	if c.null || c.unknown {
		return nil
	}
	if off < 0 || n < 0 || off+n > len(b) {
		c.vm.Throw("java/lang/ArrayIndexOutOfBoundsException", fmt.Sprintf("offset=%d length=%d src.length=%d", off, n, len(b)))
		return nil
	}
	return b[off : off+n]
}

func (c *call) threw() bool { return c.null || c.unknown || c.vm.reply.Thrown != nil }

func textOf(o *Object) (string, bool) {
	switch v := o.Value.(type) {
	case string:
		return v, true
	case *Text:
		return v.s, true
	case *nioBuffer:
		if v.elem == "C" {
			return v.javaText(nil, o), true
		}
	}
	return "", false
}

func (vm *VM) object(class string, v any) *Object {
	return &Object{Class: vm.ResolveClass(class), Value: v}
}

func (vm *VM) str(s string) *Object       { return vm.object("java/lang/String", s) }
func (vm *VM) byteArray(b []byte) *Object { return vm.object("[B", b) }

func (vm *VM) stringArray(ss []string) *Object {
	items := make([]*Object, len(ss))
	for i, s := range ss {
		items[i] = vm.str(s)
	}
	return vm.object("[Ljava/lang/String;", items)
}

func (vm *VM) classObject(cls *Class) *Object { return vm.object("java/lang/Class", cls) }

// itemsOf returns the elements of an Object[] or a collection.
func (vm *VM) itemsOf(o *Object) ([]*Object, bool) {
	if o == nil {
		return nil, false
	}
	switch v := o.Value.(type) {
	case []*Object:
		return v, true
	case []Ref:
		out := make([]*Object, len(v))
		for i, r := range v {
			out[i] = vm.Deref(r)
		}
		return out, true
	case *Map:
		if v.set {
			return v.keys(), true
		}
	case collection:
		return v.all(), true
	}
	return nil, false
}

// ---- equality, hashing, text -----------------------------------------------

func javaEquals(a, b *Object) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	switch x := a.Value.(type) {
	case string, int32, int64, int16, int8, uint16, bool, *Class, File, UUID:
		return x == b.Value
	case *big.Int:
		y, ok := b.Value.(*big.Int)
		return ok && x.Cmp(y) == 0
	case *RSAKey, *ECKey:
		format, v, ok := encodeKey(x)
		format2, w, ok2 := encodeKey(b.Value)
		return ok && ok2 && format == format2 && bytes.Equal(v, w)
	case float32: // equals compares bits: NaN equals itself, and 0 is not -0
		y, ok := b.Value.(float32)
		return ok && math.Float32bits(x) == math.Float32bits(y)
	case float64:
		y, ok := b.Value.(float64)
		return ok && math.Float64bits(x) == math.Float64bits(y)
	case *Entry:
		return equalEntries(x, b.Value)
	case collection:
		return equalCollections(x, b.Value)
	case javaValue:
		return x.javaEqual(b.Value)
	case *jsonArray:
		y, ok := b.Value.(*jsonArray)
		return ok && slices.EqualFunc(x.values, y.values, javaEquals)
	case *nioBuffer, DirectBuffer:
		p, q := nioOf(a), nioOf(b)
		return q != nil && p.elem == q.elem && equalStores(p, q)
	}
	return false
}

func equalCollections(a collection, b any) bool {
	if m, ok := a.(*Map); ok && !m.set {
		n, ok := b.(*Map)
		if !ok || n.set || m.size() != n.size() {
			return false
		}
		for _, e := range m.ordered() {
			if f := n.find(e.Key); f == nil || !javaEquals(e.Value, f.Value) {
				return false
			}
		}
		return true
	}
	other, ok := b.(collection)
	if !ok {
		return false
	}
	x, y := a.all(), other.all()
	switch {
	case len(x) != len(y):
		return false
	case isList(a) && isList(b):
		return slices.EqualFunc(x, y, javaEquals)
	case isSet(a) && isSet(b):
		for _, o := range x {
			if indexOf(y, o) < 0 {
				return false
			}
		}
		return true
	}
	return false
}

// javaValue is a payload of its own with equals, hashCode and toString.
type javaValue interface {
	javaKind
	javaText(vm *VM) string
	javaHash(vm *VM) int32
	javaEqual(other any) bool
}

// HashString is String.hashCode.
func HashString(s string) int32 {
	var h int32
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			h = 0
			for _, u := range JavaChars(s) {
				h = 31*h + int32(u)
			}
			return h
		}
		h = 31*h + int32(s[i])
	}
	return h
}

func hashLong(v int64) int32 { return int32(v ^ int64(uint64(v)>>32)) }

func (vm *VM) hash(o *Object) int32 {
	if o == nil {
		return 0
	}
	switch v := o.Value.(type) {
	case *nioBuffer, DirectBuffer:
		return nioOf(o).hash(vm)
	case string:
		return HashString(v)
	case int32:
		return v
	case int64:
		return hashLong(v)
	case int16:
		return int32(v)
	case int8:
		return int32(v)
	case uint16:
		return int32(v)
	case bool:
		if v {
			return 1231
		}
		return 1237
	case float32:
		return int32(math.Float32bits(v))
	case float64:
		return hashLong(int64(math.Float64bits(v)))
	case *big.Int:
		return bigHash(v, vm.modern())
	case *RSAKey, *ECKey: // equal ones have the same; a device's is another
		h := int32(1)
		_, b, _ := encodeKey(v)
		for _, x := range b {
			h = 31*h + int32(int8(x))
		}
		return h
	case File:
		return HashString(string(v)) ^ 1234321
	case UUID:
		return hashLong(v.high() ^ v.low())
	case *Entry:
		return vm.hash(v.Key) ^ vm.hash(v.Value)
	case *Map:
		var h int32
		for _, e := range v.ordered() {
			if v.set {
				h += vm.hash(e.Key)
			} else {
				h += vm.hash(e.Key) ^ vm.hash(e.Value)
			}
		}
		return h
	case collection:
		if isList(v) {
			return vm.hashItems(v.all())
		} else if isSet(v) {
			var h int32
			for _, o := range v.all() {
				h += vm.hash(o)
			}
			return h
		}
	case javaValue:
		return v.javaHash(vm)
	}
	return vm.identityHash(o)
}

// identityHash is Object.hashCode. A device draws it at random; this one repeats
// from run to run.
func (vm *VM) identityHash(o *Object) int32 {
	if o == nil {
		return 0
	}
	if o.identity == 0 {
		vm.identities++
		o.identity = int32((uint32(vm.identities) * 0x9e3779b1) >> 4)
	}
	return o.identity
}

func (vm *VM) text(o *Object) string {
	if o == nil {
		return "null"
	}
	list := func(items []*Object) string {
		parts := make([]string, len(items))
		for i, it := range items {
			if parts[i] = "(this Collection)"; it != o {
				parts[i] = vm.text(it)
			}
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	switch v := o.Value.(type) {
	case string:
		return v
	case *Text:
		return v.s
	case int32, int64, int16, int8, bool:
		return fmt.Sprint(v)
	case uint16:
		return JavaString([]uint16{v})
	case float32:
		return javaFloat(float64(v), 32)
	case float64:
		return javaFloat(v, 64)
	case *Class:
		if isPrimitiveName(v.Name) {
			return v.Name
		}
		return "class " + strings.ReplaceAll(v.Name, "/", ".")
	case *big.Int:
		return v.String()
	case File:
		return string(v)
	case UUID:
		return v.String()
	case *Entry:
		return vm.text(v.Key) + "=" + vm.text(v.Value)
	case *List:
		return list(v.all())
	case *View:
		return list(v.all())
	case *Map:
		if v.set {
			return list(v.keys())
		}
		var parts []string
		for _, e := range v.ordered() {
			val := "(this Map)"
			if e.Value != o {
				val = vm.text(e.Value)
			}
			parts = append(parts, vm.text(e.Key)+"="+val)
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case Exception:
		if v.Message == "" {
			return strings.ReplaceAll(o.Class.Name, "/", ".")
		}
		return strings.ReplaceAll(o.Class.Name, "/", ".") + ": " + v.Message
	case Enum:
		return v.name
	case *nioBuffer, DirectBuffer:
		return nioOf(o).javaText(vm, o)
	case *jsonObject, *jsonArray:
		if s, ok := vm.jsonText(v); ok {
			return s
		}
		return "null"
	case *jsonReader:
		return v.where()
	case *jsonWriter:
		if v.out.Len() == 0 {
			return "null"
		}
		return v.out.String()
	case *Buffer:
		if !v.input {
			return decodeUTF8(v.data, true)
		}
	case *textWriter:
		switch v.kind {
		case "string":
			return v.buf.Value.(*Text).s
		case "chars":
			return JavaString(v.u)
		}
	case *Matcher:
		if !v.frozen {
			return v.text0()
		}
	case *atomicBox:
		return vm.textOfValue(v.v)
	case javaValue:
		return v.javaText(vm)
	}
	return vm.identityText(o)
}

// identityText is Object.toString.
func (vm *VM) identityText(o *Object) string {
	name := "java.lang.Object"
	if o.Class != nil {
		name = strings.ReplaceAll(o.Class.Name, "/", ".")
	}
	return fmt.Sprintf("%s@%x", name, uint32(vm.hash(o)))
}

// ---- java.lang.Object, Class, Throwable, System ----------------------------

// isClassName says whether a class may have that name.
func isClassName(s string) bool {
	if s = strings.TrimLeft(s, "["); s == "" {
		return false
	}
	return !strings.ContainsAny(s, " \t\r\n\\%&+=,!:@\"'()<>*?|") && !strings.HasPrefix(s, ".") && !strings.HasSuffix(s, ".") && !strings.Contains(s, "..") && !(s[0] >= '0' && s[0] <= '9')
}

func isPrimitiveName(s string) bool {
	switch s {
	case "void", "boolean", "byte", "char", "short", "int", "long", "float", "double":
		return true
	}
	return false
}

var primitiveOf = map[string]string{"Void": "void", "Boolean": "boolean", "Byte": "byte", "Character": "char", "Short": "short",
	"Integer": "int", "Long": "long", "Float": "float", "Double": "double"}

func simpleName(name string) string {
	dims := strings.Count(name, "[")
	name = strings.TrimLeft(name, "[")
	if dims > 0 {
		if strings.HasPrefix(name, "L") {
			name = strings.TrimSuffix(name[1:], ";")
		} else {
			name = map[string]string{"Z": "boolean", "B": "byte", "C": "char", "S": "short", "I": "int", "J": "long", "F": "float", "D": "double"}[name]
		}
	}
	name = name[strings.LastIndexByte(name, '/')+1:]
	if i := strings.LastIndexByte(name, '$'); i >= 0 {
		name = strings.TrimLeft(name[i+1:], "0123456789") // an anonymous class has none
	}
	return name + strings.Repeat("[]", dims)
}

func init() {
	define("Object", map[string]javaFunc{
		"getClass()Ljava/lang/Class;": func(c *call) any {
			if c.recv.Class == nil {
				c.unknown = true
				return nil
			}
			return c.vm.classObject(c.recv.Class)
		},
		"hashCode()I":                  func(c *call) any { return c.vm.hash(c.recv) },
		"equals(Ljava/lang/Object;)Z":  func(c *call) any { return javaEquals(c.recv, c.obj(0)) },
		"toString()Ljava/lang/String;": func(c *call) any { return c.vm.str(c.vm.text(c.recv)) },
	})
	define("Class", map[string]javaFunc{
		"getName()Ljava/lang/String;": func(c *call) any {
			return c.vm.str(strings.ReplaceAll(c.recv.Value.(*Class).Name, "/", "."))
		},
		"getSimpleName()Ljava/lang/String;": func(c *call) any { return c.vm.str(simpleName(c.recv.Value.(*Class).Name)) },
		"isArray()Z":                        func(c *call) any { return strings.HasPrefix(c.recv.Value.(*Class).Name, "[") },
		"isPrimitive()Z":                    func(c *call) any { return isPrimitiveName(c.recv.Value.(*Class).Name) },
		"getClassLoader()Ljava/lang/ClassLoader;": func(c *call) any {
			if isFramework(c.recv.Value.(*Class).Name) {
				return nil // the boot class loader
			}
			return c.vm.classLoader()
		},
		"getSuperclass()Ljava/lang/Class;": func(c *call) any {
			if s := c.recv.Value.(*Class).Super; s != nil {
				return c.vm.classObject(s)
			}
			c.unknown = true
			return nil
		},
	})
	loadClass := func(c *call) any {
		name := c.str(0)
		if c.threw() {
			return nil
		}
		jni := strings.ReplaceAll(name, ".", "/")
		if strings.Contains(name, "/") || isPrimitiveName(name) || c.vm.HasClass(jni) == Missing || !isClassName(name) {
			if c.vm.modern() && strings.Contains(name, "/") {
				name = "Invalid name: " + name
			}
			c.vm.Throw("java/lang/ClassNotFoundException", name)
			return nil
		}
		return c.vm.classObject(c.vm.ResolveClass(jni))
	}
	define("ClassLoader", map[string]javaFunc{"loadClass(Ljava/lang/String;)Ljava/lang/Class;": loadClass})
	defineStatic("java/lang/Class", map[string]javaFunc{
		"forName(Ljava/lang/String;)Ljava/lang/Class;":                         loadClass,
		"forName(Ljava/lang/String;ZLjava/lang/ClassLoader;)Ljava/lang/Class;": loadClass,
	})
	defineStatic("java/lang/ClassLoader", map[string]javaFunc{
		"getSystemClassLoader()Ljava/lang/ClassLoader;": func(c *call) any { return c.vm.classLoader() },
	})
	define("Throwable", map[string]javaFunc{
		"getMessage()Ljava/lang/String;": func(c *call) any {
			if m := c.recv.Value.(Exception).Message; m != "" {
				return c.vm.str(m)
			}
			return nil
		},
		"getLocalizedMessage()Ljava/lang/String;": func(c *call) any {
			if m := c.recv.Value.(Exception).Message; m != "" {
				return c.vm.str(m)
			}
			return nil
		},
		"printStackTrace()V":                      func(*call) any { return nil },
		"fillInStackTrace()Ljava/lang/Throwable;": func(c *call) any { return c.recv },
		"getCause()Ljava/lang/Throwable;": func(c *call) any {
			o, _ := c.recv.fields[causeField].(*Object)
			return o
		},
		"initCause(Ljava/lang/Throwable;)Ljava/lang/Throwable;": func(c *call) any {
			if _, set := c.recv.fields[causeField]; set {
				return c.throwf(exIllegalState, "Can't overwrite cause with %s", c.vm.text(c.obj(0)))
			}
			if c.obj(0) == c.recv {
				return c.throwf(exIllegal, "Self-causation not permitted")
			}
			c.recv.SetField(causeField, c.obj(0))
			return c.recv
		},
		"addSuppressed(Ljava/lang/Throwable;)V": func(c *call) any {
			if c.obj(0) == c.recv {
				return c.throwf(exIllegal, "Self-suppression not permitted")
			}
			if c.obj(0) == nil {
				return c.throwf("java/lang/NullPointerException", "Cannot suppress a null exception.")
			}
			was, _ := c.recv.fields[suppressedField].([]*Object)
			c.recv.SetField(suppressedField, append(slices.Clone(was), c.obj(0)))
			return nil
		},
		"getSuppressed()[Ljava/lang/Throwable;": func(c *call) any {
			was, _ := c.recv.fields[suppressedField].([]*Object)
			return c.vm.object("[Ljava/lang/Throwable;", slices.Clone(was))
		},
	})
	defineStatic("java/lang/System", map[string]javaFunc{
		"currentTimeMillis()J": func(c *call) any { return c.vm.now().UnixMilli() },
		"nanoTime()J":          func(c *call) any { return int64(c.vm.uptime()) },
		"identityHashCode(Ljava/lang/Object;)I": func(c *call) any {
			return c.vm.identityHash(c.obj(0))
		},
		"lineSeparator()Ljava/lang/String;": func(c *call) any { return c.vm.str("\n") },
		"getProperty(Ljava/lang/String;)Ljava/lang/String;": func(c *call) any {
			v, ok := c.vm.systemProperty(c.str(0))
			c.unknown = c.unknown || !ok
			return c.vm.str(v)
		},
		"getProperty(Ljava/lang/String;Ljava/lang/String;)Ljava/lang/String;": func(c *call) any {
			v, ok := c.vm.systemProperty(c.str(0))
			c.unknown = c.unknown || !ok
			return c.vm.str(v)
		},
		"mapLibraryName(Ljava/lang/String;)Ljava/lang/String;": func(c *call) any { return c.vm.str("lib" + c.str(0) + ".so") },
		"arraycopy(Ljava/lang/Object;ILjava/lang/Object;II)V":  arraycopy,
	})
	defineStatic("android/os/SystemClock", map[string]javaFunc{
		"elapsedRealtime()J": func(c *call) any { return c.vm.uptime().Milliseconds() },
		"uptimeMillis()J":    func(c *call) any { return c.vm.uptime().Milliseconds() },
	})
}

func (vm *VM) uptime() time.Duration {
	if vm.host.Uptime != nil {
		return vm.host.Uptime()
	}
	return time.Duration(vm.now().UnixNano())
}

func arraycopy(c *call) any {
	src, dst := c.obj(0), c.obj(2)
	if src == nil || dst == nil {
		c.null = true
		return nil
	}
	from, to, n := c.int(1), c.int(3), c.int(4)
	fits := func(a, b int) bool {
		if from < 0 || to < 0 || n < 0 || from+n > a || to+n > b {
			c.vm.Throw("java/lang/ArrayIndexOutOfBoundsException",
				fmt.Sprintf("src.length=%d srcPos=%d dst.length=%d dstPos=%d length=%d", a, from, b, to, n))
			return false
		}
		return true
	}
	done := copySlice[byte](src, dst, from, to, n, fits) || copySlice[bool](src, dst, from, to, n, fits) ||
		copySlice[uint16](src, dst, from, to, n, fits) || copySlice[int16](src, dst, from, to, n, fits) ||
		copySlice[int32](src, dst, from, to, n, fits) || copySlice[int64](src, dst, from, to, n, fits) ||
		copySlice[float32](src, dst, from, to, n, fits) || copySlice[float64](src, dst, from, to, n, fits) ||
		copySlice[Ref](src, dst, from, to, n, fits) || copySlice[*Object](src, dst, from, to, n, fits)
	c.unknown = !done
	return nil
}

func copySlice[T any](src, dst *Object, from, to, n int, fits func(a, b int) bool) bool {
	a, ok := src.Value.([]T)
	b, ok2 := dst.Value.([]T)
	if ok && ok2 && fits(len(a), len(b)) {
		copy(b[to:to+n], a[from:from+n])
	}
	return ok && ok2
}
