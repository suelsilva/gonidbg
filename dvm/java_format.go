package dvm

import (
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/suelsilva/gonidbg/internal/zoneinfo"
)

// String.format: java.util.Formatter.

// decimalMarks are what a language writes a number with: the decimal separator, and the
// one between thousands.
func (l *Locale) decimalMarks() (point, group string) {
	if l == nil {
		return ".", ","
	}
	switch l.Language {
	case "pt":
		if l.Country != "BR" && l.Country != "" {
			return ",", "\u00a0"
		}
		return ",", "."
	case "es":
		switch l.Country {
		case "MX", "US", "PE", "DO", "GT", "HN", "NI", "PA", "PR", "SV", "CU":
			return ".", ","
		}
		return ",", "."
	case "de":
		switch l.Country {
		case "CH", "LI":
			return ".", "’"
		case "AT":
			return ",", "\u00a0"
		}
		return ",", "."
	case "it", "nl", "id", "in", "tr", "vi", "da", "el", "ro", "hr", "sl", "is", "sr", "ca", "az", "ka":
		return ",", "."
	case "fr":
		return ",", "\u202f"
	case "ru", "uk", "pl", "cs", "sk", "sv", "fi", "nb", "no", "hu", "bg", "lt", "lv", "et", "kk", "be", "hy", "uz", "ky":
		return ",", "\u00a0"
	}
	return ".", ","
}

type formatSpec struct {
	text  string // as its toString
	index int    // 0: the next one, -1: the last one
	wrong string // what is wrong with the index, for those that care
	flags string
	width int // -1: none
	prec  int // -1: none
	conv  byte
	date  byte
}

func (s formatSpec) has(flag byte) bool { return strings.IndexByte(s.flags, flag) >= 0 }

// parseSpec reads what follows a %. n is how much of f it is, 0 if it is not one.
func parseSpec(f string) (s formatSpec, n int) {
	s.width, s.prec = -1, -1
	i := 0
	number := func() (int, bool) {
		from := i
		for i < len(f) && f[i] >= '0' && f[i] <= '9' {
			i++
		}
		v, err := strconv.ParseInt(f[from:i], 10, 32)
		return int(v), err == nil
	}
	if v, ok := number(); i > 0 && i < len(f) && f[i] == '$' {
		switch i++; {
		case !ok:
			s.wrong, s.index = "Format argument index: (not representable as int)", math.MaxInt32 // there are not as many
		case v == 0:
			s.wrong = "Illegal format argument index = 0"
		default:
			s.index = v
		}
	} else if i = 0; strings.HasPrefix(f, "<") {
		s.index = -1
		i++
	}
	for i < len(f) && strings.IndexByte("-#+ 0,(<", f[i]) >= 0 {
		if f[i] == '<' {
			s.index = -1
		} else {
			s.flags += f[i : i+1]
		}
		i++
	}
	if v, ok := number(); ok {
		s.width = v
	}
	if i < len(f) && f[i] == '.' {
		i++
		v, ok := number()
		if !ok {
			return s, 0
		}
		s.prec = v
	}
	if i < len(f) && (f[i] == 't' || f[i] == 'T') {
		s.conv = f[i]
		if i++; i >= len(f) {
			return s, 0
		}
		s.date = f[i]
	} else if i < len(f) && (f[i]|0x20 >= 'a' && f[i]|0x20 <= 'z' || f[i] == '%') {
		s.conv = f[i]
	} else {
		return s, 0
	}
	s.text = s.toString()
	return s, i + 1
}

func (s formatSpec) toString() string {
	var b strings.Builder
	b.WriteByte('%')
	for _, f := range []byte("-#+ 0,(") {
		if s.has(f) {
			b.WriteByte(f)
		}
	}
	if s.index < 0 {
		b.WriteByte('<')
	} else if s.index > 0 && s.wrong == "" {
		b.WriteString(strconv.Itoa(s.index) + "$")
	}
	if s.width >= 0 {
		b.WriteString(strconv.Itoa(s.width))
	}
	if s.prec >= 0 {
		b.WriteString("." + strconv.Itoa(s.prec))
	}
	b.WriteByte(s.conv)
	if s.date != 0 {
		b.WriteByte(s.date)
	}
	return b.String()
}

const utilPkg = "java/util/"

func (vm *VM) format(l *Locale, f string, args []*Object) (string, *failure) {
	var out strings.Builder
	next, last := 0, -1
	for f != "" {
		i := strings.IndexByte(f, '%')
		if i < 0 {
			out.WriteString(f)
			break
		}
		out.WriteString(f[:i])
		f = f[i+1:]
		s, n := parseSpec(f)
		if n == 0 {
			bad, start := "%", f
			skip := "-#+ 0,(<123456789."
			if index, rest, ok := strings.Cut(f, "$"); !vm.modern() {
				skip += "$"
			} else if ok && strings.Trim(index, "0123456789") == "" {
				start = rest
			}
			if j := strings.TrimLeft(start, skip); j != "" && f != "" {
				r, _ := nextRune(j)
				bad = string(r)
			}
			return "", fail(utilPkg+"UnknownFormatConversionException", "Conversion = '%s'", bad)
		}
		f = f[n:]
		if s.wrong != "" && vm.since15() {
			return "", fail(utilPkg+"IllegalFormatArgumentIndexException", "%s", s.wrong)
		}
		if strings.IndexByte("bBhHsScCdoxXeEfgGaAtT%n", s.conv) < 0 {
			return "", fail(utilPkg+"UnknownFormatConversionException", "Conversion = '%c'", s.conv)
		}
		if err := s.check(); err != nil {
			return "", err
		}
		if s.conv == 'n' {
			out.WriteByte('\n')
			continue
		}
		if s.conv == '%' {
			out.WriteString(s.pad("%"))
			continue
		}
		var arg *Object
		switch {
		case s.index == 0:
			last = next
			next++
		case s.index > 0:
			last = s.index - 1
		}
		if last < 0 || last >= len(args) && args != nil {
			return "", fail(utilPkg+"MissingFormatArgumentException", "Format specifier '%s'", s.text)
		}
		if args != nil {
			arg = args[last]
		}
		t, err := vm.formatOne(l, s, arg)
		if err != nil {
			return "", err
		}
		if s.conv >= 'A' && s.conv <= 'Z' {
			t = upperString(t)
		}
		out.WriteString(t)
	}
	return out.String(), nil
}

func (s formatSpec) check() *failure {
	for i := range s.flags {
		if strings.IndexByte(s.flags[i+1:], s.flags[i]) >= 0 {
			return fail(utilPkg+"DuplicateFormatFlagsException", "Flags = '%c'", s.flags[i])
		}
	}
	noFlags := func(bad string) *failure {
		for _, b := range []byte(bad) {
			if s.has(b) {
				return fail(utilPkg+"FormatFlagsConversionMismatchException", "Conversion = %c, Flags = %c", s.conv|0x20, b)
			}
		}
		return nil
	}
	missing := func() *failure {
		if (s.has('-') || s.has('0')) && s.width < 0 {
			return fail(utilPkg+"MissingFormatWidthException", "%s", s.text)
		}
		return nil
	}
	noPrecision := func() *failure {
		if s.prec >= 0 {
			return fail(utilPkg+"IllegalFormatPrecisionException", "%d", s.prec)
		}
		return nil
	}
	switch s.conv {
	case 'n':
		if s.width >= 0 {
			return fail(utilPkg+"IllegalFormatWidthException", "%d", s.width)
		}
		if s.flags != "" {
			return fail(utilPkg+"IllegalFormatFlagsException", "Flags = '%s'", s.flags)
		}
		return noPrecision()
	case '%':
		if err := noPrecision(); err != nil {
			return err
		}
		if s.flags != "" && s.flags != "-" {
			return fail(utilPkg+"IllegalFormatFlagsException", "Flags = '%s'", s.flags)
		}
		return missing()
	case 'b', 'B', 'h', 'H':
		if err := noFlags("#+ 0,("); err != nil {
			return err
		}
		return missing()
	case 's', 'S':
		if err := noFlags("+ 0,("); err != nil {
			return err
		}
		return missing()
	case 'c', 'C', 't', 'T':
		if err := noPrecision(); err != nil {
			return err
		}
		if err := noFlags("#+ 0,("); err != nil {
			return err
		}
		return missing()
	case 'd', 'o', 'x', 'X':
		if err := missing(); err != nil {
			return err
		}
		if err := noPrecision(); err != nil {
			return err
		}
		bad := "#"
		if s.conv != 'd' {
			bad = ","
		}
		if err := noFlags(bad); err != nil {
			return err
		}
	default:
		if err := missing(); err != nil {
			return err
		}
		bad := map[byte]string{'a': "(,", 'e': ",", 'g': "#"}[s.conv|0x20]
		if err := noFlags(bad); err != nil {
			return err
		}
	}
	if s.has('+') && s.has(' ') || s.has('-') && s.has('0') {
		return fail(utilPkg+"IllegalFormatFlagsException", "Flags = '%s'", s.orderedFlags())
	}
	return nil
}

func (s formatSpec) orderedFlags() string {
	var b strings.Builder
	for _, f := range []byte("-#+ 0,(<") {
		if s.has(f) {
			b.WriteByte(f)
		}
	}
	return b.String()
}

func (s formatSpec) pad(t string) string {
	n := s.width - unitLen(t)
	if n <= 0 {
		return t
	}
	if s.has('-') {
		return t + strings.Repeat(" ", n)
	}
	return strings.Repeat(" ", n) + t
}

func (vm *VM) formatOne(l *Locale, s formatSpec, arg *Object) (string, *failure) {
	badType := func() (string, *failure) {
		name := "java.lang.Object"
		if arg.Class != nil {
			name = strings.ReplaceAll(arg.Class.Name, "/", ".")
		}
		return "", fail(utilPkg+"IllegalFormatConversionException", "%c != %s", s.conv, name)
	}
	cut := func(t string) string {
		if u := units(t); s.prec >= 0 && s.prec < len(u) {
			t = JavaString(u[:s.prec])
		}
		return s.pad(t)
	}
	conv := s.conv | 0x20
	if conv == 's' {
		if s.has('#') {
			return "", fail(utilPkg+"FormatFlagsConversionMismatchException", "Conversion = s, Flags = #")
		}
		return cut(vm.text(arg)), nil
	}
	if conv == 'b' {
		v := arg != nil
		if v {
			if b, ok := arg.Value.(bool); ok {
				v = b
			}
		}
		return cut(strconv.FormatBool(v)), nil
	}
	if arg == nil {
		return cut("null"), nil
	}
	switch conv {
	case 'h':
		return cut(strconv.FormatUint(uint64(uint32(vm.hash(arg))), 16)), nil
	case 'c':
		var r rune
		switch v := arg.Value.(type) {
		case uint16:
			return s.pad(JavaString([]uint16{v})), nil
		case int8:
			r = rune(v)
		case int16:
			r = rune(v)
		case int32:
			r = v
		default:
			return badType()
		}
		if r < 0 || r > 0x10ffff {
			return "", fail(utilPkg+"IllegalFormatCodePointException", "Code point = 0x%x", uint32(r))
		}
		return s.pad(runeText(r)), nil
	case 't':
		return vm.formatDate(s, arg, badType)
	case 'd', 'o', 'x':
		x, size := new(big.Int), 0
		switch v := arg.Value.(type) {
		case int8:
			x, size = big.NewInt(int64(v)), 8
		case int16:
			x, size = big.NewInt(int64(v)), 16
		case int32:
			x, size = big.NewInt(int64(v)), 32
		case int64:
			x, size = big.NewInt(v), 64
		case *big.Int:
			x = v
		default:
			return badType()
		}
		if conv == 'd' {
			return s.pad(s.signed(l, x.Sign() < 0, new(big.Int).Abs(x).String(), "", 0)), nil
		}
		base, prefix := 16, "0x"
		if conv == 'o' {
			base, prefix = 8, "0"
		}
		if !s.has('#') {
			prefix = ""
		}
		if size == 0 {
			return s.pad(s.signed(nil, x.Sign() < 0, new(big.Int).Abs(x).Text(base), prefix, 0)), nil
		}
		for _, f := range []byte("(+ ") { // only a BigInteger has a sign in these
			if s.has(f) {
				return "", fail(utilPkg+"FormatFlagsConversionMismatchException", "Conversion = %c, Flags = %s", conv, string(f))
			}
		}
		if x.Sign() < 0 {
			x = new(big.Int).Add(x, new(big.Int).Lsh(big.NewInt(1), uint(size)))
		}
		t := prefix + x.Text(base)
		if s.has('0') && len(t) < s.width {
			t = prefix + strings.Repeat("0", s.width-len(t)) + t[len(prefix):]
		}
		return s.pad(t), nil
	}
	// floating point
	var v float64
	switch x := arg.Value.(type) {
	case float32:
		v = float64(x)
	case float64:
		v = x
	case *Decimal:
		if conv == 'a' {
			return badType()
		}
		return s.pad(s.decimal(l, x.unscaled.Sign() < 0, new(big.Int).Abs(x.unscaled).String(), len(new(big.Int).Abs(x.unscaled).String())-x.scale)), nil
	default:
		return badType()
	}
	if v != v {
		return s.pad("NaN"), nil
	}
	neg := math.Signbit(v)
	if math.IsInf(v, 0) {
		plain := s
		plain.flags = strings.Map(func(r rune) rune {
			if r == '0' || r == ',' {
				return -1
			}
			return r
		}, s.flags)
		return s.pad(plain.signed(nil, neg, "Infinity", "", 0)), nil
	}
	if conv == 'a' {
		t := hexFloatPrec(math.Abs(v), s.prec)
		return s.pad(s.signed(nil, neg, t[2:], "0x", 0)), nil
	}
	digits, exp, _ := strings.Cut(strconv.FormatFloat(math.Abs(v), 'e', -1, 64), "e")
	n, _ := strconv.Atoi(exp)
	return s.pad(s.decimal(l, neg, strings.Replace(digits, ".", "", 1), n+1)), nil
}

func hexFloatPrec(v float64, prec int) string {
	if prec < 0 || prec >= 13 || v == 0 {
		t := hexFloat(v, 64)
		if v == 0 && prec > 0 {
			t = "0x0." + strings.Repeat("0", prec) + "p0"
		}
		return t
	}
	if prec == 0 {
		prec = 1
	}
	t := strconv.FormatFloat(v, 'x', prec, 64)
	m, e, _ := strings.Cut(t, "p")
	n, _ := strconv.Atoi(e)
	return m + "p" + strconv.Itoa(n)
}

// roundDigits keeps n of the digits, half up. The number is 0.digits * 10^at.
func roundDigits(digits string, at, n int) (string, int) {
	if n < 0 {
		return "0", at
	}
	if n >= len(digits) {
		return digits, at
	}
	up := digits[n] >= '5'
	b := []byte(digits[:n])
	if up {
		i := n - 1
		for ; i >= 0 && b[i] == '9'; i-- {
			b[i] = '0'
		}
		if i >= 0 {
			b[i]++
		} else {
			b = append([]byte{'1'}, b...)
			at++
		}
	}
	return string(b), at
}

// decimal writes 0.digits * 10^at with the conversions e, f and g.
func (s formatSpec) decimal(l *Locale, neg bool, digits string, at int) string {
	prec := s.prec
	if prec < 0 {
		prec = 6
	}
	zero := strings.Trim(digits, "0") == ""
	if zero {
		digits, at = "0", 1
	} else {
		for len(digits) > 1 && digits[0] == '0' {
			digits, at = digits[1:], at-1
		}
	}
	conv := s.conv | 0x20
	if conv == 'g' {
		if prec == 0 {
			prec = 1
		}
		if zero {
			conv, prec = 'f', prec-1
		} else {
			digits, at = roundDigits(digits, at, prec)
			if at > -4 && at <= prec {
				conv, prec = 'f', prec-at
			} else {
				conv, prec = 'e', prec-1
			}
		}
	}
	if conv == 'e' {
		digits, at = roundDigits(digits, at, prec+1)
		digits += strings.Repeat("0", max(prec+1-len(digits), 0))
		exp, mark := at-1, "+"
		if zero {
			exp = 0
		}
		if exp < 0 {
			exp, mark = -exp, "-"
		}
		tail := "e" + mark
		if exp < 10 {
			tail += "0"
		}
		tail += strconv.Itoa(exp)
		return s.signed(l, neg, digits[:1]+s.point(digits[1:prec+1])+tail, "", len(tail))
	}
	digits, at = roundDigits(digits, at, at+prec)
	if at <= 0 {
		digits, at = strings.Repeat("0", min(1-at, prec+1))+digits, 1
	}
	digits += strings.Repeat("0", max(at+prec-len(digits), 0))
	return s.signed(l, neg, digits[:at]+s.point(digits[at:at+prec]), "", 0)
}

func (s formatSpec) point(frac string) string {
	if frac == "" && !s.has('#') {
		return ""
	}
	return "." + frac
}

// signed adds the sign, the separators and the zeros that the flags ask for.
func (s formatSpec) signed(l *Locale, neg bool, t, prefix string, _ int) string {
	point, group := ".", ","
	if l != nil {
		point, group = l.decimalMarks()
	}
	whole, frac := t, ""
	if i := strings.IndexAny(t, ".e"); i >= 0 && (l != nil || s.conv|0x20 != 'x' && s.conv|0x20 != 'a') {
		whole, frac = t[:i], t[i:]
	}
	if s.has(',') {
		for i := len(whole) - 3; i > 0; i -= 3 {
			whole = whole[:i] + "\x00" + whole[i:]
		}
	}
	if strings.HasPrefix(frac, ".") {
		frac = point + frac[1:]
	}
	before, after := "", ""
	switch {
	case neg && s.has('('):
		before, after = "(", ")"
	case neg:
		before = "-"
	case s.has('+'):
		before = "+"
	case s.has(' '):
		before = " "
	}
	before += prefix
	whole = strings.ReplaceAll(whole, "\x00", group)
	if n := s.width - unitLen(before+whole+frac+after); s.has('0') && n > 0 {
		whole = strings.Repeat("0", n) + whole
	}
	return before + whole + frac + after
}

func (vm *VM) zone() *time.Location {
	if z, err := zoneinfo.Load(vm.property("persist.sys.timezone", "UTC")); err == nil {
		return z
	}
	return time.UTC
}

func (vm *VM) formatDate(s formatSpec, arg *Object, badType func() (string, *failure)) (string, *failure) {
	var ms int64
	switch v := arg.Value.(type) {
	case int64:
		ms = v
	case Date:
		ms = int64(v)
	default:
		return badType()
	}
	t := time.UnixMilli(ms).In(vm.zone())
	layouts := map[byte]string{'H': "15", 'I': "03", 'k': "15", 'l': "3", 'M': "04", 'S': "05", 'L': "000", 'N': "000000000", 'p': "pm", 'z': "-0700",
		'B': "January", 'b': "Jan", 'h': "Jan", 'A': "Monday", 'a': "Mon", 'Y': "2006", 'y': "06", 'm': "01", 'd': "02", 'e': "2",
		'R': "15:04", 'T': "15:04:05", 'r': "03:04:05 PM", 'D': "01/02/06", 'F': "2006-01-02"}
	switch s.date {
	case 's':
		return s.pad(strconv.FormatInt(floorDiv(ms, 1000), 10)), nil
	case 'Q':
		return s.pad(strconv.FormatInt(ms, 10)), nil
	case 'C':
		return s.pad(t.Format("2006")[:2]), nil
	case 'j':
		return s.pad(strconv.Itoa(1000 + t.YearDay())[1:]), nil
	case 'L', 'N':
		return s.pad(t.Format("." + layouts[s.date])[1:]), nil
	case 'k':
		return s.pad(strconv.Itoa(t.Hour())), nil
	}
	switch s.date {
	case 'Z':
		return s.pad(zoneName(t)), nil
	case 'c':
		return s.pad(Date(ms).javaText(vm)), nil
	}
	if layout := layouts[s.date]; layout != "" {
		return s.pad(t.Format(layout)), nil
	}
	return "", fail(utilPkg+"UnknownFormatConversionException", "Conversion = 't%c'", s.date)
}
