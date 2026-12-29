// What threads, signals and the system calls around them answer. Each probe writes lines
// of text that are the same on every system that does it right. threads.txt has those of
// Android 12's emulator image, where this ran as a program of its own, for x86-64; the
// lines of fifos are those of root, since the policy keeps the shell from making pipes,
// and the refusal of bpf that of the shell.
// threads-32.txt is from the same source built for i686, with a newer libc in it.
//
//   aarch64-linux-android31-clang++ -std=c++20 -Os -w -static-libstdc++ -s -shared -fPIC -o threads.so threads.cc
//   armv7a-linux-androideabi31-clang++ with the same options and -o threads-arm32.so
//   x86_64-linux-android31-clang++ -std=c++20 -Os -w -static-libstdc++ -DMAIN -o threads threads.cc
//   adb shell /data/local/tmp/threads /data/local/tmp/dir
#include <atomic>
#include <condition_variable>
#include <future>
#include <mutex>
#include <shared_mutex>
#include <string>
#include <thread>
#include <vector>
#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <pthread.h>
#include <sched.h>
#include <semaphore.h>
#include <setjmp.h>
#include <signal.h>
#include <spawn.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/epoll.h>
#include <sys/eventfd.h>
#include <sys/inotify.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <sys/mount.h>
#include <sys/prctl.h>
#include <sys/resource.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/swap.h>
#include <sys/syscall.h>
#include <sys/time.h>
#include <sys/timex.h>
#include <sys/uio.h>
#include <sys/wait.h>
#include <sys/xattr.h>
#include <sys/fsuid.h>
#include <sys/klog.h>
#include <linux/capability.h>
#include <linux/futex.h>
#include <threads.h>
#include <time.h>
#include <unistd.h>
#include <grp.h>
extern "C" int capget(cap_user_header_t, cap_user_data_t);
extern "C" int capset(cap_user_header_t, const cap_user_data_t);

static char text[1 << 16];
static size_t used;
static std::string dir;
static void out(const char* f, ...) {
    va_list v;
    va_start(v, f);
    used += vsnprintf(text + used, sizeof text - used, f, v);
    va_end(v);
}
#define E(x) (errno = 0, ((long)(x)) == -1 ? -errno : 0)            // 0 or the error
#define V(x) (errno = 0, [&] { long r_ = (long)(x); return r_ == -1 ? (long)-errno : r_; }())
static timespec in_ms(clockid_t c, long ms) {
    timespec t;
    clock_gettime(c, &t);
    t.tv_nsec += ms * 1000000, t.tv_sec += t.tv_nsec / 1000000000, t.tv_nsec %= 1000000000;
    return t;
}
static long now_ms() { timespec t; clock_gettime(CLOCK_MONOTONIC, &t); return t.tv_sec * 1000 + t.tv_nsec / 1000000; }
static void nap(long ms) { timespec t{ms / 1000, ms % 1000 * 1000000}; while (nanosleep(&t, &t) && errno == EINTR) {} }
template <class F> static pthread_t go(F f, pthread_attr_t* a = nullptr) {
    pthread_t t;
    auto* p = new F(f);
    int r = pthread_create(&t, a, [](void* v) -> void* { F g = *(F*)v; delete (F*)v; return (void*)(long)g(); }, p);
    if (r) { out("create %d\n", r); return 0; }
    return t;
}
static long join(pthread_t t) { void* r = (void*)-77L; int e = pthread_join(t, &r); return e ? -1000 - e : (long)r; }
static volatile int hits, last_signo, last_code, last_value;
static volatile pid_t on_tid;
static void count(int s, siginfo_t* i, void*) { hits++; last_signo = s; last_code = i->si_code; last_value = i->si_value.sival_int; on_tid = gettid(); }
static void handle(int s, int flags = 0) { struct sigaction a{}; a.sa_sigaction = count; a.sa_flags = SA_SIGINFO | flags; sigaction(s, &a, nullptr); hits = 0; }

static void attrs() {
    pthread_attr_t a;
    pthread_attr_init(&a);
    int v; size_t s; void* p; sched_param sp;
    pthread_attr_getdetachstate(&a, &v), out("detach %d\n", v);
    pthread_attr_getinheritsched(&a, &v), out("inherit %d\n", v);
    pthread_attr_getschedpolicy(&a, &v), out("policy %d\n", v);
    pthread_attr_getschedparam(&a, &sp), out("prio %d\n", sp.sched_priority);
    pthread_attr_getguardsize(&a, &s), out("guard %d\n", s >= 4096);
    pthread_attr_getstacksize(&a, &s), out("stack %zu\n", s >> 10);
    out("too small %d\n", pthread_attr_setstacksize(&a, 100));
    out("bad detach %d\n", pthread_attr_setdetachstate(&a, 9));
    out("scope %d\n", pthread_attr_setscope(&a, PTHREAD_SCOPE_PROCESS));
    pthread_attr_t me;
    out("main attr %d\n", pthread_getattr_np(pthread_self(), &me));
    pthread_attr_getstack(&me, &p, &s);
    out("main inside %d\n", (char*)&me > (char*)p && (char*)&me < (char*)p + s);
    out("thread %ld\n", join(go([] {
        pthread_attr_t me; void* p; size_t s, g;
        pthread_getattr_np(pthread_self(), &me), pthread_attr_getstack(&me, &p, &s), pthread_attr_getguardsize(&me, &g);
        int d; pthread_attr_getdetachstate(&me, &d);
        return (long)((char*)&me > (char*)p && (char*)&me < (char*)p + s) + 2 * (s >= 900 << 10 && s < 2 << 20) + 4 * (g >= 4096) + 8 * d;
    })));
}
static void own_stack() {
    size_t n = 256 << 10;
    char* m = (char*)mmap(0, n, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
    pthread_attr_t a;
    pthread_attr_init(&a);
    out("set %d\n", pthread_attr_setstack(&a, m, n));
    long r = join(go([=] { char c; pthread_attr_t me; void* p; size_t s; pthread_getattr_np(pthread_self(), &me); pthread_attr_getstack(&me, &p, &s);
        return (long)(&c > m && &c < m + n) + 2 * (p == m) + 4 * (s <= n); }, &a));
    out("in it %ld\n", r);
    m[0] = 1;  // still there after the thread
    out("mine %d\n", munmap(m, n));
}
static void joins() {
    static sem_t s;
    sem_init(&s, 0, 0);
    pthread_t t = go([] { sem_wait(&s); return 5; });
    out("detach %d\n", pthread_detach(t));
    out("detach again %d\n", pthread_detach(t));
    out("join detached %d\n", pthread_join(t, 0));
    sem_post(&s);
    out("join self %d\n", pthread_join(pthread_self(), 0));
    t = go([] { return 6; });
    nap(20);
    out("kill of a finished one %d\n", pthread_kill(t, 0) == 0 || pthread_kill(t, 0) == ESRCH);
    out("join %ld\n", join(t));
    static pthread_t a, b;
    a = go([] { nap(10); return 7; });
    b = go([] { return join(a) + 1; });
    out("chain %ld\n", join(b));
    out("exit code %ld\n", join(go([] { struct D { ~D() { out("cleanup of C++\n"); } } d; pthread_cleanup_push([](void* p) { out("cleanup %ld\n", (long)p); }, (void*)9L); pthread_exit((void*)11L); pthread_cleanup_pop(0); return 0; })));
}
static void mutexes() {
    for (int type : {PTHREAD_MUTEX_NORMAL, PTHREAD_MUTEX_RECURSIVE, PTHREAD_MUTEX_ERRORCHECK})
        for (int pi : {PTHREAD_PRIO_NONE, PTHREAD_PRIO_INHERIT}) {
            pthread_mutexattr_t a;
            pthread_mutexattr_init(&a), pthread_mutexattr_settype(&a, type);
            out("type %d pi %d: %d", type, pi, pthread_mutexattr_setprotocol(&a, pi));
            static pthread_mutex_t m;
            out(" %d", pthread_mutex_init(&m, &a));
            out(" lock %d", pthread_mutex_lock(&m));
            out(" try %d", pthread_mutex_trylock(&m));
            if (type != PTHREAD_MUTEX_NORMAL) out(" again %d", pthread_mutex_lock(&m));
            out(" other: %ld", join(go([] { timespec t = in_ms(CLOCK_REALTIME, 5), u = in_ms(CLOCK_MONOTONIC, 5);
                return pthread_mutex_trylock(&m) * 1000000L + pthread_mutex_timedlock(&m, &t) * 1000L + pthread_mutex_timedlock_monotonic_np(&m, &u); })));
            out(" unlock by other %ld", type == PTHREAD_MUTEX_NORMAL ? 0 : join(go([] { return pthread_mutex_unlock(&m); })));
            out(" unlock %d", pthread_mutex_unlock(&m));
            if (type == PTHREAD_MUTEX_RECURSIVE) out(" %d %d", pthread_mutex_unlock(&m), pthread_mutex_unlock(&m));
            out(" more %d", type == PTHREAD_MUTEX_NORMAL ? 0 : pthread_mutex_unlock(&m));
            static long n;
            n = 0;
            pthread_t t[4];
            for (auto& x : t) x = go([] { for (int i = 0; i < 300; i++) { pthread_mutex_lock(&m); long v = n; if (i % 50 == 0) sched_yield(); n = v + 1; pthread_mutex_unlock(&m); } return 0; });
            for (auto x : t) join(x);
            out(" sum %ld", n);
            pthread_mutex_lock(&m), out(" destroy busy %d", pthread_mutex_destroy(&m)), pthread_mutex_unlock(&m);
            out(" destroy %d\n", pthread_mutex_destroy(&m));
        }
}
static void rwlocks() {
    for (int kind : {PTHREAD_RWLOCK_PREFER_READER_NP, PTHREAD_RWLOCK_PREFER_WRITER_NONRECURSIVE_NP}) {
        pthread_rwlockattr_t a;
        pthread_rwlockattr_init(&a), out("kind %d", pthread_rwlockattr_setkind_np(&a, kind));
        static pthread_rwlock_t l;
        pthread_rwlock_init(&l, &a);
        out(" rd %d %d", pthread_rwlock_rdlock(&l), pthread_rwlock_tryrdlock(&l));
        out(" trywr %d", pthread_rwlock_trywrlock(&l));
        out(" timed %ld", join(go([] { timespec t = in_ms(CLOCK_REALTIME, 5); return pthread_rwlock_timedwrlock(&l, &t); })));
        pthread_rwlock_unlock(&l), pthread_rwlock_unlock(&l);
        out(" wr %d again %d rd %d", pthread_rwlock_wrlock(&l), pthread_rwlock_wrlock(&l), pthread_rwlock_rdlock(&l));
        out(" other unlock %ld", join(go([] { return pthread_rwlock_unlock(&l); })));
        static volatile int got;
        got = 0;
        pthread_t r = go([] { pthread_rwlock_rdlock(&l); int v = got; pthread_rwlock_unlock(&l); return v; });
        nap(5), got = 42;
        out(" unlock %d", pthread_rwlock_unlock(&l));
        out(" reader %ld destroy %d\n", join(r), pthread_rwlock_destroy(&l));
    }
}
static void conds() {
    static pthread_mutex_t m = PTHREAD_MUTEX_INITIALIZER;
    static pthread_cond_t c;
    pthread_condattr_t a;
    pthread_condattr_init(&a), out("clock %d", pthread_condattr_setclock(&a, CLOCK_MONOTONIC));
    pthread_cond_init(&c, &a);
    pthread_mutex_lock(&m);
    timespec t = in_ms(CLOCK_MONOTONIC, 10), u = in_ms(CLOCK_REALTIME, 10), past{1, 0}, bad{1, 2000000000};
    long s = now_ms();
    out(" timed %d", pthread_cond_timedwait(&c, &m, &t)), out(" late %d", now_ms() - s >= 9);
    out(" clockwait %d", pthread_cond_clockwait(&c, &m, CLOCK_REALTIME, &u));
    out(" past %d bad %d\n", pthread_cond_timedwait(&c, &m, &past), pthread_cond_timedwait(&c, &m, &bad));
    static int ready, woken, go_on;
    pthread_t w[4];
    pthread_mutex_unlock(&m);
    for (auto& x : w) x = go([] { pthread_mutex_lock(&m); ready++; while (!go_on) pthread_cond_wait(&c, &m); go_on--; woken++; pthread_mutex_unlock(&m); return 1; });
    for (;;) { pthread_mutex_lock(&m); bool all = ready == 4; pthread_mutex_unlock(&m); if (all) break; nap(1); }
    pthread_mutex_lock(&m), go_on = 1, pthread_cond_signal(&c), pthread_mutex_unlock(&m), nap(20);
    out("one %d", woken);
    pthread_mutex_lock(&m), go_on = 3, pthread_cond_broadcast(&c), pthread_mutex_unlock(&m);
    for (auto x : w) join(x);
    out(" all %d destroy %d\n", woken, pthread_cond_destroy(&c));
}
static void others() {
    static pthread_barrier_t b;
    out("barrier %d %d", pthread_barrier_init(&b, 0, 0), pthread_barrier_init(&b, 0, 3));
    pthread_t t[6];
    for (auto& x : t) x = go([] { return pthread_barrier_wait(&b) == PTHREAD_BARRIER_SERIAL_THREAD; });
    long serial = 0;
    for (auto x : t) serial += join(x);
    out(" serial %ld destroy %d\n", serial, pthread_barrier_destroy(&b));
    static pthread_spinlock_t s;
    pthread_spin_init(&s, 0);
    out("spin %d %d %d\n", pthread_spin_lock(&s), pthread_spin_trylock(&s), pthread_spin_unlock(&s));
    static sem_t e;
    int v;
    sem_init(&e, 0, 2), sem_wait(&e), sem_wait(&e);
    out("sem try %d", E(sem_trywait(&e)));
    timespec d = in_ms(CLOCK_REALTIME, 5), m = in_ms(CLOCK_MONOTONIC, 5);
    out(" timed %d", E(sem_timedwait(&e, &d))), out(" mono %d", E(sem_timedwait_monotonic_np(&e, &m)));
    pthread_t w = go([] { return sem_wait(&e); });
    nap(5), sem_post(&e);
    out(" woken %ld", join(w)), sem_getvalue(&e, &v), out(" value %d", v);
    out(" named %d\n", E(sem_open("/x", O_CREAT, 0600, 1) == SEM_FAILED ? -1 : 0));
    static pthread_once_t o = PTHREAD_ONCE_INIT;
    static int runs;
    for (auto& x : t) x = go([] { pthread_once(&o, [] { nap(3); runs++; }); return runs; });
    long sum = 0;
    for (auto x : t) sum += join(x);
    out("once %d %ld\n", runs, sum);
}
static int dtor_runs;
static pthread_key_t again;
static void keys() {
    pthread_key_t k[200];
    int n = 0, r = 0;
    while (n < 200 && !(r = pthread_key_create(&k[n], 0))) n++;
    out("many %d error %d\n", n > 100, r);
    for (int i = 0; i < n; i++) pthread_key_delete(k[i]);
    out("delete again %d set %d get %p\n", pthread_key_delete(k[0]), pthread_setspecific(k[0], &n), pthread_getspecific(k[0]));
    pthread_key_create(&again, [](void* p) { dtor_runs++; pthread_setspecific(again, p); });
    join(go([] { pthread_setspecific(again, &again); return 0; }));
    out("rounds %d\n", dtor_runs);
    static pthread_key_t fresh;
    pthread_setspecific(again, 0), pthread_key_delete(again);
    pthread_key_create(&fresh, 0);
    out("fresh %p\n", pthread_getspecific(fresh));
}
static void names() {
    static sem_t s;
    sem_init(&s, 0, 0);
    prctl(PR_SET_NAME, "parent");
    pthread_t t = go([] { char n[20] = {}; prctl(PR_GET_NAME, n); out("inherits %s\n", n); sem_wait(&s); prctl(PR_GET_NAME, n); out("now %s\n", n); return 0; });
    nap(5);
    char b[64] = {};
    out("too long %d", pthread_setname_np(t, "0123456789abcdef"));
    out(" set %d", pthread_setname_np(t, "a name")), out(" get %d", pthread_getname_np(t, b, sizeof b)), out(" %s short %d\n", b, pthread_getname_np(t, b, 3));
    char p[64];
    snprintf(p, sizeof p, "/proc/self/task/%d/comm", pthread_gettid_np(t));
    int f = open(p, O_RDONLY);
    memset(b, 0, sizeof b), out("comm %ld %s", (long)read(f, b, 60), b), close(f);
    int tasks = 0;
    DIR* d = opendir("/proc/self/task");
    while (dirent* e = readdir(d)) tasks += e->d_name[0] != '.';
    closedir(d);
    FILE* st = fopen("/proc/self/status", "r");
    int threads = 0;
    while (fgets(b, sizeof b, st)) sscanf(b, "Threads: %d", &threads);
    fclose(st);
    snprintf(p, sizeof p, "/proc/self/task/%d/status", pthread_gettid_np(t));
    st = fopen(p, "r");
    int pid = 0, tgid = 0; char name[32] = {};
    while (st && fgets(b, sizeof b, st)) sscanf(b, "Pid: %d", &pid), sscanf(b, "Tgid: %d", &tgid), sscanf(b, "Name: %31[^\n]", name);
    if (st) fclose(st);
    out("tasks %d threads %d status %d %d %s\n", tasks, threads, pid == pthread_gettid_np(t), tgid == getpid(), name);
    sem_post(&s), join(t);
}
static void scheduling() {
    int p; sched_param s{};
    out("get %d", pthread_getschedparam(pthread_self(), &p, &s)), out(" %d %d\n", p, s.sched_priority);
    s.sched_priority = 0, out("other %d", pthread_setschedparam(pthread_self(), SCHED_OTHER, &s));
    s.sched_priority = 5, out(" other 5 %d", pthread_setschedparam(pthread_self(), SCHED_OTHER, &s));
    out(" fifo %d", pthread_setschedparam(pthread_self(), SCHED_FIFO, &s)), out(" prio %d\n", pthread_setschedprio(pthread_self(), 3));
    pthread_attr_t a;
    pthread_attr_init(&a), pthread_attr_setinheritsched(&a, PTHREAD_EXPLICIT_SCHED), pthread_attr_setschedpolicy(&a, SCHED_FIFO), pthread_attr_setschedparam(&a, &s);
    pthread_t t;
    out("explicit fifo %d\n", pthread_create(&t, &a, [](void*) -> void* { return 0; }, 0));
    pthread_attr_setschedpolicy(&a, SCHED_BATCH), s.sched_priority = 0, pthread_attr_setschedparam(&a, &s);
    out("explicit batch %ld\n", join(go([] { return sched_getscheduler(0); }, &a)));
    out("batch %d", E(sched_setscheduler(0, SCHED_BATCH, &s))), out(" is %ld\n", V(sched_getscheduler(0)));
    timespec q;
    out("rr %d bad %d\n", E(sched_rr_get_interval(0, &q)), E(sched_rr_get_interval(99999, &q)));
    clockid_t c;
    timespec x{-1, -1};
    out("cpu clock %d", pthread_getcpuclockid(pthread_self(), &c)), out(" read %d", E(clock_gettime(c, &x))), out(" sane %d\n", x.tv_sec == 0);
    t = go([] { nap(5); return 0; });
    out("of other %d", pthread_getcpuclockid(t, &c)), out(" read %d\n", E(clock_gettime(c, &x))), join(t);
    out("process clock %d", clock_getcpuclockid(0, &c)), out(" read %d\n", E(clock_gettime(c, &x)));
    cpu_set_t set;
    out("affinity %d", E(sched_getaffinity(0, sizeof set, &set))), out(" some %d", CPU_COUNT(&set) > 0);
    CPU_ZERO(&set); CPU_SET(0, &set); out(" pin %d", E(sched_setaffinity(0, sizeof set, &set))), CPU_ZERO(&set), sched_getaffinity(0, sizeof set, &set), out(" %d", CPU_COUNT(&set)), out(" cpu %d\n", sched_getcpu());
    out("nice %d", E(setpriority(PRIO_PROCESS, 0, 5))), out(" %ld", V(getpriority(PRIO_PROCESS, 0))), out(" up %d", E(setpriority(PRIO_PROCESS, 0, -3))), setpriority(PRIO_PROCESS, 0, 5), out(" other %ld\n", join(go([] { return getpriority(PRIO_PROCESS, 0); })));
}
static void c11() {
    thrd_t t;
    int r = 0;
    out("create %d", thrd_create(&t, [](void* p) { return *(int*)p + 1; }, new int(41))), out(" join %d %d\n", thrd_join(t, &r), 0), out("%d\n", r);
    static mtx_t m;
    out("mtx %d %d %d %d", mtx_init(&m, mtx_timed), mtx_lock(&m), mtx_trylock(&m) == thrd_busy, mtx_unlock(&m));
    static cnd_t c;
    timespec u = in_ms(CLOCK_REALTIME, 5);
    cnd_init(&c), mtx_lock(&m), out(" cnd %d\n", cnd_timedwait(&c, &m, &u) == thrd_timedout), mtx_unlock(&m);
    tss_t k;
    out("tss %d %d %p\n", tss_create(&k, 0), tss_set(k, &m), tss_get(k) == &m ? (void*)1 : 0);
    timespec d{0, 1000000};
    out("sleep %d\n", thrd_sleep(&d, 0));
    out("exit %d\n", (thrd_create(&t, [](void*) { thrd_exit(9); return 0; }, 0), thrd_join(t, &r), r));
}
static void cpp() {
    auto f = std::async(std::launch::async, [] { return 6 * 7; });
    out("async %d\n", f.get());
    auto g = std::async(std::launch::async, []() -> int { throw std::string("thrown"); });
    try { g.get(); } catch (std::string& s) { out("caught %s\n", s.c_str()); }
    std::mutex m;
    std::condition_variable v;
    int stage = 0;
    std::vector<std::thread> ts;
    for (int i = 0; i < 5; i++) ts.emplace_back([&, i] { std::unique_lock<std::mutex> l(m); v.wait(l, [&] { return stage == i; }); out("%d ", i); stage++; v.notify_all(); });
    for (auto& t : ts) t.join();
    std::shared_timed_mutex sm;
    sm.lock_shared();
    out("shared %d", sm.try_lock_for(std::chrono::milliseconds(3))), sm.unlock_shared(), out(" %d\n", sm.try_lock());
    std::unique_lock<std::mutex> l(m);
    out("wait_for %d\n", v.wait_for(l, std::chrono::milliseconds(5)) == std::cv_status::timeout);
    std::promise<int> p;
    auto fu = p.get_future();
    std::thread([&] { nap(3); p.set_value(3); }).detach();
    out("future %d\n", fu.get());
    static thread_local std::string tl = "initial";
    tl = "main";
    std::thread([] { out("tl %s\n", tl.c_str()); }).join();
    std::atomic<int> flag{0};
    std::thread w([&] { nap(2); flag = 1; flag.notify_all(); });
    flag.wait(0), out("atomic %d\n", flag.load()), w.join();
}

static void sets() {
    out("rt %d %d\n", SIGRTMIN, SIGRTMAX);
    sigset64_t s, o;
    sigfillset64(&s);
    out("block all %d\n", sigprocmask64(SIG_SETMASK, &s, &o));
    sigprocmask64(SIG_SETMASK, 0, &o);
    for (int i = 1; i <= 64; i++) if (!sigismember64(&o, i)) out("%d ", i);
    out("not blocked\n");
    out("bad how %d", E(sigprocmask64(77, &s, 0)));
    out(" sigaction 0 %d kill %d 65 %d", E(sigaction(0, 0, 0)), E([] { struct sigaction a{}; a.sa_handler = SIG_IGN; return sigaction(SIGKILL, &a, 0); }()), E(sigaction(65, 0, 0)));
    out(" kill 0 %d bad %d none %d\n", E(kill(getpid(), 0)), E(kill(getpid(), 70)), E(kill(999999, 0)));
    out("inherited mask %ld\n", join(go([] { sigset_t o; pthread_sigmask(SIG_SETMASK, 0, &o); return (long)sigismember(&o, SIGUSR1); })));
}
static void altstacks() {
    stack_t s{};
    out("main %d", E(sigaltstack(0, &s))), out(" flags %d some %d\n", s.ss_flags, s.ss_size >= 8192);
    out("thread %ld\n", join(go([] { stack_t s{}; sigaltstack(0, &s); return (long)s.ss_flags * 10 + (s.ss_size >= 8192); })));
    static char mine[65536];
    s = {}, s.ss_sp = mine, s.ss_size = 100, out("small %d", E(sigaltstack(&s, 0)));
    s.ss_size = sizeof mine, out(" set %d\n", E(sigaltstack(&s, 0)));
    static volatile int where, change;
    struct sigaction a{};
    a.sa_flags = SA_ONSTACK, a.sa_handler = [](int) { char c; stack_t o; sigaltstack(0, &o); where = (&c > mine && &c < mine + sizeof mine) + 2 * o.ss_flags; o.ss_flags = SS_DISABLE; change = E(sigaltstack(&o, 0)); };
    sigaction(SIGUSR1, &a, 0), raise(SIGUSR1), out("on it %d change %d\n", where, change);
    a.sa_flags = 0, sigaction(SIGUSR1, &a, 0), raise(SIGUSR1), out("not on it %d\n", where);
}
static void queues() {
    sigset_t s, o;
    sigemptyset(&s);
    int rt = SIGRTMIN;
    for (int x : {SIGUSR1, SIGUSR2, rt, rt + 1}) handle(x), sigaddset(&s, x);
    sigprocmask(SIG_BLOCK, &s, &o);
    static std::vector<int> order;
    struct sigaction a{};
    a.sa_flags = SA_SIGINFO, a.sa_sigaction = [](int n, siginfo_t* i, void*) { order.push_back((n >= SIGRTMIN ? 1000 + (n - SIGRTMIN) * 100 : n) + i->si_value.sival_int); };
    sigfillset(&a.sa_mask);
    for (int x : {SIGUSR1, SIGUSR2, rt, rt + 1}) sigaction(x, &a, 0);
    sigval v;
    v.sival_int = 2, sigqueue(getpid(), rt + 1, v);
    v.sival_int = 1, sigqueue(getpid(), rt, v), v.sival_int = 3, sigqueue(getpid(), rt, v), v.sival_int = 1, sigqueue(getpid(), rt, v);
    kill(getpid(), SIGUSR2), kill(getpid(), SIGUSR1), kill(getpid(), SIGUSR1), kill(getpid(), SIGUSR1);
    sigset_t p;
    sigpending(&p);
    out("pending %d %d %d %d\n", sigismember(&p, SIGUSR1), sigismember(&p, SIGUSR2), sigismember(&p, rt), sigismember(&p, SIGTERM));
    sigprocmask(SIG_UNBLOCK, &s, 0);
    for (int x : order) out("%d ", x);
    out("order\n");
    sigprocmask(SIG_BLOCK, &s, 0);
    v.sival_int = 77, pthread_sigqueue(pthread_self(), SIGUSR1, v);
    siginfo_t i{};
    timespec z{0, 3000000};
    out("wait %ld code %d value %d mine %d\n", V(sigtimedwait(&s, &i, &z)), i.si_code, i.si_value.sival_int, i.si_pid == getpid());
    out("none %ld\n", V(sigtimedwait(&s, &i, &z)));
    static pthread_t me;
    me = pthread_self();
    pthread_t t = go([] { nap(5); pthread_kill(me, SIGUSR2); return 0; });
    int n = 0;
    out("sigwait %d %d", sigwait(&s, &n), 0), out(" %d\n", n), join(t);
    raise(SIGUSR1), i = {}, sigwaitinfo(&s, &i), out("raise code %d\n", i.si_code);
    kill(getpid(), SIGUSR1), i = {}, sigwaitinfo(&s, &i), out("kill code %d\n", i.si_code);
}
static void dispositions() {
    struct sigaction a{}, o{};
    a.sa_handler = [](int) { hits++; }, a.sa_flags = SA_RESETHAND | SA_NODEFER;
    sigaddset(&a.sa_mask, SIGUSR2);
    sigaction(SIGUSR1, &a, 0), sigaction(SIGUSR1, 0, &o);
    out("back %d %d %d", o.sa_handler == a.sa_handler, (int)(o.sa_flags & ~0x04000000) == a.sa_flags, sigismember(&o.sa_mask, SIGUSR2));
    raise(SIGUSR1), sigaction(SIGUSR1, 0, &o), out(" reset %d\n", o.sa_handler == SIG_DFL);
    out("default "), raise(SIGCHLD), raise(SIGURG), raise(SIGWINCH), raise(SIGCONT), out("ignored\n");
    signal(SIGTERM, SIG_IGN), raise(SIGTERM), out("ignored too %d\n", signal(SIGTERM, SIG_DFL) == SIG_IGN);
    static int depth, deepest, left = 9;
    a.sa_handler = [](int s) { depth++; deepest = depth > deepest ? depth : deepest; if (depth < 3 && left-- > 0) raise(s); depth--; };
    a.sa_flags = SA_NODEFER, sigaction(SIGUSR1, &a, 0), raise(SIGUSR1), out("nested %d", deepest);
    deepest = 0, a.sa_flags = 0, sigaction(SIGUSR1, &a, 0), raise(SIGUSR1), out(" deferred %d %d\n", deepest, left);
    static sigjmp_buf j;
    static void* volatile at;
    static volatile int code;
    a.sa_flags = SA_SIGINFO, a.sa_sigaction = [](int s, siginfo_t* i, void*) { at = i->si_addr, code = i->si_code; siglongjmp(j, s); };
    for (int s : {SIGSEGV, SIGBUS, SIGFPE, SIGTRAP, SIGILL}) sigaction(s, &a, 0);
    char* ro = (char*)mmap(0, 4096, PROT_READ, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
    int s = sigsetjmp(j, 1);
    if (!s) *(volatile char*)16 = 1;
    out("null %d %p %d", s, at, code);
    s = sigsetjmp(j, 1);
    if (!s) *(volatile char*)(ro + 5) = 1;
    out(" read only %d %ld %d\n", s, (long)((char*)at - ro), code);
    sigset_t m;
    sigprocmask(SIG_SETMASK, 0, &m), out("mask restored %d\n", !sigismember(&m, SIGSEGV));
    int p[2];
    handle(SIGPIPE), pipe(p), close(p[0]);
    out("pipe %d", E(write(p[1], "x", 1))), out(" hits %d\n", hits), close(p[1]);
    int sp[2];
    socketpair(AF_UNIX, SOCK_STREAM, 0, sp), close(sp[0]), hits = 0;
    out("socket %d", E(write(sp[1], "x", 1))), out(" hits %d", hits), out(" nosignal %d", E(send(sp[1], "x", 1, MSG_NOSIGNAL))), out(" hits %d\n", hits), close(sp[1]);
}
static pthread_t poke(pthread_t who, long ms = 10) { return go([=] { nap(ms); pthread_kill(who, SIGUSR1); return 0; }); }
static void interrupted() {
    pthread_t me = pthread_self();
    static int p[2];
    char b[4];
    pipe(p);
    for (int flags : {0, (int)SA_RESTART}) {
        handle(SIGUSR1, flags);
        out("flags %d:", flags != 0);
        pthread_t t = poke(me);
        timespec q{0, 200000000}, r{};
        out(" nanosleep %d", E(nanosleep(&q, &r))), out(" rest %d", r.tv_nsec > 100000000), join(t);
        t = poke(me), out(" clock_nanosleep %d", clock_nanosleep(CLOCK_MONOTONIC, 0, &q, &r)), join(t);
        t = poke(me), out(" usleep %d", E(usleep(100000))), join(t);
        pollfd f{p[0], POLLIN, 0};
        t = poke(me), out(" poll %d", E(poll(&f, 1, 100))), join(t);
        int ep = epoll_create1(0);
        epoll_event ev;
        t = poke(me), out(" epoll %d", E(epoll_wait(ep, &ev, 1, 100))), join(t), close(ep);
        fd_set s;
        FD_ZERO(&s);
        timeval tv{0, 100000};
        t = poke(me), out(" select %d", E(select(1, &s, 0, 0, &tv))), join(t);
        if (!flags) t = poke(me), out(" read %d", E(read(p[0], b, 1))), join(t);
        else t = go([=] { nap(5); pthread_kill(me, SIGUSR1); nap(5); write(p[1], "z", 1); return 0; }), out(" read %ld", V(read(p[0], b, 1))), join(t);
        static sem_t e;
        sem_init(&e, 0, 0);
        t = go([=] { nap(5); pthread_kill(me, SIGUSR1); nap(5); sem_post(&e); return 0; }), out(" sem_wait %d", E(sem_wait(&e))), join(t);
        t = poke(me), out(" pause %d", E(pause())), join(t);
        sigset_t none;
        sigemptyset(&none);
        t = poke(me), out(" sigsuspend %d", E(sigsuspend(&none))), join(t);
        siginfo_t i;
        sigset_t two;
        sigemptyset(&two), sigaddset(&two, SIGUSR2);
        t = poke(me), out(" sigtimedwait %d", E(sigtimedwait(&two, &i, &q))), join(t);
        static pthread_mutex_t m = PTHREAD_MUTEX_INITIALIZER;
        static pthread_cond_t c = PTHREAD_COND_INITIALIZER;
        pthread_mutex_lock(&m);
        timespec d = in_ms(CLOCK_REALTIME, 30);
        t = poke(me), out(" cond %d", pthread_cond_timedwait(&c, &m, &d)), join(t), pthread_mutex_unlock(&m);
        out(" hits %d\n", hits);
    }
    close(p[0]), close(p[1]);
}
static void in_threads() {
    // Signals to threads that wait, and to the process.
    static sem_t s;
    static volatile int done;
    handle(SIGUSR1);
    sem_init(&s, 0, 0);
    pthread_t t = go([] { while (sem_wait(&s) && errno == EINTR) done++; return done; });
    nap(5), pthread_kill(t, SIGUSR1), nap(5);
    out("handled %d there %d interrupted %d", hits, on_tid == pthread_gettid_np(t), done);
    sem_post(&s), out(" %ld\n", join(t));
    t = go([] { timespec q{5, 0}, r{}; int e = E(nanosleep(&q, &r)); return e * 10L - (r.tv_sec == 4); });
    long at = now_ms();
    nap(5), pthread_kill(t, SIGUSR1), out("sleeper %ld", join(t)), out(" soon %d\n", now_ms() - at < 3000);
    sigset_t b;
    sigemptyset(&b), sigaddset(&b, SIGUSR1), pthread_sigmask(SIG_BLOCK, &b, 0);
    hits = 0;
    t = go([] { sigset_t b; sigemptyset(&b); pthread_sigmask(SIG_SETMASK, &b, 0); while (!hits) nap(1); return 0; });
    nap(5), kill(getpid(), SIGUSR1), join(t);
    out("process signal %d not here %d\n", hits, on_tid != gettid());
    static pthread_mutex_t m = PTHREAD_MUTEX_INITIALIZER;
    pthread_mutex_lock(&m), hits = 0;
    t = go([] { sigset_t b; sigemptyset(&b); pthread_sigmask(SIG_SETMASK, &b, 0); return pthread_mutex_lock(&m) + pthread_mutex_unlock(&m); });
    nap(5), pthread_kill(t, SIGUSR1), nap(5), out("in a mutex %d", hits), pthread_mutex_unlock(&m), out(" %ld\n", join(t));
    static pthread_t victim;
    victim = go([] { static sigjmp_buf j; struct sigaction a{}; a.sa_handler = [](int) { siglongjmp(j, 1); }; sigaction(SIGSEGV, &a, 0); if (!sigsetjmp(j, 1)) *(volatile int*)8 = 1; return 3; });
    out("fault in a thread %ld\n", join(victim));
}
static void timers() {
    static volatile int n;
    timer_t t;
    sigevent e{};
    e.sigev_notify = SIGEV_THREAD, e.sigev_value.sival_int = 5, e.sigev_notify_function = [](sigval v) { n += v.sival_int; };
    out("create %d", E(timer_create(CLOCK_MONOTONIC, &e, &t)));
    itimerspec i{{0, 5000000}, {0, 5000000}}, o;
    out(" set %d", E(timer_settime(t, 0, &i, 0))), nap(28), out(" ran %d", n >= 15), out(" get %d", E(timer_gettime(t, &o))), out(" %ld", (long)o.it_interval.tv_nsec), out(" delete %d\n", E(timer_delete(t)));
    handle(SIGUSR1);
    e = {}, e.sigev_notify = SIGEV_SIGNAL, e.sigev_signo = SIGUSR1, e.sigev_value.sival_int = 8;
    timer_create(CLOCK_REALTIME, &e, &t), i.it_interval = {}, timer_settime(t, 0, &i, 0), nap(12), out("signal %d code %d value %d", hits, last_code, last_value), timer_delete(t);
    e.sigev_notify = SIGEV_NONE, timer_create(CLOCK_REALTIME, &e, &t), i.it_value.tv_sec = 100, timer_settime(t, 0, &i, 0), timer_gettime(t, &o), out(" none %d\n", o.it_value.tv_sec > 90), timer_delete(t);
    alarm(0), handle(SIGALRM), out("alarm %d", alarm(100)), out(" %d", alarm(0));
    itimerval v{{0, 0}, {0, 5000}};
    setitimer(ITIMER_REAL, &v, 0), nap(10), out(" itimer %d", hits), v.it_value.tv_usec = 3000, setitimer(ITIMER_REAL, &v, 0), nap(6), out(" again %d\n", hits);
}

static std::string path(const char* n) { return dir + "/" + n; }
static void put(const std::string& p, const char* s) { int f = open(p.c_str(), O_CREAT | O_TRUNC | O_WRONLY, 0600); write(f, s, strlen(s)); close(f); }
static void links() {
    std::string a = path("a"), l = path("l"), h = path("h"), b = path("broken");
    put(a, "content");
    out("symlink %d", E(symlink("a", l.c_str()))), out(" again %d", E(symlink("a", l.c_str())));
    char t[100] = {};
    out(" readlink %ld", V(readlink(l.c_str(), t, 99))), out(" %s", t);
    struct stat s;
    lstat(l.c_str(), &s), out(" lstat %d %ld", S_ISLNK(s.st_mode), (long)s.st_size), stat(l.c_str(), &s), out(" stat %d %ld\n", S_ISREG(s.st_mode), (long)s.st_size);
    int fd = open(l.c_str(), O_RDONLY);
    memset(t, 0, 99), read(fd, t, 99), close(fd), out("through %s nofollow %d", t, E(open(l.c_str(), O_RDONLY | O_NOFOLLOW)));
    symlink("nowhere", b.c_str()), out(" broken %d", E(open(b.c_str(), O_RDONLY))), out(" access %d", E(access(b.c_str(), F_OK)));
    symlink("loop", path("loop").c_str()), out(" loop %d", E(open(path("loop").c_str(), O_RDONLY)));
    out(" realpath %d", realpath(l.c_str(), 0) ? strcmp(realpath(l.c_str(), 0) + strlen(realpath(l.c_str(), 0)) - 2, "/a") : -1);
    DIR* d = opendir(dir.c_str());
    int types = 0;
    while (dirent* e = readdir(d)) types += e->d_type == DT_LNK;
    closedir(d), out(" links %d", types);
    out(" unlink %d still %d\n", E(unlink(l.c_str())), E(access(a.c_str(), F_OK)));
    out("mkdir %d", E(mkdir(path("sub").c_str(), 0700))), symlink("sub", path("dl").c_str()), put(path("dl/x"), "in sub"), out(" via link %d", E(access(path("sub/x").c_str(), F_OK))), out(" rmdir %d unlink %d\n", E(rmdir(path("dl").c_str())), E(unlink(path("dl").c_str())));
    out("device %d\n", E(mknod(path("dev").c_str(), S_IFCHR | 0600, 0x103)));
    for (const char* n : {"a", "h", "broken", "loop", "sub/x"}) unlink(path(n).c_str());
    rmdir(path("sub").c_str());
}
static void fifos() {
    static std::string f;
    f = path("fifo2");
    struct stat s;
    char t[32] = {};
    out("make %d again %d", E(mkfifo(f.c_str(), 0640)), E(mkfifo(f.c_str(), 0640))), stat(f.c_str(), &s), out(" kind %d", S_ISFIFO(s.st_mode)), out(" writer alone %d\n", E(open(f.c_str(), O_WRONLY | O_NONBLOCK)));
    int r = open(f.c_str(), O_RDONLY | O_NONBLOCK);
    out("no writer %ld", V(read(r, t, 9)));
    int w = open(f.c_str(), O_WRONLY);
    out(" empty %ld", V(read(r, t, 9))), out(" write %ld", V(write(w, "abc", 3)));
    pollfd p{r, POLLIN, 0};
    out(" poll %d %x", poll(&p, 1, 0), p.revents), out(" read %ld %s", V(read(r, t, 9)), t), out(" seek %d\n", E(lseek(r, 0, SEEK_SET)));
    write(w, "left", 4), close(w), memset(t, 0, 32), out("after close %ld %s", V(read(r, t, 9)), t), p.revents = 0, out(" poll %d %x", poll(&p, 1, 0), p.revents), out(" end %ld\n", V(read(r, t, 9))), close(r);
    handle(SIGPIPE), r = open(f.c_str(), O_RDWR), w = open(f.c_str(), O_WRONLY), close(r), out("broken %d hits %d\n", E(write(w, "x", 1)), hits), close(w);
    pthread_t a = go([] { int r = open(f.c_str(), O_RDONLY); char b[20] = {}; long n = read(r, b, 19); out("reader %ld %s\n", n, b); n = read(r, b, 19); close(r); return n; });
    nap(5), w = open(f.c_str(), O_WRONLY), nap(5), write(w, "hello", 5), nap(5), close(w), out("then %ld\n", join(a));
    r = open(f.c_str(), O_RDWR), write(r, "lost", 4), close(r), r = open(f.c_str(), O_RDONLY | O_NONBLOCK), out("kept %ld\n", V(read(r, t, 9))), close(r);
    out("rename %d", E(rename(f.c_str(), path("fifo3").c_str()))), out(" old %d", E(access(f.c_str(), F_OK))), out(" unlink %d\n", E(unlink(path("fifo3").c_str())));
}
static void xattrs() {
    std::string a = path("xa");
    put(a, "x");
    char b[100] = {};
    out("get none %d", E(getxattr(a.c_str(), "user.none", b, 100))), out(" set %d", E(setxattr(a.c_str(), "user.one", "value", 5, 0)));
    out(" get %ld", V(getxattr(a.c_str(), "user.one", b, 100))), out(" %.5s size %ld small %d", b, V(getxattr(a.c_str(), "user.one", 0, 0)), E(getxattr(a.c_str(), "user.one", b, 2)));
    out(" create %d", E(setxattr(a.c_str(), "user.one", "v", 1, XATTR_CREATE))), out(" replace %d\n", E(setxattr(a.c_str(), "user.two", "v", 1, XATTR_REPLACE)));
    out("missing file %d", E(getxattr(path("no").c_str(), "user.one", b, 100))), out(" bad space %d", E(setxattr(a.c_str(), "what.one", "v", 1, 0)));
    out(" trusted %d", E(setxattr(a.c_str(), "trusted.x", "v", 1, 0)));
    int f = open(a.c_str(), O_RDWR);
    out(" fd %ld", V(fgetxattr(f, "user.one", b, 100)));
    long n = listxattr(a.c_str(), b, 100);
    bool has = false, se = false;
    for (long i = 0; i < n; i += strlen(b + i) + 1) has |= !strcmp(b + i, "user.one"), se |= !strcmp(b + i, "security.selinux");
    out(" list %d %d", has, se), out(" remove %d", E(removexattr(a.c_str(), "user.one"))), out(" again %d", E(fremovexattr(f, "user.one"))), close(f);
    n = getxattr(a.c_str(), "security.selinux", b, 100), out(" context %d\n", n > 5 && !strncmp(b, "u:object_r:", 11) && b[n - 1] == 0), unlink(a.c_str());
}
static void inotifies() {
    int n = inotify_init1(IN_NONBLOCK | IN_CLOEXEC);
    char b[1024] __attribute__((aligned(8)));
    out("empty %d", E(read(n, b, sizeof b)));
    int w = inotify_add_watch(n, dir.c_str(), IN_ALL_EVENTS);
    out(" watch %d again %d missing %d\n", w, inotify_add_watch(n, dir.c_str(), IN_ALL_EVENTS), E(inotify_add_watch(n, path("nope").c_str(), IN_OPEN)));
    auto show = [&] {
        long r;
        while ((r = read(n, b, sizeof b)) > 0)
            for (char* p = b; p < b + r;) { auto* e = (inotify_event*)p; out("  %x %s wd %d cookie %d\n", e->mask, e->len ? e->name : "-", e->wd, e->cookie != 0); p += sizeof *e + e->len; }
    };
    put(path("in"), "data"), show();
    int f = open(path("in").c_str(), O_RDONLY);
    read(f, b, 4), close(f), show();
    rename(path("in").c_str(), path("in2").c_str()), show();
    chmod(path("in2").c_str(), 0640), show();
    int w2 = inotify_add_watch(n, path("in2").c_str(), IN_DELETE_SELF | IN_ATTRIB | IN_MODIFY);
    out("second %d\n", w2);
    f = open(path("in2").c_str(), O_WRONLY | O_APPEND), write(f, "z", 1), close(f), show();
    pollfd p{n, POLLIN, 0};
    out("poll %d", poll(&p, 1, 0)), unlink(path("in2").c_str()), out(" %d\n", poll(&p, 1, 0)), show();
    mkdir(path("ind").c_str(), 0700), rmdir(path("ind").c_str()), show();
    out("remove %d again %d\n", E(inotify_rm_watch(n, w)), E(inotify_rm_watch(n, w))), show();
    pthread_t t = go([] { nap(5); put(path("late"), "1"); return 0; });
    fcntl(n, F_SETFL, 0), inotify_add_watch(n, dir.c_str(), IN_CLOSE_WRITE);
    long r = read(n, b, sizeof b);
    out("waited %d %x\n", r > 0, ((inotify_event*)b)->mask), join(t), close(n), unlink(path("late").c_str());
    out("not one %d\n", E(inotify_add_watch(0, dir.c_str(), IN_OPEN)));
}
static void memory_of() {
    char a[16] = "hello, process", b[16] = {}, c[16] = {};
    iovec l[2] = {{b, 5}, {c, 9}}, r{a, 14};
    out("read %ld", V(process_vm_readv(getpid(), l, 2, &r, 1, 0))), out(" %s|%s", b, c);
    iovec w{(void*)"HELLO", 5};
    out(" write %ld", V(process_vm_writev(getpid(), &w, 1, &r, 1, 0))), out(" %s", a);
    iovec bad{(void*)16, 8};
    out(" bad %d", E(process_vm_readv(getpid(), l, 1, &bad, 1, 0))), out(" none %d", E(process_vm_readv(999999, l, 1, &r, 1, 0))), out(" flags %d\n", E(process_vm_readv(getpid(), l, 1, &r, 1, 1)));
    char* p = (char*)mmap(0, 8192, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
    out("mlock2 %d %d", E(syscall(__NR_mlock2, p, 4096, 0)), E(syscall(__NR_mlock2, p, 4096, 9))), out(" onfault %d", E(syscall(__NR_mlock2, p, 4096, 1)));
    iovec v{p, 8192};
    int fd = syscall(434, getpid(), 0);
    out(" pidfd %d", fd >= 0), out(" bad flags %d none %d", E(syscall(434, getpid(), 1)), E(syscall(434, 999999, 0)));
    out(" cold %ld bad %d\n", V(syscall(440, fd, &v, 1, 20, 0)), E(syscall(440, fd, &v, 1, 9999, 0)));
    handle(SIGUSR1), out("signal %d", E(syscall(424, fd, SIGUSR1, 0, 0))), out(" hits %d code %d", hits, last_code);
    int pi[2];
    pipe(pi), write(pi[1], "q", 1);
    int dup = syscall(438, fd, pi[0], 0);
    char ch = 0;
    out(" getfd %d", dup >= 0), read(dup, &ch, 1), out(" %c bad %d", ch, E(syscall(438, fd, 777, 0)));
    pollfd pf{fd, POLLIN, 0};
    out(" poll %d", poll(&pf, 1, 0)), out(" waitid %d\n", E(waitid((idtype_t)3, fd, 0, WEXITED | WNOHANG)));
}
static long p2(int f, iovec* v, int n, long at, int flags) { return syscall(__NR_preadv2, f, v, n, at, at >> 31 >> 1, flags); }
static long w2(int f, iovec* v, int n, long at, int flags) { return syscall(__NR_pwritev2, f, v, n, at, at >> 31 >> 1, flags); }
static void pipes() {
    int a[2], b[2];
    pipe(a), pipe(b), write(a[1], "0123456789", 10);
    char t[32] = {};
    out("tee %ld", V(tee(a[0], b[1], 4, 0))), out(" splice %ld", V(splice(a[0], 0, b[1], 0, 3, 0))), out(" read %ld", V(read(b[0], t, 32))), out(" %s", t), memset(t, 0, 32), read(a[0], t, 32), out(" %s\n", t);
    put(path("sp"), "file content");
    int f = open(path("sp").c_str(), O_RDWR);
    loff_t at = 5;
    out("from file %ld", V(splice(f, &at, a[1], 0, 100, 0))), out(" at %ld", (long)at), memset(t, 0, 32), read(a[0], t, 32), out(" %s", t);
    write(a[1], "PIPE", 4), at = 0, out(" to file %ld", V(splice(a[0], 0, f, &at, 4, 0))), memset(t, 0, 32), pread(f, t, 32, 0), out(" %s", t);
    out(" no pipe %d", E(splice(f, 0, f, 0, 4, 0))), out(" empty %d", E(splice(a[0], 0, b[1], 0, 4, SPLICE_F_NONBLOCK))), out(" same %d\n", E(splice(a[0], 0, a[1], 0, 4, 0)));
    iovec v[2] = {{(void*)"ab", 2}, {(void*)"cde", 3}};
    out("vmsplice %ld", V(vmsplice(a[1], v, 2, 0))), memset(t, 0, 32), read(a[0], t, 32), out(" %s", t);
    iovec r{t, 4};
    memset(t, 0, 32), out(" preadv2 %ld", V(p2(f, &r, 1, 1, 0))), out(" %s", t), out(" write %ld", V(w2(f, v, 2, 0, RWF_DSYNC))), out(" append %ld", V(w2(f, v, 1, 0, RWF_APPEND))), out(" flag %d", E(p2(f, &r, 1, 0, 0x4000)));
    lseek(f, 0, SEEK_SET), memset(t, 0, 32), out(" current %ld", V(p2(f, &r, 1, -1, 0))), out(" %s at %ld\n", t, (long)lseek(f, 0, SEEK_CUR)), close(f), unlink(path("sp").c_str());
}
static void privileged() {
    out("sethostname %d", E(sethostname("x", 1))), out(" setdomainname %d", E(setdomainname("x", 1))), out(" chroot %d", E(chroot("/"))), out(" umount %d", E(umount2("/", 0))), out(" swapoff %d", E(swapoff("/data/local/tmp"))), out(" swapon %d\n", E(swapon("/data/local/tmp", 0)));
    out("acct %d", E(acct(0))), out(" init_module %d", E(syscall(__NR_init_module, 0, 0, ""))), out(" delete_module %d", E(syscall(__NR_delete_module, "x", 0))), out(" setns %d", E(setns(0, 0))), out(" unshare ns %d", E(unshare(CLONE_NEWNS))), out(" unshare 0 %d", E(unshare(0)));
    out(" unshare fs %d\n", E(unshare(CLONE_FS)));
    out("fsuid %d %d", setfsuid(1) == (int)getuid(), setfsuid(-1) == (int)getuid()), out(" fsgid %d", setfsgid(1) == (int)getgid());
    gid_t g[1] = {5};
    out(" setgroups %d", E(setgroups(1, g))), out(" clock_adjtime write %d", E([] { timex t{}; t.modes = ADJ_FREQUENCY; return clock_adjtime(CLOCK_REALTIME, &t); }()));
    timex t{};
    t.modes = 0;
    long r = adjtimex(&t);
    out(" read %d tick %ld\n", r >= 0, (long)t.tick);
    __user_cap_header_struct h{_LINUX_CAPABILITY_VERSION_3, 0};
    __user_cap_data_struct d[2] = {};
    out("capget %d", E(capget(&h, d))), out(" eff %x", d[0].effective | d[1].effective), out(" capset same %d", E(capset(&h, d))), d[0].effective = d[0].permitted = 1, out(" more %d", E(capset(&h, d)));
    h.version = 1, out(" old %d", E(capget(&h, d))), out(" says %d\n", h.version == _LINUX_CAPABILITY_VERSION_3);
    out("bpf %d\n", E(syscall(__NR_bpf, 5, 0, 0)));
}

static int word, word2;
static long F(int* at, int op, int val, void* t = 0, int* at2 = 0, int val3 = 0) { return V(syscall(__NR_futex, at, op, val, t, at2, val3)); }
static void futexes() {
    word = 0;
    pthread_t t[4];
    for (int i = 0; i < 2; i++) t[i] = go([=] { return F(&word, FUTEX_WAIT_BITSET_PRIVATE, 0, 0, 0, 1 << i); });
    nap(5), out("bits %ld", F(&word, FUTEX_WAKE_BITSET_PRIVATE, 9, 0, 0, 4)), out(" %ld", F(&word, FUTEX_WAKE_BITSET_PRIVATE, 9, 0, 0, 2)), out(" second %ld", join(t[1])), out(" %ld", F(&word, FUTEX_WAKE_BITSET_PRIVATE, 9, 0, 0, 3)), out(" first %ld\n", join(t[0]));
    for (int i = 0; i < 4; i++) t[i] = go([] { return F(&word, FUTEX_WAIT_PRIVATE, 0); });
    nap(5), out("wake 2: %ld", F(&word, FUTEX_WAKE_PRIVATE, 2)), out(" requeue %ld", F(&word, FUTEX_CMP_REQUEUE_PRIVATE, 1, (void*)5, &word2, 0)), out(" none here %ld", F(&word, FUTEX_WAKE_PRIVATE, 9)), out(" there %ld\n", F(&word2, FUTEX_WAKE_PRIVATE, 9));
    for (auto x : t) join(x);
    timespec bad{0, 2000000000}, neg{-1, 0}, soon{0, 3000000};
    out("changed %ld bits 0 %ld", F(&word, FUTEX_WAIT_PRIVATE, 1), F(&word, FUTEX_WAIT_BITSET_PRIVATE, 0, 0, 0, 0)), out(" bad time %ld %ld", F(&word, FUTEX_WAIT_PRIVATE, 0, &bad), F(&word, FUTEX_WAIT_PRIVATE, 0, &neg));
    out(" fault %ld op %ld requeue %ld", F((int*)16, FUTEX_WAIT_PRIVATE, 0), F(&word, 55, 0), F(&word, FUTEX_CMP_REQUEUE_PRIVATE, 1, (void*)5, &word2, 7)), out(" time %ld\n", F(&word, FUTEX_WAIT_PRIVATE, 0, &soon));
    // The word of a lock with priority inheritance is the thread id of its owner.
    out("lock %ld", F(&word, FUTEX_LOCK_PI_PRIVATE, 0)), out(" mine %d", word == gettid()), out(" again %ld", F(&word, FUTEX_LOCK_PI_PRIVATE, 0)), out(" try %ld", F(&word, FUTEX_TRYLOCK_PI_PRIVATE, 0));
    out(" other %ld", join(go([] { timespec u = in_ms(CLOCK_REALTIME, 5); long a = now_ms(); long r = F(&word, FUTEX_TRYLOCK_PI_PRIVATE, 0) * 1000000 + F(&word, FUTEX_UNLOCK_PI_PRIVATE, 0) * 1000 + F(&word, FUTEX_LOCK_PI_PRIVATE, 0, &u); return now_ms() - a < 2000 ? r : 0; })));
    out(" unlock %ld word %x\n", F(&word, FUTEX_UNLOCK_PI_PRIVATE, 0), word);
    F(&word, FUTEX_LOCK_PI_PRIVATE, 0);
    static volatile int turns, flags;
    turns = flags = 0;
    for (int i = 0; i < 2; i++) t[i] = go([] { long r = F(&word, FUTEX_LOCK_PI_PRIVATE, 0); turns = turns + 1; if ((word & FUTEX_TID_MASK) == gettid()) flags = flags * 2 + !!(word & FUTEX_WAITERS); nap(3); return r + F(&word, FUTEX_UNLOCK_PI_PRIVATE, 0); });
    nap(5), out("waited %d", (unsigned)word == (gettid() | FUTEX_WAITERS)), out(" turns %d", turns), out(" unlock %ld", F(&word, FUTEX_UNLOCK_PI_PRIVATE, 0)), out(" %ld %ld", join(t[0]), join(t[1])), out(" turns %d flags %d word %x\n", turns, flags, word);
    word = 999999, out("dead owner %ld", F(&word, FUTEX_LOCK_PI_PRIVATE, 0)), out(" not mine %ld", F(&word, FUTEX_UNLOCK_PI_PRIVATE, 0)), word = 0;
    handle(SIGUSR1), F(&word, FUTEX_LOCK_PI_PRIVATE, 0);
    t[0] = go([] { return F(&word, FUTEX_LOCK_PI_PRIVATE, 0) * 10 + F(&word, FUTEX_UNLOCK_PI_PRIVATE, 0); });
    nap(5), pthread_kill(t[0], SIGUSR1), nap(5), out(" signal %d", hits), F(&word, FUTEX_UNLOCK_PI_PRIVATE, 0), out(" locks after it %ld\n", join(t[0]));
}
static void waits() {
    static int p[2];
    static sem_t s;
    static pthread_t c;
    pipe(p), sem_init(&s, 0, 0), handle(SIGUSR1);
    c = go([] { nap(20); return 4 + 10 * hits; });  // how many before it ends
    pthread_t t = go([] { return join(c); });
    nap(5), pthread_kill(t, SIGUSR1), out("a thread joins %ld hits %d", join(t), hits);
    c = go([] { nap(20); return 5; }), t = poke(pthread_self(), 5), out(" so does main %ld hits %d\n", join(c), hits), join(t);
    t = go([] { pollfd f{p[0], POLLIN, 0}; long r = E(poll(&f, 1, 1000)); char b; return r * 100 + E(read(p[0], &b, 1)); });
    nap(5), pthread_kill(t, SIGUSR1), nap(5), pthread_kill(t, SIGUSR1), out("poll and read %ld", join(t));
    handle(SIGUSR1, SA_RESTART);
    t = go([] { char b = 0; long r = V(read(p[0], &b, 1)); return r * 1000 + b; }), nap(5), pthread_kill(t, SIGUSR1), nap(5), write(p[1], "k", 1), out(" restarted %ld", join(t));
    t = go([] { return (long)E(sem_wait(&s)); }), nap(5), pthread_kill(t, SIGUSR1), nap(5), sem_post(&s), out(" semaphore %ld hits %d\n", join(t), hits);
    struct sigaction a{};
    a.sa_handler = [](int) { hits++, sem_post(&s); }, sigaction(SIGALRM, &a, 0), hits = 0;
    itimerval v{{0, 0}, {0, 5000}};
    setitimer(ITIMER_REAL, &v, 0), out("a timer wakes %d", E(sem_wait(&s))), out(" posted %d", E(sem_trywait(&s)));
    handle(SIGALRM), v.it_interval.tv_usec = 2000, setitimer(ITIMER_REAL, &v, 0);
    while (hits < 5) pause();
    v = {}, setitimer(ITIMER_REAL, &v, 0), out(" ticks %d\n", hits);
    // What a signal does by default can be nothing: then nobody is woken.
    sigset_t b, none;
    sigemptyset(&b), sigemptyset(&none), sigaddset(&b, SIGCHLD), sigaddset(&b, SIGUSR2), sigprocmask(SIG_BLOCK, &b, 0);
    raise(SIGCHLD), handle(SIGUSR1), t = poke(pthread_self(), 15);
    long at = now_ms();
    out("ignored: sigsuspend %d", E(sigsuspend(&none))), out(" later %d hits %d", now_ms() - at >= 12, hits), join(t);
    sigprocmask(SIG_UNBLOCK, &b, 0);
    static pthread_t me;
    me = pthread_self(), t = go([] { nap(5); pthread_kill(me, SIGCHLD); return 0; });
    timespec q{0, 20000000};
    at = now_ms(), out(" nanosleep %d", E(nanosleep(&q, 0))), out(" all of it %d\n", now_ms() - at >= 18), join(t);
    signal(SIGUSR2, SIG_DFL), handle(SIGUSR2), sigprocmask(SIG_BLOCK, &b, 0), raise(SIGUSR2), sigpending(&none), out("pending %d", sigismember(&none, SIGUSR2)), signal(SIGUSR2, SIG_IGN), sigpending(&none), out(" once ignored %d\n", sigismember(&none, SIGUSR2));
    static int first;
    sigaddset(&b, SIGUSR1), sigprocmask(SIG_BLOCK, &b, 0), first = 0;
    a.sa_handler = [](int n) { if (!first) first = n; }, sigfillset(&a.sa_mask), sigaction(SIGUSR1, &a, 0), sigaction(SIGUSR2, &a, 0);
    kill(getpid(), SIGUSR1), pthread_kill(pthread_self(), SIGUSR2), sigprocmask(SIG_UNBLOCK, &b, 0), out("the thread's own first %d\n", first);
    static volatile int stop;
    stop = 0, t = go([] { long n = 0; while (!stop) n++; return n > 1000; });
    at = now_ms(), nap(50), out("a busy thread %d", now_ms() - at >= 49), stop = 1, out(" ran %ld\n", join(t));
}
static void watches() {
    int n = inotify_init1(IN_NONBLOCK), left = 0;
    char b[4096] __attribute__((aligned(8)));
    std::string f = path("w"), g = path("a name of 16 let");
    put(f, "x");
    auto show = [&](size_t size) {
        long r = V(read(n, b, size));
        out(" [%ld", r);
        for (char* p = b; p < b + r;) { auto* e = (inotify_event*)p; out(" %x/%u", e->mask, e->len), p += sizeof *e + e->len; }
        out("]");
    };
    out("no events %d both %d not a directory %d", E(inotify_add_watch(n, f.c_str(), 0)), E(inotify_add_watch(n, f.c_str(), IN_OPEN | IN_MASK_ADD | IN_MASK_CREATE)), E(inotify_add_watch(n, f.c_str(), IN_OPEN | IN_ONLYDIR)));
    int w = inotify_add_watch(n, f.c_str(), IN_MODIFY);
    out(" create %d add %d\n", E(inotify_add_watch(n, f.c_str(), IN_OPEN | IN_MASK_CREATE)), inotify_add_watch(n, f.c_str(), IN_OPEN | IN_MASK_ADD) == w);
    int fd = open(f.c_str(), O_WRONLY);
    write(fd, "1", 1), write(fd, "2", 1), write(fd, "3", 1), out("the same once"), show(4096);
    inotify_add_watch(n, f.c_str(), IN_MODIFY), close(open(f.c_str(), O_RDONLY)), out(" replaced"), show(4096), inotify_rm_watch(n, w), show(4096), out("\n");
    w = inotify_add_watch(n, dir.c_str(), IN_CREATE | IN_DELETE), put(path("abc"), ""), put(path("nineteen1"), ""), put(g, ""), unlink(g.c_str());
    ioctl(n, 0x541b, &left), out("waiting %d", left), show(20), show(40), show(70), show(4096), out("\n");
    inotify_rm_watch(n, w), show(4096), inotify_add_watch(n, f.c_str(), IN_OPEN | IN_ONESHOT), close(open(f.c_str(), O_RDONLY)), close(open(f.c_str(), O_RDONLY)), out(" one shot"), show(4096);
    symlink("w", path("lw").c_str()), w = inotify_add_watch(n, path("lw").c_str(), IN_OPEN), close(open(f.c_str(), O_RDONLY)), out(" through a link"), show(4096), inotify_rm_watch(n, w), show(4096);
    ftruncate(fd, 0), inotify_add_watch(n, f.c_str(), IN_ALL_EVENTS), ftruncate(fd, 4), out(" truncated"), show(4096), close(open(f.c_str(), O_WRONLY | O_TRUNC)), show(4096), out("\n");
    int d = dup(fd);
    close(fd), out("one of two closed"), show(4096), close(d), out(" both"), show(4096), rename(f.c_str(), g.c_str()), out(" renamed"), show(4096), close(open(g.c_str(), O_RDONLY)), show(4096), out("\n");
    mkdir(path("wd").c_str(), 0700), inotify_add_watch(n, path("wd").c_str(), IN_ALL_EVENTS), closedir(opendir(path("wd").c_str())), out("a directory"), show(4096), rmdir(path("wd").c_str()), show(4096);
    inotify_add_watch(n, "/proc/self/maps", IN_OPEN | IN_CLOSE), fd = open("/proc/self/maps", O_RDONLY), close(fd), out(" maps"), show(4096), out("\n");
    for (auto x : {"abc", "nineteen1", "lw", "a name of 16 let", "w"}) unlink(path(x).c_str());
    close(n);
}
static void copies() {
    std::string a = path("ca"), b = path("cb");
    put(a, "0123456789"), put(b, "abcdefghij");
    int f = open(a.c_str(), O_RDWR), g = open(b.c_str(), O_RDWR), ap = open(b.c_str(), O_WRONLY | O_APPEND), p[2];
    pipe(p);
    char t[64] = {};
    auto all = [&](int fd) { memset(t, 0, 64), pread(fd, t, 63, 0); return t; };
    auto cp = [&](int x, loff_t* i, int y, loff_t* o, size_t n, int fl = 0) { return V(syscall(__NR_copy_file_range, x, i, y, o, n, fl)); };
    loff_t i = 7, o = 1;
    out("copy %ld", cp(f, &i, g, &o, 100)), out(" %ld %ld %s", (long)i, (long)o, all(g)), out(" at the positions %ld", cp(f, 0, g, 0, 2)), out(" %ld %ld %s", (long)lseek(f, 0, SEEK_CUR), (long)lseek(g, 0, SEEK_CUR), all(g));
    i = 50, out(" past the end %ld", cp(f, &i, g, 0, 4)), i = 0, o = 2, out(" over itself %ld", cp(f, &i, f, &o, 5)), o = 5, out(" beside %ld %s", cp(f, &i, f, &o, 5), all(f)), out(" append %ld flags %ld pipe %ld\n", cp(f, &i, ap, 0, 3), cp(f, 0, g, 0, 3, 1), cp(p[0], 0, g, 0, 3));
    iovec v{(void*)"++", 2};
    lseek(g, 3, SEEK_SET), out("append %ld", w2(g, &v, 1, 0, RWF_APPEND)), out(" stays at %ld", (long)lseek(g, 0, SEEK_CUR)), out(" moves %ld", w2(g, &v, 1, -1, RWF_APPEND)), out(" to %ld %s\n", (long)lseek(g, 0, SEEK_CUR), all(g));
    char* m = (char*)mmap(0, 3 * 4096, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
    static char big[3 * 4096];
    memset(m, 'm', 3 * 4096), munmap(m + 8192, 4096);
    iovec l{big, sizeof big}, r{m + 100, sizeof big - 100};
    out("up to the hole %ld %d", V(process_vm_readv(getpid(), &l, 1, &r, 1, 0)), big[8091] == 'm');
    mprotect(m, 4096, PROT_READ), r = {m, 4}, out(" read only %ld", V(process_vm_writev(getpid(), &l, 1, &r, 1, 0))), mprotect(m, 4096, PROT_NONE), out(" none %ld", V(process_vm_readv(getpid(), &l, 1, &r, 1, 0)));
    iovec two[2] = {{m + 4096, 3}, {m, 4}};
    out(" first alone %ld", V(process_vm_readv(getpid(), &l, 1, two, 2, 0))), out(" empty %ld\n", V(process_vm_readv(getpid(), &l, 1, two, 0, 0)));
    __user_cap_header_struct h{_LINUX_CAPABILITY_VERSION_1, 0};
    unsigned d[6] = {9, 9, 9, 9, 9, 9};
    out("old capabilities %d: %u %u %u %u\n", E(syscall(__NR_capget, &h, d)), d[0], d[1], d[2], d[3]);
    close(f), close(g), close(ap), close(p[0]), close(p[1]), unlink(a.c_str()), unlink(b.c_str());
}

struct { const char* name; void (*fn)(); } probes[] = {{"attrs", attrs}, {"own_stack", own_stack}, {"joins", joins}, {"mutexes", mutexes}, {"rwlocks", rwlocks}, {"conds", conds}, {"others", others}, {"keys", keys}, {"names", names},
    {"scheduling", scheduling}, {"c11", c11}, {"cpp", cpp}, {"sets", sets}, {"altstacks", altstacks}, {"queues", queues}, {"dispositions", dispositions}, {"interrupted", interrupted}, {"in_threads", in_threads}, {"timers", timers},
    {"links", links}, {"fifos", fifos}, {"xattrs", xattrs}, {"inotifies", inotifies}, {"memory_of", memory_of}, {"pipes", pipes}, {"privileged", privileged}, {"futexes", futexes}, {"waits", waits},
    {"watches", watches}, {"copies", copies}};
extern "C" __attribute__((visibility("default"))) const char* probe(int i, const char* where) {
    if (i >= (int)(sizeof probes / sizeof *probes)) return nullptr;
    used = 0, dir = where, mkdir(where, 0700);
    out("== %s\n", probes[i].name);
    probes[i].fn();
    return text;
}
#ifdef MAIN
int main(int c, char** v) {
    setvbuf(stdout, 0, _IONBF, 0);
    if (c > 2) { const char* t = probe(atoi(v[1]), v[2]); if (!t) return 9; fputs(t, stdout); return 0; }
    for (int i = 0;; i++) {
        char n[8]; snprintf(n, 8, "%d", i);
        pid_t p = fork();
        if (!p) { alarm(10); execl(v[0], v[0], n, v[1], (char*)0); _exit(1); }
        int s; waitpid(p, &s, 0);
        if (WIFEXITED(s) && WEXITSTATUS(s) == 9) return 0;
        if (s) printf("!! probe %d ended with %x\n", i, s);
    }
}
#endif
