// Test library for what 32-bit code does differently. A function returns 1, or
// minus the number of the check that failed. Built as ARM and as Thumb code:
//
//   armv7a-linux-androideabi29-clang++ -x c++ -marm   -shared -fPIC -O1 -static-libstdc++ -s -o arm32-arm.so arm32.c
//   armv7a-linux-androideabi29-clang++ -x c++ -mthumb -shared -fPIC -O1 -static-libstdc++ -s -o arm32-thumb.so arm32.c
#include <dlfcn.h>
#include <errno.h>
#include <fcntl.h>
#include <link.h>
#include <pthread.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <signal.h>
#include <poll.h>
#include <sys/auxv.h>
#include <sys/epoll.h>
#include <sys/mman.h>
#include <sys/resource.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/statfs.h>
#include <sys/syscall.h>
#include <sys/sysinfo.h>
#include <sys/time.h>
#include <sys/times.h>
#include <sys/uio.h>
#include <sys/utsname.h>
#include <time.h>
#include <unistd.h>
#include <stdexcept>
#include <string>
#include <vector>

#define E extern "C" __attribute__((visibility("default")))
#define CHECK(n, c) if (!(c)) return -(n)

// The functions the kernel leaves at fixed addresses.
E int kernel_helpers() {
    CHECK(1, *(int*)0xffff0ffc >= 5);
    int v = 7;
    int (*cmpxchg)(int, int, volatile int*) = (int (*)(int, int, volatile int*))0xffff0fc0;
    CHECK(2, cmpxchg(7, 9, &v) == 0 && v == 9);
    CHECK(3, cmpxchg(7, 1, &v) != 0 && v == 9);
    ((void (*)())0xffff0fa0)();
    CHECK(4, ((void* (*)())0xffff0fe0)() == __builtin_thread_pointer());
    int64_t w = 1LL << 40, from = w, to = -5, other = 3;
    int (*cmpxchg64)(const int64_t*, const int64_t*, volatile int64_t*) = (int (*)(const int64_t*, const int64_t*, volatile int64_t*))0xffff0f60;
    CHECK(5, cmpxchg64(&from, &to, &w) == 0 && w == -5);
    CHECK(6, cmpxchg64(&other, &from, &w) != 0 && w == -5);
    return 1;
}

static thread_local int counter = 40;
static thread_local char text[16] = "initial";
static thread_local std::string* words;

static void* in_thread(void* arg) {
    counter += *(int*)arg;
    text[0] = 'I';
    return (void*)(intptr_t)(counter + (strcmp(text, "Initial") == 0 ? 1000 : 0) + (words ? 5000 : 0));
}

// ELF thread-local storage, which goes through __aeabi_read_tp or the coprocessor.
E int thread_locals() {
    CHECK(1, counter == 40 && strcmp(text, "initial") == 0);
    words = new std::string("mine");
    counter++;
    pthread_t t[2];
    int add[2] = {2, 3};
    for (int i = 0; i < 2; i++) CHECK(2, pthread_create(&t[i], 0, in_thread, &add[i]) == 0);
    for (int i = 0; i < 2; i++) {
        void* r = 0;
        CHECK(3, pthread_join(t[i], &r) == 0);
        CHECK(4, (intptr_t)r == 1040 + add[i]);
    }
    CHECK(5, counter == 41 && text[0] == 'i' && *words == "mine");
    delete words;
    words = 0;
    counter = 40;
    return 1;
}

struct shared {
    pthread_mutex_t m;
    pthread_cond_t c;
    int waiting, go;
    int tid[3];
    int stack_ok;
};
static void* waiter(void* arg) {
    shared* s = (shared*)arg;
    pthread_attr_t a;
    void* base = 0;
    size_t size = 0;
    pthread_getattr_np(pthread_self(), &a);
    pthread_attr_getstack(&a, &base, &size);
    pthread_mutex_lock(&s->m);
    s->stack_ok += (char*)&a >= (char*)base && (char*)&a < (char*)base + size && size >= 1 << 20;
    int me = s->waiting++;
    s->tid[me] = gettid();
    pthread_cond_broadcast(&s->c);
    while (!(s->go >> me & 1)) pthread_cond_wait(&s->c, &s->m);
    pthread_mutex_unlock(&s->m);
    pthread_exit((void*)(intptr_t)(me + 10));
}

// The threads libc knows of: they are in a list, and leave it in any order.
E int threads() {
    shared s;
    memset(&s, 0, sizeof s);
    pthread_mutex_init(&s.m, 0);
    pthread_cond_init(&s.c, 0);
    pthread_t t[3];
    for (int i = 0; i < 3; i++) {
        CHECK(1, pthread_create(&t[i], 0, waiter, &s) == 0);
        pthread_mutex_lock(&s.m);
        while (s.waiting <= i) pthread_cond_wait(&s.c, &s.m);
        pthread_mutex_unlock(&s.m);
    }
    CHECK(2, s.stack_ok == 3);
    for (int i = 0; i < 3; i++) CHECK(3, pthread_gettid_np(t[i]) == s.tid[i] && pthread_kill(t[i], 0) == 0);
    static const int order[] = {1, 0, 2};
    for (int k = 0; k < 3; k++) {
        int i = order[k];
        pthread_mutex_lock(&s.m);
        s.go |= 1 << i;
        pthread_cond_broadcast(&s.c);
        pthread_mutex_unlock(&s.m);
        void* r = 0;
        CHECK(4, pthread_join(t[i], &r) == 0 && (intptr_t)r == i + 10);
        for (int m = k + 1; m < 3; m++) CHECK(5, pthread_kill(t[order[m]], 0) == 0);
        CHECK(6, pthread_kill(pthread_self(), 0) == 0);
    }
    return 1;
}

__attribute__((noinline)) static int thrower(int n) {
    std::vector<std::string> keep(3, std::string(40, 'k')); // to be destroyed on the way
    if (n == 0) throw std::runtime_error("deep");
    return thrower(n - 1) + (int)keep.size();
}

// A catch is found through .ARM.exidx.
E int exceptions() {
    try {
        thrower(5);
        return -1;
    } catch (const std::out_of_range&) {
        return -2;
    } catch (const std::runtime_error& e) {
        CHECK(3, strcmp(e.what(), "deep") == 0);
    }
    try {
        try { std::vector<int>().at(3); } catch (...) { throw; }
    } catch (const std::exception&) {
        return 1;
    }
    return -4;
}

static int seen;
static int each(struct dl_phdr_info* i, size_t size, void* data) {
    for (int k = 0; k < i->dlpi_phnum; k++) {
        const ElfW(Phdr)& p = i->dlpi_phdr[k];
        uintptr_t at = (uintptr_t)each;
        if (p.p_type == PT_LOAD && at >= i->dlpi_addr + p.p_vaddr && at < i->dlpi_addr + p.p_vaddr + p.p_memsz) {
            seen++;
            *(const char**)data = i->dlpi_name;
        }
    }
    return 0;
}

// The dynamic linker's functions, whose structures are half the size.
E int linker() {
    const char* name = 0;
    seen = 0;
    dl_iterate_phdr(each, &name);
    CHECK(1, seen == 1 && strstr(name, "/lib/arm/"));
    Dl_info d;
    CHECK(2, dladdr((void*)linker, &d) && strcmp(d.dli_sname, "linker") == 0 && strcmp(d.dli_fname, name) == 0 && d.dli_saddr == (void*)linker);
    CHECK(3, *(uint32_t*)d.dli_fbase == 0x464c457f);
    CHECK(4, dlsym(RTLD_DEFAULT, "strlen") && !dlsym(RTLD_DEFAULT, "no_such_function") && dlerror());
    void* z = dlopen("libz.so", RTLD_NOW);
    CHECK(5, z);
    unsigned (*crc)(unsigned, const char*, unsigned) = (unsigned (*)(unsigned, const char*, unsigned))dlsym(z, "crc32");
    CHECK(6, crc && crc(0, "123456789", 9) == 0xcbf43926);
    CHECK(7, dladdr((void*)crc, &d) && strcmp(d.dli_fname, "/system/lib/libz.so") == 0);
    return 1;
}

// What the process can ask about what it runs on.
E int device() {
    CHECK(1, (getauxval(AT_HWCAP) & (HWCAP_NEON | HWCAP_VFPv4 | HWCAP_IDIVA | HWCAP_TLS)) == (HWCAP_NEON | HWCAP_VFPv4 | HWCAP_IDIVA | HWCAP_TLS));
    CHECK(2, getauxval(AT_HWCAP2) == 0x1f /* AES, PMULL, SHA1, SHA2, CRC32 */ && getauxval(AT_PHENT) == 32);
    CHECK(3, strcmp((const char*)getauxval(AT_PLATFORM), "v8l") == 0);
    struct utsname u;
    CHECK(4, uname(&u) == 0 && strcmp(u.machine, "armv8l") == 0);
    CHECK(5, getenv("ANDROID_ROOT") && strcmp(getenv("ANDROID_ROOT"), "/system") == 0);
    return 1;
}

// System calls with 64-bit arguments, pairs and small structures.
E int system_calls() {
    struct timespec ts = {0, 0};
    CHECK(1, clock_gettime(CLOCK_REALTIME, &ts) == 0 && ts.tv_sec == 1700000000 && ts.tv_nsec == 0);
    CHECK(2, clock_gettime(CLOCK_MONOTONIC, &ts) == 0 && ts.tv_sec >= 1000 && ts.tv_sec < 1100);
    CHECK(3, time(0) == 1700000000);
    int fd = open("/data/local/tmp/f", O_RDWR | O_CREAT | O_TRUNC, 0644);
    CHECK(4, fd >= 0 && write(fd, "0123456789", 10) == 10);
    char b[8] = "";
    CHECK(5, pread64(fd, b, 3, 4) == 3 && memcmp(b, "456", 3) == 0);
    CHECK(6, pwrite64(fd, "xy", 2, 8) == 2 && lseek64(fd, 0, SEEK_CUR) == 10);
    CHECK(7, lseek(fd, -3, SEEK_END) == 7 && read(fd, b, 8) == 3 && memcmp(b, "7xy", 3) == 0);
    struct stat st;
    CHECK(8, fstat(fd, &st) == 0 && st.st_size == 10 && S_ISREG(st.st_mode) && st.st_ino != 0 && st.st_ino >> 32 == 0 && st.st_mtime >= 1700000000 && st.st_mtime < 1700000100);
    CHECK(9, ftruncate64(fd, 6) == 0 && stat("/data/local/tmp/f", &st) == 0 && st.st_size == 6);
    char* p = (char*)mmap(0, 4096, PROT_READ, MAP_PRIVATE, fd, 0);
    CHECK(10, p != MAP_FAILED && memcmp(p, "012345", 6) == 0 && munmap(p, 4096) == 0);
    CHECK(13, ftruncate(fd, 8192) == 0 && pwrite(fd, "page two", 8, 4096) == 8);
    p = (char*)mmap(0, 4096, PROT_READ, MAP_PRIVATE, fd, 4096);
    CHECK(14, p != MAP_FAILED && memcmp(p, "page two", 8) == 0 && munmap(p, 4096) == 0);
    CHECK(11, close(fd) == 0 && open("/no/such", O_RDONLY) == -1 && errno == ENOENT);
    // The address space ends.
    int n = 0;
    void* got[16];
    while (n < 16 && (got[n] = mmap(0, 400 << 20, PROT_NONE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0)) != MAP_FAILED) n++;
    CHECK(12, n > 0 && n < 11 && errno == ENOMEM);
    while (n--) munmap(got[n], 400 << 20);
    return 1;
}

static volatile int alarms;
static void on_alarm(int) { alarms++; }

static int64_t now_us() {
    struct timespec t;
    clock_gettime(CLOCK_MONOTONIC, &t);
    return t.tv_sec * 1000000LL + t.tv_nsec / 1000;
}

// The calls that arm64 left out, by number: libc no longer makes them, but code with
// system calls of its own does.
E int old_calls() {
    enum { OPEN = 5, CREAT = 8, UNLINK = 10, CHMOD = 15, ACCESS = 33, NICE = 34, RENAME = 38, MKDIR = 39, RMDIR = 40, PIPE = 42, DUP2 = 63, SIGACTION = 67,
           SIGPENDING = 73, READLINK = 85, SIGPROCMASK = 126, LLSEEK = 140, SELECT = 142, POLL = 168, GETRLIMIT = 191, STAT64 = 195, LSTAT64 = 196,
           FCNTL64 = 221, SENDFILE64 = 239, EPOLL_CREATE = 250, EPOLL_WAIT = 252, STATFS64 = 266, UTIMES = 269, SEND = 289, RECV = 291, PAUSE = 29,
           SIGNALFD = 349, EVENTFD = 351, SENDFILE = 187, GETPGRP = 65 };
    const char *dir = "/data/local/tmp/d", *f = "/data/local/tmp/d/f", *g = "/data/local/tmp/d/g";
    char b[256];
    CHECK(1, syscall(MKDIR, dir, 0755) == 0 && syscall(ACCESS, dir, F_OK) == 0);
    int fd = syscall(CREAT, f, 0600);
    CHECK(2, fd >= 0 && write(fd, "abcdefgh", 8) == 8 && close(fd) == 0);
    fd = syscall(CREAT, f, 0600);  // which empties it
    CHECK(43, fd >= 0 && write(fd, "abcdef", 6) == 6 && close(fd) == 0);
    fd = syscall(OPEN, f, O_RDWR, 0);
    CHECK(3, fd >= 0 && syscall(DUP2, fd, fd) == fd && syscall(DUP2, 99, 99) == -1 && errno == EBADF);
    CHECK(4, syscall(DUP2, fd, 40) == 40 && close(40) == 0);
    int64_t at = 0;
    CHECK(5, syscall(LLSEEK, fd, 1, 5, &at, SEEK_SET) == 0 && at == (1LL << 32) + 5);
    struct stat64 st;
    CHECK(6, syscall(CHMOD, f, 0640) == 0 && syscall(STAT64, f, &st) == 0 && st.st_size == 6 && (st.st_mode & 0777) == 0640);
    CHECK(7, syscall(LSTAT64, "/no/such", &st) == -1 && errno == ENOENT);
    struct timeval tv[2] = {{100, 5}, {200, 7}};
    CHECK(8, syscall(UTIMES, f, tv) == 0 && stat64(f, &st) == 0 && st.st_atim.tv_sec == 100 && st.st_mtim.tv_sec == 200 && st.st_mtim.tv_nsec == 7000);
    struct timespec ts[2] = {{300, 9}, {0, UTIME_OMIT}};
    CHECK(9, utimensat(AT_FDCWD, f, ts, 0) == 0 && stat64(f, &st) == 0 && st.st_atim.tv_nsec == 9 && st.st_mtim.tv_sec == 200);
    int p[2];
    CHECK(10, syscall(PIPE, p) == 0);
    off_t off = 1;
    off64_t off64 = 3;
    CHECK(11, syscall(SENDFILE, p[1], fd, &off, 2) == 2 && off == 3 && syscall(SENDFILE64, p[1], fd, &off64, 9) == 3 && off64 == 6);
    off64 = (1LL << 32) + 3;
    CHECK(44, syscall(SENDFILE64, p[1], fd, &off64, 9) == 0 && off64 == (1LL << 32) + 3);
    CHECK(12, read(p[0], b, 9) == 5 && memcmp(b, "bcdef", 5) == 0);
    struct flock64 lock = {F_WRLCK, SEEK_SET, 0, 0, 0};
    CHECK(45, syscall(FCNTL64, fd, F_GETLK64, &lock) == 0 && lock.l_type == F_UNLCK);
    CHECK(13, syscall(FCNTL64, fd, F_SETLK64, &lock) == 0 && (syscall(FCNTL64, fd, F_GETFL) & O_ACCMODE) == O_RDWR);
    struct iovec v[2] = {{b, 2}, {b + 2, 2}};
    CHECK(14, syscall(__NR_preadv, fd, v, 2, 2, 0) == 4 && memcmp(b, "cdef", 4) == 0 && syscall(__NR_preadv, fd, v, 2, 2, 1) == 0);
    CHECK(15, syscall(__NR_fallocate, fd, 0, 4096, 0, 100, 0) == 0 && fstat64(fd, &st) == 0 && st.st_size == 4196);
    CHECK(46, syscall(__NR_fallocate, fd, 0, 0, 0, 100, -1) == -1 && errno == EINVAL);
    CHECK(16, close(fd) == 0 && syscall(RENAME, f, g) == 0 && syscall(ACCESS, f, F_OK) == -1 && syscall(UNLINK, g) == 0 && syscall(RMDIR, dir) == 0);
    CHECK(17, syscall(READLINK, "/proc/self/exe", b, sizeof b) > 0);

    struct pollfd pf = {p[0], POLLIN, 0};
    int64_t from = now_us(), took;
    CHECK(18, syscall(POLL, &pf, 1, 30) == 0);
    took = now_us() - from;
    CHECK(19, took >= 30000 && took < 40000);  // a little more: the time that threads ran before
    unsigned set[2] = {0, 0};
    struct timeval wait = {0, 20000};
    set[p[0] / 32] = 1u << p[0] % 32;
    from = now_us();
    CHECK(20, syscall(SELECT, p[0] + 1, set, 0, 0, &wait) == 0 && set[p[0] / 32] == 0);
    took = now_us() - from;
    CHECK(21, took >= 20000 && took < 30000 && write(p[1], "x", 1) == 1);
    set[p[0] / 32] = 1u << p[0] % 32;
    // A set is made of longs: what follows a short one is not touched.
    unsigned guard[2] = {set[0], 0x55555555};
    if (p[0] < 32) CHECK(22, syscall(SELECT, p[0] + 1, guard, 0, 0, 0) == 1 && guard[0] == set[0] && guard[1] == 0x55555555);
    unsigned high[3] = {0, 1u << 8, 0x55555555};  // and one of 41 descriptors takes two
    CHECK(47, dup2(p[1], 40) == 40 && syscall(SELECT, 41, 0, high, 0, 0) == 1 && high[1] == 1u << 8 && high[2] == 0x55555555);
    high[0] = 1u << p[0], high[1] = 0;
    CHECK(48, syscall(SELECT, 41, 0, high, 0, &wait) == 0 && high[0] == 0 && close(40) == 0);
    CHECK(23, syscall(POLL, &pf, 1, -1) == 1 && pf.revents == POLLIN);
    int ep = syscall(EPOLL_CREATE, 8);
    struct epoll_event ev = {EPOLLIN, {.u64 = 0x1122334455667788}}, got = {};
    CHECK(24, ep >= 0 && epoll_ctl(ep, EPOLL_CTL_ADD, p[0], &ev) == 0 && syscall(EPOLL_WAIT, ep, &got, 1, -1) == 1 && got.data.u64 == ev.data.u64);
    int e = syscall(EVENTFD, 5);
    uint64_t n = 0;
    CHECK(25, e >= 0 && read(e, &n, 8) == 8 && n == 5);
    int s[2];
    CHECK(26, socketpair(AF_UNIX, SOCK_STREAM, 0, s) == 0 && syscall(SEND, s[0], "hey", 3, 0) == 3 && syscall(RECV, s[1], b, 9, 0) == 3 && b[2] == 'y');
    close(p[0]), close(p[1]), close(ep), close(e), close(s[0]), close(s[1]);

    // Signals, in the form with 32 of them.
    struct { void (*handler)(int); unsigned long mask, flags; void* restorer; } act = {on_alarm, 0, 0, 0}, old = {};
    CHECK(27, syscall(SIGACTION, SIGALRM, &act, 0) == 0 && syscall(SIGACTION, SIGALRM, 0, &old) == 0 && old.handler == on_alarm);
    unsigned long mask = 1ul << (SIGALRM - 1), before = 0, pending = 0;
    CHECK(28, syscall(SIGPROCMASK, SIG_BLOCK, &mask, &before) == 0 && !(before & mask));
    alarms = 0;
    raise(SIGALRM);
    CHECK(29, alarms == 0 && syscall(SIGPENDING, &pending) == 0 && pending == mask);
    CHECK(30, syscall(SIGPROCMASK, SIG_SETMASK, &before, 0) == 0 && alarms == 1);
    // And in the new one, which has room for 64.
    struct { void (*handler)(int); unsigned long flags; void* restorer; unsigned long mask[2]; } rt = {on_alarm, 0, 0, {2, 1 << 8}}, was = {};
    CHECK(49, syscall(__NR_rt_sigaction, SIGALRM, &rt, 0, 8) == 0 && syscall(__NR_rt_sigaction, SIGALRM, 0, &was, 8) == 0);
    CHECK(50, was.handler == on_alarm && was.mask[0] == 2 && was.mask[1] == 1 << 8 && was.flags == 0);
    CHECK(51, syscall(SIGACTION, SIGALRM, &act, &old) == 0 && old.mask == 2);
    struct itimerval it = {{0, 0}, {0, 15000}}, left;
    CHECK(31, setitimer(ITIMER_REAL, &it, 0) == 0 && getitimer(ITIMER_REAL, &left) == 0 && left.it_value.tv_usec == 15000);
    CHECK(32, syscall(PAUSE) == -1 && errno == EINTR && alarms == 2);

    // Structures of longs.
    struct statfs64 fs;
    memset(&fs, 0x55, sizeof fs);
    CHECK(33, syscall(STATFS64, "/data", sizeof fs, &fs) == 0 && (fs.f_type == 0xef53 && fs.f_blocks == 16 * 1024 * 256 || fs.f_type == 0xf2f52010 && fs.f_blocks > 16 * 1024 * 256) && fs.f_bsize == 4096 && fs.f_bfree < fs.f_blocks && fs.f_namelen == 255 && fs.f_spare[3] == 0);
    CHECK(34, statfs64("/data", &fs) == 0 && fs.f_frsize == 4096 && syscall(STATFS64, "/data", 12, &fs) == -1 && errno == EINVAL);
    struct sysinfo si;
    memset(&si, 0x55, sizeof si);
    CHECK(35, sysinfo(&si) == 0 && si.mem_unit == 4096 && (uint64_t)si.totalram * si.mem_unit >= 4ull << 30 && si.procs == 64 && ((char*)&si)[sizeof si - 1] == 0 && si.uptime >= 1000);
    struct rusage ru;
    memset(&ru, 0x55, sizeof ru);
    CHECK(36, getrusage(RUSAGE_SELF, &ru) == 0 && ru.ru_utime.tv_sec == 0 && ru.ru_nivcsw == 0);
    struct tms tm;
    CHECK(37, times(&tm) > 0 && tm.tms_utime == 10 && tm.tms_stime == 2 && tm.tms_cstime == 0);
    struct rlimit rl;
    CHECK(38, syscall(GETRLIMIT, RLIMIT_NOFILE, &rl) == 0 && (rl.rlim_cur == 1024 && rl.rlim_max == 4096 || rl.rlim_cur == 32768 && rl.rlim_max == 32768));
    CHECK(39, getrlimit(RLIMIT_CPU, &rl) == 0 && rl.rlim_cur == RLIM_INFINITY);
    struct timespec res = {5, 5};
    CHECK(40, clock_getres(CLOCK_MONOTONIC, &res) == 0 && res.tv_sec == 0 && res.tv_nsec == 1);
    struct timeval now;
    CHECK(41, gettimeofday(&now, 0) == 0 && now.tv_sec >= 1700000000 && now.tv_usec < 1000000 && syscall(GETPGRP) == getpid());
    CHECK(42, syscall(NICE, 5) == 0 && getpriority(PRIO_PROCESS, 0) >= 5);
    return 1;
}

// Arguments as the caller of a function outside passes them: words and pairs.
E int64_t mixed(int a, int64_t b, int c, int d, int64_t e, char f) {
    return ((((a * 10LL + b) * 10 + c) * 10 + d) * 10 + e) * 10 + f;
}

static int initialized;
__attribute__((constructor)) static void init() { initialized = 77; }
E int constructors() { return initialized == 77 ? 1 : -1; }
