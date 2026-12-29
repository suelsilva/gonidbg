// libcompat.so: what newer versions of Android added to libc, libm, libdl and
// liblog after the API level 23 ones bundled here, for libraries built with a
// higher minSdkVersion. It is guest code, on top of the bundled libc.
//
// Not here: what needs a kernel feature the emulator lacks (System V IPC,
// posix_spawn), and _Unwind_*, which the NDK links in statically.
//
// Build:
//   aarch64-linux-android23-clang -shared -fPIC -O2 -fno-builtin -Wl,-soname,libcompat.so -s -o ../android/sdk23/lib64/libcompat.so compat.c
//   armv7a-linux-androideabi23-clang with the same options and -o ../android/sdk23/lib/libcompat.so
#define _GNU_SOURCE
#include <arpa/inet.h>
#include <complex.h>
#include <ctype.h>
#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <fnmatch.h>
#include <grp.h>
#include <limits.h>
#include <link.h>
#include <locale.h>
#include <malloc.h>
#include <net/if.h>
#include <poll.h>
#include <pthread.h>
#include <pwd.h>
#include <sched.h>
#include <semaphore.h>
#include <signal.h>
#include <stdarg.h>
#include <stdint.h>
#include <stdio.h>
#include <stdio_ext.h>
#include <stdlib.h>
#include <string.h>
#include <sys/epoll.h>
#include <sys/prctl.h>
#include <sys/select.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <sys/system_properties.h>
#include <sys/time.h>
#include <sys/uio.h>
#include <time.h>
#include <unistd.h>
#include <wchar.h>
#include <wctype.h>

#define E __attribute__((visibility("default")))
#define ALIAS(name) __asm__(#name)  // for names the headers already define inline
static void fortify(const char* what) {
    write(2, what, strlen(what)), write(2, ": buffer overflow\n", 18);
    abort();
}

// ---- memory and strings ----
E void* aligned_alloc(size_t a, size_t n) {
    if (!a || a & (a - 1) || n % a) { errno = EINVAL; return 0; }
    return memalign(a, n);
}
E void* reallocarray(void* p, size_t n, size_t s) {
    size_t t;
    if (__builtin_mul_overflow(n, s, &t)) { errno = ENOMEM; return 0; }
    return realloc(p, t);
}
E int mallopt(int p, int v) { return 1; }
E char* strchrnul(const char* s, int c) { while (*s && *s != (char)c) s++; return (char*)s; }
E void x_swab(const void* f, void* t, ssize_t n) ALIAS(swab);
E void x_swab(const void* f, void* t, ssize_t n) {
    const char* a = f; char* b = t;
    for (; n > 1; n -= 2, a += 2, b += 2) { char x = a[0]; b[0] = a[1], b[1] = x; }
}
E void* __mempcpy_chk(void* d, const void* s, size_t n, size_t cap) { if (n > cap) fortify("mempcpy"); return (char*)memcpy(d, s, n) + n; }
E void* memset_explicit(void* d, int c, size_t n) { memset(d, c, n); __asm__ volatile("" : : "r"(d) : "memory"); return d; }
E int x_ffsl(long v) ALIAS(ffsl);
E int x_ffsl(long v) { return v ? __builtin_ctzl(v) + 1 : 0; }
E int x_ffsll(long long v) ALIAS(ffsll);
E int x_ffsll(long long v) { return v ? __builtin_ctzll(v) + 1 : 0; }
E int mblen(const char* s, size_t n) { static mbstate_t st; if (!s) return 0; size_t r = mbrlen(s, n, &st); return r > (size_t)-3 ? -1 : (int)r; }
E const char* strerrorname_np(int e) {
    static const char* const n[] = {"0", "EPERM", "ENOENT", "ESRCH", "EINTR", "EIO", "ENXIO", "E2BIG", "ENOEXEC", "EBADF", "ECHILD", "EAGAIN", "ENOMEM", "EACCES", "EFAULT",
        "ENOTBLK", "EBUSY", "EEXIST", "EXDEV", "ENODEV", "ENOTDIR", "EISDIR", "EINVAL", "ENFILE", "EMFILE", "ENOTTY", "ETXTBSY", "EFBIG", "ENOSPC", "ESPIPE", "EROFS",
        "EMLINK", "EPIPE", "EDOM", "ERANGE"};
    return e >= 0 && e < (int)(sizeof n / sizeof *n) ? n[e] : 0;
}
E double x_strtod_l(const char* s, char** e, locale_t l) ALIAS(strtod_l);
E double x_strtod_l(const char* s, char** e, locale_t l) { return strtod(s, e); }
E float x_strtof_l(const char* s, char** e, locale_t l) ALIAS(strtof_l);
E float x_strtof_l(const char* s, char** e, locale_t l) { return strtof(s, e); }
E long x_strtol_l(const char* s, char** e, int b, locale_t l) ALIAS(strtol_l);
E long x_strtol_l(const char* s, char** e, int b, locale_t l) { return strtol(s, e, b); }
E unsigned long x_strtoul_l(const char* s, char** e, int b, locale_t l) ALIAS(strtoul_l);
E unsigned long x_strtoul_l(const char* s, char** e, int b, locale_t l) { return strtoul(s, e, b); }
E double x_wcstod_l(const wchar_t* s, wchar_t** e, locale_t l) ALIAS(wcstod_l);
E double x_wcstod_l(const wchar_t* s, wchar_t** e, locale_t l) { return wcstod(s, e); }
E float x_wcstof_l(const wchar_t* s, wchar_t** e, locale_t l) ALIAS(wcstof_l);
E float x_wcstof_l(const wchar_t* s, wchar_t** e, locale_t l) { return wcstof(s, e); }
E long x_wcstol_l(const wchar_t* s, wchar_t** e, int b, locale_t l) ALIAS(wcstol_l);
E long x_wcstol_l(const wchar_t* s, wchar_t** e, int b, locale_t l) { return wcstol(s, e, b); }
E unsigned long x_wcstoul_l(const wchar_t* s, wchar_t** e, int b, locale_t l) ALIAS(wcstoul_l);
E unsigned long x_wcstoul_l(const wchar_t* s, wchar_t** e, int b, locale_t l) { return wcstoul(s, e, b); }
E char* x_strptime_l(const char* s, const char* f, struct tm* t, locale_t l) ALIAS(strptime_l);
E char* x_strptime_l(const char* s, const char* f, struct tm* t, locale_t l) { return strptime(s, f, t); }
E size_t wcsftime_l(wchar_t* s, size_t n, const wchar_t* f, const struct tm* t, locale_t l) { return wcsftime(s, n, f, t); }
E size_t x_mbsrtowcs_l(wchar_t* d, const char** s, size_t n, mbstate_t* st, locale_t l) ALIAS(mbsrtowcs_l);
E size_t x_mbsrtowcs_l(wchar_t* d, const char** s, size_t n, mbstate_t* st, locale_t l) { return mbsrtowcs(d, s, n, st); }
E size_t x_wcsrtombs_l(char* d, const wchar_t** s, size_t n, mbstate_t* st, locale_t l) ALIAS(wcsrtombs_l);
E size_t x_wcsrtombs_l(char* d, const wchar_t** s, size_t n, mbstate_t* st, locale_t l) { return wcsrtombs(d, s, n, st); }
typedef const void* trans;
E trans wctrans(const char* n) { return !strcmp(n, "tolower") ? (trans)1 : !strcmp(n, "toupper") ? (trans)2 : (errno = EINVAL, (trans)0); }
E trans wctrans_l(const char* n, locale_t l) { return wctrans(n); }
E wint_t towctrans(wint_t c, trans t) { return t == (trans)1 ? towlower(c) : t == (trans)2 ? towupper(c) : c; }
E wint_t towctrans_l(wint_t c, trans t, locale_t l) { return towctrans(c, t); }
E char* nl_langinfo(int i) { return i == 1 ? "UTF-8" : i == 45 ? "." : ""; }  // CODESET, RADIXCHAR
E char* nl_langinfo_l(int i, locale_t l) { return nl_langinfo(i); }
E int getsubopt(char** opt, char* const* keys, char** val) {
    char* s = *opt;
    size_t n = strcspn(s, ",");
    if (s[n]) s[n++] = 0;
    *opt = s + n;
    char* eq = strchr(s, '=');
    if ((*val = eq ? eq + 1 : 0)) *eq = 0;
    for (int i = 0; keys[i]; i++) if (!strcmp(keys[i], s)) return i;
    *val = s;
    return -1;
}

// ---- stdio ----
E int fflush_unlocked(FILE* f) { return fflush(f); }
E int fgetc_unlocked(FILE* f) { return getc_unlocked(f); }
E int fputc_unlocked(int c, FILE* f) { return putc_unlocked(c, f); }
E char* fgets_unlocked(char* s, int n, FILE* f) { return fgets(s, n, f); }
E int fputs_unlocked(const char* s, FILE* f) { return fputs(s, f); }
E int fileno_unlocked(FILE* f) { return fileno(f); }
E size_t fread_unlocked(void* p, size_t s, size_t n, FILE* f) { return fread(p, s, n, f); }
E size_t fwrite_unlocked(const void* p, size_t s, size_t n, FILE* f) { return fwrite(p, s, n, f); }
E size_t __fread_chk(void* p, size_t s, size_t n, FILE* f, size_t cap) { size_t t; if (__builtin_mul_overflow(s, n, &t) || t > cap) fortify("fread"); return fread(p, s, n, f); }
E size_t __fwrite_chk(const void* p, size_t s, size_t n, FILE* f, size_t cap) { size_t t; if (__builtin_mul_overflow(s, n, &t) || t > cap) fortify("fwrite"); return fwrite(p, s, n, f); }
E FILE* fopen64(const char* p, const char* m) { return fopen(p, m); }
E FILE* freopen64(const char* p, const char* m, FILE* f) { return freopen(p, m, f); }
E FILE* tmpfile64(void) { return tmpfile(); }
E int fseeko64(FILE* f, off64_t o, int w) { return fseeko(f, o, w); }
E off64_t ftello64(FILE* f) { return ftello(f); }
E int fgetpos64(FILE* f, fpos_t* p) { return fgetpos(f, p); }
E int fsetpos64(FILE* f, const fpos_t* p) { return fsetpos(f, p); }

// ---- files ----
E ssize_t preadv(int f, const struct iovec* v, int n, off_t o) { return syscall(__NR_preadv, f, v, (long)n, o, 0L); }
E ssize_t pwritev(int f, const struct iovec* v, int n, off_t o) { return syscall(__NR_pwritev, f, v, (long)n, o, 0L); }
E ssize_t preadv64(int f, const struct iovec* v, int n, off64_t o) { return preadv(f, v, n, o); }
E ssize_t pwritev64(int f, const struct iovec* v, int n, off64_t o) { return pwritev(f, v, n, o); }
E ssize_t __write_chk(int f, const void* p, size_t n, size_t cap) { if (n > cap) fortify("write"); return write(f, p, n); }
E ssize_t __pwrite_chk(int f, const void* p, size_t n, off_t o, size_t cap) { if (n > cap) fortify("pwrite"); return pwrite(f, p, n, o); }
E ssize_t __pwrite64_chk(int f, const void* p, size_t n, off64_t o, size_t cap) { return __pwrite_chk(f, p, n, o, cap); }
E ssize_t __sendto_chk(int f, const void* p, size_t n, size_t cap, int fl, const struct sockaddr* a, socklen_t l) { if (n > cap) fortify("sendto"); return sendto(f, p, n, fl, a, l); }
E char* __getcwd_chk(char* p, size_t n, size_t cap) { if (n > cap) fortify("getcwd"); return getcwd(p, n); }
E int renameat2(int a, const char* b, int c, const char* d, unsigned f) { return syscall(__NR_renameat2, a, b, c, d, f); }
// Numbers newer than the headers.
#ifdef __arm__
#define NR(arm64, arm) arm
#else
#define NR(arm64, arm) arm64
#endif
E int memfd_create(const char* n, unsigned f) { return syscall(NR(279, 385), n, f); }
E int statx(int d, const char* p, int f, unsigned m, void* s) { return syscall(NR(291, 397), d, p, f, m, s); }
E int syncfs(int f) { return syscall(__NR_syncfs, f); }
#ifdef __arm__
E int sync_file_range(int f, off64_t o, off64_t n, unsigned fl) { return syscall(341, f, fl, (long)o, (long)(o >> 32), (long)n, (long)(n >> 32)); }
#else
E int sync_file_range(int f, off64_t o, off64_t n, unsigned fl) { return syscall(84, f, o, n, fl); }
#endif
E int close_range(unsigned a, unsigned b, int f) { return syscall(436, a, b, f); }
E int futimesat(int d, const char* p, const struct timeval t[2]) {
    struct timespec s[2];
    if (t) for (int i = 0; i < 2; i++) s[i].tv_sec = t[i].tv_sec, s[i].tv_nsec = t[i].tv_usec * 1000;
    return utimensat(d, p, t ? s : 0, 0);
}
E int futimes(int f, const struct timeval t[2]) {
    struct timespec s[2];
    if (t) for (int i = 0; i < 2; i++) s[i].tv_sec = t[i].tv_sec, s[i].tv_nsec = t[i].tv_usec * 1000;
    return futimens(f, t ? s : 0);
}
E int lutimes(const char* p, const struct timeval t[2]) { return futimesat(AT_FDCWD, p, t); }
E int lockf(int f, int cmd, off_t n) { return fcntl(f, F_GETFD) < 0 ? -1 : 0; }
E int lockf64(int f, int cmd, off64_t n) { return lockf(f, cmd, n); }
E int scandirat(int d, const char* p, struct dirent*** l, int (*flt)(const struct dirent*), int (*cmp)(const struct dirent**, const struct dirent**)) {
    int fd = openat(d, p, O_RDONLY | O_DIRECTORY | O_CLOEXEC);
    if (fd < 0) return -1;
    DIR* dir = fdopendir(fd);
    struct dirent *e, **v = 0;
    int n = 0;
    while (dir && (e = readdir(dir))) {
        if (flt && !flt(e)) continue;
        v = realloc(v, (n + 1) * sizeof *v);
        memcpy(v[n++] = malloc(e->d_reclen), e, e->d_reclen);
    }
    if (dir) closedir(dir);
    if (n && cmp) qsort(v, n, sizeof *v, (int (*)(const void*, const void*))cmp);
    *l = v;
    return n;
}
typedef struct { size_t pathc, matchc, offs; int flags; char** pathv; void* pad[6]; } gl;
static int bystr(const void* a, const void* b) { return strcmp(*(char* const*)a, *(char* const*)b); }
static void gadd(gl* g, const char* s) {
    g->pathv = realloc(g->pathv, (g->offs + g->pathc + 2) * sizeof(char*));
    g->pathv[g->offs + g->pathc++] = strdup(s), g->pathv[g->offs + g->pathc] = 0;
}
static void gwalk(gl* g, char* base, size_t n, const char* p) {
    while (*p == '/') base[n++] = *p++;
    base[n] = 0;
    if (!*p) { struct stat s; if (!lstat(n ? base : ".", &s)) gadd(g, base); return; }
    size_t k = strcspn(p, "/");
    char part[256];
    if (k > 255 || n + 256 >= PATH_MAX) return;
    memcpy(part, p, k), part[k] = 0;
    if (!strpbrk(part, "*?[")) {
        memcpy(base + n, part, k + 1);
        struct stat s;
        if (!lstat(base, &s)) p[k] ? gwalk(g, base, n + k, p + k) : gadd(g, base);
        return;
    }
    DIR* d = opendir(n ? base : ".");
    for (struct dirent* e; d && (e = readdir(d));)
        if (!fnmatch(part, e->d_name, FNM_PERIOD)) {
            size_t m = strlen(e->d_name);
            memcpy(base + n, e->d_name, m + 1);
            p[k] ? gwalk(g, base, n + m, p + k) : gadd(g, base);
        }
    if (d) closedir(d);
}
E int glob(const char* p, int fl, int (*err)(const char*, int), gl* g) {
    enum { APPEND = 1, DOOFFS = 2, MARK = 8, NOCHECK = 16, NOSORT = 32 };
    char base[PATH_MAX + 256];
    if (!(fl & APPEND)) g->pathc = 0, g->pathv = 0;
    if (!(fl & DOOFFS)) g->offs = 0;
    size_t old = g->pathc;
    gwalk(g, base, 0, p);
    if ((g->matchc = g->pathc - old) == 0) {
        if (!(fl & NOCHECK)) return -3;
        gadd(g, p);
    } else if (!(fl & NOSORT)) qsort(g->pathv + g->offs + old, g->matchc, sizeof(char*), bystr);
    for (size_t i = 0; i < g->offs; i++) g->pathv[i] = 0;
    return 0;
}
E void globfree(gl* g) { for (size_t i = 0; i < g->pathc; i++) free(g->pathv[g->offs + i]); free(g->pathv); g->pathv = 0, g->pathc = 0; }

// ---- process and system ----
E ssize_t getrandom(void* p, size_t n, unsigned f) { return syscall(NR(278, 384), p, n, f); }
E int getentropy(void* p, size_t n) { if (n > 256) { errno = EIO; return -1; } return getrandom(p, n, 0) == (ssize_t)n ? 0 : -1; }
E int getloadavg(double* v, int n) { for (int i = 0; i < n && i < 3; i++) v[i] = 0; return n < 3 ? n : 3; }
E int getdomainname(char* p, size_t n) { if (n < 7) { errno = EINVAL; return -1; } strcpy(p, "(none)"); return 0; }
E int getlogin_r(char* p, size_t n) { struct passwd* w = getpwuid(getuid()); if (!w) return ENOENT; return strlcpy(p, w->pw_name, n) >= n ? ERANGE : 0; }
E int x_android_get_device_api_level(void) ALIAS(android_get_device_api_level);
E int x_android_get_device_api_level(void) { char v[PROP_VALUE_MAX] = ""; __system_property_get("ro.build.version.sdk", v); int n = atoi(v); return n > 0 ? n : -1; }
E void __system_property_read_callback(const prop_info* p, void (*f)(void*, const char*, const char*, uint32_t), void* c) {
    char n[PROP_NAME_MAX], v[PROP_VALUE_MAX];
    __system_property_read(p, n, v);
    f(c, n, v, 0);
}
E pid_t _Fork(void) { return fork(); }
E int backtrace(void** v, int n) { int k = 0; for (void** f = __builtin_frame_address(0); f && k < n && f[1]; f = f[0]) { v[k++] = f[1]; if ((void**)f[0] <= f) break; } return k; }

// ---- time ----
E int timespec_get(struct timespec* t, int b) { return b >= 1 && b <= 4 && !clock_gettime(b - 1, t) ? b : 0; }
E int timespec_getres(struct timespec* t, int b) { return b >= 1 && b <= 4 && !clock_getres(b - 1, t) ? b : 0; }

// ---- signals (sigset_t is already 64 bits wide on arm64) ----
E int sigaction64(int s, const struct sigaction* a, struct sigaction* o) { return sigaction(s, a, o); }
E int sigaddset64(sigset_t* s, int n) { return sigaddset(s, n); }
E int sigdelset64(sigset_t* s, int n) { return sigdelset(s, n); }
E int sigemptyset64(sigset_t* s) { return sigemptyset(s); }
E int sigfillset64(sigset_t* s) { return sigfillset(s); }
E int sigismember64(const sigset_t* s, int n) { return sigismember(s, n); }
E int sigpending64(sigset_t* s) { return sigpending(s); }
E int sigprocmask64(int h, const sigset_t* s, sigset_t* o) { return sigprocmask(h, s, o); }
E int pthread_sigmask64(int h, const sigset_t* s, sigset_t* o) { return pthread_sigmask(h, s, o); }
E int sigsuspend64(const sigset_t* s) { return sigsuspend(s); }
E int sigwait64(const sigset_t* s, int* n) { return sigwait(s, n); }
E int sigtimedwait64(const sigset_t* s, siginfo_t* i, const struct timespec* t) { return sigtimedwait(s, i, t); }
E int sigwaitinfo64(const sigset_t* s, siginfo_t* i) { return sigwaitinfo(s, i); }
static int change(int how, int n) { sigset_t s; sigemptyset(&s); return sigaddset(&s, n) ? -1 : sigprocmask(how, &s, 0); }
E int sighold(int n) { return change(SIG_BLOCK, n); }
E int sigrelse(int n) { return change(SIG_UNBLOCK, n); }
E int sigignore(int n) { return signal(n, SIG_IGN) == SIG_ERR ? -1 : 0; }
E int sigpause(int n) { sigset_t s; sigprocmask(0, 0, &s), sigdelset(&s, n); return sigsuspend(&s); }
E int epoll_pwait64(int e, struct epoll_event* v, int n, int t, const sigset_t* s) { return epoll_pwait(e, v, n, t, s); }
E int ppoll64(struct pollfd* f, nfds_t n, const struct timespec* t, const sigset_t* s) { return ppoll(f, n, t, s); }
E int pselect64(int n, fd_set* r, fd_set* w, fd_set* e, const struct timespec* t, const sigset_t* s) { return pselect(n, r, w, e, t, s); }

E int pthread_sigqueue(pthread_t t, int n, const union sigval v) {
    siginfo_t i;
    memset(&i, 0, sizeof i);
    i.si_signo = n, i.si_code = SI_QUEUE, i.si_pid = getpid(), i.si_uid = getuid(), i.si_value = v;
    return syscall(__NR_rt_tgsigqueueinfo, getpid(), pthread_gettid_np(t), n, &i) ? errno : 0;
}
E int signalfd64(int f, const sigset_t* s, int fl) { return syscall(__NR_signalfd4, f, s, 8L, fl); }
E void (*sigset(int n, void (*h)(int)))(int) { return signal(n, h); }

// ---- threads ----
static int until(clockid_t clock, const struct timespec* abs, struct timespec* real) {  // the same moment on CLOCK_REALTIME
    struct timespec a, b;
    if (abs->tv_nsec < 0 || abs->tv_nsec >= 1000000000) return EINVAL;
    if (clock != CLOCK_REALTIME && clock != CLOCK_MONOTONIC) return EINVAL;
    clock_gettime(clock, &a), clock_gettime(CLOCK_REALTIME, &b);
    long long d = (abs->tv_sec - a.tv_sec) * 1000000000LL + abs->tv_nsec - a.tv_nsec + b.tv_nsec + b.tv_sec * 1000000000LL;
    if (d < 0) d = 0;
    real->tv_sec = d / 1000000000, real->tv_nsec = d % 1000000000;
    return 0;
}
E int pthread_mutex_clocklock(pthread_mutex_t* m, clockid_t c, const struct timespec* t) { struct timespec r; int e = until(c, t, &r); return e ? e : pthread_mutex_timedlock(m, &r); }
E int pthread_mutex_timedlock_monotonic_np(pthread_mutex_t* m, const struct timespec* t) { return pthread_mutex_clocklock(m, CLOCK_MONOTONIC, t); }
E int pthread_cond_clockwait(pthread_cond_t* v, pthread_mutex_t* m, clockid_t c, const struct timespec* t) {
    struct timespec now, d;
    if (c != CLOCK_REALTIME && c != CLOCK_MONOTONIC) return EINVAL;
    clock_gettime(c, &now);
    long long n = (t->tv_sec - now.tv_sec) * 1000000000LL + t->tv_nsec - now.tv_nsec;
    if (n < 0) n = 0;
    d.tv_sec = n / 1000000000, d.tv_nsec = n % 1000000000;
    extern int pthread_cond_timedwait_relative_np(pthread_cond_t*, pthread_mutex_t*, const struct timespec*) __attribute__((weak));
    if (pthread_cond_timedwait_relative_np) return pthread_cond_timedwait_relative_np(v, m, &d);
    clock_gettime(CLOCK_REALTIME, &now);
    now.tv_sec += d.tv_sec, now.tv_nsec += d.tv_nsec;
    if (now.tv_nsec >= 1000000000) now.tv_sec++, now.tv_nsec -= 1000000000;
    return pthread_cond_timedwait(v, m, &now);
}
E int pthread_cond_timedwait_monotonic_np(pthread_cond_t* v, pthread_mutex_t* m, const struct timespec* t) { return pthread_cond_clockwait(v, m, CLOCK_MONOTONIC, t); }
E int pthread_rwlock_clockrdlock(pthread_rwlock_t* l, clockid_t c, const struct timespec* t) { struct timespec r; int e = until(c, t, &r); return e ? e : pthread_rwlock_timedrdlock(l, &r); }
E int pthread_rwlock_clockwrlock(pthread_rwlock_t* l, clockid_t c, const struct timespec* t) { struct timespec r; int e = until(c, t, &r); return e ? e : pthread_rwlock_timedwrlock(l, &r); }
E int pthread_rwlock_timedrdlock_monotonic_np(pthread_rwlock_t* l, const struct timespec* t) { return pthread_rwlock_clockrdlock(l, CLOCK_MONOTONIC, t); }
E int pthread_rwlock_timedwrlock_monotonic_np(pthread_rwlock_t* l, const struct timespec* t) { return pthread_rwlock_clockwrlock(l, CLOCK_MONOTONIC, t); }
E int sem_clockwait(sem_t* s, clockid_t c, const struct timespec* t) { struct timespec r; int e = until(c, t, &r); if (e) { errno = e; return -1; } return sem_timedwait(s, &r); }
E int sem_timedwait_monotonic_np(sem_t* s, const struct timespec* t) { return sem_clockwait(s, CLOCK_MONOTONIC, t); }
E int pthread_getname_np(pthread_t t, char* p, size_t n) {
    if (n < 16) return ERANGE;
    if (t == pthread_self()) return prctl(PR_GET_NAME, p) ? errno : 0;
    char path[64];
    snprintf(path, sizeof path, "/proc/self/task/%d/comm", pthread_gettid_np(t));
    int f = open(path, O_RDONLY | O_CLOEXEC);
    if (f < 0) return errno;
    ssize_t k = read(f, p, n - 1);
    close(f);
    if (k < 0) return errno;
    if (k && p[k - 1] == '\n') k--;
    p[k] = 0;
    return 0;
}
E int pthread_setschedprio(pthread_t t, int p) { return p ? EPERM : 0; }
E int pthread_attr_setinheritsched(pthread_attr_t* a, int v) { return v == 1 || v == 2 ? 0 : EINVAL; }
E int pthread_attr_getinheritsched(const pthread_attr_t* a, int* v) { *v = 1; return 0; }
E int pthread_mutexattr_setprotocol(pthread_mutexattr_t* a, int v) { return v == 0 || v == 1 ? 0 : EINVAL; }
E int pthread_mutexattr_getprotocol(const pthread_mutexattr_t* a, int* v) { *v = 0; return 0; }

typedef struct { int v; int pad; } spin;  // pthread_spinlock_t is a long
E int pthread_spin_init(spin* s, int sh) { s->v = 0; return 0; }
E int pthread_spin_destroy(spin* s) { return __atomic_load_n(&s->v, __ATOMIC_RELAXED) ? EBUSY : 0; }
E int pthread_spin_trylock(spin* s) { return __atomic_exchange_n(&s->v, 1, __ATOMIC_ACQUIRE) ? EBUSY : 0; }
E int pthread_spin_lock(spin* s) { while (pthread_spin_trylock(s)) sched_yield(); return 0; }
E int pthread_spin_unlock(spin* s) { __atomic_store_n(&s->v, 0, __ATOMIC_RELEASE); return 0; }

typedef struct { int* shared; unsigned need, have, round, pad; } barrier;  // pthread_barrier_t is 32 bytes
static long futex(void* a, int op, int v) { return syscall(__NR_futex, a, op, v, 0, 0, 0); }
E int pthread_barrierattr_init(int* a) { *a = 0; return 0; }
E int pthread_barrierattr_destroy(int* a) { return 0; }
E int pthread_barrierattr_setpshared(int* a, int v) { *a = v; return 0; }
E int pthread_barrierattr_getpshared(const int* a, int* v) { *v = *a; return 0; }
E int pthread_barrier_init(barrier* b, const int* a, unsigned n) { if (!n) return EINVAL; memset(b, 0, 32), b->need = n; return 0; }
E int pthread_barrier_destroy(barrier* b) { return b->have ? EBUSY : 0; }
E int pthread_barrier_wait(barrier* b) {
    unsigned r = __atomic_load_n(&b->round, __ATOMIC_ACQUIRE);
    if (__atomic_add_fetch(&b->have, 1, __ATOMIC_ACQ_REL) == b->need) {
        __atomic_store_n(&b->have, 0, __ATOMIC_RELAXED), __atomic_add_fetch(&b->round, 1, __ATOMIC_RELEASE);
        futex(&b->round, 1, INT_MAX);
        return -1;  // PTHREAD_BARRIER_SERIAL_THREAD
    }
    while (__atomic_load_n(&b->round, __ATOMIC_ACQUIRE) == r) futex(&b->round, 0, r);
    return 0;
}

// C11 threads: thrd_success 0, thrd_busy 1, thrd_error 2, thrd_nomem 3, thrd_timedout 4
static int thrd(int e) { return e == 0 ? 0 : e == EBUSY ? 1 : e == ENOMEM ? 3 : e == ETIMEDOUT ? 4 : 2; }
E void call_once(pthread_once_t* o, void (*f)(void)) { pthread_once(o, f); }
E int cnd_init(pthread_cond_t* c) { return thrd(pthread_cond_init(c, 0)); }
E void cnd_destroy(pthread_cond_t* c) { pthread_cond_destroy(c); }
E int cnd_signal(pthread_cond_t* c) { return thrd(pthread_cond_signal(c)); }
E int cnd_broadcast(pthread_cond_t* c) { return thrd(pthread_cond_broadcast(c)); }
E int cnd_wait(pthread_cond_t* c, pthread_mutex_t* m) { return thrd(pthread_cond_wait(c, m)); }
E int cnd_timedwait(pthread_cond_t* c, pthread_mutex_t* m, const struct timespec* t) { return thrd(pthread_cond_timedwait(c, m, t)); }
E int mtx_init(pthread_mutex_t* m, int type) {
    pthread_mutexattr_t a;
    pthread_mutexattr_init(&a), pthread_mutexattr_settype(&a, type & 1 ? PTHREAD_MUTEX_RECURSIVE : PTHREAD_MUTEX_NORMAL);
    return thrd(pthread_mutex_init(m, &a));
}
E void mtx_destroy(pthread_mutex_t* m) { pthread_mutex_destroy(m); }
E int mtx_lock(pthread_mutex_t* m) { return thrd(pthread_mutex_lock(m)); }
E int mtx_trylock(pthread_mutex_t* m) { return thrd(pthread_mutex_trylock(m)); }
E int mtx_unlock(pthread_mutex_t* m) { return thrd(pthread_mutex_unlock(m)); }
E int mtx_timedlock(pthread_mutex_t* m, const struct timespec* t) { return thrd(pthread_mutex_timedlock(m, t)); }
struct start { int (*f)(void*); void* a; };
static void* starter(void* p) { struct start s = *(struct start*)p; free(p); return (void*)(intptr_t)s.f(s.a); }
E int thrd_create(pthread_t* t, int (*f)(void*), void* a) { struct start* s = malloc(sizeof *s); s->f = f, s->a = a; int e = pthread_create(t, 0, starter, s); if (e) free(s); return thrd(e); }
E pthread_t thrd_current(void) { return pthread_self(); }
E int thrd_detach(pthread_t t) { return thrd(pthread_detach(t)); }
E int thrd_equal(pthread_t a, pthread_t b) { return a == b; }
E void thrd_exit(int r) { pthread_exit((void*)(intptr_t)r); }
E int thrd_join(pthread_t t, int* r) { void* v = 0; int e = pthread_join(t, &v); if (r) *r = (intptr_t)v; return thrd(e); }
E int thrd_sleep(const struct timespec* t, struct timespec* rem) { return nanosleep(t, rem) == 0 ? 0 : errno == EINTR ? -1 : -2; }
E void thrd_yield(void) { sched_yield(); }
E int tss_create(pthread_key_t* k, void (*d)(void*)) { return thrd(pthread_key_create(k, d)); }
E void tss_delete(pthread_key_t k) { pthread_key_delete(k); }
E void* tss_get(pthread_key_t k) { return pthread_getspecific(k); }
E int tss_set(pthread_key_t k, void* v) { return thrd(pthread_setspecific(k, v)); }

// ---- fdsan: ownership tags are kept, and a mismatch is not an error (its warn-once level is off) ----
static uint64_t tags[1024];
E uint64_t android_fdsan_create_owner_tag(int type, uint64_t v) { return v ? (uint64_t)type << 56 | (v & 0xffffffffffffff) : 0; }
E uint64_t android_fdsan_get_owner_tag(int f) { return f >= 0 && f < 1024 ? tags[f] : 0; }
E uint64_t android_fdsan_get_tag_value(uint64_t t) { return t << 8 >> 8; }
E const char* android_fdsan_get_tag_type(uint64_t t) { return t >> 56 == 3 ? "unique_fd" : "native object of unknown type"; }
E void android_fdsan_exchange_owner_tag(int f, uint64_t was, uint64_t now) { if (f >= 0 && f < 1024) tags[f] = now; }
E int android_fdsan_close_with_tag(int f, uint64_t t) { if (f >= 0 && f < 1024) tags[f] = 0; return close(f); }
E int android_fdsan_get_error_level(void) { return 0; }
E int android_fdsan_set_error_level(int v) { return 0; }

// ---- network interfaces: only loopback, as there is no network ----
extern const struct in6_addr E x_in6addr_any ALIAS(in6addr_any);
E const struct in6_addr x_in6addr_any = {{{0}}};
extern const struct in6_addr E x_in6addr_loopback ALIAS(in6addr_loopback);
E const struct in6_addr x_in6addr_loopback = {{{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1}}};
struct ifaddrs { struct ifaddrs* next; char* name; unsigned flags; struct sockaddr *addr, *mask, *broad; void* data; };
struct lo { struct ifaddrs i; struct sockaddr_in a, m; };
E int getifaddrs(struct ifaddrs** out) {
    struct lo* l = calloc(1, sizeof *l);
    l->a.sin_family = l->m.sin_family = AF_INET, l->a.sin_addr.s_addr = htonl(0x7f000001), l->m.sin_addr.s_addr = htonl(0xff000000);
    l->i.name = "lo", l->i.flags = 0x49;  // UP, LOOPBACK, RUNNING
    l->i.addr = (struct sockaddr*)&l->a, l->i.mask = (struct sockaddr*)&l->m;
    *out = &l->i;
    return 0;
}
E void freeifaddrs(struct ifaddrs* l) { free(l); }
struct nameindex { unsigned index; char* name; };
E struct nameindex* if_nameindex(void) { struct nameindex* v = calloc(2, sizeof *v); v[0].index = 1, v[0].name = "lo"; return v; }
E void if_freenameindex(struct nameindex* v) { free(v); }

// ---- iconv between the Unicode encodings, ASCII and Latin-1 ----
enum { U8, A7, L1, U16LE, U16BE, U32LE, U32BE, U16, U32 };
static int charset(const char* s, int* flags) {
    static const char* const n[] = {"utf8", "ascii", "iso88591", "utf16le", "utf16be", "utf32le", "utf32be", "utf16", "utf32", "wchart", "usascii", "latin1"};
    static const char id[] = {U8, A7, L1, U16LE, U16BE, U32LE, U32BE, U16, U32, U32LE, A7, L1};
    char k[32];
    int j = 0;
    for (; *s && *s != '/' && j < 31; s++) if (isalnum((unsigned char)*s)) k[j++] = tolower((unsigned char)*s);
    k[j] = 0;
    if (strstr(s, "IGNORE")) *flags |= 1;
    if (strstr(s, "TRANSLIT")) *flags |= 2;
    for (unsigned i = 0; i < sizeof id; i++) if (!strcmp(k, n[i])) return id[i];
    return -1;
}
struct conv { int from, to, flags, begun, wrote; };
E void* iconv_open(const char* to, const char* from) {
    int fl = 0, dummy = 0, t = charset(to, &fl), f = charset(from, &dummy);
    if (t < 0 || f < 0) { errno = EINVAL; return (void*)-1; }
    struct conv* c = calloc(1, sizeof *c);
    c->from = f, c->to = t, c->flags = fl;
    return c;
}
E int iconv_close(void* c) { free(c); return 0; }
static int get(int cs, const unsigned char* p, size_t n, uint32_t* out) {  // bytes used, 0 incomplete, -1 invalid
    uint32_t c, d;
    switch (cs) {
    case A7: *out = *p; return *p < 128 ? 1 : -1;
    case L1: *out = *p; return 1;
    case U16LE: case U16BE:
        if (n < 2) return 0;
        c = cs == U16LE ? p[0] | p[1] << 8 : p[1] | p[0] << 8;
        if (c >> 10 == 0x37) return -1;
        if (c >> 10 == 0x36) {
            if (n < 4) return 0;
            d = cs == U16LE ? p[2] | p[3] << 8 : p[3] | p[2] << 8;
            if (d >> 10 != 0x37) return -1;
            *out = 0x10000 + ((c & 0x3ff) << 10) + (d & 0x3ff);
            return 4;
        }
        *out = c;
        return 2;
    case U32LE: case U32BE:
        if (n < 4) return 0;
        c = cs == U32LE ? p[0] | p[1] << 8 | p[2] << 16 | (uint32_t)p[3] << 24 : p[3] | p[2] << 8 | p[1] << 16 | (uint32_t)p[0] << 24;
        *out = c;
        return c > 0x10ffff || c >> 11 == 0x1b ? -1 : 4;
    }
    if (*p < 0x80) { *out = *p; return 1; }
    int k = *p >= 0xf0 && *p < 0xf5 ? 4 : *p >= 0xe0 && *p < 0xf0 ? 3 : *p >= 0xc2 && *p < 0xe0 ? 2 : 0;
    if (!k) return -1;
    c = *p & (0x7f >> k);
    for (int i = 1; i < k; i++) { if ((size_t)i >= n) return 0; if (p[i] >> 6 != 2) return -1; c = c << 6 | (p[i] & 63); }
    *out = c;
    return c < (k == 3 ? 0x800u : k == 4 ? 0x10000u : 0x80u) || c > 0x10ffff || c >> 11 == 0x1b ? -1 : k;
}
static int put(int cs, uint32_t c, unsigned char* o) {  // bytes, -1 not representable
    switch (cs) {
    case A7: o[0] = c; return c < 128 ? 1 : -1;
    case L1: o[0] = c; return c < 256 ? 1 : -1;
    case U16LE: case U16BE: {
        uint32_t u[2] = {c};
        int k = 1;
        if (c > 0xffff) u[0] = 0xd800 | (c - 0x10000) >> 10, u[1] = 0xdc00 | (c & 0x3ff), k = 2;
        for (int i = 0; i < k; i++) o[2 * i + (cs == U16BE)] = u[i], o[2 * i + (cs == U16LE)] = u[i] >> 8;
        return 2 * k;
    }
    case U32LE: case U32BE: for (int i = 0; i < 4; i++) o[cs == U32LE ? i : 3 - i] = c >> 8 * i; return 4;
    }
    if (c < 0x80) { o[0] = c; return 1; }
    if (c < 0x800) { o[0] = 0xc0 | c >> 6, o[1] = 0x80 | (c & 63); return 2; }
    if (c < 0x10000) { o[0] = 0xe0 | c >> 12, o[1] = 0x80 | (c >> 6 & 63), o[2] = 0x80 | (c & 63); return 3; }
    o[0] = 0xf0 | c >> 18, o[1] = 0x80 | (c >> 12 & 63), o[2] = 0x80 | (c >> 6 & 63), o[3] = 0x80 | (c & 63);
    return 4;
}
E size_t iconv(void* cv, char** in, size_t* inl, char** out, size_t* outl) {
    struct conv* c = cv;
    size_t lossy = 0;
    if (!in || !*in) { c->begun = c->wrote = 0; return 0; }
    while (*inl) {
        if (!c->begun) {  // a byte order mark decides between the two orders
            unsigned char* p = (unsigned char*)*in;
            c->begun = 1;
            if (c->from == U16) {
                int bom = *inl >= 2 ? p[0] << 8 | p[1] : 0;
                c->from = bom == 0xfeff ? U16BE : U16LE;
                if (bom == 0xfeff || bom == 0xfffe) { *in += 2, *inl -= 2; continue; }
            } else if (c->from == U32) c->from = U32LE;
        }
        uint32_t u;
        unsigned char o[8];
        int n = get(c->from, (unsigned char*)*in, *inl, &u), k = 0, to = c->to == U16 ? U16LE : c->to == U32 ? U32LE : c->to;
        if (n == 0) { errno = EINVAL; return -1; }
        if (n < 0) {
            if (c->flags & 1) { ++*in, --*inl, lossy++; continue; }
            errno = EILSEQ;
            return -1;
        }
        if (c->to != to && !c->wrote) k = put(to, 0xfeff, o);
        int m = put(to, u, o + k);
        if (m < 0) {
            if (c->flags & 1) { *in += n, *inl -= n, lossy++; continue; }
            if (!(c->flags & 2)) { errno = EILSEQ; return -1; }
            m = put(to, '?', o + k), lossy++;
        }
        if ((size_t)(k + m) > *outl) { errno = E2BIG; return -1; }
        memcpy(*out, o, k + m), *out += k + m, *outl -= k + m, *in += n, *inl -= n, c->wrote = 1;
    }
    return lossy;
}

// ---- hash tables (hcreate and friends) ----
typedef struct { char* key; void* data; } entry;
struct table { entry* e; size_t cap, n; };
static struct table shared;
E int hcreate_r(size_t n, struct table* t) { t->cap = n * 2 + 7, t->n = 0; return (t->e = calloc(t->cap, sizeof(entry))) != 0; }
E void hdestroy_r(struct table* t) { free(t->e), t->e = 0; }
E int hsearch_r(entry x, int act, entry** r, struct table* t) {
    size_t h = 5381;
    for (const char* s = x.key; *s; s++) h = h * 33 ^ (unsigned char)*s;
    for (size_t i = 0; i < t->cap; i++) {
        entry* e = &t->e[(h + i) % t->cap];
        if (e->key && strcmp(e->key, x.key)) continue;
        if (!e->key) { if (!act) break; *e = x, t->n++; }
        *r = e;
        return 1;
    }
    *r = 0, errno = act ? ENOMEM : ESRCH;
    return 0;
}
E int hcreate(size_t n) { return hcreate_r(n, &shared); }
E void hdestroy(void) { hdestroy_r(&shared); }
E entry* hsearch(entry x, int act) { entry* r = 0; hsearch_r(x, act, &r, &shared); return r; }

// The loader puts the offset of the module's block where the module number goes.
E void* __tls_get_addr(size_t* i) { return (char*)__builtin_thread_pointer() + i[0] + i[1]; }
#ifdef __arm__
E __attribute__((naked)) void __aeabi_read_tp(void) {  // changes no register but r0
    __asm__(".arch armv7-a\n mrc p15, 0, r0, c13, c0, 3\n bx lr");
}
#endif

// ---- libdl and liblog ----
E void* dlvsym(void* h, const char* s, const char* v) { extern void* dlsym(void*, const char*); return dlsym(h, s); }
E void __cfi_slowpath(uint64_t t, void* p) {}
E void __cfi_slowpath_diag(uint64_t t, void* p, void* d) {}
extern int __android_log_write(int, const char*, const char*);
static int minprio = 2;
static char deftag[64] = "gonidbg";
struct logmsg { size_t size; int buf, prio; const char *tag, *file; unsigned line; const char* msg; };
E int __android_log_set_minimum_priority(int p) { int o = minprio; minprio = p; return o; }
E int __android_log_get_minimum_priority(void) { return minprio; }
E int __android_log_is_loggable_len(int p, const char* t, size_t n, int def) { return p >= minprio; }
E void __android_log_set_default_tag(const char* t) { strlcpy(deftag, t, sizeof deftag); }
E void __android_log_logd_logger(const struct logmsg* m) { __android_log_write(m->prio, m->tag ? m->tag : deftag, m->msg); }
static void (*logger)(const struct logmsg*) = __android_log_logd_logger;
E void __android_log_stderr_logger(const struct logmsg* m) { fprintf(stderr, "%s: %s\n", m->tag ? m->tag : deftag, m->msg); }
E void __android_log_set_logger(void (*f)(const struct logmsg*)) { logger = f; }
E void __android_log_write_log_message(struct logmsg* m) { if (m->prio >= minprio) logger(m); }
E void __android_log_default_aborter(const char* m) { abort(); }
static void (*aborter)(const char*) = __android_log_default_aborter;
E void __android_log_set_aborter(void (*f)(const char*)) { aborter = f; }
E void __android_log_call_aborter(const char* m) { aborter(m); }

// ---- libm: the complex functions ----
extern double log(double), atan2(double, double), hypot(double, double);
E double complex clog(double complex z) { return log(hypot(creal(z), cimag(z))) + I * atan2(cimag(z), creal(z)); }
E float complex clogf(float complex z) { return clog(z); }
E double complex cpow(double complex a, double complex b) { return a == 0 ? (b == 0 ? 1 : 0) : cexp(b * clog(a)); }
E float complex cpowf(float complex a, float complex b) { return cpow(a, b); }

// ---- system calls that only got a function later

#define CALL(type, name, params, ...) type name params { return (type)syscall(__VA_ARGS__); }
struct timex;
CALL(int, adjtimex, (struct timex* t), __NR_adjtimex, t)
CALL(int, clock_adjtime, (clockid_t c, struct timex* t), __NR_clock_adjtime, c, t)
CALL(int, setdomainname, (const char* n, size_t len), __NR_setdomainname, n, len)
CALL(int, quotactl, (int op, const char* special, int id, char* at), __NR_quotactl, op, special, id, at)
CALL(int, mlock2, (const void* p, size_t n, int flags), __NR_mlock2, p, n, flags)
CALL(int, pidfd_open, (pid_t pid, unsigned flags), __NR_pidfd_open, pid, flags)
CALL(int, pidfd_getfd, (int pidfd, int fd, unsigned flags), __NR_pidfd_getfd, pidfd, fd, flags)
CALL(int, pidfd_send_signal, (int pidfd, int sig, siginfo_t* i, unsigned flags), __NR_pidfd_send_signal, pidfd, sig, i, flags)
CALL(ssize_t, process_madvise, (int pidfd, const struct iovec* v, size_t n, int advice, unsigned flags), __NR_process_madvise, pidfd, v, n, advice, flags)
CALL(ssize_t, copy_file_range, (int in, off64_t* at, int out, off64_t* to, size_t n, unsigned flags), __NR_copy_file_range, in, at, out, to, n, flags)
// The kernel takes the position in two halves, in both kinds of code.
#define HALVES(at) (unsigned long)(at), (unsigned long)((unsigned long long)(at) >> 32 >> (sizeof(long) * 8 - 32))
CALL(ssize_t, preadv64v2, (int fd, const struct iovec* v, int n, off64_t at, int flags), __NR_preadv2, fd, v, n, HALVES(at), flags)
CALL(ssize_t, pwritev64v2, (int fd, const struct iovec* v, int n, off64_t at, int flags), __NR_pwritev2, fd, v, n, HALVES(at), flags)
ssize_t preadv2(int fd, const struct iovec* v, int n, off_t at, int flags) { return preadv64v2(fd, v, n, at, flags); }
ssize_t pwritev2(int fd, const struct iovec* v, int n, off_t at, int flags) { return pwritev64v2(fd, v, n, at, flags); }

int epoll_pwait2(int fd, struct epoll_event* ev, int n, const struct timespec* t, const sigset_t* mask) {
    // Rounded up: it must not end before the time.
    long long ms = t ? t->tv_sec * 1000LL + (t->tv_nsec + 999999) / 1000000 : -1;
    return epoll_pwait(fd, ev, n, ms > INT_MAX ? INT_MAX : (int)ms, mask);
}
