package kernel

import (
	"encoding/binary"
	"fmt"
	"time"

	"github.com/sisi0318/gonidbg/internal/emu"
)

// System calls of 32-bit ARM code. They have numbers of their own (the EABI's, in
// R7), 64-bit arguments in pairs of registers, and structures made of 32-bit longs.
//
// One that differs in none of the last two is translated to the number of its
// arm64 namesake and goes on as that. Of the others, those that have a handler here
// are done; the rest is not implemented, and fails with ENOSYS.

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
	64: "getppid", 65: "getpgrp", 66: "setsid", 67: "sigaction", 75: "setrlimit", 77: "getrusage", 78: "gettimeofday", 79: "settimeofday",
	83: "symlink", 85: "readlink", 88: "reboot", 91: "munmap", 92: "truncate", 93: "ftruncate", 94: "fchmod", 96: "getpriority", 97: "setpriority",
	104: "setitimer", 105: "getitimer", 114: "wait4", 116: "sysinfo", 118: "fsync", 119: "sigreturn", 120: "clone", 122: "uname",
	125: "mprotect", 126: "sigprocmask", 132: "getpgid", 133: "fchdir", 136: "personality", 140: "_llseek", 141: "getdents", 142: "_newselect",
	143: "flock", 144: "msync", 145: "readv", 146: "writev", 147: "getsid", 148: "fdatasync", 150: "mlock", 151: "munlock", 152: "mlockall",
	153: "munlockall", 154: "sched_setparam", 155: "sched_getparam", 156: "sched_setscheduler", 157: "sched_getscheduler", 158: "sched_yield",
	159: "sched_get_priority_max", 160: "sched_get_priority_min", 162: "nanosleep", 163: "mremap", 168: "poll", 172: "prctl", 173: "rt_sigreturn",
	174: "rt_sigaction", 175: "rt_sigprocmask", 176: "rt_sigpending", 177: "rt_sigtimedwait", 178: "rt_sigqueueinfo", 179: "rt_sigsuspend",
	180: "pread64", 181: "pwrite64", 183: "getcwd", 186: "sigaltstack", 187: "sendfile", 190: "vfork", 191: "getrlimit", 192: "mmap2",
	193: "truncate64", 194: "ftruncate64", 195: "stat64", 196: "lstat64", 197: "fstat", 199: "getuid", 200: "getgid", 201: "geteuid", 202: "getegid",
	203: "setreuid", 204: "setregid", 205: "getgroups", 206: "setgroups", 207: "fchown", 208: "setresuid", 209: "getresuid", 210: "setresgid",
	211: "getresgid", 213: "setuid", 214: "setgid", 217: "getdents64", 219: "mincore", 220: "madvise", 221: "fcntl", 224: "gettid", 225: "readahead",
	238: "tkill", 239: "sendfile64", 240: "futex", 241: "sched_setaffinity", 242: "sched_getaffinity", 248: "exit_group", 250: "epoll_create",
	251: "epoll_ctl", 252: "epoll_wait", 256: "set_tid_address", 257: "timer_create", 258: "timer_settime", 259: "timer_gettime",
	260: "timer_getoverrun", 261: "timer_delete", 262: "clock_settime", 263: "clock_gettime", 264: "clock_getres", 265: "clock_nanosleep",
	266: "statfs64", 267: "fstatfs64", 268: "tgkill", 269: "utimes", 280: "waitid", 281: "socket", 282: "bind", 283: "connect", 284: "listen",
	285: "accept", 286: "getsockname", 287: "getpeername", 288: "socketpair", 289: "send", 290: "sendto", 291: "recv", 292: "recvfrom", 293: "shutdown",
	294: "setsockopt", 295: "getsockopt", 296: "sendmsg", 297: "recvmsg", 316: "inotify_init", 317: "inotify_add_watch", 318: "inotify_rm_watch",
	322: "openat", 323: "mkdirat", 324: "mknodat", 325: "fchownat", 326: "futimesat", 327: "newfstatat", 328: "unlinkat", 329: "renameat",
	330: "linkat", 331: "symlinkat", 332: "readlinkat", 333: "fchmodat", 334: "faccessat", 335: "pselect6", 336: "ppoll", 338: "set_robust_list",
	345: "getcpu", 346: "epoll_pwait", 348: "utimensat", 349: "signalfd", 350: "timerfd_create", 351: "eventfd", 352: "fallocate",
	353: "timerfd_settime", 354: "timerfd_gettime", 355: "signalfd4", 356: "eventfd2", 357: "epoll_create1", 358: "dup3", 359: "pipe2",
	360: "inotify_init1", 361: "preadv", 362: "pwritev", 363: "rt_tgsigqueueinfo", 364: "perf_event_open", 365: "recvmmsg", 366: "accept4",
	369: "prlimit64", 373: "syncfs", 374: "sendmmsg", 382: "renameat2", 383: "seccomp", 384: "getrandom", 385: "memfd_create", 389: "membarrier",
	397: "statx", 436: "close_range", arm32Cacheflush: "cacheflush", arm32SetTLS: "set_tls",
}

// arm32Differs are the calls whose arguments or structures are not those of the
// arm64 call of the same name.
var arm32Differs = map[string]bool{
	"times": true, "getrusage": true, "gettimeofday": true, "settimeofday": true, "setrlimit": true, "getrlimit": true, "setitimer": true,
	"getitimer": true, "wait4": true, "sysinfo": true, "clone": true, "readv": true, "writev": true, "rt_sigaction": true, "rt_sigtimedwait": true,
	"rt_sigqueueinfo": true, "rt_sigreturn": true, "sigaltstack": true, "sendfile": true, "pread64": true, "pwrite64": true, "readahead": true,
	"timer_create": true, "timer_settime": true, "timer_gettime": true, "clock_settime": true, "clock_gettime": true, "clock_getres": true,
	"waitid": true, "sendmsg": true, "recvmsg": true, "recvmmsg": true, "sendmmsg": true, "pselect6": true, "ppoll": true, "utimensat": true,
	"timerfd_settime": true, "timerfd_gettime": true, "fallocate": true, "preadv": true, "pwritev": true, "rt_tgsigqueueinfo": true, "execve": true,
	"set_robust_list": true, "perf_event_open": true,
}

// arm32Same maps EABI numbers to arm64 ones for the calls that are the same.
var arm32Same = map[uint64]uint64{}

func init() {
	byName := map[string]uint64{}
	for num, name := range Names {
		byName[name] = num
	}
	for num, name := range arm32Names {
		if to, ok := byName[name]; ok && !arm32Differs[name] {
			arm32Same[num] = to
		}
	}
}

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
	pair := func(lo int) uint64 { return args[lo] | args[lo+1]<<32 }
	switch arm32Names[eabi] {
	case "mmap2": // the offset is in pages
		args[5] <<= 12
		return SYS_mmap, args
	case "lseek":
		args[1] = uint64(int64(int32(args[1])))
	case "pread64":
		args[3] = pair(4)
		return SYS_pread64, args
	case "pwrite64":
		args[3] = pair(4)
		return SYS_pwrite64, args
	case "truncate64":
		args[1] = pair(2)
		return SYS_truncate, args
	case "ftruncate64":
		args[1] = pair(2)
		return SYS_ftruncate, args
	}
	if same, ok := arm32Same[eabi]; ok {
		return same, args
	}
	return arm32Call | eabi, args
}

// arm32Handlers are the calls that only 32-bit code has, by EABI number.
var arm32Handlers = map[uint64]Handler{
	arm32SetTLS: func(c *Context, a [6]uint64) int64 {
		_ = c.B.RegWrite(emu.RegTPIDR_EL0, a[0])
		return 0
	},
	arm32Cacheflush: func(c *Context, _ [6]uint64) int64 {
		_ = c.B.FlushCache()
		return 0
	},
	78: func(c *Context, a [6]uint64) int64 { // gettimeofday
		now := c.Now()
		if a[0] != 0 && !c.putLongs(a[0], now.Unix(), int64(now.Nanosecond()/1000)) {
			return -EFAULT
		}
		if a[1] != 0 && !c.putLongs(a[1], 0, 0) {
			return -EFAULT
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
	263: func(c *Context, a [6]uint64) int64 { // clock_gettime
		now, ok := c.Clock(int32(a[0]))
		if !ok {
			return -EINVAL
		}
		if !c.putLongs(a[1], int64(now/time.Second), int64(now%time.Second)) {
			return -EFAULT
		}
		return 0
	},
}

// stat64 turns arm64's struct stat into ARM's struct stat64: the times are smaller,
// and the inode number, besides its old place, is at the end.
func stat64(st []byte, atime, mtime time.Duration) []byte {
	le := binary.LittleEndian
	ino := le.Uint64(st[8:])
	out := append(make([]byte, 0, 104), st[:72]...)
	le.PutUint32(out[8:], 0)
	le.PutUint32(out[12:], uint32(ino))
	for _, t := range []time.Duration{atime, mtime, mtime} { // and st_ctim
		out = le.AppendUint32(out, uint32(t/time.Second))
		out = le.AppendUint32(out, uint32(t%time.Second))
	}
	return le.AppendUint64(out, ino)
}

// putLongs writes 32-bit longs.
func (c *Context) putLongs(addr uint64, vs ...int64) bool {
	var b []byte
	for _, v := range vs {
		b = binary.LittleEndian.AppendUint32(b, uint32(v))
	}
	return c.B.MemWrite(addr, b) == nil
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
