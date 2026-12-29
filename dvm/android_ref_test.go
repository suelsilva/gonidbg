package dvm

import (
	"bufio"
	"encoding/hex"
	"math"
	"math/rand"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// testdata/java_android.txt has what RefAndroid.java prints in an application on
// Android 12's emulator image: which exception comes when, with what message, and which
// provider answers. Android 16's prints nearly the same; the few lines that changed
// between them are as in Android 14's source.

// androidVM is a VM of that version.
func androidVM(t *testing.T) java {
	vm := NewVM()
	r := rand.New(rand.NewSource(1))
	vm.SetHost(Host{Random: func(b []byte) { r.Read(b) }, API: 34})
	return java{t, vm}
}

// replay runs one case. A call that is left to the handler ends it.
type replay struct {
	java
	thrown string // the exception, as the reference writes it
	open   bool   // something was not answered
}

func (r *replay) do(recv any, sig string, args ...any) any {
	if r.thrown != "" || r.open {
		return nil
	}
	o, _ := recv.(*Object)
	var v any
	var ok bool
	if class, rest, _ := strings.Cut(sig, "->"); strings.HasPrefix(rest, "<init>") {
		v, ok = r.vm.NewJava(r.vm.ResolveClass(class), sig, r.args(args))
	} else {
		v, ok = r.vm.CallJava(o, sig, r.args(args))
	}
	if x := r.vm.TakeThrown(); x != nil {
		message := x.Value.(Exception).Message
		if message == "" {
			message = "null"
		}
		r.thrown = "!" + strings.ReplaceAll(x.Class.Name, "/", ".") + ": " + message
		return nil
	}
	r.open = !ok
	return v
}

func (r *replay) bytes(v any) []byte {
	if o, ok := v.(*Object); ok && o != nil {
		b, _ := o.Value.([]byte)
		return b
	}
	return nil
}

const (
	cCipher = "javax/crypto/Cipher"
	cSign   = "java/security/Signature"
)

func brief(b []byte) string {
	if len(b) > 40 {
		return strconv.Itoa(len(b))
	}
	return hex.EncodeToString(b)
}

func (r *replay) cipher(name string, mode int, key, spec *Object) any {
	c := r.do(nil, cCipher+"->getInstance("+tS+")L"+cCipher+";", name)
	if spec != nil {
		r.do(c, cCipher+"->init(I"+tKey+tAPS+")V", mode, key, spec)
	} else {
		r.do(c, cCipher+"->init(I"+tKey+")V", mode, key)
	}
	return c
}

func (r *replay) final(c any, in []byte) []byte {
	return r.bytes(r.do(c, cCipher+"->doFinal([B)[B", in))
}

type refKeys struct{ private, public, ecPrivate, ecPublic *Object }

var number = regexp.MustCompile(` (\d+)$`)

// run gives the result of a case, or known false if it is not one of those here.
func (r *replay) run(name string, k refKeys) (got string, known bool) {
	n := -1
	if m := number.FindStringSubmatch(name); m != nil {
		if v, err := strconv.Atoi(m[1]); err == nil {
			n, name = v, strings.TrimSuffix(name, m[0])
		}
	}
	aes := func(size int) *Object {
		o, _ := r.do(nil, "javax/crypto/spec/SecretKeySpec-><init>([B"+tS+")V", refMessage(size), "AES").(*Object)
		return o
	}
	iv := func(size int) *Object {
		o, _ := r.do(nil, "javax/crypto/spec/IvParameterSpec-><init>([B)V", refMessage(size)).(*Object)
		return o
	}
	gcm := func(bits, size int) *Object {
		o, _ := r.do(nil, "javax/crypto/spec/GCMParameterSpec-><init>(I[B)V", bits, refMessage(size)).(*Object)
		return o
	}
	if first, op, ok := strings.Cut(name, " "); ok && strings.HasPrefix(strings.ToUpper(first), "RSA") {
		switch op {
		case "getInstance":
			c := r.do(nil, cCipher+"->getInstance("+tS+")L"+cCipher+";", first)
			return "", r.do(c, cCipher+"->getBlockSize()I") == nil
		case "before init":
			r.final(r.do(nil, cCipher+"->getInstance("+tS+")L"+cCipher+";", first), refMessage(5))
		case "public encrypt", "private encrypt":
			from, to := k.public, k.private
			if op[1] == 'r' {
				from, to = to, from
			}
			b := r.final(r.cipher(first, 1, from, nil), refMessage(n))
			return strconv.Itoa(len(b)) + " back " + brief(r.final(r.cipher(first, 2, to, nil), b)), true
		case "private decrypt rubbish":
			return strconv.Itoa(len(r.final(r.cipher(first, 2, k.private, nil), refMessage(n)))), true
		case "public decrypt rubbish":
			return strconv.Itoa(len(r.final(r.cipher(first, 2, k.public, nil), refMessage(128)))), true
		case "too large":
			return strconv.Itoa(len(r.final(r.cipher(first, 1, k.public, nil), []byte(strings.Repeat("\xff", 128))))), true
		case "wrong key":
			r.cipher(first, 1, aes(16), nil)
			return "ok", true
		case "wrong parameters":
			r.cipher(first, 1, k.public, iv(16))
			return "ok", true
		case "again":
			c := r.cipher(first, 2, k.private, nil)
			if r.final(c, refMessage(128)); !r.open {
				r.thrown = ""
			}
			m := r.final(r.cipher(first, 1, k.public, nil), refMessage(5))
			return strconv.FormatBool(strings.HasSuffix(string(r.final(c, m)), string(refMessage(5)))), true
		default:
			return "", false
		}
		return "", true
	}
	if rest, ok := strings.CutPrefix(name, "Signature "); ok {
		alg, op, _ := strings.Cut(rest, " ")
		private, public, other := k.private, k.public, k.ecPrivate
		if strings.Contains(alg, "ECDSA") {
			private, public, other = k.ecPrivate, k.ecPublic, k.private
		}
		s := r.do(nil, cSign+"->getInstance("+tS+")L"+cSign+";", alg)
		start := func(verify bool) {
			if verify {
				r.do(s, cSign+"->initVerify("+tPub+")V", public)
			} else {
				r.do(s, cSign+"->initSign("+tPriv+")V", private)
			}
		}
		switch op {
		case "before":
			r.do(s, cSign+"->update([B)V", refMessage(5))
			return "ok", true
		case "sign before":
			r.do(s, cSign+"->sign()[B")
			return "", true
		case "both":
			start(false)
			r.do(s, cSign+"->update([B)V", refMessage(20))
			b := r.bytes(r.do(s, cSign+"->sign()[B"))
			start(true)
			var ok [2]any
			for i, m := range [][]byte{refMessage(20), refMessage(19)} {
				r.do(s, cSign+"->update([B)V", m)
				ok[i] = r.do(s, cSign+"->verify([B)Z", b)
			}
			size := strconv.Itoa(len(b))
			if private == k.ecPrivate {
				size = "ec"
			}
			return size + " " + r.show(ok[0]) + " " + r.show(ok[1]), true
		case "wrong key":
			r.do(s, cSign+"->initSign("+tPriv+")V", other)
			return "ok", true
		case "verify rubbish":
			start(true)
			r.do(s, cSign+"->update([B)V", refMessage(20))
			return r.show(r.do(s, cSign+"->verify([B)Z", refMessage(n))), true
		}
		return "", false
	}
	if rest, ok := strings.CutPrefix(name, "Cipher AES"); ok {
		mode, op, _ := strings.Cut(rest, " ")
		alg := "AES" + mode
		var spec *Object
		switch {
		case strings.Contains(alg, "GCM"):
			spec = gcm(128, 12)
		case mode != "" && !strings.Contains(alg, "ECB"):
			spec = iv(16)
		}
		switch op {
		case "not init":
			r.final(r.do(nil, cCipher+"->getInstance("+tS+")L"+cCipher+";", alg), refMessage(5))
		case "update not init":
			r.do(r.do(nil, cCipher+"->getInstance("+tS+")L"+cCipher+";", alg), cCipher+"->update([B)[B", refMessage(5))
		case "own iv":
			b := r.bytes(r.do(r.cipher(alg, 1, aes(16), nil), cCipher+"->getIV()[B"))
			if b == nil {
				return "null", true
			}
			return strconv.Itoa(len(b)), true
		case "decrypt without iv":
			r.cipher(alg, 2, aes(16), nil)
			return "ok", true
		case "short iv":
			if short := iv(8); !strings.Contains(alg, "GCM") {
				spec = short
			} else {
				spec = gcm(128, 0)
			}
			r.cipher(alg, 1, aes(16), spec)
			return "ok", true
		case "gcm spec":
			r.cipher(alg, 1, aes(16), gcm(100, 16))
			return "ok", true
		case "iv spec":
			r.cipher(alg, 1, aes(16), iv(12))
			return "ok", true
		case "key":
			r.cipher(alg, 1, aes(n), spec)
			return "ok", true
		case "no key":
			r.cipher(alg, 1, nil, spec)
			return "ok", true
		case "public key":
			r.cipher(alg, 1, k.public, spec)
			return "ok", true
		case "decrypt rubbish":
			return strconv.Itoa(len(r.final(r.cipher(alg, 2, aes(16), spec), refMessage(n)))), true
		case "encrypt":
			return hex.EncodeToString(r.final(r.cipher(alg, 1, aes(16), spec), refMessage(n))), true
		case "twice":
			c := r.cipher(alg, 1, aes(16), spec)
			r.final(c, refMessage(16))
			return hex.EncodeToString(r.final(c, refMessage(16))), true
		default:
			return "", false
		}
		return "", true
	}
	text := func(v any) string { return r.show(v) }
	list := func(items ...any) *Object {
		l, _ := r.do(nil, "java/util/ArrayList-><init>()V").(*Object)
		for _, x := range items {
			r.do(l, "java/util/ArrayList->add("+tO+")Z", x)
		}
		return l
	}
	str := func(s string) *Object { return r.vm.str(s) }
	if n >= 0 {
		name += " " + strconv.Itoa(n)
	}
	if got, known := r.gcm(name, n); known {
		return got, true
	}
	if rest, ok := strings.CutPrefix(name, "big "); ok {
		radix, digits, _ := strings.Cut(rest, " ")
		base, _ := strconv.Atoi(radix)
		return text(r.do(nil, "java/math/BigInteger-><init>("+tS+"I)V", digits, base)), true
	}
	if kind, exp, _ := strings.Cut(name, " "); kind == "double" || kind == "float" {
		e, _ := strconv.Atoi(exp)
		return javaFloat(math.Ldexp(1, e), map[string]int{"double": 64, "float": 32}[kind]), true
	}
	switch name {
	case "substring":
		return text(r.do(str("abc"), "java/lang/String->substring(I)"+tS, 5)), true
	case "substring 2":
		return text(r.do(str("abc"), "java/lang/String->substring(II)"+tS, 2, 1)), true
	case "charAt":
		return text(r.do(str("abc"), "java/lang/String->charAt(I)C", 5)), true
	case "list":
		return text(r.do(list(), "java/util/ArrayList->get(I)"+tO, 0)), true
	case "list 2":
		return text(r.do(list(str("1"), str("2")), "java/util/ArrayList->get(I)"+tO, 5)), true
	case "parse":
		return text(r.do(nil, "java/lang/Integer->parseInt("+tS+")I", "12x")), true
	case "parse empty":
		return text(r.do(nil, "java/lang/Integer->parseInt("+tS+")I", "")), true
	case "SecretKeySpec empty":
		return text(r.do(nil, "javax/crypto/spec/SecretKeySpec-><init>([B"+tS+")V", []byte{}, "AES")), true
	case "Mac not init":
		m := r.do(nil, "javax/crypto/Mac->getInstance("+tS+")Ljavax/crypto/Mac;", "HmacSHA256")
		return text(r.do(m, "javax/crypto/Mac->doFinal([B)[B", refMessage(5))), true
	case "divide by zero":
		one := r.do(nil, "java/math/BigInteger->valueOf(J)"+tB, 1)
		return text(r.do(one, "java/math/BigInteger->divide("+tB+")"+tB, r.do(nil, "java/math/BigInteger->valueOf(J)"+tB, 0))), true
	case "no inverse":
		two := r.do(nil, "java/math/BigInteger->valueOf(J)"+tB, 2)
		return text(r.do(two, "java/math/BigInteger->modInverse("+tB+")"+tB, r.do(nil, "java/math/BigInteger->valueOf(J)"+tB, 4))), true
	case "negative modulus":
		one := r.do(nil, "java/math/BigInteger->valueOf(J)"+tB, 1)
		return text(r.do(one, "java/math/BigInteger->mod("+tB+")"+tB, r.do(nil, "java/math/BigInteger->valueOf(J)"+tB, -3))), true
	case "negative pow":
		return text(r.do(r.do(nil, "java/math/BigInteger->valueOf(J)"+tB, 10), "java/math/BigInteger->pow(I)"+tB, -1)), true
	case "bit length of a bad string":
		return text(r.do(nil, "java/math/BigInteger-><init>("+tS+")V", "12x")), true
	case "bad public":
		f := r.do(nil, "java/security/KeyFactory->getInstance("+tS+")Ljava/security/KeyFactory;", "RSA")
		return text(r.do(f, "java/security/KeyFactory->generatePublic("+tSpec+")"+tPub, r.do(nil, "java/security/spec/X509EncodedKeySpec-><init>([B)V", refMessage(20)))), true
	}
	for prefix, class := range map[string]string{"MessageDigest ": "java/security/MessageDigest", "KeyFactory ": "java/security/KeyFactory", "Mac ": "javax/crypto/Mac", "KeyPairGenerator ": "java/security/KeyPairGenerator", "Cipher ": cCipher} {
		if alg, ok := strings.CutPrefix(name, prefix); ok && !strings.Contains(alg, " ") {
			r.do(nil, class+"->getInstance("+tS+")L"+class+";", alg)
			return "", r.thrown != ""
		}
	}
	if rest, ok := strings.CutPrefix(name, "provider "); ok {
		provider, what, _ := strings.Cut(rest, " ")
		if x, ok := map[string][2]string{"AES/CBC": {cCipher, "AES/CBC/PKCS5Padding"}, "RSA": {cCipher, "RSA/ECB/PKCS1Padding"}, "MD5": {"java/security/MessageDigest", "MD5"}, "SHA256withRSA": {cSign, "SHA256withRSA"},
			"KeyFactory": {"java/security/KeyFactory", "RSA"}, "HmacSHA256": {"javax/crypto/Mac", "HmacSHA256"}}[what]; ok {
			r.do(nil, x[0]+"->getInstance("+tS+tS+")L"+x[0]+";", x[1], provider)
			return "", r.thrown != ""
		}
	}
	if s, ok := strings.CutPrefix(name, "BigInteger.hashCode "); ok {
		return text(r.do(r.do(nil, "java/math/BigInteger-><init>("+tS+")V", s), "java/math/BigInteger->hashCode()I")), true
	}
	return "", false
}

// extraMessage is RefAndroidExtra's, which begins with another byte.
func extraMessage(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7 + 1)
	}
	return b
}

// gcm runs a case of RefAndroidExtra.java: "gcm <key> <iv> <tag> encrypt", or without the
// tag for what comes after a first encryption.
func (r *replay) gcm(name string, n int) (got string, known bool) {
	f := strings.Fields(name)
	if f[0] != "gcm" {
		return "", false
	}
	key, _ := strconv.Atoi(f[1])
	iv, _ := strconv.Atoi(f[2])
	op := strings.Join(f[3:], " ")
	init := func(c any, mode, tag, change int) any {
		k := r.do(nil, "javax/crypto/spec/SecretKeySpec-><init>([B"+tS+")V", extraMessage(key), "AES")
		v := extraMessage(iv)
		v[0] += byte(change)
		r.do(c, cCipher+"->init(I"+tKey+tAPS+")V", mode, k, r.do(nil, "javax/crypto/spec/GCMParameterSpec-><init>(I[B)V", tag, v))
		return c
	}
	start := func(mode, tag int) any {
		return init(r.do(nil, cCipher+"->getInstance("+tS+")L"+cCipher+";", "AES/GCM/NoPadding"), mode, tag, 0)
	}
	if tag, err := strconv.Atoi(f[3]); err == nil {
		b := r.final(start(1, tag), extraMessage(20))
		if f[4] == "back" {
			b = r.final(start(2, tag), b)
		}
		return hex.EncodeToString(b), true
	}
	if op == "rubbish" || op == "rubbish "+strconv.Itoa(n) {
		return strconv.Itoa(len(r.final(start(2, 128), extraMessage(n)))), true
	}
	if op == "decrypt twice" {
		b, c := r.final(start(1, 128), extraMessage(5)), start(2, 128)
		r.final(c, b)
		return hex.EncodeToString(r.final(c, b)), true
	}
	c := start(1, 128)
	if op != "again unused" {
		b := r.final(c, extraMessage(5))
		if op == "between" {
			r.final(init(c, 2, 128, 0), b)
		}
	}
	switch op {
	case "aad after":
		r.do(c, cCipher+"->updateAAD([B)V", extraMessage(5))
	case "update after":
		r.do(c, cCipher+"->update([B)[B", extraMessage(5))
	case "twice":
	case "other iv":
		init(c, 1, 128, 1)
	default:
		init(c, 1, 128, 0)
	}
	return hex.EncodeToString(r.final(c, extraMessage(5))), true
}

func TestAgainstAndroid(t *testing.T) {
	f, err := os.Open("testdata/java_android.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	j := androidVM(t)
	var k refKeys
	same, open, other, bad := 0, 0, 0, 0
	cause := regexp.MustCompile(` <[\w.$]+>$`)
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		name, want, _ := strings.Cut(sc.Text(), "\t")
		if what, ok := strings.CutPrefix(name, "key."); ok {
			der, _ := hex.DecodeString(want)
			switch what {
			case "private":
				k.private = j.key("RSA", true, der)
			case "public":
				k.public = j.key("RSA", false, der)
			case "ecprivate":
				k.ecPrivate = j.key("EC", true, der)
			case "ecpublic":
				k.ecPublic = j.key("EC", false, der)
			}
			continue
		}
		want = cause.ReplaceAllString(want, "")
		r := &replay{java: j}
		got, known := r.run(name, k)
		if r.thrown != "" {
			got = r.thrown
		}
		switch {
		case r.open:
			open++
		case !known:
			other++
		case got != want:
			if bad++; bad <= 40 {
				t.Errorf("%s\n got  %s\n want %s", name, got, want)
			}
		default:
			same++
		}
	}
	t.Logf("%d the same, %d others; %d left to the handler, %d not tried", same, bad, open, other)
	if same < 3600 {
		t.Error("too few of them")
	}
}

// genericDevice has the properties that the framework test needs, of nobody's device.
var genericDevice = map[string]string{"ro.build.version.sdk": "34", "ro.build.version.release": "14", "ro.build.version.release_or_codename": "14",
	"ro.build.version.release_or_preview_display": "14", "ro.build.version.codename": "REL", "ro.build.version.incremental": "eng.generic.20231105",
	"ro.build.version.security_patch": "2023-11-01", "ro.build.tags": "test-keys", "ro.build.type": "userdebug", "ro.build.id": "ID", "ro.build.date.utc": "5",
	"ro.product.model": "Model", "ro.product.cpu.abilist": "arm64-v8a,armeabi-v7a,armeabi", "ro.product.cpu.abilist64": "arm64-v8a", "ro.product.cpu.abilist32": "armeabi-v7a,armeabi",
	"ro.serialno": "not for an application", "ro.debuggable": "1", "ro.product.board": ""}

func frameworkVM(t *testing.T, api int) java {
	j := java{t, NewVM()}
	j.vm.App().PackageName = "com.example.probe"
	j.vm.SetHost(Host{API: api, Property: func(k string) (string, bool) { v, ok := genericDevice[k]; return v, ok }})
	return j
}

// framework gives a line of testdata/java_framework.txt.
func (j java) framework(name string) string {
	const file = "Ljava/io/File;"
	ctx := j.vm.Application()
	context := func(sig string, args ...any) any { return j.call(ctx, "android/content/Context->"+sig, args...) }
	if prop, ok := strings.CutPrefix(name, "property."); ok {
		v, _ := j.call(nil, "java/lang/System->getProperty("+tS+")"+tS, prop).(*Object)
		return strings.ReplaceAll(j.show(v), "\n", "\\n")
	}
	if service, ok := strings.CutPrefix(name, "service."); ok {
		o, _ := context("getSystemService("+tS+")"+tO, service).(*Object)
		return strings.ReplaceAll(o.Class.Name, "/", ".")
	}
	if class, ok := strings.CutPrefix(name, "forName."); ok {
		r := &replay{java: j}
		if got := r.show(r.do(nil, "java/lang/Class->forName("+tS+")Ljava/lang/Class;", class)); r.thrown == "" {
			return got
		}
		return strings.TrimPrefix(r.thrown, "!")
	}
	if field, typ, ok := strings.Cut(name, ":"); ok {
		class := "android/os/Build"
		if inner, ok := strings.CutPrefix(field, "VERSION."); ok {
			class, field = class+"$VERSION", inner
		}
		field = strings.TrimPrefix(field, "Build.")
		v, ok := j.vm.JavaField(nil, class+"->"+field+":"+map[string]string{"String": tS, "int": "I", "long": "J", "boolean": "Z", "String[]": "[" + tS}[typ])
		if !ok {
			return "no answer"
		}
		if o, _ := v.(*Object); o != nil && typ == "String[]" {
			var items []string
			for _, x := range o.Value.([]*Object) {
				items = append(items, x.Value.(string))
			}
			return "[" + strings.Join(items, ", ") + "]"
		}
		return j.show(v)
	}
	switch name {
	case "codePath", "resourcePath":
		return j.show(context("getPackage" + strings.ToUpper(name[:1]) + name[1:] + "()" + tS))
	case "filesDir", "cacheDir", "codeCacheDir", "noBackup", "obb":
		return j.show(context(map[string]string{"filesDir": "getFilesDir", "cacheDir": "getCacheDir", "codeCacheDir": "getCodeCacheDir", "noBackup": "getNoBackupFilesDir", "obb": "getObbDir"}[name] + "()" + file))
	case "externalFiles":
		return j.show(context("getExternalFilesDir("+tS+")"+file, nil))
	case "database":
		return j.show(context("getDatabasePath("+tS+")"+file, "x"))
	case "dir":
		return j.show(context("getDir("+tS+"I)"+file, "x", 0))
	case "externalStorage", "dataDirectory", "rootDirectory":
		return j.show(j.call(nil, "android/os/Environment->get"+map[string]string{"externalStorage": "ExternalStorageDirectory", "dataDirectory": "DataDirectory", "rootDirectory": "RootDirectory"}[name]+"()"+file))
	case "classLoader":
		return j.show(j.call(context("getClassLoader()Ljava/lang/ClassLoader;").(*Object), "java/lang/ClassLoader->toString()"+tS))
	case "mapLibraryName":
		return j.show(j.call(nil, "java/lang/System->mapLibraryName("+tS+")"+tS, "sees"))
	}
	info, _ := context("getApplicationInfo()Landroid/content/pm/ApplicationInfo;").(*Object)
	if v, ok := j.vm.JavaField(info, "android/content/pm/ApplicationInfo->"+name+":"+tS); ok {
		return j.show(v)
	}
	return "not understood"
}

func TestFrameworkAgainstAndroid(t *testing.T) {
	b, err := os.ReadFile("testdata/java_framework.txt")
	if err != nil {
		t.Fatal(err)
	}
	j, n := frameworkVM(t, 34), 0
	for line := range strings.Lines(string(b)) {
		name, want, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		got := strings.ReplaceAll(j.framework(name), j.vm.App().InstallDir(), "<install2>")
		if want == "set" && got != "" && got != "no answer" && got != "null" {
			got = "set"
		}
		if got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
		n++
	}
	if n < 90 {
		t.Errorf("only %d", n)
	}
	if got := j.framework("property.http.agent"); got != "Dalvik/2.1.0 (Linux; U; Android 14; Model Build/ID)" {
		t.Error("http.agent", got)
	}
	if got := frameworkVM(t, 23).framework("Build.SERIAL:String"); got != "not for an application" {
		t.Error("Android 6 shows the serial number:", got)
	}
}

// What the reference has no case of: what is of one version and not of the other, and
// what a second use of an object finds.
func TestVersionsDiffer(t *testing.T) {
	old, twelve, modern := frameworkVM(t, 23), frameworkVM(t, 31), frameworkVM(t, 34)
	try := func(j java, recv any, sig string, args ...any) string {
		r := &replay{java: j}
		v := r.do(recv, sig, args...)
		switch {
		case r.open:
			return "no answer"
		case r.thrown != "":
			return r.thrown
		}
		if b := r.bytes(v); b != nil {
			return hex.EncodeToString(b)
		}
		return j.show(v)
	}
	property := func(j java, name string) string { return try(j, nil, "java/lang/System->getProperty("+tS+")"+tS, name) }
	service := func(j java, name string) string { return j.framework("service." + name) }
	hexNumber := func(j java) string { return try(j, nil, "java/math/BigInteger-><init>("+tS+"I)V", "zz", 16) }
	parse := func(j java, radix int) string {
		return try(j, nil, "java/lang/Integer->parseInt("+tS+"I)I", "0x10", radix)
	}
	for _, c := range []struct{ what, got, want string }{
		{"window 6", service(old, "window"), "android.view.WindowManager"}, {"window 14", service(modern, "window"), "android.view.WindowManagerImpl"},
		{"java.home 6", property(old, "java.home"), "no answer"}, {"line.separator 6", property(old, "file.separator"), "/"},
		{"radix 12", hexNumber(twelve), `!java.lang.NumberFormatException: For input string: "zz"`},
		{"radix 14", hexNumber(modern), `!java.lang.NumberFormatException: For input string: "zz" under radix 16`},
		{"no radix 14", parse(modern, 0), "!java.lang.NumberFormatException: radix 0 less than Character.MIN_RADIX"},
		{"no radix 6", parse(old, 0), "!java.lang.NumberFormatException: Invalid radix: 0"},
		{"large radix 14", parse(modern, 37), "!java.lang.NumberFormatException: radix 37 greater than Character.MAX_RADIX"},
		{"null 14", try(modern, nil, "java/lang/Integer->parseInt("+tS+")I", nil), "!java.lang.NumberFormatException: s == null"},
		{"resources", modern.framework("VERSION.RESOURCES_SDK_INT:int"), "34"}, {"time", modern.framework("Build.TIME:long"), "5000"},
		{"locale", property(modern, "user.locale"), "en-US"},
	} {
		if c.got != c.want {
			t.Errorf("%s: %s, want %s", c.what, c.got, c.want)
		}
	}

	narrow := java{t, NewVM()}
	narrow.vm.App().PackageName = "p"
	narrow.vm.SetHost(Host{API: 34, Is32Bit: true, Property: func(k string) (string, bool) { return "pt", k == "persist.sys.locale" }})
	dir := narrow.vm.App().InstallDir()
	if got, want := narrow.framework("classLoader"), `dalvik.system.PathClassLoader[DexPathList[[zip file "`+dir+`/base.apk"],nativeLibraryDirectories=[`+dir+`/lib/arm, `+dir+`/base.apk!/lib/armeabi-v7a, /system/lib, /system_ext/lib]]]`; got != want {
		t.Errorf("class loader of 32 bits: %s", got)
	}
	if got := property(narrow, "user.locale"); got != "no answer" { // which may have a script as well
		t.Error("a language without a region:", got)
	}

	const final = cCipher + "->doFinal([B)[B"
	aes := func(j java) any {
		return try2(j, "javax/crypto/spec/SecretKeySpec-><init>([B"+tS+")V", refMessage(16), "AES")
	}
	gcm := func(j java, bits int) any {
		return try2(j, "javax/crypto/spec/GCMParameterSpec-><init>(I[B)V", bits, refMessage(12))
	}
	cipher := func(j java, name string) any { return j.instance(cCipher, name) }
	const init = cCipher + "->init(I" + tKey + tAPS + ")V"

	m := androidVM(t)
	c := cipher(m, "AES/GCM/NoPadding")
	try(m, c, init, 1, aes(m), gcm(m, 96))
	try(m, c, init, 1, aes(m), try2(m, "javax/crypto/spec/IvParameterSpec-><init>([B)V", refMessage(12)))
	if got := try(m, c, final, refMessage(5)); len(got) != 2*(5+16) {
		t.Error("the tag that nobody asked for has another size:", got)
	}
	o := java{t, NewVM()}
	c = cipher(o, "AES/GCM/NoPadding")
	try(o, c, init, 1, aes(o), gcm(o, 128))
	if a, b := try(o, c, final, refMessage(5)), try(o, c, final, refMessage(5)); a != b || len(a) != 2*(5+16) {
		t.Error("Android 6 encrypts again:", a, b)
	}
	try(o, c, init, 1, aes(o), gcm(o, 136))
	if got := try(o, c, final, refMessage(5)); got != "!java.security.InvalidAlgorithmParameterException: Invalid value for MAC size: 136" {
		t.Error(got)
	}

	des := cipher(m, "DES/CBC/NoPadding")
	key := try2(m, "javax/crypto/spec/SecretKeySpec-><init>([B"+tS+")V", refMessage(8), "DES")
	for mode, want := range map[int]string{1: "data not block size aligned", 2: "last block incomplete in decryption"} { // BouncyCastle's
		try(m, des, init, mode, key, try2(m, "javax/crypto/spec/IvParameterSpec-><init>([B)V", refMessage(8)))
		if got := try(m, des, final, refMessage(5)); got != "!javax.crypto.IllegalBlockSizeException: "+want {
			t.Error("DES:", got)
		}
	}

	_, ref := readReference(t, "java_android.txt")
	der, _ := hex.DecodeString(ref["key.private"])
	rsa := cipher(m, "RSA/ECB/PKCS1Padding")
	try(m, rsa, cCipher+"->init(I"+tKey+")V", 2, m.key("RSA", true, der))
	try(m, rsa, final, refMessage(5))
	if got := try(m, rsa, final, refMessage(128)); got != "!javax.crypto.IllegalBlockSizeException: input must be under 128 bytes" {
		t.Error("what could not be decrypted is still there:", got)
	}
}

// try2 makes an object.
func try2(j java, sig string, args ...any) any { return (&replay{java: j}).do(nil, sig, args...) }
