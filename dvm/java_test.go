package dvm

import (
	"bufio"
	"encoding/hex"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const (
	tS = "Ljava/lang/String;"
	tO = "Ljava/lang/Object;"
)

// java calls methods as native code would, with arguments behind handles.
type java struct {
	t  *testing.T
	vm *VM
}

func (j java) args(args []any) *VaList {
	raw := make([]uint64, len(args))
	for i, a := range args {
		switch v := a.(type) {
		case nil:
		case string:
			raw[i] = uint64(NewString(j.vm, v))
		case []byte:
			raw[i] = uint64(NewByteArray(j.vm, v))
		case *Object:
			raw[i] = uint64(j.vm.Box(v))
		case int:
			raw[i] = uint64(int64(v))
		case int64:
			raw[i] = uint64(v)
		case float64:
			raw[i] = math.Float64bits(v)
		case float32:
			raw[i] = uint64(math.Float32bits(v))
		default:
			j.t.Fatalf("argument %T", a)
		}
	}
	return NewVaList(j.vm, raw)
}

// call returns the result, or the exception as an *Object of its class.
func (j java) call(recv *Object, sig string, args ...any) any {
	j.t.Helper()
	r, ok := j.vm.CallJava(recv, sig, j.args(args))
	if !ok {
		j.t.Fatalf("%s is not answered", sig)
	}
	if x := j.vm.TakeThrown(); x != nil {
		return x
	}
	return r
}

func (j java) make(class, sig string, args ...any) *Object {
	j.t.Helper()
	o, ok := j.vm.NewJava(j.vm.ResolveClass(class), class+"-><init>"+sig, j.args(args))
	if !ok {
		j.t.Fatalf("%s%s is not answered", class, sig)
	}
	if x := j.vm.TakeThrown(); x != nil {
		return x
	}
	return o
}

// show writes a result as the reference does.
func (j java) show(r any) string {
	if o, ok := r.(*Object); ok {
		if x, ok := o.Value.(Exception); ok {
			return "!" + x.Message
		}
		if b, ok := o.Value.([]byte); ok {
			return hex.EncodeToString(b)
		}
		if items, ok := o.Value.([]*Object); ok {
			return j.vm.text(NewList(j.vm, items...))
		}
		return j.vm.text(o)
	}
	return j.vm.text(&Object{Value: r})
}

var refEscape = regexp.MustCompile(`(?:\\u[0-9a-f]{4})+`)

func refUnescape(s string) string {
	return refEscape.ReplaceAllStringFunc(s, func(m string) string {
		var b []byte
		for _, h := range strings.Split(m, `\u`)[1:] {
			v, _ := strconv.ParseUint(h, 16, 16)
			b = append(b, byte(v>>8), byte(v))
		}
		out, _ := decodeCharset("UTF-16BE", b, false)
		return out
	})
}

var refStrings = []string{"", "a", "abc", "Hello, World", "ação é ü", "😀 emoji 😀", "  trim me\t\n", "a,b,,c,,", "XyZ123", "日本語", "zz\x00z"}

func (j java) refCase(name string) (got string, known bool) {
	kind, rest, _ := strings.Cut(name, ".")
	switch kind {
	case "decode":
		b, _ := hex.DecodeString(rest)
		return j.show(j.make("java/lang/String", "([B"+tS+")V", b, "UTF-8")), true
	case "parseInt":
		return j.show(j.call(nil, "java/lang/Integer->parseInt("+tS+")I", refUnescape(rest))), true
	case "class", "classstr":
		class := j.vm.classObject(j.vm.ResolveClass(strings.ReplaceAll(rest, ".", "/")))
		if kind == "class" {
			return j.show(j.call(class, "java/lang/Class->getSimpleName()"+tS)), true
		}
		return strings.Replace(j.show(j.call(class, tO+"->toString()"+tS)), "class java.util.Map$Entry", "interface java.util.Map$Entry", 1), true
	case "digest":
		i := strings.LastIndexByte(rest, '.')
		n, _ := strconv.Atoi(rest[i+1:])
		d := j.call(nil, "java/security/MessageDigest->getInstance("+tS+")Ljava/security/MessageDigest;", rest[:i]).(*Object)
		msg := refMessage(n)
		j.call(d, "java/security/MessageDigest->update([BII)V", msg, 0, n/2)
		return j.show(j.call(d, "java/security/MessageDigest->digest([B)[B", msg[n/2:])), true
	case "mac":
		i := strings.LastIndexByte(rest, '.')
		n, _ := strconv.Atoi(rest[i+1:])
		m := j.call(nil, "javax/crypto/Mac->getInstance("+tS+")Ljavax/crypto/Mac;", rest[:i]).(*Object)
		j.call(m, "javax/crypto/Mac->init(Ljava/security/Key;)V", j.make("javax/crypto/spec/SecretKeySpec", "([B"+tS+")V", []byte("0123456789abcdef"), rest[:i]))
		return j.show(j.call(m, "javax/crypto/Mac->doFinal([B)[B", refMessage(n))), true
	case "cipher":
		return j.refCipher(rest), true
	case "map", "maphash", "mapcopy", "mapset", "mapputall", "maptable":
		return j.refMap(kind, rest), true
	}
	switch id := kind[1:]; kind[0] {
	case 's':
		i, err := strconv.Atoi(id)
		if err != nil || i >= len(refStrings) {
			return "", false
		}
		return j.refString(refStrings[i], rest), true
	case 'd':
		v, _ := strconv.ParseUint(id, 16, 64)
		f := math.Float64frombits(v)
		box := j.make("java/lang/Double", "(D)V", f)
		return j.show(map[string]func() any{
			"str":  func() any { return j.call(nil, "java/lang/String->valueOf(D)"+tS, f) },
			"hash": func() any { return j.call(box, tO+"->hashCode()I") },
			"int":  func() any { return j.call(box, "java/lang/Number->intValue()I") },
			"long": func() any { return j.call(box, "java/lang/Number->longValue()J") },
		}[rest]()), true
	case 'f':
		v, _ := strconv.ParseUint(id, 16, 32)
		f := math.Float32frombits(uint32(v))
		if rest == "str" {
			return j.show(j.call(nil, "java/lang/Float->toString(F)"+tS, f)), true
		}
		return j.show(j.call(j.make("java/lang/Float", "(F)V", f), tO+"->hashCode()I")), true
	case 'l':
		v, _ := strconv.ParseInt(id, 10, 64)
		return j.show(map[string]func() any{
			"hash": func() any { return j.call(j.make("java/lang/Long", "(J)V", v), tO+"->hashCode()I") },
			"hex":  func() any { return j.call(nil, "java/lang/Long->toHexString(J)"+tS, v) },
			"ihex": func() any { return j.call(nil, "java/lang/Integer->toHexString(I)"+tS, v) },
			"ibin": func() any { return j.call(nil, "java/lang/Integer->toBinaryString(I)"+tS, v) },
			"r36":  func() any { return j.call(nil, "java/lang/Long->toString(JI)"+tS, v, 36) },
		}[rest]()), true
	}
	return "", false
}

func refMessage(n int) []byte {
	m := make([]byte, n)
	for i := range m {
		m[i] = byte(i*7 + 3)
	}
	return m
}

func (j java) refString(s, op string) string {
	o := j.vm.str(s)
	str := func(sig string, args ...any) string { return j.show(j.call(o, "java/lang/String->"+sig, args...)) }
	const CS = "Ljava/lang/CharSequence;"
	switch op {
	case "length":
		return str("length()I")
	case "hashCode":
		return str("hashCode()I")
	case "trim":
		return str("trim()" + tS)
	case "upper":
		return str("toUpperCase()" + tS)
	case "lower":
		return str("toLowerCase()" + tS)
	case "split":
		return str("split("+tS+")["+tS, ",")
	case "split2":
		return str("split("+tS+"I)["+tS, ",", 2)
	case "split-1":
		return str("split("+tS+"I)["+tS, ",", -1)
	case "splitchars":
		return str("split("+tS+")["+tS, "")
	case "replaceAll":
		return str("replaceAll("+tS+tS+")"+tS, "[a-c]+", "<$0>")
	case "replace":
		return str("replace("+CS+CS+")"+tS, "a", `\$`)
	case "replaceEmpty":
		return str("replace("+CS+CS+")"+tS, "", "-")
	case "indexOf":
		return str("indexOf("+tS+")I", "e")
	case "lastIndexOf":
		return str("lastIndexOf("+tS+")I", "e")
	case "matches":
		return str("matches("+tS+")Z", "[a-z]+")
	case "b64":
		enc := j.call(nil, "java/util/Base64->getEncoder()Ljava/util/Base64$Encoder;").(*Object)
		return j.show(j.call(enc, "java/util/Base64$Encoder->encodeToString([B)"+tS, []byte(s)))
	case "uuid":
		return j.show(j.call(nil, "java/util/UUID->nameUUIDFromBytes([B)Ljava/util/UUID;", []byte(s)))
	}
	if cs, ok := strings.CutPrefix(op, "bytes."); ok {
		return str("getBytes("+tS+")[B", cs)
	}
	for prefix, sig := range map[string]string{"cmpi": "compareToIgnoreCase(" + tS + ")I", "cmp": "compareTo(" + tS + ")I", "sub": "substring(I)" + tS} {
		if n, err := strconv.Atoi(strings.TrimPrefix(op, prefix)); err == nil {
			if prefix == "sub" {
				return str(sig, n)
			}
			return str(sig, refStrings[n])
		}
	}
	return "?"
}

func (j java) refCipher(rest string) string {
	i := strings.LastIndexByte(rest, '.')
	n, _ := strconv.Atoi(rest[i+1:])
	name := rest[:i]
	alg, _, _ := strings.Cut(name, "/")
	key, iv := []byte("0123456789abcdef"), []byte("fedcba9876543210")
	switch alg {
	case "DES":
		key, iv = key[:8], iv[:8]
	case "DESede":
		key, iv = []byte("0123456789abcdefghijklmn"), iv[:8]
	}
	const init = "javax/crypto/Cipher->init(ILjava/security/Key;"
	const params = "Ljava/security/spec/AlgorithmParameterSpec;"
	var last string
	msg := refMessage(n)
	for mode := 1; mode <= 2; mode++ { // and back
		c := j.call(nil, "javax/crypto/Cipher->getInstance("+tS+")Ljavax/crypto/Cipher;", name).(*Object)
		k := j.make("javax/crypto/spec/SecretKeySpec", "([B"+tS+")V", key, alg)
		switch {
		case strings.Contains(name, "GCM"):
			j.call(c, init+params+")V", mode, k, j.make("javax/crypto/spec/GCMParameterSpec", "(I[B)V", 128, iv[:12]))
			j.call(c, "javax/crypto/Cipher->updateAAD([B)V", []byte("aad"))
		case strings.Contains(name, "ECB") || name == alg:
			j.call(c, init+")V", mode, k)
		default:
			j.call(c, init+params+")V", mode, k, j.make("javax/crypto/spec/IvParameterSpec", "([B)V", iv))
		}
		out := j.call(c, "javax/crypto/Cipher->doFinal([B)[B", msg).(*Object)
		if _, threw := out.Value.(Exception); threw {
			return "!" + strings.ReplaceAll(out.Class.Name, "/", ".")
		}
		if mode == 1 {
			last, msg = j.show(out), out.Value.([]byte)
		} else if string(out.Value.([]byte)) != string(refMessage(n)) {
			return "does not decrypt"
		}
	}
	return last
}

func (j java) refMap(kind, rest string) string {
	p := strings.SplitN(rest, ".", 4)
	class := "java/util/" + p[0]
	var m *Object
	if n, _ := strconv.Atoi(p[1]); n >= 0 {
		m = j.make(class, "(I)V", n)
	} else {
		m = j.make(class, "()V")
	}
	for i, op := range strings.Fields(p[3]) {
		var key any = op[1:]
		if p[2] == "i" {
			v, _ := strconv.Atoi(op[1:])
			key = NewBox(j.vm, int32(v))
		}
		if op[0] == '-' {
			j.call(m, "java/util/Map->remove("+tO+")"+tO, key)
		} else {
			j.call(m, "java/util/Map->put("+tO+tO+")"+tO, key, strconv.Itoa(i))
		}
	}
	switch kind {
	case "maphash":
		return j.show(j.call(m, tO+"->hashCode()I"))
	case "mapcopy":
		m = j.make("java/util/HashMap", "(Ljava/util/Map;)V", m)
	case "maptable":
		m = j.make("java/util/Hashtable", "(Ljava/util/Map;)V", m)
	case "mapputall":
		to := j.make("java/util/HashMap", "()V")
		var seven, forty any = "seven", "forty"
		if p[2] == "i" {
			seven, forty = NewBox(j.vm, int32(7)), NewBox(j.vm, int32(40))
		}
		j.call(to, "java/util/Map->put("+tO+tO+")"+tO, seven, "x")
		j.call(to, "java/util/Map->put("+tO+tO+")"+tO, forty, "y")
		j.call(to, "java/util/Map->putAll(Ljava/util/Map;)V", m)
		m = to
	case "mapset":
		m = j.make("java/util/HashSet", "(Ljava/util/Collection;)V", j.call(m, "java/util/Map->keySet()Ljava/util/Set;"))
	}
	return j.show(m)
}

// What testdata/Ref.java prints otherwise on Android: "?" for each unit that a charset
// does not have, instead of each character, and since some version three replacement
// characters for a surrogate in UTF-8. The digits of the smallest normal float are of
// Android 16, and Android 12 has one more.
var androidRef = map[string]string{"s5.bytes.ISO-8859-1": "3f3f20656d6f6a69203f3f", "s5.bytes.US-ASCII": "3f3f20656d6f6a69203f3f"}

// The library agrees with a real JVM (testdata/Ref.java), and where Android does not,
// with it.
func TestJavaLibraryAgainstJVM(t *testing.T) {
	t.Run("6", func(t *testing.T) { againstJVM(t, 23) })
	t.Run("14", func(t *testing.T) { againstJVM(t, 34) })
}

func againstJVM(t *testing.T, api int) {
	againstReference(t, "java_ref.txt", api)
	if api == 23 { // whose HashMap is another
		againstReference(t, "java_ref_maps6.txt", api)
	}
}

func againstReference(t *testing.T, file string, api int) {
	f, err := os.Open("testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	j, checked := java{t, NewVM()}, 0
	j.vm.SetHost(Host{API: api})
	for s := bufio.NewScanner(f); s.Scan(); {
		name, want, _ := strings.Cut(s.Text(), "\t")
		if api == 23 && file == "java_ref.txt" && strings.HasPrefix(name, "map") && !strings.HasPrefix(name, "maphash") {
			continue
		}
		got, known := j.refCase(name)
		if v, ok := androidRef[name]; ok {
			want = v
		} else if api == 23 && strings.HasPrefix(name, "parseInt.") {
			want = strings.Replace(want, "For input string: ", "Invalid int: ", 1)
		} else if name == "decode.eda080" && api == 34 {
			want = `\ufffd\ufffd\ufffd`
		}
		if !known {
			t.Fatalf("case %q is not understood", name)
		}
		if want = refUnescape(want); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
		checked++
	}
	if checked < 300 {
		t.Errorf("only %d cases", checked)
	}
}

// Objects of the library change in place, and Restore undoes it.
func TestSnapshotOfLibraryObjects(t *testing.T) {
	j := java{t, NewVM()}
	sb := j.make("java/lang/StringBuilder", "("+tS+")V", "a")
	m := NewStringMap(j.vm, "k", "v")
	md := j.call(nil, "java/security/MessageDigest->getInstance("+tS+")Ljava/security/MessageDigest;", "MD5").(*Object)
	list := NewList(j.vm, m)
	refs := []Ref{j.vm.Box(sb), j.vm.Box(m), j.vm.Box(md), j.vm.Box(list)}
	snap := j.vm.Snapshot()
	for range 2 {
		sb, m, md, list := j.vm.Deref(refs[0]), j.vm.Deref(refs[1]), j.vm.Deref(refs[2]), j.vm.Deref(refs[3])
		if list.Value.(*List).items[0] != m {
			t.Error("the list no longer holds the same map")
		}
		j.call(sb, "java/lang/StringBuilder->append(I)Ljava/lang/StringBuilder;", 7)
		j.call(m, "java/util/Map->put("+tO+tO+")"+tO, "k2", "v2")
		j.call(md, "java/security/MessageDigest->update([B)V", []byte("abc"))
		if got := j.show(sb) + j.show(m) + j.show(j.call(md, "java/security/MessageDigest->digest()[B")); got != "a7{k2=v2, k=v}900150983cd24fb0d6963f7d28e17f72" {
			t.Errorf("got %s", got)
		}
		j.call(md, "java/security/MessageDigest->update([B)V", []byte("left over"))
		j.vm.Restore(snap)
	}
}
