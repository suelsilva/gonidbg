package dvm

import (
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
)

// org.json, as Android has it.

// jsonObject is the payload of a JSONObject, on a LinkedHashMap.
type jsonObject struct{ pairs *Object }

func newJSON(vm *VM) *jsonObject {
	const class = "java/util/LinkedHashMap"
	return &jsonObject{vm.object(class, newMap(vm, class))}
}

func (*jsonObject) javaKind() string         { return "JSONObject" }
func (j *jsonObject) cloneWith(c cloner) any { return &jsonObject{c.object(j.pairs)} }
func (j *jsonObject) m() *Map                { return j.pairs.Value.(*Map) }

func (j *jsonObject) get(name string) *Object {
	if e := j.m().index[name]; e != nil {
		return e.Value
	}
	return nil
}

func (j *jsonObject) has(name string) bool { return j.m().index[name] != nil }

func (j *jsonObject) put(name string, v *Object) { j.m().put(j.m().vm.str(name), v) }

func (j *jsonObject) remove(name string) *Object {
	v := j.get(name)
	if e := j.m().index[name]; e != nil {
		j.m().take(e)
	}
	return v
}

// jsonArray is the payload of a JSONArray.
type jsonArray struct{ values []*Object }

func (*jsonArray) javaKind() string         { return "JSONArray" }
func (j *jsonArray) cloneWith(c cloner) any { return &jsonArray{c.payload(j.values).([]*Object)} }

// singleton is the payload of an object of which there is one.
type singleton interface{ singleton() }

func (Enum) singleton() {}

// jsonNull is the payload of JSONObject.NULL.
type jsonNull struct{}

func (jsonNull) singleton()           {}
func (jsonNull) javaKind() string     { return "JSONNull" }
func (jsonNull) javaText(*VM) string  { return "null" }
func (jsonNull) javaHash(*VM) int32   { return 0 }
func (jsonNull) javaEqual(o any) bool { return o == any(jsonNull{}) }

// constant is an object that there is one of.
func (vm *VM) constant(key, class string, v any) *Object {
	vm.mu.Lock()
	o := vm.constants[key]
	vm.mu.Unlock()
	if o == nil {
		o = vm.object(class, v)
		vm.mu.Lock()
		if vm.constants == nil {
			vm.constants = map[string]*Object{}
		}
		vm.constants[key] = o
		vm.mu.Unlock()
	}
	return o
}

func (vm *VM) jsonNull() *Object {
	return vm.constant("JSONObject.NULL", "org/json/JSONObject$1", jsonNull{})
}

type jsonError string

func jsonFail(format string, args ...any) { panic(jsonError(fmt.Sprintf(format, args...))) }

// numberOf is Number.doubleValue and longValue.
func numberOf(o *Object) (d float64, i int64, ok bool) {
	if o == nil {
		return 0, 0, false
	}
	switch v := o.Value.(type) {
	case int8:
		return float64(v), int64(v), true
	case int16:
		return float64(v), int64(v), true
	case int32:
		return float64(v), int64(v), true
	case int64:
		return float64(v), v, true
	case float32:
		return float64(v), truncate(float64(v)), true
	case float64:
		return v, truncate(v), true
	case *big.Int:
		d, _ = strconv.ParseFloat(v.String(), 64)
		return d, lowBits(v), true
	case *Decimal:
		d, _ = strconv.ParseFloat(v.text(false), 64)
		return d, lowBits(v.integer()), true
	case *atomicBox:
		if _, isBool := v.v.(bool); !isBool {
			return numberOf(&Object{Value: v.v})
		}
	}
	return 0, 0, false
}

func checkNumber(o *Object) {
	if d, _, ok := numberOf(o); ok {
		checkDouble(d)
	}
}

func checkDouble(d float64) {
	if math.IsNaN(d) || math.IsInf(d, 0) {
		jsonFail("Forbidden numeric value: %s", javaFloat(d, 64))
	}
}

func (vm *VM) jsonNumber(o *Object) string {
	d, i, _ := numberOf(o)
	checkDouble(d)
	if v, ok := o.Value.(float64); ok && v == 0 && math.Signbit(v) {
		return "-0"
	}
	if d == float64(i) {
		return strconv.FormatInt(i, 10)
	}
	return vm.text(o)
}

// jsonWriter is the payload of a JSONStringer.
type jsonWriter struct {
	out    strings.Builder
	stack  []jsonScope
	indent string
	pretty bool
}

type jsonScope int

const (
	emptyArray jsonScope = iota
	inArray
	emptyObject
	afterKey
	inObject
	noScope
)

func (*jsonWriter) javaKind() string { return "JSONStringer" }
func (w *jsonWriter) cloneWith(cloner) any {
	c := &jsonWriter{stack: slices.Clone(w.stack), indent: w.indent, pretty: w.pretty}
	c.out.WriteString(w.out.String())
	return c
}

func (w *jsonWriter) peek() jsonScope {
	if len(w.stack) == 0 {
		jsonFail("Nesting problem")
	}
	return w.stack[len(w.stack)-1]
}

func (w *jsonWriter) newline() {
	if w.pretty {
		w.out.WriteString("\n" + strings.Repeat(w.indent, len(w.stack)))
	}
}

func (w *jsonWriter) beforeValue() {
	if len(w.stack) == 0 {
		return
	}
	top := &w.stack[len(w.stack)-1]
	switch *top {
	case emptyArray:
		*top = inArray
		w.newline()
	case inArray:
		w.out.WriteByte(',')
		w.newline()
	case afterKey:
		w.out.WriteString(":")
		if w.pretty {
			w.out.WriteString(" ")
		}
		*top = inObject
	case noScope:
	default:
		jsonFail("Nesting problem")
	}
}

func (w *jsonWriter) open(s jsonScope, bracket string) {
	if len(w.stack) == 0 && w.out.Len() > 0 {
		jsonFail("Nesting problem: multiple top-level roots")
	}
	w.beforeValue()
	w.stack = append(w.stack, s)
	w.out.WriteString(bracket)
}

func (w *jsonWriter) close(empty, full jsonScope, bracket string) {
	s := w.peek()
	if s != empty && s != full {
		jsonFail("Nesting problem")
	}
	w.stack = w.stack[:len(w.stack)-1]
	if s == full {
		w.newline()
	}
	w.out.WriteString(bracket)
}

func (w *jsonWriter) key(name string) {
	switch w.peek() {
	case inObject:
		w.out.WriteByte(',')
	case emptyObject:
	default:
		jsonFail("Nesting problem")
	}
	w.newline()
	w.stack[len(w.stack)-1] = afterKey
	w.str(name)
}

func (w *jsonWriter) str(s string) {
	w.out.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '"', '\\', '/':
			w.out.WriteByte('\\')
			w.out.WriteByte(c)
		case '\t':
			w.out.WriteString(`\t`)
		case '\b':
			w.out.WriteString(`\b`)
		case '\n':
			w.out.WriteString(`\n`)
		case '\r':
			w.out.WriteString(`\r`)
		case '\f':
			w.out.WriteString(`\f`)
		default:
			if c <= 0x1f {
				fmt.Fprintf(&w.out, `\u%04x`, c)
			} else {
				w.out.WriteByte(c)
			}
		}
	}
	w.out.WriteByte('"')
}

func (w *jsonWriter) value(vm *VM, o *Object) {
	if len(w.stack) == 0 {
		jsonFail("Nesting problem")
	}
	if o != nil {
		switch v := o.Value.(type) {
		case *jsonObject:
			w.object(vm, v)
			return
		case *jsonArray:
			w.array(vm, v)
			return
		}
	}
	w.beforeValue()
	if _, _, number := numberOf(o); number {
		w.out.WriteString(vm.jsonNumber(o))
		return
	}
	if o != nil {
		switch o.Value.(type) {
		case bool, jsonNull:
		default:
			w.str(vm.text(o))
			return
		}
	}
	w.out.WriteString(vm.text(o))
}

func (w *jsonWriter) object(vm *VM, j *jsonObject) {
	w.open(emptyObject, "{")
	for _, e := range j.m().entries {
		w.key(vm.text(e.Key))
		w.value(vm, e.Value)
	}
	w.close(emptyObject, inObject, "}")
}

func (w *jsonWriter) array(vm *VM, j *jsonArray) {
	w.open(emptyArray, "[")
	for _, v := range j.values {
		w.value(vm, v)
	}
	w.close(emptyArray, inArray, "]")
}

// jsonText is toString: ok is false where that gives null.
func (vm *VM) jsonText(v any) (s string, ok bool) {
	defer func() {
		if e := recover(); e != nil {
			if _, is := e.(jsonError); !is {
				panic(e)
			}
			ok = false
		}
	}()
	w := &jsonWriter{}
	switch v := v.(type) {
	case *jsonObject:
		w.object(vm, v)
	case *jsonArray:
		w.array(vm, v)
	}
	return w.out.String(), true
}

// jsonReader is the payload of a JSONTokener.
type jsonReader struct {
	vm  *VM
	in  []uint16
	pos int
}

func (*jsonReader) javaKind() string       { return "JSONTokener" }
func (r *jsonReader) cloneWith(cloner) any { c := *r; return &c }

func newJSONReader(vm *VM, s string) *jsonReader {
	return &jsonReader{vm: vm, in: units(strings.TrimPrefix(s, "\ufeff"))}
}

func (r *jsonReader) where() string {
	return " at character " + strconv.Itoa(r.pos) + " of " + JavaString(r.in)
}

func (r *jsonReader) fail(format string, args ...any) {
	panic(jsonError(fmt.Sprintf(format, args...) + r.where()))
}

func (r *jsonReader) skipLine() {
	for ; r.pos < len(r.in); r.pos++ {
		if r.in[r.pos] == '\r' || r.in[r.pos] == '\n' {
			r.pos++
			return
		}
	}
}

func (r *jsonReader) clean() int {
	for r.pos < len(r.in) {
		c := r.in[r.pos]
		r.pos++
		switch c {
		case '\t', ' ', '\n', '\r':
		case '/':
			if r.pos == len(r.in) {
				return '/'
			}
			switch r.in[r.pos] {
			case '*':
				r.pos++
				end := indexUnits(r.in, []uint16{'*', '/'}, r.pos)
				if end < 0 {
					r.fail("Unterminated comment")
				}
				r.pos = end + 2
			case '/':
				r.pos++
				r.skipLine()
			default:
				return '/'
			}
		case '#':
			r.skipLine()
		default:
			return int(c)
		}
	}
	return -1
}

func (r *jsonReader) value() *Object {
	switch c := r.clean(); c {
	case -1:
		r.fail("End of input")
	case '{':
		return r.object()
	case '[':
		return r.array()
	case '\'', '"':
		return r.vm.str(r.str(uint16(c)))
	}
	r.pos--
	return r.literal()
}

func (r *jsonReader) str(quote uint16) string {
	var out []uint16
	for r.pos < len(r.in) {
		c := r.in[r.pos]
		r.pos++
		if c == quote {
			return JavaString(out)
		}
		if c != '\\' {
			out = append(out, c)
			continue
		}
		if r.pos == len(r.in) {
			r.fail("Unterminated escape sequence")
		}
		c = r.in[r.pos]
		r.pos++
		switch c {
		case 'u':
			if r.pos+4 > len(r.in) {
				r.fail("Unterminated escape sequence")
			}
			hex := JavaString(r.in[r.pos : r.pos+4])
			r.pos += 4
			v, err := strconv.ParseInt(asciiDigits(hex, 16), 16, 32)
			if err != nil {
				r.fail("Invalid escape sequence: %s", hex)
			}
			c = uint16(v)
		case 't':
			c = '\t'
		case 'b':
			c = '\b'
		case 'n':
			c = '\n'
		case 'r':
			c = '\r'
		case 'f':
			c = '\f'
		}
		out = append(out, c)
	}
	r.fail("Unterminated string")
	return ""
}

func (r *jsonReader) to(excluded string) string {
	from, stop := r.pos, units(excluded)
	for ; r.pos < len(r.in); r.pos++ {
		if c := r.in[r.pos]; c == '\r' || c == '\n' || slices.Contains(stop, c) {
			break
		}
	}
	return JavaString(r.in[from:r.pos])
}

func (r *jsonReader) literal() *Object {
	s := r.to("{}[]/\\:,=;# \t\f")
	switch {
	case s == "":
		r.fail("Expected literal value")
	case equalFold(s, "null"):
		return r.vm.jsonNull()
	case equalFold(s, "true"):
		return NewBox(r.vm, true)
	case equalFold(s, "false"):
		return NewBox(r.vm, false)
	}
	if !strings.Contains(s, ".") {
		n, base := s, 10
		if strings.HasPrefix(n, "0x") || strings.HasPrefix(n, "0X") {
			n, base = n[2:], 16
		} else if strings.HasPrefix(n, "0") && len(n) > 1 {
			n, base = n[1:], 8
		}
		if v, err := strconv.ParseInt(asciiDigits(n, base), base, 64); err == nil {
			if v == int64(int32(v)) {
				return NewBox(r.vm, int32(v))
			}
			return NewBox(r.vm, v)
		}
	}
	if d, ok := r.vm.parseDouble(s); ok {
		return NewBox(r.vm, d)
	}
	return r.vm.str(s)
}

// parseDouble is Double.valueOf that says whether it threw.
func (vm *VM) parseDouble(s string) (d float64, ok bool) {
	ref := vm.Box(vm.str(s))
	defer vm.Release(ref)
	vm.Ask(func() {
		d, ok = (&call{vm: vm, args: NewVaList(vm, []uint64{uint64(uint32(ref))})}).parseFloating(64)
	})
	return d, ok
}

func (r *jsonReader) object() *Object {
	j := newJSON(r.vm)
	done := func() *Object { return r.vm.object("org/json/JSONObject", j) }
	if c := r.clean(); c == '}' {
		return done()
	} else if c != -1 {
		r.pos--
	}
	for {
		n := r.value()
		name, ok := n.Value.(string)
		if !ok {
			r.fail("Names must be strings, but %s is of type %s", r.vm.text(n), strings.ReplaceAll(n.Class.Name, "/", "."))
		}
		if c := r.clean(); c != ':' && c != '=' {
			r.fail("Expected ':' after %s", name)
		}
		if r.pos < len(r.in) && r.in[r.pos] == '>' {
			r.pos++
		}
		v := r.value()
		checkNumber(v)
		j.put(name, v)
		switch r.clean() {
		case '}':
			return done()
		case ';', ',':
		default:
			r.fail("Unterminated object")
		}
	}
}

func (r *jsonReader) array() *Object {
	j := &jsonArray{}
	done := func() *Object { return r.vm.object("org/json/JSONArray", j) }
	trailing := false
	for {
		switch r.clean() {
		case -1:
			r.fail("Unterminated array")
		case ']':
			if trailing {
				j.values = append(j.values, nil)
			}
			return done()
		case ',', ';':
			j.values = append(j.values, nil)
			trailing = true
			continue
		default:
			r.pos--
		}
		j.values = append(j.values, r.value())
		switch r.clean() {
		case ']':
			return done()
		case ',', ';':
			trailing = true
		default:
			r.fail("Unterminated array")
		}
	}
}

// jsonWrap is JSONObject.wrap.
func (vm *VM) jsonWrap(o *Object) *Object {
	if o == nil {
		return vm.jsonNull()
	}
	array := func(items []*Object) *Object {
		j := &jsonArray{}
		for _, x := range items {
			j.values = append(j.values, vm.jsonWrap(x))
		}
		return vm.object("org/json/JSONArray", j)
	}
	switch v := o.Value.(type) {
	case *jsonObject, *jsonArray, jsonNull, bool, int8, uint16, float64, float32, int32, int64, int16, string:
		return o
	case *Map:
		if !v.set {
			j := newJSON(vm)
			for _, e := range v.ordered() {
				if e.Key == nil {
					return nil
				}
				name, ok := e.Key.Value.(string)
				if !ok {
					return nil
				}
				j.put(name, vm.jsonWrap(e.Value))
			}
			return vm.object("org/json/JSONObject", j)
		}
	}
	if items, ok := vm.itemsOf(o); ok {
		return array(items)
	}
	if s, ok := slotsOf(o.Value); ok {
		items := make([]*Object, s.n)
		for i := range items {
			items[i] = NewBox(vm, s.get(i))
		}
		return array(items)
	}
	if o.Class != nil && strings.HasPrefix(o.Class.Name, "java/") {
		return vm.str(vm.text(o))
	}
	return nil
}

func init() {
	const (
		S  = "Ljava/lang/String;"
		O  = "Ljava/lang/Object;"
		JO = "Lorg/json/JSONObject;"
		JA = "Lorg/json/JSONArray;"
		JT = "Lorg/json/JSONTokener;"
		JS = "Lorg/json/JSONStringer;"
		ex = "org/json/JSONException"
	)
	json := func(f javaFunc) javaFunc {
		return func(c *call) (r any) {
			defer func() {
				if e := recover(); e != nil {
					why, is := e.(jsonError)
					if !is {
						panic(e)
					}
					r = c.throwf(ex, "%s", string(why))
				}
			}()
			return f(c)
		}
	}
	typeName := func(o *Object) string {
		if o.Class == nil {
			return "java.lang.Object"
		}
		return strings.ReplaceAll(o.Class.Name, "/", ".")
	}
	// The conversions of a value; nil if there is none.
	toBool := func(vm *VM, o *Object) any {
		if o != nil {
			switch v := o.Value.(type) {
			case bool:
				return v
			case string:
				if equalFold(v, "true") {
					return true
				} else if equalFold(v, "false") {
					return false
				}
			}
		}
		return nil
	}
	number := func(vm *VM, o *Object) (float64, int64, bool) {
		if o != nil {
			if s, ok := o.Value.(string); ok {
				d, ok := vm.parseDouble(s)
				return d, truncate(d), ok
			}
		}
		return numberOf(o)
	}
	toDouble := func(vm *VM, o *Object) any {
		if d, _, ok := number(vm, o); ok {
			return d
		}
		return nil
	}
	toInt := func(vm *VM, o *Object) any {
		d, i, ok := number(vm, o)
		if !ok {
			return nil
		}
		switch o.Value.(type) {
		case string, float32, float64:
			return int32(truncateInt(d))
		}
		return int32(i)
	}
	toLong := func(vm *VM, o *Object) any {
		if _, i, ok := number(vm, o); ok {
			return i
		}
		return nil
	}
	toString := func(vm *VM, o *Object) any {
		if o == nil {
			return nil
		}
		return vm.str(vm.text(o))
	}
	as := func(array bool) func(vm *VM, o *Object) any {
		return func(_ *VM, o *Object) any {
			if o != nil {
				_, isArray := o.Value.(*jsonArray)
				_, isObject := o.Value.(*jsonObject)
				if array && isArray || !array && isObject {
					return o
				}
			}
			return nil
		}
	}

	// ---- what JSONObject and JSONArray have both, by name and by index
	obj := func(c *call) *jsonObject { return c.recv.Value.(*jsonObject) }
	arr := func(c *call) *jsonArray { return c.recv.Value.(*jsonArray) }
	strOr := func(c *call, i int) (string, bool) {
		o := c.obj(i)
		if o == nil {
			return "", false
		}
		return c.str(i), true
	}
	at := func(c *call, byName bool) *Object { // opt
		if byName {
			if n, ok := strOr(c, 0); ok {
				return obj(c).get(n)
			}
			return nil
		}
		if i := c.int(0); i >= 0 && i < len(arr(c).values) {
			return arr(c).values[i]
		}
		return nil
	}
	need := func(c *call, byName bool) *Object { // get
		o := at(c, byName)
		if o != nil {
			return o
		}
		if byName {
			n, ok := strOr(c, 0)
			if !ok {
				n = "null"
			}
			jsonFail("No value for %s", n)
		}
		if i, n := c.int(0), len(arr(c).values); i < 0 || i >= n {
			jsonFail("Index %d out of range [0..%d)", i, n)
		} else {
			jsonFail("Value at %d is null.", i)
		}
		return nil
	}
	for kind, byName := range map[string]bool{"JSONObject": true, "JSONArray": false} {
		K := "I"
		if byName {
			K = S
		}
		m := map[string]javaFunc{
			"opt(" + K + ")" + O: func(c *call) any { return at(c, byName) },
			"get(" + K + ")" + O: json(func(c *call) any { return need(c, byName) }),
			"isNull(" + K + ")Z": func(c *call) any { o := at(c, byName); return o == nil || o == c.vm.jsonNull() },
		}
		for name, t := range map[string]struct {
			sig, what string
			none      any
			convert   func(vm *VM, o *Object) any
		}{
			"Boolean": {"Z", "boolean", false, toBool}, "Double": {"D", "double", math.NaN(), toDouble}, "Int": {"I", "int", int32(0), toInt},
			"Long": {"J", "long", int64(0), toLong}, "String": {S, "String", "", toString}, "JSONArray": {JA, "JSONArray", nil, as(true)}, "JSONObject": {JO, "JSONObject", nil, as(false)},
		} {
			m["get"+name+"("+K+")"+t.sig] = json(func(c *call) any {
				o := need(c, byName)
				if r := t.convert(c.vm, o); r != nil {
					return r
				}
				where := strconv.Itoa(c.int(0))
				if byName {
					where = c.str(0)
				}
				jsonFail("Value %s at %s of type %s cannot be converted to %s", c.vm.text(o), where, typeName(o), t.what)
				return nil
			})
			m["opt"+name+"("+K+")"+t.sig] = func(c *call) any {
				if r := t.convert(c.vm, at(c, byName)); r != nil {
					return r
				}
				if s, ok := t.none.(string); ok {
					return c.vm.str(s)
				}
				return t.none
			}
			if t.none != nil {
				m["opt"+name+"("+K+t.sig+")"+t.sig] = func(c *call) any {
					if r := t.convert(c.vm, at(c, byName)); r != nil {
						return r
					}
					if get := primitives[t.sig]; get != nil {
						return get(c, 1)
					}
					return c.obj(1)
				}
			}
		}
		// put: a primitive becomes a box
		put := func(c *call, v *Object, check bool) any {
			if check {
				checkNumber(v)
			}
			if byName {
				n, ok := strOr(c, 0)
				if v == nil {
					if ok {
						obj(c).remove(n)
					}
					return c.recv
				}
				if !ok {
					jsonFail("Names must be non-null")
				}
				obj(c).put(n, v)
				return c.recv
			}
			i := c.int(0)
			if c.unknown = i > maxBigBits; c.unknown {
				return nil
			}
			for len(arr(c).values) <= i {
				arr(c).values = append(arr(c).values, nil)
			}
			if i < 0 {
				if !c.vm.modern() {
					return c.arrayIndex(i, len(arr(c).values))
				}
				return c.throwf(exBounds, "Index %d out of bounds for length %d", i, len(arr(c).values))
			}
			arr(c).values[i] = v
			return c.recv
		}
		for _, p := range []string{"Z", "D", "I", "J"} {
			m["put("+K+p+")Lorg/json/"+kind+";"] = json(func(c *call) any {
				if byName && c.obj(0) == nil {
					jsonFail("Names must be non-null")
				}
				return put(c, NewBox(c.vm, primitives[p](c, 1)), true)
			})
		}
		m["put("+K+O+")Lorg/json/"+kind+";"] = json(func(c *call) any { return put(c, c.obj(1), true) })
		define(kind, m)
	}

	// ---- JSONObject
	made := func(c *call, o *Object, what string) any {
		switch v := o.Value.(type) {
		case *jsonObject:
			if what == "JSONObject" {
				return v
			}
		case *jsonArray:
			if what == "JSONArray" {
				return v
			}
		}
		jsonFail("Value %s of type %s cannot be converted to %s", c.vm.text(o), typeName(o), what)
		return nil
	}
	parse := func(what string) javaFunc {
		return json(func(c *call) any {
			if c.obj(0) == nil {
				c.null = true
				return nil
			}
			if r, ok := c.obj(0).Value.(*jsonReader); ok {
				return made(c, r.value(), what)
			}
			s := c.str(0)
			if c.threw() {
				return nil
			}
			return made(c, newJSONReader(c.vm, s).value(), what)
		})
	}
	defineStatic("org/json/JSONObject", map[string]javaFunc{
		"<init>()V":           func(c *call) any { return newJSON(c.vm) },
		"<init>(" + S + ")V":  parse("JSONObject"),
		"<init>(" + JT + ")V": parse("JSONObject"),
		"<init>(Ljava/util/Map;)V": func(c *call) any {
			m, j := c.aMap(0), newJSON(c.vm)
			if c.threw() {
				return nil
			}
			for _, e := range m.ordered() {
				if e.Key == nil {
					return c.throwf("java/lang/NullPointerException", "key == null")
				}
				n, ok := e.Key.Value.(string)
				if !ok {
					return c.badCast(e.Key, c.vm.str(""))
				}
				j.put(n, c.vm.jsonWrap(e.Value))
			}
			return j
		},
		"<init>(" + JO + "[" + S + ")V": func(c *call) any {
			j, names := newJSON(c.vm), c.items(1)
			if c.obj(0) == nil {
				c.null = true
			}
			if c.threw() {
				return nil
			}
			from, ok := c.obj(0).Value.(*jsonObject)
			if c.unknown = !ok; !ok {
				return nil
			}
			for _, n := range names {
				if n == nil {
					continue
				}
				s, _ := n.Value.(string)
				if v := from.get(s); v != nil {
					j.put(s, v)
				}
			}
			return j
		},
		"numberToString(Ljava/lang/Number;)" + S: json(func(c *call) any {
			if c.obj(0) == nil {
				jsonFail("Number must be non-null")
			}
			return c.vm.str(c.vm.jsonNumber(c.obj(0)))
		}),
		"quote(" + S + ")" + S: func(c *call) any {
			w := &jsonWriter{}
			if c.obj(0) == nil {
				return c.vm.str(`""`)
			}
			w.str(c.str(0))
			return c.vm.str(w.out.String())
		},
		"wrap(" + O + ")" + O: func(c *call) any { return c.vm.jsonWrap(c.obj(0)) },
	})
	pretty := json(func(c *call) any {
		w := &jsonWriter{pretty: true}
		if c.int(0) < 0 {
			return c.throwf("java/lang/NegativeArraySizeException", "%d", c.int(0))
		}
		w.indent = strings.Repeat(" ", min(c.int(0), 1000))
		switch v := c.recv.Value.(type) {
		case *jsonObject:
			w.object(c.vm, v)
		case *jsonArray:
			w.array(c.vm, v)
		}
		return c.vm.str(w.out.String())
	})
	text := func(c *call) any {
		if s, ok := c.vm.jsonText(c.recv.Value); ok {
			return c.vm.str(s)
		}
		return nil
	}
	gather := func(accumulate bool) javaFunc {
		return json(func(c *call) any {
			n, ok := strOr(c, 0)
			if !ok {
				jsonFail("Names must be non-null")
			}
			v, cur := c.obj(1), obj(c).get(n)
			if accumulate && cur == nil {
				if v == nil {
					obj(c).remove(n)
					return c.recv
				}
				checkNumber(v)
				obj(c).put(n, v)
				return c.recv
			}
			if cur == nil {
				cur = c.vm.object("org/json/JSONArray", &jsonArray{})
				obj(c).put(n, cur)
			}
			a, isArray := cur.Value.(*jsonArray)
			if !isArray {
				if !accumulate {
					jsonFail("Key %s is not a JSONArray", n)
				}
				checkNumber(cur)
				a = &jsonArray{values: []*Object{cur}}
				checkNumber(v)
				obj(c).put(n, c.vm.object("org/json/JSONArray", a))
			}
			checkNumber(v)
			a.values = append(a.values, v)
			return c.recv
		})
	}
	define("JSONObject", map[string]javaFunc{
		"length()I": func(c *call) any { return int32(obj(c).m().size()) },
		"has(" + S + ")Z": func(c *call) any {
			n, ok := strOr(c, 0)
			return ok && obj(c).has(n)
		},
		"remove(" + S + ")" + O: func(c *call) any {
			if n, ok := strOr(c, 0); ok {
				return obj(c).remove(n)
			}
			return nil
		},
		"putOpt(" + S + O + ")" + JO: func(c *call) any {
			if c.obj(0) == nil || c.obj(1) == nil {
				return c.recv
			}
			return methods["JSONObject.put("+S+O+")"+JO](c)
		},
		"accumulate(" + S + O + ")" + JO: gather(true),
		"append(" + S + O + ")" + JO:     gather(false),
		"keys()Ljava/util/Iterator;":     func(c *call) any { return c.iterate(c.vm.object("java/util/Set", &View{obj(c).pairs, viewKeys})) },
		"keySet()Ljava/util/Set;":        func(c *call) any { return c.vm.object("java/util/Set", &View{obj(c).pairs, viewKeys}) },
		"names()" + JA: func(c *call) any {
			if obj(c).m().size() == 0 {
				return nil
			}
			return c.vm.object("org/json/JSONArray", &jsonArray{obj(c).m().keys()})
		},
		"toJSONArray(" + JA + ")" + JA: func(c *call) any {
			o := c.obj(0)
			if o == nil {
				return nil
			}
			a, ok := o.Value.(*jsonArray)
			if c.unknown = !ok; !ok || len(a.values) == 0 {
				return nil
			}
			out := &jsonArray{}
			for _, n := range a.values {
				var v *Object
				if n != nil {
					v = obj(c).get(c.vm.text(n))
				}
				out.values = append(out.values, v)
			}
			return c.vm.object("org/json/JSONArray", out)
		},
		"toString()" + S:  text,
		"toString(I)" + S: pretty,
	})

	// ---- JSONArray
	defineStatic("org/json/JSONArray", map[string]javaFunc{
		"<init>()V":           func(*call) any { return &jsonArray{} },
		"<init>(" + S + ")V":  parse("JSONArray"),
		"<init>(" + JT + ")V": parse("JSONArray"),
		"<init>(Ljava/util/Collection;)V": func(c *call) any {
			if c.obj(0) == nil {
				return &jsonArray{}
			}
			items, j := c.items(0), &jsonArray{}
			for _, o := range items {
				j.values = append(j.values, c.vm.jsonWrap(o))
			}
			return j
		},
		"<init>(" + O + ")V": json(func(c *call) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			if _, ok := slotsOf(o.Value); !ok {
				jsonFail("Not a primitive array: class %s", typeName(o))
			}
			return c.vm.jsonWrap(o).Value
		}),
	})
	for _, p := range []string{"Z", "D", "I", "J", O} {
		methods["JSONArray.put("+p+")"+JA] = json(func(c *call) any {
			v := c.obj(0)
			if get := primitives[p]; get != nil {
				if v = NewBox(c.vm, get(c, 0)); p == "D" {
					checkNumber(v)
				}
			}
			arr(c).values = append(arr(c).values, v)
			return c.recv
		})
	}
	define("JSONArray", map[string]javaFunc{
		"length()I": func(c *call) any { return int32(len(arr(c).values)) },
		"remove(I)" + O: func(c *call) any {
			i := c.int(0)
			if i < 0 || i >= len(arr(c).values) {
				return nil
			}
			old := arr(c).values[i]
			arr(c).values = slices.Delete(slices.Clone(arr(c).values), i, i+1)
			return old
		},
		"toJSONObject(" + JA + ")" + JO: json(func(c *call) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			a, ok := o.Value.(*jsonArray)
			if c.unknown = !ok; !ok {
				return nil
			}
			n, j := min(len(a.values), len(arr(c).values)), newJSON(c.vm)
			if n == 0 {
				return nil
			}
			for i := range n {
				v := arr(c).values[i]
				checkNumber(v)
				if a.values[i] == nil {
					if v != nil {
						jsonFail("Names must be non-null")
					}
				} else if name := c.vm.text(a.values[i]); v == nil {
					j.remove(name)
				} else {
					j.put(name, v)
				}
			}
			return c.vm.object("org/json/JSONObject", j)
		}),
		"join(" + S + ")" + S: json(func(c *call) any {
			w := &jsonWriter{}
			w.open(noScope, "")
			for i, v := range arr(c).values {
				if i > 0 {
					w.out.WriteString(c.vm.text(c.obj(0)))
				}
				w.value(c.vm, v)
			}
			return c.vm.str(w.out.String())
		}),
		"toString()" + S:  text,
		"toString(I)" + S: pretty,
		"equals(" + O + ")Z": func(c *call) any {
			if c.obj(0) == nil {
				return false
			}
			a, ok := c.obj(0).Value.(*jsonArray)
			return ok && slices.EqualFunc(a.values, arr(c).values, javaEquals)
		},
		"hashCode()I": func(c *call) any { return c.vm.hashItems(arr(c).values) },
	})

	// ---- JSONStringer
	statics["org/json/JSONStringer-><init>()V"] = func(*call) any { return &jsonWriter{} }
	w := func(c *call) *jsonWriter { return c.recv.Value.(*jsonWriter) }
	write := func(f func(c *call, w *jsonWriter)) javaFunc {
		return json(func(c *call) any { f(c, w(c)); return c.recv })
	}
	m := map[string]javaFunc{
		"array()" + JS:          write(func(_ *call, w *jsonWriter) { w.open(emptyArray, "[") }),
		"endArray()" + JS:       write(func(_ *call, w *jsonWriter) { w.close(emptyArray, inArray, "]") }),
		"object()" + JS:         write(func(_ *call, w *jsonWriter) { w.open(emptyObject, "{") }),
		"endObject()" + JS:      write(func(_ *call, w *jsonWriter) { w.close(emptyObject, inObject, "}") }),
		"value(" + O + ")" + JS: write(func(c *call, w *jsonWriter) { w.value(c.vm, c.obj(0)) }),
		"key(" + S + ")" + JS: write(func(c *call, w *jsonWriter) {
			if c.obj(0) == nil {
				jsonFail("Names must be non-null")
			}
			w.key(c.str(0))
		}),
		"toString()" + S: func(c *call) any {
			if w(c).out.Len() == 0 {
				return nil
			}
			return c.vm.str(w(c).out.String())
		},
	}
	for _, p := range []string{"Z", "D", "J"} {
		m["value("+p+")"+JS] = write(func(c *call, w *jsonWriter) { w.value(c.vm, NewBox(c.vm, primitives[p](c, 0))) })
	}
	define("JSONStringer", m)

	// ---- JSONTokener
	statics["org/json/JSONTokener-><init>("+S+")V"] = func(c *call) any {
		if c.obj(0) == nil {
			c.unknown = true
			return nil
		}
		return newJSONReader(c.vm, c.str(0))
	}
	statics["org/json/JSONTokener->dehexchar(C)I"] = func(c *call) any {
		if v := uint16(c.int(0)); v < 128 {
			return charDigit(rune(v), 16)
		}
		return int32(-1)
	}
	r := func(c *call) *jsonReader { return c.recv.Value.(*jsonReader) }
	next := func(r *jsonReader) uint16 {
		if r.pos < len(r.in) {
			r.pos++
			return r.in[r.pos-1]
		}
		return 0
	}
	define("JSONTokener", map[string]javaFunc{
		"nextValue()" + O:   json(func(c *call) any { return r(c).value() }),
		"nextString(C)" + S: json(func(c *call) any { return c.vm.str(r(c).str(uint16(c.int(0)))) }),
		"syntaxError(" + S + ")Lorg/json/JSONException;": func(c *call) any {
			return c.vm.object(ex, Exception{c.vm.text(c.obj(0)) + r(c).where()})
		},
		"toString()" + S: func(c *call) any { return c.vm.str(r(c).where()) },
		"more()Z":        func(c *call) any { return r(c).pos < len(r(c).in) },
		"next()C":        func(c *call) any { return next(r(c)) },
		"next(C)C": json(func(c *call) any {
			want, got := uint16(c.int(0)), next(r(c))
			if want != got {
				r(c).fail("Expected %s but was %s", JavaString([]uint16{want}), JavaString([]uint16{got}))
			}
			return got
		}),
		"nextClean()C": json(func(c *call) any { return uint16(max(r(c).clean(), 0)) }),
		"next(I)" + S: json(func(c *call) any {
			n := c.int(0)
			if int(int32(r(c).pos+n)) > len(r(c).in) {
				r(c).fail("%d is out of bounds", n)
			}
			if n < 0 || r(c).pos+n > len(r(c).in) {
				return c.throwf("java/lang/StringIndexOutOfBoundsException", "begin %d, end %d, length %d", r(c).pos, r(c).pos+n, len(r(c).in))
			}
			r(c).pos += n
			return c.vm.str(JavaString(r(c).in[r(c).pos-n : r(c).pos]))
		}),
		"nextTo(" + S + ")" + S: func(c *call) any {
			if c.obj(0) == nil {
				return c.throwf("java/lang/NullPointerException", "excluded == null")
			}
			return c.vm.str(trimJava(r(c).to(c.str(0))))
		},
		"nextTo(C)" + S: func(c *call) any { return c.vm.str(trimJava(r(c).to(JavaString([]uint16{uint16(c.int(0))})))) },
		"skipPast(" + S + ")V": func(c *call) any {
			t := units(c.str(0))
			if c.threw() {
				return nil
			}
			if i := indexUnits(r(c).in, t, r(c).pos); i < 0 {
				r(c).pos = len(r(c).in)
			} else {
				r(c).pos = i + len(t)
			}
			return nil
		},
		"skipTo(C)C": func(c *call) any {
			if i := indexUnits(r(c).in, []uint16{uint16(c.int(0))}, r(c).pos); i >= 0 {
				r(c).pos = i
				return uint16(c.int(0))
			}
			return uint16(0)
		},
		"back()V": func(c *call) any { r(c).pos = max(r(c).pos-1, 0); return nil },
	})
}
