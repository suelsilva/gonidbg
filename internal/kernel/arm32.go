package kernel

import (
	"encoding/binary"
	"fmt"
	"sync"
	"time"

	"github.com/suelsilva/gonidbg/internal/emu"
)

// System calls of 32-bit ARM code. They have numbers of their own (the EABI's, in
// R7), 64-bit arguments in pairs of registers, and structures made of 32-bit longs
// (see words.go).
//
// Most are the same call as arm64's of that name. arm32Calls turns the others into
// one of those, mainly the old forms that arm64 left out, and arm32Handlers has what
// remains. A number in none of them is not implemented, and fails with ENOSYS.

// arm32Call marks the number of a call that is only for 32 bits.
const arm32Call = 1 << 32

const (
	arm32Cacheflush = 0xf0002
	arm32SetTLS     = 0xf0005
)

// arm32Names has every call by its EABI number, named as the arm64 one when there
// is one that does the same.
var arm32Names = map[uint64]string{
	1: "exit", 2: "fork", 3: "read", 4: "write", 5: "open", 6: "close", 8: "creat", 9: "link", 10: "unlink", 11: "execve", 12: "chdir",
	14: "mknod", 15: "chmod", 19: "lseek", 20: "getpid", 26: "ptrace", 29: "pause", 33: "access", 34: "nice", 36: "sync", 37: "kill", 38: "rename",
	39: "mkdir", 40: "rmdir", 41: "dup", 42: "pipe", 43: "times", 45: "brk", 54: "ioctl", 55: "fcntl", 57: "setpgid", 60: "umask", 63: "dup2",
	64: "getppid", 65: "getpgrp", 66: "setsid", 67: "sigaction", 72: "sigsuspend", 73: "sigpending", 75: "setrlimit", 77: "getrusage", 78: "gettimeofday", 79: "settimeofday",
	83: "symlink", 85: "readlink", 88: "reboot", 91: "munmap", 92: "truncate", 93: "ftruncate", 94: "fchmod", 96: "getpriority", 97: "setpriority",
	104: "setitimer", 105: "getitimer", 114: "wait4", 116: "sysinfo", 118: "fsync", 119: "sigreturn", 120: "clone", 122: "uname",
	125: "mprotect", 126: "sigprocmask", 132: "getpgid", 133: "fchdir", 136: "personality", 140: "_llseek", 141: "getdents", 142: "_newselect",
	143: "flock", 144: "msync", 145: "readv", 146: "writev", 147: "getsid", 148: "fdatasync", 150: "mlock", 151: "munlock", 152: "mlockall",
	153: "munlockall", 154: "sched_setparam", 155: "sched_getparam", 156: "sched_setscheduler", 157: "sched_getscheduler", 158: "sched_yield",
	159: "sched_get_priority_max", 160: "sched_get_priority_min", 162: "nanosleep", 163: "mremap", 168: "poll", 172: "prctl", 173: "rt_sigreturn",
	174: "rt_sigaction", 175: "rt_sigprocmask", 176: "rt_sigpending", 177: "rt_sigtimedwait", 178: "rt_sigqueueinfo", 179: "rt_sigsuspend",
	180: "pread64", 181: "pwrite64", 183: "getcwd", 186: "sigaltstack", 187: "sendfile", 190: "vfork", 191: "getrlimit", 192: "mmap2",
	193: "truncate64", 194: "ftruncate64", 195: "stat64", 196: "lstat64", 197: "fstat", 199: "getuid", 200: "getgid", 201: "geteuid", 202: "getegid",
	203: "setreuid", 204: "setregid", 205: "getgroups", 206: "setgroups", 198: "lchown32", 207: "fchown", 212: "chown32", 208: "setresuid", 209: "getresuid", 210: "setresgid",
	211: "getresgid", 213: "setuid", 214: "setgid", 217: "getdents64", 219: "mincore", 220: "madvise", 221: "fcntl64", 224: "gettid", 225: "readahead",
	238: "tkill", 239: "sendfile64", 240: "futex", 241: "sched_setaffinity", 242: "sched_getaffinity", 248: "exit_group", 250: "epoll_create",
	251: "epoll_ctl", 252: "epoll_wait", 256: "set_tid_address", 257: "timer_create", 258: "timer_settime", 259: "timer_gettime",
	260: "timer_getoverrun", 261: "timer_delete", 262: "clock_settime", 263: "clock_gettime", 264: "clock_getres", 265: "clock_nanosleep",
	266: "statfs64", 267: "fstatfs64", 268: "tgkill", 269: "utimes", 270: "fadvise64_64", 280: "waitid", 281: "socket", 282: "bind", 283: "connect", 284: "listen",
	285: "accept", 286: "getsockname", 287: "getpeername", 288: "socketpair", 289: "send", 290: "sendto", 291: "recv", 292: "recvfrom", 293: "shutdown",
	294: "setsockopt", 295: "getsockopt", 296: "sendmsg", 297: "recvmsg", 316: "inotify_init", 317: "inotify_add_watch", 318: "inotify_rm_watch",
	322: "openat", 323: "mkdirat", 324: "mknodat", 325: "fchownat", 326: "futimesat", 327: "newfstatat", 328: "unlinkat", 329: "renameat",
	330: "linkat", 331: "symlinkat", 332: "readlinkat", 333: "fchmodat", 334: "faccessat", 335: "pselect6", 336: "ppoll", 338: "set_robust_list", 341: "sync_file_range2",
	345: "getcpu", 346: "epoll_pwait", 348: "utimensat", 349: "signalfd", 350: "timerfd_create", 351: "eventfd", 352: "fallocate",
	353: "timerfd_settime", 354: "timerfd_gettime", 355: "signalfd4", 356: "eventfd2", 357: "epoll_create1", 358: "dup3", 359: "pipe2",
	360: "inotify_init1", 361: "preadv", 362: "pwritev", 363: "rt_tgsigqueueinfo", 364: "perf_event_open", 365: "recvmmsg", 366: "accept4",
	369: "prlimit64", 373: "syncfs", 374: "sendmmsg", 382: "renameat2", 383: "seccomp", 384: "getrandom", 385: "memfd_create", 389: "membarrier",
	397: "statx", 436: "close_range",
	21: "mount", 51: "acct", 52: "umount2", 61: "chroot", 74: "sethostname", 87: "swapon", 103: "syslog", 115: "swapoff", 121: "setdomainname", 124: "adjtimex",
	128: "init_module", 129: "delete_module", 131: "quotactl", 138: "setfsuid", 139: "setfsgid", 215: "setfsuid", 216: "setfsgid", 161: "sched_rr_get_interval", 184: "capget", 185: "capset",
	226: "setxattr", 227: "lsetxattr", 228: "fsetxattr", 229: "getxattr", 230: "lgetxattr", 231: "fgetxattr", 232: "listxattr", 233: "llistxattr", 234: "flistxattr",
	235: "removexattr", 236: "lremovexattr", 237: "fremovexattr", 337: "unshare", 340: "splice", 342: "tee", 343: "vmsplice", 372: "clock_adjtime", 375: "setns",
	376: "process_vm_readv", 377: "process_vm_writev", 386: "bpf", 390: "mlock2", 391: "copy_file_range", 392: "preadv2", 393: "pwritev2", 424: "pidfd_send_signal", 434: "pidfd_open",
	438: "pidfd_getfd", 440: "process_madvise",
	arm32Cacheflush: "cacheflush", arm32SetTLS: "set_tls",
}

// inlineTimeout marks a last argument that is the time to wait at most, in
// microseconds. Neither ppoll nor pselect6 has one with that bit in 32 bits.
const inlineTimeout = 1 << 63

// workDirFd is AT_FDCWD in a register.
const workDirFd = 0xffffff9c

// arm32Calls are the calls that arm64 has in another form.
var arm32Calls = map[string]func(c *Context, a [6]uint64) (num uint64, args [6]uint64){
	"mmap2": func(_ *Context, a [6]uint64) (uint64, [6]uint64) { // the offset is in pages
		a[5] <<= 12
		return SYS_mmap, a
	},
	"lseek": func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		a[1] = uint64(int64(int32(a[1])))
		return SYS_lseek, a
	},

	"fork": func(*Context, [6]uint64) (uint64, [6]uint64) { return SYS_clone, [6]uint64{SIGCHLD} },
	"vfork": func(*Context, [6]uint64) (uint64, [6]uint64) {
		return SYS_clone, [6]uint64{CloneVfork | CloneVM | SIGCHLD}
	},

	"chown32": func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		return SYS_fchownat, [6]uint64{workDirFd, a[0], a[1], a[2]}
	},
	"lchown32": func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		return SYS_fchownat, [6]uint64{workDirFd, a[0], a[1], a[2], atSymlinkNofollow}
	},

	// A 64-bit argument starts at an even register: some have a gap before it.
	"pread64":     pairAt(SYS_pread64, 3, 4),
	"pwrite64":    pairAt(SYS_pwrite64, 3, 4),
	"truncate64":  pairAt(SYS_truncate, 1, 2),
	"ftruncate64": pairAt(SYS_ftruncate, 1, 2),
	"preadv":      pairAt(SYS_preadv, 3, 3),
	"pwritev":     pairAt(SYS_pwritev, 3, 3),
	"readahead":   pairAt(SYS_readahead, 1, 2),
	"preadv2":     pairAt(SYS_preadv2, 3, 3),
	"pwritev2":    pairAt(SYS_pwritev2, 3, 3),
	"fadvise64_64": func(_ *Context, a [6]uint64) (uint64, [6]uint64) { // the advice comes second
		return SYS_fadvise64, [6]uint64{a[0], a[2] | a[3]<<32, a[4] | a[5]<<32, a[1]}
	},
	"sync_file_range2": func(_ *Context, a [6]uint64) (uint64, [6]uint64) { // and so do the flags
		return SYS_sync_file_range, [6]uint64{a[0], a[2] | a[3]<<32, a[4] | a[5]<<32, a[1]}
	},
	"fallocate": func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		return SYS_fallocate, [6]uint64{a[0], a[1], a[2] | a[3]<<32, a[4] | a[5]<<32}
	},

	// The ones that arm64 has only with a directory, or with flags.
	"open": func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		return SYS_openat, [6]uint64{workDirFd, a[0], a[1], a[2]}
	},
	"creat": func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		return SYS_openat, [6]uint64{workDirFd, a[0], 0o1101, a[1]}
	},
	"unlink": func(_ *Context, a [6]uint64) (uint64, [6]uint64) { return SYS_unlinkat, [6]uint64{workDirFd, a[0]} },
	"rmdir": func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		return SYS_unlinkat, [6]uint64{workDirFd, a[0], 0x200}
	},
	"mkdir": func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		return SYS_mkdirat, [6]uint64{workDirFd, a[0], a[1]}
	},
	"chmod": func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		return SYS_fchmodat, [6]uint64{workDirFd, a[0], a[1]}
	},
	"access": func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		return SYS_faccessat, [6]uint64{workDirFd, a[0], a[1]}
	},
	"rename": func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		return SYS_renameat, [6]uint64{workDirFd, a[0], workDirFd, a[1]}
	},
	"readlink": func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		return SYS_readlinkat, [6]uint64{workDirFd, a[0], a[1], a[2]}
	},
	"stat64": func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		return SYS_newfstatat, [6]uint64{workDirFd, a[0], a[1]}
	},
	"lstat64": func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		return SYS_newfstatat, [6]uint64{workDirFd, a[0], a[1], 0x100}
	},
	"link": func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		return SYS_linkat, [6]uint64{workDirFd, a[0], workDirFd, a[1]}
	},
	"symlink": func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		return SYS_symlinkat, [6]uint64{a[0], workDirFd, a[1]}
	},
	"mknod": func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		return SYS_mknodat, [6]uint64{workDirFd, a[0], a[1], a[2]}
	},
	"inotify_init": func(_ *Context, _ [6]uint64) (uint64, [6]uint64) { return SYS_inotify_init1, [6]uint64{} },
	"pipe":         func(_ *Context, a [6]uint64) (uint64, [6]uint64) { return SYS_pipe2, [6]uint64{a[0]} },
	"eventfd":      func(_ *Context, a [6]uint64) (uint64, [6]uint64) { return SYS_eventfd2, [6]uint64{a[0]} },
	"signalfd": func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		return SYS_signalfd4, [6]uint64{a[0], a[1], a[2]}
	},
	"epoll_create": func(_ *Context, _ [6]uint64) (uint64, [6]uint64) { return SYS_epoll_create1, [6]uint64{} },
	"epoll_wait": func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		return SYS_epoll_pwait, [6]uint64{a[0], a[1], a[2], a[3]}
	},
	"send": func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		return SYS_sendto, [6]uint64{a[0], a[1], a[2], a[3]}
	},
	"recv": func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		return SYS_recvfrom, [6]uint64{a[0], a[1], a[2], a[3]}
	},
	"getpgrp":   func(_ *Context, _ [6]uint64) (uint64, [6]uint64) { return SYS_getpgid, [6]uint64{} },
	"sigreturn": func(_ *Context, a [6]uint64) (uint64, [6]uint64) { return SYS_rt_sigreturn, a }, // one kind of frame for both
	"pause":     func(_ *Context, _ [6]uint64) (uint64, [6]uint64) { return SYS_ppoll, [6]uint64{} },

	// And those that say how long to wait in another way.
	"poll": func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		to := [6]uint64{a[0], a[1]}
		if ms := int32(a[2]); ms >= 0 {
			to[5] = inlineTimeout | uint64(ms)*1000
		}
		return SYS_ppoll, to
	},
	"_newselect": func(c *Context, a [6]uint64) (uint64, [6]uint64) {
		to := [6]uint64{a[0], a[1], a[2], a[3]}
		if a[4] != 0 {
			const day = 24 * 60 * 60 * 1000000
			tv, _ := c.words(a[4], 2)
			if tv != nil {
				to[5] = min(tv[0]*1000000+tv[1], day)
			}
			to[5] |= inlineTimeout
		}
		return SYS_pselect6, to
	},
}

// pairAt is for a call whose argument at is the 64-bit one in registers from and
// the next.
func pairAt(num uint64, at, from int) func(*Context, [6]uint64) (uint64, [6]uint64) {
	return func(_ *Context, a [6]uint64) (uint64, [6]uint64) {
		a[at] = a[from] | a[from+1]<<32
		return num, a
	}
}

// arm32Same maps EABI numbers to arm64 ones for the calls that are the same.
var arm32Same = sync.OnceValue(func() map[uint64]uint64 {
	byName := map[string]uint64{}
	for num, name := range Names {
		byName[name] = num
	}
	same := map[uint64]uint64{}
	for num, name := range arm32Names {
		if to, ok := byName[name]; ok && arm32Calls[name] == nil {
			same[num] = to
		}
	}
	return same
})

// Name is the name of a system call, by the number Call gives.
func Name(num uint64) string {
	name := Names[num]
	if num&arm32Call != 0 {
		name = arm32Names[num&^arm32Call]
	}
	if name == "" {
		return fmt.Sprintf("sys_%d", num&^arm32Call)
	}
	return name
}

// Call reads the system call that the guest is making: its number, and arguments as
// arm64 passes them. The number of one that only 32-bit code has is not arm64's.
func (c *Context) Call() (num uint64, args [6]uint64) {
	if !c.Arm32 {
		num, _ = c.B.RegRead(emu.RegX8)
		for i := range args {
			args[i], _ = c.B.RegRead(emu.RegX0 + emu.Reg(i))
		}
		return num, args
	}
	eabi, _ := c.B.RegRead(emu.RegX7)
	for i := range args {
		args[i], _ = c.B.RegRead(emu.RegX0 + emu.Reg(i))
	}
	if same, ok := arm32Same()[eabi]; ok {
		return same, args
	}
	if translate := arm32Calls[arm32Names[eabi]]; translate != nil {
		return translate(c, args)
	}
	return arm32Call | eabi, args
}

// ARM32fcntl64 is fcntl64 as Call gives it.
const ARM32fcntl64 = arm32Call | 221

// ARM32sigsuspend is the old one, with the mask in the third argument.
const ARM32sigsuspend = arm32Call | 72

// arm32Handlers are the calls that only 32-bit code has, by EABI number.
var arm32Handlers = map[uint64]Handler{
	72: func(*Context, [6]uint64) int64 { return -EINTR },
	arm32SetTLS: func(c *Context, a [6]uint64) int64 {
		_ = c.B.RegWrite(emu.RegTPIDR_EL0, a[0])
		return 0
	},
	arm32Cacheflush: func(c *Context, _ [6]uint64) int64 {
		_ = c.B.FlushCache()
		return 0
	},
	// System V's semaphores, messages and shared memory.
	298: fails(ENOSYS), 299: fails(ENOSYS), 300: fails(ENOSYS), 301: fails(ENOSYS), 302: fails(ENOSYS), 303: fails(ENOSYS), 304: fails(ENOSYS),
	305: fails(ENOSYS), 306: fails(ENOSYS), 307: fails(ENOSYS), 308: fails(ENOSYS), 312: fails(ENOSYS),
	34: func(c *Context, a [6]uint64) int64 { // nice
		return sysSetpriority(c, [6]uint64{0, 0, uint64(uint32(c.sched[c.tid()].nice) + uint32(a[0]))})
	},
	63: func(c *Context, a [6]uint64) int64 { // dup2: like dup3, but the same number is all right
		if int32(a[0]) != int32(a[1]) {
			return sysDup3(c, [6]uint64{a[0], a[1]})
		}
		if r := onFd(c, a); r != 0 {
			return r
		}
		return int64(int32(a[0]))
	},
	67: func(c *Context, a [6]uint64) int64 { // sigaction: handler, mask, flags and restorer, a word each
		return oldSigaction(c, a)
	},
	73: func(c *Context, a [6]uint64) int64 { // sigpending
		return c.putWords(a[0], c.blockedPending())
	},
	126: func(c *Context, a [6]uint64) int64 { // sigprocmask, of the first 32 signals
		old := c.SigMask()
		if a[1] != 0 {
			w, ok := c.words(a[1], 1)
			if !ok {
				return -EFAULT
			}
			const low = 0xffffffff
			switch a[0] {
			case 0:
				c.SetSigMask(old | w[0])
			case 1:
				c.SetSigMask(old &^ w[0])
			case 2:
				c.SetSigMask(old&^low | w[0])
			default:
				return -EINVAL
			}
		}
		if a[2] != 0 {
			return c.putWords(a[2], old)
		}
		return 0
	},
	140: func(c *Context, a [6]uint64) int64 { // _llseek(fd, high, low, result, whence)
		at := sysLseek(c, [6]uint64{a[0], a[1]<<32 | a[2], a[4]})
		if at < 0 {
			return at
		}
		if c.B.MemWrite(a[3], binary.LittleEndian.AppendUint64(nil, uint64(at))) != nil {
			return -EFAULT
		}
		return 0
	},
	221: func(c *Context, a [6]uint64) int64 { // fcntl64: the locks have numbers of their own
		if a[1] >= 12 && a[1] <= 14 { // F_GETLK64, F_SETLK64, F_SETLKW64
			f := c.fdTable()[int32(a[0])]
			if f == nil {
				return -EBADF
			}
			return c.lockCall(f, a[1]-7, a[2], true)
		}
		return sysFcntl(c, a)
	},
	239: func(c *Context, a [6]uint64) int64 { return c.sendfile(a, 8) }, // sendfile64
	266: statfs64,
	267: fstatfs64,
	269: func(c *Context, a [6]uint64) int64 { // utimes(path, two struct timeval)
		p := c.resolveAt(workDirFd, a[0])
		if _, _, _, exists := c.pathExists(p); !exists {
			return -ENOENT
		}
		now := time.Duration(c.Now().UnixNano())
		t := [2]time.Duration{now, now}
		if a[1] != 0 {
			w, ok := c.words(a[1], 4)
			if !ok {
				return -EFAULT
			}
			for i := range t {
				if w[2*i+1] >= 1000000 {
					return -EINVAL
				}
				t[i] = time.Duration(w[2*i])*time.Second + time.Duration(w[2*i+1])*time.Microsecond
			}
		}
		set(&c.times, inoFor(p), t)
		return 0
	},
}

func oldSigaction(c *Context, a [6]uint64) int64 {
	sig := int(int32(a[0]))
	if sig < 1 || sig > maxSig || a[1] != 0 && (sig == SIGKILL || sig == SIGSTOP) {
		return -EINVAL
	}
	old := c.sig.actions[sig]
	var act SigAction
	if a[1] != 0 {
		w, ok := c.words(a[1], 4)
		if !ok {
			return -EFAULT
		}
		act = SigAction{Handler: w[0], Mask: w[1], Flags: w[2], Restorer: w[3]}
	}
	if a[2] != 0 {
		if err := c.putWords(a[2], old.Handler, old.Mask, old.Flags, old.Restorer); err != 0 {
			return err
		}
	}
	if a[1] != 0 {
		c.setAction(sig, act)
	}
	return 0
}

// statfs64 has the size of the buffer between the file and the buffer.
func statfs64(c *Context, a [6]uint64) int64 {
	p, err := c.statfsPath(a[0])
	if err != 0 {
		return err
	}
	return c.statfs64(p, a)
}

func fstatfs64(c *Context, a [6]uint64) int64 {
	if err := onFd(c, a); err != 0 {
		return err
	}
	p := "/dev/null"
	if f := c.fdTable()[int32(a[0])]; f != nil {
		p = f.path
	}
	return c.statfs64(p, a)
}

func (c *Context) statfs64(p string, a [6]uint64) int64 {
	const size = 84 // the structure is packed; in C it takes 88
	if a[1] != size && a[1] != 88 {
		return -EINVAL
	}
	le := binary.LittleEndian
	blocks, free := c.disk(p)
	files, unused := c.nodes(p, blocks, free)
	where := c.place(p)
	b := le.AppendUint32(nil, uint32(c.fileSystem(p)))
	b = le.AppendUint32(b, 4096)
	for _, v := range []uint64{blocks, free, free, files, unused, where.Volume} {
		b = le.AppendUint64(b, v) // blocks, free, available; files, free; id
	}
	b = le.AppendUint32(b, 255)
	b = le.AppendUint32(b, 4096)
	b = le.AppendUint32(b, uint32(where.Flags))
	if c.B.MemWrite(a[2], append(b, make([]byte, size-len(b))...)) != nil {
		return -EFAULT
	}
	return 0
}

// stat64 turns arm64's struct stat into ARM's struct stat64: the times are smaller,
// and the inode number, besides its old place, is at the end.
func (c *Context) stat64(st []byte, times [3]time.Duration) []byte {
	le := binary.LittleEndian
	ino := le.Uint64(st[8:])
	out := append(make([]byte, 0, 104), st[:72]...)
	le.PutUint32(out[8:], 0)
	le.PutUint32(out[12:], uint32(ino))
	for _, t := range times {
		sec, nsec := spec(t)
		out = c.appendWords(out, sec, nsec)
	}
	return le.AppendUint64(out, ino)
}

func handlerOf(num uint64) Handler {
	if num&arm32Call != 0 {
		return arm32Handlers[num&^arm32Call]
	}
	return table[num]
}

// machine is what uname says the process runs on.
func (c *Context) machine() string {
	if c.Arm32 {
		return "armv8l" // a 64-bit kernel, to a 32-bit process
	}
	return "aarch64"
}
