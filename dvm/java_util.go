package dvm

import (
	"crypto/md5"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"math/bits"
	"slices"
	"strings"
	"time"
)

// ---- collections -----------------------------------------------------------

// List is the payload of a java.util.List.
type List struct{ items []*Object }

func (l *List) cloneWith(c cloner) any { return &List{c.payload(l.items).([]*Object)} }

// Entry is a Map.Entry.
type Entry struct{ Key, Value *Object }

func (e *Entry) cloneWith(c cloner) any { return &Entry{c.object(e.Key), c.object(e.Value)} }

// Iterator walks a snapshot of a collection.
type Iterator struct {
	items []*Object
	at    int
}

func (it *Iterator) cloneWith(c cloner) any {
	return &Iterator{c.payload(it.items).([]*Object), it.at}
}

type mapOrder int

const (
	hashOrder   mapOrder = iota // HashMap, ConcurrentHashMap, HashSet
	insertOrder                 // LinkedHashMap, LinkedHashSet
	keyOrder                    // TreeMap, TreeSet
)

// Map is the payload of a java.util.Map, or of a Set (its keys). It is walked in
// the order the real class would use: a signature made by walking a HashMap
// depends on it.
type Map struct {
	vm      *VM
	set     bool
	order   mapOrder
	entries []*Entry // in insertion order
	index   map[any]*Entry
	table   int // HashMap: number of buckets, 0 until the first entry
	initial int // HashMap: buckets asked for in the constructor
}

func newMap(vm *VM, class string) *Map {
	m := &Map{vm: vm, set: strings.HasSuffix(class, "Set"), index: map[any]*Entry{}}
	switch {
	case strings.Contains(class, "/Linked"):
		m.order = insertOrder
	case strings.Contains(class, "/Tree"):
		m.order = keyOrder
	}
	return m
}

func (m *Map) cloneWith(c cloner) any {
	cp := *m
	cp.index = make(map[any]*Entry, len(m.entries))
	cp.entries = make([]*Entry, len(m.entries))
	for i, e := range m.entries {
		cp.entries[i] = c.entry(e)
		cp.index[mapKey(cp.entries[i].Key)] = cp.entries[i]
	}
	return &cp
}

// mapKey is a Go map key such that two are equal when the objects are.
func mapKey(o *Object) any {
	if o == nil {
		return nil
	}
	switch v := o.Value.(type) {
	case string, int32, int64, int16, int8, uint16, bool, File, UUID, *Class:
		return v
	}
	return o
}

func (m *Map) find(k *Object) *Entry {
	if e := m.index[mapKey(k)]; e != nil {
		return e
	}
	if k != nil {
		switch k.Value.(type) {
		case *List, *Map, *Entry, float32, float64: // equal by content
			for _, e := range m.entries {
				if javaEquals(e.Key, k) {
					return e
				}
			}
		}
	}
	return nil
}

func tableSizeFor(n int) int { return 1 << bits.Len(uint(max(n, 1)-1)) }

// reserve sizes the table for n entries at once, as copying another map does.
func (m *Map) reserve(n int) {
	want := tableSizeFor(int(float32(n)/0.75 + 1))
	if m.table == 0 {
		if n > 0 {
			m.initial = max(m.initial, want)
		}
		return
	}
	for n > m.table*3/4 {
		m.table *= 2
	}
}

// put stores the value and returns the one it replaces.
func (m *Map) put(k, v *Object) (old *Object, had bool) {
	if e := m.find(k); e != nil {
		old, e.Value = e.Value, v
		return old, true
	}
	e := &Entry{k, v}
	m.entries = append(m.entries, e)
	m.index[mapKey(k)] = e
	if m.table == 0 {
		if m.table = m.initial; m.table == 0 {
			m.table = 16
		}
	}
	if len(m.entries) > m.table*3/4 {
		m.table *= 2
	}
	return nil, false
}

func (m *Map) remove(k *Object) *Entry {
	e := m.find(k)
	if e != nil {
		delete(m.index, mapKey(e.Key))
		m.entries = slices.DeleteFunc(m.entries, func(x *Entry) bool { return x == e })
	}
	return e
}

// ordered returns the entries in iteration order. In a HashMap that is by bucket,
// and by age within one.
func (m *Map) ordered() []*Entry {
	out := slices.Clone(m.entries)
	switch m.order {
	case hashOrder:
		bucket := func(e *Entry) int {
			h := uint32(m.vm.hash(e.Key))
			return int((h ^ h>>16) & uint32(m.table-1))
		}
		slices.SortStableFunc(out, func(a, b *Entry) int { return bucket(a) - bucket(b) })
	case keyOrder:
		slices.SortStableFunc(out, func(a, b *Entry) int { return compareJava(a.Key, b.Key) })
	}
	return out
}

func (m *Map) keys() []*Object {
	out := make([]*Object, 0, len(m.entries))
	for _, e := range m.ordered() {
		out = append(out, e.Key)
	}
	return out
}

func (m *Map) values() []*Object {
	out := make([]*Object, 0, len(m.entries))
	for _, e := range m.ordered() {
		out = append(out, e.Value)
	}
	return out
}

// compareJava is Comparable.compareTo for strings and boxes; others are equal.
func compareJava(a, b *Object) int {
	if a == nil || b == nil {
		return 0
	}
	if s, ok := a.Value.(string); ok {
		if t, ok := b.Value.(string); ok {
			return int(compareUnits(s, t))
		}
	}
	rank := func(o *Object) (int64, bool) {
		switch v := o.Value.(type) {
		case int32:
			return int64(v), true
		case int64:
			return v, true
		case int16:
			return int64(v), true
		case int8:
			return int64(v), true
		case uint16:
			return int64(v), true
		}
		return 0, false
	}
	x, ok := rank(a)
	y, ok2 := rank(b)
	switch {
	case !ok || !ok2 || x == y:
		return 0
	case x < y:
		return -1
	}
	return 1
}

// NewStringMap makes a java.util.HashMap of strings from alternating keys and
// values, put in the order given.
func NewStringMap(vm *VM, keysAndValues ...string) *Object {
	const class = "java/util/HashMap"
	m := newMap(vm, class)
	for i := 0; i+1 < len(keysAndValues); i += 2 {
		m.put(vm.str(keysAndValues[i]), vm.str(keysAndValues[i+1]))
	}
	return vm.object(class, m)
}

// NewList makes a java.util.ArrayList.
func NewList(vm *VM, items ...*Object) *Object {
	return vm.object("java/util/ArrayList", &List{slices.Clone(items)})
}

// NewBox makes the java.lang object for a Go value: bool, int8, int16, uint16 (a
// char), int32, int64, float32, float64, string or []byte.
func NewBox(vm *VM, v any) *Object {
	class := ""
	switch v.(type) {
	case bool:
		class = "Boolean"
	case int8:
		class = "Byte"
	case int16:
		class = "Short"
	case uint16:
		class = "Character"
	case int32:
		class = "Integer"
	case int64:
		class = "Long"
	case float32:
		class = "Float"
	case float64:
		class = "Double"
	case string:
		class = "String"
	case []byte:
		return vm.byteArray(v.([]byte))
	default:
		return nil
	}
	return vm.object("java/lang/"+class, v)
}

func (c *call) items(i int) []*Object {
	o := c.obj(i)
	if o == nil {
		c.null = true
		return nil
	}
	items, ok := c.vm.itemsOf(o)
	c.unknown = c.unknown || !ok
	return items
}

func (c *call) index(i, length int) (int, bool) {
	n := c.int(i)
	if n < 0 || n >= length {
		why := "Index: %d, Size: %d"
		if c.vm.modern() {
			why = "Index %d out of bounds for length %d"
		}
		c.vm.Throw("java/lang/IndexOutOfBoundsException", fmt.Sprintf(why, n, length))
		return 0, false
	}
	return n, true
}

func init() {
	const O = "Ljava/lang/Object;"
	const S = "Ljava/lang/String;"
	list := func(c *call) *List { return c.recv.Value.(*List) }
	iterator := func(c *call, items []*Object) any {
		return c.vm.object("java/util/Iterator", &Iterator{items: slices.Clone(items)})
	}
	all := func(c *call) []*Object { r, _ := c.vm.itemsOf(c.recv); return r }
	at := func(l []*Object, o *Object) int {
		return slices.IndexFunc(l, func(x *Object) bool { return javaEquals(o, x) })
	}

	for _, cls := range []string{"java/util/ArrayList", "java/util/LinkedList", "java/util/Vector", "java/util/concurrent/CopyOnWriteArrayList"} {
		defineStatic(cls, map[string]javaFunc{
			"<init>()V":                       func(*call) any { return &List{} },
			"<init>(I)V":                      func(*call) any { return &List{} },
			"<init>(Ljava/util/Collection;)V": func(c *call) any { return &List{slices.Clone(c.items(0))} },
		})
	}
	defineStatic("java/util/Arrays", map[string]javaFunc{
		"asList([" + O + ")Ljava/util/List;": func(c *call) any { return NewList(c.vm, c.items(0)...) },
		"toString([B)" + S: func(c *call) any {
			var parts []string
			for _, b := range c.bytes(0) {
				parts = append(parts, fmt.Sprint(int8(b)))
			}
			return c.vm.str("[" + strings.Join(parts, ", ") + "]")
		},
		"equals([B[B)Z": func(c *call) any { return string(c.bytes(0)) == string(c.bytes(1)) },
		"hashCode([B)I": func(c *call) any {
			h := int32(1)
			for _, b := range c.bytes(0) {
				h = 31*h + int32(int8(b))
			}
			return h
		},
		"copyOf([BI)[B": func(c *call) any {
			b, n := c.bytes(0), c.int(1)
			if c.threw() || n < 0 {
				c.unknown = c.unknown || n < 0
				return nil
			}
			out := make([]byte, n)
			copy(out, b)
			return c.vm.byteArray(out)
		},
		"copyOfRange([BII)[B": func(c *call) any {
			b, from, to := c.bytes(0), c.int(1), c.int(2)
			if c.threw() {
				return nil
			}
			if from < 0 || from > len(b) || from > to {
				c.vm.Throw("java/lang/ArrayIndexOutOfBoundsException", fmt.Sprintf("%d > %d", from, to))
				return nil
			}
			out := make([]byte, to-from)
			copy(out, b[from:])
			return c.vm.byteArray(out)
		},
	})
	sortBy := func(c *call) any {
		o := c.obj(0)
		if items := c.items(0); !c.threw() {
			for _, i := range items {
				if i == nil {
					c.null = true
					return nil
				}
				if compareJava(i, i) != 0 || mapKey(i) == any(i) { // not a string or a number
					c.unknown = true
					return nil
				}
			}
			sorted := slices.Clone(items)
			slices.SortStableFunc(sorted, compareJava)
			switch v := o.Value.(type) {
			case *List:
				v.items = sorted
			case []*Object:
				copy(v, sorted)
			default:
				c.unknown = true
			}
		}
		return nil
	}
	statics["java/util/Collections->sort(Ljava/util/List;)V"] = sortBy
	statics["java/util/Arrays->sort(["+O+")V"] = sortBy
	statics["java/util/Collections->enumeration(Ljava/util/Collection;)Ljava/util/Enumeration;"] = func(c *call) any {
		return c.vm.object("java/util/Enumeration", &Iterator{items: slices.Clone(c.items(0))})
	}
	statics["java/util/Collections->emptyList()Ljava/util/List;"] = func(c *call) any { return NewList(c.vm) }
	statics["java/util/Collections->emptyMap()Ljava/util/Map;"] = func(c *call) any { return NewStringMap(c.vm) }

	array := func(c *call) any { return c.vm.object("["+O, slices.Clone(all(c))) }
	define("Collection", map[string]javaFunc{
		"size()I":                        func(c *call) any { return int32(len(all(c))) },
		"isEmpty()Z":                     func(c *call) any { return len(all(c)) == 0 },
		"iterator()Ljava/util/Iterator;": func(c *call) any { return iterator(c, all(c)) },
		"contains(" + O + ")Z":           func(c *call) any { return at(all(c), c.obj(0)) >= 0 },
		"toArray()[" + O:                 array,
		"toArray([" + O + ")[" + O: func(c *call) any {
			r := array(c).(*Object)
			if o := c.obj(0); o != nil {
				r.Class = o.Class
			}
			return r
		},
	})
	define("List", map[string]javaFunc{
		"get(I)" + O: func(c *call) any {
			if i, ok := c.index(0, len(list(c).items)); ok {
				return list(c).items[i]
			}
			return nil
		},
		"set(I" + O + ")" + O: func(c *call) any {
			i, ok := c.index(0, len(list(c).items))
			if !ok {
				return nil
			}
			old := list(c).items[i]
			list(c).items[i] = c.obj(1)
			return old
		},
		"add(" + O + ")Z": func(c *call) any { l := list(c); l.items = append(l.items, c.obj(0)); return true },
		"add(I" + O + ")V": func(c *call) any {
			l := list(c)
			if i, ok := c.index(0, len(l.items)+1); ok {
				l.items = slices.Insert(l.items, i, c.obj(1))
			}
			return nil
		},
		"addAll(Ljava/util/Collection;)Z": func(c *call) any {
			l, more := list(c), c.items(0)
			l.items = append(l.items, more...)
			return len(more) > 0
		},
		"remove(I)" + O: func(c *call) any {
			l := list(c)
			i, ok := c.index(0, len(l.items))
			if !ok {
				return nil
			}
			old := l.items[i]
			l.items = slices.Delete(l.items, i, i+1)
			return old
		},
		"remove(" + O + ")Z": func(c *call) any {
			l := list(c)
			i := at(l.items, c.obj(0))
			if i >= 0 {
				l.items = slices.Delete(l.items, i, i+1)
			}
			return i >= 0
		},
		"indexOf(" + O + ")I": func(c *call) any { return int32(at(list(c).items, c.obj(0))) },
		"clear()V":            func(c *call) any { list(c).items = nil; return nil },
	})
	next := func(c *call) any {
		it := c.recv.Value.(*Iterator)
		if it.at >= len(it.items) {
			c.vm.Throw("java/util/NoSuchElementException", "")
			return nil
		}
		it.at++
		return it.items[it.at-1]
	}
	more := func(c *call) any { it := c.recv.Value.(*Iterator); return it.at < len(it.items) }
	define("Iterator", map[string]javaFunc{"next()" + O: next, "nextElement()" + O: next, "hasNext()Z": more, "hasMoreElements()Z": more})
	define("Entry", map[string]javaFunc{
		"getKey()" + O:   func(c *call) any { return c.recv.Value.(*Entry).Key },
		"getValue()" + O: func(c *call) any { return c.recv.Value.(*Entry).Value },
	})

	for _, cls := range []string{"java/util/HashMap", "java/util/LinkedHashMap", "java/util/TreeMap", "java/util/concurrent/ConcurrentHashMap",
		"java/util/HashSet", "java/util/LinkedHashSet", "java/util/TreeSet"} {
		fill := func(c *call) any {
			m := newMap(c.vm, cls)
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			if m.set {
				items := c.items(0)
				m.initial = max(16, tableSizeFor(int(float32(len(items))/0.75)+1))
				for _, k := range items {
					m.put(k, nil)
				}
				return m
			}
			from, ok := o.Value.(*Map)
			if c.unknown = !ok; ok {
				m.reserve(len(from.entries))
				for _, e := range from.ordered() {
					m.put(e.Key, e.Value)
				}
			}
			return m
		}
		sized := func(c *call) any { m := newMap(c.vm, cls); m.initial = tableSizeFor(c.int(0)); return m }
		defineStatic(cls, map[string]javaFunc{
			"<init>()V":  func(c *call) any { return newMap(c.vm, cls) },
			"<init>(I)V": sized, "<init>(IF)V": sized, "<init>(IFZ)V": sized,
			"<init>(Ljava/util/Map;)V": fill, "<init>(Ljava/util/Collection;)V": fill,
		})
	}
	mp := func(c *call) *Map { return c.recv.Value.(*Map) }
	set := func(c *call, order mapOrder, items []*Object) any { // a copy, in the order of the map
		s := newMap(c.vm, "java/util/LinkedHashSet")
		for _, k := range items {
			s.entries = append(s.entries, &Entry{Key: k})
			s.index[mapKey(k)] = s.entries[len(s.entries)-1]
		}
		return c.vm.object("java/util/Set", s)
	}
	define("Map", map[string]javaFunc{
		"size()I":    func(c *call) any { return int32(len(mp(c).entries)) },
		"isEmpty()Z": func(c *call) any { return len(mp(c).entries) == 0 },
		"get(" + O + ")" + O: func(c *call) any {
			if e := mp(c).find(c.obj(0)); e != nil {
				return e.Value
			}
			return nil
		},
		"getOrDefault(" + O + O + ")" + O: func(c *call) any {
			if e := mp(c).find(c.obj(0)); e != nil {
				return e.Value
			}
			return c.obj(1)
		},
		"put(" + O + O + ")" + O: func(c *call) any { old, _ := mp(c).put(c.obj(0), c.obj(1)); return old },
		"putAll(Ljava/util/Map;)V": func(c *call) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			from, ok := o.Value.(*Map)
			if c.unknown = !ok; ok {
				mp(c).reserve(len(from.entries))
				for _, e := range from.ordered() {
					mp(c).put(e.Key, e.Value)
				}
			}
			return nil
		},
		"remove(" + O + ")" + O: func(c *call) any {
			if e := mp(c).remove(c.obj(0)); e != nil {
				return e.Value
			}
			return nil
		},
		"containsKey(" + O + ")Z":        func(c *call) any { return mp(c).find(c.obj(0)) != nil },
		"containsValue(" + O + ")Z":      func(c *call) any { return at(mp(c).values(), c.obj(0)) >= 0 },
		"keySet()Ljava/util/Set;":        func(c *call) any { return set(c, mp(c).order, mp(c).keys()) },
		"values()Ljava/util/Collection;": func(c *call) any { return NewList(c.vm, mp(c).values()...) },
		"entrySet()Ljava/util/Set;": func(c *call) any {
			var items []*Object
			for _, e := range mp(c).ordered() {
				items = append(items, c.vm.object("java/util/Map$Entry", e))
			}
			return set(c, mp(c).order, items)
		},
		"clear()V": func(c *call) any { m := mp(c); m.entries, m.index = nil, map[any]*Entry{}; return nil },
	})
	define("Set", map[string]javaFunc{
		"add(" + O + ")Z":      func(c *call) any { _, had := mp(c).put(c.obj(0), nil); return !had },
		"remove(" + O + ")Z":   func(c *call) any { return mp(c).remove(c.obj(0)) != nil },
		"contains(" + O + ")Z": func(c *call) any { return mp(c).find(c.obj(0)) != nil },
		"clear()V":             func(c *call) any { m := mp(c); m.entries, m.index = nil, map[any]*Entry{}; return nil },
		"addAll(Ljava/util/Collection;)Z": func(c *call) any {
			changed := false
			for _, k := range c.items(0) {
				_, had := mp(c).put(k, nil)
				changed = changed || !had
			}
			return changed
		},
	})

	// ---- UUID, Date, Locale, Base64, CRC32 ----
	defineStatic("java/util/UUID", map[string]javaFunc{
		"<init>(JJ)V": func(c *call) any {
			var u UUID
			binary.BigEndian.PutUint64(u[:], uint64(c.args.GetLongArg(0)))
			binary.BigEndian.PutUint64(u[8:], uint64(c.args.GetLongArg(1)))
			return u
		},
		"randomUUID()Ljava/util/UUID;": func(c *call) any {
			var u UUID
			if c.vm.host.Random == nil {
				c.unknown = true
				return nil
			}
			c.vm.host.Random(u[:])
			u[6], u[8] = u[6]&0x0f|0x40, u[8]&0x3f|0x80
			return c.vm.object("java/util/UUID", u)
		},
		"nameUUIDFromBytes([B)Ljava/util/UUID;": func(c *call) any {
			u := UUID(md5.Sum(c.bytes(0)))
			u[6], u[8] = u[6]&0x0f|0x30, u[8]&0x3f|0x80
			return c.vm.object("java/util/UUID", u)
		},
		"fromString(" + S + ")Ljava/util/UUID;": func(c *call) any {
			var a, b, d, e, f uint64
			s := c.str(0)
			if n, err := fmt.Sscanf(s, "%x-%x-%x-%x-%x", &a, &b, &d, &e, &f); !c.threw() && (n != 5 || err != nil) {
				c.vm.Throw("java/lang/IllegalArgumentException", "Invalid UUID string: "+s)
				return nil
			}
			var u UUID
			binary.BigEndian.PutUint64(u[:], a<<32|b&0xffff<<16|d&0xffff)
			binary.BigEndian.PutUint64(u[8:], e<<48|f&0xffffffffffff)
			return c.vm.object("java/util/UUID", u)
		},
	})
	define("UUID", map[string]javaFunc{
		"getMostSignificantBits()J":  func(c *call) any { return c.recv.Value.(UUID).high() },
		"getLeastSignificantBits()J": func(c *call) any { return c.recv.Value.(UUID).low() },
	})
	defineStatic("java/util/Date", map[string]javaFunc{
		"<init>()V":  func(c *call) any { return Date(c.vm.now().UnixMilli()) },
		"<init>(J)V": func(c *call) any { return Date(c.args.GetLongArg(0)) },
	})
	define("Date", map[string]javaFunc{"getTime()J": func(c *call) any { return int64(c.recv.Value.(Date)) }})

	defineStatic("java/util/Locale", map[string]javaFunc{
		"getDefault()Ljava/util/Locale;": func(c *call) any { return c.vm.object("java/util/Locale", c.vm.locale()) },
	})
	loc := func(f func(l Locale) string) javaFunc {
		return func(c *call) any { return c.vm.str(f(c.recv.Value.(Locale))) }
	}
	define("Locale", map[string]javaFunc{
		"getLanguage()" + S:   loc(func(l Locale) string { return l.Language }),
		"getCountry()" + S:    loc(func(l Locale) string { return l.Country }),
		"toString()" + S:      loc(func(l Locale) string { return strings.TrimSuffix(l.Language+"_"+l.Country, "_") }),
		"toLanguageTag()" + S: loc(func(l Locale) string { return strings.TrimSuffix(l.Language+"-"+l.Country, "-") }),
	})

	defineStatic("android/util/Base64", map[string]javaFunc{
		"encodeToString([BI)" + S: func(c *call) any { return c.vm.str(encodeBase64(c.bytes(0), c.int(1))) },
		"encode([BI)[B":           func(c *call) any { return c.vm.byteArray([]byte(encodeBase64(c.bytes(0), c.int(1)))) },
		"decode(" + S + "I)[B":    func(c *call) any { return c.decodeBase64(c.str(0), c.int(1)) },
		"decode([BI)[B":           func(c *call) any { return c.decodeBase64(string(c.bytes(0)), c.int(1)) },
	})
	enc := func(flags int) javaFunc {
		return func(c *call) any { return c.vm.object("java/util/Base64$Encoder", base64Codec(flags)) }
	}
	dec := func(flags int) javaFunc {
		return func(c *call) any { return c.vm.object("java/util/Base64$Decoder", base64Codec(flags)) }
	}
	defineStatic("java/util/Base64", map[string]javaFunc{
		"getEncoder()Ljava/util/Base64$Encoder;":    enc(b64NoWrap),
		"getUrlEncoder()Ljava/util/Base64$Encoder;": enc(b64NoWrap | b64URL),
		"getDecoder()Ljava/util/Base64$Decoder;":    dec(0),
		"getUrlDecoder()Ljava/util/Base64$Decoder;": dec(b64URL),
	})
	codec := func(c *call) int { return int(c.recv.Value.(base64Codec)) }
	define("Base64", map[string]javaFunc{
		"encodeToString([B)" + S: func(c *call) any { return c.vm.str(encodeBase64(c.bytes(0), codec(c))) },
		"encode([B)[B":           func(c *call) any { return c.vm.byteArray([]byte(encodeBase64(c.bytes(0), codec(c)))) },
		"decode(" + S + ")[B":    func(c *call) any { return c.decodeBase64(c.str(0), codec(c)) },
		"decode([B)[B":           func(c *call) any { return c.decodeBase64(string(c.bytes(0)), codec(c)) },
	})

	defineStatic("java/util/zip/CRC32", map[string]javaFunc{"<init>()V": func(*call) any { return &Checksum{} }})
	sum := func(c *call, b []byte) any {
		s := c.recv.Value.(*Checksum)
		s.v = crc32.Update(s.v, crc32.IEEETable, b)
		return nil
	}
	define("CRC32", map[string]javaFunc{
		"update([B)V":   func(c *call) any { return sum(c, c.bytes(0)) },
		"update([BII)V": func(c *call) any { return sum(c, c.region(0)) },
		"update(I)V":    func(c *call) any { return sum(c, []byte{byte(c.int(0))}) },
		"getValue()J":   func(c *call) any { return int64(c.recv.Value.(*Checksum).v) },
		"reset()V":      func(c *call) any { c.recv.Value.(*Checksum).v = 0; return nil },
	})
}

func (c cloner) entry(e *Entry) *Entry { return e.cloneWith(c).(*Entry) }

// UUID is the payload of a java.util.UUID.
type UUID [16]byte

func (UUID) javaKind() string { return "UUID" }
func (u UUID) high() int64    { return int64(binary.BigEndian.Uint64(u[:])) }
func (u UUID) low() int64     { return int64(binary.BigEndian.Uint64(u[8:])) }
func (u UUID) String() string {
	return fmt.Sprintf("%x-%x-%x-%x-%x", u[:4], u[4:6], u[6:8], u[8:10], u[10:])
}

// Date is the payload of a java.util.Date: milliseconds since 1970.
type Date int64

func (Date) javaKind() string { return "Date" }

// NewDate makes a java.util.Date.
func NewDate(vm *VM, t time.Time) *Object { return vm.object("java/util/Date", Date(t.UnixMilli())) }

// Locale is the payload of a java.util.Locale.
type Locale struct{ Language, Country string }

func (Locale) javaKind() string { return "Locale" }

// Locale is the language and the country that the device is set to.
func (vm *VM) Locale() (language, country string) {
	l := vm.locale()
	return l.Language, l.Country
}

func (vm *VM) locale() Locale {
	lang, country, _ := strings.Cut(vm.property("persist.sys.locale", vm.property("ro.product.locale", "en-US")), "-")
	return Locale{lang, country}
}

// Checksum is the payload of a java.util.zip.CRC32.
type Checksum struct{ v uint32 }

func (*Checksum) javaKind() string       { return "CRC32" }
func (s *Checksum) cloneWith(cloner) any { c := *s; return &c }

type base64Codec int

func (base64Codec) javaKind() string { return "Base64" }

// android.util.Base64 flags.
const (
	b64NoPadding = 1
	b64NoWrap    = 2
	b64CRLF      = 4
	b64URL       = 8
)

func base64Of(flags int) *base64.Encoding {
	e := base64.StdEncoding
	if flags&b64URL != 0 {
		e = base64.URLEncoding
	}
	if flags&b64NoPadding != 0 {
		e = e.WithPadding(base64.NoPadding)
	}
	return e
}

func encodeBase64(b []byte, flags int) string {
	s := base64Of(flags).EncodeToString(b)
	if flags&b64NoWrap != 0 || s == "" {
		return s
	}
	eol := "\n"
	if flags&b64CRLF != 0 {
		eol = "\r\n"
	}
	var out strings.Builder
	for len(s) > 76 {
		out.WriteString(s[:76] + eol)
		s = s[76:]
	}
	return out.String() + s + eol
}

func (c *call) decodeBase64(s string, flags int) any {
	if c.threw() {
		return nil
	}
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune(" \t\r\n", r) {
			return -1
		}
		return r
	}, s)
	if !strings.Contains(s, "=") || len(s)%4 == 0 {
		s = strings.TrimRight(s, "=")
	}
	b, err := base64Of(flags | b64NoPadding).DecodeString(s)
	if err != nil {
		c.vm.Throw("java/lang/IllegalArgumentException", "bad base-64")
		return nil
	}
	return c.vm.byteArray(b)
}
