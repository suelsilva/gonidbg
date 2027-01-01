package kernel

// Calls of misc.go, wait.go and socket.go.
const (
	SYS_flock                  = 32
	SYS_mount                  = 40
	SYS_truncate               = 45
	SYS_fallocate              = 47
	SYS_chdir                  = 49
	SYS_fchdir                 = 50
	SYS_fchmod                 = 52
	SYS_fchmodat               = 53
	SYS_fchownat               = 54
	SYS_fchown                 = 55
	SYS_preadv                 = 69
	SYS_pwritev                = 70
	SYS_sendfile               = 71
	SYS_signalfd4              = 74
	SYS_sync                   = 81
	SYS_sync_file_range        = 84
	SYS_timerfd_create         = 85
	SYS_timerfd_settime        = 86
	SYS_timerfd_gettime        = 87
	SYS_utimensat              = 88
	SYS_personality            = 92
	SYS_waitid                 = 95
	SYS_getitimer              = 102
	SYS_setitimer              = 103
	SYS_timer_create           = 107
	SYS_timer_gettime          = 108
	SYS_timer_getoverrun       = 109
	SYS_timer_settime          = 110
	SYS_timer_delete           = 111
	SYS_clock_settime          = 112
	SYS_sched_setparam         = 118
	SYS_sched_setscheduler     = 119
	SYS_sched_getscheduler     = 120
	SYS_sched_getparam         = 121
	SYS_sched_setaffinity      = 122
	SYS_sched_get_priority_max = 125
	SYS_sched_get_priority_min = 126
	SYS_rt_sigsuspend          = 133
	SYS_rt_sigqueueinfo        = 138
	SYS_setpriority            = 140
	SYS_getpriority            = 141
	SYS_reboot                 = 142
	SYS_setregid               = 143
	SYS_setgid                 = 144
	SYS_setreuid               = 145
	SYS_setuid                 = 146
	SYS_setresuid              = 147
	SYS_setresgid              = 149
	SYS_setpgid                = 154
	SYS_setsid                 = 157
	SYS_getgroups              = 158
	SYS_getrlimit              = 163
	SYS_setrlimit              = 164
	SYS_umask                  = 166
	SYS_settimeofday           = 170
	SYS_socketpair             = 199
	SYS_listen                 = 201
	SYS_accept                 = 202
	SYS_getpeername            = 205
	SYS_shutdown               = 210
	SYS_sendmsg                = 211
	SYS_recvmsg                = 212
	SYS_readahead              = 213
	SYS_execve                 = 221
	SYS_fadvise64              = 223
	SYS_msync                  = 227
	SYS_mlock                  = 228
	SYS_munlock                = 229
	SYS_mlockall               = 230
	SYS_munlockall             = 231
	SYS_mincore                = 232
	SYS_rt_tgsigqueueinfo      = 240
	SYS_perf_event_open        = 241
	SYS_accept4                = 242
	SYS_recvmmsg               = 243
	SYS_sendmmsg               = 269
	SYS_wait4                  = 260
	SYS_syncfs                 = 267
	SYS_memfd_create           = 279
	SYS_seccomp                = 277
	SYS_membarrier             = 283
	SYS_close_range            = 436
)

func init() {
	for n, s := range map[uint64]string{
		SYS_seccomp:                "seccomp",
		SYS_flock:                  "flock",
		SYS_mount:                  "mount",
		SYS_truncate:               "truncate",
		SYS_fallocate:              "fallocate",
		SYS_chdir:                  "chdir",
		SYS_fchdir:                 "fchdir",
		SYS_fchmod:                 "fchmod",
		SYS_fchmodat:               "fchmodat",
		SYS_fchownat:               "fchownat",
		SYS_fchown:                 "fchown",
		SYS_preadv:                 "preadv",
		SYS_pwritev:                "pwritev",
		SYS_sendfile:               "sendfile",
		SYS_signalfd4:              "signalfd4",
		SYS_sync:                   "sync",
		SYS_sync_file_range:        "sync_file_range",
		SYS_timerfd_create:         "timerfd_create",
		SYS_timerfd_settime:        "timerfd_settime",
		SYS_timerfd_gettime:        "timerfd_gettime",
		SYS_utimensat:              "utimensat",
		SYS_personality:            "personality",
		SYS_waitid:                 "waitid",
		SYS_getitimer:              "getitimer",
		SYS_setitimer:              "setitimer",
		SYS_timer_create:           "timer_create",
		SYS_timer_gettime:          "timer_gettime",
		SYS_timer_getoverrun:       "timer_getoverrun",
		SYS_timer_settime:          "timer_settime",
		SYS_timer_delete:           "timer_delete",
		SYS_clock_settime:          "clock_settime",
		SYS_sched_setparam:         "sched_setparam",
		SYS_sched_setscheduler:     "sched_setscheduler",
		SYS_sched_getscheduler:     "sched_getscheduler",
		SYS_sched_getparam:         "sched_getparam",
		SYS_sched_setaffinity:      "sched_setaffinity",
		SYS_sched_get_priority_max: "sched_get_priority_max",
		SYS_sched_get_priority_min: "sched_get_priority_min",
		SYS_rt_sigsuspend:          "rt_sigsuspend",
		SYS_rt_sigqueueinfo:        "rt_sigqueueinfo",
		SYS_setpriority:            "setpriority",
		SYS_getpriority:            "getpriority",
		SYS_reboot:                 "reboot",
		SYS_setregid:               "setregid",
		SYS_setgid:                 "setgid",
		SYS_setreuid:               "setreuid",
		SYS_setuid:                 "setuid",
		SYS_setresuid:              "setresuid",
		SYS_setresgid:              "setresgid",
		SYS_setpgid:                "setpgid",
		SYS_setsid:                 "setsid",
		SYS_getgroups:              "getgroups",
		SYS_getrlimit:              "getrlimit",
		SYS_setrlimit:              "setrlimit",
		SYS_umask:                  "umask",
		SYS_settimeofday:           "settimeofday",
		SYS_socketpair:             "socketpair",
		SYS_listen:                 "listen",
		SYS_accept:                 "accept",
		SYS_getpeername:            "getpeername",
		SYS_shutdown:               "shutdown",
		SYS_sendmsg:                "sendmsg",
		SYS_recvmsg:                "recvmsg",
		SYS_readahead:              "readahead",
		SYS_execve:                 "execve",
		SYS_fadvise64:              "fadvise64",
		SYS_msync:                  "msync",
		SYS_mlock:                  "mlock",
		SYS_munlock:                "munlock",
		SYS_mlockall:               "mlockall",
		SYS_munlockall:             "munlockall",
		SYS_mincore:                "mincore",
		SYS_rt_tgsigqueueinfo:      "rt_tgsigqueueinfo",
		SYS_perf_event_open:        "perf_event_open",
		SYS_accept4:                "accept4",
		SYS_recvmmsg:               "recvmmsg",
		SYS_sendmmsg:               "sendmmsg",
		SYS_wait4:                  "wait4",
		SYS_syncfs:                 "syncfs",
		SYS_memfd_create:           "memfd_create",
		SYS_membarrier:             "membarrier",
		SYS_close_range:            "close_range",
	} {
		Names[n] = s
	}
}

// Calls of links.go, xattr.go, inotify.go, splice.go, process.go and task.go, and those
// an application is only refused.
const (
	SYS_setxattr              = 5
	SYS_lsetxattr             = 6
	SYS_fsetxattr             = 7
	SYS_getxattr              = 8
	SYS_lgetxattr             = 9
	SYS_fgetxattr             = 10
	SYS_listxattr             = 11
	SYS_llistxattr            = 12
	SYS_flistxattr            = 13
	SYS_removexattr           = 14
	SYS_lremovexattr          = 15
	SYS_fremovexattr          = 16
	SYS_inotify_init1         = 26
	SYS_inotify_add_watch     = 27
	SYS_inotify_rm_watch      = 28
	SYS_mknodat               = 33
	SYS_symlinkat             = 36
	SYS_linkat                = 37
	SYS_umount2               = 39
	SYS_chroot                = 51
	SYS_quotactl              = 60
	SYS_vmsplice              = 75
	SYS_splice                = 76
	SYS_tee                   = 77
	SYS_acct                  = 89
	SYS_capget                = 90
	SYS_capset                = 91
	SYS_unshare               = 97
	SYS_init_module           = 105
	SYS_delete_module         = 106
	SYS_syslog                = 116
	SYS_sched_rr_get_interval = 127
	SYS_setfsuid              = 151
	SYS_setfsgid              = 152
	SYS_setgroups             = 159
	SYS_sethostname           = 161
	SYS_setdomainname         = 162
	SYS_adjtimex              = 171
	SYS_swapon                = 224
	SYS_swapoff               = 225
	SYS_clock_adjtime         = 266
	SYS_setns                 = 268
	SYS_process_vm_readv      = 270
	SYS_process_vm_writev     = 271
	SYS_bpf                   = 280
	SYS_mlock2                = 284
	SYS_preadv2               = 286
	SYS_pwritev2              = 287
	SYS_copy_file_range       = 285
	SYS_pidfd_send_signal     = 424
	SYS_pidfd_open            = 434
	SYS_pidfd_getfd           = 438
	SYS_process_madvise       = 440
)

func init() {
	for n, x := range map[uint64]struct {
		name string
		fn   Handler
	}{
		SYS_setxattr:              {"setxattr", xattrOf(setxattr, true, false)},
		SYS_lsetxattr:             {"lsetxattr", xattrOf(setxattr, false, false)},
		SYS_fsetxattr:             {"fsetxattr", xattrOf(setxattr, false, true)},
		SYS_getxattr:              {"getxattr", xattrOf(getxattr, true, false)},
		SYS_lgetxattr:             {"lgetxattr", xattrOf(getxattr, false, false)},
		SYS_fgetxattr:             {"fgetxattr", xattrOf(getxattr, false, true)},
		SYS_listxattr:             {"listxattr", xattrOf(listxattr, true, false)},
		SYS_llistxattr:            {"llistxattr", xattrOf(listxattr, false, false)},
		SYS_flistxattr:            {"flistxattr", xattrOf(listxattr, false, true)},
		SYS_removexattr:           {"removexattr", xattrOf(removexattr, true, false)},
		SYS_lremovexattr:          {"lremovexattr", xattrOf(removexattr, false, false)},
		SYS_fremovexattr:          {"fremovexattr", xattrOf(removexattr, false, true)},
		SYS_inotify_init1:         {"inotify_init1", sysInotifyInit1},
		SYS_inotify_add_watch:     {"inotify_add_watch", sysInotifyAddWatch},
		SYS_inotify_rm_watch:      {"inotify_rm_watch", sysInotifyRmWatch},
		SYS_mknodat:               {"mknodat", sysMknodat},
		SYS_symlinkat:             {"symlinkat", sysSymlinkat},
		SYS_linkat:                {"linkat", sysLinkat},
		SYS_umount2:               {"umount2", fails(EPERM)},
		SYS_chroot:                {"chroot", fails(EPERM)},
		SYS_quotactl:              {"quotactl", fails(EPERM)},
		SYS_vmsplice:              {"vmsplice", sysVmsplice},
		SYS_splice:                {"splice", sysSplice},
		SYS_tee:                   {"tee", sysTee},
		SYS_acct:                  {"acct", fails(ENOSYS)},
		SYS_capget:                {"capget", sysCapget},
		SYS_capset:                {"capset", sysCapset},
		SYS_unshare:               {"unshare", sysUnshare},
		SYS_init_module:           {"init_module", fails(EPERM)},
		SYS_delete_module:         {"delete_module", fails(EPERM)},
		SYS_syslog:                {"syslog", fails(EPERM)},
		SYS_sched_rr_get_interval: {"sched_rr_get_interval", sysSchedRRGetInterval},
		SYS_setfsuid:              {"setfsuid", func(c *Context, _ [6]uint64) int64 { return int64(c.User()) }},
		SYS_setfsgid:              {"setfsgid", func(c *Context, _ [6]uint64) int64 { return int64(c.User()) }},
		SYS_setgroups:             {"setgroups", fails(EPERM)},
		SYS_sethostname:           {"sethostname", fails(EPERM)},
		SYS_setdomainname:         {"setdomainname", fails(EPERM)},
		SYS_adjtimex:              {"adjtimex", func(c *Context, a [6]uint64) int64 { return c.adjtimex(a[0]) }},
		SYS_swapon:                {"swapon", fails(EPERM)},
		SYS_swapoff:               {"swapoff", fails(EPERM)},
		SYS_clock_adjtime:         {"clock_adjtime", sysClockAdjtime},
		SYS_setns:                 {"setns", sysSetns},
		SYS_process_vm_readv:      {"process_vm_readv", processVM(false)},
		SYS_process_vm_writev:     {"process_vm_writev", processVM(true)},
		SYS_bpf:                   {"bpf", fails(EACCES)},
		SYS_mlock2:                {"mlock2", sysMlock2},
		SYS_preadv2:               {"preadv2", sysPreadv2},
		SYS_pwritev2:              {"pwritev2", sysPwritev2},
		SYS_copy_file_range:       {"copy_file_range", sysCopyFileRange},
		SYS_pidfd_send_signal:     {"pidfd_send_signal", sysPidfdSendSignal},
		SYS_pidfd_open:            {"pidfd_open", sysPidfdOpen},
		SYS_pidfd_getfd:           {"pidfd_getfd", sysPidfdGetfd},
		SYS_process_madvise:       {"process_madvise", sysProcessMadvise},
	} {
		Names[n], table[n] = x.name, x.fn
	}
	// Android's kernels are built without System V's messages, semaphores and shared memory.
	for i, name := range []string{"msgget", "msgctl", "msgrcv", "msgsnd", "semget", "semctl", "semtimedop", "semop", "shmget", "shmctl", "shmat", "shmdt"} {
		Names[uint64(186+i)], table[uint64(186+i)] = name, fails(ENOSYS)
	}
}
