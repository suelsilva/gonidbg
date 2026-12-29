// Test library for the system calls that wait, tick or carry state. As in
// device.c, a function returns a small number that says what went wrong.
//
//   aarch64-linux-android24-clang++ -x c++ -shared -fPIC -O1 -fno-builtin -static-libstdc++ -s -o kernel.so kernel.c
//   armv7a-linux-androideabi24-clang++ -mthumb with the same options and -o kernel-arm32.so
#include <dlfcn.h>
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <pthread.h>
#include <sched.h>
#include <semaphore.h>
#include <signal.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <sys/system_properties.h>
#include <sys/epoll.h>
#include <sys/eventfd.h>
#include <sys/file.h>
#include <sys/mman.h>
#include <sys/prctl.h>
#include <sys/resource.h>
#include <sys/sendfile.h>
#include <sys/signalfd.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <sys/time.h>
#include <sys/timerfd.h>
#include <sys/uio.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>

#define T extern "C" __attribute__((visibility("default")))
#define CHECK(n, x) do { if (!(x)) return -(n); } while (0)
static bool newer() { char v[92] = ""; __system_property_get("ro.build.version.sdk", v); return atoi(v) >= 34; }
static long ms(int clock = CLOCK_MONOTONIC) { struct timespec t; clock_gettime(clock, &t); return t.tv_sec * 1000 + t.tv_nsec / 1000000; }
static pthread_t run(void* (*f)(void*), void* a) { pthread_t t; pthread_create(&t, 0, f, a); return t; }
static long join(pthread_t t) { void* r = 0; pthread_join(t, &r); return (long)r; }

T int read_blocks() {  // reading an empty pipe waits for the writer, on both sides
    static int p[2];
    pipe(p);
    char c[4] = "";
    pthread_t t = run([](void*) -> void* { usleep(3000); return (void*)write(p[1], "abc", 3); }, 0);
    CHECK(1, read(p[0], c, 4) == 3 && !strcmp(c, "abc"));
    join(t);
    t = run([](void*) -> void* { char c; return (void*)read(p[0], &c, 1); }, 0);
    usleep(1000);
    write(p[1], "x", 1);
    CHECK(2, join(t) == 1);
    t = run([](void*) -> void* { usleep(1000); close(p[1]); return 0; }, 0);
    CHECK(3, read(p[0], c, 1) == 0);  // end of file once the last writer goes
    join(t);
    pipe2(p, O_NONBLOCK);
    CHECK(4, read(p[0], c, 1) == -1 && errno == EAGAIN);
    CHECK(5, fcntl(p[0], F_SETFL, 0) == 0 && !(fcntl(p[0], F_GETFL) & O_NONBLOCK));
    close(p[0]);
    signal(SIGPIPE, SIG_IGN);
    CHECK(6, write(p[1], "x", 1) == -1 && errno == EPIPE);
    return 1;
}
T int eventfds() {
    uint64_t v = 0;
    int e = eventfd(3, EFD_SEMAPHORE | EFD_NONBLOCK);
    CHECK(1, read(e, &v, 8) == 8 && v == 1 && read(e, &v, 8) == 8 && read(e, &v, 8) == 8 && read(e, &v, 8) == -1 && errno == EAGAIN);
    static int w;
    w = eventfd(0, 0);
    pthread_t t = run([](void*) -> void* { uint64_t v; read(w, &v, 8); return (void*)v; }, 0);
    usleep(1000);
    v = 41, write(w, &v, 8);
    return join(t) == 41 ? 1 : -2;
}
T int descriptors() {  // the lowest free number, close-on-exec
    int a = open("/dev/null", O_RDONLY | O_CLOEXEC), b = open("/dev/null", O_RDONLY);
    CHECK(1, b == a + 1 && a >= 3 && a < 32);
    CHECK(2, fcntl(a, F_GETFD) == FD_CLOEXEC && fcntl(b, F_GETFD) == 0);
    close(a);
    CHECK(3, open("/dev/zero", O_RDONLY) == a);
    CHECK(4, fcntl(a, F_GETFD) == 0);
    struct flock l = {F_WRLCK, SEEK_SET, 0, 9, 0};
    CHECK(6, fcntl(a, F_SETLK, &l) == 0 && fcntl(a, F_GETLK, &l) == 0 && l.l_type == F_UNLCK && l.l_len == 9);
    l.l_type = 9;
    CHECK(7, fcntl(a, F_SETLK, &l) == -1 && errno == EINVAL && fcntl(a, 4321, 0) == -1 && errno == EINVAL);
    struct itimerval v = {{0, 0}, {0, 1000000}};
    CHECK(8, setitimer(ITIMER_REAL, &v, 0) == -1 && errno == EINVAL);
    return close(a) || close(b) ? -5 : 1;
}
T int timerfds() {
    int t = timerfd_create(CLOCK_MONOTONIC, 0);
    struct itimerspec s = {{0, 10000000}, {0, 25000000}}, g;
    uint64_t n = 0;
    long from = ms();
    timerfd_settime(t, 0, &s, 0);
    timerfd_gettime(t, &g);
    CHECK(1, g.it_interval.tv_nsec == 10000000 && g.it_value.tv_nsec > 0 && g.it_value.tv_nsec <= 25000000);
    CHECK(2, read(t, &n, 8) == 8 && n == 1 && ms() - from >= 25);
    struct pollfd p = {t, POLLIN, 0};
    CHECK(3, poll(&p, 1, 2) == 0);
    CHECK(4, poll(&p, 1, -1) == 1);
    usleep(30000);
    CHECK(5, read(t, &n, 8) == 8 && n >= 3 && n <= 5);
    s.it_value.tv_nsec = 10000000;
    timerfd_settime(t, 0, &s, 0);
    usleep(26000);  // being late does not shift the ones to come
    CHECK(8, read(t, &n, 8) == 8 && n == 2 && timerfd_gettime(t, &g) == 0 && g.it_value.tv_nsec <= 4000000);
    memset(&s, 0, sizeof s);
    s.it_value.tv_sec = -1;
    CHECK(10, timerfd_settime(t, 0, &s, 0) == -1 && errno == EINVAL);
    s.it_value.tv_sec = 0;
    timerfd_settime(t, 0, &s, 0);
    CHECK(6, poll(&p, 1, 50) == 0);
    clock_gettime(CLOCK_MONOTONIC, &s.it_value);
    s.it_value.tv_sec += 2;
    from = ms();
    timerfd_settime(t, TFD_TIMER_ABSTIME, &s, 0);
    int e = epoll_create1(0);
    struct epoll_event ev = {EPOLLIN, {.fd = t}};
    epoll_ctl(e, EPOLL_CTL_ADD, t, &ev);
    CHECK(7, epoll_wait(e, &ev, 1, 1000) == 0 && epoll_wait(e, &ev, 1, 5000) == 1);
    from = ms() - from;
    return from >= 1990 && from < 2100 ? 1 : (int)from;
}
T int epoll_modes() {
    int p[2], e = epoll_create1(0);
    pipe2(p, O_NONBLOCK);
    char c[4];
    struct epoll_event ev = {EPOLLIN | EPOLLET, {.fd = 1}}, out = {EPOLLOUT | EPOLLET, {.fd = 2}}, got[4];
    epoll_ctl(e, EPOLL_CTL_ADD, p[0], &ev), epoll_ctl(e, EPOLL_CTL_ADD, p[1], &out);
    CHECK(1, epoll_wait(e, got, 4, 0) == 1 && got[0].data.fd == 2);  // writable: said once
    CHECK(2, epoll_wait(e, got, 4, 0) == 0);
    write(p[1], "ab", 2);
    int n = epoll_wait(e, got, 4, 0);
    CHECK(3, n >= 1 && got[0].data.fd == 1);
    CHECK(4, epoll_wait(e, got, 4, 0) == 0);  // still unread, but nothing new
    write(p[1], "c", 1);
    CHECK(5, epoll_wait(e, got, 4, 0) >= 1 && got[0].data.fd == 1);
    read(p[0], c, 4);
    CHECK(6, epoll_wait(e, got, 4, 0) == 0);
    write(p[1], "d", 1);
    CHECK(7, epoll_wait(e, got, 4, 0) >= 1 && got[0].data.fd == 1);
    ev.events = EPOLLIN | EPOLLONESHOT;
    epoll_ctl(e, EPOLL_CTL_MOD, p[0], &ev), epoll_ctl(e, EPOLL_CTL_DEL, p[1], 0);
    CHECK(8, epoll_wait(e, got, 4, 0) == 1 && epoll_wait(e, got, 4, 0) == 0);
    write(p[1], "e", 1);
    CHECK(9, epoll_wait(e, got, 4, 0) == 0);
    epoll_ctl(e, EPOLL_CTL_MOD, p[0], &ev);
    return epoll_wait(e, got, 4, 0) == 1 ? 1 : -10;
}
static volatile int ticks, lastval;
static void tick(int, siginfo_t* i, void*) { ticks++, lastval = i->si_value.sival_int; }
T int posix_timers() {
    struct sigaction a = {};
    a.sa_sigaction = tick, a.sa_flags = SA_SIGINFO;
    sigaction(SIGUSR1, &a, 0), sigaction(SIGALRM, &a, 0);
    struct sigevent e = {};
    e.sigev_notify = SIGEV_SIGNAL, e.sigev_signo = SIGUSR1, e.sigev_value.sival_int = 77;
    timer_t t;
    CHECK(1, timer_create(CLOCK_MONOTONIC, &e, &t) == 0);
    struct itimerspec s = {{0, 5000000}, {0, 5000000}};
    ticks = 0;
    timer_settime(t, 0, &s, 0);
    for (int i = 0; i < 6; i++) usleep(5000);
    CHECK(2, ticks >= 4 && ticks <= 7 && lastval == 77);
    CHECK(3, timer_delete(t) == 0 && timer_delete(t) == -1);
    ticks = 0;
    struct itimerval v = {{0, 0}, {0, 3000}};
    setitimer(ITIMER_REAL, &v, 0);
    int r = poll(0, 0, 1000);  // interrupted
    return r == -1 && errno == EINTR && ticks == 1 ? 1 : -4;
}
T int timer_thread() {  // bionic's SIGEV_THREAD: a thread in sigtimedwait
    static volatile int got;
    struct sigevent e = {};
    e.sigev_notify = SIGEV_THREAD, e.sigev_value.sival_int = 5;
    e.sigev_notify_function = [](union sigval v) { got += v.sival_int; };
    timer_t t;
    got = 0;
    CHECK(1, timer_create(CLOCK_MONOTONIC, &e, &t) == 0);
    struct itimerspec s = {{0, 0}, {0, 2000000}};
    timer_settime(t, 0, &s, 0);
    for (int i = 0; i < 10 && !got; i++) usleep(1000);
    return got == 5 ? 1 : -2;
}
T int signalfds() {
    sigset_t s;
    sigemptyset(&s), sigaddset(&s, SIGUSR2);
    sigprocmask(SIG_BLOCK, &s, 0);
    static int f;
    f = signalfd(-1, &s, 0);
    struct signalfd_siginfo i = {};
    raise(SIGUSR2);
    CHECK(1, read(f, &i, sizeof i) == sizeof i && i.ssi_signo == SIGUSR2);
    pthread_t t = run([](void*) -> void* { usleep(1000); kill(getpid(), SIGUSR2); return 0; }, 0);
    CHECK(2, read(f, &i, sizeof i) == sizeof i);
    join(t);
    union sigval v = {.sival_int = 9};
    siginfo_t si;
    sigqueue(getpid(), SIGUSR2, v);
    CHECK(3, sigwaitinfo(&s, &si) == SIGUSR2 && si.si_value.sival_int == 9);
    struct timespec z = {0, 5000000};
    long from = ms();
    CHECK(4, sigtimedwait(&s, 0, &z) == -1 && errno == EAGAIN && ms() - from >= 5);
    return sigprocmask(SIG_UNBLOCK, &s, 0) == 0;
}
T int suspends() {
    struct sigaction a = {};
    a.sa_sigaction = tick, a.sa_flags = SA_SIGINFO;
    sigaction(SIGUSR1, &a, 0);
    sigset_t block, none, now;
    sigemptyset(&none), sigemptyset(&block), sigaddset(&block, SIGUSR1);
    sigprocmask(SIG_BLOCK, &block, 0);
    ticks = 0;
    raise(SIGUSR1);
    CHECK(1, ticks == 0);
    CHECK(2, sigsuspend(&none) == -1 && errno == EINTR && ticks == 1);
    sigprocmask(0, 0, &now);
    CHECK(3, sigismember(&now, SIGUSR1));  // and the mask is back
    sigprocmask(SIG_UNBLOCK, &block, 0);
    return 1;
}
T int socketpairs() {
    static int s[2];
    char b[16] = "";
    CHECK(1, socketpair(AF_UNIX, SOCK_STREAM, 0, s) == 0);
    write(s[0], "ab", 2), send(s[0], "cd", 2, 0);
    CHECK(2, recv(s[1], b, 16, MSG_PEEK) == 4 && read(s[1], b, 3) == 3 && read(s[1], b, 3) == 1);
    CHECK(3, recv(s[1], b, 1, MSG_DONTWAIT) == -1 && errno == EAGAIN);
    pthread_t t = run([](void*) -> void* { char c = 0; read(s[0], &c, 1); return (void*)(long)c; }, 0);
    usleep(500);
    write(s[1], "z", 1);
    CHECK(4, join(t) == 'z');
    shutdown(s[0], SHUT_WR);
    CHECK(5, read(s[1], b, 1) == 0);
    close(s[0]);
    signal(SIGPIPE, SIG_IGN);
    CHECK(6, write(s[1], b, 1) == -1 && errno == EPIPE);
    socketpair(AF_UNIX, SOCK_SEQPACKET, 0, s);
    struct iovec v[2] = {{(void*)"hel", 3}, {(void*)"lo", 2}};
    struct msghdr m = {};
    m.msg_iov = v, m.msg_iovlen = 2;
    CHECK(7, sendmsg(s[0], &m, 0) == 5 && writev(s[0], v, 2) == 5);
    v[0] = (struct iovec){b, 2}, v[1] = (struct iovec){b + 8, 2};
    char control[64];
    m.msg_control = control, m.msg_controllen = sizeof control;
    CHECK(8, recvmsg(s[1], &m, 0) == 4 && m.msg_flags == MSG_TRUNC && m.msg_controllen == 0 && b[1] == 'e' && b[9] == 'l');
    CHECK(9, recv(s[1], b, 16, 0) == 5);  // the messages do not run together
    struct mmsghdr mm[2] = {};
    struct iovec w[2] = {{(void*)"one", 3}, {(void*)"four", 4}};
    for (int i = 0; i < 2; i++) mm[i].msg_hdr.msg_iov = &w[i], mm[i].msg_hdr.msg_iovlen = 1;
    CHECK(13, sendmmsg(s[0], mm, 2, 0) == 2 && mm[1].msg_len == 4);
    w[0] = {b, 8}, w[1] = {b + 8, 8};
    CHECK(14, recvmmsg(s[1], mm, 2, 0, 0) == 2 && mm[0].msg_len == 3 && !memcmp(b + 8, "four", 4));
    int type = 0;
    socklen_t n = 4;
    CHECK(10, getsockopt(s[0], SOL_SOCKET, SO_TYPE, &type, &n) == 0 && type == SOCK_SEQPACKET);
    CHECK(11, getsockopt(0, SOL_SOCKET, SO_TYPE, &type, &n) == -1);
    return socket(AF_INET, SOCK_STREAM, 0) == -1 && errno == EACCES ? 1 : -12;  // still no network
}
T int files() {
    const char* p = "/data/local/tmp/f";
    int f = open(p, O_RDWR | O_CREAT | O_TRUNC, 0600);
    struct stat s;
    CHECK(1, f >= 0 && write(f, "0123456789", 10) == 10 && fchmod(f, 0640) == 0 && fstat(f, &s) == 0 && (s.st_mode & 07777) == 0640);
    CHECK(2, chmod(p, 0444) == 0 && stat(p, &s) == 0 && (s.st_mode & 07777) == 0444 && S_ISREG(s.st_mode));
    CHECK(3, time(0) - s.st_mtime <= 5 && time(0) - s.st_mtime >= 0);
    struct timespec t[2] = {{0, UTIME_OMIT}, {1234567, 89}};
    CHECK(4, utimensat(AT_FDCWD, p, t, 0) == 0 && stat(p, &s) == 0 && s.st_mtim.tv_sec == 1234567 && s.st_mtim.tv_nsec == 89);
    CHECK(5, truncate(p, 4) == 0 && stat(p, &s) == 0 && s.st_size == 4 && truncate("/no/such", 1) == -1 && errno == ENOENT);
    CHECK(6, posix_fallocate(f, 0, 100) == 0 && fstat(f, &s) == 0 && s.st_size == 100);
    CHECK(7, chown(p, getuid(), -1) == 0 && chown(p, 0, 0) == -1 && errno == EPERM && chmod("/no/such", 0) == -1);
    int g = open("/data/local/tmp/g", O_RDWR | O_CREAT | O_TRUNC, 0600);
    off_t o = 1;
    CHECK(8, sendfile(g, f, &o, 3) == 3 && o == 4);
    char b[8] = "";
    struct iovec v[2] = {{b, 1}, {b + 4, 2}};
    CHECK(9, syscall(__NR_preadv, g, v, 2, 0, 0) == 3 && b[0] == '1' && b[4] == '2' && b[5] == '3');
    CHECK(10, flock(f, LOCK_EX) == 0 && flock(999, LOCK_EX) == -1 && errno == EBADF);
    CHECK(11, stat("/system/build.prop", &s) == 0 && s.st_mtime > 1000000000);
    unlink(p), unlink("/data/local/tmp/g");
    return close(f) || close(g) ? -12 : 1;
}
T int directories() {
    char d[64];
    CHECK(1, getcwd(d, 64) && !strcmp(d, "/"));
    CHECK(2, chdir("/system") == 0 && getcwd(d, 64) && !strcmp(d, "/system") && access("build.prop", F_OK) == 0);
    CHECK(3, chdir("build.prop") == -1 && errno == ENOTDIR && chdir("nope") == -1 && errno == ENOENT);
    int f = open("/proc", O_RDONLY | O_DIRECTORY);
    CHECK(4, fchdir(f) == 0 && access("build.prop", F_OK) == -1);
    CHECK(5, umask(022) == 077 && umask(077) == 022);
    return close(f) ? -6 : 1;
}
T int memory() {
    int f = syscall(__NR_memfd_create, "x", 0);
    CHECK(1, f >= 0 && ftruncate(f, 8192) == 0);
    char* m = (char*)mmap(0, 8192, PROT_READ | PROT_WRITE, MAP_PRIVATE, f, 0);
    unsigned char v[2] = {};
    CHECK(2, m != MAP_FAILED && mincore(m, 8192, v) == 0 && v[0] == 1 && mlock(m, 1) == 0 && msync(m, 8192, MS_SYNC) == 0);
    munmap(m, 8192);
    CHECK(3, mincore(m, 8192, v) == -1 && errno == ENOMEM);
    char link[64] = "", path[32];
    strcpy(path, "/proc/self/fd/"), path[14] = '0' + f, path[15] = 0;
    readlink(path, link, 63);
    return !strcmp(link, "/memfd:x (deleted)") ? 1 : -4;
}
T int identity() {
    struct rlimit l;
    cpu_set_t s;
    struct sched_param p = {1};
    CHECK(1, setuid(getuid()) == 0 && setuid(0) == -1 && errno == EPERM && setresgid(-1, -1, -1) == 0);
    CHECK(2, sched_getscheduler(0) == SCHED_OTHER && sched_setscheduler(0, SCHED_FIFO, &p) == -1 && errno == EPERM);
    CHECK(3, sched_get_priority_max(SCHED_FIFO) == 99 && sched_get_priority_min(SCHED_RR) == 1 && sched_get_priority_max(SCHED_OTHER) == 0);
    CPU_ZERO(&s);
    CPU_SET(2, &s);
    CHECK(4, sched_setaffinity(0, sizeof s, &s) == 0 && sched_getaffinity(0, sizeof s, &s) == 0 && CPU_COUNT(&s) == 1);
    memset(&s, 0xff, sizeof s), sched_setaffinity(0, sizeof s, &s);
    CHECK(5, getpriority(PRIO_PROCESS, 0) == 0 && setpriority(PRIO_PROCESS, 0, 5) == 0 && getpriority(PRIO_PROCESS, 0) == 5);
    CHECK(6, setpriority(PRIO_PROCESS, 0, -5) == 0 && getpriority(PRIO_PROCESS, 0) == -5 && getrlimit(RLIMIT_NICE, &l) == 0 && l.rlim_cur == 40);
    int st;
    CHECK(7, wait(&st) == -1 && errno == ECHILD);
    CHECK(8, getrlimit(RLIMIT_NOFILE, &l) == 0 && l.rlim_cur == (newer() ? 32768 : 1024));
    char* av[] = {(char*)"sh", 0};
    return execv("/system/bin/sh", av) == -1 && errno == (newer() ? EACCES : ENOENT) ? 1 : -9;
}
static volatile int dtors;
static pthread_key_t key;
struct Local { int v; ~Local() { dtors += 100 * v; } };
static thread_local Local local{0};
T int threads() {
    pthread_key_create(&key, [](void* p) { dtors += (long)p; });
    dtors = 0;
    CHECK(1, join(run([](void*) -> void* { pthread_setspecific(key, (void*)3L); local.v = 1; return (void*)7L; }, 0)) == 7);
    CHECK(2, dtors == 103);  // both kinds of destructor, on return from the routine
    pthread_t t = run([](void* p) -> void* { return (void*)(long)(pthread_equal(pthread_self(), *(pthread_t*)p)); }, &t);
    CHECK(3, join(t) == 1);
    CHECK(4, pthread_join(t, 0) == ESRCH);
    struct sigaction a = {};
    a.sa_sigaction = tick, a.sa_flags = SA_SIGINFO;
    sigaction(SIGUSR1, &a, 0);
    ticks = 0;
    t = run([](void*) -> void* { while (!ticks) sched_yield(); return (void*)(long)ticks; }, 0);
    CHECK(5, pthread_kill(t, SIGUSR1) == 0 && join(t) == 1);
    static volatile int stop;
    stop = 0;
    t = run([](void*) -> void* { while (!stop) sched_yield(); char n[17]; prctl(PR_GET_NAME, n); return (void*)(long)!strcmp(n, "other"); }, 0);
    CHECK(12, pthread_setname_np(t, "other") == 0);
    stop = 1;
    CHECK(13, join(t) == 1);
    pthread_setspecific(key, (void*)0x1234567L);  // where a Go library looks for it
    void** slots = (void**)__builtin_thread_pointer();
    int at_slot = 0;
    while (at_slot < 384 && slots[at_slot] != (void*)0x1234567L) at_slot++;
    // Since Android 10 it uses a slot that is there for it instead.
    CHECK(14, dlsym(RTLD_DEFAULT, "android_get_device_api_level") ? slots[2] == 0 : at_slot < 384);
    pthread_setspecific(key, 0);
    pthread_attr_t at, got;
    pthread_attr_init(&at), pthread_attr_setstacksize(&at, 4 << 20);
    CHECK(6, pthread_create(&t, &at, [](void*) -> void* {
        volatile char big[3 << 20];
        for (int i = 0; i < (int)sizeof big; i += 4096) big[i] = 1;
        pthread_attr_t me;
        void* base;
        size_t size;
        pthread_getattr_np(pthread_self(), &me), pthread_attr_getstack(&me, &base, &size);
        return (void*)(long)(size >= 4 << 20 && (char*)&me > base && (char*)&me < (char*)base + size);
    }, 0) == 0 && join(t) == 1);
    CHECK(7, pthread_getattr_np(pthread_self(), &got) == 0);
    void* base;
    size_t size;
    pthread_attr_getstack(&got, &base, &size);
    CHECK(8, (char*)&got > base && (char*)&got < (char*)base + size);
    pthread_attr_setdetachstate(&at, PTHREAD_CREATE_DETACHED);
    static volatile int ran;
    ran = 0;
    CHECK(9, pthread_create(&t, &at, [](void*) -> void* { ran = 1; return 0; }, 0) == 0);
    CHECK(10, pthread_join(t, 0) == EINVAL);
    while (!ran) sched_yield();
    t = run([](void*) -> void* { return 0; }, 0);
    return pthread_detach(t) == 0 && pthread_detach(t) == EINVAL ? 1 : -11;
}
T int thread_clock() {  // a thread that sleeps sees the time pass
    return join(run([](void*) -> void* { long a = ms(); usleep(50000); return (void*)(ms() - a); }, 0));
}
T int read_blocks_none() { return join(run([](void*) -> void* { return (void*)1L; }, 0)); }
