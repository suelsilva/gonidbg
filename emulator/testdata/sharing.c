// What processes hand to each other and keep from each other: descriptors through sockets,
// locks on files, filters of system calls, and the limits and options of a process. As a
// program it prints the same lines on Linux. Compiled with
//
//	aarch64-linux-android34-clang -shared -fPIC -O1 -s -o sharing.so sharing.c
//	armv7a-linux-androideabi34-clang with the same options and -o sharing-arm32.so
//
// and, for the reference (sharing.txt: Linux 7.0, x86_64), clang -DMAIN -pthread.
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <linux/audit.h>
#include <linux/filter.h>
#include <linux/seccomp.h>
#include <poll.h>
#include <pthread.h>
#include <signal.h>
#include <stdarg.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/file.h>
#include <sys/mman.h>
#include <sys/prctl.h>
#include <sys/ptrace.h>
#include <sys/resource.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <sys/un.h>
#include <sys/wait.h>
#include <ucontext.h>
#include <unistd.h>

struct page {
    int at, turn[8];
    char text[1 << 16];
}* shared;
__attribute__((format(printf, 1, 2))) static void say(const char* f, ...) {
    va_list a;
    va_start(a, f);
    shared->at += vsnprintf(shared->text + shared->at, sizeof shared->text - shared->at, f, a);
    va_end(a);
}
#define R(x) ({ errno = 0; long r_ = (x); r_ == -1 ? -(long)errno : r_; })
#define IN_CHILD(...) ({ pid_t p_ = fork(); if (!p_) { __VA_ARGS__; _exit(0); } ends(p_); })
static const char* ends(pid_t p) {
    static char b[4][40];
    static int i, s;
    char* t = b[i++ & 3];
    waitpid(p, &s, 0);
    if (WIFEXITED(s)) snprintf(t, 40, "exit %d", WEXITSTATUS(s));
    else snprintf(t, 40, "signal %d", WTERMSIG(s));
    return t;
}
static const char* dir;
static char* in_dir(const char* name) {
    static char b[4][200];
    static int i;
    char* p = b[i++ & 3];
    snprintf(p, 200, "%s/%s", dir, name);
    return p;
}
static int file_with(const char* s) {
    int f = open(in_dir("sharing.file"), O_RDWR | O_CREAT | O_TRUNC, 0600);
    write(f, s, strlen(s));
    lseek(f, 0, SEEK_SET);
    return f;
}

// ---- descriptors -------------------------------------------------------------

struct got {
    int n, fds, fd[8], flags, creds;
    struct ucred who;
    char b[64];
};
static long give(int s, const char* d, size_t n, int* fd, int fds, struct ucred* who) {
    char c[CMSG_SPACE(8 * sizeof(int)) + CMSG_SPACE(sizeof(struct ucred))] = {0};
    struct iovec v = {(void*)d, n};
    struct msghdr m = {.msg_iov = &v, .msg_iovlen = 1};
    struct cmsghdr* h = (struct cmsghdr*)c;
    size_t used = 0;
    if (fds) {
        h->cmsg_level = SOL_SOCKET, h->cmsg_type = SCM_RIGHTS, h->cmsg_len = CMSG_LEN(fds * sizeof(int));
        memcpy(CMSG_DATA(h), fd, fds * sizeof(int));
        used += CMSG_SPACE(fds * sizeof(int));
        h = (struct cmsghdr*)(c + used);
    }
    if (who) {
        h->cmsg_level = SOL_SOCKET, h->cmsg_type = SCM_CREDENTIALS, h->cmsg_len = CMSG_LEN(sizeof *who);
        memcpy(CMSG_DATA(h), who, sizeof *who);
        used += CMSG_SPACE(sizeof *who);
    }
    if (used) m.msg_control = c, m.msg_controllen = used;
    return R(sendmsg(s, &m, MSG_NOSIGNAL));
}
static struct got take(int s, size_t n, size_t room, int flags) {
    struct got g = {0};
    char c[200];
    struct iovec v = {g.b, n};
    struct msghdr m = {.msg_iov = &v, .msg_iovlen = 1, .msg_control = c, .msg_controllen = room};
    g.n = R(recvmsg(s, &m, flags));
    if (g.n < 0) return g;
    g.flags = m.msg_flags;
    for (struct cmsghdr* h = CMSG_FIRSTHDR(&m); h; h = CMSG_NXTHDR(&m, h)) {
        if (h->cmsg_type == SCM_RIGHTS) {
            g.fds = (h->cmsg_len - CMSG_LEN(0)) / sizeof(int);
            memcpy(g.fd, CMSG_DATA(h), g.fds * sizeof(int));
        } else if (h->cmsg_type == SCM_CREDENTIALS) {
            g.creds = 1;
            memcpy(&g.who, CMSG_DATA(h), sizeof g.who);
        }
    }
    return g;
}
static void show(const char* what, struct got g) {
    say("%s: %d", what, g.n);
    if (g.n >= 0) say(" \"%.*s\" fds %d flags %x", g.n, g.b, g.fds, g.flags);
    if (g.creds) say(" from %s %d %d", g.who.pid == getpid() ? "me" : g.who.pid == 0 ? "nobody" : "another", g.who.uid == getuid() ? 1 : (int)g.who.uid, g.who.gid == getgid() ? 1 : (int)g.who.gid);
    say("\n");
}
static void drop(struct got g) {
    for (int i = 0; i < g.fds; i++) close(g.fd[i]);
}
#define ROOM CMSG_SPACE(8 * sizeof(int))

static void rights(void) {
    int s[2], p[2], one = 1;
    char b[32] = "";
    int f = file_with("contents");
    for (int kind = SOCK_STREAM; kind <= SOCK_SEQPACKET; kind += kind == SOCK_STREAM ? 1 : 3) {
        say("== kind %d\n", kind);
        socketpair(AF_UNIX, kind, 0, s);
        say("give %ld\n", give(s[0], "ab", 2, &f, 1, NULL));
        struct got g = take(s[1], 10, ROOM, 0);
        show("take", g);
        if (g.fds) {
            read(f, b, 3);
            say("read %ld of the same place: %.*s, cloexec %ld, same file %d\n", R(read(g.fd[0], b, 5)), 5, b, R(fcntl(g.fd[0], F_GETFD)), g.fd[0] != f);
            lseek(f, 0, SEEK_SET);
        }
        drop(g);
        give(s[0], "x", 1, &f, 1, NULL);
        g = take(s[1], 10, ROOM, MSG_CMSG_CLOEXEC);
        say("cloexec %ld flags %x\n", R(fcntl(g.fd[0], F_GETFD)), g.flags & ~MSG_CMSG_CLOEXEC);
        drop(g);

        give(s[0], "ab", 2, NULL, 0, NULL), give(s[0], "cd", 2, &f, 1, NULL), give(s[0], "ef", 2, NULL, 0, NULL), give(s[0], "gh", 2, &f, 1, NULL);
        for (int i = 0; i < 4; i++) g = take(s[1], 10, ROOM, MSG_DONTWAIT), show("next", g), drop(g);

        int two[] = {f, f};
        give(s[0], "wxyz", 4, two, 2, NULL);
        g = take(s[1], 1, ROOM, 0), show("a part", g), drop(g);
        g = take(s[1], 10, ROOM, MSG_DONTWAIT), show("the rest", g), drop(g);

        give(s[0], "q", 1, two, 2, NULL);
        g = take(s[1], 10, CMSG_LEN(sizeof(int)), 0), show("room for one", g), drop(g);
        give(s[0], "q", 1, two, 2, NULL);
        g = take(s[1], 10, 0, 0), show("no room", g), drop(g);
        give(s[0], "p", 1, &f, 1, NULL);
        g = take(s[1], 10, ROOM, MSG_PEEK), show("a look", g), drop(g);
        g = take(s[1], 10, ROOM, 0), show("and then", g), drop(g);
        g = (say("nothing but it %ld\n", give(s[0], "", 0, &f, 1, NULL)), take(s[1], 10, ROOM, MSG_DONTWAIT));
        show("nothing", g), drop(g);

        // The end of a pipe stays open on its way, and closes when nobody took it.
        pipe(p);
        give(s[0], "w", 1, &p[1], 1, NULL);
        close(p[1]);
        struct pollfd q = {p[0], POLLIN};
        say("on its way: poll %d", poll(&q, 1, 0));
        say(" %x", q.revents);
        read(s[1], b, 10);
        say(", lost: poll %d", poll(&q, 1, 0));
        say(" %x read %ld\n", q.revents, R(read(p[0], b, 1)));
        close(p[0]);

        int bad[] = {f, 1000};
        say("bad %ld", give(s[0], "b", 1, bad, 2, NULL));
        struct ucred me = {getpid(), getuid(), getgid()}, other = {1, getuid(), getgid()}, root = {getpid(), 0, 0};
        say(" of me %ld of init %ld of root %ld\n", give(s[0], "m", 1, NULL, 0, &me), give(s[0], "m", 1, NULL, 0, &other), give(s[0], "m", 1, NULL, 0, &root));
        g = take(s[1], 10, ROOM, 0), show("not asked", g);
        say("ask %ld\n", R(setsockopt(s[1], SOL_SOCKET, SO_PASSCRED, &one, sizeof one)));
        give(s[0], "who", 3, NULL, 0, NULL);
        g = take(s[1], 10, ROOM, 0), show("asked", g);
        give(s[0], "who", 3, &f, 1, &me);
        g = take(s[1], 10, 200, 0), show("both", g), drop(g);
        const char* e = IN_CHILD(give(s[0], "child", 5, &f, 1, NULL));
        g = take(s[1], 10, 200, 0);
        show("of a child", g), drop(g);
        say("%s\n", e);
        give(s[0], "1", 1, NULL, 0, NULL), IN_CHILD(give(s[0], "2", 1, NULL, 0, NULL)), give(s[0], "3", 1, NULL, 0, NULL);
        for (int i = 0; i < 3; i++) g = take(s[1], 10, 200, MSG_DONTWAIT), show("mixed", g);
        struct ucred c;
        socklen_t n = sizeof c;
        getsockopt(s[1], SOL_SOCKET, SO_PEERCRED, &c, &n);
        say("peer %d %d\n", c.pid == getpid(), c.uid == getuid());
        IN_CHILD(getsockopt(s[1], SOL_SOCKET, SO_PEERCRED, &c, &n); say("to a child %d\n", c.pid == getppid()));
        close(s[0]), close(s[1]);
    }

    // What a cmsghdr may say.
    socketpair(AF_UNIX, SOCK_STREAM, 0, s);
    char c[CMSG_SPACE(300 * sizeof(int))];
    struct iovec v = {"z", 1};
    struct msghdr m = {.msg_iov = &v, .msg_iovlen = 1, .msg_control = c};
    struct cmsghdr* h = (struct cmsghdr*)c;
    memset(c, 0, sizeof c);
    for (int i = 0; i < 300; i++) ((int*)CMSG_DATA(h))[i] = f;
    struct { int level, type, len, room; } t[] = {{SOL_SOCKET, SCM_RIGHTS, CMSG_LEN(254 * 4), CMSG_SPACE(254 * 4)}, {SOL_SOCKET, SCM_RIGHTS, CMSG_LEN(253 * 4), CMSG_SPACE(253 * 4)}, {SOL_SOCKET, SCM_RIGHTS, 3, 64}, {SOL_SOCKET, SCM_RIGHTS, 100, 64},
        {SOL_SOCKET, 77, CMSG_LEN(4), CMSG_SPACE(4)}, {99, SCM_RIGHTS, CMSG_LEN(4), CMSG_SPACE(4)}, {SOL_SOCKET, SCM_RIGHTS, CMSG_LEN(0), CMSG_SPACE(0)}, {SOL_SOCKET, SCM_CREDENTIALS, CMSG_LEN(4), CMSG_SPACE(4)}};
    for (unsigned i = 0; i < sizeof t / sizeof *t; i++) {
        h->cmsg_level = t[i].level, h->cmsg_type = t[i].type, h->cmsg_len = t[i].len, m.msg_controllen = t[i].room;
        long r = R(sendmsg(s[0], &m, 0));
        struct got g = {0};
        say("header %u: %ld", i, r);
        if (r > 0) say(" then %ld", R(recv(s[1], b, 9, 0)));
        say("\n");
    }
    close(s[0]), close(s[1]);

    // By name.
    struct sockaddr_un n1 = {AF_UNIX}, n2 = {AF_UNIX};
    snprintf(n1.sun_path, 100, "%s", in_dir("sharing.sock"));
    unlink(n1.sun_path);
    int l = socket(AF_UNIX, SOCK_STREAM, 0), k = socket(AF_UNIX, SOCK_STREAM, 0);
    say("bind %ld listen %ld connect %ld", R(bind(l, (void*)&n1, sizeof n1)), R(listen(l, 5)), R(connect(k, (void*)&n1, sizeof n1)));
    say(" give %ld\n", give(k, "early", 5, &f, 1, NULL));
    int a = accept(l, NULL, NULL);
    struct got g = take(a, 10, ROOM, 0);
    show("accepted", g), drop(g);
    struct ucred who;
    socklen_t size = sizeof who;
    say("peer %ld", R(getsockopt(a, SOL_SOCKET, SO_PEERCRED, &who, &size)));
    say(" %d %d", who.pid == getpid(), who.uid == getuid());
    pid_t child = fork();
    if (!child) {
        int z = socket(AF_UNIX, SOCK_STREAM, 0);
        connect(z, (void*)&n1, sizeof n1);
        give(z, "far", 3, &f, 1, NULL);
        _exit(0);
    }
    waitpid(child, NULL, 0);
    int a2 = accept(l, NULL, NULL);
    getsockopt(a2, SOL_SOCKET, SO_PEERCRED, &who, &size);
    say(" child %d\n", who.pid == child);
    g = take(a2, 10, ROOM, 0), show("of who ended", g), drop(g);
    close(a), close(a2), close(k), close(l), unlink(n1.sun_path);
    snprintf(n2.sun_path, 100, "%s", in_dir("sharing.dgram"));
    unlink(n2.sun_path);
    l = socket(AF_UNIX, SOCK_DGRAM, 0), k = socket(AF_UNIX, SOCK_DGRAM, 0);
    bind(l, (void*)&n2, sizeof n2), connect(k, (void*)&n2, sizeof n2);
    say("to a name %ld", give(k, "dg", 2, &f, 1, NULL));
    setsockopt(l, SOL_SOCKET, SO_PASSCRED, &one, sizeof one);
    say(" %ld\n", give(k, "dh", 2, NULL, 0, NULL));
    g = take(l, 10, 200, 0), show("one", g), drop(g);
    g = take(l, 10, 200, 0), show("two", g), drop(g);
    close(k), close(l), unlink(n2.sun_path), close(f);
}

// ---- locks -------------------------------------------------------------------

static struct flock64 lock_of(int type, int whence, long start, long len) {
    struct flock64 l;
    memset(&l, 0, sizeof l);
    l.l_type = type, l.l_whence = whence, l.l_start = start, l.l_len = len;
    return l;
}
static long lock(int f, int cmd, int type, long start, long len) {
    struct flock64 l = lock_of(type, SEEK_SET, start, len);
    return R(fcntl(f, cmd, &l));
}
static void ask(int f, int cmd, int type, long start, long len) {
    struct flock64 l = lock_of(type, SEEK_SET, start, len);
    long r = R(fcntl(f, cmd, &l));
    if (r || l.l_type == F_UNLCK) say(" [%ld free]", r);
    else say(" [%d %ld+%ld %s]", l.l_type, (long)l.l_start, (long)l.l_len, l.l_pid == getppid() ? "parent" : l.l_pid == -1 ? "file" : l.l_pid == getpid() ? "me" : "?");
}
// Two processes take turns.
static void wait_turn(int n) {
    while (__atomic_load_n(&shared->turn[0], __ATOMIC_SEQ_CST) != n) usleep(1000);
}
static void next_turn(int n) { __atomic_store_n(&shared->turn[0], n, __ATOMIC_SEQ_CST); }

static void locks(void) {
    say("== locks\n");
    int f = file_with("0123456789"), g = open(in_dir("sharing.file"), O_RDWR), ro = open(in_dir("sharing.file"), O_RDONLY), wo = open(in_dir("sharing.file"), O_WRONLY);
    say("own %ld %ld %ld", lock(f, F_SETLK64, F_WRLCK, 10, 10), lock(g, F_SETLK64, F_WRLCK, 15, 20), lock(ro, F_SETLK64, F_RDLCK, 100, 1));
    say(" wrong mode %ld %ld", lock(ro, F_SETLK64, F_WRLCK, 0, 1), lock(wo, F_SETLK64, F_RDLCK, 0, 1));
    struct flock64 l = lock_of(9, SEEK_SET, 0, 1);
    say(" odd %ld", R(fcntl(f, F_SETLK64, &l)));
    l = lock_of(F_WRLCK, 7, 0, 1);
    say(" %ld %ld", R(fcntl(f, F_SETLK64, &l)), lock(f, F_SETLK64, F_WRLCK, -1, 1));
    l = lock_of(F_WRLCK, SEEK_END, -2, 1);
    say(" end %ld", R(fcntl(f, F_SETLK64, &l)));
    say(" back %ld %ld fd %ld\n", lock(f, F_SETLK64, F_WRLCK, 60, -5), lock(f, F_SETLK64, F_WRLCK, 3, -5), lock(999, F_SETLK64, F_WRLCK, 0, 1));
    IN_CHILD(say("child"); ask(f, F_GETLK64, F_WRLCK, 0, 0); ask(f, F_GETLK64, F_RDLCK, 20, 0); ask(f, F_GETLK64, F_WRLCK, 50, 0); ask(f, F_GETLK64, F_RDLCK, 100, 1); ask(f, F_GETLK64, F_WRLCK, 100, 1);
             say(" %ld %ld %ld\n", lock(f, F_SETLK64, F_WRLCK, 0, 0), lock(f, F_SETLK64, F_WRLCK, 0, 8), lock(f, F_SETLK64, F_RDLCK, 34, 1)));
    say("a hole %ld", lock(f, F_SETLK64, F_UNLCK, 14, 6));
    IN_CHILD(ask(f, F_GETLK64, F_WRLCK, 10, 0); ask(f, F_GETLK64, F_WRLCK, 14, 6); ask(f, F_GETLK64, F_WRLCK, 14, 7));
    say(" to read %ld", lock(f, F_SETLK64, F_RDLCK, 20, 5));
    IN_CHILD(ask(f, F_GETLK64, F_RDLCK, 20, 5); ask(f, F_GETLK64, F_RDLCK, 20, 6); say(" %ld", lock(f, F_SETLK64, F_RDLCK, 20, 5)));
    say(" joined %ld", lock(f, F_SETLK64, F_WRLCK, 10, 25));
    IN_CHILD(ask(f, F_GETLK64, F_WRLCK, 0, 0));
    close(g);  // any of them closed, and all are gone
    say(" closed");
    IN_CHILD(ask(f, F_GETLK64, F_WRLCK, 0, 0));
    say("\n");

    struct flock small = {.l_type = F_WRLCK, .l_whence = SEEK_SET, .l_start = 7, .l_len = 2};
    say("small %ld", R(fcntl(f, F_SETLK, &small)));
    IN_CHILD(struct flock q = {.l_type = F_WRLCK, .l_whence = SEEK_SET}; say(" %ld", R(fcntl(f, F_GETLK, &q))); say(" [%d %ld+%ld %d]", q.l_type, (long)q.l_start, (long)q.l_len, q.l_pid == getppid()));
    small.l_type = F_UNLCK;
    say(" %ld\n", R(fcntl(f, F_SETLK, &small)));

    // Waiting.
    next_turn(0);
    lock(f, F_SETLK64, F_WRLCK, 0, 1);
    pid_t p = fork();
    if (!p) {
        next_turn(1);
        long r = lock(f, F_SETLKW64, F_WRLCK, 0, 1);
        say("waited %ld turn %d", r, shared->turn[0]);
        _exit(0);
    }
    wait_turn(1);
    usleep(20000);
    next_turn(2);
    say("let go %ld ", lock(f, F_SETLK64, F_UNLCK, 0, 1));
    say(" %s\n", ends(p));
    // Each has what the other wants.
    next_turn(0);
    lock(f, F_SETLK64, F_WRLCK, 0, 1);
    p = fork();
    if (!p) {
        lock(f, F_SETLK64, F_WRLCK, 1, 1);
        next_turn(1);
        long r = lock(f, F_SETLKW64, F_WRLCK, 0, 1);
        _exit(r == 0);
    }
    wait_turn(1);
    usleep(50000);
    say("both %ld", lock(f, F_SETLKW64, F_WRLCK, 1, 1));
    lock(f, F_SETLK64, F_UNLCK, 0, 1);
    say(" %s", ends(p));
    // An end lets go.
    IN_CHILD(lock(f, F_SETLK64, F_WRLCK, 0, 0));
    say(" after it %ld\n", lock(f, F_SETLK64, F_WRLCK, 0, 0));
    // A signal ends the wait.
    p = fork();
    if (!p) {
        struct sigaction a = {.sa_handler = (void (*)(int))abs};
        sigaction(SIGUSR2, &a, NULL);
        next_turn(5);
        say("a signal %ld", lock(f, F_SETLKW64, F_WRLCK, 0, 1));
        _exit(0);
    }
    wait_turn(5);
    usleep(20000);
    kill(p, SIGUSR2);
    ends(p);
    lock(f, F_SETLK64, F_UNLCK, 0, 0);

    // Of an open file.
    g = open(in_dir("sharing.file"), O_RDWR);
    int d = dup(f);
    say("\nopen file %ld", lock(f, F_OFD_SETLK, F_WRLCK, 0, 10));
    say(" same %ld another %ld", lock(d, F_OFD_SETLK, F_WRLCK, 5, 10), lock(g, F_OFD_SETLK, F_WRLCK, 5, 10));
    ask(g, F_OFD_GETLK, F_WRLCK, 0, 0), ask(g, F_GETLK64, F_WRLCK, 0, 0);
    say(" process %ld", lock(g, F_SETLK64, F_WRLCK, 0, 1));
    IN_CHILD(say(" child %ld %ld", lock(f, F_OFD_SETLK, F_WRLCK, 0, 10), lock(g, F_OFD_SETLK, F_WRLCK, 0, 1)));
    l = lock_of(F_WRLCK, SEEK_SET, 0, 1), l.l_pid = 5;
    say(" pid %ld", R(fcntl(f, F_OFD_SETLK, &l)));
    close(d);
    say(" one closed %ld", lock(g, F_OFD_SETLK, F_WRLCK, 0, 1));
    close(f);
    say(" both %ld\n", lock(g, F_OFD_SETLK, F_WRLCK, 0, 1));
    close(g);

    // flock
    f = open(in_dir("sharing.file"), O_RDWR), g = open(in_dir("sharing.file"), O_RDWR);
    say("flock %ld again %ld another %ld share %ld", R(flock(f, LOCK_EX)), R(flock(f, LOCK_EX | LOCK_NB)), R(flock(g, LOCK_EX | LOCK_NB)), R(flock(g, LOCK_SH | LOCK_NB)));
    say(" fcntl %ld", lock(g, F_SETLK64, F_WRLCK, 0, 0));
    say(" down %ld", R(flock(f, LOCK_SH)));
    say(" share %ld up %ld", R(flock(g, LOCK_SH | LOCK_NB)), R(flock(f, LOCK_EX | LOCK_NB)));
    say(" lost %ld", R(flock(g, LOCK_EX | LOCK_NB)));
    say(" of a child %s", IN_CHILD(say(" [%ld %ld]", R(flock(g, LOCK_EX | LOCK_NB)), R(flock(f, LOCK_SH | LOCK_NB)))));
    say(" still %ld", R(flock(f, LOCK_SH | LOCK_NB)));
    close(g);
    say(" closed %ld", R(flock(f, LOCK_SH | LOCK_NB)));
    say(" odd %ld %ld %ld", R(flock(f, 0)), R(flock(f, LOCK_EX | LOCK_SH)), R(flock(999, LOCK_EX)));
    int q[2];
    pipe(q);
    say(" pipe %ld\n", R(flock(q[0], LOCK_EX | LOCK_NB)));
    g = open(in_dir("sharing.file"), O_RDWR);
    flock(f, LOCK_EX), next_turn(0);
    p = fork();
    if (!p) {
        next_turn(1);
        long r = R(flock(g, LOCK_EX));
        say("waited %ld turn %d", r, shared->turn[0]);
        _exit(0);
    }
    wait_turn(1);
    usleep(20000);
    next_turn(2), flock(f, LOCK_UN);
    say(" %s\n", ends(p));
    close(f), close(g), close(ro), close(wo), close(q[0]), close(q[1]);
}

// ---- filters -----------------------------------------------------------------

#if __aarch64__
#define ARCH AUDIT_ARCH_AARCH64
#elif __arm__
#define ARCH AUDIT_ARCH_ARM
#else
#define ARCH AUDIT_ARCH_X86_64
#endif
#define LOAD(what) BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, what))
#define IF(v) BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, v, 0, 1)
#define RET(v) BPF_STMT(BPF_RET | BPF_K, v)
#define INSTALL(...) ({ struct sock_filter f_[] = {__VA_ARGS__}; struct sock_fprog p_ = {sizeof f_ / sizeof *f_, f_}; R(prctl(PR_SET_SECCOMP, SECCOMP_MODE_FILTER, &p_)); })
#define FILTER(flags, ...) ({ struct sock_filter f_[] = {__VA_ARGS__}; struct sock_fprog p_ = {sizeof f_ / sizeof *f_, f_}; R(syscall(__NR_seccomp, SECCOMP_SET_MODE_FILTER, flags, &p_)); })
#define NNP prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0)

static void trapped(int sig, siginfo_t* i, void* u) {
    ucontext_t* c = u;
    say(" [signal %d code %d errno %d call %d arch %d]", sig, i->si_code, i->si_errno, i->si_syscall == __NR_getppid, i->si_arch == ARCH);
#if __aarch64__
    c->uc_mcontext.regs[0] = 777;
#elif __arm__
    c->uc_mcontext.arm_r0 = 777;
#else
    c->uc_mcontext.gregs[REG_RAX] = 777;
#endif
}
static void* in_thread(void* p) {
    while (!__atomic_load_n((int*)p, __ATOMIC_SEQ_CST)) sched_yield();
    say(" thread %ld", R(syscall(__NR_getppid)) == -11 ? -11L : 0L);
    return NULL;
}
static void filters(void) {
    say("== filters\n");
    say("%s", IN_CHILD(say("without %ld ", INSTALL(RET(SECCOMP_RET_ALLOW)))));
    say(" %s\n", IN_CHILD(NNP; say("told %d ", prctl(PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0)); say("set %ld", INSTALL(LOAD(nr), IF(__NR_getppid), RET(SECCOMP_RET_ERRNO | 7), RET(SECCOMP_RET_ALLOW)));
                       say(" getppid %ld", R(syscall(__NR_getppid))); say(" mode %d", prctl(PR_GET_SECCOMP));
                       say(" child %s", IN_CHILD(_exit(syscall(__NR_getppid) == -1 && errno == 7 ? 7 : 1)))));
    say("trap %s\n", IN_CHILD(NNP; struct sigaction a = {.sa_sigaction = trapped, .sa_flags = SA_SIGINFO}; sigaction(SIGSYS, &a, NULL);
                             INSTALL(LOAD(nr), IF(__NR_getppid), RET(SECCOMP_RET_TRAP | 33), RET(SECCOMP_RET_ALLOW)); say(" gives %ld", R(syscall(__NR_getppid)))));
    say("trap without a handler %s\n", IN_CHILD(NNP; INSTALL(LOAD(nr), IF(__NR_getppid), RET(SECCOMP_RET_TRAP), RET(SECCOMP_RET_ALLOW)); syscall(__NR_getppid)));
    say("blocked trap %s\n", IN_CHILD(NNP; struct sigaction a = {.sa_sigaction = trapped, .sa_flags = SA_SIGINFO}; sigaction(SIGSYS, &a, NULL); sigset_t s; sigemptyset(&s); sigaddset(&s, SIGSYS); sigprocmask(SIG_BLOCK, &s, NULL);
                                     INSTALL(LOAD(nr), IF(__NR_getppid), RET(SECCOMP_RET_TRAP), RET(SECCOMP_RET_ALLOW)); syscall(__NR_getppid)));
    say("kill %s", IN_CHILD(NNP; INSTALL(LOAD(nr), IF(__NR_getppid), RET(SECCOMP_RET_KILL_PROCESS), RET(SECCOMP_RET_ALLOW)); syscall(__NR_getppid)));
    say(" thread %s", IN_CHILD(NNP; INSTALL(LOAD(nr), IF(__NR_getppid), RET(SECCOMP_RET_KILL_THREAD), RET(SECCOMP_RET_ALLOW)); syscall(__NR_getppid)));
    say(" unknown %s", IN_CHILD(NNP; INSTALL(LOAD(nr), IF(__NR_getppid), RET(0x12340000), RET(SECCOMP_RET_ALLOW)); syscall(__NR_getppid)));
    say(" trace %s", IN_CHILD(NNP; INSTALL(LOAD(nr), IF(__NR_getppid), RET(SECCOMP_RET_TRACE | 5), RET(SECCOMP_RET_ALLOW)); say("%ld", R(syscall(__NR_getppid)))));
    say(" log %s\n", IN_CHILD(NNP; INSTALL(LOAD(nr), IF(__NR_getppid), RET(SECCOMP_RET_LOG), RET(SECCOMP_RET_ALLOW)); say("%d", R(syscall(__NR_getppid)) > 0)));
    // The arguments, and more than one filter: the one that allows least wins.
    say("by arguments %s\n", IN_CHILD(NNP; INSTALL(LOAD(nr), BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, __NR_prctl, 0, 4), LOAD(args[0]), BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, PR_GET_DUMPABLE, 0, 2), LOAD(args[1]), BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ERRNO | 9), RET(SECCOMP_RET_ALLOW));
                                     say("%ld %ld", R(prctl(PR_GET_DUMPABLE, 1, 0, 0, 0)), R(prctl(PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0)))));
    say("three %s\n", IN_CHILD(NNP; INSTALL(LOAD(nr), IF(__NR_getppid), RET(SECCOMP_RET_ERRNO | 1), RET(SECCOMP_RET_ALLOW)); INSTALL(LOAD(nr), IF(__NR_getppid), RET(SECCOMP_RET_ERRNO | 2), RET(SECCOMP_RET_ALLOW)); INSTALL(RET(SECCOMP_RET_ALLOW));
                              say("%ld", R(syscall(__NR_getppid)))));
    say("sums %s\n", IN_CHILD(NNP; INSTALL(LOAD(nr), IF(__NR_getppid), BPF_STMT(BPF_JMP | BPF_JA, 1), RET(SECCOMP_RET_ALLOW), BPF_STMT(BPF_LD | BPF_IMM, 100), BPF_STMT(BPF_ALU | BPF_DIV | BPF_K, 7), BPF_STMT(BPF_ST, 3), BPF_STMT(BPF_LDX | BPF_MEM, 3), BPF_STMT(BPF_ALU | BPF_MUL | BPF_X, 0),
                                     BPF_STMT(BPF_ALU | BPF_SUB | BPF_K, 96), BPF_STMT(BPF_ALU | BPF_LSH | BPF_K, 1), BPF_STMT(BPF_ALU | BPF_XOR | BPF_K, 3), BPF_STMT(BPF_ALU | BPF_OR | BPF_K, SECCOMP_RET_ERRNO), BPF_STMT(BPF_RET | BPF_A, 0));
                             say("%ld", R(syscall(__NR_getppid)))));
    say("a big error %s\n", IN_CHILD(NNP; INSTALL(LOAD(nr), IF(__NR_getppid), RET(SECCOMP_RET_ERRNO | 0xffff), RET(SECCOMP_RET_ALLOW)); say("%ld", R(syscall(__NR_getppid))); INSTALL(LOAD(nr), IF(__NR_getpgid), RET(SECCOMP_RET_ERRNO), RET(SECCOMP_RET_ALLOW)); say(" none %ld", R(syscall(__NR_getpgid, 0)))));
    say("wrong %s\n", IN_CHILD(NNP; say("%ld", INSTALL(LOAD(nr))); say(" %ld", INSTALL(BPF_STMT(BPF_LD | BPF_B | BPF_ABS, 0), RET(SECCOMP_RET_ALLOW))); say(" %ld", INSTALL(BPF_STMT(BPF_LD | BPF_W | BPF_ABS, 64), RET(SECCOMP_RET_ALLOW)));
                               say(" %ld", INSTALL(BPF_STMT(BPF_LD | BPF_W | BPF_ABS, 2), RET(SECCOMP_RET_ALLOW))); say(" %ld", INSTALL(BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, 0, 5, 0), RET(SECCOMP_RET_ALLOW)));
                               say(" %ld", INSTALL(BPF_STMT(BPF_ALU | BPF_DIV | BPF_K, 0), RET(SECCOMP_RET_ALLOW))); struct sock_fprog none = {0, NULL}; say(" %ld", R(prctl(PR_SET_SECCOMP, 2, &none))); say(" %ld", R(prctl(PR_SET_SECCOMP, 9, 0)))));
    say("call %s\n", IN_CHILD(uint32_t a[] = {SECCOMP_RET_TRAP, SECCOMP_RET_KILL_PROCESS, 0x12340000}; for (int i = 0; i < 3; i++) say(" %ld", R(syscall(__NR_seccomp, SECCOMP_GET_ACTION_AVAIL, 0, &a[i])));
                              say(" %ld %ld", R(syscall(__NR_seccomp, 77, 0, NULL)), R(syscall(__NR_seccomp, SECCOMP_SET_MODE_STRICT, 1, NULL))); NNP; say(" %ld", FILTER(SECCOMP_FILTER_FLAG_LOG, RET(SECCOMP_RET_ALLOW)));
                              say(" %ld", FILTER(1 << 20, RET(SECCOMP_RET_ALLOW)))));
    say("all threads %s\n", IN_CHILD(int go = 0; pthread_t t; pthread_create(&t, NULL, in_thread, &go); NNP; say("%ld", FILTER(SECCOMP_FILTER_FLAG_TSYNC, LOAD(nr), IF(__NR_getppid), RET(SECCOMP_RET_ERRNO | 11), RET(SECCOMP_RET_ALLOW)));
                                     __atomic_store_n(&go, 1, __ATOMIC_SEQ_CST); pthread_join(t, NULL)));
    say("one thread %s\n", IN_CHILD(int go = 0; pthread_t t; pthread_create(&t, NULL, in_thread, &go); NNP; say("%ld", FILTER(0, LOAD(nr), IF(__NR_getppid), RET(SECCOMP_RET_ERRNO | 11), RET(SECCOMP_RET_ALLOW)));
                                    __atomic_store_n(&go, 1, __ATOMIC_SEQ_CST); pthread_join(t, NULL); pthread_create(&t, NULL, in_thread, &go), pthread_join(t, NULL)));
}

// A tracer is asked about a call, and what the filter says of it is its message.
static void traced_filter(void) {
    pid_t p = fork();
    if (!p) {
        ptrace(PTRACE_TRACEME, 0, 0, 0);
        raise(SIGSTOP);
        NNP, INSTALL(LOAD(nr), IF(__NR_getppid), RET(SECCOMP_RET_TRACE | 5), RET(SECCOMP_RET_ALLOW));
        long r = R(syscall(__NR_getppid));
        _exit(r > 0 ? 0 : 4);
    }
    int s = 0;
    unsigned long m = 0;
    waitpid(p, &s, 0);
    say("tracer: stop %d", WSTOPSIG(s));
    say(" options %ld", R(ptrace(PTRACE_SETOPTIONS, p, 0, PTRACE_O_TRACESECCOMP)));
    for (int i = 0; i < 5; i++) {
        ptrace(PTRACE_CONT, p, 0, 0);
        waitpid(p, &s, 0);
        if (!WIFSTOPPED(s)) break;
        ptrace(PTRACE_GETEVENTMSG, p, 0, &m);
        say(" event %x message %lu", s >> 8, m);
    }
    say(" then %s %d\n", WIFEXITED(s) ? "exit" : "signal", WIFEXITED(s) ? WEXITSTATUS(s) : WTERMSIG(s));
}

// ---- options and limits --------------------------------------------------------

static void options(void) {
    say("== options\n");
    say("caps");
    IN_CHILD(say(" keep %d", prctl(PR_GET_KEEPCAPS) & 0); say(" %ld", R(prctl(PR_SET_KEEPCAPS, 1))); say(" %d", prctl(PR_GET_KEEPCAPS)); say(" %ld", R(prctl(PR_SET_KEEPCAPS, 2)));
             say(" read %d", prctl(PR_CAPBSET_READ, 0) & 0); say(" %ld", R(prctl(PR_CAPBSET_READ, 99))); say(" drop %ld", R(prctl(PR_CAPBSET_DROP, 1))); say(" bits %ld %ld", R(prctl(PR_GET_SECUREBITS)), R(prctl(PR_SET_SECUREBITS, 1)));
             say(" ambient %ld %ld %ld %ld", R(prctl(PR_CAP_AMBIENT, PR_CAP_AMBIENT_IS_SET, 1, 0, 0)), R(prctl(PR_CAP_AMBIENT, PR_CAP_AMBIENT_RAISE, 1, 0, 0)), R(prctl(PR_CAP_AMBIENT, PR_CAP_AMBIENT_CLEAR_ALL, 0, 0, 0)), R(prctl(PR_CAP_AMBIENT, 9, 0, 0, 0))));
    say("\nslack");
    IN_CHILD(say(" %ld", R(prctl(PR_GET_TIMERSLACK))); prctl(PR_SET_TIMERSLACK, 1234); say(" %ld", R(prctl(PR_GET_TIMERSLACK))); IN_CHILD(say(" child %ld", R(prctl(PR_GET_TIMERSLACK))); prctl(PR_SET_TIMERSLACK, 0); say(" %ld", R(prctl(PR_GET_TIMERSLACK)))));
    say("\ntiming %ld %ld %ld", R(prctl(PR_GET_TIMING)), R(prctl(PR_SET_TIMING, 0)), R(prctl(PR_SET_TIMING, 1)));
    say(" perf %ld %ld", R(prctl(PR_TASK_PERF_EVENTS_DISABLE)), R(prctl(PR_TASK_PERF_EVENTS_ENABLE)));
    say(" memory failures %ld", R(prctl(PR_MCE_KILL_GET, 0, 0, 0, 0)));
    IN_CHILD(say(" %ld", R(prctl(PR_MCE_KILL, PR_MCE_KILL_SET, PR_MCE_KILL_EARLY, 0, 0))); say(" %ld", R(prctl(PR_MCE_KILL_GET, 0, 0, 0, 0))); say(" %ld", R(prctl(PR_MCE_KILL, PR_MCE_KILL_CLEAR, 0, 0, 0))); say(" %ld", R(prctl(PR_MCE_KILL_GET, 0, 0, 0, 0))); say(" %ld", R(prctl(PR_MCE_KILL, 7, 0, 0, 0))));
    say("\nhuge pages %ld", R(prctl(PR_GET_THP_DISABLE, 0, 0, 0, 0)));
    IN_CHILD(say(" %ld", R(prctl(PR_SET_THP_DISABLE, 1, 0, 0, 0))); say(" %ld", R(prctl(PR_GET_THP_DISABLE, 0, 0, 0, 0))); IN_CHILD(say(" child %ld", R(prctl(PR_GET_THP_DISABLE, 0, 0, 0, 0)))); say(" odd %ld", R(prctl(PR_GET_THP_DISABLE, 1, 0, 0, 0))));
    say(" memory map %ld flusher %ld unknown %ld", R(prctl(PR_SET_MM, PR_SET_MM_BRK, 0, 0, 0)), R(prctl(57, 1, 0, 0, 0)), R(prctl(9999)));
    say(" privileges %ld", R(prctl(PR_SET_NO_NEW_PRIVS, 1, 1, 0, 0)));
    IN_CHILD(prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); say(" %ld", R(prctl(PR_SET_NO_NEW_PRIVS, 0, 0, 0, 0))); say(" %ld", R(prctl(PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0))); IN_CHILD(say(" child %ld", R(prctl(PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0)))));
    // Who takes the children of a child.
    int r = 0;
    say("\nreaper %ld", R(prctl(PR_GET_CHILD_SUBREAPER, &r)));
    say(" %d %s\n", r, IN_CHILD(prctl(PR_SET_CHILD_SUBREAPER, 1); prctl(PR_GET_CHILD_SUBREAPER, &r); say(" %d", r); next_turn(0); pid_t me = getpid(), p = fork(); if (!p) {
                                  prctl(PR_GET_CHILD_SUBREAPER, &r), say(" of a child %d", r);
                                  if (!fork()) {
                                      while (getppid() != me) usleep(1000);
                                      _exit(23);
                                  }
                                  _exit(0);
                              } waitpid(p, NULL, 0); int s = 0; say(" left to it %d", wait(&s) > 0); say(" with %d", WEXITSTATUS(s))));

    struct rlimit l, k = {50, 100};
    getrlimit(RLIMIT_NOFILE, &l);
    say("files %s\n", IN_CHILD(say("%ld", R(setrlimit(RLIMIT_NOFILE, &k))); getrlimit(RLIMIT_NOFILE, &l); say(" [%ld %ld]", (long)l.rlim_cur, (long)l.rlim_max); int n = 0, last = -1, f; while ((f = open("/dev/null", O_RDONLY)) >= 0) last = f, n++;
                               say(" last %d %d", last, -errno); int s[2]; close(49); say(" pair %ld dup %ld", R(socketpair(AF_UNIX, SOCK_STREAM, 0, s)), R(dup(0))); say(" %ld", R(dup(0))); say(" high %ld %ld", R(dup2(0, 50)), R(fcntl(0, F_DUPFD, 50)));
                               IN_CHILD(getrlimit(RLIMIT_NOFILE, &l); say(" child [%ld %ld]", (long)l.rlim_cur, (long)l.rlim_max)); k.rlim_cur = 100; say(" up %ld", R(setrlimit(RLIMIT_NOFILE, &k))); k.rlim_max = 101; say(" too far %ld", R(setrlimit(RLIMIT_NOFILE, &k)));
                               k.rlim_cur = 90, k.rlim_max = 80; say(" crossed %ld", R(setrlimit(RLIMIT_NOFILE, &k))); say(" none %ld", R(setrlimit(99, &k)))));
    struct rlimit64 a = {0, 5}, b = {9, 9};
    say("prlimit %s\n", IN_CHILD(say("%ld", R(prlimit64(0, RLIMIT_CORE, &a, &b))); say(" %ld", R(prlimit64(getpid(), RLIMIT_CORE, NULL, &b))); say(" [%ld %ld]", (long)b.rlim_cur, (long)b.rlim_max); say(" nobody %ld", R(prlimit64(999999, RLIMIT_CORE, NULL, &b)));
                                 a.rlim_max = 0; prlimit64(getppid(), RLIMIT_CORE, NULL, &b); say(" of the parent %d", b.rlim_max != 5)));
    k.rlim_cur = 100, k.rlim_max = 200;
    say("size %s", IN_CHILD(setrlimit(RLIMIT_FSIZE, &k); int f = file_with(""); char z[90] = {0}; say("%ld", R(write(f, z, 90))); say(" %ld", R(write(f, z, 90))); signal(SIGXFSZ, SIG_IGN); say(" %ld", R(write(f, z, 90))); say(" %ld", R(ftruncate(f, 101)));
                            say(" %ld", R(ftruncate(f, 100))); signal(SIGXFSZ, SIG_DFL); write(f, z, 1)));
    say("\n");
}

// Nothing but reading, writing and ending: not for who has a filter already, as every
// application since Android 8.
const char* strict_mode(void) {
    shared->at = 0;
    int p[2];
    char b[9] = "";
    pipe(p);
    say("strict %s", IN_CHILD(long r = R(prctl(PR_SET_SECCOMP, SECCOMP_MODE_STRICT)); syscall(__NR_write, p[1], r ? "no" : "yes", 3); syscall(__NR_getppid)));
    read(p[0], b, 3);
    say(" %s", b);
    say(" %s\n", IN_CHILD(prctl(PR_SET_SECCOMP, SECCOMP_MODE_STRICT); syscall(__NR_exit, 4)));
    close(p[0]), close(p[1]);
    return shared->text;
}

const char* sharing(const char* where) {
    dir = where;
    if (!shared) shared = mmap(NULL, sizeof *shared, PROT_READ | PROT_WRITE, MAP_SHARED | MAP_ANONYMOUS, -1, 0);
    memset(shared, 0, sizeof *shared);
    rights();
    locks();
    filters();
    traced_filter();
    options();
    unlink(in_dir("sharing.file"));
    return shared->text;
}

// For a snapshot: a descriptor on its way, and a lock.
static int way[2], held;
int hold(const char* where) {
    dir = where;
    int f = file_with("kept"), n = socketpair(AF_UNIX, SOCK_STREAM, 0, way);
    give(way[0], "x", 1, &f, 1, NULL);
    close(f);
    held = open(in_dir("sharing.file"), O_RDWR);
    return n | flock(held, LOCK_EX) | lock(held, F_SETLK, F_WRLCK, 0, 0);
}
int taken(void) {
    char c = 0;
    struct got g = take(way[1], 1, ROOM, MSG_DONTWAIT);
    if (g.fds != 1) return -1;
    read(g.fd[0], &c, 1);
    drop(g);
    return c;
}
int let_go(void) { return close(held); }
int locked(void) {
    int f = open(in_dir("sharing.file"), O_RDWR), r = R(flock(f, LOCK_EX | LOCK_NB));
    close(f);
    return -r;
}
#if __arm__
static volatile int came;
static void noted(int s) { came = s; }
// The calls that only 32-bit code has.
int old_calls(const char* where) {
    dir = where;
    int f = file_with("x"), n = 0;
    symlink("nothing", in_dir("sharing.link"));
    n |= syscall(212, in_dir("sharing.file"), getuid(), getgid()) != 0;
    n |= (R(syscall(212, in_dir("sharing.link"), getuid(), getgid())) != -ENOENT) << 1;
    n |= (syscall(198, in_dir("sharing.link"), getuid(), getgid()) != 0) << 2;
    n |= (R(syscall(212, in_dir("sharing.file"), 0, 0)) != -EPERM) << 3;
    signal(SIGUSR1, noted);
    sigset_t s;
    sigemptyset(&s), sigaddset(&s, SIGUSR1), sigprocmask(SIG_BLOCK, &s, NULL);
    raise(SIGUSR1);
    n |= came << 4;
    n |= (R(syscall(72, 0, 0, 0)) != -EINTR) << 8 | (came != SIGUSR1) << 9;
    sigprocmask(SIG_BLOCK, NULL, &s);
    n |= !sigismember(&s, SIGUSR1) << 10;
    close(f), unlink(in_dir("sharing.link")), unlink(in_dir("sharing.file"));
    return n;
}
#endif

#ifdef MAIN
int main(void) { return fputs(sharing("/tmp"), stdout) < 0; }
#endif
