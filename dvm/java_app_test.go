package dvm

import (
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	tRes = "android/content/res/Resources->"
	tCtx = "android/content/Context->"
)

// Resources are found by their names and read, on several devices, from APKs that
// Android's aapt2 made: one with the plain tables and one with those of Android 14.
func TestResources(t *testing.T) {
	for _, file := range []string{"testdata/resources.apk", "testdata/resources-compact.apk"} {
		j := java{t, NewVM()}
		locale, device := "en-US", Configuration{Density: 440, SmallestDp: 392, WidthDp: 392, HeightDp: 800, Orientation: 1, Night: 1, Type: 1, ScreenSize: 2, Long: 2, Round: 1}
		j.vm.SetHost(Host{API: 34, Configuration: func() Configuration { return device }, Property: func(n string) (string, bool) { return locale, n == "persist.sys.locale" }})
		apk, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := j.vm.LoadApk(apk); err == nil || j.vm.App().PackageName != "com.example.res" { // it has no classes
			t.Fatal(err, j.vm.App())
		}
		j.vm.App().APKPath = file
		ctx := j.vm.Application()
		res := j.call(ctx, tCtx+"getResources()Landroid/content/res/Resources;").(*Object)
		id := func(name string) int {
			return int(j.call(res, tRes+"getIdentifier("+tS+tS+tS+")I", name, nil, "com.example.res").(int32))
		}
		is := func(name, sig, want string) {
			t.Helper()
			if got := j.show(j.call(res, tRes+sig, id(name))); got != want {
				t.Errorf("%s: %s of %s is %q, want %q", file, sig, name, got, want)
			}
		}
		const str = "getString(I)" + tS
		is("string/name", str, "An app")
		is("string/alias", str, "An app")
		is("string/odd", str, "é 中 😀 \n q")
		is("string/empty", str, "")
		is("integer/count", "getInteger(I)I", "42")
		is("integer/count", str, "42")
		is("integer/negative", "getInteger(I)I", "-7")
		is("integer/hex", "getInteger(I)I", "255")
		is("integer/hex", str, "0xff")
		is("bool/yes", "getBoolean(I)Z", "true")
		is("bool/no", "getBoolean(I)Z", "false")
		is("bool/yes", str, "true")
		is("color/red", "getColor(I)I", "-65536")
		is("color/half", "getColor(I)I", "-2146360781")
		is("dimen/pad", "getDimension(I)F", "45.375")
		is("dimen/pad", "getDimensionPixelSize(I)I", "45")
		is("dimen/pad", str, "16.5dip")
		is("dimen/tiny", "getDimensionPixelOffset(I)I", "0")
		is("dimen/tiny", "getDimensionPixelSize(I)I", "1")
		is("dimen/inch", "getDimension(I)F", "440.0")
		is("dimen/ratio", "getFloat(I)F", "1.5")
		is("fraction/part", str, "25.0%")
		is("array/days", "getStringArray(I)["+tS, "[Mon, An app, ]")
		if got := j.call(res, tRes+"getIntArray(I)[I", id("array/numbers")).(*Object).Value.([]int32); !slices.Equal(got, []int32{1, 42, -3}) {
			t.Errorf("array/numbers is %v", got)
		}
		if b := j.call(j.call(res, tRes+"openRawResource(I)Ljava/io/InputStream;", id("raw/blob")).(*Object), "java/io/InputStream->read()I"); b != int32('r') {
			t.Errorf("raw/blob begins with %v", b)
		}
		is("string/name", "getResourceName(I)"+tS, "com.example.res:string/name")
		is("string/name", "getResourceEntryName(I)"+tS, "name")
		is("string/name", "getResourceTypeName(I)"+tS, "string")
		is("integer/count", "getStringArray(I)["+tS, "!String array resource ID #0x"+strconv.FormatInt(int64(id("integer/count")), 16))
		is("string/name", "getInteger(I)I", "!Resource ID #0x"+strconv.FormatInt(int64(id("string/name")), 16)+" type #0x3 is not valid")
		is("string/none", str, "!String resource ID #0x0")
		if got := j.show(j.call(ctx, tCtx+"getString(I[Ljava/lang/Object;)"+tS, id("string/hello"), j.vm.object("[Ljava/lang/Object;", []*Object{j.vm.str("you"), j.vm.object("java/lang/Integer", int32(5))}))); got != "Hello, you! 5" {
			t.Errorf("a string with arguments is %q", got)
		}
		if _, ok := j.vm.CallJava(res, tRes+"getText(I)Ljava/lang/CharSequence;", j.args([]any{id("string/styled")})); ok {
			t.Error("a text with a style has an answer, without it")
		}
		is("string/styled", str, "a bold word")
		if id("string/none") != 0 || id("com.example.res:string/name") != id("string/name") {
			t.Error("getIdentifier")
		}

		// What each device takes.
		choices := func() string {
			var out []string
			for _, n := range []string{"where", "lang", "night", "sdk", "wide", "turn", "name"} {
				out = append(out, j.show(j.call(res, tRes+str, id("string/"+n))))
			}
			return strings.Join(out, " ")
		}
		check := func(what, want string) {
			t.Helper()
			if got := choices(); got != want {
				t.Errorf("%s, %s: %s, want %s", file, what, got, want)
			}
		}
		check("a telephone", "xxhdpi default day 31 narrow upright An app")
		locale, device.Night, device.Orientation, device.SmallestDp, device.WidthDp = "pt-BR", 2, 2, 700, 1000
		check("a Brazilian tablet at night", "xxhdpi pt-BR night 31 wide sideways Um app")
		locale, device.Density = "pt-PT", 640
		check("a Portuguese one", "xxxhdpi pt night 31 wide sideways Um app")
		device.Density = 160
		check("one of few points", "default pt night 31 wide sideways Um app")
		device.Density = 200
		check("one between two", "hdpi pt night 31 wide sideways Um app")
		j.vm.host.API = 30
		if strings.Contains(file, "compact") { // made for Android 14 at least: there is no old one
			check("one of Android 11", "hdpi pt night 31 wide sideways Um app")
		} else {
			check("one of Android 11", "hdpi pt night old wide sideways Um app")
		}
		j.vm.host.Configuration = nil
		check("one that says nothing", "default pt day "+j.show(j.call(res, tRes+str, id("string/sdk")))+" narrow upright Um app")
	}
}

// memoryFiles is a system of files for the tests.
type memoryFiles struct {
	files map[string][]byte
	open  map[int]*memoryFile
	next  int
}

type memoryFile struct {
	path string
	at   int
}

func (m *memoryFiles) FileOpen(path string, flags uint32) int {
	if _, ok := m.files[path]; !ok && flags&0o100 == 0 {
		return -2
	} else if !ok || flags&0o1000 != 0 {
		m.files[path] = nil
	}
	f := &memoryFile{path: path}
	if flags&0o2000 != 0 {
		f.at = len(m.files[path])
	}
	m.next++
	m.open[m.next] = f
	return m.next
}
func (m *memoryFiles) FileRead(fd int, p []byte) int {
	f := m.open[fd]
	n := copy(p, m.files[f.path][f.at:])
	f.at += n
	return n
}
func (m *memoryFiles) FileWrite(fd int, p []byte) int {
	f := m.open[fd]
	m.files[f.path] = append(m.files[f.path][:f.at:f.at], p...)
	f.at += len(p)
	return len(p)
}
func (m *memoryFiles) FileSeek(int, int64, int) int64 { return -22 }
func (m *memoryFiles) FileTruncate(int, int64) int    { return -22 }
func (m *memoryFiles) FileClose(fd int) int           { delete(m.open, fd); return 0 }
func (m *memoryFiles) FileStat(path string) (int64, uint32, time.Time, bool) {
	b, ok := m.files[path]
	return int64(len(b)), 0o100600, time.Time{}, ok
}
func (m *memoryFiles) FileList(path string) (names []string, ok bool) {
	for name := range maps.Keys(m.files) {
		if rest, ok := strings.CutPrefix(name, path+"/"); ok {
			names = append(names, rest)
		}
	}
	return names, true
}
func (m *memoryFiles) FileRemove(path string) int {
	if _, ok := m.files[path]; !ok {
		return -2
	}
	delete(m.files, path)
	return 0
}
func (m *memoryFiles) FileMkdir(string) int                 { return 0 }
func (m *memoryFiles) FileRename(string, string) int        { return -1 }
func (m *memoryFiles) FileSetTime(string, time.Time) bool   { return false }
func (m *memoryFiles) FileSpace(string) (total, free int64) { return 0, 0 }

// Preferences are read from the file that Android would have, and written as it does.
func TestPreferences(t *testing.T) {
	for _, api := range []int{23, 34} {
		files := &memoryFiles{files: map[string][]byte{}, open: map[int]*memoryFile{}}
		j := java{t, NewVM()}
		j.vm.SetHost(Host{API: api, Files: files, Pid: func() int { return 4321 }})
		j.vm.App().PackageName = "com.example.app"
		path := j.vm.App().DataDir() + "/shared_prefs/main.xml"
		files.files[path] = []byte("<?xml version='1.0' encoding='utf-8' standalone='yes' ?>\n<map>\n    <string name=\"text\">a &lt;b&gt; &quot;c&quot; é&#10;</string>\n    <int name=\"n\" value=\"-5\" />\n" +
			"    <long name=\"l\" value=\"12345678901\" />\n    <float name=\"f\" value=\"1.5\" />\n    <boolean name=\"b\" value=\"true\" />\n    <set name=\"s\">\n        <string>one</string>\n        <string>two</string>\n    </set>\n</map>\n")
		const (
			SP = "android/content/SharedPreferences->"
			Ed = "android/content/SharedPreferences$Editor->"
			E  = "Landroid/content/SharedPreferences$Editor;"
		)
		ctx := j.vm.Application()
		prefs := func() *Object {
			return j.call(ctx, tCtx+"getSharedPreferences("+tS+"I)Landroid/content/SharedPreferences;", "main", 0).(*Object)
		}
		p := prefs()
		is := func(want, sig string, args ...any) {
			t.Helper()
			if got := j.show(j.call(p, SP+sig, args...)); got != want {
				t.Errorf("%d: %s(%v) = %q, want %q", api, sig, args, got, want)
			}
		}
		is("a <b> \"c\" é\n", "getString("+tS+tS+")"+tS, "text", "other")
		is("other", "getString("+tS+tS+")"+tS, "none", "other")
		is("-5", "getInt("+tS+"I)I", "n", 1)
		is("1", "getInt("+tS+"I)I", "m", 1)
		is("12345678901", "getLong("+tS+"J)J", "l", 1)
		is("true", "getBoolean("+tS+"Z)Z", "b", 0)
		is("true", "contains("+tS+")Z", "s")
		is("false", "contains("+tS+")Z", "z")
		is("!java.lang.Integer cannot be cast to java.lang.String", "getString("+tS+tS+")"+tS, "n", "")
		if f := j.call(p, SP+"getFloat("+tS+"F)F", "f", 0); f != float32(1.5) {
			t.Errorf("a float is %v", f)
		}
		if s := j.call(p, SP+"getStringSet("+tS+"Ljava/util/Set;)Ljava/util/Set;", "s", nil).(*Object); s.Value.(*Map).size() != 2 {
			t.Error("the set is not of two")
		}

		e := j.call(p, SP+"edit()"+E).(*Object)
		edit := func(sig string, args ...any) {
			if j.call(e, Ed+sig+E, args...) != any(e) {
				t.Errorf("%s does not give the editor back", sig)
			}
		}
		edit("clear()")
		edit("putString("+tS+tS+")", "a&b", "x<y\n")
		edit("putInt("+tS+"I)", "one", 1)
		edit("putBoolean("+tS+"Z)", "flag", 0)
		edit("putString("+tS+tS+")", "gone", "x")
		edit("remove("+tS+")", "gone")
		is("-5", "getInt("+tS+"I)I", "n", 1) // not yet
		if j.call(e, Ed+"commit()Z") != true {
			t.Error("commit is false")
		}
		is("1", "getInt("+tS+"I)I", "one", 0)
		is("0", "getInt("+tS+"I)I", "n", 0)
		// a HashMap's order, which is another on Android 6
		lines := []string{"    <boolean name=\"flag\" value=\"false\" />\n", "    <int name=\"one\" value=\"1\" />\n", "    <string name=\"a&amp;b\">x&lt;y&#10;</string>\n"}
		all := "{flag=false, one=1, a&b=x<y\n}"
		if api == 23 {
			lines[0], lines[2] = lines[2], lines[0]
			all = "{a&b=x<y\n, one=1, flag=false}"
		}
		is(all, "getAll()Ljava/util/Map;")
		if want := "<?xml version='1.0' encoding='utf-8' standalone='yes' ?>\n<map>\n" + strings.Join(lines, "") + "</map>\n"; string(files.files[path]) != want {
			t.Errorf("%d: the file is\n%s\nwant\n%s", api, files.files[path], want)
		}
		if prefs() != p {
			t.Error("there are two of the same")
		}

		// The files of the application.
		out := j.call(ctx, tCtx+"openFileOutput("+tS+"I)Ljava/io/FileOutputStream;", "f", 0).(*Object)
		j.call(out, "java/io/FileOutputStream->write([B)V", []byte("abc"))
		j.call(out, "java/io/FileOutputStream->close()V")
		out = j.call(ctx, tCtx+"openFileOutput("+tS+"I)Ljava/io/FileOutputStream;", "f", 0x8000).(*Object)
		j.call(out, "java/io/FileOutputStream->write([B)V", []byte("def"))
		in := j.call(ctx, tCtx+"openFileInput("+tS+")Ljava/io/FileInputStream;", "f").(*Object)
		if j.call(in, "java/io/FileInputStream->read()I") != int32('a') || string(files.files[j.vm.App().DataDir()+"/files/f"]) != "abcdef" {
			t.Errorf("the file is %q", files.files)
		}
		if got := j.show(j.call(ctx, tCtx+"fileList()["+tS)); got != "[f]" {
			t.Errorf("the files are %s", got)
		}
		if got := j.show(j.call(ctx, tCtx+"openFileInput("+tS+")Ljava/io/FileInputStream;", "a/b")); got != "!File a/b contains a path separator" {
			t.Error(got)
		}
		if j.call(ctx, tCtx+"deleteFile("+tS+")Z", "f") != true || j.call(ctx, tCtx+"deleteFile("+tS+")Z", "f") != false {
			t.Error("deleteFile")
		}
		if j.call(nil, "android/os/Process->myPid()I") != int32(4321) {
			t.Error("the process has another number")
		}
	}
}

// Constants, of numbers, texts and objects.
func TestConstants(t *testing.T) {
	j := java{t, NewVM()}
	j.vm.SetHost(Host{API: 34})
	for field, want := range map[string]string{
		"java/lang/Integer->MAX_VALUE:I": "2147483647", "java/lang/Long->MIN_VALUE:J": "-9223372036854775808", "java/lang/Double->NaN:D": "NaN", "java/lang/Math->PI:D": "3.141592653589793",
		"java/lang/Float->MIN_VALUE:F": "1.4E-45", "java/lang/Short->MAX_VALUE:S": "32767", "java/lang/Byte->SIZE:I": "8", "java/io/File->pathSeparator:" + tS: ":",
		"java/lang/Character->MAX_VALUE:C": "\uffff", "java/util/regex/Pattern->DOTALL:I": "32", "java/math/RoundingMode->HALF_UP:Ljava/math/RoundingMode;": "HALF_UP",
		"java/math/BigDecimal->TEN:Ljava/math/BigDecimal;": "10", "java/math/BigInteger->TWO:Ljava/math/BigInteger;": "2", "java/math/MathContext->DECIMAL64:Ljava/math/MathContext;": "precision=16 roundingMode=HALF_EVEN",
		"java/util/Collections->EMPTY_LIST:Ljava/util/List;": "[]", "java/util/Collections->EMPTY_MAP:Ljava/util/Map;": "{}", "java/util/Locale->JAPAN:Ljava/util/Locale;": "ja_JP",
		"java/util/concurrent/TimeUnit->SECONDS:Ljava/util/concurrent/TimeUnit;": "SECONDS", "org/json/JSONObject->NULL:Ljava/lang/Object;": "null", "java/nio/ByteOrder->LITTLE_ENDIAN:Ljava/nio/ByteOrder;": "LITTLE_ENDIAN",
		"android/provider/Settings$Secure->ANDROID_ID:" + tS: "android_id", "android/content/pm/PackageManager->GET_SIGNATURES:I": "64", "android/content/Context->WIFI_SERVICE:" + tS: "wifi",
		"android/os/Build$VERSION_CODES->TIRAMISU:I": "33", "android/util/Base64->URL_SAFE:I": "8", "android/Manifest$permission->INTERNET:" + tS: "android.permission.INTERNET",
		"javax/crypto/Cipher->SECRET_KEY:I": "3", "javax/security/auth/x500/X500Principal->RFC2253:" + tS: "RFC2253",
	} {
		v, ok := j.vm.JavaField(nil, field)
		if !ok {
			t.Errorf("%s has no answer", field)
			continue
		}
		if got := j.show(v); got != want {
			t.Errorf("%s = %q, want %q", field, got, want)
		}
	}
	order, _ := j.vm.JavaField(nil, "java/lang/String->CASE_INSENSITIVE_ORDER:Ljava/util/Comparator;")
	if got := j.call(order.(*Object), "java/util/Comparator->compare("+tO+tO+")I", "abc", "ABD"); got != int32(-1) {
		t.Errorf("the order without case says %v", got)
	}
	out, _ := j.vm.JavaField(nil, "java/lang/System->out:Ljava/io/PrintStream;")
	if r := j.call(out.(*Object), "java/io/PrintStream->println("+tS+")V", "x"); r != nil {
		t.Errorf("println: %s", j.show(r))
	}
	if _, ok := j.vm.JavaField(nil, "android/os/Build$VERSION->SDK_INT:I"); ok {
		t.Error("there is a version without a device")
	}
}
