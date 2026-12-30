package dvm

import (
	"math"
	"math/big"
	"math/bits"
	"slices"
	"sort"
	"strings"
)

// Entry is a Map.Entry.
type Entry struct{ Key, Value *Object }

func (e *Entry) cloneWith(c cloner) any { return &Entry{c.object(e.Key), c.object(e.Value)} }

type mapOrder int

const (
	hashOrder       mapOrder = iota // HashMap, HashSet
	insertOrder                     // LinkedHashMap, LinkedHashSet, IdentityHashMap
	keyOrder                        // TreeMap, TreeSet
	concurrentOrder                 // ConcurrentHashMap
	tableOrder                      // Hashtable
)

// Map is the payload of a java.util.Map, or of a Set (its keys). It is walked in
// the order the real class would use: a signature made by walking a HashMap
// depends on it. For that the hash tables have the buckets of the real ones, which
// on Android 6 are others than on newer versions.
type Map struct {
	vm      *VM
	set     bool
	order   mapOrder
	entries []*Entry // in insertion order
	index   map[any]*Entry
	buckets [][]node // of a hash table, once there is an entry
	initial int      // number of buckets asked for in the constructor
	load    float32  // load factor, 0 for the usual one

	cmp      *Comparator // of a TreeMap; nil for the order of the keys
	access   bool        // LinkedHashMap: in order of access
	identity bool        // IdentityHashMap
	readOnly bool
	mods     int // to find out that it changed under an iterator

	base     *Object // of a view of another map: that one
	low, up  *bound  // what of it, the lower and the upper end in its own order
	reversed bool

	defaults *Object // of a Properties
}

// bound is one end of a view.
type bound struct {
	key       *Object
	inclusive bool
}

type node struct {
	hash uint32
	*Entry
}

func newMap(vm *VM, class string) *Map {
	m := &Map{vm: vm, set: strings.HasSuffix(class, "Set"), index: map[any]*Entry{}}
	switch {
	case strings.Contains(class, "/Linked"):
		m.order = insertOrder
	case strings.Contains(class, "/Identity"):
		m.order, m.identity = insertOrder, true
	case strings.Contains(class, "/Tree"):
		m.order = keyOrder
	case strings.Contains(class, "/Concurrent"):
		m.order = concurrentOrder
	case strings.HasSuffix(class, "/Hashtable"), strings.HasSuffix(class, "/Properties") && !vm.modern():
		m.order = tableOrder
	case strings.HasSuffix(class, "/Properties"):
		m.order = concurrentOrder
	}
	return m
}

func (m *Map) cloneWith(c cloner) any {
	cp := *m
	cp.base, cp.defaults = c.object(m.base), c.object(m.defaults)
	if m.low != nil {
		cp.low = &bound{c.object(m.low.key), m.low.inclusive}
	}
	if m.up != nil {
		cp.up = &bound{c.object(m.up.key), m.up.inclusive}
	}
	return cp.copyEntries(m, c.entry)
}

// copyEntries gives m copies of the entries of from.
func (m *Map) copyEntries(from *Map, entry func(e *Entry) *Entry) *Map {
	m.index = make(map[any]*Entry, len(from.entries))
	m.entries = make([]*Entry, len(from.entries))
	same := make(map[*Entry]*Entry, len(from.entries))
	for i, e := range from.entries {
		m.entries[i] = entry(e)
		same[e] = m.entries[i]
		m.index[m.keyOf(m.entries[i].Key)] = m.entries[i]
	}
	m.buckets = make([][]node, len(from.buckets))
	for i, b := range from.buckets {
		for _, n := range b {
			m.buckets[i] = append(m.buckets[i], node{n.hash, same[n.Entry]})
		}
	}
	return m
}

func (c cloner) entry(e *Entry) *Entry { return e.cloneWith(c).(*Entry) }

// of is the map that a view shows, or the map itself.
func (m *Map) of() *Map {
	if m.base != nil {
		return m.base.Value.(*Map).of()
	}
	return m
}

func (m *Map) changes() int { return m.of().mods }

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

func (m *Map) keyOf(o *Object) any {
	if m.identity && o != nil {
		if _, isString := o.Value.(string); !isString { // literals are the same object
			return o
		}
	}
	return mapKey(o)
}

// find returns the entry with that key, or nil.
func (m *Map) find(k *Object) *Entry {
	if m.base != nil {
		if e := m.base.Value.(*Map).find(k); e != nil && m.within(k) {
			return e
		}
		return nil
	}
	if m.order == keyOrder && m.cmp != nil {
		for _, e := range m.entries {
			if m.cmp.compare(m.vm, e.Key, k) == 0 {
				return e
			}
		}
		return nil
	}
	if e := m.index[m.keyOf(k)]; e != nil || k == nil || m.identity {
		return e
	}
	switch k.Value.(type) {
	case *List, *Map, *View, *Entry, float32, float64, *big.Int, javaValue: // equal by content
		for _, e := range m.entries {
			if javaEquals(e.Key, k) {
				return e
			}
		}
	}
	return nil
}

func tableSizeFor(n int) int { return 1 << bits.Len(uint(max(n, 1)-1)) }

// old says whether the hash table is one of Android 6.
func (m *Map) old() bool {
	return m.vm.host.API < 24 && (m.order == hashOrder || m.order == tableOrder)
}

func (m *Map) hashed() bool { return m.order != insertOrder && m.order != keyOrder }

func (m *Map) spread(k *Object) uint32 {
	h := uint32(m.vm.hash(k))
	switch {
	case m.old():
		if k == nil {
			return 0
		}
		h += h<<15 ^ 0xffffcd7d
		h ^= h >> 10
		h += h << 3
		h ^= h >> 6
		h += h<<2 + h<<14
		return h ^ h>>16
	case m.order == tableOrder:
		return h & 0x7fffffff
	}
	return h ^ h>>16
}

func (m *Map) loadFactor() float32 {
	if m.load == 0 {
		return 0.75
	}
	return m.load
}

// setSize is what the constructor with a capacity does. It returns why it does not.
func (m *Map) setSize(n int, load float32) string {
	if n < 0 || !(load > 0) {
		if n < 0 {
			return "Illegal initial capacity: "
		}
		return "Illegal load factor: "
	}
	n = min(n, 1<<30)
	switch {
	case m.old():
		if m.initial = tableSizeFor(max(n, 4)); n == 0 {
			m.initial = 0
		}
	case m.order == concurrentOrder:
		m.initial = tableSizeFor(int(1 + float32(n)/load))
	case m.order == tableOrder:
		m.initial, m.load = max(n, 1), load
	default:
		m.initial, m.load = tableSizeFor(n), load
	}
	return ""
}

// reserve makes room for n entries at once, as copying another map does.
func (m *Map) reserve(n int, constructor bool) {
	switch {
	case !m.hashed() || n == 0 && !constructor && m.order != concurrentOrder:
	case m.old():
		size := tableSizeFor(n + n/2)
		if constructor { // it does not grow while it copies
			if size = max(size, 4); m.set {
				size = tableSizeFor(max(n*2, 4))
				if n < 6 {
					size = 16
				}
			}
			m.buckets = make([][]node, size)
			return
		}
		if was := max(len(m.buckets), 2); size == was*2 || len(m.entries) == 0 && size > was {
			m.resize(size)
		} else if size > was { // each bucket is turned around on the way
			from := m.buckets
			m.buckets = make([][]node, size)
			for _, b := range from {
				for _, n := range b {
					at := n.hash & uint32(size-1)
					m.buckets[at] = slices.Insert(m.buckets[at], 0, n)
				}
			}
		}
	case m.order == concurrentOrder:
		want := tableSizeFor(n + n/2 + 1)
		if constructor {
			m.initial = 16
		}
		if len(m.buckets) == 0 {
			m.resize(max(want, m.initial))
		}
		for want > len(m.buckets)-len(m.buckets)/4 {
			m.resize(len(m.buckets) * 2)
		}
	case m.order == tableOrder:
		if constructor {
			m.initial = max(2*n, 11)
		}
	case len(m.buckets) == 0:
		if n > 0 {
			m.initial = max(m.initial, tableSizeFor(int(float32(n)/m.loadFactor()+1)))
		}
	default:
		for n > int(float32(len(m.buckets))*m.loadFactor()) {
			m.resize(len(m.buckets) * 2)
		}
	}
}

func (m *Map) resize(n int) {
	from := m.buckets
	m.buckets = make([][]node, n)
	switch {
	case m.order == concurrentOrder:
		for i, b := range from {
			// the last ones that go to the same place stay as they are, the others are
			// put before them one by one
			run := 0
			for j := 1; j < len(b); j++ {
				if b[j].hash&uint32(len(from)) != b[j-1].hash&uint32(len(from)) {
					run = j
				}
			}
			if len(b) == 0 {
				continue
			}
			to := func(x node) *[]node {
				if x.hash&uint32(len(from)) == 0 {
					return &m.buckets[i]
				}
				return &m.buckets[i+len(from)]
			}
			*to(b[run]) = slices.Clone(b[run:])
			for _, x := range b[:run] {
				*to(x) = slices.Insert(*to(x), 0, x)
			}
		}
	case m.order == tableOrder && !m.old():
		for i := len(from) - 1; i >= 0; i-- {
			for _, x := range from[i] {
				at := x.hash % uint32(n)
				m.buckets[at] = slices.Insert(m.buckets[at], 0, x)
			}
		}
	default:
		for _, b := range from {
			for _, x := range b {
				at := x.hash & uint32(n-1)
				m.buckets[at] = append(m.buckets[at], x)
			}
		}
	}
}

// place puts a new entry into the hash table. m.entries has it already.
func (m *Map) place(e *Entry) {
	n := len(m.entries)
	x := node{m.spread(e.Key), e}
	switch {
	case m.old():
		if e.Key == nil {
			return
		}
		if len(m.buckets) == 0 {
			m.buckets = make([][]node, max(m.initial, 4))
		} else if size := len(m.buckets); n-1 > size/2+size/4 {
			m.resize(size * 2)
		}
		at := x.hash & uint32(len(m.buckets)-1)
		m.buckets[at] = slices.Insert(m.buckets[at], 0, x)
	case m.order == tableOrder:
		if len(m.buckets) == 0 {
			if m.initial == 0 {
				m.initial = 11
			}
			m.buckets = make([][]node, m.initial)
		}
		if n-1 >= int(float32(len(m.buckets))*m.loadFactor()) {
			m.resize(len(m.buckets)*2 + 1)
		}
		at := x.hash % uint32(len(m.buckets))
		m.buckets[at] = slices.Insert(m.buckets[at], 0, x)
	default:
		if len(m.buckets) == 0 {
			if m.initial == 0 {
				m.initial = 16
			}
			m.buckets = make([][]node, m.initial)
		}
		at := x.hash & uint32(len(m.buckets)-1)
		m.buckets[at] = append(m.buckets[at], x)
		if size := len(m.buckets); m.order == concurrentOrder {
			for n >= size-size/4 {
				size *= 2
				m.resize(size)
			}
		} else if n > int(float32(size)*m.loadFactor()) {
			m.resize(size * 2)
		}
	}
}

// put stores the value and returns the one it replaces.
func (m *Map) put(k, v *Object) (old *Object, had bool) {
	if m.base != nil {
		return m.base.Value.(*Map).put(k, v)
	}
	if e := m.find(k); e != nil {
		old, e.Value = e.Value, v
		m.used(e)
		return old, true
	}
	e := &Entry{k, v}
	m.entries = append(m.entries, e)
	m.index[m.keyOf(k)] = e
	m.mods++
	if m.hashed() {
		m.place(e)
	}
	return nil, false
}

// used moves an entry to the end of a LinkedHashMap that is in order of access.
func (m *Map) used(e *Entry) {
	if m.access && m.entries[len(m.entries)-1] != e {
		m.entries = append(slices.DeleteFunc(m.entries, func(x *Entry) bool { return x == e }), e)
		m.mods++
	}
}

func (m *Map) remove(k *Object) *Entry {
	e := m.find(k)
	if e != nil {
		m.of().take(e)
	}
	return e
}

func (m *Map) take(e *Entry) {
	is := func(x *Entry) bool { return x == e }
	delete(m.index, m.keyOf(e.Key))
	m.entries = slices.DeleteFunc(slices.Clone(m.entries), is)
	for i, b := range m.buckets {
		if j := slices.IndexFunc(b, func(x node) bool { return x.Entry == e }); j >= 0 {
			m.buckets[i] = slices.Delete(slices.Clone(b), j, j+1)
		}
	}
	m.mods++
}

func (m *Map) clear() {
	if m.base != nil {
		for _, e := range m.ordered() {
			m.of().take(e)
		}
		return
	}
	m.entries, m.index = nil, map[any]*Entry{}
	for i := range m.buckets {
		m.buckets[i] = nil
	}
	m.mods++
}

func (m *Map) size() int {
	if m.base != nil {
		return len(m.ordered())
	}
	return len(m.entries)
}

// compareKeys is the order of a sorted map.
func (m *Map) compareKeys(a, b *Object) int {
	if m.base != nil {
		r := m.base.Value.(*Map).compareKeys(a, b)
		if m.reversed {
			return -r
		}
		return r
	}
	return m.cmp.compare(m.vm, a, b)
}

// within says whether a view may have that key.
func (m *Map) within(k *Object) bool {
	if m.low != nil {
		if r := m.compareKeys(k, m.low.key); r < 0 || r == 0 && !m.low.inclusive {
			return false
		}
	}
	if m.up != nil {
		if r := m.compareKeys(k, m.up.key); r > 0 || r == 0 && !m.up.inclusive {
			return false
		}
	}
	return m.base == nil || m.base.Value.(*Map).within(k)
}

// ordered returns the entries in iteration order.
func (m *Map) ordered() []*Entry {
	if m.base != nil {
		out := slices.Clone(m.base.Value.(*Map).ordered())
		if m.reversed {
			slices.Reverse(out)
		}
		if m.low == nil && m.up == nil {
			return out
		}
		return slices.DeleteFunc(out, func(e *Entry) bool { return !m.within(e.Key) })
	}
	if m.order == insertOrder {
		return slices.Clone(m.entries)
	}
	if m.order == keyOrder {
		out := slices.Clone(m.entries)
		sort.SliceStable(out, func(i, j int) bool { return m.cmp.compare(m.vm, out[i].Key, out[j].Key) < 0 })
		return out
	}
	out := make([]*Entry, 0, len(m.entries))
	if m.old() {
		if e := m.index[nil]; e != nil {
			out = append(out, e)
		}
	}
	for i := range m.buckets {
		if m.order == tableOrder && !m.old() {
			i = len(m.buckets) - 1 - i
		}
		for _, x := range m.buckets[i] {
			out = append(out, x.Entry)
		}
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

// noNulls says that a map takes no null.
func (m *Map) noNulls() bool {
	b := m.of()
	return b.order == concurrentOrder || b.order == tableOrder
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

// ---- the methods -----------------------------------------------------------

// View is the payload of what keySet, values and entrySet return: it shows the map
// as it is at the time, and removing from it removes from the map.
type View struct {
	of   *Object
	kind viewKind
}

type viewKind int

const (
	viewKeys viewKind = iota
	viewValues
	viewEntries
)

func (v *View) cloneWith(c cloner) any { return &View{c.object(v.of), v.kind} }
func (v *View) m() *Map                { return v.of.Value.(*Map) }

const (
	exUnsupported  = "java/lang/UnsupportedOperationException"
	exNoElement    = "java/util/NoSuchElementException"
	exIllegalState = "java/lang/IllegalStateException"
	exIllegal      = "java/lang/IllegalArgumentException"
)

// writable throws for a map that cannot be changed.
func (c *call) writable(m *Map) bool {
	for ; ; m = m.base.Value.(*Map) {
		if m.readOnly {
			c.throwf(exUnsupported, "")
			return false
		}
		if m.base == nil {
			return true
		}
	}
}

// key checks a key for a map that is to look for it, or to take it.
func (c *call) key(m *Map, k *Object, adding bool) bool {
	b := m.of()
	switch end := m.anyBound(); {
	case k == nil && (b.noNulls() || b.order == keyOrder && b.cmp == nil):
		c.null = true
	case b.order == keyOrder && (adding || end != nil || len(b.entries) > 0):
		other := k
		if end != nil {
			other = end
		} else if len(b.entries) > 0 {
			other = b.entries[0].Key
		}
		c.compare(b.cmp, k, other)
	}
	if !c.threw() && adding && m.base != nil && !m.within(k) {
		c.throwf(exIllegal, "key out of range")
	}
	return !c.threw()
}

// anyBound is a key at an end of a view, which others are compared with.
func (m *Map) anyBound() *Object {
	switch {
	case m.low != nil:
		return m.low.key
	case m.up != nil:
		return m.up.key
	case m.base != nil:
		return m.base.Value.(*Map).anyBound()
	}
	return nil
}

func (c *call) mapPut(m *Map, k, v *Object) (old *Object, had bool) {
	if !c.writable(m) {
		return nil, false
	}
	if m.set && !m.of().set {
		c.throwf(exUnsupported, "") // the keys of a map
		return nil, false
	}
	if v == nil && !m.set && m.noNulls() {
		c.null = true
		return nil, false
	}
	if !c.key(m, k, true) {
		return nil, false
	}
	return m.put(k, v)
}

func (c *call) mapPutAll(m, from *Map) {
	b := m.of()
	if m.base == nil {
		b.reserve(from.size(), false)
	}
	for _, e := range from.ordered() {
		if c.mapPut(m, e.Key, e.Value); c.threw() {
			return
		}
	}
}

// aMap is the Map at argument i.
func (c *call) aMap(i int) *Map {
	o := c.obj(i)
	if o == nil {
		c.null = true
		return nil
	}
	m, ok := o.Value.(*Map)
	if !ok || m.set {
		c.unknown = true
		return nil
	}
	return m
}

var mapClasses = []string{"java/util/HashMap", "java/util/LinkedHashMap", "java/util/TreeMap", "java/util/concurrent/ConcurrentHashMap",
	"java/util/HashSet", "java/util/LinkedHashSet", "java/util/TreeSet", "java/util/Hashtable", "java/util/IdentityHashMap", "java/util/Properties"}

func init() {
	const (
		O   = "Ljava/lang/Object;"
		S   = "Ljava/lang/String;"
		M   = "Ljava/util/Map;"
		C   = "Ljava/util/Collection;"
		CMP = "Ljava/util/Comparator;"
		E   = "Ljava/util/Map$Entry;"
		NM  = "Ljava/util/NavigableMap;"
		NS  = "Ljava/util/NavigableSet;"
		SM  = "Ljava/util/SortedMap;"
		SS  = "Ljava/util/SortedSet;"
	)
	for _, cls := range mapClasses {
		sorted := strings.Contains(cls, "/Tree")
		copyMap := func(c *call) any {
			from := c.aMap(0)
			if c.threw() {
				return nil
			}
			m := newMap(c.vm, cls)
			if sorted {
				m.cmp = from.comparator()
			}
			m.reserve(from.size(), true)
			for _, e := range from.ordered() {
				if c.mapPut(m, e.Key, e.Value); c.threw() {
					return nil
				}
			}
			return m
		}
		copySet := func(c *call) any {
			items := c.items(0)
			if c.threw() {
				return nil
			}
			m := newMap(c.vm, cls)
			if from, ok := c.obj(0).Value.(*Map); ok && sorted {
				m.cmp = from.comparator()
			}
			if m.old() {
				m.reserve(len(items), true)
			} else {
				m.initial = max(16, tableSizeFor(int(float32(len(items))/0.75)+1))
			}
			for _, k := range items {
				if c.mapPut(m, k, nil); c.threw() {
					return nil
				}
			}
			return m
		}
		sized := func(c *call) any {
			m, n, load := newMap(c.vm, cls), c.int(0), float32(0.75)
			if c.args.Len() > 1 {
				load = c.float(1)
			}
			if c.args.Len() > 2 {
				if m.order == concurrentOrder {
					if c.int(2) <= 0 {
						return c.throwf(exIllegal, "")
					}
					n = max(n, c.int(2))
					if c.int(0) < 0 {
						n = -1
					}
				} else {
					m.access = c.args.GetBooleanArg(2)
				}
			}
			if why := m.setSize(n, load); why != "" {
				if m.order == concurrentOrder {
					why = ""
				} else if strings.HasPrefix(why, "Illegal load") {
					why += javaFloat(float64(load), 32)
				} else {
					why = "Illegal initial capacity: " + boxText(c.vm, int32(n))
				}
				return c.throwf(exIllegal, "%s", why)
			}
			return m
		}
		m := map[string]javaFunc{"<init>()V": func(c *call) any { return newMap(c.vm, cls) }}
		switch {
		case sorted:
			m["<init>("+CMP+")V"] = func(c *call) any {
				m := newMap(c.vm, cls)
				m.cmp = c.comparator(0)
				return m
			}
			m["<init>("+SM+")V"], m["<init>("+SS+")V"] = copyMap, copySet
		case strings.HasSuffix(cls, "/Properties"):
			m["<init>(I)V"] = func(c *call) any { return newMap(c.vm, cls) }
			m["<init>(Ljava/util/Properties;)V"] = func(c *call) any {
				m := newMap(c.vm, cls)
				m.defaults = c.obj(0)
				return m
			}
		default:
			m["<init>(I)V"], m["<init>(IF)V"] = sized, sized
			m["<init>(IFZ)V"], m["<init>(IFI)V"] = sized, sized
		}
		if strings.HasSuffix(cls, "Set") {
			m["<init>("+C+")V"] = copySet
		} else {
			m["<init>("+M+")V"] = copyMap
		}
		defineStatic(cls, m)
	}

	mp := func(c *call) *Map { return c.recv.Value.(*Map) }
	look := func(c *call) *Entry { // the entry with the key of argument 0
		if m := mp(c); c.key(m, c.obj(0), false) {
			return m.find(c.obj(0))
		}
		return nil
	}
	value := func(e *Entry) any {
		if e == nil {
			return nil
		}
		return e.Value
	}
	view := func(class string, kind viewKind) javaFunc {
		return func(c *call) any {
			if m := mp(c); kind == viewKeys && m.of().order == keyOrder { // a NavigableSet
				return c.vm.object(class, &Map{vm: c.vm, set: true, order: keyOrder, base: c.recv})
			}
			return c.vm.object(class, &View{c.recv, kind})
		}
	}
	elements := func(kind viewKind) javaFunc {
		return func(c *call) any {
			items := (&View{c.recv, kind}).all()
			return c.vm.object("java/util/Enumeration", &Iterator{items: items})
		}
	}
	define("Map", map[string]javaFunc{
		"size()I":    func(c *call) any { return int32(mp(c).size()) },
		"isEmpty()Z": func(c *call) any { return mp(c).size() == 0 },
		"get(" + O + ")" + O: func(c *call) any {
			e := look(c)
			if e != nil {
				mp(c).of().used(e)
			}
			return value(e)
		},
		"getOrDefault(" + O + O + ")" + O: func(c *call) any {
			if e := look(c); e != nil {
				mp(c).of().used(e)
				return e.Value
			}
			return c.obj(1)
		},
		"put(" + O + O + ")" + O: func(c *call) any { old, _ := c.mapPut(mp(c), c.obj(0), c.obj(1)); return old },
		"putIfAbsent(" + O + O + ")" + O: func(c *call) any {
			if !c.writable(mp(c)) {
				return nil
			}
			if e := look(c); c.threw() {
				return nil
			} else if e != nil && e.Value != nil {
				mp(c).of().used(e)
				return e.Value
			}
			c.mapPut(mp(c), c.obj(0), c.obj(1))
			return nil
		},
		"putAll(" + M + ")V": func(c *call) any {
			from := c.aMap(0)
			if !c.threw() && c.writable(mp(c)) {
				c.mapPutAll(mp(c), from)
			}
			return nil
		},
		"remove(" + O + ")" + O: func(c *call) any {
			if !c.writable(mp(c)) {
				return nil
			}
			if look(c); c.threw() {
				return nil
			}
			return value(mp(c).remove(c.obj(0)))
		},
		"remove(" + O + O + ")Z": func(c *call) any {
			if !c.writable(mp(c)) {
				return nil
			}
			e := look(c)
			if c.obj(1) == nil && mp(c).of().order == tableOrder {
				c.null = true
				return nil
			}
			if e == nil || !javaEquals(e.Value, c.obj(1)) || c.threw() {
				return false
			}
			mp(c).remove(e.Key)
			return true
		},
		"replace(" + O + O + ")" + O: func(c *call) any {
			if !c.writable(mp(c)) {
				return nil
			}
			if c.obj(1) == nil && mp(c).noNulls() {
				c.null = true
				return nil
			}
			e := look(c)
			if e == nil {
				return nil
			}
			old := e.Value
			e.Value = c.obj(1)
			mp(c).of().used(e)
			return old
		},
		"replace(" + O + O + O + ")Z": func(c *call) any {
			if !c.writable(mp(c)) {
				return nil
			}
			if (c.obj(1) == nil || c.obj(2) == nil) && mp(c).noNulls() {
				c.null = true
				return nil
			}
			e := look(c)
			if e == nil || !javaEquals(e.Value, c.obj(1)) {
				return false
			}
			e.Value = c.obj(2)
			mp(c).of().used(e)
			return true
		},
		"containsKey(" + O + ")Z": func(c *call) any { return look(c) != nil },
		"containsValue(" + O + ")Z": func(c *call) any {
			if c.obj(0) == nil && mp(c).noNulls() {
				c.null = true
				return nil
			}
			return indexOf(mp(c).values(), c.obj(0)) >= 0
		},
		"contains(" + O + ")Z": func(c *call) any { // Hashtable: a value
			if c.obj(0) == nil {
				c.null = true
			}
			return indexOf(mp(c).values(), c.obj(0)) >= 0
		},
		"keySet()Ljava/util/Set;":           view("java/util/Set", viewKeys),
		"values()Ljava/util/Collection;":    view("java/util/Collection", viewValues),
		"entrySet()Ljava/util/Set;":         view("java/util/Set", viewEntries),
		"keys()Ljava/util/Enumeration;":     elements(viewKeys),
		"elements()Ljava/util/Enumeration;": elements(viewValues),
		"mappingCount()J":                   func(c *call) any { return int64(mp(c).size()) },
		"clear()V": func(c *call) any {
			if c.writable(mp(c)) {
				mp(c).clear()
			}
			return nil
		},
		"clone()" + O: func(c *call) any { return c.cloneMap(c.recv) },
	})

	// ---- in order: SortedMap, NavigableMap, and the ends of a LinkedHashMap
	entry := func(c *call, e *Entry) any {
		if e == nil {
			return nil
		}
		return c.vm.object("java/util/AbstractMap$SimpleImmutableEntry", &fixedEntry{e.Key, e.Value})
	}
	end := func(m *Map, last bool) *Entry {
		es := m.ordered()
		if len(es) == 0 {
			return nil
		}
		if last {
			return es[len(es)-1]
		}
		return es[0]
	}
	poll := func(c *call, last bool) *Entry {
		if !c.writable(mp(c)) {
			return nil
		}
		e := end(mp(c), last)
		if e != nil {
			mp(c).of().take(e)
		}
		return e
	}
	// near is the entry next to a key: below it, or not above it, and so on.
	near := func(c *call, up, equal bool) *Entry {
		m := mp(c)
		if len(m.of().entries) == 0 || !c.key(m, c.obj(0), false) {
			return nil
		}
		var found *Entry
		for _, e := range m.ordered() {
			r := m.compareKeys(e.Key, c.obj(0))
			if r == 0 && equal || r > 0 && up {
				if up {
					return e
				}
				found = e
			} else if r < 0 && !up {
				found = e
			}
		}
		return found
	}
	key := func(c *call, e *Entry) any {
		if e == nil {
			return nil
		}
		return e.Key
	}
	mustKey := func(c *call, e *Entry) any {
		if c.threw() {
			return nil
		}
		if e == nil {
			return c.throwf(exNoElement, "")
		}
		return e.Key
	}
	part := func(c *call, class string, low, up *bound) any {
		m := mp(c)
		for _, b := range []*bound{low, up} {
			if b != nil && !c.keyLike(m, b.key) {
				return nil
			}
		}
		if low != nil && up != nil && m.compareKeys(low.key, up.key) > 0 {
			return c.throwf(exIllegal, "fromKey > toKey")
		}
		for i, b := range []*bound{low, up} {
			if b != nil && m.base != nil && !m.withinOrAtEnd(b) {
				return c.throwf(exIllegal, "%s out of range", [...]string{"fromKey", "toKey"}[i])
			}
		}
		return c.vm.object(class, &Map{vm: c.vm, set: m.set, order: keyOrder, base: c.recv, low: low, up: up})
	}
	turned := func(c *call, class string) any {
		return c.vm.object(class, &Map{vm: c.vm, set: mp(c).set, order: mp(c).order, base: c.recv, reversed: true})
	}
	z := func(c *call, i int) bool { return c.args.GetBooleanArg(i) }
	for kind, names := range map[string][5]string{"Map": {"headMap", "tailMap", "subMap", SM, NM}, "Set": {"headSet", "tailSet", "subSet", SS, NS}} {
		class := strings.Trim(names[4], "L;")
		define(kind, map[string]javaFunc{
			names[0] + "(" + O + ")" + names[3]:  func(c *call) any { return part(c, class, nil, &bound{c.obj(0), false}) },
			names[1] + "(" + O + ")" + names[3]:  func(c *call) any { return part(c, class, &bound{c.obj(0), true}, nil) },
			names[0] + "(" + O + "Z)" + names[4]: func(c *call) any { return part(c, class, nil, &bound{c.obj(0), z(c, 1)}) },
			names[1] + "(" + O + "Z)" + names[4]: func(c *call) any { return part(c, class, &bound{c.obj(0), z(c, 1)}, nil) },
			names[2] + "(" + O + O + ")" + names[3]: func(c *call) any {
				return part(c, class, &bound{c.obj(0), true}, &bound{c.obj(1), false})
			},
			names[2] + "(" + O + "Z" + O + "Z)" + names[4]: func(c *call) any {
				return part(c, class, &bound{c.obj(0), z(c, 1)}, &bound{c.obj(2), z(c, 3)})
			},
			"comparator()" + CMP: func(c *call) any {
				if cmp := mp(c).comparator(); cmp != nil {
					return c.vm.object("java/util/Comparator", cmp)
				}
				return nil
			},
			"reversed()" + names[4]: func(c *call) any { return turned(c, class) },
		})
	}
	define("Map", map[string]javaFunc{
		"firstKey()" + O:              func(c *call) any { return mustKey(c, end(mp(c), false)) },
		"lastKey()" + O:               func(c *call) any { return mustKey(c, end(mp(c), true)) },
		"firstEntry()" + E:            func(c *call) any { return entry(c, end(mp(c), false)) },
		"lastEntry()" + E:             func(c *call) any { return entry(c, end(mp(c), true)) },
		"pollFirstEntry()" + E:        func(c *call) any { return entry(c, poll(c, false)) },
		"pollLastEntry()" + E:         func(c *call) any { return entry(c, poll(c, true)) },
		"lowerKey(" + O + ")" + O:     func(c *call) any { return key(c, near(c, false, false)) },
		"floorKey(" + O + ")" + O:     func(c *call) any { return key(c, near(c, false, true)) },
		"ceilingKey(" + O + ")" + O:   func(c *call) any { return key(c, near(c, true, true)) },
		"higherKey(" + O + ")" + O:    func(c *call) any { return key(c, near(c, true, false)) },
		"lowerEntry(" + O + ")" + E:   func(c *call) any { return entry(c, near(c, false, false)) },
		"floorEntry(" + O + ")" + E:   func(c *call) any { return entry(c, near(c, false, true)) },
		"ceilingEntry(" + O + ")" + E: func(c *call) any { return entry(c, near(c, true, true)) },
		"higherEntry(" + O + ")" + E:  func(c *call) any { return entry(c, near(c, true, false)) },
		"descendingMap()" + NM:        func(c *call) any { return turned(c, "java/util/NavigableMap") },
		"navigableKeySet()" + NS:      view("java/util/NavigableSet", viewKeys),
		"descendingKeySet()" + NS: func(c *call) any {
			return c.vm.object("java/util/NavigableSet", &Map{vm: c.vm, set: true, order: keyOrder, base: c.recv, reversed: true})
		},
		"sequencedKeySet()Ljava/util/SequencedSet;":        view("java/util/SequencedSet", viewKeys),
		"sequencedValues()Ljava/util/SequencedCollection;": view("java/util/SequencedCollection", viewValues),
		"sequencedEntrySet()Ljava/util/SequencedSet;":      view("java/util/SequencedSet", viewEntries),
		"putFirst(" + O + O + ")" + O:                      func(c *call) any { return c.putAtEnd(mp(c), false) },
		"putLast(" + O + O + ")" + O:                       func(c *call) any { return c.putAtEnd(mp(c), true) },
	})
	define("Set", map[string]javaFunc{
		"first()" + O:            func(c *call) any { return mustKey(c, end(mp(c), false)) },
		"last()" + O:             func(c *call) any { return mustKey(c, end(mp(c), true)) },
		"getFirst()" + O:         func(c *call) any { return mustKey(c, end(mp(c), false)) },
		"getLast()" + O:          func(c *call) any { return mustKey(c, end(mp(c), true)) },
		"removeFirst()" + O:      func(c *call) any { return mustKey(c, poll(c, false)) },
		"removeLast()" + O:       func(c *call) any { return mustKey(c, poll(c, true)) },
		"addFirst(" + O + ")V":   func(c *call) any { c.putAtEnd(mp(c), false); return nil },
		"addLast(" + O + ")V":    func(c *call) any { c.putAtEnd(mp(c), true); return nil },
		"pollFirst()" + O:        func(c *call) any { return key(c, poll(c, false)) },
		"pollLast()" + O:         func(c *call) any { return key(c, poll(c, true)) },
		"lower(" + O + ")" + O:   func(c *call) any { return key(c, near(c, false, false)) },
		"floor(" + O + ")" + O:   func(c *call) any { return key(c, near(c, false, true)) },
		"ceiling(" + O + ")" + O: func(c *call) any { return key(c, near(c, true, true)) },
		"higher(" + O + ")" + O:  func(c *call) any { return key(c, near(c, true, false)) },
		"descendingSet()" + NS:   func(c *call) any { return turned(c, "java/util/NavigableSet") },
		"descendingIterator()Ljava/util/Iterator;": func(c *call) any {
			return c.iterate(turned(c, "java/util/NavigableSet").(*Object))
		},
		"clone()" + O: func(c *call) any { return c.cloneMap(c.recv) },
	})

	// ---- entries
	define("Entry", map[string]javaFunc{
		"getKey()" + O:   func(c *call) any { return c.recv.Value.(*Entry).Key },
		"getValue()" + O: func(c *call) any { return c.recv.Value.(*Entry).Value },
		"setValue(" + O + ")" + O: func(c *call) any {
			e := c.recv.Value.(*Entry)
			old := e.Value
			e.Value = c.obj(0)
			return old
		},
	})
	define("FixedEntry", map[string]javaFunc{
		"getKey()" + O:            func(c *call) any { return c.recv.Value.(*fixedEntry).Key },
		"getValue()" + O:          func(c *call) any { return c.recv.Value.(*fixedEntry).Value },
		"setValue(" + O + ")" + O: func(c *call) any { return c.throwf(exUnsupported, "") },
	})
	mutable := func(c *call) any { return &Entry{c.obj(0), c.obj(1)} }
	defineStatic("java/util/AbstractMap$SimpleEntry", map[string]javaFunc{"<init>(" + O + O + ")V": mutable})
	defineStatic("java/util/AbstractMap$SimpleImmutableEntry", map[string]javaFunc{"<init>(" + O + O + ")V": func(c *call) any { return &fixedEntry{c.obj(0), c.obj(1)} }})

	// ---- maps that do not change
	fixed := func(c *call, pairs []*Object) any {
		m := newMap(c.vm, "java/util/LinkedHashMap")
		for i := 0; i+1 < len(pairs); i += 2 {
			if pairs[i] == nil || pairs[i+1] == nil {
				c.null = true
				return nil
			}
			if _, had := m.put(pairs[i], pairs[i+1]); had {
				return c.throwf(exIllegal, "duplicate key: %s", c.vm.text(pairs[i]))
			}
		}
		m.readOnly = true
		return c.vm.object("java/util/Map", m)
	}
	for n := range 11 {
		statics["java/util/Map->of("+strings.Repeat(O, 2*n)+")"+M] = func(c *call) any {
			pairs := make([]*Object, 2*n)
			for i := range pairs {
				pairs[i] = c.obj(i)
			}
			return fixed(c, pairs)
		}
	}
	defineStatic("java/util/Map", map[string]javaFunc{
		"entry(" + O + O + ")" + E: func(c *call) any {
			if c.obj(0) == nil || c.obj(1) == nil {
				c.null = true
				return nil
			}
			return c.vm.object("java/util/KeyValueHolder", &fixedEntry{c.obj(0), c.obj(1)})
		},
		"ofEntries([" + E + ")" + M: func(c *call) any {
			var pairs []*Object
			for _, e := range c.items(0) {
				if e == nil {
					c.null = true
					return nil
				}
				switch e := e.Value.(type) {
				case *Entry:
					pairs = append(pairs, e.Key, e.Value)
				case *fixedEntry:
					pairs = append(pairs, e.Key, e.Value)
				default:
					c.unknown = true
				}
			}
			if c.threw() {
				return nil
			}
			return fixed(c, pairs)
		},
		"copyOf(" + M + ")" + M: func(c *call) any {
			m := c.aMap(0)
			if c.threw() {
				return nil
			}
			var pairs []*Object
			for _, e := range m.ordered() {
				pairs = append(pairs, e.Key, e.Value)
			}
			return fixed(c, pairs)
		},
	})
	for _, name := range []string{"HashMap", "LinkedHashMap", "HashSet", "LinkedHashSet"} {
		cls := "java/util/" + name
		statics[cls+"->new"+name+"(I)L"+cls+";"] = func(c *call) any {
			if c.int(0) < 0 {
				return c.throwf(exIllegal, "Negative number of %s: %d", map[bool]string{true: "elements", false: "mappings"}[strings.HasSuffix(name, "Set")], c.int(0))
			}
			m := newMap(c.vm, cls)
			m.setSize(int(math.Ceil(float64(c.int(0))/0.75)), 0.75)
			return c.vm.object(cls, m)
		}
	}
	keySet := func(c *call) any {
		m := newMap(c.vm, "java/util/concurrent/ConcurrentHashMap")
		m.set = true
		return c.vm.object("java/util/concurrent/ConcurrentHashMap$KeySetView", m)
	}
	defineStatic("java/util/concurrent/ConcurrentHashMap", map[string]javaFunc{
		"newKeySet()Ljava/util/concurrent/ConcurrentHashMap$KeySetView;":  keySet,
		"newKeySet(I)Ljava/util/concurrent/ConcurrentHashMap$KeySetView;": keySet,
	})
}

// fixedEntry is an Entry that cannot be changed.
type fixedEntry Entry

func (*fixedEntry) javaKind() string         { return "FixedEntry" }
func (e *fixedEntry) cloneWith(c cloner) any { return &fixedEntry{c.object(e.Key), c.object(e.Value)} }
func (e *fixedEntry) javaText(vm *VM) string { return vm.text(e.Key) + "=" + vm.text(e.Value) }
func (e *fixedEntry) javaHash(vm *VM) int32  { return vm.hash(e.Key) ^ vm.hash(e.Value) }
func (e *fixedEntry) javaEqual(o any) bool   { return equalEntries((*Entry)(e), o) }

func equalEntries(e *Entry, o any) bool {
	f, ok := o.(*Entry)
	if g, is := o.(*fixedEntry); is {
		f, ok = (*Entry)(g), true
	}
	return ok && javaEquals(e.Key, f.Key) && javaEquals(e.Value, f.Value)
}

// keyLike is key for the ends of a view.
func (c *call) keyLike(m *Map, k *Object) bool {
	b := m.of()
	if b.order != keyOrder {
		c.unknown = true
		return false
	}
	other := k
	if len(b.entries) > 0 {
		other = b.entries[0].Key
	}
	c.compare(b.cmp, k, other)
	return !c.threw()
}

// withinOrAtEnd is within for an end of a view of a view: one that is not included may be
// just at the end of the other.
func (m *Map) withinOrAtEnd(b *bound) bool {
	if b.inclusive {
		return m.within(b.key)
	}
	if m.low != nil && m.compareKeys(b.key, m.low.key) < 0 {
		return false
	}
	if m.up != nil && m.compareKeys(b.key, m.up.key) > 0 {
		return false
	}
	return true
}

// comparator is the one of a sorted map, nil for the order of the keys.
func (m *Map) comparator() *Comparator {
	if m.base == nil {
		if m.order != keyOrder {
			return nil
		}
		return m.cmp
	}
	cmp := m.base.Value.(*Map).comparator()
	if m.reversed {
		return cmp.reverse()
	}
	return cmp
}

func (c *call) cloneMap(o *Object) any {
	m := o.Value.(*Map)
	if m.base != nil || m.readOnly {
		c.unknown = true
		return nil
	}
	cp := *m
	cp.mods = 0
	cp.copyEntries(m, func(e *Entry) *Entry { return &Entry{e.Key, e.Value} })
	if m.order == hashOrder && !m.old() && len(m.entries) > 0 { // the copy has a table of its own size
		cp.buckets, cp.entries, cp.index, cp.initial = nil, nil, map[any]*Entry{}, 0
		cp.reserve(len(m.entries), false)
		for _, e := range m.ordered() {
			cp.put(e.Key, e.Value)
		}
	}
	return &Object{Class: o.Class, Value: &cp}
}

// putAtEnd is LinkedHashMap.putFirst and putLast, and of a set addFirst and addLast.
func (c *call) putAtEnd(m *Map, last bool) any {
	b := m.of()
	if b.order != insertOrder {
		return c.throwf(exUnsupported, "")
	}
	k, v := c.obj(0), c.obj(1)
	old, _ := c.mapPut(m, k, v)
	if c.threw() {
		return nil
	}
	e := b.find(k)
	b.entries = slices.DeleteFunc(b.entries, func(x *Entry) bool { return x == e })
	if last != m.reversed {
		b.entries = append(b.entries, e)
	} else {
		b.entries = slices.Insert(b.entries, 0, e)
	}
	return old
}
