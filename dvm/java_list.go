package dvm

import (
	"fmt"
	"slices"
	"strings"
)

// ---- order -----------------------------------------------------------------

// Comparator is the payload of a java.util.Comparator of the library. A nil one is the
// order that the objects have themselves.
type Comparator struct {
	fold  bool        // String.CASE_INSENSITIVE_ORDER
	turns *Comparator // the opposite of this one
	back  bool        // whether there is one to be the opposite of; it may be nil

	nulls  int // -1 or 1: null is before or after everything, and inner says the rest
	inner  *Comparator
	then   *Comparator // what decides when inner does not
	chains bool        // whether there is a then
}

func (*Comparator) javaKind() string { return "Comparator" }

func (cmp *Comparator) reverse() *Comparator {
	if cmp != nil && cmp.back {
		return cmp.turns
	}
	return &Comparator{turns: cmp, back: true}
}

// twice is the opposite of the opposite: the same order.
func (cmp *Comparator) twice() *Comparator { return &Comparator{turns: cmp, back: true} }

// compare orders two objects that are known to have an order.
func (cmp *Comparator) compare(vm *VM, a, b *Object) int {
	r, _ := cmp.order(a, b)
	return r
}

func (cmp *Comparator) order(a, b *Object) (int, bool) {
	switch {
	case cmp != nil && cmp.nulls != 0:
		switch {
		case a == nil && b == nil:
			return 0, true
		case a == nil:
			return cmp.nulls, true
		case b == nil:
			return -cmp.nulls, true
		case cmp.inner == nil: // the others are all the same
			return 0, true
		}
		return cmp.inner.order(a, b)
	case cmp != nil && cmp.chains:
		if r, ok := cmp.inner.order(a, b); r != 0 || !ok {
			return r, ok
		}
		return cmp.then.order(a, b)
	case cmp != nil && cmp.back:
		return cmp.turns.order(b, a)
	case a == nil || b == nil:
		return 0, false
	case cmp != nil && cmp.fold:
		x, ok := a.Value.(string)
		y, ok2 := b.Value.(string)
		return int(compareFold(x, y)), ok && ok2
	}
	r, ok := compareBoxes(a.Value, b.Value)
	return int(r), ok
}

func compareFold(a, b string) int32 {
	x, y := []rune(a), []rune(b)
	for i := range min(len(x), len(y)) {
		if p, q := toLower(toUpper(x[i])), toLower(toUpper(y[i])); p != q {
			return p - q
		}
	}
	return int32(unitLen(a) - unitLen(b))
}

// compare is cmp.compare, or a.compareTo(b), with what they throw.
func (c *call) compare(cmp *Comparator, a, b *Object) int {
	r, ok := cmp.order(a, b)
	if ok || c.threw() {
		return r
	}
	if a == nil || b == nil {
		c.null = true
		return 0
	}
	_, self := compareBoxes(a.Value, a.Value)
	_, other := compareBoxes(b.Value, b.Value)
	switch { // an object of the guest may know how
	case self && b.Value != nil:
		c.badCast(b, a)
	case other && a.Value != nil && isFramework(a.Class.Name):
		c.throwf("java/lang/ClassCastException", "%s cannot be cast to java.lang.Comparable", strings.ReplaceAll(a.Class.Name, "/", "."))
	default:
		c.unknown = true
	}
	return 0
}

// comparator is the Comparator at argument i.
func (c *call) comparator(i int) *Comparator {
	o := c.obj(i)
	if o == nil {
		return nil
	}
	cmp, ok := o.Value.(*Comparator)
	c.unknown = c.unknown || !ok
	return cmp
}

func (c *call) sorted(items []*Object, cmp *Comparator) []*Object {
	out := slices.Clone(items)
	if len(out) == 1 {
		return out
	}
	slices.SortStableFunc(out, func(a, b *Object) int {
		if c.threw() {
			return 0
		}
		return c.compare(cmp, a, b)
	})
	return out
}

// ---- collections -----------------------------------------------------------

// collection is a payload that is a java.util.Collection.
type collection interface {
	all() []*Object
	add(c *call, o *Object) bool
	drop(c *call, o *Object) bool                 // remove(Object)
	keep(c *call, want func(o *Object) bool) bool // removes the others
	changes() int                                 // goes up when one is added or removed
}

type listKind int

const (
	arrayList    listKind = iota
	linkedList            // LinkedList
	vectorList            // Vector
	stackList             // Stack
	arrayDeque            // ArrayDeque
	linkedQueue           // ConcurrentLinkedQueue
	priorityList          // PriorityQueue: items is the heap
	copyOnWrite           // CopyOnWriteArrayList
	fixedSize             // Arrays.asList
	readOnlyList          // List.of, Collections.emptyList and so on
	lifoQueue             // Collections.asLifoQueue
)

// List is the payload of a java.util.List or Queue.
type List struct {
	items []*Object
	kind  listKind
	mods  int
	room  int // capacity of an ArrayList or a Vector; -1 before the first of one made without
	step  int // of a Vector, how much it grows

	base    *Object // of a view of another list: that one
	from, n int     // what of it; n is -1 for all of it
	turned  bool
	seen    int // changes of that one, to find out that it changed otherwise

	cmp   *Comparator // of a PriorityQueue
	names string      // the class whose name its exceptions and toString have
	array string      // of Arrays.asList: the class of the array that it is made of
}

func (l *List) cloneWith(c cloner) any {
	cp := *l
	cp.items, cp.base = c.payload(l.items).([]*Object), c.object(l.base)
	return &cp
}

func (l *List) all() []*Object {
	if l.base == nil {
		return l.items
	}
	items := l.base.Value.(collection).all()
	if l.n >= 0 {
		items = items[min(l.from, len(items)):min(l.from+l.n, len(items))]
	}
	if l.turned {
		items = slices.Clone(items)
		slices.Reverse(items)
	}
	return items
}

func (l *List) changes() int {
	if l.base != nil {
		return l.base.Value.(collection).changes()
	}
	return l.mods
}

// stale says that the list this one is a part of changed other than through this one.
func (l *List) stale() bool {
	if l.base == nil || l.n < 0 {
		return false
	}
	b, _ := l.baseList()
	return b.changes() != l.seen || b.stale()
}

// writable throws for a list that cannot change, or whose size cannot.
func (l *List) writable(c *call, size bool) bool {
	if l.kind == readOnlyList || size && l.kind == fixedSize {
		c.throwf(exUnsupported, "")
		return false
	}
	if b, ok := l.baseList(); ok {
		return b.writable(c, size)
	}
	return true
}

func (l *List) baseList() (*List, bool) {
	if l.base == nil {
		return nil, false
	}
	b, ok := l.base.Value.(*List)
	return b, ok
}

// splice puts items in the place of those from i to j.
func (l *List) splice(i, j int, items ...*Object) {
	if b, ok := l.baseList(); ok {
		if l.turned {
			n := len(l.all())
			items = slices.Clone(items)
			slices.Reverse(items)
			i, j = n-j, n-i
		}
		b.splice(l.from+i, l.from+j, items...)
		if l.n >= 0 {
			l.n += len(items) - (j - i)
		}
		l.seen = b.changes()
		return
	}
	if j-i == len(items) {
		if l.kind == copyOnWrite {
			l.items = slices.Clone(l.items)
			l.mods++
		}
		copy(l.items[i:], items)
		return
	}
	l.grow(len(l.items) + len(items) - (j - i))
	l.items = slices.Concat(l.items[:i], items, l.items[j:])
	l.mods++
}

// grow makes room for n, as much as the real list makes.
func (l *List) grow(n int) {
	switch {
	case l.kind == vectorList || l.kind == stackList:
		if n > l.room {
			if l.step > 0 {
				l.room = max(n, l.room+l.step)
			} else {
				l.room = max(n, 2*l.room)
			}
		}
	case l.kind != arrayList || n <= l.room:
	case l.room < 0:
		l.room = max(10, n)
	default:
		l.room = max(n, l.room+l.room>>1)
	}
}

func (l *List) noNulls() bool {
	return l.kind == arrayDeque || l.kind == linkedQueue || l.kind == priorityList
}

func (l *List) add(c *call, o *Object) bool {
	if !l.writable(c, true) {
		return false
	}
	if o == nil && l.noNulls() {
		c.null = true
		return false
	}
	switch l.kind {
	case priorityList:
		if c.compare(l.cmp, o, o); c.threw() {
			return false
		}
		if len(l.items) > 0 {
			if c.compare(l.cmp, o, l.items[0]); c.threw() {
				return false
			}
		}
		l.items = append(slices.Clone(l.items), nil)
		l.mods++
		l.up(c, len(l.items)-1, o)
	case lifoQueue:
		l.splice(0, 0, o)
	default:
		n := len(l.all())
		if l.base == nil && l.kind != copyOnWrite {
			l.grow(n + 1)
			l.items = append(l.items, o)
			l.mods++
		} else {
			l.splice(n, n, o)
		}
	}
	return true
}

// up and down keep the heap of a PriorityQueue as the real one does.
func (l *List) up(c *call, k int, o *Object) {
	for k > 0 {
		parent := (k - 1) / 2
		if c.compare(l.cmp, o, l.items[parent]) >= 0 {
			break
		}
		l.items[k] = l.items[parent]
		k = parent
	}
	l.items[k] = o
}

func (l *List) down(c *call, k int, o *Object) {
	n := len(l.items)
	for k < n/2 {
		child := 2*k + 1
		if child+1 < n && c.compare(l.cmp, l.items[child], l.items[child+1]) > 0 {
			child++
		}
		if c.compare(l.cmp, o, l.items[child]) <= 0 {
			break
		}
		l.items[k] = l.items[child]
		k = child
	}
	l.items[k] = o
}

func (l *List) heapify(c *call) {
	for i := len(l.items)/2 - 1; i >= 0; i-- {
		l.down(c, i, l.items[i])
	}
	if len(l.items) == 1 {
		c.compare(l.cmp, l.items[0], l.items[0])
	}
}

// removeAt removes the ith, of any kind of list.
func (l *List) removeAt(c *call, i int) *Object {
	if l.kind != priorityList {
		old := l.all()[i]
		l.splice(i, i+1)
		return old
	}
	old, last := l.items[i], len(l.items)-1
	moved := l.items[last]
	l.items = slices.Clone(l.items[:last])
	l.mods++
	if i < last {
		if l.down(c, i, moved); l.items[i] == moved {
			l.up(c, i, moved)
		}
	}
	return old
}

func (l *List) drop(c *call, o *Object) bool {
	if !l.writable(c, true) {
		return false
	}
	i := indexOf(l.all(), o)
	if i >= 0 {
		l.removeAt(c, i)
	}
	return i >= 0
}

func (l *List) keep(c *call, want func(o *Object) bool) bool {
	if !l.writable(c, true) {
		return false
	}
	items := l.all()
	kept := make([]*Object, 0, len(items))
	for _, o := range items {
		if want(o) {
			kept = append(kept, o)
		}
	}
	if len(kept) == len(items) {
		return false
	}
	l.splice(0, len(items), kept...)
	if l.kind == priorityList {
		l.heapify(c)
	}
	return true
}

func (m *Map) all() []*Object              { return m.keys() }
func (m *Map) add(c *call, o *Object) bool { _, had := c.mapPut(m, o, nil); return !had && !c.threw() }
func (m *Map) drop(c *call, o *Object) bool {
	return c.writable(m) && c.key(m, o, false) && m.remove(o) != nil
}
func (m *Map) keep(c *call, want func(o *Object) bool) bool {
	if !c.writable(m) {
		return false
	}
	changed := false
	for _, e := range m.ordered() {
		if !want(e.Key) {
			m.of().take(e)
			changed = true
		}
	}
	return changed
}

func (v *View) changes() int { return v.m().changes() }

// each returns the objects that the view shows, with the entry that each is of.
func (v *View) each() (out []*Object, of []*Entry) {
	of = v.m().ordered()
	for _, e := range of {
		switch v.kind {
		case viewKeys:
			out = append(out, e.Key)
		case viewValues:
			out = append(out, e.Value)
		default:
			var o any = e
			if v.m().of().readOnly || v.m().readOnly {
				o = (*fixedEntry)(e)
			}
			out = append(out, v.m().vm.object("java/util/Map$Entry", o))
		}
	}
	return out, of
}

func (v *View) all() []*Object { out, _ := v.each(); return out }

func (v *View) add(c *call, o *Object) bool {
	if v.kind != viewEntries || v.m().of().order != concurrentOrder {
		c.throwf(exUnsupported, "")
		return false
	}
	// a ConcurrentHashMap takes entries this way too
	e := &Entry{}
	switch x := o; {
	case x == nil:
		c.null = true
		return false
	default:
		switch p := x.Value.(type) {
		case *Entry:
			e = p
		case *fixedEntry:
			e = (*Entry)(p)
		default:
			c.badCast(o, &Object{Class: c.vm.ResolveClass("java/util/Map$Entry")})
			return false
		}
	}
	_, had := c.mapPut(v.m(), e.Key, e.Value)
	return !had && !c.threw()
}

func (v *View) drop(c *call, o *Object) bool {
	if !c.writable(v.m()) {
		return false
	}
	if v.kind == viewKeys {
		return v.m().drop(c, o)
	}
	items, of := v.each()
	i := indexOf(items, o)
	if i >= 0 {
		v.m().of().take(of[i])
	}
	return i >= 0
}

func (v *View) keep(c *call, want func(o *Object) bool) bool {
	if !c.writable(v.m()) {
		return false
	}
	changed := false
	items, of := v.each()
	for i, o := range items {
		if !want(o) {
			v.m().of().take(of[i])
			changed = true
		}
	}
	return changed
}

func indexOf(l []*Object, o *Object) int {
	return slices.IndexFunc(l, func(x *Object) bool { return javaEquals(o, x) })
}

func lastIndexOf(l []*Object, o *Object) int {
	for i := len(l) - 1; i >= 0; i-- {
		if javaEquals(o, l[i]) {
			return i
		}
	}
	return -1
}

// isSet and isList say which equals and hashCode an object has.
func isSet(v any) bool {
	switch v := v.(type) {
	case *Map:
		return v.set
	case *View:
		return v.kind != viewValues
	}
	return false
}

func isList(v any) bool {
	l, ok := v.(*List)
	return ok && !l.noNulls() && l.kind != lifoQueue && l.names != "java/util/Collection"
}

// ---- iterators -------------------------------------------------------------

// Iterator walks a collection: as it was when it began, except for a list, which may
// change on the way through the iterator itself.
type Iterator struct {
	items []*Object
	at    int

	of   *Object // the collection; nil for one that is only walked
	mods int
	last int  // what next or previous returned last, -1 if it was removed or there is none
	back bool // from the end
	live bool // it looks at the collection as it is at the time
}

func (it *Iterator) cloneWith(c cloner) any {
	cp := *it
	cp.items, cp.of = c.payload(it.items).([]*Object), c.object(it.of)
	return &cp
}

func (c *call) iterate(o *Object) *Object {
	it := &Iterator{of: o, last: -1}
	if col, ok := o.Value.(collection); ok {
		it.items, it.mods = slices.Clone(col.all()), col.changes()
	} else {
		it.items, _ = c.vm.itemsOf(o)
	}
	return c.vm.object("java/util/Iterator", it)
}

// failFast says whether an iterator notices that the collection changed meanwhile.
func failFast(v any) bool {
	switch v := v.(type) {
	case *List:
		if b, ok := v.baseList(); ok {
			return failFast(b)
		}
		return v.kind != copyOnWrite && v.kind != linkedQueue && v.kind != arrayDeque && v.kind != readOnlyList
	case *Map:
		return v.of().order != concurrentOrder
	case *View:
		return failFast(v.m())
	}
	return false
}

func (it *Iterator) changed(c *call) bool {
	if it.live {
		it.items = it.of.Value.(collection).all()
		return false
	}
	if it.of == nil {
		return false
	}
	col, ok := it.of.Value.(collection)
	if !ok {
		return false
	}
	if n := col.changes(); n != it.mods && failFast(it.of.Value) {
		c.throwf("java/util/ConcurrentModificationException", "")
		return true
	}
	return false
}

// live is whether hasNext looks at the list as it is now.
func (it *Iterator) size() int {
	if it.of != nil {
		if l, ok := it.of.Value.(*List); ok && failFast(l) {
			return len(l.all())
		}
	}
	return len(it.items)
}

func (it *Iterator) next(c *call) any {
	if it.of != nil && it.at >= len(it.items) {
		var m *Map
		switch v := it.of.Value.(type) {
		case *Map:
			m = v.of()
		case *View:
			m = v.m().of()
		}
		if m != nil && m.order == keyOrder { // which looks at that first
			return c.throwf(exNoElement, "")
		}
	}
	if it.changed(c) {
		return nil
	}
	if it.at >= len(it.items) {
		return c.throwf(exNoElement, "")
	}
	it.last = it.at
	it.at++
	return it.items[it.last]
}

func (it *Iterator) remove(c *call) any {
	if it.of == nil {
		return c.throwf(exUnsupported, "")
	}
	switch v := it.of.Value.(type) {
	case *List:
		if v.kind == copyOnWrite || !v.writable(c, true) {
			if !c.threw() {
				c.throwf(exUnsupported, "")
			}
			return nil
		}
	case *Map:
		if !c.writable(v) {
			return nil
		}
	case *View:
		if !c.writable(v.m()) {
			return nil
		}
	default:
		return c.throwf(exUnsupported, "")
	}
	l, _ := listOf(it.of)
	for l != nil && l.base != nil {
		l, _ = l.baseList()
	}
	if k := list0(l); l != nil && (k == linkedList || k == priorityList) && it.changed(c) {
		return nil // the others look whether there is one to remove first
	}
	if it.last < 0 {
		return c.throwf(exIllegalState, "")
	}
	if it.changed(c) {
		return nil
	}
	switch v := it.of.Value.(type) {
	case *List:
		at := it.last
		if it.back {
			at = len(it.items) - 1 - at
		}
		if items := v.all(); at < len(items) && items[at] == it.items[it.last] {
			v.removeAt(c, at)
		} else {
			v.drop(c, it.items[it.last])
		}
	case *Map:
		v.of().remove(it.items[it.last])
	case *View:
		if v.kind == viewKeys {
			v.m().of().remove(it.items[it.last])
		} else if items, of := v.each(); it.last-it.gone(items) < len(of) {
			v.m().of().take(of[it.last-it.gone(items)])
		}
	}
	it.mods = it.of.Value.(collection).changes()
	if _, isList := it.of.Value.(*List); isList {
		it.items = slices.Delete(slices.Clone(it.items), it.last, it.last+1)
		if it.at > it.last {
			it.at--
		}
	}
	it.last = -1
	return nil
}

// gone is how many were removed before the one it is at.
func (it *Iterator) gone(now []*Object) int { return len(it.items) - len(now) }

// ---- the methods -----------------------------------------------------------

func (c *call) aCollection(i int) collection {
	o := c.obj(i)
	if o == nil {
		c.null = true
		return nil
	}
	col, ok := o.Value.(collection)
	if m, isMap := o.Value.(*Map); isMap && !m.set {
		ok = false
	}
	if !ok {
		c.unknown = true
		return nil
	}
	return col
}

// badListIndex throws what the class of the list does.
func (c *call) badListIndex(l *List, i, n int, inserting bool) {
	kind := l.kind
	switch {
	case kind == vectorList || kind == stackList:
		if inserting {
			c.throwf("java/lang/ArrayIndexOutOfBoundsException", "%d > %d", i, n)
		} else {
			c.throwf("java/lang/ArrayIndexOutOfBoundsException", "Array index out of range: %d", i)
		}
	case kind == fixedSize || kind == copyOnWrite && !inserting:
		c.throwf("java/lang/ArrayIndexOutOfBoundsException", "Index %d out of bounds for length %d", i, n)
	case kind == linkedList || inserting || !c.vm.modern():
		c.throwf("java/lang/IndexOutOfBoundsException", "Index: %d, Size: %d", i, n)
	default:
		c.throwf("java/lang/IndexOutOfBoundsException", "Index %d out of bounds for length %d", i, n)
	}
}

func (c *call) listIndex(l *List, i, n int, inserting bool) bool {
	if i < 0 || i >= n {
		c.badListIndex(l, i, map[bool]int{true: n - 1, false: n}[inserting], inserting)
		return false
	}
	return true
}

var listClasses = map[string]listKind{"java/util/ArrayList": arrayList, "java/util/LinkedList": linkedList, "java/util/Vector": vectorList,
	"java/util/Stack": stackList, "java/util/ArrayDeque": arrayDeque, "java/util/concurrent/ConcurrentLinkedQueue": linkedQueue,
	"java/util/concurrent/ConcurrentLinkedDeque": linkedQueue, "java/util/concurrent/LinkedBlockingQueue": linkedQueue,
	"java/util/PriorityQueue": priorityList, "java/util/concurrent/CopyOnWriteArrayList": copyOnWrite}

// kinds are the method tables of a list.
func (l *List) kinds() []string {
	k := l.kind
	if b, ok := l.baseList(); ok && k == arrayList && b.kind != priorityList {
		k = arrayList
	}
	switch k {
	case linkedList:
		return []string{"Deque", "List", "Collection", "Object"}
	case vectorList:
		return []string{"Vector", "List", "Collection", "Object"}
	case stackList:
		return []string{"Stack", "Vector", "List", "Collection", "Object"}
	case arrayDeque, linkedQueue:
		return []string{"Deque", "Collection", "Object"}
	case priorityList, lifoQueue:
		return []string{"Queue", "Collection", "Object"}
	}
	if l.names == "java/util/Collection" {
		return []string{"Collection", "Object"}
	}
	return []string{"List", "Collection", "Object"}
}

// NewList makes a java.util.ArrayList.
func NewList(vm *VM, items ...*Object) *Object {
	return vm.object("java/util/ArrayList", &List{items: slices.Clone(items)})
}

func (vm *VM) fixedList(items ...*Object) *Object {
	return vm.object("java/util/List", &List{items: items, kind: readOnlyList})
}

func init() {
	const (
		O   = "Ljava/lang/Object;"
		C   = "Ljava/util/Collection;"
		L   = "Ljava/util/List;"
		IT  = "Ljava/util/Iterator;"
		LI  = "Ljava/util/ListIterator;"
		CMP = "Ljava/util/Comparator;"
	)
	list := func(c *call) *List { return c.recv.Value.(*List) }

	for cls, kind := range listClasses {
		sized := func(c *call) any {
			switch n := c.int(0); {
			case n < 0 && kind == priorityList, n == 0 && kind == priorityList:
				return c.throwf(exIllegal, "")
			case n < 0 && kind != arrayDeque:
				return c.throwf(exIllegal, "Illegal Capacity: %d", n)
			}
			return &List{kind: kind, room: c.int(0), step: c.int(1)}
		}
		filled := func(c *call) any {
			from := c.aCollection(0)
			if c.threw() {
				return nil
			}
			l := &List{items: slices.Clone(from.all()), kind: kind}
			l.room = len(l.items)
			if l.noNulls() && slices.Contains(l.items, nil) {
				c.null = true
				return nil
			}
			if kind == priorityList {
				switch v := from.(type) {
				case *List:
					l.cmp = v.cmp
				case *Map:
					l.cmp = v.comparator()
				}
				l.heapify(c)
			}
			return l
		}
		defineStatic(cls, map[string]javaFunc{
			"<init>()V": func(*call) any {
				return &List{kind: kind, room: map[bool]int{true: -1, false: 10}[kind == arrayList]}
			},
			"<init>(I)V":         sized,
			"<init>(" + C + ")V": filled,
		})
		switch kind {
		case priorityList:
			ordered := func(at int) javaFunc {
				return func(c *call) any {
					cmp := c.comparator(at)
					if at == 1 && c.int(0) < 1 {
						return c.throwf(exIllegal, "")
					}
					return &List{kind: kind, cmp: cmp}
				}
			}
			defineStatic(cls, map[string]javaFunc{"<init>(" + CMP + ")V": ordered(0), "<init>(I" + CMP + ")V": ordered(1),
				"<init>(Ljava/util/PriorityQueue;)V": filled, "<init>(Ljava/util/SortedSet;)V": filled})
		case vectorList:
			statics[cls+"-><init>(II)V"] = sized
		case copyOnWrite:
			statics[cls+"-><init>(["+O+")V"] = func(c *call) any { return &List{items: slices.Clone(c.items(0)), kind: kind} }
		}
	}

	// ---- Collection
	col := func(c *call) collection { return c.recv.Value.(collection) }
	all := func(c *call) []*Object { return col(c).all() }
	array := func(c *call) any {
		o := c.obj(0)
		if o == nil {
			c.null = true
			return nil
		}
		items, into := all(c), []*Object(nil)
		if v, ok := o.Value.([]*Object); ok {
			into = v
		} else if _, ok := o.Value.([]Ref); !ok {
			c.unknown = true
			return nil
		}
		for _, x := range items {
			if x != nil && !c.vm.fitsArray(o.Class, x) {
				return c.throwf("java/lang/ArrayStoreException", "source[0] of type %s cannot be stored in destination array of type %s",
					strings.ReplaceAll(x.Class.Name, "/", "."), simpleArrayName(o.Class.Name))
			}
		}
		if len(items) > len(into) {
			return &Object{Class: o.Class, Value: slices.Clone(items)}
		}
		copy(into, items)
		if len(items) < len(into) {
			into[len(items)] = nil
		}
		return o
	}
	other := func(c *call) (func(o *Object) bool, bool) { // whether the argument has it
		o := c.aCollection(0)
		if c.threw() {
			return nil, false
		}
		items := o.all()
		return func(x *Object) bool { return indexOf(items, x) >= 0 }, true
	}
	define("Collection", map[string]javaFunc{
		"size()I":         func(c *call) any { return int32(len(all(c))) },
		"isEmpty()Z":      func(c *call) any { return len(all(c)) == 0 },
		"iterator()" + IT: func(c *call) any { return c.iterate(c.recv) },
		"contains(" + O + ")Z": func(c *call) any {
			if m, ok := c.recv.Value.(*Map); ok {
				return c.key(m, c.obj(0), false) && m.find(c.obj(0)) != nil
			}
			if v, ok := c.recv.Value.(*View); ok && v.kind == viewKeys {
				return c.key(v.m(), c.obj(0), false) && v.m().find(c.obj(0)) != nil
			}
			return indexOf(all(c), c.obj(0)) >= 0
		},
		"containsAll(" + C + ")Z": func(c *call) any {
			o := c.aCollection(0)
			if c.threw() {
				return nil
			}
			items := all(c)
			for _, x := range o.all() {
				if indexOf(items, x) < 0 {
					return false
				}
			}
			return true
		},
		"add(" + O + ")Z":    func(c *call) any { return col(c).add(c, c.obj(0)) },
		"remove(" + O + ")Z": func(c *call) any { return col(c).drop(c, c.obj(0)) },
		"addAll(" + C + ")Z": func(c *call) any {
			o := c.aCollection(0)
			if c.threw() {
				return nil
			}
			if o == col(c) && (list0(o) == arrayDeque || list0(o) == priorityList || list0(o) == linkedQueue) {
				if list0(o) != arrayDeque {
					return c.throwf(exIllegal, "")
				}
				if len(o.all()) > 0 {
					l := o.(*List)
					l.items = append(l.items, l.items...)
					return c.throwf("java/util/ConcurrentModificationException", "")
				}
			}
			items := slices.Clone(o.all())
			if l, ok := o.(*List); ok && l == col(c) && l.kind == lifoQueue {
				c.unknown = true
				return nil
			}
			changed := false
			if l, ok := c.recv.Value.(*List); ok && !l.noNulls() && l.kind != lifoQueue {
				if l.kind == readOnlyList || l.kind == fixedSize && len(items) > 0 {
					l.writable(c, true)
					return nil
				}
				n := len(l.all())
				l.splice(n, n, items...)
				if len(items) == 0 && l.kind != linkedList && l.kind != copyOnWrite {
					l.touch()
				}
				return len(items) > 0
			}
			if m, ok := c.recv.Value.(*Map); ok && !c.writable(m) {
				return nil
			}
			if v, ok := c.recv.Value.(*View); ok {
				if !c.writable(v.m()) {
					return nil
				}
				if v.kind != viewEntries && v.m().of().order == concurrentOrder {
					return c.throwf(exUnsupported, "")
				}
			}
			for _, x := range items {
				changed = col(c).add(c, x) || changed
				if c.threw() {
					return nil
				}
			}
			return changed
		},
		"removeAll(" + C + ")Z": func(c *call) any {
			if has, ok := other(c); ok {
				return col(c).keep(c, func(o *Object) bool { return !has(o) })
			}
			return nil
		},
		"retainAll(" + C + ")Z": func(c *call) any {
			if has, ok := other(c); ok {
				return col(c).keep(c, has)
			}
			return nil
		},
		"clear()V": func(c *call) any {
			switch v := c.recv.Value.(type) {
			case *Map:
				if c.writable(v) {
					v.clear()
				}
			case *List:
				if n := len(v.all()); v.kind == fixedSize && n == 0 {
				} else if v.writable(c, true) {
					if v.splice(0, n); n == 0 {
						v.touch()
					}
				}
			case *View:
				if c.writable(v.m()) {
					v.m().clear()
				}
			}
			return nil
		},
		"toArray()[" + O: func(c *call) any {
			class := "[" + O
			if l, ok := c.recv.Value.(*List); ok && l.array != "" && !c.vm.since15() { // a clone of the array
				class = l.array
			}
			return c.vm.object(class, slices.Clone(all(c)))
		},
		"toArray([" + O + ")[" + O: array,
	})

	// ---- List
	insert := func(c *call, i int, items ...*Object) bool {
		l := list(c)
		if l.kind == fixedSize || l.kind == readOnlyList {
			return l.writable(c, true)
		}
		if !c.listIndex(l, i, len(l.all())+1, true) || !l.writable(c, true) {
			return false
		}
		l.splice(i, i, items...)
		return true
	}
	get := func(c *call) any {
		if l := list(c); c.listIndex(l, c.int(0), len(l.all()), false) {
			return l.all()[c.int(0)]
		}
		return nil
	}
	set := func(c *call, i int, o *Object) any {
		l := list(c)
		if !l.writable(c, false) || !c.listIndex(l, i, len(l.all()), false) {
			return nil
		}
		old := l.all()[i]
		l.splice(i, i+1, o)
		return old
	}
	removeAt := func(c *call, i int) any {
		l := list(c)
		if !l.writable(c, true) || !c.listIndex(l, i, len(l.all()), false) {
			return nil
		}
		return l.removeAt(c, i)
	}
	listIterator := func(c *call, at int) any {
		l := list(c)
		if at < 0 || at > len(l.all()) {
			c.throwf("java/lang/IndexOutOfBoundsException", "Index: %d", at)
			return nil
		}
		o := c.iterate(c.recv)
		o.Value.(*Iterator).at = at
		return &Object{Class: c.vm.ResolveClass("java/util/ListIterator"), Value: o.Value}
	}
	define("List", map[string]javaFunc{
		"get(I)" + O:          get,
		"set(I" + O + ")" + O: func(c *call) any { return set(c, c.int(0), c.obj(1)) },
		"add(I" + O + ")V":    func(c *call) any { insert(c, c.int(0), c.obj(1)); return nil },
		"addAll(I" + C + ")Z": func(c *call) any {
			l := list(c)
			bad := func() bool { return !c.listIndex(l, c.int(0), len(l.all())+1, true) }
			if l.kind != fixedSize && l.kind != readOnlyList && l.kind != copyOnWrite && bad() {
				return nil
			}
			o := c.aCollection(1)
			if c.threw() {
				return nil
			}
			items := slices.Clone(o.all())
			if l.kind == fixedSize && len(items) == 0 {
				return !bad() && false
			}
			if !insert(c, c.int(0), items...) {
				return nil
			}
			if len(items) == 0 && l.kind != linkedList && l.kind != copyOnWrite {
				l.touch()
			}
			return len(items) > 0
		},
		"remove(I)" + O:           func(c *call) any { return removeAt(c, c.int(0)) },
		"indexOf(" + O + ")I":     func(c *call) any { return int32(indexOf(all(c), c.obj(0))) },
		"lastIndexOf(" + O + ")I": func(c *call) any { return int32(lastIndexOf(all(c), c.obj(0))) },
		"listIterator()" + LI:     func(c *call) any { return listIterator(c, 0) },
		"listIterator(I)" + LI:    func(c *call) any { return listIterator(c, c.int(0)) },
		"subList(II)" + L: func(c *call) any {
			from, to, n := c.int(0), c.int(1), len(all(c))
			switch {
			case from < 0:
				return c.throwf("java/lang/IndexOutOfBoundsException", "fromIndex = %d", from)
			case to > n:
				return c.throwf("java/lang/IndexOutOfBoundsException", "toIndex = %d", to)
			case from > to && list(c).kind == copyOnWrite:
				return c.throwf("java/lang/IndexOutOfBoundsException", "")
			case from > to:
				return c.throwf(exIllegal, "fromIndex(%d) > toIndex(%d)", from, to)
			}
			return c.vm.object(L[1:len(L)-1], &List{base: c.recv, from: from, n: to - from, kind: subKind(list(c).kind), seen: list(c).changes()})
		},
		"sort(" + CMP + ")V": func(c *call) any {
			cmp := c.comparator(0)
			l := list(c)
			if !l.writable(c, false) {
				return nil
			}
			if sorted := c.sorted(l.all(), cmp); !c.threw() {
				l.splice(0, len(sorted), sorted...)
				if l.kind == arrayList || l.kind == vectorList || l.kind == stackList {
					l.touch()
				}
			}
			return nil
		},
		"reversed()" + L: func(c *call) any { return c.vm.object("java/util/List", &List{base: c.recv, n: -1, turned: true}) },
		"trimToSize()V":  func(c *call) any { l := list(c); l.touch(); l.room = len(l.items); return nil },
		"ensureCapacity(I)V": func(c *call) any {
			l, n := list(c), c.int(0)
			switch {
			case l.kind != arrayList:
				if n > 0 {
					l.touch()
					l.grow(n)
				}
			case n > l.room && !(l.room < 0 && n <= 10):
				l.touch()
				l.grow(n)
			}
			return nil
		},
		"capacity()I": func(c *call) any { return int32(list(c).room) },
		"clone()" + O: func(c *call) any {
			l := list(c)
			return &Object{Class: c.recv.Class, Value: &List{items: slices.Clone(l.items), kind: l.kind, cmp: l.cmp, room: len(l.items), step: l.step}}
		},
		"addIfAbsent(" + O + ")Z": func(c *call) any { return indexOf(all(c), c.obj(0)) < 0 && list(c).add(c, c.obj(0)) },
		"addAllAbsent(" + C + ")I": func(c *call) any {
			o, n := c.aCollection(0), 0
			if c.threw() {
				return nil
			}
			for _, x := range slices.Clone(o.all()) {
				if indexOf(all(c), x) < 0 && list(c).add(c, x) {
					n++
				}
			}
			return int32(n)
		},
		"indexOf(" + O + "I)I": func(c *call) any {
			items, from := all(c), c.int(1)
			if from < 0 {
				return c.throwf("java/lang/ArrayIndexOutOfBoundsException", "Index %d out of bounds for length %d", from, len(items))
			}
			if from < len(items) {
				if i := indexOf(items[from:], c.obj(0)); i >= 0 {
					return int32(from + i)
				}
			}
			return int32(-1)
		},
		"lastIndexOf(" + O + "I)I": func(c *call) any {
			items, from := all(c), c.int(1)
			if from >= len(items) && list(c).kind == copyOnWrite {
				return c.throwf("java/lang/ArrayIndexOutOfBoundsException", "Index %d out of bounds for length %d", from, len(items))
			} else if from >= len(items) {
				return c.throwf("java/lang/IndexOutOfBoundsException", "%d >= %d", from, len(items))
			}
			return int32(lastIndexOf(items[:max(from+1, 0)], c.obj(0)))
		},
	})

	// ---- the ends of a List, a Queue or a Deque
	ends := func(kind string, last bool, name string, throws bool, take bool) {
		methods[kind+"."+name+"()"+O] = func(c *call) any {
			l := list(c)
			if take && !l.writable(c, true) {
				return nil
			}
			n := len(l.all())
			if n == 0 {
				if throws {
					return c.throwf(exNoElement, "")
				}
				return nil
			}
			i := 0
			if last {
				i = n - 1
			}
			if take {
				return l.removeAt(c, i)
			}
			return l.all()[i]
		}
	}
	for _, kind := range []string{"Queue", "Deque"} {
		ends(kind, false, "element", true, false)
		ends(kind, false, "peek", false, false)
		ends(kind, false, "poll", false, true)
		ends(kind, false, "remove", true, true)
		methods[kind+".offer("+O+")Z"] = func(c *call) any { return list(c).add(c, c.obj(0)) }
	}
	for _, kind := range []string{"Deque", "List"} {
		ends(kind, false, "getFirst", true, false)
		ends(kind, true, "getLast", true, false)
		ends(kind, false, "removeFirst", true, true)
		ends(kind, true, "removeLast", true, true)
	}
	ends("Deque", false, "peekFirst", false, false)
	ends("Deque", true, "peekLast", false, false)
	ends("Deque", false, "pollFirst", false, true)
	ends("Deque", true, "pollLast", false, true)
	ends("Deque", false, "pop", true, true)
	first := func(result any) javaFunc {
		return func(c *call) any {
			l := list(c)
			if !l.writable(c, true) {
				return nil
			}
			if c.null = c.obj(0) == nil && l.noNulls(); !c.null {
				l.splice(0, 0, c.obj(0))
			}
			return result
		}
	}
	last := func(result any) javaFunc { return func(c *call) any { list(c).add(c, c.obj(0)); return result } }
	occurrence := func(find func([]*Object, *Object) int) javaFunc {
		return func(c *call) any {
			i := find(all(c), c.obj(0))
			if i >= 0 {
				list(c).removeAt(c, i)
			}
			return i >= 0
		}
	}
	define("Deque", map[string]javaFunc{
		"addFirst(" + O + ")V":              first(nil),
		"push(" + O + ")V":                  first(nil),
		"offerFirst(" + O + ")Z":            first(true),
		"addLast(" + O + ")V":               last(nil),
		"offerLast(" + O + ")Z":             last(true),
		"removeFirstOccurrence(" + O + ")Z": occurrence(indexOf),
		"removeLastOccurrence(" + O + ")Z":  occurrence(lastIndexOf),
		"descendingIterator()" + IT: func(c *call) any {
			o := c.iterate(c.recv)
			it := o.Value.(*Iterator)
			slices.Reverse(it.items)
			it.back = true
			return o
		},
		"clone()" + O: func(c *call) any {
			return &Object{Class: c.recv.Class, Value: &List{items: slices.Clone(list(c).items), kind: list(c).kind}}
		},
		"reversed()Ljava/util/Deque;": func(c *call) any {
			return c.vm.object("java/util/Deque", &List{base: c.recv, n: -1, turned: true, kind: linkedList})
		},
	})
	define("List", map[string]javaFunc{"addFirst(" + O + ")V": first(nil), "addLast(" + O + ")V": last(nil)})
	methods["Queue.comparator()"+CMP] = func(c *call) any {
		if list(c).cmp == nil {
			return nil
		}
		return c.vm.object("java/util/Comparator", list(c).cmp)
	}

	// ---- Vector and Stack
	at := func(c *call, i int) bool { // elementAt and its like have another message
		if n := len(all(c)); i >= n {
			c.throwf("java/lang/ArrayIndexOutOfBoundsException", "%d >= %d", i, n)
			return false
		}
		return c.listIndex(list(c), i, len(all(c)), false)
	}
	ends("Vector", false, "firstElement", true, false)
	ends("Vector", true, "lastElement", true, false)
	define("Vector", map[string]javaFunc{
		"elementAt(I)" + O: func(c *call) any {
			if at(c, c.int(0)) {
				return all(c)[c.int(0)]
			}
			return nil
		},
		"setElementAt(" + O + "I)V": func(c *call) any {
			if at(c, c.int(1)) {
				list(c).splice(c.int(1), c.int(1)+1, c.obj(0))
			}
			return nil
		},
		"removeElementAt(I)V": func(c *call) any {
			if at(c, c.int(0)) {
				list(c).removeAt(c, c.int(0))
			}
			return nil
		},
		"insertElementAt(" + O + "I)V": func(c *call) any { insert(c, c.int(1), c.obj(0)); return nil },
		"addElement(" + O + ")V":       last(nil),
		"removeElement(" + O + ")Z":    func(c *call) any { return list(c).drop(c, c.obj(0)) },
		"removeAllElements()V":         func(c *call) any { l := list(c); l.splice(0, len(l.all())); return nil },
		"elements()Ljava/util/Enumeration;": func(c *call) any {
			return c.vm.object("java/util/Enumeration", &Iterator{of: c.recv, live: true, last: -1})
		},
		"setSize(I)V": func(c *call) any {
			l, n := list(c), c.int(0)
			if n < 0 {
				return c.throwf("java/lang/ArrayIndexOutOfBoundsException", "Index %d out of bounds for length %d", n, len(l.items))
			}
			if c.unknown = n > maxBigBits; c.unknown {
				return nil
			}
			if have := len(l.items); n < have {
				l.splice(n, have)
			} else {
				l.splice(have, have, make([]*Object, n-have)...)
			}
			return nil
		},
		"copyInto([" + O + ")V": func(c *call) any {
			into := c.items(0)
			if c.threw() {
				return nil
			}
			if len(into) < len(all(c)) {
				return c.throwf("java/lang/ArrayIndexOutOfBoundsException", "arraycopy: last destination index %d out of bounds for object array[%d]", len(all(c)), len(into))
			}
			copy(into, all(c))
			return nil
		},
	})
	ends("Stack", true, "peek", true, false)
	ends("Stack", true, "pop", true, true)
	for _, name := range []string{"peek", "pop"} {
		inner := methods["Stack."+name+"()"+O]
		methods["Stack."+name+"()"+O] = func(c *call) any {
			if len(all(c)) == 0 {
				return c.throwf("java/util/EmptyStackException", "")
			}
			return inner(c)
		}
	}
	define("Stack", map[string]javaFunc{
		"push(" + O + ")" + O: func(c *call) any { list(c).add(c, c.obj(0)); return c.obj(0) },
		"empty()Z":            func(c *call) any { return len(all(c)) == 0 },
		"search(" + O + ")I": func(c *call) any {
			if i := lastIndexOf(all(c), c.obj(0)); i >= 0 {
				return int32(len(all(c)) - i)
			}
			return int32(-1)
		},
	})

	// ---- iterators
	it := func(c *call) *Iterator { return c.recv.Value.(*Iterator) }
	next := func(c *call) any { return it(c).next(c) }
	more := func(c *call) any {
		if it(c).live {
			return it(c).at < it(c).size()
		}
		return it(c).at != it(c).size()
	}
	moved := func(c *call, i *Iterator) { // the list changed through the iterator
		i.items = slices.Clone(i.of.Value.(*List).all())
		i.mods, i.last = i.of.Value.(collection).changes(), -1
	}
	define("Iterator", map[string]javaFunc{
		"next()" + O: next, "nextElement()" + O: next, "hasNext()Z": more, "hasMoreElements()Z": more,
		"asIterator()" + IT: func(c *call) any {
			return c.vm.object("java/util/Iterator", c.recv.Value)
		},
		"remove()V":        func(c *call) any { return it(c).remove(c) },
		"hasPrevious()Z":   func(c *call) any { return it(c).at != 0 },
		"nextIndex()I":     func(c *call) any { return int32(it(c).at) },
		"previousIndex()I": func(c *call) any { return int32(it(c).at - 1) },
		"previous()" + O: func(c *call) any {
			i := it(c)
			if i.changed(c) {
				return nil
			}
			if i.at == 0 {
				return c.throwf(exNoElement, "")
			}
			i.at--
			i.last = i.at
			return i.items[i.at]
		},
		"set(" + O + ")V": func(c *call) any {
			i := it(c)
			l, ok := listOf(i.of)
			if !ok || l.kind == copyOnWrite || !l.writable(c, false) {
				if !c.threw() {
					c.throwf(exUnsupported, "")
				}
				return nil
			}
			if i.last < 0 {
				return c.throwf(exIllegalState, "")
			}
			if i.changed(c) {
				return nil
			}
			l.splice(i.last, i.last+1, c.obj(0))
			i.items = slices.Clone(l.all())
			return nil
		},
		"add(" + O + ")V": func(c *call) any {
			i := it(c)
			l, ok := listOf(i.of)
			if !ok || l.kind == copyOnWrite || !l.writable(c, true) {
				if !c.threw() {
					c.throwf(exUnsupported, "")
				}
				return nil
			}
			if i.changed(c) {
				return nil
			}
			l.splice(i.at, i.at, c.obj(0))
			i.at++
			moved(c, i)
			return nil
		},
	})

	// ---- lists that do not change
	fixed := func(c *call, items []*Object) any {
		if slices.Contains(items, nil) {
			c.null = true
			return nil
		}
		return c.vm.fixedList(items...)
	}
	fixedSet := func(c *call, items []*Object, duplicates bool) any {
		m := newMap(c.vm, "java/util/LinkedHashSet")
		for _, o := range items {
			if o == nil {
				c.null = true
				return nil
			}
			if _, had := m.put(o, nil); had && !duplicates {
				return c.throwf(exIllegal, "duplicate element: %s", c.vm.text(o))
			}
		}
		m.readOnly = true
		return c.vm.object("java/util/Set", m)
	}
	for n := range 11 {
		args := func(c *call) []*Object {
			out := make([]*Object, n)
			for i := range out {
				out[i] = c.obj(i)
			}
			return out
		}
		statics["java/util/List->of("+strings.Repeat(O, n)+")"+L] = func(c *call) any { return fixed(c, args(c)) }
		statics["java/util/Set->of("+strings.Repeat(O, n)+")Ljava/util/Set;"] = func(c *call) any { return fixedSet(c, args(c), false) }
	}
	statics["java/util/List->of(["+O+")"+L] = func(c *call) any { return fixed(c, slices.Clone(c.items(0))) }
	statics["java/util/Set->of(["+O+")Ljava/util/Set;"] = func(c *call) any { return fixedSet(c, c.items(0), false) }
	statics["java/util/List->copyOf("+C+")"+L] = func(c *call) any { return fixed(c, slices.Clone(c.items(0))) }
	statics["java/util/Set->copyOf("+C+")Ljava/util/Set;"] = func(c *call) any { return fixedSet(c, c.items(0), true) }

	// ---- Comparator
	cmp := func(f func(c *call) *Comparator) javaFunc {
		return func(c *call) any {
			o := f(c)
			if o == nil { // the order of the objects, as an object
				o = (&Comparator{back: true}).twice()
			}
			return c.vm.object("java/util/Comparator", o)
		}
	}
	defineStatic("java/util/Comparator", map[string]javaFunc{
		"naturalOrder()" + CMP: cmp(func(*call) *Comparator { return nil }),
		"reverseOrder()" + CMP: cmp(func(*call) *Comparator { return &Comparator{back: true} }),
	})
	for name, first := range map[string]int{"nullsFirst": -1, "nullsLast": 1} {
		statics["java/util/Comparator->"+name+"("+CMP+")"+CMP] = cmp(func(c *call) *Comparator {
			return &Comparator{nulls: first, inner: c.comparator(0)}
		})
	}
	methods["Comparator.thenComparing("+CMP+")"+CMP] = cmp(func(c *call) *Comparator {
		c.null = c.obj(0) == nil
		return &Comparator{inner: c.recv.Value.(*Comparator), then: c.comparator(0), chains: true}
	})
	defineStatic("java/util/Collections", map[string]javaFunc{
		"reverseOrder()" + CMP: cmp(func(*call) *Comparator { return &Comparator{back: true} }),
		"reverseOrder(" + CMP + ")" + CMP: cmp(func(c *call) *Comparator {
			return c.comparator(0).reverse()
		}),
	})
	define("Comparator", map[string]javaFunc{
		"compare(" + O + O + ")I": func(c *call) any { return int32(c.compare(c.recv.Value.(*Comparator), c.obj(0), c.obj(1))) },
		"reversed()" + CMP:        cmp(func(c *call) *Comparator { return c.recv.Value.(*Comparator).reverse() }),
	})
	statics["java/util/Objects->compare("+O+O+CMP+")I"] = func(c *call) any {
		if c.obj(0) == c.obj(1) {
			return int32(0)
		}
		o := c.comparator(2)
		if c.null = c.obj(2) == nil; c.threw() {
			return nil
		}
		return int32(c.compare(o, c.obj(0), c.obj(1)))
	}
}

func subKind(k listKind) listKind {
	if k == readOnlyList || k == fixedSize {
		return k
	}
	return arrayList
}

func list0(v any) listKind {
	if l, ok := v.(*List); ok && l != nil { // that of a map has none
		return l.kind
	}
	return -1
}

func listOf(o *Object) (*List, bool) {
	if o == nil {
		return nil, false
	}
	l, ok := o.Value.(*List)
	return l, ok
}

// touch counts a change that leaves the size as it is.
func (l *List) touch() {
	if b, ok := l.baseList(); ok {
		b.touch()
		l.seen = b.changes()
		return
	}
	l.mods++
}

// fitsArray says whether an array of the class takes o, as far as the library knows.
func (vm *VM) fitsArray(array *Class, o *Object) bool {
	if array == nil || o.Class == nil {
		return true
	}
	elem := strings.TrimSuffix(strings.TrimPrefix(array.Name, "[L"), ";")
	switch elem {
	case "java/lang/String", "java/lang/Integer", "java/lang/Long", "java/lang/Short", "java/lang/Byte", "java/lang/Double", "java/lang/Float", "java/lang/Boolean", "java/lang/Character":
		return o.Class.Name == elem
	}
	return true
}

func simpleArrayName(s string) string {
	return fmt.Sprint(strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(s, "[L"), ";"), "/", "."), "[]")
}
