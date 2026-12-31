// Test library built for API level 35: everything it calls was added to Android
// after the bundled libc.
//
//   aarch64-linux-android35-clang++ -x c++ -shared -fPIC -O1 -fno-builtin -static-libstdc++ -s -o compat.so compat.c
//   armv7a-linux-androideabi35-clang++ -mthumb with the same options and -o compat-arm32.so
#include <android/log.h>
#include <complex.h>
#include <errno.h>
#include <fcntl.h>
#include <glob.h>
#include <iconv.h>
#include <ifaddrs.h>
#include <math.h>
#include <pthread.h>
#include <search.h>
#include <semaphore.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/random.h>
#include <sys/stat.h>
#include <sys/system_properties.h>
#include <sys/uio.h>
#include <threads.h>
#include <time.h>
#include <unistd.h>
#include <android/api-level.h>

extern "C" double _Complex cpow(double _Complex, double _Complex);
#define T extern "C" __attribute__((visibility("default")))
#define CHECK(n, x) do { if (!(x)) return -(n); } while (0)
static bool conv(const char* to, const char* from, const char* in, size_t n, const char* want, size_t m) {
    char out[64], *i = (char*)in, *o = out;
    size_t left = sizeof out;
    iconv_t c = iconv_open(to, from);
    if (c == (iconv_t)-1 || iconv(c, &i, &n, &o, &left) == (size_t)-1) return false;
    iconv_close(c);
    return o - out == (long)m && !memcmp(out, want, m);
}
T int strings() {
    char b[8] = "", *v;
    void* p = aligned_alloc(256, 512);
    CHECK(1, p && (long)p % 256 == 0 && !aligned_alloc(3, 3));
    CHECK(2, !reallocarray(0, ~0ul / 2, 3) && errno == ENOMEM);
    CHECK(3, *strchrnul("abc", 'x') == 0);
    swab("abcd", b, 4);
    CHECK(4, !strcmp(b, "badc"));
    char s[] = "size=9,x", *o = s;
    char* const k[] = {(char*)"mode", (char*)"size", 0};
    CHECK(5, getsubopt(&o, k, &v) == 1 && !strcmp(v, "9") && getsubopt(&o, k, &v) == -1 && !*o);
    CHECK(6, conv("UTF-16LE", "UTF-8", "a\xc3\xa9\xf0\x9f\x98\x80", 7, "a\0\xe9\0\x3d\xd8\0\xde", 8));
    CHECK(7, conv("UTF-8", "UTF-16be", "\0a\x20\xac", 4, "a\xe2\x82\xac", 4) && !conv("UTF-8", "UTF-16", "", 0, "", 0) && errno == EINVAL);
    CHECK(8, !conv("latin1", "utf8", "a", 1, "a", 1) && errno == EINVAL && !conv("ascii", "utf8", "\xc3\xa9", 2, "", 0) && errno == EILSEQ);
    CHECK(9, conv("ascii//TRANSLIT", "utf8", "x\xc3\xa9", 3, "x?", 2));
    hcreate(10);
    ENTRY e = {(char*)"k", (void*)5};
    hsearch(e, ENTER);
    e.data = 0;
    ENTRY* f = hsearch(e, FIND);
    CHECK(10, f && f->data == (void*)5);
    e.key = (char*)"no";
    CHECK(11, !hsearch(e, FIND));
    return 1;
}
T int system_calls() {
    char a[16] = "", b[16] = "", n[32] = "";
    CHECK(1, getrandom(a, 16, 0) == 16 && getentropy(b, 16) == 0 && memcmp(a, b, 16));
    CHECK(2, (android_get_device_api_level() == 23 || android_get_device_api_level() >= 34 && android_get_device_api_level() <= 36));
    int f = memfd_create("m", 0);
    struct iovec v[2] = {{(void*)"ab", 2}, {(void*)"cde", 3}};
    CHECK(3, pwritev(f, v, 2, 1) == 5);
    v[0] = {a, 3}, v[1] = {b, 3};
    CHECK(4, preadv(f, v, 2, 0) == 6 && !a[0] && a[2] == 'b' && !memcmp(b, "cde", 3));
    struct statx x;
    CHECK(14, sync_file_range(f, 0, 6, SYNC_FILE_RANGE_WRITE) == 0 && sync_file_range(99, 0, 6, 0) == -1 && errno == EBADF);
    CHECK(5, statx(AT_FDCWD, "/system/build.prop", 0, STATX_SIZE, &x) == 0 && x.stx_size > 100);
    struct ifaddrs* i;
    CHECK(6, getifaddrs(&i) == 0 && !strcmp(i->ifa_name, "lo") && i->ifa_next && !i->ifa_next->ifa_next);
    freeifaddrs(i);
    glob_t g;
    CHECK(7, glob("/system/build.*", 0, 0, &g) == 0 && g.gl_pathc == 1 && !strcmp(g.gl_pathv[0], "/system/build.prop"));
    globfree(&g);
    CHECK(8, glob("/system/none*", 0, 0, &g) == GLOB_NOMATCH);
    struct timespec t;
    CHECK(9, timespec_get(&t, TIME_UTC) == TIME_UTC && t.tv_sec > 1600000000);
    CHECK(10, pthread_setname_np(pthread_self(), "worker") == 0 && pthread_getname_np(pthread_self(), n, 32) == 0 && !strcmp(n, "worker"));
    const prop_info* p = __system_property_find("ro.build.version.sdk");
    __system_property_read_callback(p, [](void* c, const char* n, const char* v, uint32_t) { strcpy((char*)c, v); }, n);
    CHECK(11, atoi(n) == android_get_device_api_level());
    double _Complex c = cpow(__builtin_complex(0.0, 1.0), __builtin_complex(2.0, 0.0));
    CHECK(12, fabs(__real__ c + 1) < 1e-12 && fabs(__imag__ c) < 1e-12);
    static int logged;
    __android_log_set_logger([](const struct __android_log_message* m) { logged += m->priority; });
    struct __android_log_message m = {sizeof m, 0, ANDROID_LOG_ERROR, "t", 0, 0, "x"};
    __android_log_write_log_message(&m);
    return logged == ANDROID_LOG_ERROR ? 1 : -13;
}
static int since(struct timespec a) { struct timespec b; clock_gettime(CLOCK_MONOTONIC, &b); return (b.tv_sec - a.tv_sec) * 1000 + (b.tv_nsec - a.tv_nsec) / 1000000; }
T int waits() {
    static pthread_barrier_t bar;
    static int serial;
    pthread_barrier_init(&bar, 0, 3);
    thrd_t t[2];
    for (auto& x : t) CHECK(1, thrd_create(&x, [](void*) { __atomic_add_fetch(&serial, pthread_barrier_wait(&bar) == PTHREAD_BARRIER_SERIAL_THREAD, __ATOMIC_SEQ_CST); return 3; }, 0) == thrd_success);
    int r = 0;
    __atomic_add_fetch(&serial, pthread_barrier_wait(&bar) == PTHREAD_BARRIER_SERIAL_THREAD, __ATOMIC_SEQ_CST);
    for (auto& x : t) CHECK(2, thrd_join(x, &r) == thrd_success && r == 3);
    CHECK(3, serial == 1);
    pthread_mutex_t m = PTHREAD_MUTEX_INITIALIZER;
    pthread_cond_t c = PTHREAD_COND_INITIALIZER;
    sem_t s;
    sem_init(&s, 0, 0);
    struct timespec from, to;
    clock_gettime(CLOCK_MONOTONIC, &from);
    to = from;
    to.tv_sec += 1;
    pthread_mutex_lock(&m);
    CHECK(4, pthread_cond_clockwait(&c, &m, CLOCK_MONOTONIC, &to) == ETIMEDOUT && since(from) >= 1000 && since(from) < 1100);
    to.tv_sec += 1;
    CHECK(5, sem_clockwait(&s, CLOCK_MONOTONIC, &to) == -1 && errno == ETIMEDOUT && since(from) >= 2000);
    pthread_spinlock_t l;
    pthread_spin_init(&l, 0);
    CHECK(6, pthread_spin_lock(&l) == 0 && pthread_spin_trylock(&l) == EBUSY && pthread_spin_unlock(&l) == 0);
    return 1;
}
__attribute__((tls_model("initial-exec"))) static thread_local int ie = 1000;
static thread_local char zeroed[300];
static thread_local char aligned[8] __attribute__((aligned(64))) = "al";
static thread_local int tl = 5;  // ELF TLS, which API level 29 introduced
T int elf_tls() {
    if (ie != 1000 || zeroed[299] || &zeroed[299] == (char*)&ie || (long)aligned % 64 || aligned[1] != 'l') return -1;
    zeroed[299] = 1, ie++;
    tl++;
    pthread_t t;
    void* r;
    pthread_create(&t, 0, [](void*) -> void* { return (void*)(long)(++tl + ie - 1000 + zeroed[299]); }, 0);
    pthread_join(t, &r);
    return tl * 100 + (int)(long)r;
}
