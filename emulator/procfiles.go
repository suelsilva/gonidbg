package emulator

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/suelsilva/gonidbg/internal/vfs"
)

// The files of /proc/self that an application of Android 14 can read and that are not
// the same in every version, with the fields of a kernel of its time (5.15).

func (e *Emulator) setupProcFiles() {
	if !e.android.modern() {
		return
	}
	e.fs.Status, e.fs.Stat = e.procStatus, e.procStat
	for name, text := range map[string]func() string{
		"attr/current": func() string { return e.seContext() + "\x00" },
		"attr/prev":    func() string { return "u:r:zygote:s0\x00" },
		"cgroup":       e.procCgroup,
		"io": func() string {
			return "rchar: 0\nwchar: 0\nsyscr: 0\nsyscw: 0\nread_bytes: 0\nwrite_bytes: 0\ncancelled_write_bytes: 0\n"
		},
		"limits":        e.procLimits,
		"loginuid":      func() string { return "4294967295" },
		"mountinfo":     func() string { return e.procMounts(true) },
		"mounts":        func() string { return e.procMounts(false) },
		"oom_adj":       func() string { return "0\n" },
		"oom_score":     func() string { return "0\n" },
		"oom_score_adj": func() string { return "0\n" },
		"personality":   func() string { return "00000000\n" },
		"smaps":         e.procSmaps,
		"smaps_rollup":  e.procRollup,
		"statm": func() string {
			size, resident := e.memoryPages()
			return fmt.Sprintf("%d %d %d 1 0 %d 0\n", size, resident, resident/2, resident)
		},
		"wchan":   func() string { return "0" },
		"syscall": func() string { return "running\n" },
		"sched": func() string {
			return fmt.Sprintf("%s (%d, #threads: %d)\n", e.kctx.NameOf(e.kctx.Pid), e.kctx.Pid, len(e.fs.Tasks()))
		},
	} {
		e.fs.SetGen("/proc/self/"+name, func() []byte { return []byte(text()) })
	}
	e.fs.SetGen("/proc/meminfo", procMeminfo)
	e.fs.SetGen("/proc/sys/kernel/random/uuid", func() []byte {
		b := make([]byte, 16)
		e.kctx.Random(b)
		return []byte(uuidOf(b) + "\n")
	})
}

// procMeminfo is of a device with 4 GiB, as /proc/meminfo of the other version.
func procMeminfo() []byte {
	var b []byte
	for _, f := range []struct {
		name string
		kb   int
	}{{"MemTotal", 4194304}, {"MemFree", 2097152}, {"MemAvailable", 2621440}, {"Buffers", 131072}, {"Cached", 524288}, {"SwapCached", 0}, {"Active", 700000}, {"Inactive", 600000},
		{"Active(anon)", 400000}, {"Inactive(anon)", 200000}, {"Active(file)", 300000}, {"Inactive(file)", 400000}, {"Unevictable", 20000}, {"Mlocked", 20000}, {"SwapTotal", 0}, {"SwapFree", 0},
		{"Dirty", 100}, {"Writeback", 0}, {"AnonPages", 600000}, {"Mapped", 400000}, {"Shmem", 10000}, {"KReclaimable", 80000}, {"Slab", 200000}, {"SReclaimable", 60000}, {"SUnreclaim", 140000},
		{"KernelStack", 30000}, {"PageTables", 50000}, {"NFS_Unstable", 0}, {"Bounce", 0}, {"WritebackTmp", 0}, {"CommitLimit", 2097152}, {"Committed_AS", 9000000}, {"VmallocTotal", 262930368},
		{"VmallocUsed", 80000}, {"VmallocChunk", 0}, {"Percpu", 8000}, {"AnonHugePages", 0}, {"ShmemHugePages", 0}, {"ShmemPmdMapped", 0}, {"FileHugePages", 0}, {"FilePmdMapped", 0}, {"CmaTotal", 0}, {"CmaFree", 0}} {
		b = fmt.Appendf(b, "%-15s %8d kB\n", f.name+":", f.kb)
	}
	return b
}

// seContext is the domain of the process. The categories are its user's.
func (e *Emulator) seContext() string {
	domain := "untrusted_app"
	switch target := e.vm.App().TargetSDK; {
	case target == 0, target >= 34:
	case target >= 32:
		domain = "untrusted_app_32"
	case target >= 30:
		domain = "untrusted_app_30"
	case target >= 29:
		domain = "untrusted_app_29"
	case target >= 28:
		domain = "untrusted_app_27" // which includes it
	case target >= 26:
		domain = "untrusted_app_27"
	default:
		domain = "untrusted_app_25"
	}
	app := e.kctx.User() - 10000
	return fmt.Sprintf("u:r:%s:s0:c%d,c%d,c512,c768", domain, app&0xff, 256+app>>8&0xff)
}

func (e *Emulator) procCgroup() string {
	apps := ""
	if e.android.api >= 36 { // which has the system's apart
		apps = "/apps"
	}
	return fmt.Sprintf("3:cpuset:/top-app\n2:cpu:/top-app\n1:blkio:/\n0::%s/uid_%d/pid_%d\n", apps, e.kctx.User(), e.kctx.Pid)
}

func (e *Emulator) procLimits() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%-25s %-20s %-20s %-10s\n", "Limit", "Soft Limit", "Hard Limit", "Units")
	for _, l := range []struct {
		name, unit string
		number     uint64
	}{{"Max cpu time", "seconds", 0}, {"Max file size", "bytes", 1}, {"Max data size", "bytes", 2}, {"Max stack size", "bytes", 3}, {"Max core file size", "bytes", 4},
		{"Max resident set", "bytes", 5}, {"Max processes", "processes", 6}, {"Max open files", "files", 7}, {"Max locked memory", "bytes", 8}, {"Max address space", "bytes", 9},
		{"Max file locks", "locks", 10}, {"Max pending signals", "signals", 11}, {"Max msgqueue size", "bytes", 12}, {"Max nice priority", "", 13}, {"Max realtime priority", "", 14}, {"Max realtime timeout", "us", 15}} {
		soft, hard := e.kctx.Limit(l.number)
		show := func(v uint64) string {
			if v == ^uint64(0) {
				return "unlimited"
			}
			return fmt.Sprint(v)
		}
		fmt.Fprintf(&b, "%-25s %-20s %-20s %-10s\n", l.name, show(soft), show(hard), l.unit)
	}
	return b.String()
}

// mounts are those that every device has. Without an owner all have numbers of their own,
// and with one those on a disk have that of their part of it.
func (e *Emulator) mounts() []mount {
	if e.mounted != nil {
		return e.mounted
	}
	data := "rw,seclabel,nosuid,nodev,noatime"
	if e.kctx.FileSystem("/data") == "f2fs" {
		data = "rw,lazytime,seclabel,nosuid,nodev,noatime,background_gc=on,nogc_merge,discard,user_xattr,inline_xattr,acl,inline_data,inline_dentry,flush_merge,extent_cache,mode=adaptive,active_logs=6,reserve_root=32768,resuid=0,resgid=1065,inlinecrypt,alloc_mode=default,checkpoint_merge,fsync_mode=nobarrier"
	}
	readOnly := func(at string) string {
		if e.kctx.FileSystem(at) == "erofs" {
			return "ro,seclabel,relatime,user_xattr,acl,cache_strategy=readaround"
		}
		return "ro,seclabel,relatime"
	}
	all := []mount{
		{dev: "/dev/block/dm-0", at: "/", typ: e.kctx.FileSystem("/"), options: readOnly("/")},
		{dev: "tmpfs", at: "/dev", typ: "tmpfs", options: "rw,seclabel,nosuid,relatime,mode=755"},
		{dev: "devpts", at: "/dev/pts", typ: "devpts", options: "rw,seclabel,relatime,mode=600,ptmxmode=000"},
		{dev: "proc", at: "/proc", typ: "proc", options: "rw,relatime,gid=3009,hidepid=invisible"},
		{dev: "sysfs", at: "/sys", typ: "sysfs", options: "rw,seclabel,relatime"},
		{dev: "selinuxfs", at: "/sys/fs/selinux", typ: "selinuxfs", options: "rw,relatime"},
		{dev: "/dev/block/dm-1", at: "/vendor", typ: e.kctx.FileSystem("/vendor"), options: readOnly("/vendor")},
		{dev: "tmpfs", at: "/apex", typ: "tmpfs", options: "rw,seclabel,nosuid,nodev,noexec,relatime,mode=755"},
		{dev: "/dev/block/loop1", at: "/apex/com.android.runtime", typ: "ext4", options: "ro,dirsync,seclabel,nodev,noatime"},
		{dev: "/dev/block/loop2", at: "/apex/com.android.art", typ: "ext4", options: "ro,dirsync,seclabel,nodev,noatime"},
		{dev: "/dev/block/loop3", at: "/apex/com.android.tzdata", typ: "ext4", options: "ro,dirsync,seclabel,nodev,noatime"},
		{dev: "/dev/block/dm-2", at: "/data", typ: e.kctx.FileSystem("/data"), options: data},
		{dev: "tmpfs", at: "/storage", typ: "tmpfs", options: "rw,seclabel,relatime,mode=755,gid=1000"},
		{dev: "/dev/fuse", at: "/storage/emulated", typ: "fuse", options: "rw,lazytime,nosuid,nodev,noexec,noatime,user_id=0,group_id=0,allow_other"},
	}
	for i := range all {
		m := &all[i]
		m.minor = uint64(20 + i)
		var n uint64
		if e.cfg.Unit == "" {
			continue
		} else if _, err := fmt.Sscanf(m.dev, "/dev/block/dm-%d", &n); err == nil {
			m.major, m.minor = 254, n
		} else if _, err := fmt.Sscanf(m.dev, "/dev/block/loop%d", &n); err == nil {
			m.major, m.minor = 7, 8*n
		}
	}
	e.mounted = all
	return all
}

func (e *Emulator) procMounts(info bool) string {
	var b strings.Builder
	for i, m := range e.mounts() {
		if info {
			fmt.Fprintf(&b, "%d %d %d:%d / %s %s - %s %s %s\n", 100+i, 99+min(i, 1), m.major, m.minor, m.at, m.options, m.typ, m.dev, m.options)
		} else {
			fmt.Fprintf(&b, "%s %s %s %s 0 0\n", m.dev, m.at, m.typ, m.options)
		}
	}
	return b.String()
}

// memoryPages is the size of the address space, and how much of it counts as resident.
func (e *Emulator) memoryPages() (size, resident uint64) {
	for _, m := range e.mapEntries() {
		size += (m.hi - m.lo) >> 12
		if m.perms != "---p" {
			resident += (m.hi - m.lo) >> 12
		}
	}
	return size, resident
}

// threadState is how /proc says what a thread of the process in place is doing.
func (e *Emulator) threadState(tid int) string {
	switch t := e.kctx.TraceeOf(tid); {
	case t != nil && t.Stopped:
		return "t (tracing stop)"
	case e.kctx.Stopped():
		return "T (stopped)"
	case tid == e.kctx.ThreadID():
		return "R (running)"
	}
	return "S (sleeping)"
}

func (e *Emulator) procStatus(t vfs.Task) []byte {
	size, resident := e.memoryPages()
	s := e.kctx.SignalSets(t.Tid)
	var groups strings.Builder
	for _, g := range e.kctx.Groups {
		fmt.Fprintf(&groups, "%d ", g)
	}
	state := e.threadState(t.Tid)
	kthread := ""
	if e.kernelSince(6, 6, 66) {
		kthread = "Kthread:\t0\n"
	}
	kb := func(name string, pages uint64) string { return fmt.Sprintf("%s:\t%8d kB\n", name, pages*4) }
	id := fmt.Sprintf("%d\t%[1]d\t%[1]d\t%[1]d", e.kctx.User())
	b := fmt.Appendf(nil, "Name:\t%s\nUmask:\t0077\nState:\t%s\nTgid:\t%d\nNgid:\t0\nPid:\t%d\nPPid:\t%d\nTracerPid:\t%d\nUid:\t%s\nGid:\t%s\nFDSize:\t128\nGroups:\t%s\n%s",
		t.Name, state, e.kctx.Pid, t.Tid, e.kctx.ParentPid, e.kctx.TracerOf(t.Tid), id, id, groups.String(), kthread)
	for _, line := range []string{kb("VmPeak", size), kb("VmSize", size), kb("VmLck", 0), kb("VmPin", 0), kb("VmHWM", resident), kb("VmRSS", resident), kb("RssAnon", resident/2),
		kb("RssFile", resident-resident/2), kb("RssShmem", 0), kb("VmData", resident), kb("VmStk", 2048), kb("VmExe", 8), kb("VmLib", resident/2), kb("VmPTE", size/512+1), kb("VmSwap", 0)} {
		b = append(b, line...)
	}
	b = fmt.Appendf(b, "CoreDumping:\t0\nTHP_enabled:\t1\nThreads:\t%d\nSigQ:\t0/29000\nSigPnd:\t%016x\nShdPnd:\t%016x\nSigBlk:\t%016x\nSigIgn:\t%016x\nSigCgt:\t%016x\n",
		len(e.fs.Tasks()), s.Pending, s.Shared, s.Blocked, s.Ignored, s.Caught)
	for _, set := range []string{"Inh", "Prm", "Eff", "Bnd", "Amb"} {
		b = fmt.Appendf(b, "Cap%s:\t%016x\n", set, 0)
	}
	cores := e.kctx.Affinity(t.Tid)
	b = append(b, "NoNewPrivs:\t0\nSeccomp:\t2\nSeccomp_filters:\t1\nSpeculation_Store_Bypass:\tthread vulnerable\nSpeculationIndirectBranch:\tunknown\n"...)
	return fmt.Appendf(b, "Cpus_allowed:\t%0*x\nCpus_allowed_list:\t%s\nMems_allowed:\t1\nMems_allowed_list:\t0\nvoluntary_ctxt_switches:\t150\nnonvoluntary_ctxt_switches:\t40\n", (e.fs.Cores+3)/4, cores, coreList(cores))
}

// kernelSince reports whether the device's kernel is of that version or later.
func (e *Emulator) kernelSince(want ...int) bool {
	d := e.cfg.Device
	if d == nil {
		return false
	}
	release, _, _ := strings.Cut(d.KernelRelease, "-")
	var have []int
	for _, p := range strings.Split(release, ".") {
		n, _ := strconv.Atoi(p)
		have = append(have, n)
	}
	return slices.Compare(have, want) >= 0
}

// coreList is a mask as Linux writes it: 0-3,7.
func coreList(mask uint32) string {
	var parts []string
	for from := 0; from < 32; from++ {
		if mask>>from&1 == 0 {
			continue
		}
		to := from
		for to < 31 && mask>>(to+1)&1 != 0 {
			to++
		}
		if to == from {
			parts = append(parts, strconv.Itoa(from))
		} else {
			parts = append(parts, fmt.Sprintf("%d-%d", from, to))
		}
		from = to
	}
	return strings.Join(parts, ",")
}

func (e *Emulator) procStat(t vfs.Task) []byte {
	size, resident := e.memoryPages()
	state := e.threadState(t.Tid)[0]
	return fmt.Appendf(nil, "%d (%s) %c %d %d 0 0 -1 1077936448 2000 0 20 0 10 2 0 0 20 0 %d 0 %d %d %d 18446744073709551615 0 0 %d 0 0 0 4612 1 1073775864 0 0 0 17 0 0 0 0 0 0 0 0 0 0 0 0 0 0\n",
		t.Tid, t.Name, state, e.kctx.ParentPid, e.kctx.ParentPid, len(e.fs.Tasks()), int64(e.kctx.Uptime.Seconds()*100), size<<12, resident, e.fs.StackStart)
}

const smapsBlock = "Size:           %8d kB\nKernelPageSize:        4 kB\nMMUPageSize:           4 kB\nRss:            %8d kB\nPss:            %8d kB\nShared_Clean:          0 kB\nShared_Dirty:          0 kB\n" +
	"Private_Clean:  %8d kB\nPrivate_Dirty:  %8d kB\nReferenced:     %8d kB\nAnonymous:      %8d kB\nLazyFree:              0 kB\nAnonHugePages:         0 kB\nShmemPmdMapped:        0 kB\nFilePmdMapped:         0 kB\n" +
	"Shared_Hugetlb:        0 kB\nPrivate_Hugetlb:       0 kB\nSwap:                  0 kB\nSwapPss:               0 kB\nLocked:                0 kB\n"

func (e *Emulator) procSmaps() string {
	var b strings.Builder
	for _, m := range e.mapEntries() {
		size := (m.hi - m.lo) >> 10
		clean, dirty := size, uint64(0)
		if m.perms[1] == 'w' {
			clean, dirty = 0, size
		}
		flags := ""
		for i, f := range []string{"rd ", "wr ", "ex "} {
			if m.perms[i] != '-' {
				flags += f
			}
		}
		b.WriteString(m.String())
		fmt.Fprintf(&b, smapsBlock+"THPeligible:    0\nVmFlags: %smr mw me \n", size, size, size, clean, dirty, size, dirty, flags)
	}
	return b.String()
}

func (e *Emulator) procRollup() string {
	all := e.mapEntries()
	var size, dirty uint64
	for _, m := range all {
		size += (m.hi - m.lo) >> 10
		if m.perms[1] == 'w' {
			dirty += (m.hi - m.lo) >> 10
		}
	}
	_, block, _ := strings.Cut(smapsBlock, "MMUPageSize:           4 kB\n")
	return fmt.Sprintf("%08x-%08x ---p 00000000 00:00 0                                  [rollup]\n", all[0].lo, all[len(all)-1].hi) +
		fmt.Sprintf(block, size, size, size-dirty, dirty, size, dirty)
}
