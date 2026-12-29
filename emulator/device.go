package emulator

import (
	"encoding/binary"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/sisi0318/gonidbg/internal/emu"
	"github.com/sisi0318/gonidbg/internal/kernel"
)

// What the guest can ask about the device: properties, the auxiliary vector, the
// environment and the list of loaded libraries. Each has one source, so that two
// ways of asking get the same answer.

const (
	defaultUptime = 1000 * time.Second

	atPageSize = 6
	atUID      = 11
	atEUID     = 12
	atGID      = 13
	atEGID     = 14
	atPlatform = 15
	atHWCap    = 16
	atClkTck   = 17
	atSecure   = 23
	atRandom   = 25
	atHWCap2   = 26

	// defaultHWCap is fp asimd evtstrm aes pmull sha1 sha2 crc32: what the
	// engines implement, and what /proc/cpuinfo and ID_AA64ISAR0_EL1 say.
	defaultHWCap = 0xff
)

func defaultEnv() map[string]string {
	return map[string]string{
		"PATH":             "/sbin:/vendor/bin:/system/sbin:/system/bin:/system/xbin",
		"ANDROID_ROOT":     "/system",
		"ANDROID_DATA":     "/data",
		"EXTERNAL_STORAGE": "/sdcard",
	}
}

// setupDevice fills in what the guest reads from memory at start-up. It returns where
// the name of the program and the environment are.
func (e *Emulator) setupDevice() (progname, environ uint64) {
	e.auxv = map[uint64]uint64{
		4: e.abi.phent, atPageSize: 0x1000, atUID: 10000, atEUID: 10000, atGID: 10000, atEGID: 10000, atHWCap: e.abi.hwcap,
		atClkTck: 100, atSecure: 0, atHWCap2: e.abi.hwcap2, atRandom: e.atRandom, atPlatform: e.WriteCStringAlloc(e.abi.platform),
	}
	maps.Copy(e.auxv, e.cfg.Auxv)
	if e.abi.ptr == 4 {
		e.fs.CPUFeatures = arm32CPUFeatures
	}
	e.fs.SetGen("/proc/self/auxv", func() []byte {
		var b []byte
		for _, k := range slices.Sorted(maps.Keys(e.auxv)) {
			b = e.abi.appendPointer(e.abi.appendPointer(b, k), e.auxv[k])
		}
		return append(b, make([]byte, 2*e.abi.ptr)...) // AT_NULL
	})
	e.fs.SetGen("/proc/uptime", func() []byte { return uptimeLine(e.kctx.SinceBoot()) })

	env := e.cfg.Env
	if env == nil {
		env = defaultEnv()
	}
	var vars []string
	for _, k := range slices.Sorted(maps.Keys(env)) {
		vars = append(vars, k+"="+env[k])
	}
	e.fs.SetGen("/proc/self/environ", func() []byte { return []byte(strings.Join(vars, "\x00") + "\x00") })
	var ptrs []byte
	for _, v := range vars {
		ptrs = e.abi.appendPointer(ptrs, e.WriteCStringAlloc(v))
	}
	e.kctx.SetAltStack(e.kctx.Pid, kernel.AltStack{Base: e.Alloc(altStackSize, emu.ProtRead|emu.ProtWrite), Size: altStackSize})
	progname, environ = e.WriteCStringAlloc(e.fs.ProcessName()), e.WriteScratch(append(ptrs, make([]byte, e.abi.ptr)...))
	if at, ok := e.syms["__progname"]; ok {
		e.putPtr(at, progname)
	}
	if at, ok := e.syms["environ"]; ok {
		e.putPtr(at, environ)
	}
	return progname, environ
}

// uptimeLine is /proc/uptime: seconds up, and idle over all the cores, as on a
// mostly idle device.
func uptimeLine(up time.Duration) []byte {
	return fmt.Appendf(nil, "%.2f %.2f\n", up.Seconds(), up.Seconds()*7)
}

// registerMainThread puts the main thread in libc's list, as its start-up code
// does.
func (e *Emulator) registerMainThread(libc *Module) {
	for _, s := range libc.Img.AddrSyms {
		if s.Name == "_ZL13g_thread_list" {
			e.threadList = libc.Base + s.Offset
			if !e.android.startsItself() {
				e.listThread(mainThread)
			}
			return
		}
	}
}

const propValueMax = 92

// propInfo returns the prop_info of a property: serial, value and name, the
// layout bionic's own __system_property_read expects.
func (e *Emulator) propInfo(name string) uint64 {
	v, ok := e.GetProperty(name)
	if !ok {
		return 0
	}
	v = v[:min(len(v), propValueMax-1)]
	info := make([]byte, 4+propValueMax+len(name)+1)
	binary.LittleEndian.PutUint32(info, uint32(len(v))<<24)
	copy(info[4:], v)
	copy(info[4+propValueMax:], name)
	p := e.propInfos[name]
	if p == 0 {
		p = e.WriteScratch(info)
		e.propInfos[name] = p
	} else {
		_ = e.be.MemWrite(p, info) // the value may have been set since
	}
	return p
}

func hostSystemPropertyFind(e *Emulator, b emu.Backend) {
	p, _ := b.RegRead(emu.RegX0)
	name, _ := e.ReadCStr(p)
	_ = b.RegWrite(emu.RegX0, e.propInfo(name))
}

// hostSystemPropertyForeach implements __system_property_foreach(fn, cookie).
func hostSystemPropertyForeach(e *Emulator, b emu.Backend) {
	fn, _ := b.RegRead(emu.RegX0)
	cookie, _ := b.RegRead(emu.RegX0 + 1)
	for _, name := range e.propertyNames() {
		if p := e.propInfo(name); p != 0 {
			if _, err := e.CallFunc(fn, p, cookie); err != nil {
				return // the call that is running us ends too
			}
		}
	}
	_ = b.RegWrite(emu.RegX0, 0)
}

// hostDlIteratePhdr implements dl_iterate_phdr(callback, data). C++ exception
// handling depends on it: without the list, no catch is ever found.
func hostDlIteratePhdr(e *Emulator, b emu.Backend) {
	ptr := e.abi.ptr
	// struct dl_phdr_info: address, name, headers and their number; then two
	// counters of 64 bits and the TLS block, which are left at zero.
	infoSize := 6*ptr + 16
	ePhoff, ePhnum := 32, 56
	if ptr == 4 {
		ePhoff, ePhnum = 28, 44
	}
	fn, _ := b.RegRead(emu.RegX0)
	data, _ := b.RegRead(emu.RegX0 + 1)
	var ret uint64
	for _, m := range slices.Clone(e.modules) {
		header, err := e.be.MemRead(m.Base, 64)
		if err != nil || string(header[:4]) != "\x7fELF" {
			continue // its headers are not part of a segment
		}
		info := make([]byte, 0, infoSize)
		info = e.abi.appendPointer(info, m.Base)
		info = e.abi.appendPointer(info, e.internDlStr(m.guestPath(e.vm.App().PackageName)))
		info = e.abi.appendPointer(info, m.Base+e.abi.pointer(header[ePhoff:]))
		info = append(info, header[ePhnum:ePhnum+2]...)[:infoSize]
		p := e.WriteScratch(info)
		ret, err = e.CallFunc(fn, p, infoSize, data)
		e.Free(p)
		if err != nil {
			return
		}
		if uint32(ret) != 0 {
			break
		}
	}
	_ = b.RegWrite(emu.RegX0, uint64(uint32(ret)))
}
