// ptrace: what a process sees and changes of the threads of another. As a program it prints
// the same lines on Linux. Compiled with
//
//	aarch64-linux-android34-clang -shared -fPIC -O1 -s -o tracing.so tracing.c
//	armv7a-linux-androideabi34-clang with the same options and -o tracing-arm32.so
//
// and, for the reference (tracing.txt: Linux 7.0, x86_64), clang -DMAIN -pthread.
#define _GNU_SOURCE
#include <elf.h>
#include <errno.h>
#include <fcntl.h>
#include <pthread.h>
#include <sched.h>
#include <signal.h>
#include <stdarg.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/prctl.h>
#include <sys/syscall.h>
#include <sys/uio.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>

static char text[1 << 16];
static int at;
__attribute__((format(printf, 1, 2))) static void say(const char* f, ...) {
    va_list a;
    va_start(a, f);
    at += vsnprintf(text + at, sizeof text - at, f, a);
    va_end(a);
}
#define R(x) ({ errno = 0; long r_ = (x); r_ == -1 ? -(long)errno : r_; })
enum { TRACEME = 0, PEEK = 2, POKE = 5, CONT = 7, KILL = 8, STEP = 9, ATTACH = 16, DETACH = 17, SYSCALL = 24, SETOPTIONS = 0x4200, GETEVENTMSG, GETSIGINFO, SETSIGINFO,
       GETREGSET, SETREGSET, SEIZE, INTERRUPT, LISTEN, GETSIGMASK = 0x420a, SETSIGMASK };
enum { SYSGOOD = 1, FORK = 2, VFORK = 4, CLONE = 8, VFORKDONE = 32, EXIT = 64, EXITKILL = 0x100000 };
static long pt(int req, pid_t p, void* a, void* d) { return R(syscall(__NR_ptrace, (long)req, (long)p, a, d)); }  // as the kernel has it

#if defined __aarch64__
struct regs { uint64_t r[31], sp, pc, state; };
enum { ARG = 0, RESULT = 0 };
#define PCOF(x) (x).pc
#define NUMBER(x) (x).r[8]
#define TRAP 0xd4200000u
#define AFTER_TRAP 0
#elif defined __arm__
struct regs { uint32_t r[18]; };
enum { ARG = 0, RESULT = 0 };
#define PCOF(x) (x).r[15]
#define NUMBER(x) (x).r[7]
#define TRAP 0xe1200070u
#define AFTER_TRAP 0
#else
struct regs { uint64_t r[27]; };  // user_regs_struct: rdi is 14, rax 10, rip 16, orig_rax 15
enum { ARG = 14, RESULT = 10 };
#define PCOF(x) (x).r[16]
#define NUMBER(x) (x).r[15]
#define TRAP 0xccu
#define AFTER_TRAP 1
#endif
static struct regs get(pid_t p) {
    struct regs r = {0};
    struct iovec v = {&r, sizeof r};
    pt(GETREGSET, p, (void*)NT_PRSTATUS, &v);
    return r;
}
static long put(pid_t p, struct regs r) {
    struct iovec v = {&r, sizeof r};
    return pt(SETREGSET, p, (void*)NT_PRSTATUS, &v);
}
static long peek(pid_t p, volatile void* a) {
    long v = -1;
    long r = pt(PEEK, p, (void*)a, &v);
    return r ? r : v;
}
static char* how(int s) {
    static char b[8][48];
    static int i;
    char* p = b[i++ & 7];
    if (WIFEXITED(s)) snprintf(p, 48, "exit %d", WEXITSTATUS(s));
    else if (WIFSIGNALED(s)) snprintf(p, 48, "signal %d", WTERMSIG(s));
    else if (s >> 16) snprintf(p, 48, "event %d", s >> 16);
    else if (WIFSTOPPED(s)) snprintf(p, 48, "stop %d", WSTOPSIG(s));
    else snprintf(p, 48, "%x", s);
    return p;
}
static char* next(pid_t p) {
    int s = 0;
    pid_t r = waitpid(p, &s, __WALL);
    return r == p ? how(s) : "nothing";
}
static void nap(int ms) { usleep(ms * 1000); }
static int* m;  // shared by all
static volatile long secret = 0x1234;
static void open_up(void) { prctl(PR_SET_DUMPABLE, 1), prctl(PR_SET_PTRACER, PR_SET_PTRACER_ANY); }
static pid_t child(void) {
    fflush(NULL);
    memset(m, 0, 4096);
    return fork();
}
static int field(pid_t p, const char* name, char* word) {
    char path[64], b[4000];
    snprintf(path, sizeof path, "/proc/%d/status", p);
    int f = open(path, O_RDONLY), n = read(f, b, sizeof b - 1);
    close(f);
    b[n > 0 ? n : 0] = 0;
    char* q = strstr(b, name);
    if (!q) return -1;
    if (word) sscanf(q + strlen(name), " %15s", word);
    return atoi(q + strlen(name));
}

static void me(void) {
    pid_t p = child();
    if (!p) {
        m[0] = pt(TRACEME, 0, 0, 0), m[1] = pt(TRACEME, 0, 0, 0);
        raise(SIGSTOP);
        m[2] = 7;
        raise(SIGWINCH);  // which does nothing, but is told
        _exit(3);
    }
    say("me: %s", next(p));
    say(" %d %d before %d tracer %d", m[0], m[1], m[2], field(p, "TracerPid:", NULL) == getpid());
    char state[16] = "";
    field(p, "State:", state);
    say(" state %s go %ld", state, pt(CONT, p, 0, 0));
    say(" %s after %d", next(p), m[2]);
    say(" %ld %s", pt(CONT, p, 0, 0), next(p));
    say(" gone %ld\n", pt(CONT, p, 0, 0));
}

static void attaching(void) {
    pid_t p = child();
    if (!p) {
        open_up();
        m[0] = 1;
        while (secret == 0x1234) nap(1), m[1]++;
        _exit(secret);
    }
    while (!m[0]) nap(1);
    int s = 0;
    say("attach: none %ld self %ld", pt(ATTACH, 999999, 0, 0), pt(ATTACH, getpid(), 0, 0));
    say(" ok %ld twice %ld", pt(ATTACH, p, 0, 0), pt(ATTACH, p, 0, 0));
    say(" %s", next(p));
    siginfo_t i;
    memset(&i, 0, sizeof i);
    say(" info %ld %d", pt(GETSIGINFO, p, 0, &i), i.si_signo);
    int was = m[1];
    nap(20);
    say(" still %d again %ld", m[1] == was, R(waitpid(p, &s, WNOHANG)));
    say(" sees %lx bad %ld", peek(p, &secret), peek(p, (void*)16));
    say(" signal %ld options %ld request %ld", pt(CONT, p, 0, (void*)99), pt(SETOPTIONS, p, 0, (void*)0x40000000), pt(0x7777, p, 0, 0));
    uint64_t mask = 0;
    say(" mask %ld %d\n", pt(GETSIGMASK, p, (void*)8, &mask), (mask & 0x7fffffff) != 0);  // the libc keeps one for its timers
    say("changes: %ld", pt(POKE, p, (void*)&secret, (void*)77));
    say(" %ld here %lx", peek(p, &secret), secret);
    say(" detach %ld %s", pt(DETACH, p, 0, 0), next(p));
    say(" then %ld\n", pt(PEEK, p, 0, 0));

    p = child();
    if (!p) {
        open_up();
        prctl(PR_SET_DUMPABLE, 0);
        m[0] = 1;
        for (;;) pause();
    }
    while (!m[0]) nap(1);
    long v = 0;
    struct iovec l = {&v, sizeof v}, r = {(void*)&secret, sizeof v};
    char path[64];
    snprintf(path, sizeof path, "/proc/%d/maps", p);
    say("closed: %ld memory %ld", pt(ATTACH, p, 0, 0), R(process_vm_readv(p, &l, 1, &r, 1, 0)));
    int f = open(path, O_RDONLY);
    char b;
    say(" maps %d\n", f >= 0 && read(f, &b, 1) == 1);
    close(f);
    kill(p, SIGKILL), next(p);
}

static volatile int usr1, usr2;
static void on(int s) { *(s == SIGUSR1 ? &usr1 : &usr2) += 1; }
static void signals(void) {
    pid_t p = child();
    if (!p) {
        signal(SIGUSR1, on), signal(SIGUSR2, on);
        pt(TRACEME, 0, 0, 0);
        raise(SIGSTOP);
        for (int i = 0; i < 3; i++) raise(SIGUSR1);
        raise(SIGCHLD);
        _exit(usr1 * 10 + usr2);
    }
    say("signals: %s", next(p));
    pt(CONT, p, 0, 0);
    say(" %s", next(p));
    pt(CONT, p, 0, 0);  // it does not get the first
    say(" %s", next(p));
    pt(CONT, p, 0, (void*)SIGUSR1);
    say(" %s", next(p));
    pt(CONT, p, 0, (void*)SIGUSR2);  // another instead
    say(" %s", next(p));
    pt(CONT, p, 0, (void*)SIGCHLD);
    say(" %s;", next(p));
    p = child();
    if (!p) {
        pt(TRACEME, 0, 0, 0);
        *(volatile int*)8 = 1;
        _exit(0);
    }
    siginfo_t i;
    say(" fault %s", next(p));
    pt(GETSIGINFO, p, 0, &i);
    say(" at %ld code %d", (long)i.si_addr, i.si_code);
    pt(CONT, p, 0, 0);
    say(" again %s", next(p));
    pt(CONT, p, 0, (void*)SIGSEGV);
    say(" %s;", next(p));
    p = child();
    if (!p) {
        pt(TRACEME, 0, 0, 0);
        raise(SIGSTOP);
        for (;;) pause();
    }
    next(p);
    say(" killed %d", kill(p, SIGKILL));
    say(" %s\n", next(p));
}

static void calls(void) {
    int go[2];
    pipe(go);
    pid_t p = child();
    if (!p) {
        pt(TRACEME, 0, 0, 0);
        raise(SIGSTOP);
        long r = syscall(__NR_getppid);
        m[0] = r;
        write(go[1], "abcdef", 6);
        _exit(9);
    }
    say("calls: %s", next(p));
    pt(SETOPTIONS, p, 0, (void*)SYSGOOD);
    int s, count = 0, stage = 0, inside = 0;
    for (;;) {
        pt(SYSCALL, p, 0, 0);
        if (waitpid(p, &s, __WALL) != p || !WIFSTOPPED(s)) break;
        if (WSTOPSIG(s) != (SIGTRAP | 0x80)) {
            say(" ? %s", how(s));
            continue;
        }
        struct regs r = get(p);
        inside = !inside, count++;
        if (NUMBER(r) == __NR_getppid && !inside && stage == 0) {
            say(" parent %d", (pid_t)r.r[RESULT] == getpid());
            r.r[RESULT] = 4242, stage = 1;
            put(p, r);
        } else if (NUMBER(r) == __NR_write && inside && stage == 1) {
            stage = 2;
#if defined __x86_64__
            r.r[12] = 3;  // rdx
#else
            r.r[2] = 3;
#endif
            put(p, r);
        } else if (NUMBER(r) == __NR_write && !inside && stage == 2) say(" wrote %ld", (long)r.r[RESULT]), stage = 3;
    }
    char b[9] = "";
    close(go[1]);
    long n = read(go[0], b, 9);
    say(" sees %d got %ld %s pairs %d last %d %s\n", m[0], n, b, count > 5, inside, how(s));
    close(go[0]);
}

static int add(int a) {
    __asm__ volatile("" ::: "memory");
    return a + 1;
}
static int (*volatile adds)(int) = add;
static void steps(void) {
    pid_t p = child();
    if (!p) {
        pt(TRACEME, 0, 0, 0);
        raise(SIGSTOP);
        int n = 0;
        for (int i = 0; i < 20; i++) n = adds(n);
        nap(5);
        _exit(n);
    }
    say("steps: %s", next(p));
    int s, moved = 0, same = 0, through = 0;
    uint64_t last = PCOF(get(p)), entry = (uintptr_t)add & ~(uintptr_t)1;
    siginfo_t i = {0};
    for (int k = 0; k < 3000; k++) {
        pt(STEP, p, 0, 0);
        if (waitpid(p, &s, __WALL) != p || !WIFSTOPPED(s) || WSTOPSIG(s) != SIGTRAP) break;
        uint64_t now = PCOF(get(p));
        now != last ? moved++ : same++;
        through += now == entry;
        last = now;
        if (k == 0) pt(GETSIGINFO, p, 0, &i);
    }
    say(" code %d moved %d function %d", i.si_code, moved > 50 && same < 5, through);
    if (WIFSTOPPED(s)) pt(CONT, p, 0, 0), s = 0, waitpid(p, &s, __WALL);
    say(" %s\n", how(s));

    p = child();
    if (!p) {
        pt(TRACEME, 0, 0, 0);
        raise(SIGSTOP);
        int n = 0;
        for (int i = 0; i < 3; i++) n = adds(n);
        _exit(n + 10);
    }
    next(p);
    void* where = (void*)(entry & ~7ull);
    int shift = (entry & 7) * 8;
    long code = 0;
    pt(PEEK, p, where, &code);
#if defined __x86_64__
    long trap = code & ~(0xffl << shift) | (long)TRAP << shift;
#elif defined __arm__
    int thumb = (uintptr_t)add & 1;  // whichever it is
    where = (void*)(uintptr_t)(entry & ~3ull), shift = (entry & 3) * 8;
    pt(PEEK, p, where, &code);
    long trap = thumb ? code & ~(0xffffl << shift) | 0xbe00l << shift : (long)TRAP;
#else
    long trap = code & ~(0xffffffffl << shift) | (long)TRAP << shift;
#endif
    pt(POKE, p, where, (void*)trap);
    pt(CONT, p, 0, 0);
    say("breakpoint: %s", next(p));
    struct regs r = get(p);
    say(" there %d", PCOF(r) == entry + AFTER_TRAP);
    pt(POKE, p, where, (void*)code);
    PCOF(r) = entry;
    r.r[ARG] = 5;  // another argument
    say(" %ld", put(p, r));
    pt(CONT, p, 0, 0);
    say(" %s ours %d\n", next(p), adds(1));
}

static void events(void) {
    pid_t p = child();
    if (!p) {
        pt(TRACEME, 0, 0, 0);
        raise(SIGSTOP);
        pid_t q = fork();
        if (!q) _exit(21);
        waitpid(q, NULL, 0);
        q = vfork();
        if (!q) _exit(22);
        waitpid(q, NULL, 0);
        _exit(23);
    }
    next(p);
    say("events: %ld", pt(SETOPTIONS, p, 0, (void*)(FORK | VFORK | VFORKDONE | EXIT)));
    unsigned long q = 0, code = 0;
    pt(CONT, p, 0, 0);
    say(" %s", next(p));
    pt(GETEVENTMSG, p, 0, &q);
    say(" child %d %s", q != p && q > 1, next(q));
    say(" mine %d", field(q, "TracerPid:", NULL) == getpid());
    pt(CONT, q, 0, 0), pt(CONT, p, 0, 0);
    say(" %s", next(q));
    pt(GETEVENTMSG, q, 0, &code);
    say(" %lx %ld", code, pt(CONT, q, 0, 0));
    say(" %s\n", next(q));
    say("then: %s", next(p));  // SIGCHLD
    pt(CONT, p, 0, 0);
    say(" %s", next(p));
    pt(GETEVENTMSG, p, 0, &q);
    say(" %s", next(q));
    pt(CONT, q, 0, 0), pt(CONT, p, 0, 0);
    say(" %s", next(q));
    pt(CONT, q, 0, 0);
    say(" %s", next(q));
    int s, done = 0, chld = 0;  // in any order
    while (waitpid(p, &s, __WALL) == p && WIFSTOPPED(s) && s >> 16 != 6) done += s >> 16 == 5, chld += s >> 8 == SIGCHLD, pt(CONT, p, 0, 0);
    pt(GETEVENTMSG, p, 0, &code);
    say(" done %d %d %s %lx", done, chld, how(s), code);
    pt(CONT, p, 0, 0);
    say(" %s\n", next(p));
}

static void* counts(void* p) {
    m[2] = syscall(__NR_gettid);
    while (!m[4]) nap(1), m[3]++;
    return NULL;
}
static void threads(void) {
    pid_t p = child();
    if (!p) {
        open_up();
        pthread_t t;
        pthread_create(&t, NULL, counts, NULL);
        while (!m[4]) nap(1), m[1]++;
        pthread_join(t, NULL);
        _exit(11);
    }
    while (!m[3] || !m[1]) nap(1);
    pid_t t = m[2];
    say("threads: %ld %s", pt(ATTACH, t, 0, 0), next(t));
    int a = m[1], b = m[3];
    nap(30);
    say(" one stops %d the other goes on %d", m[3] == b, m[1] > a);
    say(" registers %d", PCOF(get(t)) != 0);
    say(" main %ld", pt(PEEK, p, (void*)&secret, &a));
    pt(DETACH, t, 0, 0);
    nap(20);
    say(" both %d", m[3] > b);
    m[4] = 1;
    say(" %s\n", next(p));

    p = child();
    if (!p) {
        pt(TRACEME, 0, 0, 0);
        raise(SIGSTOP);
        pthread_t t;
        pthread_create(&t, NULL, counts, NULL);
        while (!m[3]) nap(1);
        m[4] = 1;
        pthread_join(t, NULL);
        while (!m[5]) nap(1);
        _exit(12);
    }
    next(p);
    pt(SETOPTIONS, p, 0, (void*)CLONE);
    pt(CONT, p, 0, 0);
    say("new one: %s", next(p));
    unsigned long q = 0;
    pt(GETEVENTMSG, p, 0, &q);
    pt(CONT, p, 0, 0);
    say(" %s", next(q));
    nap(10);
    say(" waits %d", m[3] == 0);
    pt(CONT, q, 0, 0);
    say(" %s", next(q));
    m[5] = 1;
    say(" %s\n", next(p));
}

static void waits(void) {
    static const char* names[] = {"read", "sleep", "handler"};
    for (int k = 0; k < 3; k++) {
        int go[2];
        pipe(go);
        pid_t p = child();
        if (!p) {
            open_up();
            struct sigaction a = {.sa_handler = on};
            sigaction(SIGUSR1, &a, NULL);
            char c = 0;
            m[0] = 1;
            long r = k == 1 ? R(usleep(60000)) : R(read(go[0], &c, 1));
            _exit(r < 0 ? -r + 100 : r);
        }
        while (!m[0]) nap(1);
        nap(10);
        pt(ATTACH, p, 0, 0);
        char* a = next(p);
        nap(5);
        pt(DETACH, p, 0, k == 2 ? (void*)SIGUSR1 : 0);
        nap(5);
        if (k == 0) write(go[1], "x", 1);
        say("%s%s %s", k ? " " : "waits: ", names[k], a);
        say(" %s", next(p));
        close(go[0]), close(go[1]);
    }
    say("\n");
}

static void seizing(void) {
    pid_t p = child();
    if (!p) {
        open_up();
        m[0] = 1;
        while (!m[2]) nap(1), m[1]++;
        _exit(14);
    }
    while (!m[0]) nap(1);
    int s = 0;
    say("seize: %ld", pt(SEIZE, p, 0, (void*)EXITKILL));
    nap(5);
    say(" quiet %ld runs %ld", R(waitpid(p, &s, WNOHANG | __WALL)), pt(CONT, p, 0, 0));
    say(" interrupt %ld %s", pt(INTERRUPT, p, 0, 0), next(p));
    int was = m[1];
    nap(10);
    say(" stopped %d", m[1] == was);
    siginfo_t i;
    memset(&i, 0, sizeof i);
    say(" info %ld %x", pt(GETSIGINFO, p, 0, &i), i.si_code);
    pt(CONT, p, 0, 0);
    kill(p, SIGUSR2);
    say(" %s", next(p));
    pt(CONT, p, 0, 0);
    m[2] = 1;
    say(" %s", next(p));
    p = child();
    if (!p) {
        open_up();
        m[0] = 1;
        for (;;) syscall(__NR_futex, &m[8], 0, 0, NULL, NULL, 0);
    }
    while (!m[0]) nap(1);
    nap(5);
    pt(SEIZE, p, 0, 0), pt(INTERRUPT, p, 0, 0);
    say(" asleep %s", next(p));
    kill(p, SIGKILL);
    say(" %s\n", next(p));
}

// A child that watches its parent, as some libraries have, and one that dies on duty.
static void guards(void) {
    open_up();
    memset(m, 0, 4096);
    pid_t me = getpid(), p = fork();
    if (!p) {
        m[0] = pt(ATTACH, me, 0, 0);
        int s;
        m[1] = waitpid(me, &s, 0) == me && WIFSTOPPED(s) ? WSTOPSIG(s) : -1;
        m[2] = peek(me, &secret);
        m[3] = field(me, "TracerPid:", NULL) == getpid();
        m[4] = pt(CONT, me, 0, 0);
        for (;;) {
            if (waitpid(me, &s, __WALL) != me) break;
            if (!WIFSTOPPED(s)) break;
            m[5]++, m[6] = WSTOPSIG(s);
            pt(CONT, me, 0, (void*)(long)WSTOPSIG(s));
        }
        _exit(1);
    }
    while (!m[4] && !m[3]) nap(1);
    nap(5);
    usr1 = 0;
    signal(SIGUSR1, on);
    raise(SIGUSR1);
    pid_t q = fork();  // a debugger that comes second
    if (!q) _exit(-pt(ATTACH, me, 0, 0));
    int s = 0;
    waitpid(q, &s, 0);
    say("guard: %d stop %d sees %x tracer %d", m[0], m[1], m[2], m[3]);
    say(" handled %d told %d late %s", usr1, m[5] >= 1, how(s));
    kill(p, SIGKILL);
    waitpid(p, &s, 0);
    say(" %s tracer %d\n", how(s), field(me, "TracerPid:", NULL));
    signal(SIGUSR1, SIG_DFL);

    for (int k = 0; k < 2; k++) {
        p = child();
        if (!p) {
            open_up();
            m[0] = 1;
            while (!m[2]) nap(1), m[1]++;
            _exit(15);
        }
        q = fork();
        if (!q) {
            while (!m[0]) nap(1);
            pt(ATTACH, p, 0, 0);
            waitpid(p, NULL, __WALL);
            if (k) pt(SETOPTIONS, p, 0, (void*)EXITKILL);
            m[3] = m[1];
            nap(10);
            m[4] = m[1] == m[3];
            _exit(0);
        }
        next(q);
        nap(20);
        m[2] = 1;
        say("%s %d %s", k ? " with it" : "tracer ends:", m[4], next(p));
    }
    say("\n");

    // The end is told to who traces, and then to the parent.
    p = child();
    if (!p) {
        open_up();
        m[0] = 1;
        while (!m[2]) nap(1);
        _exit(16);
    }
    q = fork();
    if (!q) {
        while (!m[0]) nap(1);
        pt(ATTACH, p, 0, 0);
        waitpid(p, NULL, __WALL);
        pt(CONT, p, 0, 0);
        m[2] = 1;
        nap(20);
        int s = 0;
        m[3] = waitpid(p, &s, __WALL) == p && WIFEXITED(s) ? WEXITSTATUS(s) : -1;
        m[4] = 1;
        _exit(0);
    }
    while (!m[2]) nap(1);
    nap(10);
    long early = R(waitpid(p, &s, WNOHANG));
    say("both: early %ld", early);
    char* mine = next(p);
    next(q);
    say(" %s tracer %d\n", mine, m[3]);
}

#ifdef __arm__
__attribute__((target("thumb")))
#endif
static int other(int a) {
    __asm__ volatile("" ::: "memory");
    return a + 100;
}
static int (*volatile others)(int) = other;
#ifdef __arm__
__attribute__((target("thumb")))
#endif
static long plain_getppid(void) {  // the instruction itself, in whichever code this is
#if defined __aarch64__
    register long n __asm__("x8") = __NR_getppid, r __asm__("x0") = 0;
    __asm__ volatile("svc 0" : "+r"(r) : "r"(n) : "memory");
    return r;
#elif defined __arm__
    long r;
    __asm__ volatile("push {r7}; mov r7, %1; svc 0; pop {r7}; mov %0, r0" : "=r"(r) : "I"(__NR_getppid) : "r0", "memory");
    return r;
#else
    return syscall(__NR_getppid);
#endif
}
static volatile int n_heard, heard_code, heard_status;
static void heard(int s, siginfo_t* i, void* u) { n_heard++, heard_code = i->si_code, heard_status = i->si_status; }
static volatile int value;
static void on_info(int s, siginfo_t* i, void* u) { value = i->si_value.sival_int, usr1++; }
static void details(void) {
    int s, go[2];
    // Whose it is, and what only PTRACE_SEIZE gives.
    pid_t p = child();
    if (!p) {
        open_up();
        struct sigaction a = {.sa_sigaction = on_info, .sa_flags = SA_SIGINFO};
        sigaction(SIGUSR1, &a, NULL);
        pt(TRACEME, 0, 0, 0);
        raise(SIGSTOP);
        sigqueue(getpid(), SIGUSR1, (union sigval){.sival_int = 5});
        sigset_t now;
        sigprocmask(SIG_SETMASK, NULL, &now);
        _exit(value + 10 * sigismember(&now, SIGUSR2));
    }
    next(p);
    pid_t q = fork();
    if (!q) _exit(-pt(CONT, p, 0, 0));
    say("details: stranger %s interrupt %ld", next(q), pt(INTERRUPT, p, 0, 0));
    struct { struct regs r; char more[64]; } big;
    struct iovec v = {&big, sizeof big};
    say(" size %ld %d", pt(GETREGSET, p, (void*)NT_PRSTATUS, &v), v.iov_len == sizeof(struct regs));
    v.iov_len = 7;
    say(" odd %ld", pt(GETREGSET, p, (void*)NT_PRSTATUS, &v));
    uint64_t mask = 1ull << (SIGUSR2 - 1) | 1ull << (SIGKILL - 1);
    say(" mask %ld", pt(SETSIGMASK, p, (void*)8, &mask));
    pt(GETSIGMASK, p, (void*)8, &mask);
    say(" kill stays %d", (int)(mask >> (SIGKILL - 1) & 1));
    pt(CONT, p, 0, 0);
    say(" %s", next(p));
    siginfo_t i;
    pt(GETSIGINFO, p, 0, &i);
    say(" value %d", i.si_value.sival_int);
    i.si_value.sival_int = 7;
    say(" %ld", pt(SETSIGINFO, p, 0, &i));
    pt(CONT, p, 0, (void*)SIGUSR1);
    say(" %s\n", next(p));

    // One that is stopped already, and what goes on with SA_RESTART.
    p = child();
    if (!p) {
        open_up();
        m[0] = 1;
        while (!m[1]) nap(1);
        _exit(3);
    }
    while (!m[0]) nap(1);
    kill(p, SIGSTOP);
    waitpid(p, &s, WUNTRACED);
    say("stopped: %ld %s", pt(ATTACH, p, 0, 0), next(p));
    m[1] = 1;
    pt(DETACH, p, 0, 0), kill(p, SIGCONT);
    say(" %s", next(p));
    pipe(go);
    p = child();
    if (!p) {
        open_up();
        struct sigaction a = {.sa_handler = on, .sa_flags = SA_RESTART};
        sigaction(SIGUSR1, &a, NULL);
        usr1 = 0, m[0] = 1;
        char c;
        long r = R(read(go[0], &c, 1));
        _exit(r * 10 + usr1);
    }
    while (!m[0]) nap(1);
    nap(10);
    pt(ATTACH, p, 0, 0), next(p);
    pt(DETACH, p, 0, (void*)SIGUSR1);
    nap(10);
    write(go[1], "x", 1);
    say(" restarts %s\n", next(p));
    close(go[0]), close(go[1]);

    // Calls that wait, by calls and by steps.
    for (int k = 0; k < 2; k++) {
        pipe(go);
        p = child();
        if (!p) {
            pt(TRACEME, 0, 0, 0);
            raise(SIGSTOP);
            struct timespec t = {0, 3000000};
            char c = 0;
            m[1] = plain_getppid() == getppid();
            m[2] = syscall(__NR_nanosleep, &t, NULL);
            m[3] = R(syscall(__NR_futex, &m[8], 0, 0, &t, NULL, 0));
            m[4] = syscall(__NR_read, go[0], &c, 1);
            _exit(c);
        }
        next(p);
        q = fork();
        if (!q) nap(60), write(go[1], "\x2a", 1), _exit(0);
        pt(SETOPTIONS, p, 0, (void*)SYSGOOD);
        int inside = 0, n[4] = {0}, odd = 0, marks = 0, steps = 0, late = 0;
        uint64_t entry = 0;
        for (steps = 0; steps < 100000; steps++) {
            pt(k ? STEP : SYSCALL, p, 0, 0);
            if (waitpid(p, &s, __WALL) != p || !WIFSTOPPED(s)) break;
            if (k) {
                odd += WSTOPSIG(s) != SIGTRAP, late += m[4] != 0;
                continue;
            }
            struct regs r = get(p);
            inside = !inside;
            if (inside) entry = PCOF(r);
            else odd += PCOF(r) != entry;
#if defined __aarch64__
            marks += r.r[7] != !inside;
#elif defined __arm__
            marks += r.r[12] != !inside;
#endif
            n[0] += NUMBER(r) == __NR_nanosleep, n[1] += NUMBER(r) == __NR_futex, n[2] += NUMBER(r) == __NR_read;
        }
        say("%s: %d %d %d odd %d marks %d", k ? "by steps" : "by calls", n[0], n[1], n[2], odd, marks);
        say(" gets %d %d %d %d %s after %d\n", m[1], m[2], m[3], m[4], how(s), late > 0);
        next(q);
        close(go[0]), close(go[1]);
    }

    // Another function in the place of one.
    p = child();
    if (!p) {
        pt(TRACEME, 0, 0, 0);
        raise(SIGSTOP);
        _exit(adds(1));
    }
    next(p);
    uint64_t from = (uintptr_t)add & ~(uintptr_t)1, to = (uintptr_t)other;
    for (int k = 0; k < 20000 && PCOF(get(p)) != from; k++) pt(STEP, p, 0, 0), waitpid(p, &s, 0);
    struct regs r = get(p);
#ifdef __arm__
    r.r[16] = r.r[16] & ~0x20u | (to & 1) << 5;
#endif
    PCOF(r) = to & ~1ull;
    say("jump: %ld", put(p, r));
    pt(CONT, p, 0, 0);
    say(" %s %d\n", next(p), others(0));

    // What a tracer is told by signals and by waitid.
    for (int k = 0; k < 2; k++) {
        struct sigaction a = {.sa_sigaction = heard, .sa_flags = SA_SIGINFO | (k ? SA_NOCLDSTOP : 0)}, old;
        n_heard = 0;
        sigaction(SIGCHLD, &a, &old);
        p = child();
        if (!p) {
            pt(TRACEME, 0, 0, 0);
            raise(SIGSTOP);
            for (;;) pause();
        }
        memset(&i, 0, sizeof i);
        while (R(waitid(P_PID, p, &i, WEXITED | WSTOPPED | WNOWAIT)) == -EINTR) {}
        say("%s: %d %d", k ? " no stops" : "told", i.si_code, i.si_status);
        waitpid(p, &s, 0);
        say(" %s signals %d", how(s), n_heard);
        if (!k) say(" code %d status %d", heard_code, heard_status);
        kill(p, SIGKILL);
        while (waitpid(p, &s, 0) == -1 && errno == EINTR) {}
        nap(2);
        say(" %s signals %d code %d status %d", how(s), n_heard, heard_code, heard_status);
        sigaction(SIGCHLD, &old, NULL);
    }
    say("\n");
    p = child();
    if (!p) {
        open_up();
        setpgid(0, 0);
        m[0] = 1;
        for (;;) pause();
    }
    while (!m[0]) nap(1);
    q = fork();
    if (!q) {
        say("others: %ld", pt(SEIZE, p, 0, 0));
        say(" %ld", pt(INTERRUPT, p, 0, 0));
        say(" group %d", waitpid(-p, &s, __WALL) == p);
        say(" %s own %ld", how(s), R(waitpid(0, &s, __WALL | WNOHANG)));
        kill(p, SIGKILL);
        m[1] = 1;
        nap(20);
        say(" %s", next(p));
        strcpy((char*)&m[100], strrchr(text, '\n') + 1);
        m[2] = 1;
        nap(20);
        _exit(0);
    }
    struct sigaction hear = {.sa_sigaction = heard, .sa_flags = SA_SIGINFO | SA_NOCLDSTOP}, not;
    n_heard = 0;
    sigaction(SIGCHLD, &hear, &not);
    while (!m[1]) nap(1);
    nap(5);
    int before = n_heard;
    while (!m[2]) nap(1);
    nap(5);
    say("%s parent hears %d then %d", (char*)&m[100], before, n_heard);
    sigaction(SIGCHLD, &not, NULL);
    char* its = next(p);
    say(" %s %s\n", its, next(q));

    // A parent whose every call its child sees.
    open_up();
    memset(m, 0, 4096);
    pid_t me = getpid();
    p = fork();
    if (!p) {
        pt(ATTACH, me, 0, 0), waitpid(me, &s, 0);
        m[0] = 1;
        while (!m[2]) {
            pt(SYSCALL, me, 0, 0);
            if (waitpid(me, &s, __WALL) != me || !WIFSTOPPED(s)) break;
            m[1]++;
        }
        pt(DETACH, me, 0, 0);
        _exit(0);
    }
    while (!m[0]) nap(1);
    long a = plain_getppid(), b = syscall(__NR_getppid);
    nap(2);
    m[2] = 1;
    say("parent: %d %s", a == getppid() && a == b, next(p));
    say(" seen %d tracer %d\n", m[1] >= 6, field(me, "TracerPid:", NULL));
}

const char* tracing(const char* dir) {
    at = 0;
    sigset_t none;
    sigemptyset(&none), sigprocmask(SIG_SETMASK, &none, NULL);
    m = mmap(NULL, 4096, PROT_READ | PROT_WRITE, MAP_SHARED | MAP_ANONYMOUS, -1, 0);
    me();
    attaching();
    signals();
    calls();
    steps();
    events();
    threads();
    waits();
    seizing();
    guards();
    details();
    munmap(m, 4096);
    return text;
}

// ---- for the tests in Go -----------------------------------------------------
static pid_t guard;
int* late_board;
int guard_starts(void) {  // a child that traces who called this, for good
    m = mmap(NULL, 4096, PROT_READ | PROT_WRITE, MAP_SHARED | MAP_ANONYMOUS, -1, 0);
    open_up();
    sigset_t none;
    sigemptyset(&none), sigprocmask(SIG_SETMASK, &none, NULL);
    signal(SIGUSR1, on);
    pid_t me = getpid();
    guard = fork();
    if (!guard) {
        int s;
        m[0] = pt(ATTACH, me, 0, 0);
        while (waitpid(me, &s, __WALL) == me && WIFSTOPPED(s)) {
            int sig = WSTOPSIG(s);
            m[1] += sig == SIGUSR1;
            pt(CONT, me, 0, (void*)(long)(sig == SIGSTOP ? 0 : sig));
        }
        _exit(0);
    }
    for (int i = 0; i < 1000 && field(me, "TracerPid:", NULL) != guard; i++) nap(1);
    nap(5);
    return m[0];
}
int guarded(void) {  // how many signals came to the handler, and to the guard
    raise(SIGUSR1);
    return usr1 * 10 + m[1];
}
int guard_ends(void) {
    kill(guard, SIGKILL);
    waitpid(guard, NULL, 0);
    raise(SIGUSR1);
    return usr1 * 10 + m[1];
}
int late_guard(void) {  // one that comes when the first process is not doing anything
    m = mmap(NULL, 4096, PROT_READ | PROT_WRITE, MAP_SHARED | MAP_ANONYMOUS, -1, 0);
    open_up();
    pid_t me = getpid();
    late_board = m;
    guard = fork();
    if (!guard) {
        int s = 0;
        nap(5);
        m[0] = pt(ATTACH, me, 0, 0);
        m[1] = waitpid(me, &s, __WALL) == me && WIFSTOPPED(s) ? WSTOPSIG(s) : -1;
        m[2] = peek(me, &secret);
        m[3] = PCOF(get(me)) != 0;
        m[4] = pt(CONT, me, 0, 0);
        m[5] = 1;
        for (;;) pause();
    }
    return 0;
}
const char* late_seen(void) {
    at = 0;
    say("%d %d %x %d %d", m[0], m[1], m[2], m[3], m[4]);
    say(" tracer %d", field(getpid(), "TracerPid:", NULL) == guard);
    kill(guard, SIGKILL), next(guard);
    return text;
}
int trace_me(void) {
    long a = pt(TRACEME, 0, 0, 0), b = pt(TRACEME, 0, 0, 0);
    raise(SIGWINCH);
    return a * 10 + b;
}

#if defined __aarch64__
// ---- what only this processor has -------------------------------------------
struct debug { uint32_t info, pad; struct { uint64_t addr; uint32_t control, pad; } r[16]; };
static volatile long watched[4];
static double keeps(double x, int stop) {
    register double d __asm__("d8") = x;
    __asm__ volatile("" : "+w"(d));
    if (stop) raise(SIGSTOP);
    __asm__ volatile("" : "+w"(d));
    return d;
}
const char* hardware(void) {
    at = 0;
    m = mmap(NULL, 4096, PROT_READ | PROT_WRITE, MAP_SHARED | MAP_ANONYMOUS, -1, 0);
    pid_t p = child();
    if (!p) {
        pt(TRACEME, 0, 0, 0);
        raise(SIGSTOP);
        int n = 0;
        for (int i = 0; i < 2; i++) n = adds(n);
        watched[0] = 1;
        watched[2] = 5;
        n += watched[1];
        n += *(volatile char*)&watched[2] == 5;
        _exit(n);
    }
    next(p);
    struct debug d = {0};
    struct iovec v = {&d, sizeof d};
    say("%ld %zu %x", pt(GETREGSET, p, (void*)NT_ARM_HW_BREAK, &v), v.iov_len, d.info & 0xff);
    pt(GETREGSET, p, (void*)NT_ARM_HW_WATCH, &v);
    say(" %x", d.info & 0xff);
    memset(&d, 0, sizeof d);
    d.r[0].addr = (uintptr_t)add, d.r[0].control = 0xf << 5 | 1;
    v.iov_len = 8 + 16;
    say(" set %ld", pt(SETREGSET, p, (void*)NT_ARM_HW_BREAK, &v));
    d.r[0].addr = (uintptr_t)&watched[2], d.r[0].control = 0xff << 5 | 2 << 3 | 1;  // stores
    say(" %ld", pt(SETREGSET, p, (void*)NT_ARM_HW_WATCH, &v));
    d.r[0].control = 5 << 5 | 2 << 3 | 1;  // bytes that are not together
    say(" bad %ld", pt(SETREGSET, p, (void*)NT_ARM_HW_WATCH, &v));
    d.r[0].control = 2 << 3 | 1;  // none
    say(" %ld", pt(SETREGSET, p, (void*)NT_ARM_HW_WATCH, &v));
    d.r[0].control = 0xff << 5 | 1;  // no access
    say(" %ld", pt(SETREGSET, p, (void*)NT_ARM_HW_WATCH, &v));
    struct debug many = {0};
    for (int k = 0; k < 7; k++) many.r[k].addr = (uintptr_t)add, many.r[k].control = 0xf << 5 | 1;
    struct iovec all = {&many, 8 + 7 * 16};
    say(" many %ld", pt(SETREGSET, p, (void*)NT_ARM_HW_BREAK, &all));
    d.r[0].addr = (uintptr_t)add, d.r[0].control = 3 << 5 | 1;  // half of an instruction
    say(" %ld;", pt(SETREGSET, p, (void*)NT_ARM_HW_BREAK, &v));
    siginfo_t i;
    int s;
    for (int k = 0; k < 9; k++) {
        pt(CONT, p, 0, 0);
        if (waitpid(p, &s, 0) != p || !WIFSTOPPED(s)) break;
        pt(GETSIGINFO, p, 0, &i);
        int code = i.si_addr == (void*)add;
        say(" %s code %d %s", how(s), i.si_code, code ? "function" : i.si_addr == (void*)&watched[2] ? "data" : "elsewhere");
        if (!code) say(" before %ld", peek(p, &watched[2]));
        // over the instruction, without it
        struct debug off = {0};
        struct iovec o = {&off, 8 + 16};
        void* kind = (void*)(long)(code ? NT_ARM_HW_BREAK : NT_ARM_HW_WATCH);
        pt(SETREGSET, p, kind, &o);
        pt(STEP, p, 0, 0), next(p);
        off.r[0].addr = i.si_addr ? (uintptr_t)i.si_addr : 0, off.r[0].control = code ? 0xf << 5 | 1 : 0xff << 5 | 1 << 3 | 1;  // now loads
        o.iov_len = 8 + 16;
        pt(SETREGSET, p, kind, &o);
    }
    say(" %s\n", how(s));

    p = child();
    if (!p) {
        pt(TRACEME, 0, 0, 0);
        _exit(keeps(1.5, 1) == 42.25 ? 30 : 31);
    }
    next(p);
    struct { __uint128_t v[32]; uint32_t status, control, pad[2]; } f;
    struct iovec w = {&f, sizeof f};
    say("%ld %zu", pt(GETREGSET, p, (void*)NT_PRFPREG, &w), w.iov_len);
    double x = 0;
    memcpy(&x, &f.v[8], 8);
    say(" %g", x);
    x = 42.25, memcpy(&f.v[8], &x, 8);
    pt(SETREGSET, p, (void*)NT_PRFPREG, &w);
    uint64_t tls = 0;
    struct iovec y = {&tls, 8};
    say(" tls %ld %d", pt(GETREGSET, p, (void*)NT_ARM_TLS, &y), tls == (uintptr_t)__builtin_thread_pointer());
    say(" unknown %ld", pt(GETREGSET, p, (void*)0x999, &y));
    pt(CONT, p, 0, 0);
    say(" %s\n", next(p));

    p = child();  // half of a word, which is not at a multiple of 8
    if (!p) {
        pt(TRACEME, 0, 0, 0);
        raise(SIGSTOP);
        ((volatile int*)&watched[3])[0] = 1;
        ((volatile int*)&watched[3])[1] = 2;
        _exit(watched[3] == 0x200000001 ? 4 : 5);
    }
    next(p);
    memset(&d, 0, sizeof d);
    v.iov_len = 8 + 16;
    d.r[0].addr = (uintptr_t)&watched[3] + 4, d.r[0].control = 0xf << 5 | 2 << 3 | 1;
    say("half %ld", pt(SETREGSET, p, (void*)NT_ARM_HW_WATCH, &v));
    v.iov_len = sizeof d;
    pt(GETREGSET, p, (void*)NT_ARM_HW_WATCH, &v);
    say(" kept %d %x", d.r[0].addr == (uintptr_t)&watched[3], d.r[0].control);
    pt(CONT, p, 0, 0);
    say(" %s", next(p));
    pt(GETSIGINFO, p, 0, &i);
    say(" %d %lx", i.si_addr == (char*)&watched[3] + 4, peek(p, &watched[3]));
    memset(&d, 0, sizeof d);
    v.iov_len = 8 + 16;
    d.r[0].addr = (uintptr_t)&watched[3] + 4, d.r[0].control = 0xf << 5 | 1 << 3 | 1;  // reads, of which one begins before
    pt(SETREGSET, p, (void*)NT_ARM_HW_WATCH, &v);
    pt(CONT, p, 0, 0);
    say(" %s %lx", next(p), peek(p, &watched[3]));
    pt(KILL, p, 0, 0);
    say(" %s\n", next(p));

    p = child();  // a call that the tracer does not let through
    if (!p) {
        pt(TRACEME, 0, 0, 0);
        raise(SIGSTOP);
        long a = syscall(__NR_getppid);
        _exit(a == 33 && syscall(__NR_getsid, 0) == getpid() ? 33 : 1);
    }
    next(p);
    for (int k = 0; k < 50; k++) {
        pt(SYSCALL, p, 0, 0);
        if (waitpid(p, &s, 0) != p || !WIFSTOPPED(s)) break;
        struct regs r = get(p);
        int number = -5;
        struct iovec z = {&number, 4};
        pt(GETREGSET, p, (void*)NT_ARM_SYSTEM_CALL, &z);
        if (number == __NR_getppid && r.r[7] == 0) {
            number = -1, r.r[0] = 33;
            say("call %ld", pt(SETREGSET, p, (void*)NT_ARM_SYSTEM_CALL, &z));
            put(p, r);
        }
        if (NUMBER(r) == __NR_getsid && r.r[7] == 1) say(" still %d", (int)(r.r[0] == p));
        if (NUMBER(r) == __NR_getsid && r.r[7] == 0) {
            number = __NR_getpid;
            pt(SETREGSET, p, (void*)NT_ARM_SYSTEM_CALL, &z);
            pt(GETREGSET, p, (void*)NT_ARM_SYSTEM_CALL, &z);
            say(" is %d", number == __NR_getpid);
        }
    }
    say(" %s", how(s));
    munmap(m, 4096);
    return text;
}
#endif

#ifdef MAIN
int main(void) {
    const char* s = tracing("/tmp");
    return fputs(s, stdout) < 0;
}
#endif
