package dvm

import (
	"path"
	"strconv"
	"strings"
)

// What the framework of newer versions of Android tells an application that Android 6's
// does not, or tells otherwise. testdata/java_framework.txt has what an application gets.

// modernBuild are the fields of Build, and with VERSION before them those of
// Build.VERSION, that Android 6 has not, or fills in another way.
var modernBuild = map[string]string{"RADIO": "gsm.version.baseband", "SKU": "ro.boot.hardware.sku", "ODM_SKU": "ro.boot.product.hardware.sku",
	"SOC_MANUFACTURER": "ro.soc.manufacturer", "SOC_MODEL": "ro.soc.model",
	"VERSION.RELEASE_OR_CODENAME": "ro.build.version.release_or_codename", "VERSION.RELEASE_OR_PREVIEW_DISPLAY": "ro.build.version.release_or_preview_display",
	"VERSION.PREVIEW_SDK_FINGERPRINT": "ro.build.version.preview_sdk_fingerprint"}

var modernBuildInts = map[string]string{"VERSION.PREVIEW_SDK_INT": "ro.build.version.preview_sdk", "VERSION.MEDIA_PERFORMANCE_CLASS": "ro.odm.build.media_performance_class"}

// modernBuildField answers a static field of Build or Build.VERSION. Those versions say
// "unknown" of a property that there is not.
func (vm *VM) modernBuildField(name string) (any, bool) {
	inner, version := strings.CutPrefix(name, "VERSION.")
	key := modernBuild[name]
	switch {
	case key != "":
	case version:
		key = versionProperties[inner]
	default:
		key = buildProperties[name]
	}
	switch name {
	case "SERIAL": // only an application for an old version sees it
		if t := vm.app.TargetSDK; t == 0 || t >= 28 {
			return vm.str("unknown"), true
		}
	case "IS_DEBUGGABLE":
		return vm.property("ro.debuggable", "") == "1", true
	case "IS_EMULATOR":
		return vm.property("ro.boot.qemu", "") == "1", true
	case "VERSION.BASE_OS", "VERSION.SECURITY_PATCH":
		return vm.str(vm.property(key, "")), true
	case "VERSION.ACTIVE_CODENAMES":
		if vm.property("ro.build.version.codename", "REL") == "REL" {
			return vm.stringArray(nil), true
		}
	case "VERSION.PREVIEW_SDK_FINGERPRINT":
		return vm.str(vm.setProperty(key, "REL")), true
	case "VERSION.RESOURCES_SDK_INT":
		name = "VERSION.SDK_INT"
	}
	if name == "VERSION.SDK_INT" {
		n, err := strconv.Atoi(vm.property("ro.build.version.sdk", ""))
		return int32(n), err == nil
	}
	if name == "VERSION.SDK_INT_FULL" && vm.host.API >= 36 {
		major, minor, _ := strings.Cut(vm.property("ro.build.version.sdk_full", vm.property("ro.build.version.sdk", "")), ".")
		x, err := strconv.Atoi(major)
		y, _ := strconv.Atoi(minor)
		return int32(x*100000 + y), err == nil
	}
	if ints := modernBuildInts[name]; ints != "" {
		n, _ := strconv.Atoi(vm.property(ints, "0"))
		return int32(n), true
	}
	if key == "" {
		return nil, false
	}
	return vm.str(vm.setProperty(key, "unknown")), true
}

// setProperty is SystemProperties.get: a property that is empty is as one that is not.
func (vm *VM) setProperty(key, def string) string {
	if v := vm.property(key, ""); v != "" {
		return v
	}
	return def
}

var systemProperties = map[string]string{"line.separator": "\n", "file.separator": "/", "path.separator": ":", "java.vm.name": "Dalvik",
	"java.vendor": "The Android Project", "os.name": "Linux"}

// modernProperties are those of java.lang.System that are the same everywhere.
var modernProperties = map[string]string{"android.openssl.version": "OpenSSL 1.1.1 (compatible; BoringSSL)", "file.encoding": "UTF-8",
	"java.class.path": ".", "java.class.version": "50.0", "java.compiler": "", "java.ext.dirs": "", "java.home": "/apex/com.android.art",
	"java.net.preferIPv6Addresses": "false", "java.runtime.name": "Android Runtime", "java.runtime.version": "0.9",
	"java.specification.name": "Dalvik Core Library", "java.specification.vendor": "The Android Project", "java.specification.version": "0.9",
	"java.vendor.url": "http://www.android.com/", "java.version": "0", "java.vm.specification.name": "Dalvik Virtual Machine Specification",
	"java.vm.specification.vendor": "The Android Project", "java.vm.specification.version": "0.9", "java.vm.vendor": "The Android Project",
	"java.vm.vendor.url": "http://www.android.com/", "java.vm.version": "2.1.0", "user.dir": "/", "user.home": "", "user.name": "root"}

// versionProperties14 are those that tell the versions of libraries: of Android 14, 15 and 16.
var versionProperties14 = map[string][3]string{"android.icu.library.version": {"72.1", "75.1", "76.1"}, "android.icu.unicode.version": {"15.0", "15.1", "16.0"},
	"android.icu.cldr.version": {"42.0", "45.0", "46.0"}, "android.zlib.version": {"1.2.13", "1.3.0.1-motley", "1.3.0.1-motley"}}

// systemProperty is System.getProperty. known is false for one that is of the device, or
// that is not known.
func (vm *VM) systemProperty(name string) (value string, known bool) {
	if v, ok := systemProperties[name]; ok {
		return v, true
	}
	switch name {
	case "os.arch":
		return vm.arch(), true
	case "java.io.tmpdir":
		return vm.app.DataDir() + "/cache", true
	}
	if !vm.modern() {
		return "", false
	}
	language, region, _ := strings.Cut(vm.setProperty("persist.sys.locale", vm.setProperty("ro.product.locale", "en-US")), "-")
	switch name {
	case "java.library.path":
		return strings.Join(vm.systemLibraryDirs(), ":"), true
	case "user.language":
		return language, true
	case "user.region":
		return region, !strings.Contains(region, "-")
	case "user.locale":
		return language + "-" + region, region != ""
	case "user.variant":
		return "", !strings.Contains(region, "-")
	case "http.agent":
		return vm.userAgent(), true
	}
	if of := versionProperties14[name]; of[0] != "" && vm.host.API >= 34 {
		return of[min(vm.host.API-34, 2)], true
	}
	value, known = modernProperties[name]
	return value, known
}

func init() {
	defineStatic("android/os/Build", map[string]javaFunc{
		"getMajorSdkVersion(I)I": func(c *call) any {
			c.unknown = c.vm.host.API < 36
			return int32(c.int(0) / 100000)
		},
		"getMinorSdkVersion(I)I": func(c *call) any {
			c.unknown = c.vm.host.API < 36
			return int32(c.int(0) % 100000)
		},
	})
}

// userAgent is what HTTP requests of an application say of it by default.
func (vm *VM) userAgent() string {
	s := "Dalvik/2.1.0 (Linux; U; Android " + vm.setProperty("ro.build.version.release_or_codename", "1.0")
	if model := vm.setProperty("ro.product.model", "unknown"); vm.property("ro.build.version.codename", "") == "REL" {
		s += "; " + model
	}
	return s + " Build/" + vm.setProperty("ro.build.id", "unknown") + ")"
}

func (vm *VM) systemLibraryDirs() []string {
	if vm.host.Is32Bit {
		return []string{"/system/lib", "/system_ext/lib"}
	}
	return []string{"/system/lib64", "/system_ext/lib64"}
}

// loaderText is what the application's class loader prints of itself.
func (vm *VM) loaderText() string {
	apk, isa, abi := vm.app.InstallDir()+"/base.apk", "arm64", "arm64-v8a"
	if vm.host.Is32Bit {
		isa, abi = "arm", "armeabi-v7a"
	}
	dirs := append([]string{vm.app.InstallDir() + "/lib/" + isa, apk + "!/lib/" + abi}, vm.systemLibraryDirs()...)
	return `dalvik.system.PathClassLoader[DexPathList[[zip file "` + apk + `"],nativeLibraryDirectories=[` + strings.Join(dirs, ", ") + "]]]"
}

// modernServices are the classes that are not the public one, which newer versions name.
var modernServices = map[string]string{"window": "android/view/WindowManagerImpl", "sensor": "android/hardware/SystemSensorManager"}

// appDirs are methods of Context that give a directory: below the application's own, or
// from the root.
var appDirs = map[string]string{"getFilesDir": "files", "getCacheDir": "cache", "getCodeCacheDir": "code_cache", "getNoBackupFilesDir": "no_backup", "getDataDir": "",
	"getObbDir": "/storage/emulated/0/Android/obb/", "getExternalCacheDir": "/storage/emulated/0/Android/data/*/cache"}

func appDir(a *App, dir string) string {
	switch {
	case strings.HasSuffix(dir, "/"):
		return dir + a.PackageName
	case strings.HasPrefix(dir, "/"):
		return strings.Replace(dir, "*", a.PackageName, 1)
	}
	return path.Join(a.DataDir(), dir)
}
