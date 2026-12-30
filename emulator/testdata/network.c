// Sockets of the Internet and Unix ones with a name, between the threads of one program.
// As a program it prints the same lines on Linux. Compiled with
//
//	aarch64-linux-android34-clang -shared -fPIC -O1 -s -o network.so network.c
//	armv7a-linux-androideabi34-clang with the same options and -o network-arm32.so
//
// and, for the reference (network.txt: Linux 7.0, x86_64), clang -DMAIN -pthread (gcc
// evaluates arguments in the other order).
#define _GNU_SOURCE
#include <arpa/inet.h>
#include <errno.h>
#include <fcntl.h>
#include <ifaddrs.h>
#include <net/if.h>
#include <netdb.h>
#include <netinet/in.h>
#include <netinet/tcp.h>
#include <poll.h>
#include <pthread.h>
#include <signal.h>
#include <stdarg.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/epoll.h>
#include <sys/ioctl.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/time.h>
#include <sys/timerfd.h>
#include <sys/uio.h>
#include <sys/un.h>
#include <unistd.h>

static char text[1 << 16];
static int at;
__attribute__((format(printf, 1, 2))) static void say(const char* f, ...) {
    va_list a;
    va_start(a, f);
    at += vsnprintf(text + at, sizeof text - at, f, a);
    va_end(a);
}

// The result of a call, or the error with a minus.
#define R(x) ({ errno = 0; long r_ = (x); r_ == -1 ? -(long)errno : r_; })
#define SA(x) ((struct sockaddr*)&(x))

static struct sockaddr_in in4(const char* ip, int port) {
    struct sockaddr_in a = {.sin_family = AF_INET, .sin_port = htons(port)};
    inet_pton(AF_INET, ip, &a.sin_addr);
    return a;
}
static struct sockaddr_in6 in6(const char* ip, int port) {
    struct sockaddr_in6 a = {.sin6_family = AF_INET6, .sin6_port = htons(port)};
    inet_pton(AF_INET6, ip, &a.sin6_addr);
    return a;
}
static int port_of(int fd) {
    struct sockaddr_storage a;
    socklen_t n = sizeof a;
    return getsockname(fd, SA(a), &n) ? -errno : ntohs(((struct sockaddr_in*)&a)->sin_port);
}
static int option(int fd, int level, int name) {
    int v = -1;
    socklen_t n = sizeof v;
    return getsockopt(fd, level, name, &v, &n) ? -errno : v;
}
static int set(int fd, int level, int name, int v) { return R(setsockopt(fd, level, name, &v, sizeof v)); }
static int events(int fd) {
    struct pollfd p = {fd, POLLIN | POLLOUT, 0};
    poll(&p, 1, 0);
    return p.revents;
}
static int blocking(int fd, int yes) {
    int f = fcntl(fd, F_GETFL);
    return fcntl(fd, F_SETFL, yes ? f & ~O_NONBLOCK : f | O_NONBLOCK);
}
static int server(int* port) {
    int s = socket(AF_INET, SOCK_STREAM, 0);
    struct sockaddr_in a = in4("127.0.0.1", 0);
    bind(s, SA(a), sizeof a);
    listen(s, 8);
    *port = port_of(s);
    return s;
}
static void two(int* a, int* b) {  // connected
    int port, s = server(&port);
    *a = socket(AF_INET, SOCK_STREAM, 0);
    struct sockaddr_in to = in4("127.0.0.1", port);
    connect(*a, SA(to), sizeof to);
    *b = accept(s, NULL, NULL);
    close(s);
}
static const char* shown(struct sockaddr* a, socklen_t n, int port) {
    static char out[200];
    char ip[64] = "";
    if (n == 0) return "nobody";
    switch (a->sa_family) {
    case AF_INET:
        inet_ntop(AF_INET, &((struct sockaddr_in*)a)->sin_addr, ip, sizeof ip);
        snprintf(out, sizeof out, "%s:%s/%d", ip, ntohs(((struct sockaddr_in*)a)->sin_port) == port ? "same" : "other", (int)n);
        break;
    case AF_INET6:
        inet_ntop(AF_INET6, &((struct sockaddr_in6*)a)->sin6_addr, ip, sizeof ip);
        snprintf(out, sizeof out, "[%s]:%s/%d", ip, ntohs(((struct sockaddr_in6*)a)->sin6_port) == port ? "same" : "other", (int)n);
        break;
    case AF_UNIX:
        snprintf(out, sizeof out, "unix %c%.*s/%d", n > 2 && !a->sa_data[0] ? '@' : ' ', (int)n - 3 > 0 ? (int)n - 3 : 0, a->sa_data + (n > 2 && !a->sa_data[0]), (int)n);
        break;
    default:
        snprintf(out, sizeof out, "family %d/%d", a->sa_family, (int)n);
    }
    return out;
}

static void opening(void) {
    int s;
    say("socket: type %ld proto %ld proto2 %ld family %ld raw %ld\n", R(socket(AF_INET, 9, 0)), R(socket(AF_INET, SOCK_STREAM, IPPROTO_UDP)),
        R(socket(AF_INET, SOCK_DGRAM, IPPROTO_TCP)), R(socket(77, SOCK_STREAM, 0)), R(socket(AF_INET, SOCK_RAW, IPPROTO_ICMP)));
    s = socket(AF_INET, SOCK_STREAM | SOCK_CLOEXEC | SOCK_NONBLOCK, 0);
    say("flags %d %x\n", fcntl(s, F_GETFD), fcntl(s, F_GETFL) & O_NONBLOCK);
    struct stat st;
    fstat(s, &st);
    say("mode %o\n", st.st_mode);
    say("type %d domain %d proto %d error %d listens %d\n", option(s, SOL_SOCKET, SO_TYPE), option(s, SOL_SOCKET, SO_DOMAIN), option(s, SOL_SOCKET, SO_PROTOCOL),
        option(s, SOL_SOCKET, SO_ERROR), option(s, SOL_SOCKET, SO_ACCEPTCONN));
    say("fresh: events %x read %ld write %ld", events(s), R(read(s, &st, 4)), R(send(s, &st, 4, MSG_NOSIGNAL)));
    struct sockaddr_storage a;
    socklen_t n = sizeof a;
    say(" peer %ld shutdown %ld accept %ld", R(getpeername(s, SA(a), &n)), R(shutdown(s, SHUT_RD)), R(accept(s, NULL, NULL)));
    n = sizeof a;
    say(" name %ld", R(getsockname(s, SA(a), &n)));
    say(" %s\n", shown(SA(a), n, 0));
    say("not a socket %ld, not open %ld, lseek %ld, pread %ld\n", R(connect(open("/dev/null", O_RDWR), SA(a), n)), R(listen(999, 1)), R(lseek(s, 0, SEEK_SET)), R(pread(s, &st, 1, 0)));
    close(s);
}

static void options(void) {
    int s = socket(AF_INET, SOCK_STREAM, 0), u = socket(AF_INET, SOCK_DGRAM, 0);
    static const struct { const char* name; int level, option; } o[] = {
        {"reuse", SOL_SOCKET, SO_REUSEADDR}, {"keepalive", SOL_SOCKET, SO_KEEPALIVE}, {"broadcast", SOL_SOCKET, SO_BROADCAST}, {"nodelay", IPPROTO_TCP, TCP_NODELAY},
        {"keepidle", IPPROTO_TCP, TCP_KEEPIDLE}, {"tos", IPPROTO_IP, IP_TOS}, {"ttl", IPPROTO_IP, IP_TTL}};
    for (unsigned i = 0; i < sizeof o / sizeof *o; i++) {
        int before = option(s, o[i].level, o[i].option), r = set(s, o[i].level, o[i].option, 16);
        say("%s: %d, set %d, %d; udp %d\n", o[i].name, before, r, option(s, o[i].level, o[i].option), option(u, o[i].level, o[i].option));
    }
    char c = 1;
    struct timeval tv = {1, 500000}, back = {0, 0};
    socklen_t n = sizeof back;
    say("short %ld unknown %ld level %ld readonly %ld\n", R(setsockopt(s, SOL_SOCKET, SO_REUSEADDR, &c, 1)), R(setsockopt(s, SOL_SOCKET, 999, &tv, 4)),
        R(setsockopt(s, 999, 1, &tv, 4)), R(setsockopt(s, SOL_SOCKET, SO_TYPE, &tv, 4)));
    say("timeout %ld", R(setsockopt(s, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof tv)));
    getsockopt(s, SOL_SOCKET, SO_RCVTIMEO, &back, &n);
    say(" %ld.%06ld/%d", (long)back.tv_sec, (long)back.tv_usec, n == sizeof back);
    tv.tv_usec = 5000000;
    say(" bad %ld\n", R(setsockopt(s, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof tv)));
    struct linger l = {1, 3}, m = {9, 9};
    setsockopt(s, SOL_SOCKET, SO_LINGER, &l, sizeof l);
    n = 4;
    say("linger %ld %d %d/%d\n", R(getsockopt(s, SOL_SOCKET, SO_LINGER, &m, &n)), m.l_onoff, m.l_linger, (int)n);
    say("buffer %d %d\n", set(s, SOL_SOCKET, SO_RCVBUF, 5000), option(s, SOL_SOCKET, SO_RCVBUF));
    close(s), close(u);
}

static void addresses(void) {
    int port, s = server(&port), t = socket(AF_INET, SOCK_STREAM, 0);
    struct sockaddr_in same = in4("127.0.0.1", port), far = in4("8.8.4.4", 0), low = in4("127.0.0.1", 80), any = in4("0.0.0.0", 0);
    struct sockaddr_in6 six = in6("::1", 0);
    say("bind: used %ld far %ld low %ld family %ld short %ld", R(bind(t, SA(same), sizeof same)), R(bind(t, SA(far), sizeof far)), R(bind(t, SA(low), sizeof low)),
        R(bind(t, SA(six), sizeof six)), R(bind(t, SA(any), 8)));
    say(" ok %ld again %ld\n", R(bind(t, SA(any), sizeof any)), R(bind(t, SA(any), sizeof any)));
    close(t);
    t = socket(AF_INET, SOCK_STREAM, 0);
    set(t, SOL_SOCKET, SO_REUSEADDR, 1);
    say("reuse of one that listens %ld\n", R(bind(t, SA(same), sizeof same)));
    say("listen without bind %ld, port %d; connect on it %ld\n", R(listen(t, 1)), port_of(t) > 0, R(connect(t, SA(same), sizeof same)));
    close(t);
    int u = socket(AF_INET, SOCK_DGRAM, 0), v = socket(AF_INET, SOCK_DGRAM, 0);
    say("udp: same number as tcp %ld, twice %ld, listen %ld, accept %ld\n", R(bind(u, SA(same), sizeof same)), R(bind(v, SA(same), sizeof same)), R(listen(u, 1)), R(accept(u, 0, 0)));
    close(u), close(v), close(s);
    t = socket(AF_INET, SOCK_STREAM, 0);
    say("nobody there %ld", R(connect(t, SA(same), sizeof same)));
    say(" error %d events %x again %ld\n", option(t, SOL_SOCKET, SO_ERROR), events(t), R(connect(t, SA(same), sizeof same)));
    close(t);
}

static void connections(void) {
    int port, s = server(&port), c = socket(AF_INET, SOCK_STREAM, 0);
    struct sockaddr_in to = in4("127.0.0.1", port);
    struct sockaddr_storage a;
    socklen_t n;
    char b[64] = "";
    say("listening: events %x", events(s));
    say(" connect %ld again %ld events %x client %x", R(connect(c, SA(to), sizeof to)), R(connect(c, SA(to), sizeof to)), events(s), events(c));
    say(" early %ld\n", R(write(c, "hello", 5)));
    n = sizeof a;
    int d = accept(s, SA(a), &n);
    say("accepted from %s", shown(SA(a), n, port_of(c)));
    n = sizeof a, getsockname(d, SA(a), &n);
    say(" at %s", shown(SA(a), n, port));
    n = sizeof a, getpeername(c, SA(a), &n);
    say(" to %s", shown(SA(a), n, port));
    n = 6, getpeername(c, SA(a), &n);
    say(" cut %d\n", (int)n);
    int k = -1;
    ioctl(d, FIONREAD, &k);
    say("waiting %d peek %ld %.5s", k, R(recv(d, b, 64, MSG_PEEK)), b);
    say(" part %ld rest %ld none %ld\n", R(recv(d, b, 2, 0)), R(recv(d, b, 64, 0)), R(recv(d, b, 64, MSG_DONTWAIT)));
    struct iovec v[2] = {{"ab", 2}, {"cde", 3}};
    struct msghdr m = {.msg_iov = v, .msg_iovlen = 2, .msg_name = &a, .msg_namelen = sizeof a};
    m.msg_name = NULL, m.msg_namelen = 0;
    say("sendmsg %ld", R(sendmsg(d, &m, 0)));
    n = sizeof a;
    say(" recvfrom %ld address %d", R(recvfrom(c, b, 64, 0, SA(a), &n)), (int)n);
    say(" writev %ld readv", R(writev(d, v, 2)));
    struct iovec w[2] = {{b, 1}, {b + 10, 60}};
    say(" %ld %c%.4s", R(readv(c, w, 2)), b[0], b + 10);
    say(" empty %ld %ld\n", R(write(c, b, 0)), R(send(c, b, 0, 0)));
    say("half: %ld events %x %x read %ld", R(shutdown(c, SHUT_WR)), events(c), events(d), R(read(d, b, 9)));
    say(" write %ld back %ld read %ld again %ld\n", R(send(c, "x", 1, MSG_NOSIGNAL)), R(write(d, "still", 5)), R(read(c, b, 9)), R(shutdown(c, SHUT_WR)));
    close(d);
    say("closed: events %x read %ld write %ld\n", events(c), R(read(c, b, 9)), R(send(c, "x", 1, MSG_NOSIGNAL)));
    close(c), close(s);

    two(&c, &d);
    close(d);
    say("gone: events %x write %ld", events(c), R(send(c, "x", 1, MSG_NOSIGNAL)));
    usleep(1000);
    say(" then events %x write %ld read %ld error %d\n", events(c), R(send(c, "x", 1, MSG_NOSIGNAL)), R(read(c, b, 9)), option(c, SOL_SOCKET, SO_ERROR));
    close(c);
    two(&c, &d);
    write(c, "unread", 6);
    close(d);
    usleep(1000);
    say("unread: events %x read %ld then %ld write %ld\n", events(c), R(read(c, b, 9)), R(read(c, b, 9)), R(send(c, "x", 1, MSG_NOSIGNAL)));
    close(c);

    s = server(&port), c = socket(AF_INET, SOCK_STREAM | SOCK_NONBLOCK, 0);
    to = in4("127.0.0.1", port);
    long r = R(connect(c, SA(to), sizeof to));
    say("nonblocking: %d", r == 0 || r == -EINPROGRESS);
    usleep(1000);
    say(" events %x error %d accept %d\n", events(c), option(c, SOL_SOCKET, SO_ERROR), accept(s, 0, 0) > 0);
    blocking(s, 0);
    say("nobody to accept %ld\n", R(accept(s, 0, 0)));
    close(s), close(c);
}

static void datagrams(void) {
    int a = socket(AF_INET, SOCK_DGRAM, 0), b = socket(AF_INET, SOCK_DGRAM, 0), other = socket(AF_INET, SOCK_DGRAM, 0);
    struct sockaddr_in x = in4("127.0.0.1", 0), y = x, z;
    struct sockaddr_storage from;
    socklen_t n = sizeof x;
    char t[64] = "";
    bind(a, SA(x), sizeof x), getsockname(a, SA(x), &n);
    say("udp: events %x nowhere %ld port0 %ld", events(a), R(send(b, "x", 1, 0)), R(sendto(b, "x", 1, 0, SA(y), sizeof y)));
    say(" sent %ld %ld %ld", R(sendto(b, "first", 5, 0, SA(x), sizeof x)), R(sendto(b, "", 0, 0, SA(x), sizeof x)), R(sendto(b, "third", 5, 0, SA(x), sizeof x)));
    int k = -1;
    ioctl(a, FIONREAD, &k);
    say(" waiting %d events %x\n", k, events(a));
    n = sizeof from;
    say("got %ld", R(recvfrom(a, t, 64, 0, SA(from), &n)));
    say(" from %s", shown(SA(from), n, port_of(b)));
    say(" empty %ld cut %ld", R(recv(a, t, 64, 0)), R(recv(a, t, 2, MSG_TRUNC)));
    say(" none %ld\n", R(recv(a, t, 2, MSG_DONTWAIT)));
    say("large %ld\n", R(sendto(b, text, 65508, 0, SA(x), sizeof x)));
    n = sizeof z;
    z = in4("127.0.0.1", port_of(b));
    say("connect %ld send %ld", R(connect(a, SA(z), sizeof z)), R(send(a, "to b", 4, 0)));
    say(" stranger %ld heard %ld", R(sendto(other, "hey", 3, 0, SA(x), sizeof x)), R(recv(a, t, 64, MSG_DONTWAIT)));
    say(" b %ld", R(recv(b, t, 64, 0)));
    close(b);
    say(" gone: %ld", R(send(a, "x", 1, 0)));
    usleep(1000);
    say(" events %x then %ld then %ld", events(a), R(send(a, "x", 1, 0)), R(recv(a, t, 64, MSG_DONTWAIT)));
    struct sockaddr none = {.sa_family = AF_UNSPEC};
    say(" disconnect %ld send %ld\n", R(connect(a, &none, sizeof none)), R(send(a, "x", 1, 0)));
    close(a), close(other);
}

static void six(void) {
    int s = socket(AF_INET6, SOCK_STREAM, 0), c = socket(AF_INET6, SOCK_STREAM, 0), f = socket(AF_INET, SOCK_STREAM, 0);
    struct sockaddr_in6 a = in6("::", 0);
    struct sockaddr_storage from;
    socklen_t n = sizeof a;
    bind(s, SA(a), sizeof a), listen(s, 4), getsockname(s, SA(a), &n);
    struct sockaddr_in6 to = in6("::1", ntohs(a.sin6_port));
    struct sockaddr_in four = in4("127.0.0.1", ntohs(a.sin6_port));
    say("six: %d %ld", (int)n, R(connect(c, SA(to), sizeof to)));
    n = sizeof from;
    int d = accept(s, SA(from), &n);
    say(" from %s", shown(SA(from), n, port_of(c)));
    say(" four %ld", R(connect(f, SA(four), sizeof four)));
    n = sizeof from;
    int e = accept(s, SA(from), &n);
    say(" from %s v6only %d\n", shown(SA(from), n, port_of(f)), option(s, IPPROTO_IPV6, IPV6_V6ONLY));
    close(s), close(c), close(f), close(d), close(e);
}

static void corners(void) {
    int port, s = server(&port), t = socket(AF_INET, SOCK_STREAM, 0), u = socket(AF_INET, SOCK_STREAM, 0);
    struct sockaddr_in same = in4("127.0.0.1", port), other = in4("127.0.0.2", port), any = in4("0.0.0.0", port), free = in4("127.0.0.1", 0);
    struct sockaddr_storage a;
    socklen_t n = sizeof a;
    char b[9];
    say("corners: another address %ld any %ld", R(connect(t, SA(other), sizeof other)), R(connect(u, SA(any), sizeof any)));
    int d = accept(s, NULL, NULL);
    getpeername(u, SA(a), &n);
    say(" is %s", shown(SA(a), n, port));
    say(" flags %ld\n", R(accept4(s, NULL, NULL, 1)));
    int e = epoll_create1(0);
    struct epoll_event ev = {.events = EPOLLIN | EPOLLET}, got;
    epoll_ctl(e, EPOLL_CTL_ADD, s, &ev);
    int v = socket(AF_INET, SOCK_STREAM, 0), w = socket(AF_INET, SOCK_STREAM, 0);
    connect(v, SA(same), sizeof same);
    say("listener: %d", epoll_wait(e, &got, 1, 1000));
    say(" %d", epoll_wait(e, &got, 1, 0));
    connect(w, SA(same), sizeof same);
    say(" %d", epoll_wait(e, &got, 1, 1000));
    say(" shutdown %ld", R(shutdown(s, SHUT_RD)));
    usleep(1000);
    int x = socket(AF_INET, SOCK_STREAM, 0);
    say(" accept %ld connect %ld", R(accept(s, NULL, NULL)), R(connect(x, SA(same), sizeof same)));
    say(" waiting %ld events %x\n", R(read(v, b, 9)), events(w));
    close(s), close(t), close(u), close(d), close(e), close(v), close(w), close(x);

    s = socket(AF_INET, SOCK_STREAM, 0), v = socket(AF_INET, SOCK_STREAM, 0), w = socket(AF_INET, SOCK_STREAM, 0);
    any = in4("0.0.0.0", 0);
    bind(s, SA(any), sizeof any), listen(s, 4);
    same = in4("127.0.0.1", port_of(s));
    connect(v, SA(same), sizeof same), connect(w, SA(same), sizeof same);
    d = accept(s, NULL, NULL);
    n = sizeof a, getsockname(d, SA(a), &n);
    say("any: accepted at %s", shown(SA(a), n, port_of(s)));
    close(s);
    usleep(1000);
    say(" left waiting %ld then %ld\n", R(read(w, b, 9)), R(read(w, b, 9)));
    close(d), close(v), close(w);

    for (int i = 0; i < 4; i++) {
        t = socket(AF_INET, SOCK_STREAM, 0), u = socket(AF_INET, SOCK_STREAM, 0);
        set(t, SOL_SOCKET, SO_REUSEADDR, i & 1), set(u, SOL_SOCKET, SO_REUSEADDR, i >> 1);
        bind(t, SA(free), sizeof free);
        same = in4("127.0.0.1", port_of(t));
        long r = R(bind(u, SA(same), sizeof same));
        say("%s%ld", i ? " " : "reuse: ", r);
        if (i == 3) {
            close(u);
            listen(t, 1);
            u = socket(AF_INET, SOCK_STREAM, 0), set(u, SOL_SOCKET, SO_REUSEADDR, 1);
            say(" listening %ld", R(bind(u, SA(same), sizeof same)));
        }
        close(t), close(u);
    }
    t = socket(AF_INET, SOCK_DGRAM, 0), u = socket(AF_INET, SOCK_DGRAM, 0);
    set(t, SOL_SOCKET, SO_REUSEPORT, 1), set(u, SOL_SOCKET, SO_REUSEPORT, 1);
    bind(t, SA(free), sizeof free);
    same = in4("127.0.0.1", port_of(t));
    say(" port %ld", R(bind(u, SA(same), sizeof same)));
    set(u = socket(AF_INET, SOCK_DGRAM, 0), SOL_SOCKET, SO_REUSEPORT, 0);
    say(" one %ld\n", R(bind(u, SA(same), sizeof same)));
    close(t), close(u);

    int six = socket(AF_INET6, SOCK_DGRAM, 0);
    t = socket(AF_INET, SOCK_DGRAM, 0);
    bind(t, SA(free), sizeof free);
    struct sockaddr_in6 mapped = in6("::ffff:127.0.0.1", port_of(t));
    say("mapped: %ld", R(sendto(six, "six", 3, 0, SA(mapped), sizeof mapped)));
    n = sizeof a;
    say(" %ld", R(recvfrom(t, b, 9, 0, SA(a), &n)));
    say(" from %s", shown(SA(a), n, port_of(six)));
    same = in4("127.0.0.1", port_of(six));
    say(" back %ld", R(sendto(t, "four", 4, 0, SA(a), n)));
    n = sizeof a;
    say(" %ld", R(recvfrom(six, b, 9, 0, SA(a), &n)));
    say(" from %s\n", shown(SA(a), n, port_of(t)));
    close(six), close(t);
}

static struct sockaddr_un un(const char* path, socklen_t* n) {
    struct sockaddr_un a = {.sun_family = AF_UNIX};
    size_t len = strlen(path);
    memcpy(a.sun_path, path, len);
    *n = offsetof(struct sockaddr_un, sun_path) + len + (path[0] != '@');
    if (path[0] == '@') a.sun_path[0] = 0;
    return a;
}

static void names(const char* dir) {
    char path[90], b[64];
    socklen_t n, m;
    struct sockaddr_storage from;
    snprintf(path, sizeof path, "%s/net.sock", dir);
    unlink(path);
    static const char* abstract = "@gonidbg.test";
    const char* where[] = {path, abstract};
    for (int i = 0; i < 2; i++) {
        struct sockaddr_un a = un(where[i], &n);
        int s = socket(AF_UNIX, SOCK_STREAM, 0), c = socket(AF_UNIX, SOCK_STREAM, 0), t = socket(AF_UNIX, SOCK_STREAM, 0);
        say("unix: early %ld listen %ld bind %ld", R(connect(c, SA(a), n)), R(listen(s, 1)), R(bind(s, SA(a), n)));
        say(" not yet %ld listen %ld twice %ld connect %ld", R(connect(c, SA(a), n)), R(listen(s, 5)), R(bind(t, SA(a), n)), R(connect(c, SA(a), n)));
        struct stat st = {0};
        say(" file %ld %o\n", i ? 0 : R(stat(path, &st)), st.st_mode & S_IFMT);
        m = sizeof from;
        int d = accept(s, SA(from), &m);
        say("accepted %d name %d", d > 0, (int)m);
        m = sizeof from, getpeername(c, SA(from), &m);
        say(" peer %d", (int)(m - n));
        m = sizeof from, getsockname(d, SA(from), &m);
        say(" local %d", (int)(m - n));
        struct { int pid, uid, gid; } who;
        m = sizeof who;
        say(" who %ld %d", R(getsockopt(c, SOL_SOCKET, SO_PEERCRED, &who, &m)), who.pid == getpid());
        say(" tcp option %d write %ld read %ld", option(c, IPPROTO_TCP, TCP_NODELAY), R(write(c, "hi", 2)), R(read(d, b, 9)));
        close(d);
        say(" gone %x %ld %ld %ld\n", events(c), R(read(c, b, 9)), R(send(c, "x", 1, MSG_NOSIGNAL)), R(connect(t, SA(a), n)));
        close(s);
        say("closed: %ld file %ld", R(connect(socket(AF_UNIX, SOCK_STREAM, 0), SA(a), n)), i ? 0 : R(access(path, F_OK)));
        s = socket(AF_UNIX, SOCK_STREAM, 0);
        say(" bind %ld", R(bind(s, SA(a), n)));
        say(" open %ld unlink %ld bind %ld\n", i ? 0 : R(open(path, O_RDWR)), i ? 0 : R(unlink(path)), i ? 0 : R(bind(s, SA(a), n)));
        unlink(path);
        close(s), close(c), close(t);
    }
    struct sockaddr_un q = un(path, &n);
    int s = socket(AF_UNIX, SOCK_STREAM, 0), c = socket(AF_UNIX, SOCK_STREAM | SOCK_NONBLOCK, 0), o = socket(AF_UNIX, SOCK_DGRAM, 0), f = socket(AF_UNIX, SOCK_STREAM | SOCK_NONBLOCK, 0);
    bind(s, SA(q), n), listen(s, 0);
    say("queue: %ld %ld type %ld", R(connect(c, SA(q), n)), R(connect(f, SA(q), n)), R(connect(o, SA(q), n)));
    char deep[100];
    socklen_t k;
    snprintf(deep, sizeof deep, "%s/none/x", dir);
    struct sockaddr_un z1 = un(deep, &k);
    say(" no directory %ld", R(bind(o, SA(z1), k)));
    snprintf(deep, sizeof deep, "%s/x", path);
    z1 = un(deep, &k);
    say(" not one %ld\n", R(bind(o, SA(z1), k)));
    unlink(path), close(s), close(c), close(o), close(f);

    struct sockaddr_un a = un("@gonidbg.one", &n), z = un("@gonidbg.two", &m);
    int x = socket(AF_UNIX, SOCK_DGRAM, 0), y = socket(AF_UNIX, SOCK_DGRAM, 0), w = socket(AF_UNIX, SOCK_STREAM, 0);
    say("datagrams: early %ld", R(sendto(y, "x", 1, 0, SA(a), n)));
    bind(x, SA(a), n);
    say(" other type %ld unnamed %ld alone %ld", R(connect(w, SA(a), n)), R(sendto(y, "one", 3, 0, SA(a), n)), R(send(y, "x", 1, 0)));
    bind(y, SA(z), m);
    say(" named %ld", R(sendto(y, "two", 3, 0, SA(a), n)));
    k = sizeof from;
    say(" got %ld", R(recvfrom(x, b, 9, 0, SA(from), &k)));
    say(" from %s", shown(SA(from), k, 0));
    k = sizeof from;
    say(" got %ld", R(recvfrom(x, b, 9, 0, SA(from), &k)));
    say(" from %s", shown(SA(from), k, 0));
    say(" connect %ld send %ld recv %ld\n", R(connect(y, SA(a), n)), R(send(y, "three", 5, 0)), R(recv(x, b, 9, 0)));
    close(x), close(y), close(w);
}

static void* serve(void* p) {  // echoes, in capitals, until the end of each connection
    int s = *(int*)p;
    for (int i = 0; i < 2; i++) {
        int c = accept(s, NULL, NULL);
        char b[1000];
        for (ssize_t n; (n = read(c, b, sizeof b)) > 0;) {
            for (ssize_t j = 0; j < n; j++) b[j] ^= 0x20;
            for (ssize_t done = 0, w; done < n && (w = write(c, b + done, n - done)) > 0;) done += w;
        }
        close(c);
    }
    return "served";
}
static void* late(void* p) {
    usleep(20000);
    write(*(int*)p, "abcdef", 6);
    usleep(20000);
    write(*(int*)p, "ghi", 3);
    return NULL;
}
static void threads(void) {
    int port, s = server(&port);
    pthread_t t;
    pthread_create(&t, NULL, serve, &s);
    for (int i = 0; i < 2; i++) {
        int c = socket(AF_INET, SOCK_STREAM, 0);
        struct sockaddr_in to = in4("127.0.0.1", port);
        connect(c, SA(to), sizeof to);
        static char big[50000], back[50000];
        memset(big, 'a' + i, sizeof big);
        long sent = R(send(c, big, sizeof big, 0));
        say("echo: sent %ld got %ld", sent, R(recv(c, back, sizeof back, MSG_WAITALL)));
        say(" %c%c", back[0], back[49999]);
        shutdown(c, SHUT_WR);
        say(" end %ld\n", R(recv(c, back, 9, 0)));
        close(c);
    }
    void* r;
    pthread_join(t, &r);
    say("%s\n", (char*)r);
    close(s);

    int a, b;
    char x[16] = "";
    two(&a, &b);
    pthread_create(&t, NULL, late, &a);
    say("waits: poll %d", poll(&(struct pollfd){b, POLLIN, 0}, 1, 2000));
    long first = R(recv(b, x, 9, MSG_WAITALL));
    say(" all %ld %s\n", first, x);
    pthread_join(t, NULL);
    struct timeval tv = {0, 30000};
    setsockopt(b, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof tv);
    say("times out: %ld %ld", R(recv(b, x, 9, 0)), R(read(b, x, 9)));
    int l = server(&port);
    setsockopt(l, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof tv);
    say(" accept %ld\n", R(accept(l, NULL, NULL)));
    int e = epoll_create1(0);
    struct epoll_event ev = {.events = EPOLLIN | EPOLLOUT | EPOLLET | EPOLLRDHUP, .data.fd = b}, got = {0};
    epoll_ctl(e, EPOLL_CTL_ADD, b, &ev);
    say("epoll %d %x", epoll_wait(e, &got, 1, 0), got.events);
    say(" quiet %d", epoll_wait(e, &got, 1, 0));
    write(a, "x", 1);
    say(" data %d %x", epoll_wait(e, &got, 1, 1000), got.events);
    say(" quiet %d", epoll_wait(e, &got, 1, 0));
    write(a, "y", 1);
    say(" more %d %x", epoll_wait(e, &got, 1, 1000), got.events);
    shutdown(a, SHUT_WR);
    say(" half %d %x", epoll_wait(e, &got, 1, 1000), got.events);
    close(a);
    shutdown(b, SHUT_WR);
    say(" end %d %x\n", epoll_wait(e, &got, 1, 1000), got.events);
    close(b), close(e), close(l);
}

static void copies(void) {
    int a, b;
    char x[9];
    two(&a, &b);
    int c = dup(a);
    close(a);
    say("dup: %ld %ld", R(write(c, "x", 1)), R(read(b, x, 9)));
    close(c);
    say(" end %ld\n", R(read(b, x, 9)));
    close(b);
}

static void numbers(void) {
    struct addrinfo h = {.ai_flags = AI_NUMERICHOST, .ai_socktype = SOCK_STREAM}, *r = NULL;
    int e = getaddrinfo("127.0.0.1", "443", &h, &r);
    say("numeric %d", e);
    if (!e) say(" %s %d %d", shown(r->ai_addr, r->ai_addrlen, 443), r->ai_socktype, r->ai_protocol), freeaddrinfo(r);
    say(" name %d\n", getaddrinfo("example.com", NULL, &h, &r) != 0);
}

const char* network(const char* dir) {
    at = 0;
    opening();
    options();
    addresses();
    connections();
    datagrams();
    six();
    corners();
    names(dir);
    threads();
    copies();
    numbers();
    return text;
}

// ---- with what is outside, for the test in Go ------------------------------

// Asks for a page as a program does, and returns what comes.
const char* fetch(const char* host, const char* port, int nonblocking) {
    at = 0;
    struct addrinfo h = {.ai_socktype = SOCK_STREAM}, *r = NULL;
    int e = getaddrinfo(host, port, &h, &r);
    if (e) {
        say("name: %d", e);
        return text;
    }
    int c = socket(r->ai_family, r->ai_socktype | (nonblocking ? SOCK_NONBLOCK : 0), r->ai_protocol);
    long x = R(connect(c, r->ai_addr, r->ai_addrlen));
    freeaddrinfo(r);
    if (nonblocking && x == -EINPROGRESS) {
        struct pollfd p = {c, POLLOUT, 0};
        x = poll(&p, 1, 5000) == 1 ? -option(c, SOL_SOCKET, SO_ERROR) : -ETIMEDOUT;
        blocking(c, 1);
    }
    if (x) {
        say("connect: %ld", x);
        close(c);
        return text;
    }
    dprintf(c, "GET /page HTTP/1.0\r\nHost: %s\r\n\r\n", host);
    for (ssize_t n; (n = read(c, text + at, sizeof text - at - 1)) > 0;) at += n;
    text[at] = 0;
    close(c);
    return text;
}

// One question and its answer in a datagram.
const char* ask(const char* ip, int port, const char* question, int ms) {
    at = 0;
    int s = socket(AF_INET, SOCK_DGRAM, 0);
    struct sockaddr_in to = in4(ip, port), from;
    socklen_t n = sizeof from;
    struct timeval tv = {ms / 1000, ms % 1000 * 1000};
    char b[2000];
    setsockopt(s, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof tv);
    say("sent %ld", R(sendto(s, question, strlen(question), 0, SA(to), sizeof to)));
    ssize_t got = R(recvfrom(s, b, sizeof b, 0, SA(from), &n));
    say(" got %zd", got);
    if (got >= 0) say(" %.*s from %s", (int)got, b, shown(SA(from), n, port));
    close(s);
    return text;
}

const char* look_up(const char* host) {
    at = 0;
    struct addrinfo h = {.ai_flags = AI_CANONNAME}, *r = NULL;
    int e = getaddrinfo(host, "https", &h, &r);
    say("%d", e);
    if (!e) {
        for (struct addrinfo* i = r; i; i = i->ai_next) say(" %s %d %d %s;", shown(i->ai_addr, i->ai_addrlen, 443), i->ai_socktype, i->ai_protocol, i->ai_canonname ? i->ai_canonname : "-");
        freeaddrinfo(r);
    }
    struct hostent* p = gethostbyname(host);
    if (p) {
        say(" %s %d %d", p->h_name, p->h_addrtype, p->h_length);
        for (int i = 0; p->h_addr_list[i]; i++) say(" %s", inet_ntoa(*(struct in_addr*)p->h_addr_list[i]));
    }
    return text;
}

static int kept = -1;
int keep(const char* ip, int port) {  // connects and stays so
    struct sockaddr_in to = in4(ip, port);
    kept = socket(AF_INET, SOCK_STREAM, 0);
    return R(connect(kept, SA(to), sizeof to));
}
int talk(int c) {
    char b = c;
    if (R(send(kept, &b, 1, MSG_NOSIGNAL)) != 1) return -errno;
    long r = R(recv(kept, &b, 1, 0));
    return r == 1 ? b : r;
}
int upload(int size) {  // more than fits, then how many arrived, which the server tells
    static char chunk[1 << 16];
    for (int done = 0; done < size;) {
        long n = R(write(kept, chunk, size - done < (int)sizeof chunk ? size - done : (int)sizeof chunk));
        if (n <= 0) return n;
        done += n;
    }
    shutdown(kept, SHUT_WR);
    int got = 0;
    return recv(kept, &got, 4, MSG_WAITALL) == 4 ? got : -errno;
}
int drop(void) { return close(kept); }
int keep_within(const char* ip, int port, int ms) {
    struct sockaddr_in to = in4(ip, port);
    struct timeval tv = {ms / 1000, ms % 1000 * 1000};
    kept = socket(AF_INET, SOCK_STREAM, 0);
    setsockopt(kept, SOL_SOCKET, SO_SNDTIMEO, &tv, sizeof tv);
    return R(connect(kept, SA(to), sizeof to));
}
int rest(int ms) { return usleep(ms * 1000); }
int timer(int ms) {
    int f = timerfd_create(CLOCK_MONOTONIC, 0);
    struct itimerspec t = {.it_value = {ms / 1000, ms % 1000 * 1000000}};
    uint64_t n = 0;
    timerfd_settime(f, 0, &t, NULL);
    read(f, &n, 8);
    close(f);
    return n;
}
int timer_and_rest(int ms) {  // half of the time goes by before anybody waits for it
    int f = timerfd_create(CLOCK_MONOTONIC, 0);
    struct itimerspec t = {.it_value = {ms / 1000, ms % 1000 * 1000000}};
    uint64_t n = 0;
    timerfd_settime(f, 0, &t, NULL);
    usleep(ms * 500);
    read(f, &n, 8);
    close(f);
    return n;
}
int edges(void) {  // what epoll says of the connection for each thing that comes
    int e = epoll_create1(0), n = 0;
    struct epoll_event ev = {.events = EPOLLIN | EPOLLET}, got;
    epoll_ctl(e, EPOLL_CTL_ADD, kept, &ev);
    for (int i = 0; i < 3; i++) {
        write(kept, "x", 1);
        n = n * 10 + epoll_wait(e, &got, 1, 2000);
        n = n * 10 + epoll_wait(e, &got, 1, 0);
    }
    close(e);
    return n;
}
const char* interfaces(void) {
    at = 0;
    struct ifaddrs* all = NULL;
    if (getifaddrs(&all)) say("%d", errno);
    for (struct ifaddrs* i = all; i; i = i->ifa_next)
        if (i->ifa_addr && i->ifa_addr->sa_family == AF_INET) {
            say("%s %s", i->ifa_name, inet_ntoa(((struct sockaddr_in*)i->ifa_addr)->sin_addr));
            say(" %s;", inet_ntoa(((struct sockaddr_in*)i->ifa_netmask)->sin_addr));
        }
    freeifaddrs(all);
    return text;
}
const char* by_ioctl(void) {
    at = 0;
    int s = socket(AF_INET, SOCK_DGRAM, 0);
    struct ifreq r[4], q;
    struct ifconf all = {sizeof r, {(char*)r}}, count = {0, {NULL}};
    say("%ld %ld", R(ioctl(s, SIOCGIFCONF, &count)), R(ioctl(s, SIOCGIFCONF, &all)));
    say(" %d", count.ifc_len == all.ifc_len);
    for (unsigned i = 0; i < all.ifc_len / sizeof *r; i++) {
        say("; %s %s", r[i].ifr_name, inet_ntoa(((struct sockaddr_in*)&r[i].ifr_addr)->sin_addr));
        q = r[i];
        say(" %ld", R(ioctl(s, SIOCGIFNETMASK, &q)));
        say(" %s", inet_ntoa(((struct sockaddr_in*)&q.ifr_addr)->sin_addr));
        say(" %ld", R(ioctl(s, SIOCGIFMTU, &q)));
        say(" %d", q.ifr_mtu);
        say(" index %d", if_nametoindex(q.ifr_name));
        char name[IFNAMSIZ] = "";
        say(" %s", if_indextoname(if_nametoindex(q.ifr_name), name) ?: "none");
        say(" mac %ld", R(ioctl(s, SIOCGIFHWADDR, &q)));
        say(" set %ld", R(ioctl(s, SIOCSIFMTU, &q)));
    }
    strcpy(q.ifr_name, "eth9");
    say("; %ld", R(ioctl(s, SIOCGIFADDR, &q)));
    close(s);
    return text;
}
static int here_server, here_client;
int local(int step) {
    socklen_t n;
    struct sockaddr_un a = un("@gonidbg.local", &n);
    switch (step) {
    case 0:
        here_server = socket(AF_UNIX, SOCK_STREAM | SOCK_NONBLOCK, 0);
        bind(here_server, SA(a), n);
        return R(listen(here_server, 4));
    case 1:
        here_client = socket(AF_UNIX, SOCK_STREAM, 0);
        return R(connect(here_client, SA(a), n));
    }
    return R(accept(here_server, NULL, NULL)) > 0 ? 1 : -errno;
}
int unix_at(const char* path, int binds) {
    socklen_t n;
    struct sockaddr_un a = un(path, &n);
    int s = socket(AF_UNIX, SOCK_STREAM, 0), r = binds ? R(bind(s, SA(a), n)) : R(connect(s, SA(a), n));
    close(s);
    return r;
}
const char* look_up_as(const char* host, const char* service, int family) {
    at = 0;
    struct addrinfo h = {.ai_family = family}, *r = NULL;
    int e = getaddrinfo(host, service, family ? &h : NULL, &r);
    say("%d", e);
    if (!e)
        for (struct addrinfo* i = r; i; i = i->ai_next) say(" %s %d %d;", shown(i->ai_addr, i->ai_addrlen, 0), i->ai_socktype, i->ai_protocol);
    return text;
}

#ifdef MAIN
int main(void) { return fputs(network("/tmp"), stdout) < 0; }
#endif
