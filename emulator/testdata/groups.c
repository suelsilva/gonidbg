// Groups of UDP inside one device. As a program it prints the same lines on Linux. Compiled as
// the others: aarch64-linux-android34-clang and armv7a-linux-androideabi34-clang -shared -fPIC
// -O1 -s; and for the reference (groups.txt) clang -DMAIN.
#define _GNU_SOURCE
#include <arpa/inet.h>
#include <errno.h>
#include <netinet/in.h>
#include <poll.h>
#include <stdarg.h>
#include <stdio.h>
#include <string.h>
#include <sys/socket.h>
#include <unistd.h>

static char text[1 << 14];
static int at;
__attribute__((format(printf, 1, 2))) static void say(const char* f, ...) {
    va_list a;
    va_start(a, f);
    at += vsnprintf(text + at, sizeof text - at, f, a);
    va_end(a);
}
#define R(x) ({ errno = 0; long r_ = (x); r_ == -1 ? -(long)errno : r_; })
static struct sockaddr_in to(const char* ip, int port) {
    struct sockaddr_in a = {.sin_family = AF_INET, .sin_port = htons(port)};
    inet_pton(AF_INET, ip, &a.sin_addr);
    return a;
}
static struct ip_mreq group(const char* ip) {
    struct ip_mreq m;
    inet_pton(AF_INET, ip, &m.imr_multiaddr), inet_pton(AF_INET, "127.0.0.1", &m.imr_interface);
    return m;
}
static void hear(const char* who, int s) {
    char b[40];
    struct sockaddr_in f;
    socklen_t n = sizeof f;
    struct pollfd p = {s, POLLIN};
    poll(&p, 1, 20);
    long r = R(recvfrom(s, b, sizeof b, MSG_DONTWAIT, (void*)&f, &n));
    say(" %s:", who);
    if (r < 0) say("%ld", r);
    else say("%.*s from %s", (int)r, b, inet_ntoa(f.sin_addr));
}
const char* groups(int port) {
    at = 0;
    int a = socket(AF_INET, SOCK_DGRAM, 0), b = socket(AF_INET, SOCK_DGRAM, 0), c = socket(AF_INET, SOCK_DGRAM, 0), d = socket(AF_INET, SOCK_DGRAM, 0), one = 1, zero = 0;
    struct sockaddr_in any = to("0.0.0.0", port), g1 = to("239.1.2.3", port), g2 = to("239.1.2.4", port), here = to("127.0.0.1", port);
    struct ip_mreq m1 = group("239.1.2.3"), m2 = group("239.1.2.4"), bad = group("10.0.0.1");
    say("bind %ld", R(bind(a, (void*)&any, sizeof any)));
    say(" twice %ld", R(bind(b, (void*)&any, sizeof any)));
    setsockopt(a, SOL_SOCKET, SO_REUSEADDR, &one, 4), setsockopt(b, SOL_SOCKET, SO_REUSEADDR, &one, 4), setsockopt(c, SOL_SOCKET, SO_REUSEADDR, &one, 4);
    say(" shared %ld", R(bind(b, (void*)&any, sizeof any)));
    say(" to the group %ld\n", R(bind(c, (void*)&g1, sizeof g1)));
    struct in_addr lo = {htonl(INADDR_LOOPBACK)};
    say("interface %ld", R(setsockopt(d, IPPROTO_IP, IP_MULTICAST_IF, &lo, sizeof lo)));
    say(" nobody joined %ld", R(sendto(d, "early", 5, 0, (void*)&g1, sizeof g1)));
    hear("a", a), hear("c", c);
    say("\njoin %ld again %ld another %ld bad %ld short %ld\n", R(setsockopt(a, IPPROTO_IP, IP_ADD_MEMBERSHIP, &m1, sizeof m1)), R(setsockopt(a, IPPROTO_IP, IP_ADD_MEMBERSHIP, &m1, sizeof m1)), R(setsockopt(a, IPPROTO_IP, IP_ADD_MEMBERSHIP, &m2, sizeof m2)),
        R(setsockopt(a, IPPROTO_IP, IP_ADD_MEMBERSHIP, &bad, sizeof bad)), R(setsockopt(a, IPPROTO_IP, IP_ADD_MEMBERSHIP, &m1, 4)));
    say("send %ld", R(sendto(d, "one", 3, 0, (void*)&g1, sizeof g1))), hear("a", a), hear("b", b), hear("c", c);
    say("\nto the other %ld", R(sendto(d, "two", 3, 0, (void*)&g2, sizeof g2))), hear("a", a), hear("b", b), hear("c", c);
    say("\nno loop %ld", R(setsockopt(d, IPPROTO_IP, IP_MULTICAST_LOOP, &zero, 4))), sendto(d, "three", 5, 0, (void*)&g1, sizeof g1), hear("a", a);
    setsockopt(d, IPPROTO_IP, IP_MULTICAST_LOOP, &one, 4);
    say("\nconnected %ld", R(connect(d, (void*)&g1, sizeof g1))), say(" %ld", R(send(d, "four", 4, 0))), hear("a", a), hear("b", b), hear("c", c);
    say("\nleave %ld again %ld bad %ld", R(setsockopt(a, IPPROTO_IP, IP_DROP_MEMBERSHIP, &m1, sizeof m1)), R(setsockopt(a, IPPROTO_IP, IP_DROP_MEMBERSHIP, &m1, sizeof m1)), R(setsockopt(a, IPPROTO_IP, IP_DROP_MEMBERSHIP, &bad, sizeof bad)));
    send(d, "five", 4, 0), hear("a", a), hear("c", c);
    struct group_req q = {0};
    memcpy(&q.gr_group, &g1, sizeof g1);
    q.gr_interface = 1;
    say("\nthe newer way %ld", R(setsockopt(c, IPPROTO_IP, MCAST_JOIN_GROUP, &q, sizeof q))), send(d, "six", 3, 0), hear("a", a), hear("c", c);
    say(" leave %ld\n", R(setsockopt(c, IPPROTO_IP, MCAST_LEAVE_GROUP, &q, sizeof q)));
    say("a plain one"), sendto(b, "seven", 5, 0, (void*)&here, sizeof here), hear("c", c);
    close(a), close(b), close(c), close(d);
    say("\n");
    return text;
}
#ifndef MAIN
#include <ifaddrs.h>
const char* six_addresses(void) {
    at = 0;
    struct ifaddrs* all = NULL;
    char b[60];
    getifaddrs(&all);
    for (struct ifaddrs* i = all; i; i = i->ifa_next)
        if (i->ifa_addr && i->ifa_addr->sa_family == AF_INET6) say("%s %s;", i->ifa_name, inet_ntop(AF_INET6, &((struct sockaddr_in6*)i->ifa_addr)->sin6_addr, b, sizeof b));
    freeifaddrs(all);
    return text;
}
// A question to an IPv6 address, and from where it seems to go.
const char* ask6(const char* ip, int port) {
    at = 0;
    int s = socket(AF_INET6, SOCK_DGRAM, 0);
    struct sockaddr_in6 a = {.sin6_family = AF_INET6, .sin6_port = htons(port)}, me;
    socklen_t n = sizeof me;
    char b[60];
    inet_pton(AF_INET6, ip, &a.sin6_addr);
    long c = R(connect(s, (void*)&a, sizeof a));
    say("%ld", c);
    if (!c) {
        getsockname(s, (void*)&me, &n);
        say(" as %s", inet_ntop(AF_INET6, &me.sin6_addr, b, sizeof b));
        say(" %ld", R(send(s, "hello", 5, 0)));
        long r = R(recv(s, b, sizeof b, 0));
        say(" %.*s", (int)r, b);
    }
    close(s);
    return text;
}
#endif
#ifdef MAIN
int main(void) { return fputs(groups(23456), stdout) < 0; }
#endif
