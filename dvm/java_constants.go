package dvm

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"io"
	"math"
	"math/big"
	"strconv"
	"strings"
	"sync"
)

// The constants of the classes of Java and of Android: numbers and texts from a table that
// testdata/Constants.java makes, and here those that are objects.

//go:embed java_constants.gz
var constantsGZ []byte

var constantTable = sync.OnceValue(func() map[string]any {
	z, err := gzip.NewReader(bytes.NewReader(constantsGZ))
	if err != nil {
		panic(err)
	}
	b, err := io.ReadAll(z)
	if err != nil {
		panic(err)
	}
	out := make(map[string]any, 7000)
	class := ""
	for line := range strings.Lines(string(b)) {
		line = strings.TrimSuffix(line, "\n")
		if c, ok := strings.CutPrefix(line, ">"); ok {
			class = c + "->"
			continue
		}
		name, v, _ := strings.Cut(line, " ")
		out[class+name] = parseConstant(v)
	}
	return out
})

func parseConstant(v string) any {
	kind, v := v[0], v[1:]
	n, _ := strconv.ParseInt(v, 10, 64)
	bits, _ := strconv.ParseUint(v, 16, 64)
	switch kind {
	case 's':
		s, _ := unescapeProperty(JavaChars(v))
		return s
	case 'Z':
		return v == "1"
	case 'B':
		return int8(n)
	case 'S':
		return int16(n)
	case 'C':
		return uint16(n)
	case 'I':
		return int32(n)
	case 'J':
		return n
	case 'F':
		return math.Float32frombits(uint32(bits))
	case 'D':
		return math.Float64frombits(bits)
	}
	return nil
}

// constantField is a static field that never changes.
func (vm *VM) constantField(class, name string) (any, bool) {
	if v, ok := constantTable()[class+"->"+name]; ok {
		if s, ok := v.(string); ok {
			return vm.str(s), true
		}
		return v, true
	}
	for i, n := range enums[class] {
		if n == name {
			return vm.enum(class, i), true
		}
	}
	one := func(v any) (any, bool) { return vm.constant(class+"."+name, class, v), true }
	switch class + "->" + name {
	case "java/lang/String->CASE_INSENSITIVE_ORDER":
		return vm.constant(name, "java/lang/String$CaseInsensitiveComparator", &Comparator{fold: true}), true
	case "java/math/BigDecimal->ZERO", "java/math/BigDecimal->ONE", "java/math/BigDecimal->TEN":
		return one(&Decimal{unscaled: big.NewInt(map[string]int64{"ZERO": 0, "ONE": 1, "TEN": 10}[name])})
	case "java/math/BigInteger->TWO":
		return vm.constant(name, class, big.NewInt(2)), vm.modern()
	case "java/math/MathContext->UNLIMITED", "java/math/MathContext->DECIMAL32", "java/math/MathContext->DECIMAL64", "java/math/MathContext->DECIMAL128":
		const halfUp, halfEven = 4, 6
		c := map[string]mathContext{"UNLIMITED": {0, halfUp}, "DECIMAL32": {7, halfEven}, "DECIMAL64": {16, halfEven}, "DECIMAL128": {34, halfEven}}
		return one(c[name])
	case "java/util/Collections->EMPTY_LIST":
		return vm.fixedList(), true
	case "java/util/Collections->EMPTY_MAP", "java/util/Collections->EMPTY_SET":
		m := newMap(vm, map[string]string{"EMPTY_MAP": "java/util/HashMap", "EMPTY_SET": "java/util/HashSet"}[name])
		m.readOnly = true
		return vm.object(map[string]string{"EMPTY_MAP": "java/util/Collections$EmptyMap", "EMPTY_SET": "java/util/Collections$EmptySet"}[name], m), true
	case "java/security/spec/ECPoint->POINT_INFINITY":
		return one(&ecPoint{})
	case "org/json/JSONObject->NULL":
		return vm.jsonNull(), true
	case "java/io/FileDescriptor->in", "java/io/FileDescriptor->out", "java/io/FileDescriptor->err":
		return one(fileDescriptor(map[string]int{"in": 0, "out": 1, "err": 2}[name]))
	case "java/lang/System->out", "java/lang/System->err": // they go to the log, which nobody reads here
		return vm.constant(class+"."+name, "java/io/PrintStream", &printer{of: vm.object("java/io/OutputStream", &nullStream{}), stream: true, cs: "UTF-8"}), true
	case "java/lang/System->in":
		return vm.constant(class+"."+name, "java/io/InputStream", &nullStream{}), true
	}
	return nil, false
}
