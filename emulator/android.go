package emulator

import (
	"fmt"
	"os"
	"path/filepath"
)

// android is what depends on the version of Android whose libraries are run. See
// ANDROID14.md.
type android struct {
	api     int
	dir     string                  // of its files, under AssetRoot/android
	others  string                  // the directory of what is not in dir
	threads map[uint64]threadLayout // by the size of a pointer
	// globals is for the versions whose libc starts itself, with what the linker left
	// for it (start.go). Android 6's is not run: what it would do is done in Go.
	globals map[uint64]globalsLayout
	// adds is what the version's libc and liblog have and those that run here do not:
	// libcompat.so answers, for who only asks if it is there too.
	adds map[string]bool
	// device is which one it is, unless Config.Device says another: a name of
	// KnownDevices. Android 6 is a Nexus 5X, whose property area unidbg brings.
	device string
}

// globalsLayout has the offsets in bionic's libc_shared_globals. They are of the very
// libc that is bundled, taken from its code (getauxval, __libc_preinit_impl,
// __libc_init_common), and heapTagging by what malloc does with it.
type globalsLayout struct {
	auxv, tlsGeneration, progname, environ uint64
	heapTagging                            uint64 // which marks malloc leaves in addresses; 0, no such thing
}

// threadLayout has the offsets in a thread's block, which starts with bionic's
// pthread_internal_t.
type threadLayout struct {
	tid      uint64
	attr     uint64 // pthread_attr_t
	attrSize uint64
	result   uint64 // return_value, stored by pthread_exit
	slots    uint64 // the TLS slots, where the thread pointer points

	// Since Android 10. dtv and tls are places in the block that are ours to choose.
	stackTop uint64
	tlsPtr   uint64 // the field that points to bionic_tls
	dtv      uint64 // an empty table of dynamic thread-local variables
	tls      uint64 // bionic_tls: keys, and the buffers of strerror and others
}

var defaultAPI = 23 // the tests change it

// Since Android 10 the slots are not part of a thread's structure, and some are before
// the thread pointer. Where they go is up to us; here, past the structure.
var newerThreads = map[uint64]threadLayout{
	8: {tid: 0x10, attr: 0x18, attrSize: 56, result: 0x70, slots: 0x800, stackTop: 0x90, tlsPtr: 0x2f8, dtv: 0x700, tls: 0xb000},
	4: {tid: 0x08, attr: 0x10, attrSize: 24, result: 0x38, slots: 0x800, stackTop: 0x4c, tlsPtr: 0x294, dtv: 0x700, tls: 0xb000},
}

// What the libraries published lack: Android 6's liblog, and the libc of each.
const (
	addsLog = `__android_log_call_aborter __android_log_default_aborter __android_log_get_minimum_priority __android_log_is_loggable_len
		__android_log_logd_logger __android_log_set_aborter __android_log_set_default_tag __android_log_set_logger
		__android_log_set_minimum_priority __android_log_stderr_logger __android_log_write_log_message `
	adds34 = addsLog + "close_range copy_file_range memset_explicit"
	adds35 = addsLog + `android_crash_detail_register android_crash_detail_unregister android_crash_detail_replace_name android_crash_detail_replace_data
		epoll_pwait2 epoll_pwait2_64 _Fork localtime_rz mbsrtowcs_l mktime_z strerrorname_np tcgetwinsize tcsetwinsize timespec_getres
		tzalloc tzfree wcsrtombs_l`
	adds36 = adds35 + " lchmod mseal pthread_getaffinity_np pthread_setaffinity_np qsort_r sig2str str2sig sched_getattr sched_setattr"
)

// AOSP publishes one runtime for Android 15 and 16. libc++, libz, libcrypto and libssl it
// publishes up to Android 14.
var globals35 = map[uint64]globalsLayout{
	8: {auxv: 0x418, tlsGeneration: 0x478, progname: 0x630, environ: 0x638, heapTagging: 0x688},
	4: {auxv: 0x414, tlsGeneration: 0x434, progname: 0x51c, environ: 0x520},
}

var androids = []*android{
	{api: 23, dir: "sdk23", threads: map[uint64]threadLayout{
		8: {tid: 0x10, attr: 0x18, attrSize: 56, result: 0x70, slots: 0xb0},
		4: {tid: 0x08, attr: 0x10, attrSize: 24, result: 0x38, slots: 0x48},
	}},
	{api: 34, dir: "sdk34", threads: newerThreads, globals: map[uint64]globalsLayout{
		8: {auxv: 0x418, tlsGeneration: 0x478, progname: 0x630, environ: 0x638, heapTagging: 0x668},
		4: {auxv: 0x414, tlsGeneration: 0x434, progname: 0x51c, environ: 0x520},
	}, adds: setOf(adds34), device: "motorola-edge-50-pro"},
	{api: 35, dir: "sdk35", others: "sdk34", threads: newerThreads, globals: globals35, adds: setOf(adds35), device: "motorola-edge-50-pro-android15"},
	{api: 36, dir: "sdk35", others: "sdk34", threads: newerThreads, globals: globals35, adds: setOf(adds36), device: "motorola-edge-50-pro-android16"},
}

func chooseAndroid(api int) (*android, error) {
	if api == 0 {
		api = defaultAPI
	}
	var known []int
	for _, a := range androids {
		if a.api == api {
			return a, nil
		}
		known = append(known, a.api)
	}
	return nil, fmt.Errorf("unknown API level %d: want one of %v", api, known)
}

// roots are the directories of the version's files, on the host: what is in the first
// one goes before.
func (a *android) roots(assets string) []string {
	r := []string{filepath.Join(assets, "android", a.dir)}
	if a.others != "" {
		r = append(r, filepath.Join(assets, "android", a.others))
	}
	return r
}

// library is where the version has a system library, on the host. If it has none, it is
// where it would be.
func (a *android) library(assets string, kind *abi, name string) string {
	roots := a.roots(assets)
	for _, r := range roots {
		if p := filepath.Join(r, kind.lib, name); isFile(p) {
			return p
		}
	}
	return filepath.Join(roots[0], kind.lib, name)
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// lacks is the first file that the emulator needs of assets for this version and kind of
// code, and is not there; "" if nothing is missing. It is enough to look for one library
// in each directory.
func (a *android) lacks(assets string, kind *abi) string {
	for i, r := range a.roots(assets) {
		if p := filepath.Join(r, kind.lib, []string{"libc.so", "libz.so"}[i]); !isFile(p) {
			return p
		}
	}
	return ""
}

// API is the API level of the Android whose libraries run: Config.API, or 23.
func (e *Emulator) API() int { return e.android.api }
