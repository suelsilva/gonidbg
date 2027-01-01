package emulator

import (
	"fmt"

	"github.com/suelsilva/gonidbg/internal/loader"
)

// A thread's block, as bionic lays it out (Android 6; the offsets are those of 64 bits,
// see threadLayout):
//
//	+0x000  pthread_internal_t, whose address is the pthread_t
//	+0x0b0    its TLS slots, where TPIDR_EL0 points
//	+0x0e8    its data for pthread_key_create's keys, right after them: Go's
//	          runtime searches for its key from TPIDR_EL0 on
//	+0x10b0 the thread-local variables of the libraries (ELF TLS, which the NDK
//	        uses from API level 29 on), at the same offsets in every thread
const (
	staticTLSStart = 0x1000 // from TPIDR_EL0

	tlsSlotSelf       = 0
	tlsSlotThread     = 1
	tlsSlotStackGuard = 5
)

// initThread sets up what libc expects to find in a new block.
func (e *Emulator) initThread(block uint64, tid int) {
	slots, ptr := block+e.thread.slots, e.abi.ptr
	e.putPtr(slots+tlsSlotSelf*ptr, slots)
	e.putPtr(slots+tlsSlotThread*ptr, block)
	_ = e.WriteU32(block+e.thread.tid, uint32(tid))
	if e.android.startsItself() {
		_ = e.WriteU32(block+e.thread.tid+4, uint32(e.kctx.Pid)) // cached_pid
		e.putPtr(slots+tlsSlotSelf*ptr, block+e.thread.dtv)
		e.putPtr(slots-ptr, block+e.thread.tls) // TLS_SLOT_BIONIC_TLS is -1
		e.putPtr(block+e.thread.tlsPtr, block+e.thread.tls)
	}
	if guard, ok := e.syms["__stack_chk_guard"]; ok {
		v, _ := e.ReadPointer(guard)
		e.putPtr(slots+tlsSlotStackGuard*ptr, v)
	}
}

// reserveTLS assigns img its place.
func (e *Emulator) reserveTLS(img *loader.Image) (loader.TLS, error) {
	if img.TLSMemSz == 0 {
		return loader.TLS{}, nil
	}
	at, slots := uint64(staticTLSStart), e.thread.slots
	for _, m := range e.modules {
		if m.Img.TLSMemSz > 0 {
			at = max(at, m.tls+m.Img.TLSMemSz)
		}
	}
	at = (at+slots+img.TLSAlign-1)&^(img.TLSAlign-1) - slots // blocks are page-aligned
	end := uint64(fiberTLSSize)
	if e.thread.tls != 0 {
		end = e.thread.tls
	}
	if slots+at+img.TLSMemSz > end {
		return loader.TLS{}, fmt.Errorf("no room for %d bytes of thread-local storage: %d are left", img.TLSMemSz, int64(end-slots-at))
	}
	if e.tlsDesc == 0 {
		// ldr x0, [x0, #8] ; ret
		e.linkTouched()
		e.tlsDesc = e.nextStub
		e.nextStub += 8
		if err := e.be.MemWrite(e.tlsDesc, []byte{0x00, 0x04, 0x40, 0xf9, 0xc0, 0x03, 0x5f, 0xd6}); err != nil {
			return loader.TLS{}, err
		}
	}
	return loader.TLS{Offset: at, DescResolver: e.tlsDesc}, nil
}

// initTLS gives a thread its copy of m's variables.
func (e *Emulator) initTLS(m *Module, block uint64) {
	if m.Img.TLSMemSz == 0 {
		return
	}
	vars := make([]byte, m.Img.TLSMemSz)
	if init, err := e.be.MemRead(m.Base+m.Img.TLSAddr, m.Img.TLSFileSz); err == nil {
		copy(vars, init)
	}
	_ = e.be.MemWrite(block+e.thread.slots+m.tls, vars)
}
