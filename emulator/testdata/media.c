// libmediandk and the windows and frames of libandroid. As a program it prints the same lines
// on Android 12 (media.txt), run by adb shell. Compiled with
//   aarch64-linux-android31-clang -shared -fPIC -O1 -s -o media.so media.c -landroid -lmediandk
//   armv7a-linux-androideabi31-clang with the same options and -o media-arm32.so
//   x86_64-linux-android31-clang -DMAIN -o media media.c -landroid -lmediandk
#include <android/choreographer.h>
#include <android/hardware_buffer.h>
#include <android/input.h>
#include <android/looper.h>
#include <android/native_window.h>
#include <android/native_window_jni.h>
#include <errno.h>
#include <media/NdkImageReader.h>
#include <media/NdkMediaCodec.h>
#include <media/NdkMediaCrypto.h>
#include <media/NdkMediaDrm.h>
#include <media/NdkMediaExtractor.h>
#include <media/NdkMediaFormat.h>
#include <pthread.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>

static char text[1 << 15];
static int at;
__attribute__((format(printf, 1, 2))) static void say(const char* f, ...) {
    va_list a;
    va_start(a, f);
    at += vsnprintf(text + at, sizeof text - at, f, a);
    va_end(a);
}

static void formats(void) {
    say("== formats\n");
    AMediaFormat* f = AMediaFormat_new();
    say("new \"%s\"\n", AMediaFormat_toString(f));
    int32_t i = 5, l = 0, t = 0, r = 0, b = 0;
    int64_t j = 6;
    float x = 7;
    double d = 8;
    size_t z = 9;
    const char* s = "before";
    void* p = NULL;
    say("nothing %d %d %d %d %d %d %d\n", AMediaFormat_getInt32(f, "a", &i), AMediaFormat_getInt64(f, "a", &j), AMediaFormat_getFloat(f, "a", &x), AMediaFormat_getDouble(f, "a", &d), AMediaFormat_getSize(f, "a", &z), AMediaFormat_getString(f, "a", &s), AMediaFormat_getBuffer(f, "a", &p, &z));
    say("left %d %lld %g %g %zu %s\n", i, (long long)j, x, d, z, s ? s : "(null)");
    AMediaFormat_setInt32(f, "width", -320), AMediaFormat_setInt64(f, "durationUs", 1234567890123), AMediaFormat_setFloat(f, "frame-rate", 29.97f), AMediaFormat_setDouble(f, "d", 1e-3), AMediaFormat_setSize(f, "size", 77);
    AMediaFormat_setString(f, "mime", "video/avc"), AMediaFormat_setBuffer(f, "csd-0", "\1\2\3\0abcdefghijklmnopqrstuvwxyz", 20), AMediaFormat_setRect(f, "crop", 1, 2, 3, 4);
    say("all \"%s\"\n", AMediaFormat_toString(f));
    say("int32 %d %d", AMediaFormat_getInt32(f, "width", &i), i), say(" int64 %d %lld", AMediaFormat_getInt64(f, "durationUs", &j), (long long)j), say(" float %d %g", AMediaFormat_getFloat(f, "frame-rate", &x), x), say(" double %d %g", AMediaFormat_getDouble(f, "d", &d), d);
    int g = AMediaFormat_getSize(f, "size", &z);
    say(" size %d %zu", g, z);
    g = AMediaFormat_getString(f, "mime", &s);
    say(" string %d %s", g, s);
    g = AMediaFormat_getBuffer(f, "csd-0", &p, &z);
    say(" buffer %d %zu %d", g, z, p && !memcmp(p, "\1\2\3\0a", 5));
    g = AMediaFormat_getRect(f, "crop", &l, &t, &r, &b);
    say(" rect %d %d %d %d %d\n", g, l, t, r, b);
    j = 0, x = 0, z = 0, d = 0;
    say("as another int32->int64 %d", AMediaFormat_getInt64(f, "width", &j)), say(" int64->int32 %d", AMediaFormat_getInt32(f, "durationUs", &i)), say(" int32->float %d", AMediaFormat_getFloat(f, "width", &x)), say(" size->int32 %d", AMediaFormat_getInt32(f, "size", &i));
    say(" int32->size %d", AMediaFormat_getSize(f, "width", &z)), say(" string->int32 %d", AMediaFormat_getInt32(f, "mime", &i)), say(" float->double %d\n", AMediaFormat_getDouble(f, "frame-rate", &d));
    AMediaFormat_setString(f, "width", "now a text");
    g = AMediaFormat_getString(f, "width", &s);
    say("changed %d %s int32 %d\n", g, s, AMediaFormat_getInt32(f, "width", &i));
    AMediaFormat* c = AMediaFormat_new();
    AMediaFormat_setInt32(c, "old", 1);
    say("copy %d \"%s\"\n", AMediaFormat_copy(c, f), AMediaFormat_toString(c));
    AMediaFormat_clear(f);
    say("clear \"%s\"\n", AMediaFormat_toString(f));
    say("delete %d %d\n", AMediaFormat_delete(f), AMediaFormat_delete(c));
}

static int images;
static void on_image(void* n, AImageReader* r) { __atomic_fetch_add((int*)n, 1, __ATOMIC_SEQ_CST); }
static void windows(void) {
    say("== windows\n");
    AImageReader *r = NULL, *bad = NULL;
    say("wrong size %d many %d nowhere %d", AImageReader_new(0, 10, AIMAGE_FORMAT_RGBA_8888, 2, &bad), AImageReader_new(10, 10, AIMAGE_FORMAT_RGBA_8888, 0, &bad), AImageReader_new(10, 10, AIMAGE_FORMAT_RGBA_8888, 2, NULL));
    say(" new %d", AImageReader_newWithUsage(50, 20, AIMAGE_FORMAT_RGBA_8888, AHARDWAREBUFFER_USAGE_CPU_READ_OFTEN | AHARDWAREBUFFER_USAGE_CPU_WRITE_OFTEN, 2, &r));
    int32_t w = 0, h = 0, f = 0, m = 0;
    AImageReader_getWidth(r, &w), AImageReader_getHeight(r, &h), AImageReader_getFormat(r, &f), AImageReader_getMaxImages(r, &m);
    say(" %dx%d format %d images %d\n", w, h, f, m);
    ANativeWindow* n = NULL;
    say("window %d", AImageReader_getWindow(r, &n));
    say(" %dx%d format %d\n", ANativeWindow_getWidth(n), ANativeWindow_getHeight(n), ANativeWindow_getFormat(n));
    AImageReader_ImageListener l = {&images, on_image};
    say("listener %d", AImageReader_setImageListener(r, &l));
    AImage* i = NULL;
    say(" no image yet %d\n", AImageReader_acquireNextImage(r, &i));
    say("post before lock %d", ANativeWindow_unlockAndPost(n));
    ANativeWindow_Buffer b = {0};
    ARect all = {-5, 3, 1000, 10};
    say(" lock %d", ANativeWindow_lock(n, &b, &all));
    say(" %dx%d format %d stride %d rect %d %d %d %d", b.width, b.height, b.format, b.stride >= b.width, all.left, all.top, all.right, all.bottom);
    say(" again %d", ANativeWindow_lock(n, &b, NULL));
    for (int y = 0; y < b.height; y++)
        for (int x = 0; x < b.width; x++) ((uint32_t*)b.bits)[y * b.stride + x] = y * 1000 + x;
    say(" post %d", ANativeWindow_unlockAndPost(n));
    say(" again %d\n", ANativeWindow_unlockAndPost(n));
    say("image %d", AImageReader_acquireNextImage(r, &i));
    int32_t planes = 0, row = 0, pixel = 0, size = 0;
    uint8_t* d = NULL;
    AImageCropRect crop = {9, 9, 9, 9};
    AImage_getWidth(i, &w), AImage_getHeight(i, &h), AImage_getFormat(i, &f), AImage_getNumberOfPlanes(i, &planes), AImage_getCropRect(i, &crop);
    say(" %dx%d format %d planes %d crop %d %d %d %d", w, h, f, planes, crop.left, crop.top, crop.right, crop.bottom);
    say(" row %d %d pixel %d %d data %d", AImage_getPlaneRowStride(i, 0, &row), row >= 200, AImage_getPlanePixelStride(i, 0, &pixel), pixel, AImage_getPlaneData(i, 0, &d, &size));
    say(" size %d", size >= row * 19 + 200);
    say(" says %u %u\n", ((uint32_t*)d)[7], *(uint32_t*)(d + row * 11 + 4 * 13));
    say("other plane %d", AImage_getPlaneData(i, 1, &d, &size));
    AImage* i2 = NULL;
    say(" nothing more %d", AImageReader_acquireNextImage(r, &i2));
    usleep(100000);
    say(" heard %d\n", images);
    say("geometry %d", ANativeWindow_setBuffersGeometry(n, 30, 0, 0));
    say(" %d %dx%d", ANativeWindow_setBuffersGeometry(n, 30, 40, 0), ANativeWindow_getWidth(n), ANativeWindow_getHeight(n));
    say(" lock %d", ANativeWindow_lock(n, &b, NULL));
    say(" %dx%d", b.width, b.height);
    ((uint32_t*)b.bits)[0] = 42;
    say(" post %d", ANativeWindow_unlockAndPost(n));
    say(" image %d", AImageReader_acquireLatestImage(r, &i2));
    if (i2) AImage_getWidth(i2, &w), AImage_getHeight(i2, &h), AImage_getPlaneData(i2, 0, &d, &size), say(" %dx%d %u", w, h, *(uint32_t*)d);
    say(" back %d %dx%d\n", ANativeWindow_setBuffersGeometry(n, 0, 0, 0), ANativeWindow_getWidth(n), ANativeWindow_getHeight(n));
    AImage_delete(i);
    if (i2) AImage_delete(i2);
    AImageReader_delete(r);
}

static struct { int64_t at[4]; int n; } frames;
static void on_frame(int64_t t, void* d) {
    frames.at[frames.n++ & 3] = t;
    if (frames.n < 3) AChoreographer_postFrameCallback64(d, on_frame, d);
}
static void on_late(int64_t t, void* d) { *(int64_t*)d = t; }
static void on_old(long t, void* d) { *(long*)d = t; }
static void* choreographer(void* p) {  // in a thread, which has no looper
    say("== frames\n");
    say("without a looper %d", AChoreographer_getInstance() != NULL);
    ALooper_prepare(0);
    AChoreographer* c = AChoreographer_getInstance();
    say(" with one %d the same %d\n", c != NULL, c == AChoreographer_getInstance());
    if (!c) return p;
    struct timespec a;
    clock_gettime(CLOCK_MONOTONIC, &a);
    int64_t start = a.tv_sec * 1000000000ll + a.tv_nsec, late = 0;
    long old = 0;
    AChoreographer_postFrameCallback(c, on_old, &old);
    AChoreographer_postFrameCallback64(c, on_frame, c);
    AChoreographer_postFrameCallbackDelayed64(c, on_late, &late, 200);
    for (int i = 0; i < 100 && !late; i++) ALooper_pollOnce(50, NULL, NULL, NULL);
    say("frames %d in order %d apart %d after the start %d late %d old %d\n", frames.n, frames.at[1] > frames.at[0] && frames.at[2] > frames.at[1], frames.at[1] - frames.at[0] >= 8000000 && frames.at[1] - frames.at[0] < 100000000, frames.at[2] > start, late - start >= 199000000, old == (long)frames.at[0]);
    return p;
}

static void hardware(void) {
    say("== hardware buffers\n");
    AHardwareBuffer *b = NULL, *none = NULL;
    AHardwareBuffer_Desc d = {0}, e = {0};
    say("empty %d nowhere %d", AHardwareBuffer_allocate(&d, &none), AHardwareBuffer_allocate(&d, NULL));
    d = (AHardwareBuffer_Desc){.width = 33, .height = 7, .layers = 1, .format = AHARDWAREBUFFER_FORMAT_R8G8B8A8_UNORM, .usage = AHARDWAREBUFFER_USAGE_CPU_READ_OFTEN | AHARDWAREBUFFER_USAGE_CPU_WRITE_OFTEN};
    say(" supported %d allocate %d", AHardwareBuffer_isSupported(&d), AHardwareBuffer_allocate(&d, &b));
    AHardwareBuffer_describe(b, &e);
    say(" %ux%u layers %u format %u usage %llu stride %d", e.width, e.height, e.layers, e.format, (unsigned long long)e.usage, e.stride >= 33);
    uint32_t *p = NULL, *q = NULL;
    say(" lock %d", AHardwareBuffer_lock(b, AHARDWAREBUFFER_USAGE_CPU_WRITE_OFTEN, -1, NULL, (void**)&p));
    p[e.stride * 6 + 32] = 99;
    int32_t fence = 5;
    say(" unlock %d %d", AHardwareBuffer_unlock(b, &fence), fence);
    say(" lock %d", AHardwareBuffer_lock(b, AHARDWAREBUFFER_USAGE_CPU_READ_OFTEN, -1, NULL, (void**)&q));
    say(" %u unlock %d", q[e.stride * 6 + 32], AHardwareBuffer_unlock(b, NULL));
    say(" no usage %d", AHardwareBuffer_lock(b, 0, -1, NULL, (void**)&q));
    say(" of the gpu %d", AHardwareBuffer_lock(b, AHARDWAREBUFFER_USAGE_GPU_SAMPLED_IMAGE, -1, NULL, (void**)&q));
    AHardwareBuffer_unlock(b, NULL);
    AHardwareBuffer_acquire(b), AHardwareBuffer_release(b), AHardwareBuffer_release(b);
    d.width = 100, d.height = 1, d.format = AHARDWAREBUFFER_FORMAT_BLOB;
    say(" blob %d", AHardwareBuffer_allocate(&d, &b));
    AHardwareBuffer_describe(b, &e), AHardwareBuffer_release(b);
    d.height = 2;
    say(" stride %u of two lines %d", e.stride, AHardwareBuffer_allocate(&d, &none));
    d.height = 1, d.layers = 0;
    say(" no layers %d\n", AHardwareBuffer_allocate(&d, &none));
}

static void codecs(void) {
    say("== the rest\n");
    say("no such codec %d %d", AMediaCodec_createCodecByName("nobody.has.it") != NULL, AMediaCodec_createDecoderByType("video/nothing") != NULL);
    AMediaExtractor* e = AMediaExtractor_new();
    say(" extractor %d tracks %zu", e != NULL, AMediaExtractor_getTrackCount(e));
    say(" of no file %d", AMediaExtractor_setDataSourceFd(e, 1000, 0, 100) != 0);
    say(" delete %d\n", AMediaExtractor_delete(e));
    static const uint8_t nobody[16] = {1, 2, 3};
    say("no such scheme %d %d", AMediaDrm_isCryptoSchemeSupported(nobody, NULL), AMediaCrypto_isCryptoSchemeSupported(nobody));
    say(" %d", AMediaDrm_createByUUID(nobody) != NULL);
    say(" %d\n", AMediaCrypto_new(nobody, NULL, 0) != NULL);
}

const char* media(void) {
    at = 0;
    formats();
    windows();
    memset(&frames, 0, sizeof frames), images = 0;
    pthread_t t;
    pthread_create(&t, NULL, choreographer, NULL), pthread_join(t, NULL);
    hardware();
    codecs();
    return text;
}

// ---- with what the host has, for the test in Go
const char* drm(const uint8_t* uuid) {
    at = 0;
    say("supported %d %d %d", AMediaDrm_isCryptoSchemeSupported(uuid, NULL), AMediaDrm_isCryptoSchemeSupported(uuid, "video/mp4"), AMediaCrypto_isCryptoSchemeSupported(uuid));
    AMediaDrm* m = AMediaDrm_createByUUID(uuid);
    if (!m) return text;
    const char* s = NULL;
    AMediaDrmByteArray b = {0}, id = {0}, id2 = {0};
    say(" vendor %d", AMediaDrm_getPropertyString(m, PROPERTY_VENDOR, &s));
    say(" %s", s);
    say(" device %d", AMediaDrm_getPropertyByteArray(m, PROPERTY_DEVICE_UNIQUE_ID, &b));
    say(" %zu:", b.length);
    for (size_t i = 0; i < b.length; i++) say("%02x", b.ptr[i]);
    say(" none %d %d", AMediaDrm_getPropertyString(m, "none", &s), AMediaDrm_getPropertyByteArray(m, "none", &b));
    say(" set %d", AMediaDrm_setPropertyString(m, "securityLevel", "L3"));
    say(" %d", AMediaDrm_getPropertyString(m, "securityLevel", &s));
    say(" %s", s);
    say(" open %d %d", AMediaDrm_openSession(m, &id), AMediaDrm_openSession(m, &id2));
    say(" %zu", id.length);
    say(" differ %d close %d again %d", id.length != id2.length || memcmp(id.ptr, id2.ptr, id.length), AMediaDrm_closeSession(m, &id), AMediaDrm_closeSession(m, &id));
    AMediaDrmKeyValue pairs[4];
    size_t n = 4;
    const uint8_t* request = NULL;
    say(" status %d", AMediaDrm_queryKeyStatus(m, &id2, pairs, &n));
    say(" %zu", n);
    n = 1;
    say(" closed %d provision %d", AMediaDrm_queryKeyStatus(m, &id, pairs, &n), AMediaDrm_getProvisionRequest(m, &request, &n, &s));
    n = 9;
    say(" stops %d", AMediaDrm_getSecureStops(m, NULL, &n));
    say(" %zu", n);
    static const char* names[] = {PROPERTY_VENDOR, PROPERTY_VERSION, PROPERTY_DESCRIPTION, PROPERTY_ALGORITHMS, "securityLevel", "listenerTestSupport"};
    for (int i = 0; i < 6; i++) {
        int g = AMediaDrm_getPropertyString(m, names[i], &s);
        say("\n%s %d \"%s\"", names[i], g, s ? s : "");
    }
    AMediaDrm_release(m);
    return text;
}
#ifndef MAIN
const char* draw(JNIEnv* env, jobject surface, int n) {
    at = 0;
    ANativeWindow* w = ANativeWindow_fromSurface(env, surface);
    say("%d", w != NULL);
    if (!w) return text;
    say(" %dx%d %d", ANativeWindow_getWidth(w), ANativeWindow_getHeight(w), ANativeWindow_getFormat(w));
    for (int i = 0; i < n; i++) {
        ANativeWindow_Buffer b;
        if (ANativeWindow_lock(w, &b, NULL)) break;
        for (int y = 0; y < b.height; y++)
            for (int x = 0; x < b.width; x++) ((uint32_t*)b.bits)[y * b.stride + x] = i << 24 | y << 8 | x;
        say(" %d", ANativeWindow_unlockAndPost(w));
    }
    ANativeWindow_acquire(w), ANativeWindow_release(w), ANativeWindow_release(w);
    return text;
}
const char* touch(JNIEnv* env, jobject motion, jobject key) {
    at = 0;
    const AInputEvent* e = AMotionEvent_fromJava(env, motion);
    if (!e) return "none";
    say("type %d source %x device %d action %d down %lld time %lld", AInputEvent_getType(e), AInputEvent_getSource(e), AInputEvent_getDeviceId(e), AMotionEvent_getAction(e), (long long)AMotionEvent_getDownTime(e), (long long)AMotionEvent_getEventTime(e));
    for (size_t p = 0; p < AMotionEvent_getPointerCount(e); p++) say(" [%d %d %g %g raw %g %g pressure %g size %g]", AMotionEvent_getPointerId(e, p), AMotionEvent_getToolType(e, p), AMotionEvent_getX(e, p), AMotionEvent_getY(e, p), AMotionEvent_getRawX(e, p), AMotionEvent_getRawY(e, p), AMotionEvent_getPressure(e, p), AMotionEvent_getAxisValue(e, AMOTION_EVENT_AXIS_SIZE, p));
    for (size_t h = 0; h < AMotionEvent_getHistorySize(e); h++) say(" was %lld %g %g", (long long)AMotionEvent_getHistoricalEventTime(e, h), AMotionEvent_getHistoricalX(e, 0, h), AMotionEvent_getHistoricalAxisValue(e, AMOTION_EVENT_AXIS_Y, 0, h));
    AInputEvent_release(e);
    e = AKeyEvent_fromJava(env, key);
    say("; type %d action %d key %d repeat %d meta %x; wrong %d", AInputEvent_getType(e), AKeyEvent_getAction(e), AKeyEvent_getKeyCode(e), AKeyEvent_getRepeatCount(e), AKeyEvent_getMetaState(e), AMotionEvent_fromJava(env, NULL) != NULL);
    AInputEvent_release(e);
    return text;
}
#endif
#ifdef MAIN
static const uint8_t clear_key[16] = {0xe2, 0x71, 0x9d, 0x58, 0xa9, 0x85, 0xb3, 0xc9, 0x78, 0x1a, 0xb0, 0x30, 0xaf, 0x78, 0xd3, 0x0e};
int main(void) { return printf("%s", media()) < 0 || printf("== ClearKey\n%s\n", drm(clear_key)) < 0; }
#endif
