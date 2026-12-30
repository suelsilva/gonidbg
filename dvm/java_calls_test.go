package dvm

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// recording makes the calls that testdata/Record.java wrote again, on this library.
type recording struct {
	vm   *VM
	objs map[int]*Object
	made map[int]string // which method returned it
	line int            // of the session
	at   int            // of the file
	bad  map[int]bool   // the lines that do not agree

	checked    int
	unanswered map[string]int
	wrong      map[string][]string // by method
	total      map[string]int
}

func (r *recording) value(s string) (raw uint64, ok bool) {
	box := func(o *Object) uint64 { return uint64(uint32(r.vm.Box(o))) }
	if s == "n" {
		return 0, true
	}
	switch s[0] {
	case '#':
		n, _ := strconv.Atoi(s[1:])
		o := r.objs[n]
		return box(o), o != nil
	case '"':
		return box(r.vm.str(unescape(s))), true
	case 'Z', 'C', 'S', 'B', 'I', 'J':
		n, err := strconv.ParseInt(s[1:], 10, 64)
		return uint64(n), err == nil
	case 'F', 'D':
		if s[1:] == "nan" {
			if s[0] == 'F' {
				return uint64(math.Float32bits(float32(math.NaN()))), true
			}
			return 0x7ff8000000000000, true
		}
		n, err := strconv.ParseUint(s[1:], 16, 64)
		return n, err == nil
	}
	return 0, false
}

// boxed is value for a parameter of an object type.
func (r *recording) boxed(s string) (uint64, bool) {
	raw, ok := r.value(s)
	if !ok || s == "n" || s[0] == '#' || s[0] == '"' {
		return raw, ok
	}
	c := &call{vm: r.vm, args: NewVaList(r.vm, []uint64{raw})}
	return uint64(uint32(r.vm.Box(NewBox(r.vm, primitives[s[:1]](c, 0))))), true
}

func unescape(s string) string {
	s = s[1 : len(s)-1]
	var u []uint16
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' {
			n, _ := strconv.ParseUint(s[i+2:i+6], 16, 16)
			u = append(u, uint16(n))
			i += 5
		} else {
			u = append(u, uint16(s[i]))
		}
	}
	return JavaString(u)
}

func escape(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, u := range JavaChars(s) {
		if u < 32 || u > 126 || u == '\\' || u == ';' || u == '"' {
			fmt.Fprintf(&b, "\\u%04x", u)
		} else {
			b.WriteByte(byte(u))
		}
	}
	return b.String() + `"`
}

// show writes a result as Record.java does.
func (r *recording) show(v any) string {
	list := func(desc string, n int, at func(i int) any) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = r.show(at(i))
		}
		return "[" + desc + strings.Join(parts, ",") + "]"
	}
	switch x := v.(type) {
	case nil:
		return "n"
	case bool:
		if x {
			return "Z1"
		}
		return "Z0"
	case int8:
		return fmt.Sprint("B", x)
	case int16:
		return fmt.Sprint("S", x)
	case uint16:
		return fmt.Sprint("C", x)
	case int32:
		return fmt.Sprint("I", x)
	case int64:
		return fmt.Sprint("J", x)
	case float32:
		if x != x {
			return "Fnan"
		}
		return fmt.Sprintf("F%x", math.Float32bits(x))
	case float64:
		if x != x {
			return "Dnan"
		}
		return fmt.Sprintf("D%x", math.Float64bits(x))
	case string:
		return escape(x)
	case []byte:
		return list("B", len(x), func(i int) any { return int8(x[i]) })
	case []bool:
		return list("Z", len(x), func(i int) any { return x[i] })
	case []uint16:
		return list("C", len(x), func(i int) any { return x[i] })
	case []int16:
		return list("S", len(x), func(i int) any { return x[i] })
	case []int32:
		return list("I", len(x), func(i int) any { return x[i] })
	case []int64:
		return list("J", len(x), func(i int) any { return x[i] })
	case []float32:
		return list("F", len(x), func(i int) any { return x[i] })
	case []float64:
		return list("D", len(x), func(i int) any { return x[i] })
	case *Class:
		return "class " + strings.ReplaceAll(x.Name, "/", ".")
	case *Object:
		if x == nil {
			return "n"
		}
		switch y := x.Value.(type) {
		case []*Object:
			return list(strings.TrimPrefix(x.Class.Name, "["), len(y), func(i int) any { return y[i] })
		case string, bool, int8, int16, uint16, int32, int64, float32, float64, *Class,
			[]byte, []bool, []uint16, []int16, []int32, []int64, []float32, []float64:
			return r.show(y)
		}
		if b := nioOf(x); b != nil {
			s := fmt.Sprintf("N%d/%d/%d", b.pos, b.limit, b.cap)
			for i := 0; b.cap <= 64 && i < b.cap; i++ {
				s += "," + r.show(b.get(r.vm, i))
			}
			return s
		}
		return "~" + escape(r.vm.text(x))
	}
	return fmt.Sprintf("<%T>", v)
}

// same compares, where "?" is something that Record.java could not write.
func same(got, want string) bool {
	if want == "?" || got == want {
		return true
	}
	if strings.Contains(want, "?") && strings.HasPrefix(want, "[") {
		a, b := strings.Split(got, ","), strings.Split(want, ",")
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if !strings.Contains(b[i], "?") && a[i] != b[i] {
				return false
			}
		}
		return true
	}
	return false
}

var fdlibm = strings.Fields("sin cos tan asin acos atan atan2 exp log log10 cbrt sinh cosh tanh hypot expm1 log1p pow")

func (r *recording) do(line string) {
	f := strings.Split(line, "\t")
	recvName, sig, argText, want := f[0], f[1], f[2], f[3]
	at := r.line
	r.line++
	r.made[at] = sig
	bad := func(format string, a ...any) {
		r.bad[r.at] = true
		if recvName != "-" {
			n, _ := strconv.Atoi(recvName[1:])
			format = "line " + strconv.Itoa(r.at) + " " + format + " {of " + strings.ReplaceAll(r.made[n], "%", "%%") + "}"
		}
		r.wrong[sig] = append(r.wrong[sig], fmt.Sprintf(format, a...))
	}
	if argText == "" && strings.HasPrefix(want, "#[") && sig == "new" || sig == "new" { // an array
		r.objs[at] = r.array(want[1:])
		return
	}
	var recv *Object
	if recvName != "-" {
		n, _ := strconv.Atoi(recvName[1:])
		if recv = r.objs[n]; recv == nil {
			return // of a call that is not answered
		}
	}
	params := splitArgs(sig[strings.IndexByte(sig, '(')+1 : strings.LastIndexByte(sig, ')')])
	var raw []uint64
	var texts []string
	if argText != "" {
		texts = strings.Split(argText, ";")
	}
	for i, t := range texts {
		get := r.value
		if len(params[i]) > 1 {
			get = r.boxed
		}
		v, ok := get(t)
		if !ok {
			return
		}
		raw = append(raw, v)
	}
	r.total[sig]++
	var result any
	var ok bool
	reply := r.vm.Ask(func() {
		if strings.Contains(sig, "-><init>") {
			class, _, _ := strings.Cut(sig, "->")
			var o *Object
			if o, ok = r.vm.NewJava(r.vm.ResolveClass(class), sig, NewVaList(r.vm, raw)); o != nil {
				result = o
			}
		} else {
			result, ok = r.vm.CallJava(recv, sig, NewVaList(r.vm, raw))
		}
	})
	if !ok && reply.Thrown == nil {
		r.unanswered[sig]++
		return
	}
	r.checked++
	if t := reply.Thrown; t != nil {
		got := "!" + strings.ReplaceAll(t.Class.Name, "/", ".")
		class, message, _ := strings.Cut(want, ": ")
		if got != class {
			bad("(%s) on %s threw %s %q, want %s", argText, r.show(recv), got, t.Value.(Exception).Message, want)
		}
		if recv != nil && f[4] != "" {
			if got := r.show(recv); !same(got, f[4]) {
				bad("(%s) throws and leaves %s, want %s", argText, got, f[4])
				n, _ := strconv.Atoi(recvName[1:])
				delete(r.objs, n)
			}
		}
		if m := t.Value.(Exception).Message; os.Getenv("MESSAGES") != "" && got == class && m != unescape(message) && !(m == "" && message == `"null"`) {
			bad("(%s) says %q, want %s", argText, m, message)
		}
		return
	}
	switch {
	case strings.HasPrefix(want, "!"):
		bad("(%s) on %s = %s, want %s", argText, r.show(recv), r.show(result), want)
		return
	case want == "V":
	case want == "this":
		if result != any(recv) && !(strings.HasPrefix(sig, "java/math/") && r.show(result) == r.show(recv)) {
			bad("(%s) = %s, want the object itself", argText, r.show(result))
		}
	case want[0] == '#':
		o, isObject := result.(*Object)
		if !isObject || o == nil {
			bad("(%s) = %s, want %s", argText, r.show(result), want)
			return
		}
		r.objs[at] = o
		if got := r.show(o); !same(got, want[1:]) {
			delete(r.objs, at)
			bad("(%s) on %s = %s, want %s", argText, r.show(recv), got, want[1:])
		}
	default:
		if got := r.show(result); got != want && !r.near(sig, result, want) {
			bad("(%s) on %s = %s, want %s", argText, r.show(recv), got, want)
		}
	}
	if recv != nil && f[4] != "" {
		if got := r.show(recv); !same(got, f[4]) {
			bad("(%s) leaves %s, want %s", argText, got, f[4])
			n, _ := strconv.Atoi(recvName[1:])
			delete(r.objs, n) // the calls that follow would only repeat it
		}
	}
	var after []string
	if len(f) > 5 {
		after = f[5:]
	}
	seen := map[string]bool{recvName: true}
	for _, t := range texts { // the other objects it was given
		if t[0] == '#' && !seen[t] && len(after) > 0 {
			n, _ := strconv.Atoi(t[1:])
			if got := r.show(r.objs[n]); !same(got, after[0]) {
				bad("(%s) leaves %s as %s, want %s", argText, t, got, after[0])
				delete(r.objs, n)
			}
			after = after[1:]
		}
	}
}

// near allows Math, unlike StrictMath, the last bit: a PC's has its own instructions.
func (r *recording) near(sig string, got any, want string) bool {
	name := strings.TrimPrefix(sig, "java/lang/Math->")
	v, ok := got.(float64)
	if name == sig || !ok {
		return false
	}
	for _, f := range fdlibm {
		if strings.HasPrefix(name, f+"(") {
			w, _ := r.value(want)
			d := int64(math.Float64bits(v)) - int64(w)
			return d >= -1 && d <= 1
		}
	}
	return false
}

func (r *recording) array(s string) *Object {
	s = s[1 : len(s)-1]
	class := s[:1]
	if s[0] == 'L' {
		class = s[:strings.IndexByte(s, ';')+1]
	} else if s[0] == '[' {
		return nil
	}
	var items []string
	if rest := s[len(class):]; rest != "" {
		items = strings.Split(rest, ",")
	}
	if class[0] == 'L' {
		out := make([]*Object, len(items))
		for i, t := range items {
			raw, ok := r.boxed(t)
			if !ok {
				return nil
			}
			out[i] = r.vm.Deref(Ref(raw))
		}
		return r.vm.object("["+class, out)
	}
	return r.vm.object("["+class, primitiveArray(class, len(items), func(i int) any {
		raw, _ := r.value(items[i])
		return primitives[class](&call{vm: r.vm, args: NewVaList(r.vm, []uint64{raw})}, 0)
	}))
}

func replayCalls(t *testing.T, name string, api int) *recording {
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	var in io.Reader = bytes.NewReader(b)
	if strings.HasSuffix(name, ".gz") {
		if in, err = gzip.NewReader(in); err != nil {
			t.Fatal(err)
		}
	}
	r := &recording{bad: map[int]bool{}, unanswered: map[string]int{}, wrong: map[string][]string{}, total: map[string]int{}}
	s := bufio.NewScanner(in)
	s.Buffer(nil, 1<<20)
	for s.Scan() {
		r.at++
		if s.Text() == "=" {
			r.vm, r.objs, r.made, r.line = NewVM(), map[int]*Object{}, map[int]string{}, 0
			r.vm.SetHost(Host{API: api})
			continue
		}
		func() {
			defer func() {
				if e := recover(); e != nil {
					t.Errorf("%s: panic: %v", s.Text(), e)
					if os.Getenv("STACK") != "" {
						panic(e)
					}
				}
			}()
			r.do(s.Text())
		}()
	}
	return r
}

func (r *recording) report(t *testing.T, each int) {
	var sigs []string
	n := 0
	for sig, w := range r.wrong {
		sigs = append(sigs, sig)
		n += len(w)
	}
	sort.Strings(sigs)
	for _, sig := range sigs {
		w := r.wrong[sig]
		for _, line := range w[:min(len(w), each)] {
			t.Errorf("%s %s [%d of %d]", sig, line, len(w), r.total[sig])
		}
	}
	t.Logf("%d calls agree, %d do not; %d methods answer, %d do not", r.checked-n, n, len(r.total)-len(r.unanswered), len(r.unanswered))
}

// The recordings are of a JVM. Where Android does otherwise, and in what a program has no
// use for (two readers that take turns on one stream, a Deflater after its end), the lines
// are in java_calls_known.txt.
func TestCallsAsJVM(t *testing.T) {
	b, err := os.ReadFile("testdata/java_calls_known.txt")
	if err != nil {
		t.Fatal(err)
	}
	known := map[string]bool{}
	for _, f := range strings.Fields(string(b)) {
		known[f] = true
	}
	files, _ := filepath.Glob("testdata/calls/*.gz")
	if len(files) < 5 {
		t.Fatalf("only %d recordings", len(files))
	}
	var lines []string
	for _, name := range files {
		short := strings.TrimSuffix(filepath.Base(name), ".gz")
		t.Run(short, func(t *testing.T) {
			r := replayCalls(t, name, 34)
			if r.checked < 1000 {
				t.Errorf("only %d calls", r.checked)
			}
			for n := range r.bad {
				id := fmt.Sprintf("%s:%d", short, n)
				lines = append(lines, id)
				if !known[id] {
					t.Errorf("%s is new", id)
				}
			}
			if t.Failed() {
				r.report(t, 1)
			}
			replayCalls(t, name, 23) // nothing has to agree, but nothing may break
		})
	}
	if out := os.Getenv("KNOWN"); out != "" {
		sort.Strings(lines)
		_ = os.WriteFile(out, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
	}
}

// The calls of another recording, while working on the library:
// CALLS=file go test -run Recorded ./dvm
func TestRecordedCalls(t *testing.T) {
	name := os.Getenv("CALLS")
	if name == "" {
		t.Skip("no CALLS")
	}
	r := replayCalls(t, name, 34)
	r.report(t, 1)
	var sigs []string
	for sig, n := range r.unanswered {
		sigs = append(sigs, fmt.Sprintf("%s (%d of %d)", sig, n, r.total[sig]))
	}
	sort.Strings(sigs)
	t.Logf("no answer:\n%s", strings.Join(sigs, "\n"))
}
