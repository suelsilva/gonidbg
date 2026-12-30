package dvm

import (
	"strconv"
	"strings"
	"unicode"
)

// java.util.regex. Go's own package has no back references, look around or possessive
// quantifiers, and prefers another alternative in some cases, so this is an engine that
// tries one way after another, as Java's does.

// Pattern is the payload of a java.util.regex.Pattern.
type Pattern struct {
	source string
	flags  int
	prog   matcher
	groups int
	names  map[string]int
}

func (*Pattern) javaKind() string           { return "Pattern" }
func (p *Pattern) javaText(*VM) string      { return p.source }
func (p *Pattern) javaHash(vm *VM) int32    { return vm.identityHash(nil) }
func (p *Pattern) javaEqual(other any) bool { return other == any(p) }

const (
	reUnixLines = 1 << iota
	reIgnoreCase
	reComments
	reMultiline
	reLiteral
	reDotAll
	reUnicodeCase
	reCanonEq
	reUnicodeClass
)

// state is one attempt to match.
type state struct {
	u          []uint16
	from, to   int // region
	seeFrom    int // what look around sees
	seeTo      int
	anchorFrom int
	anchorTo   int
	groups     []int // two of each, -1 where there is none
	last       int   // the end of the match before, for \G
	hitEnd     bool
	needEnd    bool
	steps      int
}

// a matcher tries to match at i and calls next with every end there is, until it says
// yes.
type matcher func(s *state, i int, next func(i int) bool) bool

// tooManySteps stops a pattern that would go on for ever, as an ANR stops an app.
const tooManySteps = 50_000_000

type tooLong struct{}

func (s *state) step() {
	if s.steps++; s.steps > tooManySteps {
		panic(tooLong{})
	}
}

// patternError is what a PatternSyntaxException says.
type patternError struct {
	desc    string
	pattern string
	index   int
}

func (e patternError) message() string {
	s := e.desc
	if e.index >= 0 {
		s += " near index " + strconv.Itoa(e.index)
	}
	s += "\n" + e.pattern
	if e.index >= 0 && e.index < unitLen(e.pattern) {
		s += "\n" + strings.Repeat(" ", e.index) + "^"
	}
	return s
}

type regexParser struct {
	src    string
	r      []rune // the pattern
	i      int
	flags  int
	groups int
	names  map[string]int
	set    func(r rune) bool // what the last atom takes, if it is a single character
}

func compilePattern(src string, flags int) (p *Pattern, err *patternError) {
	defer func() {
		switch e := recover().(type) {
		case nil:
		case patternError:
			e.pattern = src
			err = &e
		default:
			panic(e)
		}
	}()
	c := &regexParser{src: src, r: runesOf(src), flags: flags, names: map[string]int{}}
	if flags&reUnicodeClass != 0 {
		c.flags |= reUnicodeCase
	}
	p = &Pattern{source: src, flags: flags}
	if flags&reLiteral != 0 {
		var ms []matcher
		for _, r := range c.r {
			ms = append(ms, c.char(r))
		}
		p.prog = sequence(ms)
	} else {
		p.prog = c.alternatives()
		if c.i < len(c.r) {
			c.fail("Unmatched closing ')'", c.i-1)
		}
	}
	p.groups, p.names = c.groups, c.names
	return p, nil
}

func runesOf(s string) []rune {
	var out []rune
	for i := 0; i < len(s); {
		r, n := nextRune(s[i:])
		out = append(out, r)
		i += n
	}
	return out
}

func (c *regexParser) fail(desc string, at int) { panic(patternError{desc: desc, index: at}) }

func (c *regexParser) has(flag int) bool { return c.flags&flag != 0 }

func (c *regexParser) skipComments() {
	for c.has(reComments) && c.i < len(c.r) {
		switch r := c.r[c.i]; {
		case strings.ContainsRune(" \t\n\r\f\v", r):
			c.i++
		case r == '#':
			for c.i < len(c.r) && !isLineEnd(uint32(c.r[c.i]), c.has(reUnixLines)) {
				c.i++
			}
		default:
			return
		}
	}
}

func (c *regexParser) peek() rune {
	c.skipComments()
	if c.i < len(c.r) {
		return c.r[c.i]
	}
	return -1
}

func (c *regexParser) next() rune {
	r := c.peek()
	c.i++
	return r
}

func (c *regexParser) accept(r rune) bool {
	if c.peek() == r {
		c.i++
		return true
	}
	return false
}

func sequence(ms []matcher) matcher {
	switch len(ms) {
	case 0:
		return func(_ *state, i int, next func(int) bool) bool { return next(i) }
	case 1:
		return ms[0]
	}
	first, rest := ms[0], sequence(ms[1:])
	return func(s *state, i int, next func(int) bool) bool {
		return first(s, i, func(j int) bool { return rest(s, j, next) })
	}
}

func (c *regexParser) alternatives() matcher {
	all := []matcher{c.concatenation()}
	for c.accept('|') {
		all = append(all, c.concatenation())
	}
	if len(all) == 1 {
		return all[0]
	}
	return func(s *state, i int, next func(int) bool) bool {
		for _, m := range all {
			if m(s, i, next) {
				return true
			}
		}
		return false
	}
}

func (c *regexParser) concatenation() matcher {
	var ms []matcher
	for {
		r := c.peek()
		if r == -1 || r == '|' || r == ')' {
			return sequence(ms)
		}
		c.set = nil
		m, countable := c.atom()
		if m == nil {
			continue
		}
		if countable {
			m = c.quantified(m)
		}
		ms = append(ms, m)
	}
}

// quantified reads *, +, ? and {n,m} after an atom.
func (c *regexParser) quantified(m matcher) matcher {
	set := c.set
	repeat := func(lo, hi int, greedy bool) matcher {
		if set != nil {
			in := set
			set = nil
			return run(in, lo, hi, greedy)
		}
		return c.repeat(m, lo, hi, greedy)
	}
	lo, hi := 0, -1
	switch c.peek() {
	case '*':
		c.i++
	case '+':
		c.i++
		lo = 1
	case '?':
		c.i++
		hi = 1
	case '{':
		if c.i+1 >= len(c.r) || c.r[c.i+1] < '0' || c.r[c.i+1] > '9' {
			c.fail("Illegal repetition", c.i)
		}
		c.i++
		number := func() int {
			n := 0
			for c.i < len(c.r) && c.r[c.i] >= '0' && c.r[c.i] <= '9' {
				if n = n*10 + int(c.r[c.i]-'0'); n > 1<<31-1 {
					c.fail("Illegal repetition range", c.i)
				}
				c.i++
			}
			return n
		}
		lo = number()
		hi = lo
		if c.i < len(c.r) && c.r[c.i] == ',' {
			c.i++
			hi = -1
			if c.i < len(c.r) && c.r[c.i] != '}' {
				hi = number()
			}
		}
		if c.i >= len(c.r) || c.r[c.i] != '}' {
			c.fail("Unclosed counted closure", c.i)
		}
		c.i++
		if hi >= 0 && hi < lo {
			c.fail("Illegal repetition range", c.i)
		}
	default:
		return m
	}
	switch c.peek() {
	case '?':
		c.i++
		return repeat(lo, hi, false)
	case '+':
		c.i++
		return atomic(repeat(lo, hi, true))
	}
	return repeat(lo, hi, true)
}

func (c *regexParser) repeat(m matcher, lo, hi int, greedy bool) matcher {
	var try func(s *state, i, n int, next func(int) bool) bool
	try = func(s *state, i, n int, next func(int) bool) bool {
		s.step()
		more := func() bool {
			if hi >= 0 && n >= hi {
				return false
			}
			saved := append([]int(nil), s.groups...)
			if m(s, i, func(j int) bool {
				if j == i && n >= lo { // nothing more, for ever
					return false
				}
				return try(s, j, n+1, next)
			}) {
				return true
			}
			copy(s.groups, saved)
			return false
		}
		if n < lo {
			return more()
		}
		if greedy {
			return more() || next(i)
		}
		return next(i) || more()
	}
	return func(s *state, i int, next func(int) bool) bool { return try(s, i, 0, next) }
}

// atomic keeps the first way in which m matches.
func atomic(m matcher) matcher {
	return func(s *state, i int, next func(int) bool) bool {
		end := -1
		saved := append([]int(nil), s.groups...)
		if !m(s, i, func(j int) bool { end = j; return true }) {
			return false
		}
		if next(end) {
			return true
		}
		copy(s.groups, saved)
		return false
	}
}

func look(m matcher, want bool) matcher {
	return func(s *state, i int, next func(int) bool) bool {
		saved := append([]int(nil), s.groups...)
		to := s.to
		s.to = s.seeTo
		found := m(s, i, func(int) bool { return true })
		s.to = to
		if found != want {
			copy(s.groups, saved)
			return false
		}
		if !want {
			copy(s.groups, saved)
		}
		if next(i) {
			return true
		}
		copy(s.groups, saved)
		return false
	}
}

func lookBehind(m matcher, want bool) matcher {
	return func(s *state, i int, next func(int) bool) bool {
		saved := append([]int(nil), s.groups...)
		found := false
		to := s.to
		s.to = i
		hit := s.hitEnd
		for j := i; j >= s.seeFrom && !found; j-- {
			found = m(s, j, func(end int) bool { return end == i })
		}
		s.to, s.hitEnd = to, hit
		if found == want && next(i) {
			return true
		}
		copy(s.groups, saved)
		return false
	}
}

// one matches a character that is in a set.
func one(in func(r rune) bool) matcher {
	return func(s *state, i int, next func(int) bool) bool {
		if i >= s.to {
			s.hitEnd = true
			return false
		}
		r := codePointAt(s.u[:s.to], i)
		return in(r) && next(i+charCount(r))
	}
}

func (c *regexParser) char(r rune) matcher { return c.one(c.sameAs(r)) }

// one is one of a set that may be repeated without going through each way.
func (c *regexParser) one(in func(r rune) bool) matcher {
	c.set = in
	return one(in)
}

// run is a repetition of a single character.
func run(in func(r rune) bool, lo, hi int, greedy bool) matcher {
	return func(s *state, i int, next func(int) bool) bool {
		n, from := 0, i
		step := func() bool {
			s.step()
			if i >= s.to {
				s.hitEnd = true
				return false
			}
			r := codePointAt(s.u[:s.to], i)
			if !in(r) {
				return false
			}
			i += charCount(r)
			n++
			return true
		}
		for n < lo {
			if !step() {
				return false
			}
		}
		if !greedy {
			for !next(i) {
				if hi >= 0 && n >= hi || !step() {
					return false
				}
			}
			return true
		}
		for (hi < 0 || n < hi) && step() {
		}
		for {
			if next(i) {
				return true
			}
			if n <= lo {
				return false
			}
			i -= charCount(codePointBefore(s.u[from:], i-from))
			n--
		}
	}
}

func (c *regexParser) sameAs(r rune) func(rune) bool {
	switch {
	case c.has(reIgnoreCase) && c.has(reUnicodeCase):
		up := toUpper(r)
		low := toLower(up)
		return func(x rune) bool { return x == r || toUpper(x) == up || toLower(toUpper(x)) == low }
	case c.has(reIgnoreCase) && r < 128:
		low := toLower(r)
		return func(x rune) bool { return x < 128 && toLower(x) == low }
	}
	return func(x rune) bool { return x == r }
}

func isLineEnd(r uint32, unix bool) bool {
	return r == '\n' || !unix && (r == '\r' || r == 0x85 || r == 0x2028 || r == 0x2029)
}

func (c *regexParser) dot() matcher {
	if c.has(reDotAll) {
		return c.one(func(rune) bool { return true })
	}
	unix := c.has(reUnixLines)
	return c.one(func(r rune) bool { return !isLineEnd(uint32(r), unix) })
}

// at is a place, not a character.
func at(ok func(s *state, i int) bool) matcher {
	return func(s *state, i int, next func(int) bool) bool { return ok(s, i) && next(i) }
}

func (c *regexParser) begin() matcher {
	if !c.has(reMultiline) {
		return at(func(s *state, i int) bool { return i == s.anchorFrom })
	}
	unix := c.has(reUnixLines)
	return at(func(s *state, i int) bool {
		if i == s.anchorFrom {
			return true
		}
		if i == s.anchorTo { // not after the last line end
			s.hitEnd = true
			return false
		}
		if i == 0 {
			return false
		}
		p := s.u[i-1]
		return isLineEnd(uint32(p), unix) && !(p == '\r' && i < len(s.u) && s.u[i] == '\n' && !unix)
	})
}

func (c *regexParser) end(multi bool) matcher {
	unix := c.has(reUnixLines)
	return at(func(s *state, i int) bool {
		end := s.anchorTo
		if i >= end {
			s.hitEnd, s.needEnd = true, true
			return true
		}
		u := s.u[i]
		if !isLineEnd(uint32(u), unix) || u == '\n' && !unix && i > 0 && s.u[i-1] == '\r' {
			return false
		}
		if multi {
			return true
		}
		rest := end - i
		if rest == 1 || rest == 2 && u == '\r' && s.u[i+1] == '\n' && !unix {
			s.hitEnd, s.needEnd = true, true
			return true
		}
		return false
	})
}

func (c *regexParser) wordAt(s *state, i int) bool {
	r := codePointAt(s.u[:s.seeTo], i)
	if c.has(reUnicodeClass) {
		return isUnicodeWord(r)
	}
	return r == '_' || charOf(r).letter() || charOf(r).kind == typeDigit
}

func (c *regexParser) boundary(want bool) matcher {
	return at(func(s *state, i int) bool {
		left := i > s.seeFrom && func() bool {
			r := codePointBefore(s.u[s.seeFrom:], i-s.seeFrom)
			return c.wordRune(r)
		}()
		right := false
		if i < s.seeTo {
			right = c.wordAt(s, i)
		} else {
			s.hitEnd, s.needEnd = true, true
		}
		return (left != right) == want
	})
}

func (c *regexParser) wordRune(r rune) bool {
	if c.has(reUnicodeClass) {
		return isUnicodeWord(r)
	}
	return r == '_' || charOf(r).letter() || charOf(r).kind == typeDigit
}

func isUnicodeWord(r rune) bool {
	k := charOf(r)
	return k.is(charAlphabetic) || k.kind >= 6 && k.kind <= 9 || k.kind == 23 || r == 0x200c || r == 0x200d
}

// atom reads one thing of a pattern. countable says whether it may be repeated; it is nil
// for something that is none, as (?i).
func (c *regexParser) atom() (m matcher, countable bool) {
	switch r := c.next(); r {
	case '(':
		return c.group()
	case '[':
		return c.one(c.class()), true
	case '.':
		return c.dot(), true
	case '^':
		return c.begin(), true
	case '$':
		return c.end(c.has(reMultiline)), true
	case '\\':
		return c.escape()
	case '*', '+', '?':
		c.fail("Dangling meta character '"+string(r)+"'", c.i-1)
	default:
		return c.char(r), true
	}
	return nil, false
}

func (c *regexParser) group() (matcher, bool) {
	before := c.flags // (?i) holds until the end of the group
	closing := func(m matcher) matcher {
		c.flags = before
		if !c.accept(')') {
			c.fail("Unclosed group", len(c.r))
		}
		c.set = nil
		return m
	}
	if c.i >= len(c.r) || c.r[c.i] != '?' {
		return closing(c.capture("")), true
	}
	c.i++
	at0 := c.i
	r := rune(-1)
	if c.i < len(c.r) {
		r = c.r[c.i]
		c.i++
	}
	switch r {
	case ':':
		return closing(c.alternatives()), true
	case '=', '!':
		return closing(look(c.alternatives(), r == '=')), true
	case '>':
		return closing(atomic(c.alternatives())), true
	case '<':
		if c.i < len(c.r) {
			switch b := c.r[c.i]; {
			case b == '=' || b == '!':
				c.i++
				return closing(lookBehind(c.alternatives(), b == '=')), true
			case unicode.IsLetter(b) && b < 128:
				name := c.groupName()
				if c.names[name] != 0 {
					c.fail("Named capturing group <"+name+"> is already defined", c.i)
				}
				return closing(c.capture(name)), true
			}
		}
		c.fail("Unknown look-behind group", c.i)
	}
	c.i = at0
	on := true
	for {
		if c.i >= len(c.r) {
			c.fail("Unknown inline modifier", c.i)
		}
		f := map[rune]int{'i': reIgnoreCase, 'm': reMultiline, 's': reDotAll, 'd': reUnixLines, 'u': reUnicodeCase, 'c': reCanonEq, 'x': reComments, 'U': reUnicodeClass | reUnicodeCase}
		r := c.r[c.i]
		c.i++
		switch {
		case r == '-' && on:
			on = false
		case f[r] != 0 && on:
			c.flags |= f[r]
		case f[r] != 0:
			c.flags &^= f[r]
		case r == ')':
			return nil, false
		case r == ':':
			return closing(c.alternatives()), true
		default:
			c.fail("Unknown inline modifier", c.i-1)
		}
	}
}

func (c *regexParser) groupName() string {
	from := c.i
	for c.i < len(c.r) && (c.r[c.i] < 128 && (unicode.IsLetter(c.r[c.i]) || c.r[c.i] >= '0' && c.r[c.i] <= '9')) {
		c.i++
	}
	name := string(c.r[from:c.i])
	if c.i >= len(c.r) || c.r[c.i] != '>' {
		c.fail("named capturing group is missing trailing '>'", c.i)
	}
	c.i++
	return name
}

func (c *regexParser) capture(name string) matcher {
	c.groups++
	n := c.groups
	if name != "" {
		c.names[name] = n
	}
	inner := c.alternatives()
	return func(s *state, i int, next func(int) bool) bool {
		return inner(s, i, func(j int) bool {
			a, b := s.groups[2*n], s.groups[2*n+1]
			s.groups[2*n], s.groups[2*n+1] = i, j
			if next(j) {
				return true
			}
			s.groups[2*n], s.groups[2*n+1] = a, b
			return false
		})
	}
}

func (c *regexParser) backReference(n int) matcher {
	fold := c.has(reIgnoreCase)
	return func(s *state, i int, next func(int) bool) bool {
		a, b := s.groups[2*n], s.groups[2*n+1]
		if a < 0 {
			return false
		}
		if i+b-a > s.to {
			s.hitEnd = true
			return false
		}
		for k := a; k < b; k++ {
			x, y := s.u[k], s.u[i+k-a]
			if x != y && !(fold && foldUnit(x) == foldUnit(y)) {
				return false
			}
		}
		return next(i + b - a)
	}
}

func (c *regexParser) escape() (matcher, bool) {
	if c.i >= len(c.r) {
		c.fail("Unexpected internal error", c.i)
	}
	r := c.r[c.i]
	switch r {
	case 'b':
		c.i++
		if c.i+2 < len(c.r) && c.r[c.i] == '{' && c.r[c.i+1] == 'g' {
			c.fail("Unsupported boundary", c.i)
		}
		return c.boundary(true), true
	case 'B':
		c.i++
		return c.boundary(false), true
	case 'A':
		c.i++
		return at(func(s *state, i int) bool { return i == s.anchorFrom }), true
	case 'G':
		c.i++
		return at(func(s *state, i int) bool { return i == s.last }), true
	case 'Z':
		c.i++
		return c.end(false), true
	case 'z':
		c.i++
		return at(func(s *state, i int) bool {
			if i == s.anchorTo {
				s.hitEnd, s.needEnd = true, true
				return true
			}
			return false
		}), true
	case 'Q':
		c.i++
		var ms []matcher
		for c.i < len(c.r) && !(c.r[c.i] == '\\' && c.i+1 < len(c.r) && c.r[c.i+1] == 'E') {
			ms = append(ms, c.char(c.r[c.i]))
			c.i++
		}
		c.i = min(c.i+2, len(c.r))
		if len(ms) == 0 {
			return nil, false
		}
		ms[len(ms)-1] = c.quantified(ms[len(ms)-1]) // it repeats the last one
		return sequence(ms), false
	case 'R':
		c.i++
		return func(s *state, i int, next func(int) bool) bool {
			if i+1 < s.to && s.u[i] == '\r' && s.u[i+1] == '\n' && next(i+2) {
				return true
			}
			if i < s.to && (s.u[i] >= 10 && s.u[i] <= 13 || s.u[i] == 0x85 || s.u[i] == 0x2028 || s.u[i] == 0x2029) {
				return next(i + 1)
			}
			if i >= s.to {
				s.hitEnd = true
			}
			return false
		}, true
	case 'X':
		c.i++ // a character with the marks that follow it
		return func(s *state, i int, next func(int) bool) bool {
			if i >= s.to {
				s.hitEnd = true
				return false
			}
			for i += charCount(codePointAt(s.u[:s.to], i)); i < s.to; {
				r := codePointAt(s.u[:s.to], i)
				if k := charOf(r).kind; k < 6 || k > 8 {
					break
				}
				i += charCount(r)
			}
			return next(i)
		}, true
	case 'k':
		c.i++
		if c.i >= len(c.r) || c.r[c.i] != '<' {
			c.fail("\\k is not followed by '<' for named capturing group", c.i)
		}
		c.i++
		name := c.groupName()
		n := c.names[name]
		if n == 0 {
			c.fail("named capturing group <"+name+"> does not exist", c.i)
		}
		return c.backReference(n), true
	}
	if r >= '1' && r <= '9' {
		n := int(r - '0')
		c.i++
		for c.i < len(c.r) && c.r[c.i] >= '0' && c.r[c.i] <= '9' && n*10+int(c.r[c.i]-'0') <= c.groups {
			n = n*10 + int(c.r[c.i]-'0')
			c.i++
		}
		if n > c.groups {
			return func(*state, int, func(int) bool) bool { return false }, true
		}
		return c.backReference(n), true
	}
	if in := c.shorthand(); in != nil {
		return c.one(in), true
	}
	return c.char(c.escaped()), true
}

// shorthand reads \d, \p{L} and so on; nil if there is none.
func (c *regexParser) shorthand() func(r rune) bool {
	r := c.r[c.i]
	not := func(f func(r rune) bool, neg bool) func(r rune) bool {
		if neg {
			return func(r rune) bool { return !f(r) }
		}
		return f
	}
	uni := c.has(reUnicodeClass)
	switch r {
	case 'd', 'D':
		c.i++
		return not(func(x rune) bool { return x >= '0' && x <= '9' || uni && charOf(x).kind == typeDigit }, r == 'D')
	case 'w', 'W':
		c.i++
		return not(func(x rune) bool {
			return x == '_' || x >= '0' && x <= '9' || x >= 'a' && x <= 'z' || x >= 'A' && x <= 'Z' || uni && isUnicodeWord(x)
		}, r == 'W')
	case 's', 'S':
		c.i++
		return not(func(x rune) bool { return x == ' ' || x >= 9 && x <= 13 || uni && unicode.IsSpace(x) }, r == 'S')
	case 'h', 'H':
		c.i++
		return not(func(x rune) bool {
			return x == ' ' || x == 9 || x == 0xa0 || x == 0x1680 || x == 0x180e || x >= 0x2000 && x <= 0x200a || x == 0x202f || x == 0x205f || x == 0x3000
		}, r == 'H')
	case 'v', 'V':
		c.i++
		return not(func(x rune) bool { return x >= 10 && x <= 13 || x == 0x85 || x == 0x2028 || x == 0x2029 }, r == 'V')
	case 'p', 'P':
		c.i++
		if c.i >= len(c.r) {
			c.fail("Unclosed character family", c.i)
		}
		name := ""
		if c.r[c.i] == '{' {
			end := c.i
			for end < len(c.r) && c.r[end] != '}' {
				end++
			}
			if end >= len(c.r) {
				c.fail("Unclosed character family", len(c.r)-1)
			}
			name = string(c.r[c.i+1 : end])
			c.i = end + 1
			if name == "" {
				c.fail("Empty character family", c.i)
			}
		} else {
			name = string(c.r[c.i])
			c.i++
		}
		f := c.family(name)
		if f == nil {
			c.fail("Unknown character property name {"+strings.TrimPrefix(name, "Is")+"}", c.i)
		}
		return not(f, r == 'P')
	}
	return nil
}

var generalCategories = map[int32]string{0: "Cn", 1: "Lu", 2: "Ll", 3: "Lt", 4: "Lm", 5: "Lo", 6: "Mn", 7: "Me", 8: "Mc", 9: "Nd", 10: "Nl", 11: "No",
	12: "Zs", 13: "Zl", 14: "Zp", 15: "Cc", 16: "Cf", 18: "Co", 19: "Cs", 20: "Pd", 21: "Ps", 22: "Pe", 23: "Pc", 24: "Po", 25: "Sm", 26: "Sc", 27: "Sk", 28: "So", 29: "Pi", 30: "Pf"}

func (c *regexParser) family(name string) func(r rune) bool {
	uni := c.has(reUnicodeClass)
	ascii := func(f func(r rune) bool) func(r rune) bool { return func(r rune) bool { return r < 128 && f(r) } }
	fold := c.has(reIgnoreCase)
	letter := func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }
	digit := func(r rune) bool { return r >= '0' && r <= '9' }
	graph := func(r rune) bool { return r > 32 && r < 127 }
	flag := func(f uint32) func(r rune) bool { return func(r rune) bool { return charOf(r).is(f) } }
	switch name {
	case "Lower":
		if uni {
			return flag(charLower)
		}
		return ascii(func(r rune) bool { return r >= 'a' && r <= 'z' || fold && letter(r) })
	case "Upper":
		if uni {
			return flag(charUpper)
		}
		return ascii(func(r rune) bool { return r >= 'A' && r <= 'Z' || fold && letter(r) })
	case "ASCII":
		return func(r rune) bool { return r < 128 }
	case "Alpha":
		if uni {
			return flag(charAlphabetic)
		}
		return letter
	case "Digit":
		return func(r rune) bool { return digit(r) || uni && charOf(r).kind == typeDigit }
	case "Alnum":
		return func(r rune) bool {
			return letter(r) || digit(r) || uni && (charOf(r).is(charAlphabetic) || charOf(r).kind == typeDigit)
		}
	case "Punct":
		return ascii(func(r rune) bool { return graph(r) && !letter(r) && !digit(r) })
	case "Graph":
		return ascii(graph)
	case "Print":
		return ascii(func(r rune) bool { return graph(r) || r == ' ' })
	case "Blank":
		return func(r rune) bool { return r == ' ' || r == '\t' }
	case "Cntrl":
		return ascii(func(r rune) bool { return r < 32 || r == 127 })
	case "XDigit":
		return ascii(func(r rune) bool { return digit(r) || r|0x20 >= 'a' && r|0x20 <= 'f' })
	case "Space":
		return func(r rune) bool { return r == ' ' || r >= 9 && r <= 13 }
	case "javaLowerCase":
		return flag(charLower)
	case "javaUpperCase":
		return flag(charUpper)
	case "javaWhitespace":
		return flag(charWhitespace)
	case "javaMirrored":
		return flag(charMirrored)
	case "javaAlphabetic", "IsAlphabetic":
		return flag(charAlphabetic)
	case "IsIdeographic", "javaIdeographic":
		return flag(charIdeographic)
	case "IsLetter", "javaLetter":
		return func(r rune) bool { return charOf(r).letter() }
	case "IsLowercase":
		return flag(charLower)
	case "IsUppercase":
		return flag(charUpper)
	case "IsDigit", "javaDigit":
		return func(r rune) bool { return charOf(r).kind == typeDigit }
	case "javaLetterOrDigit":
		return func(r rune) bool { return charOf(r).letter() || charOf(r).kind == typeDigit }
	case "IsPunctuation":
		return func(r rune) bool { return generalCategories[charOf(r).kind][0] == 'P' }
	case "IsWhite_Space":
		return unicode.IsSpace
	case "IsEmoji":
		return flag(charEmoji)
	case "javaSpaceChar":
		return func(r rune) bool { k := charOf(r).kind; return k >= typeSpace && k <= typeSpace+2 }
	case "javaISOControl":
		return func(r rune) bool { return r <= 0x1f || r >= 0x7f && r <= 0x9f }
	case "javaDefined":
		return func(r rune) bool { return charOf(r).kind != 0 }
	case "L1":
		return func(r rune) bool { return r < 256 }
	case "all":
		return func(rune) bool { return true }
	}
	key, value, assigned := strings.Cut(name, "=")
	if assigned {
		switch strings.ToLower(key) {
		case "gc", "general_category":
			name = value
		case "sc", "script":
			name = "Is" + value
		case "blk", "block":
			name = "In" + value
		default:
			return nil
		}
	}
	category := strings.TrimPrefix(name, "Is")
	for _, g := range generalCategories {
		if g == category || g[:1] == category {
			return func(r rune) bool { return strings.HasPrefix(generalCategories[charOf(r).kind], category) }
		}
	}
	if category == "LC" {
		return func(r rune) bool { k := charOf(r).kind; return k >= 1 && k <= 3 }
	}
	if script, ok := strings.CutPrefix(name, "Is"); ok {
		for n, t := range unicode.Scripts {
			if strings.EqualFold(n, script) {
				return func(r rune) bool { return unicode.Is(t, r) }
			}
		}
	}
	if block, ok := strings.CutPrefix(name, "In"); ok {
		key := strings.NewReplacer(" ", "", "_", "", "-", "").Replace(strings.ToLower(block))
		if b, ok := unicodeBlocks[key]; ok {
			return func(r rune) bool { return r >= b[0] && r <= b[1] }
		}
	}
	return nil
}

// unicodeBlocks are those that a pattern is likely to name.
var unicodeBlocks = map[string][2]rune{"basiclatin": {0, 0x7f}, "latin1supplement": {0x80, 0xff}, "latinextendeda": {0x100, 0x17f},
	"latinextendedb": {0x180, 0x24f}, "greek": {0x370, 0x3ff}, "greekandcoptic": {0x370, 0x3ff}, "cyrillic": {0x400, 0x4ff}, "hebrew": {0x590, 0x5ff},
	"arabic": {0x600, 0x6ff}, "devanagari": {0x900, 0x97f}, "thai": {0xe00, 0xe7f}, "generalpunctuation": {0x2000, 0x206f},
	"combiningdiacriticalmarks": {0x300, 0x36f}, "hiragana": {0x3040, 0x309f}, "katakana": {0x30a0, 0x30ff}, "hangulsyllables": {0xac00, 0xd7af},
	"cjkunifiedideographs": {0x4e00, 0x9fff}, "cjksymbolsandpunctuation": {0x3000, 0x303f}, "emoticons": {0x1f600, 0x1f64f},
	"halfwidthandfullwidthforms": {0xff00, 0xffef}, "miscellaneoussymbols": {0x2600, 0x26ff}, "dingbats": {0x2700, 0x27bf}}

// escaped reads a character written with a backslash.
func (c *regexParser) escaped() rune {
	r := c.r[c.i]
	c.i++
	hex := func(n int, what string) rune {
		v := rune(0)
		for range n {
			d := int32(-1)
			if c.i < len(c.r) {
				d = charDigit(c.r[c.i], 16)
			}
			if d < 0 {
				c.fail("Illegal "+what+" escape sequence", c.i)
			}
			v = v<<4 | d
			c.i++
		}
		return v
	}
	switch r {
	case 't':
		return '\t'
	case 'n':
		return '\n'
	case 'r':
		return '\r'
	case 'f':
		return '\f'
	case 'a':
		return 7
	case 'e':
		return 27
	case '0':
		v, n := rune(0), 0
		for ; n < 3 && c.i < len(c.r) && c.r[c.i] >= '0' && c.r[c.i] <= '7' && v*8+c.r[c.i]-'0' <= 0xff; n++ {
			v = v*8 + c.r[c.i] - '0'
			c.i++
		}
		if n == 0 {
			c.fail("Illegal octal escape sequence", c.i)
		}
		return v
	case 'x':
		if c.i < len(c.r) && c.r[c.i] == '{' {
			c.i++
			v, from := rune(0), c.i
			for c.i < len(c.r) && charDigit(c.r[c.i], 16) >= 0 {
				if v = v<<4 | charDigit(c.r[c.i], 16); v > unicode.MaxRune {
					c.fail("Hexadecimal codepoint is too big", c.i)
				}
				c.i++
			}
			if c.i == from || c.i >= len(c.r) || c.r[c.i] != '}' {
				c.fail("Unclosed hexadecimal escape sequence", c.i)
			}
			c.i++
			return v
		}
		return hex(2, "hexadecimal")
	case 'u':
		v := hex(4, "Unicode")
		if v&^0x3ff == 0xd800 && c.i+5 < len(c.r) && c.r[c.i] == '\\' && c.r[c.i+1] == 'u' {
			at := c.i
			c.i += 2
			if w := hex(4, "Unicode"); w&^0x3ff == 0xdc00 {
				return (v-0xd800)<<10 + w - 0xdc00 + 0x10000
			}
			c.i = at
		}
		return v
	case 'c':
		if c.i >= len(c.r) {
			c.fail("Illegal control escape sequence", c.i)
		}
		c.i++
		return c.r[c.i-1] ^ 64
	}
	if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
		c.fail("Illegal/unsupported escape sequence", c.i-1)
	}
	return r
}

// class reads what is within [ and ].
func (c *regexParser) class() func(r rune) bool {
	neg := false
	if c.i < len(c.r) && c.r[c.i] == '^' {
		neg = true
		c.i++
	}
	var in func(r rune) bool // of what was read so far
	var whole func(r rune) bool
	add := func(f func(r rune) bool) {
		if old := in; old != nil {
			in = func(r rune) bool { return old(r) || f(r) }
		} else {
			in = f
		}
	}
	join := func() { // at && or the end
		if whole == nil {
			whole = in
		} else if in != nil {
			a, b := whole, in
			whole = func(r rune) bool { return a(r) && b(r) }
		}
		in = nil
	}
	single := func() (r rune, set func(rune) bool) {
		if c.r[c.i] != '\\' {
			c.i++
			return c.r[c.i-1], nil
		}
		c.i++
		if c.i >= len(c.r) {
			c.fail("Unclosed character class", len(c.r)-1)
		}
		if f := c.shorthand(); f != nil {
			return 0, f
		}
		if c.r[c.i] == 'Q' {
			c.i++
			var all []func(rune) bool
			for c.i < len(c.r) && !(c.r[c.i] == '\\' && c.i+1 < len(c.r) && c.r[c.i+1] == 'E') {
				all = append(all, c.sameAs(c.r[c.i]))
				c.i++
			}
			c.i = min(c.i+2, len(c.r))
			return 0, func(r rune) bool {
				for _, f := range all {
					if f(r) {
						return true
					}
				}
				return false
			}
		}
		return c.escaped(), nil
	}
	first := true
	for ; ; first = false {
		if c.peek() == -1 {
			c.fail("Unclosed character class", len(c.r)-1)
		}
		switch r := c.r[c.i]; {
		case r == ']' && !(first && in == nil):
			c.i++
			join()
			if whole == nil {
				whole = func(rune) bool { return false }
			}
			if neg {
				f := whole
				return func(r rune) bool { return !f(r) }
			}
			return whole
		case r == '[':
			c.i++
			add(c.class())
		case r == '&' && c.i+1 < len(c.r) && c.r[c.i+1] == '&':
			for c.i < len(c.r) && c.r[c.i] == '&' {
				c.i++
			}
			join()
		default:
			lo, set := single()
			if set != nil {
				add(set)
				continue
			}
			if c.i+1 < len(c.r) && c.r[c.i] == '-' && c.r[c.i+1] != ']' && c.r[c.i+1] != '[' {
				c.i++
				hi, set := single()
				if set != nil {
					c.fail("Illegal character range", c.i-1)
				}
				if hi < lo {
					c.fail("Illegal character range", c.i-1)
				}
				fold, uni := c.has(reIgnoreCase), c.has(reUnicodeCase)
				add(func(r rune) bool {
					if r >= lo && r <= hi {
						return true
					}
					if !fold || !uni && r >= 128 {
						return false
					}
					u := toUpper(r)
					l := toLower(u)
					return u >= lo && u <= hi && (uni || u < 128) || l >= lo && l <= hi && (uni || l < 128)
				})
				continue
			}
			add(c.sameAs(lo))
		}
	}
}

// ---- matching --------------------------------------------------------------

// Matcher is the payload of a java.util.regex.Matcher, and of a MatchResult.
type Matcher struct {
	p           *Object // the Pattern
	text        *Object // the CharSequence
	u           []uint16
	from, to    int   // region
	groups      []int // nil while there is no match
	first, last int
	append      int
	transparent bool
	free        bool // without anchoring bounds
	hitEnd      bool
	needEnd     bool
	frozen      bool
}

func (*Matcher) javaKind() string { return "Matcher" }

func (m *Matcher) text0() string {
	last := ""
	if m.groups != nil {
		last, _ = m.group(0)
	}
	return "java.util.regex.Matcher[pattern=" + m.pattern().source + " region=" + strconv.Itoa(m.from) + "," + strconv.Itoa(m.to) + " lastmatch=" + last + "]"
}
func (m *Matcher) cloneWith(c cloner) any {
	cp := *m
	cp.p, cp.text, cp.groups = c.object(m.p), c.object(m.text), append([]int(nil), m.groups...)
	return &cp
}

func (m *Matcher) pattern() *Pattern { return m.p.Value.(*Pattern) }

func newMatcher(p *Object, u []uint16) *Matcher { return &Matcher{p: p, u: u, to: len(u)} }

func (m *Matcher) reset() {
	m.groups, m.last, m.first, m.append = nil, 0, -1, 0
	m.from, m.to = 0, len(m.u)
}

// match tries at i alone. whole says that it has to end at the end of the region.
func (m *Matcher) match(i int, whole bool) bool {
	p := m.pattern()
	s := &state{u: m.u, from: m.from, to: m.to, seeFrom: m.from, seeTo: m.to, anchorFrom: m.from, anchorTo: m.to, last: m.last}
	if m.transparent {
		s.seeFrom, s.seeTo = 0, len(m.u)
	}
	if m.free {
		s.anchorFrom, s.anchorTo = 0, len(m.u)
	}
	if m.last < 0 {
		s.last = i
	}
	return m.run(p, s, i, whole)
}

func (m *Matcher) run(p *Pattern, s *state, i int, whole bool) bool {
	s.groups = make([]int, 2*(p.groups+1))
	for k := range s.groups {
		s.groups[k] = -1
	}
	ok := p.prog(s, i, func(j int) bool {
		if whole && j != s.to {
			return false
		}
		s.groups[0], s.groups[1] = i, j
		return true
	})
	m.hitEnd, m.needEnd = m.hitEnd || s.hitEnd, s.needEnd
	if !ok {
		return false
	}
	m.groups, m.first, m.last = s.groups, i, s.groups[1]
	return true
}

func (m *Matcher) search(from int) bool {
	m.hitEnd, m.needEnd = false, false
	from = max(from, 0)
	prev := m.last
	for i := from; i <= m.to; {
		m.last = prev
		if m.match(i, false) {
			return true
		}
		if i == m.to {
			break
		}
		i += charCount(codePointAt(m.u[:m.to], i))
	}
	m.hitEnd = true
	m.groups, m.first, m.last = nil, -1, prev
	return false
}

// find is Matcher.find.
func (m *Matcher) find() bool {
	next := m.last
	if m.groups != nil && m.groups[0] == m.groups[1] {
		next++
	}
	next = max(next, m.from)
	if next > m.to {
		m.groups = nil
		return false
	}
	return m.search(next)
}

func (m *Matcher) group(n int) (string, bool) {
	if m.groups[2*n] < 0 {
		return "", false
	}
	return JavaString(m.u[m.groups[2*n]:m.groups[2*n+1]]), true
}

// expand writes a replacement with its $1 and ${name}. It returns why it cannot.
func (m *Matcher) expand(r string) (string, *failure) {
	var b strings.Builder
	rs := runesOf(r)
	for i := 0; i < len(rs); i++ {
		switch rs[i] {
		case '\\':
			if i++; i == len(rs) {
				return "", fail(exIllegal, "character to be escaped is missing")
			}
			b.Write(appendRune(nil, rs[i]))
		case '$':
			if i++; i == len(rs) {
				return "", fail(exIllegal, "Illegal group reference: group index is missing")
			}
			n := 0
			if rs[i] == '{' {
				from := i + 1
				for i++; i < len(rs) && rs[i] < 128 && (unicode.IsLetter(rs[i]) || rs[i] >= '0' && rs[i] <= '9'); i++ {
				}
				name := string(rs[from:min(i, len(rs))])
				switch {
				case name == "":
					return "", fail(exIllegal, "named capturing group is missing trailing '}'")
				case i >= len(rs) || rs[i] != '}':
					return "", fail(exIllegal, "named capturing group is missing trailing '}'")
				case name[0] >= '0' && name[0] <= '9':
					return "", fail(exIllegal, "capturing group name {%s} starts with digit character", name)
				}
				if n = m.pattern().names[name]; n == 0 {
					return "", fail(exIllegal, "No group with name {%s}", name)
				}
			} else {
				if rs[i] < '0' || rs[i] > '9' {
					return "", fail(exIllegal, "Illegal group reference")
				}
				n = int(rs[i] - '0')
				count := len(m.groups)/2 - 1
				if n > count {
					return "", fail("java/lang/IndexOutOfBoundsException", "No group %d", n)
				}
				for i+1 < len(rs) && rs[i+1] >= '0' && rs[i+1] <= '9' && n*10+int(rs[i+1]-'0') <= count {
					i++
					n = n*10 + int(rs[i]-'0')
				}
			}
			s, _ := m.group(n)
			b.WriteString(s)
		default:
			b.Write(appendRune(nil, rs[i]))
		}
	}
	return b.String(), nil
}

// replace is replaceAll, or replaceFirst.
func (m *Matcher) replace(r string, all bool) (string, *failure) {
	m.reset()
	var out []byte
	at := 0
	for m.find() {
		s, err := m.expand(r)
		if err != nil {
			return "", err
		}
		out = append(append(out, JavaString(m.u[at:m.groups[0]])...), s...)
		at = m.groups[1]
		if !all {
			break
		}
	}
	return JavaString(units(string(append(out, JavaString(m.u[at:])...)))), nil
}

// split is Pattern.split.
func (m *Matcher) split(limit int, keep bool) []string {
	var out []string
	at := 0
	n := 0
	for m.find() {
		a, b := m.groups[0], m.groups[1]
		if limit > 0 && n == limit-1 {
			break
		}
		if a == 0 && b == 0 { // no empty string before a match of nothing
			continue
		}
		out = append(out, JavaString(m.u[at:a]))
		if keep {
			out = append(out, JavaString(m.u[a:b]))
		}
		at = b
		n++
	}
	if n == 0 {
		return []string{JavaString(m.u)}
	}
	out = append(out, JavaString(m.u[at:]))
	if limit == 0 {
		for len(out) > 0 && out[len(out)-1] == "" {
			out = out[:len(out)-1]
		}
	}
	return out
}

// limited runs f, which may take a pattern that never ends; then there is no answer.
func (c *call) limited(f func() any) (r any) {
	defer func() {
		if e := recover(); e != nil {
			if _, long := e.(tooLong); !long {
				panic(e)
			}
			c.unknown = true
		}
	}()
	return f()
}

// patternOf compiles, or throws.
func (c *call) patternOf(s string, flags int) *Object {
	if c.threw() {
		return nil
	}
	p, err := compilePattern(s, flags)
	if err != nil {
		c.throwf("java/util/regex/PatternSyntaxException", "%s", err.message())
		return nil
	}
	return c.vm.object("java/util/regex/Pattern", p)
}

func quotePattern(s string) string {
	if !strings.Contains(s, `\E`) {
		return `\Q` + s + `\E`
	}
	return `\Q` + strings.ReplaceAll(s, `\E`, `\E\\E\Q`) + `\E`
}

func init() {
	const (
		S  = "Ljava/lang/String;"
		CS = "Ljava/lang/CharSequence;"
		P  = "Ljava/util/regex/Pattern;"
		M  = "Ljava/util/regex/Matcher;"
		MR = "Ljava/util/regex/MatchResult;"
	)
	matcherOf := func(c *call, p *Object, text *Object) *Matcher {
		s, ok := textOf(text)
		if !ok {
			c.unknown = true
			return newMatcher(p, nil)
		}
		m := newMatcher(p, units(s))
		m.text, m.first = text, -1
		return m
	}
	arg := func(c *call, i int) *Object {
		if c.obj(i) == nil {
			c.null = true
			return c.vm.str("")
		}
		return c.obj(i)
	}
	pat := func(c *call) *Pattern { return c.recv.Value.(*Pattern) }
	split := func(keep bool) javaFunc {
		return func(c *call) any {
			m, limit := matcherOf(c, c.recv, arg(c, 0)), 0
			if c.args.Len() > 1 {
				limit = c.int(1)
			}
			if c.threw() {
				return nil
			}
			return c.limited(func() any { return c.vm.stringArray(m.split(limit, keep)) })
		}
	}
	defineStatic("java/util/regex/Pattern", map[string]javaFunc{
		"compile(" + S + ")" + P: func(c *call) any { return c.patternOf(c.str(0), 0) },
		"compile(" + S + "I)" + P: func(c *call) any {
			if c.int(1)&^0x1ff != 0 {
				return c.throwf(exIllegal, "Unknown flag 0x%x", c.int(1))
			}
			return c.patternOf(c.str(0), c.int(1))
		},
		"matches(" + S + CS + ")Z": func(c *call) any {
			p := c.patternOf(c.str(0), 0)
			if c.threw() {
				return nil
			}
			m := matcherOf(c, p, arg(c, 1))
			return c.limited(func() any { return m.match(0, true) })
		},
		"quote(" + S + ")" + S: func(c *call) any { return c.vm.str(quotePattern(c.str(0))) },
	})
	names := func(c *call, p *Pattern) any {
		m := newMap(c.vm, "java/util/HashMap")
		for n := 1; n <= p.groups; n++ {
			for name, i := range p.names {
				if i == n {
					m.put(c.vm.str(name), NewBox(c.vm, int32(i)))
				}
			}
		}
		m.readOnly = true
		return c.vm.object("java/util/Map", m)
	}
	define("Pattern", map[string]javaFunc{
		"pattern()" + S:                         func(c *call) any { return c.vm.str(pat(c).source) },
		"flags()I":                              func(c *call) any { return int32(pat(c).flags) },
		"hashCode()I":                           func(c *call) any { return c.vm.identityHash(c.recv) },
		"matcher(" + CS + ")" + M:               func(c *call) any { return c.vm.object("java/util/regex/Matcher", matcherOf(c, c.recv, arg(c, 0))) },
		"split(" + CS + ")[" + S:                split(false),
		"split(" + CS + "I)[" + S:               split(false),
		"splitWithDelimiters(" + CS + "I)[" + S: split(true),
		"namedGroups()Ljava/util/Map;":          func(c *call) any { return names(c, pat(c)) },
	})

	mt := func(c *call) *Matcher { return c.recv.Value.(*Matcher) }
	statics["java/util/regex/Matcher->quoteReplacement("+S+")"+S] = func(c *call) any {
		return c.vm.str(strings.NewReplacer(`\`, `\\`, `$`, `\$`).Replace(c.str(0)))
	}
	// of finds the group that a method asks for, by number or by name.
	of := func(f func(c *call, m *Matcher, n int) any) func(kind string) javaFunc {
		return func(kind string) javaFunc {
			return func(c *call) any {
				m, n := mt(c), 0
				if kind == "I" {
					n = c.int(0)
				}
				if kind == S {
					if c.obj(0) == nil {
						return c.throwf("java/lang/NullPointerException", "Group name")
					}
				}
				if m.groups == nil {
					return c.throwf(exIllegalState, "No match found")
				}
				if kind == S {
					if n = m.pattern().names[c.str(0)]; n == 0 {
						return c.throwf(exIllegal, "No group with name <%s>", c.str(0))
					}
				}
				if n < 0 || n >= len(m.groups)/2 {
					return c.throwf("java/lang/IndexOutOfBoundsException", "No group %d", n)
				}
				return f(c, m, n)
			}
		}
	}
	start := of(func(_ *call, m *Matcher, n int) any { return int32(m.groups[2*n]) })
	end := of(func(_ *call, m *Matcher, n int) any { return int32(m.groups[2*n+1]) })
	group := of(func(c *call, m *Matcher, n int) any {
		if s, ok := m.group(n); ok {
			return c.vm.str(s)
		}
		return nil
	})
	table := map[string]javaFunc{}
	for _, kind := range []string{"", "I", S} {
		table["start("+kind+")I"], table["end("+kind+")I"], table["group("+kind+")"+S] = start(kind), end(kind), group(kind)
	}
	define("Matcher", table)
	replace := func(all bool) javaFunc {
		return func(c *call) any {
			if c.obj(0) == nil {
				c.null = true
				return nil
			}
			r := c.str(0)
			return c.limited(func() any {
				s, err := mt(c).replace(r, all)
				if err != nil {
					return c.throwf(err.class, "%s", err.Error())
				}
				return c.vm.str(s)
			})
		}
	}
	into := func(tail bool) javaFunc {
		return func(c *call) any {
			m := mt(c)
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			t, ok := o.Value.(*Text)
			if c.unknown = !ok; !ok {
				return nil
			}
			if tail {
				t.add(JavaString(m.u[m.append:]))
				return o
			}
			if m.groups == nil {
				return c.throwf(exIllegalState, "No match available")
			}
			s := c.str(1)
			if c.threw() {
				return nil
			}
			r, err := m.expand(s)
			if err != nil {
				return c.throwf(err.class, "%s", err.Error())
			}
			t.add(JavaString(m.u[m.append:m.groups[0]]) + r)
			m.append = m.groups[1]
			return c.recv
		}
	}
	flag := func(f func(m *Matcher) *bool, flip bool) (get, set javaFunc) {
		return func(c *call) any { return *f(mt(c)) != flip }, func(c *call) any { *f(mt(c)) = c.args.GetBooleanArg(0) != flip; return c.recv }
	}
	hasTransparent, useTransparent := flag(func(m *Matcher) *bool { return &m.transparent }, false)
	hasAnchoring, useAnchoring := flag(func(m *Matcher) *bool { return &m.free }, true)
	from := func(whole bool) javaFunc {
		return func(c *call) any {
			m := mt(c)
			return c.limited(func() any {
				m.hitEnd, m.needEnd = false, false
				last := m.last
				m.last = -1
				ok := m.match(m.from, whole)
				if !ok {
					m.groups, m.first, m.last = nil, -1, last
				}
				return ok
			})
		}
	}
	define("Matcher", map[string]javaFunc{
		"pattern()" + P: func(c *call) any { return mt(c).p },
		"groupCount()I": func(c *call) any { return int32(mt(c).pattern().groups) },
		"hasMatch()Z":   func(c *call) any { return mt(c).groups != nil },
		"matches()Z":    from(true),
		"lookingAt()Z":  from(false),
		"find()Z":       func(c *call) any { return c.limited(func() any { return mt(c).find() }) },
		"find(I)Z": func(c *call) any {
			m, i := mt(c), c.int(0)
			if i < 0 || i > len(m.u) {
				return c.throwf("java/lang/IndexOutOfBoundsException", "Illegal start index")
			}
			m.reset()
			return c.limited(func() any { return m.search(i) })
		},
		"reset()" + M: func(c *call) any { mt(c).reset(); return c.recv },
		"reset(" + CS + ")" + M: func(c *call) any {
			s := c.str(0)
			if c.threw() {
				return nil
			}
			mt(c).text, mt(c).u = c.obj(0), units(s)
			mt(c).reset()
			return c.recv
		},
		"toMatchResult()" + MR: func(c *call) any {
			m := *mt(c)
			m.groups = append([]int(nil), m.groups...)
			m.frozen = true
			return c.vm.object("java/util/regex/MatchResult", &m)
		},
		"usePattern(" + P + ")" + M: func(c *call) any {
			o := c.obj(0)
			if o == nil {
				return c.throwf(exIllegal, "Pattern cannot be null")
			}
			if _, ok := o.Value.(*Pattern); !ok {
				c.unknown = true
				return nil
			}
			mt(c).p, mt(c).groups = o, nil
			return c.recv
		},
		"replaceAll(" + S + ")" + S:                                      replace(true),
		"replaceFirst(" + S + ")" + S:                                    replace(false),
		"appendReplacement(Ljava/lang/StringBuffer;" + S + ")" + M:       into(false),
		"appendReplacement(Ljava/lang/StringBuilder;" + S + ")" + M:      into(false),
		"appendTail(Ljava/lang/StringBuffer;)Ljava/lang/StringBuffer;":   into(true),
		"appendTail(Ljava/lang/StringBuilder;)Ljava/lang/StringBuilder;": into(true),
		"region(II)" + M: func(c *call) any {
			m, a, b := mt(c), c.int(0), c.int(1)
			switch {
			case a < 0 || a > len(m.u):
				return c.throwf("java/lang/IndexOutOfBoundsException", "start")
			case b < 0 || b > len(m.u):
				return c.throwf("java/lang/IndexOutOfBoundsException", "end")
			case a > b:
				return c.throwf("java/lang/IndexOutOfBoundsException", "start > end")
			}
			m.reset()
			m.from, m.to = a, b
			return c.recv
		},
		"regionStart()I":               func(c *call) any { return int32(mt(c).from) },
		"regionEnd()I":                 func(c *call) any { return int32(mt(c).to) },
		"hasTransparentBounds()Z":      hasTransparent,
		"useTransparentBounds(Z)" + M:  useTransparent,
		"hasAnchoringBounds()Z":        hasAnchoring,
		"useAnchoringBounds(Z)" + M:    useAnchoring,
		"hitEnd()Z":                    func(c *call) any { return mt(c).hitEnd },
		"requireEnd()Z":                func(c *call) any { return mt(c).needEnd },
		"namedGroups()Ljava/util/Map;": func(c *call) any { return names(c, mt(c).pattern()) },
	})

	// ---- the methods of String that take a pattern
	str := func(f func(c *call, m *Matcher) any) javaFunc {
		return func(c *call) any {
			p := c.patternOf(c.str(0), 0)
			if c.threw() {
				return nil
			}
			m := matcherOf(c, p, c.recv)
			return c.limited(func() any { return f(c, m) })
		}
	}
	replaced := func(all bool) javaFunc {
		return str(func(c *call, m *Matcher) any {
			if c.obj(1) == nil {
				c.null = true
				return nil
			}
			s, err := m.replace(c.str(1), all)
			if err != nil {
				return c.throwf(err.class, "%s", err.Error())
			}
			return c.vm.str(s)
		})
	}
	define("String", map[string]javaFunc{
		"matches(" + S + ")Z":                  str(func(_ *call, m *Matcher) any { return m.match(0, true) }),
		"split(" + S + ")[" + S:                str(func(c *call, m *Matcher) any { return c.vm.stringArray(m.split(0, false)) }),
		"split(" + S + "I)[" + S:               str(func(c *call, m *Matcher) any { return c.vm.stringArray(m.split(c.int(1), false)) }),
		"splitWithDelimiters(" + S + "I)[" + S: str(func(c *call, m *Matcher) any { return c.vm.stringArray(m.split(c.int(1), true)) }),
		"replaceAll(" + S + S + ")" + S:        replaced(true),
		"replaceFirst(" + S + S + ")" + S:      replaced(false),
	})
}
