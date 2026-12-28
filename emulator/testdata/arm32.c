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
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/auxv.h>
#include <sys/mman.h>
#include <sys/stat.h>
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
    CHECK(2, dladdr((void*)linker, &d) && strcmp(d.dli_sname, "linker") == 0 && strcmp(d.dli_fname, name) == 0);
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
    CHECK(2, getauxval(AT_HWCAP2) == 0 && getauxval(AT_PHENT) == 32);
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
    CHECK(8, fstat(fd, &st) == 0 && st.st_size == 10 && S_ISREG(st.st_mode) && st.st_ino >> 32 != 0 && st.st_mtime >= 1700000000 && st.st_mtime < 1700000100);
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

// Arguments as the caller of a function outside passes them: words and pairs.
E int64_t mixed(int a, int64_t b, int c, int d, int64_t e, char f) {
    return ((((a * 10LL + b) * 10 + c) * 10 + d) * 10 + e) * 10 + f;
}

static int initialized;
__attribute__((constructor)) static void init() { initialized = 77; }
E int constructors() { return initialized == 77 ? 1 : -1; }
