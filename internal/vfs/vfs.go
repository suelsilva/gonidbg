// Package vfs is the guest-visible filesystem. Bionic libc (which we emulate)
// opens real paths during startup — /system/lib64/libc.so, /proc/self/maps,
// /dev/__properties__, /system/build.prop, etc. The VFS resolves those guest
// paths to either an extracted asset (see assets/) or synthetic
// content. This mirrors unidbg's AndroidResolver + the IOResolver chain.
package vfs

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// DirEntry represents a single entry returned when listing a guest directory.
type DirEntry struct {
	Name  string
	IsDir bool
}

// VFS maps guest absolute paths to host bytes.
type VFS struct {
	// UID is the user of the application; 0: 10000.
	UID uint32

	// CPUFeatures is what /proc/cpuinfo lists. As the rest of what is said of the
	// processor, it depends on the kind of process that asks.
	CPUFeatures string
	// Cores is how many the processor has.
	Cores int
	// Image is what the system of the phone has in some directories; nil: it is not known.
	Image *Image
	// Sealed are files that exist, with their modes, and have nothing to read here.
	Sealed map[string]uint32
	// Modes are those of files, where they are not the usual ones.
	Modes map[string]uint32
	// Dirs are directories that exist besides those of the files here.
	Dirs map[string]bool
	// Extra answers for files that come and go, as the libraries that are loaded.
	Extra func(guest string) (data []byte, ok bool)
	// Status, if set, writes /proc/self/status of a thread, and Stat its stat.
	Status, Stat func(t Task) []byte
	// Tasks lists the threads, the main one first.
	Tasks func() []Task
	// StackStart is where the main thread's stack began, for /proc/self/stat.
	StackStart uint64

	roots    []string                          // host dirs with the files of a version of Android; the first goes before
	synth    map[string]func() ([]byte, error) // guest path -> generator
	custom   map[string][]byte                 // host-injected static files (AddFile)
	shared   bool                              // custom is also held by a Files value; copy before writing
	pid      int
	parent   int
	Others   func() []int         // the other processes, if there can be any
	Tracer   func(tid int) int    // the process that traces a thread, or 0
	State    func(tid int) string // what a thread is doing: "R (running)"
	procName string               // emulated process name (/proc/self/cmdline, status)
	// fallback is consulted before built-in mappings. (content, true, err)
	// supplies/denies a path; (nil, false, nil) falls through. Set by the
	// emulator from Config.FileResolver.
	fallback func(guest string) ([]byte, bool, error)
}

// Mode is the mode of a file that has one of its own.
func (v *VFS) Mode(guest string) (mode uint32, sealed, ok bool) {
	norm := v.normalizeProc(guest)
	if _, there, known := v.Image.Find(norm); known {
		if _, yes := v.onlyNamed(norm); yes {
			if m, ok := v.Sealed[norm]; ok {
				return m, true, true
			}
			return 0o100644, true, true
		} else if !there {
			return 0, false, false
		}
	} else if m, ok := v.Sealed[norm]; ok {
		return m, true, true
	}
	m, ok := v.Modes[norm]
	return m, false, ok
}

// SetFallback installs an override/fallback resolver for guest paths (the host
// app's IOResolver).
func (v *VFS) SetFallback(fn func(guest string) ([]byte, bool, error)) { v.fallback = fn }

// PutFile registers (or replaces) an in-memory file at guest path. Pass nil to
// remove an injected file.
func (v *VFS) PutFile(guest string, data []byte) {
	guest = path.Clean(guest)
	if v.shared {
		v.custom, v.shared = maps.Clone(v.custom), false
	}
	if data == nil {
		delete(v.custom, guest)
		return
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	v.custom[guest] = cp
}

// Files is the set of injected files at one point in time.
type Files struct{ m map[string][]byte }

// Files captures the injected files; SetFiles puts them back. Both are O(1):
// the set is copied when it is next modified.
func (v *VFS) Files() Files {
	v.shared = true
	return Files{v.custom}
}

// SetFiles rewinds the injected files to f.
func (v *VFS) SetFiles(f Files) { v.custom, v.shared = f.m, true }

// New roots the VFS at the directories with the files of one version of Android
// (assets/android/sdk23): a file is that of the first one that has it. ARM64 => lib64. procName is the emulated
// process name reported via /proc/self/*; empty falls back to a default.
func New(roots []string, pid int, procName string) *VFS {
	if procName == "" {
		procName = "com.gonidbg.app"
	}
	v := &VFS{
		roots:    roots,
		pid:      pid,
		parent:   1,
		procName: procName,
		synth:    map[string]func() ([]byte, error){},
		custom:   map[string][]byte{},
		Cores:    8,
		Dirs:     map[string]bool{},
		Sealed:   map[string]uint32{},
		Extra:    func(string) ([]byte, bool) { return nil, false },

		CPUFeatures: "fp asimd evtstrm aes pmull sha1 sha2 crc32",
	}
	v.Tasks = func() []Task { return []Task{{v.pid, v.comm()}} }
	v.registerSynthetic()
	return v
}

// SetPid says which process is looking, and the one it comes from.
func (v *VFS) SetPid(pid, parent int) { v.pid, v.parent = pid, max(1, parent) }

func (v *VFS) state(tid int) string {
	if v.State == nil {
		return "R (running)"
	}
	return v.State(tid)
}

func (v *VFS) tracer(tid int) int {
	if v.Tracer == nil {
		return 0
	}
	return v.Tracer(tid)
}

// Task is a thread of the process.
type Task struct {
	Tid  int
	Name string
}

// task splits the path of what /proc has of a thread other than the main one.
func (v *VFS) task(norm string) (t Task, file string, ok bool) {
	rest, ok := strings.CutPrefix(norm, "/proc/self/task/")
	if !ok {
		return t, "", false
	}
	id, file, _ := strings.Cut(rest, "/")
	for _, t := range v.Tasks() {
		if id == strconv.Itoa(t.Tid) {
			return t, file, true
		}
	}
	return t, "", false
}

// taskFiles are the files of /proc/self/task/<tid>.
var taskFiles = []string{"cmdline", "comm", "maps", "stat", "status"}

func (v *VFS) readTask(norm string) ([]byte, bool) {
	t, file, ok := v.task(norm)
	if !ok {
		return nil, false
	}
	switch file {
	case "comm":
		return []byte(t.Name + "\n"), true
	case "status":
		return v.taskStatus(t), true
	case "stat":
		return v.taskStat(t), true
	case "cmdline", "maps":
		b, err := v.synth["/proc/self/"+file]()
		return b, err == nil
	}
	return nil, false
}

func (v *VFS) taskStatus(t Task) []byte {
	if v.Status != nil {
		return v.Status(t)
	}
	return fmt.Appendf(nil,
		"Name:\t%s\nState:\t%s\nTgid:\t%d\nPid:\t%d\nPPid:\t%d\nTracerPid:\t%d\nUid:\t%[7]d\t%[7]d\t%[7]d\t%[7]d\nGid:\t%[7]d\t%[7]d\t%[7]d\t%[7]d\nThreads:\t%[8]d\n",
		t.Name, v.state(t.Tid), v.pid, t.Tid, v.parent, v.tracer(t.Tid), cmp.Or(v.UID, 10000), len(v.Tasks()))
}

func (v *VFS) taskStat(t Task) []byte {
	if v.Stat != nil {
		return v.Stat(t)
	}
	return fmt.Appendf(nil, "%d (%s) %c %d %d 1 0 -1 4194560 0 0 0 0 10 2 0 0 20 0 %d 0 100 134217728 4096 18446744073709551615 0 0 %d 0 0 0 0 0 0 0 0 0 17 0 0 0 0 0 0\n",
		t.Tid, t.Name, v.state(t.Tid)[0], v.parent, v.pid, len(v.Tasks()), v.StackStart)
}

// normalizeProc canonicalizes /proc/<pid>/... and /proc/self/task/<pid>/...
// aliases onto /proc/self/... so guest probes using getpid() see identical files.
func (v *VFS) normalizeProc(guest string) string {
	guest = path.Clean(guest)
	pidPrefix := "/proc/" + strconv.Itoa(v.pid)
	if guest == pidPrefix {
		return "/proc/self"
	}
	if strings.HasPrefix(guest, pidPrefix+"/") {
		guest = "/proc/self/" + strings.TrimPrefix(guest, pidPrefix+"/")
	}
	taskPrefix := "/proc/self/task/" + strconv.Itoa(v.pid) + "/"
	if strings.HasPrefix(guest, taskPrefix) {
		sub := strings.TrimPrefix(guest, taskPrefix)
		switch sub {
		case "comm", "status", "stat", "maps":
			return "/proc/self/" + sub
		}
	}
	return guest
}

// assetBase is the guest path's final component, usable as a single filename
// under the asset root, or "" if it isn't one.
//
// Guest paths are POSIX, so path.Base only splits on '/' and leaves a '\'
// embedded in the component it returns. filepath.Join on Windows then treats
// that '\' as a separator and cleans the ".." around it away, which walks the
// result out of the asset root entirely — "/system/lib64/..\..\..\Windows\win.ini"
// resolves to a real host file. Reject any separator of either flavour.
func assetBase(guest string) string {
	b := path.Base(guest)
	if b == "." || b == ".." || b == "/" || strings.ContainsAny(b, `/\`) {
		return ""
	}
	return b
}

// guest path -> host asset path. Returns "" if no static mapping.
func (v *VFS) hostPath(guest string) string {
	p := ""
	for _, r := range v.roots {
		if p = hostPathIn(r, path.Clean(guest)); p == "" {
			break
		}
		if _, err := os.Stat(p); err == nil {
			break
		}
	}
	return p
}

func hostPathIn(sdk, guest string) string {
	switch {
	case strings.HasPrefix(guest, "/system/lib64/"),
		strings.HasPrefix(guest, "/vendor/lib64/"),
		strings.HasPrefix(guest, "/system/vendor/lib64/"),
		strings.HasPrefix(guest, "/apex/com.android.runtime/lib64/"):
		if b := assetBase(guest); b != "" {
			return filepath.Join(sdk, "lib64", b)
		}
	case strings.HasPrefix(guest, "/system/lib/"),
		strings.HasPrefix(guest, "/vendor/lib/"),
		strings.HasPrefix(guest, "/system/vendor/lib/"),
		strings.HasPrefix(guest, "/apex/com.android.runtime/lib/"):
		if b := assetBase(guest); b != "" {
			return filepath.Join(sdk, "lib", b)
		}
	case guest == "/dev/__properties__":
		return filepath.Join(sdk, "dev", "__properties__")
	case guest == "/proc/stat":
		return filepath.Join(sdk, "proc", "stat")
	case strings.HasPrefix(guest, "/system/usr/share/zoneinfo/"):
		if b := assetBase(guest); b != "" {
			return filepath.Join(sdk, "system", "usr", "share", "zoneinfo", b)
		}
	}
	return ""
}

// Read returns the bytes backing a guest path, trying Config.FileResolver and
// custom injected files first, then synthetic generators and static assets.
func (v *VFS) Read(guest string) ([]byte, error) {
	clean := path.Clean(guest)
	if v.fallback != nil {
		if data, ok, err := v.fallback(clean); ok {
			return data, err
		}
	}
	if data, ok := v.custom[clean]; ok {
		return data, nil
	}
	norm := v.normalizeProc(clean)
	if gen, ok := v.synth[norm]; ok {
		return gen()
	}
	if data, ok := v.readTask(norm); ok {
		return data, nil
	}
	if data, ok := v.Extra(clean); ok {
		return data, nil
	}
	if hp := v.hostPath(clean); hp != "" && !v.lacks(clean) {
		return os.ReadFile(hp)
	}
	return nil, fmt.Errorf("vfs: no such file: %s", clean)
}

// IsDir reports whether guest names a known virtual directory.
// Size reports whether guest names a file Read would return, and its length.
// It resolves the path exactly as Read does but asks the host for a file's size
// instead of reading it: stat() and access() on a bundled library used to pull
// the whole file (about 1 MB for libc.so) into memory on every call just to
// take its length.
func (v *VFS) Size(guest string) (int64, bool) {
	clean := path.Clean(guest)
	if v.fallback != nil {
		if data, ok, err := v.fallback(clean); ok {
			return int64(len(data)), err == nil
		}
	}
	if data, ok := v.custom[clean]; ok {
		return int64(len(data)), true
	}
	norm := v.normalizeProc(clean)
	if gen, ok := v.synth[norm]; ok {
		data, err := gen() // synthetic files have no size until generated
		return int64(len(data)), err == nil
	}
	if data, ok := v.readTask(norm); ok {
		return int64(len(data)), true
	}
	if data, ok := v.Extra(clean); ok {
		return int64(len(data)), true
	}
	if hp := v.hostPath(clean); hp != "" && !v.lacks(clean) {
		if st, err := os.Stat(hp); err == nil && st.Mode().IsRegular() {
			return st.Size(), true
		}
	}
	return 0, false
}

func (v *VFS) IsDir(guest string) bool {
	norm := v.normalizeProc(guest)
	f, there, known := v.Image.Find(norm)
	if there && f.Dir {
		return true
	}
	switch norm {
	case "/system/lib", "/system/lib64":
		if !known {
			return true
		}
	case "/", "/dev", "/proc", "/proc/self", "/proc/self/fd", "/proc/self/task",
		"/system", "/system/bin", "/system/usr",
		"/system/usr/share", "/system/usr/share/zoneinfo",
		"/data", "/data/local", "/data/local/tmp",
		"/sys", "/sys/devices", "/sys/devices/system", cpuDir:
		return true
	}
	if v.Dirs[norm] {
		return true
	}
	if n, ok := strings.CutPrefix(norm, cpuDir+"/cpu"); ok {
		i, err := strconv.Atoi(n)
		return err == nil && i >= 0 && i < v.Cores && strconv.Itoa(i) == n
	}
	if _, file, ok := v.task(norm); ok && file == "" {
		return true
	}
	prefix := path.Clean(guest)
	if prefix != "/" {
		prefix += "/"
	}
	for k := range v.custom {
		if strings.HasPrefix(k, prefix) {
			return true
		}
	}
	return false
}

// ListDir enumerates entries directly inside a virtual directory.
func (v *VFS) ListDir(guest string) ([]DirEntry, bool) {
	norm := v.normalizeProc(guest)
	seen := map[string]bool{}
	var out []DirEntry
	add := func(name string, isDir bool) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, DirEntry{Name: name, IsDir: isDir})
	}

	switch norm {
	case "/":
		for _, d := range []string{"dev", "proc", "sys", "system", "data"} {
			add(d, true)
		}
	case "/dev":
		for _, f := range []string{"null", "zero", "urandom", "random", "__properties__"} {
			add(f, false)
		}
	case "/proc":
		add("self", true)
		add(strconv.Itoa(v.pid), true)
		if v.Others != nil {
			for _, pid := range v.Others() {
				add(strconv.Itoa(pid), true)
			}
		}
		for _, f := range []string{"cpuinfo", "meminfo", "stat", "uptime", "version"} {
			add(f, false)
		}
	case "/proc/self":
		add("fd", true)
		add("task", true)
		for _, f := range []string{"auxv", "cmdline", "comm", "environ", "maps", "stat", "status"} {
			add(f, false)
		}
	case "/proc/self/task":
		for _, t := range v.Tasks() {
			add(strconv.Itoa(t.Tid), true)
		}
	case "/sys":
		add("devices", true)
	case "/sys/devices":
		add("system", true)
	case "/sys/devices/system":
		add("cpu", true)
	case cpuDir:
		for i := range v.Cores {
			add("cpu"+strconv.Itoa(i), true)
		}
		for _, f := range []string{"online", "possible", "present"} {
			add(f, false)
		}
	case "/system/lib", "/system/lib64":
		if _, _, known := v.Image.Find(norm); known {
			break
		}
		for _, r := range v.roots {
			if ents, err := os.ReadDir(filepath.Join(r, path.Base(norm))); err == nil {
				for _, e := range ents {
					add(e.Name(), e.IsDir())
				}
			}
		}
	}

	if _, file, ok := v.task(norm); ok && file == "" {
		for _, f := range taskFiles {
			add(f, false)
		}
	}

	// Whatever is generated here, listed above or not.
	for k := range v.synth {
		if rest, ok := strings.CutPrefix(k, strings.TrimSuffix(norm, "/")+"/"); ok {
			name, _, deeper := strings.Cut(rest, "/")
			add(name, deeper)
		}
	}
	if norm == "/system" {
		if v.IsDir("/system/lib") {
			add("lib", true)
		}
		add("lib64", true)
		add("usr", true)
	}
	v.Image.list(norm, add)

	for k := range v.Dirs {
		if k != "/" && path.Dir(k) == norm {
			add(path.Base(k), true)
		}
	}

	// Include any custom injected files under this directory.
	clean := path.Clean(guest)
	prefix := clean + "/"
	if clean == "/" {
		prefix = "/"
	}
	for k := range v.custom {
		if strings.HasPrefix(k, prefix) {
			rest := strings.TrimPrefix(k, prefix)
			if i := strings.IndexByte(rest, '/'); i >= 0 {
				add(rest[:i], true)
			} else {
				add(rest, false)
			}
		}
	}

	if len(out) == 0 && !v.IsDir(guest) {
		return nil, false
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, true
}

// Exists reports whether a guest path resolves (for faccessat/stat).
func (v *VFS) Exists(guest string) bool {
	clean := path.Clean(guest)
	if v.fallback != nil {
		if _, ok, err := v.fallback(clean); ok {
			return err == nil
		}
	}
	if _, ok := v.custom[clean]; ok {
		return true
	}
	if v.IsDir(clean) {
		return true
	}
	norm := v.normalizeProc(clean)
	if _, ok := v.synth[norm]; ok {
		return true
	}
	if _, ok := v.readTask(norm); ok {
		return true
	}
	if _, ok := v.Extra(clean); ok {
		return true
	}
	if _, there, known := v.Image.Find(clean); known {
		return there
	}
	if hp := v.hostPath(clean); hp != "" {
		_, err := os.Stat(hp)
		return err == nil
	}
	return false
}

// lacks reports whether the phone is known not to have a file.
func (v *VFS) lacks(clean string) bool {
	_, there, known := v.Image.Find(clean)
	return known && !there
}

func (v *VFS) comm() string {
	comm := v.procName
	if len(comm) > 15 {
		comm = comm[len(comm)-15:]
	}
	return comm
}

const cpuDir = "/sys/devices/system/cpu"

func (v *VFS) coreRange() []byte {
	if v.Cores == 1 {
		return []byte("0\n")
	}
	return fmt.Appendf(nil, "0-%d\n", v.Cores-1)
}

// procStat is the bundled /proc/stat with a line for every core.
func (v *VFS) procStat() ([]byte, error) {
	raw, err := os.ReadFile(v.hostPath("/proc/stat"))
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	cores := 0
	var last string
	for line := range strings.Lines(string(raw)) {
		isCore := strings.HasPrefix(line, "cpu") && !strings.HasPrefix(line, "cpu ")
		if cores > 0 && !isCore { // the first line after the cores
			for ; cores < v.Cores; cores++ {
				_, times, _ := strings.Cut(last, " ")
				fmt.Fprintf(&b, "cpu%d %s", cores, times)
			}
			cores = -1 // written
		}
		if isCore {
			last = line
			if cores++; cores > v.Cores {
				continue
			}
		}
		b.WriteString(line)
	}
	return []byte(b.String()), nil
}

// registerSynthetic installs the /proc, /dev, and /system files bionic and
// common Android native libraries probe.
func (v *VFS) registerSynthetic() {
	v.synth["/proc/self/cmdline"] = func() ([]byte, error) {
		return append([]byte(v.procName), 0), nil
	}
	v.synth["/proc/self/comm"] = func() ([]byte, error) {
		return []byte(v.Tasks()[0].Name + "\n"), nil
	}
	v.synth["/proc/self/status"] = func() ([]byte, error) {
		return v.taskStatus(v.Tasks()[0]), nil
	}
	v.synth["/proc/self/stat"] = func() ([]byte, error) {
		return v.taskStat(v.Tasks()[0]), nil
	}
	v.synth["/proc/self/maps"] = func() ([]byte, error) { return []byte{}, nil }
	for _, f := range []string{"online", "possible", "present"} {
		v.synth[cpuDir+"/"+f] = func() ([]byte, error) { return v.coreRange(), nil }
	}
	v.synth["/proc/stat"] = v.procStat
	v.synth["/proc/self/auxv"] = func() ([]byte, error) { return []byte{}, nil }
	v.synth["/proc/sys/kernel/random/boot_id"] = func() ([]byte, error) {
		return []byte("00000000-0000-0000-0000-000000000000\n"), nil
	}
	v.synth["/proc/version"] = func() ([]byte, error) {
		return []byte("Linux version 4.14.117-gonidbg (android-build@localhost) (Android clang version 9.0.3) #1 SMP PREEMPT\n"), nil
	}
	v.synth["/proc/meminfo"] = func() ([]byte, error) {
		return []byte("MemTotal:        4194304 kB\nMemFree:         2097152 kB\nMemAvailable:    2621440 kB\nBuffers:          131072 kB\nCached:           524288 kB\n"), nil
	}
	v.synth["/proc/cpuinfo"] = func() ([]byte, error) {
		var b strings.Builder
		for i := range v.Cores {
			fmt.Fprintf(&b, "processor\t: %d\nBogoMIPS\t: 38.40\nFeatures\t: %s\nCPU implementer\t: 0x41\nCPU architecture: 8\nCPU variant\t: 0x0\nCPU part\t: 0xd08\nCPU revision\t: 3\n\n", i, v.CPUFeatures)
		}
		b.WriteString("Hardware\t: Qualcomm Technologies, Inc MSM8998\n")
		return []byte(b.String()), nil
	}
	v.synth["/system/build.prop"] = func() ([]byte, error) { return nil, os.ErrNotExist } // SetGen
	v.synth["/dev/null"] = func() ([]byte, error) { return []byte{}, nil }
	v.synth["/dev/zero"] = func() ([]byte, error) { return make([]byte, 4096), nil }
}

// SetMaps installs static /proc/self/maps content.
func (v *VFS) SetMaps(content string) {
	v.synth["/proc/self/maps"] = func() ([]byte, error) { return []byte(content), nil }
}

// SetGen installs a generator for one synthetic file.
func (v *VFS) SetGen(guest string, fn func() []byte) {
	v.synth[guest] = func() ([]byte, error) { return fn(), nil }
}

// ProcessName is the emulated process name.
func (v *VFS) ProcessName() string { return v.procName }

// SetProcessName changes it.
func (v *VFS) SetProcessName(name string) { v.procName = name }

// Comm is the kernel's name for the process.
func (v *VFS) Comm() string { return v.comm() }

// SetMapsGen installs a lazy generator for /proc/self/maps so the map reflects
// live modules and regions without regenerating strings on every allocation.
func (v *VFS) SetMapsGen(fn func() string) {
	v.synth["/proc/self/maps"] = func() ([]byte, error) { return []byte(fn()), nil }
}
