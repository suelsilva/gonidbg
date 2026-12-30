package dvm

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// java.net: URI, URLEncoder and URLDecoder.

// uri is the payload of a java.net.URI. The parts are as written, with their escapes.
type uri struct {
	scheme, fragment *string
	ssp              *string // of an opaque one
	authority        *string
	userInfo, host   *string
	port             int
	path, query      *string
	text             string
}

func (*uri) javaKind() string      { return "URI" }
func (u *uri) javaText(*VM) string { return u.text }

func (u *uri) javaHash(*VM) int32 {
	h := hashFold(0, u.scheme)
	h = hashPart(h, u.fragment)
	if u.ssp != nil {
		return hashPart(h, u.ssp)
	}
	h = hashPart(hashPart(h, u.path), u.query)
	if u.host != nil {
		return hashFold(hashPart(h, u.userInfo), u.host) + int32(1949*u.port)
	}
	return hashPart(h, u.authority)
}

func hashPart(h int32, s *string) int32 {
	if s == nil {
		return h
	}
	if !strings.Contains(*s, "%") {
		return h*127 + HashString(*s)
	}
	v := units(*s) // the digits of an escape count the same in either case
	x := int32(0)
	for i := 0; i < len(v); i++ {
		x = 31*x + int32(v[i])
		if v[i] == '%' {
			for k := 0; k < 2 && i+1 < len(v); k++ {
				i++
				x = 31*x + int32(uint16(toUpper(rune(v[i]))))
			}
		}
	}
	return h*127 + x
}

func hashFold(h int32, s *string) int32 {
	if s != nil {
		for _, c := range units(*s) {
			h = 31*h + toLower(rune(c))
		}
	}
	return h
}

func (u *uri) javaEqual(o any) bool {
	v, ok := o.(*uri)
	return ok && u.compare(v) == 0 && (u.ssp == nil) == (v.ssp == nil)
}

func compareParts(a, b *string, fold bool) int32 {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	case fold:
		x, y := lowerString(*a), lowerString(*b)
		return compareUnits(x, y)
	}
	return compareUnits(upperEscapes(*a), upperEscapes(*b))
}

func upperEscapes(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	b := []byte(s)
	for i := 0; i+2 < len(b); i++ {
		if b[i] == '%' {
			copy(b[i+1:], strings.ToUpper(string(b[i+1:i+3])))
		}
	}
	return string(b)
}

func (u *uri) compare(v *uri) int32 {
	if r := compareParts(u.scheme, v.scheme, true); r != 0 {
		return r
	}
	if u.ssp != nil {
		if v.ssp == nil {
			return 1
		}
		if r := compareParts(u.ssp, v.ssp, false); r != 0 {
			return r
		}
		return compareParts(u.fragment, v.fragment, false)
	} else if v.ssp != nil {
		return -1
	}
	if u.host != nil && v.host != nil {
		if r := compareParts(u.userInfo, v.userInfo, false); r != 0 {
			return r
		}
		if r := compareParts(u.host, v.host, true); r != 0 {
			return r
		}
		if u.port != v.port {
			return int32(u.port - v.port)
		}
	} else if r := compareParts(u.authority, v.authority, false); r != 0 {
		return r
	}
	for _, p := range [][2]*string{{u.path, v.path}, {u.query, v.query}, {u.fragment, v.fragment}} {
		if r := compareParts(p[0], p[1], false); r != 0 {
			return r
		}
	}
	return 0
}

type uriError struct {
	reason string
	index  int
}

const (
	uriUnreserved = "_-!.~'()*"
	uriReserved   = ";/?:@&=+$,[]"
	uriPath       = uriUnreserved + ":@&=+$,;/"
	uriUserInfo   = uriUnreserved + ";:&=+$,"
	uriRegName    = uriUnreserved + "$,;:@&="
	uriURIC       = uriUnreserved + uriReserved
)

func isAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// otherChar is one that is no ASCII and needs no escape.
func otherChar(r rune) bool {
	c := charOf(r)
	return r >= 0x80 && !(c.kind >= typeSpace && c.kind <= typeSpace+2) && !(r <= 0x9f)
}

// checkURI finds the first character of s that may not be there.
func checkURI(s string, from int, allowed, what string, whole string) {
	for i := 0; i < len(s); {
		r, n := nextRune(s[i:])
		switch {
		case r < 0x80 && (isAlnum(byte(r)) || strings.IndexByte(allowed, byte(r)) >= 0):
		case r == '%':
			if i+2 >= len(s) || charDigit(rune(s[i+1]), 16) < 0 || charDigit(rune(s[i+2]), 16) < 0 {
				panic(uriError{"Malformed escape pair", unitLen(whole[:from+i])})
			}
			n = 3
		case otherChar(r):
		default:
			panic(uriError{"Illegal character in " + what, unitLen(whole[:from+i])})
		}
		i += n
	}
}

func parseURI(s string) (u *uri, err *uriError) {
	defer func() {
		if e := recover(); e != nil {
			x, is := e.(uriError)
			if !is {
				panic(e)
			}
			err = &x
		}
	}()
	u = &uri{port: -1, text: s}
	part := func(from, to int) *string { p := s[from:to]; return &p }
	rest, end := 0, len(s)
	if i := strings.IndexByte(s, '#'); i >= 0 {
		end = i
	}
	body := s[:end]
	colon := strings.IndexAny(body, "/?:")
	hierarchical := true
	if colon >= 0 && body[colon] == ':' {
		if colon == 0 {
			panic(uriError{"Expected scheme name", 0})
		}
		for i := range colon {
			if c := s[i]; !(isAlnum(c) && (i > 0 || c > '9')) && !(i > 0 && strings.IndexByte("+-.", c) >= 0) {
				panic(uriError{"Illegal character in scheme name", unitLen(s[:i])})
			}
		}
		u.scheme = part(0, colon)
		rest = colon + 1
		if rest == end {
			panic(uriError{"Expected scheme-specific part", unitLen(s[:rest])})
		}
		if s[rest] != '/' {
			hierarchical = false
			checkURI(s[rest:end], rest, uriURIC, "opaque part", s)
			u.ssp = part(rest, end)
		}
	}
	if hierarchical {
		if strings.HasPrefix(s[rest:end], "//") {
			rest += 2
			stop := end
			if i := strings.IndexAny(s[rest:end], "/?"); i >= 0 {
				stop = rest + i
			}
			if stop > rest {
				u.parseAuthority(s, rest, stop)
			} else if stop == len(s) {
				panic(uriError{"Expected authority", unitLen(s[:rest])})
			}
			rest = stop
		}
		stop := end
		if i := strings.IndexByte(s[rest:end], '?'); i >= 0 {
			stop = rest + i
			checkURI(s[stop+1:end], stop+1, uriURIC, "query", s)
			u.query = part(stop+1, end)
		}
		checkURI(s[rest:stop], rest, uriPath, "path", s)
		u.path = part(rest, stop)
	}
	if end < len(s) {
		checkURI(s[end+1:], end+1, uriURIC, "fragment", s)
		u.fragment = part(end+1, len(s))
	}
	return u, nil
}

func (u *uri) parseAuthority(s string, from, to int) {
	a := s[from:to]
	u.authority = &a
	if u.parseServer(a) {
		return
	}
	u.userInfo, u.host, u.port = nil, nil, -1
	if strings.Contains(a, "[") { // only an address in brackets may have them
		checkURI(a, from, uriRegName+"%", "authority", s)
	}
	checkURI(a, from, uriRegName, "authority", s)
}

func (u *uri) parseServer(a string) bool {
	host := a
	if i := strings.IndexByte(a, '@'); i >= 0 {
		info := a[:i]
		if !allowedIn(info, uriUserInfo) {
			return false
		}
		u.userInfo, host = &info, a[i+1:]
	}
	port := ""
	if strings.HasPrefix(host, "[") {
		i := strings.IndexByte(host, ']')
		if i < 0 {
			return false
		}
		if port = host[i+1:]; port != "" && port[0] != ':' {
			return false
		}
		if addr := host[1:i]; !strings.Contains(addr, ":") || strings.Trim(strings.Split(addr, "%")[0], "0123456789abcdefABCDEF:.") != "" {
			return false
		}
		port = strings.TrimPrefix(port, ":")
		host = host[:i+1]
	} else {
		if i := strings.IndexByte(host, ':'); i >= 0 {
			host, port = host[:i], host[i+1:]
		}
		if !validHost(host) {
			return false
		}
	}
	if port != "" {
		n, err := strconv.ParseInt(port, 10, 32)
		if err != nil || strings.Trim(port, "0123456789") != "" {
			return false
		}
		u.port = int(n)
	}
	u.host = &host
	return true
}

func allowedIn(s, allowed string) (ok bool) {
	defer func() { ok = recover() == nil }()
	checkURI(s, 0, allowed, "", s)
	return true
}

func validHost(h string) bool {
	if h == "" {
		return false
	}
	labels := strings.Split(strings.TrimSuffix(h, "."), ".")
	numeric := true
	for _, l := range labels {
		if l == "" || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for i := range len(l) {
			if !isAlnum(l[i]) && l[i] != '-' && l[i] != '_' {
				return false
			}
		}
		numeric = numeric && strings.Trim(l, "0123456789") == ""
	}
	if last := labels[len(labels)-1]; last[0] >= '0' && last[0] <= '9' { // an address, or nothing
		if !numeric || len(labels) != 4 || strings.HasSuffix(h, ".") {
			return false
		}
		for _, l := range labels {
			if n, err := strconv.Atoi(l); err != nil || n > 255 {
				return false
			}
		}
	}
	return true
}

// write puts the parts together again.
func (u *uri) write() *uri {
	var b strings.Builder
	if u.scheme != nil {
		b.WriteString(*u.scheme + ":")
	}
	if u.ssp != nil {
		b.WriteString(*u.ssp)
	} else {
		if u.host != nil {
			b.WriteString("//")
			if u.userInfo != nil {
				b.WriteString(*u.userInfo + "@")
			}
			b.WriteString(*u.host)
			if u.port != -1 {
				b.WriteString(":" + strconv.Itoa(u.port))
			}
		} else if u.authority != nil {
			b.WriteString("//" + *u.authority)
		}
		if u.path != nil {
			b.WriteString(*u.path)
		}
		if u.query != nil {
			b.WriteString("?" + *u.query)
		}
	}
	if u.fragment != nil {
		b.WriteString("#" + *u.fragment)
	}
	u.text = b.String()
	return u
}

func (u *uri) schemeSpecific() string {
	if u.ssp != nil {
		return *u.ssp
	}
	s, _, _ := strings.Cut(u.text, "#")
	if u.scheme != nil {
		s = s[len(*u.scheme)+1:]
	}
	return s
}

// normalPath removes . and .. from a path.
func normalPath(p string) string {
	if !strings.Contains(p, "/.") && !strings.HasPrefix(p, ".") && !strings.Contains(p, "//") {
		return p
	}
	abs := strings.HasPrefix(p, "/")
	slash := strings.HasSuffix(p, "/") || strings.HasSuffix(p, "/.") || strings.HasSuffix(p, "/..") || p == "." || p == ".."
	var out []string
	for _, s := range strings.Split(p, "/") {
		switch {
		case s == "" || s == ".":
		case s == ".." && len(out) > 0 && out[len(out)-1] != "..":
			out = out[:len(out)-1]
		default:
			out = append(out, s)
		}
	}
	r := strings.Join(out, "/")
	if !abs && len(out) > 0 && strings.Contains(out[0], ":") && !strings.Contains(strings.SplitN(p, "/", 2)[0], ":") {
		r = "./" + r // or it would look like a scheme
	}
	if abs {
		r = "/" + r
	}
	if slash && len(out) > 0 && !(out[len(out)-1] == ".." && !strings.HasSuffix(p, "/")) {
		r += "/"
	}
	return r
}

func (u *uri) resolve(v *uri) *uri {
	if v.ssp != nil || u.ssp != nil {
		return v
	}
	if v.scheme == nil && v.authority == nil && *v.path == "" && v.fragment != nil && v.query == nil {
		if u.fragment != nil && *u.fragment == *v.fragment {
			return u
		}
		r := *u
		r.fragment = v.fragment
		return r.write()
	}
	if v.scheme != nil {
		return v
	}
	r := &uri{scheme: u.scheme, query: v.query, fragment: v.fragment, port: -1}
	if v.authority != nil {
		r.authority, r.host, r.userInfo, r.port, r.path = v.authority, v.host, v.userInfo, v.port, v.path
		return r.write()
	}
	r.authority, r.host, r.userInfo, r.port = u.authority, u.host, u.userInfo, u.port
	p := *v.path
	if !strings.HasPrefix(p, "/") {
		base := ""
		if i := strings.LastIndexByte(*u.path, '/'); i >= 0 {
			base = (*u.path)[:i+1]
		} else if u.authority != nil && p != "" {
			base = "/"
		}
		if p = normalPath(base + p); base+*v.path == "" {
			p = ""
		}
	}
	r.path = &p
	return r.write()
}

// quoteURI escapes what may not be in a part.
func quoteURI(s, allowed string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := nextRune(s[i:])
		switch {
		case r < 0x80 && (isAlnum(byte(r)) || strings.IndexByte(allowed, byte(r)) >= 0), otherChar(r):
			b.WriteString(s[i : i+n])
		default:
			for _, c := range []byte(s[i : i+n]) {
				b.WriteString("%" + strings.ToUpper(strconv.FormatInt(int64(c)+0x100, 16)[1:]))
			}
		}
		i += n
	}
	return b.String()
}

// decodeURI undoes the escapes.
func decodeURI(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '%' {
			b.WriteByte(s[i])
			i++
			continue
		}
		var p []byte
		for ; i+2 < len(s) && s[i] == '%'; i += 3 {
			p = append(p, byte(charDigit(rune(s[i+1]), 16)<<4|charDigit(rune(s[i+2]), 16)))
		}
		b.WriteString(decodeUTF8(p, true))
	}
	return b.String()
}

func init() {
	const (
		S   = "Ljava/lang/String;"
		U   = "Ljava/net/URI;"
		CH  = "Ljava/nio/charset/Charset;"
		cls = "java/net/URI"
	)
	bad := func(c *call, s string, e *uriError) any {
		why := e.reason + " at index " + strconv.Itoa(e.index) + ": " + s
		return c.throwf("java/net/URISyntaxException", "%s", why)
	}
	parse := func(c *call, s string) any {
		if c.threw() {
			return nil
		}
		u, err := parseURI(s)
		if err != nil {
			return bad(c, s, err)
		}
		return u
	}
	opt := func(c *call, i int) *string {
		if c.obj(i) == nil {
			return nil
		}
		s := c.str(i)
		return &s
	}
	// build makes one of parts, which are quoted, and reads it as if it had been written.
	build := func(c *call, needsHost bool, scheme, authority, path, query, fragment *string) any {
		var b strings.Builder
		if scheme != nil {
			b.WriteString(*scheme + ":")
		}
		if scheme != nil && path != nil && *path != "" && (*path)[0] != '/' {
			return c.throwf("java/net/URISyntaxException", "Relative path in absolute URI: %s%s", b.String(), *path)
		}
		if authority != nil {
			b.WriteString("//" + *authority)
		}
		if path != nil {
			b.WriteString(quoteURI(*path, uriPath))
		}
		if query != nil {
			b.WriteString("?" + quoteURI(*query, uriURIC))
		}
		if fragment != nil {
			b.WriteString("#" + quoteURI(*fragment, uriURIC))
		}
		r := parse(c, b.String())
		if u, ok := r.(*uri); ok && needsHost && u.authority != nil && u.host == nil {
			return c.throwf("java/net/URISyntaxException", "Illegal character in hostname: %s", u.text)
		}
		return r
	}
	server := func(user, host *string, port int) *string {
		if host == nil {
			return nil
		}
		s := ""
		if user != nil {
			s = quoteURI(*user, uriUserInfo) + "@"
		}
		h := *host
		if strings.Contains(h, ":") && !strings.HasPrefix(h, "[") {
			h = "[" + h + "]"
		}
		s += h
		if port != -1 {
			s += ":" + strconv.Itoa(port)
		}
		return &s
	}
	defineStatic(cls, map[string]javaFunc{
		"<init>(" + S + ")V": func(c *call) any { return parse(c, c.str(0)) },
		"create(" + S + ")" + U: func(c *call) any {
			s := c.str(0)
			if c.threw() {
				return nil
			}
			u, err := parseURI(s)
			if err != nil {
				return c.throwf(exIllegal, "%s at index %d: %s", err.reason, err.index, s)
			}
			return c.vm.object(cls, u)
		},
		"<init>(" + S + S + S + ")V": func(c *call) any { // scheme, the rest, fragment
			var b strings.Builder
			if p := opt(c, 0); p != nil {
				b.WriteString(*p + ":")
			}
			if p := opt(c, 1); p != nil {
				b.WriteString(quoteURI(*p, uriURIC))
			}
			if p := opt(c, 2); p != nil {
				b.WriteString("#" + quoteURI(*p, uriURIC))
			}
			return parse(c, b.String())
		},
		"<init>(" + S + S + S + S + ")V": func(c *call) any {
			return build(c, true, opt(c, 0), server(nil, opt(c, 1), -1), opt(c, 2), nil, opt(c, 3))
		},
		"<init>(" + S + S + S + S + S + ")V": func(c *call) any {
			a := opt(c, 1)
			if a != nil {
				q := quoteURI(*a, uriRegName+"[]")
				a = &q
			}
			return build(c, false, opt(c, 0), a, opt(c, 2), opt(c, 3), opt(c, 4))
		},
		"<init>(" + S + S + S + "I" + S + S + S + ")V": func(c *call) any {
			return build(c, true, opt(c, 0), server(opt(c, 1), opt(c, 2), c.int(3)), opt(c, 4), opt(c, 5), opt(c, 6))
		},
	})
	self := func(c *call) *uri { return c.recv.Value.(*uri) }
	m := map[string]javaFunc{
		"isAbsolute()Z":                  func(c *call) any { return self(c).scheme != nil },
		"isOpaque()Z":                    func(c *call) any { return self(c).ssp != nil },
		"getPort()I":                     func(c *call) any { return int32(self(c).port) },
		"getRawSchemeSpecificPart()" + S: func(c *call) any { return c.vm.str(self(c).schemeSpecific()) },
		"getSchemeSpecificPart()" + S:    func(c *call) any { return c.vm.str(decodeURI(self(c).schemeSpecific())) },
		"toASCIIString()" + S: func(c *call) any {
			var b strings.Builder
			for _, x := range []byte(self(c).text) {
				if x < utf8.RuneSelf {
					b.WriteByte(x)
				} else {
					b.WriteString("%" + strings.ToUpper(strconv.FormatInt(int64(x), 16)))
				}
			}
			return c.vm.str(b.String())
		},
		"compareTo(" + U + ")I": func(c *call) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			return self(c).compare(o.Value.(*uri))
		},
		"parseServerAuthority()" + U: func(c *call) any {
			if u := self(c); u.host == nil && u.authority != nil {
				return c.throwf("java/net/URISyntaxException", "Illegal character in hostname: %s", u.text)
			}
			return c.recv
		},
		"normalize()" + U: func(c *call) any {
			u := self(c)
			if u.ssp != nil || *u.path == "" || normalPath(*u.path) == *u.path {
				return c.recv
			}
			v, p := *u, normalPath(*u.path)
			v.path = &p
			return c.vm.object(cls, v.write())
		},
		"relativize(" + U + ")" + U: func(c *call) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			u, v := self(c), o.Value.(*uri)
			if u.ssp != nil || v.ssp != nil || compareParts(u.scheme, v.scheme, true) != 0 || compareParts(u.authority, v.authority, false) != 0 {
				return o
			}
			base, p := normalPath(*u.path), normalPath(*v.path)
			if base != p {
				if !strings.HasSuffix(base, "/") {
					base += "/"
				}
				if !strings.HasPrefix(p, base) {
					return o
				}
			}
			p = p[len(base):]
			return c.vm.object(cls, (&uri{port: -1, path: &p, query: v.query, fragment: v.fragment}).write())
		},
		"resolve(" + U + ")" + U: func(c *call) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			switch r := self(c).resolve(o.Value.(*uri)); r {
			case self(c):
				return c.recv
			case o.Value.(*uri):
				return o
			default:
				return c.vm.object(cls, r)
			}
		},
		"resolve(" + S + ")" + U: func(c *call) any {
			s := c.str(0)
			if c.threw() {
				return nil
			}
			v, err := parseURI(s)
			if err != nil {
				return c.throwf(exIllegal, "%s at index %d: %s", err.reason, err.index, s)
			}
			return c.vm.object(cls, self(c).resolve(v))
		},
	}
	for name, get := range map[string]func(u *uri) *string{"Authority": func(u *uri) *string { return u.authority }, "UserInfo": func(u *uri) *string { return u.userInfo },
		"Path": func(u *uri) *string { return u.path }, "Query": func(u *uri) *string { return u.query }, "Fragment": func(u *uri) *string { return u.fragment }} {
		part := func(raw bool) javaFunc {
			return func(c *call) any {
				p := get(self(c))
				if p == nil {
					return nil
				}
				if raw {
					return c.vm.str(*p)
				}
				return c.vm.str(decodeURI(*p))
			}
		}
		m["get"+name+"()"+S], m["getRaw"+name+"()"+S] = part(false), part(true)
	}
	for name, get := range map[string]func(u *uri) *string{"getScheme": func(u *uri) *string { return u.scheme }, "getHost": func(u *uri) *string { return u.host }} {
		m[name+"()"+S] = func(c *call) any {
			if p := get(self(c)); p != nil {
				return c.vm.str(*p)
			}
			return nil
		}
	}
	define("URI", m)

	// ---- URLEncoder and URLDecoder
	charset := func(c *call, what string) (string, bool) {
		if c.args.Len() < 2 {
			return "UTF-8", true
		}
		if c.obj(1) == nil {
			if what == "decode" {
				return "UTF-8", true // which asks only if there is an escape
			}
			c.throwf("java/lang/NullPointerException", "charsetName")
			return "", false
		}
		name := c.charset(1)
		if name == "" && what == "decode" {
			c.throwf("java/io/UnsupportedEncodingException", "URLDecoder: empty string enc parameter")
			return "", false
		}
		canon, ok := charsetName(name)
		if !ok {
			c.throwf("java/io/UnsupportedEncodingException", "%s", name)
		}
		return canon, ok
	}
	encode := func(c *call) any {
		s := c.str(0)
		cs, ok := charset(c, "encode")
		if !ok || c.threw() {
			return nil
		}
		var b strings.Builder
		for i := 0; i < len(s); {
			if x := s[i]; isAlnum(x) || strings.IndexByte("-_.*", x) >= 0 {
				b.WriteByte(x)
				i++
				continue
			} else if x == ' ' {
				b.WriteByte('+')
				i++
				continue
			}
			from := i
			for i < len(s) && !isAlnum(s[i]) && strings.IndexByte("-_.* ", s[i]) < 0 {
				i++
			}
			p, _ := encodeCharset(cs, s[from:i])
			for _, x := range p {
				b.WriteString("%" + strings.ToUpper(strconv.FormatInt(int64(x)+0x100, 16)[1:]))
			}
		}
		return c.vm.str(b.String())
	}
	decode := func(c *call) any {
		s := c.str(0)
		cs, ok := charset(c, "decode")
		if !ok || c.threw() {
			return nil
		}
		var b strings.Builder
		for i := 0; i < len(s); {
			switch s[i] {
			case '+':
				b.WriteByte(' ')
				i++
			case '%':
				var p []byte
				for i < len(s) && s[i] == '%' {
					if i+2 >= len(s) {
						return c.throwf(exIllegal, "%s", "URLDecoder: Incomplete trailing escape (%) pattern")
					}
					hi, lo := charDigit(rune(s[i+1]), 16), charDigit(rune(s[i+2]), 16)
					if hi < 0 || lo < 0 || s[i+1] >= 0x80 || s[i+2] >= 0x80 {
						return c.throwf(exIllegal, "URLDecoder: Illegal hex characters in escape (%%) pattern : %s", s[i+1:i+3])
					}
					p = append(p, byte(hi<<4|lo))
					i += 3
				}
				t, _ := decodeCharset(cs, p, c.vm.modern())
				b.WriteString(t)
			default:
				b.WriteByte(s[i])
				i++
			}
		}
		return c.vm.str(b.String())
	}
	defineStatic("java/net/URLEncoder", map[string]javaFunc{"encode(" + S + ")" + S: encode, "encode(" + S + S + ")" + S: encode, "encode(" + S + CH + ")" + S: encode})
	defineStatic("java/net/URLDecoder", map[string]javaFunc{"decode(" + S + ")" + S: decode, "decode(" + S + S + ")" + S: decode, "decode(" + S + CH + ")" + S: decode})
}
