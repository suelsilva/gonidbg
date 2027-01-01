// Package emulator is gonidbg's high-level API: a full-featured Android AArch64
// native library (.so) emulator in pure Go (plus optional Unicorn / dynarmic
// engines). It boots an emulated AArch64 Android process, maps + links real
// bionic (libc/libm/libdl + auto-resolved DT_NEEDED dependencies) and your
// target .so into guest memory, services Linux syscalls and the ~232-slot
// JNI/JavaVM surface, and lets you call native functions by symbol, offset, or
// JNI signature, inspect/hook execution, and snapshot/pool instances.
//
// Typical use:
//
//	e, err := emulator.New(emulator.Config{SOPath: "libfoo.so"})
//	if err != nil {
//		log.Fatal(err)
//	}
//	defer e.Close()
//	ret, err := e.CallSymbol("add", 2, 3) // -> 5
//
// It is engine-agnostic and JVM-free: a single Go binary, sub-millisecond
// dirty-page snapshot restores, and zero external Go module dependencies.
package emulator

import (
	"context"
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/suelsilva/gonidbg/dvm"
	"github.com/suelsilva/gonidbg/internal/emu"
	"github.com/suelsilva/gonidbg/internal/kernel"
	"github.com/suelsilva/gonidbg/internal/loader"
	"github.com/suelsilva/gonidbg/internal/memory"
	"github.com/suelsilva/gonidbg/internal/vfs"
)

// Config controls how an Emulator boots.
type Config struct {
	// API is the API level of the Android whose libraries to run: 23 (Android 6), or 34
	// (Android 14, see ANDROID14.md). 0 = the one closest to Device's, or else 23.
	API int
	// AssetRoot is the directory containing android/sdk23/... (bionic libs +
	// synthetic /proc, properties, tzdata). Empty = auto-locate via
	// Locate("assets"); if no such directory is found, the copy embedded in the
	// binary is unpacked into the user cache directory and used.
	AssetRoot string
	// SOPath is an optional "main" shared object to load+init at boot (its
	// DT_NEEDED dependencies, DT_INIT/init_array, and JNI_OnLoad run). Empty =
	// boot bionic only; load libraries yourself with LoadLibrary.
	SOPath string
	// JNI is the Java callback handler the guest's JNIEnv calls dispatch to.
	// nil = dvm.AbstractJni{} (everything returns null/0). Implement dvm.Jni (or
	// embed dvm.AbstractJni and override a few methods) to model the Java side.
	JNI dvm.Jni
	// DexPath optionally loads a classes.dex or .apk/.zip archive at boot so
	// FindClass/GetMethodID/GetFieldID/IsInstanceOf resolve against real class,
	// interface, method, and field metadata instead of being synthesized.
	DexPath string
	// ProcessName is the emulated process name reported via /proc/self/* etc.
	// Empty = the package of the APK in DexPath, if it is one.
	ProcessName string

	// TargetSDK is the version that the application is built for, on which some of what
	// newer versions do depends. 0: what the APK says, or else the newest.
	TargetSDK int
	// Pid reported to the guest (getpid/gettid/...). 0 = another each time with a Unit, as
	// when an application is opened again, or else a default (28859).
	Pid int
	// ABI is the kind of libraries to run: "arm64-v8a" or "armeabi-v7a", which only
	// the "interp" engine does. Empty = that of SOPath, or else "arm64-v8a". As in
	// Android, one process does not load both.
	ABI string
	// Engine selects the CPU backend: "interp" | "unicorn" | "dynarmic" | ""
	// (auto / $GONIDBG_ENGINE / fastest compiled in).
	Engine string
	// Device is the phone to be: one of KnownDevices, or read with ReadDevice. Without
	// it, Android 6 is a Nexus 5X, as in unidbg, and Android 14 a Motorola Edge 50 Pro.
	Device *Device
	// Unit says which phone of its model the device is: any text, such as "phone 1". Two of
	// them live different days: when they charge and for how long, how warm they are, how
	// much of the disk is in use, since when they have been on (without Uptime). One of
	// them is always the same, from one run to the next, with nothing to be kept. And each
	// has an owner, with an operator, a network, settings and identifiers of a test: see
	// Emulator.Owner. The guest
	// does not see the text, nor does it change what getrandom gives. DeviceFor chooses the
	// device too from such a text.
	Unit string
	// PhoneState says that the application may read the IMEI, the IMSI, the number of the
	// SIM and the serial number of the owner's phone (see Unit). Since Android 10 only those
	// of the system may: without it they are refused, as to any other.
	PhoneState bool
	// Granted are the permissions that its user gave to the application, such as
	// "android.permission.CAMERA". Those that nobody has to give it has if its manifest asks
	// for them.
	Granted []string
	// Packages are applications that are in the phone and that this one sees, with a Unit,
	// by their names. Without them the owner has some (see Owner.Packages), and an
	// application is told of those that its manifest lets it see.
	Packages []string
	// Battery, if not nil, is the battery at a time of the guest's clock. Without it, it
	// has the days of any phone, none of them like another: see Unit.
	Battery func(at time.Time) Battery
	// SensorReading, if not nil, is what a sensor measures at a time, counted from when
	// the device started: the values of ASensorEvent.data. nil is Sensor.Reading or, if
	// there is none, that of a phone lying still on a table.
	SensorReading func(s *Sensor, at time.Duration) []float32
	// Properties supplies static Android system property values for
	// __system_property_get (checked before PropertyProvider). Additional values
	// can be set dynamically with Emulator.SetProperty.
	Properties map[string]string
	// PropertyProvider, if set, answers the loaded .so's __system_property_get(key)
	// calls: return (value, true) to supply a value, or ("", false) for "unset".
	PropertyProvider func(key string) (string, bool)
	// FileResolver, if set, is consulted for guest file opens before built-in VFS
	// mappings: return (content, true, nil) to supply a file, (nil, true, err)
	// to force an error, or (nil, false, nil) to fall through. Mirrors unidbg's
	// IOResolver.
	FileResolver func(path string) ([]byte, bool, error)
	// DisableAutoNeeded disables automatic resolution and loading of DT_NEEDED
	// shared libraries from the target .so's directory and the bundled Android.
	DisableAutoNeeded bool
	// Logcat, if non-nil, receives formatted messages emitted by the guest via
	// Android's liblog (__android_log_print / __android_log_vprint / __android_log_write).
	// prio follows Android's ANDROID_LOG_* constants (3=D, 4=I, 5=W, 6=E, 7=F).
	Logcat func(prio int, tag, msg string)
	// Strace, if non-nil, logs every serviced Linux syscall with decoded path/fd
	// arguments and symbolic errno names (independent of Verbose).
	Strace io.Writer
	// JNITrace, if non-nil, logs every JNIEnv upcall with Java signatures and
	// decoded string/array return previews (independent of Verbose).
	JNITrace io.Writer
	// Verbose logs each syscall / JNI call / unresolved import.
	Verbose bool
	// Auxv overrides values of the auxiliary vector (getauxval, /proc/self/auxv),
	// by AT_ number: AT_HWCAP, for one, to describe the CPU of a given device.
	Auxv map[uint64]uint64
	// Env is the guest's environment; nil gives it the usual Android variables.
	Env map[string]string
	// Uptime is how long the device had been up when the emulator boots, for the
	// monotonic clocks, sysinfo and /proc/uptime. 0 = a default (1000 s).
	Uptime time.Duration
	// FindClass, if set, tells FindClass whether a class exists. Without it a
	// class of the app exists if DexPath has it (or it was resolved through VM),
	// and every class does if no DEX was loaded: there is nothing to go by.
	FindClass func(name string) bool
	// StrictJNI makes a call fail with an *UnansweredError as soon as the guest
	// calls a Java method or reads a Java field that neither the JNI handler nor the
	// built-in library answers, instead of going on with null, 0 or false. See
	// JNIUnanswered for a list that does not stop.
	StrictJNI bool
	// Epoch, if non-zero, pins the guest clock (gettimeofday/clock_gettime) to this
	// fixed Unix time (seconds) instead of the host clock — for deterministic,
	// reproducible runs. It moves only when the calling guest thread sleeps or a
	// wait of its times out, by exactly that long.
	Epoch int64
	// RandSeed, if non-zero, pins getrandom to a ChaCha8 stream seeded with it
	// instead of host entropy. Leave zero for real randomness.
	RandSeed int64
	// Network, if not nil, lets the guest use the network of this machine: whatever its
	// code connects to, it really does, from here. &Network{} is the way to say so; its
	// fields limit it, or put something else in the place of the world. nil: there is no
	// network, as for an application without the permission INTERNET.
	Network *Network
	// Services are the system's that native code finds through /dev/binder, by name, as
	// "android.system.keystore2.IKeystoreService/default". The service manager itself is
	// always there. Java code does not come by here: see JNI.
	Services map[string]Service
	// DRM are the schemes of DRM that the device has, by their UUID, for native code
	// (AMediaDrm) and for Java (MediaDrm). nil: only ClearKey, which every Android has.
	DRM map[[16]byte]DRM
	// Exec, if not nil, is asked what comes of a program that the guest runs (execve, which
	// system and popen come down to): there are none here. It fills in what the program
	// writes and the number it ends with, and returns true; or false, for one that there
	// is not.
	Exec func(*Command) bool
	// MaxSyscalls bounds how many Linux syscalls one guest call may make before
	// it is stopped as a runaway. Zero means the default (200000); negative
	// means no limit. Waits, sleeps and yields are counted separately, against
	// the same limit.
	MaxSyscalls int
	// CallTimeout, if positive, is the longest a top-level guest call (CallFunc,
	// CallSymbol, CallNative*, an initializer, JNI_OnLoad) or a RunThreads may
	// run before emulation is stopped and the call fails with ErrCallTimeout.
	// Zero means no limit: a guest that loops forever then never returns.
	CallTimeout time.Duration
}

// Network is what the guest's sockets reach. See Config.Network.
type Network = kernel.Network

// Service answers one call of a service of the system: the code of the method and the parcel
// as it came, with the name of the interface at its beginning. status is 0 or one of
// Android's errors, as -74 for a method that there is not; then there is no reply.
type Service = kernel.Service

const defaultPid = 28859

// Memory layout (guest), kept clear of each other and of the mmap arena.
const (
	moduleBase = 0x12000000 // modules loaded from here, upward
	stubBase   = 0x60000000 // svc trampolines for unresolved imports
	stubSize   = 0x00100000
	stackBase  = 0xC0000000 // 8 MiB stack
	stackSize  = 0x00800000
	tlsBase    = 0xD0000000 // the main thread's block (tls.go)
	tlsSize    = 0x00010000
	mainThread = tlsBase    // its pthread_internal_t
	sentinel   = 0xFFFFFF00 // LR for top-level calls; emu stops when PC hits it
)

// Module is one loaded shared object.
type Module struct {
	abi    *abi
	Name   string
	Base   uint64
	Img    *loader.Image
	path   string
	file   []byte // of a library that LoadModuleBytes got, which has no path
	sysLib bool
	bionic bool // of the runtime's APEX, where the version has one
	global bool // opened with RTLD_GLOBAL
	relro  bool // what only the linker writes to is no longer writable
	deps   []*Module
	hosted bool      // one of Android's, by its name: the functions done in Go stand for its own
	scope  []*Module // where its imports are looked up, in order; not set for sysLib
	init   initState
	tls    uint64 // where its thread-local block is, above TPIDR_EL0
}

// initState records what of a module's initialization has run, and how it went.
type initState struct {
	done    bool  // DT_INIT + init_array were run (or are running)
	err     error // why they failed
	jniDone bool  // JNI_OnLoad was called
	jniErr  error
}

// Sym looks up an exported symbol within this specific module (ignoring global
// symbol precedence across other loaded libraries).
func (m *Module) Sym(name string) (uint64, bool) {
	if m == nil || m.Img == nil {
		return 0, false
	}
	off, ok := m.Img.Exports[name]
	if !ok {
		return 0, false
	}
	return m.Base + off, true
}

// Size returns the page-aligned memory span of the module.
func (m *Module) Size() uint64 {
	if m == nil || m.Img == nil {
		return 0
	}
	return (m.Img.LoadSpan + 0xfff) &^ 0xfff
}

// End returns m.Base + m.Size().
func (m *Module) End() uint64 { return m.Base + m.Size() }

// Path returns the host path from which the module was loaded, if any.
func (m *Module) Path() string {
	if m == nil {
		return ""
	}
	return m.path
}

// guestPath is where the library is in the guest, for an application.
func (m *Module) guestPath(app *dvm.App) string {
	if m.sysLib {
		name := m.Name
		if alias := sysLibAlias(name); strings.Contains(alias, "+") {
			name = alias
		}
		if m.bionic {
			return "/apex/com.android.runtime/" + m.abi.lib + "/bionic/" + name
		}
		return "/system/" + m.abi.lib + "/" + name
	}
	return app.InstallDir() + "/lib/" + m.abi.appLib + "/" + m.Name
}

// Emulator is one isolated guest process.
type Emulator struct {
	hwcap, hwcap2 uint64 // what the processor has, for the auxiliary vector
	cfg           Config
	abi           *abi
	android       *android
	thread        threadLayout // of android, for abi
	ifuncErr      error        // of the library being linked
	sharedGlobals uint64       // libc_shared_globals, for a libc that starts itself
	engine        string       // resolved CPU engine name ("interp" / "unicorn" / "dynarmic")
	be            emu.Backend
	mem           *memory.Space
	vm            *dvm.VM
	fs            *vfs.VFS
	kctx          *kernel.Context

	modules  []*Module
	main     *Module           // the Config.SOPath module, if any
	syms     map[string]uint64 // global export table
	nextBase uint64
	nextStub uint64
	stubs    map[uint64]string // svc addr -> import/JNI name
	stubHits map[string]int
	scCount  int // syscalls in current CallFunc (runaway guard)
	schedOps int // same, for the ones the scheduler services (waits, sleeps, yields)
	// callDepth counts CallFunc invocations in progress. It is above zero when a
	// host callback (a Replace hook, a JNI handler, dlopen running a library's
	// initializers) calls back into guest code while an outer call is suspended.
	callDepth int

	// Signals (signals.go).
	sigFrames map[uint64]*signalFrame // by frame address
	sigReturn uint64                  // stub a handler returns to
	fault     *faultInfo              // set by the engine's hooks for run
	// debugFault, if not nil, is told of a fault first. true: the guest is not to know.
	debugFault func(*faultInfo) bool
	fatal      int  // the signal of a fault that no handler took
	resume     bool // the engine was stopped only to deliver signals

	threadList  uint64            // libc's g_thread_list, 0 if unknown
	tlsDesc     uint64            // resolver of TLS descriptors, 0 until needed
	threadExit  uint64            // where a start routine returns to
	compatTried bool              // compatLib was loaded, or could not be
	auxv        map[uint64]uint64 // AT_ number -> value
	records     linkRecords       // what the linker keeps about the libraries
	unanswered  map[string]int    // JNIUnanswered
	strictErr   error             // StrictJNI: what stopped the call
	propInfos   map[string]uint64 // property name -> guest prop_info
	baseProps   map[string]string // from /dev/__properties__
	owner       *Owner
	mounted     []mount                 // see mounts
	places      map[string]kernel.Place // see whereIs
	placesOf    string
	opened      time.Time // when it was made, for its Owner

	ndk          ndkState
	assetManager uint64 // the AAssetManager*, 0 until asked for
	// linkGen identifies the current state of the module table and the symbol,
	// stub and host-function maps (everything linkSnapshot captures). It changes
	// on every mutation and is never reused — linkSeq only counts up — so
	// Restore can tell in O(1) whether that state moved since a snapshot.
	linkGen, linkSeq uint64
	// interrupt holds why the watchdog stopped the top-level call in progress
	// (context cancelled, CallTimeout elapsed); nil while nothing fired.
	interrupt atomic.Pointer[error]
	// hooks lists the inline hooks that are installed, so that a Pool can remove
	// the ones a lease left behind.
	hooks map[*installedHook]struct{}
	// patchable is set by the first Snapshot; from then on a host write to
	// read-only module memory sets codeTouched, which tells Restore that it has
	// to compare that memory too (engines without emu.MemSnapshotter only).
	patchable, codeTouched bool
	// leaseCtx bounds every call on a Pool worker to the context it was
	// acquired with. nil outside a lease.
	leaseCtx context.Context
	// stopNote says why the emulator itself stopped the running call (a trap
	// instruction, the syscall budget); it ends up in that call's error.
	stopNote string
	// topSP is the stack pointer top-level calls start from, read lazily and
	// reused while topSPValid (a call that returns leaves SP where it found
	// it). A call that fails is rewound to it. Anything that moves SP outside a
	// call clears topSPValid.
	topSP      uint64
	topSPValid bool

	jniEnv       uint64         // guest JNIEnv* (points to a stub function table)
	javaVM       uint64         // guest JavaVM*
	getEnvStub   uint64         // JavaVM->GetEnv svc stub (special-cased)
	jniDispatch  map[uint64]int // JNIEnv stub addr -> JNINativeInterface index
	classRefs    map[string]dvm.Ref
	classMeta    *dvm.Class             // java/lang/Class
	natives      map[string]uint64      // "class.name+sig" -> registered native fn ptr
	methods      map[dvm.Ref]*methodRef // jmethodID -> (class, method)
	fields       map[dvm.Ref]*fieldRef  // jfieldID -> (class, field)
	staticFields map[string]uint64
	classFilter  map[string]bool    // FindClass allow-set (nil = allow all)
	arrayPins    map[uint64]dvm.Ref // Get*ArrayElements ptr -> array ref (copy-back)
	jniScratch   map[uint64]bool    // GetString*Chars ptrs eligible for Free on Release*
	mainJNI      jniThread          // pending exception and local references of the main thread
	globalRefs   map[dvm.Ref]uint8  // global references -> refGlobal / refWeakGlobal

	hostByName map[string]hostFn // libc/libdl funcs we implement in Go
	hostStubs  map[string]uint64 // canonical stub address per hostByName
	hostImpl   map[uint64]hostFn // svc addr -> host impl
	replaced   map[uint64]hostFn // user Replace()d functions (svc addr -> Go impl)
	origBytes  map[uint64][]byte // original 8 bytes saved before Replace()
	props      map[string]string // dynamic SetProperty overrides
	atRandom   uint64            // guest ptr to 16 "random" bytes (AT_RANDOM)

	// dynamic linker (dlopen / dlsym / dlerror / dladdr) state
	dlErr      string
	dlErrBuf   uint64
	dlStrCache map[string]uint64

	// cooperative scheduler state (see scheduler.go)
	proc        *process           // the one in place (process.go)
	held        map[int]*savedCPU  // registers of the threads that wait for a tracer where they are
	mainAway    emu.CPUContext     // those of the main thread while nobody has called it
	leaks       *LeakTracker       // while they are traced
	paused      []*pausedThread    // those of the threads that others run on top of
	rewound     map[int]*callPoint // by tid, the call that a stop for a tracer interrupted
	traceMe     bool               // PTRACE_TRACEME of the first process
	debug       map[int]*debugRegs // hardware breakpoints, by tid
	traps       []emu.HookHandle   // and what stands for them
	firstProc   *process           // the one that is not of the guest's making
	processes   []*process         // those that the guest made
	fibers      []*fiber           // pthread_create'd threads
	nextFiberID int
	slice       sliceState    // the slice in progress (zero on the main thread)
	hostWaiters []*hostWaiter // threads waiting on a futex without being suspended
	restart     *callPoint    // the call that the signal about to be handled interrupted
	schedNow    time.Duration // virtual time that orders sleeps and timeouts
	waited      time.Duration // part of schedNow that was real time (Config.Network)
	ranFor      time.Duration // part of schedNow a pinned clock has not been told of
	stuckWaits  int           // consecutive waits no thread could have ended
}

// hostFn is a native function implemented on the Go side (args in X0.., ret X0).
type hostFn func(e *Emulator, b emu.Backend)

// Modules returns the loaded modules in load order.
func (e *Emulator) Modules() []*Module { return e.modules }

// MainModule returns the Config.SOPath module (nil if none was given).
func (e *Emulator) MainModule() *Module { return e.main }

// FindModule locates an already-loaded module by name, basename, SONAME, or
// Android sysroot filename alias (libc++.so <-> libcpp.so, libstdc++.so <-> libstdcpp.so).
func (e *Emulator) FindModule(name string) *Module {
	return findModule(e.modules, name)
}

func findModule(modules []*Module, name string) *Module {
	base := filepath.Base(name)
	alt := sysLibAlias(base)
	for _, m := range modules {
		if m.Name == name || m.Name == base || (alt != "" && m.Name == alt) {
			return m
		}
		if m.Img != nil && m.Img.Soname != "" && (m.Img.Soname == name || m.Img.Soname == base) {
			return m
		}
	}
	return nil
}

// ModuleAt returns the loaded module whose address span contains addr, or nil.
func (e *Emulator) ModuleAt(addr uint64) *Module {
	addr = e.abi.untag(addr)
	for _, m := range e.modules {
		if addr >= m.Base && addr < m.Base+m.Img.LoadSpan {
			return m
		}
	}
	return nil
}

// VM returns the fake Dalvik VM (class registry + handle table).
func (e *Emulator) VM() *dvm.VM { return e.vm }

// AddFile injects or replaces an in-memory file in the guest VFS at guestPath
// (e.g. "/data/local/tmp/config.json"). Pass nil data to remove an injected file.
func (e *Emulator) AddFile(guestPath string, data []byte) {
	e.fs.PutFile(guestPath, data)
}

// SetProperty sets or overrides an Android system property visible to the
// guest's __system_property_get calls (even if called after New).
func (e *Emulator) SetProperty(key, val string) {
	if e.props == nil {
		e.props = map[string]string{}
	}
	e.props[key] = val
}

// GetProperty resolves a system property using the same precedence as
// __system_property_get: SetProperty -> Config.Properties -> Config.PropertyProvider ->
// /dev/__properties__.
func (e *Emulator) GetProperty(key string) (string, bool) {
	if v, ok := e.props[key]; ok {
		return v, true
	}
	if v, ok := e.cfg.Properties[key]; ok {
		return v, true
	}
	if e.cfg.PropertyProvider != nil {
		if v, ok := e.cfg.PropertyProvider(key); ok {
			return v, true
		}
	}
	v, ok := e.baseProps[key]
	return v, ok
}

// StubHits returns a snapshot of how many times each unresolved import stub
// was invoked (useful for diagnosing missing symbols in reverse engineering).
func (e *Emulator) StubHits() map[string]int {
	out := make(map[string]int, len(e.stubHits))
	for k, v := range e.stubHits {
		out[k] = v
	}
	return out
}

// UnimplementedSyscalls returns a map of unimplemented syscall numbers -> hit counts.
func (e *Emulator) UnimplementedSyscalls() map[uint64]int {
	if e.kctx == nil {
		return nil
	}
	return e.kctx.UnimplementedHits()
}

// SetStrace attaches or detaches a live syscall trace writer.
func (e *Emulator) SetStrace(w io.Writer) {
	e.cfg.Strace = w
	if e.kctx != nil {
		e.kctx.Strace = w
	}
}

// SetJNITrace attaches or detaches a live JNI upcall trace writer.
func (e *Emulator) SetJNITrace(w io.Writer) {
	e.cfg.JNITrace = w
}

// SetLogcat attaches or detaches a callback for Android liblog output.
func (e *Emulator) SetLogcat(fn func(prio int, tag, msg string)) {
	e.cfg.Logcat = fn
}

// SetFoundClassFilter restricts which classes FindClass reports as found: a
// class not on the list resolves to NULL with a pending exception (like
// unidbg's vm.addFilterFoundClass). Pass nil/empty to allow all classes.
func (e *Emulator) SetFoundClassFilter(names []string) {
	if len(names) == 0 {
		e.classFilter = nil
		return
	}
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	e.classFilter = m
}

// LoadDex parses a classes.dex or an .apk/.zip archive (all classes*.dex entries)
// and registers its classes/interfaces/methods/fields into the VM.
func (e *Emulator) LoadDex(path string) (int, error) { return e.vm.LoadDexFile(path) }

// GuestExited reports whether the guest called exit/exit_group and its code.
func (e *Emulator) GuestExited() (bool, int) { return e.kctx.Exited, e.kctx.ExitCode }

// Engine reports which CPU engine this emulator is running on ("interp" /
// "unicorn" / "dynarmic").
func (e *Emulator) Engine() string { return e.engine }

// New boots an emulator: prepares the address space, maps bionic, and (if
// Config.SOPath is set) loads + initializes the main library and its dependencies.
func New(cfg Config) (_ *Emulator, err error) {
	kind, err := chooseABI(&cfg)
	if err != nil {
		return nil, err
	}
	if cfg.API == 0 && cfg.Device != nil {
		cfg.API = cfg.Device.NearestAPI()
	}
	version, err := chooseAndroid(cfg.API)
	if err != nil {
		return nil, err
	}
	if cfg.Device == nil {
		if cfg.Device, err = version.usualDevice(); err != nil {
			return nil, err
		}
	}
	if err = cfg.Device.runs(kind); err != nil {
		return nil, err
	}
	if cfg.AssetRoot == "" {
		cfg.AssetRoot = Locate("assets")
		if version.lacks(cfg.AssetRoot, kind) != "" {
			// Nothing usable on disk: fall back to the copy inside the binary.
			dir, err := embeddedAssetRoot(version)
			if err != nil {
				return nil, fmt.Errorf("no assets/ directory with android/%s found, and unpacking the embedded one failed: %w", version.dir, err)
			}
			cfg.AssetRoot = dir
		}
	}
	if p := version.lacks(cfg.AssetRoot, kind); p != "" {
		return nil, fmt.Errorf("no %s libraries of API level %d: there is no %s", kind.name, version.api, p)
	}
	engine, be, err := kind.newBackend(cfg.Engine)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = be.Close()
		}
	}()
	pid := cfg.Pid
	if pid == 0 {
		pid = cfg.newPid()
	}
	e := &Emulator{
		cfg:          cfg,
		android:      version,
		thread:       version.threads[kind.ptr],
		abi:          kind,
		engine:       engine,
		be:           be,
		mem:          memory.NewSpace(),
		vm:           dvm.NewVM(),
		fs:           vfs.New(version.roots(cfg.AssetRoot), pid, cfg.ProcessName),
		syms:         map[string]uint64{},
		nextBase:     moduleBase,
		nextStub:     stubBase,
		stubs:        map[uint64]string{},
		stubHits:     map[string]int{},
		hostByName:   map[string]hostFn{},
		hostStubs:    map[string]uint64{},
		hostImpl:     map[uint64]hostFn{},
		replaced:     map[uint64]hostFn{},
		origBytes:    map[uint64][]byte{},
		props:        map[string]string{},
		dlStrCache:   map[string]uint64{},
		jniDispatch:  map[uint64]int{},
		classRefs:    map[string]dvm.Ref{},
		natives:      map[string]uint64{},
		methods:      map[dvm.Ref]*methodRef{},
		fields:       map[dvm.Ref]*fieldRef{},
		arrayPins:    map[uint64]dvm.Ref{},
		jniScratch:   map[uint64]bool{},
		staticFields: map[string]uint64{},
		propInfos:    map[string]uint64{},
		sigFrames:    map[uint64]*signalFrame{},
		unanswered:   map[string]int{},
	}
	// These three are mapped on the engine directly, below; tell the mmap arena
	// (which starts at 0x40000000) so it grows around them instead of into them.
	e.mem.Reserve(stubBase, stubSize, "stubs")
	e.mem.Reserve(stackBase, stackSize, "stack")
	e.mem.Reserve(tlsBase, tlsSize, "tls")
	if kind.ptr == 4 {
		e.mem.SetLimit(kuserPage)
	}
	e.fs.SetMapsGen(e.formatMaps)
	if cfg.FileResolver != nil {
		e.fs.SetFallback(cfg.FileResolver)
	}
	e.classMeta = e.vm.ResolveClass("java/lang/Class")
	if cfg.JNI != nil {
		e.vm.SetJni(cfg.JNI)
	} else {
		e.vm.SetJni(dvm.AbstractJni{})
	}
	if cfg.DexPath != "" {
		nc, derr := e.vm.LoadDexFile(cfg.DexPath)
		if derr != nil {
			return nil, fmt.Errorf("load dex: %w", derr)
		}
		if cfg.Verbose {
			fmt.Printf("[dex] %s -> %d classes\n", cfg.DexPath, nc)
		}
	}
	if cfg.TargetSDK != 0 {
		e.vm.App().TargetSDK = int32(cfg.TargetSDK)
	}
	if pkg := &e.vm.App().PackageName; cfg.ProcessName == "" && *pkg != "" { // an app's process has its name
		e.fs.SetProcessName(*pkg)
	} else if *pkg == "" {
		*pkg, _, _ = strings.Cut(cfg.ProcessName, ":")
	}
	e.vm.SetHost(dvm.Host{
		Now:      func() time.Time { return e.kctx.Now() },
		Uptime:   func() time.Duration { return e.kctx.SinceBoot() },
		Random:   func(b []byte) { e.kctx.Random(b) },
		Property: e.GetProperty,
		Exists:   func(path string) bool { _, _, _, ok := e.kctx.FileStat(path); return ok },
		Memory:   hostMemory{e},
		Is32Bit:  e.abi.ptr == 4,
		API:      e.android.api,
		Pid:      func() int { return e.kctx.Process.Pid },

		Sensors:       e.appSensors,
		Battery:       e.battery,
		Headroom:      e.headroom,
		ThermalStatus: e.thermalStatus,
		RAM:           e.ram,
		Features:      func() map[string]int32 { return e.has().Features },
		Cameras:       func() []Camera { return e.has().Cameras },
		Codecs:        func() []Codec { return e.has().Codecs },
		Configuration: e.configuration,
		DRM:           cfg.DRM,
		Owner:         e.Owner,
		Stack:         e.javaStack,
		PhoneState:    cfg.PhoneState,
		Packages:      cfg.Packages,
		Granted:       cfg.Granted,
		Refresh:       func() int32 { return e.has().Refresh },
		Cores:         func() int { return e.kctx.Cores },
		UID:           func() int32 { return int32(e.kctx.User()) },
	})
	e.kctx = &kernel.Context{
		B:        be,
		VFS:      e.fs,
		Verbose:  cfg.Verbose,
		Strace:   cfg.Strace,
		Epoch:    cfg.Epoch,
		RandSeed: cfg.RandSeed,
		Uptime:   cfg.Uptime,
		Arm32:    kind.ptr == 4,
		Process:  kernel.Process{Pid: pid, Mem: e.mem, Comm: e.fs.Comm()},
	}
	e.vm.SetFiles(e.kctx)
	e.loadProperties() // the time zone, before any time of the day
	if cfg.Uptime == 0 {
		e.kctx.Uptime = defaultUptime
		if cfg.Unit != "" {
			m := e.moment()
			m.at = m.at.In(e.timeZone())
			e.kctx.Uptime = m.at.Sub(m.upSince())
		}
	}
	e.kctx.Elapsed() // starts the clock
	bootID := e.bootID()
	e.fs.SetGen("/proc/sys/kernel/random/boot_id", func() []byte { return []byte(bootID + "\n") })
	if e.owner = e.newOwner(); e.owner != nil {
		if e.android.api < 26 { // any application reads it there
			e.baseProps["ro.serialno"], e.baseProps["ro.boot.serialno"] = e.owner.Serial, e.owner.Serial
		}
		e.installSelf()
		e.kctx.Link = &kernel.Link{Name: e.owner.Interface, Address: e.owner.Address, Mobile: !e.owner.Wifi}
	}
	e.kctx.Net, e.kctx.Exec, e.kctx.Enter = cfg.Network, cfg.Exec, e.enterOf
	e.kctx.Services, e.kctx.AndroidAPI = cfg.Services, e.android.api
	e.fs.Others, e.fs.Tracer, e.fs.State = e.kctx.Processes, e.kctx.TracerOf, e.threadState
	e.kctx.Skipped = func() time.Duration { return e.schedNow - e.waited }
	e.kctx.HasThread = func(tid int) bool {
		return slices.ContainsFunc(e.fibers, func(f *fiber) bool { return f.tid == tid && f.state != fsDone && f.proc == e.current() })
	}

	e.kctx.Threads = func() (tids []int) {
		for _, f := range e.fibers {
			if f.state != fsDone && f.proc == e.current() && f.tid != e.kctx.ThreadID() {
				tids = append(tids, f.tid)
			}
		}
		return tids
	}

	e.fs.Tasks = func() []vfs.Task {
		tasks := []vfs.Task{{Tid: e.kctx.Pid, Name: e.kctx.NameOf(e.kctx.Pid)}}
		for _, f := range e.fibers {
			if f.state != fsDone && f.proc == e.current() && f.tid != e.kctx.Pid {
				tasks = append(tasks, vfs.Task{Tid: f.tid, Name: e.kctx.NameOf(f.tid)})
			}
		}
		return tasks
	}
	e.fs.StackStart = stackBase + stackSize - 0x1000

	e.fs.Extra = e.loadedFile
	if err = e.setupView(); err != nil {
		return nil, err
	}
	if e.owner != nil {
		e.makePlaces()
	}
	e.setupProcFiles()
	if err := e.setupProfile(); err != nil {
		return nil, err
	}
	e.kctx.SetDumpable(e.vm.App().Debuggable)

	// Reserve fixed regions before registerHostFns (which allocates AT_RANDOM / stubs).
	if err := be.MemMap(stubBase, stubSize, emu.ProtAll); err != nil {
		return nil, fmt.Errorf("map stubs: %w", err)
	}
	if err := be.MemMap(stackBase, stackSize, emu.ProtRead|emu.ProtWrite); err != nil {
		return nil, fmt.Errorf("map stack: %w", err)
	}
	if err := be.MemMap(tlsBase, tlsSize, emu.ProtRead|emu.ProtWrite); err != nil {
		return nil, fmt.Errorf("map tls: %w", err)
	}
	if kind.ptr == 4 {
		if err := e.mapKuserPage(); err != nil {
			return nil, fmt.Errorf("map kernel helpers: %w", err)
		}
	}
	registerHostFns(e)
	// SP near top of stack (16-aligned).
	_ = be.RegWrite(emu.RegSP, stackBase+stackSize-0x200)

	e.initThread(mainThread, pid)
	_ = be.RegWrite(emu.RegTPIDR_EL0, mainThread+e.thread.slots)

	// Route SVC: distinguish import-stub calls (by PC) from real syscalls.
	if _, err := be.HookInterrupt(e.onInterrupt); err != nil {
		return nil, err
	}
	// Diagnose unmapped/protected accesses during bring-up.
	if _, err := be.HookMemInvalid(func(b emu.Backend, typ int, addr uint64, size int, val int64) bool {
		pc, _ := b.RegRead(emu.RegPC)
		e.memFault(typ, addr, pc)
		if e.cfg.Verbose {
			fmt.Printf("[mem] INVALID access type=%d addr=0x%x size=%d value=0x%x pc=0x%x (%s)\n",
				typ, addr, size, uint64(val), pc, e.NearestSym(pc))
		}
		return false
	}); err != nil {
		return nil, err
	}

	if err := e.boot(); err != nil {
		return nil, err
	}
	return e, nil
}

// compatLib has what later versions of Android added to libc (assets/compat). It
// is loaded for the first library that imports something from it. One that only
// looks with dlsym, or through a weak reference, is told what the version would say
// (android.adds).
const compatLib = "libcompat.so"

// boot maps core bionic libraries, binds canonical host overrides into the
// global symbol table, and (if configured) loads + initializes Config.SOPath.
func (e *Emulator) boot() error {
	for _, l := range []string{"libc.so", "libm.so", "libdl.so"} {
		m, err := e.loadModuleInternal(e.sysLib(l), l, true)
		if err != nil {
			return fmt.Errorf("load %s: %w", l, err)
		}
		// Core bionic libraries require kernel/linker preinit structures we
		// replace on the host side, so mark their init_array as already handled.
		// Those of later versions are given the structures: see startLibc.
		m.init.done = !e.android.startsItself()
	}
	// Ensure every host-implemented symbol points to its canonical stub in e.syms
	// so e.Sym("dlopen"), dlsym(RTLD_DEFAULT, "dlopen"), and e.ReplaceSymbol("dlopen", ...)
	// all target the exact same interceptable stub address as PLT/GOT relocations.
	for _, name := range slices.Sorted(maps.Keys(e.hostByName)) { // each at the same address every time
		e.ensureHostStub(name, e.hostByName[name])
	}
	e.sigReturn = e.makeStub("rt_sigreturn")
	e.threadExit = e.afterStartRoutine(e.modules[0])

	progname, environ := e.setupDevice()
	e.programImage()
	e.registerMainThread(e.modules[0])
	if e.android.startsItself() {
		if err := e.finishLibc(e.modules[0]); err != nil {
			return err
		}
		if err := e.startLibc(progname, environ); err != nil {
			return err
		}
	}
	e.connectNetd(e.modules[0])
	e.blockRuntimeSignals()
	if e.cfg.SOPath == "" {
		return nil
	}
	m, err := e.LoadLibrary(e.cfg.SOPath)
	if err != nil {
		return err
	}
	e.main = m
	return nil
}

// sysLib is where a system library of this kind is, on the host.
func (e *Emulator) sysLib(name string) string {
	return e.android.library(e.cfg.AssetRoot, e.abi, name)
}

// linkTouched records a change to the state linkSnapshot captures.
func (e *Emulator) linkTouched() {
	e.linkSeq++
	e.linkGen = e.linkSeq
}

func (e *Emulator) ensureHostStub(name string, fn hostFn) uint64 {
	e.linkTouched()
	if a, ok := e.hostStubs[name]; ok {
		e.hostImpl[a] = fn
		e.syms[name] = a
		return a
	}
	a := e.makeStub("host:" + name)
	e.hostStubs[name] = a
	e.hostImpl[a] = fn
	e.syms[name] = a
	return a
}

// LoadLibrary maps + links a shared object (and any resolvable DT_NEEDED
// dependencies), runs its initializers (DT_INIT + init_array in dependency
// order) and, if THIS module exports JNI_OnLoad, invokes JNI_OnLoad(JavaVM*, 0).
// If e.main is not yet set, the first user library loaded via LoadLibrary
// becomes MainModule().
//
// Like System.loadLibrary, loading a library again does not run anything a
// second time; it returns the module, or the error its initialization ended in.
func (e *Emulator) LoadLibrary(path string) (*Module, error) {
	m, err := e.LoadModule(path, filepath.Base(path))
	if err != nil {
		return nil, err
	}
	if e.main == nil && !m.sysLib {
		e.linkTouched()
		e.main = m
	}
	if err := e.RunInit(m); err != nil {
		return nil, err
	}
	if jni, ok := m.Sym("JNI_OnLoad"); ok && !m.init.jniDone {
		e.linkTouched()
		m.init.jniDone = true
		if v, err := e.CallFunc(jni, e.JavaVM(), 0); err != nil {
			m.init.jniErr = fmt.Errorf("JNI_OnLoad (%s): %w", m.Name, err)
		} else if exited, code := e.GuestExited(); exited {
			m.init.jniErr = fmt.Errorf("guest exit_group(%d) during JNI_OnLoad (%s)", code, m.Name)
		} else if err := checkJNIVersion(v); err != nil {
			m.init.jniErr = fmt.Errorf("JNI_OnLoad (%s): %w", m.Name, err)
		}
	}
	if m.init.jniErr != nil {
		return nil, m.init.jniErr
	}
	return m, nil
}

// LoadModule maps + links a shared object from disk and records its exports
// (without running DT_INIT/init_array or JNI_OnLoad).
func (e *Emulator) LoadModule(path, name string) (*Module, error) {
	return e.loadModuleInternal(path, name, false)
}

// sysLibAlias translates Android SONAMEs whose characters cannot be stored
// cleanly on all filesystems / git checkouts onto our bundled filenames.
func sysLibAlias(name string) string {
	switch name {
	case "libc++.so":
		return "libcpp.so"
	case "libcpp.so":
		return "libc++.so"
	case "libstdc++.so":
		return "libstdcpp.so"
	case "libstdcpp.so":
		return "libstdc++.so"
	}
	return ""
}

func (e *Emulator) locateNeeded(needed, parentPath string) (hostPath string, sysLib bool) {
	base := filepath.Base(needed)
	if entry, inAPK := strings.CutPrefix(parentPath, apkPath); inAPK {
		cand := filepath.ToSlash(filepath.Join(filepath.Dir(entry), base))
		if _, err := e.vm.ReadAPK(cand); err == nil {
			return apkPath + cand, false
		}
	} else if parentPath != "" {
		cand := filepath.Join(filepath.Dir(parentPath), base)
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand, false
		}
	}
	for _, fname := range []string{base, sysLibAlias(base)} {
		if fname == "" {
			continue
		}
		if cand := e.sysLib(fname); isFile(cand) {
			return cand, true
		}
	}
	if ownNDK[base] && (e.gpu() != nil || !graphicsLibs[base]) && (base != cameraLib || e.has().Cameras != nil) {
		return e.ownLibrary(base), true
	}
	return "", false
}

// makeStub emits `svc #0 ; ret` at a fresh stub address (traps to onInterrupt,
// which returns to the caller). Used for unresolved imports and JNI table slots.
func (e *Emulator) makeStub(name string) uint64 {
	e.linkTouched()
	a := e.nextStub
	e.nextStub += 8
	_ = e.be.MemWrite(a, e.abi.stub[:])
	e.stubs[a] = name
	return a
}

// SetupJNI builds a JavaVM + JNIEnv in guest memory: both are pointers to
// function tables filled with svc stubs, so any vm->/env-> call traps to Go.
func (e *Emulator) SetupJNI() uint64 {
	ptr := e.abi.ptr
	const envSlots = 256 // > 232 JNINativeInterface entries
	envTable := e.Alloc(envSlots*ptr, emu.ProtRead|emu.ProtWrite)
	for i := 0; i < envSlots; i++ {
		stub := e.makeStub(fmt.Sprintf("JNIEnv[%d]", i))
		e.jniDispatch[stub] = i
		e.putPtr(envTable+uint64(i)*ptr, stub)
	}
	envPtr := e.Alloc(8, emu.ProtRead|emu.ProtWrite)
	e.putPtr(envPtr, envTable)
	e.jniEnv = envPtr

	const vmSlots = 16 // JNIInvokeInterface
	vmTable := e.Alloc(vmSlots*ptr, emu.ProtRead|emu.ProtWrite)
	for i := 0; i < vmSlots; i++ {
		e.putPtr(vmTable+uint64(i)*ptr, e.makeStub(fmt.Sprintf("JavaVM[%d]", i)))
	}
	e.getEnvStub = e.makeStub("JavaVM!GetEnv")
	e.putPtr(vmTable+4*ptr, e.getEnvStub) // AttachCurrentThread
	e.putPtr(vmTable+6*ptr, e.getEnvStub) // GetEnv
	e.putPtr(vmTable+7*ptr, e.getEnvStub) // AttachCurrentThreadAsDaemon
	vmPtr := e.Alloc(8, emu.ProtRead|emu.ProtWrite)
	e.putPtr(vmPtr, vmTable)
	e.javaVM = vmPtr
	return vmPtr
}

// JavaVM returns the guest JavaVM*, building the JNI tables on first use.
func (e *Emulator) JavaVM() uint64 {
	if e.javaVM == 0 {
		e.SetupJNI()
	}
	return e.javaVM
}

// JNIEnv returns the guest JNIEnv* (a pointer to the function table), building
// the JNI tables on first use.
func (e *Emulator) JNIEnv() uint64 {
	if e.jniEnv == 0 {
		e.SetupJNI()
	}
	return e.jniEnv
}

// Sym returns the address of a symbol, wherever it is. If several libraries have
// it, Android's come first, then the others as they were loaded, each before its
// dependencies. Module.Sym asks one library.
func (e *Emulator) Sym(name string) (uint64, bool) { a, ok := e.syms[name]; return a, ok }

// insnAt reads the 4-byte instruction at addr.
func (e *Emulator) insnAt(addr uint64) (uint32, bool) {
	raw, err := e.be.MemRead(addr, 4)
	if err != nil || len(raw) < 4 {
		return 0, false
	}
	return binary.LittleEndian.Uint32(raw), true
}

// defaultMaxSyscalls is the per-call syscall budget when Config.MaxSyscalls is 0.
const defaultMaxSyscalls = 200000

func (e *Emulator) syscallLimit() int {
	switch n := e.cfg.MaxSyscalls; {
	case n == 0:
		return defaultMaxSyscalls
	case n < 0:
		return 0
	default:
		return n
	}
}

// logf reports why the emulator is about to stop a call. The reason also goes
// into the error the call returns, so it is only printed in verbose mode — a
// library has no business writing to its host's stdout unasked.
func (e *Emulator) logf(format string, args ...any) {
	if e.cfg.Verbose {
		fmt.Fprintf(os.Stderr, format+"\n", args...)
	}
}

// onInterrupt handles SVC: a stub call (replaced fn, JNI slot, host fn, or
// unresolved import) or a real Linux syscall.
func (e *Emulator) onInterrupt(b emu.Backend, intno uint32) {
	pc, _ := b.RegRead(emu.RegPC)
	if intno != emu.IntrSVC {
		at := e.abi.plain(pc)
		insn, _ := e.insnAt(at)
		e.stopNote = fmt.Sprintf("non-syscall exception %d (insn %#08x)", intno, insn)
		if insn&0xffe0001f == 0xd4200000 || e.abi.ptr == 4 { // BRK; BKPT, the only one there
			e.fault = &faultInfo{signo: kernel.SIGTRAP, code: trapBrkpt, addr: at, pc: pc}
		}
		e.logf("[cpu] non-syscall exception at pc=0x%x (insn=%#08x intno=%d) %s — stopping",
			pc, insn, intno, e.NearestSym(pc))
		_ = b.Stop()
		return
	}
	svc := e.svcAt(b)
	if svc == e.getEnvStub { // JavaVM->GetEnv / AttachCurrentThread*
		envpp, _ := b.RegRead(emu.RegX1)
		e.putPtr(envpp, e.jniEnv)
		_ = b.RegWrite(emu.RegX0, 0) // JNI_OK
		return
	}
	if fn, ok := e.replaced[svc]; ok { // user Replace()d function (checked before hostImpl!)
		fn(e, b)
		return
	}
	if idx, ok := e.jniDispatch[svc]; ok { // JNIEnv->function(...)
		e.handleJNI(idx, b)
		return
	}
	if fn, ok := e.hostImpl[svc]; ok { // Go-implemented libc/libdl function
		fn(e, b)
		return
	}
	if svc == e.sigReturn {
		e.signalReturn(b)
		return
	}
	if name, ok := e.stubs[svc]; ok {
		e.stubHits[name]++
		if e.cfg.Verbose {
			fmt.Printf("[stub] %s() -> 0\n", name)
		}
		_ = b.RegWrite(emu.RegX0, 0)
		return
	}
	t := e.kctx.Traced()
	num, args := e.called(t)
	e.abi.untagArgs(num, &args)
	if t != nil {
		if e.callEntry(b, t, num, args[0]) {
			return
		}
		defer e.callExit(b, t)
	}
	if e.kctx.Filtering() && e.filtered(b, t) {
		return
	}
	sched := isSchedSyscall(num)
	if !e.canSuspend() { // (a thread that can be suspended is preempted instead, below)
		count := &e.scCount
		if sched {
			// Counted too: a loop that only waits or yields for something that
			// never happens is as much a runaway as any other.
			count = &e.schedOps
		}
		*count++
		if limit := e.syscallLimit(); limit > 0 && *count > limit {
			e.stopNote = fmt.Sprintf("more than %d syscalls in one call (Config.MaxSyscalls)", limit)
			e.logf("[guard] runaway syscalls — stopping emulation")
			_ = b.Stop()
			return
		}
	}
	if num == kernel.SYS_rt_sigreturn {
		e.signalReturn(b)
		return
	}
	if !sched || !e.handleSchedSyscall(b, num, args) {
		e.kctx.Dispatch(num, args)
	}
	if e.leaks != nil {
		e.leaks.called(num, args)
	}
	if e.slice.yield == yieldNone && !e.kctx.Exited {
		e.signalsDue(b)
	}
	if e.canSuspend() && e.slice.yield == yieldNone {
		if e.slice.ops++; e.slice.ops > fiberSliceCap {
			e.suspend(b, yieldPreempt)
		}
	}
}

// ErrCallTimeout is returned (wrapped) by a guest call that ran longer than
// Config.CallTimeout.
var ErrCallTimeout = errors.New("guest call timed out")

// CallFunc invokes guest code at addr with any number of integer/pointer args
// (X0..X7, spilling args[8:] onto a 16-byte-aligned AAPCS64 stack frame),
// returning X0. LR is set to a sentinel so emulation stops cleanly on return.
//
// In 32-bit code (R0..R3, then the stack) every argument is one word. A 64-bit one
// is two, the low half first, starting at an even position; and of a 64-bit result
// only the low half is returned.
//
// The call is bounded by Config.CallTimeout and, on a Pool worker, by the
// context the worker was acquired with. Use CallFuncContext to pass a context
// directly.
func (e *Emulator) CallFunc(addr uint64, args ...uint64) (uint64, error) {
	return e.callFunc(e.leaseCtx, addr, e.abi.intArgs(args))
}

// CallFuncContext is CallFunc with a context: when ctx is cancelled or its
// deadline passes while the guest is still running, emulation is stopped and
// the call returns an error wrapping ctx.Err(). Guest state is then wherever
// execution happened to be; Restore a snapshot (or discard the emulator) before
// relying on it again.
func (e *Emulator) CallFuncContext(ctx context.Context, addr uint64, args ...uint64) (uint64, error) {
	return e.callFunc(ctx, addr, e.abi.intArgs(args))
}

// interrupted reports why the watchdog stopped the call in progress, or nil.
func (e *Emulator) interrupted() error {
	if p := e.interrupt.Load(); p != nil {
		return *p
	}
	return nil
}

// armWatchdog starts the goroutine that stops the engine when ctx ends or
// Config.CallTimeout elapses. It returns nil when there is nothing to watch;
// otherwise the returned function must be called once the run is over — it
// waits for the goroutine, so a late Stop cannot leak into the next call, and
// reports the cause if the watchdog fired.
func (e *Emulator) armWatchdog(ctx context.Context) (disarm func() error, err error) {
	var done <-chan struct{}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		done = ctx.Done()
	}
	timeout := e.cfg.CallTimeout
	if done == nil && timeout <= 0 {
		return nil, nil
	}
	e.interrupt.Store(nil)
	var timer *time.Timer
	var expired <-chan time.Time
	if timeout > 0 {
		timer = time.NewTimer(timeout)
		expired = timer.C
	}
	be := e.be
	quit, exited := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(exited)
		var cause error
		select {
		case <-quit:
			return
		case <-done:
			cause = ctx.Err()
		case <-expired:
			cause = fmt.Errorf("%w after %s", ErrCallTimeout, timeout)
		}
		e.interrupt.Store(&cause)
		// Starting a run clears any earlier stop request, so one that arrives
		// just before the run (or a nested one) begins is lost. Keep asking until
		// the call is over.
		for {
			_ = be.Stop()
			select {
			case <-quit:
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
	}()
	return func() error {
		close(quit)
		<-exited
		if timer != nil {
			timer.Stop()
		}
		cause := e.interrupted()
		e.interrupt.Store(nil)
		return cause
	}, nil
}

// guestArgs are the arguments of a guest call by where they go. (AAPCS64: X0..X7
// and D0..D7; in 32 bits, R0..R3 and no others.)
type guestArgs struct {
	x     []uint64 // X0..X7
	d     []uint64 // D0..D7, as raw bits
	stack []uint64 // whatever did not fit, in order, a slot each
	fpRet bool     // the result is in D0 instead of X0

	wideRet bool // in 32 bits: the result is in R0 and R1
}

func (e *Emulator) callFunc(ctx context.Context, addr uint64, args guestArgs) (ret uint64, err error) {
	if e.closed() {
		return 0, errClosed
	}
	if e.callDepth > 0 {
		// Re-entrant call: we are inside a host callback and the outer guest
		// call is suspended mid-flight. Running the callee moves PC to the
		// sentinel and overwrites LR (and every caller-saved register), so
		// without this the outer call would "return" the moment the callback
		// finished, silently skipping the rest of the guest function.
		if cause := e.interrupted(); cause != nil {
			return 0, fmt.Errorf("call @0x%x: %w", addr, cause)
		}
		saved, err := e.be.SaveContext()
		if err != nil {
			return 0, fmt.Errorf("nested call @0x%x: save context: %w", addr, err)
		}
		savedSC, savedSched := e.scCount, e.schedOps
		defer func() {
			_ = e.be.RestoreContext(saved)
			_ = saved.Free()
			e.scCount, e.schedOps = savedSC, savedSched
			// Starting the nested run cleared any stop request aimed at the outer
			// one; if the watchdog fired meanwhile, ask again.
			if e.interrupted() != nil {
				_ = e.be.Stop()
			}
		}()
	} else {
		// A call that does not return (fault, stop, timeout) leaves SP deep in
		// the callee's frames. Put it back, or every failed call would eat a
		// little more of the stack until the next one overflowed it.
		if !e.topSPValid {
			if sp, rerr := e.be.RegRead(emu.RegSP); rerr == nil {
				e.topSP, e.topSPValid = sp, true
			}
		}
		defer func() {
			if err != nil && e.topSPValid {
				_ = e.be.RegWrite(emu.RegSP, e.topSP)
			}
		}()
		// (Not named err: the deferred functions here must see the result.)
		disarm, armErr := e.armWatchdog(ctx)
		if armErr != nil {
			return 0, fmt.Errorf("call @0x%x: %w", addr, armErr)
		}
		if disarm != nil {
			defer func() {
				// A call that still returned normally beat the watchdog; keep
				// its result.
				if cause := disarm(); cause != nil && err != nil {
					ret, err = 0, fmt.Errorf("call @0x%x: %w", addr, cause)
				}
			}()
		}
	}
	e.callDepth++
	defer func() { e.callDepth-- }()
	if len(args.stack) > 0 {
		origSP, err := e.be.RegRead(emu.RegSP)
		if err != nil {
			return 0, err
		}
		space := (uint64(len(args.stack))*e.abi.slot + 15) &^ 15 // SP stays aligned
		sp := origSP - space
		var words []byte
		for _, v := range args.stack {
			words = e.abi.appendPointer(words, v)
		}
		if err := e.be.MemWrite(sp, words); err != nil {
			return 0, err
		}
		if err := e.be.RegWrite(emu.RegSP, sp); err != nil {
			return 0, err
		}
		defer func() { _ = e.be.RegWrite(emu.RegSP, origSP) }()
	}

	for i, v := range args.d {
		if err := e.be.RegWrite(emu.RegD0+emu.Reg(i), v); err != nil {
			return 0, err
		}
	}
	e.scCount, e.schedOps, e.stuckWaits = 0, 0, 0
	e.stopNote, e.strictErr = "", nil
	x0, pc, err := e.runGuest(addr, args.x)
	if err != nil {
		return 0, fmt.Errorf("emu_start @0x%x: %w", addr, err)
	}
	if pc != sentinel {
		if e.kctx.Exited {
			return 0, fmt.Errorf("call @0x%x: guest exited (code %d) before returning", addr, e.kctx.ExitCode)
		}
		if e.strictErr != nil {
			return 0, fmt.Errorf("call @0x%x: %w", addr, e.strictErr)
		}
		if e.stopNote != "" {
			return 0, fmt.Errorf("call @0x%x: stopped at 0x%x (%s): %s", addr, pc, e.NearestSym(pc), e.stopNote)
		}
		return 0, fmt.Errorf("call @0x%x: stopped at 0x%x, not the return sentinel", addr, pc)
	}
	if args.fpRet {
		return e.be.RegRead(emu.RegD0)
	}
	if args.wideRet {
		high, err := e.be.RegRead(emu.RegX1)
		return x0 | high<<32, err
	}
	return x0, nil
}

// runGuest runs guest code at addr with regArgs in X0.. and LR on the sentinel,
// and reports X0 and the PC execution stopped at.
func (e *Emulator) runGuest(addr uint64, regArgs []uint64) (x0, pc uint64, err error) {
	fc, fast := e.be.(emu.FastCaller)
	fast = fast && !e.kctx.SignalReady() // a handler would run first, and needs the registers set
	if !fast {
		for i, a := range regArgs {
			if err := e.be.RegWrite(emu.RegX0+emu.Reg(i), a); err != nil {
				return 0, 0, err
			}
		}
		if err := e.be.RegWrite(emu.RegLR, sentinel); err != nil {
			return 0, 0, err
		}
	}
	_, err = e.run(addr, func(at uint64) (bool, error) {
		if fast { // only the first leg; after a signal the registers are the guest's
			fast = false
			_, _, err := fc.FastCall(at, sentinel, regArgs)
			return false, err
		}
		return false, e.be.Start(at, sentinel)
	})
	if err != nil {
		return 0, 0, err
	}
	if pc, err = e.be.RegRead(emu.RegPC); err != nil {
		return 0, 0, err
	}
	x0, err = e.be.RegRead(emu.RegX0)
	return x0, pc, err
}

// CallSymbol calls an exported function by name (supports >8 integer args).
func (e *Emulator) CallSymbol(name string, args ...uint64) (uint64, error) {
	addr, ok := e.Sym(name)
	if !ok {
		return 0, fmt.Errorf("symbol %q not found", name)
	}
	return e.CallFunc(addr, args...)
}

// CallOffset calls a function at module base + offset — for non-exported entry
// points located by reverse engineering (unidbg's module.callFunction(offset)).
// A nil module means the main module (Config.SOPath or first LoadLibrary). In 32
// bits the offset of a Thumb function without a symbol needs bit 0 set; see CodeAddr.
func (e *Emulator) CallOffset(m *Module, offset uint64, args ...uint64) (uint64, error) {
	if m == nil {
		m = e.main
	}
	if m == nil {
		return 0, fmt.Errorf("CallOffset: no module (set Config.SOPath or pass a module)")
	}
	return e.CallFunc(e.CodeAddr(m.Base+offset), args...)
}

// NearestSym maps a guest address to "module!symbol+0xNN" in O(log N) time
// using both .dynsym and .symtab symbols.
func (e *Emulator) NearestSym(addr uint64) string {
	m := e.ModuleAt(addr)
	if m == nil {
		return fmt.Sprintf("0x%x", addr)
	}
	rel := addr - m.Base
	s, ok := m.Img.SymAt(rel)
	if !ok || s.Name == "" {
		return fmt.Sprintf("%s+0x%x", m.Name, rel)
	}
	if s.Thumb { // a pointer to it has bit 0 set
		rel &^= 1
	}
	return fmt.Sprintf("%s!%s+0x%x", m.Name, s.Name, rel-s.Offset)
}

// RunInit runs a module's DT_NEEDED dependencies' initializers first, then its
// own DT_INIT and init_array (in order), matching the Android dynamic linker.
// Idempotent: each module's initializers run at most once, and if they failed,
// every further call returns that error.
func (e *Emulator) RunInit(m *Module) error {
	if m == nil {
		return nil
	}
	if !m.init.done {
		e.linkTouched()
		m.init.done = true
		m.init.err = e.runInit(m)
	}
	return m.init.err
}

func (e *Emulator) runInit(m *Module) error {
	for _, dep := range m.deps {
		if err := e.RunInit(dep); err != nil {
			return err
		}
	}
	if m.Img.Init != 0 {
		if _, err := e.CallFunc(m.Base + m.Img.Init); err != nil {
			return fmt.Errorf("%s DT_INIT: %w", m.Name, err)
		}
	}
	ptrs, err := e.InitArrayPtrs(m)
	if err != nil {
		return err
	}
	for i, addr := range ptrs {
		if addr == 0 || addr == e.abi.allOnes() {
			continue
		}
		if _, err := e.CallFunc(addr); err != nil {
			return fmt.Errorf("%s init_array[%d] @0x%x: %w", m.Name, i, addr, err)
		}
	}
	return nil
}

// InitArrayPtrs reads the module's init_array function pointers from guest
// memory AFTER relocation.
func (e *Emulator) InitArrayPtrs(m *Module) ([]uint64, error) {
	var ptrs []uint64
	for i := 0; i < m.Img.InitArrayLen; i++ {
		p, err := e.ReadPointer(m.Base + m.Img.InitArrayAddr + uint64(i)*e.abi.ptr)
		if err != nil {
			return nil, err
		}
		ptrs = append(ptrs, p)
	}
	return ptrs, nil
}

// formatMaps renders a realistic Linux /proc/self/maps reflecting every
// currently mapped module segment, heap, mmap allocation, stack, and TLS block.
func (e *Emulator) formatMaps() string {
	var b strings.Builder
	for _, m := range e.mapEntries() {
		b.WriteString(m.String())
	}
	return b.String()
}

// mapEntry is a line of /proc/self/maps.
type mapEntry struct {
	lo, hi uint64
	perms  string
	off    uint64
	label  string
	dev    uint64 // of its file, as stat has them
	ino    uint64
}

func (m mapEntry) String() string {
	device, inode := "00:00", uint64(0)
	if strings.HasPrefix(m.label, "/") {
		device, inode = fmt.Sprintf("%02x:%02x", m.dev>>8&0xfff, m.dev&0xff|m.dev>>12&^0xff), m.ino
	}
	line := fmt.Sprintf("%08x-%08x %s %08x %s %d ", m.lo, m.hi, m.perms, m.off, device, inode)
	return fmt.Sprintf("%-72s %s\n", line, m.label)
}

func (e *Emulator) mapEntries() []mapEntry {
	var entries []mapEntry
	for _, m := range e.modules {
		gp := m.guestPath(e.vm.App())
		for _, s := range m.Img.Segments {
			lo := m.Base + (s.Vaddr &^ 0xfff)
			hi := m.Base + ((s.Vaddr + s.MemSz + 0xfff) &^ 0xfff)
			off := s.Off &^ 0xfff
			// The part that only the linker writes to.
			if end := m.Base + (m.Img.RelroEnd &^ 0xfff); m.relro && end > lo && end <= hi && s.Vaddr <= m.Img.RelroEnd && s.Flags&elf.PF_W != 0 {
				entries = append(entries, mapEntry{lo, end, "r--p", off, gp, 0, 0})
				if lo, off = end, off+end-lo; lo == hi {
					continue
				}
			}
			entries = append(entries, mapEntry{
				lo:    lo,
				hi:    hi,
				perms: elfPermStr(s.Flags),
				off:   off,
				label: gp,
			})
		}
	}
	if e.kctx != nil {
		if top := e.kctx.BrkTop(); top > kernel.BrkBase {
			entries = append(entries, mapEntry{kernel.BrkBase, top, "rw-p", 0, "[heap]", 0, 0})
		}
	}
	entries = append(entries, mapEntry{stubBase, stubBase + stubSize, "rwxp", 0, "[anon:stubs]", 0, 0})
	for _, r := range e.mem.Regions() {
		label := "[anon:" + r.Desc + "]"
		if r.Desc == "" {
			label = "[anon]"
		}
		perms := protPermStr(r.Prot)
		if r.File.Shared {
			perms = perms[:3] + "s"
			label = "/dev/zero (deleted)" // what is shared and of no file
		}
		if r.File.Path != "" {
			label = r.File.Path
		}
		entries = append(entries, mapEntry{r.Addr, r.Addr + r.Size, perms, r.File.Offset, label, 0, 0})
	}
	entries = append(entries,
		mapEntry{stackBase, stackBase + stackSize, "rw-p", 0, "[stack]", 0, 0},
		mapEntry{tlsBase, tlsBase + tlsSize, "rw-p", 0, "[anon:tls]", 0, 0},
	)
	for i := range entries {
		if x := &entries[i]; strings.HasSuffix(x.label, " (deleted)") {
			x.dev, x.ino = 1, mixed(x.label)&0xffffffff
		} else if strings.HasPrefix(x.label, "/") && e.kctx != nil {
			x.dev, x.ino = e.kctx.Inode(x.label)
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].lo != entries[j].lo {
			return entries[i].lo < entries[j].lo
		}
		return entries[i].hi < entries[j].hi
	})
	return entries
}

// loadedFile is the file of a library that is loaded, or the APK, by its path in the
// guest.
func (e *Emulator) loadedFile(p string) ([]byte, bool) {
	app := e.vm.App()
	if p == app.InstallDir()+"/base.apk" && app.APKPath != "" {
		b, err := os.ReadFile(app.APKPath)
		return b, err == nil
	}
	for _, m := range e.modules {
		if m.path != "" && m.guestPath(app) == p {
			b, err := os.ReadFile(m.path)
			return b, err == nil
		}
	}
	return nil, false
}

func elfPermStr(f elf.ProgFlag) string {
	out := [4]byte{'-', '-', '-', 'p'}
	if f&elf.PF_R != 0 {
		out[0] = 'r'
	}
	if f&elf.PF_W != 0 {
		out[1] = 'w'
	}
	if f&elf.PF_X != 0 {
		out[2] = 'x'
	}
	return string(out[:])
}

func protPermStr(p int) string {
	out := [4]byte{'-', '-', '-', 'p'}
	if p&emu.ProtRead != 0 {
		out[0] = 'r'
	}
	if p&emu.ProtWrite != 0 {
		out[1] = 'w'
	}
	if p&emu.ProtExec != 0 {
		out[2] = 'x'
	}
	return string(out[:])
}

// Close releases the backend and any suspended thread contexts. Methods called
// afterwards fail with an error or do nothing.
func (e *Emulator) Close() error {
	if e.closed() {
		return nil
	}
	releaseFibers(e.fibers)
	e.fibers = nil
	e.kctx.CloseNetwork()
	be := e.be
	e.be, e.kctx.B = closedBackend{}, closedBackend{}
	return be.Close()
}

var errClosed = fmt.Errorf("emulator: closed")

func (e *Emulator) closed() bool { return e.be == emu.Backend(closedBackend{}) }
