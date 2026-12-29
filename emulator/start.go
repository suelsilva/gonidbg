package emulator

import (
	"fmt"
	"maps"
	"slices"

	"github.com/sisi0318/gonidbg/internal/emu"
)

// The start of a process in the versions of Android whose libc does its own part
// (android.globals): the linker leaves things ready and runs libc's constructors, the
// first of which is __libc_preinit. Here Go is the linker.

const sharedGlobalsSize = 0x1000

// startsItself reports whether libc runs its own start.
func (a *android) startsItself() bool { return a.globals != nil }

func registerStartFns(e *Emulator) {
	// What libc and libdl ask of the linker, besides what registerHostFns has.
	e.hostByName["__loader_shared_globals"] = func(e *Emulator, b emu.Backend) {
		_ = b.RegWrite(emu.RegX0, e.sharedGlobals)
	}
	e.hostByName["android_get_application_target_sdk_version"] = func(e *Emulator, b emu.Backend) {
		v := e.vm.App().TargetSDK
		if v == 0 {
			v = int32(e.android.api)
		}
		_ = b.RegWrite(emu.RegX0, uint64(v))
	}
	// The general-dynamic model of thread-local variables: what the loader puts in the
	// two words is the offset of the library's from the thread pointer, and that of the
	// variable in it (reserveTLS).
	e.hostByName["__tls_get_addr"] = func(e *Emulator, b emu.Backend) {
		at, _ := b.RegRead(emu.RegX0)
		module, _ := e.ReadPointer(at)
		offset, _ := e.ReadPointer(at + e.abi.ptr)
		tp, _ := b.RegRead(emu.RegTPIDR_EL0)
		_ = b.RegWrite(emu.RegX0, (tp+module+offset)&e.abi.allOnes())
	}

	// Checks of calls through pointers, by a table that the linker makes. Nothing is
	// found wrong.
	e.hostByName["__cfi_slowpath"] = hostRet0
	e.hostByName["__cfi_slowpath_diag"] = hostRet0
}

// startLibc fills in libc_shared_globals and runs the constructors of the libraries
// every process has.
func (e *Emulator) startLibc(progname, environ uint64) error {
	at := e.android.globals[e.abi.ptr]
	e.sharedGlobals = e.Alloc(sharedGlobalsSize, emu.ProtRead|emu.ProtWrite)
	var auxv []byte
	for _, k := range slices.Sorted(maps.Keys(e.auxv)) {
		auxv = e.abi.appendPointer(e.abi.appendPointer(auxv, k), e.auxv[k])
	}
	e.putPtr(e.sharedGlobals+at.auxv, e.WriteScratch(append(auxv, make([]byte, 2*e.abi.ptr)...))) // AT_NULL
	e.putPtr(e.sharedGlobals+at.tlsGeneration, 1)
	e.putPtr(e.sharedGlobals+at.progname, progname)
	e.putPtr(e.sharedGlobals+at.environ, environ)

	if target := e.vm.App().TargetSDK; at.heapTagging != 0 && (target == 0 || target >= 30) {
		// What malloc returns to these applications has 0xb4 in the top byte, which
		// the processor ignores and free checks.
		const topByte = 1
		_ = e.be.MemWrite(e.sharedGlobals+at.heapTagging, []byte{topByte, 0, 0, 0})
	}
	e.putPtr(mainThread+e.thread.stackTop, stackBase+stackSize)
	guard := make([]byte, 8)
	e.kctx.Random(guard)
	e.putPtr(mainThread+e.thread.slots+tlsSlotStackGuard*e.abi.ptr, e.abi.pointer(guard)) // libc takes its own from here
	// Config.MaxSyscalls is for what the caller runs.
	limit := e.cfg.MaxSyscalls
	e.cfg.MaxSyscalls = -1
	defer func() { e.cfg.MaxSyscalls = limit }()
	for _, m := range e.modules {
		if err := e.RunInit(m); err != nil {
			return fmt.Errorf("start %s: %w", m.Name, err)
		}
	}
	return nil
}
