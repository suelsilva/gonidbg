// Processes: fork, vfork, clone, waiting for them, and what they share. As a program it
// prints the same lines on Linux. Compiled with
//
//	aarch64-linux-android34-clang -shared -fPIC -O1 -s -o processes.so processes.c
//	armv7a-linux-androideabi34-clang with the same options and -o processes-arm32.so
//
// and, for the reference (processes.txt: Linux 7.0, x86_64), clang -DMAIN -pthread (gcc
// evaluates arguments in the other order).
#define _GNU_SOURCE
#include <arpa/inet.h>
#include <dirent.h>
#include <dlfcn.h>
#include <errno.h>
#include <fcntl.h>
#include <linux/futex.h>
#include <netinet/in.h>
#include <poll.h>
#include <pthread.h>
#include <sched.h>
#include <semaphore.h>
#include <signal.h>
#include <spawn.h>
#include <stdarg.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/eventfd.h>
#include <sys/mman.h>
#include <sys/prctl.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <sys/time.h>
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
#define SEEN __asm__ volatile("" ::: "memory")

static char* status_text(int s) {
    static char b[4][40];
    static int i;
    char* p = b[i++ & 3];
    if (WIFEXITED(s)) snprintf(p, 40, "exit %d", WEXITSTATUS(s));
    else if (WIFSIGNALED(s)) snprintf(p, 40, "signal %d", WTERMSIG(s));
    else if (WIFSTOPPED(s)) snprintf(p, 40, "stopped %d", WSTOPSIG(s));
    else snprintf(p, 40, "continued %d", WIFCONTINUED(s));
    return p;
}
static char* ends(pid_t p) {
    int s = 0;
    pid_t r = waitpid(p, &s, 0);
    return r == p ? status_text(s) : "nothing";
}
static void* shared(size_t n) { return mmap(NULL, n, PROT_READ | PROT_WRITE, MAP_SHARED | MAP_ANONYMOUS, -1, 0); }
static void nap(int ms) { usleep(ms * 1000); }

static int number = 1;
static void basics(const char* dir) {
    char path[90], b[20] = "";
    snprintf(path, sizeof path, "%s/processes.tmp", dir);
    int fd = open(path, O_RDWR | O_CREAT | O_TRUNC, 0600), *m = shared(4096);
    write(fd, "0123456789", 10);
    lseek(fd, 2, SEEK_SET);
    int on_stack = 5, *heap = malloc(4);
    *heap = 6;
    pid_t me = getpid(), p = fork();
    if (p == 0) {
        m[0] = getpid() != me, m[1] = getppid() == me, m[2] = syscall(__NR_gettid) == getpid(), m[3] = syscall(__NR_getpid) == getpid(), m[4] = getpid();
        number = 10, on_stack = 50, *heap = 60;
        read(fd, b, 3);
        m[5] = number + on_stack + *heap;
        close(fd);
        exit(7);
    }
    say("fork: %d %s;", p > 0, ends(p));
    say(" new %d parent %d tid %d raw %d same %d sum %d; here %d %d %d me %d\n", m[0], m[1], m[2], m[3], m[4] == p, m[5], number, on_stack, *heap, getpid() == me);
    say("offset %ld still open %ld", (long)lseek(fd, 0, SEEK_CUR), R(read(fd, b, 9)));
    p = fork();
    if (!p) {
        int mine = open(path, O_RDONLY);
        write(fd, "xyz", 3);
        _exit(mine == fd + 1);
    }
    say(" child's %s size %ld next %d\n", ends(p), (long)lseek(fd, 0, SEEK_END), open(path, O_RDONLY) == fd + 1);
    close(fd + 1), close(fd), unlink(path), free(heap);
    p = fork();
    if (!p) {
        pid_t q = fork();
        if (!q) _exit(3);
        int s;
        waitpid(q, &s, 0);
        _exit(WEXITSTATUS(s) + 10 + (q > getpid()) * 100);
    }
    say("grandchild %s\n", ends(p));
    int sum = 0;
    pid_t all[20];
    for (int i = 0; i < 20; i++)
        if (!(all[i] = fork())) _exit(i);
    for (int i = 0; i < 20; i++) {
        int s;
        if (wait(&s) > 0) sum += WEXITSTATUS(s);
    }
    say("twenty: %d then %ld\n", sum, R(wait(NULL)));
    munmap(m, 4096);
}

static void waiting(void) {
    int s = 99, go[2];
    pipe(go);
    say("nobody: %ld %ld %ld", R(waitpid(-1, &s, 0)), R(waitpid(-1, &s, WNOHANG)), R(waitpid(getpid(), &s, 0)));
    siginfo_t i;
    memset(&i, 0, sizeof i);
    say(" bad %ld %ld %ld\n", R(waitpid(-1, &s, 0x1000)), R(waitid(P_ALL, 0, &i, 0)), R(waitid(99, 0, &i, WEXITED)));
    pid_t p = fork();
    if (!p) {
        char c;
        close(go[1]);
        read(go[0], &c, 1);
        _exit(200 + 100);
    }
    say("busy: %ld %ld", R(waitpid(p, &s, WNOHANG)), R(waitid(P_PID, p, &i, WEXITED | WNOHANG)));
    say(" pid %d other %ld", i.si_pid, R(waitpid(p + 1000, &s, WNOHANG)));
    write(go[1], "x", 1);
    say(" keep %ld", R(waitid(P_PID, p, &i, WEXITED | WNOWAIT)));
    say(" %d %d %d %d %d", i.si_signo, i.si_code, i.si_pid == p, i.si_uid == getuid(), i.si_status);
    say(" alive %ld", R(kill(p, 0)));
    say(" %s then %ld gone %ld\n", ends(p), R(waitpid(p, &s, 0)), R(kill(p, 0)));

    p = fork();
    if (!p) for (;;) pause();
    kill(p, SIGSTOP);
    say("stop: %d", waitpid(p, &s, WUNTRACED) == p);
    say(" %s again %ld", status_text(s), R(waitpid(p, &s, WUNTRACED | WNOHANG)));
    kill(p, SIGCONT);
    say(" go on %d", waitpid(p, &s, WCONTINUED) == p);
    say(" %s", status_text(s));
    kill(p, SIGTERM);
    say(" %s\n", ends(p));
    p = fork();
    if (!p) {
        raise(SIGSTOP);
        _exit(4);
    }
    waitid(P_PID, p, &i, WSTOPPED);
    say("itself: %d %d", i.si_code, i.si_status);
    kill(p, SIGKILL);
    say(" %s\n", ends(p));
    close(go[0]), close(go[1]);
}

static int recursion(int n) {
    volatile char big[4096];
    big[0] = n;
    return recursion(n + 1) + big[0];
}
static void deaths(void) {
    static const char* names[] = {"null", "abort", "raise", "kill", "alarm", "stack", "code", "illegal", "trap"};
    for (int k = 0; k < 9; k++) {
        pid_t p = fork();
        if (!p) {
            for (int s = 1; s < 32; s++) signal(s, SIG_DFL);
            switch (k) {
            case 0: *(volatile int*)8 = 1; break;
            case 1: abort();
            case 2: raise(SIGUSR1); break;
            case 3: kill(getpid(), SIGKILL); break;
            case 4: alarm(1); pause(); break;
            case 5: recursion(0); break;
            case 6: ((void (*)(void))(uintptr_t)16)(); break;
#if defined __aarch64__
            case 7: __asm__(".inst 0"); break;
            case 8: __asm__("brk #0"); break;
#elif defined __arm__
            case 7: __asm__(".inst 0xe7f000f0"); break;
            case 8: __asm__("bkpt #0"); break;
#else
            case 7: __asm__("ud2"); break;
            case 8: __asm__("int3"); break;
#endif
            }
            _exit(1);
        }
        say("%s %s; ", names[k], ends(p));
    }
    say("\n");
}

static void pipes(void) {
    int to[2], from[2];
    pipe(to), pipe(from);
    pid_t p = fork();
    if (!p) {
        close(to[1]), close(from[0]);
        char b[64];
        int total = 0;
        for (ssize_t n; (n = read(to[0], b, sizeof b)) > 0;) {
            for (int i = 0; i < n; i++) b[i] -= 32;
            write(from[1], b, n), total += n;
        }
        _exit(total);
    }
    close(to[0]), close(from[1]);
    char b[64] = "";
    say("pipes: %ld", R(write(to[1], "hello", 5)));
    say(" %ld %s", R(read(from[0], b, 64)), b);
    write(to[1], "you", 3);
    say(" %ld %.3s", R(read(from[0], b, 64)), b);
    close(to[1]);
    say(" end %ld %s", R(read(from[0], b, 64)), ends(p));
    struct pollfd q = {from[0], POLLIN, 0};
    say(" poll %d %x\n", poll(&q, 1, 0), q.revents);
    close(from[0]);

    pipe(to);
    p = fork();
    if (!p) _exit(0);
    ends(p);
    signal(SIGPIPE, SIG_IGN);
    close(to[0]);
    say("nobody reads %ld", R(write(to[1], "x", 1)));
    signal(SIGPIPE, SIG_DFL);
    close(to[1]);
    pipe(to);
    p = fork();
    if (!p) {
        nap(20);
        write(to[1], "late", 4);
        _exit(0);
    }
    q = (struct pollfd){to[0], POLLIN, 0};
    say(" waits %d %x", poll(&q, 1, 3000), q.revents);
    say(" %ld %s\n", R(read(to[0], b, 64)), ends(p));
    close(to[0]), close(to[1]);
    socketpair(AF_UNIX, SOCK_SEQPACKET, 0, to);
    p = fork();
    if (!p) {
        close(to[0]);
        long n = read(to[1], b, 64);
        write(to[1], "answer", 6);
        _exit(n);
    }
    close(to[1]);
    write(to[0], "ask", 3);
    say("pair: %ld %.6s", R(read(to[0], b, 64)), b);
    say(" %s then %ld\n", ends(p), R(read(to[0], b, 64)));
    close(to[0]);
}

static void sockets(void) {
    int s = socket(AF_INET, SOCK_STREAM, 0);
    struct sockaddr_in a = {.sin_family = AF_INET};
    a.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
    socklen_t n = sizeof a;
    bind(s, (struct sockaddr*)&a, n), listen(s, 4), getsockname(s, (struct sockaddr*)&a, &n);
    pid_t p = fork();
    if (!p) {
        for (int i = 0; i < 2; i++) {
            int c = accept(s, NULL, NULL);
            char b[64];
            long k = read(c, b, 64);
            write(c, "child:", 6), write(c, b, k);
            close(c);
        }
        _exit(0);
    }
    close(s);
    for (int i = 0; i < 2; i++) {
        int c = socket(AF_INET, SOCK_STREAM, 0);
        char b[64] = "";
        say("tcp: %ld", R(connect(c, (struct sockaddr*)&a, n)));
        write(c, i ? "two" : "one", 3);
        long k = recv(c, b, 9, MSG_WAITALL);
        say(" %ld %s end %ld; ", k, b, R(read(c, b, 9)));
        close(c);
    }
    say("%s\n", ends(p));
    s = socket(AF_INET, SOCK_STREAM, 0);
    say("server gone %ld\n", R(connect(s, (struct sockaddr*)&a, n)));
    close(s);
}

static void memory(const char* dir) {
    struct both { sem_t a, b; pthread_mutex_t m; pthread_cond_t c; int turn, count; }* s = shared(8192);
    sem_init(&s->a, 1, 0), sem_init(&s->b, 1, 0);
    pthread_mutexattr_t ma;
    pthread_condattr_t ca;
    pthread_mutexattr_init(&ma), pthread_mutexattr_setpshared(&ma, PTHREAD_PROCESS_SHARED), pthread_mutex_init(&s->m, &ma);
    pthread_condattr_init(&ca), pthread_condattr_setpshared(&ca, PTHREAD_PROCESS_SHARED), pthread_cond_init(&s->c, &ca);
    pid_t p = fork();
    if (!p) {
        for (int i = 0; i < 5; i++) sem_wait(&s->a), s->count = s->count * 2 + 1, sem_post(&s->b);
        pthread_mutex_lock(&s->m);
        while (s->turn != 1) pthread_cond_wait(&s->c, &s->m);
        s->turn = 2;
        pthread_cond_broadcast(&s->c);
        pthread_mutex_unlock(&s->m);
        _exit(0);
    }
    for (int i = 0; i < 5; i++) sem_post(&s->a), sem_wait(&s->b), s->count += 3;
    say("semaphores: %d", s->count);
    pthread_mutex_lock(&s->m);
    s->turn = 1;
    pthread_cond_broadcast(&s->c);
    while (s->turn != 2) pthread_cond_wait(&s->c, &s->m);
    pthread_mutex_unlock(&s->m);
    say(" turn %d %s\n", s->turn, ends(p));
    munmap(s, 8192);

    char path[90], b[9] = "";
    snprintf(path, sizeof path, "%s/processes.map", dir);
    int fd = open(path, O_RDWR | O_CREAT | O_TRUNC, 0600);
    write(fd, "abcdefgh", 8);
    volatile char *x = mmap(NULL, 4096, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0), *y = mmap(NULL, 4096, PROT_READ | PROT_WRITE, MAP_PRIVATE, fd, 0);
    volatile char* z = mmap(NULL, 4096, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
    volatile char* w = shared(4096);  // not touched before
    char seen = y[0];
    p = fork();
    if (!p) {
        x[0] = 'X', y[1] = 'Y', z[2] = 'Z', w[3] = 'W';
        char* later = mmap(NULL, 4096, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
        later[7] = '!';
        munmap((void*)x, 4096);
        pwrite(fd, "P", 1, 3);
        _exit(y[0]);
    }
    char* e = ends(p);
    SEEN;
    pread(fd, b, 8, 0);
    say("maps: %s file %s shared %c%c private %c%c%c own %d anonymous %c\n", e, b, x[0], x[3], seen, y[0], y[1], z[2], w[3]);
    munmap((void*)x, 4096), munmap((void*)y, 4096), munmap((void*)z, 4096), munmap((void*)w, 4096), close(fd), unlink(path);

    // Code that one writes and both run.
    int* m = shared(4096);
    p = fork();
    if (!p) {
        m[1] = 1;
        while (m[0] == 0) nap(1);
        _exit(m[0]);
    }
    while (m[1] == 0) nap(1);
    m[0] = 42;
    say("turns: %s\n", ends(p));
    int local = 77;
    p = fork();
    if (!p) {
        local = 88;
        SEEN;
        m[2] = 1;
        for (;;) pause();
    }
    while (m[2] == 0) nap(1);
    int got = 0;
    struct iovec l = {&got, 4}, r = {&local, 4};
    long n = R(process_vm_readv(p, &l, 1, &r, 1, 0));
    say("its memory: %ld %d here %d", n, got, local);
    got = 99;
    n = R(process_vm_writev(p, &l, 1, &r, 1, 0));
    got = 0;
    process_vm_readv(p, &l, 1, &r, 1, 0);
    say(" %ld %d here %d\n", n, got, local);
    kill(p, SIGKILL), ends(p);
    munmap(m, 4096);
}

static volatile int caught, from_pid, with_status, with_code;
static void on(int sig, siginfo_t* i, void* u) { caught++, from_pid = i->si_pid, with_status = i->si_status, with_code = i->si_code; }
static void on_usr(int sig, siginfo_t* i, void* u) { caught++, from_pid = i->si_pid, with_status = i->si_value.sival_int, with_code = i->si_code; }
static void signals(void) {
    struct sigaction a = {.sa_sigaction = on, .sa_flags = SA_SIGINFO}, old;
    sigaction(SIGCHLD, &a, &old);
    caught = 0;
    pid_t p = fork();
    if (!p) _exit(9);
    say("child ends: sleep %d", sleep(5) > 0);
    say(" caught %d pid %d status %d code %d %s\n", caught, from_pid == p, with_status, with_code, ends(p));
    a.sa_flags |= SA_NOCLDSTOP | SA_RESTART;
    sigaction(SIGCHLD, &a, NULL);
    caught = 0;
    p = fork();
    if (!p) for (;;) pause();
    kill(p, SIGSTOP), nap(10), kill(p, SIGCONT), nap(10);
    say("quiet %d", caught);
    kill(p, SIGKILL);
    say(" restarted %s", ends(p));
    say(" caught %d status %d code %d\n", caught, with_status, with_code);
    signal(SIGCHLD, SIG_IGN);
    p = fork();
    if (!p) _exit(1);
    say("ignored: %ld", R(waitpid(p, NULL, 0)));
    sigaction(SIGCHLD, &old, NULL);

    sigset_t set, was, now;
    sigemptyset(&set), sigaddset(&set, SIGUSR1);
    struct sigaction usr = {.sa_sigaction = on_usr, .sa_flags = SA_SIGINFO}, dfl = {.sa_handler = SIG_DFL};
    sigaction(SIGUSR1, &usr, NULL);
    sigprocmask(SIG_BLOCK, &set, &was);
    kill(getpid(), SIGUSR1);
    int* m = shared(4096);
    caught = 0;
    p = fork();
    if (!p) {
        sigset_t pending;
        sigpending(&pending), sigprocmask(SIG_SETMASK, NULL, &now);
        m[0] = sigismember(&pending, SIGUSR1), m[1] = sigismember(&now, SIGUSR1), m[2] = 1;
        sigsuspend(&was);
        m[3] = caught, m[4] = from_pid == getppid(), m[5] = with_status;
        _exit(0);
    }
    while (!m[2]) nap(1);
    sigqueue(p, SIGUSR1, (union sigval){.sival_int = 1234});
    say(" inherits: %s pending %d blocked %d", ends(p), m[0], m[1]);
    say(" caught %d from %d value %d here %d\n", m[3], m[4], m[5], caught);
    sigprocmask(SIG_SETMASK, &was, NULL);
    sigaction(SIGUSR1, &dfl, NULL);
    p = fork();
    if (!p) {
        pid_t q = fork();
        if (!q) {
            prctl(PR_SET_PDEATHSIG, SIGKILL);
            m[6] = getpid();
            for (;;) pause();
        }
        while (!m[6]) nap(1);
        _exit(0);
    }
    ends(p);
    nap(20);
    say("dies with its parent %ld\n", R(kill(m[6], 0)));
    munmap(m, 4096);
}

static void groups(void) {
    int *m = shared(4096), go[2];
    pipe(go);
    pid_t p = fork();
    if (!p) {
        m[0] = getpgrp() == getpgid(getppid()), m[1] = getsid(0) == getsid(getppid());
        m[2] = setsid() == getpid(), m[3] = getpgrp() == getpid(), m[4] = getsid(0) == getpid(), m[5] = R(setsid()), m[6] = R(setpgid(0, 0));
        pid_t q = fork();
        if (!q) {
            m[7] = getpgrp() == getppid();
            for (;;) pause();
        }
        while (!m[7]) nap(1);
        kill(0, SIGTERM);
        for (;;) pause();
    }
    say("groups: %s", ends(p));
    say(" %d %d %d %d %d %d %d %d\n", m[0], m[1], m[2], m[3], m[4], m[5], m[6], m[7]);
    p = fork();
    if (!p) {
        char c;
        read(go[0], &c, 1);
        _exit(getpgrp() == getpid());
    }
    say("moved %ld %d there %ld none %ld", R(setpgid(p, p)), getpgid(p) == p, R(setpgid(p, 999999)), R(kill(-999999, 0)));
    write(go[1], "x", 1);
    say(" %ld %d", R(waitpid(0, NULL, 0)), waitpid(-p, NULL, 0) == p);
    say(" unknown %ld %ld\n", R(getpgid(999999)), R(setpgid(1, 1)));
    munmap(m, 4096), close(go[0]), close(go[1]);
}

static int cloned(void* p) {
    ((int*)p)[0] = getppid() == ((int*)p)[1];
    ((int*)p)[2] = number;
    number = 20;
    return 31;
}
static volatile int word;
static int raw_thread(void* p) {
    word = syscall(__NR_getpid) == getpid();
    *(int*)p = syscall(__NR_gettid) != syscall(__NR_getpid);
    syscall(__NR_exit, 0);
    return 0;
}
static void clones(void) {
    int s;
    volatile int here = 1;
    pid_t p = vfork();
    if (!p) {
        here = 2;
        _exit(5);
    }
    say("vfork: %s", ends(p));
    say(" memory %d", here);
    char* const none[] = {"none", NULL};
    p = vfork();
    if (!p) {
        execve("/no/such/program", none, none);
        here = errno;
        _exit(127);
    }
    say(" exec %s %d\n", ends(p), here);
    char *stack = malloc(65536), *top = (char*)((uintptr_t)(stack + 65536) & -16);
    int* m = shared(4096);
    number = 1, m[1] = getpid();
    p = clone(cloned, top, SIGCHLD, m);
    say("clone: %s parent %d number %d %d", ends(p), m[0], m[2], number);
    p = clone(cloned, top, CLONE_VM | SIGCHLD, m);
    say(" same memory: %s number %d", ends(p), number);
    p = clone(cloned, top, 0, m);
    say(" silent: %ld", R(waitpid(p, &s, 0)));
    say(" %d", waitpid(p, &s, __WCLONE) == p);
    say(" bad %ld %ld\n", R(syscall(__NR_clone, CLONE_THREAD, 0, 0, 0, 0)), R(syscall(__NR_clone, CLONE_SIGHAND, 0, 0, 0, 0)));
    number = 1;
    static int ids[2];
    ids[0] = ids[1] = -1;
    m[0] = 0;
    int t = clone(raw_thread, top, CLONE_VM | CLONE_FS | CLONE_FILES | CLONE_SIGHAND | CLONE_THREAD | CLONE_SYSVSEM | CLONE_PARENT_SETTID | CLONE_CHILD_CLEARTID, m, &ids[0], NULL, &ids[1]);
    while (*(volatile int*)&ids[1] == -1) syscall(__NR_futex, &ids[1], FUTEX_WAIT, -1, NULL, NULL, 0);
    say("thread: %d id %d cleared %d ran %d own id %d wait %ld\n", t > 0, ids[0] == t, ids[1], word, m[0], R(waitpid(t, &s, __WALL)));
#ifdef __x86_64__  // where the last two are the other way round
    p = syscall(__NR_clone, CLONE_PARENT_SETTID | CLONE_CHILD_SETTID | SIGCHLD, 0, &m[4], &m[5], 0);
#else
    p = syscall(__NR_clone, CLONE_PARENT_SETTID | CLONE_CHILD_SETTID | SIGCHLD, 0, &m[4], 0, &m[5]);
#endif
    if (!p) _exit(m[5] == syscall(__NR_gettid) ? 6 : 0);
    say("ids: %d", m[4] == p);
    say(" %s\n", ends(p));
    free(stack), munmap(m, 4096);
}

static int order[8], n_order;
static void before(void) { order[n_order++] = 1; }
static void in_parent(void) { order[n_order++] = 2; }
static void in_child(void) { order[n_order++] = 3; }
static void* add(void* p) { return (void*)((long)p + 1); }
static void* forks(void* p) {
    pid_t q = fork();
    if (!q) {
        pthread_t t;
        void* r = NULL;
        pthread_create(&t, NULL, add, (void*)40);
        pthread_join(t, &r);
        exit((long)r + (syscall(__NR_gettid) == getpid()));
    }
    return ends(q);
}
static pthread_mutex_t held = PTHREAD_MUTEX_INITIALIZER;
static volatile int stop;
static void* holds(void* p) {
    while (!stop) nap(1), ++*(volatile int*)p;
    return NULL;
}
static void threads(void) {
    pthread_atfork(before, in_parent, in_child);
    pid_t p = fork();
    if (!p) _exit(order[0] * 10 + order[1]);
    say("atfork: %s", ends(p));
    say(" %d%d\n", order[0], order[1]);
    n_order = 0;
    pthread_t t, u;
    void* r;
    pthread_create(&t, NULL, forks, NULL);
    pthread_join(t, &r);
    say("from a thread: %s\n", (char*)r);
    n_order = 0;
    int ticks = 0, *m = shared(4096);
    pthread_create(&u, NULL, holds, &ticks);
    nap(10);
    p = fork();
    if (!p) {  // the other thread is not here
        int was = ticks;
        nap(20);
        _exit(ticks == was);
    }
    char* e = ends(p);
    int was = ticks;
    nap(20);
    say("alone: %s here %d\n", e, ticks > was);
    stop = 1;
    pthread_join(u, NULL);
    munmap(m, 4096);
    n_order = 0;
}

static volatile int depth, in_the_child;
static void forks_inside(int sig) {
    in_the_child = fork() == 0;
    depth++;
}
static void* one_more(void* p) { return nap(5), (void*)((long)p + 1); }
static void* waits_for(void* p) { return (void*)R(syscall(__NR_futex, p, FUTEX_WAIT, 0, NULL, NULL, 0)); }
static void corners(void) {
    // The handler returns in both.
    struct sigaction a = {.sa_handler = forks_inside}, old;
    depth = 0;
    sigaction(SIGUSR2, &a, &old);
    raise(SIGUSR2);
    if (in_the_child) _exit(depth + 20);
    sigaction(SIGUSR2, &old, NULL);
    int s;
    pid_t p = wait(&s);
    say("inside a handler: %s here %d\n", status_text(s), depth);

    // Threads with the same address in each process, and a wait at an address that is of both.
    int* m = shared(4096);
    pthread_t t;
    void* r;
    p = fork();
    if (!p) {
        pthread_create(&t, NULL, one_more, (void*)60);
        pthread_join(t, &r);
        _exit((long)r);
    }
    pthread_create(&t, NULL, one_more, (void*)70);
    pthread_join(t, &r);
    say("threads: %ld %s", (long)r, ends(p));
    static int private;
    p = fork();
    if (!p) {
        nap(10);
        _exit(syscall(__NR_futex, &private, FUTEX_WAKE, 1, NULL, NULL, 0));
    }
    long w = R(syscall(__NR_futex, &private, FUTEX_WAIT, 0, &(struct timespec){0, 60000000}, NULL, 0));
    say(" private %ld %s", w, ends(p));
    int* k = shared(4096);  // of one, until the fork
    pthread_create(&t, NULL, waits_for, &k[8]);
    nap(10);
    p = fork();
    if (!p) _exit(10 + syscall(__NR_futex, &k[8], FUTEX_WAKE, 1, NULL, NULL, 0));
    pthread_join(t, &r);
    munmap(k, 4096);
    say(" shared %ld %s", (long)r, ends(p));
    p = fork();
    if (!p) {
        m[1] = syscall(__NR_futex, &m[0], FUTEX_LOCK_PI, 0, NULL, NULL, 0) == 0;
        nap(20);
        m[2] = 5;
        _exit(syscall(__NR_futex, &m[0], FUTEX_UNLOCK_PI, 0, NULL, NULL, 0));
    }
    while (!m[1]) nap(1);
    w = R(syscall(__NR_futex, &m[0], FUTEX_LOCK_PI, 0, NULL, NULL, 0));
    say(" lock %ld after %d", w, m[2]);
    say(" free %ld %s\n", R(syscall(__NR_futex, &m[0], FUTEX_UNLOCK_PI, 0, NULL, NULL, 0)), ends(p));

    // Stopped, it does nothing, and what it was waiting for goes on.
    int go[2];
    pipe(go);
    p = fork();
    if (!p) {
        while (!m[9]) nap(1), m[10]++;
        long x = usleep(30000);
        char c;
        _exit(x == 0 && read(go[0], &c, 1) == 1);
    }
    while (m[10] < 3) nap(1);
    kill(p, SIGSTOP);
    waitpid(p, &s, WUNTRACED);
    int was = m[10];
    nap(20);
    int same = m[10] == was;
    kill(p, SIGCONT);
    nap(20);
    say("stopped: still %d goes on %d", same, m[10] > was);
    m[9] = 1;
    for (int i = 0; i < 2; i++) nap(10), kill(p, SIGSTOP), nap(10), kill(p, SIGCONT), nap(40);
    write(go[1], "x", 1);
    say(" waits %s\n", ends(p));
    close(go[0]), close(go[1]);

    number = 1;
    p = fork();
    if (!p) {
        for (number = 100; !m[11];) sched_yield();
        _exit(number);
    }
    int own = 1;
    for (int i = 0; i < 50; i++) sched_yield(), own &= number == 1;
    m[11] = 1;
    say("turns: own %d %s", own, ends(p));
    char* top = (char*)syscall(__NR_brk, 0);
    p = vfork();
    if (!p) {
        syscall(__NR_brk, top + 8192);
        top[4096] = 7;
        _exit(0);
    }
    ends(p);
    say(" break %ld %d\n", (long)((char*)syscall(__NR_brk, 0) - top), top[4096]);
    syscall(__NR_brk, top);

    // A page that neither had touched, seen first by one and then by the other.
    volatile char *x = shared(8192), *y = mremap((void*)x, 0, 8192, MREMAP_MAYMOVE);
    p = fork();
    if (!p) {
        x[4096] = 3;
        SEEN;
        _exit(y[4096] * 10 + y[0]);
    }
    char* e = ends(p);
    say("pages: %s %d %d", e, x[4096], y[4096]);
    p = fork();
    if (!p) {
        while (!y[0]) nap(1);
        munmap((void*)x, 8192);
        y[1] = y[0] + 1;
        _exit(y[4096]);
    }
    x[0] = 40;
    e = ends(p);
    say(" %s %d %d\n", e, x[1], y[1]);
    munmap((void*)x, 8192), munmap((void*)y, 8192), munmap(m, 4096);
}

static int same_files(void* p) {
    int f = open("/dev/null", O_RDONLY);
    ((int*)p)[20] = f;
    return f > 0;
}
static void* peeks(void* p) {
    long before = syscall(__NR_gettid);
    int got = 0;
    struct iovec l = {&got, 4}, r = {&number, 4};
    process_vm_readv(*(pid_t*)p, &l, 1, &r, 1, 0);
    return (void*)(got * 10L + (before == syscall(__NR_gettid)));
}
static void nothing(int s) {}
static void odds(void) {
    int s, *m = shared(4096);
    memset(m, 0, 4096);
    pid_t p = fork(), q;
    if (!p) {
        pid_t parent = getppid();
        q = syscall(__NR_clone, CLONE_PARENT | SIGCHLD, 0, 0, 0, 0);
        if (!q) _exit(getppid() == parent ? 3 : 4);
        _exit(waitpid(q, NULL, 0) == -1 ? 10 : 20);
    }
    int sum = 0;
    for (int i = 0; i < 2; i++) sum += wait(&s) > 0 ? WEXITSTATUS(s) : 100;
    say("odds: sibling %d", sum);
    say(" namespace %ld", R(syscall(__NR_clone, CLONE_NEWPID | SIGCHLD, 0, 0, 0, 0)));

    stack_t mine = {.ss_sp = malloc(32768), .ss_size = 32768}, was, seen;
    sigaltstack(&mine, &was);
    prctl(PR_SET_PDEATHSIG, SIGUSR2);
    signal(SIGUSR2, nothing);
    p = fork();
    if (!p) {
        int d = -1;
        prctl(PR_GET_PDEATHSIG, &d);
        sigaltstack(NULL, &seen);
        signal(SIGUSR2, SIG_IGN);
        _exit(d * 10 + (seen.ss_size == 32768));
    }
    char* e = ends(p);
    prctl(PR_SET_PDEATHSIG, 0);
    sigaltstack(&was, NULL);
    say(" inherits %s own handler %d\n", e, signal(SIGUSR2, SIG_DFL) == nothing);

    char* stack = malloc(65536);
    p = clone(same_files, (char*)((uintptr_t)(stack + 65536) & -16), CLONE_FILES | SIGCHLD, m);
    e = ends(p);
    say("files: %s same %ld", e, R(fcntl(m[20], F_GETFD)));
    say(" close %ld", R(close(m[20])));
    int f[2], l = socket(AF_INET, SOCK_STREAM, 0);
    struct sockaddr_in a = {.sin_family = AF_INET};
    a.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
    socklen_t n = sizeof a;
    bind(l, (struct sockaddr*)&a, n), listen(l, 1), getsockname(l, (struct sockaddr*)&a, &n);
    f[0] = socket(AF_INET, SOCK_STREAM, 0);
    connect(f[0], (struct sockaddr*)&a, n);
    f[1] = accept(l, NULL, NULL);
    char b[9] = "";
    send(f[0], "is ", 3, 0);
    p = fork();
    if (!p) close(f[0]), close(f[1]), _exit(0);
    ends(p);
    say(" connection %ld", R(send(f[0], "on", 2, MSG_NOSIGNAL)));
    say(" %ld %s\n", R(recv(f[1], b, 9, MSG_DONTWAIT)), b);
    close(f[0]), close(f[1]), close(l), free(stack);

    p = fork();
    if (!p) {
        if (!fork()) {
            pid_t old = getppid();
            m[1] = 1;
            for (int i = 0; i < 500 && getppid() == old; i++) nap(1);
            m[2] = getppid() == old ? 1 : 2;
            _exit(0);
        }
        while (!m[1]) nap(1);
        _exit(0);
    }
    ends(p);
    for (int i = 0; i < 1000 && !m[2]; i++) nap(1);
    pid_t c[3];
    for (int i = 0; i < 3; i++)
        if (!(c[i] = fork())) nap(i == 0 ? 20 : 1), _exit(0);
    setpgid(c[1], c[1]);
    nap(60);
    say("orphan %d order", m[2]);
    say(" %d", waitpid(-c[1], NULL, 0) == c[1]);
    say(" %d", wait(NULL) == c[0]);
    say(" %d", wait(NULL) == c[2]);
    for (int i = 0; i < 3; i++) {
        if (!(c[i] = fork())) for (;;) pause();
        setpgid(c[i], c[i < 2 ? 0 : 2]);
    }
    say(" group %ld", R(kill(-c[0], SIGTERM)));
    say(" %s", ends(c[0]));
    say(" %s", ends(c[1]));
    say(" %ld", R(waitpid(c[2], NULL, WNOHANG)));
    say(" stranger %ld", R(syscall(__NR_tgkill, c[2], c[2] + 1000, SIGKILL)));
    say(" %ld", R(syscall(__NR_tgkill, c[2], getpid(), 0)));
    say(" main %ld", R(syscall(__NR_tgkill, c[2], c[2], SIGKILL)));
    say(" %s\n", ends(c[2]));

    p = fork();
    if (!p) {
        setpgid(0, 0);
        q = fork();
        if (!q) for (;;) pause();
        m[3] = q;
        kill(0, SIGKILL);
        for (;;) pause();
    }
    ends(p);
    nap(30);
    say("own group: %ld", R(kill(m[3], 0)));
    p = fork();
    if (!p) {
        q = fork();
        if (!q) for (;;) pause();
        m[5] = q;
        for (;;) pause();
    }
    while (!m[5]) nap(1);
    q = fork();
    if (!q) for (;;) pause();
    say(" another %d", q != m[5] && q != p);
    kill(m[5], SIGKILL), kill(p, SIGKILL), kill(q, SIGKILL), ends(p), ends(q);
    p = fork();  // its timer, while nobody else has one
    if (!p) {
        struct itimerval it = {{0, 0}, {0, 20000}};
        signal(SIGALRM, SIG_DFL), setitimer(ITIMER_REAL, &it, NULL);
        for (;;) syscall(__NR_futex, &m[30], FUTEX_WAIT, 0, NULL, NULL, 0);
    }
    q = fork();
    if (!q) for (;;) pause();
    say(" %s", ends(p));
    kill(q, SIGKILL), ends(q);
    struct sigaction on = {.sa_handler = nothing, .sa_flags = SA_RESTART}, old;
    struct itimerval soon = {{0, 0}, {0, 10000}};
    sigaction(SIGALRM, &on, &old);
    for (int i = 0; i < 2; i++) {
        p = fork();
        if (!p) nap(50), _exit(0);
        setitimer(ITIMER_REAL, &soon, NULL);
        long r = R(waitpid(p, NULL, 0));
        say(" %s %ld", i ? "without" : "restarts", r == p ? 0 : r);
        on.sa_flags = 0;
        sigaction(SIGALRM, &on, NULL);
    }
    waitpid(p, NULL, 0);
    sigaction(SIGALRM, &old, NULL);
    number = 6;
    p = fork();
    if (!p) for (number = 7, m[4] = 1;;) pause();
    while (!m[4]) nap(1);
    pthread_t t;
    void* r;
    pthread_create(&t, NULL, peeks, &p);
    pthread_join(t, &r);
    kill(p, SIGKILL), ends(p);
    say(" from a thread %ld\n", (long)r);
    munmap(m, 4096);
}

static int first_line(pid_t p, const char* file, char* b, int n) {
    char path[64];
    snprintf(path, sizeof path, "/proc/%d/%s", p, file);
    int fd = open(path, O_RDONLY);
    if (fd < 0) return -errno;
    int k = read(fd, b, n - 1);
    b[k > 0 ? k : 0] = 0;
    close(fd);
    return k;
}
static void proc(void) {
    int* m = shared(4096);
    pid_t p = fork();
    if (!p) {
        prctl(PR_SET_NAME, "the-child");
        char b[2000], *q;
        first_line(getpid(), "status", b, sizeof b);
        q = strstr(b, "PPid:");
        m[1] = q && atoi(q + 5) == getppid();
        char l[32] = "";
        readlink("/proc/self", l, sizeof l);
        m[2] = atoi(l) == getpid();
        int only[2];
        pipe(only), write(only[1], "mine", 4);
        m[5] = only[0], m[0] = 1;
        for (;;) pause();
    }
    while (!m[0]) nap(1);
    char b[2000], *q, path[40];
    say("proc: own %d link %d comm %d %.9s", m[1], m[2], first_line(p, "comm", b, sizeof b), b);
    first_line(p, "status", b, sizeof b);
    q = strstr(b, "PPid:");
    say(" parent %d", q && atoi(q + 5) == getpid());
    q = strstr(b, "\nPid:");
    say(" pid %d", q && atoi(q + 5) == p);
    struct stat st;
    snprintf(path, sizeof path, "/proc/%d", p);
    say(" there %ld", R(stat(path, &st)));
    int listed = 0;
    DIR* d = opendir("/proc");
    for (struct dirent* i; d && (i = readdir(d));) listed += atoi(i->d_name) == p;
    if (d) closedir(d);
    say(" listed %d", listed);
#ifdef __NR_pidfd_open
    int f = syscall(__NR_pidfd_open, p, 0);
    struct pollfd w = {f, POLLIN, 0};
    say(" pidfd %d %d", f >= 0, poll(&w, 1, 0));
    int its = syscall(__NR_pidfd_getfd, f, m[5], 0), none = syscall(__NR_pidfd_getfd, f, 77, 0);
    b[0] = 0;
    read(its, b, 9);
    say(" its file %d %.4s none %d", its > 0, b, none);
    close(its);
    syscall(__NR_pidfd_send_signal, f, SIGKILL, NULL, 0);
    say(" %d %x", poll(&w, 1, 2000), w.revents);
    siginfo_t i;
    say(" %ld %d", R(waitid(3, f, &i, WEXITED)), i.si_status);
    close(f);
#endif
    say(" gone %ld %d\n", R(stat(path, &st)), first_line(p, "comm", b, sizeof b));
    munmap(m, 4096);
}

static void times(void) {
    struct timespec a, b;
    clock_gettime(CLOCK_MONOTONIC, &a);
    pid_t p = fork();
    if (!p) {
        nap(60);
        _exit(1);
    }
    pid_t q = fork();
    if (!q) {
        nap(30);
        _exit(2);
    }
    int s1, s2;
    pid_t first = wait(&s1), second = wait(&s2);
    clock_gettime(CLOCK_MONOTONIC, &b);
    long ms = (b.tv_sec - a.tv_sec) * 1000 + (b.tv_nsec - a.tv_nsec) / 1000000;
    say("order: %d %d", first == q, second == p);
    say(" %s %s together %d\n", status_text(s1), status_text(s2), ms >= 58 && ms < 89);
    struct itimerval it = {{0, 0}, {5, 0}}, left;
    setitimer(ITIMER_REAL, &it, NULL);
    p = fork();
    if (!p) {
        getitimer(ITIMER_REAL, &left);
        _exit(left.it_value.tv_sec);
    }
    say("timers stay: %s", ends(p));
    getitimer(ITIMER_REAL, &left);
    say(" %d\n", left.it_value.tv_sec > 0 || left.it_value.tv_usec > 0);
    it.it_value.tv_sec = 0;
    setitimer(ITIMER_REAL, &it, NULL);
}

const char* processes(const char* dir) {
    at = 0, number = 1, stop = 0;
    prctl(PR_SET_DUMPABLE, 1);  // an application is not, and nobody could look into its children
    sigset_t none;  // applications have some signals blocked
    sigemptyset(&none), sigprocmask(SIG_SETMASK, &none, NULL);
    basics(dir);
    waiting();
    deaths();
    pipes();
    sockets();
    memory(dir);
    signals();
    groups();
    clones();
    corners();
    odds();
    threads();
    proc();
    times();
    return text;
}

// ---- for the tests in Go ----------------------------------------------------

static int* board;
static pid_t watcher;
int watch(void) {  // a process that counts, until told to stop
    board = shared(4096);
    watcher = fork();
    if (!watcher) {
        int own = 0;
        while (!board[1]) nap(1), own++, board[0] = own;
        _exit(own > 0 ? 50 : 51);
    }
    return watcher > 0;
}
int counted(void) { return nap(20), board[0]; }
int finish(void) {
    int s = 0;
    board[1] = 1;
    return waitpid(watcher, &s, 0) == watcher ? WEXITSTATUS(s) : -errno;
}
const char* command(const char* c) {
    at = 0;
    FILE* f = popen(c, "r");
    if (!f) return say("popen %d", errno), text;
    char b[200];
    while (fgets(b, sizeof b, f)) say("[%s]", b);
    say(" %x", pclose(f));
    return text;
}
int closes(void) {  // the output of a program, in a descriptor that execve closes, and not
    int p[2], n = 0;
    char b[99], *argv[] = {"sh", "-c", "id", NULL};
    for (int i = 0; i < 2; i++) {
        pipe(p);
        pid_t q = fork();
        if (!q) {
            dup2(p[1], 1), fcntl(1, F_SETFD, i ? 0 : FD_CLOEXEC);
            execve("/system/bin/sh", argv, argv + 3);
            _exit(127);
        }
        close(p[1]);
        n = n * 100 + read(p[0], b, sizeof b);
        close(p[0]);
        waitpid(q, NULL, 0);
    }
    return n;
}
static void stays(int s) {
    while (!board[2]) nap(1);
}
int in_handler(void) {  // a child that is in one
    board = shared(4096);
    signal(SIGUSR2, stays);
    watcher = fork();
    if (!watcher) raise(SIGUSR2), _exit(33);
    return nap(10), 0;
}
int leaves_handler(void) {
    int s = 0;
    board[2] = 1;
    return waitpid(watcher, &s, 0) == watcher ? WIFEXITED(s) ? WEXITSTATUS(s) : -WTERMSIG(s) : -errno;
}
static int event = -1;
static pthread_t reader;
static void* reads(void* p) {
    uint64_t v = 0;
    read(event, &v, 8);
    return (void*)(long)v;
}
int reader_starts(void) {
    event = eventfd(0, 0);
    int r = pthread_create(&reader, NULL, reads, NULL);
    return nap(5), r;
}
int reader_gets(int n) {
    uint64_t v = n;
    void* r;
    write(event, &v, 8);
    pthread_join(reader, &r);
    return (long)r;
}
int distinct(void) {  // the ids of a grandchild and of a later child
    int* m = shared(4096);
    pid_t p = fork();
    if (!p) {
        pid_t q = fork();
        if (!q) for (;;) pause();
        m[0] = q;
        for (;;) pause();
    }
    while (!m[0]) nap(1);
    pid_t r = fork();
    if (!r) for (;;) pause();
    int ok = r != m[0] && r != p && m[0] != p;
    kill(m[0], SIGKILL), kill(p, SIGKILL), kill(r, SIGKILL), ends(p), ends(r);
    return munmap(m, 4096), ok;
}
static void* gives(void* p) { return nap(5), p; }
int same_handles(void) {  // 10 if both have the same pthread_t, and 1 if each gets its own
    int* m = shared(4096);
    pthread_t t;
    void* r;
    pid_t p = fork();
    if (!p) {
        pthread_create(&t, NULL, gives, (void*)6);
        *(pthread_t*)&m[2] = t;
        pthread_join(t, &r);
        _exit((long)r);
    }
    pthread_create(&t, NULL, gives, (void*)7);
    pthread_t mine = t;
    nap(40);  // the other makes its own meanwhile, and both end before this one is joined
    pthread_join(t, &r);
    int s;
    waitpid(p, &s, 0);
    int n = (*(pthread_t*)&m[2] == mine) * 10 + ((long)r == 7 && WEXITSTATUS(s) == 6);
    return munmap(m, 4096), n;
}
int swarm(int most) {  // how many there can be
    static pid_t all[200];
    int n = 0;
    while (n < most && (all[n] = fork()) >= 0) {
        if (!all[n]) for (;;) pause();
        n++;
    }
    int e = errno;
    for (int i = 0; i < n; i++) kill(all[i], SIGKILL), waitpid(all[i], NULL, 0);
    return n == most || e == EAGAIN ? n : -e;
}
static volatile int over;
static void ends_it(int s) { over = 1; }
static pid_t loner;
int alone(void) {  // counts in a page that only it has
    int* m = shared(4096);
    signal(SIGUSR2, ends_it);
    loner = fork();
    if (!loner) {
        while (!over) nap(1), m[3]++;
        _exit(m[3] > 200 ? 200 : m[3]);
    }
    return munmap(m, 4096);
}
int rest(int ms) { return nap(ms), 0; }
int alone_ends(void) {
    int s = 0;
    kill(loner, SIGUSR2);
    return waitpid(loner, &s, 0) == loner ? WEXITSTATUS(s) : -errno;
}
// A child that loads a library, and then its parent, at the same address or not.
const char* loads(const char* lib, const char* name) {
    at = 0;
    pid_t p = fork();
    if (!p) {
        void* h = dlopen(lib, RTLD_NOW);
        unsigned long (*f)(unsigned long, const char*, unsigned) = h ? dlsym(h, name) : NULL;
        Dl_info i;
        _exit(f && f(0, "abc", 3) == 0x352441c2 && dladdr(f, &i) && strstr(i.dli_fname, "libz"));
    }
    say("%s", ends(p));
    say(" %d", dlsym(RTLD_DEFAULT, name) != NULL);
    void* h = dlopen(lib, RTLD_NOW);
    unsigned long (*f)(unsigned long, const char*, unsigned) = h ? dlsym(h, name) : NULL;
    Dl_info i = {0};
    say(" %d", f && f(0, "abc", 3) == 0x352441c2);
    say(" %d", dladdr(f, &i) && i.dli_fname && strstr(i.dli_fname, "libz") != NULL);
    return text;
}
#ifndef MAIN
static int own_tls(void* p) {
    uintptr_t v;
#ifdef __aarch64__
    __asm__("mrs %0, tpidr_el0" : "=r"(v));
#else
    __asm__("mrc p15, 0, %0, c13, c0, 3" : "=r"(v));
#endif
    return v == (uintptr_t)p ? 9 : 8;
}
int tls_of_clone(void) {
    static uintptr_t slots[64];
    char* stack = malloc(65536);
    int s = 0;
    pid_t p = clone(own_tls, (char*)((uintptr_t)(stack + 65536) & -16), CLONE_SETTLS | SIGCHLD, &slots[32], NULL, &slots[32]);
    waitpid(p, &s, 0);
    free(stack);
    return WEXITSTATUS(s);
}
#endif
int run_system(const char* c) { return system(c); }
#if __ANDROID_API__ >= 28 || defined MAIN
// Runs a program with its output in a file, and what it was given in it.
const char* spawn(const char* program, const char* out) {
    at = 0;
    extern char** environ;
    posix_spawn_file_actions_t a;
    posix_spawnattr_t t;
    sigset_t all;
    sigemptyset(&all), sigaddset(&all, SIGUSR1);
    posix_spawn_file_actions_init(&a), posix_spawnattr_init(&t);
    posix_spawn_file_actions_addopen(&a, 5, out, O_WRONLY | O_CREAT | O_TRUNC, 0600);
    posix_spawn_file_actions_adddup2(&a, 5, 1), posix_spawn_file_actions_addclose(&a, 5), posix_spawn_file_actions_addchdir_np(&a, "/system");
    posix_spawnattr_setflags(&t, POSIX_SPAWN_SETSIGDEF | POSIX_SPAWN_SETPGROUP), posix_spawnattr_setsigdefault(&t, &all);
    char* argv[] = {"name", "one", "two words", NULL};
    pid_t p = 0;
    int e = posix_spawn(&p, program, &a, &t, argv, environ);
    say("%d %s", e, ends(p));
    posix_spawn_file_actions_destroy(&a), posix_spawnattr_destroy(&t);
    int f = open(out, O_RDONLY);
    char b[200] = "";
    if (f >= 0) read(f, b, 199);
    say(" %s; ", b);
    e = posix_spawnp(&p, "nothing-called-so", NULL, NULL, argv, NULL);
    say("%d %s", e, ends(p));
    sigfillset(&all);  // SIGKILL cannot be changed
    posix_spawnattr_init(&t), posix_spawnattr_setflags(&t, POSIX_SPAWN_SETSIGDEF), posix_spawnattr_setsigdefault(&t, &all);
    e = posix_spawn(&p, program, NULL, &t, argv, environ);
    say(" %d %s", e, ends(p));
    posix_spawn_file_actions_init(&a), posix_spawn_file_actions_addopen(&a, 3, "/no/such/file", O_RDONLY, 0);
    e = posix_spawn(&p, program, &a, NULL, argv, NULL);
    say(" %d %s", e, ends(p));
    return text;
}
#endif
int comes_back(void) {
    pid_t p = fork();
    return p ? atoi(ends(p) + 5) : 12;
}

#ifdef MAIN
int main(void) {
    const char* s = processes("/tmp");
    return fputs(s, stdout) < 0;
}
#endif
