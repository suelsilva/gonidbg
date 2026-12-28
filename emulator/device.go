package emulator

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/sisi0318/gonidbg/internal/emu"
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

// setupDevice fills in what the guest reads from memory at start-up.
func (e *Emulator) setupDevice() {
	e.auxv = map[uint64]uint64{
		4: 56, atPageSize: 0x1000, atUID: 10000, atEUID: 10000, atGID: 10000, atEGID: 10000, atHWCap: defaultHWCap,
		atClkTck: 100, atSecure: 0, atHWCap2: 0, atRandom: e.atRandom, atPlatform: e.WriteCStringAlloc("aarch64"),
	}
	maps.Copy(e.auxv, e.cfg.Auxv)
	e.fs.SetGen("/proc/self/auxv", func() []byte {
		var b []byte
		for _, k := range slices.Sorted(maps.Keys(e.auxv)) {
			b = binary.LittleEndian.AppendUint64(binary.LittleEndian.AppendUint64(b, k), e.auxv[k])
		}
		return append(b, make([]byte, 16)...) // AT_NULL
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
	if at, ok := e.syms["__progname"]; ok {
		_ = putU64(e.be, at, e.WriteCStringAlloc(e.fs.ProcessName()))
	}
	if at, ok := e.syms["environ"]; ok {
		var ptrs []byte
		for _, v := range vars {
			ptrs = binary.LittleEndian.AppendUint64(ptrs, e.WriteCStringAlloc(v))
		}
		_ = putU64(e.be, at, e.WriteScratch(append(ptrs, make([]byte, 8)...)))
	}
}

// uptimeLine is /proc/uptime: seconds up, and idle over all the cores, as on a
// mostly idle device.
func uptimeLine(up time.Duration) []byte {
	return fmt.Appendf(nil, "%.2f %.2f\n", up.Seconds(), up.Seconds()*7)
}

// registerMainThread puts the main thread in libc's list, as its start-up code
// does. Out of it, raise, pthread_kill and whatever else takes a pthread_t answer
// that the thread does not exist. The function is a local symbol: a libc that was
// stripped does without.
func (e *Emulator) registerMainThread(libc *Module) error {
	const add = "_Z22__pthread_internal_addP18pthread_internal_t"
	for _, s := range libc.Img.AddrSyms {
		if s.Name == add {
			_, err := e.CallFunc(libc.Base+s.Offset, mainThread)
			return err
		}
	}
	return nil
}

// buildProp looks key up in /system/build.prop, the file the property service
// of a device loads its ro. properties from.
func (e *Emulator) buildProp(key string) (string, bool) {
	raw, err := e.fs.Read("/system/build.prop")
	if err != nil {
		return "", false
	}
	for line := range bytes.Lines(raw) {
		if k, v, ok := bytes.Cut(bytes.TrimSpace(line), []byte("=")); ok && string(k) == key {
			return string(v), true
		}
	}
	return "", false
}

func (e *Emulator) propertyNames() []string {
	names := map[string]bool{}
	for k := range e.props {
		names[k] = true
	}
	for k := range e.cfg.Properties {
		names[k] = true
	}
	if raw, err := e.fs.Read("/system/build.prop"); err == nil {
		for line := range bytes.Lines(raw) {
			if k, _, ok := bytes.Cut(bytes.TrimSpace(line), []byte("=")); ok && len(k) > 0 && k[0] != '#' {
				names[string(k)] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(names))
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
	const (
		infoSize = 64 // struct dl_phdr_info
		ePhoff   = 32
		ePhnum   = 56
	)
	fn, _ := b.RegRead(emu.RegX0)
	data, _ := b.RegRead(emu.RegX0 + 1)
	var ret uint64
	for _, m := range slices.Clone(e.modules) {
		header, err := e.be.MemRead(m.Base, 64)
		if err != nil || string(header[:4]) != "\x7fELF" {
			continue // its headers are not part of a segment
		}
		info := make([]byte, infoSize)
		binary.LittleEndian.PutUint64(info, m.Base)
		binary.LittleEndian.PutUint64(info[8:], e.internDlStr(m.guestPath(e.cfg.ProcessName)))
		binary.LittleEndian.PutUint64(info[16:], m.Base+binary.LittleEndian.Uint64(header[ePhoff:]))
		copy(info[24:26], header[ePhnum:])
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
