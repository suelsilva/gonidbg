package dvm

// printer is the payload of a java.io.PrintStream or PrintWriter. Neither throws: what
// goes wrong is only remembered.
type printer struct {
	of      *Object     // an OutputStream, or the Writer of a PrintWriter
	text    *textWriter // between a PrintWriter and an OutputStream
	cs      string
	stream  bool // PrintStream
	auto    bool
	trouble bool
	closed  bool
}

func (p *printer) javaKind() string { return "Printer" }
func (p *printer) cloneWith(c cloner) any {
	cp := *p
	if cp.of = c.object(p.of); p.text != nil {
		cp.text = p.text.cloneWith(c).(*textWriter)
	}
	return &cp
}

// quiet runs what may throw an IOException, and remembers it instead.
func (p *printer) quiet(c *call, f func()) {
	if p.closed {
		p.trouble = true
		return
	}
	f()
	if x := c.vm.reply.Thrown; x != nil && x.Class.Name == exIO {
		c.vm.reply.Thrown = nil
		p.trouble = true
	}
}

func (p *printer) print(c *call, u []uint16) {
	p.quiet(c, func() {
		switch w := p.of.Value.(type) {
		case *textWriter:
			w.put(c, u)
		default:
			if p.text != nil {
				p.text.put(c, u)
				return
			}
			b, ok := encodeCharset(p.cs, JavaString(u))
			c.unknown = c.unknown || !ok
			c.pushTo(p.of, b)
		}
	})
}

func (p *printer) push(c *call, b []byte) { p.quiet(c, func() { c.pushTo(p.of, b) }) }

func (p *printer) flush(c *call) {
	p.quiet(c, func() {
		if w, ok := p.of.Value.(*textWriter); ok {
			w.flush(c)
		} else if p.text != nil {
			p.text.flush(c)
		} else if out, ok := c.outputOf(p.of); ok {
			out.flush(c)
		}
	})
}

func (p *printer) close(c *call) {
	if p.closed {
		return
	}
	p.quiet(c, func() {
		if w, ok := p.of.Value.(*textWriter); ok {
			w.close(c)
		} else if p.text != nil {
			p.text.close(c)
		} else if out, ok := c.outputOf(p.of); ok {
			out.flush(c)
			out.close(c)
		}
	})
	p.closed = true
}

func init() {
	const (
		S  = "Ljava/lang/String;"
		O  = "Ljava/lang/Object;"
		CS = "Ljava/lang/CharSequence;"
		OS = "Ljava/io/OutputStream;"
		W  = "Ljava/io/Writer;"
		F  = "Ljava/io/File;"
		L  = "Ljava/util/Locale;"
	)
	over := func(stream bool) javaFunc {
		return func(c *call) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			p := &printer{of: o, stream: stream, cs: "UTF-8", auto: c.args.Len() > 1 && c.args.GetBooleanArg(1)}
			if c.args.Len() > 2 {
				cs, ok := charsetName(c.str(2))
				if p.cs = cs; !ok && !c.threw() {
					return c.throwf("java/io/UnsupportedEncodingException", "%s", c.str(2))
				}
			}
			if _, ok := o.Value.(*textWriter); !ok && !stream {
				p.text = &textWriter{kind: "stream", of: o, cs: p.cs}
			}
			return p
		}
	}
	file := func(stream bool) javaFunc {
		return func(c *call) any {
			f := c.openFile(c.fileArg(0), 0o1101) // O_WRONLY|O_CREAT|O_TRUNC
			if f == nil {
				return nil
			}
			o := c.vm.object("java/io/FileOutputStream", f)
			p := &printer{of: o, stream: stream, cs: "UTF-8"}
			if !stream {
				p.text = &textWriter{kind: "stream", of: o, cs: p.cs}
			}
			return p
		}
	}
	defineStatic("java/io/PrintStream", map[string]javaFunc{"<init>(" + OS + ")V": over(true), "<init>(" + OS + "Z)V": over(true),
		"<init>(" + OS + "Z" + S + ")V": over(true), "<init>(" + S + ")V": file(true), "<init>(" + F + ")V": file(true)})
	defineStatic("java/io/PrintWriter", map[string]javaFunc{"<init>(" + OS + ")V": over(false), "<init>(" + OS + "Z)V": over(false),
		"<init>(" + W + ")V": over(false), "<init>(" + W + "Z)V": over(false), "<init>(" + S + ")V": file(false), "<init>(" + F + ")V": file(false)})

	printerOf := func(c *call) *printer { return c.recv.Value.(*printer) }
	text := map[string]func(c *call) string{
		"Z":  func(c *call) string { return boxText(c.vm, c.args.GetBooleanArg(0)) },
		"C":  func(c *call) string { return JavaString([]uint16{uint16(c.int(0))}) },
		"I":  func(c *call) string { return boxText(c.vm, int32(c.int(0))) },
		"J":  func(c *call) string { return boxText(c.vm, c.long(0)) },
		"F":  func(c *call) string { return boxText(c.vm, c.float(0)) },
		"D":  func(c *call) string { return boxText(c.vm, c.double(0)) },
		O:    func(c *call) string { return c.vm.text(c.obj(0)) },
		S:    func(c *call) string { return c.vm.text(c.obj(0)) },
		"[C": func(c *call) string { return JavaString(c.chars(0)) },
	}
	m := map[string]javaFunc{
		"flush()V":      func(c *call) any { printerOf(c).flush(c); return nil },
		"close()V":      func(c *call) any { printerOf(c).close(c); return nil },
		"checkError()Z": func(c *call) any { printerOf(c).flush(c); return printerOf(c).trouble },
		"println()V":    func(c *call) any { printerOf(c).print(c, []uint16{'\n'}); return nil },
		"write([BII)V": func(c *call) any {
			b := c.region(0)
			if !c.threw() {
				printerOf(c).push(c, b)
			}
			return nil
		},
		"write([B)V": func(c *call) any {
			b := c.bytes(0)
			if !c.threw() {
				printerOf(c).push(c, b)
			}
			return nil
		},
		"write(I)V": func(c *call) any {
			if p := printerOf(c); p.stream {
				p.push(c, []byte{byte(c.int(0))})
			} else {
				p.print(c, []uint16{uint16(c.int(0))})
			}
			return nil
		},
		"write(" + S + ")V": func(c *call) any {
			s := c.str(0)
			if !c.threw() {
				printerOf(c).print(c, JavaChars(s))
			}
			return nil
		},
		"write([C)V": func(c *call) any {
			u := c.chars(0)
			if !c.threw() {
				printerOf(c).print(c, u)
			}
			return nil
		},
	}
	cut := func(u func(c *call) []uint16) javaFunc {
		return func(c *call) any {
			all, at, n := u(c), c.int(1), c.int(2)
			if c.threw() || !c.bounds(at, at+n, len(all)) {
				return nil
			}
			printerOf(c).print(c, all[at:at+n])
			return nil
		}
	}
	m["write([CII)V"] = cut(func(c *call) []uint16 { return c.chars(0) })
	m["write("+S+"II)V"] = cut(func(c *call) []uint16 { return JavaChars(c.str(0)) })
	for sig, get := range text {
		put := func(end string) javaFunc {
			return func(c *call) any {
				s := get(c)
				if c.threw() {
					return nil
				}
				p := printerOf(c)
				if p.print(c, JavaChars(s+end)); end != "" && p.auto {
					p.flush(c)
				}
				return nil
			}
		}
		m["print("+sig+")V"], m["println("+sig+")V"] = put(""), put("\n")
	}
	for _, self := range []string{"Ljava/io/PrintStream;", "Ljava/io/PrintWriter;"} {
		m["append("+CS+")"+self] = func(c *call) any { printerOf(c).print(c, JavaChars(c.vm.text(c.obj(0)))); return c.recv }
		m["append(C)"+self] = func(c *call) any { printerOf(c).print(c, []uint16{uint16(c.int(0))}); return c.recv }
		for _, name := range []string{"printf", "format"} {
			for _, locale := range []string{"", L} {
				sig := "(" + locale + S + "[" + O + ")"
				m[name+sig+self] = func(c *call) any {
					s, _ := statics["java/lang/String->format"+sig+S](c).(*Object)
					if !c.threw() && s != nil {
						printerOf(c).print(c, JavaChars(s.Value.(string)))
					}
					return c.recv
				}
			}
		}
	}
	define("Printer", m)
}
