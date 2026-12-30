// libandroid.so: the looper, the sensors, the configuration and the shared memory of the
// NDK, for libraries that use them without a screen. It does what Android 14's own does
// (frameworks/base/native/android, libutils' Looper), except that there is no sensor
// service at the other end of a queue: the sensors, and what they measure, come from
// emulator/sensors.go. The assets are in Go as well (emulator/ndk.go), which puts itself
// in the place of the functions that are HOSTED here.
//
// What is not here is answered by a stub that says so, as with any other library.
//
// Build:
//   aarch64-linux-android23-clang -shared -fPIC -O2 -mno-outline-atomics -Wl,-soname,libandroid.so -s -o ../android/sdk23/lib64/libandroid.so android.c
//   armv7a-linux-androideabi23-clang with the same options but -mno-outline-atomics, and -o ../android/sdk23/lib/libandroid.so
// Both versions of Android use them.
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <linux/ashmem.h>
#include <poll.h>
#include <pthread.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <sys/epoll.h>
#include <sys/eventfd.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <sys/syscall.h>
#include <sys/timerfd.h>
#include <time.h>
#include <unistd.h>

#define E __attribute__((visibility("default")))
#define HOSTED(name) E long name(void) { __asm__ volatile("nop\nnop"); return 0; }

HOSTED(AAssetManager_fromJava)
HOSTED(AAssetManager_open)
HOSTED(AAssetManager_openDir)
HOSTED(AAssetDir_getNextFileName)
HOSTED(AAssetDir_rewind)
HOSTED(AAssetDir_close)
HOSTED(AAsset_read)
HOSTED(AAsset_seek)
HOSTED(AAsset_seek64)
HOSTED(AAsset_close)
HOSTED(AAsset_getBuffer)
HOSTED(AAsset_getLength)
HOSTED(AAsset_getLength64)
HOSTED(AAsset_getRemainingLength)
HOSTED(AAsset_getRemainingLength64)
HOSTED(AAsset_isAllocated)
HOSTED(AAsset_openFileDescriptor)
HOSTED(AAsset_openFileDescriptor64)

#define BAD_VALUE (-EINVAL)
#define NS 1000000000ll

static int64_t now(clockid_t clock) {
    struct timespec t;
    clock_gettime(clock, &t);
    return t.tv_sec * NS + t.tv_nsec;
}

// ---- looper ----------------------------------------------------------------

typedef int (*callback_t)(int fd, int events, void* data);

enum { POLL_WAKE = -1, POLL_CALLBACK = -2, POLL_TIMEOUT = -3, POLL_ERROR = -4 };
enum { EVENT_INPUT = 1, EVENT_OUTPUT = 2, EVENT_ERROR = 4, EVENT_HANGUP = 8 };
enum { ALLOW_NON_CALLBACKS = 1, MAX_EVENTS = 16, WAKE_SEQ = 1 };

struct request {
    uint64_t seq;
    int fd, ident, events;
    callback_t callback;
    void* data;
};

struct response {
    struct request request;
    int events;
};

typedef struct ALooper {
    int refs;
    bool non_callbacks, rebuild;
    int wake_fd, epoll_fd;
    pthread_mutex_t lock; // of what follows, down to the requests
    uint64_t next_seq;
    struct request* requests;
    int count, room;
    struct response responses[MAX_EVENTS]; // these are of the thread that polls
    int response_count, response_index;
} ALooper;

static pthread_once_t once = PTHREAD_ONCE_INIT;
static pthread_key_t key;

E void ALooper_acquire(ALooper* l) { __atomic_fetch_add(&l->refs, 1, __ATOMIC_RELAXED); }

E void ALooper_release(ALooper* l) {
    if (__atomic_fetch_sub(&l->refs, 1, __ATOMIC_ACQ_REL) != 1) return;
    close(l->wake_fd);
    close(l->epoll_fd);
    free(l->requests);
    free(l);
}

static void thread_ends(void* l) { ALooper_release(l); }
static void make_key(void) { pthread_key_create(&key, thread_ends); }

static uint32_t to_epoll(int events) {
    return (events & EVENT_INPUT ? EPOLLIN : 0) | (events & EVENT_OUTPUT ? EPOLLOUT : 0);
}

static int control(ALooper* l, int op, int fd, uint32_t events, uint64_t seq) {
    struct epoll_event e = {.events = events, .data.u64 = seq};
    return epoll_ctl(l->epoll_fd, op, fd, &e);
}

static void rebuild(ALooper* l) {
    if (l->epoll_fd >= 0) close(l->epoll_fd);
    l->epoll_fd = epoll_create1(EPOLL_CLOEXEC);
    control(l, EPOLL_CTL_ADD, l->wake_fd, EPOLLIN, WAKE_SEQ);
    for (int i = 0; i < l->count; i++)
        control(l, EPOLL_CTL_ADD, l->requests[i].fd, to_epoll(l->requests[i].events), l->requests[i].seq);
}

static ALooper* make_looper(bool non_callbacks) {
    ALooper* l = calloc(1, sizeof *l);
    if (!l) return NULL;
    l->refs = 1;
    l->non_callbacks = non_callbacks;
    l->next_seq = WAKE_SEQ + 1;
    l->wake_fd = eventfd(0, EFD_NONBLOCK | EFD_CLOEXEC);
    l->epoll_fd = -1;
    pthread_mutex_init(&l->lock, NULL);
    rebuild(l);
    pthread_setspecific(key, l); // which has the first reference
    return l;
}

E ALooper* ALooper_forThread(void) {
    pthread_once(&once, make_key);
    ALooper* l = pthread_getspecific(key);
    // An application's first thread has one before any of its code runs: Java's.
    if (!l && syscall(__NR_gettid) == getpid()) l = make_looper(false);
    return l;
}

E ALooper* ALooper_prepare(int opts) {
    ALooper* l = ALooper_forThread();
    return l ? l : make_looper(opts & ALLOW_NON_CALLBACKS);
}

E void ALooper_wake(ALooper* l) {
    uint64_t one = 1;
    while (write(l->wake_fd, &one, sizeof one) < 0 && errno == EINTR) {}
}

static void rebuild_later(ALooper* l) {
    if (l->rebuild) return;
    l->rebuild = true;
    ALooper_wake(l);
}

static int find(ALooper* l, int fd, uint64_t seq) { // by one or by the other
    for (int i = 0; i < l->count; i++)
        if (seq ? l->requests[i].seq == seq : l->requests[i].fd == fd) return i;
    return -1;
}

static int remove_at(ALooper* l, int i) {
    if (i < 0) return 0;
    int fd = l->requests[i].fd;
    memmove(&l->requests[i], &l->requests[i + 1], (--l->count - i) * sizeof *l->requests);
    if (epoll_ctl(l->epoll_fd, EPOLL_CTL_DEL, fd, NULL) < 0) {
        // Closed before it was taken out: the set may still have it, under a number
        // that is now nobody's.
        int why = errno;
        rebuild_later(l);
        if (why != EBADF && why != ENOENT) return -1;
    }
    return 1;
}

E int ALooper_addFd(ALooper* l, int fd, int ident, int events, callback_t callback, void* data) {
    if (callback)
        ident = POLL_CALLBACK;
    else if (!l->non_callbacks || ident < 0)
        return -1;
    int result = -1;
    pthread_mutex_lock(&l->lock);
    struct request r = {l->next_seq++, fd, ident, events, callback, data};
    int i = find(l, fd, 0);
    if (i < 0) {
        if (l->count == l->room) {
            int room = l->room ? 2 * l->room : 8;
            struct request* more = realloc(l->requests, room * sizeof *more);
            if (!more) goto done;
            l->requests = more, l->room = room;
        }
        if (control(l, EPOLL_CTL_ADD, fd, to_epoll(events), r.seq) < 0) goto done;
        i = l->count++;
    } else if (control(l, EPOLL_CTL_MOD, fd, to_epoll(events), r.seq) < 0) {
        // It was closed, and this is another file with the same number.
        if (errno != ENOENT || control(l, EPOLL_CTL_ADD, fd, to_epoll(events), r.seq) < 0) goto done;
        rebuild_later(l);
    }
    l->requests[i] = r;
    result = 1;
done:
    pthread_mutex_unlock(&l->lock);
    return result;
}

E int ALooper_removeFd(ALooper* l, int fd) {
    pthread_mutex_lock(&l->lock);
    int r = remove_at(l, find(l, fd, 0));
    pthread_mutex_unlock(&l->lock);
    return r;
}

static int poll_inner(ALooper* l, int timeout) {
    int result = POLL_WAKE;
    l->response_count = l->response_index = 0;
    struct epoll_event items[MAX_EVENTS];
    int n = epoll_wait(l->epoll_fd, items, MAX_EVENTS, timeout);
    int why = errno;
    pthread_mutex_lock(&l->lock);
    if (l->rebuild) {
        l->rebuild = false;
        rebuild(l);
    } else if (n < 0) {
        if (why != EINTR) result = POLL_ERROR;
    } else if (n == 0) {
        result = POLL_TIMEOUT;
    }
    else for (int i = 0; i < n; i++) {
        uint32_t got = items[i].events;
        if (items[i].data.u64 == WAKE_SEQ) {
            uint64_t counter;
            if (got & EPOLLIN)
                while (read(l->wake_fd, &counter, sizeof counter) < 0 && errno == EINTR) {}
            continue;
        }
        int at = find(l, 0, items[i].data.u64);
        if (at < 0) continue;
        l->responses[l->response_count++] = (struct response){l->requests[at],
            (got & EPOLLIN ? EVENT_INPUT : 0) | (got & EPOLLOUT ? EVENT_OUTPUT : 0) |
            (got & EPOLLERR ? EVENT_ERROR : 0) | (got & EPOLLHUP ? EVENT_HANGUP : 0)};
    }
    pthread_mutex_unlock(&l->lock);
    // A callback may poll as well, and leave other responses here.
    int count = l->response_count;
    struct response mine[MAX_EVENTS];
    memcpy(mine, l->responses, count * sizeof *mine);
    for (int i = 0; i < count; i++) {
        struct request* r = &mine[i].request;
        if (r->ident != POLL_CALLBACK) continue;
        if (!r->callback(r->fd, mine[i].events, r->data)) {
            pthread_mutex_lock(&l->lock);
            remove_at(l, find(l, 0, r->seq));
            pthread_mutex_unlock(&l->lock);
        }
        result = POLL_CALLBACK;
    }
    return result;
}

E int ALooper_pollOnce(int timeout, int* fd, int* events, void** data) {
    ALooper* l = ALooper_forThread();
    if (!l) return POLL_ERROR;
    for (int result = 0;; result = poll_inner(l, timeout)) {
        while (l->response_index < l->response_count) {
            struct response* r = &l->responses[l->response_index++];
            if (r->request.ident < 0) continue;
            if (fd) *fd = r->request.fd;
            if (events) *events = r->events;
            if (data) *data = r->request.data;
            return r->request.ident;
        }
        if (result) {
            if (fd) *fd = 0;
            if (events) *events = 0;
            if (data) *data = NULL;
            return result;
        }
    }
}

E int ALooper_pollAll(int timeout, int* fd, int* events, void** data) {
    int64_t end = now(CLOCK_MONOTONIC) + timeout * 1000000ll;
    for (;;) {
        int result = ALooper_pollOnce(timeout, fd, events, data);
        if (result != POLL_CALLBACK) return result;
        if (timeout <= 0) continue;
        int64_t left = end - now(CLOCK_MONOTONIC);
        if (left <= 0) return POLL_TIMEOUT;
        timeout = (left + 999999) / 1000000;
    }
}

// ---- sensors ---------------------------------------------------------------

typedef struct ASensor {
    const char *name, *vendor, *string_type;
    int32_t handle, type, min_delay, max_delay, fifo_max, fifo_reserved, flags;
    float resolution;
} ASensor;

enum { WAKE_UP = 1, MODE_SHIFT = 1, MODE_MASK = 7, RATE_SHIFT = 7, ASHMEM = 1 << 10, GRALLOC = 1 << 11 };
enum { CONTINUOUS, ON_CHANGE, ONE_SHOT, SPECIAL };

typedef struct ASensorEvent {
    int32_t version, sensor, type, reserved0;
    int64_t timestamp;
    union {
        float data[16];
        uint64_t u64[8];
    };
    uint32_t flags;
    int32_t reserved1[3];
} ASensorEvent;

// In Go. The first gives up to max sensors, and how many there are; the second writes what
// one measures at the time that the event has.
// The third is the clock of the timers, since the device started: unlike the others, it
// also moves over the waits that the emulator skips.
int __gonidbg_sensors(ASensor* out, int max);
void __gonidbg_measure(int index, ASensorEvent* event);
void __gonidbg_clock(int64_t* ns);

enum { MAX_SENSORS = 128, BACKLOG = 128 };

typedef struct ASensorManager {
    ASensor sensors[MAX_SENSORS];
    const ASensor* list[MAX_SENSORS];
    int count;
} ASensorManager;

struct enabled {
    int index;
    int64_t period, next; // no period is once
};

typedef struct ASensorEventQueue {
    ALooper* looper;
    int fd; // a timer, for when there is something to read
    pthread_mutex_t lock;
    struct enabled enabled[MAX_SENSORS];
    int count;
} ASensorEventQueue;

static int64_t sensor_time(void) {
    int64_t t;
    __gonidbg_clock(&t);
    return t;
}

static ASensorManager manager;
static pthread_once_t manager_once = PTHREAD_ONCE_INIT;

static void make_manager(void) {
    manager.count = __gonidbg_sensors(manager.sensors, MAX_SENSORS);
    for (int i = 0; i < manager.count; i++) manager.list[i] = &manager.sensors[i];
}

E ASensorManager* ASensorManager_getInstanceForPackage(const char* package) {
    (void)package;
    pthread_once(&manager_once, make_manager);
    return &manager;
}
E ASensorManager* ASensorManager_getInstance(void) { return ASensorManager_getInstanceForPackage(NULL); }

E int ASensorManager_getSensorList(ASensorManager* m, const ASensor* const** list) {
    if (!m) return BAD_VALUE;
    if (list) *list = m->list;
    return m->count;
}

E ssize_t ASensorManager_getDynamicSensorList(ASensorManager* m, const ASensor* const** list) {
    if (!m) return BAD_VALUE;
    if (list) *list = NULL;
    return 0;
}

static int mode_of(const ASensor* s) { return s->flags >> MODE_SHIFT & MODE_MASK; }

E const ASensor* ASensorManager_getDefaultSensorEx(ASensorManager* m, int type, bool wake_up) {
    for (int i = 0; m && i < m->count; i++)
        if (m->list[i]->type == type && (m->list[i]->flags & WAKE_UP) == wake_up) return m->list[i];
    return NULL;
}

E const ASensor* ASensorManager_getDefaultSensor(ASensorManager* m, int type) {
    // proximity, significant motion, tilt, the gestures (wake, glance, pick up, wrist
    // tilt), off-body and hinge
    bool wake_up = type == 8 || type == 17 || (type >= 22 && type <= 26) || type == 34 || type == 36;
    return ASensorManager_getDefaultSensorEx(m, type, wake_up);
}

E ASensorEventQueue* ASensorManager_createEventQueue(ASensorManager* m, ALooper* looper, int ident, callback_t callback, void* data) {
    if (!m || !looper) return NULL;
    ASensorEventQueue* q = calloc(1, sizeof *q);
    if (!q) return NULL;
    q->looper = looper;
    q->fd = timerfd_create(CLOCK_MONOTONIC, TFD_NONBLOCK | TFD_CLOEXEC);
    pthread_mutex_init(&q->lock, NULL);
    ALooper_acquire(looper);
    ALooper_addFd(looper, q->fd, ident, EVENT_INPUT, callback, data);
    return q;
}

E int ASensorManager_destroyEventQueue(ASensorManager* m, ASensorEventQueue* q) {
    if (!m || !q) return BAD_VALUE;
    ALooper_removeFd(q->looper, q->fd);
    ALooper_release(q->looper);
    close(q->fd);
    free(q);
    return 0;
}

// next_of is the enabled sensor with the earliest event to come, or NULL.
static struct enabled* next_of(ASensorEventQueue* q) {
    struct enabled* first = NULL;
    for (int i = 0; i < q->count; i++)
        if (q->enabled[i].next && (!first || q->enabled[i].next < first->next)) first = &q->enabled[i];
    return first;
}

static void set_timer(ASensorEventQueue* q) {
    struct enabled* e = next_of(q);
    struct itimerspec t = {};
    int64_t left = e ? e->next - sensor_time() : 0;
    if (e) left = left > 0 ? left : 1, t.it_value.tv_sec = left / NS, t.it_value.tv_nsec = left % NS;
    timerfd_settime(q->fd, 0, &t, NULL);
}

static struct enabled* enabled_in(ASensorEventQueue* q, const ASensor* s) {
    for (int i = 0; i < q->count; i++)
        if (&manager.sensors[q->enabled[i].index] == s) return &q->enabled[i];
    return NULL;
}

static int64_t period_of(const ASensor* s, int64_t us) {
    if (s->max_delay > 0 && us > s->max_delay) us = s->max_delay;
    if (us < s->min_delay) us = s->min_delay;
    return us * 1000;
}

E int ASensorEventQueue_registerSensor(ASensorEventQueue* q, const ASensor* s, int32_t period_us, int64_t latency_us) {
    if (!q || !s || period_us < 0 || latency_us < 0) return BAD_VALUE;
    pthread_mutex_lock(&q->lock);
    struct enabled* e = enabled_in(q, s);
    int64_t start = sensor_time();
    if (!e) {
        e = &q->enabled[q->count++];
        *e = (struct enabled){.index = s - manager.sensors};
        // One that tells of changes starts by saying how things are. The others with no
        // period tell of what does not happen here.
        if (mode_of(s) == ON_CHANGE) e->next = start + 1000000;
    }
    if (mode_of(s) == CONTINUOUS) {
        e->period = period_of(s, period_us);
        if (!e->period) e->period = 1000000;
        e->next = start + e->period;
    }
    set_timer(q);
    pthread_mutex_unlock(&q->lock);
    return 0;
}

E int ASensorEventQueue_enableSensor(ASensorEventQueue* q, const ASensor* s) {
    return ASensorEventQueue_registerSensor(q, s, 200000, 0); // SENSOR_DELAY_NORMAL
}

E int ASensorEventQueue_disableSensor(ASensorEventQueue* q, const ASensor* s) {
    if (!q || !s) return BAD_VALUE;
    pthread_mutex_lock(&q->lock);
    struct enabled* e = enabled_in(q, s);
    if (e) {
        *e = q->enabled[--q->count];
        set_timer(q);
    }
    pthread_mutex_unlock(&q->lock);
    return e ? 0 : BAD_VALUE;
}

E int ASensorEventQueue_setEventRate(ASensorEventQueue* q, const ASensor* s, int32_t us) {
    if (!q || !s || us < 0) return BAD_VALUE;
    pthread_mutex_lock(&q->lock);
    struct enabled* e = enabled_in(q, s);
    if (e && e->period) {
        e->next -= e->period;
        e->period = period_of(s, us);
        if (!e->period) e->period = 1000000;
        e->next += e->period;
        set_timer(q);
    }
    pthread_mutex_unlock(&q->lock);
    return 0;
}

E int ASensorEventQueue_hasEvents(ASensorEventQueue* q) {
    if (!q) return BAD_VALUE;
    struct pollfd p = {.fd = q->fd, .events = POLLIN};
    int n = poll(&p, 1, 0);
    if (n < 0) return -errno;
    return p.revents == POLLIN ? n != 0 : -1; // -1 for none too, as Android has it
}

E ssize_t ASensorEventQueue_getEvents(ASensorEventQueue* q, ASensorEvent* events, size_t max) {
    if (!q || !events) return BAD_VALUE;
    uint64_t expired;
    size_t n = 0;
    pthread_mutex_lock(&q->lock);
    if (read(q->fd, &expired, sizeof expired) < 0) expired = 0;
    int64_t t = sensor_time();
    for (struct enabled* e; n < max && (e = next_of(q)) && e->next <= t; n++) {
        // What was not read in time is lost: there is room for so much.
        if (e->period && (t - e->next) / e->period > BACKLOG) e->next = t - (t - e->next) % e->period - BACKLOG * e->period;
        const ASensor* s = &manager.sensors[e->index];
        ASensorEvent* ev = &events[n];
        memset(ev, 0, sizeof *ev);
        ev->version = sizeof *ev;
        ev->sensor = s->handle;
        ev->type = s->type;
        ev->timestamp = e->next;
        __gonidbg_measure(e->index, ev);
        e->next = e->period ? e->next + e->period : 0;
    }
    set_timer(q);
    pthread_mutex_unlock(&q->lock);
    return n;
}

E int ASensorEventQueue_requestAdditionalInfoEvents(ASensorEventQueue* q, bool enable) {
    (void)enable;
    return q ? 0 : BAD_VALUE;
}

E const char* ASensor_getName(const ASensor* s) { return s ? s->name : NULL; }
E const char* ASensor_getVendor(const ASensor* s) { return s ? s->vendor : NULL; }
E const char* ASensor_getStringType(const ASensor* s) { return s ? s->string_type : NULL; }
E int ASensor_getType(const ASensor* s) { return s ? s->type : -1; }
E float ASensor_getResolution(const ASensor* s) { return s ? s->resolution : __builtin_nanf(""); }
E int ASensor_getMinDelay(const ASensor* s) { return s ? s->min_delay : INT32_MIN; }
E int ASensor_getFifoMaxEventCount(const ASensor* s) { return s ? s->fifo_max : -1; }
E int ASensor_getFifoReservedEventCount(const ASensor* s) { return s ? s->fifo_reserved : -1; }
E int ASensor_getReportingMode(const ASensor* s) { return s ? mode_of(s) : -1; }
E bool ASensor_isWakeUpSensor(const ASensor* s) { return s && s->flags & WAKE_UP; }
E int ASensor_getHandle(const ASensor* s) { return s ? s->handle : -1; }
E bool ASensor_isDirectChannelTypeSupported(const ASensor* s, int type) {
    return s && ((type == 1 && s->flags & ASHMEM) || (type == 2 && s->flags & GRALLOC));
}
E int ASensor_getHighestDirectReportRateLevel(const ASensor* s) { return s ? s->flags >> RATE_SHIFT & 7 : 0; }

// ---- configuration ---------------------------------------------------------

typedef struct AConfiguration {
    int32_t mcc, mnc, orientation, touchscreen, density, keyboard, navigation, keys_hidden, nav_hidden, sdk;
    int32_t size, is_long, round, mode_type, mode_night, width, height, smallest, direction, gender;
    char language[2], country[2];
} AConfiguration;

void __gonidbg_configuration(AConfiguration* out); // in Go

E AConfiguration* AConfiguration_new(void) { return calloc(1, sizeof(AConfiguration)); }
E void AConfiguration_delete(AConfiguration* c) { free(c); }
E void AConfiguration_copy(AConfiguration* to, AConfiguration* from) { *to = *from; }
E void AConfiguration_fromAssetManager(AConfiguration* out, void* assets) {
    (void)assets;
    memset(out, 0, sizeof *out);
    __gonidbg_configuration(out);
}

// Each is kept in the bits that Android has for it.
#define FIELD(name, field, mask)                                                          \
    E int32_t AConfiguration_get##name(AConfiguration* c) { return c->field; }            \
    E void AConfiguration_set##name(AConfiguration* c, int32_t v) { c->field = v & mask; }
FIELD(Mcc, mcc, 0xffff)
FIELD(Mnc, mnc, 0xffff)
FIELD(Orientation, orientation, 0xff)
FIELD(Touchscreen, touchscreen, 0xff)
FIELD(Density, density, 0xffff)
FIELD(Keyboard, keyboard, 0xff)
FIELD(Navigation, navigation, 0xff)
FIELD(KeysHidden, keys_hidden, 3)
FIELD(NavHidden, nav_hidden, 3)
FIELD(SdkVersion, sdk, 0xffff)
FIELD(ScreenSize, size, 0xf)
FIELD(ScreenLong, is_long, 3)
E int32_t AConfiguration_getScreenRound(AConfiguration* c) { return c->round; }  // and there is no other
FIELD(UiModeType, mode_type, 0xf)
FIELD(UiModeNight, mode_night, 3)
FIELD(ScreenWidthDp, width, 0xffff)
FIELD(ScreenHeightDp, height, 0xffff)
FIELD(SmallestScreenWidthDp, smallest, 0xffff)
FIELD(LayoutDirection, direction, 3)
FIELD(GrammaticalGender, gender, 3)

E void AConfiguration_getLanguage(AConfiguration* c, char* out) { memcpy(out, c->language, 2); }
E void AConfiguration_getCountry(AConfiguration* c, char* out) { memcpy(out, c->country, 2); }
E void AConfiguration_setLanguage(AConfiguration* c, const char* v) { memcpy(c->language, v, 2); }
E void AConfiguration_setCountry(AConfiguration* c, const char* v) { memcpy(c->country, v, 2); }

E int32_t AConfiguration_diff(AConfiguration* a, AConfiguration* b) {
#define DIFFERS(field, bit) (a->field != b->field ? bit : 0)
    return DIFFERS(mcc, 0x1) | DIFFERS(mnc, 0x2) | (memcmp(a->language, b->language, 4) ? 0x4 : 0) | DIFFERS(touchscreen, 0x8) |
           DIFFERS(keyboard, 0x10) | DIFFERS(keys_hidden, 0x20) | DIFFERS(nav_hidden, 0x20) | DIFFERS(navigation, 0x40) |
           DIFFERS(orientation, 0x80) | DIFFERS(density, 0x100) | DIFFERS(width, 0x200) | DIFFERS(height, 0x200) |
           DIFFERS(sdk, 0x400) | DIFFERS(size, 0x800) | DIFFERS(is_long, 0x800) | DIFFERS(mode_type, 0x1000) |
           DIFFERS(mode_night, 0x1000) | DIFFERS(smallest, 0x2000) | DIFFERS(direction, 0x4000) | DIFFERS(round, 0x8000) |
           DIFFERS(gender, 0x20000);
}

// ---- shared memory ---------------------------------------------------------

E int ASharedMemory_create(const char* name, size_t size) {
    if (!size) return -EINVAL;
    int fd = open("/dev/ashmem", O_RDWR | O_CLOEXEC);
    if (fd < 0) return -1;
    char kept[ASHMEM_NAME_LEN] = "";
    if (name) strncpy(kept, name, sizeof kept - 1);
    if ((name && ioctl(fd, ASHMEM_SET_NAME, kept) < 0) || ioctl(fd, ASHMEM_SET_SIZE, size) < 0) {
        int why = errno;
        close(fd);
        return errno = why, -1;
    }
    return fd;
}

E size_t ASharedMemory_getSize(int fd) {
    int size = ioctl(fd, ASHMEM_GET_SIZE, NULL);
    return size < 0 ? 0 : size;
}

E int ASharedMemory_setProt(int fd, int prot) { return ioctl(fd, ASHMEM_SET_PROT_MASK, prot) < 0 ? -1 : 0; }

// ---- tracing: nobody is looking --------------------------------------------

E bool ATrace_isEnabled(void) { return false; }
E void ATrace_beginSection(const char* name) { (void)name; }
E void ATrace_endSection(void) {}
E void ATrace_beginAsyncSection(const char* name, int32_t cookie) { (void)name, (void)cookie; }
E void ATrace_endAsyncSection(const char* name, int32_t cookie) { (void)name, (void)cookie; }
E void ATrace_setCounter(const char* name, int64_t value) { (void)name, (void)value; }
