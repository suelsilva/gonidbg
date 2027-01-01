package emulator

import "github.com/suelsilva/gonidbg/internal/emu"

// connectNetd does what libnetd_client.so does when newer versions of libc load it: put
// in a table of functions the one that opens the connection through which getaddrinfo
// finds the addresses of names. Android 6's libc opens it by itself.
func (e *Emulator) connectNetd(libc *Module) {
	if e.cfg.Network == nil {
		return
	}
	const last = 7 // of the 8 pointers
	for _, s := range libc.Img.AddrSyms {
		if s.Name == "__netdClientDispatch" && s.Size == (last+1)*e.abi.ptr {
			e.putPtr(libc.Base+s.Offset+last*e.abi.ptr, e.ensureHostStub("dnsOpenProxy", func(e *Emulator, b emu.Backend) {
				_ = b.RegWrite(emu.RegX0, uint64(e.kctx.OpenNames()))
			}))
		}
	}
}
