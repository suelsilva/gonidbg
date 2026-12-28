// Test library for what the guest asks of the system: signals, waiting, clocks,
// device data and the Java side. Each function answers for one behaviour, so that
// a test can name what is wrong.
//
// Build (the prebuilts are device.so and device-arm32.so), with the NDK's compiler:
//   aarch64-linux-android24-clang++ -x c++ -shared -fPIC -O1 -fno-builtin -static-libstdc++ -s -o device.so device.c
//   armv7a-linux-androideabi24-clang++ -mthumb with the same options and -o device-arm32.so
#include <dirent.h>
#include <elf.h>
#include <errno.h>
#include <fcntl.h>
#include <jni.h>
#include <link.h>
#include <math.h>
#include <poll.h>
#include <pthread.h>
#include <setjmp.h>
#include <signal.h>
#include <stdlib.h>
#include <string.h>
#include <sys/auxv.h>
#include <sys/epoll.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <sys/prctl.h>
#include <sys/select.h>
#include <sys/syscall.h>
#include <sys/system_properties.h>
#include <sys/time.h>
#include <time.h>
#include <ucontext.h>
#include <unistd.h>

#define T extern "C" __attribute__((visibility("default")))
static volatile int hits, last;
static volatile long where;
static sigjmp_buf out;

static void install(int sig, void (*fn)(int, siginfo_t*, void*), int flags) {
    struct sigaction a = {};
    a.sa_sigaction = fn;
    a.sa_flags = SA_SIGINFO | flags;
    sigaction(sig, &a, 0);
}
// next moves the interrupted code past the current instruction.
static void next(void* c) {
#ifdef __arm__
    mcontext_t& m = ((ucontext_t*)c)->uc_mcontext;
    bool narrow = m.arm_cpsr & 0x20 && *(unsigned short*)m.arm_pc >> 11 < 0x1d;
    m.arm_pc += narrow ? 2 : 4;
    unsigned it = m.arm_cpsr >> 25 & 3 | m.arm_cpsr >> 8 & 0xfc;  // and past its place in an IT block
    it = it & 7 ? it & 0xe0 | it << 1 & 0x1f : 0;
    m.arm_cpsr = m.arm_cpsr & ~0x0600fc00 | (it & 3) << 25 | (it & 0xfc) << 8;
#else
    ((ucontext_t*)c)->uc_mcontext.pc += 4;
#endif
}
static void count(int s, siginfo_t* i, void* c) {
    hits++, last = s * 1000 + i->si_code + 100;
    if (i->si_code <= 0 && (i->si_pid != getpid() || i->si_uid != getuid())) last = -2;
#ifdef __arm__
    if (((ucontext_t*)c)->uc_mcontext.arm_pc & 1) last = -3;  // the mode is in the CPSR
#endif
}
static void leave(int, siginfo_t* i, void*) { where = (long)i->si_addr; siglongjmp(out, 1); }
static void skip(int, siginfo_t* i, void* c) {  // continue after the faulting instruction
    where = (long)i->si_addr;
    next(c);
#ifdef __arm__
    ((ucontext_t*)c)->uc_mcontext.arm_r0 = 77;
#else
    ((ucontext_t*)c)->uc_mcontext.regs[0] = 77;
#endif
}

T int sig_action_old() {
    install(SIGUSR1, count, 0);
    struct sigaction o = {};
    sigaction(SIGUSR1, 0, &o);
    return o.sa_sigaction == count && (o.sa_flags & SA_SIGINFO);
}
T int sig_raise() { install(SIGUSR1, count, 0); hits = 0; int r = raise(SIGUSR1); return hits == 1 && r == 0 ? last : -1; }
T int sig_inline() {  // from a system call that is not in libc, which has them all in ARM code
    install(SIGUSR1, count, 0);
    hits = 0;
#ifdef __arm__
    register int r0 __asm__("r0") = getpid(), r1 __asm__("r1") = SIGUSR1;
    __asm__ volatile("mov r4, r7\n mov r7, #37\n svc #0\n mov r7, r4" : "+r"(r0) : "r"(r1) : "r4", "memory");
#else
    register long x0 __asm__("x0") = getpid(), x1 __asm__("x1") = SIGUSR1, x8 __asm__("x8") = 129;
    __asm__ volatile("svc #0" : "+r"(x0) : "r"(x1), "r"(x8) : "memory");
#endif
    return hits == 1 ? last : -1;
}
T int sig_kill() { install(SIGUSR2, count, 0); hits = 0; kill(getpid(), SIGUSR2); return hits == 1 ? last : -1; }
T int sig_blocked() {
    install(SIGUSR1, count, 0);
    sigset_t s, p, old;
    memset(&old, 0xAA, sizeof old);
    sigemptyset(&s), sigaddset(&s, SIGUSR1);
    sigprocmask(SIG_BLOCK, &s, 0);
    hits = 0;
    raise(SIGUSR1);
    if (hits) return -1;
    sigpending(&p);
    if (!sigismember(&p, SIGUSR1)) return -2;
    sigprocmask(SIG_UNBLOCK, &s, &old);
    return sigismember(&old, SIGUSR1) && !sigismember(&old, SIGUSR2) ? hits : -3;
}
T int sig_ignore() { signal(SIGUSR1, SIG_IGN); return raise(SIGUSR1); }
T int sig_default() { signal(SIGTERM, SIG_DFL); raise(SIGTERM); return 1; }
T int sig_errors() { return kill(getpid(), 0) == 0 && kill(1, 0) == -1 && errno == ESRCH && kill(getpid(), 99) == -1 && errno == EINVAL; }
T long segv_longjmp(long* bad) {
    install(SIGSEGV, leave, 0);
    for (int i = 0; i < 3; i++)
        if (!sigsetjmp(out, 1)) return *(volatile long*)bad;
    return where;
}
T long segv_skip(long* bad) {
    install(SIGSEGV, skip, 0);
#ifdef __arm__
    register long x0 __asm__("r0") = 0, x1 __asm__("r1") = (long)bad;
    __asm__ volatile("ldr r0, [r1]" : "+r"(x0) : "r"(x1) : "memory");
#else
    register long x0 __asm__("x0") = 0, x1 __asm__("x1") = (long)bad;
    __asm__ volatile("ldr x0, [x1]" : "+r"(x0) : "r"(x1) : "memory");
#endif
    return x0;
}
T int trap_skip() {
    install(SIGTRAP, skip, 0);
#ifdef __arm__
    register long x0 __asm__("r0") = 0;
    __asm__ volatile("bkpt #0" : "+r"(x0) : : "memory");
#else
    register long x0 __asm__("x0") = 0;
    __asm__ volatile("brk #0" : "+r"(x0) : : "memory");
#endif
    return x0;
}
T int ill_skip() {
    install(SIGILL, skip, 0);
#ifdef __arm__
    register long x0 __asm__("r0") = 0;
    __asm__ volatile("udf #0" : "+r"(x0) : : "memory");
#else
    register long x0 __asm__("x0") = 0;
    __asm__ volatile("udf #0" : "+r"(x0) : : "memory");
#endif
    return x0;
}
T double sig_keeps_fp(double v) {  // a handler may not disturb the interrupted registers
    install(SIGUSR1, count, 0);
    double a = v * 3, b = sqrt(v);
    raise(SIGUSR1);
    return a + b;
}
static void trash(int, siginfo_t*, void* c) {
    next(c);
#ifdef __arm__
    __asm__ volatile("movs r3, #1\n vmov.i8 q0, #0xff\n vmov.i8 q10, #0xff" : : : "cc", "r3", "q0", "q10");
#else
    __asm__ volatile("mov x9, #1\n cmp x9, #0\n movi v0.16b, #0xff\n movi v20.16b, #0xff" : : : "cc", "x9", "v0", "v20");
#endif
}
T int sig_keeps_state(long* bad) {  // flags and vector registers across a handler that overwrites them
    install(SIGSEGV, trash, 0);
#ifdef __arm__
    // The fault is inside an IT block, in Thumb code: the rest of it has to run.
    int all, hi;
    __asm__ volatile("vmov.i8 q10, #7\n mov %0, #0\n cmp %0, %0\n itttt eq\n addeq %0, %0, #1\n ldreq r3, [%2]\n addeq %0, %0, #2\n addeq %0, %0, #4\n"
                     "it eq\n addeq %0, %0, #8\n vmov.32 %1, d21[1]"
                     : "=&r"(all), "=&r"(hi) : "r"(bad) : "r3", "q0", "q10", "cc", "memory");
    return all == 15 && hi == 0x07070707;
#else
    long eq, hi;
    __asm__ volatile("movi v20.16b, #7\n cmp xzr, xzr\n ldr x9, [%2]\n cset %0, eq\n mov %1, v20.d[1]"
                     : "=&r"(eq), "=&r"(hi) : "r"(bad) : "x9", "v0", "v20", "cc", "memory");
    return eq == 1 && hi == 0x0707070707070707;
#endif
}
// What a handler changes in the interrupted code: LR, SP, the flags and the mask.
static void change(int, siginfo_t*, void* c) {
    ucontext_t* u = (ucontext_t*)c;
    next(c);
    sigaddset(&u->uc_sigmask, SIGUSR2);
#ifdef __arm__
    u->uc_mcontext.arm_lr = 0x1234, u->uc_mcontext.arm_sp -= 64, u->uc_mcontext.arm_cpsr ^= 1u << 30;
#else
    u->uc_mcontext.regs[30] = 0x1234, u->uc_mcontext.sp -= 64, u->uc_mcontext.pstate ^= 1u << 30;
#endif
}
T int sig_changes(long* bad) {
    install(SIGSEGV, change, 0);
    long lr, moved, equal;
#ifdef __arm__
    __asm__ volatile("mov r4, sp\n movs r3, #1\n ldr r3, [%3]\n ite eq\n moveq %2, #1\n movne %2, #0\n mov r3, sp\n sub %1, r4, r3\n mov sp, r4\n mov %0, lr"
                     : "=&r"(lr), "=&r"(moved), "=&r"(equal) : "r"(bad) : "r3", "r4", "lr", "cc", "memory");
#else
    __asm__ volatile("mov x19, sp\n mov x9, #1\n cmp x9, #0\n ldr x9, [%3]\n cset %2, eq\n mov x9, sp\n sub %1, x19, x9\n mov sp, x19\n mov %0, x30"
                     : "=&r"(lr), "=&r"(moved), "=&r"(equal) : "r"(bad) : "x9", "x19", "x30", "cc", "memory");
#endif
    sigset_t s;
    sigprocmask(SIG_SETMASK, 0, &s);
    int blocked = sigismember(&s, SIGUSR2);
    sigemptyset(&s);
    sigprocmask(SIG_SETMASK, &s, 0);
    return lr != 0x1234 ? -1 : moved != 64 ? -2 : equal != 1 ? -3 : blocked != 1 ? -4 : 1;
}
// What a handler is told of the interrupted code.
static struct { unsigned long sp, pc, reg; unsigned long long vec; int ok; } told;
static void look(int, siginfo_t*, void* c) {
    ucontext_t* u = (ucontext_t*)c;
#ifdef __arm__
    told.sp = u->uc_mcontext.arm_sp, told.pc = u->uc_mcontext.arm_pc, told.reg = u->uc_mcontext.arm_r4;
    unsigned* v = (unsigned*)u->uc_regspace;
    told.ok = v[0] == 0x56465001 && v[1] == 288;
    memcpy(&told.vec, v + 2 + 2 * 21, 8);
#else
    told.sp = u->uc_mcontext.sp, told.pc = u->uc_mcontext.pc, told.reg = u->uc_mcontext.regs[19];
    struct fpsimd_context* f = (struct fpsimd_context*)u->uc_mcontext.__reserved;
    told.ok = f->head.magic == FPSIMD_MAGIC && *(unsigned long*)__builtin_frame_address(1) == u->uc_mcontext.regs[29];  // the caller, for unwinders
    told.vec = (unsigned long long)f->vregs[20];
#endif
    told.ok += sigismember(&u->uc_sigmask, SIGUSR2) && !sigismember(&u->uc_sigmask, SIGUSR1) ? 2 : 0;
    next(c);
}
T int sig_told(long* bad) {
    install(SIGSEGV, look, 0);
    sigset_t s;
    sigemptyset(&s), sigaddset(&s, SIGUSR2);
    sigprocmask(SIG_BLOCK, &s, 0);
    unsigned long sp, pc;
#ifdef __arm__
    __asm__ volatile("vmov.i8 d21, #0x5a\n mov r4, #0x1234\n mov %0, sp\n adr %1, 1f\n .balign 4\n 1: ldr r3, [%2]"
                     : "=&r"(sp), "=&r"(pc) : "r"(bad) : "r3", "r4", "d21", "memory");
#else
    __asm__ volatile("movi v20.16b, #0x5a\n mov x19, #0x1234\n mov %0, sp\n adr %1, 1f\n 1: ldr x9, [%2]"
                     : "=&r"(sp), "=&r"(pc) : "r"(bad) : "x9", "x19", "v20", "memory");
#endif
    sigprocmask(SIG_UNBLOCK, &s, 0);
    return told.ok == 3 && told.sp == sp && told.pc == (pc & ~1ul) && told.reg == 0x1234 && told.vec == 0x5a5a5a5a5a5a5a5aull ? 1 : -told.ok - 1;
}
static volatile int depth, deepest;
static void again(int s, siginfo_t*, void*) {
    if (++depth > deepest) deepest = depth;
    if (++hits < 3) raise(s);
    depth--;
}
T int sig_nesting(int flags) {  // how deep a handler that raises its own signal gets
    install(SIGUSR1, again, flags);
    hits = depth = deepest = 0;
    raise(SIGUSR1);
    return hits * 10 + deepest;
}
T int sig_resethand() {
    install(SIGURG, count, SA_RESETHAND);  // ignored by default
    hits = 0;
    raise(SIGURG), raise(SIGURG);
    return hits;
}
T int sig_altstack() {
    static char stack[65536];
    stack_t s = {stack, 0, sizeof stack}, o = {};
    sigaltstack(&s, 0);
    sigaltstack(0, &o);
    static char* volatile at;
    struct sigaction a = {};
    a.sa_handler = [](int) { char c; at = &c; };
    a.sa_flags = SA_ONSTACK;
    sigaction(SIGUSR1, &a, 0);
    raise(SIGUSR1);
    s.ss_flags = SS_DISABLE;
    sigaltstack(&s, 0);
    return o.ss_sp == stack && at > stack && at < stack + sizeof stack;
}
T int sig_thread() {
    install(SIGUSR1, count, 0);
    hits = 0;
    static volatile int tid;
    pthread_t t;
    pthread_create(&t, 0, [](void*) -> void* { tid = gettid(); while (!hits) sched_yield(); return 0; }, 0);
    while (!tid) sched_yield();
    syscall(__NR_tgkill, getpid(), tid, SIGUSR1);
    pthread_join(t, 0);
    tid = 0;
    return hits;
}

T int thread_name() {
    char n[17] = "?", m[17] = "?";
    prctl(PR_GET_NAME, m);
    prctl(PR_SET_NAME, "a name that is too long");
    prctl(PR_GET_NAME, n);
    return !strcmp(n, "a name that is ") && strcmp(m, "?");
}
T int prctl_unknown() { return prctl(12345, 0) == -1 && errno == EINVAL; }

T int poll_pipe() {
    int p[2];
    pipe(p);
    struct pollfd f[2] = {{p[0], POLLIN, 0}, {p[1], POLLOUT, 0}};
    if (poll(f, 2, 0) != 1 || f[0].revents || f[1].revents != POLLOUT) return -1;
    write(p[1], "x", 1);
    if (poll(f, 1, 0) != 1 || f[0].revents != POLLIN) return -2;
    char c;
    read(p[0], &c, 1);
    close(p[1]);
    if (poll(f, 1, 0) != 1 || !(f[0].revents & POLLHUP)) return -3;
    close(p[0]);
    if (poll(f, 1, 0) != 1 || f[0].revents != POLLNVAL) return -4;
    return 1;
}
T int select_pipe() {
    int p[2];
    pipe(p);
    fd_set r;
    struct timeval z = {0, 1000};
    FD_ZERO(&r), FD_SET(p[0], &r);
    if (select(p[0] + 1, &r, 0, 0, &z) != 0 || FD_ISSET(p[0], &r)) return -1;
    write(p[1], "x", 1);
    FD_SET(p[0], &r);
    return select(p[0] + 1, &r, 0, 0, &z) == 1 && FD_ISSET(p[0], &r);
}
T int epoll_pipe() {
    int p[2], e = epoll_create1(0);
    pipe(p);
    struct epoll_event ev = {EPOLLIN, {.u64 = 0x1122334455667788}}, got = {};
    epoll_ctl(e, EPOLL_CTL_ADD, p[0], &ev);
    if (epoll_ctl(e, EPOLL_CTL_ADD, p[0], &ev) != -1 || errno != EEXIST) return -1;
    if (epoll_wait(e, &got, 1, 5) != 0) return -2;
    write(p[1], "x", 1);
    if (epoll_wait(e, &got, 1, -1) != 1 || got.data.u64 != ev.data.u64 || got.events != EPOLLIN) return -3;
    epoll_ctl(e, EPOLL_CTL_DEL, p[0], 0);
    return epoll_wait(e, &got, 1, 0) == 0;
}
static int ends[2];
// poll_threads: one side waits in poll without a limit for what the other writes.
T int poll_threads(int main_waits) {
    pipe(ends);
    pthread_t t;
    void* (*writer)(void*) = [](void*) -> void* { usleep(2000); write(ends[1], "x", 1); return 0; };
    void* (*waiter)(void*) = [](void*) -> void* { struct pollfd f = {ends[0], POLLIN, 0}; return (void*)(long)poll(&f, 1, -1); };
    void* r = 0;
    pthread_create(&t, 0, main_waits ? writer : waiter, 0);
    if (main_waits) r = waiter(0); else writer(0);
    void* tr = 0;
    pthread_join(t, &tr);
    return (long)(main_waits ? r : tr);
}
T int poll_thread_timeout() {
    pipe(ends);
    pthread_t t;
    void* r;
    pthread_create(&t, 0, [](void*) -> void* { struct pollfd f = {ends[0], POLLIN, 0}; return (void*)(long)(poll(&f, 1, 50) + 5); }, 0);
    pthread_join(t, &r);
    return (long)r;
}
T int ioctl_honest() {
    char b[64];
    memset(b, 0x55, sizeof b);
    if (ioctl(77, 0x8915, b) != -1 || errno != EBADF) return -1;
    if (ioctl(1, 0x5401, b) != -1 || errno != ENOTTY) return -2;
    int p[2], n = -1;
    pipe(p);
    write(p[1], "abc", 3);
    return ioctl(p[0], FIONREAD, &n) == 0 && n == 3;
}

T int devices() {
    int f = open("/dev/urandom", O_RDONLY), n = 0;
    if (ioctl(f, 0x80045200, &n) || n <= 0) return -1;
    arc4random();  // which kills the process if that fails
    char name[256] = "";
    f = open("/dev/ashmem", O_RDWR);
    if (ioctl(f, 0x41007701, "region") || ioctl(f, _IOW(0x77, 3, size_t), 8192)) return -2;
    if (ioctl(f, 0x81007702, name) || strcmp(name, "region") || ioctl(f, 0x7704) != 8192) return -3;
    int* m = (int*)mmap(0, 8192, PROT_READ | PROT_WRITE, MAP_SHARED, f, 0);
    if (m == MAP_FAILED || (m[2000] = 7, m[2000]) != 7) return -4;
    return isatty(0) ? -5 : 1;
}

T long clock_seconds(int id) { struct timespec t = {}; return clock_gettime(id, &t) ? -errno : t.tv_sec; }
T long cond_timedwait_ms() {  // an absolute deadline on the monotonic clock, 40 ms away
    pthread_condattr_t a;
    pthread_condattr_init(&a), pthread_condattr_setclock(&a, CLOCK_MONOTONIC);
    pthread_cond_t c;
    pthread_cond_init(&c, &a);
    pthread_mutex_t m = PTHREAD_MUTEX_INITIALIZER;
    struct timespec t;
    clock_gettime(CLOCK_MONOTONIC, &t);
    t.tv_nsec += 40000000;
    if (t.tv_nsec >= 1000000000) t.tv_sec++, t.tv_nsec -= 1000000000;
    pthread_mutex_lock(&m);
    int r = pthread_cond_timedwait(&c, &m, &t);
    struct timespec now;
    clock_gettime(CLOCK_MONOTONIC, &now);
    return now.tv_sec > t.tv_sec || (now.tv_sec == t.tv_sec && now.tv_nsec >= t.tv_nsec) ? r : -1;
}
T int futex_deadline_ms(int clock) {  // FUTEX_WAIT_BITSET until 40 ms from now: how long it took
    int word = 0;
    struct timespec t, now;
    clock_gettime(clock, &t);
    long from = t.tv_sec * 1000 + t.tv_nsec / 1000000;
    t.tv_nsec += 40000000;
    if (t.tv_nsec >= 1000000000) t.tv_sec++, t.tv_nsec -= 1000000000;
    long r = syscall(__NR_futex, &word, 9 | 128 | (clock == CLOCK_REALTIME ? 256 : 0), 0, &t, 0, ~0);
    clock_gettime(clock, &now);
    return r == -1 && errno == ETIMEDOUT ? now.tv_sec * 1000 + now.tv_nsec / 1000000 - from : -1;
}
T int cores() {
    unsigned cpu = 99;
    cpu_set_t s;
    sched_getaffinity(0, sizeof s, &s);
    return syscall(__NR_getcpu, &cpu, 0, 0) == 0 && cpu < 8 && sysconf(_SC_NPROCESSORS_ONLN) == 8 && CPU_COUNT(&s) == 8
               ? sysconf(_SC_NPROCESSORS_CONF) : -1;
}
T long aux(long k) { return getauxval(k); }
T int aux_file(long k) {  // /proc/self/auxv agrees with getauxval
    ElfW(auxv_t) v[32];
    int f = open("/proc/self/auxv", O_RDONLY), n = read(f, v, sizeof v) / sizeof *v;
    close(f);
    for (int i = 0; i < n; i++)
        if (v[i].a_type == (unsigned long)k) return v[i].a_un.a_val == getauxval(k);
    return -1;
}
T const char* env(const char* k) { return getenv(k); }
T int prop(const char* k, char* v) { return __system_property_get(k, v); }
T int prop_find(const char* k, char* v) {
    const prop_info* p = __system_property_find(k);
    char n[PROP_NAME_MAX];
    return p ? __system_property_read(p, n, v) + (strcmp(n, k) ? 1000 : 0) : -1;
}
T int prop_count() {
    int n = 0;
    __system_property_foreach([](const prop_info*, void* c) { ++*(int*)c; }, &n);
    return n;
}
T int modules(int stop) {
    int c[2] = {0, stop};
    int r = dl_iterate_phdr([](struct dl_phdr_info* i, size_t s, void* d) -> int {
        int* c = (int*)d;
        for (int k = 0; k < i->dlpi_phnum; k++)
            if (i->dlpi_phdr[k].p_type == PT_DYNAMIC && i->dlpi_name[0] == '/' && s >= 4 * sizeof(void*)) { c[0]++; break; }
        return c[0] == c[1] ? 42 : 0;
    }, c);
    return c[0] * 100 + r;
}
__attribute__((noinline)) static void fail(int n) { if (n > 1) throw n; }
T int cpp_catch(int n) { try { fail(n); return 0; } catch (int v) { return v * 2; } }
T float add_f(float a, double b) { return a + (float)b; }

#define J(r, n) extern "C" JNIEXPORT r JNICALL Java_t_Device_##n
J(jint, find)(JNIEnv* e, jclass, jstring name) {
    const char* n = e->GetStringUTFChars(name, 0);
    jclass c = e->FindClass(n);
    int threw = e->ExceptionCheck();
    e->ExceptionClear();
    return (c != 0) * 10 + threw;
}
J(jint, member)(JNIEnv* e, jclass, jstring cls, jstring name, jstring sig, jint kind) {
    const char *n = e->GetStringUTFChars(name, 0), *s = e->GetStringUTFChars(sig, 0);
    jclass c = e->FindClass(e->GetStringUTFChars(cls, 0));
    void* id = kind == 0 ? (void*)e->GetMethodID(c, n, s) : kind == 1 ? (void*)e->GetStaticMethodID(c, n, s)
             : kind == 2 ? (void*)e->GetFieldID(c, n, s) : (void*)e->GetStaticFieldID(c, n, s);
    int threw = e->ExceptionCheck();
    e->ExceptionClear();
    return (id != 0) * 10 + threw;
}
J(jint, bounds)(JNIEnv* e, jclass) {
    int r = 0;
    jint v[4];
    jobjectArray o = e->NewObjectArray(2, e->FindClass("java/lang/String"), 0);
    jintArray a = e->NewIntArray(3);
    jstring s = e->NewStringUTF("abc");
    jchar u[8];
#define THROWS(x) x; r = r * 10 + e->ExceptionCheck(); e->ExceptionClear();
    THROWS(e->GetObjectArrayElement(o, 1))
    THROWS(e->GetObjectArrayElement(o, 2))
    THROWS(e->SetObjectArrayElement(o, -1, 0))
    THROWS(e->GetIntArrayRegion(a, 1, 2, v))
    THROWS(e->GetIntArrayRegion(a, 2, 2, v))
    THROWS(e->SetIntArrayRegion(a, 0, 4, v))
    THROWS(e->GetStringRegion(s, 0, 3, u))
    THROWS(e->GetStringRegion(s, 1, 3, u))
    return r;
}
J(jint, utf)(JNIEnv* e, jclass, jstring s) {  // length and checksum of the bytes, and whether they survive a round trip
    const char* c = e->GetStringUTFChars(s, 0);
    int n = e->GetStringUTFLength(s), sum = 0;
    for (int i = 0; i < n; i++) sum += (unsigned char)c[i];
    return e->GetStringLength(e->NewStringUTF(c)) == e->GetStringLength(s) ? n * 100000 + sum : -1;
}
