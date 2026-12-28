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
	SYS_membarrier             = 283
	SYS_close_range            = 436
)

func init() {
	for n, s := range map[uint64]string{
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
