package emulator

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/suelsilva/gonidbg/internal/emu"
	"github.com/suelsilva/gonidbg/internal/kernel"
)

const dlGlobalHandle = 0x7fff0001 // returned by dlopen(NULL, ...)

// registerHostFns registers libc and libdl functions we implement in Go because
// bionic's versions depend on kernel/linker bootstrap structures (__libc_init /
// soinfo lists) that we replace on the host side.
func registerHostFns(e *Emulator) {
	// AT_RANDOM target: 16 bytes used by stack-guard / canary setup.
	e.atRandom = e.Alloc(16, emu.ProtRead|emu.ProtWrite)
	_ = e.be.MemWrite(e.atRandom, []byte("gonidbg-randseed"))

	// 256-byte scratch buffer for POSIX dlerror() strings.
	e.dlErrBuf = e.Alloc(256, emu.ProtRead|emu.ProtWrite)

	e.hostByName["getauxval"] = hostGetauxval

	// Cooperative pthread support (backed by scheduler.go fibers).
	e.hostByName["pthread_create"] = hostPthreadCreate
	e.hostByName["pthread_join"] = hostPthreadJoin
	e.hostByName["pthread_detach"] = hostPthreadDetach

	// Dynamic linker API (libdl.so): backed directly by gonidbg's loader & module table.
	e.hostByName["dlopen"] = hostDlopen
	e.hostByName["android_dlopen_ext"] = hostDlopen
	e.hostByName["dlsym"] = hostDlsym
	e.hostByName["dlclose"] = hostDlclose
	e.hostByName["dlerror"] = hostDlerror
	e.hostByName["dladdr"] = hostDladdr
	e.hostByName["dlvsym"] = hostDlvsym

	// Android liblog sink: __android_log_print / __android_log_vprint /
	// __android_log_buf_print format varargs in real AArch64 bionic vsnprintf,
	// then call __android_log_write / __android_log_buf_write via PLT.
	e.hostByName["__android_log_write"] = hostAndroidLogWrite
	e.hostByName["__android_log_buf_write"] = hostAndroidLogBufWrite

	e.hostByName["dl_iterate_phdr"] = hostDlIteratePhdr
	if e.abi.ptr == 4 {
		e.hostByName["dl_unwind_find_exidx"] = hostFindExidx
	}

	if e.android.startsItself() {
		registerStartFns(e)
	}

	e.installNDK()
	e.hostByName["__system_property_get"] = hostSystemPropertyGet
	e.hostByName["__system_property_find"] = hostSystemPropertyFind
	e.hostByName["__system_property_foreach"] = hostSystemPropertyForeach
}

// hostSystemPropertyGet implements __system_property_get(name, value) via
// Emulator.GetProperty.
func hostSystemPropertyGet(e *Emulator, b emu.Backend) {
	namePtr, _ := b.RegRead(emu.RegX0)
	buf, _ := b.RegRead(emu.RegX1)
	name, _ := e.ReadCStr(namePtr)
	v, ok := e.GetProperty(name)
	if !ok {
		if buf != 0 {
			_ = e.be.MemWrite(buf, []byte{0})
		}
		_ = b.RegWrite(emu.RegX0, 0)
		return
	}
	if len(v) > 91 { // PROP_VALUE_MAX (92) minus the NUL
		v = v[:91]
	}
	if buf != 0 {
		_ = e.be.MemWrite(buf, append([]byte(v), 0))
	}
	_ = b.RegWrite(emu.RegX0, uint64(len(v)))
}

// hostDlopen implements dlopen(filename, flags) and android_dlopen_ext(filename, flags, ext).
func hostDlopen(e *Emulator, b emu.Backend) {
	namePtr, _ := b.RegRead(emu.RegX0)
	if namePtr == 0 {
		e.dlErr = ""
		_ = b.RegWrite(emu.RegX0, dlGlobalHandle)
		return
	}
	rawName, err := e.ReadCStr(namePtr)
	if err != nil || rawName == "" && !e.android.modern() {
		e.dlErr = "dlopen failed: invalid library path"
		_ = b.RegWrite(emu.RegX0, 0)
		return
	}
	if other := map[uint64]string{4: "lib64", 8: "lib"}[e.abi.ptr]; e.restricted(b) == nil && isSystemLibPath(rawName) && strings.Contains(rawName, "/"+other+"/") {
		// The file is there, but for the other kind of process.
		is, want := 64, 32
		if e.abi.ptr == 8 {
			is, want = want, is
		}
		e.dlErr = fmt.Sprintf("dlopen failed: \"%s\" is %d-bit instead of %d-bit", rawName, is, want)
		_ = b.RegWrite(emu.RegX0, 0)
		return
	}
	if caller := e.restricted(b); caller != nil {
		flags, _ := b.RegRead(emu.RegX1)
		handle, message := e.libraryOpen(caller, rawName, uint64(uint32(flags)))
		const rtldGlobal = 0x100
		for _, m := range e.modules {
			if e.isHandle(m, handle) && flags&rtldGlobal != 0 {
				for _, dep := range breadthFirst(m) {
					dep.global = true
				}
			}
		}
		e.dlErr = message
		_ = b.RegWrite(emu.RegX0, handle)
		return
	}
	base := filepath.Base(rawName)
	if m := e.FindModule(base); m != nil {
		e.dlErr = ""
		_ = b.RegWrite(emu.RegX0, e.handleOf(m))
		return
	}

	if ndkLibs[base] {
		e.dlErr = ""
		_ = b.RegWrite(emu.RegX0, dlNDKHandle)
		return
	}

	const rtldNoLoad = 4
	if flags, _ := b.RegRead(emu.RegX1); flags&rtldNoLoad != 0 {
		// The caller only asks whether the library is loaded.
		e.dlErr = fmt.Sprintf("dlopen failed: library %q is not loaded (RTLD_NOLOAD)", rawName)
		_ = b.RegWrite(emu.RegX0, 0)
		return
	}

	// 1) Try VFS guest path (covers FileResolver, AddFile, and /system/lib64/*).
	guestPath := rawName
	if !strings.HasPrefix(guestPath, "/") {
		guestPath = "/system/" + e.abi.lib + "/" + base
	}
	if data, verr := e.fs.Read(guestPath); verr == nil {
		// A library that came from the system image is one, wherever its
		// bytes were read from: /proc/self/maps and dladdr must show it
		// under /system/lib64, not under the app's own lib directory.
		m, lerr := e.loadBytes(data, base, isSystemLibPath(guestPath))
		if lerr == nil {
			_ = e.RunInit(m)
			e.dlErr = ""
			_ = b.RegWrite(emu.RegX0, e.handleOf(m))
			return
		}
	}

	// 2) Try locating next to main .so or among Android's libraries on the host.
	parentPath := ""
	if e.main != nil {
		parentPath = e.main.path
	}
	if hostPath, sysLib := e.locateNeeded(base, parentPath); hostPath != "" {
		m, lerr := e.loadModuleInternal(hostPath, base, sysLib)
		if lerr == nil {
			if !sysLib {
				_ = e.RunInit(m)
			} else {
				m.init.done = true
			}
			e.dlErr = ""
			_ = b.RegWrite(emu.RegX0, e.handleOf(m))
			return
		}
	}

	e.dlErr = fmt.Sprintf("dlopen failed: library %q not found", rawName)
	if e.cfg.Verbose {
		fmt.Printf("[dlopen] %s -> NULL (%s)\n", rawName, e.dlErr)
	}
	_ = b.RegWrite(emu.RegX0, 0)
}

// handleOf is what dlopen returns for a library: on Android 6 its soinfo, in which programs
// of the time look.
func (e *Emulator) handleOf(m *Module) uint64 { return cmp.Or(e.soinfo(m), m.Base) }

func (e *Emulator) isHandle(m *Module, h uint64) bool {
	return h != 0 && (h == m.Base || h == e.soinfo(m))
}

func isSystemLibPath(guestPath string) bool {
	for _, dir := range []string{"/system/", "/vendor/", "/apex/", "/system_ext/", "/product/"} {
		if strings.HasPrefix(guestPath, dir) {
			return true
		}
	}
	return false
}

// hostDlsym implements dlsym(handle, symbol).
func hostDlsym(e *Emulator, b emu.Backend) {
	handle, _ := b.RegRead(emu.RegX0)
	symPtr, _ := b.RegRead(emu.RegX1)
	if symPtr == 0 {
		e.dlErr = "dlsym failed: symbol name is null"
		_ = b.RegWrite(emu.RegX0, 0)
		return
	}
	sym, err := e.ReadCStr(symPtr)
	if err != nil || sym == "" {
		e.dlErr = "dlsym: invalid symbol name"
		_ = b.RegWrite(emu.RegX0, 0)
		return
	}

	if e.abi.ptr == 4 { // RTLD_DEFAULT and RTLD_NEXT have other values there
		switch uint32(handle) {
		case 0xffffffff:
			handle = dlGlobalHandle
		case 0xfffffffe:
			handle = ^uint64(0)
		}
	}

	if caller := e.restricted(b); caller != nil {
		a, message := e.librarySym(caller, handle, sym)
		e.dlErr = message
		_ = b.RegWrite(emu.RegX0, a)
		return
	}
	if a, ok := e.dlsym(handle, sym); ok {
		e.dlErr = ""
		_ = b.RegWrite(emu.RegX0, a)
		return
	}

	e.dlErr = fmt.Sprintf("undefined symbol: %s", sym)
	if e.cfg.Verbose {
		fmt.Printf("[dlsym] (0x%x, %q) -> NULL\n", handle, sym)
	}
	_ = b.RegWrite(emu.RegX0, 0)
}

// dlsym searches where handle says and then, unlike a device, everywhere else. What only
// libcompat.so has is not there, unless the version's libc should have it: it is for
// libraries that cannot do without.
func (e *Emulator) dlsym(handle uint64, name string) (uint64, bool) {
	a, ok := e.dlsymAnywhere(handle, name)
	if ok && !e.android.adds[name] {
		if m := e.ModuleAt(e.abi.plain(a)); m != nil && m.Name == compatLib {
			return 0, false
		}
	}
	return a, ok
}

func (e *Emulator) dlsymAnywhere(handle uint64, name string) (uint64, bool) {
	switch handle {
	case 0, dlGlobalHandle:
	case ^uint64(0), ^uint64(1): // RTLD_NEXT (-1 on Android LP64, -2 on some libc headers)
		lr, _ := e.be.RegRead(emu.RegLR)
		caller := e.ModuleAt(lr)
		if caller == nil {
			break
		}
		// What comes after the caller, among the libraries it was loaded with and
		// then among all. The caller is never the answer: it is usually a wrapper
		// that would end up calling itself.
		for _, modules := range [][]*Module{caller.scope, e.modules} {
			if i := slices.Index(modules, caller); i >= 0 {
				if a, ok := e.symIn(modules[i+1:], name); ok {
					return a, true
				}
			}
		}
		others := slices.DeleteFunc(slices.Clone(e.modules), func(m *Module) bool { return m == caller })
		if a, ok := e.symIn(others, name); ok {
			return a, true
		}
		a, ok := e.hostStubs[name]
		return a, ok
	default: // what dlopen returned: that library and its dependencies
		for _, m := range e.modules {
			if e.isHandle(m, handle) {
				if a, ok := e.symIn(breadthFirst(m), name); ok {
					return a, true
				}
				break
			}
		}
	}
	return e.Sym(name)
}

// hostDlerror implements POSIX dlerror(): returns a NUL-terminated error string
// from the most recent failed dl* call and clears the error latch.
func hostDlerror(e *Emulator, b emu.Backend) {
	if e.dlErr == "" {
		_ = b.RegWrite(emu.RegX0, 0)
		return
	}
	msg := e.dlErr
	e.dlErr = ""
	if len(msg) > 255 {
		msg = msg[:255]
	}
	_ = e.WriteCString(e.dlErrBuf, msg)
	_ = b.RegWrite(emu.RegX0, e.dlErrBuf)
}

// stubName is the function of the system that is done in Go at an address.
func (e *Emulator) stubName(addr uint64) (string, bool) {
	if addr < stubBase || addr >= stubBase+stubSize {
		return "", false
	}
	for name, a := range e.hostStubs {
		if a == e.abi.plain(addr) || a == addr {
			return name, true
		}
	}
	return "", false
}

// definer is the library that has a function, and its address there.
func (e *Emulator) definer(name string) (*Module, uint64) {
	for _, m := range e.modules {
		if off, ok := m.Img.Exports[name]; ok && m.sysLib {
			return m, m.Base + off
		}
	}
	return nil, 0
}

// hostDladdr implements dladdr(const void* addr, Dl_info* info).
// Dl_info is four pointers: dli_fname, dli_fbase, dli_sname and dli_saddr.
func hostDladdr(e *Emulator, b emu.Backend) {
	addr, _ := b.RegRead(emu.RegX0)
	info, _ := b.RegRead(emu.RegX1)
	if info == 0 {
		_ = b.RegWrite(emu.RegX0, 0)
		return
	}
	m, at := e.ModuleAt(addr), addr
	if name, ok := e.stubName(addr); ok { // it stands for the function of a library
		m, at = e.definer(name)
	}
	if m == nil {
		_ = e.be.MemWrite(info, make([]byte, 4*e.abi.ptr))
		_ = b.RegWrite(emu.RegX0, 0)
		return
	}
	fnamePtr := e.internDlStr(m.guestPath(e.vm.App()))
	var snamePtr, saddr uint64
	if s, ok := m.Img.SymWith(at - m.Base); ok {
		snamePtr = e.internDlStr(s.Name)
		saddr = m.Base + s.Offset
		if s.Thumb { // as the symbol has it
			saddr |= 1
		}
	}
	var fields []byte
	for _, v := range []uint64{fnamePtr, m.Base, snamePtr, saddr} {
		fields = e.abi.appendPointer(fields, v)
	}
	_ = e.be.MemWrite(info, fields)
	_ = b.RegWrite(emu.RegX0, 1)
}

func (e *Emulator) internDlStr(s string) uint64 {
	if p, ok := e.dlStrCache[s]; ok {
		return p
	}
	p := e.WriteCStringAlloc(s)
	e.dlStrCache[s] = p
	return p
}

// hostPthreadCreate(thread*, attr, start, arg) registers the start routine as a
// scheduler fiber (its own stack, isolated TLS, and CPU context) and returns 0.
func hostPthreadCreate(e *Emulator, b emu.Backend) {
	thr, _ := b.RegRead(emu.RegX0)
	routine, _ := b.RegRead(emu.RegX2)
	arg, _ := b.RegRead(emu.RegX3)
	attr, _ := b.RegRead(emu.RegX1)
	f := e.newFiber(routine, arg, attr)
	if policy, priority, ok := e.askedScheduling(attr); ok {
		if err := e.kctx.SetScheduler(f.tid, policy, priority); err != 0 && e.abi.ptr == 8 { // in 32 bits libc says nothing of it
			f.detached = true
			e.finishFiber(f)
			_ = b.RegWrite(emu.RegX0, uint64(-err))
			return
		}
	}
	if e.cfg.Verbose {
		fmt.Printf("[pthread_create] fiber %d routine=0x%x (%s) arg=0x%x\n", f.id, routine, e.NearestSym(routine), arg)
	}
	if thr != 0 {
		e.putPtr(thr, f.handle())
	}
	_ = b.RegWrite(emu.RegX0, 0)
	e.traceNew(b, kernel.CloneThread, f.proc, f.tid)
}

// askedScheduling is what a pthread_attr_t says of how to schedule the thread, if it does.
func (e *Emulator) askedScheduling(attr uint64) (policy, priority int, ok bool) {
	if attr == 0 {
		return 0, 0, false
	}
	b, err := e.be.MemRead(attr, e.thread.attrSize)
	if err != nil {
		return 0, 0, false
	}
	const explicit = 8 // PTHREAD_ATTR_FLAG_EXPLICIT, since Android 9
	at := 4 * e.abi.ptr
	policy, priority = int(int32(binary.LittleEndian.Uint32(b[at:]))), int(int32(binary.LittleEndian.Uint32(b[at+4:])))
	if e.android.api < 28 {
		return policy, priority, policy != 0
	}
	return policy, priority, binary.LittleEndian.Uint32(b)&explicit != 0
}

// hostPthreadJoin(thread, void** retval) waits for the thread to finish, running
// it and any others meanwhile, and stores its result. If the thread can never
// finish (it waits for something nobody is left to do) it returns EDEADLK.
func hostPthreadJoin(e *Emulator, b emu.Backend) {
	tid, _ := b.RegRead(emu.RegX0)
	retp, _ := b.RegRead(emu.RegX1)
	var result, rc uint64
	f := e.fiberByHandle(tid)
	if f != nil && !f.detached && f.state != fsDone && f != e.slice.fiber {
		if e.canSuspend() {
			// Suspend the caller; it makes this call again once f is done.
			e.slice.join, e.slice.retry = f, e.svcAt(b)
			e.suspend(b, yieldJoin)
			return
		}
		self := e.kctx.ThreadID()
		switch e.blockOn(b, fmt.Sprintf("in pthread_join of thread %d", f.id), noTimeout,
			func() bool { return f.state == fsDone || e.kctx.SignalReadyFor(self) }) {
		case schedAborted, schedExhausted:
			return
		case schedReady:
			if f.state != fsDone { // a signal: its handler runs, and the wait goes on
				call := e.callPoint(b, true)
				call.always = true
				e.restart = &call
				e.signalsDue(b)
				return
			}
		}
	}
	const esrch, einval, edeadlk = 3, 22, 35
	switch {
	case f != nil && f == e.slice.fiber, tid == mainThread && e.slice.fiber == nil:
		rc = edeadlk
	case f == nil:
		rc = esrch
	case f.detached:
		rc = einval
	case f.state == fsDone:
		result = f.ret
		e.forgetFiber(f) // joined: nothing can ask about it again
	default:
		rc = edeadlk
		e.logf("[pthread_join] thread %d is blocked for good — returning EDEADLK", f.id)
	}
	if retp != 0 && rc == 0 {
		e.putPtr(retp, result)
	}
	_ = b.RegWrite(emu.RegX0, rc)
}

func hostPthreadDetach(e *Emulator, b emu.Backend) {
	h, _ := b.RegRead(emu.RegX0)
	const esrch, einval = 3, 22
	rc := uint64(0)
	switch f := e.fiberByHandle(h); {
	case f == nil && h != mainThread:
		rc = esrch
	case f == nil:
	case f.detached:
		rc = einval
	default:
		f.detached = true
		if f.state == fsDone {
			e.forgetFiber(f)
		}
	}
	_ = b.RegWrite(emu.RegX0, rc)
}

func hostRet0(e *Emulator, b emu.Backend) { _ = b.RegWrite(emu.RegX0, 0) }

func logPrioChar(prio int) byte {
	switch prio {
	case 2:
		return 'V'
	case 3:
		return 'D'
	case 4:
		return 'I'
	case 5:
		return 'W'
	case 6:
		return 'E'
	case 7:
		return 'F'
	default:
		return 'I'
	}
}

func (e *Emulator) emitLogcat(prio int, tagPtr, msgPtr uint64) uint64 {
	var msgLen int
	if e.cfg.Logcat == nil && !e.cfg.Verbose {
		if s, err := e.ReadCStr(msgPtr); err == nil {
			msgLen = len(s)
		}
		return uint64(msgLen + 1)
	}
	tag, _ := e.ReadCStr(tagPtr)
	msg, _ := e.ReadCStr(msgPtr)
	msgLen = len(msg)
	clean := strings.TrimRight(msg, "\r\n")
	if e.cfg.Logcat != nil {
		e.cfg.Logcat(prio, tag, clean)
	} else if e.cfg.Verbose {
		fmt.Printf("[logcat] %c/%s: %s\n", logPrioChar(prio), tag, clean)
	}
	return uint64(msgLen + 1)
}

// hostAndroidLogWrite implements __android_log_write(int prio, const char* tag, const char* msg).
func hostAndroidLogWrite(e *Emulator, b emu.Backend) {
	prio, _ := b.RegRead(emu.RegX0)
	tagPtr, _ := b.RegRead(emu.RegX1)
	msgPtr, _ := b.RegRead(emu.RegX2)
	ret := e.emitLogcat(int(int32(prio)), tagPtr, msgPtr)
	_ = b.RegWrite(emu.RegX0, ret)
}

// hostAndroidLogBufWrite implements __android_log_buf_write(int bufID, int prio, const char* tag, const char* msg).
func hostAndroidLogBufWrite(e *Emulator, b emu.Backend) {
	prio, _ := b.RegRead(emu.RegX1)
	tagPtr, _ := b.RegRead(emu.RegX2)
	msgPtr, _ := b.RegRead(emu.RegX3)
	ret := e.emitLogcat(int(int32(prio)), tagPtr, msgPtr)
	_ = b.RegWrite(emu.RegX0, ret)
}

// hostGetauxval implements getauxval(type) without bionic's __libc_auxv.
func hostGetauxval(e *Emulator, b emu.Backend) {
	t, _ := b.RegRead(emu.RegX0)
	v := e.auxv[t]
	_ = b.RegWrite(emu.RegX0, v)
}
