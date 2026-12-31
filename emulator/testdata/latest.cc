// What Android 15 and 16 added to libc, in the form of newer.cc. latest.txt is what
// Android 16's emulator image prints. The functions are looked for, so that one library
// asks every version: a line says which there are.
//
//   aarch64-linux-android23-clang++ -std=c++20 -Os -w -static-libstdc++ -s -shared -fPIC -o latest.so latest.cc
//   armv7a-linux-androideabi23-clang++ with the same options and -o latest-arm32.so
#define _GNU_SOURCE
#include <initializer_list>
#include <dlfcn.h>
#include <errno.h>
#include <fcntl.h>
#include <pthread.h>
#include <sched.h>
#include <signal.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/epoll.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <time.h>
#include <unistd.h>
static char text[1 << 16];
static size_t at;
static void out(const char* f, ...) {
    va_list a;
    va_start(a, f);
    at += vsnprintf(text + at, sizeof text - at, f, a);
    va_end(a);
}
template <class F> static F get(const char* name) { return (F)dlsym(RTLD_DEFAULT, name); }
static int by(const void* a, const void* b, void* with) {
    int m = *(int*)with, x = *(int*)a % m, y = *(int*)b % m;
    return x < y ? -1 : x > y;
}
static int nested(const void* a, const void* b, void* with) {
    int v[] = {3, 1, 2}, m = 10;
    ((void (*)(void*, size_t, size_t, int (*)(const void*, const void*, void*), void*))with)(v, 3, sizeof *v, by, &m);
    return v[0] == 1 && v[2] == 3 ? *(int*)b - *(int*)a : 0;
}
extern "C" __attribute__((visibility("default"))) const char* probe(const char* dir) {
    at = 0;
    for (const char* n : {"android_crash_detail_register", "epoll_pwait2", "epoll_pwait2_64", "_Fork", "localtime_rz", "mktime_z", "strerrorname_np", "tcgetwinsize", "timespec_getres",
                          "tzalloc", "tzfree", "wcsrtombs_l", "mbsrtowcs_l", "close_range", "memset_explicit", "lchmod", "mseal", "pthread_getaffinity_np", "pthread_setaffinity_np", "qsort_r", "sig2str", "str2sig", "sched_getattr"})
        out("there %s %d\n", n, dlsym(RTLD_DEFAULT, n) != 0);
    void* libc = dlopen("libc.so", RTLD_NOW);
    out("libc %d %d\n", dlsym(libc, "tzalloc") != 0, dlsym(libc, "qsort_r") != 0);
    time_t when = 1700000000;
    char zone[16];
    strftime(zone, sizeof zone, "%Z", gmtime(&when));
    out("gmtime %s\n", zone);
    for (const char* z : {"", "Nope/Nope", "GMT", "UTC", "Africa/Abidjan"}) {
        setenv("TZ", z, 1), tzset();
        strftime(zone, sizeof zone, "%Z", localtime(&when));
        out("TZ '%s' %s %s\n", z, zone, tzname[0]);
    }
    unsetenv("TZ"), tzset();
    out("SIGRTMIN %d\n", SIGRTMIN);
    if (auto alloc = get<void* (*)(const char*)>("tzalloc")) {
        auto rz = get<struct tm* (*)(void*, const time_t*, struct tm*)>("localtime_rz");
        auto mk = get<time_t (*)(void*, struct tm*)>("mktime_z");
        auto release = get<void (*)(void*)>("tzfree");
        setenv("TZ", "Asia/Tokyo", 1);
        tzset();
        for (const char* z : {"America/Sao_Paulo", "UTC", "GMT", "", "Etc/UTC", "Europe/Lisbon", "EST5EDT", "XYZ3", "<-03>3", "Nope/Nope", "nope", "Asia/Kolkata", "UTC0", "Africa/Abidjan", "Atlantic/Reykjavik", "Etc/GMT", "GMT0", "Etc/Nope", "Europe/London"}) {
            errno = 0;
            void* t = alloc(z);
            out("zone '%s' %d", z, t != 0);
            if (!t) {
                out(" %d\n", errno);
                continue;
            }
            for (time_t s : {(time_t)0, (time_t)1700000000, (time_t)1530000000, (time_t)-100000000}) {
                struct tm m = {};
                rz(t, &s, &m);
                char b[80];
                strftime(b, sizeof b, "%F %T %z %Z", &m);
                struct tm back = m;
                time_t r = mk(t, &back);
                out(" | %s %d %d", b, m.tm_isdst, r == s);
            }
            release(t);
            out("\n");
        }
        struct tm odd = {.tm_sec = 90, .tm_min = 70, .tm_hour = 30, .tm_mday = 40, .tm_mon = 14, .tm_year = 117, .tm_isdst = -1};
        void* t = alloc("America/Sao_Paulo");
        out("odd %lld", (long long)mk(t, &odd));
        out(" %d-%d-%d %d:%d:%d %s\n", odd.tm_year, odd.tm_mon, odd.tm_mday, odd.tm_hour, odd.tm_min, odd.tm_sec, odd.tm_zone);
        release(t), release(0);
        time_t s = 0;
        out("others %d %s\n", localtime(&s)->tm_hour, tzname[0]);
        void* none = alloc(0);
        out("none %d\n", none != 0);
        unsetenv("TZ"), tzset();
    }
    if (auto sort = get<void (*)(void*, size_t, size_t, int (*)(const void*, const void*, void*), void*)>("qsort_r")) {
        for (int n : {0, 1, 2, 7, 40}) {
            int v[40], m = 9;
            for (int i = 0; i < n; i++) v[i] = (i * 37 + 11) % 41;
            sort(v, n, sizeof *v, by, &m);
            out("sort");
            for (int i = 0; i < n; i++) out(" %d", v[i] % m);
            out("\n");
        }
        int v[] = {4, 9, 2, 7};
        sort(v, 4, sizeof *v, nested, (void*)sort);
        out("sort in a sort %d %d %d %d\n", v[0], v[1], v[2], v[3]);
    }
    if (auto name = get<int (*)(int, char*)>("sig2str")) {
        auto number = get<int (*)(const char*, int*)>("str2sig");
        for (int i = -1; i < 67; i++) {
            char b[32] = "-";
            int back = -7, r = name(i, b), q = number(b, &back);
            out("signal %d %d %s %d %d\n", i, r, b, q, back);
        }
        for (const char* n : {"SIGHUP", "hup", "", "9", "09", " 9", "31", "32", "33", "64", "65", "666", "0", "-1", "RTMIN+0", "RTMIN+31", "RTMIN+30", "RTMAX-0", "RTMAX-99", "RTMIN-1", "RTMAX+1", "RTMIN+", "9x", "99999999999999999999"}) {
            int v = -7, r = number(n, &v);
            out("name '%s' %d %d\n", n, r, v);
        }
    }
    if (auto read = get<int (*)(pthread_t, size_t, cpu_set_t*)>("pthread_getaffinity_np")) {
        auto write = get<int (*)(pthread_t, size_t, const cpu_set_t*)>("pthread_setaffinity_np");
        cpu_set_t had, one, now;
        errno = 5;
        int r = read(pthread_self(), sizeof had, &had);
        CPU_ZERO(&one);
        CPU_SET(1, &one);
        int w = write(pthread_self(), sizeof one, &one), again = read(pthread_self(), sizeof now, &now);
        out("affinity %d %d %d %d %d\n", r, CPU_COUNT(&had) > 1, w, again, CPU_COUNT(&now) == 1 && CPU_ISSET(1, &now));
        CPU_ZERO(&one);
        out("affinity of none %d, small %d, errno %d\n", write(pthread_self(), sizeof one, &one), read(pthread_self(), 1, &now), errno);
        write(pthread_self(), sizeof had, &had);
    }
    if (auto change = get<int (*)(const char*, mode_t)>("lchmod")) {
        char f[200], l[200];
        snprintf(f, sizeof f, "%s/mode", dir), snprintf(l, sizeof l, "%s/link", dir);
        unlink(f), unlink(l);
        close(open(f, O_CREAT | O_RDWR, 0644));
        symlink(f, l);
        struct stat st;
        errno = 0;
        int r = change(f, 0600);
        stat(f, &st);
        out("lchmod %d %o", r, st.st_mode & 07777);
        r = change(l, 0640);
        out(" link %d %d", r, errno);
        stat(f, &st);
        r = change("/data/local/tmp/none", 0600);
        out(" %o none %d %d\n", st.st_mode & 07777, r, errno);
        unlink(f), unlink(l);
    }
    if (auto wait = get<int (*)(int, struct epoll_event*, int, const struct timespec*, const sigset_t*)>("epoll_pwait2")) {
        int e = epoll_create1(0);
        struct epoll_event ev;
        struct timespec none = {0, 0}, bad = {0, -1};
        out("epoll %d", wait(e, &ev, 1, &none, 0));
        errno = 0;
        int r = wait(e, &ev, 1, &bad, 0);
        out(" %d %d", r, errno);
        r = wait(-1, &ev, 1, &none, 0);
        out(" %d %d\n", r, errno);
        close(e);
    }
    return text;
}
int main(int c, char** v) {
    puts(probe(c > 1 ? v[1] : "/data/local/tmp"));
}
