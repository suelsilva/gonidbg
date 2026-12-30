// The looper, the sensors and the configuration of the NDK: what can be compared with a
// real Android. As a program it prints the same lines there. Compiled with
//
//	aarch64-linux-android33-clang -shared -fPIC -O2 -landroid -o ndk.so ndk.c
//	armv7a-linux-androideabi33-clang with the same options and -o ndk-arm32.so
//
// and, for the reference (ndk.txt: Android 16, x86_64), x86_64-linux-android33-clang -DMAIN -landroid.
#include <android/configuration.h>
#include <android/looper.h>
#include <android/sensor.h>
#include <android/sharedmem.h>
#include <errno.h>
#include <fcntl.h>
#include <linux/ashmem.h>
#include <pthread.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <sys/socket.h>
#include <time.h>
#include <unistd.h>

int poll_all(int timeout, int* fd, int* events, void** data) __asm__("ALooper_pollAll");  // the headers refuse it

static char text[1 << 16];
static int at;
__attribute__((format(printf, 1, 2))) static void say(const char* f, ...) {
    va_list a;
    va_start(a, f);
    at += vsnprintf(text + at, sizeof text - at, f, a);
    va_end(a);
}

static ALooper* L;
static int calls, keep = 1, other[2];
static int on_event(int fd, int events, void* data) {
    char c;
    int n = read(fd, &c, 1);
    say("  callback events %d data %ld read %d\n", events, (long)data, n);
    calls++;
    return keep;
}
static int closes(int fd, int events, void* data) {
    say("  closes events %d %d\n", events, data == NULL);
    close(fd);
    return 0;
}
static int removes(int fd, int events, void* data) {
    say("  removes %d: %d\n", events, ALooper_removeFd(L, fd));
    (void)data;
    return 1;
}
static int poll_say(const char* what, int timeout) {
    int fd = 9, ev = 9;
    void* d = &fd;
    int r = ALooper_pollOnce(timeout, &fd, &ev, &d);
    say("%s: %d %s %d %ld\n", what, r, fd == 0 ? "no fd" : "fd", ev, d == &fd ? -1l : (long)d);
    return r;
}

static void* wakes(void* l) {
    usleep(20000);
    ALooper_wake(l);
    return NULL;
}
static void* thread(void* unused) {
    (void)unused;
    say("a thread: looper %d, poll %d, all %d\n", ALooper_forThread() != NULL, ALooper_pollOnce(0, 0, 0, 0), poll_all(0, 0, 0, 0));
    ALooper* l = ALooper_prepare(0);
    say("made: %d, again the same %d %d\n", l != NULL, ALooper_prepare(1) == l, ALooper_forThread() == l);
    say("no callback where none is allowed: %d\n", ALooper_addFd(l, 0, 1, 1, NULL, NULL));
    return NULL;
}

static void loopers(void) {
    pthread_t t;
    pthread_create(&t, NULL, thread, NULL);
    pthread_join(t, NULL);
    L = ALooper_prepare(ALOOPER_PREPARE_ALLOW_NON_CALLBACKS);
    poll_say("nothing", 0);
    poll_say("nothing for 5 ms", 5);
    ALooper_wake(L), ALooper_wake(L);
    poll_say("woken twice", -1);
    poll_say("once", 0);
    pthread_create(&t, NULL, wakes, L);
    poll_say("woken by another", -1);
    pthread_join(t, NULL);

    int p[2];
    pipe(p), pipe(other);
    say("add: %d, negative ident %d, bad fd %d\n", ALooper_addFd(L, p[0], 5, ALOOPER_EVENT_INPUT, NULL, (void*)55), ALooper_addFd(L, p[0], -7, 1, NULL, NULL), ALooper_addFd(L, 999, 1, 1, NULL, NULL));
    poll_say("quiet pipe", 0);
    write(p[1], "abc", 3);
    poll_say("with something", 0);
    poll_say("still", 0);
    say("callback in its place: %d\n", ALooper_addFd(L, p[0], 77, ALOOPER_EVENT_INPUT, on_event, (void*)66));
    poll_say("called", 0);
    keep = 0;
    poll_say("called to go", 0);
    poll_say("gone", 0);
    say("remove what is not there: %d %d\n", ALooper_removeFd(L, p[0]), ALooper_removeFd(L, 998));
    keep = 1;

    ALooper_addFd(L, p[0], 3, ALOOPER_EVENT_INPUT, NULL, NULL);
    ALooper_addFd(L, other[0], 4, ALOOPER_EVENT_INPUT, on_event, (void*)4);
    write(other[1], "z", 1);
    poll_say("one of each", 0);
    say("so far %d calls\n", calls);
    poll_say("the other", 0);
    write(other[1], "zz", 2);
    int r = poll_all(0, 0, 0, 0);
    say("all: %d after %d calls\n", r, calls);
    ALooper_removeFd(L, p[0]), ALooper_removeFd(L, other[0]);

    ALooper_addFd(L, p[1], 8, ALOOPER_EVENT_OUTPUT, NULL, (void*)8);
    poll_say("room to write", 0);
    ALooper_addFd(L, p[1], 8, ALOOPER_EVENT_INPUT | ALOOPER_EVENT_OUTPUT, NULL, (void*)9);
    poll_say("changed", 0);
    close(p[0]);
    poll_say("no reader", 0);
    say("%d\n", ALooper_removeFd(L, p[1]));
    close(p[1]);

    pipe(p);
    close(p[1]);
    ALooper_addFd(L, p[0], 6, 0, NULL, NULL);
    poll_say("nobody writes", 0);
    ALooper_addFd(L, p[0], 6, 1, removes, NULL);
    poll_say("removes itself", 0);
    poll_say("then", 0);
    ALooper_addFd(L, p[0], 6, 1, closes, NULL);
    poll_say("closes itself", 0);
    poll_say("the set is made again", 0);
    poll_say("then", 0);
    pipe(p);
    write(p[1], "q", 1);
    ALooper_addFd(L, p[0], 2, 1, NULL, NULL);
    close(p[0]);
    int again = open("/dev/null", O_RDONLY);
    say("the same number for a file: %d, %d\n", again == p[0], ALooper_addFd(L, again, 2, 1, NULL, NULL));
    say("%d\n", ALooper_removeFd(L, again));
    poll_say("rebuilt", 0);
    close(again), close(p[1]);

    pipe(p);
    write(p[1], "1", 1), write(other[1], "2", 1);
    ALooper_addFd(L, other[0], 21, 1, NULL, (void*)21);
    poll_say("another", 0);
    ALooper_removeFd(L, p[0]), ALooper_removeFd(L, other[0]);
    struct timespec a, b;
    clock_gettime(CLOCK_MONOTONIC, &a);
    r = poll_all(30, 0, 0, 0);
    clock_gettime(CLOCK_MONOTONIC, &b);
    long ms = (b.tv_sec - a.tv_sec) * 1000 + (b.tv_nsec - a.tv_nsec) / 1000000;
    say("all for 30 ms: %d, %d\n", r, ms >= 29 && ms < 200);
    if (getenv("TIMES")) say("%ld ms\n", ms);
}

static void configurations(void) {
    AConfiguration *a = AConfiguration_new(), *b = AConfiguration_new();
    char s[3] = "..";
    AConfiguration_getLanguage(a, s);
    say("new: language %d country %d", s[0], s[1]);
#define EACH(X) X(Mcc) X(Mnc) X(Orientation) X(Touchscreen) X(Density) X(Keyboard) X(Navigation) X(KeysHidden) X(NavHidden) X(SdkVersion) X(ScreenSize) X(ScreenLong) X(ScreenRound) \
    X(UiModeType) X(UiModeNight) X(ScreenWidthDp) X(ScreenHeightDp) X(SmallestScreenWidthDp) X(LayoutDirection)
#define ZERO(n) say(" %d", AConfiguration_get##n(a));
    EACH(ZERO)
    say("\n");
    // Each field cut to its size, and the bit that tells it is different.
#define SETS(n) X##n
#define ROUND(n)
#define TRY(n, v) AConfiguration_set##n(a, v), say(#n " %d diff %#x\n", AConfiguration_get##n(a), AConfiguration_diff(a, b)), AConfiguration_copy(a, b);
#define BOTH(n) TRY(n, 0x12345) TRY(n, 2)
    BOTH(Mcc) BOTH(Mnc) BOTH(Orientation) BOTH(Touchscreen) BOTH(Density) BOTH(Keyboard) BOTH(Navigation) BOTH(KeysHidden) BOTH(NavHidden) BOTH(SdkVersion) BOTH(ScreenSize) BOTH(ScreenLong)
    BOTH(UiModeType) BOTH(UiModeNight) BOTH(ScreenWidthDp) BOTH(ScreenHeightDp) BOTH(SmallestScreenWidthDp) BOTH(LayoutDirection)
    AConfiguration_setLanguage(a, "pt"), AConfiguration_setCountry(a, "BR");
    AConfiguration_getLanguage(a, s), say("%s", s), AConfiguration_getCountry(a, s), say("%s diff %#x\n", s, AConfiguration_diff(a, b));
    AConfiguration_delete(a), AConfiguration_delete(b);
}

static int64_t boot_time(void) {
    struct timespec t;
    clock_gettime(CLOCK_BOOTTIME, &t);
    return t.tv_sec * 1000000000ll + t.tv_nsec;
}
static int queue_calls;
static int on_sensor(int fd, int events, void* data) {
    ASensorEvent e[8];
    ASensorEventQueue* q = *(ASensorEventQueue**)data;
    (void)fd, (void)events;
    if (ASensorEventQueue_getEvents(q, e, 8) > 0) queue_calls++;
    return 1;
}

static void sensors(void) {
    ASensorManager* m = ASensorManager_getInstanceForPackage("com.example");
    ASensorList list = NULL;
    int n = ASensorManager_getSensorList(m, &list);
    say("sensors %d, the same count without a list %d, no manager %d %d\n", n > 0 && list != NULL, ASensorManager_getSensorList(m, NULL) == n, ASensorManager_getSensorList(NULL, &list), ASensorManager_getDefaultSensor(NULL, 1) != NULL);
    say("none of a type there is not: %d\n", ASensorManager_getDefaultSensor(m, 12345) == NULL);
    say("NULL sensor: %d %d %d %d %d %d %d %d %d %d %d\n", ASensor_getName(NULL) == NULL, ASensor_getVendor(NULL) == NULL, ASensor_getStringType(NULL) == NULL, ASensor_getType(NULL), ASensor_getMinDelay(NULL), ASensor_getFifoMaxEventCount(NULL),
        ASensor_getFifoReservedEventCount(NULL), ASensor_getReportingMode(NULL), ASensor_isWakeUpSensor(NULL), ASensor_getHandle(NULL), ASensor_getHighestDirectReportRateLevel(NULL));
    say("its resolution is a number: %d\n", ASensor_getResolution(NULL) == ASensor_getResolution(NULL));
    ALooper* l = ALooper_prepare(1);
    say("queues: %d %d\n", ASensorManager_createEventQueue(m, NULL, 1, NULL, NULL) != NULL, ASensorManager_createEventQueue(NULL, l, 1, NULL, NULL) != NULL);
    ASensorEventQueue* q = ASensorManager_createEventQueue(m, l, 11, NULL, (void*)11);
    ASensorEvent e[64];
    const ASensor* s = ASensorManager_getDefaultSensor(m, ASENSOR_TYPE_ACCELEROMETER);
    say("empty: %d %zd %zd %d\n", ASensorEventQueue_hasEvents(q), ASensorEventQueue_getEvents(q, e, 64), ASensorEventQueue_getEvents(q, NULL, 1), ASensorEventQueue_hasEvents(NULL));
    say("wrong: %d %d %d %d %d\n", ASensorEventQueue_enableSensor(NULL, s), ASensorEventQueue_enableSensor(q, NULL), ASensorEventQueue_disableSensor(q, NULL), ASensorEventQueue_registerSensor(q, s, -1, 0), ASensorEventQueue_registerSensor(q, s, 1, -1));
    say("not enabled: %d; rate %d %d\n", ASensorEventQueue_disableSensor(q, s), ASensorEventQueue_setEventRate(q, s, 20000), ASensorEventQueue_setEventRate(q, s, -5));
    say("enable: %d, twice %d\n", ASensorEventQueue_enableSensor(q, s), ASensorEventQueue_enableSensor(q, s));
    say("rate: %d\n", ASensorEventQueue_setEventRate(q, s, 20000));
    int64_t start = boot_time(), last = 0;
    int got = 0, polls = 0, wrong = 0, ident = 0;
    float g = 0;
    while (got < 12 && polls++ < 200) {
        ident = ALooper_pollOnce(1000, NULL, NULL, NULL);
        if (ident != 11) break;
        ssize_t k = ASensorEventQueue_getEvents(q, e, 64);
        for (int i = 0; i < k; i++) {
            wrong += e[i].version != sizeof *e || e[i].sensor != ASensor_getHandle(s) || e[i].type != 1 || e[i].timestamp <= last || e[i].flags != 0;
            last = e[i].timestamp;
            g = e[i].acceleration.x * e[i].acceleration.x + e[i].acceleration.y * e[i].acceleration.y + e[i].acceleration.z * e[i].acceleration.z;
            got++;
        }
    }
    int64_t took = (boot_time() - start) / 1000000;
    say("events: %d from %d, wrong %d, on time %d, gravity %d\n", got >= 12, ident, wrong, took > 120 && took < 2500 && last <= boot_time(), g > 81 && g < 110);
    say("disable: %d, again %d\n", ASensorEventQueue_disableSensor(q, s), ASensorEventQueue_disableSensor(q, s));
    while (ASensorEventQueue_getEvents(q, e, 64) > 0) {}
    say("quiet: %d\n", ALooper_pollOnce(60, NULL, NULL, NULL));
    say("destroy: %d %d %d\n", ASensorManager_destroyEventQueue(m, NULL), ASensorManager_destroyEventQueue(NULL, q), ASensorManager_destroyEventQueue(m, q));

    q = ASensorManager_createEventQueue(m, l, 0, on_sensor, &q);
    ASensorEventQueue_registerSensor(q, s, 10000, 0);
    int r = 0;
    for (int i = 0; i < 300 && queue_calls < 5; i++) r = ALooper_pollOnce(500, NULL, NULL, NULL);
    say("by callback: %d %d\n", r, queue_calls);
    ASensorManager_destroyEventQueue(m, q);
}

static void memory(void) {
    int fd = ASharedMemory_create("mine", 5000);
    say("shared: %d, %zu bytes, none for 0: %d\n", fd >= 0, ASharedMemory_getSize(fd), ASharedMemory_create("x", 0));
    char *p = mmap(0, 5000, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0), *w = mmap(0, 5000, PROT_READ, MAP_SHARED, fd, 0);
    p[4096] = 9;
    say("two views: %d; only to read: %d", w[4096], ASharedMemory_setProt(fd, PROT_READ));
    say(", then %d; more than there was: %d\n", mmap(0, 5000, PROT_WRITE, MAP_SHARED, fd, 0) == MAP_FAILED, ASharedMemory_setProt(fd, PROT_READ | PROT_WRITE));
    munmap(p, 5000), munmap(w, 5000), close(fd);
    say("not one: %zu %d\n", ASharedMemory_getSize(0), ASharedMemory_getSize(-1) != 0);
}

// On a thread of its own, since an application's first one has a looper, of Java's, that
// takes no descriptor without a callback.
static void* everything(void* unused) {
    loopers(), configurations(), sensors(), memory();
    return unused;
}
const char* ndk(void) {
    pthread_t t;
    at = calls = queue_calls = 0;
    pthread_create(&t, NULL, everything, NULL);
    pthread_join(t, NULL);
    return text;
}
int first_thread(void) { return ALooper_forThread() ? ALooper_addFd(ALooper_forThread(), 0, 1, 1, NULL, NULL) : 0; }

// The device's sensors, one in a line, and what each says first within 300 ms.
static void* each_sensor(void* unused) {
    ASensorManager* m = ASensorManager_getInstance();
    ASensorList list;
    int n = ASensorManager_getSensorList(m, &list);
    for (int i = 0; i < n; i++) {
        const ASensor* s = list[i];
        say("%s|%s|%d|%s|%d|%g|%d|%d|%d|%d|%d|", ASensor_getName(s), ASensor_getVendor(s), ASensor_getType(s), ASensor_getStringType(s), ASensor_getHandle(s), ASensor_getResolution(s), ASensor_getMinDelay(s), ASensor_getFifoReservedEventCount(s),
            ASensor_getFifoMaxEventCount(s), ASensor_getReportingMode(s), ASensor_isWakeUpSensor(s));
        ASensorEventQueue* q = ASensorManager_createEventQueue(m, ALooper_prepare(1), 3, NULL, NULL);
        ASensorEventQueue_registerSensor(q, s, 0, 0);
        ASensorEvent e;
        if (ALooper_pollOnce(300, 0, 0, 0) == 3 && ASensorEventQueue_getEvents(q, &e, 1) == 1) {
            if (e.type == ASENSOR_TYPE_STEP_COUNTER)
                say("%llu", (unsigned long long)e.u64.step_counter);
            else
                for (int k = 0; k < 6; k++) say("%.4f ", e.data[k]);
        }
        say("\n");
        ASensorManager_destroyEventQueue(m, q);
    }
    return unused;
}
const char* device_sensors(void) {
    pthread_t t;
    at = 0;
    pthread_create(&t, NULL, each_sensor, NULL);
    pthread_join(t, NULL);
    return text;
}

static int spins(int fd, int events, void* data) {
    (void)fd, (void)events, (void)data;
    return 1;
}
// Polls for 20 ms with callbacks all the time. A clock that stands still would keep it here.
int busy(void) {
    int p[2];
    pipe(p);
    write(p[1], "x", 1);
    ALooper_addFd(ALooper_forThread(), p[0], 0, 1, spins, NULL);
    return poll_all(20, 0, 0, 0);
}

// How often the events come: this depends on the device, and is only for the emulator.
static void* rates(void* unused) {
    ASensorManager* m = ASensorManager_getInstance();
    ALooper* l = ALooper_prepare(1);
    const ASensor *a = ASensorManager_getDefaultSensor(m, ASENSOR_TYPE_ACCELEROMETER), *b = ASensorManager_getDefaultSensor(m, ASENSOR_TYPE_MAGNETIC_FIELD), *light = ASensorManager_getDefaultSensor(m, ASENSOR_TYPE_LIGHT);
    ASensorEventQueue* q = ASensorManager_createEventQueue(m, l, 1, NULL, NULL);
    static ASensorEvent e[400];
    ASensorEventQueue_registerSensor(q, a, 0, 0), ASensorEventQueue_registerSensor(q, b, 2000000000, 0), ASensorEventQueue_registerSensor(q, light, 0, 0);
    for (int round = 0; round < 3; round++) {
        int64_t last[3] = {0}, gap[3] = {0};
        int count[3] = {0}, uneven = 0, backwards = 0, fd = -1;
        for (int64_t start = boot_time(), before = 0; boot_time() - start < 3000000000ll;) {
            ALooper_pollOnce(-1, &fd, NULL, NULL);
            ssize_t n = ASensorEventQueue_getEvents(q, e, 400);
            for (int i = 0; i < n; i++) {
                int w = e[i].type == ASENSOR_TYPE_ACCELEROMETER ? 0 : e[i].type == ASENSOR_TYPE_LIGHT ? 2 : 1;
                int64_t g = e[i].timestamp - last[w];
                if (last[w] && gap[w] && g != gap[w]) uneven++;
                if (last[w]) gap[w] = g;
                last[w] = e[i].timestamp, count[w]++;
                backwards += e[i].timestamp < before, before = e[i].timestamp;
            }
        }
        say("every %lld and %lld us, uneven %d, backwards %d, light %d, more than %d\n", (long long)gap[0] / 1000, (long long)gap[1] / 1000, uneven, backwards, count[2], count[0] / 100 * 100);
        if (round == 0) ASensorEventQueue_setEventRate(q, a, 50000), ASensorEventQueue_disableSensor(q, b);
        if (round == 1) ASensorEventQueue_setEventRate(q, a, 1);
        if (round == 2) {
            sleep(10);
            ssize_t n = ASensorEventQueue_getEvents(q, e, 400);
            say("after 10 s: %zd, up to %lld ms ago, then %zd\n", n, (long long)(boot_time() - e[n - 1].timestamp) / 1000000, ASensorEventQueue_getEvents(q, e, 400));
            ASensorManager_destroyEventQueue(m, q);
            say("it is out of the looper: %d\n", ALooper_removeFd(l, fd));
        }
    }
    int fd = ASharedMemory_create("mine", 100);
    char name[256] = "";
    ioctl(fd, ASHMEM_GET_NAME, name);
    say("name: %s\n", name);
    return unused;
}
const char* sensor_rates(void) {
    pthread_t t;
    at = 0;
    pthread_create(&t, NULL, rates, NULL);
    pthread_join(t, NULL);
    return text;
}

#ifdef MAIN
int main(int n, char** a) {
    (void)a;
    fputs(n > 1 ? device_sensors() : ndk(), stdout);
}
#endif
