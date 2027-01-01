package emulator

import (
	"cmp"
	"debug/elf"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/suelsilva/gonidbg/internal/emu"
	"github.com/suelsilva/gonidbg/internal/loader"
)

// Which library a symbol comes from is decided as Android 6 does (soinfo_do_lookup
// in bionic's linker): of the library being loaded and its dependencies, breadth
// first, the first that has it, also for a dependency that defines it itself.
// Libraries that come with the app are therefore free to use a name that is also in
// libc, as long as whoever loads them lists them before it.
//
// Three things are looser than on a device. Android's libraries only look at each
// other, as if they had been loaded before the app. What the search does not find is
// taken from any other library, and then answered by a stub, where a device would
// refuse to load. And Android's libraries give what they have whatever its version.

// LoadModuleBytes maps + links an in-memory ELF shared object and records its
// exports (without running DT_INIT/init_array).
func (e *Emulator) LoadModuleBytes(raw []byte, name string) (*Module, error) {
	return e.loadBytes(raw, name, false)
}

func (e *Emulator) loadBytes(raw []byte, name string, sysLib bool) (*Module, error) {
	img, err := loader.ParseBytes(name, raw)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	return e.load(&Module{Name: name, Img: img, file: raw, sysLib: sysLib}, !e.cfg.DisableAutoNeeded)
}

// loadModuleInternal loads a library of the host or of the APK. The dependencies of
// Android's own, which are many and mostly not here, are left out.
func (e *Emulator) loadModuleInternal(path, name string, sysLib bool) (*Module, error) {
	if m := moduleFrom(e.modules, path); m != nil {
		return m, nil
	}
	m, err := e.parseModule(path, name, sysLib)
	if err != nil {
		return nil, err
	}
	return e.load(m, !sysLib && !e.cfg.DisableAutoNeeded)
}

func moduleFrom(modules []*Module, path string) *Module {
	path = filepath.Clean(path)
	for _, m := range modules {
		if m.path != "" && filepath.Clean(m.path) == path {
			return m
		}
	}
	return nil
}

func (e *Emulator) parseModule(path, name string, sysLib bool) (*Module, error) {
	var img *loader.Image
	var err error
	if entry, inAPK := strings.CutPrefix(path, apkPath); inAPK {
		var raw []byte
		if raw, err = e.vm.ReadAPK(entry); err == nil {
			img, err = loader.ParseBytes(name, raw)
		}
	} else {
		img, err = loader.Open(path)
	}
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	return &Module{Name: name, Img: img, path: path, sysLib: sysLib}, nil
}

// linkGroup is what one load brings in: a library and those of its dependencies
// that were not there yet.
type linkGroup struct {
	seen    []*Module       // as they were found
	modules []*Module       // each after its dependencies: how they are linked and initialized
	skip    map[string]bool // paths of dependencies that did not link
}

// load links root and its dependencies. All of them get their place first, since
// any may need the address of a symbol of any other.
//
// A dependency that cannot be loaded is left out, and its symbols become stubs. If
// that only shows while linking, others may be bound to it already, so everything is
// done again without it.
func (e *Emulator) load(root *Module, withDeps bool) (*Module, error) {
	skip := map[string]bool{}
	for {
		g := &linkGroup{skip: skip}
		*root = Module{Name: root.Name, Img: root.Img, path: root.path, file: root.file, sysLib: root.sysLib}
		if err := e.place(g, root, withDeps); err != nil {
			return nil, err
		}
		failed, err := e.link(g, root)
		if err == nil {
			return root, nil
		}
		e.unload(g)
		if failed == root {
			return nil, err
		}
		e.skipped(failed.Name, err)
		skip[failed.path] = true
	}
}

func (e *Emulator) skipped(needed string, err error) {
	if e.cfg.Verbose {
		fmt.Printf("[link] DT_NEEDED %s: %v; its symbols will be stubs\n", needed, err)
	}
}

// place finds m's dependencies and gives them, and then m, their addresses.
func (e *Emulator) place(g *linkGroup, m *Module, withDeps bool) error {
	if m.Img.Machine != e.abi.machine {
		return e.abi.wrongMachine(m.Name, m.Img.Machine)
	}
	m.abi = e.abi
	m.hosted = m.sysLib || e.isAndroidLib(m.Name)
	g.seen = append(g.seen, m)
	if withDeps {
		for _, needed := range m.Img.Needed {
			dep, err := e.needed(g, m, needed)
			if err != nil {
				e.skipped(needed, err)
			} else if !slices.Contains(m.deps, dep) {
				m.deps = append(m.deps, dep)
			}
		}
	}
	e.linkTouched()
	m.Base = e.nextBase
	e.nextBase += m.Size() + 0x100000 // 1 MiB guard gap between modules
	g.modules = append(g.modules, m)
	return nil
}

// needed finds a dependency of m among what is loaded or being loaded, or else on
// the host.
func (e *Emulator) needed(g *linkGroup, m *Module, name string) (*Module, error) {
	for _, modules := range [][]*Module{e.modules, g.seen} {
		if dep := findModule(modules, name); dep != nil {
			return dep, nil
		}
	}
	path, sysLib := e.locateNeeded(name, m.path)
	if path == "" {
		return nil, errors.New("not found on disk")
	}
	if g.skip[path] {
		return nil, errors.New("it did not link")
	}
	for _, modules := range [][]*Module{e.modules, g.seen} {
		if dep := moduleFrom(modules, path); dep != nil {
			return dep, nil
		}
	}
	dep, err := e.parseModule(path, name, sysLib)
	if err != nil {
		return nil, err
	}
	return dep, e.place(g, dep, !sysLib)
}

// isAndroidLib reports whether Android has a library of that name.
func (e *Emulator) isAndroidLib(name string) bool {
	for _, n := range []string{filepath.Base(name), sysLibAlias(name)} {
		if n != "" && isFile(e.sysLib(n)) {
			return true
		}
	}
	return false
}

// breadthFirst lists root and everything it depends on, in the order Android
// searches them.
func breadthFirst(root *Module) []*Module {
	all := []*Module{root}
	for i := 0; i < len(all); i++ {
		for _, dep := range all[i].deps {
			if !slices.Contains(all, dep) {
				all = append(all, dep)
			}
		}
	}
	return all
}

// link maps and relocates the libraries of g. If one fails, it says which.
func (e *Emulator) link(g *linkGroup, root *Module) (failed *Module, err error) {
	scope := breadthFirst(root)
	for _, m := range g.modules {
		if err := m.Img.Map(e.be, m.Base); err != nil {
			return m, fmt.Errorf("link %s: %w", m.Name, err)
		}
	}
	for _, m := range g.modules {
		if !m.sysLib {
			m.scope = scope
		}
		tls, err := e.reserveTLS(m.Img)
		if err != nil {
			return m, fmt.Errorf("link %s: %w", m.Name, err)
		}
		m.tls = tls.Offset
		e.ifuncErr = nil
		err = m.Img.Relocate(e.be, m.Base, loader.Linking{TLS: tls, Resolve: e.resolver(m), Choose: e.chooseIFunc})
		for _, name := range slices.Sorted(maps.Keys(m.Img.IFuncs)) {
			e.settleIFunc(m, name)
		}
		if err = cmp.Or(err, e.ifuncErr); err != nil {
			return m, fmt.Errorf("link %s: %w", m.Name, err)
		}
		e.modules = append(e.modules, m)
	}

	for _, m := range g.modules {
		if m.hosted {
			e.trapHosted(m)
		}
		if m.Img.TLSMemSz > 0 { // the threads there are get their copy now
			e.initTLS(m, mainThread)
			for _, f := range e.fibers {
				if f.tls != 0 && f.proc == e.current() {
					e.initTLS(m, f.tls)
				}
			}
		}
		m.bionic = m.sysLib && e.android.modern() && bionicLibs[m.Name]
		if lo, hi := m.Base+m.Img.RelroAddr&^0xfff, m.Base+m.Img.RelroEnd&^0xfff; hi > lo {
			m.relro = e.be.MemProtect(lo, hi-lo, emu.ProtRead) == nil
		}
		if m.Img.GuardedCode && e.kctx.HasBTI && e.android.api >= 30 {
			for _, s := range m.Img.Segments {
				if lo, hi := m.Base+pageDown(s.Vaddr), m.Base+pageUp(s.Vaddr+s.MemSz); s.Flags&elf.PF_X != 0 {
					_ = e.be.MemProtect(lo, hi-lo, emu.ProtRead|emu.ProtExec|emu.ProtBTI)
				}
			}
		}
		m.Img.DropLinkData()
		if e.cfg.Verbose {
			fmt.Printf("[load] %-20s base=0x%x span=0x%x exports=%d needed=%v\n",
				m.Name, m.Base, m.Size(), len(m.Img.Exports), m.Img.Needed)
		}
	}
	for _, sysLib := range []bool{true, false} { // the order Sym promises
		for _, m := range scope {
			if m.sysLib != sysLib || !slices.Contains(g.modules, m) {
				continue
			}
			for name, off := range m.Img.Exports {
				if _, exists := e.syms[name]; !exists && (sysLib || !m.Img.Hidden[name]) {
					e.syms[name] = m.Base + off
				}
			}
		}
	}
	e.publish()
	return nil, e.be.FlushCache()
}

// trapHosted makes the functions of m that are done in Go lead there, for who has
// their address and not the stub's.
func (e *Emulator) trapHosted(m *Module) {
	var hosted []string
	for name := range m.Img.Exports {
		if e.hostByName[name] != nil {
			hosted = append(hosted, name)
		}
	}
	slices.Sort(hosted) // of two names of one address, the same wins every time
	for _, name := range hosted {
		off, fn := m.Img.Exports[name], e.hostByName[name]
		stub := e.ensureHostStub(name, fn)
		if off+8 > m.Img.LoadSpan {
			continue
		}
		addr := m.Base + off
		e.hostImpl[addr] = func(em *Emulator, b emu.Backend) {
			if rep, ok := em.replaced[stub]; ok {
				rep(em, b)
				return
			}
			fn(em, b)
		}
		_ = e.be.MemWrite(e.abi.trap(addr))
	}
}

// unload takes back a group that did not link.
func (e *Emulator) unload(g *linkGroup) {
	e.modules = slices.DeleteFunc(e.modules, func(m *Module) bool { return slices.Contains(g.modules, m) })
	for _, m := range g.modules {
		e.unmapModule(m)
	}
	e.publish()
}

func (e *Emulator) unmapModule(m *Module) {
	for _, s := range m.Img.Segments {
		lo := m.Base + pageDown(s.Vaddr)
		_ = e.be.MemUnmap(lo, m.Base+pageUp(s.Vaddr+s.MemSz)-lo)
	}
}

// chooseIFunc asks the resolver of an IFUNC which implementation to use, with the
// arguments bionic gives it: in 64 bits, the processor's features and a structure with
// both words of them.
func (e *Emulator) chooseIFunc(resolver uint64) (uint64, error) {
	hwcap, ok := e.cfg.Auxv[atHWCap]
	if !ok {
		hwcap = e.hwcap
	}
	hwcap2, ok := e.cfg.Auxv[atHWCap2]
	if !ok {
		hwcap2 = e.hwcap2
	}
	args := []uint64{hwcap}
	if e.abi.ptr == 8 {
		const hasArg = 1 << 62 // _IFUNC_ARG_HWCAP
		var arg []byte
		for _, v := range []uint64{24, hwcap, hwcap2} {
			arg = e.abi.appendPointer(arg, v)
		}
		p := e.WriteScratch(arg)
		defer e.Free(p)
		args = []uint64{hwcap | hasArg, p}
	}
	addr, err := e.CallFunc(resolver, args...)
	if err == nil && addr == 0 {
		err = errors.New("it chose nothing")
	}
	if err != nil {
		return 0, fmt.Errorf("IFUNC resolver at 0x%x: %w", resolver, err)
	}
	return addr, nil
}

// settleIFunc makes a symbol of m that is an IFUNC the function chosen. It is done
// when m is linked, or before if another library of the load asks for it.
func (e *Emulator) settleIFunc(m *Module, name string) {
	if !m.Img.IFuncs[name] { // it has been, while another was
		return
	}
	addr, err := e.chooseIFunc(m.Base + m.Img.Exports[name])
	if err != nil {
		e.ifuncErr = cmp.Or(e.ifuncErr, fmt.Errorf("%s: %w", name, err))
		return
	}
	m.Img.Settle(name, addr-m.Base)
}

// symVersion is symOf for who asks for a version of the symbol. Android's own libraries
// here are of one version, and give what they have.
func (e *Emulator) symVersion(m *Module, name, version string) (uint64, bool) {
	if !m.sysLib && m.Img != nil {
		off, usual, ok := m.Img.Find(name, version)
		if !ok {
			return 0, false
		}
		if !usual {
			return m.Base + off, true
		}
	}
	return e.symOf(m, name)
}

// symOf is the address m gives to others for a symbol of its own.
func (e *Emulator) symOf(m *Module, name string) (uint64, bool) {
	if !m.sysLib && m.Img != nil && m.Img.Hidden[name] {
		return 0, false
	}
	if m.Img.IFuncs[name] {
		e.settleIFunc(m, name)
	}
	a, ok := m.Sym(name)
	if ok && m.hosted {
		if stub, hosted := e.hostStubs[name]; hosted {
			return stub, true
		}
	}
	if !ok && m.sysLib && m.Name == addedTo(name) && e.android.adds[name] {
		return e.compatSym(name)
	}
	return a, ok
}

// addedTo is the library that a function of android.adds is of.
func addedTo(name string) string {
	if strings.HasPrefix(name, "__android_log_") {
		return "liblog.so"
	}
	return "libc.so"
}

// compatSym is what compatLib has by that name. The library is loaded for the first one
// that needs it.
func (e *Emulator) compatSym(name string) (uint64, bool) {
	if !e.compatTried && !e.cfg.DisableAutoNeeded {
		e.compatTried = true
		if m, err := e.loadModuleInternal(e.ownLibrary(compatLib), compatLib, true); err == nil {
			m.init.done = true
		}
	}
	a, ok := e.syms[name]
	return a, ok
}

func (e *Emulator) symIn(modules []*Module, name string) (uint64, bool) {
	for _, m := range modules {
		if a, ok := e.symOf(m, name); ok {
			return a, true
		}
	}
	return 0, false
}

// resolver looks up what the relocations of m refer to.
func (e *Emulator) resolver(m *Module) loader.Resolver {
	return func(s loader.Sym, ref loader.Ref) (uint64, bool) {
		name := s.Name
		if m.sysLib {
			if ref == loader.Defined {
				return 0, false
			}
			for _, o := range e.modules {
				if a, ok := e.symOf(o, name); ok && o.sysLib {
					return a, true
				}
			}
			return e.resolveAnywhere(name, ref)
		}
		for _, o := range m.scope {
			if o == m {
				if ref == loader.Defined {
					return 0, false
				}
				continue
			}
			if a, ok := e.symVersion(o, name, s.Version); ok {
				return a, true
			}
		}
		if ref == loader.Defined {
			return 0, false
		}
		return e.resolveAnywhere(name, ref)
	}
}

// resolveAnywhere is for symbols that none of the libraries asked has: host
// function, any library, or a stub.
func (e *Emulator) resolveAnywhere(name string, ref loader.Ref) (uint64, bool) {
	if fn, ok := e.hostByName[name]; ok {
		return e.ensureHostStub(name, fn), true
	}
	if a, ok := e.syms[name]; ok {
		return a, true
	}
	if ref != loader.Import {
		// Leave undefined weak symbols NULL so guest `if (&sym) sym();` probes
		// take the fallback branch instead of hitting a no-op stub.
		return 0, false
	}
	if a, ok := e.compatSym(name); ok {
		return a, true
	}
	return e.makeStub(name), true
}

// ownLibrary is where a library that was written for the emulator is, compatLib or
// one of ownNDK: with the first version's, whichever runs.
func (e *Emulator) ownLibrary(name string) string {
	in := func(assets string) string { return androids[0].library(assets, e.abi, name) }
	path := in(e.cfg.AssetRoot)
	if _, err := os.Stat(path); err != nil {
		if assets, err := embeddedAssetRoot(e.android); err == nil {
			path = in(assets)
		}
	}
	return path
}
