// /dev/binder without a library: the version, the service manager, a service, and the
// buffers. Compiled as the others:
//   aarch64-linux-android34-clang -shared -fPIC -O1 -s -o binder.so binder.c
//   armv7a-linux-androideabi34-clang with the same options and -o binder-arm32.so
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <stdarg.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <unistd.h>
typedef uint64_t binder_size_t, binder_uintptr_t;
struct write_read { uint64_t wsize, wdone, wbuf, rsize, rdone, rbuf; };
struct transaction { uint64_t target, cookie; uint32_t code, flags; int32_t pid; uint32_t uid; uint64_t size, offsets_size, buffer, offsets; };
#define WRITE_READ 0xc0306201
#define TRANSACTION 0x40406300
#define FREE_BUFFER 0x40086303
static char text[1 << 14];
static int at;
__attribute__((format(printf, 1, 2))) static void say(const char* f, ...) {
    va_list a;
    va_start(a, f);
    at += vsnprintf(text + at, sizeof text - at, f, a);
    va_end(a);
}
#define R(x) ({ errno = 0; long r_ = (long)(x); r_ == -1 ? -(long)errno : r_; })
static int fd;
struct parcel { uint8_t b[400]; int n; };
static void i32(struct parcel* p, int32_t v) { memcpy(p->b + p->n, &v, 4), p->n += 4; }
static void s16(struct parcel* p, const char* s) {
    int n = strlen(s);
    i32(p, n);
    for (int i = 0; i <= n; i++) p->b[p->n++] = s[i], p->b[p->n++] = 0;
    p->n = (p->n + 3) & ~3;
}
// Calls, and says what comes back: the commands, and the reply's status or bytes.
static uint32_t call(uint32_t handle, uint32_t code, uint32_t flags, struct parcel* p, struct parcel* reply) {
    uint8_t w[4 + 64], r[256];
    uint32_t c = TRANSACTION;
    struct transaction t = {.target = handle, .code = code, .flags = flags, .size = p->n, .buffer = (uintptr_t)p->b};
    memcpy(w, &c, 4), memcpy(w + 4, &t, 64);
    struct write_read x = {.wsize = sizeof w, .wbuf = (uintptr_t)w, .rsize = sizeof r, .rbuf = (uintptr_t)r};
    long e = R(ioctl(fd, WRITE_READ, &x));
    say(" %ld taken %d:", e, (int)x.wdone);
    uint32_t got = 0;
    reply->n = 0;
    for (unsigned i = 0; i < x.rdone;) {
        memcpy(&c, r + i, 4);
        say(" %x", c);
        if (c == 0x80407203) {
            memcpy(&t, r + i + 4, 64);
            const uint8_t* d = (void*)(uintptr_t)t.buffer;
            memcpy(reply->b, d, t.size), reply->n = t.size;
            if (t.flags & 8) say(" status %d", *(int*)d);
            else say(" reply of %d with %d objects", (int)t.size, (int)t.offsets_size / 8);
            if (t.offsets_size) {
                uint64_t o = *(uint64_t*)(uintptr_t)t.offsets;
                uint32_t object[3];
                memcpy(object, d + o, 12);
                say(" at %d: %x", (int)o, object[0]);
                got = object[2];
            }
            uint8_t f[12];
            c = FREE_BUFFER;
            memcpy(f, &c, 4), memcpy(f + 4, &t.buffer, 8);
            struct write_read y = {.wsize = 12, .wbuf = (uintptr_t)f};
            say(" free %ld", R(ioctl(fd, WRITE_READ, &y)));
        }
        i += 4 + (c == FREE_BUFFER ? 64 : c >> 16 & 0x3fff);
    }
    return got;
}
const char* binder(const char* name, int api) {
    at = 0;
    int v = 0, one = 1;
    fd = open("/dev/binder", O_RDWR | O_CLOEXEC);
    say("version %ld", R(ioctl(fd, 0xc0046209, &v)));
    say(" %d threads %ld manager %ld odd %ld", v, R(ioctl(fd, 0x40046205, &one)), R(ioctl(fd, 0x40046207, &one)), R(ioctl(fd, 0x1234, &one)));
    say(" to write %ld", R(mmap(NULL, 8192, PROT_READ | PROT_WRITE, MAP_PRIVATE, fd, 0)));
    void* m = mmap(NULL, 1 << 20, PROT_READ, MAP_PRIVATE | MAP_NORESERVE, fd, 0);
    say(" mapped %d again %ld\n", m != MAP_FAILED, R(mmap(NULL, 4096, PROT_READ, MAP_PRIVATE, fd, 0)));
    struct parcel p = {.n = 0}, r;
    say("ping"), call(0, 0x5f504e47, 0, &p, &r);
    i32(&p, 0x42000004);
    if (api >= 29) i32(&p, -1);
    if (api >= 30) i32(&p, 0x53595354);
    s16(&p, "android.os.IServiceManager");
    struct parcel q = p;
    s16(&p, "nobody.has.it"), s16(&q, name);
    say("\nno such service"), call(0, 1, 0, &p, &r);
    say(" first %d", *(int*)r.b);
    say("\nservice");
    uint32_t h = call(0, 2, 0, &q, &r), h2 = call(0, 1, 0, &q, &r);
    say("\nhandle %u, the same %d", h, h == h2);
    p.n = 0, i32(&p, 5), i32(&p, 7);
    say("\nmethod"), call(h, 3, 0, &p, &r);
    say(" says %d", *(int*)r.b);
    say("\nanother"), call(h, 4, 0, &p, &r);
    say("\none way"), call(h, 3, 1, &p, &r);
    say("\nnot a handle"), call(77, 3, 0, &p, &r);
    say("\nof the manager"), call(0, 99, 0, &p, &r);
    say("\n");
    close(fd);
    return text;
}
