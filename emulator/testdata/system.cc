// What an application sees of the system it runs on. As threads.cc: each probe writes
// lines of text. system.txt has those of an application on Android 12's emulator image,
// and those that begin with "#" are not the same here.
//
//   aarch64-linux-android31-clang++ -std=c++20 -Os -w -static-libstdc++ -s -shared -fPIC -o system.so system.cc -llog -lz
#include <string>
#include <vector>
#include <algorithm>
#include <set>
#include <dirent.h>
#include <dlfcn.h>
#include <elf.h>
#include <errno.h>
#include <fcntl.h>
#include <link.h>
#include <pthread.h>
#include <signal.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/auxv.h>
#include <sys/mman.h>
#include <sys/prctl.h>
#include <sys/resource.h>
#include <sys/stat.h>
#include <sys/statfs.h>
#include <sys/syscall.h>
#include <sys/system_properties.h>
#include <sys/xattr.h>
#include <time.h>
#include <unistd.h>
#include <android/log.h>
#include <zlib.h>
#ifdef __LP64__
#define LIB "lib64"
#else
#define LIB "lib"
#endif
static char text[1 << 18];
static size_t used;
static void out(const char* f, ...) { va_list v; va_start(v, f); used += vsnprintf(text + used, sizeof text - used, f, v); va_end(v); }
#define E(x) (errno = 0, ((long)(x)) == -1 ? -errno : 0)
// plain takes away what is of one installation.
static std::string plain(std::string s) {
    size_t a = s.find("/data/app/");
    if (a != std::string::npos) { size_t l = s.rfind('/'); s = s.substr(0, a) + "<app>" + (s.find("/lib/", a) != std::string::npos ? "/lib" : "") + s.substr(l); }
    for (size_t i; (i = s.find("lib64")) != std::string::npos;) s.replace(i, 5, "lib");
    for (size_t i; (i = s.find("process64")) != std::string::npos;) s.replace(i, 9, "process");
    for (size_t i; (i = s.find("process32")) != std::string::npos;) s.replace(i, 9, "process");
    for (size_t i; (i = s.find("linker64")) != std::string::npos;) s.replace(i, 8, "linker");
    for (size_t i; (i = s.find("-arm32.so")) != std::string::npos;) s.erase(i, 6);
    return s;
}
static std::string all(const char* p) { std::string s; char b[4096]; int f = open(p, O_RDONLY); if (f < 0) return s; for (long n; (n = read(f, b, sizeof b)) > 0;) s.append(b, n); close(f); return s; }
static std::vector<std::string> lines(const std::string& s) { std::vector<std::string> v; size_t at = 0, n; while ((n = s.find('\n', at)) != std::string::npos) v.push_back(s.substr(at, n - at)), at = n + 1; return v; }

static void maps() {
    std::string last; std::string shown;
    for (auto& l : lines(all("/proc/self/maps"))) {
        unsigned long lo, hi, off, ino; char perm[5], dev[12]; int n = 0;
        if (sscanf(l.c_str(), "%lx-%lx %4s %lx %11s %lu %n", &lo, &hi, perm, &off, dev, &ino, &n) < 6) { out("odd line %s\n", l.c_str()); continue; }
        std::string name = plain(n ? l.substr(n) : "");
        for (const char* w : {"/libc.so", "/libm.so", "/libdl.so", "/libz.so", "/liblog.so", "/system.so", "/linker"}) {
            if (name.size() < strlen(w) || name.compare(name.size() - strlen(w), strlen(w), w)) continue;
            struct stat st; std::string raw = l.substr(n);
            bool ok = stat(raw.c_str(), &st) == 0 && st.st_ino == ino;
            if (name != last) out("%s%s inode %d offset %lx:", last.empty() ? "" : "\n", name.c_str(), ok, off);
            last = name; out(" %s", perm);
        }
        if (name == "[stack]" || name == "[vdso]" || name == "[vvar]" || name == "[heap]") shown += " " + name;
    }
    out("\nspecial%s\n", shown.c_str());
}
static void* handle_of(const char* n) { return dlopen(n, RTLD_NOW); }
__attribute__((visibility("hidden"))) static void modules() {
    Dl_info i;
    struct { const char* n; void* p; } f[] = {{"getpid", (void*)getpid}, {"sin", dlsym(RTLD_DEFAULT, "sin")}, {"dlopen", (void*)dlopen}, {"log", (void*)__android_log_write}, {"zlib", (void*)crc32}, {"mine", (void*)modules}};
    for (auto& x : f) { memset(&i, 0, sizeof i); int r = dladdr(x.p, &i); out("%s %d %s %s\n", x.n, r, r && i.dli_fname ? plain(i.dli_fname).c_str() : "-", r && i.dli_sname ? i.dli_sname : "-"); }
    out("nowhere %d\n", dladdr((void*)16, &i));
    static std::vector<std::string> names; static int with;
    names.clear(), with = 0;
    dl_iterate_phdr([](dl_phdr_info* p, size_t s, void*) { names.push_back(p->dlpi_name ? plain(p->dlpi_name) : "(null)"); with += s >= sizeof(dl_phdr_info) && p->dlpi_adds >= names.size(); return 0; }, 0);
    out("first %s adds %d\n", names[0].c_str(), with == (int)names.size());
    for (auto& n : names) for (const char* w : {"libc.so", "libm.so", "libdl.so", "libz.so", "liblog.so", "system.so", "linker", "[vdso]"}) if (n == w || n.size() > strlen(w) && !n.compare(n.size() - strlen(w) - 1, std::string::npos, std::string("/") + w)) out("has %s\n", n.c_str());
    out("stop %d\n", dl_iterate_phdr([](dl_phdr_info*, size_t, void*) { return 7; }, 0));
}
static std::string message() { const char* e = dlerror(); if (!e) return "-"; std::string s = plain(e); for (const char* q : {"\"/data/app/"}) { size_t a = s.find(q); if (a != std::string::npos) s.erase(a, s.find('"', a + 1) - a); } size_t c = s.find("(classloader-namespace)"); return s; }
static void loading() {
    dlerror();
    for (const char* n : {"libc.so", "libm.so", "libdl.so", "liblog.so", "libz.so", "libandroid.so", "libEGL.so", "libGLESv2.so", "libjnigraphics.so", "libOpenSLES.so", "libmediandk.so", "libaaudio.so", "libvulkan.so", "libstdc++.so", "libnativewindow.so", "libneuralnetworks.so", "libcamera2ndk.so", "libbinder_ndk.so", "libicu.so",
                          "libcrypto.so", "libssl.so", "libsqlite.so", "libart.so", "libcutils.so", "libutils.so", "libbinder.so", "libc++.so", "libandroid_runtime.so", "libnativehelper.so", "libicuuc.so", "libselinux.so", "libnetd_client.so", "ld-android.so", "libdl_android.so", "libbacktrace.so", "libskia.so", "libexpat.so", "libnope.so",
                          "/system/" LIB "/libc.so", "/system/" LIB "/libz.so", "/system/" LIB "/liblog.so", "/system/" LIB "/libcutils.so", "/system/" LIB "/libssl.so", "/system/" LIB "/libandroid_runtime.so", "/apex/com.android.runtime/" LIB "/bionic/libc.so", "/apex/com.android.art/" LIB "/libart.so", "/apex/com.android.conscrypt/" LIB "/libcrypto.so", "/vendor/" LIB "/libnope.so", "/system/" LIB "/libnope.so", "/data/local/tmp/libnope.so", "/libnope.so", "sub/libnope.so", "/proc/self/maps"}) {
        void* h = handle_of(n);
        out("%s: %s\n", plain(n).c_str(), h ? "loaded" : message().c_str());
    }
    void* c = handle_of("libc.so");
    out("symbol %d missing %d", dlsym(c, "getpid") == (void*)getpid, dlsym(c, "no_such_symbol") != 0), out(" %s\n", message().c_str());
    out("default missing %d", dlsym(RTLD_DEFAULT, "no_such_symbol") != 0), out(" %s\n", message().c_str());
    out("nothing asked %s", message().c_str()), out(" bad handle %d", dlsym((void*)0x1235, "getpid") != 0), out(" %s\n", message().c_str());
    out("null name %d", dlsym(c, 0) != 0), out(" %s\n", message().c_str());
    out("close %d again %d %s\n", dlclose(c), dlclose((void*)0x1235), message().c_str());
    out("no load: libz %d", dlopen("libz.so", RTLD_NOLOAD) != 0), out(" libnope %d", dlopen("libnope.so", RTLD_NOLOAD) != 0), out(" %s\n", message().c_str());
    out("flags 0x%x %d %s\n", 0x100000, dlopen("libz.so", 0x100000) != 0, message().c_str());
    out("empty name %d", dlopen("", RTLD_NOW) != 0), out(" %s\n", message().c_str());
    out("self %d", dlopen(0, RTLD_NOW) != 0), out(" version %d", dlvsym(dlopen("libc.so", RTLD_NOW), "getpid", "LIBC") == (void*)getpid), out(" other version %d", dlvsym(dlopen("libc.so", RTLD_NOW), "getpid", "NOPE") != 0), out(" %s\n", message().c_str());
    // Libraries that a library of the application cannot reach by looking everywhere.
    for (const char* s : {"SHA256_Init", "sqlite3_open", "_ZN7android2spI14ProcessStateE", "JNI_GetCreatedJavaVMs", "inflate", "SSL_new", "gonidbg_stub", "deflateInit_", "__cxa_throw", "android_get_exported_namespace", "ANativeWindow_fromSurface"}) out("%s %d ", s, dlsym(RTLD_DEFAULT, s) != 0);
    out("\n");
}
static void properties() {
    char v[PROP_VALUE_MAX + 1];
    for (const char* n : {"ro.build.version.sdk", "ro.build.version.release", "ro.build.version.release_or_codename", "ro.build.version.codename", "ro.build.version.incremental", "ro.build.version.security_patch", "ro.build.version.preview_sdk", "ro.build.version.base_os", "ro.build.version.min_supported_target_sdk", "ro.build.version.all_codenames",
                          "ro.build.id", "ro.build.display.id", "ro.build.type", "ro.build.tags", "ro.build.user", "ro.build.host", "ro.build.date", "ro.build.date.utc", "ro.build.fingerprint", "ro.build.characteristics", "ro.build.description", "ro.build.flavor", "ro.build.product", "ro.build.version.min_supported",
                          "ro.product.model", "ro.product.brand", "ro.product.name", "ro.product.device", "ro.product.board", "ro.product.manufacturer", "ro.product.locale", "ro.product.cpu.abi", "ro.product.cpu.abi2", "ro.product.cpu.abilist", "ro.product.cpu.abilist32", "ro.product.cpu.abilist64", "ro.product.first_api_level", "ro.product.system.model", "ro.product.vendor.model", "ro.product.odm.model", "ro.product.product.model", "ro.system.build.version.sdk", "ro.vendor.build.version.sdk", "ro.system.build.fingerprint", "ro.vendor.build.fingerprint", "ro.bootimage.build.fingerprint", "ro.vendor.api_level", "ro.board.first_api_level",
                          "ro.serialno", "ro.boot.serialno", "ro.bootloader", "ro.baseband", "ro.hardware", "ro.boot.hardware", "ro.boot.mode", "ro.bootmode", "ro.boot.verifiedbootstate", "ro.boot.flash.locked", "ro.boot.vbmeta.device_state", "ro.boot.veritymode", "ro.boot.qemu", "ro.kernel.qemu", "ro.debuggable", "ro.secure", "ro.adb.secure", "ro.oem_unlock_supported", "ro.crypto.state", "ro.crypto.type", "ro.zygote", "ro.sf.lcd_density", "ro.opengles.version", "ro.treble.enabled", "ro.vndk.version", "ro.apex.updatable", "ro.dalvik.vm.native.bridge", "ro.dalvik.vm.isa.arm", "ro.runtime.firstboot", "ro.config.ringtone", "ro.com.google.clientidbase",
                          "gsm.version.baseband", "gsm.operator.alpha", "gsm.sim.state", "gsm.sim.operator.numeric", "net.dns1", "net.hostname", "persist.sys.timezone", "persist.sys.locale", "persist.sys.language", "persist.sys.usb.config", "sys.usb.state", "sys.boot_completed", "dev.bootcomplete", "init.svc.adbd", "init.svc.zygote", "service.adb.root", "service.bootanim.exit", "dalvik.vm.heapsize", "dalvik.vm.heapgrowthlimit", "dalvik.vm.isa.x86_64.variant", "dalvik.vm.isa.arm64.variant", "selinux.reload_policy", "wifi.interface", "vold.decrypt", "log.tag", "debug.atrace.tags.enableflags", "no.such.property"}) {
        memset(v, 0, sizeof v);
        int r = __system_property_get(n, v);
        const prop_info* p = __system_property_find(n);
        bool show = !strncmp(n, "ro.build.version.", 17) || strstr(n, "abi") || strstr(n, "tags") || strstr(n, "ro.build.type") || strstr(n, "secure") || strstr(n, "debuggable") || strstr(n, "treble") || strstr(n, "zygote") || strstr(n, "crypto") || strstr(n, "updatable") || strstr(n, "init.svc") || strstr(n, "boot_") || strstr(n, "bootc") || strstr(n, "verity") || strstr(n, "flash") || strstr(n, "vbmeta") || strstr(n, "verified") || strstr(n, "dalvik.vm.") || strstr(n, "sdk");
        out("%s %s%s%s\n", n, p ? "found" : "none", r ? " " : "", r ? (show ? v : "set") : "");
    }
    static int seen;
    seen = 0, __system_property_foreach([](const prop_info*, void*) { seen++; }, 0);
    out("foreach many %d\n", seen > 100);
    DIR* d = opendir("/dev/__properties__");
    out("directory %s", d ? "opens" : strerror(errno)); if (d) { int n = 0; while (readdir(d)) n++; out(" many %d", n > 50), closedir(d); }
    struct stat s; out("\nstat %d kind %o\n", E(stat("/dev/__properties__", &s)), s.st_mode & 0170777);
    for (const char* n : {"properties_serial", "property_info", "u:object_r:default_prop:s0", "u:object_r:build_prop:s0", "u:object_r:serialno_prop:s0", "u:object_r:debug_prop:s0"}) out("%s %d ", n, E(open((std::string("/dev/__properties__/") + n).c_str(), O_RDONLY)));
    out("\n");
}
static void files() {
    for (const char* p : {"/", "/data", "/data/app", "/data/data", "/data/user/0", "/data/local", "/data/local/tmp", "/data/system", "/data/misc", "/sdcard", "/storage", "/mnt", "/cache", "/system", "/system/bin", "/system/xbin", "/system/" LIB, "/system/etc", "/system/app", "/system/framework", "/system/fonts", "/vendor", "/vendor/" LIB, "/product", "/system_ext", "/odm", "/apex", "/apex/com.android.runtime", "/apex/com.android.runtime/" LIB "/bionic", "/apex/com.android.art/" LIB, "/apex/com.android.tzdata", "/apex/com.android.conscrypt", "/dev", "/dev/socket", "/dev/block", "/proc", "/proc/1", "/proc/net", "/proc/self", "/proc/self/fd", "/proc/self/task", "/proc/self/net", "/proc/self/ns", "/proc/sys/kernel", "/sys", "/sys/class", "/sys/class/net", "/sys/fs/selinux", "/sys/devices/system/cpu", "/sys/class/thermal", "/sys/class/power_supply", "/sbin", "/config", "/metadata", "/acct", "/d", "/su"}) {
        struct stat s{}; int e = E(lstat(p, &s)); DIR* d = (errno = 0, opendir(p)); int o = d ? 0 : -errno, n = 0; if (d) { while (readdir(d)) n++; closedir(d); }
        out("%s stat %d%s open %d%s access %d %d\n", plain(p).c_str(), e, e ? "" : S_ISLNK(s.st_mode) ? " link" : S_ISDIR(s.st_mode) ? " dir" : " file", o, o || n > 2 ? "" : " empty", E(access(p, R_OK)), E(access(p, W_OK)));
    }
    for (const char* p : {"/system/bin/app_process", "/system/bin/linker", "/system/bin/linker64", "/system/bin/sh", "/system/bin/su", "/system/xbin/su", "/sbin/su", "/system/bin/ls", "/system/bin/toybox", "/system/build.prop", "/vendor/build.prop", "/default.prop", "/system/etc/prop.default", "/system/etc/public.libraries.txt", "/system/etc/hosts", "/system/etc/fonts.xml", "/system/etc/linker.config.txt", "/linkerconfig/ld.config.txt", "/system/framework/framework.jar", "/system/framework/framework-res.apk", "/system/" LIB "/libc.so", "/system/" LIB "/libandroid_runtime.so", "/system/usr/share/zoneinfo/tzdata", "/apex/com.android.tzdata/etc/tz/tzdata", "/apex/com.android.runtime/bin/linker64", "/apex/com.android.runtime/" LIB "/bionic/libc.so", "/init", "/init.rc", "/system/etc/init/hw/init.rc", "/data/local.prop", "/data/anr", "/data/tombstones",
                          "/dev/null", "/dev/zero", "/dev/random", "/dev/urandom", "/dev/ashmem", "/dev/binder", "/dev/kmsg", "/dev/tty", "/dev/ptmx", "/dev/fuse", "/dev/log/main", "/dev/socket/logdw", "/dev/socket/logdr", "/dev/__properties__", "/dev/mem", "/dev/kvm", "/dev/qemu_pipe", "/dev/socket/zygote",
                          "/proc/cpuinfo", "/proc/meminfo", "/proc/stat", "/proc/version", "/proc/uptime", "/proc/loadavg", "/proc/filesystems", "/proc/mounts", "/proc/partitions", "/proc/modules", "/proc/vmstat", "/proc/misc", "/proc/kallsyms", "/proc/cmdline", "/proc/config.gz", "/proc/interrupts", "/proc/net/tcp", "/proc/net/tcp6", "/proc/net/udp", "/proc/net/arp", "/proc/net/route", "/proc/net/dev", "/proc/net/unix", "/proc/net/if_inet6", "/proc/1/cmdline", "/proc/2/stat", "/proc/sys/kernel/random/boot_id", "/proc/sys/kernel/random/uuid", "/proc/sys/kernel/osrelease", "/proc/sys/kernel/randomize_va_space", "/proc/sys/vm/overcommit_memory", "/proc/sys/fs/pipe-max-size", "/proc/sys/kernel/pid_max", "/proc/sys/kernel/cap_last_cap",
                          "/proc/self/maps", "/proc/self/smaps", "/proc/self/smaps_rollup", "/proc/self/status", "/proc/self/stat", "/proc/self/statm", "/proc/self/cmdline", "/proc/self/comm", "/proc/self/environ", "/proc/self/auxv", "/proc/self/mounts", "/proc/self/mountinfo", "/proc/self/mem", "/proc/self/pagemap", "/proc/self/limits", "/proc/self/cgroup", "/proc/self/wchan", "/proc/self/syscall", "/proc/self/stack", "/proc/self/oom_score", "/proc/self/oom_adj", "/proc/self/oom_score_adj", "/proc/self/attr/current", "/proc/self/attr/prev", "/proc/self/exe", "/proc/self/root", "/proc/self/cwd", "/proc/self/io", "/proc/self/sched", "/proc/self/personality", "/proc/self/loginuid", "/proc/self/timerslack_ns", "/proc/self/ns/net", "/proc/self/clear_refs", "/proc/self/numa_maps",
                          "/sys/devices/system/cpu/possible", "/sys/devices/system/cpu/present", "/sys/devices/system/cpu/online", "/sys/devices/system/cpu/kernel_max", "/sys/devices/system/cpu/cpu0/cpufreq/cpuinfo_max_freq", "/sys/devices/system/cpu/cpu0/cpufreq/scaling_cur_freq", "/sys/devices/system/cpu/cpu0/regs/identification/midr_el1", "/sys/class/net/wlan0/address", "/sys/class/net/lo/address", "/sys/class/android_usb/android0/iSerial", "/sys/fs/selinux/enforce", "/sys/fs/selinux/status", "/sys/kernel/mm/transparent_hugepage/enabled", "/sys/block/mmcblk0/device/cid", "/sys/module"}) {
        struct stat s{}; int e = E(lstat(p, &s)), f = (errno = 0, open(p, O_RDONLY | O_NONBLOCK)), o = f < 0 ? -errno : 0; char b[64]; long n = f < 0 ? 0 : (errno = 0, read(f, b, 64)); int r = n < 0 ? -errno : n > 0; if (f >= 0) close(f);
        out("%s stat %d %o open %d", plain(p).c_str(), e, e ? 0 : s.st_mode, o); if (f >= 0) out(" read %d", r); out(" access %d %d\n", E(access(p, R_OK)), E(access(p, W_OK)));
    }
}
static void contents() {
    auto keys = [](const char* p) { out("%s:", p); for (auto& l : lines(all(p))) { size_t c = l.find(':'); out(" %s", l.substr(0, c).c_str()); } out("\n"); };
    keys("/proc/self/status"), keys("/proc/meminfo");
    for (auto& l : lines(all("/proc/self/status"))) for (const char* w : {"TracerPid", "Seccomp:", "NoNewPrivs", "CapEff", "CapBnd", "CapInh", "SigBlk", "SigIgn", "PPid", "Umask", "Groups", "State", "FDSize", "NSpid", "CapAmb"}) if (!l.compare(0, strlen(w), w)) { std::string v = l; if (!strcmp(w, "PPid")) v = v == "PPid:\t1" ? "PPid 1" : "PPid other"; if (!strcmp(w, "Groups")) v = "Groups has inet " + std::to_string(l.find("3003") != std::string::npos) + " everybody " + std::to_string(l.find("9997") != std::string::npos); if (!strcmp(w, "NSpid")) v = "NSpid"; out("  %s\n", v.c_str()); }
    out("ppid 1 %d\n", getppid() == 1);
    std::string s = all("/proc/self/stat"); size_t c = s.rfind(')'); int n = 0; for (char x : s.substr(c)) n += x == ' '; out("stat fields %d state %c\n", n + 2, s[c + 2]);
    std::string cg = all("/proc/self/cgroup"); out("cgroup lines %d ", (int)lines(cg).size()); for (auto& l : lines(cg)) out("%s ", l.substr(0, l.find("uid")).c_str());
    out("\ncontext %.30s\n", all("/proc/self/attr/current").c_str());
    std::set<std::string> fs; int mounts = 0; for (auto& l : lines(all("/proc/self/mounts"))) { char a[256], b[256], t[64], o[8]; if (sscanf(l.c_str(), "%255s %255s %63s %7s", a, b, t, o) == 4) { mounts++; for (const char* w : {"/", "/dev", "/proc", "/sys", "/data", "/apex", "/system", "/vendor", "/storage", "/dev/pts", "/sys/fs/selinux", "/apex/com.android.runtime"}) if (!strcmp(b, w)) out("mount %s %s %.2s\n", b, t, o); } }
    out("limits:"); for (auto& l : lines(all("/proc/self/limits"))) out(" [%s]", l.substr(0, l.find("  ")).c_str()); out("\n");
    char b[300]; for (const char* p : {"/proc/self/exe", "/proc/self/cwd", "/proc/self/root", "/sdcard", "/etc", "/bin", "/system/bin/linker64", "/system/bin/ls", "/system/bin/app_process", "/system/" LIB "/libc.so", "/default.prop", "/d", "/proc/self/fd/0", "/proc/mounts", "/proc/net", "/proc/thread-self", "/proc/self/ns/net"}) { long r = (errno = 0, readlink(p, b, 299)); if (r < 0) out("link %s %d\n", plain(p).c_str(), -errno); else b[r] = 0, out("link %s %s\n", plain(p).c_str(), !strncmp(b, "/proc/", 0) && strstr(b, "[") ? "namespace" : plain(b).c_str()); }
    std::vector<std::string> pids; DIR* d = opendir("/proc"); int own = 0, others = 0; if (d) { while (dirent* e = readdir(d)) if (e->d_name[0] >= '0' && e->d_name[0] <= '9') { if (atoi(e->d_name) == getpid()) own++; else others++; } closedir(d); } out("processes own %d others %d\n", own, others);
    out("cpuinfo keys:"); std::set<std::string> k; for (auto& l : lines(all("/proc/cpuinfo"))) if (l.size()) k.insert(l.substr(0, l.find_first_of("\t:"))); for (auto& x : k) out(" %s;", x.c_str()); out("\n");
    struct statfs f; for (const char* p : {"/", "/data", "/dev", "/proc", "/sys", "/system", "/apex/com.android.runtime", "/storage/emulated/0"}) { int e = E(statfs(p, &f)); out("statfs %s %d %lx\n", p, e, e ? 0 : (long)f.f_type); }
}
static void process() {
    extern char** environ;
    std::set<std::string> names; for (char** e = environ; *e; e++) names.insert(std::string(*e).substr(0, strchr(*e, '=') - *e));
    out("environment"); for (auto& n : names) out(" %s", n.c_str()); out("\n");
    for (const char* n : {"PATH", "ANDROID_ROOT", "ANDROID_DATA", "ANDROID_STORAGE", "ANDROID_ART_ROOT", "ANDROID_I18N_ROOT", "ANDROID_TZDATA_ROOT", "ANDROID_ASSETS", "EXTERNAL_STORAGE", "ASEC_MOUNTPOINT", "ANDROID_BOOTLOGO", "DOWNLOAD_CACHE", "TMPDIR", "HOME", "ANDROID_SOCKET_zygote"}) out("%s=%s\n", n, getenv(n) ? getenv(n) : "(none)");
    for (int r = 0; r < 16; r++) { rlimit l; getrlimit(r, &l); auto s = [](rlim_t v) { return v == RLIM_INFINITY ? std::string("inf") : std::to_string(v); }; if (r == 6 || r == 11) out("limit %d some\n", r); else out("limit %d %s %s\n", r, s(l.rlim_cur).c_str(), s(l.rlim_max).c_str()); }
    out("dumpable %d seccomp %d no new privileges %d keep caps %d timer slack %d pdeathsig ok\n", prctl(PR_GET_DUMPABLE), prctl(PR_GET_SECCOMP), prctl(PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0), prctl(PR_GET_KEEPCAPS), prctl(PR_GET_TIMERSLACK));
    sigset64_t m; sigprocmask64(SIG_SETMASK, 0, &m); out("blocked"); for (int i = 1; i <= 64; i++) if (sigismember64(&m, i)) out(" %d", i);
    out("\nnot default"); for (int i = 1; i <= 64; i++) { struct sigaction64 a{}; if (!sigaction64(i, 0, &a) && a.sa_handler != SIG_DFL) out(" %d:%s", i, a.sa_handler == SIG_IGN ? "ignored" : "handled"); }
    out("\nauxv secure %ld page %ld clktck %ld uid %d\n", getauxval(AT_SECURE), getauxval(AT_PAGESZ), getauxval(AT_CLKTCK), getauxval(AT_UID) == getuid());
    out("uid range %d gid same %d\n", getuid() >= 10000 && getuid() < 20000, getgid() == getuid());
    gid_t g[64]; int n = getgroups(64, g); out("groups"); for (int i = 0; i < n; i++) if (g[i] < 10000) out(" %d", g[i]); out(" and own %d\n", n > 0);
    char b[128]{}; prctl(PR_GET_NAME, b); out("umask %o cpus %ld\n", umask(077), sysconf(_SC_NPROCESSORS_CONF) > 0);
    out("target %d device %d\n", android_get_application_target_sdk_version(), android_get_device_api_level() == atoi([] { static char v[92]; __system_property_get("ro.build.version.sdk", v); return v; }()));
}
static void zones() {
    for (const char* z : {"America/Sao_Paulo", "UTC", "Asia/Shanghai", "Europe/London", "Asia/Kolkata", "America/New_York", "No/Such", "GMT+3", "<-03>3"}) {
        setenv("TZ", z, 1), tzset();
        for (time_t t : {(time_t)0, (time_t)1700000000, (time_t)1720000000, (time_t)1540000000, (time_t)1546300800}) { tm l; char b[64]; localtime_r(&t, &l), strftime(b, 64, "%F %T %z %Z", &l), out("%s %ld: %s dst %d back %d\n", z, (long)t, b, l.tm_isdst, mktime(&l) == t); }
    }
    unsetenv("TZ"), tzset();
}
struct { const char* name; void (*fn)(); } probes[] = {{"maps", maps}, {"modules", modules}, {"loading", loading}, {"properties", properties}, {"files", files}, {"contents", contents}, {"process", process}, {"zones", zones}};
extern "C" __attribute__((visibility("default"))) const char* probe(int i) {
    if (i >= (int)(sizeof probes / sizeof *probes)) return nullptr;
    used = 0, out("== %s\n", probes[i].name), probes[i].fn();
    return text;
}
