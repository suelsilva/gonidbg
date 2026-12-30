// Accesses that a device refuses: after the end of a mapped file, atomic ones that are not
// aligned, and indirect branches to where no BTI is. As a program it prints the same lines.
// Compiled with
//
//	aarch64-linux-android34-clang -shared -fPIC -O1 -s -march=armv8.2-a+rcpc -o faults.so faults.c
//	armv7a-linux-androideabi34-clang -shared -fPIC -O1 -s -o faults-arm32.so faults.c
//
// The references are of the same source as a program (-DMAIN -static): faults.txt, what is
// after the end, of Linux on x86_64, and aligned.txt, aligned-lse2.txt and aligned-arm32.txt
// of qemu-user (cortex-a76, max and max). It lets pass a store-exclusive that is not aligned and
// was going to fail anyway, which Arm does not; they are not here.
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <setjmp.h>
#include <signal.h>
#include <stdarg.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/syscall.h>
#include <unistd.h>

static char text[1 << 16];
static int at;
__attribute__((format(printf, 1, 2))) static void say(const char* f, ...) {
    va_list a;
    va_start(a, f);
    at += vsnprintf(text + at, sizeof text - at, f, a);
    va_end(a);
}
#define R(x) ({ errno = 0; long r_ = (long)(x); r_ == -1 ? -(long)errno : r_; })
static sigjmp_buf back;
static volatile uintptr_t where, base;
static volatile int code;
static void caught(int s, siginfo_t* i, void* u) {
    code = i->si_code, where = (uintptr_t)i->si_addr;
    siglongjmp(back, s);
}
// What an access does: the signal, its code, and where from base.
#define TRY(...) ({ int s_ = sigsetjmp(back, 1); if (!s_) { __VA_ARGS__; say(" ok"); } else say(" [%d %d +%lx]", s_, code, (long)(where - base)); s_; })
static void handlers(void) {
    struct sigaction a = {.sa_sigaction = caught, .sa_flags = SA_SIGINFO};
    sigaction(SIGBUS, &a, NULL), sigaction(SIGSEGV, &a, NULL), sigaction(SIGILL, &a, NULL);
}

const char* faults(const char* dir) {
    char name[200];
    at = 0;
    handlers();
    snprintf(name, 200, "%s/faults.file", dir);
    int f = open(name, O_RDWR | O_CREAT | O_TRUNC, 0600);
    write(f, "hello", 5);
    for (int kind = MAP_SHARED; kind <= MAP_PRIVATE; kind++) {
        ftruncate(f, 5);
        volatile char* m = mmap(NULL, 5 * 4096, PROT_READ | PROT_WRITE, kind, f, 0);
        base = (uintptr_t)m;
        say("kind %d: in it", kind), TRY(m[4]), TRY(m[5]), TRY(m[4095]);
        say(" after"), TRY(m[4096]), TRY(m[8192] = 1), TRY(m[5 * 4096 - 1]);
        say("\ncalls %ld", R(write(f, (void*)(m + 4096), 1)));
        say(" %ld %ld", R(pread(f, (void*)(m + 8192), 4, 0)), R(syscall(__NR_uname, m + 3900)));
        ftruncate(f, 5000);
        say("\ngrown"), TRY(m[4096]), TRY(m[4999]), TRY(m[8191]), TRY(m[8192]);
        pwrite(f, "x", 1, 12288);
        say(" written"), TRY(m[8192]), TRY(m[12288]), TRY(m[16384]);
        say(" says %d", m[12288]);
        m[8192] = 7;
        ftruncate(f, 4097);
        say("\ncut"), TRY(m[4096]), TRY(m[8192]), TRY(m[12288] = 1);
        ftruncate(f, 5 * 4096);
        say(" again %d", m[8192]);
        mprotect((void*)m, 4096, PROT_NONE);
        ftruncate(f, 0);
        say(" none left"), TRY(m[0]), TRY(m[4096]);
        say(" protect %ld", R(mprotect((void*)m, 8192, PROT_READ))), TRY(m[0]);
        munmap((void*)m, 5 * 4096);
        say(" unmapped"), TRY(m[0]);
        say("\n");
        write(f, "hello", 5);
    }
    ftruncate(f, 100);
    int g = open(name, O_RDONLY);
    volatile char* m = mmap(NULL, 3 * 4096, PROT_READ, MAP_PRIVATE, g, 0);
    base = (uintptr_t)m;
    say("only to read"), TRY(m[99]), TRY(m[4096]);
    munmap((void*)m, 3 * 4096);
    m = mmap(NULL, 2 * 4096, PROT_READ, MAP_PRIVATE, g, 8192);
    base = (uintptr_t)m;
    say(" all of it after"), TRY(m[0]), TRY(m[4096]);
    close(f), close(g), unlink(name);
    say(" unlinked"), TRY(m[0]);
    m = mmap(NULL, 8192, PROT_READ | PROT_WRITE, MAP_PRIVATE, open("/dev/zero", O_RDWR), 0);
    base = (uintptr_t)m;
    say(" zeros"), TRY(m[4096] = 1);
    say("\nmprotect %ld %ld %ld %ld\n", R(mprotect((void*)(m + 1), 1, PROT_READ)), R(mprotect((void*)m, 0, PROT_READ)), R(mprotect((void*)m, 1, 0x400)), R(mprotect((void*)0x10000, 4096, PROT_READ)));
    return text;
}

static char room[64] __attribute__((aligned(64)));
#define EACH(n, ...) for (int o = 0; o < 20; o++) { char* p = room + o; base = (uintptr_t)room; (void)p; int s_ = sigsetjmp(back, 1); if (!s_) { __VA_ARGS__; say("."); } else say("%c", s_ == SIGBUS && code == 1 && where == (uintptr_t)p ? 'b' : '?'); }

#if __aarch64__
#define A(name, ...) say("%-8s ", name); EACH(0, long x = 0, y = 0; int w = 0; __asm__ volatile(__VA_ARGS__ : "+r"(x), "+r"(y), "+r"(w) : "r"(p) : "memory", "cc")); say("\n");
const char* aligned(void) {
    at = 0;
    handlers();
    A("ldr", "ldr %0, [%3]") A("ldp", "ldp %0, %1, [%3]") A("ldar", "ldar %0, [%3]") A("ldarh", "ldarh %w0, [%3]") A("ldar w", "ldar %w0, [%3]") A("stlr", "stlr %0, [%3]") A("stlrh", "stlrh %w0, [%3]")
    A("ldxr", "ldxr %0, [%3]") A("ldxrb", "ldxrb %w0, [%3]") A("ldaxr w", "ldaxr %w0, [%3]") A("ldxp", "ldxp %0, %1, [%3]") A("ldxp w", "ldxp %w0, %w1, [%3]")
    A("cas", "cas %0, %1, [%3]") A("cas w", "casal %w0, %w1, [%3]") A("ldadd", "ldadd %0, %1, [%3]") A("ldaddh", "ldaddh %w0, %w1, [%3]") A("swp", "swp %0, %1, [%3]") A("ldapr", "ldapr %0, [%3]")
    say("casp     ");
    EACH(0, register long a __asm__("x0") = 0; register long b __asm__("x1") = 0; register long c __asm__("x2") = 0; register long d __asm__("x3") = 0; __asm__ volatile("casp x0, x1, x2, x3, [%4]" : "+r"(a), "+r"(b), "+r"(c), "+r"(d) : "r"(p) : "memory"));
    say("\n");
    return text;
}

// ---- where a branch may land
#define BTI_C 0xd503245f
#define BTI_J 0xd503249f
#define BTI_JC 0xd50324df
#define BTI 0xd503241f
#define PACIASP 0xd503233f
#define NOP 0xd503201f
#define RET 0xd65f03c0
#define AUTIASP 0xd50323bf
const char* landing(int bti) {
    at = 0;
    handlers();
    uint32_t* m = mmap(NULL, 8192, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
    uint32_t first[] = {BTI_C, BTI_J, BTI_JC, BTI, PACIASP, NOP, 0xd4200000};
    const char* names[] = {"c", "j", "jc", "none", "paciasp", "nop", "brk"};
    for (int i = 0; i < 7; i++) m[4 * i] = first[i], m[4 * i + 1] = i == 4 ? AUTIASP : NOP, m[4 * i + 2] = RET;
    // From a guarded page: BR X2 and BR X16, with the way back in X30.
    m[100] = BTI_C, m[101] = 0xd61f0040;
    m[104] = BTI_C, m[105] = 0xd61f0200;
    __builtin___clear_cache((char*)m, (char*)m + 8192);
    say("protect %ld\n", R(mprotect(m, 8192, PROT_READ | PROT_EXEC | (bti ? 0x10 : 0))));
    struct sigaction a = {.sa_sigaction = caught, .sa_flags = SA_SIGINFO};
    sigaction(SIGTRAP, &a, NULL);
    for (int i = 0; i < 7; i++) {
        uint32_t* to = m + 4 * i;
        base = (uintptr_t)m;
        say("%-8s blr", names[i]), TRY(__asm__ volatile("blr %0" ::"r"(to) : "x30", "memory"));
        say(" br"), TRY(__asm__ volatile("adr x30, 1f\n br %0\n 1:" ::"r"(to) : "x30", "memory"));
        say(" br x16"), TRY(__asm__ volatile("mov x16, %0\n adr x30, 1f\n br x16\n 1:" ::"r"(to) : "x16", "x30", "memory"));
        say(" from inside"), TRY(__asm__ volatile("mov x2, %0\n blr %1" ::"r"(to), "r"(m + 100) : "x2", "x30", "memory"));
        say(" by x16"), TRY(__asm__ volatile("mov x16, %0\n blr %1" ::"r"(to), "r"(m + 104) : "x16", "x30", "memory"));
        say(" ret"), TRY(__asm__ volatile("mov x9, %0\n adr x30, 1f\n ret x9\n 1:" ::"r"(to) : "x9", "x30", "memory"));
        say("\n");
    }
    munmap(m, 8192);
    return text;
}
#elif __arm__
#define A(name, ...) say("%-10s ", name); EACH(0, register int x __asm__("r2") = 0; register int y __asm__("r3") = 0; int w = 0; __asm__ volatile(".arch_extension mp\n .fpu neon\n" __VA_ARGS__ : "+r"(x), "+r"(y), "+r"(w) : "r"(p) : "memory", "cc", "d0", "d1", "d2", "d3")); say("\n");
const char* aligned(void) {
    at = 0;
    handlers();
    A("ldr", "ldr %0, [%3]") A("ldrh", "ldrh %0, [%3]") A("ldrd", "ldrd %0, %1, [%3]") A("strd", "strd %0, %1, [%3]") A("ldm", "ldm %3, {r2, r3}") A("stm", "stm %3, {r2, r3}") A("ldm 1", "ldm %3, {r2}")
    A("ldrex", "ldrex %0, [%3]") A("ldrexh", "ldrexh %0, [%3]") A("ldrexd", "ldrexd %0, %1, [%3]")
    A("vldr d", "vldr d0, [%3]") A("vldr s", "vldr s0, [%3]") A("vstr d", "vstr d0, [%3]") A("vldm", "vldm %3, {d0, d1}") A("vstm", "vstm %3, {s0}")
    A("vld1", "vld1.8 {d0}, [%3]") A("vld1:64", "vld1.8 {d0}, [%3:64]") A("vld1:128", "vld1.32 {d0, d1}, [%3:128]") A("vst1:64", "vst1.8 {d0}, [%3:64]") A("vld1 lane", "vld1.32 {d0[1]}, [%3]") A("lane:32", "vld1.32 {d0[1]}, [%3:32]") A("lane:16", "vld1.16 {d0[1]}, [%3:16]")
    A("vld2 lane", "vld2.16 {d0[1], d1[1]}, [%3:32]") A("vld4 lane", "vld4.32 {d0[0], d1[0], d2[0], d3[0]}, [%3:128]") A("vld4 l64", "vld4.32 {d0[0], d1[0], d2[0], d3[0]}, [%3:64]") A("all", "vld1.32 {d0[]}, [%3:32]") A("all 2", "vld2.32 {d0[], d1[]}, [%3:64]")
    A("all 4", "vld4.8 {d0[], d1[], d2[], d3[]}, [%3:32]") A("all 4:128", "vld4.32 {d0[], d1[], d2[], d3[]}, [%3:128]")
    return text;
}
#endif

#ifdef MAIN
int main(int n, char** v) {
#if __aarch64__ || __arm__
    if (n > 1 && !strcmp(v[1], "aligned")) return fputs(aligned(), stdout) < 0;
#endif
#if __aarch64__
    if (n > 1 && !strcmp(v[1], "landing")) return fputs(landing(1), stdout) < 0;
#endif
    return fputs(faults("/tmp"), stdout) < 0;
}
#endif
