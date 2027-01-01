package sotrace

import (
	"errors"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/suelsilva/gonidbg/emulator"
)

// TestRandomPrograms gera programas em C ao acaso, compila cada um de formas diferentes e confere, pedido a pedido, se o
// sotrace viu exatamente o que o programa faz. O que se espera vem de interpretar o programa aqui, sem emulador.
//
// Precisa do NDK. Para uma busca maior: go test -run TestRandomPrograms -programas 300 -primeiro 1000

var (
	randomCount = flag.Int("programas", 6, "quantos programas TestRandomPrograms gera")
	randomFirst = flag.Int64("primeiro", 0, "semente do primeiro programa")
)

const mod = 9973

type node struct {
	op   string
	n    int
	a, b []node
}

type function struct {
	body []node
	last node // a última coisa que faz: com otimização, vira um desvio
}

type expected struct{ name, args, result string } // args e result vazios não são conferidos

type simulation struct {
	funcs  []function
	events []*expected
	steps  int
	buf    int // o que há em buf[0]; ext_fill só "grava" quando muda
}

var errTooLong = errors.New("programa longo demais")

func randomBody(r *rand.Rand, i, n, depth int) []node {
	var out []node
	for range 1 + r.Intn(4) {
		later := i + 1
		if later < n {
			later += r.Intn(n - later)
		}
		calls, nest := later < n, depth < 2
		switch k := r.Intn(100); {
		case k < 18:
			out = append(out, node{op: "add", n: r.Intn(100)})
		case k < 30:
			out = append(out, node{op: "atoi", n: r.Intn(mod)})
		case k < 40:
			out = append(out, node{op: "fill"})
		case k < 46:
			out = append(out, node{op: "svc"})
		case k < 54:
			out = append(out, node{op: "jni", n: 1 + r.Intn(9)})
		case k < 60:
			out = append(out, node{op: "sym", n: r.Intn(100)})
		case k < 84 && calls:
			ops := []string{"call", "ptr", "apply", "twice", "qsort", "jump", "thread"}
			if depth > 0 {
				ops = ops[:6]
			}
			out = append(out, node{op: ops[r.Intn(len(ops))], n: later})
		case k < 92 && nest:
			out = append(out, node{op: "if", a: randomBody(r, i, n, depth+1), b: randomBody(r, i, n, depth+1)})
		case nest:
			out = append(out, node{op: "loop", n: 1 + r.Intn(3), a: randomBody(r, i, n, depth+1)})
		}
	}
	return out
}

func randomLast(r *rand.Rand, i, n int) node {
	later := i + 1
	if later >= n {
		return node{op: []string{"return", "add", "atoi"}[r.Intn(3)], n: r.Intn(100)}
	}
	later += r.Intn(n - later)
	return []node{{op: "return"}, {op: "add", n: r.Intn(100)}, {op: "atoi", n: r.Intn(100)}, {op: "apply", n: later}, {op: "call", n: later}}[r.Intn(5)]
}

var statements = map[string]string{
	"add": "v = ext_add(v, %d) %% MOD;", "sym": "v = by_symbol(v, %d) %% MOD;", "atoi": `v = (v + atoi("%d")) %% MOD;`,
	"fill": "ext_fill(buf, v); v = (v + buf[0]) %% MOD;", "svc": "v = (v + direct_getpid()) %% MOD;",
	"jni":  "v = (v + (*env)->GetArrayLength(env, (*env)->NewIntArray(env, %d))) %% MOD;",
	"call": "v = f%d(v) %% MOD;", "ptr": "v = table[%d](v) %% MOD;", "apply": "v = ext_apply(f%d, v) %% MOD;", "twice": "v = ext_twice(f%d, v) %% MOD;",
	"qsort":  "compared = f%d; { int q[2] = {v, v + 1}; qsort(q, 2, 4, compare); v = (v + q[0]) %% MOD; }",
	"jump":   "v = jump_out(f%d, v) %% MOD;",
	"thread": "{ pthread_t h; int x = v; threaded = f%d; pthread_create(&h, 0, routine, &x); pthread_join(h, 0); v = x %% MOD; }",
}

const prelude = `#include <dlfcn.h>
#include <jni.h>
#include <pthread.h>
#include <setjmp.h>
#include <stdlib.h>
#define MOD 9973
typedef int (*fn)(int);
int ext_add(int, int); int ext_apply(fn, int); int ext_twice(fn, int); void ext_fill(char *, int);
static JNIEnv *env; static char buf[16]; static int (*by_symbol)(int, int);
static volatile int keep; static fn volatile compared, threaded; static jmp_buf jb; static volatile int jumped;
static inline int direct_getpid(void) {
#ifdef __arm__
    register int r __asm__("r0") = 0;
    __asm__ volatile("push {r7}\n mov r7, #20\n svc #0\n pop {r7}" : "+r"(r) :: "memory");
    return r;
#else
    register long n __asm__("x8") = 172, r __asm__("x0") = 0;
    __asm__ volatile("svc #0" : "+r"(r) : "r"(n) : "memory");
    return r;
#endif
}
static int compare(const void *a, const void *b) { compared(*(const int *)a); return *(const int *)a - *(const int *)b; }
static int leave(int v) { longjmp(jb, 1); return v; }
__attribute__((noinline)) static int jump_out(fn f, int v) {
    for (volatile int i = 0; i < 2; i++)
        if (!setjmp(jb)) jumped = ext_apply(i ? f : leave, v);
    return v + 1;
}
static void *routine(void *p) { *(int *)p = threaded(*(int *)p); return 0; }
`

const externals = `typedef int (*fn)(int);
int ext_add(int a, int b) { return a + b; }
int ext_apply(fn f, int v) { return f(v) + 1; }
int ext_twice(fn f, int v) { return f(f(v)); }
void ext_fill(char *out, int v) { out[0] = (char)(v % 100 + 1); }
`

func emit(b *strings.Builder, body []node, depth int) {
	for _, s := range body {
		switch s.op {
		case "if":
			b.WriteString("if (v & 1) {\n")
			emit(b, s.a, depth+1)
			b.WriteString("} else {\n")
			emit(b, s.b, depth+1)
			b.WriteString("}\n")
		case "loop":
			fmt.Fprintf(b, "for (int i%d = 0; i%d < %d; i%d++) {\n", depth, depth, s.n, depth)
			emit(b, s.a, depth+1)
			b.WriteString("}\n")
		default:
			text := statements[s.op]
			text = strings.NewReplacer("%d", fmt.Sprint(s.n), "%%", "%").Replace(text)
			b.WriteString(text + " keep = v;\n")
		}
	}
}

func source(funcs []function) string {
	b := &strings.Builder{}
	b.WriteString(prelude)
	for i := range funcs {
		fmt.Fprintf(b, "static int f%d(int);\n", i)
	}
	fmt.Fprintf(b, "static fn volatile table[%d];\n", len(funcs))
	for i, f := range funcs {
		attr := ""
		if i%2 == 1 {
			attr = "__attribute__((noinline)) "
		}
		fmt.Fprintf(b, "%sstatic int f%d(int v) {\n", attr, i)
		emit(b, f.body, 0)
		last := map[string]string{"return": "v", "add": "ext_add(v, %d)", "atoi": `atoi("%d")`, "apply": "ext_apply(f%d, v)", "call": "f%d(v)"}[f.last.op]
		if f.last.op != "return" {
			last = fmt.Sprintf(last, f.last.n)
		}
		fmt.Fprintf(b, "return %s;\n}\n", last)
	}
	b.WriteString("JNIEXPORT jint JNICALL Java_t_Random_go(JNIEnv *e, jclass c, jint v) {\nenv = e; by_symbol = dlsym(RTLD_DEFAULT, \"ext_add\");\n")
	for i := range funcs {
		fmt.Fprintf(b, "table[%d] = f%d;\n", i, i)
	}
	b.WriteString("return f0(v);\n}\n")
	return b.String()
}

func (s *simulation) event(name, args, result string) *expected {
	if s.steps++; s.steps > 3000 {
		panic(errTooLong)
	}
	e := &expected{name, args, result}
	s.events = append(s.events, e)
	return e
}

func (s *simulation) add(a, b int) int {
	s.event("ext_add", fmt.Sprintf("x0=%d, x1=%d", a, b), fmt.Sprint(a+b))
	return a + b
}

func (s *simulation) apply(f, v int) int {
	e := s.event("ext_apply", "", "")
	r := s.call(f, v) + 1
	e.result = fmt.Sprint(r)
	return r
}

func (s *simulation) call(i, v int) int {
	if s.steps++; s.steps > 3000 {
		panic(errTooLong)
	}
	v = s.run(s.funcs[i].body, v)
	switch last := s.funcs[i].last; last.op {
	case "add":
		return s.add(v, last.n)
	case "atoi":
		s.event("atoi", fmt.Sprintf("%q", fmt.Sprint(last.n)), fmt.Sprint(last.n))
		return last.n
	case "apply":
		return s.apply(last.n, v)
	case "call":
		return s.call(last.n, v)
	}
	return v
}

func (s *simulation) run(body []node, v int) int {
	for _, n := range body {
		switch n.op {
		case "add", "sym":
			v = s.add(v, n.n)
		case "atoi":
			s.event("atoi", fmt.Sprintf("%q", fmt.Sprint(n.n)), fmt.Sprint(n.n))
			v += n.n
		case "fill":
			wrote := v%100 + 1
			e := s.event("ext_fill", "", "")
			if wrote != s.buf {
				e.args = "gravou" // conferido à parte
			}
			s.buf = wrote
			v += wrote
		case "svc":
			s.event("getpid", "direto, sem passar pela libc", "28859")
			v += 28859
		case "jni":
			s.event("NewIntArray", fmt.Sprint(n.n), "")
			s.event("GetArrayLength", "", fmt.Sprint(n.n))
			v += n.n
		case "call", "ptr":
			v = s.call(n.n, v)
		case "apply":
			v = s.apply(n.n, v)
		case "twice":
			e := s.event("ext_twice", "", "")
			v = s.call(n.n, s.call(n.n, v))
			e.result = fmt.Sprint(v)
		case "qsort":
			s.event("qsort", "", "")
			s.call(n.n, v)
			v *= 2
		case "jump":
			s.event("setjmp", "", "")
			s.event("ext_apply", "", "não voltou")
			s.event("longjmp", "", "não voltou")
			s.event("setjmp", "", "")
			s.apply(n.n, v)
			v++
		case "thread":
			s.event("pthread_create", "", "")
			s.event("pthread_join", "", "")
			v = s.call(n.n, v)
		case "if":
			if v&1 == 1 {
				v = s.run(n.a, v)
			} else {
				v = s.run(n.b, v)
			}
			continue
		case "loop":
			for range n.n {
				v = s.run(n.a, v)
			}
			continue
		}
		v %= mod
	}
	return v
}

func simulate(funcs []function) (s *simulation, result int, err error) {
	s = &simulation{funcs: funcs}
	defer func() {
		if r := recover(); r != nil {
			if r != errTooLong {
				panic(r)
			}
			err = errTooLong
		}
	}()
	s.event("dlsym", "", "")
	return s, s.call(0, 5), nil
}

// target é o nome que o NDK dá à arquitetura.
func findNDK(t *testing.T, target string) string {
	t.Helper()
	roots := []string{os.Getenv("ANDROID_NDK_HOME")}
	if home, err := os.UserHomeDir(); err == nil {
		found, _ := filepath.Glob(filepath.Join(home, "Android", "Sdk", "ndk", "*"))
		slices.Reverse(found) // o mais novo primeiro
		roots = append(roots, found...)
	}
	for _, root := range roots {
		if cc, _ := filepath.Glob(filepath.Join(root, "toolchains", "llvm", "prebuilt", "*", "bin", target+"23-clang")); root != "" && len(cc) > 0 {
			return cc[0]
		}
	}
	t.Skip("sem o NDK (ANDROID_NDK_HOME)")
	return ""
}

const target64, target32 = "aarch64-linux-android", "armv7a-linux-androideabi"

// TestCppExceptions: sem dl_iterate_phdr, todo throw termina em abort.
func TestCppExceptions(t *testing.T) {
	t.Run("64 bits", func(t *testing.T) { testCppExceptions(t, target64, target64, "-O2") })
	t.Run("ARM", func(t *testing.T) { testCppExceptions(t, target32, "arm-linux-androideabi", "-O2", "-marm") })
	t.Run("Thumb", func(t *testing.T) { testCppExceptions(t, target32, "arm-linux-androideabi", "-O2", "-mthumb") })
}

func testCppExceptions(t *testing.T, target, sysroot string, flags ...string) {
	cc, dir := findNDK(t, target), t.TempDir()
	src := filepath.Join(dir, "e.cpp")
	if err := os.WriteFile(src, []byte(`#include <jni.h>
#include <stdexcept>
#include <string>
__attribute__((noinline)) static int boom(int x) {
    if (x > 1) throw std::runtime_error("erro " + std::to_string(x));
    return x;
}
extern "C" JNIEXPORT jint JNICALL Java_t_Random_go(JNIEnv *, jclass, jint n) {
    int r = 0;
    for (int i = 0; i < n; i++) {
        try {
            r += boom(i);
        } catch (const std::exception &e) {
            r += 10 + (int)std::string(e.what()).size();
        }
    }
    return r;
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	so := filepath.Join(dir, "libe.so")
	if out, err := exec.Command(cc+"++", append(flags, "-shared", "-fPIC", "-o", so, src)...).CombinedOutput(); err != nil {
		t.Fatalf("compilar: %v\n%s", err, out)
	}
	runtime, err := os.ReadFile(filepath.Join(filepath.Dir(cc), "..", "sysroot", "usr", "lib", sysroot, "libc++_shared.so"))
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "libc++_shared.so"), runtime, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	tr, got := runRandom(t, so)
	if got != 0+1+3*(10+len("erro 2")) {
		t.Errorf("devolveu %d", got)
	}
	throws := 0
	for _, o := range tr.Ordered() {
		if strings.HasSuffix(o.Name, "!__cxa_throw") {
			throws++
			if o.Result != "não voltou" {
				t.Errorf("throw %d: %q", throws, o.Result)
			}
		}
	}
	if throws != 3 {
		t.Errorf("viu %d throws, queria 3", throws)
	}
}

// runRandom carrega a .so e chama t.Random.go(5).
func runRandom(t *testing.T, so string) (*Tracer, int) {
	t.Helper()
	tr, err := New(Config{SOPath: so, Ordered: true, CallTimeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	var got int
	if err := errors.Join(tr.Load(), tr.Do(func(e *emulator.Emulator) error {
		v, err := e.CallNativeStatic("t/Random", "go", "(I)I", emulator.ArgInt(5))
		got = int(int32(v))
		return err
	})); err != nil {
		t.Fatalf("%s: %v", filepath.Base(so), err)
	}
	tr.Report() // fecha as chamadas que não voltaram
	return tr, got
}

func TestRandomPrograms(t *testing.T) {
	if testing.Short() {
		t.Skip("demorado")
	}
	dir := t.TempDir()
	compile := func(t *testing.T, target string, args ...string) {
		t.Helper()
		if out, err := exec.Command(findNDK(t, target), append([]string{"-shared", "-fPIC", "-fno-builtin"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("compilar: %v\n%s", err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "ext.c"), []byte(externals), 0o600); err != nil {
		t.Fatal(err)
	}
	// As funções de fora também em ARM e em Thumb, para as chamadas passarem de um para o outro.
	builds := []struct {
		target string
		ext    []string
		how    [][]string
	}{
		{target64, []string{"-O2"}, [][]string{{"-O0"}, {"-O1"}, {"-O2", "-fno-plt"}, {"-O3", "-mbranch-protection=standard"}, {"-Oz", "-s"}}},
		{target32, []string{"-mthumb", "-O2"}, [][]string{{"-mthumb", "-O0"}, {"-marm", "-O1"}, {"-mthumb", "-O2", "-fno-plt"}, {"-mthumb", "-Oz", "-s"}}},
		{target32, []string{"-marm", "-O1"}, [][]string{{"-marm", "-O0"}, {"-mthumb", "-O1", "-mcpu=cortex-a15"}, {"-marm", "-O3", "-fno-plt"}, {"-marm", "-Oz", "-s"}, {"-mthumb", "-O3"}}},
	}
	for i, b := range builds {
		if err := os.Mkdir(filepath.Join(dir, fmt.Sprint(i)), 0o700); err != nil {
			t.Fatal(err)
		}
		compile(t, b.target, append(b.ext, "-Wl,-soname,libext.so", "-o", filepath.Join(dir, fmt.Sprint(i), "libext.so"), filepath.Join(dir, "ext.c"))...)
	}

	for seed := *randomFirst; seed < *randomFirst+int64(*randomCount); seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewSource(seed))
			var funcs []function
			var want *simulation
			var result int
			for {
				funcs = make([]function, 3+r.Intn(5))
				for i := range funcs {
					funcs[i] = function{randomBody(r, i, len(funcs), 0), randomLast(r, i, len(funcs))}
				}
				var err error
				if want, result, err = simulate(funcs); err == nil && len(want.events) > 6 {
					break
				}
			}
			src := filepath.Join(dir, fmt.Sprintf("p%d.c", seed))
			if err := os.WriteFile(src, []byte(source(funcs)), 0o600); err != nil {
				t.Fatal(err)
			}
			for i, b := range builds {
				for j, how := range b.how {
					folder := filepath.Join(dir, fmt.Sprint(i))
					so := filepath.Join(folder, fmt.Sprintf("p%d_%d.so", seed, j))
					compile(t, b.target, append(slices.Clone(how), "-o", so, src, filepath.Join(folder, "libext.so"))...)
					if msg := checkProgram(t, so, want.events, result); msg != "" {
						t.Errorf("%s %v, com as de fora em %v: %s\nrepetir: go test -run TestRandomPrograms -primeiro %d -programas 1", b.target, how, b.ext, msg, seed)
					}
				}
			}
		})
	}
}

func checkProgram(t *testing.T, so string, want []*expected, result int) string {
	t.Helper()
	tr, got := runRandom(t, so)
	if got != result {
		return fmt.Sprintf("devolveu %d, queria %d", got, result)
	}
	var seen []*Occurrence
	for _, o := range tr.Ordered() {
		internal := (o.Kind == KindKernel || o.Kind == KindFile || o.Kind == KindTime) && !strings.Contains(o.Args, "direto")
		if o.Phase == "chamada" && !internal { // a libc fala com o kernel por conta própria
			seen = append(seen, o)
		}
	}
	for i := range max(len(want), len(seen)) {
		switch {
		case i >= len(want):
			return fmt.Sprintf("pedido %d a mais: %+v", i, *seen[i])
		case i >= len(seen):
			return fmt.Sprintf("faltou o pedido %d: %+v", i, *want[i])
		}
		w, o := want[i], seen[i]
		args := w.args
		if tr.is32() && strings.HasPrefix(args, "x0=") {
			args = strings.ReplaceAll(args, "x", "r")
		}
		if args == "gravou" {
			if len(o.Wrote) != 1 {
				return fmt.Sprintf("pedido %d não mostrou o que gravou: %+v", i, *o)
			}
			args = ""
		}
		if o.Name[strings.LastIndexByte(o.Name, '!')+1:] != w.name || !strings.HasPrefix(o.Args, args) || w.result != "" && o.Result != w.result {
			return fmt.Sprintf("pedido %d: queria %+v, veio %+v", i, *w, *o)
		}
	}
	return ""
}
