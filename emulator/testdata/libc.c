// What the C library and the compiler's run time give for calls that stress how
// arguments and 64-bit values travel. The report is the same for 32 and 64 bits:
// libc.txt is what an Android 11 emulator image printed for both. Its translator
// of 32-bit code crashes in longjmp, so there that one is not called (NO_LONGJMP).
//
//	clang -shared -fPIC -O1 -fno-builtin -ffp-contract=off -o libc.so libc.c -lm
//	clang -DMAIN -O1 -fno-builtin -ffp-contract=off -o libc libc.c -lm
#include <errno.h>
#include <inttypes.h>
#include <math.h>
#include <setjmp.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <wchar.h>

static char* out;
static size_t room;
__attribute__((format(printf, 1, 2))) static void say(const char* f, ...) {
    va_list a;
    va_start(a, f);
    int n = vsnprintf(out, room, f, a);
    va_end(a);
    if (n > 0 && (size_t)n < room) { out += n; room -= n; }
}

// Values the compiler cannot see through.
#define HIDE(x) ({ __typeof__(x) v_ = (x); __asm__ volatile("" : : "r"(&v_) : "memory"); v_; })

typedef struct { char c; int64_t v; } mixed;
typedef struct { int32_t a, b, c, d, e; } five;
typedef struct { float x, y; } pair;

__attribute__((noinline)) static int64_t sum(int n, ...) {
    va_list a;
    va_start(a, n);
    int64_t t = 0;
    for (int i = 0; i < n; i++) {
        t = t * 3 + va_arg(a, int);
        t = t * 3 + va_arg(a, int64_t);
        t = t * 3 + (int64_t)(va_arg(a, double) * 4);
    }
    va_end(a);
    return t;
}
__attribute__((noinline)) static five make(int a, int64_t b, mixed m, float f) {
    return (five){a, (int32_t)b, m.c, (int32_t)m.v, (int32_t)f};
}
__attribute__((noinline)) static pair swap(pair p, int a, double d, five v) {
    return (pair){p.y + (float)a + (float)d, p.x + (float)v.e};
}
static int by_value(const void* a, const void* b) {
    int x = *(const int*)a, y = *(const int*)b;
    return (x > y) - (x < y);
}

static void formats(void) {
    say("%d|%5d|%-5d|%05d|%+d|%x|%#o\n", -7, 42, 42, 42, 42, 0xbeefu, 8u);
    say("%d %lld %d %lld %d\n", 1, -2LL, 3, 0x123456789abcdefLL, 5);
    say("%d %.3f %d %g %s %c %e\n", 1, 2.5, 3, 1e100, "txt", 'z', -0.000123);
    say("%.0f %.0f %.0f %.17g %a\n", 0.5, 1.5, 2.5, 0.1, 1.0 / 3);
    say("%*.*s|%-*d|%.3s\n", 8, 3, "abcdef", 5, 9, "xyzw");
    say("%hhd %hu %jd %f %f %f\n", 200, 70000, (intmax_t)INT64_MIN, INFINITY, -INFINITY, 1e15);
}
static void scans(void) {
    int i = 0, n = 0; long long l = 0; double d = 0; float f = 0; char s[16] = "", c = 0;
    int k = sscanf("12 -9876543210 3.25 1e-3 word 0x1f!", "%d %lld %lf %f %15s %i%c%n", &i, &l, &d, &f, s, &n, &c, &k);
    say("%d: %d %lld %g %g %s %d %c\n", k, i, l, d, f, s, n, c);
    const char* t[] = {"1.7976931348623157e308", "4.9e-324", "2.2250738585072011e-308", "0x1.8p3", "1e400", "-inf", "9007199254740993", ".5e", "x"};
    for (unsigned j = 0; j < sizeof t / sizeof *t; j++) {
        char* e;
        errno = 0;
        double v = strtod(t[j], &e);
        int range = errno == ERANGE && isinf(v);
        say("%a %d %d;", v, (int)(e - t[j]), range);
    }
    errno = 0;
    long long big = strtoll("9223372036854775808", 0, 10);
    say("\n%lld %d %llu %lld %lld\n", big, errno == ERANGE, strtoull("0xffffffffffffffff", 0, 0), strtoll("-0777", 0, 0), strtoll("zz", 0, 36));
}
static void integers(void) {
    int64_t a[] = {0, 1, -1, 7, -1000000007, INT64_MAX, INT64_MIN + 1, 0x100000000, 4294967295};
    uint64_t h = 0;
    for (int i = 0; i < 9; i++)
        for (int j = 1; j < 9; j++) {
            int64_t x = HIDE(a[i]), y = HIDE(a[j]);
            uint64_t p = (uint64_t)x * (uint64_t)y, q = (uint64_t)x / (uint64_t)y, r = (uint64_t)x % (uint64_t)y;
            int s = HIDE((i * 9 + j * 5) & 63);
            h = h * 1099511628211u ^ p ^ (uint64_t)(x / y) ^ (uint64_t)(x % y) << 1 ^ q << 2 ^ r << 3;
            h = h * 1099511628211u ^ (uint64_t)x << s ^ (uint64_t)x >> s ^ (uint64_t)(x >> s) ^ (x < y) ^ (((uint64_t)x < (uint64_t)y) << 1);
            h = h * 1099511628211u ^ (uint64_t)__builtin_clzll((uint64_t)x | 1) ^ (uint64_t)__builtin_popcountll((uint64_t)y) << 8;
        }
    say("%016" PRIx64 "\n", h);
    say("%d %d %u %u\n", HIDE(-7) / HIDE(2), HIDE(-7) % HIDE(2), HIDE(4000000000u) / HIDE(7u), HIDE(4000000000u) % HIDE(7u));
}
static void conversions(void) {
    double d[] = {0.5, -1.5, 2147483647.5, 4294967296.0, -9.2e18, 1e19, 123456789012345.678};
    for (int i = 0; i < 7; i++) {
        double v = HIDE(d[i]);
        if (fabs(v) < 9.3e18) say("%lld ", (long long)v);
        if (v >= 0) say("%llu ", (unsigned long long)v);
        say("%a %d;", (double)(float)v, (int)lrint(fmod(v, 1000)));
    }
    int64_t l[] = {INT64_MAX, INT64_MIN, 9007199254740993, -16777217, 0x8000000000000401};
    for (int i = 0; i < 5; i++) say("%a %a %a;", (double)HIDE(l[i]), (double)(float)HIDE(l[i]), (double)(uint64_t)HIDE(l[i]));
    say("\n");
}
static void maths(void) {
    double x[] = {0.1, 1, 2.5, 10, 100.25};
    for (int i = 0; i < 5; i++) {
        double v = HIDE(x[i]);
        say("%.12g %.12g %.12g %.12g %.12g %.12g %.12g|", sin(v), cos(v), atan2(v, 3), exp(v), log(v), pow(v, 1.5), tanh(v));
        say("%a %a %a %a %a %.6g\n", sqrt(v), floor(-v), ceil(v), round(v), fmod(7, v), (double)sinf((float)v));
    }
    int e;
    double m = frexp(HIDE(1234.5), &e), whole, part = modf(HIDE(-3.75), &whole);
    say("%a %d %a %a %a %a %a\n", m, e, ldexp(1.5, 10), whole, part, copysign(2, -0.0), hypot(3, 4));
    say("%a %a %d%d%d\n", fmax(NAN, 1), fmin(-0.0, 1), HIDE((double)NAN) == HIDE(1.0), HIDE((double)NAN) < HIDE(1.0), HIDE((double)NAN) != HIDE(1.0));
}
static void strings(void) {
    char b[64] = "the quick,brown;fox", *save = 0, w[64];
    say("%zu %d %d ", strlen(b), strcmp("abc", "abd") < 0, strncasecmp("HeLLo", "hEllO!", 5));
    say("%s %s %s ", strstr(b, "bro"), strrchr(b, 'o'), (char*)memmem(b, 19, "k,", 2));
    for (char* t = strtok_r(b, " ,;", &save); t; t = strtok_r(0, " ,;", &save)) say("[%s]", t);
    for (int n = 0; n < 40; n++) { // every alignment and tail of the copies
        memset(w, '.', 63); w[63] = 0;
        memcpy(w + n % 9, "0123456789abcdefghijklmnopqrstuvwxyzABCD", n);
        memmove(w + n % 5 + 1, w + n % 9, n);
        unsigned h = 0;
        for (int i = 0; i < 63; i++) h = h * 31 + (unsigned char)w[i];
        say(" %x", h);
    }
    wchar_t ws[16];
    size_t n = mbstowcs(ws, "wide", 16);
    say("\n%d %d %d\n", (int)n, (int)ws[3], (int)wcslen(ws));
}
static void others(void) {
    int v[] = {5, -3, 99, 0, 5, 2147483647, -2147483647, 42}, key = 42;
    qsort(v, 8, sizeof *v, by_value);
    for (int i = 0; i < 8; i++) say("%d ", v[i]);
    say("@%d\n", (int)((int*)bsearch(&key, v, 8, sizeof *v, by_value) - v));

    time_t t = 1700000000;
    struct tm tm;
    char b[64];
    gmtime_r(&t, &tm);
    strftime(b, sizeof b, "%Y-%m-%d %H:%M:%S %a %j", &tm);
    say("%s %lld\n", b, (long long)timegm(&tm));

    five f = make(1, 0x200000003LL, (mixed){4, 0x500000006LL}, 7.9f);
    pair p = swap((pair){1.5f, 2.5f}, 3, 4.25, f);
    say("%d %d %d %d %d %g %g\n", f.a, f.b, f.c, f.d, f.e, p.x, p.y);
    say("%lld\n", (long long)sum(3, 1, 2LL, 0.25, -4, -5LL, 6.5, 7, 1LL << 40, 1e6));

    jmp_buf j;
    volatile double keep = 1.25;
#ifdef NO_LONGJMP
    int back = 3;
    keep = 10;
    (void)j;
#else
    int back = setjmp(j);
    if (back < 3) { keep *= 2; longjmp(j, back + 1); }
#endif
    say("%d %g\n", back, keep);

    static int64_t cell = 1;
    int64_t was = __atomic_fetch_add(&cell, 1LL << 33, __ATOMIC_SEQ_CST), want = 5;
    int ok = __atomic_compare_exchange_n(&cell, &want, 9, 0, __ATOMIC_SEQ_CST, __ATOMIC_SEQ_CST);
    say("%lld %d %lld\n", (long long)was, ok, (long long)want);
    cell = 1;
}

__attribute__((visibility("default"))) int report(char* buf, int len) {
    out = buf;
    room = (size_t)len;
    formats(); scans(); integers(); conversions(); maths(); strings(); others();
    return (int)(out - buf);
}

#ifdef MAIN
int main(void) {
    static char b[1 << 16];
    fwrite(b, 1, (size_t)report(b, sizeof b), stdout);
    return 0;
}
#endif
