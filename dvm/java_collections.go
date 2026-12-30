package dvm

import (
	"math/bits"
	"slices"
	"strings"
)

// Collections, StringTokenizer, BitSet and the atomic classes.

// tokenizer is the payload of a java.util.StringTokenizer.
type tokenizer struct {
	s      []uint16
	delims string
	keep   bool // the delimiters are tokens too
	at     int
}

func (*tokenizer) javaKind() string       { return "StringTokenizer" }
func (t *tokenizer) cloneWith(cloner) any { c := *t; return &c }

func (t *tokenizer) delimiter(i int) (rune, bool) {
	r := codePointAt(t.s, i)
	return r, strings.ContainsRune(t.delims, r)
}

func (t *tokenizer) skip(i int) int {
	for !t.keep && i < len(t.s) {
		r, is := t.delimiter(i)
		if !is {
			break
		}
		i += charCount(r)
	}
	return i
}

func (t *tokenizer) scan(from int) int {
	i := from
	for i < len(t.s) {
		r, is := t.delimiter(i)
		if is {
			if t.keep && i == from {
				i += charCount(r)
			}
			break
		}
		i += charCount(r)
	}
	return i
}

func init() {
	const (
		S = "Ljava/lang/String;"
		O = "Ljava/lang/Object;"
	)
	create := func(c *call) any {
		s := c.str(0)
		if c.threw() {
			return nil
		}
		t := &tokenizer{s: units(s), delims: " \t\n\r\f"}
		if c.args.Len() > 1 {
			if c.obj(1) == nil {
				c.unknown = true // it throws when it is used
				return nil
			}
			t.delims = c.str(1)
		}
		t.keep = c.args.Len() > 2 && c.args.GetBooleanArg(2)
		return t
	}
	defineStatic("java/util/StringTokenizer", map[string]javaFunc{"<init>(" + S + ")V": create, "<init>(" + S + S + ")V": create, "<init>(" + S + S + "Z)V": create})
	self := func(c *call) *tokenizer { return c.recv.Value.(*tokenizer) }
	next := func(c *call) any {
		t := self(c)
		if t.at = t.skip(t.at); t.at >= len(t.s) {
			return c.throwf(exNoElement, "")
		}
		from := t.at
		t.at = t.scan(from)
		return c.vm.str(JavaString(t.s[from:t.at]))
	}
	more := func(c *call) any { return self(c).skip(self(c).at) < len(self(c).s) }
	define("StringTokenizer", map[string]javaFunc{
		"hasMoreTokens()Z": more, "hasMoreElements()Z": more, "nextToken()" + S: next, "nextElement()" + O: next,
		"nextToken(" + S + ")" + S: func(c *call) any {
			d := c.str(0)
			if c.threw() {
				return nil
			}
			self(c).delims = d
			return next(c)
		},
		"countTokens()I": func(c *call) any {
			t, n := self(c), 0
			for i := t.skip(t.at); i < len(t.s); i = t.skip(t.scan(i)) {
				n++
			}
			return int32(n)
		},
	})
}

func init() { // Collections
	const (
		O   = "Ljava/lang/Object;"
		C   = "Ljava/util/Collection;"
		L   = "Ljava/util/List;"
		CMP = "Ljava/util/Comparator;"
		cls = "java/util/Collections"
	)
	list := func(c *call, i int) *List {
		o := c.obj(i)
		if o == nil {
			c.null = true
			return &List{}
		}
		l, ok := o.Value.(*List)
		c.unknown = c.unknown || !ok
		if !ok {
			return &List{}
		}
		return l
	}
	// edit changes the order or the objects of a list, but not its size.
	edit := func(f func(c *call, items []*Object) []*Object) javaFunc {
		return func(c *call) any {
			l := list(c, 0)
			if c.threw() {
				return nil
			}
			items := f(c, slices.Clone(l.all()))
			if c.threw() || slices.Equal(items, l.all()) {
				return nil
			}
			if l.writable(c, false) {
				l.splice(0, len(items), items...)
			}
			return nil
		}
	}
	shuffle := func(random func(c *call) func(n int32) int32) javaFunc {
		return edit(func(c *call, items []*Object) []*Object {
			next := random(c)
			if c.threw() {
				return nil
			}
			for i := len(items); i > 1; i-- {
				j := next(int32(i))
				items[i-1], items[j] = items[j], items[i-1]
			}
			return items
		})
	}
	best := func(sign int) javaFunc {
		return func(c *call) any {
			items, cmp := c.items(0), (*Comparator)(nil)
			if c.args.Len() > 1 {
				cmp = c.comparator(1)
			}
			if c.threw() {
				return nil
			}
			if len(items) == 0 {
				return c.throwf(exNoElement, "")
			}
			r := items[0]
			for _, o := range items[1:] {
				if c.compare(cmp, o, r)*sign > 0 {
					r = o
				}
				if c.threw() {
					return nil
				}
			}
			return r
		}
	}
	search := func(c *call) any {
		items, cmp := c.items(0), (*Comparator)(nil)
		if c.args.Len() > 2 {
			cmp = c.comparator(2)
		}
		if c.threw() {
			return nil
		}
		return c.binarySearch(items, 0, len(items), c.obj(1), cmp)
	}
	same := func(c *call) any { // the wrappers that only check, or lock
		if c.obj(0) == nil {
			c.null = true
			return nil
		}
		return c.obj(0)
	}
	readOnly := func(class string) javaFunc {
		return func(c *call) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			switch v := o.Value.(type) {
			case *List:
				l := &List{base: o, n: -1, kind: readOnlyList}
				if class == "java/util/Collection" {
					l.names = class
				}
				return c.vm.object(class, l)
			case *Map:
				if class != "java/util/Collection" {
					return c.vm.object(class, &Map{vm: c.vm, set: v.set, order: v.order, base: o, readOnly: true})
				}
				return c.vm.object(class, &List{base: o, n: -1, kind: readOnlyList, names: class})
			case *View:
				return c.vm.object(class, &View{c.vm.object("java/util/Map", &Map{vm: c.vm, order: v.m().order, base: v.of, readOnly: true}), v.kind})
			}
			c.unknown = true
			return nil
		}
	}
	empty := func(class, like string) javaFunc {
		return func(c *call) any {
			m := newMap(c.vm, like)
			m.readOnly = true
			return c.vm.object(class, m)
		}
	}
	sub := func(last bool) javaFunc {
		return func(c *call) any {
			a, b := c.items(0), c.items(1)
			if c.threw() {
				return nil
			}
			found := int32(-1)
			for i := 0; i+len(b) <= len(a); i++ {
				if slices.EqualFunc(a[i:i+len(b)], b, func(x, y *Object) bool { return javaEquals(y, x) }) {
					if found = int32(i); !last {
						break
					}
				}
			}
			return found
		}
	}
	m := map[string]javaFunc{
		"sort(" + L + CMP + ")V": func(c *call) any {
			if c.obj(0) == nil {
				c.null = true
				return nil
			}
			return (&call{vm: c.vm, recv: c.obj(0), args: &VaList{vm: c.vm, args: c.args.args[1:]}}).inside(c, methods["List.sort("+CMP+")V"])
		},
		"sort(" + L + ")V": func(c *call) any {
			if c.obj(0) == nil {
				c.null = true
				return nil
			}
			return (&call{vm: c.vm, recv: c.obj(0), args: &VaList{vm: c.vm, args: []uint64{0}}}).inside(c, methods["List.sort("+CMP+")V"])
		},
		"reverse(" + L + ")V": edit(func(_ *call, items []*Object) []*Object { slices.Reverse(items); return items }),
		"shuffle(" + L + "Ljava/util/Random;)V": shuffle(func(c *call) func(n int32) int32 {
			if o := c.obj(1); o != nil {
				if r, ok := o.Value.(*Random); ok {
					return r.intn
				}
			}
			c.unknown = true
			return nil
		}),
		"shuffle(" + L + ")V": shuffle(func(c *call) func(n int32) int32 {
			if c.vm.host.Random == nil {
				c.unknown = true
				return nil
			}
			r, b := &Random{}, make([]byte, 8)
			c.vm.host.Random(b)
			r.setSeed(int64(leUint64(b)))
			return r.intn
		}),
		"swap(" + L + "II)V": func(c *call) any {
			l, i, j := list(c, 0), c.int(1), c.int(2)
			if c.threw() || !l.writable(c, false) || !c.listIndex(l, j, len(l.all()), false) || !c.listIndex(l, i, len(l.all()), false) {
				return nil
			}
			a, b := l.all()[i], l.all()[j]
			l.splice(i, i+1, b)
			l.splice(j, j+1, a)
			return nil
		},
		"fill(" + L + O + ")V": edit(func(c *call, items []*Object) []*Object {
			for i := range items {
				items[i] = c.obj(1)
			}
			return items
		}),
		"copy(" + L + L + ")V": func(c *call) any {
			to, from := list(c, 0), c.items(1)
			if c.threw() {
				return nil
			}
			if len(from) > len(to.all()) {
				return c.throwf("java/lang/IndexOutOfBoundsException", "Source does not fit in dest")
			}
			if len(from) > 0 && to.writable(c, false) {
				to.splice(0, len(from), slices.Clone(from)...)
			}
			return nil
		},
		"rotate(" + L + "I)V": edit(func(c *call, items []*Object) []*Object {
			if len(items) == 0 {
				return items
			}
			n := c.int(1) % len(items)
			if n < 0 {
				n += len(items)
			}
			return slices.Concat(items[len(items)-n:], items[:len(items)-n])
		}),
		"replaceAll(" + L + O + O + ")Z": func(c *call) any {
			l := list(c, 0)
			if c.threw() {
				return nil
			}
			found := false
			for i, o := range l.all() {
				if javaEquals(c.obj(1), o) {
					if !l.writable(c, false) {
						return nil
					}
					l.splice(i, i+1, c.obj(2))
					found = true
				}
			}
			return found
		},
		"min(" + C + ")" + O: best(-1), "min(" + C + CMP + ")" + O: best(-1),
		"max(" + C + ")" + O: best(1), "max(" + C + CMP + ")" + O: best(1),
		"binarySearch(" + L + O + ")I": search, "binarySearch(" + L + O + CMP + ")I": search,
		"indexOfSubList(" + L + L + ")I": sub(false), "lastIndexOfSubList(" + L + L + ")I": sub(true),
		"emptyList()" + L:                             func(c *call) any { return c.vm.fixedList() },
		"emptyMap()Ljava/util/Map;":                   empty("java/util/Map", "java/util/HashMap"),
		"emptySet()Ljava/util/Set;":                   empty("java/util/Set", "java/util/HashSet"),
		"emptySortedSet()Ljava/util/SortedSet;":       empty("java/util/SortedSet", "java/util/TreeSet"),
		"emptyNavigableSet()Ljava/util/NavigableSet;": empty("java/util/NavigableSet", "java/util/TreeSet"),
		"emptySortedMap()Ljava/util/SortedMap;":       empty("java/util/SortedMap", "java/util/TreeMap"),
		"emptyNavigableMap()Ljava/util/NavigableMap;": empty("java/util/NavigableMap", "java/util/TreeMap"),
		"emptyIterator()Ljava/util/Iterator;":         func(c *call) any { return c.iterate(c.vm.fixedList()) },
		"emptyEnumeration()Ljava/util/Enumeration;":   func(c *call) any { return c.vm.object("java/util/Enumeration", &Iterator{}) },
		"emptyListIterator()Ljava/util/ListIterator;": func(c *call) any {
			return c.vm.object("java/util/ListIterator", c.iterate(c.vm.fixedList()).Value)
		},
		"singletonList(" + O + ")" + L: func(c *call) any { return c.vm.fixedList(c.obj(0)) },
		"singleton(" + O + ")Ljava/util/Set;": func(c *call) any {
			m := newMap(c.vm, "java/util/LinkedHashSet")
			m.put(c.obj(0), nil)
			m.readOnly = true
			return c.vm.object("java/util/Set", m)
		},
		"singletonMap(" + O + O + ")Ljava/util/Map;": func(c *call) any {
			m := newMap(c.vm, "java/util/LinkedHashMap")
			m.put(c.obj(0), c.obj(1))
			m.readOnly = true
			return c.vm.object("java/util/Map", m)
		},
		"nCopies(I" + O + ")" + L: func(c *call) any {
			n := c.int(0)
			if n < 0 {
				return c.throwf(exIllegal, "List length = %d", n)
			}
			if c.unknown = n > maxBigBits; c.unknown {
				return nil
			}
			return c.vm.fixedList(slices.Repeat([]*Object{c.obj(1)}, n)...)
		},
		"enumeration(" + C + ")Ljava/util/Enumeration;": func(c *call) any {
			if o := c.aCollection(0); o == nil {
				return nil
			}
			return c.vm.object("java/util/Enumeration", c.iterate(c.obj(0)).Value)
		},
		"list(Ljava/util/Enumeration;)Ljava/util/ArrayList;": func(c *call) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			it, ok := o.Value.(*Iterator)
			if c.unknown = !ok; !ok {
				return nil
			}
			items := it.items[it.at:]
			it.at = len(it.items)
			return NewList(c.vm, items...)
		},
		"frequency(" + C + O + ")I": func(c *call) any {
			n := int32(0)
			for _, o := range c.items(0) {
				n += b2i(javaEquals(c.obj(1), o))
			}
			return n
		},
		"disjoint(" + C + C + ")Z": func(c *call) any {
			a, b := c.items(0), c.items(1)
			for _, o := range a {
				if indexOf(b, o) >= 0 {
					return false
				}
			}
			return true
		},
		"addAll(" + C + "[" + O + ")Z": func(c *call) any {
			to, changed := c.aCollection(0), false
			items := slices.Clone(c.items(1))
			if c.threw() {
				return nil
			}
			for _, o := range items {
				if changed = to.add(c, o) || changed; c.threw() {
					return nil
				}
			}
			return changed
		},
		"newSetFromMap(Ljava/util/Map;)Ljava/util/Set;": func(c *call) any {
			m := c.aMap(0)
			if c.threw() {
				return nil
			}
			if m.size() > 0 {
				return c.throwf(exIllegal, "Map is non-empty")
			}
			s := &Map{vm: c.vm, set: true, order: m.order, identity: m.identity, cmp: m.cmp, index: map[any]*Entry{}}
			return c.vm.object("java/util/Set", s)
		},
		"asLifoQueue(Ljava/util/Deque;)Ljava/util/Queue;": func(c *call) any {
			list(c, 0)
			if c.threw() {
				return nil
			}
			return c.vm.object("java/util/Queue", &List{base: c.obj(0), n: -1, kind: lifoQueue})
		},
	}
	for _, name := range []string{"Collection", "Set", "SortedSet", "NavigableSet", "List", "Map", "SortedMap", "NavigableMap", "Queue"} {
		class := "java/util/" + name
		T := "L" + class + ";"
		types := "Ljava/lang/Class;"
		if strings.HasSuffix(name, "Map") {
			types += types
		}
		if name != "Queue" {
			m["unmodifiable"+name+"("+T+")"+T] = readOnly(class)
			m["synchronized"+name+"("+T+")"+T] = same
		}
		m["checked"+name+"("+T+types+")"+T] = same
	}
	defineStatic(cls, m)
}

// inside runs a method as a part of another, which gets what it did not know.
func (c *call) inside(outer *call, fn javaFunc) any {
	if _, ok := c.recv.Value.(*List); !ok {
		outer.unknown = true
		return nil
	}
	r := fn(c)
	outer.null, outer.unknown = c.null, c.unknown
	return r
}

// binarySearch is that of Arrays and Collections, with the same steps.
func (c *call) binarySearch(items []*Object, from, to int, k *Object, cmp *Comparator) any {
	lo, hi := from, to-1
	for lo <= hi {
		mid := (lo + hi) >> 1
		r := c.compare(cmp, items[mid], k)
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

// ---- BitSet ----------------------------------------------------------------

// bitSet is the payload of a java.util.BitSet.
type bitSet struct {
	w     []uint64
	words int  // there is room for
	fixed bool // the room is what the constructor was asked for
}

func (*bitSet) javaKind() string { return "BitSet" }
func (b *bitSet) cloneWith(cloner) any {
	c := *b
	c.w = slices.Clone(b.w)
	return &c
}
func (b *bitSet) javaText(vm *VM) string {
	var parts []string
	for i := b.next(0, true); i >= 0; i = b.next(i+1, true) {
		parts = append(parts, boxText(vm, int32(i)))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}
func (b *bitSet) javaHash(*VM) int32 {
	h := uint64(1234)
	for i := len(b.w) - 1; i >= 0; i-- {
		h ^= b.w[i] * uint64(i+1)
	}
	return int32(h>>32) ^ int32(h)
}
func (b *bitSet) javaEqual(o any) bool {
	d, ok := o.(*bitSet)
	return ok && slices.Equal(b.w, d.w)
}

func (b *bitSet) trim() {
	for len(b.w) > 0 && b.w[len(b.w)-1] == 0 {
		b.w = b.w[:len(b.w)-1]
	}
	if len(b.w) > b.words {
		b.words, b.fixed = max(2*b.words, len(b.w)), false
	}
}

func (b *bitSet) get(i int) bool { return i>>6 < len(b.w) && b.w[i>>6]>>(i&63)&1 != 0 }

func (b *bitSet) set(i int, on bool) {
	if !on {
		if i>>6 < len(b.w) {
			b.w[i>>6] &^= 1 << (i & 63)
		}
		return
	}
	for len(b.w) <= i>>6 {
		b.w = append(b.w, 0)
	}
	b.w[i>>6] |= 1 << (i & 63)
}

// next is nextSetBit or nextClearBit.
func (b *bitSet) next(i int, on bool) int {
	for ; i < len(b.w)*64; i++ {
		if b.get(i) == on {
			return i
		}
	}
	if on {
		return -1
	}
	return i
}

func (b *bitSet) length() int {
	if len(b.w) == 0 {
		return 0
	}
	return len(b.w)*64 - bits.LeadingZeros64(b.w[len(b.w)-1])
}

func init() {
	const (
		cls = "java/util/BitSet"
		T   = "Ljava/util/BitSet;"
		exI = "java/lang/IndexOutOfBoundsException"
	)
	self := func(c *call) *bitSet { return c.recv.Value.(*bitSet) }
	defineStatic(cls, map[string]javaFunc{
		"<init>()V": func(*call) any { return &bitSet{words: 1} },
		"<init>(I)V": func(c *call) any {
			if c.int(0) < 0 {
				return c.throwf("java/lang/NegativeArraySizeException", "nbits < 0: %d", c.int(0))
			}
			return &bitSet{words: (c.int(0) + 63) / 64, fixed: true}
		},
		"valueOf([J)" + T: func(c *call) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			b := &bitSet{}
			longs, ok := o.Value.([]int64)
			c.unknown = !ok
			for _, v := range longs {
				b.w = append(b.w, uint64(v))
			}
			b.trim()
			b.words = len(b.w)
			return c.vm.object(cls, b)
		},
		"valueOf([B)" + T: func(c *call) any {
			b := &bitSet{}
			for i, v := range c.bytes(0) {
				if i%8 == 0 {
					b.w = append(b.w, 0)
				}
				b.w[i/8] |= uint64(v) << (i % 8 * 8)
			}
			b.trim()
			b.words = len(b.w)
			return c.vm.object(cls, b)
		},
	})
	index := func(c *call, i int, name string) bool {
		if c.int(i) < 0 {
			c.throwf(exI, "%s < 0: %d", name, c.int(i))
			return false
		}
		c.unknown = c.unknown || c.int(i) > maxBigBits
		return !c.unknown
	}
	one := func(f func(b *bitSet, i int)) javaFunc {
		return func(c *call) any {
			if index(c, 0, "bitIndex") {
				f(self(c), c.int(0))
				self(c).trim()
			}
			return nil
		}
	}
	span := func(c *call) (from, to int, ok bool) {
		from, to = c.int(0), c.int(1)
		switch {
		case from < 0:
			c.throwf(exI, "fromIndex < 0: %d", from)
		case to < 0:
			c.throwf(exI, "toIndex < 0: %d", to)
		case from > to:
			c.throwf(exI, "fromIndex: %d > toIndex: %d", from, to)
		default:
			return from, to, true
		}
		return 0, 0, false
	}
	each := func(f func(c *call, b *bitSet, i int), grows bool) javaFunc {
		return func(c *call) any {
			from, to, ok := span(c)
			if !ok {
				return nil
			}
			if !grows {
				to = min(to, len(self(c).w)*64)
			} else if c.unknown = to > maxBigBits; c.unknown {
				return nil
			}
			for i := from; i < to; i++ {
				f(c, self(c), i)
			}
			self(c).trim()
			return nil
		}
	}
	with := func(f func(a, b uint64) uint64) javaFunc {
		return func(c *call) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			d, ok := o.Value.(*bitSet)
			if c.unknown = !ok; !ok {
				return nil
			}
			b := self(c)
			out := make([]uint64, max(len(b.w), len(d.w)))
			at := func(w []uint64, i int) uint64 {
				if i < len(w) {
					return w[i]
				}
				return 0
			}
			for i := range out {
				out[i] = f(at(b.w, i), at(d.w, i))
			}
			b.w = out
			b.trim()
			return nil
		}
	}
	find := func(on bool) javaFunc {
		return func(c *call) any {
			if c.int(0) < 0 {
				return c.throwf(exI, "fromIndex < 0: %d", c.int(0))
			}
			return int32(self(c).next(c.int(0), on))
		}
	}
	previous := func(on bool) javaFunc {
		return func(c *call) any {
			i := c.int(0)
			if i < -1 {
				return c.throwf(exI, "fromIndex < -1: %d", i)
			}
			if on {
				i = min(i, len(self(c).w)*64-1)
			}
			for ; i >= 0 && self(c).get(i) != on; i-- {
			}
			return int32(i)
		}
	}
	define("BitSet", map[string]javaFunc{
		"set(I)V":   one(func(b *bitSet, i int) { b.set(i, true) }),
		"clear(I)V": one(func(b *bitSet, i int) { b.set(i, false) }),
		"flip(I)V":  one(func(b *bitSet, i int) { b.set(i, !b.get(i)) }),
		"set(IZ)V": func(c *call) any {
			if index(c, 0, "bitIndex") {
				self(c).set(c.int(0), c.args.GetBooleanArg(1))
				self(c).trim()
			}
			return nil
		},
		"set(II)V":   each(func(_ *call, b *bitSet, i int) { b.set(i, true) }, true),
		"set(IIZ)V":  each(func(c *call, b *bitSet, i int) { b.set(i, c.args.GetBooleanArg(2)) }, true),
		"clear(II)V": each(func(_ *call, b *bitSet, i int) { b.set(i, false) }, false),
		"flip(II)V":  each(func(_ *call, b *bitSet, i int) { b.set(i, !b.get(i)) }, true),
		"clear()V":   func(c *call) any { self(c).w = nil; return nil },
		"get(I)Z": func(c *call) any {
			if c.int(0) < 0 {
				return c.throwf(exI, "bitIndex < 0: %d", c.int(0))
			}
			return self(c).get(c.int(0))
		},
		"get(II)" + T: func(c *call) any {
			from, to, ok := span(c)
			if !ok {
				return nil
			}
			out, b := &bitSet{}, self(c)
			for i := from; i < min(to, len(b.w)*64); i++ {
				if b.get(i) {
					out.set(i-from, true)
				}
			}
			if n := min(to, b.length()) - from; n > 0 {
				out.words = max((n+63)/64, len(out.w))
			}
			return c.vm.object(cls, out)
		},
		"nextSetBit(I)I": find(true), "nextClearBit(I)I": find(false),
		"previousSetBit(I)I": previous(true), "previousClearBit(I)I": previous(false),
		"length()I":  func(c *call) any { return int32(self(c).length()) },
		"size()I":    func(c *call) any { return int32(self(c).words * 64) },
		"isEmpty()Z": func(c *call) any { return len(self(c).w) == 0 },
		"cardinality()I": func(c *call) any {
			n := 0
			for _, w := range self(c).w {
				n += bits.OnesCount64(w)
			}
			return int32(n)
		},
		"intersects(" + T + ")Z": func(c *call) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			d, ok := o.Value.(*bitSet)
			if c.unknown = !ok; !ok {
				return nil
			}
			for i, w := range d.w {
				if i < len(self(c).w) && self(c).w[i]&w != 0 {
					return true
				}
			}
			return false
		},
		"and(" + T + ")V":    with(func(a, b uint64) uint64 { return a & b }),
		"or(" + T + ")V":     with(func(a, b uint64) uint64 { return a | b }),
		"xor(" + T + ")V":    with(func(a, b uint64) uint64 { return a ^ b }),
		"andNot(" + T + ")V": with(func(a, b uint64) uint64 { return a &^ b }),
		"toLongArray()[J": func(c *call) any {
			out := make([]int64, len(self(c).w))
			for i, w := range self(c).w {
				out[i] = int64(w)
			}
			return c.vm.object("[J", out)
		},
		"toByteArray()[B": func(c *call) any {
			out := make([]byte, (self(c).length()+7)/8)
			for i := range out {
				out[i] = byte(self(c).w[i/8] >> (i % 8 * 8))
			}
			return c.vm.byteArray(out)
		},
		"clone()Ljava/lang/Object;": func(c *call) any {
			if b := self(c); !b.fixed {
				b.words = len(b.w)
			}
			return c.vm.object(cls, self(c).cloneWith(nil))
		},
	})
}

// ---- java.util.concurrent.atomic -------------------------------------------

// atomicBox is the payload of an AtomicInteger, AtomicLong, AtomicBoolean or
// AtomicReference: a Go value of the type.
type atomicBox struct {
	name string // "AtomicInteger"
	v    any
}

func (a *atomicBox) javaKind() string       { return a.name }
func (a *atomicBox) cloneWith(c cloner) any { return &atomicBox{a.name, c.payload(a.v)} }

func init() {
	for name, p := range map[string]string{"Integer": "I", "Long": "J", "Boolean": "Z", "Reference": "Ljava/lang/Object;"} {
		cls := "java/util/concurrent/atomic/Atomic" + name
		get := primitives[p]
		if get == nil {
			get = func(c *call, i int) any { return c.obj(i) }
		}
		zero := map[string]any{"I": int32(0), "J": int64(0), "Z": false}[p]
		if zero == nil {
			zero = (*Object)(nil)
		}
		defineStatic(cls, map[string]javaFunc{
			"<init>()V":          func(*call) any { return &atomicBox{"Atomic" + name, zero} },
			"<init>(" + p + ")V": func(c *call) any { return &atomicBox{"Atomic" + name, get(c, 0)} },
		})
		box := func(c *call) *atomicBox { return c.recv.Value.(*atomicBox) }
		read := func(c *call) any { return box(c).v }
		write := func(c *call) any { box(c).v = get(c, 0); return nil }
		cas := func(c *call) (old any, ok bool) {
			old = box(c).v
			if ok = old == get(c, 0); ok {
				box(c).v = get(c, 1)
			}
			return old, ok
		}
		m := map[string]javaFunc{
			"getAndSet(" + p + ")" + p: func(c *call) any { old := box(c).v; box(c).v = get(c, 0); return old },
			"toString()Ljava/lang/String;": func(c *call) any {
				if o, ok := box(c).v.(*Object); ok {
					return c.vm.str(c.vm.text(o))
				}
				return c.vm.str(boxText(c.vm, box(c).v))
			},
		}
		for _, n := range []string{"get", "getPlain", "getOpaque", "getAcquire"} {
			m[n+"()"+p] = read
		}
		for _, n := range []string{"set", "setPlain", "setOpaque", "setRelease", "lazySet"} {
			m[n+"("+p+")V"] = write
		}
		for _, n := range []string{"compareAndSet", "weakCompareAndSet", "weakCompareAndSetPlain", "weakCompareAndSetVolatile", "weakCompareAndSetAcquire", "weakCompareAndSetRelease"} {
			m[n+"("+p+p+")Z"] = func(c *call) any { _, ok := cas(c); return ok }
		}
		for _, n := range []string{"compareAndExchange", "compareAndExchangeAcquire", "compareAndExchangeRelease"} {
			m[n+"("+p+p+")"+p] = func(c *call) any { old, _ := cas(c); return old }
		}
		if p == "I" || p == "J" {
			plus := func(v any, n int64) any {
				if x, ok := v.(int32); ok {
					return x + int32(n)
				}
				return v.(int64) + n
			}
			arg := func(c *call) int64 {
				if p == "I" {
					return int64(c.int(0))
				}
				return c.long(0)
			}
			step := func(args string, by func(c *call) int64, before, after string) {
				m[before+"("+args+")"+p] = func(c *call) any { old := box(c).v; box(c).v = plus(old, by(c)); return old }
				m[after+"("+args+")"+p] = func(c *call) any { box(c).v = plus(box(c).v, by(c)); return box(c).v }
			}
			step("", func(*call) int64 { return 1 }, "getAndIncrement", "incrementAndGet")
			step("", func(*call) int64 { return -1 }, "getAndDecrement", "decrementAndGet")
			step(p, arg, "getAndAdd", "addAndGet")
			for _, sig := range []string{"byteValue()B", "shortValue()S", "intValue()I", "longValue()J", "floatValue()F", "doubleValue()D"} {
				m[sig] = func(c *call) any {
					return methods["Box."+sig](&call{vm: c.vm, recv: &Object{Value: box(c).v}, args: c.args})
				}
			}
		}
		define("Atomic"+name, m)
	}
}
