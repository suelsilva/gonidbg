package emulator

import (
	"fmt"
	"iter"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/sisi0318/gonidbg/internal/emu"
)

// Since Android 7 an application has a linker namespace: it finds its own libraries and
// those that the system declares public, and is told that the others are not there, or
// not for it. The messages are the linker's (testdata/system.cc).

// bionicLibs live in the runtime's APEX since Android 10.
var bionicLibs = map[string]bool{"libc.so": true, "libm.so": true, "libdl.so": true}

// publicLibs are the libraries for applications: public.libraries.android.txt.
var publicLibs = setOf(`libandroid.so libaaudio.so libamidi.so libbinder_ndk.so libc.so libcamera2ndk.so libdl.so libEGL.so libGLESv1_CM.so
	libGLESv2.so libGLESv3.so libicu.so libicui18n.so libicuuc.so libjnigraphics.so liblog.so libmediandk.so libm.so libnativehelper.so
	libnativewindow.so libneuralnetworks.so libOpenMAXAL.so libOpenSLES.so libRS.so libstdc++.so libsync.so libvulkan.so
	libwebviewchromium_plat_support.so libz.so`)

func publicNames() iter.Seq[string] { return maps.Keys(publicLibs) }

// privateLibs are some that every device has besides, by directory. Which message an
// application gets depends on that.
var privateLibs = map[string]map[string]bool{
	"/system/":                     setOf(`libandroid_runtime.so libbase.so libbinder.so libc++.so libcrypto.so libcutils.so libexpat.so libgui.so libhidlbase.so libmedia.so libnetd_client.so libselinux.so libsqlite.so libssl.so libui.so libutils.so ld-android.so libdl_android.so`),
	"/apex/com.android.runtime/":   setOf("libdl_android.so"),
	"/apex/com.android.art/":       setOf("libart.so libartbase.so libdexfile.so libnativeloader.so libnativebridge.so libsigchain.so libprofile.so libbacktrace.so"),
	"/apex/com.android.conscrypt/": setOf("libcrypto.so libssl.so libjavacrypto.so"),
}

// appNamespace is the name of the first one that the class loader makes.
const appNamespace = "clns-1"

// restricted reports whether the caller of a dl* function is held to a namespace.
func (e *Emulator) restricted(b emu.Backend) *Module {
	if !e.android.modern() {
		return nil
	}
	lr, _ := b.RegRead(emu.RegLR)
	if m := e.ModuleAt(lr); m != nil && !m.sysLib {
		return m
	}
	return nil
}

// libraryOpen is dlopen for a library of the application. handle is 0 if it fails, and
// message says why.
func (e *Emulator) libraryOpen(caller *Module, name string, flags uint64) (handle uint64, message string) {
	const lazy, now, noLoad, global, noDelete = 1, 2, 4, 0x100, 0x1000
	if unknown := flags &^ (lazy | now | noLoad | global | noDelete); unknown != 0 {
		return 0, fmt.Sprintf("dlopen failed: invalid flags to dlopen: %x", flags)
	}
	if name == "" {
		return dlGlobalHandle, ""
	}
	base, dir := path.Base(name), path.Dir(name)
	system := isSystemLibPath(name)
	if m := e.FindModule(base); m != nil && !m.sysLib && !system {
		return e.handleOf(m), ""
	}
	notFound := fmt.Sprintf("dlopen failed: library %q not found", name)
	switch {
	case !strings.Contains(name, "/") && publicLibs[base],
		system && publicLibs[base] && slices.Contains([]string{"/system/" + e.abi.lib, "/apex/com.android.runtime/" + e.abi.lib + "/bionic"}, dir):
		return e.openPublic(base)
	case system:
		for prefix, libs := range privateLibs {
			if libs[base] && strings.HasPrefix(name, prefix) && strings.Contains(name, "/"+e.abi.lib+"/") {
				return 0, fmt.Sprintf("dlopen failed: library %q needed or dlopened by %q is not accessible for the namespace %q", name, caller.guestPath(e.vm.App()), appNamespace)
			}
		}
		return 0, notFound
	case flags&noLoad != 0:
		return 0, notFound
	}
	// The application's own: by its path, or in its directory of libraries.
	if strings.HasPrefix(name, "/") {
		if strings.HasPrefix(name, "/proc/") && e.fs.Exists(name) {
			return 0, fmt.Sprintf("dlopen failed: file offset for the library %q >= file size: 0 >= 0", name)
		}
		if data, err := e.fs.Read(name); err == nil {
			if len(data) < 4 || string(data[:4]) != "\x7fELF" {
				return 0, fmt.Sprintf("dlopen failed: %q has bad ELF magic: %02x", name, data[:min(4, len(data))])
			}
			if m, err := e.loadBytes(data, base, false); err == nil {
				_ = e.RunInit(m)
				return e.handleOf(m), ""
			}
			return 0, notFound
		}
	} else if strings.Contains(name, "/") {
		return 0, notFound
	}
	if host, sysLib := e.locateNeeded(base, caller.path); host != "" && !sysLib {
		if m, err := e.loadModuleInternal(host, base, false); err == nil {
			_ = e.RunInit(m)
			return e.handleOf(m), ""
		}
	}
	return 0, notFound
}

// openPublic opens a library of the system. Those that are not here can be opened as
// well, since every device has them, but nothing is found in them.
func (e *Emulator) openPublic(base string) (handle uint64, message string) {
	if m := e.FindModule(base); m != nil {
		return e.handleOf(m), ""
	}
	if host, sysLib := e.locateNeeded(base, ""); host != "" && sysLib {
		if m, err := e.loadModuleInternal(host, base, true); err == nil {
			_ = e.RunInit(m)
			return e.handleOf(m), ""
		}
	}
	return dlNDKHandle, ""
}

// everywhere is where a library of the application finds a symbol that it looks for with
// RTLD_DEFAULT: in the libraries opened for all, and then in those that were loaded with
// it. Others of the application's it does not see, unless it is for Android 5 or older.
func (e *Emulator) everywhere(caller *Module) []*Module {
	var all, rest []*Module
	target := e.vm.App().TargetSDK
	for _, m := range e.modules {
		switch {
		case m.global:
			all = append(all, m)
		case target != 0 && target < 23 && !m.sysLib:
			all = append(all, m.scope...) // in the order in which Android loads
		case m.Name == compatLib, m.sysLib && bionicLibs[m.Name]: // libcompat has what is libc's too
			rest = append(rest, m)
		}
	}
	return append(append(all, caller.scope...), rest...)
}

// librarySym is dlsym for a library of the application.
func (e *Emulator) librarySym(caller *Module, handle uint64, name string) (addr uint64, message string) {
	undefined := "undefined symbol: " + name
	switch handle {
	case 0, dlGlobalHandle:
		if a, ok := e.symIn(e.everywhere(caller), name); ok {
			return a, ""
		}
		if _, ok := e.hostByName[name]; ok {
			return e.ensureHostStub(name, e.hostByName[name]), ""
		}
		return 0, undefined
	case dlNDKHandle, ^uint64(0), ^uint64(1):
		if a, ok := e.dlsym(handle, name); ok {
			return a, ""
		}
		return 0, undefined
	}
	for _, m := range e.modules {
		if !e.isHandle(m, handle) {
			continue
		}
		if a, ok := e.symIn(breadthFirst(m), name); ok {
			return a, ""
		}
		if _, ok := e.hostByName[name]; ok && m.sysLib {
			return e.ensureHostStub(name, e.hostByName[name]), ""
		}
		return 0, undefined
	}
	return 0, fmt.Sprintf("dlsym failed: invalid handle: %#x", handle)
}

func (e *Emulator) knownHandle(h uint64) bool {
	return h == 0 || h == dlGlobalHandle || h == dlNDKHandle || slices.ContainsFunc(e.modules, func(m *Module) bool { return e.isHandle(m, h) })
}

// hostDlclose keeps every library: nothing here is unloaded.
func hostDlclose(e *Emulator, b emu.Backend) {
	h, _ := b.RegRead(emu.RegX0)
	if e.restricted(b) != nil && !e.knownHandle(h) {
		e.dlErr = fmt.Sprintf("dlclose failed: invalid handle: %#x", h)
		_ = b.RegWrite(emu.RegX0, e.abi.allOnes()&0xffffffff)
		return
	}
	_ = b.RegWrite(emu.RegX0, 0)
}

// hostDlvsym is dlsym with a version. The ones of the system's libraries are LIBC,
// LIBC_N and so on, and none of them has two of a symbol.
func hostDlvsym(e *Emulator, b emu.Backend) {
	name, _ := e.ReadCStr(e.arg(b, 1))
	version, _ := e.ReadCStr(e.arg(b, 2))
	if handle := e.arg(b, 0); handle != 0 {
		for _, m := range e.modules {
			if !e.isHandle(m, handle) {
				continue
			}
			for _, o := range breadthFirst(m) { // those that say which versions they have
				if a, ok := e.symVersion(o, name, version); ok && !o.sysLib {
					e.dlErr = ""
					_ = b.RegWrite(emu.RegX0, a)
					return
				}
			}
		}
	}
	if !strings.HasPrefix(version, "LIBC") && version != "LIBLOG" {
		e.dlErr = fmt.Sprintf("undefined symbol: %s, version %s", name, version)
		_ = b.RegWrite(emu.RegX0, 0)
		return
	}
	hostDlsym(e, b)
}
