package dvm

import (
	"strconv"
	"strings"
)

// StackFrame is a java.lang.StackTraceElement: a handler can give one as the Value of an
// object of that class.
type StackFrame struct {
	Class  string // such as "com.example.App$Inner"
	Method string
	File   string // "" if it is not known
	Line   int32  // -2 in a native method
}

// nativeLine is what Android has as the line of a native method.
const nativeLine = -2

// NativeFrame is that of a native method of a class such as "com/example/App".
func NativeFrame(class, method string) StackFrame {
	return StackFrame{Class: strings.ReplaceAll(class, "/", "."), Method: method, Line: nativeLine}
}

func (StackFrame) javaKind() string { return "StackTraceElement" }

// text is its toString. Since Android 8 a place without a file has the offset in the code.
func (f StackFrame) text(api int) string {
	at := "Unknown Source"
	switch {
	case f.Line == nativeLine:
		at = "Native Method"
	case f.File != "" && f.Line >= 0:
		at = f.File + ":" + strconv.Itoa(int(f.Line))
	case f.File != "":
		at = f.File
	case f.Line >= 0 && api >= 26:
		at += ":" + strconv.Itoa(int(f.Line))
	}
	return f.Class + "." + f.Method + "(" + at + ")"
}

func init() {
	const S = "Ljava/lang/String;"
	// What called the native method is code of the application, which does not run here: the
	// trace ends at it. On a phone there is more below, and a handler that knows it can say so.
	methods["Throwable.getStackTrace()[Ljava/lang/StackTraceElement;"] = func(c *call) any {
		if c.unknown = c.vm.host.Stack == nil; c.unknown {
			return nil
		}
		frames, known := c.vm.host.Stack()
		if c.unknown = !known; c.unknown {
			return nil
		}
		out := make([]*Object, len(frames))
		for i, f := range frames {
			out[i] = c.vm.object("java/lang/StackTraceElement", f)
		}
		return c.vm.object("[Ljava/lang/StackTraceElement;", out)
	}
	of := func(get func(c *call, f StackFrame) any) javaFunc {
		return func(c *call) any { return get(c, c.recv.Value.(StackFrame)) }
	}
	define("StackTraceElement", map[string]javaFunc{
		"getClassName()" + S:  of(func(c *call, f StackFrame) any { return c.vm.str(f.Class) }),
		"getMethodName()" + S: of(func(c *call, f StackFrame) any { return c.vm.str(f.Method) }),
		"getFileName()" + S: of(func(c *call, f StackFrame) any {
			if f.File == "" { // a native method has that of its class, if it was not taken out
				c.unknown = f.Line == nativeLine
				return nil
			}
			return c.vm.str(f.File)
		}),
		"getLineNumber()I":  of(func(_ *call, f StackFrame) any { return f.Line }),
		"isNativeMethod()Z": of(func(_ *call, f StackFrame) any { return f.Line == nativeLine }),
		"toString()" + S:    of(func(c *call, f StackFrame) any { return c.vm.str(f.text(c.vm.host.API)) }),
	})
}
