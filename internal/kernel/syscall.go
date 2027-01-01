// Package kernel emulates the Linux ARM64 syscall interface reached via the
// SVC instruction. The CPU backend's interrupt hook calls Dispatch, which
// reads x8 (syscall number) + x0..x5 (args) and writes the result back to x0 —
// exactly what unidbg's ARM64SyscallHandler does.
package kernel

import (
	"cmp"
	crand "crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"iter"
	"maps"
	"math"
	"math/rand/v2"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/suelsilva/gonidbg/internal/emu"
	"github.com/suelsilva/gonidbg/internal/memory"
	"github.com/suelsilva/gonidbg/internal/vfs"
)

// BrkBase is the guest program-break heap origin (clear of modules/mmap arena).
const BrkBase = 0x30000000

// AArch64 syscall numbers (asm-generic unistd).
const (
	SYS_getcwd            = 17
	SYS_eventfd2          = 19
	SYS_epoll_create1     = 20
	SYS_epoll_ctl         = 21
	SYS_epoll_pwait       = 22
	SYS_dup               = 23
	SYS_dup3              = 24
	SYS_fcntl             = 25
	SYS_ioctl             = 29
	SYS_mkdirat           = 34
	SYS_unlinkat          = 35
	SYS_renameat          = 38
	SYS_statfs            = 43
	SYS_fstatfs           = 44
	SYS_ftruncate         = 46
	SYS_faccessat         = 48
	SYS_openat            = 56
	SYS_close             = 57
	SYS_pipe2             = 59
	SYS_getdents64        = 61
	SYS_lseek             = 62
	SYS_read              = 63
	SYS_write             = 64
	SYS_readv             = 65
	SYS_writev            = 66
	SYS_pread64           = 67
	SYS_pwrite64          = 68
	SYS_pselect6          = 72
	SYS_ppoll             = 73
	SYS_readlinkat        = 78
	SYS_newfstatat        = 79
	SYS_fstat             = 80
	SYS_fsync             = 82
	SYS_fdatasync         = 83
	SYS_exit              = 93
	SYS_exit_group        = 94
	SYS_set_tid_address   = 96
	SYS_futex             = 98
	SYS_set_robust_list   = 99
	SYS_nanosleep         = 101
	SYS_clock_gettime     = 113
	SYS_clock_getres      = 114
	SYS_clock_nanosleep   = 115
	SYS_ptrace            = 117
	SYS_sched_getaffinity = 123
	SYS_sched_yield       = 124
	SYS_kill              = 129
	SYS_sigaltstack       = 132
	SYS_tkill             = 130
	SYS_tgkill            = 131
	SYS_rt_sigaction      = 134
	SYS_rt_sigprocmask    = 135
	SYS_rt_sigpending     = 136
	SYS_rt_sigtimedwait   = 137
	SYS_rt_sigreturn      = 139
	SYS_getresuid         = 148
	SYS_getresgid         = 150
	SYS_times             = 153
	SYS_getpgid           = 155
	SYS_getsid            = 156
	SYS_uname             = 160
	SYS_getrusage         = 165
	SYS_prctl             = 167
	SYS_getcpu            = 168
	SYS_gettimeofday      = 169
	SYS_getpid            = 172
	SYS_getppid           = 173
	SYS_getuid            = 174
	SYS_geteuid           = 175
	SYS_getgid            = 176
	SYS_getegid           = 177
	SYS_gettid            = 178
	SYS_sysinfo           = 179
	SYS_socket            = 198
	SYS_bind              = 200
	SYS_connect           = 203
	SYS_getsockname       = 204
	SYS_sendto            = 206
	SYS_recvfrom          = 207
	SYS_setsockopt        = 208
	SYS_getsockopt        = 209
	SYS_brk               = 214
	SYS_munmap            = 215
	SYS_mremap            = 216
	SYS_clone             = 220
	SYS_mmap              = 222
	SYS_mprotect          = 226
	SYS_madvise           = 233
	SYS_prlimit64         = 261
	SYS_renameat2         = 276
	SYS_getrandom         = 278
	SYS_statx             = 291
)

// errno values (negated on return per Linux convention).
const (
	EPERM   = 1
	ENOENT  = 2
	ESRCH   = 3
	EBADF   = 9
	EAGAIN  = 11
	ENOMEM  = 12
	EACCES  = 13
	EFAULT  = 14
	EEXIST  = 17
	ENODEV  = 19
	ENOTDIR = 20
	EISDIR  = 21
	EINVAL  = 22
	ENOTTY  = 25
	E2BIG   = 7
	EROFS   = 30
	EIO     = 5
	ENOSPC  = 28
	ENXIO   = 6
	ENODATA = 61
	ELOOP   = 40
	EFBIG   = 27
	ESPIPE  = 29
	EPIPE   = 32
	ERANGE  = 34
	ENOSYS  = 38

	ENOTEMPTY = 39
	EMFILE    = 24
	EBUSY     = 16
	EDEADLK   = 35
	EOVERFLOW = 75
	ENOBUFS   = 105

	ENOTSOCK        = 88
	EDESTADDRREQ    = 89
	EMSGSIZE        = 90
	EPROTOTYPE      = 91
	ENOPROTOOPT     = 92
	EPROTONOSUPPORT = 93
	ESOCKTNOSUPPORT = 94
	EOPNOTSUPP      = 95
	EAFNOSUPPORT    = 97
	EADDRINUSE      = 98
	EADDRNOTAVAIL   = 99
	ENETUNREACH     = 101
	ECONNRESET      = 104
	EISCONN         = 106
	ENOTCONN        = 107
	ETIMEDOUT       = 110
	ECONNREFUSED    = 111
	EHOSTUNREACH    = 113
	EALREADY        = 114
	EINPROGRESS     = 115
	EDOM            = 33
	ECHILD          = 10
	EINTR           = 4
)

// AppUID is the uid and gid the guest runs as, u0_a0, unless Context.UID says another.
const AppUID = 10000

// User is the uid and gid the guest runs as.
func (c *Context) User() uint32 {
	if c.UID != 0 {
		return c.UID
	}
	return AppUID
}

const oCLOEXEC = 0x80000

// maxRWLen is Linux's MAX_RW_COUNT.
const maxRWLen = 0x7ffff000

const atFDCWD = -100

// file kinds in the open-file table.
const (
	fkNormal = iota
	fkNull
	fkZero
	fkRandom
	fkDir
	fkPipeR
	fkPipeW
	fkEvent
	fkEpoll
	fkTimer
	fkSignal
	fkSocket
	fkTaskName
	fkPipeRW // a named pipe, open for both
	fkInotify
	fkBinder
	fkPidfd
	fkMem // /proc/self/mem
)

// Context is the state a syscall handler operates on.
type Context struct {
	Process // the one that runs
	B       emu.Backend
	VFS     *vfs.VFS
	Tid     int // active thread id (0 = Pid)
	Verbose bool
	Strace  io.Writer // optional clean strace logger (independent of Verbose)
	// Epoch, if non-zero, pins gettimeofday/clock_gettime to this fixed Unix time
	// (seconds) instead of the host clock — for deterministic, reproducible runs.
	// Only AdvanceClock moves it.
	Epoch int64
	// RandSeed, if non-zero, pins getrandom (and /dev/urandom) to a ChaCha8
	// stream seeded with it instead of host entropy.
	RandSeed int64

	// Release and Version are what uname says of the kernel; empty, the usual.
	Release, Version string
	// Cores is how many the processor has, up to 8; 0, those 8.
	Cores int
	// Storage is what the device is sold with, in bytes, and FileSystems the types of those
	// of its partitions, by where they are: "/", "/vendor" and "/data".
	Storage     uint64
	FileSystems map[string]string
	// MemTotal and MemFree are the memory of the machine, in bytes; 0, 4 and 2 GiB.
	MemTotal, MemFree uint64
	// Usage, if not nil, is what is in use at the moment.
	Usage func() Usage
	// Uptime is how long the device had been up when the emulator booted.
	Uptime time.Duration
	Arm32  bool // the guest is 32-bit code
	HasBTI bool // the processor looks at where indirect branches go (PROT_BTI)
	// HasThread reports whether tid is a live thread other than the main one.
	HasThread func(tid int) bool
	// Threads are those of the process that runs, but for the running one.
	Threads func() []int

	// View is the policy on files: an error number for what the application may not do.
	// nil: it may do anything.
	View func(p string, how Access) int64
	// HidesLinks reports whether the interfaces themselves are kept from the program,
	// and only their addresses told, as from applications for Android 11 and later.
	HidesLinks func() bool
	// Places tells where a file is and since when; nil: all are in one place, and date from
	// when the device was turned on.
	Places func(p string) Place
	// UID is the user of the application, if it is not AppUID.
	UID uint32
	// Link is how the phone is in the Internet; nil: Wi-Fi.
	Link *Link
	// Limits are the resource limits that are not the kernel's defaults, soft and hard.
	Limits map[uint64][2]uint64
	// Groups are the supplementary groups.
	Groups []uint32
	// Sandboxed: a filter of system calls is in force, as for every application since
	// Android 8. Only told, not done.
	Sandboxed bool

	// Services are those of the system that /dev/binder leads to, by name. AndroidAPI is the
	// level of Android, which says how they are asked.
	Services   map[string]Service
	AndroidAPI int

	// Net is what the sockets reach. nil: there is no network, not even inside.
	Net *Network

	// Skipped is the time the scheduler jumped over, for timers.
	Skipped func() time.Duration

	// Enter makes another process the one that runs, with its memory.
	Enter func(*Process)
	// Exec says what a program that execve is to run does, if it knows.
	Exec func(*Command) bool

	slot    *Process                    // where the process that runs is kept while others do
	others  []*Process                  // all of them; what slot has is old
	tracees map[int]*Tracee             // threads that ptrace traces, by tid
	pipeSeq map[int]uint64              // writes to each pipe or socket queue
	peeking bool                        // Poll is only looking
	modes   map[uint64]uint32           // chmod, by inode
	times   map[uint64][2]time.Duration // access and modification, by inode
	sched   map[int]schedState          // by tid
	spins   int                         // reads of a pinned clock, with no other call between them

	booted time.Time     // host time the emulator booted, for the clocks that count from there
	slept  time.Duration // sleeps added to a pinned clock (AdvanceClock)

	pipes      map[int][]byte
	controls   map[int]*sideband // what goes along with the messages of those
	with       *attachment       // what the call that sends now sends along
	came       arrival           // and what came along with what one receives now
	locks      []fileLock
	whole      []wholeLock      // flock's
	nowhere    *emu.SharedPage  // what is mapped after the end of a file
	lockWaits  map[int]fileLock // what each process waits for, by pid
	filters    map[int]*filter  // seccomp's, by tid
	strict     map[int]bool     // those that only read, write and end, by tid
	nextPipeID int
	nextPort   int                  // the last one given to a socket
	wake       chan struct{}        // told when something happens outside
	nextOrphan int                  // numbers orphanPrefix keys
	wfiles     map[string][]byte    // writable in-memory FS overlay
	shared     map[string]filePages // what is mapped of those with MAP_SHARED
	deleted    map[string]bool      // unlinked paths
	dirs       map[string]bool      // directories created via mkdirat
	links      map[string]string    // symbolic links
	fifos      map[string]int       // named pipes: their pipeID, and negative, the sockets with a path
	xattrs     map[string]map[string]string
	watching   bool           // there has been an inotify descriptor
	cookies    uint32         // of renames, for inotify
	unimpl     map[uint64]int // counts of unimplemented syscall numbers hit, in the guest's numbering
	names      map[int]string // by tid, set with prctl
	rng        *rand.ChaCha8  // pinned getrandom stream; nil unless RandSeed is set
}

// UnimplementedHits returns a copy of unimplemented syscall numbers and hit counts.
func (c *Context) UnimplementedHits() map[uint64]int {
	out := make(map[uint64]int, len(c.unimpl))
	for k, v := range c.unimpl {
		out[k] = v
	}
	return out
}

func (c *Context) randRead(buf []byte) error {
	if c.RandSeed == 0 {
		_, err := crand.Read(buf)
		return err
	}
	if c.rng == nil {
		var seed [32]byte
		binary.LittleEndian.PutUint64(seed[:], uint64(c.RandSeed))
		c.rng = rand.NewChaCha8(seed)
	}
	_, err := c.rng.Read(buf)
	return err
}

type openFile struct {
	path      string
	data      []byte // read-only snapshot (VFS files)
	pos       int64
	flags     uint32
	kind      int
	pipeID    int
	eventVal  uint64
	epoll     []epollItem // fkEpoll; replaced, never modified in place
	ashSize   int64       // /dev/ashmem
	ashTaken  int         // what ASHMEM_SET_PROT_MASK took from it, of PROT_*
	ashName   string
	seq       uint64     // fkEvent: writes
	semaphore bool       // fkEvent: a read takes one
	timer     timer      // fkTimer
	sigmask   uint64     // fkSignal
	peerPipe  int        // fkSocket: the queue it writes; pipeID is the one it reads
	sock      *netSocket // fkSocket: one of the Internet, or a Unix one that is not of a pair
	netlink   bool       // fkSocket: the kernel is the peer (netlink.go)
	sockType  int
	shutRd    bool
	shutWr    bool
	alone     bool         // fkPipeR: nobody has opened a named pipe to write yet
	inotify   inotifyState // fkInotify
	binder    *binderFile  // fkBinder
	writable  bool         // backed by Context.wfiles[path]
	// unlinkedFrom is the path this file had before it was unlinked while open
	// (path is then an orphanPrefix key).
	unlinkedFrom string

	passCred bool  // fkSocket: it is told who sends
	peer     ucred // fkSocket: who made the other end; of one that listens, who has it listen
}

// name is the path to show for f (readlink on /proc/self/fd, strace).
func (f *openFile) name() string {
	if f.unlinkedFrom != "" {
		return f.unlinkedFrom + " (deleted)"
	}
	return f.path
}

func (c *Context) fdTable() map[int32]*openFile {
	if c.files == nil {
		c.files = map[int32]*openFile{}
	}
	return c.files
}

// allocFd gives of the lowest free descriptor, as POSIX has it.
func (c *Context) allocFd(of *openFile) int32 {
	t := c.fdTable()
	fd := int32(3)
	for t[fd] != nil {
		fd++
	}
	t[fd] = of
	return fd
}

// State is the mutable per-run kernel state captured by Snapshot and rewound by Restore.
type State struct {
	slept      time.Duration
	process    Process
	others     []*Process
	slot       int // the place of process in those, or -1
	tracees    map[int]*Tracee
	pipes      map[int][]byte
	controls   map[int]*sideband
	locks      []fileLock
	whole      []wholeLock
	lockWaits  map[int]fileLock
	filters    map[int]*filter
	strict     map[int]bool
	nextPipeID int
	nextPort   int
	nextOrphan int
	wfiles     map[string][]byte
	shared     map[string]filePages
	deleted    map[string]bool
	dirs       map[string]bool
	names      map[int]string
	pipeSeq    map[int]uint64
	modes      map[uint64]uint32
	times      map[uint64][2]time.Duration
	sched      map[int]schedState
	links      map[string]string
	fifos      map[string]int
	xattrs     map[string]map[string]string
	watching   bool
	rng        []byte
}

// Snapshot deep-copies the mutable kernel state.
func (c *Context) Snapshot() State {
	st := State{
		slept:      c.slept,
		nextPipeID: c.nextPipeID,
		nextPort:   c.nextPort,
		nextOrphan: c.nextOrphan,
		pipes:      copyPipes(c.pipes),
		wfiles:     copyWfiles(c.wfiles),
		shared:     copyShared(c.shared),
		deleted:    copyBoolMap(c.deleted),
		dirs:       copyBoolMap(c.dirs),
		names:      copyMap(c.names),
		tracees:    copyTracees(c.tracees),
		pipeSeq:    copyMap(c.pipeSeq),
		modes:      copyMap(c.modes),
		times:      copyMap(c.times),
		sched:      copyMap(c.sched),
		links:      copyMap(c.links),
		fifos:      copyMap(c.fifos),
		xattrs:     copyMap(c.xattrs),
		watching:   c.watching,
		lockWaits:  copyMap(c.lockWaits),
		filters:    copyMap(c.filters),
		strict:     copyMap(c.strict),
	}
	files := fileCopier{}
	st.process, st.others, st.slot = copyProcesses(&c.Process, c.others, slices.Index(c.others, c.slot), files)
	st.controls, st.locks, st.whole = files.controls(c.controls), files.locks(c.locks), files.whole(c.whole)
	if c.rng != nil {
		st.rng, _ = c.rng.MarshalBinary()
	}
	return st
}

// BrkTop returns the page-aligned top of the currently mapped program break.
func (c *Context) BrkTop() uint64 { return brkTopOf(c.brkCur) }

func brkTopOf(brkCur uint64) uint64 {
	if brkCur > BrkBase {
		return pageUp(brkCur)
	}
	return BrkBase
}

// Restore rewinds the mutable kernel state to a prior Snapshot.
func (c *Context) Restore(st State) {
	if cur, tgt := c.BrkTop(), brkTopOf(st.process.brkCur); cur > tgt {
		_ = c.B.MemUnmap(tgt, cur-tgt)
	}
	c.slept = st.slept
	c.nextPipeID, c.nextPort = st.nextPipeID, st.nextPort
	c.nextOrphan = st.nextOrphan
	old, mem, touched := slices.Collect(c.allFiles()), c.Mem, c.CodeTouched
	files := fileCopier{}
	c.Process, c.others, _ = copyProcesses(&st.process, st.others, st.slot, files)
	c.controls, c.locks, c.whole = files.controls(st.controls), files.locks(st.locks), files.whole(st.whole)
	c.lockWaits, c.filters, c.strict = copyMap(st.lockWaits), copyMap(st.filters), copyMap(st.strict)
	c.with, c.came = nil, arrival{}
	for key := range c.shared {
		c.extent(key)
	}
	c.Mem, c.CodeTouched, c.slot = mem, touched, nil
	if st.slot >= 0 {
		c.slot = c.others[st.slot]
	}
	keepOutsides(old, c.allFiles())
	c.pipes = copyPipes(st.pipes)
	c.wfiles, c.shared = copyWfiles(st.wfiles), copyShared(st.shared)
	c.deleted = copyBoolMap(st.deleted)
	c.dirs = copyBoolMap(st.dirs)
	c.names, c.tracees = copyMap(st.names), copyTracees(st.tracees)
	c.pipeSeq = copyMap(st.pipeSeq)
	c.modes, c.times, c.sched = copyMap(st.modes), copyMap(st.times), copyMap(st.sched)
	c.links, c.fifos, c.xattrs, c.watching = copyMap(st.links), copyMap(st.fifos), copyMap(st.xattrs), st.watching
	switch {
	case st.rng != nil && c.rng != nil:
		_ = c.rng.UnmarshalBinary(st.rng)
	case st.rng != nil && c.rng == nil:
		var seed [32]byte
		c.rng = rand.NewChaCha8(seed)
		_ = c.rng.UnmarshalBinary(st.rng)
	case st.rng == nil:
		c.rng = nil
	}
}

// copyProcesses copies all of them, and first the one that runs, which is at slot of the
// others.
func copyProcesses(running *Process, others []*Process, slot int, files fileCopier) (Process, []*Process, int) {
	one := func(p *Process) Process {
		q := *p
		q.files, q.cloexec, q.sig = files.table(p.files), copyMap(p.cloexec), p.sig.clone()
		q.prctl, q.timers, q.limits = copyMap(p.prctl), copyMap(p.timers), copyMap(p.limits)
		return q
	}
	first := one(running)
	list := make([]*Process, len(others))
	for i, p := range others {
		if i == slot {
			list[i] = &Process{}
			continue
		}
		q := one(p)
		list[i] = &q
	}
	return first, list, slot
}

func copyPipes(in map[int][]byte) map[int][]byte {
	if in == nil {
		return nil
	}
	out := make(map[int][]byte, len(in))
	for k, v := range in {
		out[k] = append([]byte(nil), v...)
	}
	return out
}

func copyWfiles(in map[string][]byte) map[string][]byte {
	if in == nil {
		return nil
	}
	out := make(map[string][]byte, len(in))
	for k, v := range in {
		out[k] = append([]byte(nil), v...)
	}
	return out
}

func copyBoolMap(in map[string]bool) map[string]bool {
	if in == nil {
		return nil
	}
	out := make(map[string]bool, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// Handler implements one syscall. args are x0..x5. Return value goes to x0
// (negative = -errno).
type Handler func(c *Context, args [6]uint64) int64

// table maps syscall number -> handler. futex, nanosleep, clock_nanosleep and
// sched_yield are not here: they block or switch threads, so the emulator's
// scheduler services them before Dispatch.
var table = map[uint64]Handler{
	SYS_getpid:  func(c *Context, _ [6]uint64) int64 { return int64(c.Pid) },
	SYS_getppid: func(c *Context, _ [6]uint64) int64 { return int64(max(1, c.ParentPid)) },
	SYS_gettid: func(c *Context, _ [6]uint64) int64 {
		if c.Tid != 0 {
			return int64(c.Tid)
		}
		return int64(c.Pid)
	},
	SYS_getpgid:         sysGetpgid,
	SYS_getsid:          sysGetsid,
	SYS_getuid:          func(c *Context, _ [6]uint64) int64 { return int64(c.User()) },
	SYS_geteuid:         func(c *Context, _ [6]uint64) int64 { return int64(c.User()) },
	SYS_getgid:          func(c *Context, _ [6]uint64) int64 { return int64(c.User()) },
	SYS_getegid:         func(c *Context, _ [6]uint64) int64 { return int64(c.User()) },
	SYS_getresuid:       sysGetresugid,
	SYS_getresgid:       sysGetresugid,
	SYS_set_tid_address: func(c *Context, _ [6]uint64) int64 { return int64(c.tid()) },
	SYS_set_robust_list: func(c *Context, _ [6]uint64) int64 { return 0 },
	SYS_rt_sigaction:    sysRtSigaction,
	SYS_rt_sigprocmask:  sysRtSigprocmask,
	SYS_rt_sigtimedwait: sysRtSigtimedwait,
	SYS_rt_sigpending:   sysRtSigpending,
	SYS_sigaltstack:     sysSigaltstack,
	SYS_getcpu:          sysGetcpu,
	SYS_prctl:           sysPrctl,
	SYS_madvise:         sysMadvise,
	SYS_fsync:           func(c *Context, _ [6]uint64) int64 { return 0 },
	SYS_fdatasync:       func(c *Context, _ [6]uint64) int64 { return 0 },
	SYS_ptrace:          fails(EPERM), // on an engine that has one process
	SYS_kill:            sysKill,
	SYS_tkill:           sysTkill,
	SYS_tgkill:          sysTgkill,
	SYS_ppoll:           unmasked(sysPpoll),
	SYS_pselect6:        unmasked(sysPselect6),
	SYS_epoll_create1:   sysEpollCreate,
	SYS_epoll_ctl:       sysEpollCtl,
	SYS_epoll_pwait:     unmasked(sysEpollPwait),

	// Without Context.Net: deny socket creation with -EACCES (like an Android app
	// without android.permission.INTERNET) rather than -ENOSYS, which anti-tamper
	// checks treat as a giveaway of a fake kernel.
	SYS_socket:      sysSocket,
	SYS_bind:        sysBind,
	SYS_listen:      sysListen,
	SYS_accept:      func(c *Context, a [6]uint64) int64 { a[3] = 0; return sysAccept4(c, a) },
	SYS_accept4:     sysAccept4,
	SYS_connect:     sysConnect,
	SYS_getsockname: sysSockName,
	SYS_sendto:      sysSendto,
	SYS_recvfrom:    sysRecvfrom,
	SYS_setsockopt:  sysSetsockopt,
	SYS_getsockopt:  sysGetsockopt,

	SYS_socketpair:  sysSocketpair,
	SYS_getpeername: sysPeerName,
	SYS_sendmsg:     sysSendmsg,
	SYS_recvmsg:     sysRecvmsg,
	SYS_shutdown:    sysShutdown,
	SYS_sendmmsg:    mmsg(sysSendmsg),
	SYS_recvmmsg:    mmsg(sysRecvmsg),

	SYS_timerfd_create:   sysTimerfdCreate,
	SYS_timerfd_settime:  sysTimerfdSettime,
	SYS_timerfd_gettime:  sysTimerfdGettime,
	SYS_timer_create:     sysTimerCreate,
	SYS_timer_settime:    posixTimer(func(c *Context, t *timer, a [6]uint64) int64 { return c.setTimer(t, a[2], a[3], a[1]&1 != 0) }),
	SYS_timer_gettime:    posixTimer(func(c *Context, t *timer, a [6]uint64) int64 { return c.getTimer(t, a[1]) }),
	SYS_timer_getoverrun: posixTimer(func(*Context, *timer, [6]uint64) int64 { return 0 }),
	SYS_timer_delete:     sysTimerDelete,
	SYS_setitimer:        sysSetitimer,
	SYS_getitimer:        sysGetitimer,
	SYS_signalfd4:        sysSignalfd4,
	SYS_rt_sigsuspend:    fails(EINTR),
	SYS_rt_sigqueueinfo:  sysRtSigqueueinfo,

	SYS_rt_tgsigqueueinfo: sysRtTgsigqueueinfo,

	SYS_flock:           sysFlock,
	SYS_seccomp:         sysSeccomp,
	SYS_sync:            ok,
	SYS_syncfs:          onFd,
	SYS_sync_file_range: onFd,
	SYS_fadvise64:       onFd,
	SYS_readahead:       onFd,
	SYS_msync:           ok,
	SYS_mlock:           ok,
	SYS_munlock:         ok,
	SYS_mlockall:        ok,
	SYS_munlockall:      ok,
	SYS_mincore:         sysMincore,
	SYS_membarrier:      sysMembarrier,
	SYS_truncate:        sysTruncate,
	SYS_fallocate:       sysFallocate,
	SYS_fchmod:          sysFchmod,
	SYS_fchmodat:        sysFchmodat,
	SYS_fchown:          sysFchown,
	SYS_fchownat:        sysFchownat,
	SYS_utimensat:       sysUtimensat,
	SYS_chdir:           sysChdir,
	SYS_fchdir:          sysFchdir,
	SYS_umask:           sysUmask,
	SYS_memfd_create:    sysMemfdCreate,
	SYS_sendfile:        sysSendfile,
	SYS_preadv:          sysPreadv,
	SYS_pwritev:         sysPwritev,
	SYS_close_range:     sysCloseRange,

	SYS_personality:            ok,
	SYS_waitid:                 sysWaitid,
	SYS_wait4:                  sysWait4,
	SYS_execve:                 sysExecve,
	SYS_setuid:                 setID(1),
	SYS_setgid:                 setID(1),
	SYS_setreuid:               setID(2),
	SYS_setregid:               setID(2),
	SYS_setresuid:              setID(3),
	SYS_setresgid:              setID(3),
	SYS_setpgid:                sysSetpgid,
	SYS_setsid:                 sysSetsid,
	SYS_getgroups:              sysGetgroups,
	SYS_setpriority:            sysSetpriority,
	SYS_getpriority:            sysGetpriority,
	SYS_sched_setscheduler:     sysSchedSetscheduler,
	SYS_sched_getscheduler:     sysSchedGetscheduler,
	SYS_sched_getparam:         sysSchedGetparam,
	SYS_sched_setparam:         sysSchedSetparam,
	SYS_sched_setaffinity:      sysSchedSetaffinity,
	SYS_sched_get_priority_max: schedPriority(99),
	SYS_sched_get_priority_min: schedPriority(1),
	SYS_getrlimit:              sysGetrlimit,
	SYS_setrlimit:              sysSetrlimit,
	SYS_settimeofday:           fails(EPERM),
	SYS_clock_settime:          fails(EPERM),
	SYS_perf_event_open:        fails(EACCES),
	SYS_mount:                  fails(EPERM),
	SYS_reboot:                 fails(EPERM),

	SYS_mmap:     sysMmap,
	SYS_munmap:   sysMunmap,
	SYS_mremap:   sysMremap,
	SYS_mprotect: sysMprotect,

	SYS_exit:       sysExit,
	SYS_exit_group: sysExit,

	SYS_brk: sysBrk,
	SYS_openat: func(c *Context, a [6]uint64) int64 {
		fd := sysOpenat(c, a)
		if fd >= 0 && a[2]&oCLOEXEC != 0 {
			set(&c.cloexec, int32(fd), true)
		}
		return fd
	},
	SYS_close:             sysClose,
	SYS_dup:               sysDup,
	SYS_dup3:              sysDup3,
	SYS_fcntl:             sysFcntl,
	SYS_pipe2:             sysPipe2,
	SYS_eventfd2:          sysEventfd2,
	SYS_read:              sysRead,
	SYS_write:             sysWrite,
	SYS_readv:             sysReadv,
	SYS_writev:            sysWritev,
	SYS_pread64:           sysPread64,
	SYS_pwrite64:          sysPwrite64,
	SYS_ftruncate:         sysFtruncate,
	SYS_unlinkat:          sysUnlinkat,
	SYS_renameat:          sysRenameat,
	SYS_renameat2:         sysRenameat2,
	SYS_readlinkat:        sysReadlinkat,
	SYS_newfstatat:        sysNewfstatat,
	SYS_fstat:             sysFstat,
	SYS_statfs:            sysStatfs,
	SYS_fstatfs:           sysFstatfs,
	SYS_faccessat:         sysFaccessat,
	SYS_mkdirat:           sysMkdirat,
	SYS_lseek:             sysLseek,
	SYS_getcwd:            sysGetcwd,
	SYS_getdents64:        sysGetdents64,
	SYS_clock_gettime:     sysClockGettime,
	SYS_clock_getres:      sysClockGetres,
	SYS_gettimeofday:      sysGettimeofday,
	SYS_times:             sysTimes,
	SYS_getrusage:         sysGetrusage,
	SYS_uname:             sysUname,
	SYS_sysinfo:           sysSysinfo,
	SYS_getrandom:         sysGetrandom,
	SYS_prlimit64:         sysPrlimit64,
	SYS_ioctl:             sysIoctl,
	SYS_statx:             sysStatx,
	SYS_sched_getaffinity: sysSchedGetaffinity,
}

// Names is the reverse map for tracing.
var Names = map[uint64]string{
	SYS_getcwd: "getcwd", SYS_eventfd2: "eventfd2", SYS_epoll_create1: "epoll_create1",
	SYS_epoll_ctl: "epoll_ctl", SYS_epoll_pwait: "epoll_pwait", SYS_dup: "dup",
	SYS_dup3: "dup3", SYS_fcntl: "fcntl", SYS_ioctl: "ioctl", SYS_mkdirat: "mkdirat",
	SYS_unlinkat: "unlinkat", SYS_renameat: "renameat", SYS_statfs: "statfs",
	SYS_fstatfs: "fstatfs", SYS_ftruncate: "ftruncate", SYS_faccessat: "faccessat",
	SYS_openat: "openat", SYS_close: "close", SYS_pipe2: "pipe2",
	SYS_getdents64: "getdents64", SYS_lseek: "lseek", SYS_read: "read",
	SYS_write: "write", SYS_readv: "readv", SYS_writev: "writev",
	SYS_pread64: "pread64", SYS_pwrite64: "pwrite64", SYS_pselect6: "pselect6",
	SYS_ppoll: "ppoll", SYS_readlinkat: "readlinkat", SYS_newfstatat: "newfstatat",
	SYS_fstat: "fstat", SYS_fsync: "fsync", SYS_fdatasync: "fdatasync",
	SYS_exit: "exit", SYS_exit_group: "exit_group", SYS_set_tid_address: "set_tid_address",
	SYS_futex: "futex", SYS_set_robust_list: "set_robust_list", SYS_nanosleep: "nanosleep",
	SYS_clock_gettime: "clock_gettime", SYS_clock_getres: "clock_getres",
	SYS_clock_nanosleep: "clock_nanosleep", SYS_ptrace: "ptrace",
	SYS_sched_getaffinity: "sched_getaffinity", SYS_sched_yield: "sched_yield",
	SYS_kill: "kill", SYS_tkill: "tkill", SYS_tgkill: "tgkill",
	SYS_rt_sigaction: "rt_sigaction", SYS_rt_sigprocmask: "rt_sigprocmask",
	SYS_rt_sigpending: "rt_sigpending", SYS_rt_sigreturn: "rt_sigreturn",
	SYS_sigaltstack: "sigaltstack", SYS_getcpu: "getcpu",
	SYS_rt_sigtimedwait: "rt_sigtimedwait", SYS_getresuid: "getresuid",
	SYS_getresgid: "getresgid", SYS_times: "times", SYS_getpgid: "getpgid",
	SYS_getsid: "getsid", SYS_uname: "uname", SYS_getrusage: "getrusage",
	SYS_prctl: "prctl", SYS_gettimeofday: "gettimeofday", SYS_getpid: "getpid",
	SYS_getppid: "getppid", SYS_getuid: "getuid", SYS_geteuid: "geteuid",
	SYS_getgid: "getgid", SYS_getegid: "getegid", SYS_gettid: "gettid",
	SYS_sysinfo: "sysinfo", SYS_socket: "socket", SYS_bind: "bind",
	SYS_connect: "connect", SYS_getsockname: "getsockname", SYS_sendto: "sendto",
	SYS_recvfrom: "recvfrom", SYS_setsockopt: "setsockopt", SYS_getsockopt: "getsockopt",
	SYS_brk: "brk", SYS_munmap: "munmap", SYS_mremap: "mremap", SYS_clone: "clone",
	SYS_mmap: "mmap", SYS_mprotect: "mprotect", SYS_madvise: "madvise",
	SYS_prlimit64: "prlimit64", SYS_renameat2: "renameat2",
	SYS_getrandom: "getrandom", SYS_statx: "statx",
}

func (c *Context) logCall(num uint64, args string, ret int64) {
	if c.Strace == nil {
		return
	}
	who := ""
	if c.IsChild() {
		who = fmt.Sprintf("[pid %d] ", c.Pid)
	}
	fmt.Fprintf(c.Strace, "[strace] %s%s(%s) = %s\n", who, Name(num), args, formatStraceRet(num, ret))
}

// LogCall writes to Strace a call that somebody else serviced.
func (c *Context) LogCall(num uint64, args [6]uint64, ret int64) {
	if c.Strace != nil {
		c.logCall(num, c.formatStraceArgs(num, args), ret)
	}
}

// Dispatch runs the handler of a system call, as Call gives it, and writes the
// result to x0.
func (c *Context) Dispatch(num uint64, args [6]uint64) {
	var straceArgs string
	if c.Strace != nil {
		straceArgs = c.formatStraceArgs(num, args)
	}
	h := handlerOf(num)
	var ret int64
	if h != nil && c.lacksFiles(num, args) {
		h = func(*Context, [6]uint64) int64 { return -EMFILE }
	}
	if num != SYS_clock_gettime && num != SYS_gettimeofday {
		c.spins = 0
	}
	if h == nil {
		if c.unimpl == nil {
			c.unimpl = map[uint64]int{}
		}
		c.unimpl[num&^arm32Call]++
		if c.Verbose {
			fmt.Printf("[syscall] UNIMPLEMENTED #%d (%s) args=%v\n", num&^arm32Call, Name(num), args)
		}
		ret = -ENOSYS
	} else {
		ret = h(c, args)
	}
	if ret == -EPIPE {
		c.brokenPipe(num, args)
	}
	if lost := c.came.files; len(lost) > 0 {
		c.came = arrival{}
		c.lose(lost)
	}
	c.logCall(num, straceArgs, ret)
	_ = c.B.RegWrite(emu.RegX0, uint64(ret))
}

var errnoNames = map[int64]string{
	EPERM: "EPERM", ENOENT: "ENOENT", EBADF: "EBADF", EAGAIN: "EAGAIN",
	ENOMEM: "ENOMEM", EACCES: "EACCES", EFAULT: "EFAULT", EEXIST: "EEXIST",
	ENOTDIR: "ENOTDIR", EISDIR: "EISDIR", EINVAL: "EINVAL", ESPIPE: "ESPIPE",
	EFBIG: "EFBIG",
	EPIPE: "EPIPE", ERANGE: "ERANGE", ENOSYS: "ENOSYS", ENOTEMPTY: "ENOTEMPTY",
}

func (c *Context) formatStraceArgs(num uint64, a [6]uint64) string {
	switch num {
	case SYS_openat, SYS_faccessat, SYS_newfstatat, SYS_readlinkat, SYS_unlinkat, SYS_mkdirat, SYS_statx:
		p := c.readCStr(a[1])
		return fmt.Sprintf("dirfd=%d, %q, 0x%x", int32(a[0]), p, a[2])
	case SYS_statfs:
		p := c.readCStr(a[0])
		return fmt.Sprintf("%q, 0x%x", p, a[1])
	case SYS_write, SYS_pwrite64:
		const shown = 256
		d, err := c.B.MemRead(a[1], min(a[2], shown))
		if err != nil {
			return fmt.Sprintf("fd=%d, buf=0x%x, len=%d", int32(a[0]), a[1], a[2])
		}
		more := ""
		if a[2] > shown {
			more = "..."
		}
		return fmt.Sprintf("fd=%d, %q%s, len=%d", int32(a[0]), d, more, a[2])
	case SYS_read, SYS_pread64:
		return fmt.Sprintf("fd=%d, buf=0x%x, len=%d", int32(a[0]), a[1], a[2])
	case SYS_close, SYS_fstat, SYS_fsync, SYS_fdatasync, SYS_dup:
		return fmt.Sprintf("fd=%d", int32(a[0]))
	case SYS_lseek:
		return fmt.Sprintf("fd=%d, off=%d, whence=%d", int32(a[0]), int64(a[1]), a[2])
	case SYS_mmap:
		return fmt.Sprintf("0x%x, len=0x%x, prot=0x%x, flags=0x%x, fd=%d, off=0x%x",
			a[0], a[1], a[2], a[3], int32(a[4]), a[5])
	case SYS_munmap, SYS_mprotect:
		return fmt.Sprintf("0x%x, len=0x%x, 0x%x", a[0], a[1], a[2])
	case SYS_brk:
		return fmt.Sprintf("0x%x", a[0])
	case SYS_getrandom:
		return fmt.Sprintf("buf=0x%x, len=%d, flags=0x%x", a[0], a[1], a[2])
	case SYS_getpid, SYS_gettid, SYS_getppid, SYS_getuid, SYS_geteuid, SYS_getgid, SYS_getegid:
		return ""
	default:
		return fmt.Sprintf("0x%x, 0x%x, 0x%x", a[0], a[1], a[2])
	}
}

func formatStraceRet(num uint64, ret int64) string {
	if ret < 0 && ret >= -4095 {
		if en := errnoNames[-ret]; en != "" {
			return fmt.Sprintf("%d (-%s)", ret, en)
		}
		return fmt.Sprintf("%d", ret)
	}
	if num == SYS_mmap || num == SYS_mremap || num == SYS_brk {
		return fmt.Sprintf("0x%x", uint64(ret))
	}
	return fmt.Sprintf("%d", ret)
}

const (
	mapFixed = 0x10
	mapAnon  = 0x20
)

// Bounds on what one guest request may make the host allocate. Each of these
// sizes comes straight out of a guest register, and an allocation the host
// cannot satisfy is a fatal runtime error, not something a caller can recover
// from — in a pooled server it would take every worker down. They are far
// above anything a real library asks for.
const (
	// maxMapLen bounds one mmap/mremap length. The interpreter keeps a page
	// table entry per mapped guest page, so even PROT_NONE reservations cost
	// host memory in proportion to their size.
	maxMapLen = 4 << 30
	// A reservation (PROT_NONE) costs nothing until it is used, so it may be larger:
	// scudo, the allocator of Android 11 and later, makes one of 8.25 GiB.
	maxReserveLen = 256 << 30
	// minReserveLen is from where a reservation is only an entry in a table.
	minReserveLen = 1 << 20
	// maxOverlayFile bounds one file in the in-memory writable overlay.
	maxOverlayFile = 64 << 20
	// maxPipeBuf bounds what a pipe may hold unread.
	maxPipeBuf = 16 << 20
	// brkLimit is where the program break stops: the start of the mmap arena.
	brkLimit = memory.MmapBase
)

func sysMmap(c *Context, a [6]uint64) int64 {
	// addr, length, prot, flags, fd, offset
	hint, rawLen := a[0], a[1]
	if rawLen == 0 {
		return -EINVAL
	}
	prot := int(a[2]) & emu.ProtAll
	flags := a[3]
	reserve := c.Mem != nil && prot == emu.ProtNone && flags&mapAnon != 0 && rawLen >= minReserveLen
	if rawLen > maxMapLen && (!reserve || rawLen > maxReserveLen) {
		return -ENOMEM
	}
	length := pageUp(rawLen)
	fd := int32(a[4])
	offset := a[5]

	var backing []byte
	var file memory.File
	beyond := uint64(0) // how much of it is after the end of a file whose pages are copies
	key := ""           // the file's, if its pages can be in several places
	if flags&mapAnon == 0 {
		if offset&0xfff != 0 {
			return -EINVAL
		}
		f := c.fdTable()[fd]
		if f == nil {
			return -EBADF
		}
		if f.kind == fkBinder {
			return c.mapBinder(f, length, prot)
		}
		file = f.mapped(flags&mapShared != 0, offset)
		if f.flags&oWRONLY != 0 || flags&mapShared != 0 && prot&emu.ProtWrite != 0 && f.flags&oRDWR == 0 {
			return -EACCES
		}
		if f.writable && c.mapper() != nil {
			key = f.path
		}
		if f.isAshmem() {
			if f.ashSize == 0 {
				return -EINVAL
			}
			if prot&f.ashTaken != 0 {
				return -EPERM
			}
			if data := c.wfiles[f.path]; int64(len(data)) < f.ashSize && f.ashSize <= maxOverlayFile {
				c.wfiles[f.path] = append(data, make([]byte, f.ashSize-int64(len(data)))...)
			}
		}
		data := c.fileData(f)
		if offset < uint64(len(data)) {
			// offset+rawLen can wrap, so clamp the length instead of the end.
			n := min(length, uint64(len(data))-offset)
			backing = data[offset : offset+n]
		}
		if f.kind == fkNormal && !strings.HasPrefix(f.path, "/dev/") && key == "" && c.mapper() != nil {
			beyond = length - pageUp(uint64(len(backing)))
		}
	}

	var addr uint64
	if flags&mapFixed != 0 && hint != 0 {
		addr = hint &^ 0xfff
		// MAP_FIXED replaces whatever is there, mapped or not.
		c.unmapRange(addr, length)
		if c.Mem != nil {
			desc := "mmap-fixed"
			if flags&mapAnon == 0 {
				desc = descFileMap
			}
			_ = c.Mem.Map(addr, length, prot, desc)
		}
	} else if c.Mem != nil {
		desc := "mmap"
		if flags&mapAnon == 0 {
			desc = descFileMap
		}
		if addr = c.Mem.Mmap(length, prot, desc); addr == 0 {
			return -ENOMEM
		}
	} else {
		addr = 0x40000000
	}
	if c.Mem != nil {
		if flags&mapAnon != 0 {
			file.Shared = flags&mapShared != 0
		}
		c.Mem.SetFile(addr, file)
	}
	if reserve {
		c.Mem.SetUnbacked(addr)
		return int64(addr)
	}
	var err error
	if key != "" {
		err = c.mapPages(key, addr, length, offset, prot|emu.ProtRead, flags&mapShared == 0)
		backing = nil
	} else {
		if beyond < length {
			err = c.B.MemMap(addr, length-beyond, prot|emu.ProtRead)
		}
		if beyond > 0 && err == nil {
			err = c.mapBeyond(addr+length-beyond, beyond, prot|emu.ProtRead)
		}
	}
	if err != nil {
		// Keep the allocator table in step with the engine: a region left
		// behind here would be handed out again as if it were mapped.
		if c.Mem != nil {
			c.Mem.Munmap(addr, length)
		}
		return -ENOMEM
	}
	if len(backing) > 0 {
		_ = c.B.MemWrite(addr, backing)
	}
	if prot&emu.ProtRead == 0 {
		_ = c.B.MemProtect(addr, length, prot)
	}
	return int64(addr)
}

func sysMremap(c *Context, a [6]uint64) int64 {
	if a[1] > maxMapLen {
		return -EINVAL
	}
	if a[2] > maxMapLen {
		return -ENOMEM
	}
	oldAddr := a[0] &^ 0xfff
	oldLen := pageUp(a[1])
	newLen := pageUp(a[2])
	flags := a[3]
	const mremapMayMove = 1
	if newLen != 0 && (oldLen == 0 || newLen > oldLen) {
		if r, ok := c.remapShared(oldAddr, oldLen, newLen, flags&mremapMayMove != 0); ok {
			return r
		}
	}
	if oldLen == 0 || newLen == 0 {
		return -EINVAL
	}
	if newLen <= oldLen {
		if newLen < oldLen {
			c.unmapRange(oldAddr+newLen, oldLen-newLen)
		}
		return int64(oldAddr)
	}
	if flags&mremapMayMove == 0 {
		return -ENOMEM
	}
	prot := emu.ProtRead | emu.ProtWrite
	if c.Mem != nil {
		if r, ok := c.Mem.Find(oldAddr); ok {
			prot = r.Prot
		}
	}
	oldData, err := c.B.MemRead(oldAddr, oldLen)
	if err != nil {
		return -EFAULT
	}
	var newAddr uint64
	if c.Mem != nil {
		if newAddr = c.Mem.Mmap(newLen, prot, "mremap"); newAddr == 0 {
			return -ENOMEM
		}
	} else {
		newAddr = oldAddr + oldLen + 0x10000
	}
	if err := c.B.MemMap(newAddr, newLen, prot); err != nil {
		if c.Mem != nil {
			c.Mem.Munmap(newAddr, newLen)
		}
		return -ENOMEM
	}
	_ = c.B.MemWrite(newAddr, oldData)
	c.unmapRange(oldAddr, oldLen)
	return int64(newAddr)
}

func (c *Context) writeOverlay(f *openFile, off int64, d []byte, updatePos bool) int64 {
	n, tooBig := c.fits(off, len(d))
	if tooBig != 0 {
		return tooBig
	}
	d = d[:n]
	c.touch(f.path)
	c.notify(f.path, inModify, 0)
	w := c.wstore()
	cur := w[f.path]
	end := off + int64(len(d))
	// The file is a contiguous []byte, so writing one byte at offset N
	// allocates N+1 of them; lseek accepts any N. (end < off: the sum wrapped.)
	if off < 0 || end < off || end > maxOverlayFile {
		return -EFBIG
	}
	if have := int64(len(cur)); have < end {
		if int64(cap(cur)) < end {
			// Grow in steps: reallocating to the exact size made a file written in
			// small pieces cost quadratic time and garbage.
			nb := make([]byte, have, min(max(end, 2*have), maxOverlayFile))
			copy(nb, cur)
			cur = nb
		}
		cur = cur[:end]
		clear(cur[have:]) // ftruncate may have left old data beyond the end
	}
	copy(cur[off:end], d)
	w[f.path] = cur
	c.push(f.path, off, end)
	if c.deleted != nil {
		delete(c.deleted, f.path)
	}
	if updatePos {
		f.pos = end
	}
	return int64(len(d))
}

func sysWrite(c *Context, a [6]uint64) int64 {
	fd, buf, n := a[0], a[1], a[2]
	if n > maxRWLen {
		n = maxRWLen
	}
	sfd := int32(fd)
	if f := c.fdTable()[sfd]; f != nil {
		switch f.kind {
		case fkNull:
			return int64(n)
		case fkEvent:
			if n < 8 {
				return -EINVAL
			}
			d, err := c.B.MemRead(buf, 8)
			if err != nil {
				return -EFAULT
			}
			f.eventVal += binary.LittleEndian.Uint64(d)
			f.seq++
			return 8
		case fkPipeW, fkPipeRW:
			if !c.pipeOpen(f.pipeID, fkPipeR) {
				return -EPIPE
			}
			if n == 0 {
				return 0
			}
			d, err := c.B.MemRead(buf, min(n, 1<<20))
			if err != nil {
				return -EFAULT
			}
			if c.pipes == nil {
				c.pipes = map[int][]byte{}
			}
			if len(c.pipes[f.pipeID])+len(d) > maxPipeBuf {
				return -EAGAIN // full, and nothing will ever block to drain it
			}
			c.pipes[f.pipeID] = append(c.pipes[f.pipeID], d...)
			c.wrote(f.pipeID)
			return int64(len(d))
		case fkMem:
			r := c.writeMem(f, buf, n, f.pos)
			if r > 0 {
				f.pos += r
			}
			return r
		case fkSocket:
			return sysSendto(c, [6]uint64{fd, buf, n})
		case fkTaskName:
			d, err := c.B.MemRead(buf, min(n, taskCommLen-1))
			if err != nil {
				return -EFAULT
			}
			name, _, _ := strings.Cut(strings.TrimSuffix(string(d), "\n"), "\x00")
			set(&c.names, f.pipeID, name)
			return int64(n)
		}
		if f.writable {
			if n == 0 {
				return 0
			}
			d, err := c.B.MemRead(buf, n)
			if err != nil {
				return -EFAULT
			}
			off := f.pos
			if f.flags&oAPPEND != 0 {
				off = int64(len(c.wstore()[f.path]))
			}
			return c.writeOverlay(f, off, d, true)
		}
		return -EBADF
	}
	if sfd < 0 || sfd > 2 {
		return -EBADF
	}
	if c.Verbose && n > 0 && n < 0x10000 {
		if d, err := c.B.MemRead(buf, n); err == nil {
			fmt.Printf("[write fd=%d] %s\n", fd, string(d))
		}
	}
	return int64(n)
}

// writeMem writes through /proc/self/mem, which the protection of a page does not stop.
func (c *Context) writeMem(f *openFile, buf, n uint64, at int64) int64 {
	if f.flags&(oWRONLY|oRDWR) == 0 {
		return -EBADF
	}
	d, err := c.B.MemRead(buf, min(n, 1<<20))
	if err != nil {
		return -EFAULT
	}
	if c.B.MemWrite(uint64(at), d) != nil {
		return -EIO
	}
	c.CodeTouched = true // it may have been code
	_ = c.B.FlushCache()
	return int64(len(d))
}

func sysPwrite64(c *Context, a [6]uint64) int64 {
	fd, buf, n, off := int32(a[0]), a[1], a[2], int64(a[3])
	if off < 0 {
		return -EINVAL
	}
	f := c.fdTable()[fd]
	if f != nil && f.kind == fkMem {
		return c.writeMem(f, buf, n, off)
	}
	if f != nil && (f.writes() || f.kind == fkSocket) {
		return -ESPIPE
	}
	if f == nil || !f.writable {
		return -EBADF
	}
	if n == 0 {
		return 0
	}
	if n > maxRWLen {
		n = maxRWLen
	}
	d, err := c.B.MemRead(buf, n)
	if err != nil {
		return -EFAULT
	}
	return c.writeOverlay(f, off, d, false)
}

func sysWritev(c *Context, a [6]uint64) int64 {
	fd, iov, cnt := int32(a[0]), a[1], a[2]
	wf := c.fdTable()[fd]
	if wf == nil && (fd < 0 || fd > 2) {
		return -EBADF
	}
	if cnt > 1024 { // IOV_MAX
		return -EINVAL
	}
	if wf != nil && wf.kind == fkSocket { // one message, however many pieces
		v, err := c.iovecs(iov, cnt)
		if err != 0 {
			return err
		}
		d, err := c.gather(v)
		if err != 0 {
			return err
		}
		return c.send(wf, d, nil)
	}
	total := int64(0)
	// A failure after some bytes went out is reported as a short write.
	fail := func(errno int64) int64 {
		if total == 0 {
			return errno
		}
		return total
	}
	for i := uint64(0); i < cnt; i++ {
		v, errno := c.iovecs(iov+i*2*c.word(), 1)
		if errno != 0 {
			return fail(errno)
		}
		base, ln := v[0].base, v[0].len
		// One iovec is written in pieces of at most 1 MiB. It used to be cut to
		// its first 1 MiB with the next iovec written straight after, so the
		// caller saw a short count while the file already held later data at the
		// offset it was about to resume from.
		for ln > 0 {
			if total >= maxRWLen {
				return total
			}
			n := min(ln, 1<<20)
			d, err := c.B.MemRead(base, n)
			if err != nil {
				return fail(-EFAULT)
			}
			if r := c.writevChunk(wf, fd, d); r < 0 {
				return fail(r)
			}
			total += int64(n)
			base += n
			ln -= n
		}
	}
	return total
}

// writevChunk writes one piece of a writev to wf (nil = stdout/stderr) and
// returns 0 or a negative errno.
func (c *Context) writevChunk(wf *openFile, fd int32, d []byte) int64 {
	if wf == nil {
		if c.Verbose {
			fmt.Printf("[writev fd=%d] %s\n", fd, string(d))
		}
		return 0
	}
	switch {
	case wf.kind == fkNull:
	case wf.writes() && !c.pipeOpen(wf.pipeID, fkPipeR):
		return -EPIPE
	case wf.writes():
		if c.pipes == nil {
			c.pipes = map[int][]byte{}
		}
		if len(c.pipes[wf.pipeID])+len(d) > maxPipeBuf {
			return -EAGAIN
		}
		c.pipes[wf.pipeID] = append(c.pipes[wf.pipeID], d...)
		c.wrote(wf.pipeID)
	case wf.writable:
		off := wf.pos
		if wf.flags&oAPPEND != 0 {
			off = int64(len(c.wstore()[wf.path]))
		}
		if r := c.writeOverlay(wf, off, d, true); r < 0 {
			return r
		}
	default:
		return -EBADF
	}
	return 0
}

func sysReadv(c *Context, a [6]uint64) int64 {
	total := int64(0)
	for i := uint64(0); i < min(a[2], 1024); i++ {
		v, err := c.iovecs(a[1]+i*2*c.word(), 1)
		if err != 0 {
			if total == 0 {
				return err
			}
			break
		}
		if v[0].len == 0 {
			continue
		}
		n := sysRead(c, [6]uint64{a[0], v[0].base, v[0].len})
		if n < 0 {
			if total == 0 {
				return n
			}
			break
		}
		total += n
		if uint64(n) < v[0].len {
			break
		}
	}
	return total
}

// readCStr reads a NUL-terminated guest path in 64-byte chunks so Windows
// Unicorn doesn't pay one thread-marshal round-trip per character.
func (c *Context) readCStr(addr uint64) string {
	if addr == 0 {
		return ""
	}
	var out []byte
	for len(out) < 4096 {
		cur := addr + uint64(len(out))
		// Stay within the current page so we never fault reading past a page boundary.
		remPage := 0x1000 - (cur & 0xfff)
		chunk := min(uint64(64), remPage)
		b, err := c.B.MemRead(cur, chunk)
		if err != nil {
			// Fallback byte-by-byte in case a mock backend behaves differently.
			b1, err1 := c.B.MemRead(cur, 1)
			if err1 != nil || len(b1) == 0 || b1[0] == 0 {
				break
			}
			out = append(out, b1[0])
			continue
		}
		for _, ch := range b {
			if ch == 0 {
				return string(out)
			}
			out = append(out, ch)
		}
	}
	return string(out)
}

// resolveAt is the path that the guest names, with the links in its directories followed.
// See links.go for a link at the end.
func (c *Context) resolveAt(dirfd uint64, addr uint64) string {
	p, _ := c.follow(c.namedAt(dirfd, addr), false)
	return p
}

// absolute is the path that p is, from the current directory.
func (c *Context) absolute(p string) string {
	if !strings.HasPrefix(p, "/") {
		p = c.workDir() + "/" + p
	}
	p, _ = c.follow(path.Clean(p), false)
	return p
}

func (c *Context) namedAt(dirfd uint64, addr uint64) string {
	raw := c.readCStr(addr)
	if raw == "" {
		if df := c.fdTable()[int32(dirfd)]; df != nil {
			return df.path
		}
		return ""
	}
	if strings.HasPrefix(raw, "/") {
		return path.Clean(raw)
	}
	dfd := int32(dirfd)
	if dfd == atFDCWD {
		return path.Clean(c.workDir() + "/" + raw)
	}
	if df := c.fdTable()[dfd]; df != nil && df.path != "" {
		return path.Clean(df.path + "/" + raw)
	}
	return path.Clean("/" + raw)
}

// open flags (asm-generic).
const (
	oWRONLY = 0x1
	oRDWR   = 0x2
	oCREAT  = 0x40
	oEXCL   = 0x80
	oTRUNC  = 0x200
	oAPPEND = 0x400
	// AArch64 asm/fcntl.h: O_DIRECTORY is 040000. (0x10000, its value on x86,
	// is O_DIRECT here; treating that as O_DIRECTORY too made every
	// open(file, O_DIRECT) fail with ENOTDIR.)
	oDIRECTORY = 0x4000
	oNOFOLLOW  = 0x8000

	// What fcntl(F_SETFL) can change: O_APPEND, O_NONBLOCK, O_ASYNC, O_DIRECT,
	// O_NOATIME.
	oSETFL = oAPPEND | 0x800 | 0x2000 | 0x10000 | 0x40000
)

// orphanPrefix starts the overlay key of a file that was unlinked (or replaced
// by a rename) while still open. The overlay is keyed by path, so the data is
// moved under a key no path can resolve to and stays reachable through the open
// descriptors only, which is what an unlinked inode is.
const orphanPrefix = "\x00unlinked/"

func (c *Context) wstore() map[string][]byte {
	if c.wfiles == nil {
		c.wfiles = map[string][]byte{}
	}
	return c.wfiles
}

func (c *Context) isDir(p string) bool {
	if c.dirs[p] {
		return true
	}
	if c.VFS != nil && c.VFS.IsDir(p) {
		return true
	}
	prefix := p
	if prefix != "/" {
		prefix += "/"
	}
	for k := range c.wfiles {
		if strings.HasPrefix(k, prefix) {
			return true
		}
	}
	return false
}

// taskComm recognizes /proc/self/task/<tid>/comm of a live thread.
func (c *Context) taskComm(p string) (tid int, ok bool) {
	rest, ok := strings.CutPrefix(p, "/proc/self/task/")
	if !ok {
		if rest, ok = strings.CutPrefix(p, "/proc/"+strconv.Itoa(c.Pid)+"/task/"); !ok {
			return 0, false
		}
	}
	id, ok := strings.CutSuffix(rest, "/comm")
	tid, err := strconv.Atoi(id)
	if !ok || err != nil || tid != c.Pid && (c.HasThread == nil || !c.HasThread(tid)) {
		return 0, false
	}
	return tid, true
}

func sysOpenat(c *Context, a [6]uint64) int64 {
	p, flags := c.resolveAt(a[0], a[1]), uint32(a[2])
	if other, self, foreign := c.foreign(p); foreign {
		return c.openForeign(other, p, self, flags)
	}
	target, linked := c.links[p]
	if !linked && strings.HasPrefix(p, "/proc/") {
		target, linked = c.procLink(p)
		linked = linked && strings.HasPrefix(target, "/")
	}
	if linked {
		switch {
		case flags&(oCREAT|oEXCL) == oCREAT|oEXCL:
			return -EEXIST
		case flags&oNOFOLLOW != 0:
			return -ELOOP
		}
		var err int64
		if p, err = c.follow(p, true); err != 0 {
			return err
		}
		if c.Verbose {
			fmt.Printf("[openat] a link to %q\n", target)
		}
	}
	if !c.watching {
		return c.open(p, flags)
	}
	size, isDir, _, exists := c.pathExists(p)
	fd := c.open(p, flags)
	if fd < 0 {
		return fd
	}
	if !exists {
		c.notify(p, inCreate, 0)
	} else if size > 0 && flags&oTRUNC != 0 {
		c.notify(p, inModify, 0)
	}
	c.notify(p, inOpen|dirBit(isDir), 0)
	return fd
}

// open opens the file at p, which is no link. One that it makes is of now.
func (c *Context) open(p string, flags uint32) int64 {
	if flags&oCREAT == 0 {
		return c.openFile(p, flags)
	}
	_, _, _, existed := c.pathExists(p)
	fd := c.openFile(p, flags)
	if fd >= 0 && !existed {
		c.touch(p)
	}
	return fd
}

func (c *Context) openFile(p string, flags uint32) int64 {
	if c.View != nil {
		if err := c.refuses(p, Look); err != 0 {
			return err
		}
		how := Read
		if flags&(oWRONLY|oRDWR|oTRUNC) != 0 {
			how = Write
		}
		if _, _, _, exists := c.pathExists(p); !exists && flags&oCREAT != 0 {
			how = Write
		} else if !exists {
			return -ENOENT
		}
		if err := c.refuses(p, how); err != 0 {
			return err
		}
	}
	if p == "" {
		// An empty (or unreadable) path names nothing. It used to fall through
		// to isDir(""), which is true as soon as the overlay holds any file.
		return -ENOENT
	}

	switch p {
	case "/dev/null":
		return int64(c.allocFd(&openFile{path: p, flags: flags, kind: fkNull}))
	case "/dev/zero":
		return int64(c.allocFd(&openFile{path: p, flags: flags, kind: fkZero}))
	case "/dev/urandom", "/dev/random":
		return int64(c.allocFd(&openFile{path: p, flags: flags, kind: fkRandom}))
	case "/dev/binder":
		return int64(c.allocFd(c.openBinder(flags)))
	case "/dev/ashmem":
		// Every open is a new anonymous region: a nameless overlay file, which is
		// zero-filled wherever it was not written and goes away with its last
		// descriptor. See ashmemIoctl.
		c.nextOrphan++
		key := orphanPrefix + strconv.Itoa(c.nextOrphan)
		c.wstore()[key] = nil
		return int64(c.allocFd(&openFile{path: key, unlinkedFrom: p, flags: flags, writable: true}))
	}

	if p == "/proc/self/mem" || p == "/proc/"+strconv.Itoa(c.Pid)+"/mem" {
		return int64(c.allocFd(&openFile{path: p, flags: flags, kind: fkMem}))
	}
	if c.VFS != nil {
		if _, sealed, _ := c.VFS.Mode(p); sealed {
			return -EACCES
		}
	}
	if id, ok := c.fifos[p]; ok {
		return c.openFifo(p, id, flags)
	}
	if tid, ok := c.taskComm(p); ok {
		name := c.NameOf(tid)
		kind := fkNormal
		if flags&(oWRONLY|oRDWR) != 0 {
			kind = fkTaskName
		}
		return int64(c.allocFd(&openFile{path: p, flags: flags, kind: kind, pipeID: tid, data: []byte(name + "\n")}))
	}
	if c.isDir(p) {
		if flags&(oWRONLY|oRDWR) != 0 {
			return -EISDIR
		}
		fd := c.allocFd(&openFile{path: p, flags: flags, kind: fkDir})
		if c.Verbose {
			fmt.Printf("[openat:dir] %q -> fd=%d\n", p, fd)
		}
		return int64(fd)
	}
	if flags&oDIRECTORY != 0 {
		if _, _, _, exists := c.pathExists(p); !exists {
			return -ENOENT
		}
		return -ENOTDIR
	}

	if flags&(oWRONLY|oRDWR|oCREAT) != 0 {
		w := c.wstore()
		_, inOverlay := w[p]
		var seed []byte
		inVFS := false
		if !inOverlay && !c.deleted[p] && c.VFS != nil {
			if orig, err := c.VFS.Read(p); err == nil {
				seed, inVFS = orig, true
			}
		}
		if flags&(oCREAT|oEXCL) == oCREAT|oEXCL && (inOverlay || inVFS) {
			return -EEXIST
		}
		if flags&oCREAT == 0 && !inOverlay && !inVFS {
			// Opening for writing does not create. It used to, and the file then
			// existed for every later stat and access as well.
			if c.Verbose {
				fmt.Printf("[openat:w] %q -> ENOENT\n", p)
			}
			return -ENOENT
		}
		switch {
		case !inOverlay && flags&oTRUNC == 0:
			// Seed from VFS if modifying an existing read-only file without O_TRUNC.
			w[p] = append([]byte(nil), seed...)
		case !inOverlay || flags&oTRUNC != 0:
			w[p] = nil
			c.push(p, 0, math.MaxInt64)
		}
		if c.deleted != nil {
			delete(c.deleted, p)
		}
		of := &openFile{path: p, flags: flags, writable: true}
		if flags&oAPPEND != 0 {
			of.pos = int64(len(w[p]))
		}
		fd := c.allocFd(of)
		if c.Verbose {
			fmt.Printf("[openat:w] %q -> fd=%d\n", p, fd)
		}
		return int64(fd)
	}

	if w, ok := c.wstore()[p]; ok {
		fd := c.allocFd(&openFile{path: p, flags: flags, writable: true})
		if c.Verbose {
			fmt.Printf("[openat] %q -> fd=%d (%d bytes, overlay)\n", p, fd, len(w))
		}
		return int64(fd)
	}
	if c.deleted[p] || c.VFS == nil {
		return -ENOENT
	}
	data, err := c.VFS.Read(p)
	if err != nil {
		if c.Verbose {
			fmt.Printf("[openat] %q -> ENOENT\n", p)
		}
		return -ENOENT
	}
	fd := c.allocFd(&openFile{path: p, flags: flags, data: data})
	if c.Verbose {
		fmt.Printf("[openat] %q -> fd=%d (%d bytes)\n", p, fd, len(data))
	}
	return int64(fd)
}

func (c *Context) fileData(f *openFile) []byte {
	if f.writable {
		c.pull(f.path)
		return c.wstore()[f.path]
	}
	return f.data
}

func (c *Context) readFromFile(f *openFile, dst, rawLen uint64, pos int64, updatePos bool) int64 {
	if rawLen > maxRWLen {
		rawLen = maxRWLen
	}
	switch f.kind {
	case fkNull:
		return 0
	case fkDir:
		return -EISDIR
	case fkRandom:
		return sysGetrandom(c, [6]uint64{dst, rawLen})
	case fkZero:
		zeros := make([]byte, min(rawLen, 4096))
		var done uint64
		for done < rawLen {
			b := zeros
			if rem := rawLen - done; rem < uint64(len(b)) {
				b = b[:rem]
			}
			if err := c.B.MemWrite(dst+done, b); err != nil {
				if done == 0 {
					return -EFAULT
				}
				break
			}
			done += uint64(len(b))
		}
		return int64(done)
	case fkEvent:
		if rawLen < 8 {
			return -EINVAL
		}
		if f.eventVal == 0 {
			return -EAGAIN
		}
		take := f.eventVal
		if f.semaphore {
			take = 1
		}
		if err := c.B.MemWrite(dst, binary.LittleEndian.AppendUint64(nil, take)); err != nil {
			return -EFAULT
		}
		f.eventVal -= take
		return 8
	case fkTimer:
		if rawLen < 8 {
			return -EINVAL
		}
		if f.timer.update(c.virtualNow()); f.timer.count == 0 {
			return -EAGAIN
		}
		if err := c.B.MemWrite(dst, binary.LittleEndian.AppendUint64(nil, f.timer.count)); err != nil {
			return -EFAULT
		}
		f.timer.count = 0
		return 8
	case fkSignal:
		return c.readSignals(f, dst, rawLen)
	case fkSocket:
		if rawLen == 0 {
			return 0
		}
		d, _, _, err := c.recv(f, rawLen, 0)
		if err != 0 {
			return err
		}
		if c.B.MemWrite(dst, d) != nil {
			return -EFAULT
		}
		return int64(len(d))
	case fkInotify:
		return c.readInotify(f, dst, rawLen)
	case fkMem: // the address space, by its addresses
		n := min(rawLen, 1<<20)
		d, err := c.B.MemRead(uint64(pos), n)
		for err != nil && n > 0 { // up to where there is nothing
			if n = (uint64(pos)+n-1)&^0xfff - uint64(pos); int64(n) <= 0 {
				return -EIO
			}
			d, err = c.B.MemRead(uint64(pos), n)
		}
		if c.B.MemWrite(dst, d) != nil {
			return -EFAULT
		}
		if updatePos {
			f.pos = pos + int64(n)
		}
		return int64(n)
	case fkPipeW, fkEpoll, fkPidfd:
		return -EINVAL
	case fkPipeR, fkPipeRW:
		buf := c.pipes[f.pipeID]
		if len(buf) == 0 {
			return c.emptyPipe(f)
		}
		n := min(uint64(len(buf)), rawLen)
		if err := c.B.MemWrite(dst, buf[:n]); err != nil {
			return -EFAULT
		}
		c.pipes[f.pipeID] = buf[n:]
		return int64(n)
	}

	if pos < 0 {
		return -EINVAL
	}
	data := c.fileData(f)
	n := int64(rawLen)
	if rem := int64(len(data)) - pos; n > rem {
		n = rem
	}
	if n <= 0 {
		return 0
	}
	if err := c.B.MemWrite(dst, data[pos:pos+n]); err != nil {
		return -EFAULT
	}
	if updatePos {
		f.pos = pos + n
	}
	c.notify(f.path, inAccess, 0)
	return n
}

func sysRead(c *Context, a [6]uint64) int64 {
	f := c.fdTable()[int32(a[0])]
	if f == nil {
		return -EBADF
	}
	return c.readFromFile(f, a[1], a[2], f.pos, true)
}

func sysPread64(c *Context, a [6]uint64) int64 {
	f := c.fdTable()[int32(a[0])]
	if f == nil {
		return -EBADF
	}
	off := int64(a[3])
	if off < 0 {
		return -EINVAL
	}
	if f.reads() || f.writes() || f.kind == fkSocket {
		return -ESPIPE
	}
	return c.readFromFile(f, a[1], a[2], off, false)
}

func sysClose(c *Context, a [6]uint64) int64 {
	fd := int32(a[0])
	if fd < 0 || fd > 2 {
		if _, ok := c.fdTable()[fd]; !ok {
			return -EBADF
		}
	}
	c.closeFd(fd)
	return 0
}

// closeFd drops fd from the table, and the data of an unlinked file once its
// last descriptor is gone.
func (c *Context) closeFd(fd int32) {
	t := c.fdTable()
	f := t[fd]
	delete(t, fd)
	delete(c.cloexec, fd)
	if f == nil {
		return
	}
	c.closeLocks(f)
	c.release(f)
}

// release is what happens when a descriptor of f, or a message with one, has gone.
func (c *Context) release(f *openFile) {
	last := true // of the path, or of the pipe
	for other := range c.allFiles() {
		if other == f {
			return
		}
		last = last && other.path != f.path
	}
	c.notifyClosed(f)
	c.releaseLocks(f)
	c.dropMessages(f)
	c.hangUp(f)
	if !last {
		return
	}
	if _, named := c.fifos[f.path]; named {
		delete(c.pipes, f.pipeID)
	}
	if strings.HasPrefix(f.path, orphanPrefix) {
		delete(c.wfiles, f.path)
		delete(c.shared, f.path) // its mappings go on, with nothing to follow
	}
}

// orphan keeps data, the overlay contents p held until now, reachable for the
// descriptors already open on p after the path stops naming it.
func (c *Context) orphan(p string, data []byte) {
	key := ""
	for f := range c.allFiles() {
		if !f.writable || f.path != p {
			continue
		}
		if key == "" {
			c.nextOrphan++
			key = orphanPrefix + strconv.Itoa(c.nextOrphan)
			c.wstore()[key] = data
			c.moveShared(p, key)
		}
		f.path, f.unlinkedFrom = key, p
	}
}

func sysDup(c *Context, a [6]uint64) int64 {
	oldfd := int32(a[0])
	if oldfd >= 0 && oldfd <= 2 {
		return int64(c.allocFd(&openFile{path: "/dev/null", kind: fkNull}))
	}
	f := c.fdTable()[oldfd]
	if f == nil {
		return -EBADF
	}
	// dup shares the open file description — offset and status flags — with
	// the original; only the descriptor number is new.
	return int64(c.allocFd(f))
}

func sysDup3(c *Context, a [6]uint64) int64 {
	oldfd, newfd := int32(a[0]), int32(a[1])
	if oldfd == newfd || newfd < 0 {
		return -EINVAL
	}
	if most, _ := c.Limit(limitFiles); uint64(newfd) >= most {
		return -EBADF
	}
	var src *openFile
	if oldfd >= 0 && oldfd <= 2 {
		src = &openFile{path: "/dev/null", kind: fkNull}
	} else {
		src = c.fdTable()[oldfd]
		if src == nil {
			return -EBADF
		}
	}
	c.closeFd(newfd)
	c.fdTable()[newfd] = src
	set(&c.cloexec, newfd, a[2]&oCLOEXEC != 0)
	return int64(newfd)
}

func sysFcntl(c *Context, a [6]uint64) int64 {
	fd, cmd, arg := int32(a[0]), a[1], a[2]
	f := c.fdTable()[fd]
	if f == nil && (fd < 0 || fd > 2) {
		return -EBADF
	}
	switch cmd {
	case 0, 1030: // F_DUPFD, F_DUPFD_CLOEXEC
		most, _ := c.Limit(limitFiles)
		if uint64(uint32(arg)) >= most {
			return -EINVAL
		}
		if f == nil {
			f = &openFile{path: "/dev/null", kind: fkNull}
		}
		minFd := int32(arg)
		if minFd < 3 {
			minFd = 3
		}
		t := c.fdTable()
		for cand := minFd; cand < minFd+4096; cand++ {
			if uint64(cand) >= most {
				return -EMFILE
			}
			if _, busy := t[cand]; !busy {
				t[cand] = f
				set(&c.cloexec, cand, cmd == 1030)
				return int64(cand)
			}
		}
		return -EINVAL
	case 1: // F_GETFD
		if c.cloexec[fd] {
			return 1
		}
		return 0
	case 2: // F_SETFD
		set(&c.cloexec, fd, arg&1 != 0)
		return 0
	case 3: // F_GETFL
		if f != nil {
			return int64(f.flags)
		}
		return oRDWR
	case 4: // F_SETFL: only the status flags; the access mode is fixed at open
		if f != nil {
			f.flags = f.flags&^oSETFL | uint32(arg)&oSETFL
		}
		return 0
	case 5, 6, 7, 36, 37, 38: // F_GETLK, F_SETLK, F_SETLKW and the F_OFD_ ones
		if f == nil {
			f = &openFile{path: "/dev/null", kind: fkNull, flags: oRDWR}
		}
		return c.lockCall(f, cmd, arg, c.word() == 8 || cmd >= 36)
	case 8, 9, 10, 11: // F_SETOWN, F_GETOWN, F_SETSIG, F_GETSIG: nobody is signalled
		return 0
	case 1031, 1032: // F_SETPIPE_SZ, F_GETPIPE_SZ
		if f == nil || !f.reads() && !f.writes() {
			return -EBADF
		}
		return 65536
	case 1033, 1034: // F_ADD_SEALS, F_GET_SEALS
		return 0
	default:
		return -EINVAL
	}
}

func sysPipe2(c *Context, a [6]uint64) int64 {
	c.nextPipeID++
	pid := c.nextPipeID
	if c.pipes == nil {
		c.pipes = map[int][]byte{}
	}
	flags := uint32(a[1]) & oNONBLOCK
	rfd := c.allocFd(&openFile{path: "pipe:", kind: fkPipeR, pipeID: pid, flags: flags})
	wfd := c.allocFd(&openFile{path: "pipe:", kind: fkPipeW, pipeID: pid, flags: flags | oWRONLY})
	var fds [8]byte
	binary.LittleEndian.PutUint32(fds[0:], uint32(rfd))
	binary.LittleEndian.PutUint32(fds[4:], uint32(wfd))
	if err := c.B.MemWrite(a[0], fds[:]); err != nil {
		delete(c.fdTable(), rfd)
		delete(c.fdTable(), wfd)
		return -EFAULT
	}
	return 0
}

func sysEventfd2(c *Context, a [6]uint64) int64 {
	fd := c.allocFd(&openFile{path: "anon_inode:[eventfd]", kind: fkEvent, eventVal: uint64(uint32(a[0])), flags: uint32(a[1])&oNONBLOCK | oRDWR, semaphore: a[1]&1 != 0})
	return int64(fd)
}

func sysEpollCreate(c *Context, _ [6]uint64) int64 {
	return int64(c.allocFd(&openFile{path: "anon_inode:[eventpoll]", kind: fkEpoll}))
}

func sysFtruncate(c *Context, a [6]uint64) int64 {
	fd, length := int32(a[0]), int64(a[1])
	if length < 0 {
		return -EINVAL
	}
	if length > maxOverlayFile {
		return -EFBIG
	}
	f := c.fdTable()[fd]
	if f == nil || !f.writable {
		return -EBADF
	}
	w := c.wstore()
	if most, _ := c.Limit(limitFileSize); uint64(length) > most && length > int64(len(w[f.path])) {
		return c.tooBig()
	}
	cur := w[f.path]
	if int64(len(cur)) >= length {
		w[f.path] = cur[:length]
	} else {
		nb := make([]byte, length)
		copy(nb, cur)
		w[f.path] = nb
	}
	c.push(f.path, length, math.MaxInt64)
	c.notify(f.path, inModify, 0)
	return 0
}

// renameDir renames a directory made with mkdirat, carrying along everything
// the overlay holds beneath it.
func (c *Context) renameDir(oldP, newP string) {
	moved := func(p string) (string, bool) {
		if p == oldP {
			return newP, true
		}
		if strings.HasPrefix(p, oldP+"/") {
			return newP + p[len(oldP):], true
		}
		return "", false
	}
	for d := range c.dirs {
		if to, ok := moved(d); ok {
			delete(c.dirs, d)
			c.dirs[to] = true
		}
	}
	for k, data := range c.wfiles {
		if to, ok := moved(k); ok {
			delete(c.wfiles, k)
			c.wfiles[to] = data
			c.moveShared(k, to)
		}
	}
	for _, names := range [][]string{slices.Collect(maps.Keys(c.links)), slices.Collect(maps.Keys(c.fifos)), slices.Collect(maps.Keys(c.xattrs))} {
		for _, p := range names {
			if to, ok := moved(p); ok {
				c.moveSpecial(p, to)
			}
		}
	}
	for f := range c.allFiles() {
		if to, ok := moved(f.path); ok {
			f.path = to
		}
	}
}

func sysUnlinkat(c *Context, a [6]uint64) int64 {
	p := c.resolveAt(a[0], a[1])
	if err := c.refusesChange(p); err != 0 {
		return err
	}
	dir := c.isDir(p)
	r := c.unlink(p, dir, a[2]&0x200 != 0) // AT_REMOVEDIR
	if r == 0 {
		if !dir {
			c.notifyGone(p)
		} else {
			c.notify(p, inDeleteSelf, 0)
		}
		c.notify(p, inDelete|dirBit(dir), 0)
	}
	return r
}

func (c *Context) unlink(p string, dir, rmdir bool) int64 {
	switch {
	case dir && !rmdir:
		return -EISDIR // (bionic's remove() then retries as rmdir)
	case dir && len(c.dirEntries(p)) > 2: // besides "." and ".."
		return -ENOTEMPTY
	case dir && !c.dirs[p]:
		return -EACCES // part of the system image
	case !dir && rmdir:
		if _, _, _, ok := c.pathExists(p); ok {
			return -ENOTDIR
		}
		return -ENOENT
	}
	if c.moveSpecial(p, "") {
		return 0
	}
	if data, ok := c.wstore()[p]; ok {
		delete(c.wfiles, p)
		c.orphan(p, data) // descriptors open on it keep working
		if c.deleted == nil {
			c.deleted = map[string]bool{}
		}
		c.deleted[p] = true
		return 0
	}
	if c.dirs[p] {
		delete(c.dirs, p)
		return 0
	}
	if c.VFS != nil && !c.deleted[p] && c.VFS.Exists(p) {
		if c.deleted == nil {
			c.deleted = map[string]bool{}
		}
		c.deleted[p] = true
		return 0
	}
	return -ENOENT
}

func sysRenameat(c *Context, a [6]uint64) int64 {
	oldP, newP := c.resolveAt(a[0], a[1]), c.resolveAt(a[2], a[3])
	if err := min(c.refusesChange(oldP), c.refusesChange(newP)); err != 0 {
		return err
	}
	isDir := c.isDir(oldP)
	if _, _, _, there := c.pathExists(newP); there && c.watching && oldP != newP {
		if _, _, _, moves := c.pathExists(oldP); moves {
			c.notifyGone(newP)
		}
	}
	r := c.rename(oldP, newP)
	if r == 0 && oldP != newP && c.watching {
		c.cookies++
		c.notify(oldP, inMovedFrom|dirBit(isDir), c.cookies)
		c.notify(newP, inMovedTo|dirBit(isDir), c.cookies)
		c.notify(oldP, inMoveSelf, 0)
		c.moveWatches(oldP, newP)
	}
	return r
}

// sysRenameat2 is renameat with what to do if the new name is taken.
func sysRenameat2(c *Context, a [6]uint64) int64 {
	const noReplace, exchange, whiteout = 1, 2, 4
	oldP, newP := c.resolveAt(a[0], a[1]), c.resolveAt(a[2], a[3])
	_, _, _, there := c.pathExists(newP)
	switch flags := a[4] & 0xffffffff; {
	case flags&^(noReplace|exchange|whiteout) != 0, flags&exchange != 0 && flags != exchange:
		return -EINVAL
	case flags&whiteout != 0:
		return -EPERM // it makes a device
	case flags == noReplace && there:
		return -EEXIST
	case flags == exchange:
		if _, _, _, ok := c.pathExists(oldP); !ok || !there {
			return -ENOENT
		}
		if oldP == newP {
			return 0
		}
		between := [6]uint64{a[0], a[1], a[2], a[3]}
		aside := newP + ".exchanged"
		if err := min(c.refusesChange(oldP), c.refusesChange(newP)); err != 0 {
			return err
		}
		if err := c.rename(newP, aside); err != 0 {
			return err
		}
		if err := sysRenameat(c, between); err != 0 {
			return err
		}
		return c.rename(aside, oldP)
	}
	return sysRenameat(c, a)
}

func (c *Context) rename(oldP, newP string) int64 {
	if oldP == newP {
		// Renaming a file onto itself does nothing. (It used to store the data
		// under the new name and then delete the old one — the same key.)
		if _, _, _, ok := c.pathExists(oldP); ok {
			return 0
		}
		return -ENOENT
	}
	if _, _, _, ok := c.pathExists(oldP); ok {
		c.moveSpecial(newP, "")
		if c.moveSpecial(oldP, newP) {
			delete(c.wfiles, newP)
			return 0
		}
	}
	if data, ok := c.wstore()[oldP]; ok {
		if displaced, had := c.wfiles[newP]; had {
			c.orphan(newP, displaced)
		}
		c.wfiles[newP] = data
		delete(c.wfiles, oldP)
		c.moveShared(oldP, newP)
		// Descriptors follow the file to its new name; left on the old one,
		// the next write through them would recreate it.
		for f := range c.allFiles() {
			if f.writable && f.path == oldP {
				f.path = newP
			}
		}
		if c.deleted == nil {
			c.deleted = map[string]bool{}
		}
		c.deleted[oldP] = true // do not fall back to a read-only copy of it
		delete(c.deleted, newP)
		return 0
	}
	if c.dirs[oldP] {
		c.renameDir(oldP, newP)
		return 0
	}
	if c.VFS != nil && !c.deleted[oldP] {
		if data, err := c.VFS.Read(oldP); err == nil {
			c.wstore()[newP] = append([]byte(nil), data...)
			if c.deleted == nil {
				c.deleted = map[string]bool{}
			}
			c.deleted[oldP] = true
			delete(c.deleted, newP)
			return 0
		}
	}
	return -ENOENT
}

func sysMkdirat(c *Context, a [6]uint64) int64 {
	p := c.resolveAt(a[0], a[1])
	if _, _, _, ok := c.pathExists(p); ok {
		return -EEXIST
	}
	if err := c.refuses(p, Write); err != 0 {
		return err
	}
	// (A missing parent is not an error: the VFS does not model most of the
	// directories a real device has.)
	if c.dirs == nil {
		c.dirs = map[string]bool{}
	}
	c.dirs[p] = true
	c.touch(p)
	c.notify(p, inCreate|inIsDir, 0)
	if c.Verbose {
		fmt.Printf("[mkdirat] %q -> 0\n", p)
	}
	return 0
}

func sysLseek(c *Context, a [6]uint64) int64 {
	f := c.fdTable()[int32(a[0])]
	if f == nil {
		return -EBADF
	}
	if f.reads() || f.writes() || f.kind == fkSocket {
		return -ESPIPE
	}
	off, whence := int64(a[1]), a[2]
	var next int64
	switch whence {
	case 0: // SEEK_SET
		next = off
	case 1: // SEEK_CUR
		next = f.pos + off
	case 2: // SEEK_END
		next = int64(len(c.fileData(f))) + off
	default:
		return -EINVAL
	}
	if next < 0 {
		return -EINVAL
	}
	f.pos = next
	return f.pos
}

func (c *Context) pathExists(p string) (size int64, isDir bool, mode uint32, ok bool) {
	if other, self, foreign := c.foreign(p); foreign {
		c.within(other, func() { size, isDir, mode, ok = c.pathExists(self) })
		return size, isDir, mode, ok
	}
	switch p {
	case "/dev/null", "/dev/zero", "/dev/urandom", "/dev/random", "/dev/ashmem", "/dev/binder":
		return 0, false, 0x21b6, true // S_IFCHR|0666
	}
	if target, ok := c.links[p]; ok {
		return int64(len(target)), false, modeLink | 0o777, true
	}
	if strings.HasPrefix(p, "/proc/") {
		if _, ok := c.procLink(p); ok {
			return 0, false, modeLink | 0o777, true
		}
	}
	if id, ok := c.fifos[p]; ok {
		if id < 0 {
			return 0, false, modeSocket | 0o700, true
		}
		return 0, false, modeFIFO | 0o600, true
	}
	if c.isDir(p) {
		if c.VFS != nil {
			if mode, _, ok := c.VFS.Mode(p); ok {
				return 4096, true, mode, true
			}
		}
		return 4096, true, 0x41ed, true // S_IFDIR|0755
	}
	if w, okW := c.wstore()[p]; okW {
		return int64(len(w)), false, 0x81a4, true
	}
	if c.deleted[p] {
		return 0, false, 0, false
	}
	if p == "/proc/self/mem" || p == "/proc/"+strconv.Itoa(c.Pid)+"/mem" {
		return 0, false, modeFile | 0o600, true
	}
	if c.VFS != nil {
		if mode, sealed, ok := c.VFS.Mode(p); sealed {
			return c.VFS.SealedSize(p), false, mode, true
		} else if ok && c.VFS.Exists(p) {
			n, _ := c.VFS.Size(p)
			if strings.HasPrefix(p, "/proc/") {
				n = 0
			}
			return n, false, mode, true
		}
		if n, found := c.VFS.Size(p); found {
			if strings.HasPrefix(p, "/proc/") || strings.HasPrefix(p, "/sys/") {
				return 0, false, modeFile | 0o444, true
			}
			return n, false, 0x81a4, true
		}
		if c.VFS.Exists(p) {
			return 0, false, 0x81a4, true
		}
	}
	return 0, false, 0, false
}

func sysFaccessat(c *Context, a [6]uint64) int64 {
	p, err := c.followAt(a[0], a[1])
	if err != 0 {
		return err
	}
	const readable, writable = 4, 2
	if a[2]&writable != 0 && c.refuses(p, Write) == -EROFS {
		if _, _, _, ok := c.pathExists(p); ok || c.refuses(p, Look) != 0 {
			return -EROFS
		}
	}
	if err := c.refuses(p, Look); err != 0 {
		return err
	}
	if _, _, _, ok := c.pathExists(p); !ok {
		return -ENOENT
	}
	if a[2]&readable != 0 {
		err = c.refuses(p, Read)
	}
	if err == 0 && a[2]&writable != 0 {
		err = c.refuses(p, Write)
	}
	return err
}

// Inode is the number of the file at a path.
func (c *Context) Inode(p string) (dev, ino uint64) {
	x := c.place(p)
	return x.Dev, x.Ino
}

// inoFor derives a stable, non-zero inode number from a guest path.
func inoFor(p string) uint64 {
	// FNV-1a's mixing step.
	h := uint64(1469598103934665603)
	for i := 0; i < len(p); i++ {
		h = (h ^ uint64(p[i])) * 1099511628211
	}
	// The file systems of Android number their files with 32 bits, and in 32-bit code
	// libc keeps no more than that.
	return max(1, uint64(uint32(h^h>>32)))
}

// writeStat fills a Linux arm64 `struct stat` (128 bytes).
func writeStat(c *Context, addr uint64, size int64, isDir bool, p string) error {
	mode := uint32(0x81a4) // S_IFREG|0644
	if isDir {
		mode = 0x41ed // S_IFDIR|0755
	}
	return writeStatMode(c, addr, size, mode, inoFor(p), c.ownerOf(p), p)
}

// writeStatMode is writeStat with an explicit st_mode (character devices etc.).
func writeStatMode(c *Context, addr uint64, size int64, mode uint32, ino uint64, owner uint32, p string) error {
	var st [128]byte
	where := Place{Dev: 1, Ino: ino}
	if p != "" {
		where = c.place(p)
	}
	binary.LittleEndian.PutUint64(st[0:], where.Dev) // st_dev
	binary.LittleEndian.PutUint64(st[8:], where.Ino) // st_ino
	if m, ok := c.modes[ino]; ok {
		mode = m
	}
	times := c.allTimes(ino, where)
	for i, t := range times { // st_atim, st_mtim, st_ctim
		sec, nsec := spec(t)
		binary.LittleEndian.PutUint64(st[72+16*i:], sec)
		binary.LittleEndian.PutUint64(st[80+16*i:], nsec)
	}
	binary.LittleEndian.PutUint32(st[16:], mode)                   // st_mode
	binary.LittleEndian.PutUint32(st[20:], 1)                      // st_nlink
	binary.LittleEndian.PutUint32(st[24:], owner)                  // st_uid
	binary.LittleEndian.PutUint32(st[28:], owner)                  // st_gid
	binary.LittleEndian.PutUint64(st[48:], uint64(size))           // st_size
	binary.LittleEndian.PutUint32(st[56:], 0x1000)                 // st_blksize
	binary.LittleEndian.PutUint64(st[64:], uint64((size+511)/512)) // st_blocks
	if c.Arm32 {
		return c.B.MemWrite(addr, c.stat64(st[:], times))
	}
	return c.B.MemWrite(addr, st[:])
}

func sysFstat(c *Context, a [6]uint64) int64 {
	fd := int32(a[0])
	f := c.fdTable()[fd]
	if f == nil {
		if fd >= 0 && fd <= 2 {
			if err := writeStatMode(c, a[1], 0, 0x2190, uint64(fd)+1, 0, ""); err != nil {
				return -EFAULT
			}
			return 0
		}
		return -EBADF
	}
	switch f.kind {
	case fkNull, fkZero, fkRandom:
		if err := writeStatMode(c, a[1], 0, 0x21b6, inoFor(f.path), 0, f.path); err != nil {
			return -EFAULT
		}
		return 0
	case fkDir:
		if err := writeStat(c, a[1], 4096, true, f.path); err != nil {
			return -EFAULT
		}
		return 0
	case fkSocket:
		if err := writeStatMode(c, a[1], 0, modeSocket|0o777, uint64(0x9000+f.pipeID), c.User(), ""); err != nil {
			return -EFAULT
		}
		return 0
	case fkPipeR, fkPipeW, fkPipeRW:
		if err := writeStatMode(c, a[1], 0, 0x1180, uint64(0x9000+f.pipeID), c.User(), ""); err != nil { // S_IFIFO|0600
			return -EFAULT
		}
		return 0
	}
	size, _, mode, ok := c.pathExists(f.path)
	if ok && mode&modeType == modeFile {
		if strings.HasPrefix(f.path, "/proc/") {
			size = 0
		} else {
			size = int64(len(c.fileData(f)))
		}
		if writeStatMode(c, a[1], size, mode, inoFor(f.path), c.ownerOf(f.path), f.path) != nil {
			return -EFAULT
		}
		return 0
	}
	if err := writeStat(c, a[1], int64(len(c.fileData(f))), false, f.path); err != nil {
		return -EFAULT
	}
	return 0
}

func sysNewfstatat(c *Context, a [6]uint64) int64 {
	const atEmptyPath = 0x1000
	if a[3]&atEmptyPath != 0 && c.readCStr(a[1]) == "" {
		return sysFstat(c, [6]uint64{a[0], a[2]})
	}
	p, err := c.followUnless(a[0], a[1], a[3], atSymlinkNofollow)
	if err != 0 {
		return err
	}
	if err := c.refuses(p, Look); err != 0 {
		return err
	}
	size, _, mode, ok := c.pathExists(p)
	if !ok {
		if c.Verbose {
			fmt.Printf("[newfstatat] %q -> ENOENT\n", p)
		}
		return -ENOENT
	}
	if err := writeStatMode(c, a[2], size, mode, inoFor(p), c.ownerOf(p), p); err != nil {
		return -EFAULT
	}
	if c.Verbose {
		fmt.Printf("[newfstatat] %q -> size=%d mode=%#x\n", p, size, mode)
	}
	return 0
}

// sysStatfs / sysFstatfs fills Linux LP64 `struct statfs` (120 bytes) with
// what the device has (FileSystems, Storage).
func sysStatfs(c *Context, a [6]uint64) int64 {
	p, err := c.statfsPath(a[0])
	if err != 0 {
		return err
	}
	return c.statfs(p, a[1])
}

func (c *Context) statfsPath(at uint64) (string, int64) {
	p, err := c.followAt(workDirFd, at)
	if err != 0 {
		return "", err
	}
	if err := c.refuses(p, Look); err != 0 {
		return "", err
	}
	if _, _, _, ok := c.pathExists(p); !ok {
		return "", -ENOENT
	}
	return p, 0
}

func sysFstatfs(c *Context, a [6]uint64) int64 {
	if err := onFd(c, a); err != 0 {
		return err
	}
	p := "/dev/null"
	if f := c.fdTable()[int32(a[0])]; f != nil {
		p = f.path
	}
	return c.statfs(p, a[1])
}

// The disk, if nobody says which: 16 GiB, half of it free.
const (
	diskBlockSize = 4096
	diskBlocks    = 16 << 30 / diskBlockSize
	diskFree      = 8 << 30 / diskBlockSize
)

func (c *Context) statfs(p string, at uint64) int64 {
	var st [120]byte
	put := func(off int, v uint64) { binary.LittleEndian.PutUint64(st[off:], v) }
	blocks, free := c.disk(p)
	put(0, c.fileSystem(p))
	put(8, diskBlockSize) // f_bsize
	put(16, blocks)       // f_blocks
	put(24, free)         // f_bfree
	put(32, free)         // f_bavail
	files, unused := c.nodes(p, blocks, free)
	put(40, files)  // f_files
	put(48, unused) // f_ffree
	where := c.place(p)
	put(56, where.Volume)  // f_fsid
	put(80, where.Flags)   // f_flags
	put(64, 255)           // f_namelen
	put(72, diskBlockSize) // f_frsize
	if err := c.B.MemWrite(at, st[:]); err != nil {
		return -EFAULT
	}
	return 0
}

func sysGetresugid(c *Context, a [6]uint64) int64 {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], c.User())
	for i := 0; i < 3; i++ {
		if a[i] != 0 {
			if err := c.B.MemWrite(a[i], b[:]); err != nil {
				return -EFAULT
			}
		}
	}
	return 0
}

func sysExit(c *Context, a [6]uint64) int64 {
	c.Exited = true
	c.ExitCode = int(int32(a[0]))
	if c.Verbose {
		fmt.Printf("[syscall] exit_group(%d) — guest requested exit; stopping\n", c.ExitCode)
	}
	_ = c.B.Stop()
	return 0
}

func sysBrk(c *Context, a [6]uint64) int64 {
	if c.brkCur == 0 {
		c.brkCur = BrkBase
	}
	want := a[0]
	if want == 0 || want < BrkBase || want > brkLimit {
		return int64(c.brkCur)
	}
	switch hi, lo := pageUp(want), pageUp(c.brkCur); {
	case hi > lo:
		if err := c.B.MemMap(lo, hi-lo, emu.ProtRead|emu.ProtWrite); err != nil {
			return int64(c.brkCur)
		}
	case hi < lo:
		// Give the pages back, as Linux does. Leaving them mapped made every
		// later attempt to grow the break fail on the overlap.
		_ = c.B.MemUnmap(hi, lo-hi)
	}
	c.brkCur = want
	return int64(want)
}

// Now is the guest's idea of the current time.
func (c *Context) Now() time.Time {
	if c.Epoch != 0 {
		return time.Unix(c.Epoch, 0).Add(c.slept)
	}
	return time.Now()
}

// Clock ids (time.h).
const (
	clockRealtime       = 0
	ClockMonotonic      = 1
	clockProcessCPU     = 2
	clockThreadCPU      = 3
	clockMonotonicRaw   = 4
	clockRealtimeCoarse = 5
	clockMonoCoarse     = 6
	clockBoottime       = 7
	clockRealtimeAlarm  = 8
	clockBoottimeAlarm  = 9
)

// Elapsed is the time since the emulator booted: skipped sleeps on a pinned
// clock, host time otherwise.
func (c *Context) Elapsed() time.Duration {
	if c.Epoch != 0 {
		return c.slept
	}
	if c.booted.IsZero() {
		c.booted = time.Now()
	}
	return time.Since(c.booted)
}

// SinceBoot is how long the device has been up.
func (c *Context) SinceBoot() time.Duration { return c.Uptime + c.Elapsed() }

// Clock reads a clock as time since its own zero: 1970 for the real-time ones,
// the device's boot for the monotonic ones, the start of the process for CPU time.
func (c *Context) Clock(id int32) (time.Duration, bool) {
	switch id {
	case clockRealtime, clockRealtimeCoarse, clockRealtimeAlarm:
		return time.Duration(c.Now().UnixNano()), true
	case ClockMonotonic, clockMonotonicRaw, clockMonoCoarse, clockBoottime, clockBoottimeAlarm:
		return c.SinceBoot(), true
	case clockProcessCPU, clockThreadCPU:
		return c.Elapsed(), true
	}
	if id < 0 { // the CPU clock of a process or thread, from clock_getcpuclockid
		return c.Elapsed(), true
	}
	return 0, false
}

// AdvanceClock accounts for a sleep of d that the emulator skipped. Only a
// pinned clock needs it: it would otherwise stand still, and a guest that sleeps
// until some time has passed would never get there. The host clock is left alone
// because it moves by itself; adding skipped sleeps to it would make the guest
// run ahead of real time, further with every call.
func (c *Context) AdvanceClock(d time.Duration) {
	if c.Epoch != 0 && d > 0 {
		c.slept += d
	}
}

// spin lets a program that does nothing but read the clock see it move. A pinned one
// would keep it in that loop for good: libc++ waits so for the first microseconds.
func (c *Context) spin() {
	const patience = 100
	if c.spins++; c.spins >= patience {
		c.AdvanceClock(min(time.Microsecond<<min(c.spins/patience, 20), 10*time.Millisecond))
	}
}

func sysClockGettime(c *Context, a [6]uint64) int64 {
	now, ok := c.Clock(int32(a[0]))
	if !ok {
		return -EINVAL
	}
	c.spin()
	return c.putWords(a[1], uint64(now/time.Second), uint64(now%time.Second))
}

func sysGetcpu(c *Context, a [6]uint64) int64 {
	for _, p := range a[:2] { // cpu 0, node 0
		if p != 0 && c.B.MemWrite(p, make([]byte, 4)) != nil {
			return -EFAULT
		}
	}
	return 0
}

func sysClockGetres(c *Context, a [6]uint64) int64 {
	if _, ok := c.Clock(int32(a[0])); !ok {
		return -EINVAL
	}
	if a[1] == 0 {
		return 0
	}
	return c.putWords(a[1], 0, 1) // 1 ns
}

func sysGettimeofday(c *Context, a [6]uint64) int64 {
	c.spin()
	if a[0] == 0 {
		return 0
	}
	now := c.Now()
	return c.putWords(a[0], uint64(now.Unix()), uint64(now.Nanosecond()/1000))
}

func sysTimes(c *Context, a [6]uint64) int64 {
	if a[0] != 0 && c.putWords(a[0], 10, 2, 0, 0) != 0 {
		return -EFAULT
	}
	return int64(c.SinceBoot() / (10 * time.Millisecond)) // clock ticks, 100 a second
}

func sysGetrusage(c *Context, a [6]uint64) int64 {
	if a[1] == 0 {
		return 0
	}
	return c.putWords(a[1], make([]uint64, 18)...) // two times and fourteen counts
}

// Random fills b from the guest's source of random numbers.
func (c *Context) Random(b []byte) { _ = c.randRead(b) }

func sysGetrandom(c *Context, a [6]uint64) int64 {
	dst, n := a[0], a[1]
	if n > maxRWLen {
		n = maxRWLen
	}
	buf := make([]byte, min(n, 4096))
	var done uint64
	for done < n {
		b := buf
		if rem := n - done; rem < uint64(len(b)) {
			b = b[:rem]
		}
		if err := c.randRead(b); err != nil {
			if done == 0 {
				return -EINVAL
			}
			break
		}
		if err := c.B.MemWrite(dst+done, b); err != nil {
			if done == 0 {
				return -EFAULT
			}
			break
		}
		done += uint64(len(b))
	}
	return int64(done)
}

func sysMunmap(c *Context, a [6]uint64) int64 {
	if a[1] == 0 || a[0]&0xfff != 0 || a[1] > maxReserveLen {
		return -EINVAL
	}
	c.unmapRange(a[0], pageUp(a[1]))
	return 0
}

// unmapRange removes [addr, addr+size) from the allocator table and from the
// engine.
//
// munmap may cover pages that are not mapped — a range spanning a hole, or one
// that is partly gone already — and simply skips them. The engines do not:
// they reject an unmap that touches any unmapped page. Passing the range
// through whole therefore dropped it from the table while every page in it
// stayed mapped on the engine, and the next mmap handed those addresses out
// again only to fail there. So the engine is asked once per mapped piece.
func (c *Context) unmapRange(addr, size uint64) {
	if c.hasFile(addr, addr+size) {
		c.beforeUnmap()
		defer c.afterUnmap()
	}
	if c.Mem == nil {
		_ = c.B.MemUnmap(addr, size)
		return
	}
	end := addr + size
	regs := c.Mem.Regions()
	i := sort.Search(len(regs), func(i int) bool { return regs[i].End() > addr })
	tracked := false
	for ; i < len(regs) && regs[i].Addr < end; i++ {
		lo, hi := max(regs[i].Addr, addr), min(regs[i].End(), end)
		_ = c.B.MemUnmap(lo, hi-lo) // nothing to do if it is Unbacked
		tracked = true
	}
	if !tracked {
		// Not allocator memory (the brk heap, a module segment): best effort.
		_ = c.B.MemUnmap(addr, size)
	}
	c.Mem.Munmap(addr, size)
}

func sysMprotect(c *Context, a [6]uint64) int64 {
	const growsDown, growsUp = 0x01000000, 0x02000000
	guarded := 0
	if a[2]&emu.ProtBTI != 0 && c.HasBTI && !c.Arm32 {
		guarded = emu.ProtBTI
	}
	switch rest := a[2] &^ uint64(emu.ProtAll|guarded); {
	case a[0]&0xfff != 0, rest&^(growsDown|growsUp) != 0, rest == growsDown|growsUp:
		return -EINVAL
	case a[1] == 0:
		return 0
	}
	a[2] &= emu.ProtAll
	if a[2]&(emu.ProtWrite|emu.ProtExec) != 0 {
		c.CodeTouched = true
	}
	if c.Mem != nil {
		if r, ok := c.Mem.Find(a[0]); ok && r.File.Denied&int(a[2]) != 0 {
			return -EACCES
		}
		if done, r := c.protectReserved(a[0]&^0xfff, pageUp(a[1]), int(a[2])); done {
			return r
		}
		_ = c.Mem.Protect(a[0], a[1], int(a[2]))
	}
	if err := c.B.MemProtect(a[0]&^0xfff, pageUp(a[1]), int(a[2])|guarded); err != nil {
		return -ENOMEM
	}
	return 0
}

// protectReserved is mprotect of a range that has reserved addresses in it: with any
// access, they get their pages now. done is false if there are none.
func (c *Context) protectReserved(addr, size uint64, prot int) (done bool, ret int64) {
	end := addr + size
	regs := c.Mem.Regions()
	i := sort.Search(len(regs), func(i int) bool { return regs[i].End() > addr })
	last := i
	for ; last < len(regs) && regs[last].Addr < end; last++ {
		done = done || regs[last].Unbacked
	}
	if !done {
		return false, 0
	}
	at := addr
	for _, r := range regs[i:last] {
		lo, hi := max(r.Addr, addr), min(r.End(), end)
		if lo != at {
			return true, -ENOMEM // a hole
		}
		at = hi
		var err error
		switch {
		case !r.Unbacked:
			err = c.B.MemProtect(lo, hi-lo, prot)
		case prot != emu.ProtNone:
			if hi-lo > maxMapLen {
				return true, -ENOMEM
			}
			err = c.B.MemMap(lo, hi-lo, prot)
		}
		if err != nil {
			return true, -ENOMEM
		}
	}
	if at != end {
		return true, -ENOMEM
	}
	_ = c.Mem.Protect(addr, size, prot)
	return true, 0
}

func pageUp(x uint64) uint64 { return (x + 0xfff) &^ 0xfff }

// descFileMap tags a file-backed mapping in the Space so madvise can tell it
// from anonymous memory.
const descFileMap = "mmap-file"

const madvDontNeed = 4

var zeroChunk [64 << 10]byte

// sysMadvise implements the one advice value with a visible effect:
// MADV_DONTNEED on private anonymous memory drops the pages, so the next read
// sees zeros. bionic's jemalloc depends on that — it purges freed runs with
// MADV_DONTNEED and then hands them out through calloc() without clearing them
// again. Treating the call as a no-op made calloc() return whatever the previous
// owner of the block had left there.
func sysMadvise(c *Context, a [6]uint64) int64 {
	addr, length := a[0], a[1]
	if int32(a[2]) != madvDontNeed || length == 0 {
		return 0
	}
	if addr&0xfff != 0 {
		return -EINVAL
	}
	end := addr + pageUp(length)
	if end <= addr {
		return -EINVAL
	}
	if c.Mem == nil {
		c.zeroRange(addr, end)
		return 0
	}
	regs := c.Mem.Regions()
	i := sort.Search(len(regs), func(i int) bool { return regs[i].End() > addr })
	for ; i < len(regs) && regs[i].Addr < end; i++ {
		// A file-backed private mapping would revert to the file's contents,
		// which the Space does not keep; leave those pages as they are.
		if regs[i].Desc == descFileMap || regs[i].Unbacked {
			continue
		}
		c.zeroRange(max(regs[i].Addr, addr), min(regs[i].End(), end))
	}
	return 0
}

// zeroRange clears [lo, hi) in guest memory, skipping anything unmapped.
func (c *Context) zeroRange(lo, hi uint64) {
	for lo < hi {
		n := min(hi-lo, uint64(len(zeroChunk)))
		if c.B.MemWrite(lo, zeroChunk[:n]) != nil && n > 0x1000 {
			// Part of the chunk is unmapped: retry page by page.
			for p := lo; p < lo+n; p += 0x1000 {
				_ = c.B.MemWrite(p, zeroChunk[:0x1000])
			}
		}
		lo += n
	}
}

func sysUname(c *Context, a [6]uint64) int64 {
	var buf [6 * 65]byte
	set := func(i int, s string) { copy(buf[i*65:i*65+64], s) }
	set(0, "Linux")
	set(1, "localhost")
	set(2, cmp.Or(c.Release, "4.14.117-gonidbg"))
	set(3, cmp.Or(c.Version, "#1 SMP PREEMPT"))
	set(4, c.machine())
	set(5, "localdomain")
	if err := c.B.MemWrite(a[0], buf[:]); err != nil {
		return -EFAULT
	}
	return 0
}

// Usage is how much of the machine is in use, in bytes, and how many threads wanted to run
// in the last 1, 5 and 15 minutes.
type Usage struct {
	MemFree, Shared, Buffers, SwapTotal, SwapFree uint64
	// Full is how much of the disk is in use, from 0 to 1, and Written what has been
	// written since.
	Full    float64
	Written uint64
	Loads   [3]float64
}

func sysSysinfo(c *Context, a [6]uint64) int64 {
	total, now := cmp.Or(c.MemTotal, 4<<30), Usage{MemFree: cmp.Or(c.MemFree, 2<<30)}
	if c.Usage != nil {
		now = c.Usage()
	}
	unit := uint64(1)
	if c.Arm32 { // too much for a long: it is counted in pages
		unit = 4096
	}
	info := make([]uint64, 14, 16) // up to mem_unit
	info[0] = uint64(c.SinceBoot() / time.Second)
	for i, l := range now.Loads {
		info[1+i] = uint64(l * (1 << 16))
	}
	info[4], info[5], info[6], info[7] = total/unit, now.MemFree/unit, now.Shared/unit, now.Buffers/unit
	info[8], info[9] = now.SwapTotal/unit, now.SwapFree/unit
	info[10] = 64 // procs
	info[13] = unit
	if c.Arm32 {
		info = info[:16]
	}
	return c.putWords(a[0], info...)
}

func sysReadlinkat(c *Context, a [6]uint64) int64 {
	p := c.resolveAt(a[0], a[1])
	if err := c.refuses(p, Look); err != 0 {
		return err
	}
	target, linked := c.links[p]
	if !linked {
		target, linked = c.procLink(p)
	}
	switch {
	case linked:
	default:
		if _, _, _, exists := c.pathExists(p); exists {
			return -EINVAL // no link
		}
		if c.Verbose {
			fmt.Printf("[readlinkat] %q -> ENOENT\n", p)
		}
		return -ENOENT
	}
	n := uint64(len(target))
	if n > a[3] {
		n = a[3]
	}
	if err := c.B.MemWrite(a[2], []byte(target)[:n]); err != nil {
		return -EFAULT
	}
	return int64(n)
}

func (c *Context) dirEntries(dir string) []vfs.DirEntry {
	seen := map[string]bool{".": true, "..": true}
	out := []vfs.DirEntry{
		{Name: ".", IsDir: true},
		{Name: "..", IsDir: true},
	}
	add := func(name string, isDir bool) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, vfs.DirEntry{Name: name, IsDir: isDir})
	}

	if dir == "/proc/self/fd" || dir == "/proc/"+strconv.Itoa(c.Pid)+"/fd" {
		add("0", false)
		add("1", false)
		add("2", false)
		var fds []int
		for fd := range c.fdTable() {
			fds = append(fds, int(fd))
		}
		sort.Ints(fds)
		for _, fd := range fds {
			add(strconv.Itoa(fd), false)
		}
		return out
	}

	if c.VFS != nil {
		if ents, ok := c.VFS.ListDir(dir); ok {
			for _, e := range ents {
				if !c.deleted[path.Join(dir, e.Name)] {
					add(e.Name, e.IsDir)
				}
			}
		}
	}

	prefix := dir + "/"
	if dir == "/" {
		prefix = "/"
	}
	for k := range c.wfiles {
		if strings.HasPrefix(k, prefix) {
			rest := strings.TrimPrefix(k, prefix)
			if i := strings.IndexByte(rest, '/'); i >= 0 {
				add(rest[:i], true)
			} else {
				add(rest, false)
			}
		}
	}
	for _, special := range []iter.Seq[string]{maps.Keys(c.links), maps.Keys(c.fifos)} {
		for k := range special {
			if path.Dir(k) == dir {
				add(path.Base(k), false)
			}
		}
	}
	for k := range c.dirs {
		if strings.HasPrefix(k, prefix) {
			rest := strings.TrimPrefix(k, prefix)
			if rest == "" {
				continue
			}
			if i := strings.IndexByte(rest, '/'); i >= 0 {
				add(rest[:i], true)
			} else {
				add(rest, true)
			}
		}
	}
	// The overlay and directory sets are Go maps, so without this the order
	// changed from call to call. getdents64 walks the listing by index across
	// calls: a listing longer than one buffer could then skip or repeat
	// entries, and two runs with a pinned clock and seed still differed.
	sort.Slice(out[2:], func(i, j int) bool { return out[2+i].Name < out[2+j].Name })
	return out
}

// sysGetdents64 enumerates directory entries as `struct linux_dirent64`.
func sysGetdents64(c *Context, a [6]uint64) int64 {
	f := c.fdTable()[int32(a[0])]
	if f == nil {
		return -EBADF
	}
	if f.kind != fkDir {
		return -ENOTDIR
	}
	bufAddr, bufSize := a[1], a[2]
	ents := c.dirEntries(f.path)
	if int(f.pos) >= len(ents) {
		return 0
	}

	var buf []byte
	idx := int(f.pos)
	for idx < len(ents) {
		e := ents[idx]
		recLen := (19 + len(e.Name) + 1 + 7) &^ 7
		if uint64(len(buf)+recLen) > bufSize {
			if len(buf) == 0 {
				return -EINVAL
			}
			break
		}
		rec := make([]byte, recLen)
		fullPath := path.Join(f.path, e.Name)
		dtype := byte(8) // DT_REG
		if e.IsDir {
			dtype = 4 // DT_DIR
		}
		if f.path == "/proc/self/fd" && e.Name != "." && e.Name != ".." {
			dtype = 10 // DT_LNK
		}
		if _, ok := c.links[fullPath]; ok {
			dtype = 10
		}
		if id, ok := c.fifos[fullPath]; ok {
			dtype = 1 // DT_FIFO
			if id < 0 {
				dtype = 12 // DT_SOCK
			}
		}
		_, ino := c.Inode(fullPath)
		binary.LittleEndian.PutUint64(rec[0:], ino)
		binary.LittleEndian.PutUint64(rec[8:], uint64(idx+1))
		binary.LittleEndian.PutUint16(rec[16:], uint16(recLen))
		rec[18] = dtype
		copy(rec[19:], e.Name)
		buf = append(buf, rec...)
		idx++
	}
	if err := c.B.MemWrite(bufAddr, buf); err != nil {
		return -EFAULT
	}
	f.pos = int64(idx)
	return int64(len(buf))
}

func sysGetcwd(c *Context, a [6]uint64) int64 {
	cwd := []byte(c.workDir() + "\x00")
	if uint64(len(cwd)) > a[1] {
		return -ERANGE
	}
	if err := c.B.MemWrite(a[0], cwd); err != nil {
		return -EFAULT
	}
	return int64(len(cwd))
}

func sysSchedGetaffinity(c *Context, a [6]uint64) int64 {
	tid, err := c.task(a[0])
	if err != 0 {
		return err
	}
	n := min(a[1], 8)
	if n*8 < uint64(cmp.Or(c.Cores, 8)) || a[1]%4 != 0 {
		return -EINVAL // it does not fit
	}
	mask := binary.LittleEndian.AppendUint64(nil, uint64(c.Affinity(tid)))
	if err := c.B.MemWrite(a[2], mask[:n]); err != nil {
		return -EFAULT
	}
	return int64(n)
}

func sysStatx(c *Context, a [6]uint64) int64 {
	p, err := c.followUnless(a[0], a[1], a[2], atSymlinkNofollow)
	if err != 0 {
		return err
	}
	if err := c.refuses(p, Look); err != 0 {
		return err
	}
	size, _, mode, ok := c.pathExists(p)
	if !ok {
		if c.Verbose {
			fmt.Printf("[statx] %q -> ENOENT\n", p)
		}
		return -ENOENT
	}
	var st [256]byte
	binary.LittleEndian.PutUint32(st[0:], 0x7ff)         // stx_mask
	binary.LittleEndian.PutUint32(st[4:], 0x1000)        // stx_blksize
	binary.LittleEndian.PutUint32(st[16:], 1)            // stx_nlink
	binary.LittleEndian.PutUint32(st[20:], c.ownerOf(p)) // stx_uid
	binary.LittleEndian.PutUint32(st[24:], c.ownerOf(p)) // stx_gid
	binary.LittleEndian.PutUint16(st[28:], uint16(mode)) // stx_mode
	where := c.place(p)
	binary.LittleEndian.PutUint64(st[32:], where.Ino)                                   // stx_ino
	binary.LittleEndian.PutUint32(st[136:], uint32(where.Dev>>8&0xfff))                 // stx_dev_major
	binary.LittleEndian.PutUint32(st[140:], uint32(where.Dev&0xff|where.Dev>>12&^0xff)) // stx_dev_minor
	times := c.allTimes(inoFor(p), where)
	for at, t := range map[int]time.Duration{64: times[0], 96: times[2], 112: times[1]} { // stx_atime, stx_ctime, stx_mtime
		sec, nsec := spec(t)
		binary.LittleEndian.PutUint64(st[at:], sec)
		binary.LittleEndian.PutUint32(st[at+8:], uint32(nsec))
	}
	binary.LittleEndian.PutUint64(st[40:], uint64(size))           // stx_size
	binary.LittleEndian.PutUint64(st[48:], uint64((size+511)/512)) // stx_blocks
	if err := c.B.MemWrite(a[4], st[:]); err != nil {
		return -EFAULT
	}
	return 0
}
