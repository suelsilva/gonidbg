package dvm

import (
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func unescapeMisc(s string) string {
	var u []uint16
	for i := 0; i < len(s); i++ {
		if s[i] == '%' {
			n, _ := strconv.ParseUint(s[i+1:i+5], 16, 16)
			u = append(u, uint16(n))
			i += 4
		} else {
			u = append(u, uint16(s[i]))
		}
	}
	return JavaString(u)
}

func escapeMisc(s string) string {
	var b strings.Builder
	for _, c := range JavaChars(s) {
		if c > ' ' && c < 0x7f && c != '\\' && c != '%' {
			b.WriteByte(byte(c))
		} else {
			fmt.Fprintf(&b, "%%%04x", c)
		}
	}
	return b.String()
}

var dateLine = regexp.MustCompile(`(?m)^#... ... .. ..:..:.*$`)

// Properties, Base64 and small things agree with a JVM (testdata/RefMisc.java), and
// Properties with Android 6's own code too.
func TestMiscAsJVM(t *testing.T) { miscAsJVM(t, 34, "testdata/java_ref_misc.txt", 3315) }
func TestPropertiesAsAndroid6(t *testing.T) {
	miscAsJVM(t, 23, "testdata/java_ref_misc6.txt", 700)
}

func miscAsJVM(t *testing.T, api int, file string, atLeast int) {
	j := java{t, NewVM()}
	j.vm.SetHost(Host{API: api, Random: func(b []byte) { clear(b) }})
	const (
		P   = "java/util/Properties"
		E   = "java/util/Base64"
		aps = "Ljava/security/spec/AlgorithmParameterSpec;"
	)
	entries := func(o *Object) string {
		var s strings.Builder
		for _, e := range o.Value.(*Map).ordered() {
			s.WriteString(escapeMisc(e.Key.Value.(string)) + "=" + escapeMisc(e.Value.Value.(string)) + " ")
		}
		return s.String()
	}
	load := func(text string) (*Object, any) {
		p := j.make(P, "()V")
		return p, j.call(p, P+"->load(Ljava/io/Reader;)V", j.make("java/io/StringReader", "("+tS+")V", text))
	}
	n, bad := 0, 0
	readRef(t, file, func(f []string) {
		n++
		in, want, got := f[1], f[2], ""
		raw, _ := hex.DecodeString(in)
		codec := func(sig string, args ...any) *Object { return j.call(nil, E+"->"+sig, args...).(*Object) }
		encoded := func(o *Object) string { return j.show(j.call(o, E+"$Encoder->encodeToString([B)"+tS, raw)) }
		switch f[0] {
		case "load":
			p, r := load(unescapeMisc(in))
			if got = entries(p); r != nil {
				got = j.show(r)
			}
		case "store", "storew", "list":
			p, _ := load(unescapeMisc(in))
			j.call(p, P+"->setProperty("+tS+tS+")"+tO, "extra key", " value\u4e2d\n")
			switch f[0] {
			case "list":
				w := j.make("java/io/StringWriter", "()V")
				j.call(p, P+"->list(Ljava/io/PrintWriter;)V", j.make("java/io/PrintWriter", "(Ljava/io/Writer;)V", w))
				got = j.show(w)
			case "storew":
				w := j.make("java/io/StringWriter", "()V")
				j.call(p, P+"->store(Ljava/io/Writer;"+tS+")V", w, nil)
				got = j.show(w)
			default:
				var comment any
				if strings.Contains(want, "a%0020comment") {
					comment = "a comment\nin two\r\n#lines \u4e2d"
				}
				o := j.make("java/io/ByteArrayOutputStream", "()V")
				j.call(p, P+"->store(Ljava/io/OutputStream;"+tS+")V", o, comment)
				got = j.show(o)
			}
			got = escapeMisc(dateLine.ReplaceAllString(got, "#DATE"))
		case "mime":
			got = strings.ReplaceAll(encoded(codec("getMimeEncoder()L"+E+"$Encoder;")), "\r\n", "|")
		case "mime20":
			got = encoded(codec("getMimeEncoder(I[B)L"+E+"$Encoder;", 22, []byte("|")))
		case "bare":
			got = encoded(j.call(codec("getEncoder()L"+E+"$Encoder;"), E+"$Encoder->withoutPadding()L"+E+"$Encoder;").(*Object))
		case "url":
			got = encoded(codec("getUrlEncoder()L" + E + "$Encoder;"))
		case "decode0", "decode1", "decode2":
			d := codec("get" + []string{"", "Url", "Mime"}[f[0][6]-'0'] + "Decoder()L" + E + "$Decoder;")
			got = j.show(j.call(d, E+"$Decoder->decode("+tS+")[B", unescapeMisc(in)))
		case "uuid":
			a, b, _ := strings.Cut(in, ",")
			id := func(s string) any { return j.call(nil, "java/util/UUID->fromString("+tS+")Ljava/util/UUID;", s) }
			got = j.show(j.call(id(a).(*Object), "java/util/UUID->compareTo(Ljava/util/UUID;)I", id(b)))
		case "params":
			name, spec := "AES/CBC/PKCS5Padding", j.make("javax/crypto/spec/IvParameterSpec", "([B)V", []byte("0123456789abcdef"))
			if in != "AES" {
				name, spec = "AES/GCM/NoPadding", j.make("javax/crypto/spec/GCMParameterSpec", "(I[B)V", 128, []byte("0123456789ab"))
			}
			c := j.call(nil, "javax/crypto/Cipher->getInstance("+tS+")Ljavax/crypto/Cipher;", name).(*Object)
			j.call(c, "javax/crypto/Cipher->init(ILjava/security/Key;"+aps+")V", 1, j.make("javax/crypto/spec/SecretKeySpec", "([B"+tS+")V", make([]byte, 16), "AES"), spec)
			params := j.call(c, "javax/crypto/Cipher->getParameters()Ljava/security/AlgorithmParameters;").(*Object)
			got = j.show(j.call(params, "java/security/AlgorithmParameters->getEncoded()[B"))
		case "xml":
			p := j.make(P, "()V")
			j.call(p, P+"->setProperty("+tS+tS+")"+tO, "k\"<>&'", "v <&>\"' \n é")
			o := j.make("java/io/ByteArrayOutputStream", "()V")
			j.call(p, P+"->storeToXML(Ljava/io/OutputStream;"+tS+")V", o, "com & ent")
			q := j.make(P, "()V")
			if r := j.call(q, P+"->loadFromXML(Ljava/io/InputStream;)V", NewInputStream(j.vm, j.call(o, "java/io/ByteArrayOutputStream->toByteArray()[B").(*Object).Value.([]byte))); r != nil {
				t.Errorf("loadFromXML: %s", j.show(r))
			}
			if got = want; entries(p) != entries(q) {
				got = entries(q)
			}
		}
		if api == 34 && (f[0] == "load" || f[0] == "store" || f[0] == "storew" || f[0] == "list") && !strings.HasPrefix(want, "!Mal") {
			sep := map[bool]string{true: " ", false: "%000a"}[f[0] == "load"]
			sorted := func(s string) string {
				parts := strings.Split(s, sep)
				slices.Sort(parts)
				return strings.Join(parts, sep)
			}
			got, want = sorted(got), sorted(want) // the order is not Android's
		}
		if got != want {
			if bad++; bad < 25 {
				t.Errorf("%s %q\n got %s\nwant %s", f[0], in, got, want)
			}
		}
	})
	if n < atLeast || bad >= 25 {
		t.Errorf("%d cases, %d of them wrong", n, bad)
	}
}
