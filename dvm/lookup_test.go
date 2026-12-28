package dvm

import "testing"

func TestPresenceFollowsDex(t *testing.T) {
	vm := NewVM()
	if p := vm.HasClass("com/demo/Nope"); p != Unknown {
		t.Errorf("without a DEX nothing is known to be missing; got %v", p)
	}
	if _, err := vm.LoadDex(buildSyntheticDex("Lcom/demo/Alpha;")); err != nil {
		t.Fatal(err)
	}
	vm.ResolveClass("com/host/Made") // by the host application
	for name, want := range map[string]Presence{
		"com/demo/Alpha": Present, "[Lcom/demo/Alpha;": Present, "[[I": Present, "com/host/Made": Present,
		"com/demo/Nope": Missing, "[Lcom/demo/Nope;": Missing, "[X": Missing, "com.demo.Alpha": Missing,
		"android/os/Build": Unknown, "java/io/Serializable": Unknown, "android/support/v4/app/Fragment": Missing,
	} {
		if p := vm.HasClass(name); p != want {
			t.Errorf("HasClass(%s) = %v, want %v", name, p, want)
		}
	}

	alpha, _ := vm.LookupClass("com/demo/Alpha")
	const sign = "(Ljava/lang/String;I)[B"
	check := func(when string, got, want Presence) {
		t.Helper()
		if got != want {
			t.Errorf("%s = %v, want %v", when, got, want)
		}
	}
	check("static method", alpha.HasMethod(vm, "sign", sign, true), Present)
	check("static method asked as an instance one", alpha.HasMethod(vm, "sign", sign, false), Missing)
	check("virtual method", alpha.HasMethod(vm, "id", "()I", false), Present)
	check("static field", alpha.HasField(vm, "TAG", "I", true), Present)
	check("instance field", alpha.HasField(vm, "name", "Ljava/lang/String;", false), Present)
	check("undeclared constructor", alpha.HasMethod(vm, "<init>", "(I)V", false), Missing)
	// It implements a framework interface, whose members are not in the DEX.
	check("unknown method below a framework type", alpha.HasMethod(vm, "nope", "()V", false), Unknown)
	alpha.Interfaces = nil
	check("missing method", alpha.HasMethod(vm, "nope", "()V", false), Missing)
	check("missing field", alpha.HasField(vm, "nope", "I", false), Missing)
	check("method of Object", alpha.HasMethod(vm, "hashCode", "()I", false), Present)
	object, _ := vm.LookupClass("java/lang/Object")
	check("class not in the DEX", object.HasMethod(vm, "nope", "()V", false), Unknown)
}

func TestModifiedUTF8(t *testing.T) {
	for s, want := range map[string]string{
		"plain é €": "plain é €", "a\x00b": "a\xc0\x80b", "😀": "\xed\xa0\xbd\xed\xb8\x80", "\U0010ffff": "\xed\xaf\xbf\xed\xbf\xbf",
	} {
		if got := string(EncodeMUTF8(s)); got != want {
			t.Errorf("EncodeMUTF8(%q) = %x, want %x", s, got, want)
		}
		if got := DecodeMUTF8([]byte(want)); got != s {
			t.Errorf("DecodeMUTF8(%x) = %q, want %q", want, got, s)
		}
	}
	for in, want := range map[string]string{"😀": "😀", "a\xffb": "a\xffb", "\xed\xa0\xbd": "\xed\xa0\xbd"} {
		if got := DecodeMUTF8([]byte(in)); got != want {
			t.Errorf("DecodeMUTF8(%x) = %x, want %x", in, got, want)
		}
	}
}
