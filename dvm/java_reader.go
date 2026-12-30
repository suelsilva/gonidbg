package dvm

import (
	"slices"
	"strings"
)

// The streams of characters of java.io.

// textReader is the payload of a java.io.Reader. One that is around a stream, or another
// reader, takes all of that at the first read.
type textReader struct {
	kind   string // "string", "chars", "stream", "buffered", "null"
	u      []uint16
	pos    int
	mark   int // -1 for none, -2 for one that is no longer good
	limit  int
	of     *Object
	cs     string
	closed bool
	skipLF bool
}

func (*textReader) javaKind() string         { return "Reader" }
func (r *textReader) cloneWith(c cloner) any { cp := *r; cp.of = c.object(r.of); return &cp }

// load makes sure that there is what to read. It throws if the reader is closed.
func (r *textReader) load(c *call) bool {
	if r.closed {
		c.throwf(exIO, "Stream closed")
		return false
	}
	if r.of == nil || r.pos < len(r.u) {
		return true
	}
	if in, ok := r.of.Value.(*textReader); ok {
		if !in.load(c) {
			return false
		}
		r.u, in.pos = append(r.u, in.u[in.pos:]...), len(in.u)
		return true
	}
	b := c.pullAll(r.of)
	if c.threw() {
		return false
	}
	s, ok := decodeCharset(r.cs, b, true)
	c.unknown = c.unknown || !ok
	r.u = append(r.u, units(s)...)
	return ok
}

// atEnd is what a BufferedReader does to its mark when it looks for more.
func (r *textReader) atEnd() {
	if r.kind == "buffered" && r.mark >= 0 && r.pos-r.mark >= r.limit {
		r.mark = -2
	}
}

func (r *textReader) ready(c *call) bool {
	if r.pos < len(r.u) || r.kind == "string" {
		return true
	}
	if in, ok := r.of.streamOf(); ok {
		return in.left(c) > 0
	}
	if r.of != nil && r.kind == "buffered" {
		in, ok := r.of.Value.(*textReader)
		return ok && in.ready(c)
	}
	return false
}

// streamOf is the stream of bytes that an object is.
func (o *Object) streamOf() (input, bool) {
	if o == nil {
		return nil, false
	}
	in, ok := o.Value.(input)
	return in, ok
}

// textWriter is the payload of a java.io.Writer.
type textWriter struct {
	kind   string // "string", "chars", "stream", "buffered", "null"
	u      []uint16
	size   int
	buf    *Object // the StringBuffer of a StringWriter
	of     *Object
	cs     string
	closed bool
}

func (*textWriter) javaKind() string { return "Writer" }
func (w *textWriter) cloneWith(c cloner) any {
	cp := *w
	cp.u, cp.of, cp.buf = slices.Clone(w.u), c.object(w.of), c.object(w.buf)
	return &cp
}

func (w *textWriter) put(c *call, u []uint16) {
	switch w.kind {
	case "null":
		if w.closed {
			c.throwf(exIO, "Stream closed")
		}
	case "string":
		w.buf.Value.(*Text).add(JavaString(u))
	case "chars":
		w.u = append(w.u, u...)
	default:
		if w.closed {
			c.throwf(exIO, "Stream closed")
			return
		}
		if w.kind == "buffered" && len(w.u)+len(u) >= w.size || w.kind == "stream" && len(w.u)+len(u) > 8192 {
			w.drain(c)
		}
		if w.u = append(w.u, u...); len(w.u) >= max(w.size, 8192) {
			w.drain(c)
		}
	}
}

func (w *textWriter) drain(c *call) {
	if len(w.u) == 0 || w.of == nil {
		return
	}
	u := w.u
	w.u = nil
	if out, ok := w.of.Value.(*textWriter); ok {
		out.put(c, u)
		return
	}
	if len(u) > 0 && isHighSurrogate(u[len(u)-1]) && !w.closed { // the other half may come
		w.u, u = u[len(u)-1:], u[:len(u)-1]
	}
	b, ok := encodeCharset(w.cs, JavaString(u))
	if c.unknown = c.unknown || !ok; ok {
		c.pushTo(w.of, b)
	}
}

func (w *textWriter) flush(c *call) {
	if w.of == nil {
		return
	}
	if w.closed {
		c.throwf(exIO, "Stream closed")
		return
	}
	w.drain(c)
	switch out := w.of.Value.(type) {
	case *textWriter:
		out.flush(c)
	case output:
		out.flush(c)
	}
}

func (w *textWriter) close(c *call) {
	if w.closed || w.kind == "string" || w.kind == "chars" {
		return
	}
	if w.of != nil {
		w.closed = true
		w.drain(c)
		switch out := w.of.Value.(type) {
		case *textWriter:
			out.close(c)
		case output:
			out.flush(c)
			out.close(c)
		}
	}
	w.closed = true
}

// historicalName is what getEncoding says.
func historicalName(cs string) string {
	switch cs {
	case "UTF-8":
		return "UTF8"
	case "ISO-8859-1":
		return "ISO8859_1"
	case "US-ASCII":
		return "ASCII"
	case "UTF-16BE":
		return "UnicodeBigUnmarked"
	case "UTF-16LE":
		return "UnicodeLittleUnmarked"
	}
	return cs
}

func init() {
	const (
		S  = "Ljava/lang/String;"
		CS = "Ljava/lang/CharSequence;"
		IN = "Ljava/io/InputStream;"
		OS = "Ljava/io/OutputStream;"
		RD = "Ljava/io/Reader;"
		WR = "Ljava/io/Writer;"
		CH = "Ljava/nio/charset/Charset;"
		F  = "Ljava/io/File;"
		FD = "Ljava/io/FileDescriptor;"
	)
	span := func(c *call, i int) []uint16 {
		switch v := c.recv.Value.(type) { // it has to be open first
		case *textReader:
			if !v.load(c) {
				return nil
			}
		case *textWriter:
			if v.closed && v.of != nil {
				c.throwf(exIO, "Stream closed")
				return nil
			}
		}
		u, off, n := c.chars(i), c.int(i+1), c.int(i+2)
		if c.threw() {
			return nil
		}
		if off < 0 || n < 0 || off > len(u)-n {
			c.throwf(exBounds, "Range [%d, %d + %d) out of bounds for length %d", off, off, n, len(u))
			return nil
		}
		return u[off : off+n]
	}
	charset := func(c *call, i int) (string, bool) {
		if c.args.Len() <= i {
			return "UTF-8", true
		}
		if c.obj(i) == nil {
			c.throwf("java/lang/NullPointerException", "charsetName")
			return "", false
		}
		name := c.charset(i)
		if c.threw() {
			return "", false
		}
		canon, ok := charsetName(name)
		if !ok {
			c.throwf("java/io/UnsupportedEncodingException", "%s", name)
		}
		return canon, ok
	}

	// ---- Reader
	rd := func(c *call) *textReader { return c.recv.Value.(*textReader) }
	read := func(c *call, p []uint16) any {
		r := rd(c)
		if c.threw() || !r.load(c) {
			return nil
		}
		if len(p) == 0 {
			return int32(0)
		}
		if r.pos >= len(r.u) {
			r.atEnd()
			return int32(-1)
		}
		n := copy(p, r.u[r.pos:])
		r.pos += n
		return int32(n)
	}
	around := func(kind string, sized bool) javaFunc {
		return func(c *call) any {
			if c.obj(0) == nil {
				c.null = true
				return nil
			}
			if sized && c.int(1) <= 0 {
				return c.throwf(exIllegal, "Buffer size <= 0")
			}
			r := &textReader{kind: kind, of: c.obj(0), mark: -1}
			if kind == "stream" {
				cs, ok := charset(c, 1)
				if !ok {
					return nil
				}
				if r.cs = cs; !isInput(r.of) {
					c.unknown = true
				}
			} else if _, ok := r.of.Value.(*textReader); !ok {
				c.unknown = true
			}
			return r
		}
	}
	defineStatic("java/io/InputStreamReader", map[string]javaFunc{"<init>(" + IN + ")V": around("stream", false), "<init>(" + IN + S + ")V": around("stream", false), "<init>(" + IN + CH + ")V": around("stream", false)})
	defineStatic("java/io/BufferedReader", map[string]javaFunc{"<init>(" + RD + ")V": around("buffered", false), "<init>(" + RD + "I)V": around("buffered", true)})
	defineStatic("java/io/StringReader", map[string]javaFunc{"<init>(" + S + ")V": func(c *call) any { return &textReader{kind: "string", u: units(c.str(0))} }})
	defineStatic("java/io/CharArrayReader", map[string]javaFunc{
		"<init>([C)V": func(c *call) any { return &textReader{kind: "chars", u: c.chars(0)} },
		"<init>([CII)V": func(c *call) any {
			u, off, n := c.chars(0), c.int(1), c.int(2)
			if c.threw() {
				return nil
			}
			if off < 0 || off > len(u) || n < 0 || off+n < 0 {
				return c.throwf(exIllegal, "")
			}
			return &textReader{kind: "chars", u: u[:min(off+n, len(u))], pos: off, mark: off}
		},
	})
	openReader := func(c *call) any {
		cs, ok := charset(c, 1)
		if !ok {
			return nil
		}
		f := c.openFile(c.fileArg(0), openRead)
		if f == nil {
			return nil
		}
		return &textReader{kind: "stream", of: c.vm.object("java/io/FileInputStream", f), cs: cs, mark: -1}
	}
	defineStatic("java/io/FileReader", map[string]javaFunc{"<init>(" + S + ")V": openReader, "<init>(" + F + ")V": openReader, "<init>(" + S + CH + ")V": openReader, "<init>(" + F + CH + ")V": openReader,
		"<init>(" + FD + ")V": func(c *call) any {
			o, _ := statics["java/io/FileInputStream-><init>("+FD+")V"](c).(*fileStream)
			return &textReader{kind: "stream", of: c.vm.object("java/io/FileInputStream", o), cs: "UTF-8", mark: -1}
		}})
	statics["java/io/Reader->nullReader()"+RD] = func(c *call) any { return c.vm.object("java/io/Reader", &textReader{kind: "null", mark: -1}) }
	define("Reader", map[string]javaFunc{
		"read()I": func(c *call) any {
			r := rd(c)
			if !r.load(c) {
				return nil
			}
			if r.pos >= len(r.u) {
				r.atEnd()
				return int32(-1)
			}
			r.pos++
			return int32(r.u[r.pos-1])
		},
		"read([C)I":   func(c *call) any { return read(c, c.chars(0)) },
		"read([CII)I": func(c *call) any { return read(c, span(c, 0)) },
		"read(Ljava/nio/CharBuffer;)I": func(c *call) any {
			b := c.nio(0)
			if c.threw() {
				return nil
			}
			if r := rd(c); r.kind == "chars" && !r.closed && r.pos >= len(r.u) {
				return int32(-1)
			}
			if b.readOnly || b.text != nil {
				return c.throwf(exReadOnly, "")
			}
			p := make([]uint16, b.limit-b.pos)
			n := read(c, p)
			if k, ok := n.(int32); ok && k > 0 {
				for i, x := range p[:k] {
					b.set(c.vm, b.pos+i, x)
				}
				b.pos += int(k)
			}
			return n
		},
		"skip(J)J": func(c *call) any {
			r, n := rd(c), c.long(0)
			if n < 0 && r.kind != "string" && r.kind != "chars" {
				return c.throwf(exIllegal, "skip value is negative")
			}
			if !r.load(c) {
				return nil
			}
			left := int64(len(r.u) - r.pos)
			if r.kind == "string" {
				if left <= 0 {
					return int64(0)
				}
				n = max(min(left, n), -int64(r.pos))
			} else {
				n = max(min(left, n), 0)
			}
			r.pos += int(n)
			return n
		},
		"ready()Z": func(c *call) any {
			r := rd(c)
			if r.kind == "null" {
				return r.load(c) && false
			}
			if r.closed {
				return c.throwf(exIO, "Stream closed")
			}
			return r.ready(c)
		},
		"markSupported()Z": func(c *call) any { return rd(c).kind != "stream" && rd(c).kind != "null" },
		"mark(I)V": func(c *call) any {
			r := rd(c)
			if r.kind == "stream" || r.kind == "null" {
				return c.throwf(exIO, "mark() not supported")
			}
			if c.int(0) < 0 && r.kind != "chars" {
				return c.throwf(exIllegal, "Read-ahead limit < 0")
			}
			if r.load(c) {
				r.mark, r.limit = r.pos, c.int(0)
			}
			return nil
		},
		"reset()V": func(c *call) any {
			r := rd(c)
			if r.kind == "stream" || r.kind == "null" {
				return c.throwf(exIO, "reset() not supported")
			}
			if !r.load(c) {
				return nil
			}
			if r.mark == -2 {
				return c.throwf(exIO, "Mark invalid")
			}
			if r.mark < 0 {
				return c.throwf(exIO, "Stream not marked")
			}
			r.pos = r.mark
			return nil
		},
		"close()V": func(c *call) any {
			r := rd(c)
			if !r.closed {
				r.closed = true
				if r.of != nil {
					c.invoke(r.of, "close()V")
				}
			}
			return nil
		},
		"transferTo(" + WR + ")J": func(c *call) any {
			o := c.obj(0)
			if o == nil {
				return c.throwf("java/lang/NullPointerException", "out")
			}
			w, ok := o.Value.(*textWriter)
			if c.unknown = !ok; !ok || !rd(c).load(c) {
				return nil
			}
			u := rd(c).u[rd(c).pos:]
			rd(c).pos += len(u)
			w.put(c, u)
			return int64(len(u))
		},
		"readLine()" + S: func(c *call) any {
			r := rd(c)
			if !r.load(c) {
				return nil
			}
			if r.pos >= len(r.u) {
				r.atEnd()
				return nil
			}
			from := r.pos
			for ; r.pos < len(r.u); r.pos++ {
				if x := r.u[r.pos]; x == '\n' || x == '\r' {
					line := JavaString(r.u[from:r.pos])
					if r.pos++; x == '\r' && r.pos < len(r.u) && r.u[r.pos] == '\n' {
						r.pos++
					}
					return c.vm.str(line)
				}
			}
			return c.vm.str(JavaString(r.u[from:]))
		},
		"getEncoding()" + S: func(c *call) any {
			if rd(c).closed {
				return nil
			}
			return c.vm.str(historicalName(rd(c).cs))
		},
	})

	// ---- Writer
	wr := func(c *call) *textWriter { return c.recv.Value.(*textWriter) }
	stringWriter := func(c *call) any {
		if c.args.Len() > 0 && c.int(0) < 0 {
			return c.throwf(exIllegal, "Negative buffer size")
		}
		return &textWriter{kind: "string", buf: c.vm.object("java/lang/StringBuffer", &Text{room: 16})}
	}
	defineStatic("java/io/StringWriter", map[string]javaFunc{"<init>()V": stringWriter, "<init>(I)V": stringWriter})
	charWriter := func(c *call) any {
		if c.args.Len() > 0 && c.int(0) < 0 {
			return c.throwf(exIllegal, "Negative initial size: %d", c.int(0))
		}
		return &textWriter{kind: "chars"}
	}
	defineStatic("java/io/CharArrayWriter", map[string]javaFunc{"<init>()V": charWriter, "<init>(I)V": charWriter})
	over := func(kind string, sized bool) javaFunc {
		return func(c *call) any {
			if c.obj(0) == nil {
				c.null = true
				return nil
			}
			w := &textWriter{kind: kind, of: c.obj(0), size: 8192}
			if sized {
				if w.size = c.int(1); w.size <= 0 {
					return c.throwf(exIllegal, "Buffer size <= 0")
				}
			}
			if kind == "stream" {
				cs, ok := charset(c, 1)
				if !ok {
					return nil
				}
				if w.cs = cs; !isOutput(w.of) {
					c.unknown = true
				}
			} else if _, ok := w.of.Value.(*textWriter); !ok {
				c.unknown = true
			}
			return w
		}
	}
	defineStatic("java/io/OutputStreamWriter", map[string]javaFunc{"<init>(" + OS + ")V": over("stream", false), "<init>(" + OS + S + ")V": over("stream", false), "<init>(" + OS + CH + ")V": over("stream", false)})
	defineStatic("java/io/BufferedWriter", map[string]javaFunc{"<init>(" + WR + ")V": over("buffered", false), "<init>(" + WR + "I)V": over("buffered", true)})
	fileWriter := func(csAt, appendAt int) javaFunc {
		return func(c *call) any {
			cs, ok := "UTF-8", true
			if csAt > 0 {
				if cs, ok = charset(c, csAt); !ok {
					return nil
				}
			}
			flags := uint32(openWrite | openTruncate)
			if appendAt > 0 && c.args.GetBooleanArg(appendAt) {
				flags = openWrite | openAppend
			}
			f := c.openFile(c.fileArg(0), flags)
			if f == nil {
				return nil
			}
			return &textWriter{kind: "stream", of: c.vm.object("java/io/FileOutputStream", f), cs: cs, size: 8192}
		}
	}
	m := map[string]javaFunc{"<init>(" + FD + ")V": func(c *call) any {
		o, _ := statics["java/io/FileOutputStream-><init>("+FD+")V"](c).(*fileStream)
		return &textWriter{kind: "stream", of: c.vm.object("java/io/FileOutputStream", o), cs: "UTF-8", size: 8192}
	}}
	for _, p := range []string{S, F} {
		m["<init>("+p+")V"], m["<init>("+p+"Z)V"] = fileWriter(0, 0), fileWriter(0, 1)
		m["<init>("+p+CH+")V"], m["<init>("+p+CH+"Z)V"] = fileWriter(1, 0), fileWriter(1, 2)
	}
	defineStatic("java/io/FileWriter", m)
	statics["java/io/Writer->nullWriter()"+WR] = func(c *call) any { return c.vm.object("java/io/Writer", &textWriter{kind: "null"}) }

	write := func(c *call, u []uint16) any {
		if !c.threw() {
			wr(c).put(c, u)
		}
		return nil
	}
	appended := func(f func(c *call) []uint16) javaFunc {
		return func(c *call) any {
			if write(c, f(c)); c.threw() {
				return nil
			}
			return c.recv
		}
	}
	part := func(c *call, s string, from, n int, class string) []uint16 {
		u := units(s)
		if c.threw() {
			return nil
		}
		if from < 0 || n < 0 || from > len(u)-n {
			c.throwf(class, "begin %d, end %d, length %d", from, from+n, len(u))
			return nil
		}
		return u[from : from+n]
	}
	define("Writer", map[string]javaFunc{
		"write(I)V":         func(c *call) any { return write(c, []uint16{uint16(c.int(0))}) },
		"write([C)V":        func(c *call) any { return write(c, c.chars(0)) },
		"write([CII)V":      func(c *call) any { return write(c, span(c, 0)) },
		"write(" + S + ")V": func(c *call) any { return write(c, units(c.str(0))) },
		"write(" + S + "II)V": func(c *call) any {
			class, n := "java/lang/StringIndexOutOfBoundsException", c.int(2)
			switch w := wr(c); {
			case w.closed && w.kind == "buffered":
				return c.throwf(exIO, "Stream closed")
			case w.kind == "string", w.kind == "stream" && n < 0:
				class = exBounds
			case w.kind == "buffered" && n <= 0:
				return nil
			}
			return write(c, part(c, c.str(0), c.int(1), n, class))
		},
		"append(C)" + WR:          appended(func(c *call) []uint16 { return []uint16{uint16(c.int(0))} }),
		"append(" + CS + ")" + WR: appended(func(c *call) []uint16 { return units(c.vm.text(c.obj(0))) }),
		"append(" + CS + "II)" + WR: appended(func(c *call) []uint16 {
			class := "java/lang/StringIndexOutOfBoundsException"
			if o := c.obj(0); o != nil && nioOf(o) != nil {
				class = exBounds
			}
			return part(c, c.vm.text(c.obj(0)), c.int(1), c.int(2)-c.int(1), class)
		}),
		"flush()V":   func(c *call) any { wr(c).flush(c); return nil },
		"close()V":   func(c *call) any { wr(c).close(c); return nil },
		"newLine()V": func(c *call) any { return write(c, []uint16{'\n'}) },
		"getEncoding()" + S: func(c *call) any {
			if wr(c).closed {
				return nil
			}
			return c.vm.str(historicalName(wr(c).cs))
		},
		"getBuffer()Ljava/lang/StringBuffer;": func(c *call) any { return wr(c).buf },
		"toString()" + S: func(c *call) any {
			switch w := wr(c); w.kind {
			case "string":
				return c.vm.str(w.buf.Value.(*Text).s)
			case "chars":
				return c.vm.str(JavaString(w.u))
			}
			return c.vm.str(c.vm.identityText(c.recv))
		},
		"toCharArray()[C": func(c *call) any { return c.vm.object("[C", slices.Clone(wr(c).u)) },
		"size()I":         func(c *call) any { return int32(len(wr(c).u)) },
		"reset()V":        func(c *call) any { wr(c).u = nil; return nil },
		"writeTo(" + WR + ")V": func(c *call) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			w, ok := o.Value.(*textWriter)
			if c.unknown = !ok; ok {
				w.put(c, slices.Clone(wr(c).u))
			}
			return nil
		},
	})
}

// charsetName is the canonical name of a charset, for one of the names it has.
func charsetName(name string) (string, bool) {
	switch strings.ToUpper(name) {
	case "UTF-8", "UTF8", "UNICODE-1-1-UTF-8":
		return "UTF-8", true
	case "US-ASCII", "ASCII", "ISO646-US", "ANSI_X3.4-1968", "646", "CP367", "ISO_646.IRV:1991", "ASCII7", "US", "ISO_646.IRV:1983", "ANSI_X3.4-1986", "IBM367", "DEFAULT":
		return "US-ASCII", true
	case "ISO-8859-1", "ISO8859-1", "ISO8859_1", "LATIN1", "L1", "ISO_8859-1", "CP819", "IBM819", "819", "IBM-819", "ISO_8859-1:1987", "8859_1", "ISO_8859_1", "ISO-IR-100", "CSISOLATIN1":
		return "ISO-8859-1", true
	case "UTF-16", "UTF16", "UTF_16", "UNICODE", "UNICODEBIG":
		return "UTF-16", true
	case "UTF-16BE", "UTF_16BE", "ISO-10646-UCS-2", "X-UTF-16BE", "UNICODEBIGUNMARKED":
		return "UTF-16BE", true
	case "UTF-16LE", "UTF_16LE", "X-UTF-16LE", "UNICODELITTLEUNMARKED":
		return "UTF-16LE", true
	}
	return "", false
}
