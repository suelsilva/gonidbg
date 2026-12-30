package dvm

import (
	"bytes"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math/big"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// X.509 certificates and the names in them. crypto/x509 is not used: it refuses some of
// the certificates that applications are signed with.

// certificate is the payload of a java.security.cert.X509Certificate: its DER.
type certificate []byte

func (certificate) javaKind() string { return "Certificate" }
func (c certificate) javaText(vm *VM) string {
	return "java.security.cert.X509Certificate@" + hex.EncodeToString(digestOf(newHash("SHA1")(), c)[:4])
}
func (c certificate) javaEqual(o any) bool { d, ok := o.(certificate); return ok && bytes.Equal(c, d) }
func (c certificate) javaHash(vm *VM) int32 {
	if !vm.modern() {
		return vm.identityHash(nil)
	}
	h := int32(1)
	for _, b := range c {
		h = 31*h + int32(int8(b))
	}
	return h
}

// certFields are what a certificate says.
type certFields struct {
	version             int
	tbs                 []byte
	serial              *big.Int
	algorithm           pkix.AlgorithmIdentifier
	issuer, subject     x500Name
	notBefore, notAfter time.Time
	key                 []byte
	issuerID, subjectID *asn1.BitString
	extensions          []pkix.Extension
	signature           []byte
}

var errCertificate = errors.New("not a certificate")

func (c certificate) fields() (*certFields, error) {
	var outer struct {
		TBS       asn1.RawValue
		Algorithm pkix.AlgorithmIdentifier
		Signature asn1.BitString
	}
	if _, err := asn1.Unmarshal(c, &outer); err != nil {
		return nil, err
	}
	f := &certFields{version: 1, tbs: outer.TBS.FullBytes, algorithm: outer.Algorithm, signature: outer.Signature.RightAlign()}
	rest := outer.TBS.Bytes
	next := func() (v asn1.RawValue) {
		var err error
		if rest, err = asn1.Unmarshal(rest, &v); err != nil {
			rest, v = nil, asn1.RawValue{}
		}
		return v
	}
	v := next()
	if v.Class == asn1.ClassContextSpecific {
		if _, err := asn1.Unmarshal(v.Bytes, &f.version); err != nil {
			return nil, err
		}
		f.version++
		v = next()
	}
	f.serial = new(big.Int).SetBytes(v.Bytes)
	if len(v.Bytes) > 0 && v.Bytes[0]&0x80 != 0 {
		f.serial.Sub(f.serial, new(big.Int).Lsh(big.NewInt(1), uint(8*len(v.Bytes))))
	}
	next() // the algorithm, again
	f.issuer = next().FullBytes
	var validity struct{ From, To time.Time }
	if _, err := asn1.Unmarshal(next().FullBytes, &validity); err != nil {
		return nil, err
	}
	f.notBefore, f.notAfter = validity.From, validity.To
	f.subject, f.key = next().FullBytes, next().FullBytes
	if f.key == nil {
		return nil, errCertificate
	}
	for len(rest) > 0 {
		switch v := next(); v.Tag {
		case 1, 2:
			var bits asn1.BitString
			if _, err := asn1.UnmarshalWithParams(v.FullBytes, &bits, "tag:"+string(rune('0'+v.Tag))); err == nil {
				if v.Tag == 1 {
					f.issuerID = &bits
				} else {
					f.subjectID = &bits
				}
			}
		case 3:
			if _, err := asn1.Unmarshal(v.Bytes, &f.extensions); err != nil {
				return nil, err
			}
		}
	}
	return f, nil
}

// extension is the content of one of 2.5.29's, by its last number.
func (f *certFields) extension(oid asn1.ObjectIdentifier) []byte {
	for _, e := range f.extensions {
		if e.Id.Equal(oid) {
			return e.Value
		}
	}
	return nil
}

func idCE(n int) asn1.ObjectIdentifier { return asn1.ObjectIdentifier{2, 5, 29, n} }

func boolsOf(b *asn1.BitString, atLeast int) []bool {
	out := make([]bool, max(b.BitLength, atLeast))
	for i := range b.BitLength {
		out[i] = b.At(i) != 0
	}
	return out
}

// knownExtensions are those that BoringSSL understands: another one that is critical is
// an unsupported one.
var knownExtensions = map[string]bool{"2.5.29.15": true, "2.5.29.17": true, "2.5.29.19": true, "2.5.29.32": true, "2.5.29.37": true, "2.5.29.36": true,
	"2.5.29.33": true, "2.5.29.54": true, "2.5.29.30": true, "2.16.840.1.113730.1.1": true}

var signatureNames = map[string]string{
	"1.2.840.113549.1.1.2": "MD2withRSA", "1.2.840.113549.1.1.4": "MD5withRSA", "1.2.840.113549.1.1.5": "SHA1withRSA", "1.2.840.10040.4.3": "SHA1withDSA",
	"1.2.840.10045.4.1": "SHA1withECDSA", "1.2.840.113549.1.1.14": "SHA224withRSA", "1.2.840.113549.1.1.11": "SHA256withRSA", "1.2.840.113549.1.1.12": "SHA384withRSA",
	"1.2.840.113549.1.1.13": "SHA512withRSA", "2.16.840.1.101.3.4.3.1": "SHA224withDSA", "2.16.840.1.101.3.4.3.2": "SHA256withDSA",
	"1.2.840.10045.4.3.1": "SHA224withECDSA", "1.2.840.10045.4.3.2": "SHA256withECDSA", "1.2.840.10045.4.3.3": "SHA384withECDSA", "1.2.840.10045.4.3.4": "SHA512withECDSA"}

// ---- names -------------------------------------------------------------------

// x500Name is the payload of an X500Principal: its DER.
type x500Name []byte

func (x500Name) javaKind() string { return "X500Principal" }
func (n x500Name) javaText(vm *VM) string {
	if vm.modern() {
		return n.name("")
	}
	return n.oldName("RFC1779")
}
func (n x500Name) canonical(vm *VM) string {
	if vm != nil && !vm.modern() {
		return n.oldName("CANONICAL")
	}
	return n.name("CANONICAL")
}
func (n x500Name) javaHash(vm *VM) int32 { return HashString(n.canonical(vm)) }
func (n x500Name) javaEqual(o any) bool {
	m, ok := o.(x500Name)
	return ok && (bytes.Equal(n, m) || n.canonical(nil) == m.canonical(nil))
}

type attribute struct {
	Type  asn1.ObjectIdentifier
	Value asn1.RawValue
}

// parts are the attributes of a name, last first, as every text of it has them.
func (n x500Name) parts() (out [][]attribute) {
	var name asn1.RawValue
	if _, err := asn1.Unmarshal(n, &name); err != nil {
		return nil
	}
	for rest := name.Bytes; len(rest) > 0; {
		var set asn1.RawValue
		var err error
		if rest, err = asn1.Unmarshal(rest, &set); err != nil {
			return nil
		}
		var part []attribute
		for in := set.Bytes; len(in) > 0; {
			var a attribute
			if in, err = asn1.Unmarshal(in, &a); err != nil {
				return nil
			}
			part = append(part, a)
		}
		out = append(out, part)
	}
	slices.Reverse(out)
	return out
}

// attributeText is the text of a value, and whether it has one.
func attributeText(v asn1.RawValue) (string, bool) {
	if v.Class != asn1.ClassUniversal {
		return "", false
	}
	switch v.Tag {
	case asn1.TagUTF8String, asn1.TagPrintableString, asn1.TagIA5String:
		return string(v.Bytes), true
	case asn1.TagT61String, asn1.TagGeneralString:
		s, _ := decodeCharset("ISO-8859-1", v.Bytes, true)
		return s, true
	case asn1.TagBMPString:
		u := make([]uint16, len(v.Bytes)/2)
		for i := range u {
			u[i] = uint16(v.Bytes[2*i])<<8 | uint16(v.Bytes[2*i+1])
		}
		return string(utf16.Decode(u)), true
	}
	return "", false
}

type keyword struct {
	oid, name string
	level     int // 1: of RFC 1779; 2: of RFC 2253 too; 3: only when nothing is asked for
}

var keywords = []keyword{{"2.5.4.3", "CN", 1}, {"2.5.4.6", "C", 1}, {"2.5.4.7", "L", 1}, {"2.5.4.8", "ST", 1}, {"2.5.4.10", "O", 1}, {"2.5.4.11", "OU", 1},
	{"2.5.4.9", "STREET", 1}, {"0.9.2342.19200300.100.1.25", "DC", 2}, {"0.9.2342.19200300.100.1.1", "UID", 2}, {"2.5.4.12", "T", 3},
	{"2.5.4.46", "DNQ", 3}, {"2.5.4.4", "SURNAME", 3}, {"2.5.4.42", "GIVENNAME", 3}, {"2.5.4.43", "INITIALS", 3}, {"2.5.4.44", "GENERATION", 3},
	{"1.2.840.113549.1.9.1", "EMAILADDRESS", 3}, {"2.5.4.5", "SERIALNUMBER", 3}, {"1.3.6.1.4.1.42.2.11.2.1", "IP", 3}}

// decomposed has a letter, and then what NFKD makes of it.
const decomposed = "\u00a0 |\u00a8 \u0308|\u00aaa|\u00af \u0304|\u00b22|\u00b33|\u00b4 \u0301|\u00b5\u03bc|\u00b8 \u0327|\u00b91|\u00bao|\u00bc1\u20444|\u00bd1\u20442|" +
	"\u00be3\u20444|\u00c0A\u0300|\u00c1A\u0301|\u00c2A\u0302|\u00c3A\u0303|\u00c4A\u0308|\u00c5A\u030a|\u00c7C\u0327|\u00c8E\u0300|\u00c9E\u0301|" +
	"\u00caE\u0302|\u00cbE\u0308|\u00ccI\u0300|\u00cdI\u0301|\u00ceI\u0302|\u00cfI\u0308|\u00d1N\u0303|\u00d2O\u0300|\u00d3O\u0301|\u00d4O\u0302|" +
	"\u00d5O\u0303|\u00d6O\u0308|\u00d9U\u0300|\u00daU\u0301|\u00dbU\u0302|\u00dcU\u0308|\u00ddY\u0301|\u00e0a\u0300|\u00e1a\u0301|\u00e2a\u0302|" +
	"\u00e3a\u0303|\u00e4a\u0308|\u00e5a\u030a|\u00e7c\u0327|\u00e8e\u0300|\u00e9e\u0301|\u00eae\u0302|\u00ebe\u0308|\u00eci\u0300|\u00edi\u0301|" +
	"\u00eei\u0302|\u00efi\u0308|\u00f1n\u0303|\u00f2o\u0300|\u00f3o\u0301|\u00f4o\u0302|\u00f5o\u0303|\u00f6o\u0308|\u00f9u\u0300|\u00fau\u0301|" +
	"\u00fbu\u0302|\u00fcu\u0308|\u00fdy\u0301|\u00ffy\u0308|\u0100A\u0304|\u0101a\u0304|\u0102A\u0306|\u0103a\u0306|\u0104A\u0328|\u0105a\u0328|" +
	"\u0106C\u0301|\u0107c\u0301|\u0108C\u0302|\u0109c\u0302|\u010aC\u0307|\u010bc\u0307|\u010cC\u030c|\u010dc\u030c|\u010eD\u030c|\u010fd\u030c|" +
	"\u0112E\u0304|\u0113e\u0304|\u0114E\u0306|\u0115e\u0306|\u0116E\u0307|\u0117e\u0307|\u0118E\u0328|\u0119e\u0328|\u011aE\u030c|\u011be\u030c|" +
	"\u011cG\u0302|\u011dg\u0302|\u011eG\u0306|\u011fg\u0306|\u0120G\u0307|\u0121g\u0307|\u0122G\u0327|\u0123g\u0327|\u0124H\u0302|\u0125h\u0302|" +
	"\u0128I\u0303|\u0129i\u0303|\u012aI\u0304|\u012bi\u0304|\u012cI\u0306|\u012di\u0306|\u012eI\u0328|\u012fi\u0328|\u0130I\u0307|\u0132IJ|\u0133ij|" +
	"\u0134J\u0302|\u0135j\u0302|\u0136K\u0327|\u0137k\u0327|\u0139L\u0301|\u013al\u0301|\u013bL\u0327|\u013cl\u0327|\u013dL\u030c|\u013el\u030c|" +
	"\u013fL\u00b7|\u0140l\u00b7|\u0143N\u0301|\u0144n\u0301|\u0145N\u0327|\u0146n\u0327|\u0147N\u030c|\u0148n\u030c|\u0149\u02bcn|\u014cO\u0304|" +
	"\u014do\u0304|\u014eO\u0306|\u014fo\u0306|\u0150O\u030b|\u0151o\u030b|\u0154R\u0301|\u0155r\u0301|\u0156R\u0327|\u0157r\u0327|\u0158R\u030c|" +
	"\u0159r\u030c|\u015aS\u0301|\u015bs\u0301|\u015cS\u0302|\u015ds\u0302|\u015eS\u0327|\u015fs\u0327|\u0160S\u030c|\u0161s\u030c|\u0162T\u0327|" +
	"\u0163t\u0327|\u0164T\u030c|\u0165t\u030c|\u0168U\u0303|\u0169u\u0303|\u016aU\u0304|\u016bu\u0304|\u016cU\u0306|\u016du\u0306|\u016eU\u030a|" +
	"\u016fu\u030a|\u0170U\u030b|\u0171u\u030b|\u0172U\u0328|\u0173u\u0328|\u0174W\u0302|\u0175w\u0302|\u0176Y\u0302|\u0177y\u0302|\u0178Y\u0308|" +
	"\u0179Z\u0301|\u017az\u0301|\u017bZ\u0307|\u017cz\u0307|\u017dZ\u030c|\u017ez\u030c|\u017fs|\u01a0O\u031b|\u01a1o\u031b|\u01afU\u031b|\u01b0u\u031b|" +
	"\u01c4DZ\u030c|\u01c5Dz\u030c|\u01c6dz\u030c|\u01c7LJ|\u01c8Lj|\u01c9lj|\u01caNJ|\u01cbNj|\u01ccnj|\u01cdA\u030c|\u01cea\u030c|\u01cfI\u030c|" +
	"\u01d0i\u030c|\u01d1O\u030c|\u01d2o\u030c|\u01d3U\u030c|\u01d4u\u030c|\u01d5U\u0308\u0304|\u01d6u\u0308\u0304|\u01d7U\u0308\u0301|\u01d8u\u0308\u0301|" +
	"\u01d9U\u0308\u030c|\u01dau\u0308\u030c|\u01dbU\u0308\u0300|\u01dcu\u0308\u0300|\u01deA\u0308\u0304|\u01dfa\u0308\u0304|\u01e0A\u0307\u0304|" +
	"\u01e1a\u0307\u0304|\u01e2\u00c6\u0304|\u01e3\u00e6\u0304|\u01e6G\u030c|\u01e7g\u030c|\u01e8K\u030c|\u01e9k\u030c|\u01eaO\u0328|\u01ebo\u0328|" +
	"\u01ecO\u0328\u0304|\u01edo\u0328\u0304|\u01ee\u01b7\u030c|\u01ef\u0292\u030c|\u01f0j\u030c|\u01f1DZ|\u01f2Dz|\u01f3dz|\u01f4G\u0301|\u01f5g\u0301|" +
	"\u01f8N\u0300|\u01f9n\u0300|\u01faA\u030a\u0301|\u01fba\u030a\u0301|\u01fc\u00c6\u0301|\u01fd\u00e6\u0301|\u01fe\u00d8\u0301|\u01ff\u00f8\u0301|" +
	"\u0200A\u030f|\u0201a\u030f|\u0202A\u0311|\u0203a\u0311|\u0204E\u030f|\u0205e\u030f|\u0206E\u0311|\u0207e\u0311|\u0208I\u030f|\u0209i\u030f|" +
	"\u020aI\u0311|\u020bi\u0311|\u020cO\u030f|\u020do\u030f|\u020eO\u0311|\u020fo\u0311|\u0210R\u030f|\u0211r\u030f|\u0212R\u0311|\u0213r\u0311|" +
	"\u0214U\u030f|\u0215u\u030f|\u0216U\u0311|\u0217u\u0311|\u0218S\u0326|\u0219s\u0326|\u021aT\u0326|\u021bt\u0326|\u021eH\u030c|\u021fh\u030c|" +
	"\u0226A\u0307|\u0227a\u0307|\u0228E\u0327|\u0229e\u0327|\u022aO\u0308\u0304|\u022bo\u0308\u0304|\u022cO\u0303\u0304|\u022do\u0303\u0304|\u022eO\u0307|" +
	"\u022fo\u0307|\u0230O\u0307\u0304|\u0231o\u0307\u0304|\u0232Y\u0304|\u0233y\u0304|"

var decompose = sync.OnceValue(func() map[rune]string {
	out := map[rune]string{}
	for one := range strings.SplitSeq(strings.TrimSuffix(decomposed, "|"), "|") {
		r, n := utf8.DecodeRuneInString(one)
		out[r] = one[n:]
	}
	return out
})

// nfkd takes the marks off the letters of the first 0x250. known is false if there are
// others.
func nfkd(s string) (_ string, known bool) {
	var b strings.Builder
	known = true
	for _, r := range s {
		if d, ok := decompose()[r]; ok {
			b.WriteString(d)
			continue
		}
		known = known && r < 0x250
		b.WriteRune(r)
	}
	return b.String(), known
}

// keywordOf is what a format calls a type of attribute; "" if only by its number.
func keywordOf(oid asn1.ObjectIdentifier, format string) string {
	for _, k := range keywords {
		if k.oid == oid.String() && (k.level == 1 || k.level == 2 && format != "RFC1779" || format == "") {
			return k.name
		}
	}
	return ""
}

// name is what sun.security.x509.X500Name makes of it, on Android 7 and later. format is
// "" for toString.
func (n x500Name) name(format string) string {
	var out []string
	for _, part := range n.parts() {
		var one []string
		for _, a := range part {
			one = append(one, a.text(format))
		}
		plus := "+"
		if format == "" || format == "RFC1779" {
			plus = " + "
		} else if format == "CANONICAL" {
			slices.Sort(one)
		}
		out = append(out, strings.Join(one, plus))
	}
	if format == "" || format == "RFC1779" {
		return strings.Join(out, ", ")
	}
	s := strings.Join(out, ",")
	if format == "CANONICAL" {
		s, _ = nfkd(strings.ToLower(strings.ToUpper(s)))
	}
	return s
}

func (a attribute) text(format string) string {
	key := keywordOf(a.Type, format)
	s, ok := attributeText(a.Value)
	if format == "CANONICAL" && a.Value.Tag != asn1.TagUTF8String && a.Value.Tag != asn1.TagPrintableString {
		ok = false
	}
	hexed := func(name string) string { return name + "=#" + hex.EncodeToString(a.Value.FullBytes) }
	switch format {
	case "RFC2253", "CANONICAL":
		if key == "" {
			return hexed(a.Type.String())
		} else if !ok {
			return hexed(key)
		}
		if format == "CANONICAL" {
			return key + "=" + canonicalValue(s)
		}
		return key + "=" + escaped2253(s)
	}
	if key == "" {
		key = "OID." + a.Type.String()
	}
	if !ok {
		return hexed(key)
	}
	return key + "=" + quoted(s)
}

func escaped2253(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune(",=+<>#;\"\\", r) {
			b.WriteByte('\\')
		} else if r == 0 {
			b.WriteString("\\00")
			continue
		}
		b.WriteRune(r)
	}
	t := b.String()
	white := func(c byte) bool { return c == ' ' || c == '\r' }
	lead, trail := 0, len(t)-1
	for lead < len(t) && white(t[lead]) {
		lead++
	}
	for trail >= 0 && white(t[trail]) {
		trail--
	}
	b.Reset()
	for i := range len(t) {
		if i < lead || i > trail {
			b.WriteByte('\\')
		}
		b.WriteByte(t[i])
	}
	return b.String()
}

func canonicalValue(s string) string {
	s = strings.Trim(s, " \n\r\t")
	var b strings.Builder
	was := false
	for i, r := range s {
		if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
			if !was {
				b.WriteByte(' ')
			}
			was = true
			continue
		}
		was = false
		if strings.ContainsRune(",+<>;\"\\", r) || r == '#' && i == 0 {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func quoted(s string) string {
	var b strings.Builder
	quote, white := false, false
	already := len(s) > 1 && s[0] == '"' && s[len(s)-1] == '"'
	for i, r := range s {
		if already && (i == 0 || i == len(s)-1) {
			b.WriteRune(r)
			continue
		}
		space := r == ' ' || r == '\n'
		quote = quote || i == 0 && space || strings.ContainsRune(",+=\n<>#;\\\"", r) || space && white
		white = space
		if r == '"' || r == '\\' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	if quote = quote || strings.HasSuffix(s, " ") || strings.HasSuffix(s, "\n"); quote && !already {
		return `"` + b.String() + `"`
	}
	return b.String()
}

// oldName is what Harmony's Name makes of it, on Android 6.
func (n x500Name) oldName(format string) string {
	var out []string
	for _, part := range n.parts() {
		var one []string
		for _, a := range part {
			one = append(one, a.oldText(format))
		}
		plus := "+"
		if format == "RFC1779" {
			plus = " + "
		} else if format == "CANONICAL" {
			slices.Sort(one)
		}
		out = append(out, strings.Join(one, plus))
	}
	if format == "RFC1779" {
		return strings.Join(out, ", ")
	}
	s := strings.Join(out, ",")
	if format == "CANONICAL" {
		s = strings.ToLower(s)
	}
	return s
}

func (a attribute) oldText(format string) string {
	hexed := "#" + hex.EncodeToString(a.Value.FullBytes)
	s, ok := attributeText(a.Value)
	switch a.Value.Tag {
	case asn1.TagIA5String:
		ok = false
	case asn1.TagT61String: // it takes it for UTF-8
		s, _ = decodeCharset("UTF-8", a.Value.Bytes, true)
	case asn1.TagBMPString: // and this one for Latin-1
		s, _ = decodeCharset("ISO-8859-1", a.Value.Bytes, true)
	}
	key := keywordOf(a.Type, format)
	if format == "RFC1779" {
		if key == "" {
			key = "OID." + a.Type.String()
		}
		if !ok {
			return key + "=" + strings.ToUpper(hexed)
		}
		if oldEscaped(s, true) != s {
			return key + `="` + strings.NewReplacer(`"`, `\"`, `\`, `\\`).Replace(s) + `"`
		}
		return key + "=" + s
	}
	if key == "" {
		return a.Type.String() + "=" + hexed
	}
	if format == "CANONICAL" {
		if a.Value.Tag != asn1.TagUTF8String && a.Value.Tag != asn1.TagPrintableString && a.Value.Tag != asn1.TagT61String {
			return key + "=" + hexed
		}
		var b strings.Builder
		for i, r := range s {
			if r == ' ' && (b.Len() == 0 || strings.HasSuffix(b.String(), " ")) {
				continue
			}
			if strings.ContainsRune("\"\\,+<>;", r) || i == 0 && r == '#' {
				b.WriteByte('\\')
			}
			b.WriteRune(r)
		}
		return key + "=" + strings.TrimRight(b.String(), " ")
	}
	if !ok {
		return key + "=" + hexed
	}
	return key + "=" + old2253(oldEscaped(s, true))
}

// old2253 is getRFC2253String. It means to take the backslashes from the spaces between
// words, but goes back two by two and may miss them.
func old2253(s string) string {
	if !strings.Contains(s, `\ \ `) {
		return s
	}
	last := len(s) - 2
	for i := last; i > 0; i -= 2 {
		if s[i] == '\\' && s[i+1] == ' ' {
			last = i - 1
		}
	}
	var b strings.Builder
	beginning := true
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			beginning = false
			continue
		}
		if s[i+1] != ' ' {
			b.WriteByte('\\')
			beginning = false
		} else if beginning || i > last {
			b.WriteByte('\\')
		}
		i++
		b.WriteByte(s[i])
	}
	return b.String()
}

// oldEscaped has a backslash before what is special, and before the spaces at the ends;
// middle is for those in a row between words too, which only tell that it needs quotes.
func oldEscaped(s string, middle bool) string {
	var b strings.Builder
	first, last := len(s)-len(strings.TrimLeft(s, " ")), len(strings.TrimRight(s, " "))
	for i, r := range s {
		in := i >= first && i < last
		if r == ' ' && (!in || middle && (s[i-1] == ' ' || s[i+1] == ' ')) || strings.ContainsRune("\"\\,+<>;#=", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// parseName reads what a program writes: RFC 1779 or 2253.
func parseName(s string) (x500Name, bool) {
	var parts [][]attribute
	part := []attribute{}
	for i := 0; i < len(s); {
		for i < len(s) && (s[i] == ' ' || s[i] == '\n') {
			i++
		}
		eq := strings.IndexByte(s[i:], '=')
		if eq <= 0 {
			return nil, false
		}
		key := strings.ToUpper(strings.TrimSpace(s[i : i+eq]))
		i += eq + 1
		var a attribute
		for _, k := range keywords {
			if k.name == key || k.name == "ST" && key == "S" || k.name == "DNQ" && key == "DNQUALIFIER" || k.name == "EMAILADDRESS" && key == "E" {
				key = k.oid
			}
		}
		for _, d := range strings.Split(strings.TrimPrefix(key, "OID."), ".") {
			n, ok := new(big.Int).SetString(d, 10)
			if !ok || !n.IsInt64() {
				return nil, false
			}
			a.Type = append(a.Type, int(n.Int64()))
		}
		for i < len(s) && s[i] == ' ' {
			i++
		}
		var value []byte
		kept := 0 // spaces at the end go, up to here
		quote := i < len(s) && s[i] == '"'
		if quote {
			i++
		}
		hexed := i < len(s) && s[i] == '#' && !quote
		closed := false
		for ; i < len(s); i++ {
			c := s[i]
			if quote && c == '"' {
				quote, closed, kept = false, true, len(value)
				continue
			}
			if !quote && (c == ',' || c == ';' || c == '+') {
				break
			}
			if closed {
				if c != ' ' {
					return nil, false
				}
				continue
			}
			if c == '\\' && i+1 < len(s) {
				i++
				if b, err := hex.DecodeString(s[i:min(i+2, len(s))]); err == nil && len(b) == 1 {
					value = append(value, b...)
					i++
				} else {
					value = append(value, s[i])
				}
				kept = len(value)
				continue
			}
			if value = append(value, c); c != ' ' {
				kept = len(value)
			}
		}
		if quote {
			return nil, false
		}
		value = value[:kept]
		if hexed {
			b, err := hex.DecodeString(string(value[1:]))
			if _, err2 := asn1.Unmarshal(b, &a.Value); err != nil || err2 != nil {
				return nil, false
			}
		} else {
			tag := asn1.TagUTF8String
			if t := a.Type.String(); t == "1.2.840.113549.1.9.1" || t == "0.9.2342.19200300.100.1.25" {
				tag = asn1.TagIA5String
			} else if printable(string(value)) {
				tag = asn1.TagPrintableString
			}
			a.Value = asn1.RawValue{Tag: tag, Bytes: value}
		}
		part = append(part, a)
		if i < len(s) {
			if s[i] != '+' {
				parts, part = append(parts, part), nil
			}
			if i++; i == len(s) {
				return nil, false
			}
		}
	}
	if len(part) > 0 {
		parts = append(parts, part)
	}
	slices.Reverse(parts)
	b := encodeName(parts)
	return b, b != nil
}

// encodeName has the attributes that go together in the order of their bytes.
func encodeName(parts [][]attribute) []byte {
	var body []byte
	for _, p := range parts {
		var all [][]byte
		for _, a := range p {
			b, err := asn1.Marshal(a)
			if err != nil {
				return nil
			}
			all = append(all, b)
		}
		slices.SortFunc(all, bytes.Compare)
		set, _ := asn1.Marshal(asn1.RawValue{Tag: asn1.TagSet, IsCompound: true, Bytes: bytes.Join(all, nil)})
		body = append(body, set...)
	}
	b, _ := asn1.Marshal(asn1.RawValue{Tag: asn1.TagSequence, IsCompound: true, Bytes: body})
	return b
}

func printable(s string) bool {
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune(" '()+,-./:=?", r) {
			return false
		}
	}
	return true
}

// ---- Java ----------------------------------------------------------------------

// readCertificate reads the next one of a stream, in DER or PEM. It gives nil at the end.
func (c *call) readCertificate(in *Object) (cert []byte, all [][]byte, err error) {
	one := make([]byte, 1)
	next := func() bool { return c.pullFrom(in, one) == 1 && !c.threw() }
	read := func(n int) []byte {
		b := make([]byte, 0, min(n, 1<<16))
		for len(b) < n && next() {
			b = append(b, one[0])
		}
		return b
	}
	if !next() {
		return nil, nil, nil
	}
	if one[0] != '-' && !bytes.ContainsAny(one, "\r\n") && one[0] != 0x30 {
		// text before a PEM block
		for one[0] != '\n' {
			if !next() {
				return nil, nil, errCertificate
			}
		}
	}
	if one[0] == 0x30 {
		der := append([]byte{0x30}, read(1)...)
		if len(der) < 2 {
			return nil, nil, errCertificate
		}
		size := int(der[1])
		if size&0x80 != 0 {
			long := read(size & 0x7f)
			der = append(der, long...)
			if size = 0; len(long) == 0 || len(long) > 3 {
				return nil, nil, errCertificate
			}
			for _, b := range long {
				size = size<<8 | int(b)
			}
		}
		body := read(size)
		if der = append(der, body...); len(body) < size {
			return nil, nil, errCertificate
		}
		if all := pkcs7Certificates(der); all != nil {
			return nil, all, nil
		}
		return der, nil, nil
	}
	line := []byte{one[0]}
	body, kind := []byte(nil), ""
	for more := true; more; {
		if more = next(); more && one[0] != '\n' {
			line = append(line, one[0])
			continue
		}
		s := strings.TrimSpace(string(line))
		line = line[:0]
		switch {
		case kind == "":
			kind, _ = strings.CutPrefix(s, "-----BEGIN ")
			if !strings.HasPrefix(s, "-----BEGIN ") {
				kind = ""
			}
		case strings.HasPrefix(s, "-----END "):
			der, err := base64.StdEncoding.DecodeString(string(body))
			if err != nil {
				return nil, nil, errCertificate
			}
			if strings.HasPrefix(kind, "PKCS7") || strings.HasPrefix(kind, "CMS") {
				return nil, pkcs7Certificates(der), nil
			}
			return der, nil, nil
		default:
			body = append(body, s...)
		}
	}
	if kind == "" && len(body) == 0 {
		return nil, nil, nil
	}
	return nil, nil, errCertificate
}

// pkcs7Certificates are those of a PKCS #7 SignedData; nil if it is not one.
func pkcs7Certificates(der []byte) (all [][]byte) {
	var outer struct {
		Type    asn1.ObjectIdentifier
		Content asn1.RawValue `asn1:"explicit,tag:0,optional"`
	}
	if _, err := asn1.Unmarshal(der, &outer); err != nil || outer.Type.String() != "1.2.840.113549.1.7.2" {
		return nil
	}
	var signed asn1.RawValue
	if _, err := asn1.Unmarshal(outer.Content.Bytes, &signed); err != nil {
		if signed = outer.Content; signed.Tag != asn1.TagSequence {
			return nil
		}
	}
	all = [][]byte{}
	for rest := signed.Bytes; len(rest) > 0; {
		var v asn1.RawValue
		var err error
		if rest, err = asn1.Unmarshal(rest, &v); err != nil {
			return all
		}
		if v.Class != asn1.ClassContextSpecific || v.Tag != 0 {
			continue
		}
		for in := v.Bytes; len(in) > 0; {
			var cert asn1.RawValue
			if in, err = asn1.Unmarshal(in, &cert); err != nil {
				return all
			}
			all = append(all, cert.FullBytes)
		}
	}
	return all
}

// generalNames is a list of alternative names: null if there are none.
func (c *call) generalNames(der []byte) any {
	var seq asn1.RawValue
	if _, err := asn1.Unmarshal(der, &seq); err != nil || len(seq.Bytes) == 0 {
		return nil
	}
	var out []*Object
	for rest := seq.Bytes; len(rest) > 0; {
		var v asn1.RawValue
		var err error
		if rest, err = asn1.Unmarshal(rest, &v); err != nil {
			return nil
		}
		var value *Object
		switch v.Tag {
		case 1, 2, 6:
			value = c.vm.str(string(v.Bytes))
		case 4:
			value = c.vm.str(x500Name(v.Bytes).name("RFC2253"))
		case 7:
			ip, ok := netip.AddrFromSlice(v.Bytes)
			if !ok {
				continue
			}
			value = c.vm.str(ip.String())
		case 8:
			var oid asn1.ObjectIdentifier
			if _, err := asn1.Unmarshal(append([]byte{6, byte(len(v.Bytes))}, v.Bytes...), &oid); err != nil {
				continue
			}
			value = c.vm.str(oid.String())
		default:
			value = c.vm.byteArray(bytes.Clone(v.FullBytes))
		}
		out = append(out, c.vm.fixedList(c.vm.object("java/lang/Integer", int32(v.Tag)), value))
	}
	return c.vm.fixedList(out...)
}

func init() {
	const (
		S     = "Ljava/lang/String;"
		X500  = "Ljavax/security/auth/x500/X500Principal;"
		D     = "Ljava/util/Date;"
		CF    = "Ljava/security/cert/CertificateFactory;"
		Cert  = "Ljava/security/cert/Certificate;"
		IS    = "Ljava/io/InputStream;"
		Pub   = "Ljava/security/PublicKey;"
		Prov  = "Ljava/security/Provider;"
		exCrt = "java/security/cert/Certificate"
	)
	// ---- names
	statics["javax/security/auth/x500/X500Principal-><init>([B)V"] = func(c *call) any {
		if c.obj(0) == nil {
			return c.throwf(exIllegal, "Name cannot be null")
		}
		var v asn1.RawValue
		if _, err := asn1.Unmarshal(c.bytes(0), &v); err != nil || v.Tag != asn1.TagSequence {
			return c.throwf(exIllegal, "improperly specified input name")
		}
		return x500Name(bytes.Clone(v.FullBytes))
	}
	statics["javax/security/auth/x500/X500Principal-><init>("+S+")V"] = func(c *call) any {
		s := c.str(0)
		if c.threw() {
			return nil
		}
		n, ok := parseName(s)
		if !ok {
			return c.throwf(exIllegal, "improperly specified input name: %s", s)
		}
		return n
	}
	name := func(c *call) x500Name { return c.recv.Value.(x500Name) }
	named := func(c *call, format string) any {
		if c.vm.modern() {
			if format == "CANONICAL" {
				_, known := nfkd(name(c).name(format))
				c.unknown = !known
			}
			return c.vm.str(name(c).name(format))
		}
		return c.vm.str(name(c).oldName(format))
	}
	define("X500Principal", map[string]javaFunc{
		"getName()" + S: func(c *call) any { return named(c, "RFC2253") },
		"getName(" + S + ")" + S: func(c *call) any {
			switch f := strings.ToUpper(c.str(0)); f {
			case "RFC2253", "RFC1779", "CANONICAL":
				return named(c, f)
			}
			if c.threw() {
				return nil
			} else if !c.vm.modern() {
				return c.throwf(exIllegal, "Illegal format: %s", c.str(0))
			}
			return c.throwf(exIllegal, "invalid format specified")
		},
		"getEncoded()[B": func(c *call) any {
			parts := name(c).parts()
			slices.Reverse(parts)
			return c.vm.byteArray(encodeName(parts))
		},
	})

	// ---- certificates
	cert := func(f func(c *call, x *certFields) any) javaFunc {
		return func(c *call) any {
			x, err := c.recv.Value.(certificate).fields()
			if c.unknown = err != nil; c.unknown {
				return nil
			}
			return f(c, x)
		}
	}
	principal := func(c *call, n x500Name) any { return c.vm.object("javax/security/auth/x500/X500Principal", n) }
	issuer := cert(func(c *call, x *certFields) any { return principal(c, x.issuer) })
	subject := cert(func(c *call, x *certFields) any { return principal(c, x.subject) })
	bits := func(c *call, b *asn1.BitString, n int) any {
		if b == nil {
			return nil
		}
		return c.vm.object("[Z", boolsOf(b, n))
	}
	validity := func(when func(c *call) time.Time) javaFunc {
		return cert(func(c *call, x *certFields) any {
			t := when(c)
			if c.threw() {
				return nil
			}
			at := c.vm.text(NewDate(c.vm, t))
			switch {
			case x.notBefore.After(t):
				return c.throwf(exCrt+"NotYetValidException", "Certificate not valid until %s (compared to %s)", c.vm.text(NewDate(c.vm, x.notBefore)), at)
			case x.notAfter.Before(t):
				return c.throwf(exCrt+"ExpiredException", "Certificate expired at %s (compared to %s)", c.vm.text(NewDate(c.vm, x.notAfter)), at)
			}
			return nil
		})
	}
	oids := func(critical bool) javaFunc {
		return cert(func(c *call, x *certFields) any {
			if len(x.extensions) == 0 {
				return nil
			}
			set := newMap(c.vm, "java/util/HashSet")
			for _, e := range x.extensions {
				if e.Critical == critical {
					set.put(c.vm.str(e.Id.String()), nil)
				}
			}
			return c.vm.object("java/util/HashSet", set)
		})
	}
	verify := cert(func(c *call, x *certFields) any {
		o := c.obj(0)
		if o == nil {
			c.null = true
			return nil
		}
		s := newSigner(signatureNames[x.algorithm.Algorithm.String()])
		if c.unknown = s == nil; c.unknown {
			return nil
		}
		s.data = x.tbs
		s.rsa, _ = o.Value.(*RSAKey)
		s.ecKey, _ = o.Value.(*ECKey)
		s.dsa, _ = o.Value.(*dsaKey)
		if s.ec != (s.ecKey != nil) || s.isDSA != (s.dsa != nil) || s.rsa == nil && !s.ec && !s.isDSA {
			return c.throwf(exKey, "")
		}
		if ok, _ := s.verify(x.signature); !ok {
			return c.throwf("java/security/SignatureException", "")
		}
		return nil
	})
	define("Certificate", map[string]javaFunc{
		"getType()" + S:  func(c *call) any { return c.vm.str("X.509") },
		"getEncoded()[B": func(c *call) any { return c.vm.byteArray(bytes.Clone(c.recv.Value.(certificate))) },
		"getVersion()I":  cert(func(c *call, x *certFields) any { return int32(x.version) }),
		"getIssuerDN()" + "Ljava/security/Principal;":  issuer,
		"getSubjectDN()" + "Ljava/security/Principal;": subject,
		"getIssuerX500Principal()" + X500:              issuer,
		"getSubjectX500Principal()" + X500:             subject,
		"getSerialNumber()Ljava/math/BigInteger;":      cert(func(c *call, x *certFields) any { return c.vm.bigInteger(x.serial) }),
		"getNotBefore()" + D:                           cert(func(c *call, x *certFields) any { return NewDate(c.vm, x.notBefore) }),
		"getNotAfter()" + D:                            cert(func(c *call, x *certFields) any { return NewDate(c.vm, x.notAfter) }),
		"checkValidity()V":                             validity(func(c *call) time.Time { return c.vm.now() }),
		"checkValidity(" + D + ")V": validity(func(c *call) time.Time {
			if o := c.obj(0); o != nil {
				if d, ok := o.Value.(Date); ok {
					return time.UnixMilli(int64(d))
				}
				c.unknown = true
			} else {
				c.null = true
			}
			return time.Time{}
		}),
		"getTBSCertificate()[B": cert(func(c *call, x *certFields) any { return c.vm.byteArray(bytes.Clone(x.tbs)) }),
		"getSignature()[B":      cert(func(c *call, x *certFields) any { return c.vm.byteArray(x.signature) }),
		"getSigAlgOID()" + S:    cert(func(c *call, x *certFields) any { return c.vm.str(x.algorithm.Algorithm.String()) }),
		"getSigAlgName()" + S: cert(func(c *call, x *certFields) any {
			oid := x.algorithm.Algorithm.String()
			if name := signatureNames[oid]; name != "" {
				return c.vm.str(name)
			}
			return c.vm.str(oid)
		}),
		"getSigAlgParams()[B": cert(func(c *call, x *certFields) any {
			if len(x.algorithm.Parameters.FullBytes) == 0 {
				return nil
			}
			return c.vm.byteArray(bytes.Clone(x.algorithm.Parameters.FullBytes))
		}),
		"getIssuerUniqueID()[Z":  cert(func(c *call, x *certFields) any { return bits(c, x.issuerID, 0) }),
		"getSubjectUniqueID()[Z": cert(func(c *call, x *certFields) any { return bits(c, x.subjectID, 0) }),
		"getKeyUsage()[Z": cert(func(c *call, x *certFields) any {
			var b asn1.BitString
			if _, err := asn1.Unmarshal(x.extension(idCE(15)), &b); err != nil {
				return nil
			}
			return bits(c, &b, 9)
		}),
		"getExtendedKeyUsage()Ljava/util/List;": cert(func(c *call, x *certFields) any {
			var all []asn1.ObjectIdentifier
			if _, err := asn1.Unmarshal(x.extension(idCE(37)), &all); err != nil {
				return nil
			}
			out := make([]*Object, len(all))
			for i, o := range all {
				out[i] = c.vm.str(o.String())
			}
			return c.vm.fixedList(out...)
		}),
		"getBasicConstraints()I": cert(func(c *call, x *certFields) any {
			basic := struct {
				CA  bool `asn1:"optional"`
				Max int  `asn1:"optional,default:-1"`
			}{}
			if _, err := asn1.Unmarshal(x.extension(idCE(19)), &basic); err != nil || !basic.CA {
				return int32(-1)
			}
			if basic.Max < 0 {
				return int32(1<<31 - 1)
			}
			return int32(basic.Max)
		}),
		"getSubjectAlternativeNames()Ljava/util/Collection;": cert(func(c *call, x *certFields) any { return c.generalNames(x.extension(idCE(17))) }),
		"getIssuerAlternativeNames()Ljava/util/Collection;":  cert(func(c *call, x *certFields) any { return c.generalNames(x.extension(idCE(18))) }),
		"getCriticalExtensionOIDs()Ljava/util/Set;":          oids(true),
		"getNonCriticalExtensionOIDs()Ljava/util/Set;":       oids(false),
		"hasUnsupportedCriticalExtension()Z": cert(func(c *call, x *certFields) any {
			return slices.ContainsFunc(x.extensions, func(e pkix.Extension) bool { return e.Critical && !knownExtensions[e.Id.String()] })
		}),
		"getExtensionValue(" + S + ")[B": cert(func(c *call, x *certFields) any {
			for _, e := range x.extensions {
				if e.Id.String() == c.str(0) {
					der, _ := asn1.Marshal(e.Value)
					return c.vm.byteArray(der)
				}
			}
			return nil
		}),
		"verify(" + Pub + ")V": verify, "verify(" + Pub + S + ")V": verify, "verify(" + Pub + Prov + ")V": verify,
	})
	methods["Certificate.toString()"+S] = func(c *call) any { c.unknown = true; return nil } // OpenSSL's print of it all
	methods["Certificate.hashCode()I"] = func(c *call) any {
		c.unknown = !c.vm.modern() // OpenSSL's
		return c.recv.Value.(certificate).javaHash(c.vm)
	}

	// ---- their factory
	get := func(c *call) any {
		if name := strings.ToUpper(c.str(0)); !c.threw() && name != "X.509" && name != "X509" {
			return c.throwf(exCrt+"Exception", "%s not found", c.str(0))
		}
		return c.vm.object("java/security/cert/CertificateFactory", android("CertificateFactory"))
	}
	const factory = "java/security/cert/CertificateFactory"
	statics[factory+"->getInstance("+S+")"+CF] = get
	statics[factory+"->getInstance("+S+S+")"+CF] = func(c *call) any {
		if !c.checkProvider(factory, c.str(0), c.str(1)) {
			return nil
		}
		return get(c)
	}
	object := func(c *call, der []byte) *Object {
		k := certificate(der)
		if _, err := k.fields(); err != nil {
			c.throwf(exCrt+"Exception", "%s", err.Error())
			return nil
		}
		return c.vm.object("java/security/cert/X509Certificate", k)
	}
	define("CertificateFactory", map[string]javaFunc{
		"getType()" + S: func(c *call) any { return c.vm.str("X.509") },
		"generateCertificate(" + IS + ")" + Cert: func(c *call) any {
			if c.obj(0) == nil {
				return c.throwf(exCrt+"Exception", "inStream == null")
			}
			der, all, err := c.readCertificate(c.obj(0))
			if c.threw() {
				return nil
			}
			if err != nil {
				return c.throwf(exCrt+"Exception", "%s", err.Error())
			}
			if len(all) > 0 {
				der = all[0]
			}
			if der == nil {
				return nil
			}
			return object(c, der)
		},
		"generateCertificates(" + IS + ")Ljava/util/Collection;": func(c *call) any {
			if c.obj(0) == nil {
				return c.throwf(exCrt+"Exception", "inStream == null")
			}
			var out []*Object
			for {
				der, all, err := c.readCertificate(c.obj(0))
				if c.threw() {
					return nil
				}
				if err != nil {
					return c.throwf(exCrt+"Exception", "%s", err.Error())
				}
				if der != nil {
					all = [][]byte{der}
				}
				if len(all) == 0 {
					return NewList(c.vm, out...)
				}
				for _, der := range all {
					if out = append(out, object(c, der)); c.threw() {
						return nil
					}
				}
			}
		},
	})
}
