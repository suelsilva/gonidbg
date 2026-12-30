package sotrace

import (
	"strings"
	"testing"
)

func FuzzParseArg(f *testing.F) {
	for _, s := range []string{"int:1", `str[]:[a,"b, c"]`, `obj#x:a/B{n=int:1,s=str:"a}",l=int[]:[1,2]}`, "char:é", "@x", "hex:0a", "obj:C{}"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		a, err := ParseArg(s)
		if err != nil {
			return
		}
		for _, p := range []string{"I", stringSig, "La/B;", "[I", "Ljava/lang/Object;", "[Ljava/lang/Object;"} {
			a.fits(p)
		}
		if a.Object != nil && a.Object.Class == "" {
			t.Errorf("%q: objeto sem classe", s)
		}
	})
}

func FuzzSplitSignature(f *testing.F) {
	f.Add("(ILa/B;[[J)[B")
	f.Add("()V")
	f.Fuzz(func(t *testing.T, s string) {
		params, ret, err := SplitSignature(s)
		if err == nil && "("+strings.Join(params, "")+")"+ret != s {
			t.Errorf("%q virou %q e %q", s, params, ret)
		}
	})
}

func FuzzParseNativeName(f *testing.F) {
	f.Add("Java_a_C_f___3BLjava_lang_String_2")
	f.Add("Java_a_000e7_0")
	f.Fuzz(func(t *testing.T, s string) {
		if n, ok := parseNativeName(s); ok && (n.Class == "" || n.Method == "") {
			t.Errorf("%q deu %+v", s, n)
		}
	})
}

func FuzzCheckAnswer(f *testing.F) {
	f.Add("a/B->f()I|x", "3")
	f.Add("a/B->f:Ljava/lang/Object;", "obj:a{b=int:1}")
	f.Fuzz(func(t *testing.T, key, v string) { _ = checkAnswer(key, v) })
}

func FuzzMaskAddresses(f *testing.F) {
	f.Add(`x0=0x12000000, "0x12000000", a+0x12000000`)
	f.Add("x0=0xb4000001400197b0")
	f.Fuzz(func(t *testing.T, s string) {
		if once := maskAddresses(s); maskAddresses(once) != once {
			t.Errorf("%q muda na segunda vez", s)
		}
	})
}

func FuzzTraceLines(f *testing.F) {
	tr, err := New(Config{SOPath: "testdata/probe.so"})
	if err != nil {
		f.Fatal(err)
	}
	if err := tr.Load(); err != nil {
		f.Fatal(err)
	}
	for _, s := range []string{`[strace] openat(dirfd=-100, "/x", 0x0) = 3`, "[jni] GetIntField a->b:I -> 0x1", "[jni] CallObjectMethod -> 0x0", "[jni] GetObjectField a:L; -> ref=0x1 \"x -> y\""} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) { tr.onJNILine(s); tr.onSyscallLine(s) })
}
