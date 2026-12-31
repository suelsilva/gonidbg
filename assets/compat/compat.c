// libcompat.so: what newer versions of Android added to libc, libm, libdl and
// liblog after the API level 23 ones bundled here, for libraries built with a
// higher minSdkVersion. It is guest code, on top of the bundled libc.
//
// Not here: what needs a kernel feature the emulator lacks (System V IPC),
// and _Unwind_*, which the NDK links in statically.
//
// Build:
//   aarch64-linux-android23-clang -shared -fPIC -O2 -fno-builtin -Wl,-soname,libcompat.so -s -o ../android/sdk23/lib64/libcompat.so compat.c
//   armv7a-linux-androideabi23-clang with the same options and -o ../android/sdk23/lib/libcompat.so
#define _GNU_SOURCE
#define in6addr_any header_any  // the header of this API level has its own, static
#define in6addr_loopback header_loopback
#include <arpa/inet.h>
#include <complex.h>
#include <ctype.h>
#include <dirent.h>
#include <dlfcn.h>
#include <errno.h>
#include <fcntl.h>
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
#include <sys/ioctl.h>
#include <sys/prctl.h>
#include <sys/select.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <sys/system_properties.h>
#include <sys/time.h>
#include <sys/uio.h>
#include <sys/utsname.h>
#include <time.h>
#include <unistd.h>
#include <wchar.h>
#include <wctype.h>

#undef in6addr_any
#undef in6addr_loopback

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
E int mallopt(int p, int v) { return (p <= -100 && p >= -103) || p == -200 || p == -201 || p == -203 || p == -204; }  // those that Android 14's knows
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
E int mblen(const char* s, size_t n) { mbstate_t st; memset(&st, 0, sizeof st); return s ? (int)mbrlen(s, n, &st) : 0; }
E const char* strerrorname_np(int e) {
#define N(x) [x] = #x
    static const char* const n[] = {
        "0", N(EPERM), N(ENOENT), N(ESRCH), N(EINTR), N(EIO), N(ENXIO), N(E2BIG), N(ENOEXEC), N(EBADF), N(ECHILD), N(EAGAIN), N(ENOMEM), N(EACCES), N(EFAULT), N(ENOTBLK), N(EBUSY),
        N(EEXIST), N(EXDEV), N(ENODEV), N(ENOTDIR), N(EISDIR), N(EINVAL), N(ENFILE), N(EMFILE), N(ENOTTY), N(ETXTBSY), N(EFBIG), N(ENOSPC), N(ESPIPE), N(EROFS), N(EMLINK), N(EPIPE), N(EDOM),
        N(ERANGE), N(EDEADLK), N(ENAMETOOLONG), N(ENOLCK), N(ENOSYS), N(ENOTEMPTY), N(ELOOP), N(ENOMSG), N(EIDRM), N(ECHRNG), N(EL2NSYNC), N(EL3HLT), N(EL3RST), N(ELNRNG), N(EUNATCH), N(ENOCSI),
        N(EL2HLT), N(EBADE), N(EBADR), N(EXFULL), N(ENOANO), N(EBADRQC), N(EBADSLT), N(EBFONT), N(ENOSTR), N(ENODATA), N(ETIME), N(ENOSR), N(ENONET), N(ENOPKG), N(EREMOTE), N(ENOLINK), N(EADV),
        N(ESRMNT), N(ECOMM), N(EPROTO), N(EMULTIHOP), N(EDOTDOT), N(EBADMSG), N(EOVERFLOW), N(ENOTUNIQ), N(EBADFD), N(EREMCHG), N(ELIBACC), N(ELIBBAD), N(ELIBSCN), N(ELIBMAX), N(ELIBEXEC), N(EILSEQ),
        N(ERESTART), N(ESTRPIPE), N(EUSERS), N(ENOTSOCK), N(EDESTADDRREQ), N(EMSGSIZE), N(EPROTOTYPE), N(ENOPROTOOPT), N(EPROTONOSUPPORT), N(ESOCKTNOSUPPORT), N(EOPNOTSUPP), N(EPFNOSUPPORT),
        N(EAFNOSUPPORT), N(EADDRINUSE), N(EADDRNOTAVAIL), N(ENETDOWN), N(ENETUNREACH), N(ENETRESET), N(ECONNABORTED), N(ECONNRESET), N(ENOBUFS), N(EISCONN), N(ENOTCONN), N(ESHUTDOWN), N(ETOOMANYREFS),
        N(ETIMEDOUT), N(ECONNREFUSED), N(EHOSTDOWN), N(EHOSTUNREACH), N(EALREADY), N(EINPROGRESS), N(ESTALE), N(EUCLEAN), N(ENOTNAM), N(ENAVAIL), N(EISNAM), N(EREMOTEIO), N(EDQUOT), N(ENOMEDIUM),
        N(EMEDIUMTYPE), N(ECANCELED), N(ENOKEY), N(EKEYEXPIRED), N(EKEYREVOKED), N(EKEYREJECTED), N(EOWNERDEAD), N(ENOTRECOVERABLE), N(ERFKILL), N(EHWPOISON)};
#undef N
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
E trans wctrans(const char* n) { return !strcmp(n, "tolower") ? (trans)1 : !strcmp(n, "toupper") ? (trans)2 : (trans)0; }
E trans wctrans_l(const char* n, locale_t l) { return wctrans(n); }
E wint_t towctrans(wint_t c, trans t) { return t == (trans)1 ? towlower(c) : t == (trans)2 ? towupper(c) : (errno = EINVAL, 0); }
E wint_t towctrans_l(wint_t c, trans t, locale_t l) { return towctrans(c, t); }
E char* nl_langinfo(int i) {  // in the order of <langinfo.h>, from CODESET
    static const char* const n[] = {"UTF-8", "%F %T %z", "%F", "%T", "%I:%M:%S %p", "AM", "PM", "Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday",
        "Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December",
        "Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec", [50] = ".", [52] = "^[yY]", [53] = "^[nN]"};
    return (char*)(i >= 1 && i <= (int)(sizeof n / sizeof *n) && n[i - 1] ? n[i - 1] : "");
}
E char* nl_langinfo_l(int i, locale_t l) { return nl_langinfo(i); }
E int getsubopt(char** opt, char* const* keys, char** val) {
    static const char gap[] = ", \t";
    *val = 0;
    char* s = *opt += strspn(*opt, gap);
    if (!*s) return -1;
    char* e = s + strcspn(s, ", \t=");
    if (*e == '=') { *e++ = 0; if (e > s + 1) *val = e; e += strcspn(e, gap); }
    if (*e) *e++ = 0, e += strspn(e, gap);
    *opt = e;
    for (int i = 0; keys[i]; i++) if (!strcmp(keys[i], s)) return i;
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

// The beginning of this version's FILE.
struct stream {
    unsigned char* at;
    int left, room;
#ifdef __LP64__
    int flags;
#else
    short flags;
#endif
};
enum { READING = 4, WRITING = 8, FAILED = 64 };
E int x_freading(FILE* f) ALIAS(__freading);
E int x_freading(FILE* f) { return (((struct stream*)f)->flags & READING) != 0; }
E int x_fwriting(FILE* f) ALIAS(__fwriting);
E int x_fwriting(FILE* f) { return (((struct stream*)f)->flags & WRITING) != 0; }
E void x_fseterr(FILE* f) ALIAS(__fseterr);
E void x_fseterr(FILE* f) { ((struct stream*)f)->flags |= FAILED; }
E size_t x_freadahead(FILE* f) ALIAS(__freadahead);
E size_t x_freadahead(FILE* f) { int n = ((struct stream*)f)->left; return n > 0 ? n : 0; }

// ---- files ----
// The kernel takes a position in two halves, in both kinds of code.
#define HALVES(at) (unsigned long)(at), (unsigned long)((unsigned long long)(at) >> 32 >> (sizeof(long) * 8 - 32))
E ssize_t preadv64(int f, const struct iovec* v, int n, off64_t o) { return syscall(__NR_preadv, f, v, (long)n, HALVES(o)); }
E ssize_t pwritev64(int f, const struct iovec* v, int n, off64_t o) { return syscall(__NR_pwritev, f, v, (long)n, HALVES(o)); }
E ssize_t preadv(int f, const struct iovec* v, int n, off_t o) { return preadv64(f, v, n, o); }
E ssize_t pwritev(int f, const struct iovec* v, int n, off_t o) { return pwritev64(f, v, n, o); }
E ssize_t __write_chk(int f, const void* p, size_t n, size_t cap) { if (n > cap) fortify("write"); return write(f, p, n); }
E ssize_t __pwrite_chk(int f, const void* p, size_t n, off_t o, size_t cap) { if (n > cap) fortify("pwrite"); return pwrite(f, p, n, o); }
E ssize_t __pwrite64_chk(int f, const void* p, size_t n, off64_t o, size_t cap) { if (n > cap) fortify("pwrite"); return pwrite64(f, p, n, o); }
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
E int lockf(int f, int cmd, off_t n) {  // nobody else has a lock
    if (fcntl(f, F_GETFD) < 0) return -1;
    if (cmd < F_ULOCK || cmd > F_TEST) { errno = EINVAL; return -1; }
    return 0;
}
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
E int scandirat64(int d, const char* p, struct dirent*** l, int (*flt)(const struct dirent*), int (*cmp)(const struct dirent**, const struct dirent**)) { return scandirat(d, p, l, flt, cmp); }
E int tcgetwinsize(int f, struct winsize* w) { return ioctl(f, TIOCGWINSZ, w); }
E int tcsetwinsize(int f, const struct winsize* w) { return ioctl(f, TIOCSWINSZ, w); }
E char* ctermid(char* s) { return s ? strcpy(s, "/dev/tty") : "/dev/tty"; }
typedef struct { size_t pathc, matchc, offs; int flags; char** pathv; int (*err)(const char*, int); void* pad[5]; } gl;
enum { APPEND = 1, DOOFFS = 2, ERR = 4, MARK = 8, NOCHECK = 16, NOSORT = 32, BRACE = 128, MAGCHAR = 256, NOMAGIC = 512, NOESCAPE = 0x2000 };
static int bystr(const void* a, const void* b) { return strcmp(*(char* const*)a, *(char* const*)b); }
static void gadd(gl* g, const char* s, const char* end) {
    g->pathv = realloc(g->pathv, (g->offs + g->pathc + 2) * sizeof(char*));
    char* p = malloc(strlen(s) + strlen(end) + 1);
    g->pathv[g->offs + g->pathc++] = strcat(strcpy(p, s), end), g->pathv[g->offs + g->pathc] = 0;
}
// gfound adds the path if it is there.
static void gfound(gl* g, const char* p) {
    struct stat s;
    if (lstat(p, &s)) return;
    size_t n = strlen(p);
    int dir = g->flags & MARK && n && p[n - 1] != '/' && !stat(p, &s) && S_ISDIR(s.st_mode);
    gadd(g, p, dir ? "/" : "");
}
// gmatch is without what fnmatch has besides: classes of characters.
static int gmatch(const char* p, const char* s, int escapes) {
    for (; *p; p++) {
        if (*p == '*') {
            while (p[1] == '*') p++;
            for (;; s++) { if (gmatch(p + 1, s, escapes)) return 1; if (!*s) return 0; }
        }
        if (!*s) return 0;
        const char* end = *p == '[' ? strchr(p + 2 + (p[1] == '!'), ']') : 0;
        if (end) {
            int not = p[1] == '!', in = 0;
            for (p += 1 + not; p < end; p++) {
                if (p[1] == '-' && p + 2 < end) { in |= *s >= *p && *s <= p[2]; p += 2; }
                else in |= *s == *p;
            }
            if (in == not) return 0;
        } else {
            if (*p == '\\' && escapes && p[1]) p++;
            else if (*p == '?') { s++; continue; }
            if (*p != *s) return 0;
        }
        s++;
    }
    return !*s;
}
// magical reports whether one of the n bytes at p is a wildcard.
static int magical(const char* p, size_t n, int escapes) {
    for (size_t i = 0; i < n; i++) {
        if (p[i] == '\\' && escapes) i++;
        else if (p[i] == '*' || p[i] == '?' || (p[i] == '[' && memchr(p + i + 1, ']', n - i - 1))) return 1;
    }
    return 0;
}
// gwalk matches the rest p of a pattern below the n bytes of base. It returns 0, or -2 to give up.
static int gwalk(gl* g, char* base, size_t n, const char* p) {
    while (*p == '/') base[n++] = *p++;
    base[n] = 0;
    if (!*p) { if (n) gfound(g, base); return 0; }
    size_t k = strcspn(p, "/");
    char part[256], plain[256];
    if (k > 255 || n + 256 >= PATH_MAX) return 0;
    memcpy(part, p, k), part[k] = 0;
    int escapes = !(g->flags & NOESCAPE);
    size_t m = 0;
    for (size_t i = 0; i < k; i++) {
        if (part[i] == '\\' && escapes && i + 1 < k) i++;
        plain[m++] = part[i];
    }
    plain[m] = 0;
    if (!magical(part, k, escapes)) {
        memcpy(base + n, plain, m + 1);
        if (!p[k]) { gfound(g, base); return 0; }
        struct stat s;
        return lstat(base, &s) ? 0 : gwalk(g, base, n + m, p + k);
    }
    DIR* d = opendir(n ? base : ".");
    if (!d && (errno == ENOENT || errno == ENOTDIR)) return 0;
    if (!d) return (g->err && g->err(n ? base : ".", errno)) || g->flags & ERR ? -2 : 0;
    int r = 0;
    for (struct dirent* e; !r && (e = readdir(d));)
        if ((e->d_name[0] != '.' || part[0] == '.') && gmatch(part, e->d_name, escapes)) {
            memcpy(base + n, e->d_name, (m = strlen(e->d_name)) + 1);
            if (p[k]) r = gwalk(g, base, n + m, p + k); else gfound(g, base);
        }
    closedir(d);
    return r;
}
static int gone(gl* g, const char* p) {  // one pattern, without braces
    char base[PATH_MAX + 256];
    size_t old = g->pathc;
    if (magical(p, strlen(p), !(g->flags & NOESCAPE))) g->flags |= MAGCHAR;
    int r = gwalk(g, base, 0, p);
    if (r) return r;
    if (g->pathc > old) { if (!(g->flags & NOSORT)) qsort(g->pathv + g->offs + old, g->pathc - old, sizeof(char*), bystr); }
    else return -3;
    return 0;
}
static int gbraces(gl* g, const char* p) {
    const char* open = p;
    for (; *open && *open != '{'; open++) if (*open == '\\' && open[1] && !(g->flags & NOESCAPE)) open++;
    const char *end = 0, *q = open;
    for (int depth = 0, set = 0; *q; q++) {
        if (*q == '[') set = 1;
        else if (*q == ']') set = 0;
        else if (set) continue;
        else if (*q == '{') depth++;
        else if (*q == '}' && --depth == 0) { end = q; break; }
    }
    if (!*open || !end || !strcmp(p, "{}")) return gone(g, p);
    int found = 0, r = 0, depth = 0;
    for (const char *from = open + 1, *c = from; c <= end; c++) {
        if (*c == '{') depth++;
        if (*c == '}' && c != end) depth--;
        if (c != end && (*c != ',' || depth)) continue;
        char one[PATH_MAX];
        if (snprintf(one, sizeof one, "%.*s%.*s%s", (int)(open - p), p, (int)(c - from), from, end + 1) < (int)sizeof one) {
            r = gbraces(g, one);
            if (r == -2) return r;
            found |= r == 0;
        }
        from = c + 1;
    }
    return found ? 0 : -3;
}
E int glob(const char* p, int fl, int (*err)(const char*, int), gl* g) {
    if (!(fl & APPEND)) g->pathc = 0, g->pathv = 0;
    if (!(fl & DOOFFS)) g->offs = 0;
    g->flags = fl & ~MAGCHAR, g->err = err;
    size_t old = g->pathc;
    int r = fl & BRACE ? gbraces(g, p) : gone(g, p);
    g->matchc = g->pathc - old;
    if (r == -3 && (fl & NOCHECK || (fl & NOMAGIC && !(g->flags & MAGCHAR)))) gadd(g, p, ""), r = 0;
    if (g->pathv) for (size_t i = 0; i < g->offs; i++) g->pathv[i] = 0;
    return r;
}
E void globfree(gl* g) { for (size_t i = 0; i < g->pathc; i++) free(g->pathv[g->offs + i]); free(g->pathv); g->pathv = 0, g->pathc = 0; }

// ---- process and system ----
static int copy_group(struct group* found, struct group* g, char* b, size_t n, struct group** out) {
    *out = 0;
    if (!found) return errno ? errno : ENOENT;
    size_t k = strlen(found->gr_name) + 1, at = -(uintptr_t)b & (sizeof(char*) - 1);
    if (n < at + 2 * sizeof(char*) + k) return ERANGE;
    char** members = (char**)(b + at);
    *g = *found;
    g->gr_name = memcpy(members + 2, found->gr_name, k);
    g->gr_mem = members, members[0] = g->gr_name, members[1] = 0;
    *out = g;
    return 0;
}
E int getgrgid_r(gid_t id, struct group* g, char* b, size_t n, struct group** out) { errno = 0; return copy_group(getgrgid(id), g, b, n, out); }
E int getgrnam_r(const char* name, struct group* g, char* b, size_t n, struct group** out) { errno = 0; return copy_group(getgrnam(name), g, b, n, out); }
E char** backtrace_symbols(void* const* at, size_t n) {
    char** out = 0;
    for (int pass = 0; pass < 2; pass++) {
        size_t used = n * sizeof(char*);
        for (size_t i = 0; i < n; i++) {
            Dl_info d;
            char line[1024];
            if (dladdr(at[i], &d) && d.dli_sname) snprintf(line, sizeof line, "%s(%s+%p) [%p]", d.dli_fname, d.dli_sname, (void*)((char*)at[i] - (char*)d.dli_saddr), at[i]);
            else if (dladdr(at[i], &d)) snprintf(line, sizeof line, "%s(+%p) [%p]", d.dli_fname, (void*)((char*)at[i] - (char*)d.dli_fbase), at[i]);
            else snprintf(line, sizeof line, "[%p]", at[i]);
            if (pass) out[i] = strcpy((char*)out + used, line);
            used += strlen(line) + 1;
        }
        if (!pass && !(out = malloc(used))) return 0;
    }
    return out;
}
E void backtrace_symbols_fd(void* const* at, size_t n, int f) {
    char** v = backtrace_symbols(at, n);
    for (size_t i = 0; v && i < n; i++) dprintf(f, "%s\n", v[i]);
    free(v);
}
// Nothing collects them here.
E void* android_crash_detail_register(const void* n, size_t ns, const void* d, size_t ds) { return malloc(1); }
E void android_crash_detail_unregister(void* d) { free(d); }
E void android_crash_detail_replace_name(void* d, const void* n, size_t ns) {}
E void android_crash_detail_replace_data(void* d, const void* v, size_t n) {}

// Starting a program, as Android 14's libc does it.
struct spawn { short flags; pid_t group; struct sched_param param; int policy; uint64_t mask, def; };
E int posix_spawnattr_init(struct spawn** a) { return (*a = calloc(1, sizeof **a)) ? 0 : ENOMEM; }
E int posix_spawnattr_destroy(struct spawn** a) { free(*a); *a = 0; return 0; }
#define ATTRIBUTE(name, type, field) \
    E int posix_spawnattr_set##name(struct spawn** a, type v) { (*a)->field = v; return 0; } \
    E int posix_spawnattr_get##name(struct spawn* const* a, type* v) { *v = (*a)->field; return 0; }
E int posix_spawnattr_setflags(struct spawn** a, short v) { if (v & ~0x1ff) return EINVAL; (*a)->flags = v; return 0; }
E int posix_spawnattr_getflags(struct spawn* const* a, short* v) { *v = (*a)->flags; return 0; }
ATTRIBUTE(pgroup, pid_t, group)
ATTRIBUTE(schedpolicy, int, policy)
E int posix_spawnattr_setschedparam(struct spawn** a, const struct sched_param* v) { (*a)->param = *v; return 0; }
E int posix_spawnattr_getschedparam(struct spawn* const* a, struct sched_param* v) { *v = (*a)->param; return 0; }
#define SIGNALS(name, field) \
    E int posix_spawnattr_set##name##64(struct spawn** a, const uint64_t* v) { (*a)->field = *v; return 0; } \
    E int posix_spawnattr_get##name##64(struct spawn* const* a, uint64_t* v) { *v = (*a)->field; return 0; } \
    E int posix_spawnattr_set##name(struct spawn** a, const sigset_t* v) { (*a)->field = 0; memcpy(&(*a)->field, v, sizeof *v); return 0; } \
    E int posix_spawnattr_get##name(struct spawn* const* a, sigset_t* v) { memcpy(v, &(*a)->field, sizeof *v); return 0; }
SIGNALS(sigmask, mask)
SIGNALS(sigdefault, def)
struct action { struct action* next; int kind, fd, to, flags; mode_t mode; char* path; };
struct actions { struct action *first, **last; };
E int posix_spawn_file_actions_init(struct actions** a) {
    if (!(*a = calloc(1, sizeof **a))) return ENOMEM;
    (*a)->last = &(*a)->first;
    return 0;
}
E int posix_spawn_file_actions_destroy(struct actions** a) {
    for (struct action *i = (*a)->first, *n; i; i = n) n = i->next, free(i->path), free(i);
    free(*a), *a = 0;
    return 0;
}
static int act(struct actions** a, struct action what) {
    struct action* i = malloc(sizeof *i);
    if (!i) return ENOMEM;
    *i = what;
    if (what.path && !(i->path = strdup(what.path))) return free(i), ENOMEM;
    *(*a)->last = i, (*a)->last = &i->next;
    return 0;
}
enum { OPEN, CLOSE, DUP2, CHDIR, FCHDIR };
E int posix_spawn_file_actions_addopen(struct actions** a, int f, const char* p, int fl, mode_t m) { return f < 0 ? EBADF : act(a, (struct action){0, OPEN, f, 0, fl, m, (char*)p}); }
E int posix_spawn_file_actions_addclose(struct actions** a, int f) { return f < 0 ? EBADF : act(a, (struct action){0, CLOSE, f}); }
E int posix_spawn_file_actions_adddup2(struct actions** a, int f, int to) { return f < 0 || to < 0 ? EBADF : act(a, (struct action){0, DUP2, f, to}); }
E int posix_spawn_file_actions_addchdir_np(struct actions** a, const char* p) { return act(a, (struct action){0, CHDIR, .path = (char*)p}); }
E int posix_spawn_file_actions_addfchdir_np(struct actions** a, int f) { return f < 0 ? EBADF : act(a, (struct action){0, FCHDIR, f}); }

static void spawned(struct actions* const* fa, struct spawn* const* a, uint64_t was) {
    enum { RESETIDS = 1, SETPGROUP = 2, SETSIGDEF = 4, SETSIGMASK = 8, SETSCHEDPARAM = 16, SETSCHEDULER = 32, SETSID = 128, CLOEXEC = 256 };
    short flags = a ? (*a)->flags : 0;
    for (int s = 1; s < 65; s++) {
        struct { uintptr_t handler, flags, restorer; uint64_t mask; } now = {0}, none = {0};
        if (!(flags & SETSIGDEF && (*a)->def >> (s - 1) & 1) && (syscall(__NR_rt_sigaction, s, 0, &now, 8) || now.handler < 2)) continue;
        if (syscall(__NR_rt_sigaction, s, &none, 0, 8)) _exit(127);  // SIGKILL, for one
    }
    if (flags & SETPGROUP && setpgid(0, (*a)->group)) _exit(127);
    if (flags & SETSID && setsid() < 0) _exit(127);
    if (flags & SETSCHEDULER ? sched_setscheduler(0, (*a)->policy, &(*a)->param) == -1 : flags & SETSCHEDPARAM && sched_setparam(0, &(*a)->param) == -1) _exit(127);
    if (flags & RESETIDS && (seteuid(getuid()) == -1 || setegid(getgid()) == -1)) _exit(127);
    if (flags & SETSIGMASK) syscall(__NR_rt_sigprocmask, SIG_SETMASK, &(*a)->mask, 0, 8);
    if (flags & CLOEXEC) syscall(__NR_close_range, 3, ~0u, 4);
    for (struct action* i = fa ? (*fa)->first : 0; i; i = i->next) {
        int f;
        switch (i->kind) {
        case OPEN:
            if ((f = open(i->path, i->flags, i->mode)) == -1) _exit(127);
            if (f != i->fd && (dup2(f, i->fd) == -1 || close(f))) _exit(127);
            break;
        case CLOSE: close(i->fd); break;
        case DUP2:
            if (i->fd == i->to ? (f = fcntl(i->fd, F_GETFD)) == -1 || fcntl(i->fd, F_SETFD, f & ~FD_CLOEXEC) == -1 : dup2(i->fd, i->to) == -1) _exit(127);
            break;
        case CHDIR: if (chdir(i->path)) _exit(127); break;
        case FCHDIR: if (fchdir(i->fd)) _exit(127); break;
        }
    }
    if (!(flags & SETSIGMASK)) syscall(__NR_rt_sigprocmask, SIG_SETMASK, &was, 0, 8);
}
static int spawn_with(int (*run)(const char*, char* const*, char* const*), pid_t* pid, const char* p, struct actions* const* fa, struct spawn* const* a, char* const* argv, char* const* env) {
    enum { USEVFORK = 64 };
    uint64_t all = ~0ull, was = 0;
    int kept = errno, e = 0;
    syscall(__NR_rt_sigprocmask, SIG_BLOCK, &all, &was, 8);
    pid_t child = a && (*a)->flags & USEVFORK || !fa && !(a && (*a)->flags) ? vfork() : fork();
    if (!child) {
        spawned(fa, a, was);
        run(p, argv, env ? env : environ);
        _exit(127);
    }
    if (child < 0) e = errno;
    else if (pid) *pid = child;
    syscall(__NR_rt_sigprocmask, SIG_SETMASK, &was, 0, 8);
    errno = kept;
    return e;
}
E int posix_spawn(pid_t* pid, const char* p, struct actions* const* fa, struct spawn* const* a, char* const* argv, char* const* env) { return spawn_with(execve, pid, p, fa, a, argv, env); }
E int posix_spawnp(pid_t* pid, const char* p, struct actions* const* fa, struct spawn* const* a, char* const* argv, char* const* env) { return spawn_with(execvpe, pid, p, fa, a, argv, env); }

// System V's messages, semaphores and shared memory: Android's kernels do not have them.
#define NOTHERE(type, name, params) E type name params { errno = ENOSYS; return (type)-1; }
NOTHERE(int, msgctl, (int i, int c, void* b))
NOTHERE(int, msgget, (key_t k, int f))
NOTHERE(ssize_t, msgrcv, (int i, void* p, size_t n, long t, int f))
NOTHERE(int, msgsnd, (int i, const void* p, size_t n, int f))
NOTHERE(int, semctl, (int i, int n, int c, ...))
NOTHERE(int, semget, (key_t k, int n, int f))
NOTHERE(int, semop, (int i, void* s, size_t n))
NOTHERE(int, semtimedop, (int i, void* s, size_t n, const struct timespec* t))
NOTHERE(void*, shmat, (int i, const void* p, int f))
NOTHERE(int, shmctl, (int i, int c, void* b))
NOTHERE(int, shmdt, (const void* p))
NOTHERE(int, shmget, (key_t k, size_t n, int f))

// Catalogs of messages, and the databases of networks and protocols: there are none.
E void* catopen(const char* n, int f) { errno = ENOENT; return (void*)-1; }
E char* catgets(void* c, int s, int m, const char* d) { errno = EBADF; return (char*)d; }
E int catclose(void* c) { errno = EBADF; return -1; }
#define EMPTY(name) E void* get##name(void) { return 0; } E void set##name(int stay) {} E void end##name(void) {}
EMPTY(hostent)
EMPTY(netent)
EMPTY(protoent)
E ssize_t getrandom(void* p, size_t n, unsigned f) { return syscall(NR(278, 384), p, n, f); }
E int getentropy(void* p, size_t n) { if (n > 256) { errno = EIO; return -1; } return getrandom(p, n, 0) == (ssize_t)n ? 0 : -1; }
E int getloadavg(double* v, int n) { for (int i = 0; i < n && i < 3; i++) v[i] = 0; return n < 3 ? n : 3; }
E int getdomainname(char* p, size_t n) {
    struct utsname u;
    if (uname(&u)) return -1;
    if (strlen(u.domainname) + 1 > n) { errno = EINVAL; return -1; }
    strcpy(p, u.domainname);
    return 0;
}
E int getlogin_r(char* p, size_t n) { struct passwd* w = getpwuid(getuid()); if (!w) return ENOENT; if (strlen(w->pw_name) >= n) return ERANGE; strcpy(p, w->pw_name); return 0; }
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

// ---- signals. In 32 bits this version's sigset_t has only the first 32 of them. ----
typedef uint64_t set64;
E int sigemptyset64(set64* s) { if (!s) { errno = EINVAL; return -1; } *s = 0; return 0; }
E int sigfillset64(set64* s) { if (!s) { errno = EINVAL; return -1; } *s = ~0ULL; return 0; }
static int bit64(const set64* s, int n) { if (s && n >= 1 && n <= 64) return 1; errno = EINVAL; return 0; }
E int sigaddset64(set64* s, int n) { if (!bit64(s, n)) return -1; *s |= 1ULL << (n - 1); return 0; }
E int sigdelset64(set64* s, int n) { if (!bit64(s, n)) return -1; *s &= ~(1ULL << (n - 1)); return 0; }
E int sigismember64(const set64* s, int n) { return bit64(s, n) ? *s >> (n - 1) & 1 : -1; }
E int x_sigaction64(int s, const void* a, void* o) ALIAS(sigaction64);
E int x_sigaction64(int s, const void* a, void* o) {
#ifdef __arm__
    return syscall(__NR_rt_sigaction, s, a, o, 8L);  // the structure is the kernel's
#else
    return sigaction(s, a, o);
#endif
}
E int sigpending64(set64* s) { return syscall(__NR_rt_sigpending, s, 8L); }
E int sigprocmask64(int h, const set64* s, set64* o) { return syscall(__NR_rt_sigprocmask, (long)h, s, o, 8L); }
E int pthread_sigmask64(int h, const set64* s, set64* o) { int was = errno, e = sigprocmask64(h, s, o) ? errno : 0; errno = was; return e; }
E int sigsuspend64(const set64* s) { return syscall(__NR_rt_sigsuspend, s, 8L); }
E int sigtimedwait64(const set64* s, siginfo_t* i, const struct timespec* t) { return syscall(__NR_rt_sigtimedwait, s, i, t, 8L); }
E int sigwaitinfo64(const set64* s, siginfo_t* i) { return sigtimedwait64(s, i, 0); }
E int sigwait64(const set64* s, int* n) {
    int r;
    while ((r = sigwaitinfo64(s, 0)) < 0 && errno == EINTR) {}
    if (r < 0) return errno;
    *n = r;
    return 0;
}
static int change(int how, int n) { set64 s = 0; return sigaddset64(&s, n) ? -1 : sigprocmask64(how, &s, 0); }
E int sighold(int n) { return change(SIG_BLOCK, n); }
E int sigrelse(int n) { return change(SIG_UNBLOCK, n); }
E int sigignore(int n) { return signal(n, SIG_IGN) == SIG_ERR ? -1 : 0; }
E int sigpause(int n) { set64 s; return sigprocmask64(0, 0, &s) || sigdelset64(&s, n) ? -1 : sigsuspend64(&s); }
E int epoll_pwait64(int e, struct epoll_event* v, int n, int t, const set64* s) { return syscall(__NR_epoll_pwait, e, v, n, t, s, 8L); }
E int ppoll64(struct pollfd* f, nfds_t n, const struct timespec* t, const set64* s) { struct timespec c; if (t) c = *t; return syscall(__NR_ppoll, f, n, t ? &c : 0, s, 8L); }
E int pselect64(int n, fd_set* r, fd_set* w, fd_set* e, const struct timespec* t, const set64* s) {
    struct timespec c;
    if (t) c = *t;
    struct { const set64* s; size_t n; } six = {s, 8};
    return syscall(__NR_pselect6, n, r, w, e, t ? &c : 0, &six);
}

E int pthread_sigqueue(pthread_t t, int n, const union sigval v) {
    siginfo_t i;
    memset(&i, 0, sizeof i);
    i.si_signo = n, i.si_code = SI_QUEUE, i.si_pid = getpid(), i.si_uid = getuid(), i.si_value = v;
    return syscall(__NR_rt_tgsigqueueinfo, getpid(), pthread_gettid_np(t), n, &i) ? errno : 0;
}
E int signalfd64(int f, const set64* s, int fl) { return syscall(__NR_signalfd4, f, s, 8L, fl); }
E void (*sigset(int n, void (*h)(int)))(int) {
    void (*const hold)(int) = (void (*)(int))2;  // SIG_HOLD
    set64 s = 0, was;
    struct sigaction old;
    if (sigaddset64(&s, n) || sigaction(n, 0, &old)) return SIG_ERR;
    if (h != hold && signal(n, h) == SIG_ERR) return SIG_ERR;
    if (sigprocmask64(h == hold ? SIG_BLOCK : SIG_UNBLOCK, &s, &was)) return SIG_ERR;
    return sigismember64(&was, n) ? hold : old.sa_handler;
}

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
    if (t->tv_nsec < 0 || t->tv_nsec >= 1000000000) return EINVAL;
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
// What is free is taken before the time is looked at, but not before the clock is.
static int noclock(clockid_t c) { return c != CLOCK_REALTIME && c != CLOCK_MONOTONIC; }
E int pthread_rwlock_clockrdlock(pthread_rwlock_t* l, clockid_t c, const struct timespec* t) { struct timespec r; if (noclock(c)) return EINVAL; if (!pthread_rwlock_tryrdlock(l)) return 0; int e = until(c, t, &r); return e ? e : pthread_rwlock_timedrdlock(l, &r); }
E int pthread_rwlock_clockwrlock(pthread_rwlock_t* l, clockid_t c, const struct timespec* t) { struct timespec r; if (noclock(c)) return EINVAL; if (!pthread_rwlock_trywrlock(l)) return 0; int e = until(c, t, &r); return e ? e : pthread_rwlock_timedwrlock(l, &r); }
E int pthread_rwlock_timedrdlock_monotonic_np(pthread_rwlock_t* l, const struct timespec* t) { return pthread_rwlock_clockrdlock(l, CLOCK_MONOTONIC, t); }
E int pthread_rwlock_timedwrlock_monotonic_np(pthread_rwlock_t* l, const struct timespec* t) { return pthread_rwlock_clockwrlock(l, CLOCK_MONOTONIC, t); }
E int sem_clockwait(sem_t* s, clockid_t c, const struct timespec* t) { struct timespec r; if (noclock(c)) return EINVAL; if (!sem_trywait(s)) return 0; int e = until(c, t, &r); if (e) { errno = e; return -1; } return sem_timedwait(s, &r); }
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
E int pthread_setschedprio(pthread_t t, int p) { return p ? EINVAL : 0; }
// Kept where this version's libc does not look: nothing comes of them.
E int pthread_attr_setinheritsched(pthread_attr_t* a, int v) { if (v != 0 && v != 1) return EINVAL; *(uint32_t*)a = (*(uint32_t*)a & ~8u) | (v ? 0 : 8); return 0; }
E int pthread_attr_getinheritsched(const pthread_attr_t* a, int* v) { *v = !(*(const uint32_t*)a & 8); return 0; }
E int pthread_mutexattr_setprotocol(pthread_mutexattr_t* a, int v) { if (v != 0 && v != 1) return EINVAL; *a = (*a & ~0x20L) | v << 5; return 0; }
E int pthread_mutexattr_getprotocol(const pthread_mutexattr_t* a, int* v) { *v = *a >> 5 & 1; return 0; }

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
E int pthread_barrierattr_setpshared(int* a, int v) { *a = v == 1; return 0; }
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
    enum { PLAIN = 1, RECURSIVE = 2, TIMED = 4 };
    int kind = type & ~RECURSIVE;
    if (kind != PLAIN && kind != TIMED) return 2;
    pthread_mutexattr_t a;
    pthread_mutexattr_init(&a), pthread_mutexattr_settype(&a, type & RECURSIVE ? PTHREAD_MUTEX_RECURSIVE : PTHREAD_MUTEX_NORMAL);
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
E const char* android_fdsan_get_tag_type(uint64_t t) {
    static const char* const n[] = {"native object of unknown type", "FILE*", "DIR*", "unique_fd", "sqlite", "FileInputStream", "FileOutputStream", "RandomAccessFile", "ParcelFileDescriptor",
        "ART FdFile", "DatagramSocketImpl", "SocketImpl", "ZipArchive"};
    unsigned k = t >> 56;
    return k < sizeof n / sizeof *n ? n[k] : k == 255 && t >> 48 != 0xffff ? "Java object of unknown type" : n[0];
}
E void android_fdsan_exchange_owner_tag(int f, uint64_t was, uint64_t now) { if (f >= 0 && f < 1024) tags[f] = now; }
E int android_fdsan_close_with_tag(int f, uint64_t t) { if (f >= 0 && f < 1024) tags[f] = 0; return close(f); }
E int android_fdsan_get_error_level(void) { return 0; }
E int android_fdsan_set_error_level(int v) { return 0; }

// ---- network interfaces: loopback, and Wi-Fi if there is a network ----
extern const struct in6_addr x_in6addr_any ALIAS(in6addr_any);
E const struct in6_addr x_in6addr_any = {{{0}}};
extern const struct in6_addr x_in6addr_loopback ALIAS(in6addr_loopback);
E const struct in6_addr x_in6addr_loopback = {{{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1}}};
struct ifaddrs { struct ifaddrs* next; char* name; unsigned flags; struct sockaddr *addr, *mask, *broad; void* data; };
struct lo { struct ifaddrs i; union { struct sockaddr_in v4; struct sockaddr_in6 v6; } a, m; };
static struct lo* loopback(int family, struct ifaddrs* next) {
    struct lo* l = calloc(1, sizeof *l);
    l->i.next = next, l->i.name = "lo", l->i.flags = 0x49;  // UP, LOOPBACK, RUNNING
    l->i.addr = (struct sockaddr*)&l->a, l->i.mask = (struct sockaddr*)&l->m;
    l->i.addr->sa_family = l->i.mask->sa_family = family;
    if (family == AF_INET) l->a.v4.sin_addr.s_addr = htonl(0x7f000001), l->m.v4.sin_addr.s_addr = htonl(0xff000000);
    else l->a.v6.sin6_addr.s6_addr[15] = 1, memset(&l->m.v6.sin6_addr, 0xff, 16);
    return l;
}
static struct ifaddrs* others(void) {  // those that there are with a network
    int s = socket(AF_INET, SOCK_DGRAM, 0);
    struct ifreq r[8];
    struct ifconf all = {sizeof r, {(char*)r}};
    struct ifaddrs *first = 0, **last = &first;
    if (s < 0) return 0;
    if (ioctl(s, SIOCGIFCONF, &all)) all.ifc_len = 0;
    for (unsigned n = 0; n < all.ifc_len / sizeof *r; n++) {
        struct link { struct ifaddrs i; char name[IFNAMSIZ]; struct sockaddr a, mask, to; }* l = calloc(1, sizeof *l);
        struct ifreq q = r[n];
        strcpy(l->name, q.ifr_name);
        if (!ioctl(s, SIOCGIFFLAGS, &q)) l->i.flags = (unsigned short)q.ifr_flags;
        if (l->i.flags & IFF_LOOPBACK) { free(l); continue; }
        l->a = r[n].ifr_addr;
        if (!ioctl(s, SIOCGIFNETMASK, &q)) l->mask = q.ifr_netmask;
        if (!ioctl(s, SIOCGIFBRDADDR, &q)) l->to = q.ifr_broadaddr;
        l->i.flags |= IFF_LOWER_UP, l->i.name = l->name, l->i.addr = &l->a, l->i.mask = &l->mask, l->i.broad = &l->to;
        *last = &l->i, last = &l->i.next;
    }
    close(s);
    return first;
}
E int getifaddrs(struct ifaddrs** out) { *out = &loopback(AF_INET6, &loopback(AF_INET, others())->i)->i; return 0; }
E void freeifaddrs(struct ifaddrs* l) { while (l) { struct ifaddrs* next = l->next; free(l); l = next; } }
struct nameindex { unsigned index; char* name; };
E struct nameindex* if_nameindex(void) { struct nameindex* v = calloc(2, sizeof *v); v[0].index = 1, v[0].name = "lo"; return v; }
E void if_freenameindex(struct nameindex* v) { free(v); }

// ---- iconv between the Unicode encodings and ASCII, which is all that Android has ----
enum { U8, A7, U16LE, U16BE, U32LE, U32BE };
enum { STRICT, IGNORE, TRANSLIT };
// Names are alike if only case and what is neither a letter nor a digit differ, and zeros
// before a number; but nothing may come after the end.
static int same_name(const char* s, const char* end, const char* name) {
    for (; *name; s++) {
        while (s < end && (!isalnum((unsigned char)*s) || (*s == '0' && s + 1 < end && isdigit((unsigned char)s[1])))) s++;
        if (s == end || tolower((unsigned char)*s) != *name++) return 0;
    }
    return s == end;
}
static int charset(const char* s, int* mode) {
    static const char* const n[] = {"utf8", "ascii", "usascii", "utf16le", "utf16be", "utf32le", "utf32be", "wchart"};
    static const char id[] = {U8, A7, A7, U16LE, U16BE, U32LE, U32BE, U32LE};
    const char* end = strstr(s, "//");
    if (end) {
        if (!mode) return -1;
        if (!strcmp(end, "//IGNORE")) *mode = IGNORE;
        else if (!strcmp(end, "//TRANSLIT")) *mode = TRANSLIT;
        else return -1;
    } else end = s + strlen(s);
    for (unsigned i = 0; i < sizeof id; i++) if (same_name(s, end, n[i])) return id[i];
    return -1;
}
struct conv { int from, to, mode; };
E void* iconv_open(const char* to, const char* from) {
    int mode = STRICT, f = charset(from, 0), t = charset(to, &mode);
    if (t < 0 || f < 0) { errno = EINVAL; return (void*)-1; }
    struct conv* c = malloc(sizeof *c);
    c->from = f, c->to = t, c->mode = mode;
    return c;
}
E int iconv_close(void* c) { if (c == (void*)-1) { errno = EBADF; return -1; } free(c); return 0; }
static uint32_t in16(const unsigned char* p, int be) { return be ? p[0] << 8 | p[1] : p[1] << 8 | p[0]; }
// get reads a character: how many bytes it takes; 0, not all of it is there; -1, it is none,
// which the mode may let pass; -2, not even so.
static int get(int cs, const unsigned char* p, size_t n, uint32_t* out) {
    switch (cs) {
    case A7: *out = *p; return *p < 128 ? 1 : -1;
    case U16LE: case U16BE:
        if (n < 2) return 0;
        *out = in16(p, cs == U16BE);
        if (*out >> 11 != 0x1b) return 2;
        if (*out >= 0xdc00) return -2;
        if (n < 4) return 0;
        *out = 0x10000 + ((*out - 0xd800) << 10) + (in16(p + 2, cs == U16BE) - 0xdc00);  // whatever the second one is
        return 4;
    case U32LE: case U32BE:
        if (n < 4) return 0;
        *out = cs == U32LE ? in16(p, 0) | in16(p + 2, 0) << 16 : in16(p, 1) << 16 | in16(p + 2, 1);
        return 4;
    }
    if (*p < 0x80) { *out = *p; return 1; }
    int k = *p >= 0xf0 && *p < 0xf8 ? 4 : *p >= 0xe0 && *p < 0xf0 ? 3 : *p >= 0xc0 && *p < 0xe0 ? 2 : 0;
    if (!k) return -1;
    uint32_t c = *p & (0x7f >> k);
    for (int i = 1; i < k; i++) { if ((size_t)i >= n) return 0; if (p[i] >> 6 != 2) return -1; c = c << 6 | (p[i] & 63); }
    *out = c;
    return c < (k == 3 ? 0x800u : k == 4 ? 0x10000u : 0x80u) || c > 0x10ffff || c >> 11 == 0x1b ? -1 : k;
}
static int put(int cs, uint32_t c, unsigned char* o) {  // bytes, -1 not representable
    switch (cs) {
    case A7: o[0] = c; return c < 128 ? 1 : -1;
    case U16LE: case U16BE: {
        uint32_t u[2] = {c};
        int k = 1;
        if (c > 0xffff) c -= 0x10000, u[0] = (0xd800 | c >> 10) & 0xffff, u[1] = 0xdc00 | (c & 0x3ff), k = 2;
        for (int i = 0; i < k; i++) o[2 * i + (cs == U16BE)] = u[i], o[2 * i + (cs == U16LE)] = u[i] >> 8;
        return 2 * k;
    }
    case U32LE: case U32BE: for (int i = 0; i < 4; i++) o[cs == U32LE ? i : 3 - i] = c >> 8 * i; return 4;
    }
    if (c < 0x80) { o[0] = c; return 1; }
    if (c < 0x800) { o[0] = 0xc0 | c >> 6, o[1] = 0x80 | (c & 63); return 2; }
    if (c < 0x10000) { o[0] = 0xe0 | c >> 12, o[1] = 0x80 | (c >> 6 & 63), o[2] = 0x80 | (c & 63); return 3; }
    if (c > 0x1fffff) return -1;
    o[0] = 0xf0 | c >> 18, o[1] = 0x80 | (c >> 12 & 63), o[2] = 0x80 | (c >> 6 & 63), o[3] = 0x80 | (c & 63);
    return 4;
}
E size_t iconv(void* cv, char** in, size_t* inl, char** out, size_t* outl) {
    struct conv* c = cv;
    size_t replaced = 0;
    int ignored = 0;
    if (cv == (void*)-1) { errno = EBADF; return -1; }
    if (!in) return 0;  // none of these has a state
    while (*inl) {
        uint32_t u = 0;
        unsigned char o[8];
        int n = get(c->from, (unsigned char*)*in, *inl, &u), m = -1;
        if (n == 0) { errno = EINVAL; return -1; }
        if (n > 0) m = put(c->to, u, o);
        if (m < 0) {
            if (n == -2 || c->mode == STRICT) { errno = EILSEQ; return -1; }
            if (n < 0) n = 1;
            if (c->mode == IGNORE) { *in += n, *inl -= n, ignored = 1; continue; }
            m = put(c->to, '?', o), replaced++;
        }
        if ((size_t)m > *outl) { errno = E2BIG; return -1; }
        memcpy(*out, o, m), *out += m, *outl -= m, *in += n, *inl -= n;
    }
    if (ignored) { errno = EILSEQ; return -1; }
    return replaced;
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
    errno = act ? ENOMEM : ESRCH;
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

// ---- libz, whose functions are looked for when one is called ----
#define Z(ret, name, params) ret (*z_##name) params = (ret (*) params)dlsym(dlopen("libz.so", RTLD_NOW), #name)
E unsigned long adler32_z(unsigned long a, const unsigned char* b, size_t n) {
    Z(unsigned long, adler32, (unsigned long, const unsigned char*, unsigned));
    for (; n > 1u << 30; n -= 1u << 30, b += 1u << 30) a = z_adler32(a, b, 1u << 30);
    return z_adler32(a, b, n);
}
E unsigned long crc32_z(unsigned long a, const unsigned char* b, size_t n) {
    Z(unsigned long, crc32, (unsigned long, const unsigned char*, unsigned));
    for (; n > 1u << 30; n -= 1u << 30, b += 1u << 30) a = z_crc32(a, b, 1u << 30);
    return z_crc32(a, b, n);
}
struct zstream { const unsigned char* in; unsigned nin; unsigned long tin; unsigned char* out; unsigned nout; unsigned long tout; const char* msg; void* state; void *alloc, *free, *opaque; int type; unsigned long adler, reserved; };
E int uncompress2(unsigned char* d, unsigned long* dn, const unsigned char* s, unsigned long* sn) {
    Z(int, inflateInit_, (struct zstream*, const char*, int));
    Z(int, inflate, (struct zstream*, int));
    Z(int, inflateEnd, (struct zstream*));
    enum { OK, END, NEED_DICT, BUF = -5, DATA = -3 };
    struct zstream z;
    unsigned char one[1];
    unsigned long left = *dn, len = *sn;
    memset(&z, 0, sizeof z);
    if (left) *dn = 0; else left = 1, d = one;
    z.in = s;
    int e = z_inflateInit_(&z, "1.2.8", sizeof z);
    if (e) return e;
    z.out = d;
    do {
        if (!z.nout) z.nout = left > UINT_MAX ? UINT_MAX : left, left -= z.nout;
        if (!z.nin) z.nin = len > UINT_MAX ? UINT_MAX : len, len -= z.nin;
        e = z_inflate(&z, 0);
    } while (e == OK);
    *sn -= len + z.nin;
    if (d != one) *dn = z.tout; else if (z.tout && e == BUF) left = 1;
    z_inflateEnd(&z);
    return e == END ? OK : e == NEED_DICT ? DATA : e == BUF && left + z.nout ? DATA : e;
}
E size_t gzfread(void* p, size_t s, size_t n, void* f) {
    Z(int, gzread, (void*, void*, unsigned));
    size_t t;
    if (__builtin_mul_overflow(s, n, &t) || t > INT_MAX) return 0;
    int k = t ? z_gzread(f, p, t) : 0;
    return k > 0 ? k / s : 0;
}
E size_t gzfwrite(const void* p, size_t s, size_t n, void* f) {
    Z(int, gzwrite, (void*, const void*, unsigned));
    size_t t;
    if (__builtin_mul_overflow(s, n, &t) || t > INT_MAX) return 0;
    int k = t ? z_gzwrite(f, p, t) : 0;
    return k > 0 ? k / s : 0;
}

// ---- libm: the complex functions ----
extern double log(double), atan2(double, double), hypot(double, double);
extern float logf(float), hypotf(float, float), atan2f(float, float);
E double complex clog(double complex z) { return log(hypot(creal(z), cimag(z))) + I * atan2(cimag(z), creal(z)); }
E float complex clogf(float complex z) { return logf(hypotf(crealf(z), cimagf(z))) + I * atan2f(cimagf(z), crealf(z)); }
extern double pow(double, double), exp(double), sin(double), cos(double);
extern float powf(float, float), expf(float), sinf(float), cosf(float), logf(float), hypotf(float, float), atan2f(float, float);
// In polar form, each in its own precision, as the library that got them does.
E double complex cpow(double complex a, double complex b) {
    double m = hypot(creal(a), cimag(a)), t = atan2(cimag(a), creal(a)), x = creal(b), y = cimag(b);
    if (m == 0) return 0;
    double r = pow(m, x), w = x * t;
    if (y != 0) r *= exp(-y * t), w += y * log(m);
    return __builtin_complex(r * cos(w), r * sin(w));
}
E float complex cpowf(float complex a, float complex b) {
    float m = hypotf(crealf(a), cimagf(a)), t = atan2f(cimagf(a), crealf(a)), x = crealf(b), y = cimagf(b);
    if (m == 0) return 0;
    float r = powf(m, x), w = x * t;
    if (y != 0) r *= expf(-y * t), w += y * logf(m);
    return r * cosf(w) + (r * sinf(w)) * I;
}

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
CALL(ssize_t, preadv64v2, (int fd, const struct iovec* v, int n, off64_t at, int flags), __NR_preadv2, fd, v, n, HALVES(at), flags)
CALL(ssize_t, pwritev64v2, (int fd, const struct iovec* v, int n, off64_t at, int flags), __NR_pwritev2, fd, v, n, HALVES(at), flags)
ssize_t preadv2(int fd, const struct iovec* v, int n, off_t at, int flags) { return preadv64v2(fd, v, n, at, flags); }
ssize_t pwritev2(int fd, const struct iovec* v, int n, off_t at, int flags) { return pwritev64v2(fd, v, n, at, flags); }

int epoll_pwait2(int fd, struct epoll_event* ev, int n, const struct timespec* t, const sigset_t* mask) {
    if (t && (t->tv_sec < 0 || t->tv_nsec < 0 || t->tv_nsec >= 1000000000)) {
        errno = EINVAL;
        return -1;
    }
    // Rounded up: it must not end before the time.
    long long ms = t ? t->tv_sec * 1000LL + (t->tv_nsec + 999999) / 1000000 : -1;
    return epoll_pwait(fd, ev, n, ms > INT_MAX ? INT_MAX : (int)ms, mask);
}
int epoll_pwait2_64(int, struct epoll_event*, int, const struct timespec*, const sigset64_t*) __attribute__((alias("epoll_pwait2")));

// ---- Android 15: time zones by name

// The libc's own rules read the zone: TZ is changed while it does, by one thread at a
// time, and what it answers with is copied.
struct zone { char* tz; };
static pthread_mutex_t zones = PTHREAD_MUTEX_INITIALIZER;
static char names[64][8];  // struct tm points to them for good
static const char* keep(const char* name) {
    if (!name) return 0;
    for (int i = 0; i < 64; i++) {
        if (!names[i][0]) strlcpy(names[i], name, sizeof names[i]);
        if (!strncmp(names[i], name, sizeof names[i] - 1)) return names[i];
    }
    return "";
}
static char* enter(const char* tz) {
    pthread_mutex_lock(&zones);
    const char* had = getenv("TZ");
    char* was = had ? strdup(had) : 0;
    setenv("TZ", tz, 1);
    tzset();
    return was;
}
static void leave(char* was) {
    int e = errno;
    was ? setenv("TZ", was, 1) : unsetenv("TZ");
    tzset();
    free(was);
    pthread_mutex_unlock(&zones);
    errno = e;
}
// Whether the index of the zones has a name: records of 52 bytes that begin with it.
static int in_index(const char* name) {
    static const char* const files[] = {"/apex/com.android.tzdata/etc/tz/tzdata", "/system/usr/share/zoneinfo/tzdata"};
    unsigned char h[24];
    char record[52];
    int found = 0, fd = -1;
    for (int i = 0; i < 2 && fd < 0; i++) fd = open(files[i], O_RDONLY | O_CLOEXEC);
    if (fd < 0) return 0;
    if (read(fd, h, sizeof h) == sizeof h) {
        unsigned from = h[12] << 24 | h[13] << 16 | h[14] << 8 | h[15], to = h[16] << 24 | h[17] << 16 | h[18] << 8 | h[19];
        for (; !found && from + sizeof record <= to && pread(fd, record, sizeof record, from) == sizeof record; from += sizeof record)
            found = !strncmp(record, name, 40);
    }
    close(fd);
    return found;
}
// Whether it is a rule of POSIX's: a name of three letters or more, or anything in
// brackets, and how far from UTC.
static int is_rule(const char* p) {
    const char* from = p;
    if (*p == '<') {
        if (!(p = strchr(p, '>'))) return 0;
        p++;
    } else {
        while (isalpha((unsigned char)*p)) p++;
        if (p - from < 3) return 0;
    }
    if (*p == '+' || *p == '-') p++;
    return isdigit((unsigned char)*p) != 0;
}
E struct zone* tzalloc(const char* name) {
    if (name && *name && !in_index(name + (*name == ':')) && !is_rule(name)) {
        errno = ENOENT;
        return 0;
    }
    struct zone* z = malloc(sizeof *z);
    if (z) z->tz = strdup(name && *name ? name : "UTC");
    return z;
}
E void tzfree(struct zone* z) {
    if (z) free(z->tz), free(z);
}
E struct tm* localtime_rz(const struct zone* z, const time_t* t, struct tm* r) {
    char* was = enter(z ? z->tz : "UTC");
    struct tm* got = localtime_r(t, r);
    if (got) got->tm_zone = keep(got->tm_zone);
    leave(was);
    return got;
}
E time_t mktime_z(const struct zone* z, struct tm* t) {
    char* was = enter(z ? z->tz : "UTC");
    time_t got = mktime(t);
    t->tm_zone = keep(t->tm_zone);
    leave(was);
    return got;
}

// ---- Android 16

E int lchmod(const char* path, mode_t mode) {
    // There is no mode of a link to change.
    struct stat st;
    if (lstat(path, &st)) return -1;
    if (S_ISLNK(st.st_mode)) {
        errno = ENOTSUP;
        return -1;
    }
    return chmod(path, mode);
}
// The NDK gives these to Android 17 only; Android 16's libc has them.
CALL(int, sched_getattr, (pid_t pid, struct sched_attr* a, unsigned n, unsigned flags), __NR_sched_getattr, pid, a, n, flags)
CALL(int, sched_setattr, (pid_t pid, struct sched_attr* a, unsigned flags), __NR_sched_setattr, pid, a, flags)
CALL(int, mseal, (void* p, size_t n, unsigned long flags), 462, p, n, flags)
static int of_thread(pthread_t t, size_t n, cpu_set_t* set, int change) {
    int was = errno, tid = pthread_gettid_np(t), r = 0;
    if (tid == -1) r = ESRCH;
    else if (change ? sched_setaffinity(tid, n, set) : sched_getaffinity(tid, n, set)) r = errno;
    errno = was;
    return r;
}
E int pthread_getaffinity_np(pthread_t t, size_t n, cpu_set_t* set) { return of_thread(t, n, set, 0); }
E int pthread_setaffinity_np(pthread_t t, size_t n, const cpu_set_t* set) { return of_thread(t, n, (cpu_set_t*)set, 1); }

// In the order that qsort leaves what compares equal: it is qsort that sorts.
struct sorting { int (*by)(const void*, const void*, void*); void* with; };
static pthread_key_t sorting;
static pthread_once_t sorting_once = PTHREAD_ONCE_INIT;
static void make_sorting(void) { pthread_key_create(&sorting, 0); }
static int compare(const void* a, const void* b) {
    struct sorting s = *(struct sorting*)pthread_getspecific(sorting);
    return s.by(a, b, s.with);
}
E void qsort_r(void* at, size_t n, size_t size, int (*by)(const void*, const void*, void*), void* with) {
    pthread_once(&sorting_once, make_sorting);
    struct sorting s = {by, with};
    void* outer = pthread_getspecific(sorting);
    pthread_setspecific(sorting, &s);
    qsort(at, n, size, compare);
    pthread_setspecific(sorting, outer);
}

extern const char* const sys_signame[];
E int sig2str(int sig, char* str) {
    int lo = SIGRTMIN, hi = SIGRTMAX;
    if (sig >= SIGHUP && sig <= SIGSYS) strcpy(str, sys_signame[sig]);
    else if (sig == lo || sig == hi) strcpy(str, sig == lo ? "RTMIN" : "RTMAX");
    else if (sig < lo || sig > hi) return -1;
    else if (sig - lo <= hi - sig) sprintf(str, "RTMIN+%d", sig - lo);
    else sprintf(str, "RTMAX-%d", hi - sig);
    return 0;
}
E int str2sig(const char* str, int* sig) {
    for (int i = SIGHUP; i <= SIGSYS; i++)
        if (!strcmp(str, sys_signame[i])) return *sig = i, 0;
    int lo = SIGRTMIN, hi = SIGRTMAX, base = 0;
    if (!strcmp(str, "RTMIN")) return *sig = lo, 0;
    if (!strcmp(str, "RTMAX")) return *sig = hi, 0;
    if (!strncmp(str, "RTMIN+", 6)) base = lo, str += 5;
    else if (!strncmp(str, "RTMAX-", 6)) base = hi, str += 5;
    char* end;
    errno = 0;
    long n = strtol(str, &end, 10);
    if (errno || *end) return -1;
    int r = base + (int)n;
    if (!(base == 0 && r >= SIGHUP && r <= SIGSYS) && !(r >= lo && r <= hi)) return -1;
    return *sig = r, 0;
}
