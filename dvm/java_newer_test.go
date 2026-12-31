package dvm

import (
	"strconv"
	"strings"
	"testing"
)

// testdata/java_newer36.txt and java_newer34.txt are what RefNewer.java prints on Android
// 16's emulator image, in an application that is for it and in one that is for Android 14:
// what Android 15 changed in the Java library counts only for the first. Android 15 says
// the same as 16, by its source, but of what tells the version.
func TestNewerJavaAgainstAndroid(t *testing.T) {
	for _, run := range []struct{ api, target, file int }{{36, 36, 36}, {36, 0, 36}, {36, 34, 34}, {35, 35, 36}, {35, 34, 34}, {34, 34, 34}, {34, 0, 34}, {34, 36, 34}} {
		t.Run(strconv.Itoa(run.api)+" for "+strconv.Itoa(run.target), func(t *testing.T) {
			names, want := readReference(t, "java_newer"+strconv.Itoa(run.file)+".txt")
			j := java{t, NewVM()}
			props := map[string]string{"ro.build.version.sdk": strconv.Itoa(run.api), "ro.build.version.sdk_full": strconv.Itoa(run.api) + ".0", "ro.build.version.codename": "REL",
				"ro.build.version.release_or_codename": "16", "ro.product.model": "sdk_gphone64_x86_64", "ro.build.id": "BE2A.250530.026.D1"}
			j.vm.SetHost(Host{API: run.api, Property: func(k string) (string, bool) { v, ok := props[k]; return v, ok }})
			j.vm.app.TargetSDK, j.vm.app.PackageName = int32(run.target), "com.example.probe"
			same := 0
			for _, name := range names {
				got, known := newerCase(&replay{java: j}, name)
				if !known {
					continue
				}
				expect := want[name]
				if v, ok := map[string][3]string{"sdk": {"34", "35", "36"}, "sdk full": {"none", "none", "3600000"}, "code VANILLA_ICE_CREAM": {"none", "35", "35"}, "code BAKLAVA": {"none", "none", "36"},
					"code full": {"none", "none", "3600000"}, "major": {"none", "none", "36"}, "minor": {"none", "none", "1"}, "code CINNAMON_BUN": {"none", "none", "none"},
					"property android.icu.library.version": {"72.1", "75.1", "76.1"}, "property android.icu.unicode.version": {"15.0", "15.1", "16.0"},
					"property android.icu.cldr.version": {"42.0", "45.0", "46.0"}, "property android.zlib.version": {"1.2.13", "1.3.0.1-motley", "1.3.0.1-motley"}}[name]; ok {
					expect = v[run.api-34]
				}
				if got != expect {
					t.Errorf("%s\n got  %s\n want %s", name, got, expect)
				}
				same++
			}
			if v := provider("BC").version(j.vm); v != map[int]float64{34: 1.68, 35: 1.68, 36: 1.77}[run.api] {
				t.Errorf("BouncyCastle is %v", v)
			}
			if same < 65 {
				t.Errorf("only %d cases tried", same)
			}
		})
	}
}

// newerCase answers one line of the reference, if it is of something that is here.
func newerCase(r *replay, name string) (got string, known bool) {
	what, arg, _ := strings.Cut(name, " ")
	field := func(sig string) string {
		v, ok := r.vm.JavaField(nil, sig)
		if !ok {
			return "none"
		}
		return r.show(v)
	}
	text := func(v any) string {
		switch {
		case r.thrown != "":
			return r.thrown
		case r.open:
			return "none"
		}
		return r.show(v)
	}
	const build = "android/os/Build"
	locale := func(l string) any { return r.do(nil, "java/util/Locale-><init>("+tS+")V", l) }
	strs := func(items ...string) *Object {
		o := make([]*Object, len(items))
		for i, s := range items {
			o[i] = r.vm.str(s)
		}
		return r.vm.object("["+tS, o)
	}
	switch what {
	case "sdk":
		if arg == "full" {
			return field(build + "$VERSION->SDK_INT_FULL:I"), true
		}
		return field(build + "$VERSION->SDK_INT:I"), true
	case "major", "minor":
		return text(r.do(nil, build+"->get"+map[string]string{"major": "Major", "minor": "Minor"}[what]+"SdkVersion(I)I", 3600001)), true
	case "code":
		if arg == "full" {
			return field(build + "$VERSION_CODES_FULL->BAKLAVA:I"), true
		}
		return field(build + "$VERSION_CODES->" + arg + ":I"), true
	case "Locale":
		if strings.Contains(arg, " ") {
			return "", false
		}
		l := locale(arg)
		return text(r.do(l, "java/util/Locale->getLanguage()"+tS)) + " " + text(r.do(l, "java/util/Locale->toString()"+tS)) + " " + text(r.do(l, "java/util/Locale->toLanguageTag()"+tS)), true
	case "asList":
		l := r.do(nil, "java/util/Arrays->asList(["+tO+")Ljava/util/List;", strs("a", "b"))
		o, _ := r.do(l, "java/util/List->toArray()["+tO).(*Object)
		if arg == "toArray" && o != nil {
			return strings.ReplaceAll(o.Class.Name, "/", "."), true
		}
	case "format":
		var args *Object
		spec, none := strings.CutPrefix(arg, "none ")
		if args = r.vm.object("["+tO, []*Object{}); !none {
			args = r.vm.object("["+tO, []*Object{r.vm.object("java/lang/Integer", int32(7))})
		}
		return text(r.do(nil, "java/lang/String->format("+tS+"["+tO+")"+tS, spec, args)), true
	case "property":
		if arg == "line.separator" {
			return "", false
		}
		v := r.do(nil, "java/lang/System->getProperty("+tS+")"+tS, arg)
		return text(v), !r.open
	case "nextInt":
		o := r.make("java/util/Random", "(J)V", int64(5))
		var b strings.Builder
		for range 6 {
			if arg == "bound" {
				b.WriteString(text(r.do(o, "java/util/Random->nextInt(I)I", 100)) + " ")
			} else {
				b.WriteString(text(r.do(o, "java/util/Random->nextInt(II)I", 10, 100)) + " ")
			}
		}
		return b.String(), !r.open
	}
	return "", false
}
