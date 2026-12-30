package dvm

import (
	"archive/zip"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

// The resources of the APK: its resources.arsc, read as Android's ResourceTypes.cpp does.

// The types of a value that matter here.
const (
	resNull       = 0
	resReference  = 1
	resString     = 3
	resFloat      = 4
	resDimension  = 5
	resFraction   = 6
	resDynamicRef = 7
	resFirstInt   = 0x10
	resHex        = 0x11
	resBool       = 0x12
	resFirstColor = 0x1c
	resLastColor  = 0x1f
	resLastInt    = 0x1f
)

type resValue struct {
	typ  byte
	data uint32
	bag  []resValue // of an array and the like, by the order they are in
	name uint32     // in a bag
}

// resConfig is what a value is for.
type resConfig struct {
	mcc, mnc                    uint16
	language, country           string
	script                      string
	orientation, touch          byte
	density                     uint16
	keyboard, navigation, input byte
	width, height               uint16
	sdk                         uint16
	layout, mode                byte
	smallest, widthDp, heightDp uint16
	layout2                     byte
}

type resEntry struct {
	config resConfig
	value  resValue
}

type resName struct{ pkg, typ, entry string }

// resTable is a resources.arsc.
type resTable struct {
	strings []string
	styled  int // how many of them, the first ones, have a style
	entries map[uint32][]resEntry
	names   map[uint32]resName
}

var errResources = errors.New("not a table of resources")

func parseResources(b []byte) (*resTable, error) {
	t := &resTable{entries: map[uint32][]resEntry{}, names: map[uint32]resName{}}
	r := &reader{b: b}
	kind, head, _, _ := r.u16(), int(r.u16()), r.u32(), r.u32()
	if kind != 2 || r.err != nil || head < 12 {
		return nil, errResources
	}
	r.take(head - 12)
	for len(r.b) >= 8 {
		kind, body := r.block()
		if r.err != nil {
			return nil, r.err
		}
		switch kind {
		case 1:
			var err error
			if t.strings, err = parseStringPool(body); err != nil {
				return nil, err
			}
			s := &reader{b: body}
			s.take(12)
			t.styled = int(s.u32())
		case 0x0200:
			if err := t.addPackage(body); err != nil {
				return nil, err
			}
		}
	}
	return t, nil
}

// block takes a chunk, whole.
func (r *reader) block() (kind uint16, all []byte) {
	h := &reader{b: r.b}
	kind, _, size := h.u16(), h.u16(), h.u32()
	if h.err != nil || size < 8 {
		r.err = errTruncated
		return 0, nil
	}
	return kind, r.take(int(size))
}

func (t *resTable) addPackage(b []byte) error {
	r := &reader{b: b}
	r.u16()
	head := int(r.u16())
	r.u32()
	id := r.u32()
	u := make([]uint16, 128)
	for i := range u {
		u[i] = r.u16()
	}
	name := string(utf16.Decode(u[:max(slices.Index(u, 0), 0)]))
	r.u32() // where the pools are: they come in order
	if r.err != nil || head > len(b) {
		return errTruncated
	}
	r = &reader{b: b[head:]}
	var types, keys []string
	for len(r.b) >= 8 {
		kind, body := r.block()
		if r.err != nil {
			return r.err
		}
		switch kind {
		case 1:
			pool, err := parseStringPool(body)
			if err != nil {
				return err
			}
			if types == nil {
				types = pool
			} else {
				keys = pool
			}
		case 0x0201:
			if err := t.addType(body, id, name, types, keys); err != nil {
				return err
			}
		}
	}
	return nil
}

func (t *resTable) addType(b []byte, pkg uint32, pkgName string, types, keys []string) error {
	r := &reader{b: b}
	r.u16()
	head := int(r.u16())
	r.u32()
	first := r.take(4)
	count, start := int(r.u32()), int(r.u32())
	if r.err != nil || head > len(b) || start > len(b) || count > len(b) {
		return errTruncated
	}
	config := parseConfig(r)
	typ := int(first[0])
	typeName := ""
	if typ > 0 && typ <= len(types) {
		typeName = types[typ-1]
	}
	index := &reader{b: b[head:]}
	for i := range count {
		entry, at := uint32(i), 0
		switch {
		case first[1]&1 != 0: // sparse
			entry, at = uint32(index.u16()), 4*int(index.u16())
		case first[1]&2 != 0: // in 16 bits
			if at = 4 * int(index.u16()); at == 4*0xffff {
				continue
			}
		default:
			v := index.u32()
			if v == 0xffffffff {
				continue
			}
			at = int(v)
		}
		if index.err != nil || start+at > len(b) {
			return errTruncated
		}
		e := &reader{b: b[start+at:]}
		size, flags, key := e.u16(), e.u16(), e.u32()
		v := resValue{}
		switch {
		case flags&8 != 0: // compact: a key, the type and the value
			v, key = resValue{typ: byte(flags >> 8), data: key}, uint32(size)
		case flags&1 != 0:
			e.u32() // the parent
			n := int(e.u32())
			if n > len(e.b)/12 {
				return errTruncated
			}
			v.bag = make([]resValue, n)
			for k := range v.bag {
				name := e.u32()
				v.bag[k] = parseValue(e)
				v.bag[k].name = name
			}
		default:
			v = parseValue(e)
		}
		if e.err != nil {
			return e.err
		}
		id := pkg<<24 | uint32(typ)<<16 | entry
		t.entries[id] = append(t.entries[id], resEntry{config, v})
		if int(key) < len(keys) {
			t.names[id] = resName{pkgName, typeName, keys[key]}
		}
	}
	return nil
}

func parseValue(r *reader) resValue {
	r.u16()
	kind := r.take(2)
	data := r.u32()
	if r.err != nil {
		return resValue{}
	}
	return resValue{typ: kind[1], data: data}
}

func parseConfig(r *reader) (c resConfig) {
	size := int(r.u32())
	body := make([]byte, 64) // an older one is shorter
	copy(body, r.take(max(min(size, len(r.b)+4)-4, 0)))
	if r.err != nil {
		return c
	}
	b := &reader{b: body}
	c.mcc, c.mnc = b.u16(), b.u16()
	code := func(p []byte, base byte) string {
		if p[0]&0x80 != 0 { // three letters in five bits each
			return string([]byte{base + p[1]&0x1f, base + p[1]>>5 + p[0]&3<<3, base + p[0]>>2&0x1f})
		}
		return strings.TrimRight(string(p), "\x00")
	}
	c.language, c.country = code(b.take(2), 'a'), code(b.take(2), '0')
	p := b.take(2)
	c.orientation, c.touch, c.density = p[0], p[1], b.u16()
	p = b.take(4)
	c.keyboard, c.navigation, c.input = p[0], p[1], p[2]
	c.width, c.height, c.sdk = b.u16(), b.u16(), b.u16()
	b.u16()
	p = b.take(4)
	c.layout, c.mode, c.smallest = p[0], p[1], uint16(p[2])|uint16(p[3])<<8
	c.widthDp, c.heightDp = b.u16(), b.u16()
	c.script = strings.TrimRight(string(b.take(4)), "\x00")
	b.take(8)
	c.layout2 = b.take(1)[0]
	return c
}

// device is the configuration of the device, to choose by.
func (vm *VM) device() resConfig {
	l := vm.locale()
	d := resConfig{language: l.Language, country: l.Country, sdk: uint16(max(vm.host.API, 23)), density: 160}
	if vm.host.Configuration == nil {
		return d
	}
	h := vm.host.Configuration()
	d.mcc, d.mnc, d.density = uint16(h.MCC), uint16(h.MNC), uint16(h.Density)
	d.orientation, d.touch, d.keyboard, d.navigation = byte(h.Orientation), byte(h.Touchscreen), byte(h.Keyboard), byte(h.Navigation)
	d.width, d.height = uint16(h.Width), uint16(h.Height)
	d.smallest, d.widthDp, d.heightDp = uint16(h.SmallestDp), uint16(h.WidthDp), uint16(h.HeightDp)
	d.layout, d.mode, d.layout2 = byte(h.ScreenSize)|byte(h.Long)<<4|1<<6, byte(h.Type)|byte(h.Night)<<4, byte(h.Round)
	d.input = byte(h.KeysHidden)
	return d
}

// fits is ResTable_config::match.
func (c *resConfig) fits(d *resConfig) bool {
	is := func(mine, theirs uint16) bool { return mine == 0 || mine == theirs }
	upTo := func(mine, theirs uint16) bool { return mine == 0 || mine <= theirs }
	bits := func(mine, theirs, mask byte) bool { return is(uint16(mine&mask), uint16(theirs&mask)) }
	switch {
	case !is(c.mcc, d.mcc), !is(c.mnc, d.mnc):
		return false
	case c.language != "" && (oldLanguage(c.language) != oldLanguage(d.language) || c.country != "" && c.country != d.country):
		return false
	case !bits(c.layout, d.layout, 0xc0), !upTo(uint16(c.layout&0x0f), uint16(d.layout&0x0f)), !bits(c.layout, d.layout, 0x30), !bits(c.layout2, d.layout2, 3):
		return false
	case !bits(c.mode, d.mode, 0x0f), !bits(c.mode, d.mode, 0x30), !upTo(c.smallest, d.smallest), !upTo(c.widthDp, d.widthDp), !upTo(c.heightDp, d.heightDp):
		return false
	case !is(uint16(c.orientation), uint16(d.orientation)), !is(uint16(c.touch), uint16(d.touch)), !bits(c.input, d.input, 3) && !(c.input&3 == 1 && d.input&3 == 3), !bits(c.input, d.input, 0x0c):
		return false
	case !is(uint16(c.keyboard), uint16(d.keyboard)), !is(uint16(c.navigation), uint16(d.navigation)):
		return false
	}
	return upTo(c.width, d.width) && upTo(c.height, d.height) && upTo(c.sdk, d.sdk)
}

func oldLanguage(l string) string {
	switch l {
	case "he":
		return "iw"
	case "id":
		return "in"
	case "yi":
		return "ji"
	case "fil":
		return "tl"
	}
	return l
}

// better is ResTable_config::isBetterThan: which of two that fit is the closer one.
func (c *resConfig) better(o *resConfig, d *resConfig) bool {
	given := func(a, b uint16) int { // the one that says something
		if (a == 0) == (b == 0) {
			return 0
		} else if a != 0 {
			return 1
		}
		return -1
	}
	more := func(a, b uint16) int { return int(a) - int(b) }
	text := func(s string) uint16 { return uint16(len(s)) }
	night := func(m byte) uint16 { return uint16(m & 0x30) }
	for _, v := range []int{given(c.mcc, o.mcc), given(c.mnc, o.mnc), given(text(c.language), text(o.language)), given(text(c.country), text(o.country)),
		given(uint16(c.layout&0xc0), uint16(o.layout&0xc0)), more(c.smallest, o.smallest),
		more(c.widthDp, o.widthDp) + more(c.heightDp, o.heightDp), // the least that is left of the screen
		more(uint16(c.layout&0x0f), uint16(o.layout&0x0f)), given(uint16(c.layout&0x30), uint16(o.layout&0x30)), given(uint16(c.layout2&3), uint16(o.layout2&3)),
		given(uint16(c.orientation), uint16(o.orientation)), given(uint16(c.mode&0x0f), uint16(o.mode&0x0f)), given(night(c.mode), night(o.mode))} {
		if v != 0 {
			return v > 0
		}
	}
	if c.density != o.density {
		return betterDensity(c.density, o.density, d.density)
	}
	for _, v := range []int{given(uint16(c.touch), uint16(o.touch)), given(uint16(c.input&3), uint16(o.input&3)), given(uint16(c.input&0x0c), uint16(o.input&0x0c)),
		given(uint16(c.keyboard), uint16(o.keyboard)), given(uint16(c.navigation), uint16(o.navigation)),
		more(c.width, o.width) + more(c.height, o.height), more(c.sdk, o.sdk)} {
		if v != 0 {
			return v > 0
		}
	}
	return false
}

func betterDensity(a, b, want uint16) bool {
	const medium, anyDensity = 160, 0xfffe
	fix := func(v uint16) int {
		if v == 0 {
			return medium
		}
		return int(v)
	}
	x, y, w := fix(a), fix(b), fix(want)
	if x == anyDensity {
		return true
	} else if y == anyDensity {
		return false
	}
	if w == anyDensity {
		w = medium
	}
	high, low, isHigh := x, y, true
	if low > high {
		high, low, isHigh = low, high, false
	}
	switch {
	case w >= high:
		return isHigh
	case low >= w:
		return !isHigh
	case (2*low-w)*high > w*w: // scaling down looks better than scaling up twice as much
		return !isHigh
	}
	return isHigh
}

// value is what a resource is on this device, with references followed.
func (vm *VM) resource(id uint32) (v resValue, ok bool) {
	t, err := vm.resTable()
	if err != nil {
		return v, false
	}
	d := vm.device()
	for range 20 {
		var best *resEntry
		for i := range t.entries[id] {
			if e := &t.entries[id][i]; e.config.fits(&d) && (best == nil || e.config.better(&best.config, &d)) {
				best = e
			}
		}
		if best == nil {
			return v, false
		}
		v = best.value
		if v.bag != nil || v.typ != resReference && v.typ != resDynamicRef || v.data == 0 {
			return v, true
		}
		id = v.data
	}
	return v, false
}

// resTable reads the table of the APK the first time that something is asked of it.
func (vm *VM) resTable() (*resTable, error) {
	vm.mu.Lock()
	t := vm.resources
	vm.mu.Unlock()
	if t != nil {
		return t, nil
	}
	if vm.app.APKPath == "" {
		return nil, errResources
	}
	b, err := vm.ReadAPK("resources.arsc")
	if err == nil {
		t, err = parseResources(b)
	}
	if err != nil {
		return nil, err
	}
	vm.mu.Lock()
	vm.resources = t
	vm.mu.Unlock()
	return t, nil
}

// text is TypedValue.coerceToString.
func (t *resTable) text(v resValue) (string, bool) {
	switch {
	case v.typ == resString:
		if int(v.data) < len(t.strings) {
			return t.strings[v.data], true
		}
	case v.typ == resFloat:
		return javaFloat(float64(math.Float32frombits(v.data)), 32), true
	case v.typ == resDimension:
		return javaFloat(float64(complexNumber(v.data)), 32) + []string{"px", "dip", "sp", "pt", "in", "mm", "", ""}[v.data&7], true
	case v.typ == resFraction:
		return javaFloat(float64(complexNumber(v.data)*100), 32) + []string{"%", "%p", "", ""}[v.data&3], true
	case v.typ == resHex:
		return "0x" + strconv.FormatUint(uint64(v.data), 16), true
	case v.typ == resBool:
		return strconv.FormatBool(v.data != 0), true
	case v.typ >= resFirstColor && v.typ <= resLastColor:
		return "#" + strconv.FormatUint(uint64(v.data), 16), true
	case v.typ >= resFirstInt && v.typ <= resLastInt:
		return strconv.Itoa(int(int32(v.data))), true
	}
	return "", false
}

// complexNumber is TypedValue.complexToFloat.
func complexNumber(v uint32) float32 {
	const mantissa = 1.0 / (1 << 8)
	scale := []float32{mantissa, mantissa / (1 << 7), mantissa / (1 << 15), mantissa / (1 << 23)}[v>>4&3]
	return float32(int32(v&0xffffff00)) * scale
}

func init() {
	const (
		S  = "Ljava/lang/String;"
		CS = "Ljava/lang/CharSequence;"
		IS = "Ljava/io/InputStream;"
		R  = "Landroid/content/res/Resources;"
	)
	hexID := func(id uint32) string { return "#0x" + strconv.FormatUint(uint64(id), 16) }
	missing := func(c *call, format string, args ...any) any {
		return c.throwf("android/content/res/Resources$NotFoundException", format, args...)
	}
	// of makes a method of Resources out of what to do with the value of argument 0. The
	// system's own are not here.
	of := func(what string, f func(c *call, t *resTable, id uint32, v resValue) any) javaFunc {
		return func(c *call) any {
			id := uint32(c.int(0))
			t, err := c.vm.resTable()
			if c.unknown = err != nil || id>>24 == 1; c.unknown {
				return nil
			}
			v, ok := c.vm.resource(id)
			if !ok {
				return missing(c, "%s %s", what, hexID(id))
			}
			return f(c, t, id, v)
		}
	}
	text := func(styled bool) javaFunc {
		return of("String resource ID", func(c *call, t *resTable, id uint32, v resValue) any {
			s, ok := t.text(v)
			if v.bag != nil || !ok {
				return missing(c, "String resource ID %s", hexID(id))
			}
			c.unknown = styled && v.typ == resString && int(v.data) < t.styled
			return c.vm.str(s)
		})
	}
	wrongType := func(c *call, id uint32, v resValue) any {
		return missing(c, "Resource ID %s type #0x%x is not valid", hexID(id), v.typ)
	}
	number := func(f func(c *call, data uint32) any) javaFunc {
		return of("Resource ID", func(c *call, t *resTable, id uint32, v resValue) any {
			if v.bag != nil || v.typ < resFirstInt || v.typ > resLastInt {
				return wrongType(c, id, v)
			}
			return f(c, v.data)
		})
	}
	integer := number(func(_ *call, data uint32) any { return int32(data) })
	color := func(c *call) any {
		if v, ok := c.vm.resource(uint32(c.int(0))); ok && v.typ == resString { // of the states of a view
			c.unknown = true
			return nil
		}
		return integer(c)
	}
	array := func(what string, f func(c *call, t *resTable, bag []resValue) any) javaFunc {
		return of(what, func(c *call, t *resTable, id uint32, v resValue) any {
			if v.bag == nil {
				return missing(c, "%s %s", what, hexID(id))
			}
			bag := slices.Clone(v.bag)
			for i, e := range bag {
				if e.typ == resReference {
					bag[i], _ = c.vm.resource(e.data)
				}
			}
			return f(c, t, bag)
		})
	}
	dimension := func(f func(v float64, raw float32) any) javaFunc {
		return of("Resource ID", func(c *call, t *resTable, id uint32, v resValue) any {
			if v.bag != nil || v.typ != resDimension {
				return wrongType(c, id, v)
			}
			if c.unknown = c.vm.host.Configuration == nil; c.unknown {
				return nil
			}
			raw := complexNumber(v.data)
			dpi := float32(c.vm.host.Configuration().Density)
			px := raw * []float32{1, dpi / 160, dpi / 160, dpi / 72, dpi, dpi / 25.4, 1, 1}[v.data&7]
			return f(float64(px), raw)
		})
	}
	name := func(part func(n resName) string) javaFunc {
		return func(c *call) any {
			t, err := c.vm.resTable()
			id := uint32(c.int(0))
			if c.unknown = err != nil || id>>24 == 1; c.unknown {
				return nil
			}
			n, ok := t.names[id]
			if !ok {
				return missing(c, "Unable to find resource ID %s", hexID(id))
			}
			return c.vm.str(part(n))
		}
	}
	define("Resources", map[string]javaFunc{
		"getAssets()Landroid/content/res/AssetManager;": func(c *call) any { return c.vm.AssetManager() },
		"getString(I)" + S: text(false),
		"getText(I)" + CS:  text(true),
		"getString(I[Ljava/lang/Object;)" + S: func(c *call) any {
			f, _ := text(false)(c).(*Object)
			if c.threw() || f == nil {
				return nil
			}
			args, _ := c.vm.itemsOf(c.obj(1))
			l := c.vm.locale()
			s, bad := c.vm.format(&l, f.Value.(string), args)
			if bad != nil {
				return c.throwf(bad.class, "%s", bad.Error())
			}
			return c.vm.str(s)
		},
		"getInteger(I)I": integer,
		"getColor(I)I":   color,
		"getColor(ILandroid/content/res/Resources$Theme;)I": color,
		"getBoolean(I)Z":              number(func(_ *call, data uint32) any { return data != 0 }),
		"getDimension(I)F":            dimension(func(v float64, _ float32) any { return float32(v) }),
		"getDimensionPixelOffset(I)I": dimension(func(v float64, _ float32) any { return int32(v) }),
		"getDimensionPixelSize(I)I": dimension(func(v float64, raw float32) any {
			switch n := int32(math.Floor(v + 0.5)); {
			case n != 0:
				return n
			case raw == 0:
				return int32(0)
			case raw > 0:
				return int32(1)
			}
			return int32(-1)
		}),
		"getFloat(I)F": of("Resource ID", func(c *call, _ *resTable, id uint32, v resValue) any {
			if v.typ != resFloat {
				return wrongType(c, id, v)
			}
			return math.Float32frombits(v.data)
		}),
		"getStringArray(I)[" + S: array("String array resource ID", func(c *call, t *resTable, bag []resValue) any {
			items := make([]*Object, len(bag))
			for i, v := range bag {
				if s, ok := t.text(v); ok {
					items[i] = c.vm.str(s)
				}
			}
			return c.vm.object("["+S, items)
		}),
		"getIntArray(I)[I": array("Int array resource ID", func(c *call, _ *resTable, bag []resValue) any {
			out := make([]int32, len(bag))
			for i, v := range bag {
				out[i] = int32(v.data)
			}
			return c.vm.object("[I", out)
		}),
		"openRawResource(I)" + IS: of("Resource ID", func(c *call, t *resTable, id uint32, v resValue) any {
			path := "(null)"
			if v.typ == resString {
				path, _ = t.text(v)
				if b, err := c.vm.ReadAPK(path); err == nil {
					return NewInputStream(c.vm, b)
				}
			}
			return missing(c, "File %s from resource ID %s", path, hexID(id))
		}),
		"getResourceName(I)" + S:        name(func(n resName) string { return n.pkg + ":" + n.typ + "/" + n.entry }),
		"getResourcePackageName(I)" + S: name(func(n resName) string { return n.pkg }),
		"getResourceTypeName(I)" + S:    name(func(n resName) string { return n.typ }),
		"getResourceEntryName(I)" + S:   name(func(n resName) string { return n.entry }),
		"getIdentifier(" + S + S + S + ")I": func(c *call) any {
			if c.obj(0) == nil {
				return c.throwf("java/lang/NullPointerException", "name is null")
			}
			n := c.str(0)
			if id, err := strconv.Atoi(n); err == nil {
				return int32(id)
			}
			want := resName{entry: n}
			if c.obj(1) != nil {
				want.typ = c.str(1)
			}
			if c.obj(2) != nil {
				want.pkg = c.str(2)
			}
			if pkg, rest, ok := strings.Cut(want.entry, ":"); ok {
				want.pkg, want.entry = pkg, rest
			}
			if typ, rest, ok := strings.Cut(want.entry, "/"); ok {
				want.typ, want.entry = typ, rest
			}
			t, err := c.vm.resTable()
			if c.unknown = err != nil || want.pkg == "android"; c.unknown {
				return nil
			}
			for id, n := range t.names {
				if n == want {
					return int32(id)
				}
			}
			return int32(0)
		},
	})
	for _, sig := range []string{"getString(I)" + S, "getText(I)" + CS, "getColor(I)I", "getString(I[Ljava/lang/Object;)" + S} {
		methods["Context."+sig] = methods["Resources."+sig]
	}
	methods["AssetManager.open("+S+"I)"+IS] = func(c *call) any { return methods["AssetManager.open("+S+")"+IS](c) }
	methods["AssetManager.close()V"] = func(*call) any { return nil }
	methods["AssetManager.list("+S+")["+S] = func(c *call) any {
		dir := c.str(0)
		if c.threw() {
			return nil
		}
		z, err := zip.OpenReader(c.vm.app.APKPath)
		if c.unknown = err != nil; c.unknown {
			return nil
		}
		defer z.Close()
		prefix := "assets/"
		if dir != "" {
			prefix += strings.Trim(dir, "/") + "/"
		}
		names := []string{}
		for _, f := range z.File { // with the directories, which are only parts of names
			if rest, ok := strings.CutPrefix(f.Name, prefix); ok && rest != "" {
				first, _, _ := strings.Cut(rest, "/")
				names = append(names, first)
			}
		}
		slices.Sort(names)
		return c.vm.stringArray(slices.Compact(names))
	}
}
