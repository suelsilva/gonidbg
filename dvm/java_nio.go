package dvm

import (
	"encoding/binary"
	"math"
	"slices"
	"strconv"
)

// Memory is that of the guest, for direct buffers.
type Memory interface {
	ReadMemory(addr uint64, p []byte) bool
	WriteMemory(addr uint64, p []byte) bool
	AllocMemory(size int) uint64 // zeroed, for good; 0 if there is none
}

// nioBuffer is what a java.nio buffer is: the payload of one on an array, and of a direct
// one what Java adds to the DirectBuffer.
type nioBuffer struct {
	elem string // "B" for bytes, as in a signature

	array *Object // the array, a byte[] for a view of a ByteBuffer
	view  bool    // the elements are made of bytes
	addr  uint64  // of a direct one
	text  []uint16
	off   int // of element 0: in the array, or in bytes

	pos, limit, cap, mark int
	little                bool
	readOnly              bool
}

func (*nioBuffer) javaKind() string { return "NIO" }
func (b *nioBuffer) cloneWith(c cloner) any {
	cp := *b
	cp.array = c.object(b.array)
	return &cp
}

var elemSizes = map[string]int{"B": 1, "C": 2, "S": 2, "I": 4, "J": 8, "F": 4, "D": 8}
var bufferNames = map[string]string{"B": "Byte", "C": "Char", "S": "Short", "I": "Int", "J": "Long", "F": "Float", "D": "Double"}

func (b *nioBuffer) class() string { return "java/nio/" + bufferNames[b.elem] + "Buffer" }

// nioOf is the buffer of an object; nil if it is none.
func nioOf(o *Object) *nioBuffer {
	switch v := o.Value.(type) {
	case *nioBuffer:
		return v
	case DirectBuffer:
		if b, ok := o.fields[nioField].(*nioBuffer); ok {
			return b
		}
		b := &nioBuffer{elem: "B", addr: v.Addr, limit: int(v.Capacity), cap: int(v.Capacity), mark: -1}
		o.SetField(nioField, b)
		return b
	}
	return nil
}

const nioField = "java/nio/Buffer->state"

func (c *call) nio(i int) *nioBuffer {
	o := c.obj(i)
	if o == nil {
		c.null = true
		return &nioBuffer{elem: "B"}
	}
	b := nioOf(o)
	if b == nil {
		c.unknown = true
		return &nioBuffer{elem: "B"}
	}
	return b
}

// nioObject makes the object of a buffer.
func (vm *VM) nioObject(b *nioBuffer) *Object {
	if b.addr != 0 && b.elem == "B" {
		o := vm.object("java/nio/DirectByteBuffer", DirectBuffer{Addr: b.addr + uint64(b.off), Capacity: int64(b.cap)})
		b.addr, b.off = b.addr+uint64(b.off), 0
		o.SetField(nioField, b)
		return o
	}
	return vm.object(b.class(), b)
}

func (b *nioBuffer) direct() bool { return b.addr != 0 }

func (b *nioBuffer) order() binary.ByteOrder {
	if b.little {
		return binary.LittleEndian
	}
	return binary.BigEndian
}

// raw reads n bytes at byte i of a buffer that is made of bytes.
func (b *nioBuffer) raw(vm *VM, i, n int) []byte {
	if b.direct() {
		p := make([]byte, n)
		if vm.host.Memory != nil {
			vm.host.Memory.ReadMemory(b.addr+uint64(b.off+i), p)
		}
		return p
	}
	return b.array.Value.([]byte)[b.off+i : b.off+i+n]
}

func (b *nioBuffer) setRaw(vm *VM, i int, p []byte) {
	if b.direct() {
		if vm.host.Memory != nil {
			vm.host.Memory.WriteMemory(b.addr+uint64(b.off+i), p)
		}
		return
	}
	copy(b.array.Value.([]byte)[b.off+i:], p)
}

// decodeElem makes a value of the bytes of one.
func decodeElem(elem string, o binary.ByteOrder, p []byte) any {
	switch elem {
	case "B":
		return int8(p[0])
	case "C":
		return o.Uint16(p)
	case "S":
		return int16(o.Uint16(p))
	case "I":
		return int32(o.Uint32(p))
	case "J":
		return int64(o.Uint64(p))
	case "F":
		return math.Float32frombits(o.Uint32(p))
	}
	return math.Float64frombits(o.Uint64(p))
}

func encodeElem(o binary.ByteOrder, v any) []byte {
	p := make([]byte, 8)
	switch v := v.(type) {
	case int8:
		return []byte{byte(v)}
	case uint16:
		o.PutUint16(p, v)
		return p[:2]
	case int16:
		o.PutUint16(p, uint16(v))
		return p[:2]
	case int32:
		o.PutUint32(p, uint32(v))
		return p[:4]
	case float32:
		o.PutUint32(p, math.Float32bits(v))
		return p[:4]
	case int64:
		o.PutUint64(p, uint64(v))
	case float64:
		o.PutUint64(p, math.Float64bits(v))
	}
	return p
}

func (b *nioBuffer) bytewise() bool { return b.view || b.direct() || b.elem == "B" }

func (b *nioBuffer) get(vm *VM, i int) any {
	switch {
	case b.text != nil:
		return b.text[b.off+i]
	case b.bytewise():
		n := elemSizes[b.elem]
		return decodeElem(b.elem, b.order(), b.raw(vm, i*n, n))
	}
	s, _ := slotsOf(b.array.Value)
	return s.get(b.off + i)
}

func (b *nioBuffer) set(vm *VM, i int, v any) {
	if b.bytewise() {
		b.setRaw(vm, i*elemSizes[b.elem], encodeElem(b.order(), v))
		return
	}
	s, _ := slotsOf(b.array.Value)
	s.set(b.off+i, v)
}

func (b *nioBuffer) javaText(vm *VM, _ *Object) string {
	if b.elem == "C" {
		u := make([]uint16, 0, b.limit-b.pos)
		for i := b.pos; i < b.limit; i++ {
			u = append(u, b.get(vm, i).(uint16))
		}
		return JavaString(u)
	}
	name := "java.nio.Heap" + bufferNames[b.elem] + "Buffer"
	if b.view {
		name = "java.nio.ByteBufferAs" + bufferNames[b.elem] + "Buffer"
	} else if b.direct() {
		name = "java.nio.Direct" + bufferNames[b.elem] + "Buffer"
	}
	return name + "[pos=" + strconv.Itoa(b.pos) + " lim=" + strconv.Itoa(b.limit) + " cap=" + strconv.Itoa(b.cap) + "]"
}

func (b *nioBuffer) hash(vm *VM) int32 {
	h := int32(1)
	for i := b.limit - 1; i >= b.pos; i-- {
		v := b.get(vm, i)
		x := int32(0)
		switch v := v.(type) {
		case int8:
			x = int32(v)
		case uint16:
			x = int32(v)
		case int16:
			x = int32(v)
		case int32:
			x = v
		case int64:
			x = int32(v)
		case float32:
			x = int32(truncateInt(float64(v)))
		case float64:
			x = int32(truncateInt(v))
		}
		h = 31*h + x
	}
	return h
}

func truncateInt(v float64) int64 { return min(max(truncate(v), math.MinInt32), math.MaxInt32) }

// sameElem is what equals and mismatch take for the same: also two zeros.
func sameElem(a, b any) bool {
	switch x := a.(type) {
	case float32:
		y := b.(float32)
		return x == y || x != x && y != y
	case float64:
		y := b.(float64)
		return x == y || x != x && y != y
	}
	return a == b
}

func (b *nioBuffer) mismatch(vm *VM, d *nioBuffer) int {
	n := min(b.limit-b.pos, d.limit-d.pos)
	for i := range n {
		if !sameElem(b.get(vm, b.pos+i), d.get(vm, d.pos+i)) {
			return i
		}
	}
	if b.limit-b.pos == d.limit-d.pos {
		return -1
	}
	return n
}

func equalBuffers(vm *VM, a, b *Object) bool {
	x, y := nioOf(a), nioOf(b)
	return x != nil && y != nil && x.elem == y.elem && x.mismatch(vm, y) < 0
}

const (
	exUnderflow = "java/nio/BufferUnderflowException"
	exOverflow  = "java/nio/BufferOverflowException"
	exReadOnly  = "java/nio/ReadOnlyBufferException"
)

// takeBuffer is what remains of the ByteBuffer at argument i, which it takes.
func (c *call) takeBuffer(i int) []byte {
	b := c.nio(i)
	if c.threw() {
		return nil
	}
	p := slices.Clone(b.raw(c.vm, b.pos, b.limit-b.pos))
	b.pos = b.limit
	return p
}

// fillBuffer gives f the room in the ByteBuffer at argument i, which moves by what f says.
func (c *call) fillBuffer(i int, f func(p []byte) any) any {
	b := c.nio(i)
	if c.threw() {
		return nil
	}
	if b.readOnly {
		return c.throwf(exReadOnly, "")
	}
	p := make([]byte, b.limit-b.pos)
	r := f(p)
	if n, ok := r.(int32); ok && n > 0 {
		b.setRaw(c.vm, b.pos, p[:n])
		b.pos += int(n)
	}
	return r
}

func (vm *VM) byteOrder(little bool) *Object { return vm.enum("java/nio/ByteOrder", int(b2i(little))) }

func init() {
	const (
		OR = "Ljava/nio/ByteOrder;"
		CS = "Ljava/lang/CharSequence;"
		S  = "Ljava/lang/String;"
		BB = "Ljava/nio/ByteBuffer;"
		CB = "Ljava/nio/CharBuffer;"
	)
	statics["java/nio/ByteOrder->nativeOrder()"+OR] = func(c *call) any { return c.vm.byteOrder(true) }
	self := func(c *call) *nioBuffer { return nioOf(c.recv) }
	writable := func(c *call) bool {
		if self(c).readOnly || self(c).text != nil {
			c.throwf(exReadOnly, "")
			return false
		}
		return true
	}
	setLimit := func(c *call, n int) any {
		b := self(c)
		if n > b.cap || n < 0 {
			if n < 0 {
				return c.throwf(exIllegal, "newLimit < 0: (%d < 0)", n)
			}
			return c.throwf(exIllegal, "newLimit > capacity: (%d > %d)", n, b.cap)
		}
		b.limit, b.pos = n, min(b.pos, n)
		if b.mark > n {
			b.mark = -1
		}
		return c.recv
	}
	index := func(c *call, i, size int) bool {
		b := self(c)
		if i < 0 || size > b.limit-i {
			c.throwf(exBounds, "index=%d out of bounds (limit=%d)", i, b.limit)
			return false
		}
		return true
	}
	const B0 = "Ljava/nio/Buffer;"
	common := map[string]javaFunc{
		"capacity()I":     func(c *call) any { return int32(self(c).cap) },
		"position()I":     func(c *call) any { return int32(self(c).pos) },
		"limit()I":        func(c *call) any { return int32(self(c).limit) },
		"remaining()I":    func(c *call) any { return int32(self(c).limit - self(c).pos) },
		"hasRemaining()Z": func(c *call) any { return self(c).pos < self(c).limit },
		"isReadOnly()Z":   func(c *call) any { return self(c).readOnly || self(c).text != nil },
		"isDirect()Z":     func(c *call) any { return self(c).direct() },
		"hasArray()Z":     func(c *call) any { b := self(c); return b.array != nil && !b.view && !b.readOnly },
		"arrayOffset()I": func(c *call) any {
			b := self(c)
			switch {
			case b.array == nil || b.view:
				return c.throwf(exUnsupported, "")
			case b.readOnly:
				return c.throwf(exReadOnly, "")
			}
			return int32(b.off)
		},
		"order()" + OR: func(c *call) any {
			if b := self(c); b.view || b.elem == "B" {
				return c.vm.byteOrder(b.little)
			}
			return c.vm.byteOrder(true)
		},
		"equals(Ljava/lang/Object;)Z": func(c *call) any {
			return c.obj(0) == c.recv || c.obj(0) != nil && equalBuffers(c.vm, c.recv, c.obj(0))
		},
		"hashCode()I": func(c *call) any { return self(c).hash(c.vm) },
		"position(I)" + B0: func(c *call) any {
			b, n := self(c), c.int(0)
			if n < 0 {
				return c.throwf(exIllegal, "newPosition < 0: (%d < 0)", n)
			}
			if n > b.limit {
				return c.throwf(exIllegal, "newPosition > limit: (%d > %d)", n, b.limit)
			}
			if b.pos = n; b.mark > n {
				b.mark = -1
			}
			return c.recv
		},
		"limit(I)" + B0: func(c *call) any { return setLimit(c, c.int(0)) },
		"mark()" + B0:   func(c *call) any { self(c).mark = self(c).pos; return c.recv },
		"reset()" + B0: func(c *call) any {
			if self(c).mark < 0 {
				return c.throwf("java/nio/InvalidMarkException", "")
			}
			self(c).pos = self(c).mark
			return c.recv
		},
		"clear()" + B0:  func(c *call) any { b := self(c); b.pos, b.limit, b.mark = 0, b.cap, -1; return c.recv },
		"flip()" + B0:   func(c *call) any { b := self(c); b.limit, b.pos, b.mark = b.pos, 0, -1; return c.recv },
		"rewind()" + B0: func(c *call) any { self(c).pos, self(c).mark = 0, -1; return c.recv },
	}
	define("NIO", common)
	for sig, f := range common { // they return the class they are of
		if name, ok := cutSuffix(sig, B0); ok {
			for _, n := range bufferNames {
				methods["NIO."+name+"Ljava/nio/"+n+"Buffer;"] = f
			}
		}
	}

	for p, name := range bufferNames {
		cls := "java/nio/" + name + "Buffer"
		T, A, size, value := "L"+cls+";", "["+p, elemSizes[p], primitives[p]
		wrap := func(c *call, off, n int) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			s, ok := slotsOf(o.Value)
			if c.unknown = !ok; !ok {
				return nil
			}
			if n < 0 {
				n = s.n
			}
			if off < 0 || c.args.Len() > 1 && c.int(2) < 0 || off > s.n-n {
				return c.throwf(exBounds, "")
			}
			return c.vm.nioObject(&nioBuffer{elem: p, array: o, pos: off, limit: off + n, cap: s.n, mark: -1})
		}
		defineStatic(cls, map[string]javaFunc{
			"allocate(I)" + T: func(c *call) any {
				n := c.int(0)
				if n < 0 {
					return c.throwf(exIllegal, "capacity < 0: (%d < 0)", n)
				}
				if c.unknown = n > maxBigBits*64; c.unknown {
					return nil
				}
				a := c.vm.object("["+p, primitiveArray(p, n, func(int) any { return primitives[p](&call{vm: c.vm, args: NewVaList(c.vm, []uint64{0})}, 0) }))
				return c.vm.nioObject(&nioBuffer{elem: p, array: a, limit: n, cap: n, mark: -1})
			},
			"wrap(" + A + ")" + T:   func(c *call) any { return wrap(c, 0, -1) },
			"wrap(" + A + "II)" + T: func(c *call) any { return wrap(c, c.int(1), c.int(2)) },
		})
		derive := func(c *call, from, n int, whole bool) *nioBuffer {
			b := *self(c)
			b.little = b.little && b.view || !b.view && b.elem != "B" && b.little
			if whole {
				return &b
			}
			if b.bytewise() {
				from *= size
			}
			b.off += from
			b.pos, b.limit, b.cap, b.mark = 0, n, n, -1
			return &b
		}
		// bulk are the methods that move an array, or a part of it.
		bulk := func(absolute, ranged, put bool) javaFunc {
			return func(c *call) any {
				b, at, i := self(c), self(c).pos, 0
				if absolute {
					at, i = c.int(0), 1
				}
				if put && !absolute && !writable(c) {
					return nil
				}
				if absolute && put && !writable(c) {
					return nil
				}
				if absolute && ranged && (at < 0 || c.int(3) < 0 || at > b.limit-c.int(3)) {
					return c.throwf(exBounds, "Range [%d, %d + %d) out of bounds for length %d", at, at, c.int(3), b.limit)
				}
				o := c.obj(i)
				if o == nil {
					c.null = true
					return nil
				}
				s, ok := slotsOf(o.Value)
				if c.unknown = !ok; !ok {
					return nil
				}
				off, n := 0, s.n
				if ranged {
					if off, n = c.int(i+1), c.int(i+2); !absolute && (off < 0 || n < 0 || off > s.n-n) {
						return c.throwf(exBounds, "Range [%d, %d + %d) out of bounds for length %d", off, off, n, s.n)
					}
				}
				if absolute {
					if at < 0 || n < 0 || at > b.limit-n {
						return c.throwf(exBounds, "Range [%d, %d + %d) out of bounds for length %d", at, at, n, b.limit)
					}
					if off < 0 || off > s.n-n {
						return c.throwf(exBounds, "Range [%d, %d + %d) out of bounds for length %d", off, off, n, s.n)
					}
				} else if n > b.limit-b.pos {
					if put {
						return c.throwf(exOverflow, "")
					}
					return c.throwf(exUnderflow, "")
				}
				vs := make([]any, n) // the array may be the one of the buffer
				for k := range vs {
					if put {
						vs[k] = s.get(off + k)
					} else {
						vs[k] = b.get(c.vm, at+k)
					}
				}
				for k, v := range vs {
					if put {
						b.set(c.vm, at+k, v)
					} else {
						s.set(off+k, v)
					}
				}
				if !absolute {
					b.pos += n
				}
				return c.recv
			}
		}
		define("NIO", map[string]javaFunc{
			"slice()" + T: func(c *call) any { b := self(c); return c.vm.nioObject(derive(c, b.pos, b.limit-b.pos, false)) },
			"slice(II)" + T: func(c *call) any {
				b, i, n := self(c), c.int(0), c.int(1)
				if i < 0 || n < 0 || i > b.limit-n {
					return c.throwf(exBounds, "Range [%d, %d + %d) out of bounds for length %d", i, i, n, b.limit)
				}
				return c.vm.nioObject(derive(c, i, n, false))
			},
			"duplicate()" + T: func(c *call) any { return c.vm.nioObject(derive(c, 0, 0, true)) },
			"asReadOnlyBuffer()" + T: func(c *call) any {
				b := derive(c, 0, 0, true)
				b.readOnly = true
				return c.vm.nioObject(b)
			},
			"get()" + p: func(c *call) any {
				b := self(c)
				if b.pos >= b.limit {
					return c.throwf(exUnderflow, "")
				}
				b.pos++
				return b.get(c.vm, b.pos-1)
			},
			"get(I)" + p: func(c *call) any {
				if index(c, c.int(0), 1) {
					return self(c).get(c.vm, c.int(0))
				}
				return nil
			},
			"put(" + p + ")" + T: func(c *call) any {
				if !writable(c) {
					return nil
				}
				b := self(c)
				if b.pos >= b.limit {
					return c.throwf(exOverflow, "")
				}
				b.set(c.vm, b.pos, value(c, 0))
				b.pos++
				return c.recv
			},
			"put(I" + p + ")" + T: func(c *call) any {
				if writable(c) && index(c, c.int(0), 1) {
					self(c).set(c.vm, c.int(0), value(c, 1))
					return c.recv
				}
				return nil
			},
			"get(" + A + ")" + T: bulk(false, false, false), "get(" + A + "II)" + T: bulk(false, true, false),
			"get(I" + A + ")" + T: bulk(true, false, false), "get(I" + A + "II)" + T: bulk(true, true, false),
			"put(" + A + ")" + T: bulk(false, false, true), "put(" + A + "II)" + T: bulk(false, true, true),
			"put(I" + A + ")" + T: bulk(true, false, true), "put(I" + A + "II)" + T: bulk(true, true, true),
			"put(" + T + ")" + T: func(c *call) any {
				if !writable(c) {
					return nil
				}
				if c.obj(0) == c.recv {
					return c.throwf(exIllegal, "The source buffer is this buffer")
				}
				b, d := self(c), c.nio(0)
				if c.threw() {
					return nil
				}
				n := d.limit - d.pos
				if n > b.limit-b.pos {
					return c.throwf(exOverflow, "")
				}
				vs := make([]any, n)
				for i := range vs {
					vs[i] = d.get(c.vm, d.pos+i)
				}
				for i, v := range vs {
					b.set(c.vm, b.pos+i, v)
				}
				b.pos, d.pos = b.pos+n, d.limit
				return c.recv
			},
			"put(I" + T + "II)" + T: func(c *call) any {
				b, i, off, n := self(c), c.int(0), c.int(2), c.int(3)
				if !writable(c) {
					return nil
				}
				if i < 0 || n < 0 || i > b.limit-n {
					return c.throwf(exBounds, "Range [%d, %d + %d) out of bounds for length %d", i, i, n, b.limit)
				}
				d := c.nio(1)
				if c.threw() {
					return nil
				}
				if off < 0 || off > d.limit-n {
					return c.throwf(exBounds, "Range [%d, %d + %d) out of bounds for length %d", off, off, n, d.limit)
				}
				vs := make([]any, n)
				for k := range vs {
					vs[k] = d.get(c.vm, off+k)
				}
				for k, v := range vs {
					b.set(c.vm, i+k, v)
				}
				return c.recv
			},
			"compact()" + T: func(c *call) any {
				if !writable(c) {
					return nil
				}
				b := self(c)
				n := b.limit - b.pos
				for i := range n {
					b.set(c.vm, i, b.get(c.vm, b.pos+i))
				}
				b.pos, b.limit, b.mark = n, b.cap, -1
				return c.recv
			},
			"array()" + A: func(c *call) any {
				b := self(c)
				switch {
				case b.array == nil || b.view:
					return c.throwf(exUnsupported, "")
				case b.readOnly:
					return c.throwf(exReadOnly, "")
				}
				return b.array
			},
			"compareTo(" + T + ")I": func(c *call) any {
				b, d := self(c), c.nio(0)
				if c.threw() {
					return nil
				}
				i := b.mismatch(c.vm, d)
				if n := min(b.limit-b.pos, d.limit-d.pos); i < 0 || i >= n {
					return int32((b.limit - b.pos) - (d.limit - d.pos))
				}
				r, _ := compareBoxes(b.get(c.vm, b.pos+i), d.get(c.vm, d.pos+i))
				return r
			},
			"mismatch(" + T + ")I": func(c *call) any {
				d := c.nio(0)
				if c.threw() {
					return nil
				}
				return int32(self(c).mismatch(c.vm, d))
			},
		})

		// ---- a number of several bytes in a ByteBuffer, and views of it
		if p == "B" {
			continue
		}
		define("NIO", map[string]javaFunc{
			"get" + name + "()" + p: func(c *call) any {
				b := self(c)
				if b.limit-b.pos < size {
					return c.throwf(exUnderflow, "")
				}
				b.pos += size
				return decodeElem(p, b.order(), b.raw(c.vm, b.pos-size, size))
			},
			"get" + name + "(I)" + p: func(c *call) any {
				if index(c, c.int(0), size) {
					return decodeElem(p, self(c).order(), self(c).raw(c.vm, c.int(0), size))
				}
				return nil
			},
			"put" + name + "(" + p + ")" + BB: func(c *call) any {
				if !writable(c) {
					return nil
				}
				b := self(c)
				if b.limit-b.pos < size {
					return c.throwf(exOverflow, "")
				}
				b.setRaw(c.vm, b.pos, encodeElem(b.order(), value(c, 0)))
				b.pos += size
				return c.recv
			},
			"put" + name + "(I" + p + ")" + BB: func(c *call) any {
				if writable(c) && index(c, c.int(0), size) {
					self(c).setRaw(c.vm, c.int(0), encodeElem(self(c).order(), value(c, 1)))
					return c.recv
				}
				return nil
			},
			"as" + name + "Buffer()" + T: func(c *call) any {
				b := self(c)
				n := (b.limit - b.pos) / size
				return c.vm.object(cls, &nioBuffer{elem: p, array: b.array, view: true, addr: b.addr, off: b.off + b.pos, limit: n, cap: n, mark: -1, little: b.little, readOnly: b.readOnly})
			},
		})
	}

	define("NIO", map[string]javaFunc{
		"order(" + OR + ")" + BB: func(c *call) any {
			o := c.obj(0) // null is little too
			self(c).little = o != c.vm.byteOrder(false)
			return c.recv
		},
		"alignmentOffset(II)I": func(c *call) any {
			b, i, unit := self(c), c.int(0), c.int(1)
			switch {
			case i < 0:
				return c.throwf(exIllegal, "Index less than zero: %d", i)
			case unit < 1 || unit&(unit-1) != 0:
				return c.throwf(exIllegal, "Unit size not a power of two: %d", unit)
			case unit > 8 && !b.direct():
				return c.throwf(exUnsupported, "Unit size unsupported for non-direct buffer: %d", unit)
			}
			base := b.addr
			if !b.direct() {
				base = 16 // where the elements of an array begin
			}
			return int32((base + uint64(b.off+i)) & uint64(unit-1))
		},
	})
	statics["java/nio/ByteBuffer->allocateDirect(I)"+BB] = func(c *call) any {
		n := c.int(0)
		if n < 0 {
			return c.throwf(exIllegal, "capacity < 0: (%d < 0)", n)
		}
		if c.unknown = c.vm.host.Memory == nil; c.unknown {
			return nil
		}
		addr := c.vm.host.Memory.AllocMemory(max(n, 1))
		if c.unknown = addr == 0; c.unknown {
			return nil
		}
		return c.vm.nioObject(&nioBuffer{elem: "B", addr: addr, limit: n, cap: n, mark: -1})
	}

	// ---- CharBuffer
	seq := func(c *call, from, to int) any {
		s := c.str(0)
		if c.threw() {
			return nil
		}
		u := units(s)
		if to < 0 && c.args.Len() < 2 {
			to = len(u)
		}
		if from < 0 || from > len(u) || to < from || to > len(u) {
			return c.throwf(exBounds, "")
		}
		return c.vm.object("java/nio/CharBuffer", &nioBuffer{elem: "C", text: append(make([]uint16, 0, len(u)+1), u...), pos: from, limit: to, cap: len(u), mark: -1})
	}
	defineStatic("java/nio/CharBuffer", map[string]javaFunc{
		"wrap(" + CS + ")" + CB:   func(c *call) any { return seq(c, 0, -1) },
		"wrap(" + CS + "II)" + CB: func(c *call) any { return seq(c, c.int(1), c.int(2)) },
	})
	putText := func(c *call, s string, from, to int) any {
		u := units(s)
		if to < 0 && c.args.Len() < 2 {
			to = len(u)
		}
		if from < 0 || to < from || to > len(u) {
			return c.throwf(exBounds, "Range [%d, %d) out of bounds for length %d", from, to, len(u))
		}
		if !writable(c) {
			return nil
		}
		b := self(c)
		if to-from > b.limit-b.pos {
			return c.throwf(exOverflow, "")
		}
		for i, x := range u[from:to] {
			b.set(c.vm, b.pos+i, x)
		}
		b.pos += to - from
		return c.recv
	}
	define("NIO", map[string]javaFunc{
		"put(" + S + ")" + CB:       func(c *call) any { return putText(c, c.str(0), 0, -1) },
		"put(" + S + "II)" + CB:     func(c *call) any { return putText(c, c.str(0), c.int(1), c.int(2)) },
		"append(" + CS + ")" + CB:   func(c *call) any { return putText(c, c.vm.text(c.obj(0)), 0, -1) },
		"append(" + CS + "II)" + CB: func(c *call) any { return putText(c, c.vm.text(c.obj(0)), c.int(1), c.int(2)) },
		"append(C)" + CB:            func(c *call) any { return methods["NIO.put(C)"+CB](c) },
		"length()I":                 func(c *call) any { return int32(self(c).limit - self(c).pos) },
		"isEmpty()Z":                func(c *call) any { return self(c).limit == self(c).pos },
		"charAt(I)C": func(c *call) any {
			b, i := self(c), c.int(0)
			if i < 0 || i >= b.limit-b.pos {
				return c.throwf(exBounds, "")
			}
			return b.get(c.vm, b.pos+i)
		},
		"subSequence(II)" + CB: func(c *call) any {
			b, from, to := *self(c), c.int(0), c.int(1)
			if from < 0 || from > to || to > b.limit-b.pos {
				return c.throwf(exBounds, "Range [%d, %d) out of bounds for length %d", from, to, b.limit-b.pos)
			}
			b.pos, b.limit, b.mark = b.pos+from, b.pos+to, -1
			return c.vm.nioObject(&b)
		},
		"read(" + CB + ")I": func(c *call) any {
			b, d := self(c), c.nio(0)
			if c.threw() {
				return nil
			}
			n := min(b.limit-b.pos, d.limit-d.pos)
			if n == 0 {
				if b.pos == b.limit {
					return int32(-1)
				}
				return int32(0)
			}
			if d.readOnly || d.text != nil {
				return c.throwf(exReadOnly, "")
			}
			if d == b {
				return c.throwf(exIllegal, "The source buffer is this buffer")
			}
			for i := range n {
				d.set(c.vm, d.pos+i, b.get(c.vm, b.pos+i))
			}
			b.pos, d.pos = b.pos+n, d.pos+n
			return int32(n)
		},
	})
}

func cutSuffix(s, suffix string) (string, bool) {
	if n := len(s) - len(suffix); n >= 0 && s[n:] == suffix {
		return s[:n], true
	}
	return s, false
}

// equalStores is equals without a VM at hand, for buffers in a collection.
func equalStores(a, b *nioBuffer) bool {
	return a == b || !a.direct() && !b.direct() && a.mismatch(nil, b) < 0
}
