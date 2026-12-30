package dvm

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// java.util.Properties: what it has besides a map, reading and writing it above all.

// parseProperties reads the text of a .properties file, as Java does since Android 7.
func parseProperties(u []uint16, put func(k, v string)) (why string) {
	white := func(c uint16) bool { return c == ' ' || c == '\t' || c == '\f' }
	for i := 0; i < len(u); {
		// One line, with those that go on from it.
		var line []uint16
		begin, comment := true, false
		for i < len(u) {
			c := u[i]
			i++
			if begin && white(c) {
				continue
			}
			if c == '\n' || c == '\r' {
				if comment || len(line) == 0 {
					begin, comment, line = true, false, nil
					continue
				}
				n := 0
				for n < len(line) && line[len(line)-1-n] == '\\' {
					n++
				}
				if n%2 == 0 {
					break
				}
				if line = line[:len(line)-1]; c == '\r' && i < len(u) && u[i] == '\n' {
					i++
				}
				// the spaces of the next one go, and it may be empty or a comment only in looks
				for i < len(u) && white(u[i]) {
					i++
				}
				if begin = false; len(line) == 0 {
					begin = true
				}
				continue
			}
			if begin && len(line) == 0 && (c == '#' || c == '!') {
				comment = true
			}
			begin = false
			if !comment {
				line = append(line, c)
			}
		}
		if comment || len(line) == 0 {
			continue
		}
		if i >= len(u) { // a backslash at the very end counts for nothing
			n := 0
			for n < len(line) && line[len(line)-1-n] == '\\' {
				n++
			}
			if n%2 == 1 {
				line = line[:len(line)-1]
			}
		}
		end, value, sep, slash := len(line), len(line), false, false
		for k, c := range line {
			if !slash && (c == '=' || c == ':') {
				end, value, sep = k, k+1, true
				break
			} else if !slash && white(c) {
				end, value = k, k+1
				break
			}
			slash = c == '\\' && !slash
		}
		for ; value < len(line); value++ {
			if c := line[value]; !white(c) {
				if sep || c != '=' && c != ':' {
					break
				}
				sep = true
			}
		}
		k, ok := unescapeProperty(line[:end])
		v, ok2 := unescapeProperty(line[min(value, len(line)):])
		if !ok || !ok2 {
			return "Malformed \\uxxxx encoding."
		}
		put(k, v)
	}
	return ""
}

func unescapeProperty(u []uint16) (string, bool) {
	var out []uint16
	for i := 0; i < len(u); i++ {
		c := u[i]
		if c != '\\' || i+1 == len(u) {
			out = append(out, c)
			continue
		}
		i++
		switch c = u[i]; c {
		case 't':
			c = '\t'
		case 'r':
			c = '\r'
		case 'n':
			c = '\n'
		case 'f':
			c = '\f'
		case 'u':
			if i+4 >= len(u) {
				return "", false
			}
			c = 0
			for _, h := range u[i+1 : i+5] {
				d := strings.IndexByte("0123456789abcdef", byte(h)|0x20)
				if h > 0x7f || d < 0 {
					return "", false
				}
				c = c<<4 | uint16(d)
			}
			i += 4
		}
		out = append(out, c)
	}
	return JavaString(out), true
}

// parseOldProperties is Android 6's, a machine of states of its own.
func parseOldProperties(u []uint16, put func(k, v string)) (why string) {
	const (
		none = iota
		slash
		unicode
		goesOn
		keyDone
		ignore
	)
	mode, code, count := none, 0, 0
	var buf []uint16
	key, first := -1, true
	white := func(c uint16) bool { return c == ' ' || c >= 9 && c <= 13 || c >= 0x1c && c <= 0x1f }
	done := func(more string) {
		put(JavaString(buf[:key]), JavaString(buf[key:])+more)
	}
	for i := 0; i < len(u); i++ {
		c := u[i]
		if mode == unicode {
			d := -1
			if c < 0x80 {
				d = strings.IndexByte("0123456789abcdef", byte(c)|0x20)
				if c < '0' || c > '9' && c < 'A' {
					d = -1
				}
			}
			if d >= 0 {
				code = code<<4 + d
				if count++; count < 4 {
					continue
				}
			} else if count <= 4 {
				return "Invalid Unicode sequence: illegal character"
			}
			mode = none
			if buf = append(buf, uint16(code)); c != '\n' {
				continue
			}
		}
		if mode == slash {
			mode = none
			switch c {
			case '\r':
				mode = goesOn
				continue
			case '\n':
				mode = ignore
				continue
			case 'b':
				c = '\b'
			case 'f':
				c = '\f'
			case 'n':
				c = '\n'
			case 'r':
				c = '\r'
			case 't':
				c = '\t'
			case 'u':
				mode, code, count = unicode, 0, 0
				continue
			}
		} else {
			switch c {
			case '#', '!':
				if first {
					for i++; i < len(u) && u[i] != '\r' && u[i] != '\n'; i++ {
					}
					continue
				}
			case '\n', '\r':
				if c == '\n' && mode == goesOn {
					mode = ignore
					continue
				}
				mode, first = none, true
				if len(buf) > 0 || key == 0 {
					if key == -1 {
						key = len(buf)
					}
					done("")
				}
				key, buf = -1, nil
				continue
			case '\\':
				if mode == keyDone {
					key = len(buf)
				}
				mode = slash
				continue
			case ':', '=':
				if key == -1 {
					mode, key = none, len(buf)
					continue
				}
			}
			if white(c) {
				if mode == goesOn {
					mode = ignore
				}
				if len(buf) == 0 || len(buf) == key || mode == ignore {
					continue
				}
				if key == -1 {
					mode = keyDone
					continue
				}
			}
			if mode == ignore || mode == goesOn {
				mode = none
			}
		}
		if first = false; mode == keyDone {
			key, mode = len(buf), none
		}
		buf = append(buf, c)
	}
	if mode == unicode && count <= 4 {
		return "Invalid Unicode sequence: expected format \\uxxxx"
	}
	if key == -1 && len(buf) > 0 {
		key = len(buf)
	}
	if key >= 0 {
		if mode == slash {
			done("\x00")
		} else {
			done("")
		}
	}
	return ""
}

// escapeProperty is how a key or a value is written. ascii is for the output streams,
// which take Latin-1.
func escapeProperty(s string, key, ascii, modern bool) string {
	var b []uint16
	add := func(s string) { b = append(b, JavaChars(s)...) }
	for i, c := range JavaChars(s) {
		switch {
		case c == ' ' && (i == 0 || key):
			add(`\ `)
		case c == '\t':
			add(`\t`)
		case c == '\n':
			add(`\n`)
		case c == '\r':
			add(`\r`)
		case c == '\f':
			add(`\f`)
		case c < 0x80 && strings.IndexByte(`\#!=:`, byte(c)) >= 0:
			b = append(b, '\\', c)
		case (c < ' ' || c > '~') && !modern:
			add(fmt.Sprintf(`\u%04x`, c))
		case (c < ' ' || c > '~') && ascii:
			add(fmt.Sprintf(`\u%04X`, c))
		default:
			b = append(b, c)
		}
	}
	return JavaString(b)
}

// propertyComment writes a comment, which may have many lines.
func propertyComment(s string, modern bool) string {
	if !modern {
		return "#" + s + "\n"
	}
	var b strings.Builder
	b.WriteByte('#')
	u := JavaChars(s)
	for i := 0; i < len(u); i++ {
		switch c := u[i]; {
		case c > 0xff:
			fmt.Fprintf(&b, `\u%04X`, c)
		case c == '\n' || c == '\r':
			b.WriteByte('\n')
			if c == '\r' && i+1 < len(u) && u[i+1] == '\n' {
				i++
			}
			if i+1 == len(u) || u[i+1] != '#' && u[i+1] != '!' {
				b.WriteByte('#')
			}
		default:
			b.WriteString(JavaString([]uint16{c}))
		}
	}
	return b.String() + "\n"
}

var errProperties = errors.New("not a properties document")

// parseXMLProperties reads what storeToXML writes.
func parseXMLProperties(b []byte, put func(k, v string)) error {
	d := xml.NewDecoder(bytes.NewReader(b))
	d.CharsetReader = func(charset string, in io.Reader) (io.Reader, error) {
		all, err := io.ReadAll(in)
		s, ok := decodeCharset(strings.ToUpper(charset), all, true)
		if err == nil && !ok {
			err = errProperties
		}
		return strings.NewReader(s), err
	}
	root, key, in := false, "", false
	var value strings.Builder
	for {
		t, err := d.Token()
		if err == io.EOF && root {
			return nil
		} else if err != nil {
			return err
		}
		switch t := t.(type) {
		case xml.StartElement:
			switch {
			case !root && t.Name.Local != "properties":
				return errProperties
			case t.Name.Local == "entry":
				in = true
				value.Reset()
				i := slices.IndexFunc(t.Attr, func(a xml.Attr) bool { return a.Name.Local == "key" })
				if i < 0 {
					return errProperties
				}
				key = t.Attr[i].Value
			}
			root = true
		case xml.EndElement:
			if t.Name.Local == "entry" {
				in = false
				put(key, value.String())
			}
		case xml.CharData:
			if in {
				value.Write(t)
			}
		}
	}
}

func init() {
	const (
		S  = "Ljava/lang/String;"
		IS = "Ljava/io/InputStream;"
		OS = "Ljava/io/OutputStream;"
	)
	mp := func(c *call) *Map { return c.recv.Value.(*Map) }
	var get func(vm *VM, m *Map, k string) *Object
	get = func(vm *VM, m *Map, k string) *Object {
		if e := m.find(vm.str(k)); e != nil && e.Value != nil {
			if _, ok := e.Value.Value.(string); ok {
				return e.Value
			}
		}
		if m.defaults != nil {
			if d, ok := m.defaults.Value.(*Map); ok {
				return get(vm, d, k)
			}
		}
		return nil
	}
	put := func(c *call) func(k, v string) {
		return func(k, v string) { c.mapPut(mp(c), c.vm.str(k), c.vm.str(v)) }
	}
	parse := func(c *call, u []uint16) any {
		if c.threw() {
			return nil
		}
		read := parseOldProperties
		if c.vm.modern() {
			read = parseProperties
		}
		if why := read(u, put(c)); why != "" {
			return c.throwf(exIllegal, "%s", why)
		}
		return nil
	}
	text := func(c *call, comment *Object, ascii bool) string {
		var b strings.Builder
		modern := c.vm.modern()
		if comment != nil {
			s, _ := textOf(comment)
			b.WriteString(propertyComment(s, modern))
		}
		b.WriteString("#" + c.vm.text(NewDate(c.vm, c.vm.now())) + "\n")
		for _, e := range mp(c).ordered() {
			k, ok := e.Key.Value.(string)
			v, ok2 := e.Value.Value.(string)
			if !ok || !ok2 {
				c.badCast(e.Key, c.vm.str(""))
				return ""
			}
			b.WriteString(escapeProperty(k, true, ascii, modern) + "=" + escapeProperty(v, false, ascii, modern) + "\n")
		}
		return b.String()
	}
	store := func(c *call) any {
		c.null = c.obj(0) == nil
		if c.threw() {
			return nil
		}
		s := text(c, c.obj(1), true)
		if c.threw() {
			return nil
		}
		b, _ := encodeCharset("ISO-8859-1", s)
		c.pushTo(c.obj(0), b)
		if out, ok := c.outputOf(c.obj(0)); ok {
			out.flush(c)
		}
		return nil
	}
	storeXML := func(c *call) any {
		c.null = c.obj(0) == nil
		charset := "UTF-8"
		if c.args.Len() > 2 && !c.null {
			if o := c.obj(2); o == nil {
				c.null = true
			} else if cs, ok := o.Value.(Charset); ok {
				charset = string(cs)
			} else if charset = c.str(2); !c.threw() {
				if n, ok := charsetName(charset); ok {
					charset = n
				} else {
					charset = "UTF-8"
				}
			}
		}
		if c.threw() {
			return nil
		}
		// The two write it with little in common: the old one with print, the other with a Transformer.
		quote := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "'", "&apos;", `"`, "&quot;")
		inText := quote
		head := `<?xml version="1.0" encoding="` + charset + "\"?>\n"
		if c.vm.modern() {
			quote = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "\n", "&#10;", "\r", "&#13;", "\t", "&#9;")
			inText = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\r", "&#13;")
			head = `<?xml version="1.0" encoding="` + charset + "\" standalone=\"no\"?>\n"
		}
		var b strings.Builder
		b.WriteString(head + "<!DOCTYPE properties SYSTEM \"http://java.sun.com/dtd/properties.dtd\">\n<properties>\n")
		if o := c.obj(1); o != nil {
			s, _ := textOf(o)
			b.WriteString("<comment>" + inText.Replace(s) + "</comment>\n")
		}
		for _, e := range mp(c).ordered() {
			k, ok := e.Key.Value.(string)
			v, ok2 := e.Value.Value.(string)
			if !ok || !ok2 {
				return c.badCast(e.Key, c.vm.str(""))
			}
			b.WriteString(`<entry key="` + quote.Replace(k) + `">` + inText.Replace(v) + "</entry>\n")
		}
		raw, ok := encodeCharset(charset, b.String()+"</properties>\n")
		if c.unknown = !ok; !c.unknown {
			c.pushTo(c.obj(0), raw)
		}
		return nil
	}
	// all puts the entries of the defaults and then its own in a map.
	var all func(c *call, m, into *Map, onlyText bool)
	all = func(c *call, m, into *Map, onlyText bool) {
		if m.defaults != nil {
			if d, ok := m.defaults.Value.(*Map); ok {
				all(c, d, into, onlyText)
			}
		}
		for _, e := range m.ordered() {
			_, ok := e.Key.Value.(string)
			_, ok2 := e.Value.Value.(string)
			if !ok && !onlyText {
				c.badCast(e.Key, c.vm.str(""))
				return
			}
			if !onlyText || ok && (ok2 || !c.vm.modern()) {
				into.put(e.Key, e.Value)
			}
		}
	}
	list := func(c *call) any {
		c.null = c.obj(0) == nil
		if c.threw() {
			return nil
		}
		m := newMap(c.vm, "java/util/Hashtable")
		all(c, mp(c), m, false)
		if c.threw() {
			return nil
		}
		var b strings.Builder
		if c.vm.modern() {
			b.WriteString("-- listing properties --\n")
		}
		for _, e := range m.ordered() {
			v := c.vm.text(e.Value)
			if u := JavaChars(v); len(u) > 40 {
				v = JavaString(u[:37]) + "..."
			}
			b.WriteString(e.Key.Value.(string) + "=" + v + "\n")
		}
		c.invoke(c.obj(0), "print("+S+")V", c.vm.str(b.String()))
		return nil
	}
	property := func(c *call) any {
		k := c.obj(0)
		if k == nil {
			c.null = true
			return nil
		}
		s, ok := k.Value.(string)
		if c.unknown = !ok; !ok {
			return nil
		}
		if v := get(c.vm, mp(c), s); v != nil {
			return v
		}
		if c.args.Len() > 1 {
			return c.obj(1)
		}
		return nil
	}
	load := func(what string, read func(c *call) []uint16) javaFunc {
		return func(c *call) any {
			if c.obj(0) == nil {
				if c.vm.modern() {
					return c.throwf("java/lang/NullPointerException", "%s parameter is null", what)
				}
				return c.throwf("java/lang/NullPointerException", "in == null")
			}
			return parse(c, read(c))
		}
	}
	define("Map", map[string]javaFunc{
		"getProperty(" + S + ")" + S:     property,
		"getProperty(" + S + S + ")" + S: property,
		"setProperty(" + S + S + ")Ljava/lang/Object;": func(c *call) any {
			return c.invoke(c.recv, "put(Ljava/lang/Object;Ljava/lang/Object;)Ljava/lang/Object;", c.obj(0), c.obj(1))
		},
		"load(" + IS + ")V": load("inStream", func(c *call) []uint16 {
			s, _ := decodeCharset("ISO-8859-1", c.pullAll(c.obj(0)), true)
			return JavaChars(s)
		}),
		"load(Ljava/io/Reader;)V":                               load("reader", func(c *call) []uint16 { return c.readAll(c.obj(0)) }),
		"store(" + OS + S + ")V":                                store,
		"save(" + OS + S + ")V":                                 store,
		"storeToXML(" + OS + S + ")V":                           storeXML,
		"storeToXML(" + OS + S + S + ")V":                       storeXML,
		"storeToXML(" + OS + S + "Ljava/nio/charset/Charset;)V": storeXML,
		"list(Ljava/io/PrintStream;)V":                          list,
		"list(Ljava/io/PrintWriter;)V":                          list,
		"store(Ljava/io/Writer;" + S + ")V": func(c *call) any {
			c.null = c.obj(0) == nil
			if c.threw() {
				return nil
			}
			if s := text(c, c.obj(1), false); !c.threw() {
				c.invoke(c.obj(0), "write("+S+")V", c.vm.str(s))
				c.invoke(c.obj(0), "flush()V")
			}
			return nil
		},
		"loadFromXML(" + IS + ")V": func(c *call) any {
			c.null = c.obj(0) == nil
			if c.threw() {
				return nil
			}
			b := c.pullAll(c.obj(0))
			if c.threw() {
				return nil
			}
			if err := parseXMLProperties(b, put(c)); err != nil {
				return c.throwf("java/util/InvalidPropertiesFormatException", "%s", err.Error())
			}
			return nil
		},
		"propertyNames()Ljava/util/Enumeration;": func(c *call) any {
			m := newMap(c.vm, "java/util/Hashtable")
			if all(c, mp(c), m, false); c.threw() {
				return nil
			}
			return c.invoke(c.vm.object("java/util/Hashtable", m), "keys()Ljava/util/Enumeration;")
		},
		"stringPropertyNames()Ljava/util/Set;": func(c *call) any {
			const kind = "java/util/Hashtable"
			m := newMap(c.vm, kind)
			all(c, mp(c), m, true)
			set, _ := c.invoke(c.vm.object(kind, m), "keySet()Ljava/util/Set;").(*Object)
			raw := c.vm.Box(set)
			defer c.vm.Release(raw)
			r, ok := c.vm.CallJava(nil, "java/util/Collections->unmodifiableSet(Ljava/util/Set;)Ljava/util/Set;", NewVaList(c.vm, []uint64{uint64(uint32(raw))}))
			c.unknown = !ok
			return r
		},
	})
}

// readAll is what is left of a Reader.
func (c *call) readAll(o *Object) (all []uint16) {
	buf := make([]uint16, 1024)
	array := c.vm.object("[C", buf)
	for !c.threw() {
		n, ok := c.invoke(o, "read([C)I", array).(int32)
		if !ok || n <= 0 {
			break
		}
		all = append(all, buf[:n]...)
	}
	return all
}
