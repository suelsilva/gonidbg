// The functions that libcompat.so (assets/compat) adds to Android 6's libc, against those
// of Android 14's own: each probe writes lines of text, and both have to write the same.
//
//   aarch64-linux-android35-clang++ -std=c++20 -shared -fPIC -Os -w -fno-builtin -static-libstdc++ -s -o newer.so newer.cc -llog -lz
//   armv7a-linux-androideabi35-clang++ -mthumb with the same options and -o newer-arm32.so
#include <algorithm>
#include <string>
#include <vector>
#include <android/api-level.h>
#include <android/fdsan.h>
#include <android/log.h>
#include <complex.h>
#include <dirent.h>
#include <dlfcn.h>
#include <errno.h>
#include <fcntl.h>
#include <execinfo.h>
#include <glob.h>
#include <grp.h>
#include <nl_types.h>
#include <stdio_ext.h>
#include <sys/ipc.h>
#include <sys/msg.h>
#include <sys/sem.h>
#include <sys/shm.h>
#include <zlib.h>
#include <iconv.h>
#include <ifaddrs.h>
#include <arpa/inet.h>
#include <langinfo.h>
#include <limits.h>
#include <locale.h>
#include <malloc.h>
#include <net/if.h>
#include <netdb.h>
#include <netinet/in.h>
#include <poll.h>
#include <pthread.h>
#include <search.h>
#include <semaphore.h>
#include <signal.h>
#include <spawn.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <strings.h>
#include <sys/epoll.h>
#include <sys/mman.h>
#include <sys/random.h>
#include <sys/select.h>
#include <sys/signalfd.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <sys/system_properties.h>
#include <sys/time.h>
#include <sys/uio.h>
#include <threads.h>
#include <time.h>
#include <unistd.h>
#include <wchar.h>
#include <wctype.h>
extern "C" double _Complex cpow(double _Complex, double _Complex);
extern "C" double _Complex clog(double _Complex);
extern "C" float _Complex cpowf(float _Complex, float _Complex);
extern "C" float _Complex clogf(float _Complex);
static char text[1 << 17];
static size_t used;
static void out(const char* f, ...) { va_list v; va_start(v, f); used += vsnprintf(text + used, sizeof text - used, f, v); va_end(v); }
#define E(x) ({ errno = 0; long r_ = (long)(x); r_ == -1 ? -(long)errno : r_; })
static void hex(const char* p, size_t n) { for (size_t i = 0; i < n; i++) out("%02x", (unsigned char)p[i]); }
static std::string dir;
static std::string at(const char* n) { return dir + "/" + n; }
static void put(const char* n, const char* s) { int f = open(at(n).c_str(), O_CREAT | O_TRUNC | O_WRONLY, 0600); write(f, s, strlen(s)), close(f); }

static void conversions() {
    const char* names[] = {"UTF-8", "utf8", "utf_8", "UTF 8", "utf08", "UTF-16", "UTF-16LE", "utf16be", "UTF-32", "utf-32le", "UTF-32BE", "ASCII", "US-ASCII", "latin1", "ISO-8859-1", "wchar_t", "WCHAR-T", "",
                           "utf8//IGNORE", "ascii//TRANSLIT", "ascii//translit", "ascii//IGNORE//TRANSLIT", "ascii/", "//IGNORE", "utf80", "utf-016le", "GBK", "Shift_JIS", "utf-8 "};
    for (const char* n : names) {
        iconv_t a = iconv_open("utf-8", n); int e = errno; iconv_t b = iconv_open(n, "utf-8"); int f = errno;
        out("%s from %d to %d\n", n, a == (iconv_t)-1 ? -e : 1, b == (iconv_t)-1 ? -f : 1);
    }
    struct { const char* name; std::string s; } in[] = {
        {"text", "a\xc3\xa9\xe2\x82\xac\xf0\x9f\x98\x80z"}, {"short 2", "a\xc3"}, {"short 3", "a\xe2\x82"}, {"short 4", "\xf0\x9f\x98"}, {"empty", ""},
        {"surrogate", "a\xed\xa0\x80z"}, {"overlong", "a\xc0\x80z"}, {"too large", "\xf4\x90\x80\x80"}, {"bom", "\xef\xbb\xbf" "a"},
    };
    const char* to[] = {"utf-8", "ascii", "ascii//TRANSLIT", "utf-16le", "utf-16be", "utf-32le", "utf-32be", "wchar_t", "ascii//IGNORE"};
    auto run = [](const char* what, const char* t, const char* f, std::string s, size_t room) {
        char o[96]; char *i = s.data(), *q = o; size_t n = s.size(), left = room;
        iconv_t c = iconv_open(t, f); errno = 0;
        long r = iconv(c, &i, &n, &q, &left); int e = errno;
        out("%s %s>%s %zu: %ld %d left %zu %zu ", what, f, t, room, r, r == -1 ? e : 0, n, left), hex(o, q - o), out("\n");
        iconv_close(c);
    };
    for (auto& x : in) for (const char* t : to) {
        if (!strcmp(t, "ascii//IGNORE") && x.s.find('\xed') + 1 + x.s.find('\xc0') + 1 + x.s.find('\xf4') + 1) continue; // bionic goes back a byte, for ever
        if (!strcmp(t, "ascii//TRANSLIT") && x.s.find('\xed') + 1 + x.s.find('\xc0') + 1 + x.s.find('\xf4') + 1) continue;
        run(x.name, t, "utf-8", x.s, 96);
    }
    for (size_t room : {0, 1, 2, 3, 4, 5}) run("room", "utf-8", "utf-8", "a\xe2\x82\xac" "b", room), run("room", "utf-16le", "utf-8", "a\xf0\x9f\x98\x80", room), run("room", "utf-32be", "utf-8", "ab", room);
    std::string wide[] = {std::string("a\0\x3d\xd8\0\xde", 6), std::string("\0\xde", 2), std::string("\x3d\xd8", 2), std::string("\x3d\xd8" "a\0", 4), std::string("a", 1), std::string("a\0b", 3), std::string("\xff\xfe" "a\0", 4)};
    for (auto& s : wide) for (const char* t : {"utf-8", "utf-32le", "ascii", "ascii//IGNORE", "ascii//TRANSLIT", "utf-16be"}) run("wide", t, "utf-16le", s, 96), run("wide", t, "utf-16be", s, 96);
    std::string wider[] = {std::string("\0\xd8\0\0", 4), std::string("\0\0\x11\0", 4), std::string("\xff\xff\xff\xff", 4), std::string("a\0\0", 3), std::string("\x7f\0\0\0\x80\0\0\0", 8), std::string("\0\xf6\x01\0", 4)};
    for (auto& s : wider) for (const char* t : {"utf-8", "utf-16le", "ascii//TRANSLIT", "ascii", "utf-32be"}) run("wider", t, "utf-32le", s, 96);
    out("closed %ld none %ld\n", E(iconv_close((iconv_t)-1)), E(iconv((iconv_t)-1, 0, 0, 0, 0)));
    iconv_t c = iconv_open("ascii", "utf8"); out("reset %ld\n", E(iconv(c, 0, 0, 0, 0)));
}
static void strings() {
    for (size_t a : {0, 1, 2, 3, 8, 16, 256, 4096}) for (size_t n : {0, 1, 3, 512, 8192}) { errno = 0; void* p = aligned_alloc(a, n); out("%zu/%zu %d %d;", a, n, p ? 1 : -errno, p && a && (size_t)p % a == 0); free(p); }
    out("\nreallocarray %d %d\n", !reallocarray(0, ~0ul / 2, 3) ? errno : 0, reallocarray(0, 3, 4) != 0);
    for (int p : {0, 1, -1, -99, -100, -101, -102, -103, -104, -105, -200, -201, -202, -203, -204, -205, 12345}) out("mallopt %d %d;", p, mallopt(p, 0)); out("\n");
    for (int c : {(int)'a', (int)'c', (int)'x', 0}) out("strchrnul %ld ", (long)(strchrnul("abc", c) - strchrnul("abc", 'a'))); out("\n");
    for (int n : {0, 1, 2, 3, 4, 5, -2}) { char b[8] = "......"; swab("abcdef", b, n); out("swab %d %s;", n, b); } out("\n");
    for (long v : std::initializer_list<long>{0l, 1l, 2l, (long)0x80000000l, -8l, LONG_MIN}) out("ffsl %d ", ffsl(v)); for (long long v : {0ll, 1ll << 40, LLONG_MIN}) out("ffsll %d ", ffsll(v)); out("\n");
    for (const char* s : {"a", "", "\xc3\xa9", "\xc3", "\xff", "\xe2\x82\xac"}) for (int n : {0, 1, 2, 4}) { errno = 0; int r = mblen(s, n); mblen(0, 0); out("%d ", r); } out("mblen, %d\n", mblen(0, 0));
    for (int e = -1; e < 135; e++) { const char* n = strerrorname_np(e); out("%s ", n ? n : "-"); } out("\n");
    struct { const char* s; std::vector<const char*> keys; } subs[] = {{"size=9,x", {"mode", "size", 0}}, {"size", {"size", 0}}, {"size=", {"size", 0}}, {",size=1", {"size", 0}}, {"a=b=c", {"a", 0}}, {"", {"a", 0}}, {"sizes=1,size=2", {"size", 0}}, {"x=1", {"y", 0}}, {" a = 1 , b=2\tc", {"a", "b", "c", 0}}, {"a,,b", {"a", "b", 0}}};
    for (auto& t : subs) { char b[32], *o = b, *v; strcpy(b, t.s); for (int i = 0; i < 4 && *o; i++) { v = (char*)"unset"; int r = getsubopt(&o, (char* const*)t.keys.data(), &v); out("[%s] %d %s rest %s;", t.s, r, v ? v : "null", o); } } out("\n");
    for (const char* n : {"tolower", "toupper", "alpha", ""}) { errno = 0; wctrans_t t = wctrans(n); int e = errno; errno = 0; out("%s %d %d ", n, t != 0, e); for (wint_t c : std::initializer_list<wint_t>{'a', 'A', '1', 0xe9, 0xc9, 0x3b1}) if (t) out("%x ", towctrans(c, t)); } errno = 0; out("bad %x %d\n", towctrans('a', (wctrans_t)9), errno);
    for (int i = 0; i < 90; i++) { const char* s = nl_langinfo(i); if (s && *s) out("%d=%s;", i, s); } out("\n");
    locale_t l = newlocale(LC_ALL_MASK, "C.UTF-8", 0); char* end; wchar_t* wend; tm t{};
    out("%g %g %ld %lu ", strtod_l("1.5x", &end, l), (double)strtof_l("2.5", 0, l), strtol_l("-0x1f", 0, 0, l), strtoul_l("077", 0, 0, l)), out("%s ", end);
    out("%g %g %ld %lu ", wcstod_l(L"1.5x", &wend, l), (double)wcstof_l(L"2.5", 0, l), wcstol_l(L"-12", 0, 10, l), wcstoul_l(L"77", 0, 8, l)), out("%d ", (int)*wend);
    out("%d %d-%d\n", strptime_l("2024-02-29", "%Y-%m-%d", &t, l) != 0, t.tm_year, t.tm_yday);
    wchar_t w[32]; wcsftime_l(w, 32, L"%A %d %B", &t, l); char n[64]; const wchar_t* ws = w; mbstate_t st{}; size_t k = wcsrtombs_l(n, &ws, 64, &st, l); out("%zu %s ", k, n);
    const char* ns = "a\xe2\x82\xac"; k = mbsrtowcs_l(w, &ns, 32, &st, l); out("%zu %x\n", k, (int)w[1]);
    char b[8]; memset_explicit(b, 'x', 8); out("%.8s\n", b);
    for (auto [a, c] : {std::pair{0.0, 1.0}, {1.0, 0.0}, {-1.0, 0.0}, {2.5, -3.0}, {0.0, 0.0}, {INFINITY, 1.0}, {NAN, 0.0}, {1e300, 1e300}}) {
        double _Complex z = __builtin_complex(a, c), p = cpow(z, __builtin_complex(2.0, 0.5)), q = clog(z); float _Complex f = __builtin_complex((float)a, (float)c), fp = cpowf(f, __builtin_complex(2.0f, 0.5f)), fq = clogf(f);
        out("%.13g %.13g %.13g %.13g %.5g %.5g %.5g %.5g\n", __real__ p, __imag__ p, __real__ q, __imag__ q, __real__ fp, __imag__ fp, __real__ fq, __imag__ fq);
    }
}
static void streams() {
    std::string p = at("stream"); FILE* f = fopen64(p.c_str(), "w+");
    out("%d %d %d ", fputs_unlocked("line one\nline two\n", f) >= 0, fputc_unlocked('x', f), (int)fwrite_unlocked("abc", 1, 3, f));
    out("%d %lld %d ", fflush_unlocked(f), (long long)ftello64(f), fseeko64(f, 5, SEEK_SET)); char b[32] = ""; out("%d %s %s", fgetc_unlocked(f), fgets_unlocked(b, 32, f), "");
    fpos64_t q; out("%d ", fgetpos64(f, &q)); out("%d ", (int)fread_unlocked(b, 1, 4, f)); out("%d %.4s ", fsetpos64(f, &q), b); out("%lld %d\n", (long long)ftello64(f), fileno_unlocked(f) > 2);
    f = freopen64(p.c_str(), "r", f); out("%d %s", f != 0, fgets(b, 32, f)); out("%d\n", fclose(f)); f = tmpfile64(); out("%d %d\n", f != 0, fputs("a", f) >= 0); fclose(f);
}
static void files() {
    std::string p = at("f"), q = at("g"); int f = open(p.c_str(), O_RDWR | O_CREAT | O_TRUNC, 0600); char a[8] = "", b[8] = "";
    iovec v[2] = {{(void*)"ab", 2}, {(void*)"cde", 3}}, w[2] = {{a, 3}, {b, 3}};
    out("%ld %ld %ld %ld ", E(pwritev(f, v, 2, 1)), E(pwritev64(f, v, 1, 8)), E(preadv(f, w, 2, 0)), E(preadv64(f, w, 1, 1))); hex(a, 3), hex(b, 3);
    out(" %ld %ld %ld %ld\n", E(preadv(-1, w, 2, 0)), E(preadv(f, w, -1, 0)), E(pwritev(f, v, 2, -1)), E(lseek(f, 0, SEEK_CUR)));
    out("pwritev2 %ld %ld %ld preadv2 %ld %ld\n", E(pwritev2(f, v, 2, 0, 0)), E(pwritev2(f, v, 2, 0, 0x4000)), E(pwritev2(f, v, 1, -1, 0)), E(preadv2(f, w, 2, 0, 0)), E(preadv64v2(f, w, 1, -1, 0)));
    put("g", "other");
    out("rename %ld %ld %ld %ld\n", E(renameat2(AT_FDCWD, p.c_str(), AT_FDCWD, q.c_str(), RENAME_NOREPLACE)), E(renameat2(AT_FDCWD, p.c_str(), AT_FDCWD, q.c_str(), RENAME_EXCHANGE)), E(renameat2(AT_FDCWD, p.c_str(), AT_FDCWD, q.c_str(), 99)), E(renameat2(AT_FDCWD, at("none").c_str(), AT_FDCWD, q.c_str(), 0)));
    int m = memfd_create("mem", 0); out("memfd %d %ld %ld ", m > 0, E(memfd_create("mem", 0x8000)), E(memfd_create(std::string(300, 'x').c_str(), 0)));
    struct statx x; out("statx %ld %d %ld\n", E(statx(AT_FDCWD, q.c_str(), 0, STATX_SIZE, &x)), (int)x.stx_size, E(statx(AT_FDCWD, at("none").c_str(), 0, STATX_SIZE, &x)));
    out("sync %ld %ld %ld %ld\n", E(syncfs(f)), E(syncfs(-1)), E(sync_file_range(f, 0, 0, 2)), E(sync_file_range(-1, 0, 0, 2)));
    int d[3] = {dup(f), dup(f), dup(f)}; std::sort(d, d + 3); out("close_range %ld %ld %ld %ld\n", E(close_range(d[0], d[2], 0)), E(fcntl(d[1], F_GETFD)), E(close_range(5, 4, 0)), E(close_range(900, 901, 0)));
    timeval t[2] = {{1000, 5}, {2000, 250000}}, bad[2] = {{1, 0}, {1, 1000000}}; struct stat s;
    out("times %ld ", E(futimes(f, t))); fstat(f, &s); out("%ld %ld ", (long)s.st_mtim.tv_sec, s.st_mtim.tv_nsec); t[1].tv_sec = 3000; out("%ld ", E(lutimes(q.c_str(), t))); stat(q.c_str(), &s); out("%ld ", (long)s.st_mtim.tv_sec);
    out("%ld %ld %ld %ld\n", E(futimesat(AT_FDCWD, q.c_str(), 0)), E(futimes(f, bad)), E(lutimes(at("none").c_str(), t)), E(futimes(-1, t)));
    out("lockf %ld %ld %ld %ld %ld %ld\n", E(lockf(f, F_LOCK, 0)), E(lockf(f, F_TLOCK, 10)), E(lockf(f, F_TEST, 0)), E(lockf(f, F_ULOCK, 0)), E(lockf(f, 77, 0)), E(lockf(-1, F_LOCK, 0)));
    off64_t from = 0, to = 0; int g = open(at("copy").c_str(), O_CREAT | O_RDWR, 0600); out("copy %ld %lld %lld\n", E(copy_file_range(f, &from, g, &to, 3, 0)), (long long)from, (long long)to);
    close(f), close(g), close(m);
    mkdir(at("d").c_str(), 0700); for (const char* n : {"d/b1", "d/a2", "d/.h", "d/c", "d/a1"}) put(n, "x"); mkdir(at("d/sub").c_str(), 0700); put("d/sub/z", "x");
    dirent** l; int n = scandirat(AT_FDCWD, at("d").c_str(), &l, [](const dirent* e) { return (int)(e->d_name[0] != '.'); }, alphasort); out("scandirat %d", n); for (int i = 0; i < n; i++) out(" %s", l[i]->d_name); out(" none %ld\n", E(scandirat(AT_FDCWD, at("none").c_str(), &l, 0, 0)));
    struct { const char* p; int f; } gl[] = {{"d/*", 0}, {"d/a?", 0}, {"d/[ab]*", 0}, {"d/[!ab]*", 0}, {"d/*/z", 0}, {"d/.*", 0}, {"d/none*", 0}, {"d/none*", GLOB_NOCHECK}, {"d/none", 0}, {"d/none", GLOB_NOCHECK}, {"d/c", 0}, {"d/*", GLOB_MARK}, {"d/s*", GLOB_MARK}, {"d/{a,b}1", 0}, {"d/{a,b}1", GLOB_BRACE}, {"d/\\a1", 0}, {"d/\\a1", GLOB_NOESCAPE}, {"d/a[1", 0}, {"none*/x", 0}, {"", 0}, {"d", GLOB_MARK}, {"d/a*", GLOB_DOOFFS}, {"d//a*", 0}, {"d/b1/*", 0}, {"d/none*", GLOB_NOMAGIC}, {"d/none", GLOB_NOMAGIC}, {"d/{a1,{b1,c}}", GLOB_BRACE}, {"d/{none,a1}", GLOB_BRACE}, {"d/{}", GLOB_BRACE}, {"d/{a1", GLOB_BRACE}, {"d/{x,y}", GLOB_BRACE | GLOB_NOCHECK}, {"d/{a1,a*}", GLOB_BRACE}, {"d/", GLOB_MARK}, {"d/*/", 0}, {"d/[[:alpha:]]1", 0}, {"d/a[1-2]", 0}, {"d/b\\1", 0}, {"none/*", GLOB_ERR}, {"d/b1/*", GLOB_ERR}, {"d/\\*", 0}, {"d/\\*", GLOB_NOMAGIC}, {"d/a\\?", GLOB_NOESCAPE}, {"d/*", GLOB_NOSORT | GLOB_DOOFFS}};
    for (auto& t : gl) { glob_t r{}; r.gl_offs = 2; int e = glob(at(t.p).c_str(), t.f, 0, &r); out("glob %s %x: %d %zu %zu %x", t.p, t.f, e, r.gl_pathc, r.gl_matchc, r.gl_flags); if (!e) { if (t.f & GLOB_DOOFFS) out(" offs %d", !r.gl_pathv[0] && !r.gl_pathv[1]); for (size_t i = 0; i < r.gl_pathc; i++) out(" %s", r.gl_pathv[i + (t.f & GLOB_DOOFFS ? 2 : 0)] + dir.size()); out(" end %d", !r.gl_pathv[r.gl_pathc + (t.f & GLOB_DOOFFS ? 2 : 0)]); } out("\n"); globfree(&r); }
    glob_t r; out("braces %d ", glob("{}", GLOB_BRACE | GLOB_NOCHECK, 0, &r)); out("%zu %s ", r.gl_pathc, r.gl_pathv[0]); globfree(&r); out("asked %d ", glob(at("none/*").c_str(), 0, [](const char* p, int e) { out("%s %d ", p + dir.size(), e); return 1; }, &r)); globfree(&r); for (int f : {0, GLOB_ERR}) { out("told %d ", glob(at("d/b1/*").c_str(), f, [](const char* p, int e) { out("%s %d ", p + dir.size(), e); return 0; }, &r)); globfree(&r); } glob(at("d/a*").c_str(), 0, 0, &r), glob(at("d/b*").c_str(), GLOB_APPEND, 0, &r); out("append %zu %zu %s\n", r.gl_pathc, r.gl_matchc, r.gl_pathv[2] + dir.size()); globfree(&r);
}
static void system() {
    char a[300] = "", b[300] = ""; out("random %ld %ld %ld %ld %ld %d\n", E(getrandom(a, 16, 0)), E(getrandom(a, 16, 1)), E(getrandom(a, 1, 8)), E(getentropy(b, 256)), E(getentropy(b, 257)), memcmp(a, b, 16) != 0);
    double v[4] = {-1, -1, -1, -1}; errno = 0; int n = getloadavg(v, 0); out("load %d ", n); errno = 0; n = getloadavg(v, -1); out("%d %d\n", n, errno);
    out("domain %ld ", E(getdomainname(a, 300))); out("%s %ld ", a, E(getdomainname(a, 3))); out("%ld\n", E(setdomainname("x", 1)));
    out("login %d ", getlogin_r(a, 300)); out("%s ", a); out("%d ", getlogin_r(a, 2)); out("%d %s\n", getlogin_r(a, 0), a);
    out("api %d", android_get_device_api_level() == atoi(({ __system_property_get("ro.build.version.sdk", a); a; }))); const prop_info* p = __system_property_find("ro.build.version.sdk"); __system_property_read_callback(p, [](void* c, const char* n, const char* v, uint32_t s) { out(" %s %d\n", n, v && *v); }, 0);
    timespec t{}; for (int i : {0, 1, 2, 3, 4, 5, -1}) { out("base %d %d %d;", i, timespec_get(&t, i), timespec_getres(&t, i)); } out(" %d %d\n", timespec_get(&t, 1) && t.tv_sec > 1600000000, timespec_getres(0, 1));
    ifaddrs* i; out("interfaces %ld", E(getifaddrs(&i))); for (ifaddrs* x = i; x; x = x->ifa_next) { char h[64], m[64]; getnameinfo(x->ifa_addr, x->ifa_addr->sa_family == AF_INET ? sizeof(sockaddr_in) : sizeof(sockaddr_in6), h, 64, 0, 0, NI_NUMERICHOST); inet_ntop(x->ifa_netmask->sa_family, x->ifa_netmask->sa_data + (x->ifa_netmask->sa_family == AF_INET ? 2 : 6), m, 64); out(" %s %s/%s", x->ifa_name, h, m); } freeifaddrs(i); out("\n");
    out("in6 %d %d\n", IN6_IS_ADDR_UNSPECIFIED(&in6addr_any), IN6_IS_ADDR_LOOPBACK(&in6addr_loopback));
    hsearch_data h{}; out("tables %d ", hcreate_r(5, &h)); ENTRY *r, k = {(char*)"k", (void*)5}; for (const char* s : {"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l"}) { ENTRY x = {(char*)s, (void*)s}; out("%d", hsearch_r(x, ENTER, &r, &h)); }
    out(" %d %s ", hsearch_r(k, FIND, &r, &h), (char*)r->data); k.data = 0; hsearch_r(k, ENTER, &r, &h); out("%s ", (char*)r->data); k.key = (char*)"zz"; errno = 0; int e = hsearch_r(k, FIND, &r, &h); out("%d %d %d\n", e, errno, r == 0); hdestroy_r(&h);
    void* bt[4]; out("dlvsym %d %d\n", dlvsym(RTLD_DEFAULT, "getpid", "LIBC") == (void*)getpid, dlvsym(RTLD_DEFAULT, "getpid", "NONE") != 0);
    int s = signalfd64(-1, ({ static sigset64_t m; sigemptyset64(&m); sigaddset64(&m, SIGUSR2); sigprocmask64(SIG_BLOCK, &m, 0); &m; }), SFD_NONBLOCK); signalfd_siginfo si; out("signalfd %ld ", E(read(s, &si, sizeof si))); kill(getpid(), SIGUSR2); out("%ld %d\n", E(read(s, &si, sizeof si)), si.ssi_signo); close(s);
}
static int hits; static void hit(int s) { hits = hits * 10 + s % 10; }
static void* worker(void* p) { return ((void* (*)())p)(); }
static void on(void* (*f)()) { pthread_t t; void* r; pthread_create(&t, 0, worker, (void*)f), pthread_join(t, &r); }
static void sets() {
    sigset64_t m, o; out("set %ld %ld", E(sigemptyset64(&m)), E(sigismember64(&m, 40))); for (int s : {0, 1, 40, 64, 65, -1}) out(" %ld", E(sigaddset64(&m, s))); for (int s : {0, 1, 2, 40, 64, 65}) out(" %ld", E(sigismember64(&m, s))); out(" %ld %ld", E(sigdelset64(&m, 40)), E(sigismember64(&m, 40)));
    sigfillset64(&m); out(" %ld %ld\n", E(sigismember64(&m, 64)), E(sigismember64(&m, 33))); out("none %ld %ld %ld\n", E(sigemptyset64(0)), E(sigaddset64(0, 1)), E(sigismember64(0, 1)));
    signal(SIGUSR2, hit), signal(40, hit); hits = 0; out("hold %ld ", E(sighold(SIGUSR2))); raise(SIGUSR2); out("%d ", hits); sigpending64(&o); out("%d ", sigismember64(&o, SIGUSR2)); out("%ld %d ", E(sigrelse(SIGUSR2)), hits); out("bad %ld %ld %ld %ld\n", E(sighold(0)), E(sigrelse(99)), E(sigignore(99)), E(sigpause(99)));
    hits = 0; out("ignore %ld ", E(sigignore(SIGUSR2))); raise(SIGUSR2); struct sigaction64 a; sigaction64(SIGUSR2, 0, &a); out("%d %d ", hits, a.sa_handler == SIG_IGN); signal(SIGUSR2, hit);
    sighold(SIGUSR2), raise(SIGUSR2); out("pause %ld %d ", E(sigpause(SIGUSR2)), hits); sigprocmask64(SIG_SETMASK, 0, &o); out("%d ", sigismember64(&o, SIGUSR2)); sigrelse(SIGUSR2); out("\n");
    void (*h)(int) = sigset(SIGUSR2, SIG_HOLD); out("sigset %d ", h == hit); sigprocmask64(SIG_SETMASK, 0, &o); out("%d ", sigismember64(&o, SIGUSR2)); h = sigset(SIGUSR2, hit); out("%d ", h == SIG_HOLD); sigprocmask64(SIG_SETMASK, 0, &o); out("%d ", sigismember64(&o, SIGUSR2)); h = sigset(SIGUSR2, SIG_DFL); out("%d ", h == hit); h = sigset(99, hit); out("%d %d\n", h == SIG_ERR, errno); signal(SIGUSR2, hit);
    siginfo_t i{}; sigemptyset64(&m), sigaddset64(&m, SIGUSR2), sigaddset64(&m, 50); sigprocmask64(SIG_BLOCK, &m, 0); timespec z{0, 1000}; out("wait %ld ", E(sigtimedwait64(&m, &i, &z))); raise(50); out("%ld %d ", E(sigtimedwait64(&m, &i, &z)), i.si_signo);
    sigval v; v.sival_int = 77; out("queue %d %d ", pthread_sigqueue(pthread_self(), SIGUSR2, v), pthread_sigqueue(pthread_self(), 99, v)); out("%ld %d %d ", E(sigwaitinfo64(&m, &i)), i.si_value.sival_int, i.si_code); raise(SIGUSR2); int s = 0; out("%d %d\n", sigwait64(&m, &s), s);
    raise(SIGUSR2); hits = 0; sigset64_t none; sigemptyset64(&none); int p[2]; pipe(p); pollfd f{p[0], POLLIN, 0}; out("ppoll %ld %d ", E(ppoll64(&f, 1, 0, &none)), hits); raise(SIGUSR2); fd_set r; FD_ZERO(&r), FD_SET(p[0], &r); out("pselect %ld %d ", E(pselect64(p[0] + 1, &r, 0, 0, 0, &none)), hits);
    raise(SIGUSR2); int ep = epoll_create1(0); epoll_event ev; out("epoll %ld %d ", E(epoll_pwait64(ep, &ev, 1, -1, &none)), hits); raise(SIGUSR2); out("epoll2 %ld %d ", E(epoll_pwait2(ep, &ev, 1, 0, (sigset_t*)&none)), hits); raise(SIGUSR2); out("suspend %ld %d\n", E(sigsuspend64(&none)), hits); sigprocmask64(SIG_UNBLOCK, &m, 0);
}
static timespec in(int c, long ms) { timespec t; clock_gettime(c, &t); long n = t.tv_nsec + ms * 1000000; t.tv_sec += n / 1000000000, t.tv_nsec = n % 1000000000; if (t.tv_nsec < 0) t.tv_nsec += 1000000000, t.tv_sec--; return t; }
static pthread_mutex_t mu = PTHREAD_MUTEX_INITIALIZER; static pthread_cond_t cv = PTHREAD_COND_INITIALIZER; static pthread_rwlock_t rw = PTHREAD_RWLOCK_INITIALIZER; static sem_t se;
static void waits() {
    sem_init(&se, 0, 0); pthread_mutex_lock(&mu);
    for (int c : {CLOCK_REALTIME, CLOCK_MONOTONIC, CLOCK_BOOTTIME, 99}) { static int clk; clk = c;
        timespec t = in(c == 99 ? 0 : c, 5), past = in(c == 99 ? 0 : c, -50), bad = {t.tv_sec, 1000000000}; out("clock %d cond %d %d %d ", c, pthread_cond_clockwait(&cv, &mu, c, &t), pthread_cond_clockwait(&cv, &mu, c, &past), pthread_cond_clockwait(&cv, &mu, c, &bad));
        out("sem %ld %ld %ld ", E(sem_clockwait(&se, c, &t)), E(sem_clockwait(&se, c, &past)), E(sem_clockwait(&se, c, &bad))); sem_post(&se); out("%ld ", E(sem_clockwait(&se, c, &bad)));
        pthread_rwlock_wrlock(&rw); on([]() -> void* { timespec t = in(clk == 99 ? 0 : clk, 5), bad = {t.tv_sec, -1}; out("mutex %d %d rd %d %d ", pthread_mutex_clocklock(&mu, clk, &t), pthread_mutex_clocklock(&mu, clk, &bad), pthread_rwlock_clockrdlock(&rw, clk, &t), pthread_rwlock_clockrdlock(&rw, clk, &bad)); out("wr %d ", pthread_rwlock_clockwrlock(&rw, clk, &t)); return 0; }); pthread_rwlock_unlock(&rw);
        on([]() -> void* { timespec bad = {0, -1}; int a = pthread_rwlock_clockrdlock(&rw, clk, &bad); out("free %d ", a); if (!a) pthread_rwlock_unlock(&rw); a = pthread_rwlock_clockwrlock(&rw, clk, &bad); out("%d\n", a); if (!a) pthread_rwlock_unlock(&rw); return 0; }); }
    timespec t = in(CLOCK_MONOTONIC, 5); out("np %d %ld ", pthread_cond_timedwait_monotonic_np(&cv, &mu, &t), E(sem_timedwait_monotonic_np(&se, &t))); pthread_rwlock_rdlock(&rw); on([]() -> void* { timespec t = in(CLOCK_MONOTONIC, 5); out("%d %d ", pthread_mutex_timedlock_monotonic_np(&mu, &t), pthread_rwlock_timedwrlock_monotonic_np(&rw, &t)); int r = pthread_rwlock_timedrdlock_monotonic_np(&rw, &t); if (!r) pthread_rwlock_unlock(&rw); out("%d\n", r); return 0; }); pthread_rwlock_unlock(&rw); pthread_mutex_unlock(&mu);
    char n[32] = ""; pthread_setname_np(pthread_self(), "a name of 15 ch"); out("name %d %s ", pthread_getname_np(pthread_self(), n, 32), n); out("%d %d ", pthread_getname_np(pthread_self(), n, 15), pthread_getname_np(pthread_self(), n, 16)); pthread_t th; pthread_create(&th, 0, [](void*) -> void* { usleep(3000); return 0; }, 0); out("%d ", pthread_setname_np(th, "other")); out("%d %s\n", pthread_getname_np(th, n, 32), n); pthread_join(th, 0); pthread_setname_np(pthread_self(), "main");
    out("prio %d %d %d\n", pthread_setschedprio(pthread_self(), 0), pthread_setschedprio(pthread_self(), 5), pthread_setschedprio(pthread_self(), -1)); pthread_attr_t a; pthread_attr_init(&a); int x = -1; out("inherit %d %d ", pthread_attr_getinheritsched(&a, &x), x); for (int k : {PTHREAD_INHERIT_SCHED, PTHREAD_EXPLICIT_SCHED, 0, 9}) { int r = pthread_attr_setinheritsched(&a, k); x = -1; pthread_attr_getinheritsched(&a, &x); out("%d>%d,%d ", k, r, x); }
    pthread_mutexattr_t ma; pthread_mutexattr_init(&ma); out("\nprotocol "); for (int k : {0, 1, 2, 9}) { int r = pthread_mutexattr_setprotocol(&ma, k); x = -1; pthread_mutexattr_getprotocol(&ma, &x); out("%d>%d,%d ", k, r, x); } pthread_barrierattr_t ba; out("\nbarrier %d ", pthread_barrierattr_init(&ba)); for (int k : {0, 1, 5}) { int r = pthread_barrierattr_setpshared(&ba, k); x = -1; pthread_barrierattr_getpshared(&ba, &x); out("%d>%d,%d ", k, r, x); } out("%d ", pthread_barrierattr_destroy(&ba));
    static pthread_barrier_t bar; out("%d %d %d ", pthread_barrier_init(&bar, 0, 0), pthread_barrier_init(&bar, 0, 1), pthread_barrier_wait(&bar)); out("%d ", pthread_barrier_wait(&bar)); out("%d\n", pthread_barrier_destroy(&bar));
    pthread_barrier_init(&bar, 0, 3); static int serial, rounds; serial = rounds = 0; pthread_t ts[3]; for (auto& t : ts) pthread_create(&t, 0, [](void*) -> void* { for (int i = 0; i < 20; i++) if (pthread_barrier_wait(&bar) == PTHREAD_BARRIER_SERIAL_THREAD) __atomic_add_fetch(&serial, 1, 5); return 0; }, 0); for (auto& t : ts) pthread_join(t, 0); out("rounds %d %d\n", serial, pthread_barrier_destroy(&bar));
    pthread_spinlock_t s; out("spin %d %d %d %d ", pthread_spin_init(&s, 0), pthread_spin_lock(&s), pthread_spin_trylock(&s), pthread_spin_destroy(&s)); out("%d %d %d\n", pthread_spin_unlock(&s), pthread_spin_trylock(&s), pthread_spin_unlock(&s)), pthread_spin_destroy(&s);
}
static void c11() {
    mtx_t m; for (int k : std::initializer_list<int>{mtx_plain, mtx_recursive, mtx_timed, mtx_timed | mtx_recursive, 8, 99}) { int r = mtx_init(&m, k); out("mtx %d %d ", k, r); if (!r) { out("%d %d ", mtx_lock(&m), mtx_trylock(&m)); timespec t = in(0, 3); if (k & 1) out("%d ", mtx_timedlock(&m, &t)), mtx_unlock(&m), mtx_unlock(&m); out("%d ", mtx_unlock(&m)); mtx_destroy(&m); } } out("\n");
    mtx_init(&m, mtx_plain); cnd_t c; out("cnd %d ", cnd_init(&c)); mtx_lock(&m); timespec t = in(0, 3); out("%d %d %d ", cnd_timedwait(&c, &m, &t), cnd_signal(&c), cnd_broadcast(&c)); mtx_unlock(&m), cnd_destroy(&c); once_flag o = ONCE_FLAG_INIT; static int once; once = 0; for (int i = 0; i < 3; i++) call_once(&o, [] { once++; }); out("once %d\n", once);
    thrd_t th; int r = 0; out("thrd %d ", thrd_create(&th, [](void* p) { return (int)(long)p + 1; }, (void*)41)); out("%d %d ", thrd_join(th, &r), r); thrd_create(&th, [](void*) -> int { thrd_exit(-7); }, 0); out("%d %d ", thrd_join(th, &r), r); thrd_create(&th, [](void*) { return 0; }, 0); out("%d ", thrd_detach(th)); out("%d %d ", thrd_equal(thrd_current(), thrd_current()) != 0, (thrd_yield(), 1)); timespec s = {0, 2000}, bad = {0, -5}; out("%d %d\n", thrd_sleep(&s, 0), thrd_sleep(&bad, 0));
    static tss_t k; static int gone; gone = 0; out("tss %d ", tss_create(&k, [](void* p) { gone += (long)p; })); out("%d %d ", tss_get(k) == 0, tss_set(k, (void*)3)); out("%ld ", (long)tss_get(k)); tss_set(k, 0); thrd_create(&th, [](void*) { tss_set(k, (void*)5); return 0; }, 0), thrd_join(th, 0); out("%d ", gone); tss_delete(k); out("%d %d\n", tss_set(k, 0), tss_get(k) == 0);
}
static void sanitizer() {
    out("level %d ", android_fdsan_get_error_level() >= 0); int was = android_fdsan_set_error_level(ANDROID_FDSAN_ERROR_LEVEL_DISABLED); out("%d ", android_fdsan_get_error_level());
    uint64_t t = android_fdsan_create_owner_tag(ANDROID_FDSAN_OWNER_TYPE_UNIQUE_FD, 0x1234), z = android_fdsan_create_owner_tag(ANDROID_FDSAN_OWNER_TYPE_FILE, 0); out("%llx %llx %llx ", (long long)t, (long long)z, (long long)android_fdsan_create_owner_tag((android_fdsan_owner_type)255, ~0ull));
    int f = open("/dev/null", O_RDWR); out("%llx ", (long long)android_fdsan_get_owner_tag(f)); android_fdsan_exchange_owner_tag(f, 0, t); out("%llx %llx ", (long long)android_fdsan_get_owner_tag(f), (long long)android_fdsan_get_tag_value(t)); out("%ld %ld %llx\n", E(android_fdsan_close_with_tag(f, t)), E(android_fdsan_close_with_tag(-1, t)), (long long)android_fdsan_get_owner_tag(f));
    for (int i = 0; i < 14; i++) out("%s;", android_fdsan_get_tag_type(android_fdsan_create_owner_tag((android_fdsan_owner_type)i, 5))); for (uint64_t v : {0ull, 5ull, ~0ull, 0xff00000000000005ull}) out("%s;", android_fdsan_get_tag_type(v)); out("\n"); android_fdsan_set_error_level((android_fdsan_error_level)was);
}
static void leftovers() {
    char b[256]; group g, *gr; for (gid_t id : {0u, 1000u, 10000u, 3003u}) { errno = 0; int e = getgrgid_r(id, &g, b, sizeof b, &gr); out("group %u %d %d ", id, e, gr != 0); if (gr) out("%s %u %s;", gr->gr_name, gr->gr_gid, gr->gr_mem[0]); }
    out("%d ", getgrgid_r(0, &g, b, 4, &gr)); out("%d %d ", getgrnam_r("inet", &g, b, sizeof b, &gr), gr ? gr->gr_gid : -1); out("%d %d\n", getgrnam_r("nobody at all", &g, b, sizeof b, &gr), gr != 0);
    void* f[] = {(void*)getpid, (char*)puts + 4, (void*)16}; char** n = backtrace_symbols(f, 3); for (int i = 0; i < 3; i++) { std::string s = n[i]; for (size_t a; (a = s.find("lib64")) != std::string::npos;) s.replace(a, 5, "lib"); size_t a = s.rfind('/'); if (a != std::string::npos) s.erase(0, a); s.resize(s.rfind('[')); out("%s;", s.c_str()); } free(n); out("\n");
    posix_spawnattr_t a; short fl = -1; pid_t pg = -1, pid = -1; int po = -1; sched_param sp{7}, sq{}; sigset64_t m; sigemptyset64(&m), sigaddset64(&m, 50); sigset_t o; sigemptyset(&o), sigaddset(&o, 5); out("spawn %d %d ", posix_spawnattr_init(&a), posix_spawnattr_setflags(&a, 0x4000)); posix_spawnattr_setflags(&a, POSIX_SPAWN_SETSIGMASK), posix_spawnattr_getflags(&a, &fl), posix_spawnattr_setpgroup(&a, 9), posix_spawnattr_getpgroup(&a, &pg), posix_spawnattr_setschedpolicy(&a, 2), posix_spawnattr_getschedpolicy(&a, &po), posix_spawnattr_setschedparam(&a, &sp), posix_spawnattr_getschedparam(&a, &sq);
    posix_spawnattr_setsigmask64(&a, &m), sigemptyset64(&m), posix_spawnattr_getsigmask64(&a, &m), posix_spawnattr_setsigdefault(&a, &o), sigemptyset(&o), posix_spawnattr_getsigdefault(&a, &o); out("%d %d %d %d %d %d ", fl, pg, po, sq.sched_priority, sigismember64(&m, 50), sigismember(&o, 5));
    posix_spawn_file_actions_t fa; out("%d %d %d %d %d ", posix_spawn_file_actions_init(&fa), posix_spawn_file_actions_addclose(&fa, -1), posix_spawn_file_actions_addclose(&fa, 5), posix_spawn_file_actions_adddup2(&fa, 1, -2), posix_spawn_file_actions_addopen(&fa, 3, "/x", 0, 0)); char* av[] = {(char*)"sh", 0}; out("%d ", posix_spawn(&pid, "/system/bin/sh", &fa, 0, av, 0)); out("%d %d\n", posix_spawn_file_actions_destroy(&fa), posix_spawnattr_destroy(&a));
    out("ipc %ld %ld %ld %ld %ld %ld ", E(semget(1, 1, 0600)), E(shmget(1, 1, 0600)), E(msgget(1, 0600)), E(shmat(1, 0, 0)), E(semctl(1, 0, 0)), E(shmdt(0))); nl_catd c = catopen("x", 0); out("%d %s %d ", c == (nl_catd)-1, catgets(c, 1, 1, "default"), catclose(c)); out("%d %d %s\n", getnetent() == 0, getprotoent() == 0, ctermid(0));
    z_stream z{}; unsigned char in[600], packed[700], plain[700]; for (int i = 0; i < 600; i++) in[i] = i * i / 7; uLongf k = sizeof packed; compress(packed, &k, in, 600); packed[k] = 1; out("z %lx %lx %lx %lx ", adler32_z(1, in, 600), crc32_z(0, in, 600), adler32_z(5, 0, 0), crc32_z(5, 0, 0));
    for (uLongf room : {700, 600, 599, 0}) for (uLong have : {k + 1, k, k - 5}) { uLongf d = room; uLong s = have; int e = uncompress2(plain, &d, packed, &s); out("%d %lu %lu;", e, d, s); } std::string p = at("z"); gzFile w = gzopen(p.c_str(), "w"); out(" %zu %zu ", gzfwrite(in, 6, 100, w), gzfwrite(in, 0, 5, w)); gzclose(w), w = gzopen(p.c_str(), "r"); out("%zu ", gzfread(plain, 7, 100, w)); out("%d\n", memcmp(plain, in, 595)); gzclose(w);
    FILE* s = fopen(at("s").c_str(), "w+"); out("stream %d %d ", __freading(s) != 0, __fwriting(s) != 0); fputs("abc", s); out("%d %d ", __freading(s) != 0, __fwriting(s) != 0); rewind(s), fgetc(s); out("%d %d ", __freading(s) != 0, __fwriting(s) != 0); __fseterr(s); out("%d\n", ferror(s) != 0); fclose(s);
}
struct { const char* name; void (*fn)(); } probes[] = {{"conversions", conversions}, {"strings", strings}, {"streams", streams}, {"files", files}, {"system", system}, {"sets", sets}, {"waits", waits}, {"c11", c11}, {"sanitizer", sanitizer}, {"leftovers", leftovers}};
extern "C" __attribute__((visibility("default"))) const char* probe(int i, const char* d) {
    if (i >= (int)(sizeof probes / sizeof *probes)) return nullptr;
    dir = d, mkdir(d, 0700), used = 0, out("== %s\n", probes[i].name), probes[i].fn();
    return text;
}
