package dvm

import (
	"bytes"
	"encoding/xml"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
)

// preferences is the payload of a SharedPreferences: a file of the guest's.
type preferences struct {
	path   string
	values *Map // a HashMap, of whose order the file is
	read   bool
}

func (*preferences) javaKind() string { return "SharedPreferences" }
func (p *preferences) cloneWith(c cloner) any {
	return &preferences{p.path, p.values.cloneWith(c).(*Map), p.read}
}

// editor is the payload of a SharedPreferences.Editor.
type editor struct {
	of      *Object
	changes *Map // null for one that goes
	clear   bool
}

func (*editor) javaKind() string { return "PreferencesEditor" }
func (e *editor) cloneWith(c cloner) any {
	return &editor{c.object(e.of), e.changes.cloneWith(c).(*Map), e.clear}
}

// preferencesOf is the one object that there is for a name.
func (vm *VM) preferencesOf(name string) *Object {
	path := vm.app.DataDir() + "/shared_prefs/" + name + ".xml"
	return vm.constant("preferences "+path, "android/app/SharedPreferencesImpl", &preferences{path: path, values: newMap(vm, "java/util/HashMap")})
}

// load reads the file, the first time that something is asked. One that is not there, or
// is not one, is empty.
func (p *preferences) load(c *call) {
	if p.read || c.vm.host.Files == nil {
		return
	}
	p.read = true
	b, ok := c.fileContent(p.path)
	if !ok {
		return
	}
	d := xml.NewDecoder(bytes.NewReader(b))
	var name string
	var set *Map
	var text strings.Builder
	put := func(v *Object) { p.values.put(c.vm.str(name), v) }
	for {
		t, err := d.Token()
		if err != nil {
			if err != io.EOF {
				p.values.clear()
			}
			return
		}
		switch t := t.(type) {
		case xml.StartElement:
			text.Reset()
			value := ""
			for _, a := range t.Attr {
				if a.Name.Local == "name" {
					name = a.Value
				} else if a.Name.Local == "value" {
					value = a.Value
				}
			}
			switch t.Name.Local {
			case "int":
				n, _ := strconv.ParseInt(value, 10, 32)
				put(c.vm.object("java/lang/Integer", int32(n)))
			case "long":
				n, _ := strconv.ParseInt(value, 10, 64)
				put(c.vm.object("java/lang/Long", n))
			case "float":
				f, _ := strconv.ParseFloat(value, 32)
				put(c.vm.object("java/lang/Float", float32(f)))
			case "boolean":
				put(c.vm.object("java/lang/Boolean", value == "true"))
			case "set":
				set = newMap(c.vm, "java/util/HashSet")
				put(c.vm.object("java/util/HashSet", set))
			}
		case xml.CharData:
			text.Write(t)
		case xml.EndElement:
			switch t.Name.Local {
			case "string":
				if set != nil {
					set.put(c.vm.str(text.String()), nil)
				} else {
					put(c.vm.str(text.String()))
				}
			case "set":
				set = nil
			}
		}
	}
}

var preferenceText = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")

func escapePreference(s string) string {
	s = preferenceText.Replace(s)
	if !strings.ContainsFunc(s, func(r rune) bool { return r < ' ' }) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if r < ' ' {
			b.WriteString("&#" + strconv.Itoa(int(r)) + ";")
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// save writes the file, as XmlUtils does.
func (p *preferences) save(c *call) bool {
	if c.vm.host.Files == nil {
		return true // only here, then
	}
	var b strings.Builder
	b.WriteString("<?xml version='1.0' encoding='utf-8' standalone='yes' ?>\n")
	all := p.values.ordered()
	if len(all) == 0 {
		b.WriteString("<map />\n")
	} else {
		b.WriteString("<map>\n")
	}
	for _, e := range all {
		name := ` name="` + escapePreference(c.vm.text(e.Key)) + `"`
		one := func(kind string) {
			b.WriteString("    <" + kind + name + ` value="` + c.vm.text(e.Value) + "\" />\n")
		}
		switch v := e.Value.Value.(type) {
		case string:
			b.WriteString("    <string" + name + ">" + escapePreference(v) + "</string>\n")
		case int32:
			one("int")
		case int64:
			one("long")
		case float32:
			one("float")
		case bool:
			one("boolean")
		case *Map:
			if v.size() == 0 {
				b.WriteString("    <set" + name + " />\n")
				continue
			}
			b.WriteString("    <set" + name + ">\n")
			for _, k := range v.keys() {
				b.WriteString("        <string>" + escapePreference(c.vm.text(k)) + "</string>\n")
			}
			b.WriteString("    </set>\n")
		}
	}
	if len(all) > 0 {
		b.WriteString("</map>\n")
	}
	dir := p.path[:strings.LastIndexByte(p.path, '/')]
	if _, _, _, ok := c.vm.host.Files.FileStat(dir); !ok {
		c.vm.host.Files.FileMkdir(dir)
	}
	return c.writeContent(p.path, []byte(b.String()))
}

// fileContent is a whole file of the guest's.
func (c *call) fileContent(path string) ([]byte, bool) {
	fd := c.vm.host.Files.FileOpen(path, openRead)
	if fd < 0 {
		return nil, false
	}
	defer c.vm.host.Files.FileClose(fd)
	var all []byte
	buf := make([]byte, 32<<10)
	for {
		n := c.vm.host.Files.FileRead(fd, buf)
		if n <= 0 {
			return all, n == 0
		}
		all = append(all, buf[:n]...)
	}
}

func (c *call) writeContent(path string, b []byte) bool {
	fd := c.vm.host.Files.FileOpen(path, openWrite|openTruncate)
	if fd < 0 {
		return false
	}
	defer c.vm.host.Files.FileClose(fd)
	for len(b) > 0 {
		n := c.vm.host.Files.FileWrite(fd, b)
		if n <= 0 {
			return false
		}
		b = b[n:]
	}
	return true
}

func init() {
	const (
		S    = "Ljava/lang/String;"
		Set  = "Ljava/util/Set;"
		SP   = "Landroid/content/SharedPreferences;"
		Ed   = "Landroid/content/SharedPreferences$Editor;"
		Ctx  = "Landroid/content/Context;"
		F    = "Ljava/io/File;"
		B    = "Landroid/os/IBinder;"
		App  = "Landroid/app/Application;"
		path = "File %s contains a path separator"
	)
	prefs := func(c *call) *preferences {
		p := c.recv.Value.(*preferences)
		p.load(c)
		return p
	}
	known := func(c *call) bool {
		c.unknown = c.unknown || c.vm.app.PackageName == ""
		return !c.unknown
	}
	methods["Context.getSharedPreferences("+S+"I)"+SP] = func(c *call) any {
		name := "null"
		if c.obj(0) != nil {
			name = c.str(0)
		}
		if !known(c) {
			return nil
		}
		if strings.Contains(name, "/") {
			return c.throwf(exIllegal, path, name)
		}
		return c.vm.preferencesOf(name)
	}
	byDefault := func(c *call) any {
		if c.null = c.obj(0) == nil; c.null || !known(c) {
			return nil
		}
		return c.vm.preferencesOf(c.vm.app.PackageName + "_preferences")
	}
	statics["android/preference/PreferenceManager->getDefaultSharedPreferences("+Ctx+")"+SP] = byDefault
	statics["androidx/preference/PreferenceManager->getDefaultSharedPreferences("+Ctx+")"+SP] = byDefault
	get := func(like string, zero any, other func(c *call) any) javaFunc {
		return func(c *call) any {
			key := c.obj(0)
			if key == nil {
				return other(c)
			}
			e := prefs(c).values.find(key)
			if e == nil || e.Value == nil {
				return other(c)
			}
			_, isSet := e.Value.Value.(*Map)
			switch zero.(type) {
			case string:
				if _, ok := e.Value.Value.(string); ok {
					return e.Value
				}
			case *Map:
				if isSet {
					return e.Value
				}
			case int32:
				if v, ok := e.Value.Value.(int32); ok {
					return v
				}
			case int64:
				if v, ok := e.Value.Value.(int64); ok {
					return v
				}
			case float32:
				if v, ok := e.Value.Value.(float32); ok {
					return v
				}
			case bool:
				if v, ok := e.Value.Value.(bool); ok {
					return v
				}
			}
			return c.badCast(e.Value, &Object{Class: c.vm.ResolveClass(like)})
		}
	}
	object := func(c *call) any { return c.obj(1) }
	define("SharedPreferences", map[string]javaFunc{
		"contains(" + S + ")Z":                func(c *call) any { return c.obj(0) != nil && prefs(c).values.find(c.obj(0)) != nil },
		"getString(" + S + S + ")" + S:        get("java/lang/String", "", object),
		"getStringSet(" + S + Set + ")" + Set: get("java/util/Set", &Map{}, object),
		"getInt(" + S + "I)I":                 get("java/lang/Integer", int32(0), func(c *call) any { return int32(c.int(1)) }),
		"getLong(" + S + "J)J":                get("java/lang/Long", int64(0), func(c *call) any { return c.long(1) }),
		"getFloat(" + S + "F)F":               get("java/lang/Float", float32(0), func(c *call) any { return c.float(1) }),
		"getBoolean(" + S + "Z)Z":             get("java/lang/Boolean", false, func(c *call) any { return c.args.GetBooleanArg(1) }),
		"getAll()Ljava/util/Map;": func(c *call) any {
			m := newMap(c.vm, "java/util/HashMap")
			for _, e := range prefs(c).values.ordered() {
				m.put(e.Key, e.Value)
			}
			return c.vm.object("java/util/HashMap", m)
		},
		"edit()" + Ed: func(c *call) any {
			prefs(c)
			return c.vm.object("android/app/SharedPreferencesImpl$EditorImpl", &editor{of: c.recv, changes: newMap(c.vm, "java/util/HashMap")})
		},
	})
	put := func(value func(c *call) *Object) javaFunc {
		return func(c *call) any {
			key := c.obj(0)
			if key == nil {
				c.unknown = true
				return nil
			}
			c.recv.Value.(*editor).changes.put(key, value(c))
			return c.recv
		}
	}
	commit := func(c *call) bool {
		e := c.recv.Value.(*editor)
		p := e.of.Value.(*preferences)
		if e.clear {
			p.values.clear()
			e.clear = false
		}
		for _, change := range e.changes.ordered() {
			if change.Value == nil {
				p.values.remove(change.Key)
			} else {
				p.values.put(change.Key, change.Value)
			}
		}
		e.changes = newMap(c.vm, "java/util/HashMap")
		return p.save(c)
	}
	define("PreferencesEditor", map[string]javaFunc{
		"commit()Z":                     func(c *call) any { return commit(c) },
		"apply()V":                      func(c *call) any { commit(c); return nil },
		"clear()" + Ed:                  func(c *call) any { c.recv.Value.(*editor).clear = true; return c.recv },
		"remove(" + S + ")" + Ed:        put(func(*call) *Object { return nil }),
		"putString(" + S + S + ")" + Ed: put(func(c *call) *Object { return c.obj(1) }),
		"putStringSet(" + S + Set + ")" + Ed: put(func(c *call) *Object {
			if c.obj(1) == nil {
				return nil
			}
			copied := newMap(c.vm, "java/util/HashSet")
			items, ok := c.vm.itemsOf(c.obj(1))
			c.unknown = !ok
			for _, o := range items {
				copied.put(o, nil)
			}
			return c.vm.object("java/util/HashSet", copied)
		}),
		"putInt(" + S + "I)" + Ed:     put(func(c *call) *Object { return c.vm.object("java/lang/Integer", int32(c.int(1))) }),
		"putLong(" + S + "J)" + Ed:    put(func(c *call) *Object { return c.vm.object("java/lang/Long", c.long(1)) }),
		"putFloat(" + S + "F)" + Ed:   put(func(c *call) *Object { return c.vm.object("java/lang/Float", c.float(1)) }),
		"putBoolean(" + S + "Z)" + Ed: put(func(c *call) *Object { return c.vm.object("java/lang/Boolean", c.args.GetBooleanArg(1)) }),
	})

	// ---- the files of an application
	own := func(c *call) (string, bool) {
		name := c.str(0)
		if c.threw() || !known(c) {
			return "", false
		}
		if c.unknown = c.vm.host.Files == nil; c.unknown {
			return "", false
		}
		if strings.Contains(name, "/") {
			c.throwf(exIllegal, path, name)
			return "", false
		}
		return c.vm.app.DataDir() + "/files/" + name, true
	}
	define("Context", map[string]javaFunc{
		"openFileInput(" + S + ")Ljava/io/FileInputStream;": func(c *call) any {
			if p, ok := own(c); ok {
				if f := c.openFile(p, openRead); f != nil {
					return c.vm.object("java/io/FileInputStream", f)
				}
			}
			return nil
		},
		"openFileOutput(" + S + "I)Ljava/io/FileOutputStream;": func(c *call) any {
			p, ok := own(c)
			if !ok {
				return nil
			}
			if dir := c.vm.app.DataDir() + "/files"; true {
				if _, _, _, ok := c.vm.host.Files.FileStat(dir); !ok {
					c.vm.host.Files.FileMkdir(dir)
				}
			}
			flags := uint32(openWrite | openTruncate)
			if c.int(1)&0x8000 != 0 {
				flags = openWrite | openAppend
			}
			if f := c.openFile(p, flags); f != nil {
				return c.vm.object("java/io/FileOutputStream", f)
			}
			return nil
		},
		"deleteFile(" + S + ")Z": func(c *call) any {
			p, ok := own(c)
			return ok && c.vm.host.Files.FileRemove(p) == 0
		},
		"fileList()[" + S: func(c *call) any {
			if !known(c) || c.vm.host.Files == nil {
				c.unknown = true
				return nil
			}
			names, _ := c.vm.host.Files.FileList(c.vm.app.DataDir() + "/files")
			names = slices.Clone(names)
			slices.Sort(names)
			return c.vm.stringArray(names)
		},
	})

	// ---- the process and the services behind Binder
	name := func(c *call) any {
		if !known(c) {
			return nil
		}
		return c.vm.str(c.vm.app.PackageName)
	}
	statics["android/app/AppGlobals->getInitialApplication()"+App] = func(c *call) any { return c.vm.Application() }
	statics["android/app/AppGlobals->getInitialPackage()"+S] = name
	statics["android/app/Application->getProcessName()"+S] = name
	methods["PackageInfo.getLongVersionCode()J"] = func(c *call) any {
		c.unknown = c.vm.app.VersionCode == 0
		return int64(c.vm.app.VersionCode)
	}
	methods["Signature.toChars()[C"] = func(c *call) any {
		s := methods["Signature.toCharsString()"+S](c).(*Object).Value.(string)
		return c.vm.object("[C", JavaChars(s))
	}
	pid := func(c *call) any {
		if c.unknown = c.vm.host.Pid == nil; c.unknown {
			return nil
		}
		return int32(c.vm.host.Pid())
	}
	defineStatic("android/os/Process", map[string]javaFunc{"myPid()I": pid, "is64Bit()Z": func(c *call) any { return !c.vm.host.Is32Bit }})
	defineStatic("android/os/Binder", map[string]javaFunc{"getCallingPid()I": pid, "getCallingUid()I": func(*call) any { return int32(10000) }})
	defineStatic("android/os/SystemClock", map[string]javaFunc{"elapsedRealtimeNanos()J": func(c *call) any { return c.vm.uptime().Truncate(time.Nanosecond).Nanoseconds() }})
	proxy := func(class string) javaFunc { return func(c *call) any { return c.vm.object(class, android("Proxy")) } }
	statics["com/android/internal/os/BinderInternal->getContextObject()"+B] = proxy("android/os/BinderProxy")
	statics["android/os/ServiceManagerNative->asInterface("+B+")Landroid/os/IServiceManager;"] = proxy("android/os/ServiceManagerProxy")
	statics["com/android/internal/telephony/ITelephony$Stub->asInterface("+B+")Lcom/android/internal/telephony/ITelephony;"] = proxy("com/android/internal/telephony/ITelephony$Stub$Proxy")
	methods["Proxy.getService("+S+")"+B] = func(c *call) any {
		if c.null = c.obj(0) == nil; c.null {
			return nil
		}
		return c.vm.object("android/os/BinderProxy", android("Proxy"))
	}
	define("AccessibilityManager", map[string]javaFunc{ // nobody uses one here
		"getEnabledAccessibilityServiceList(I)Ljava/util/List;": func(c *call) any { return NewList(c.vm) },
		"isEnabled()Z":                 func(*call) any { return false },
		"isTouchExplorationEnabled()Z": func(*call) any { return false },
	})
	statics["java/lang/Thread->currentThread()Ljava/lang/Thread;"] = func(c *call) any { return c.vm.object("java/lang/Thread", android("Thread")) }
	methods["Thread.getContextClassLoader()Ljava/lang/ClassLoader;"] = func(c *call) any { return c.vm.classLoader() }
}
