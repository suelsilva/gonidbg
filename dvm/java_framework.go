package dvm

import (
	"bytes"
	"cmp"
	"encoding/hex"
	"math/big"
	"path"
	"strconv"
	"strings"
)

// The Android framework, as far as it can be answered from what is known: the APK
// (dvm.App) and the system properties. Anything that identifies a device or a user is left
// to the Jni handler, unless there is an Owner: see java_owner.go.

// android is the payload of the framework objects that have no state.
type android string

func (a android) javaKind() string { return string(a) }

// Application returns the app's Context, to pass to a native method.
func (vm *VM) Application() *Object {
	if vm.application == nil {
		vm.application = vm.object("android/app/Application", android("Context"))
	}
	return vm.application
}

func (vm *VM) classLoader() *Object {
	if vm.loader == nil {
		vm.loader = vm.object("dalvik/system/PathClassLoader", android("ClassLoader"))
	}
	return vm.loader
}

var contextClasses = map[string]bool{"android/content/Context": true, "android/content/ContextWrapper": true, "android/app/Application": true,
	"android/app/Activity": true, "android/app/Service": true, "android/view/ContextThemeWrapper": true}

// isContext reports whether an object the host made without a payload is a
// Context, going by its class and that of the method.
func isContext(o *Object, methodClass string) bool {
	if o.Value != nil {
		return false
	}
	if contextClasses[methodClass] {
		return true
	}
	for c, n := o.Class, 0; c != nil && n < 64; c, n = c.Super, n+1 {
		if contextClasses[c.Name] {
			return true
		}
	}
	return false
}

// File is the payload of a java.io.File: its path.
type File string

func (File) javaKind() string { return "File" }

// Signature is the payload of an android.content.pm.Signature: a certificate.
type Signature []byte

func (Signature) javaKind() string { return "Signature" }

var systemServices = map[string]string{"phone": "android/telephony/TelephonyManager", "wifi": "android/net/wifi/WifiManager",
	"connectivity": "android/net/ConnectivityManager", "accessibility": "android/view/accessibility/AccessibilityManager",
	"keyguard": "android/app/KeyguardManager", "activity": "android/app/ActivityManager", "location": "android/location/LocationManager",
	"window": "android/view/WindowManager", "sensor": "android/hardware/SensorManager", "uimode": "android/app/UiModeManager",
	"display": "android/hardware/display/DisplayManager", "audio": "android/media/AudioManager", "power": "android/os/PowerManager",
	"batterymanager": "android/os/BatteryManager", "camera": "android/hardware/camera2/CameraManager", "clipboard": "android/content/ClipboardManager", "user": "android/os/UserManager", "vibrator": "android/os/Vibrator", "input_method": "android/view/inputmethod/InputMethodManager",
	"notification": "android/app/NotificationManager", "storage": "android/os/storage/StorageManager", "bluetooth": "android/bluetooth/BluetoothManager"}

var buildProperties = map[string]string{"BOARD": "ro.product.board", "BOOTLOADER": "ro.bootloader", "BRAND": "ro.product.brand",
	"DEVICE": "ro.product.device", "DISPLAY": "ro.build.display.id", "FINGERPRINT": "ro.build.fingerprint",
	"HARDWARE": "ro.hardware", "HOST": "ro.build.host", "ID": "ro.build.id", "MANUFACTURER": "ro.product.manufacturer",
	"MODEL": "ro.product.model", "PRODUCT": "ro.product.name", "SERIAL": "ro.serialno", "TAGS": "ro.build.tags", "TYPE": "ro.build.type",
	"USER": "ro.build.user"}

var versionProperties = map[string]string{"RELEASE": "ro.build.version.release", "INCREMENTAL": "ro.build.version.incremental",
	"CODENAME": "ro.build.version.codename", "SECURITY_PATCH": "ro.build.version.security_patch", "BASE_OS": "ro.build.version.base_os"}

// JavaField answers a field of the Java library, static if obj is nil. The result
// is as CallJava's.
func (vm *VM) JavaField(obj *Object, sig string) (any, bool) {
	class, rest, _ := strings.Cut(sig, "->")
	name, typ, _ := strings.Cut(rest, ":")
	if obj != nil {
		if o, ok := obj.Value.(interface {
			javaField(vm *VM, name, typ string) (any, bool)
		}); ok {
			return o.javaField(vm, name, typ)
		}
		return nil, false
	}
	property := func(key string) (any, bool) {
		if vm.host.Property != nil {
			if v, ok := vm.host.Property(key); ok {
				return vm.str(v), true
			}
		}
		return nil, false
	}
	switch class {
	case "android/os/Build":
		switch name {
		case "UNKNOWN":
			return vm.str("unknown"), true
		case "TIME":
			n, err := strconv.ParseInt(vm.property("ro.build.date.utc", ""), 10, 64)
			return n * 1000, err == nil
		}
		if v, ok := vm.modernBuildField(name); vm.modern() && ok {
			return v, true
		}
		if key := buildProperties[name]; key != "" {
			return property(key)
		}
		switch name {
		case "SUPPORTED_ABIS":
			return vm.stringArray(vm.abis("")), true
		case "SUPPORTED_64_BIT_ABIS":
			return vm.stringArray(vm.abis("64")), true
		case "SUPPORTED_32_BIT_ABIS":
			return vm.stringArray(vm.abis("32")), true
		case "CPU_ABI", "CPU_ABI2": // the first two that this kind of process can use
			kind := "64"
			if vm.host.Is32Bit {
				kind = "32"
			}
			list := append(vm.abis(kind), "")
			if name == "CPU_ABI2" {
				return vm.str(list[1]), true
			}
			return vm.str(list[0]), true
		}
	case "android/os/Build$VERSION_CODES", "android/os/Build$VERSION_CODES_FULL":
		full := strings.HasSuffix(class, "_FULL")
		api, isNew := map[string]int{"VANILLA_ICE_CREAM": 35, "BAKLAVA": 36}[name]
		switch {
		case full && vm.host.API < 36 || isNew && vm.host.API < api:
			return nil, false
		case full && !isNew:
			v, ok := vm.JavaField(nil, "android/os/Build$VERSION_CODES->"+name+":I")
			n, _ := v.(int32)
			return n * 100000, ok
		case full:
			return int32(api * 100000), true
		case isNew:
			return int32(api), true
		}
	case "android/hardware/camera2/CameraCharacteristics":
		if strings.HasSuffix(typ, "/CameraCharacteristics$Key;") {
			return vm.object("android/hardware/camera2/CameraCharacteristics$Key", cameraKey(name)), true
		}
	case "android/os/Build$VERSION":
		if v, ok := vm.modernBuildField("VERSION." + name); vm.modern() && ok {
			return v, true
		}
		if key := versionProperties[name]; key != "" {
			return property(key)
		}
		if name == "SDK_INT" || name == "SDK" {
			v := vm.property("ro.build.version.sdk", "")
			if name == "SDK" {
				return property("ro.build.version.sdk")
			}
			n, err := strconv.Atoi(v)
			return int32(n), err == nil
		}
	case "android/content/Context":
		if s, ok := strings.CutSuffix(name, "_SERVICE"); ok {
			key := map[string]string{"TELEPHONY": "phone", "UI_MODE": "uimode", "BATTERY": "batterymanager"}[s]
			if key == "" {
				key = strings.ToLower(s)
			}
			if systemServices[key] != "" {
				return vm.str(key), true
			}
		}
	case "java/nio/charset/StandardCharsets":
		cs := strings.ReplaceAll(name, "_", "-")
		if _, ok := encodeCharset(cs, ""); ok {
			return vm.object("java/nio/charset/Charset", Charset(cs)), true
		}
	case "java/math/BigInteger":
		if v, ok := map[string]int64{"ZERO": 0, "ONE": 1, "TEN": 10}[name]; ok {
			return vm.bigInteger(big.NewInt(v)), true
		}
	case "java/security/spec/MGF1ParameterSpec":
		if h, ok := strings.CutPrefix(name, "SHA"); ok && newHash(name) != nil {
			return vm.object(class, mgfSpec("SHA-"+h)), true
		}
	case "javax/crypto/spec/PSource$PSpecified", "javax/crypto/spec/OAEPParameterSpec":
		switch {
		case name != "DEFAULT":
		case class == "javax/crypto/spec/OAEPParameterSpec":
			return vm.object(class, &paddingSpec{digest: "SHA-1", mgf: "SHA-1"}), true
		default:
			return vm.object(class, pSource{}), true
		}
	case "java/security/spec/RSAKeyGenParameterSpec":
		if v, ok := map[string]int64{"F0": 3, "F4": 65537}[name]; ok {
			return vm.bigInteger(big.NewInt(v)), true
		}
	case "java/util/Locale":
		if l, ok := locales[name]; ok {
			return vm.object("java/util/Locale", l), true
		}
	}
	if p := primitiveOf[strings.TrimPrefix(class, "java/lang/")]; p != "" {
		switch name {
		case "TYPE":
			return vm.classObject(vm.ResolveClass(p)), true
		case "TRUE", "FALSE":
			return vm.object(class, name == "TRUE"), true
		}
	}
	return vm.constantField(class, name)
}

var locales = map[string]Locale{"US": {"en", "US"}, "ENGLISH": {"en", ""}, "ROOT": {}, "UK": {"en", "GB"}, "CANADA": {"en", "CA"}, "CANADA_FRENCH": {"fr", "CA"},
	"CHINA": {"zh", "CN"}, "PRC": {"zh", "CN"}, "TAIWAN": {"zh", "TW"}, "CHINESE": {"zh", ""}, "SIMPLIFIED_CHINESE": {"zh", "CN"}, "TRADITIONAL_CHINESE": {"zh", "TW"},
	"FRANCE": {"fr", "FR"}, "FRENCH": {"fr", ""}, "GERMANY": {"de", "DE"}, "GERMAN": {"de", ""}, "ITALY": {"it", "IT"}, "ITALIAN": {"it", ""},
	"JAPAN": {"ja", "JP"}, "JAPANESE": {"ja", ""}, "KOREA": {"ko", "KR"}, "KOREAN": {"ko", ""}}

type packageInfo struct{ flags int }

func (packageInfo) javaKind() string { return "PackageInfo" }

func (p packageInfo) javaField(vm *VM, name, _ string) (any, bool) {
	a := &vm.app
	switch name {
	case "packageName":
		return vm.str(a.PackageName), a.PackageName != ""
	case "versionName":
		return vm.str(a.VersionName), a.VersionName != ""
	case "versionCode":
		return a.VersionCode, a.VersionCode != 0
	case "firstInstallTime", "lastUpdateTime":
		if o := vm.owner(); o != nil && o.Self.Name != "" {
			if name == "firstInstallTime" {
				return o.Self.Installed.UnixMilli(), true
			}
			return o.Self.Updated.UnixMilli(), true
		}
		return nil, false
	case "requestedPermissions":
		if p.flags&4096 == 0 || a.Permissions == nil {
			return nil, true
		}
		return vm.stringArray(a.Permissions), true
	case "signatures":
		if p.flags&64 == 0 {
			return nil, true
		}
		return vm.signatures(), len(a.Signatures) > 0
	case "signingInfo":
		if p.flags&0x08000000 == 0 {
			return nil, true
		}
		return vm.object("android/content/pm/SigningInfo", android("SigningInfo")), len(a.Signatures) > 0
	case "applicationInfo":
		return vm.object("android/content/pm/ApplicationInfo", applicationInfo{}), a.PackageName != ""
	}
	return nil, false
}

type applicationInfo struct{}

func (applicationInfo) javaKind() string { return "ApplicationInfo" }

func (applicationInfo) javaField(vm *VM, name, _ string) (any, bool) {
	a := &vm.app
	known := a.PackageName != ""
	switch name {
	case "packageName", "processName":
		return vm.str(a.PackageName), known
	case "sourceDir", "publicSourceDir":
		return vm.str(a.InstallDir() + "/base.apk"), known
	case "nativeLibraryDir":
		return vm.str(a.InstallDir() + "/lib/" + map[bool]string{true: "arm", false: "arm64"}[vm.host.Is32Bit]), known
	case "dataDir", "credentialProtectedDataDir":
		return vm.str(a.DataDir()), known
	case "deviceProtectedDataDir":
		return vm.str("/data/user_de/0/" + a.PackageName), known && vm.modern()
	case "targetSdkVersion":
		return a.TargetSDK, a.TargetSDK != 0
	case "minSdkVersion":
		return a.MinSDK, a.MinSDK != 0
	case "uid":
		return vm.uid(), true
	case "labelRes":
		return int32(a.LabelRes), a.manifest
	case "nonLocalizedLabel":
		if a.Label == "" {
			return nil, a.manifest
		}
		return vm.str(a.Label), true
	case "name", "className":
		if a.ClassName == "" {
			return nil, a.manifest
		}
		return vm.str(a.ClassName), true
	case "flags":
		if a.Debuggable {
			return int32(2), true
		}
		return int32(0), a.APKPath != ""
	}
	return nil, false
}

// label is ApplicationInfo.loadLabel for this application.
func (vm *VM) label() (string, bool) {
	a := &vm.app
	switch {
	case a.Label != "":
		return a.Label, true
	case !a.manifest:
		return "", false
	case a.LabelRes != 0:
		t, err := vm.resTable()
		if err != nil || a.LabelRes>>24 == 1 { // the system's are not here
			return "", false
		}
		if v, ok := vm.resource(a.LabelRes); ok {
			if s, ok := t.text(v); ok && v.bag == nil {
				return strings.TrimFunc(s, func(r rune) bool { return r <= ' ' }), true
			}
		}
	}
	return cmp.Or(a.ClassName, a.PackageName), true
}

func (vm *VM) signatures() *Object {
	items := make([]*Object, len(vm.app.Signatures))
	for i, s := range vm.app.Signatures {
		items[i] = vm.object("android/content/pm/Signature", Signature(s))
	}
	return vm.object("[Landroid/content/pm/Signature;", items)
}

func init() {
	const S = "Ljava/lang/String;"
	// app makes a function that has an answer only if the package is known.
	app := func(f func(c *call, a *App) any) javaFunc {
		return func(c *call) any {
			if c.vm.app.PackageName == "" {
				c.unknown = true
				return nil
			}
			return f(c, &c.vm.app)
		}
	}
	file := func(vm *VM, p string) *Object { return vm.object("java/io/File", File(p)) }
	application := func(c *call) any { return c.vm.Application() }
	appInfo := app(func(c *call, _ *App) any { return c.vm.object("android/content/pm/ApplicationInfo", applicationInfo{}) })
	apkPath := app(func(c *call, a *App) any { return c.vm.str(a.InstallDir() + "/base.apk") })
	packageName := app(func(c *call, a *App) any { return c.vm.str(a.PackageName) })

	defineStatic("android/app/ActivityThread", map[string]javaFunc{
		"currentApplication()Landroid/app/Application;": application,
		"currentPackageName()" + S:                      packageName,
		"currentProcessName()" + S:                      packageName,
		"currentActivityThread()Landroid/app/ActivityThread;": func(c *call) any {
			return c.vm.object("android/app/ActivityThread", android("ActivityThread"))
		},
	})
	define("ActivityThread", map[string]javaFunc{
		"getApplication()Landroid/app/Application;":   application,
		"getSystemContext()Landroid/app/ContextImpl;": application,
	})
	define("Context", map[string]javaFunc{
		"getPackageName()" + S:                                     packageName,
		"getApplicationContext()Landroid/content/Context;":         application,
		"getBaseContext()Landroid/content/Context;":                application,
		"getApplicationInfo()Landroid/content/pm/ApplicationInfo;": appInfo,
		"getPackageCodePath()" + S:                                 apkPath,
		"getPackageResourcePath()" + S:                             apkPath,
		"getClassLoader()Ljava/lang/ClassLoader;":                  func(c *call) any { return c.vm.classLoader() },
		"getPackageManager()Landroid/content/pm/PackageManager;": func(c *call) any {
			return c.vm.object("android/content/pm/PackageManager", android("PackageManager"))
		},
		"getContentResolver()Landroid/content/ContentResolver;": func(c *call) any {
			return c.vm.object("android/content/ContentResolver", android("ContentResolver"))
		},
		"getAssets()Landroid/content/res/AssetManager;": func(c *call) any { return c.vm.AssetManager() },
		"getDir(" + S + "I)Ljava/io/File;":              app(func(c *call, a *App) any { return file(c.vm, a.DataDir()+"/app_"+c.str(0)) }),
		"getFileStreamPath(" + S + ")Ljava/io/File;":    app(func(c *call, a *App) any { return file(c.vm, a.DataDir()+"/files/"+c.str(0)) }),
		"getDatabasePath(" + S + ")Ljava/io/File;":      app(func(c *call, a *App) any { return file(c.vm, a.DataDir()+"/databases/"+c.str(0)) }),
		"getExternalFilesDir(" + S + ")Ljava/io/File;": app(func(c *call, a *App) any {
			dir := "/storage/emulated/0/Android/data/" + a.PackageName + "/files"
			if c.obj(0) != nil {
				dir = path.Join(dir, c.str(0))
			}
			return file(c.vm, dir)
		}),
		"getSystemService(" + S + ")Ljava/lang/Object;": func(c *call) any {
			class := systemServices[c.str(0)]
			if x := modernServices[c.str(0)]; x != "" && c.vm.modern() {
				class = x
			}
			c.unknown = c.unknown || class == ""
			switch c.str(0) {
			case "sensor":
				return c.vm.object(class, android("SensorManager"))
			case "accessibility":
				return c.vm.object(class, android("AccessibilityManager"))
			case "batterymanager":
				return c.vm.object(class, android("BatteryManager"))
			case "power":
				return c.vm.object(class, android("PowerManager"))
			case "camera":
				return c.vm.object(class, android("CameraManager"))
			case "activity":
				return c.vm.object(class, android("ActivityManager"))
			case "window":
				return c.vm.object(class, android("WindowManager"))
			case "phone", "wifi", "connectivity", "keyguard", "location", "bluetooth", "display", "audio", "uimode", "input_method", "notification", "user", "vibrator":
				return c.vm.object(class, android(class[strings.LastIndexByte(class, '/')+1:]))
			}
			return c.vm.object(class, nil)
		},
	})
	for name, dir := range appDirs {
		methods["Context."+name+"()Ljava/io/File;"] = app(func(c *call, a *App) any { return file(c.vm, appDir(a, dir)) })
	}
	for name, dir := range map[string]string{"getExternalStorageDirectory": "/storage/emulated/0", "getDataDirectory": "/data", "getRootDirectory": "/system"} {
		statics["android/os/Environment->"+name+"()Ljava/io/File;"] = func(c *call) any { return file(c.vm, dir) }
	}
	methods["ClassLoader.toString()"+S] = func(c *call) any {
		if c.unknown = !c.vm.modern() || c.vm.app.PackageName == ""; c.unknown {
			return nil
		}
		return c.vm.str(c.vm.loaderText())
	}
	const CS = "Ljava/lang/CharSequence;"
	label := func(c *call, info *Object) any { // of another application it is not known
		if c.null = info == nil; c.null {
			return nil
		}
		_, self := info.Value.(applicationInfo)
		s, ok := c.vm.label()
		c.unknown = !self || !ok
		return c.vm.str(s)
	}
	own := func(c *call, class string, result func() any) any { // about this app, or not known
		name := c.str(0)
		if name != c.vm.app.PackageName {
			if other, ok := c.another(name, class); ok {
				return other
			}
		}
		if c.vm.app.PackageName == "" || name != c.vm.app.PackageName {
			c.unknown = true
			return nil
		}
		return result()
	}
	define("PackageManager", map[string]javaFunc{
		"getPackageInfo(" + S + "I)Landroid/content/pm/PackageInfo;": func(c *call) any {
			return own(c, "android/content/pm/PackageInfo", func() any { return c.vm.object("android/content/pm/PackageInfo", packageInfo{c.int(1)}) })
		},
		"getApplicationInfo(" + S + "I)Landroid/content/pm/ApplicationInfo;": func(c *call) any {
			return own(c, "android/content/pm/ApplicationInfo", func() any { return appInfo(c) })
		},
		"getApplicationLabel(Landroid/content/pm/ApplicationInfo;)" + CS: func(c *call) any { return label(c, c.obj(0)) },
	})
	define("ApplicationInfo", map[string]javaFunc{
		"loadLabel(Landroid/content/pm/PackageManager;)" + CS: func(c *call) any { return label(c, c.recv) },
	})
	signers := func(c *call) any { return c.vm.signatures() }
	define("SigningInfo", map[string]javaFunc{
		"getApkContentsSigners()[Landroid/content/pm/Signature;":        signers,
		"getSigningCertificateHistory()[Landroid/content/pm/Signature;": signers,
		"hasMultipleSigners()Z": func(c *call) any { return len(c.vm.app.Signatures) > 1 },
	})
	sig := func(c *call) []byte { return c.recv.Value.(Signature) }
	define("Signature", map[string]javaFunc{
		"toByteArray()[B":     func(c *call) any { return c.vm.byteArray(bytes.Clone(sig(c))) },
		"toCharsString()" + S: func(c *call) any { return c.vm.str(hex.EncodeToString(sig(c))) },
		"hashCode()I": func(c *call) any {
			h := int32(1)
			for _, b := range sig(c) {
				h = 31*h + int32(int8(b))
			}
			return h
		},
	})
	methods["AssetManager.open("+S+")Ljava/io/InputStream;"] = func(c *call) any {
		name := c.str(0)
		if c.threw() || c.vm.app.APKPath == "" {
			c.unknown = true
			return nil
		}
		b, err := c.vm.OpenAsset(name)
		if err != nil {
			c.vm.Throw("java/io/FileNotFoundException", name)
			return nil
		}
		return NewInputStream(c.vm, b)
	}

	property := func(c *call, def string) any { return c.vm.setProperty(c.str(0), def) }
	defineStatic("android/os/SystemProperties", map[string]javaFunc{
		"get(" + S + ")" + S:     func(c *call) any { return c.vm.str(property(c, "").(string)) },
		"get(" + S + S + ")" + S: func(c *call) any { return c.vm.str(property(c, c.str(1)).(string)) },
		"getInt(" + S + "I)I": func(c *call) any {
			if n, err := strconv.ParseInt(property(c, "").(string), 0, 32); err == nil {
				return int32(n)
			}
			return int32(c.int(1))
		},
		"getLong(" + S + "J)J": func(c *call) any {
			if n, err := strconv.ParseInt(property(c, "").(string), 0, 64); err == nil {
				return n
			}
			return c.args.GetLongArg(1)
		},
		"getBoolean(" + S + "Z)Z": func(c *call) any {
			switch property(c, "") {
			case "y", "yes", "1", "true", "on":
				return true
			case "n", "no", "0", "false", "off":
				return false
			}
			return c.int(1) != 0
		},
	})
	defineStatic("android/os/Debug", map[string]javaFunc{"isDebuggerConnected()Z": func(*call) any { return false }})
	defineStatic("android/os/Process", map[string]javaFunc{"myUid()I": func(c *call) any { return c.vm.uid() }})

	defineStatic("java/io/File", map[string]javaFunc{
		"<init>(" + S + ")V":     func(c *call) any { return File(c.str(0)) },
		"<init>(" + S + S + ")V": func(c *call) any { return File(path.Join(c.str(0), c.str(1))) },
		"<init>(Ljava/io/File;" + S + ")V": func(c *call) any {
			o := c.obj(0)
			if o == nil {
				return File(c.str(1))
			}
			dir, ok := o.Value.(File)
			c.unknown = !ok
			return File(path.Join(string(dir), c.str(1)))
		},
	})
	fpath := func(c *call) string { return string(c.recv.Value.(File)) }
	define("File", map[string]javaFunc{
		"getPath()" + S:         func(c *call) any { return c.vm.str(fpath(c)) },
		"getAbsolutePath()" + S: func(c *call) any { return c.vm.str(path.Join("/", fpath(c))) },
		"getName()" + S:         func(c *call) any { return c.vm.str(fpath(c)[strings.LastIndexByte(fpath(c), '/')+1:]) },
		"exists()Z": func(c *call) any {
			if c.vm.host.Exists == nil {
				c.unknown = true
				return nil
			}
			return c.vm.host.Exists(path.Join("/", fpath(c)))
		},
	})
}

// AssetManager returns the app's android.content.res.AssetManager.
func (vm *VM) AssetManager() *Object {
	if vm.assets == nil {
		vm.assets = vm.object("android/content/res/AssetManager", android("AssetManager"))
	}
	return vm.assets
}
