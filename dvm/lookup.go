package dvm

import "strings"

// Presence says whether something the guest looked up exists on the Java side.
type Presence int

const (
	Unknown Presence = iota // nothing says either way
	Present
	Missing
)

// framework lists the packages of a device's boot class path. They are not in an
// app's DEX, so their absence from it means nothing.
var framework = []string{
	"android/", "com/android/", "dalvik/", "java/", "javax/", "libcore/", "sun/", "org/json/", "org/w3c/dom/", "org/xml/sax/",
	"org/xmlpull/", "org/apache/http/", "org/apache/harmony/", "org/ccil/cowan/", "org/kxml2/", "junit/",
}

func isFramework(name string) bool {
	if strings.HasPrefix(name, "android/support/") { // shipped with apps
		return false
	}
	for _, p := range framework {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// HasClass reports whether FindClass should find name, going by the DEX files
// loaded: a class of the app's own packages has to be defined in one of them,
// unless the host resolved it itself.
func (vm *VM) HasClass(name string) Presence {
	if elem := strings.TrimLeft(name, "["); elem != name {
		if len(elem) > 2 && elem[0] == 'L' && elem[len(elem)-1] == ';' {
			return vm.HasClass(elem[1 : len(elem)-1])
		}
		if len(elem) == 1 && strings.Contains("ZBCSIJFD", elem) {
			return Present
		}
		return Missing
	}
	vm.mu.Lock()
	defer vm.mu.Unlock()
	c := vm.classes[name]
	switch {
	case c != nil && (c.defined || !c.referenced):
		return Present
	case !vm.dexLoaded || isFramework(name):
		return Unknown
	}
	return Missing
}

// objectMethods are the methods every class inherits from java.lang.Object.
var objectMethods = map[string]bool{
	"clone()Ljava/lang/Object;": true, "equals(Ljava/lang/Object;)Z": true, "finalize()V": true, "getClass()Ljava/lang/Class;": true,
	"hashCode()I": true, "notify()V": true, "notifyAll()V": true, "toString()Ljava/lang/String;": true,
	"wait()V": true, "wait(J)V": true, "wait(JI)V": true,
}

// HasMethod reports whether GetMethodID (or GetStaticMethodID) should find the
// method in c. It knows only when c and what it extends come from a DEX.
func (c *Class) HasMethod(vm *VM, name, sig string, static bool) Presence {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	return c.has(name == "<init>", func(c *Class) Presence {
		if m := c.methods[name+sig]; m != nil && m.declared {
			if m.Static == static {
				return Present
			}
			return Missing
		}
		if c.Name == "java/lang/Object" {
			if !static && objectMethods[name+sig] {
				return Present
			}
			return Missing
		}
		return Unknown
	})
}

// HasField is HasMethod for GetFieldID and GetStaticFieldID.
func (c *Class) HasField(vm *VM, name, sig string, static bool) Presence {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	return c.has(false, func(c *Class) Presence {
		if f := c.fields[name+":"+sig]; f != nil && f.declared {
			if f.Static == static {
				return Present
			}
			return Missing
		}
		if c.Name == "java/lang/Object" {
			return Missing
		}
		return Unknown
	})
}

// has asks look about c and everything it inherits from. look answers Unknown
// for a class that does not declare the member.
func (c *Class) has(own bool, look func(*Class) Presence) Presence {
	if !c.defined {
		return Unknown
	}
	if p := look(c); p != Unknown || own {
		if p == Unknown {
			return Missing
		}
		return p
	}
	seen := map[*Class]bool{c: true}
	queue := append([]*Class{c.Super}, c.Interfaces...)
	result := Missing
	for len(queue) > 0 {
		k := queue[0]
		queue = queue[1:]
		if k == nil || seen[k] {
			continue
		}
		seen[k] = true
		if p := look(k); p == Present {
			return Present
		}
		if !k.defined && k.Name != "java/lang/Object" {
			result = Unknown // a framework class: it may well have it
		}
		queue = append(append(queue, k.Super), k.Interfaces...)
	}
	return result
}
