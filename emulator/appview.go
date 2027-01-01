package emulator

import (
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/suelsilva/gonidbg/internal/kernel"
	"github.com/suelsilva/gonidbg/internal/zoneinfo"
)

// What an application sees of Android 14, besides libraries (namespace.go) and
// properties (properties.go). Android 6 shows it nearly everything. The answers are
// those of an application on the emulator images of Android 12 and 16
// (testdata/system.cc), which agree on nearly all, and Android 14's source for the rest.

// modern reports whether the version is one of those that hide the system from
// applications.
func (a *android) modern() bool { return a.api >= 34 }

// startUser is the user that the process was started with, of which the kernel tells: the
// zygote is root.
func (a *android) startUser() uint64 {
	if a.modern() {
		return 0
	}
	return kernel.AppUID
}

// secure is AT_SECURE: the zygote changes user, and what comes of it starts "secure".
func (a *android) secure() uint64 {
	if a.modern() {
		return 1
	}
	return 0
}

func words(s string) []string { return strings.Fields(s) }

func setOf(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range words(s) {
		m[w] = true
	}
	return m
}

var (
	// hiddenFiles are there, and the policy does not even let an application ask.
	hiddenFiles = setOf(`/dev/block /metadata /init /data/anr /data/tombstones /dev/kmsg /dev/fuse /dev/socket/logdw /dev/socket/logdr
		/dev/socket/zygote /vendor/build.prop /product/build.prop /proc/1
		/proc/stat /proc/version /proc/uptime /proc/loadavg /proc/filesystems /proc/partitions /proc/modules /proc/vmstat /proc/misc
		/proc/kallsyms /proc/cmdline /proc/config.gz /proc/interrupts /proc/devices /proc/diskstats /proc/zoneinfo /proc/swaps /proc/locks
		/proc/iomem /proc/ioports /proc/slabinfo /proc/softirqs /proc/buddyinfo /proc/crypto /proc/consoles /proc/fb /proc/keys
		/proc/key-users /proc/kmsg /proc/sched_debug /proc/timer_list /proc/pagetypeinfo /proc/vmallocinfo /proc/bootconfig
		/proc/sys/kernel/osrelease /proc/sys/kernel/randomize_va_space /proc/sys/vm/overcommit_memory /proc/sys/fs/pipe-max-size
		/proc/sys/kernel/pid_max /proc/sys/kernel/cap_last_cap /proc/sys/kernel/version /proc/sys/kernel/hostname
		/proc/sys/kernel/kptr_restrict /proc/sys/kernel/perf_event_paranoid /proc/sys/kernel/threads-max /proc/sys/vm/max_map_count`)
	hiddenDirs = []string{"/proc/self/net", "/sys/class/net", "/sys/class/android_usb", "/dev/block", "/data/anr", "/data/tombstones", "/metadata"}

	// closedFiles can be asked about and not opened.
	closedFiles = setOf(`/ /data /data/app /data/data /data/user /data/local /data/local/tmp /data/system /data/misc /storage /cache /system/bin
		/apex /dev /sys /sys/class /sys/class/net /sys/fs/selinux /sys/class/thermal /sys/class/power_supply /config /sys/kernel/debug /sys/module
		/system/build.prop /dev/ashmem /dev/__properties__ /proc/self/clear_refs /proc/self/ns/net /proc/self/ns/mnt /proc/self/ns/pid /sys/fs/selinux/enforce /sys/fs/selinux/status`)

	// sealedFiles are there too, with these modes, but what is in them is not here: they
	// cannot be opened, though an application of a real device can.
	sealedFiles = map[string]uint32{
		"/system/bin/sh": 0o100755, "/system/bin/toybox": 0o100755, "/system/bin/app_process64": 0o100755, "/system/bin/app_process32": 0o100755,
		"/apex/com.android.runtime/bin/linker": 0o100755, "/apex/com.android.runtime/bin/linker64": 0o100755,
		"/system/etc/fonts.xml": 0o100644, "/system/etc/init/hw/init.rc": 0o100644, "/linkerconfig/ld.config.txt": 0o100644,
		"/system/framework/framework.jar": 0o100644, "/system/framework/framework-res.apk": 0o100644,
		"/dev/binder": 0o20666, "/dev/tty": 0o20666, "/dev/ptmx": 0o20666,
		"/proc/self/pagemap": 0o100400, "/proc/self/stack": 0o100400, "/proc/self/timerslack_ns": 0o100666,
	}

	// modes are those of files that are not everybody's to read and only that.
	modes = map[string]uint32{
		"/proc/self/environ": 0o100400, "/proc/self/auxv": 0o100400, "/proc/self/io": 0o100400, "/proc/self/personality": 0o100400, "/proc/self/syscall": 0o100400,
		"/proc/self/mem": 0o100600, "/proc/self/comm": 0o100644, "/proc/self/oom_adj": 0o100644, "/proc/self/oom_score_adj": 0o100644, "/proc/self/sched": 0o100644,
		"/proc/self/loginuid": 0o100644, "/proc/self/attr/current": 0o100666, "/proc/self/clear_refs": 0o100200,
		"/system/build.prop": 0o100600, "/sys/fs/selinux/enforce": 0o100644, "/sys/kernel/mm/transparent_hugepage/enabled": 0o100644,
		"/dev/__properties__": 0o40711, "/data": 0o40771, "/data/app": 0o40771, "/data/data": 0o40771, "/data/local": 0o40751, "/data/local/tmp": 0o40771,
		"/data/system": 0o40775, "/data/misc": 0o41771, "/data/user": 0o40711,
	}

	// readableDirs exist although nothing in them does here.
	readableDirs = words(`/mnt /system/etc /system/app /system/framework /system/fonts /vendor /vendor/lib /vendor/lib64 /product /system_ext /odm
		/apex/com.android.runtime /apex/com.android.runtime/lib /apex/com.android.runtime/lib64 /apex/com.android.runtime/lib/bionic
		/apex/com.android.runtime/lib64/bionic /apex/com.android.art /apex/com.android.art/lib /apex/com.android.art/lib64
		/apex/com.android.tzdata /apex/com.android.conscrypt /dev/socket /proc/self/net /proc/self/ns /proc/sys /proc/sys/kernel
		/proc/sys/kernel/random /storage/emulated /storage/emulated/0 /storage/self /storage/self/primary /data/user`)

	readOnly = words("/system /vendor /product /system_ext /odm /apex /cache")
)

// androidLinks are the symbolic links of the system image.
func (e *Emulator) androidLinks() map[string]string {
	bionic := "/apex/com.android.runtime/" + e.abi.lib + "/bionic/"
	links := map[string]string{
		"/sdcard": "/storage/self/primary", "/etc": "/system/etc", "/bin": "/system/bin", "/d": "/sys/kernel/debug", "/data/user/0": "/data/data",
		"/proc/mounts": "self/mounts", "/proc/net": "self/net",
		"/system/bin/linker": "/apex/com.android.runtime/bin/linker", "/system/bin/linker64": "/apex/com.android.runtime/bin/linker64",
		"/system/bin/app_process": "app_process64", "/system/bin/ls": "toybox",
	}
	if e.owner != nil {
		links["/storage/self/primary"] = "/storage/emulated/0"
	}
	for lib := range bionicLibs {
		links["/system/"+e.abi.lib+"/"+lib] = bionic + lib
	}
	return links
}

// ownDir reports whether p is among the application's own files.
func (e *Emulator) ownDir(p string) bool {
	pkg := e.vm.App().PackageName
	for _, dir := range []string{"/data/data/" + pkg, "/data/user/0/" + pkg, "/data/user_de/0/" + pkg, "/storage/emulated/0/Android/data/" + pkg} {
		if p == dir || strings.HasPrefix(p, dir+"/") {
			return true
		}
	}
	return false
}

func under(p string, dirs []string) bool {
	return slices.ContainsFunc(dirs, func(dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") })
}

// view is what the policy of Android 14 has against an application's looking at a file,
// opening it or writing to it.
func (e *Emulator) view(p string, how kernel.Access) int64 {
	if rest, ok := strings.CutPrefix(p, "/proc/"+strconv.Itoa(e.kctx.Pid)); ok && (rest == "" || rest[0] == '/') {
		p = "/proc/self" + rest
	}
	if how == kernel.Write && (p == "/" || p != "/apex" && under(p, readOnly)) {
		return kernel.EROFS // which is seen before the policy
	}
	if hiddenFiles[p] || under(path.Dir(p), hiddenDirs) {
		return kernel.EACCES
	}
	if how == kernel.Look {
		return 0
	}
	if closedFiles[p] && (how == kernel.Read || p != "/dev/ashmem") {
		return kernel.EACCES
	}
	if how == kernel.Write {
		switch {
		case strings.HasPrefix(p, "/proc/self/"):
			if !slices.Contains(words("comm mem oom_adj oom_score_adj attr/current sched loginuid timerslack_ns clear_refs"), p[len("/proc/self/"):]) && !strings.HasSuffix(p, "/comm") {
				return kernel.EACCES
			}
		case under(p, []string{"/proc", "/sys", "/storage", "/mnt", "/data/app", "/dev/socket", "/apex", "/linkerconfig"}) && !e.ownDir(p):
			return kernel.EACCES
		}
	}
	return 0
}

// setupView gives the kernel layer what an application of the version sees.
func (e *Emulator) setupView() error {
	if !e.android.modern() {
		return nil
	}
	k := e.kctx
	k.View = e.view
	k.SetLinks(e.androidLinks())
	for _, dir := range readableDirs {
		e.fs.Dirs[dir] = true
	}
	for p := range closedFiles {
		if !strings.Contains(path.Base(p), ".") && !strings.HasPrefix(p, "/proc/") && !slices.Contains([]string{"/dev/ashmem", "/sys/fs/selinux/enforce", "/sys/fs/selinux/status"}, p) {
			e.fs.Dirs[p] = true
		}
	}
	for _, p := range []string{"/sys/fs/selinux/enforce", "/sys/fs/selinux/status", "/proc/self/clear_refs"} {
		e.fs.SetGen(p, func() []byte { return nil })
	}
	for p, mode := range sealedFiles {
		e.fs.Sealed[p] = mode
	}
	for prefix, libs := range privateLibs {
		dir := strings.TrimSuffix(prefix, "/") + "/" + e.abi.lib + "/"
		for lib := range libs {
			e.fs.Sealed[dir+lib] = 0o100644
		}
	}
	if e.fs.Modes == nil {
		e.fs.Modes = map[string]uint32{}
	}
	maps.Copy(e.fs.Modes, modes)
	if err := e.setupImage(); err != nil {
		return err
	}
	for p, text := range map[string]string{
		"/system/etc/hosts": "127.0.0.1       localhost\n::1             ip6-localhost\n", "/sys/devices/system/cpu/kernel_max": "31\n",
		"/sys/kernel/mm/transparent_hugepage/enabled": "always [madvise] never\n",
	} {
		e.fs.SetGen(p, func() []byte { return []byte(text) })
	}
	for _, p := range []string{"/apex/com.android.tzdata/etc/tz/tzdata", "/system/usr/share/zoneinfo/tzdata"} {
		e.fs.SetGen(p, zoneinfo.Android)
	}
	e.fs.SetGen("/system/etc/public.libraries.txt", func() []byte { return []byte(strings.Join(slices.Sorted(publicNames()), "\n") + "\n") })
	k.Limits = map[uint64][2]uint64{ // of init, and of the kernel's defaults
		3: {8 << 20, ^uint64(0)}, 4: {0, ^uint64(0)}, 7: {32768, 32768}, 8: {65536, 65536}, 12: {819200, 819200}, 13: {40, 40}, 14: {0, 0},
	}
	own := k.User() - 10000
	k.Groups = []uint32{9997, 20000 + own, 50000 + own} // everybody, the caches of its own, and what it shares with other users' copies
	k.ParentPid = e.zygote()
	k.HidesLinks = func() bool { t := e.vm.App().TargetSDK; return t == 0 || t >= 30 }
	k.Sandboxed = true
	return nil
}

// zygotePid is the process that every application is a copy of.
const zygotePid = 612

// zygote is that of the phone: another each time that it is turned on.
func (e *Emulator) zygote() int {
	if e.cfg.Unit == "" {
		return zygotePid
	}
	return 700 + int(moment{seed: e.seed()}.draw("zygote", e.started().Unix())*900)
}

// blockRuntimeSignals leaves the main thread with the signals blocked that ART and libc
// keep for themselves: SIGQUIT, SIGUSR1, SIGPIPE and that of the timers.
func (e *Emulator) blockRuntimeSignals() {
	if e.android.modern() {
		e.kctx.IgnoreSignal(1) // SIGHUP, by the zygote
		e.kctx.SetSigMask(1<<(3-1) | 1<<(10-1) | 1<<(13-1) | 1<<(32-1))
	}
}

// environment is what an application inherits, by default.
func (e *Emulator) environment() map[string]string {
	if !e.android.modern() {
		return map[string]string{
			"PATH":             "/sbin:/vendor/bin:/system/sbin:/system/bin:/system/xbin",
			"ANDROID_ROOT":     "/system",
			"ANDROID_DATA":     "/data",
			"EXTERNAL_STORAGE": "/sdcard",
		}
	}
	virt := ""
	if e.android.api >= 36 {
		virt = "/apex/com.android.virt/bin:"
	}
	return map[string]string{
		"PATH":             "/product/bin:/apex/com.android.runtime/bin:/apex/com.android.art/bin:" + virt + "/system_ext/bin:/system/bin:/system/xbin:/odm/bin:/vendor/bin:/vendor/xbin",
		"ANDROID_BOOTLOGO": "1", "ANDROID_ROOT": "/system", "ANDROID_ASSETS": "/system/app", "ANDROID_DATA": "/data", "ANDROID_STORAGE": "/storage",
		"ANDROID_ART_ROOT": "/apex/com.android.art", "ANDROID_I18N_ROOT": "/apex/com.android.i18n", "ANDROID_TZDATA_ROOT": "/apex/com.android.tzdata",
		"EXTERNAL_STORAGE": "/sdcard", "ASEC_MOUNTPOINT": "/mnt/asec", "DOWNLOAD_CACHE": "/data/cache",
		"TMPDIR": e.vm.App().DataDir() + "/cache",
	}
}
