// Mappings with MAP_SHARED: what one address, the other, read and write see of a file.
// As a program it prints the same lines on Linux. Compiled with
//
//	aarch64-linux-android30-clang -shared -fPIC -O1 -o mappings.so mappings.c
//	armv7a-linux-androideabi30-clang with the same options and -o mappings-arm32.so
//
// and, for the reference (mappings.txt: Linux 7.0, x86_64), cc -DMAIN.
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#ifndef MAIN
#include <linux/ashmem.h>
#endif
#include <stdarg.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <sys/uio.h>
#include <unistd.h>

static char text[1 << 16];
static int at;
__attribute__((format(printf, 1, 2))) static void say(const char* f, ...) {
    va_list a;
    va_start(a, f);
    at += vsnprintf(text + at, sizeof text - at, f, a);
    va_end(a);
}

// The compiler takes two addresses for two places: this makes it finish what it has.
#define SEEN __asm__ volatile("" ::: "memory")

enum { P = 4096, RW = PROT_READ | PROT_WRITE };
static char* map(int fd, size_t len, int prot, int flags, off_t off) {
    char* p = mmap(NULL, len, prot, flags, fd, off);
    return p == MAP_FAILED ? NULL : p;
}
static int memfd(const char* name, off_t size) {
    int fd = syscall(__NR_memfd_create, name, 0);
    ftruncate(fd, size);
    return fd;
}

// The line of /proc/self/maps that has p, without what changes from one run to another.
static const char* line_of(void* p) {
    static char out[512];
    FILE* f = fopen("/proc/self/maps", "r");
    char line[1024];
    out[0] = 0;
    while (f && fgets(line, sizeof line, f)) {
        unsigned long lo, hi, off;
        char perms[8], path[512] = "";
        int n = 0;
        if (sscanf(line, "%lx-%lx %7s %lx %*s %*s%n", &lo, &hi, perms, &off, &n) < 4 || (uintptr_t)p < lo || (uintptr_t)p >= hi) continue;
        sscanf(line + n, " %511[^\n]", path);
        snprintf(out, sizeof out, "%s +%lx %s", perms, off + ((uintptr_t)p - lo), path);
        break;
    }
    if (f) fclose(f);
    return out;
}

// A function that returns n, written through one address and run at another.
static void put_code(void* p, int n) {
#if defined(__aarch64__)
    uint32_t code[] = {0x52800000u | (uint32_t)n << 5, 0xd65f03c0};
#elif defined(__arm__)
    uint32_t code[] = {0xe3000000u | (uint32_t)n, 0xe12fff1e};
#else
    uint8_t code[] = {0xb8, (uint8_t)n, 0, 0, 0, 0xc3};
#endif
    memcpy(p, code, sizeof code);
    __builtin___clear_cache(p, (char*)p + sizeof code);
}

static void views(void) {
    int fd = memfd("views", 3 * P);
    char *a = map(fd, 3 * P, RW, MAP_SHARED, 0), *b = map(fd, 2 * P, PROT_READ, MAP_SHARED, P), *c = map(fd, 3 * P, RW, MAP_PRIVATE, 0);
    char got[16] = "";
    a[P + 5] = 'x';
    say("a store: %c at the other, %c in private\n", b[5], c[P + 5] ? c[P + 5] : '0');
    c[P + 5] = 'p';
    a[P + 5] = 'y'; SEEN;
    say("private after its own: %c, shared %c\n", c[P + 5], b[5]);
    pread(fd, got, 1, P + 5), say("read: %s\n", got);
    pwrite(fd, "hello", 5, 2 * P - 2);
    say("write: %.5s %.5s\n", a + 2 * P - 2, b + P - 2);
    struct iovec v[2] = {{"ab", 2}, {"cd", 2}};
    lseek(fd, 0, SEEK_SET), writev(fd, v, 2), say("writev: %.4s\n", a);
    int fd2 = dup(fd);
    char* d = map(fd2, P, RW, MAP_SHARED, 0);
    close(fd2), close(fd);
    d[1] = 'Z';
    say("with every descriptor closed: %.4s\n", a);
    munmap(a, 3 * P);
    d[2] = 'Y';
    say("without the first: %.4s %c\n", d, b[5]);
    say("maps: %s", line_of(b)), say("; %s\n", line_of(c));
    munmap(b, 2 * P), munmap(c, 3 * P), munmap(d, P);
}

static void code(void) {
    int fd = memfd("jit", P);
    char *w = map(fd, P, RW, MAP_SHARED, 0), *x = map(fd, P, PROT_READ | PROT_EXEC, MAP_SHARED, 0);
    int (*f)(void) = (int (*)(void))x;
    put_code(w, 11);
    int first = f(), second;
    put_code(w, 22), __builtin___clear_cache(x, x + 16);
    second = f();
    say("code: %d, then %d", first, second);
    for (int i = 30; i < 40; i++) put_code(w, i), __builtin___clear_cache(x, x + 16), second += f();
    say(", in all %d\n", second);
    int loops = 0; // in turns, so that the caches of both are warm
    for (int i = 0; i < 300; i++) w[64 + i % 8] = i, put_code(w, i % 200), __builtin___clear_cache(x, x + 16), loops += f() == i % 200 && x[64 + i % 8] == (char)i;
    say("in turns: %d\n", loops);
    say("maps: %s", line_of(w)), say("; %s\n", line_of(x));
    munmap(w, P), munmap(x, P), close(fd);
}

static void sizes(void) {
    int fd = memfd("sizes", 100);
    char* a = map(fd, 2 * P, RW, MAP_SHARED, 0);
    struct stat s;
    char got[8] = "";
    a[50] = 'i', a[200] = 'o';
    fstat(fd, &s), say("size %d, read %d", (int)s.st_size, (int)pread(fd, got, 8, 96));
    say(", inside %d", (int)pread(fd, got, 1, 50)), say(" %c\n", got[0]);
    ftruncate(fd, P + 10);
    a[P + 1] = 'n';
    say("grown: %d", (int)pread(fd, got, 1, P + 1)), say(" %c\n", got[0]);
    ftruncate(fd, 20);
    ftruncate(fd, P);
    say("cut and grown: %d %d\n", a[50], a[19]);
    munmap(a, 2 * P), close(fd);

    fd = memfd("wrong", P);
    say("not of a page: %d", map(fd, P, RW, MAP_SHARED, 100) ? 0 : errno == EINVAL);
    char path[64];
    snprintf(path, sizeof path, "/proc/self/fd/%d", fd);
    close(fd), say("\n");
}

static void files(const char* dir) {
    char one[200], two[200], got[16] = "";
    char sub[200], renamed[200], in[220];
    snprintf(one, sizeof one, "%s/map-one", dir), snprintf(two, sizeof two, "%s/map-two", dir);
    unlink(one), unlink(two);
    int fd = open(one, O_RDWR | O_CREAT | O_TRUNC, 0600), rd;
    ftruncate(fd, 2 * P);
    char* a = map(fd, 2 * P, RW, MAP_SHARED, 0);
    close(fd);
    strcpy(a, "kept");
    rd = open(one, O_RDONLY);
    read(rd, got, 4), say("a file: %s\n", got);
    say("read only: shared to write %d, to read %d, private %d", map(rd, P, RW, MAP_SHARED, 0) ? 0 : errno, map(rd, P, PROT_READ, MAP_SHARED, 0) != NULL, map(rd, P, RW, MAP_PRIVATE, 0) != NULL);
    char* r = map(rd, P, PROT_READ, MAP_SHARED, 0);
    say(", and mprotect %d %d\n", mprotect(r, P, RW) ? errno : 0, mprotect(r, P, PROT_NONE) ? errno : 0);
    mprotect(r, P, PROT_READ);
    rename(one, two);
    strcpy(a, "moved");
    fd = open(two, O_RDWR);
    char* b = map(fd, P, RW, MAP_SHARED, 0);
    say("renamed: %s %s\n", b, r);
    unlink(two);
    strcpy(b, "gone");
    say("unlinked: %s %s", a, r);
    pread(rd, got, 5, 0), say(" %s\n", got);
    close(rd), close(fd);
    fd = open(two, O_RDWR | O_CREAT, 0600);
    write(fd, "other", 5);
    say("another of the name: %s\n", a);
    munmap(a, 2 * P), munmap(b, P), munmap(r, P);
    char* c = map(fd, P, RW, MAP_SHARED, 0);
    strcpy(c, "after");
    munmap(c, P);
    pread(fd, got, 5, 0), say("after munmap: %s\n", got);
    close(fd);
    fd = open(two, O_RDWR | O_TRUNC);
    say("emptied: %d\n", (int)read(fd, got, 5));
    close(fd), unlink(two);
    fd = open(two, O_WRONLY | O_CREAT, 0600);
    ftruncate(fd, P);
    say("only to write: %d %d\n", map(fd, P, PROT_WRITE, MAP_SHARED, 0) ? 0 : errno, map(fd, P, PROT_READ, MAP_PRIVATE, 0) ? 0 : errno);
    close(fd), unlink(two);

    fd = open(one, O_RDWR | O_CREAT, 0600);
    ftruncate(fd, P);
    a = map(fd, P, RW, MAP_SHARED, 0);
    strcpy(a, "full");
    close(open(one, O_RDWR | O_TRUNC));
    ftruncate(fd, P);
    say("emptied while mapped: %d\n", a[0]);
    munmap(a, P), close(fd), unlink(one);
    snprintf(sub, sizeof sub, "%s/map-dir", dir), snprintf(renamed, sizeof renamed, "%s/map-moved", dir), snprintf(in, sizeof in, "%s/file", sub);
    mkdir(sub, 0700);
    fd = open(in, O_RDWR | O_CREAT, 0600);
    ftruncate(fd, P);
    a = map(fd, P, RW, MAP_SHARED, 0);
    close(fd);
    rename(sub, renamed);
    strcpy(a, "there");
    snprintf(in, sizeof in, "%s/file", renamed);
    fd = open(in, O_RDONLY);
    read(fd, got, 5), say("in a directory with another name: %.5s\n", got);
    munmap(a, P), close(fd), unlink(in), rmdir(renamed);
}

static void moves(void) {
    int fd = memfd("moves", 4 * P);
    char *a = map(fd, 2 * P, RW, MAP_SHARED, P), *b = map(fd, 4 * P, RW, MAP_SHARED, 0);
    a[0] = 'a', a[P] = 'b';
    char* c = mremap(a, 2 * P, 3 * P, MREMAP_MAYMOVE);
    b[P] = 'A', c[P] = 'B', b[3 * P] = 'C';
    say("mremap: %c%c%c %c\n", c[0], c[P], c[2 * P], b[2 * P]);
    char* d = mremap(c, 0, 2 * P, MREMAP_MAYMOVE);
    say("a second one: %d", d != MAP_FAILED && d != c);
    d[1] = '2';
    say(" %c %c\n", c[1], b[P + 1]);
    char *s = map(-1, 2 * P, RW, MAP_SHARED | MAP_ANONYMOUS, 0), *s2 = mremap(s, 0, 2 * P, MREMAP_MAYMOVE);
    s[P] = 's';
    say("of no file: %c", s2 == MAP_FAILED ? '-' : s2[P]);
    s2[3] = 't', say(" %c\n", s[3]);
    char* q = map(-1, P, RW, MAP_PRIVATE | MAP_ANONYMOUS, 0);
    say("private: %d\n", mremap(q, 0, P, MREMAP_MAYMOVE) == MAP_FAILED ? errno : 0);
    munmap(c + P, P); // a hole
    b[P] = '1', b[3 * P] = '3';
    say("around a hole: %c%c, %s\n", c[0], c[2 * P], line_of(c + 2 * P));
    char* part = mremap(b + 3 * P, 0, P, MREMAP_MAYMOVE);
    say("a part: %c, %s; without leave to move: %d\n", part[0], line_of(part), mremap(b, 0, P, 0) == MAP_FAILED ? errno : 0);
    char* over = mmap(b + P, P, RW, MAP_SHARED | MAP_FIXED, fd, 0); // the first page twice, side by side
    b[7] = '7'; SEEN;
    say("fixed: %d %c\n", over == b + P, b[P + 7]);
    memcpy(b + 10, "0123456789", 10); SEEN;
    for (int i = 0; i < 6; i++) ((volatile char*)b)[P + 12 + i] = ((volatile char*)b)[10 + i]; // the same bytes, at the other address
    say("copied over itself: %.10s\n", b + 10);
    close(fd);
}

static const char* go(const char* dir) {
    at = 0;
    views(), code(), sizes(), files(dir), moves();
    return text;
}
const char* mappings(void) { return go("/data/local/tmp"); }

#ifndef MAIN
// For the emulator alone: a page at two addresses, while there is a snapshot.
static char *one, *two;
int two_views(void) {
    int fd = memfd("snap", P);
    one = map(fd, P, RW, MAP_SHARED, 0), two = map(fd, P, PROT_READ | PROT_EXEC, MAP_SHARED, 0);
    close(fd);
    put_code(one, 5);
    return ((int (*)(void))two)();
}
int change(int n) {
    put_code(one, n);
    return ((int (*)(void))two)();
}
int same(void) { return memcmp(one, two, P) == 0 ? ((int (*)(void))two)() : -1; }
int drop(void) { return munmap(one, P); }

// A file that is mapped only while it is written to.
static int file = -1;
int poke(int c) {
    if (file < 0) file = memfd("file", P);
    char* p = map(file, P, RW, MAP_SHARED, 0);
    p[0] = c;
    return munmap(p, P);
}
int peek(void) {
    char c = 0;
    pread(file, &c, 1, 0);
    return c;
}
// And one that stays mapped.
static char* held;
int hold(void) { return (held = map(file, P, RW, MAP_SHARED, 0)) != NULL; }
int let_go(void) { return munmap(held, P); }
int put(int c) {
    held[0] = c;
    return peek();
}
// The same with a region of ashmem, which only has a size.
int region(void) {
    int fd = open("/dev/ashmem", O_RDWR);
    ioctl(fd, ASHMEM_SET_SIZE, P);
    char* p = map(fd, P, RW, MAP_SHARED, 0);
    p[9] = 'r';
    munmap(p, P);
    p = map(fd, P, PROT_READ, MAP_SHARED, 0);
    say("%c", p[9]);
    return p[9];
}

#else
int main(void) { fputs(go("/tmp"), stdout); }
#endif
