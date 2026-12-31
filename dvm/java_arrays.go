package dvm

import (
	"slices"
	"strings"
)

// primitiveArray makes a Go slice for an array of the type p, "I" for int.
func primitiveArray(p string, n int, at func(i int) any) any {
	switch p {
	case "Z":
		return sliceOf[bool](n, at)
	case "B":
		out := make([]byte, n)
		for i := range out {
			out[i] = byte(at(i).(int8))
		}
		return out
	case "C":
		return sliceOf[uint16](n, at)
	case "S":
		return sliceOf[int16](n, at)
	case "I":
		return sliceOf[int32](n, at)
	case "J":
		return sliceOf[int64](n, at)
	case "F":
		return sliceOf[float32](n, at)
	}
	return sliceOf[float64](n, at)
}

func sliceOf[T any](n int, at func(i int) any) []T {
	out := make([]T, n)
	for i := range out {
		out[i] = at(i).(T)
	}
	return out
}

// ---- java.util.Arrays ------------------------------------------------------

// arrayOf is the Go slice of a primitive array at argument i, of any type.
func (c *call) arrayOf(i int) any {
	o := c.obj(i)
	if o == nil {
		c.null = true
		return nil
	}
	return o.Value
}

// slot is a primitive array seen as a list of Go values.
type slot struct {
	n   int
	get func(i int) any
	set func(i int, v any)
}

func slotsOf(a any) (slot, bool) {
	switch s := a.(type) {
	case []byte:
		return slot{len(s), func(i int) any { return int8(s[i]) }, func(i int, v any) { s[i] = byte(v.(int8)) }}, true
	case []bool:
		return slotOf(s), true
	case []uint16:
		return slotOf(s), true
	case []int16:
		return slotOf(s), true
	case []int32:
		return slotOf(s), true
	case []int64:
		return slotOf(s), true
	case []float32:
		return slotOf(s), true
	case []float64:
		return slotOf(s), true
	case []*Object:
		return slot{len(s), func(i int) any { return s[i] }, func(i int, v any) { s[i], _ = v.(*Object) }}, true
	}
	return slot{}, false
}

func slotOf[T any](s []T) slot {
	return slot{len(s), func(i int) any { return s[i] }, func(i int, v any) { s[i] = v.(T) }}
}

func (vm *VM) hashValue(v any) int32 {
	if o, ok := v.(*Object); ok {
		return vm.hash(o)
	}
	return vm.hash(&Object{Value: v})
}

func equalValues(a, b any) bool {
	if o, ok := a.(*Object); ok {
		p, _ := b.(*Object)
		return javaEquals(o, p)
	}
	r, ok := compareBoxes(a, b)
	return ok && r == 0
}

func (vm *VM) textOfValue(v any) string {
	if o, ok := v.(*Object); ok {
		return vm.text(o)
	}
	return boxText(vm, v)
}

// arrayObject makes an array of the same type as like, of n elements.
func (vm *VM) arrayObject(like *Object, n int) *Object {
	out := &Object{Class: like.Class}
	switch like.Value.(type) {
	case []byte:
		out.Value = make([]byte, n)
	case []bool:
		out.Value = make([]bool, n)
	case []uint16:
		out.Value = make([]uint16, n)
	case []int16:
		out.Value = make([]int16, n)
	case []int32:
		out.Value = make([]int32, n)
	case []int64:
		out.Value = make([]int64, n)
	case []float32:
		out.Value = make([]float32, n)
	case []float64:
		out.Value = make([]float64, n)
	default:
		out.Value = make([]*Object, n)
	}
	return out
}

// deepEquals is Objects.deepEquals.
func deepEquals(vm *VM, a, b *Object) bool {
	if a == nil || b == nil {
		return a == b
	}
	x, ok := slotsOf(a.Value)
	y, ok2 := slotsOf(b.Value)
	if !ok || !ok2 {
		return javaEquals(a, b)
	}
	if a.Class != nil && b.Class != nil && (a.Class.Name[1] == 'L' || a.Class.Name[1] == '[') != (b.Class.Name[1] == 'L' || b.Class.Name[1] == '[') || x.n != y.n {
		return false
	}
	for i := range x.n {
		if o, ok := x.get(i).(*Object); ok {
			if p, _ := y.get(i).(*Object); !deepEquals(vm, o, p) {
				return false
			}
		} else if !equalValues(x.get(i), y.get(i)) {
			return false
		}
	}
	return true
}

func (vm *VM) deepHash(o *Object) int32 {
	if o == nil {
		return 0
	}
	s, ok := slotsOf(o.Value)
	if !ok {
		return vm.hash(o)
	}
	h := int32(1)
	for i := range s.n {
		v := s.get(i)
		if p, isObject := v.(*Object); isObject {
			h = 31*h + vm.deepHash(p)
		} else {
			h = 31*h + vm.hashValue(v)
		}
	}
	return h
}

func (vm *VM) deepText(o *Object, within []*Object) string {
	if o == nil {
		return "null"
	}
	s, ok := slotsOf(o.Value)
	if !ok {
		return vm.text(o)
	}
	if slices.Contains(within, o) {
		return "[...]"
	}
	parts := make([]string, s.n)
	for i := range parts {
		if p, isObject := s.get(i).(*Object); isObject {
			parts[i] = vm.deepText(p, append(within, o))
		} else {
			parts[i] = vm.textOfValue(s.get(i))
		}
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func init() {
	const (
		cls = "java/util/Arrays"
		S   = "Ljava/lang/String;"
		O   = "Ljava/lang/Object;"
		CMP = "Ljava/util/Comparator;"
	)
	// ends checks a range of an array, as rangeCheck does.
	ends := func(c *call, i, n int) (from, to int, ok bool) {
		from, to = c.int(i), c.int(i+1)
		switch {
		case from > to:
			c.throwf(exIllegal, "fromIndex(%d) > toIndex(%d)", from, to)
		case from < 0:
			c.throwf("java/lang/ArrayIndexOutOfBoundsException", "Array index out of range: %d", from)
		case to > n:
			c.throwf("java/lang/ArrayIndexOutOfBoundsException", "Array index out of range: %d", to)
		default:
			return from, to, true
		}
		return 0, 0, false
	}
	array := func(c *call, i int) slot {
		s, ok := slotsOf(c.arrayOf(i))
		c.unknown = c.unknown || !ok && !c.null
		return s
	}
	for _, p := range []string{"Z", "B", "C", "S", "I", "J", "F", "D", O} {
		A := "[" + p
		value := primitives[p]
		if value == nil {
			value = func(c *call, i int) any { return c.obj(i) }
		}
		objects := p == O
		// less compares two elements; what cannot be compared throws.
		order := func(c *call, a, b any, cmp *Comparator) int {
			if objects {
				x, _ := a.(*Object)
				y, _ := b.(*Object)
				return c.compare(cmp, x, y)
			}
			r, _ := compareBoxes(a, b)
			return int(r)
		}
		sorting := func(ranged, compared bool) javaFunc {
			return func(c *call) any {
				s := array(c, 0)
				from, to, cmp := 0, s.n, (*Comparator)(nil)
				if c.threw() {
					return nil
				}
				if ranged {
					var ok bool
					if from, to, ok = ends(c, 1, s.n); !ok {
						return nil
					}
				}
				if compared {
					cmp = c.comparator(c.args.Len() - 1)
				}
				items := make([]any, to-from)
				for i := range items {
					items[i] = s.get(from + i)
				}
				if len(items) > 1 {
					slices.SortStableFunc(items, func(a, b any) int {
						if c.threw() {
							return 0
						}
						return order(c, a, b, cmp)
					})
				}
				if c.threw() {
					return nil
				}
				for i, v := range items {
					s.set(from+i, v)
				}
				return nil
			}
		}
		search := func(ranged, compared bool) javaFunc {
			return func(c *call) any {
				s := array(c, 0)
				from, to, at, cmp := 0, s.n, 1, (*Comparator)(nil)
				if c.threw() {
					return nil
				}
				if ranged {
					var ok bool
					if from, to, ok = ends(c, 1, s.n); !ok {
						return nil
					}
					at = 3
				}
				if compared {
					cmp = c.comparator(at + 1)
				}
				k := value(c, at)
				lo, hi := from, to-1
				for lo <= hi {
					mid := (lo + hi) >> 1
					r := order(c, s.get(mid), k, cmp)
					switch {
					case c.threw():
						return nil
					case r < 0:
						lo = mid + 1
					case r > 0:
						hi = mid - 1
					default:
						return int32(mid)
					}
				}
				return int32(-(lo + 1))
			}
		}
		// two is a pair of arrays, or of parts of them.
		two := func(c *call, ranged bool) (a, b slot, ok bool) {
			at := 1
			if ranged {
				at = 3
			}
			a, b = array(c, 0), array(c, at)
			if c.unknown {
				return
			}
			if !ranged {
				return a, b, !c.null
			}
			cut := func(s slot, i int) (slot, bool) {
				if c.obj(i-1) == nil {
					c.null = true
					return s, false
				}
				c.null = false
				from, to, ok := ends(c, i, s.n)
				return slot{to - from, func(i int) any { return s.get(from + i) }, nil}, ok
			}
			if a, ok = cut(a, 1); ok {
				b, ok = cut(b, 4)
			}
			return a, b, ok
		}
		differ := func(a, b slot, same func(a, b any) bool) int {
			n := min(a.n, b.n)
			for i := range n {
				if !same(a.get(i), b.get(i)) {
					return i
				}
			}
			if a.n == b.n {
				return -1
			}
			return n
		}
		equal := func(ranged bool) javaFunc {
			return func(c *call) any {
				if !ranged && (c.obj(0) == nil || c.obj(1) == nil) {
					return c.obj(0) == c.obj(1)
				}
				a, b, ok := two(c, ranged)
				if !ok {
					return nil
				}
				return a.n == b.n && differ(a, b, equalValues) < 0
			}
		}
		mismatch := func(ranged bool) javaFunc {
			return func(c *call) any {
				a, b, ok := two(c, ranged)
				if !ok {
					return nil
				}
				return int32(differ(a, b, equalValues))
			}
		}
		comparing := func(ranged, plain bool) javaFunc {
			return func(c *call) any {
				if !ranged && (c.obj(0) == nil || c.obj(1) == nil) {
					return b2i(c.obj(0) != nil) - b2i(c.obj(1) != nil)
				}
				a, b, ok := two(c, ranged)
				if !ok {
					return nil
				}
				i := differ(a, b, equalValues)
				if i < 0 || i >= min(a.n, b.n) {
					return int32(a.n - b.n)
				}
				if x, y := a.get(i), b.get(i); plain {
					switch p { // the narrow ones subtract, as numbers without a sign
					case "B", "S":
						return int32(unsigned(x)) - int32(unsigned(y))
					}
					return sign(b2i64(unsigned(x) > unsigned(y)) - b2i64(unsigned(x) < unsigned(y)))
				} else {
					return int32(order(c, x, y, nil))
				}
			}
		}
		fill := func(ranged bool) javaFunc {
			return func(c *call) any {
				s := array(c, 0)
				from, to, at := 0, s.n, 1
				if c.threw() {
					return nil
				}
				if ranged {
					var ok bool
					if from, to, ok = ends(c, 1, s.n); !ok {
						return nil
					}
					at = 3
				}
				for i := from; i < to; i++ {
					s.set(i, value(c, at))
				}
				return nil
			}
		}
		cut := func(ranged bool) javaFunc {
			return func(c *call) any {
				s := array(c, 0)
				from, to := 0, c.int(1)
				if ranged {
					from, to = c.int(1), c.int(2)
				}
				if ranged && from > to {
					c.null = false
					return c.throwf(exIllegal, "%d > %d", from, to)
				}
				if to < 0 && !ranged {
					return c.throwf("java/lang/NegativeArraySizeException", "%d", to)
				}
				if c.unknown = c.unknown || to-from > maxBigBits; c.threw() {
					return nil
				}
				if from < 0 || from > s.n {
					return c.throwf("java/lang/ArrayIndexOutOfBoundsException", "arraycopy: length %d is negative", s.n-from)
				}
				out := c.vm.arrayObject(c.obj(0), to-from)
				t, _ := slotsOf(out.Value)
				for i := from; i < min(to, s.n); i++ {
					t.set(i-from, s.get(i))
				}
				return out
			}
		}
		m := map[string]javaFunc{
			"toString(" + A + ")" + S: func(c *call) any {
				if c.obj(0) == nil {
					return c.vm.str("null")
				}
				s := array(c, 0)
				parts := make([]string, s.n)
				for i := range parts {
					parts[i] = c.vm.textOfValue(s.get(i))
				}
				return c.vm.str("[" + strings.Join(parts, ", ") + "]")
			},
			"hashCode(" + A + ")I": func(c *call) any {
				if c.obj(0) == nil {
					return int32(0)
				}
				s, h := array(c, 0), int32(1)
				for i := range s.n {
					h = 31*h + c.vm.hashValue(s.get(i))
				}
				return h
			},
			"equals(" + A + A + ")Z":            equal(false),
			"equals(" + A + "II" + A + "II)Z":   equal(true),
			"mismatch(" + A + A + ")I":          mismatch(false),
			"mismatch(" + A + "II" + A + "II)I": mismatch(true),
			"fill(" + A + p + ")V":              fill(false),
			"fill(" + A + "II" + p + ")V":       fill(true),
			"copyOf(" + A + "I)" + A:            cut(false),
			"copyOfRange(" + A + "II)" + A:      cut(true),
		}
		if p != "Z" {
			for _, name := range []string{"sort", "parallelSort"} {
				m[name+"("+A+")V"], m[name+"("+A+"II)V"] = sorting(false, false), sorting(true, false)
			}
			m["binarySearch("+A+p+")I"], m["binarySearch("+A+"II"+p+")I"] = search(false, false), search(true, false)
		}
		if objects {
			for _, name := range []string{"sort", "parallelSort"} {
				m[name+"("+A+CMP+")V"], m[name+"("+A+"II"+CMP+")V"] = sorting(false, true), sorting(true, true)
			}
			m["parallelSort([Ljava/lang/Comparable;)V"], m["parallelSort([Ljava/lang/Comparable;II)V"] = sorting(false, false), sorting(true, false)
			m["binarySearch("+A+p+CMP+")I"], m["binarySearch("+A+"II"+p+CMP+")I"] = search(false, true), search(true, true)
			m["compare([Ljava/lang/Comparable;[Ljava/lang/Comparable;)I"] = comparing(false, false)
			m["compare([Ljava/lang/Comparable;II[Ljava/lang/Comparable;II)I"] = comparing(true, false)
			// with a Comparator that says what is equal
			by := func(kind string, ranged bool, answer func(c *call, a, b slot, cmp *Comparator, at int) any) javaFunc {
				return func(c *call) any {
					if x, y := c.obj(0), c.obj(1); !ranged && c.obj(2) != nil && (x == nil || y == nil || x == y) && !(kind == "mismatch" && x == nil) {
						return map[string]any{"equals": x == y, "mismatch": int32(-1), "compare": b2i(x != nil) - b2i(y != nil)}[kind]
					}
					a, b, ok := two(c, ranged)
					cmp := c.comparator(c.args.Len() - 1)
					if kind == "equals" && ok && c.obj(c.args.Len()-1) != nil && a.n != b.n {
						return false
					}
					if c.obj(c.args.Len()-1) == nil {
						c.null = true
					}
					if !ok || c.threw() {
						return nil
					}
					at := differ(a, b, func(x, y any) bool { return c.threw() || order(c, x, y, cmp) == 0 })
					if c.threw() {
						return nil
					}
					return answer(c, a, b, cmp, at)
				}
			}
			for name, answer := range map[string]func(c *call, a, b slot, cmp *Comparator, at int) any{
				"equals(Z":   func(_ *call, a, b slot, _ *Comparator, at int) any { return a.n == b.n && at < 0 },
				"mismatch(I": func(_ *call, _, _ slot, _ *Comparator, at int) any { return int32(at) },
				"compare(I": func(c *call, a, b slot, cmp *Comparator, at int) any {
					if at < 0 || at >= min(a.n, b.n) {
						return int32(a.n - b.n)
					}
					return int32(order(c, a.get(at), b.get(at), cmp))
				},
			} {
				name, result, _ := strings.Cut(name, "(")
				m[name+"("+A+A+CMP+")"+result], m[name+"("+A+"II"+A+"II"+CMP+")"+result] = by(name, false, answer), by(name, true, answer)
			}
			retyped := func(f javaFunc, at int) javaFunc {
				return func(c *call) any {
					r, ok := f(c).(*Object)
					if t := c.obj(at); t == nil {
						c.null = true
					} else if class, isClass := t.Value.(*Class); isClass && ok {
						return &Object{Class: class, Value: r.Value}
					} else if ok {
						c.unknown = true
					}
					return nil
				}
			}
			m["copyOf(["+O+"ILjava/lang/Class;)["+O] = retyped(cut(false), 2)
			m["copyOfRange(["+O+"IILjava/lang/Class;)["+O] = retyped(cut(true), 3)
		} else {
			m["compare("+A+A+")I"], m["compare("+A+"II"+A+"II)I"] = comparing(false, false), comparing(true, false)
			m["compareUnsigned("+A+A+")I"], m["compareUnsigned("+A+"II"+A+"II)I"] = comparing(false, true), comparing(true, true)
		}
		defineStatic(cls, m)
	}
	defineStatic(cls, map[string]javaFunc{
		"asList([" + O + ")Ljava/util/List;": func(c *call) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			items := c.items(0) // the list writes to the array
			return c.vm.object("java/util/List", &List{items: items, kind: fixedSize, array: o.Class.Name})
		},
		"deepHashCode([" + O + ")I":         func(c *call) any { return c.vm.deepHash(c.obj(0)) },
		"deepEquals([" + O + "[" + O + ")Z": func(c *call) any { return deepEquals(c.vm, c.obj(0), c.obj(1)) },
		"deepToString([" + O + ")" + S:      func(c *call) any { return c.vm.str(c.vm.deepText(c.obj(0), nil)) },
	})
}
