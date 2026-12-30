package dvm

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"slices"
	"strings"
	"time"
)

// java.util.zip.

// checksum is a payload that is a java.util.zip.Checksum.
type checksum interface{ update(b []byte) }

func (s *Checksum) update(b []byte) { s.v = crc32.Update(s.v, crc32.IEEETable, b) }

// adler is the payload of an Adler32.
type adler struct{ v uint32 }

func (*adler) javaKind() string       { return "Adler32" }
func (s *adler) cloneWith(cloner) any { c := *s; return &c }
func (s *adler) update(b []byte)      { s.v = adlerOf(s.v, b) }

// zStream is the payload of a Deflater or an Inflater.
type zStream struct {
	out *deflater
	in  *inflater

	level, strategy int
	finish          bool
	ended           bool
	from            *nioBuffer // the input came from there
	start, before   int        // where it began in that, and how much there had been before
}

func (z *zStream) javaKind() string {
	if z.out != nil {
		return "Deflater"
	}
	return "Inflater"
}

func (z *zStream) cloneWith(cloner) any {
	c := *z
	if z.out != nil {
		c.out = z.out.clone()
	} else {
		c.in = z.in.clone()
	}
	return &c
}

func (z *zStream) consumed() int {
	if z.out != nil {
		return int(z.out.totalIn)
	}
	return z.in.used()
}

// advance moves the buffer that the input is in by what was taken of it.
func (z *zStream) advance() {
	if z.from != nil {
		z.from.pos = min(z.start+z.consumed()-z.before, z.from.limit)
	}
}

func (z *inflater) used() int { return z.seen } // of the input, in bytes

// gunzip takes a file of gzip apart. What is wrong is found once the rest was read.
func gunzip(b []byte) ([]byte, *failure) {
	const class = "java/util/zip/ZipException"
	var out []byte
	short := func(header bool) *failure { f := fail(exEOF, ""); f.header = header; return f }
	bad := func(header bool, why string) *failure { f := fail(class, "%s", why); f.header = header; return f }
	for first := true; ; first = false {
		if !first && (len(b) < 10 || b[0] != 0x1f || b[1] != 0x8b) {
			return out, nil // what follows is no other member
		}
		switch {
		case len(b) < 2:
			return out, short(first)
		case b[0] != 0x1f || b[1] != 0x8b:
			return out, bad(first, "Not in GZIP format")
		case len(b) < 3:
			return out, short(first)
		case b[2] != 8:
			return out, bad(first, "Unsupported compression method")
		case len(b) < 10:
			return out, short(first)
		}
		flags, at := b[3], 10
		if flags&4 != 0 {
			if at+2 > len(b) {
				return out, short(first)
			}
			at += 2 + int(binary.LittleEndian.Uint16(b[at:]))
		}
		for _, f := range []byte{8, 16} {
			if flags&f != 0 {
				if at > len(b) {
					return out, short(first)
				}
				i := bytes.IndexByte(b[at:], 0)
				if i < 0 {
					return out, short(first)
				}
				at += i + 1
			}
		}
		if flags&2 != 0 {
			if at+2 > len(b) {
				return out, short(first)
			}
			if uint16(crc32.ChecksumIEEE(b[:at])) != binary.LittleEndian.Uint16(b[at:]) {
				return out, bad(first, "Corrupt GZIP header")
			}
			at += 2
		}
		if at > len(b) {
			return out, short(first)
		}
		z := newInflater(true)
		z.in = b[at:]
		from, buf := len(out), make([]byte, 8192)
		for {
			n, err := z.read(buf)
			out = append(out, buf[:n]...)
			if err != nil {
				return out, bad(false, err.Error())
			}
			if n == 0 {
				break
			}
		}
		if !z.finished {
			return out, fail(exEOF, "Unexpected end of ZLIB input stream")
		}
		b = b[at+(z.pos+7)/8:]
		if len(b) < 8 {
			return out, short(false)
		}
		if binary.LittleEndian.Uint32(b) != crc32.ChecksumIEEE(out[from:]) || binary.LittleEndian.Uint32(b[4:]) != uint32(len(out)-from) {
			return out, bad(false, "Corrupt GZIP trailer")
		}
		if b = b[8:]; len(b) == 0 {
			return out, nil
		}
	}
}

// zipEntry is the payload of a java.util.zip.ZipEntry.
type zipEntry struct {
	name              string
	dos               int64 // time, with the milliseconds that a DOS time has not in the upper half
	modified          int64 // milliseconds, if it is not a DOS time; else -1
	crc, size, packed int64
	method, flag      int
	extra             []byte
	comment           *string
	offset            int64
}

func (*zipEntry) javaKind() string       { return "ZipEntry" }
func (e *zipEntry) cloneWith(cloner) any { c := *e; c.extra = bytes.Clone(e.extra); return &c }
func (e *zipEntry) javaText(*VM) string  { return e.name }
func (e *zipEntry) javaHash(*VM) int32   { return HashString(e.name) }
func (e *zipEntry) javaEqual(o any) bool { return any(e) == o }

func newEntry(name string) *zipEntry {
	return &zipEntry{name: name, dos: -1, modified: -1, crc: -1, size: -1, packed: -1, method: -1}
}

const dosBefore1980 = 1<<21 | 1<<16

func (e *zipEntry) setTime(vm *VM, ms int64) {
	t := time.UnixMilli(ms).In(vm.zone())
	if t.Year() < 1980 {
		e.dos = dosBefore1980
	} else {
		d := int64(uint32((t.Year()-1980)<<25 | int(t.Month())<<21 | t.Day()<<16 | t.Hour()<<11 | t.Minute()<<5 | t.Second()>>1))
		rest := ms % 2000
		if rest < 0 {
			rest += 2000
		}
		e.dos = d + rest<<32
	}
	e.modified = -1
	if e.dos == dosBefore1980 || ms > 128*365*24*60*60*1000 {
		e.modified = ms
	}
}

func (e *zipEntry) time(vm *VM) int64 {
	if e.modified != -1 {
		return e.modified
	}
	if e.dos == -1 {
		return -1
	}
	d := int(uint32(e.dos))
	t := time.Date(d>>25&0x7f+1980, time.Month(d>>21&15), d>>16&31, d>>11&31, d>>5&63, d<<1&62, 0, vm.zone())
	return t.UnixMilli() + e.dos>>32
}

// ownExtra is the extra field without what the writer adds itself.
func ownExtra(x []byte) []byte {
	var out []byte
	for len(x) >= 4 {
		tag, n := binary.LittleEndian.Uint16(x), int(binary.LittleEndian.Uint16(x[2:]))
		if 4+n > len(x) {
			break
		}
		if tag != 0x5455 && tag != 1 {
			out = append(out, x[:4+n]...)
		}
		x = x[4+n:]
	}
	return append(out, x...)
}

// zipWriter is what a ZipOutputStream keeps.
type zipWriter struct {
	entries  []*zipEntry
	current  *zipEntry
	written  int64
	start    int64 // of the data of the current one
	level    int
	method   int
	comment  []byte
	z        *deflater
	crc      Checksum
	finished bool
}

func (w *zipWriter) clone() *zipWriter {
	c := *w
	c.entries, c.z = slices.Clone(w.entries), w.z.clone()
	return &c
}

func (w *zipWriter) put(c *call, f *filterOut, b []byte) {
	w.written += int64(len(b))
	c.pushTo(f.of, b)
}

const exZip = "java/util/zip/ZipException"

func (w *zipWriter) open(c *call, f *filterOut) bool {
	if f.closed {
		c.throwf(exIO, "Stream closed")
	}
	return !f.closed
}

func (w *zipWriter) next(c *call, f *filterOut, e *zipEntry) {
	if !w.open(c, f) {
		return
	}
	if w.current != nil {
		if w.closeEntry(c, f); c.threw() {
			return
		}
	}
	if e.dos == -1 {
		e.setTime(c.vm, c.vm.now().UnixMilli())
	}
	if e.method == -1 {
		e.method = w.method
	}
	e.flag = 0
	if e.method == 8 {
		if e.size == -1 || e.packed == -1 || e.crc == -1 {
			e.flag = 8
		}
	} else {
		switch {
		case e.size == -1:
			e.size = e.packed
		case e.packed == -1:
			e.packed = e.size
		case e.size != e.packed:
			c.throwf(exZip, "STORED entry where compressed != uncompressed size")
			return
		}
		if e.size == -1 || e.crc == -1 {
			c.throwf(exZip, "STORED entry missing size, compressed size, or crc-32")
			return
		}
	}
	for _, x := range w.entries {
		if x.name == e.name {
			c.throwf(exZip, "duplicate entry: %s", e.name)
			return
		}
	}
	e.flag |= 0x800
	e.offset = w.written
	w.current = e
	w.entries = append(w.entries, e)
	le := binary.LittleEndian
	b := le.AppendUint32(nil, 0x04034b50)
	b = le.AppendUint16(b, e.version())
	b = le.AppendUint16(b, uint16(e.flag))
	b = le.AppendUint16(b, uint16(e.method))
	b = le.AppendUint32(b, uint32(e.dos))
	if e.flag&8 != 0 {
		b = append(b, make([]byte, 12)...)
	} else {
		b = le.AppendUint32(le.AppendUint32(le.AppendUint32(b, uint32(e.crc)), uint32(e.packed)), uint32(e.size))
	}
	name, _ := encodeCharset("UTF-8", e.name)
	extra := ownExtra(e.extra)
	var stamp []byte
	if e.modified != -1 {
		stamp = le.AppendUint32([]byte{0x55, 0x54, 5, 0, 1}, uint32(floorDiv(e.modified, 1000)))
	}
	b = le.AppendUint16(b, uint16(len(name)))
	b = le.AppendUint16(b, uint16(len(extra)+len(stamp)))
	w.put(c, f, slices.Concat(b, name, stamp, extra))
	w.start = w.written
}

func (e *zipEntry) version() uint16 {
	if e.method == 8 {
		return 20
	}
	return 10
}

func (w *zipWriter) push(c *call, f *filterOut, b []byte) {
	switch {
	case !w.open(c, f) || len(b) == 0:
	case w.current == nil:
		c.throwf(exZip, "no current ZIP entry")
	case w.current.method == 8:
		w.z.in = append(w.z.in, b...)
		w.z.run(flushNone)
		w.crc.update(b)
	default:
		if w.written+int64(len(b))-w.start > w.current.size {
			w.written += int64(len(b))
			c.throwf(exZip, "attempt to write past end of STORED entry")
			return
		}
		w.put(c, f, b)
		w.crc.update(b)
	}
}

func (w *zipWriter) closeEntry(c *call, f *filterOut) {
	e := w.current
	if !w.open(c, f) || e == nil {
		return
	}
	sum := int64(w.crc.v)
	if e.method == 8 {
		w.z.run(flushFinish)
		b := make([]byte, len(w.z.out))
		w.z.read(b)
		size, packed := w.z.totalIn, int64(len(b))
		w.put(c, f, b)
		if e.flag&8 == 0 {
			switch {
			case e.size != size:
				c.throwf(exZip, "invalid entry size (expected %d but got %d bytes)", e.size, size)
			case e.packed != packed:
				c.throwf(exZip, "invalid entry compressed size (expected %d but got %d bytes)", e.packed, packed)
			case e.crc != sum:
				c.throwf(exZip, "invalid entry CRC-32 (expected 0x%x but got 0x%x)", e.crc, sum)
			}
			if c.threw() {
				return
			}
		} else {
			e.size, e.packed, e.crc = size, packed, sum
			le := binary.LittleEndian
			w.put(c, f, le.AppendUint32(le.AppendUint32(le.AppendUint32(le.AppendUint32(nil, 0x08074b50), uint32(sum)), uint32(packed)), uint32(size)))
		}
		w.z.reset()
	} else {
		if e.size != w.written-w.start {
			c.throwf(exZip, "invalid entry size (expected %d but got %d bytes)", e.size, w.written-w.start)
			return
		}
		if e.crc != sum {
			c.throwf(exZip, "invalid entry crc-32 (expected 0x%x but got 0x%x)", e.crc, sum)
			return
		}
	}
	w.crc.v, w.current = 0, nil
}

func (w *zipWriter) finish(c *call, f *filterOut) {
	if w.finished || !w.open(c, f) {
		return
	}
	if w.closeEntry(c, f); c.threw() {
		return
	}
	from := w.written
	le := binary.LittleEndian
	for _, e := range w.entries {
		name, _ := encodeCharset("UTF-8", e.name)
		var comment []byte
		if e.comment != nil {
			comment, _ = encodeCharset("UTF-8", *e.comment)
			comment = comment[:min(len(comment), 0xffff)]
		}
		var stamp []byte
		if e.modified != -1 {
			stamp = le.AppendUint32([]byte{0x55, 0x54, 5, 0, 1}, uint32(floorDiv(e.modified, 1000)))
		}
		extra := ownExtra(e.extra)
		b := le.AppendUint32(nil, 0x02014b50)
		for _, v := range []uint16{e.version(), e.version(), uint16(e.flag), uint16(e.method)} {
			b = le.AppendUint16(b, v)
		}
		for _, v := range []uint32{uint32(e.dos), uint32(e.crc), uint32(e.packed), uint32(e.size)} {
			b = le.AppendUint32(b, v)
		}
		for _, v := range []int{len(name), len(extra) + len(stamp), len(comment), 0, 0} {
			b = le.AppendUint16(b, uint16(v))
		}
		b = le.AppendUint32(le.AppendUint32(b, 0), uint32(e.offset))
		w.put(c, f, slices.Concat(b, name, stamp, extra, comment))
	}
	size := w.written - from
	b := le.AppendUint32(nil, 0x06054b50)
	for _, v := range []int{0, 0, len(w.entries), len(w.entries)} {
		b = le.AppendUint16(b, uint16(v))
	}
	b = le.AppendUint32(le.AppendUint32(b, uint32(size)), uint32(from))
	w.put(c, f, append(le.AppendUint16(b, uint16(len(w.comment))), w.comment...))
	w.finished = true
}

// zipReader is what a ZipInputStream keeps. It reads what it is around to the end at the
// beginning.
type zipReader struct {
	in       []byte
	at       int
	read     bool
	entry    *Object
	data     []byte // of the entry, what is left
	fail     *failure
	entryEnd bool
}

func (z *zipReader) cloneWith(c cloner) *zipReader {
	cp := *z
	cp.entry = c.object(z.entry)
	return &cp
}

func (z *zipReader) next(c *call, f *filterIn) any {
	if f.closed {
		return c.throwf(exIO, "Stream closed")
	}
	if !z.read {
		z.read = true
		z.in = c.pullAll(f.of)
		if c.threw() {
			return nil
		}
	}
	z.entry, z.data, z.fail, z.entryEnd = nil, nil, nil, true
	b := z.in[z.at:]
	le := binary.LittleEndian
	if len(b) < 30 || le.Uint32(b) != 0x04034b50 {
		return nil
	}
	n, x := int(le.Uint16(b[26:])), int(le.Uint16(b[28:]))
	if len(b) < 30+n+x {
		return c.throwf(exEOF, "")
	}
	name, _ := decodeCharset("UTF-8", b[30:30+n], true)
	e := newEntry(name)
	e.flag, e.method, e.dos = int(le.Uint16(b[6:])), int(le.Uint16(b[8:])), int64(le.Uint32(b[10:]))
	if e.flag&1 != 0 {
		return c.throwf(exZip, "encrypted ZIP entry not supported")
	}
	if e.flag&8 == 0 {
		e.crc, e.packed, e.size = int64(le.Uint32(b[14:])), int64(le.Uint32(b[18:])), int64(le.Uint32(b[22:]))
	} else if e.method != 8 {
		return c.throwf(exZip, "only DEFLATED entries can have EXT descriptor")
	}
	if x > 0 {
		e.setExtra(bytes.Clone(b[30+n : 30+n+x]))
	}
	body := b[30+n+x:]
	z.at += 30 + n + x
	switch e.method {
	case 0:
		k := int(min(e.size, int64(len(body))))
		z.data = body[:k]
		z.at += k
		if int64(k) < e.size {
			z.fail = fail(exZip, "unexpected EOF")
		} else if int64(crc32.ChecksumIEEE(z.data)) != e.crc {
			z.fail = fail(exZip, "invalid entry CRC (expected 0x%x but got 0x%x)", e.crc, crc32.ChecksumIEEE(z.data))
		}
	case 8:
		inf := newInflater(true)
		inf.in = body
		buf := make([]byte, 8192)
		for {
			k, err := inf.read(buf)
			z.data = append(z.data, buf[:k]...)
			if err != nil {
				z.fail = fail(exZip, "%s", err.Error())
			}
			if k == 0 {
				break
			}
		}
		used := (inf.pos + 7) / 8
		z.at += used
		if z.fail == nil && !inf.finished {
			z.fail = fail(exEOF, "Unexpected end of ZLIB input stream")
		}
		if z.fail == nil {
			want := [3]int64{e.crc, e.packed, e.size}
			if e.flag&8 != 0 {
				d := body[used:]
				if len(d) >= 4 && le.Uint32(d) == 0x08074b50 {
					d = d[4:]
					z.at += 4
				}
				if len(d) < 12 {
					z.fail = fail(exEOF, "")
				} else {
					want = [3]int64{int64(le.Uint32(d)), int64(le.Uint32(d[4:])), int64(le.Uint32(d[8:]))}
					z.at += 12
				}
			}
			sum := int64(crc32.ChecksumIEEE(z.data))
			switch {
			case z.fail != nil:
			case want[2] != int64(len(z.data)):
				z.fail = fail(exZip, "invalid entry size (expected %d but got %d bytes)", want[2], len(z.data))
			case want[1] != int64(used):
				z.fail = fail(exZip, "invalid entry compressed size (expected %d but got %d bytes)", want[1], used)
			case want[0] != sum:
				z.fail = fail(exZip, "invalid entry CRC (expected 0x%x but got 0x%x)", want[0], sum)
			default:
				if e.flag&8 != 0 { // which the entry has once it was read
					e.crc, e.packed, e.size = -1, -1, -1
				}
			}
		}
	default:
		return c.throwf(exZip, "unsupported compression method")
	}
	z.entryEnd = false
	z.entry = c.vm.object("java/util/zip/ZipEntry", e)
	return z.entry
}

func (z *zipReader) pull(c *call, _ *filterIn, p []byte) int {
	if z.entry == nil {
		return -1
	}
	if len(z.data) == 0 {
		if z.fail != nil {
			c.throwf(z.fail.class, "%s", z.fail.Error())
		}
		z.entryEnd = true
		return -1
	}
	n := copy(p, z.data)
	z.data = z.data[n:]
	return n
}

func (e *zipEntry) setExtra(x []byte) {
	e.extra = x
	for len(x) >= 4 {
		tag, n := binary.LittleEndian.Uint16(x), int(binary.LittleEndian.Uint16(x[2:]))
		if 4+n > len(x) {
			break
		}
		if d := x[4 : 4+n]; tag == 0x5455 && len(d) >= 5 && d[0]&1 != 0 {
			e.modified = int64(int32(binary.LittleEndian.Uint32(d[1:]))) * 1000
		}
		x = x[4+n:]
	}
}

func init() {
	const (
		S  = "Ljava/lang/String;"
		OS = "Ljava/io/OutputStream;"
		IN = "Ljava/io/InputStream;"
		ZE = "Ljava/util/zip/ZipEntry;"
		DE = "Ljava/util/zip/Deflater;"
		IF = "Ljava/util/zip/Inflater;"
		CS = "Ljava/nio/charset/Charset;"
	)
	// ---- checksums
	sum := func(c *call, b []byte) any {
		if !c.threw() {
			c.recv.Value.(checksum).update(b)
		}
		return nil
	}
	statics["java/util/zip/Adler32-><init>()V"] = func(*call) any { return &adler{1} }
	for _, kind := range []string{"CRC32", "Adler32"} {
		define(kind, map[string]javaFunc{
			"update([B)V": func(c *call) any { return sum(c, c.bytes(0)) },
			"update([BII)V": func(c *call) any {
				b, off, n := c.bytes(0), c.int(1), c.int(2)
				if c.threw() {
					return nil
				}
				if off < 0 || n < 0 || off > len(b)-n {
					return c.throwf("java/lang/ArrayIndexOutOfBoundsException", "")
				}
				return sum(c, b[off:off+n])
			},
			"update(I)V":                     func(c *call) any { return sum(c, []byte{byte(c.int(0))}) },
			"update(Ljava/nio/ByteBuffer;)V": func(c *call) any { return sum(c, c.takeBuffer(0)) },
		})
	}
	define("Adler32", map[string]javaFunc{
		"getValue()J": func(c *call) any { return int64(c.recv.Value.(*adler).v) },
		"reset()V":    func(c *call) any { c.recv.Value.(*adler).v = 1; return nil },
	})

	// ---- Deflater
	deflate := func(level int, raw bool) any { return &zStream{out: newDeflater(level, raw), level: level} }
	checkLevel := func(c *call, l int) bool {
		if l < 0 && l != -1 || l > 9 {
			c.throwf(exIllegal, "invalid compression level")
			return false
		}
		return true
	}
	defineStatic("java/util/zip/Deflater", map[string]javaFunc{
		"<init>()V": func(*call) any { return deflate(-1, false) },
		"<init>(I)V": func(c *call) any {
			if c.int(0) < -1 || c.int(0) > 9 {
				return c.throwf(exIllegal, "")
			}
			return deflate(c.int(0), false)
		},
		"<init>(IZ)V": func(c *call) any {
			if c.int(0) < -1 || c.int(0) > 9 {
				return c.throwf(exIllegal, "")
			}
			return deflate(c.int(0), c.args.GetBooleanArg(1))
		},
	})
	zs := func(c *call) *zStream {
		z := c.recv.Value.(*zStream)
		if z.ended {
			c.throwf("java/lang/NullPointerException", "%s has been closed", z.javaKind())
		}
		return z
	}
	feedBuffer := func(c *call) any {
		b := c.nio(0)
		if c.threw() {
			return nil
		}
		z := c.recv.Value.(*zStream)
		p := bytes.Clone(b.raw(c.vm, b.pos, b.limit-b.pos))
		z.from, z.start, z.before = b, b.pos, z.consumed()
		if z.out != nil {
			z.out.in = p
		} else {
			z.in.in = append(z.in.in[:min(len(z.in.in), z.in.used())], p...)
		}
		return nil
	}
	feed := func(c *call, b []byte) any {
		if c.threw() {
			return nil
		}
		z := c.recv.Value.(*zStream)
		z.from = nil
		if z.out != nil {
			z.out.in = bytes.Clone(b)
		} else {
			z.in.in = append(z.in.in[:min(len(z.in.in), z.in.used())], b...)
		}
		return nil
	}
	run := func(c *call, p []byte, flush int) any {
		z := zs(c)
		if c.threw() {
			return nil
		}
		z.out.params(z.level, z.strategy)
		if z.finish {
			flush = flushFinish
		}
		z.out.run(flush)
		z.advance()
		return int32(z.out.read(p))
	}
	flushes := func(c *call, i int) (int, bool) {
		f := c.int(i)
		if f != flushNone && f != flushSync && f != flushFull {
			c.throwf(exIllegal, "")
			return 0, false
		}
		return f, true
	}
	common := map[string]javaFunc{
		"setInput([B)V":                    func(c *call) any { return feed(c, c.bytes(0)) },
		"setInput([BII)V":                  func(c *call) any { return feed(c, c.zipSpan(0)) },
		"setInput(Ljava/nio/ByteBuffer;)V": feedBuffer,
		"end()V":                           func(c *call) any { c.recv.Value.(*zStream).ended = true; return nil },
	}
	total := func(name string, f func(z *zStream) int64) {
		common[name+"()I"] = func(c *call) any { return int32(f(zs(c))) }
		common[map[string]string{"getTotalIn": "getBytesRead", "getTotalOut": "getBytesWritten"}[name]+"()J"] = func(c *call) any { return f(zs(c)) }
	}
	total("getTotalIn", func(z *zStream) int64 {
		if z.out != nil {
			return z.out.totalIn
		}
		return int64(z.in.used())
	})
	total("getTotalOut", func(z *zStream) int64 {
		if z.out != nil {
			return z.out.totalOut
		}
		return int64(z.in.taken)
	})
	define("Deflater", common)
	define("Inflater", common)
	define("Deflater", map[string]javaFunc{
		"deflate([B)I":   func(c *call) any { return run(c, c.bytes(0), flushNone) },
		"deflate([BII)I": func(c *call) any { return run(c, c.zipSpan(0), flushNone) },
		"deflate([BIII)I": func(c *call) any {
			p := c.zipSpan(0)
			if c.threw() {
				return nil
			}
			if f, ok := flushes(c, 3); ok {
				return run(c, p, f)
			}
			return nil
		},
		"deflate(Ljava/nio/ByteBuffer;)I": func(c *call) any { return c.fillBuffer(0, func(p []byte) any { return run(c, p, flushNone) }) },
		"deflate(Ljava/nio/ByteBuffer;I)I": func(c *call) any {
			f, ok := flushes(c, 1)
			if !ok {
				return nil
			}
			return c.fillBuffer(0, func(p []byte) any { return run(c, p, f) })
		},
		"finish()V":     func(c *call) any { c.recv.Value.(*zStream).finish = true; return nil },
		"finished()Z":   func(c *call) any { return c.recv.Value.(*zStream).out.done() },
		"needsInput()Z": func(c *call) any { return len(c.recv.Value.(*zStream).out.in) == 0 },
		"getAdler()I": func(c *call) any {
			z := zs(c).out
			if z.hasDict && !z.started {
				return int32(z.dictAdler)
			}
			return int32(z.adler)
		},
		"reset()V": func(c *call) any {
			z := zs(c)
			if !c.threw() {
				z.out.reset()
				z.finish = false
			}
			return nil
		},
		"setLevel(I)V": func(c *call) any {
			if checkLevel(c, c.int(0)) {
				c.recv.Value.(*zStream).level = c.int(0)
			}
			return nil
		},
		"setStrategy(I)V": func(c *call) any {
			if c.int(0) < 0 || c.int(0) > 2 {
				return c.throwf(exIllegal, "")
			}
			c.recv.Value.(*zStream).strategy = c.int(0)
			return nil
		},
		"setDictionary([B)V":                    func(c *call) any { return dictionary(c, c.bytes(0)) },
		"setDictionary([BII)V":                  func(c *call) any { return dictionary(c, c.zipSpan(0)) },
		"setDictionary(Ljava/nio/ByteBuffer;)V": func(c *call) any { return dictionary(c, c.takeBuffer(0)) },
	})

	// ---- Inflater
	inflate := func(raw bool) any { return &zStream{in: newInflater(raw)} }
	defineStatic("java/util/zip/Inflater", map[string]javaFunc{
		"<init>()V":  func(*call) any { return inflate(false) },
		"<init>(Z)V": func(c *call) any { return inflate(c.args.GetBooleanArg(0)) },
	})
	expand := func(c *call, p []byte) any {
		z := zs(c)
		if c.threw() {
			return nil
		}
		n, err := z.in.read(p)
		z.advance()
		if err != nil {
			return c.throwf("java/util/zip/DataFormatException", "%s", err.Error())
		}
		return int32(n)
	}
	inf := func(c *call) *inflater { return c.recv.Value.(*zStream).in }
	define("Inflater", map[string]javaFunc{
		"inflate([B)I":                    func(c *call) any { return expand(c, c.bytes(0)) },
		"inflate([BII)I":                  func(c *call) any { return expand(c, c.zipSpan(0)) },
		"inflate(Ljava/nio/ByteBuffer;)I": func(c *call) any { return c.fillBuffer(0, func(p []byte) any { return expand(c, p) }) },
		"finished()Z":                     func(c *call) any { return inf(c).finished && inf(c).taken == len(inf(c).out) },
		"needsDictionary()Z":              func(c *call) any { return inf(c).state == infDictID && inf(c).needDict },
		"needsInput()Z":                   func(c *call) any { return c.recv.Value.(*zStream).ended || len(inf(c).in)-inf(c).used() <= 0 },
		"getRemaining()I": func(c *call) any {
			if c.recv.Value.(*zStream).ended {
				return int32(0)
			}
			return int32(max(len(inf(c).in)-inf(c).used(), 0))
		},
		"getAdler()I": func(c *call) any {
			if zs(c); c.threw() {
				return nil
			}
			if z := inf(c); z.state != infDictID && !z.raw {
				z.sum()
			}
			return int32(inf(c).adler)
		},
		"reset()V": func(c *call) any {
			z := zs(c)
			if !c.threw() {
				z.in = newInflater(z.in.raw)
			}
			return nil
		},
		"setDictionary([B)V":                    func(c *call) any { return dictionary(c, c.bytes(0)) },
		"setDictionary([BII)V":                  func(c *call) any { return dictionary(c, c.zipSpan(0)) },
		"setDictionary(Ljava/nio/ByteBuffer;)V": func(c *call) any { return dictionary(c, c.takeBuffer(0)) },
	})

	// ---- the streams
	withInflater := func(c *call) any {
		f := &filterIn{kind: "inflate", of: c.obj(0), with: c.obj(1), mark: -1}
		if c.null = c.obj(0) == nil || c.obj(1) == nil; c.null {
			return nil
		}
		if c.args.Len() > 2 && c.int(2) <= 0 {
			return c.throwf(exIllegal, "buffer size <= 0")
		}
		z, ok := f.with.Value.(*zStream)
		c.unknown = !ok || z.in == nil
		return f
	}
	defineStatic("java/util/zip/InflaterInputStream", map[string]javaFunc{"<init>(" + IN + IF + ")V": withInflater, "<init>(" + IN + IF + "I)V": withInflater})
	compressing := func(kind string, with, size, sync int) javaFunc {
		return func(c *call) any {
			f := &filterOut{kind: kind, of: c.obj(0)}
			if c.obj(0) == nil {
				c.null = true
				return nil
			}
			if with > 0 {
				if f.with = c.obj(with); f.with == nil {
					c.null = true
					return nil
				}
				z, ok := f.with.Value.(*zStream)
				if c.unknown = !ok || z.out == nil; c.unknown {
					return nil
				}
				z.out.params(z.level, z.strategy)
			} else {
				f.z = newDeflater(-1, kind == "gzip")
			}
			if size > 0 && c.int(size) <= 0 {
				return c.throwf(exIllegal, "buffer size <= 0")
			}
			f.sync = sync > 0 && c.args.GetBooleanArg(sync)
			if kind == "gzip" {
				c.pushTo(f.of, []byte{0x1f, 0x8b, 8, 0, 0, 0, 0, 0, 0, 0})
			}
			return f
		}
	}
	defineStatic("java/util/zip/DeflaterOutputStream", map[string]javaFunc{
		"<init>(" + OS + ")V": compressing("deflate", 0, 0, 0), "<init>(" + OS + "Z)V": compressing("deflate", 0, 0, 1),
		"<init>(" + OS + DE + ")V": compressing("deflate", 1, 0, 0), "<init>(" + OS + DE + "Z)V": compressing("deflate", 1, 0, 2),
		"<init>(" + OS + DE + "I)V": compressing("deflate", 1, 2, 0), "<init>(" + OS + DE + "IZ)V": compressing("deflate", 1, 2, 3),
	})
	defineStatic("java/util/zip/GZIPOutputStream", map[string]javaFunc{
		"<init>(" + OS + ")V": compressing("gzip", 0, 0, 0), "<init>(" + OS + "Z)V": compressing("gzip", 0, 0, 1),
		"<init>(" + OS + "I)V": compressing("gzip", 0, 1, 0), "<init>(" + OS + "IZ)V": compressing("gzip", 0, 1, 2),
	})
	zipOut := func(c *call) any {
		return &filterOut{kind: "zip", of: c.obj(0), zip: &zipWriter{method: 8, z: newDeflater(-1, true)}}
	}
	defineStatic("java/util/zip/ZipOutputStream", map[string]javaFunc{"<init>(" + OS + ")V": zipOut, "<init>(" + OS + CS + ")V": zipOut})
	zipIn := func(c *call) any {
		return &filterIn{kind: "zip", of: c.obj(0), mark: -1, zip: &zipReader{entryEnd: true}}
	}
	defineStatic("java/util/zip/ZipInputStream", map[string]javaFunc{"<init>(" + IN + ")V": zipIn, "<init>(" + IN + CS + ")V": zipIn})
	fo := func(c *call) *filterOut { return c.recv.Value.(*filterOut) }
	define("ZipOut", map[string]javaFunc{
		"putNextEntry(" + ZE + ")V": func(c *call) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			e, ok := o.Value.(*zipEntry)
			if c.unknown = !ok; ok {
				fo(c).zip.next(c, fo(c), e)
			}
			return nil
		},
		"closeEntry()V": func(c *call) any { fo(c).zip.closeEntry(c, fo(c)); return nil },
		"setComment(" + S + ")V": func(c *call) any {
			if c.obj(0) == nil {
				return nil
			}
			b, _ := encodeCharset("UTF-8", c.str(0))
			if len(b) > 0xffff {
				return c.throwf(exIllegal, "ZIP file comment too long.")
			}
			fo(c).zip.comment = b
			return nil
		},
		"setMethod(I)V": func(c *call) any {
			if m := c.int(0); m != 0 && m != 8 {
				return c.throwf(exIllegal, "invalid compression method")
			}
			fo(c).zip.method = c.int(0)
			return nil
		},
		"setLevel(I)V": func(c *call) any {
			if checkLevel(c, c.int(0)) {
				fo(c).zip.z.params(c.int(0), 0)
			}
			return nil
		},
	})
	fi := func(c *call) *filterIn { return c.recv.Value.(*filterIn) }
	define("ZipIn", map[string]javaFunc{
		"getNextEntry()" + ZE: func(c *call) any { return fi(c).zip.next(c, fi(c)) },
		"closeEntry()V": func(c *call) any {
			if fi(c).closed {
				return c.throwf(exIO, "Stream closed")
			}
			z := fi(c).zip
			if z.fail != nil && z.entry != nil {
				c.throwf(z.fail.class, "%s", z.fail.Error())
			}
			z.data, z.entryEnd = nil, true
			return nil
		},
	})

	// ---- ZipEntry
	entry := func(c *call) *zipEntry { return c.recv.Value.(*zipEntry) }
	defineStatic("java/util/zip/ZipEntry", map[string]javaFunc{
		"<init>(" + S + ")V": func(c *call) any {
			if c.obj(0) == nil {
				return c.throwf("java/lang/NullPointerException", "name")
			}
			if unitLen(c.str(0)) > 0xffff {
				return c.throwf(exIllegal, "entry name too long")
			}
			return newEntry(c.str(0))
		},
		"<init>(" + ZE + ")V": func(c *call) any {
			o := c.obj(0)
			if o == nil {
				return c.throwf("java/lang/NullPointerException", "entry")
			}
			e, ok := o.Value.(*zipEntry)
			if c.unknown = !ok; !ok {
				return nil
			}
			return e.cloneWith(nil)
		},
	})
	define("ZipEntry", map[string]javaFunc{
		"getName()" + S:             func(c *call) any { return c.vm.str(entry(c).name) },
		"isDirectory()Z":            func(c *call) any { return strings.HasSuffix(entry(c).name, "/") },
		"getSize()J":                func(c *call) any { return entry(c).size },
		"getCompressedSize()J":      func(c *call) any { return entry(c).packed },
		"getCrc()J":                 func(c *call) any { return entry(c).crc },
		"getMethod()I":              func(c *call) any { return int32(entry(c).method) },
		"getTime()J":                func(c *call) any { return entry(c).time(c.vm) },
		"setTime(J)V":               func(c *call) any { entry(c).setTime(c.vm, c.long(0)); return nil },
		"setCompressedSize(J)V":     func(c *call) any { entry(c).packed = c.long(0); return nil },
		"clone()Ljava/lang/Object;": func(c *call) any { return c.vm.object("java/util/zip/ZipEntry", entry(c).cloneWith(nil)) },
		"setSize(J)V": func(c *call) any {
			if c.long(0) < 0 {
				return c.throwf(exIllegal, "invalid entry size")
			}
			entry(c).size = c.long(0)
			return nil
		},
		"setCrc(J)V": func(c *call) any {
			if c.long(0) < 0 || c.long(0) > 0xffffffff {
				return c.throwf(exIllegal, "invalid entry crc-32")
			}
			entry(c).crc = c.long(0)
			return nil
		},
		"setMethod(I)V": func(c *call) any {
			if m := c.int(0); m != 0 && m != 8 {
				return c.throwf(exIllegal, "invalid compression method")
			}
			entry(c).method = c.int(0)
			return nil
		},
		"getExtra()[B": func(c *call) any {
			if entry(c).extra == nil {
				return nil
			}
			return c.vm.byteArray(entry(c).extra)
		},
		"setExtra([B)V": func(c *call) any {
			if c.obj(0) == nil {
				entry(c).extra = nil
				return nil
			}
			if len(c.bytes(0)) > 0xffff {
				return c.throwf(exIllegal, "invalid extra field length")
			}
			entry(c).setExtra(c.bytes(0))
			return nil
		},
		"getComment()" + S: func(c *call) any {
			if entry(c).comment == nil {
				return nil
			}
			return c.vm.str(*entry(c).comment)
		},
		"setComment(" + S + ")V": func(c *call) any {
			entry(c).comment = nil
			if c.obj(0) != nil {
				s := c.str(0)
				entry(c).comment = &s
			}
			return nil
		},
	})
}

func dictionary(c *call, b []byte) any {
	if c.threw() {
		return nil
	}
	z := c.recv.Value.(*zStream)
	if z.ended {
		return c.throwf("java/lang/NullPointerException", "%s has been closed", z.javaKind())
	}
	if z.out != nil {
		if z.out.started && !z.out.raw || z.out.lookahead > 0 {
			return c.throwf(exIllegal, "")
		}
		z.out.dictionary(b)
		return nil
	}
	if !z.in.raw && (z.in.state != infDictID || !z.in.needDict || adlerOf(1, b) != z.in.dictID) {
		return c.throwf(exIllegal, "")
	}
	z.in.dict = bytes.Clone(b[max(len(b)-zWindow, 0):])
	if !z.in.raw {
		z.in.needDict, z.in.adler, z.in.state = false, 1, infBlock
	}
	return nil
}

// zipSpan is a byte[] with an offset and a length as this package checks them.
func (c *call) zipSpan(i int) []byte {
	b, off, n := c.bytes(i), c.int(i+1), c.int(i+2)
	if c.null || c.unknown {
		return nil
	}
	if off < 0 || n < 0 || off > len(b)-n {
		c.throwf("java/lang/ArrayIndexOutOfBoundsException", "")
		return nil
	}
	return b[off : off+n]
}
