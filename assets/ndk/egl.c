// libEGL.so: the displays, the contexts and the surfaces, as far as asking what the phone
// has takes them. Nothing is drawn: a surface has no pixels, and eglSwapBuffers shows none.
// What the driver says of itself comes from the device (emulator/graphics.go).
//
// Build, as android.c is, with -Wl,-soname,libEGL.so and -o ../android/sdk23/lib64/libEGL.so;
// gles.c is built next, once for each of its names.
#include <dlfcn.h>
#include <pthread.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

#define E __attribute__((visibility("default")))

// char* __gonidbg_graphics(int what, int index): a text of the device's, which stays.
const char* __gonidbg_graphics(int what, int index);
enum { EGL_VENDOR_TEXT = 1, EGL_VERSION_TEXT, EGL_EXTENSIONS_TEXT, EGL_CLIENT_EXTENSIONS_TEXT };

enum {
    SUCCESS = 0x3000, NOT_INITIALIZED, BAD_ACCESS, BAD_ALLOC, BAD_ATTRIBUTE, BAD_CONFIG, BAD_CONTEXT, BAD_CURRENT_SURFACE, BAD_DISPLAY,
    BAD_MATCH, BAD_NATIVE_PIXMAP, BAD_NATIVE_WINDOW, BAD_PARAMETER, BAD_SURFACE,
    BUFFER_SIZE = 0x3020, ALPHA_SIZE, BLUE_SIZE, GREEN_SIZE, RED_SIZE, DEPTH_SIZE, STENCIL_SIZE, CONFIG_CAVEAT, CONFIG_ID, LEVEL, MAX_PBUFFER_HEIGHT,
    MAX_PBUFFER_PIXELS, MAX_PBUFFER_WIDTH, NATIVE_RENDERABLE, NATIVE_VISUAL_ID, NATIVE_VISUAL_TYPE, SAMPLES = 0x3031, SAMPLE_BUFFERS, SURFACE_TYPE,
    TRANSPARENT_TYPE, TRANSPARENT_BLUE, TRANSPARENT_GREEN, TRANSPARENT_RED, NONE, BIND_TO_TEXTURE_RGB, BIND_TO_TEXTURE_RGBA, MIN_SWAP_INTERVAL,
    MAX_SWAP_INTERVAL, LUMINANCE_SIZE, ALPHA_MASK_SIZE, COLOR_BUFFER_TYPE, RENDERABLE_TYPE, MATCH_NATIVE_PIXMAP, CONFORMANT,
    VENDOR = 0x3053, VERSION, EXTENSIONS, HEIGHT, WIDTH, LARGEST_PBUFFER,
    RENDER_BUFFER = 0x3086, CLIENT_APIS = 0x308D, RGB_BUFFER, CONTEXT_CLIENT_TYPE = 0x3097, CONTEXT_CLIENT_VERSION, OPENGL_ES_API = 0x30A0,
    CONTEXT_MINOR_VERSION = 0x30FB, RECORDABLE_ANDROID = 0x3142, FRAMEBUFFER_TARGET_ANDROID = 0x3147, BACK_BUFFER = 0x3084, DRAW = 0x3059, READ = 0x305A,
    DONT_CARE = -1,
};

typedef struct config { int8_t r, g, b, a, depth, stencil, samples; int visual; } Config;
typedef struct context { const Config* config; int major, minor; bool destroyed; int current; } Context;
typedef struct surface { const Config* config; int width, height; void* window; bool destroyed; int current; } Surface;
typedef struct thread { int error; Context* context; Surface *draw, *read; } Thread;

// What every phone with OpenGL ES 3 has to have, and the usual next to it: the colours by
// the depth and the stencil, without and with four samples. A driver has more of them.
#define DEPTHS(r, g, b, a, v, s) {r, g, b, a, 0, 0, s, v}, {r, g, b, a, 16, 0, s, v}, {r, g, b, a, 24, 0, s, v}, {r, g, b, a, 24, 8, s, v}
#define COLOURS(s) DEPTHS(8, 8, 8, 8, 1, s), DEPTHS(8, 8, 8, 0, 2, s), DEPTHS(5, 6, 5, 0, 4, s), DEPTHS(10, 10, 10, 2, 43, s)
static const Config configs[] = {COLOURS(0), COLOURS(4)};
#define CONFIGS ((int)(sizeof configs / sizeof *configs))

static pthread_once_t once = PTHREAD_ONCE_INIT;
static pthread_key_t key;
static void* const display = (void*)1;
static bool initialized;

static void make_key(void) { pthread_key_create(&key, free); }
static Thread* self(void) {
    pthread_once(&once, make_key);
    Thread* t = pthread_getspecific(key);
    if (!t) {
        t = calloc(1, sizeof *t);
        t->error = SUCCESS;
        pthread_setspecific(key, t);
    }
    return t;
}
static intptr_t fail(int error, intptr_t result) { return self()->error = error, result; }
static bool ready(void* d) {
    if (d != display) return fail(BAD_DISPLAY, false);
    if (!initialized) return fail(NOT_INITIALIZED, false);
    self()->error = SUCCESS;
    return true;
}
static const Config* config_of(void* c) {
    intptr_t i = (intptr_t)c;
    return i >= 1 && i <= CONFIGS ? &configs[i - 1] : NULL;
}

E int eglGetError(void) { Thread* t = self(); int e = t->error; t->error = SUCCESS; return e; }
E void* eglGetDisplay(void* native) { return native ? (fail(BAD_PARAMETER, 0), NULL) : display; }
E void* eglGetPlatformDisplay(unsigned platform, void* native, const intptr_t* attributes) {
    (void)attributes;
    return platform == 0x3141 && !native ? display : (fail(BAD_PARAMETER, 0), NULL); // EGL_PLATFORM_ANDROID_KHR
}
E void* eglGetPlatformDisplayEXT(unsigned platform, void* native, const int* attributes) { (void)attributes; return eglGetPlatformDisplay(platform, native, NULL); }
E unsigned eglInitialize(void* d, int* major, int* minor) {
    if (d != display) return fail(BAD_DISPLAY, 0);
    initialized = true;
    const char* v = __gonidbg_graphics(EGL_VERSION_TEXT, 0);
    if (major) *major = v ? v[0] - '0' : 1;
    if (minor) *minor = v ? v[2] - '0' : 4;
    self()->error = SUCCESS;
    return 1;
}
E unsigned eglTerminate(void* d) {
    if (d != display) return fail(BAD_DISPLAY, 0);
    initialized = false;
    return 1;
}
E const char* eglQueryString(void* d, int name) {
    if (!d && name == EXTENSIONS) return __gonidbg_graphics(EGL_CLIENT_EXTENSIONS_TEXT, 0);
    if (!ready(d)) return NULL;
    switch (name) {
    case VENDOR: return __gonidbg_graphics(EGL_VENDOR_TEXT, 0);
    case VERSION: return __gonidbg_graphics(EGL_VERSION_TEXT, 0);
    case EXTENSIONS: return __gonidbg_graphics(EGL_EXTENSIONS_TEXT, 0);
    case CLIENT_APIS: return "OpenGL_ES";
    }
    return fail(BAD_PARAMETER, 0), NULL;
}

static bool attribute(const Config* c, int name, int* v) {
    int colour = c->r + c->g + c->b + c->a;
    switch (name) {
    case BUFFER_SIZE: *v = colour; break;
    case ALPHA_SIZE: *v = c->a; break;
    case BLUE_SIZE: *v = c->b; break;
    case GREEN_SIZE: *v = c->g; break;
    case RED_SIZE: *v = c->r; break;
    case DEPTH_SIZE: *v = c->depth; break;
    case STENCIL_SIZE: *v = c->stencil; break;
    case CONFIG_ID: *v = (int)(c - configs) + 1; break;
    case SAMPLES: *v = c->samples; break;
    case SAMPLE_BUFFERS: *v = c->samples > 0; break;
    case SURFACE_TYPE: *v = 0x4 | 0x1; break; // a window, a pbuffer
    case RENDERABLE_TYPE: case CONFORMANT: *v = 0x1 | 0x4 | 0x40; break; // ES 1, 2 and 3
    case NATIVE_VISUAL_ID: *v = c->visual; break;
    case NATIVE_VISUAL_TYPE: *v = -1; break;
    case CONFIG_CAVEAT: case TRANSPARENT_TYPE: *v = NONE; break;
    case COLOR_BUFFER_TYPE: *v = RGB_BUFFER; break;
    case MAX_SWAP_INTERVAL: case NATIVE_RENDERABLE: case RECORDABLE_ANDROID: case FRAMEBUFFER_TARGET_ANDROID: *v = 1; break;
    case MAX_PBUFFER_WIDTH: case MAX_PBUFFER_HEIGHT: *v = 16384; break;
    case MAX_PBUFFER_PIXELS: *v = 16384 * 16384; break;
    case MIN_SWAP_INTERVAL: case LEVEL: case LUMINANCE_SIZE: case ALPHA_MASK_SIZE: case BIND_TO_TEXTURE_RGB: case BIND_TO_TEXTURE_RGBA:
    case TRANSPARENT_RED: case TRANSPARENT_GREEN: case TRANSPARENT_BLUE: *v = 0; break;
    default: return false;
    }
    return true;
}
E unsigned eglGetConfigAttrib(void* d, void* c, int name, int* v) {
    if (!ready(d)) return 0;
    if (!config_of(c)) return fail(BAD_CONFIG, 0);
    return attribute(config_of(c), name, v) ? 1 : fail(BAD_ATTRIBUTE, 0);
}
E unsigned eglGetConfigs(void* d, void** out, int max, int* n) {
    if (!ready(d)) return 0;
    if (!n) return fail(BAD_PARAMETER, 0);
    int i = 0;
    if (!out) i = CONFIGS;
    else for (; i < CONFIGS && i < max; i++) out[i] = (void*)(intptr_t)(i + 1);
    *n = i;
    return 1;
}

// The order of the specification, 3.4.1.2, for what is not the same in all of them.
static int colour_wanted[4];
static int before(const Config* a, const Config* b) {
    int ca = 0, cb = 0, all_a = a->r + a->g + a->b + a->a, all_b = b->r + b->g + b->b + b->a;
    const int8_t *x = &a->r, *y = &b->r;
    for (int i = 0; i < 4; i++)
        if (colour_wanted[i]) ca += x[i], cb += y[i];
    if (ca != cb) return cb - ca;
    if (all_a != all_b) return all_a - all_b;
    if (a->samples != b->samples) return a->samples - b->samples;
    if (a->depth != b->depth) return a->depth - b->depth;
    if (a->stencil != b->stencil) return a->stencil - b->stencil;
    return (int)(a - b);
}
E unsigned eglChooseConfig(void* d, const int* wanted, void** out, int max, int* n) {
    if (!ready(d)) return 0;
    if (!n) return fail(BAD_PARAMETER, 0);
    const Config* found[CONFIGS];
    int count = 0;
    static pthread_mutex_t lock = PTHREAD_MUTEX_INITIALIZER;
    pthread_mutex_lock(&lock);
    memset(colour_wanted, 0, sizeof colour_wanted);
    for (int i = 0; i < CONFIGS; i++) {
        bool fits = true, window = false;
        for (const int* a = wanted; a && *a != NONE; a += 2) {
            int v, want = a[1];
            if (a[0] == SURFACE_TYPE) window = true;
            if (a[0] == MATCH_NATIVE_PIXMAP) { fits &= want == 0 || want == DONT_CARE; continue; }
            if (!attribute(&configs[i], a[0], &v)) { pthread_mutex_unlock(&lock); return fail(BAD_ATTRIBUTE, 0); }
            if (want == DONT_CARE) continue;
            switch (a[0]) {
            case RED_SIZE: case GREEN_SIZE: case BLUE_SIZE: case ALPHA_SIZE:
                colour_wanted[a[0] == RED_SIZE ? 0 : a[0] == GREEN_SIZE ? 1 : a[0] == BLUE_SIZE ? 2 : 3] = want;
                // and as those with a depth, a stencil and samples:
            case BUFFER_SIZE: case DEPTH_SIZE: case STENCIL_SIZE: case SAMPLES: case SAMPLE_BUFFERS: case LUMINANCE_SIZE: case ALPHA_MASK_SIZE:
                fits &= v >= want; break;
            case SURFACE_TYPE: case RENDERABLE_TYPE: case CONFORMANT: fits &= (v & want) == want; break;
            case MAX_PBUFFER_WIDTH: case MAX_PBUFFER_HEIGHT: case MAX_PBUFFER_PIXELS: case NATIVE_VISUAL_ID: break; // not looked at
            default: fits &= v == want;
            }
        }
        (void)window;
        if (fits) found[count++] = &configs[i];
    }
    for (int i = 1; i < count; i++)
        for (int j = i; j > 0 && before(found[j], found[j - 1]) < 0; j--) {
            const Config* c = found[j];
            found[j] = found[j - 1], found[j - 1] = c;
        }
    pthread_mutex_unlock(&lock);
    if (out) {
        if (count > max) count = max < 0 ? 0 : max;
        for (int i = 0; i < count; i++) out[i] = (void*)(found[i] - configs + 1);
    }
    *n = count;
    return 1;
}

E void* eglCreateContext(void* d, void* c, void* share, const int* a) {
    (void)share;
    if (!ready(d)) return NULL;
    if (!config_of(c) && c) return fail(BAD_CONFIG, 0), NULL;
    int major = 1, minor = 0;
    for (; a && *a != NONE; a += 2) {
        if (a[0] == CONTEXT_CLIENT_VERSION) major = a[1];
        else if (a[0] == CONTEXT_MINOR_VERSION) minor = a[1];
    }
    if (major < 1 || major > 3 || minor < 0 || (major == 3 && minor > 2) || (major == 2 && minor) || (major == 1 && minor > 1)) return fail(BAD_CONFIG, 0), NULL;
    Context* x = calloc(1, sizeof *x);
    x->config = config_of(c), x->major = major, x->minor = minor;
    return x;
}
static void drop_context(Context* x) { if (x && x->destroyed && !x->current) free(x); }
static void drop_surface(Surface* s) { if (s && s->destroyed && !s->current) free(s); }
E unsigned eglDestroyContext(void* d, void* c) {
    if (!ready(d)) return 0;
    if (!c) return fail(BAD_CONTEXT, 0);
    ((Context*)c)->destroyed = true;
    drop_context(c);
    return 1;
}
E void* eglCreatePbufferSurface(void* d, void* c, const int* a) {
    if (!ready(d)) return NULL;
    if (!config_of(c)) return fail(BAD_CONFIG, 0), NULL;
    Surface* s = calloc(1, sizeof *s);
    s->config = config_of(c);
    for (; a && *a != NONE; a += 2) {
        if (a[0] == WIDTH) s->width = a[1];
        else if (a[0] == HEIGHT) s->height = a[1];
    }
    if (s->width < 0 || s->height < 0) return free(s), fail(BAD_PARAMETER, 0), NULL;
    return s;
}
E void* eglCreateWindowSurface(void* d, void* c, void* window, const int* a) {
    (void)a;
    if (!ready(d)) return NULL;
    if (!config_of(c)) return fail(BAD_CONFIG, 0), NULL;
    if (!window) return fail(BAD_NATIVE_WINDOW, 0), NULL;
    Surface* s = calloc(1, sizeof *s);
    s->config = config_of(c), s->window = window;
    int32_t (*width)(void*) = (int32_t(*)(void*))dlsym(RTLD_DEFAULT, "ANativeWindow_getWidth"), (*height)(void*) = (int32_t(*)(void*))dlsym(RTLD_DEFAULT, "ANativeWindow_getHeight");
    if (width && height) s->width = width(window), s->height = height(window);
    return s;
}
E unsigned eglDestroySurface(void* d, void* s) {
    if (!ready(d)) return 0;
    if (!s) return fail(BAD_SURFACE, 0);
    ((Surface*)s)->destroyed = true;
    drop_surface(s);
    return 1;
}
E unsigned eglQuerySurface(void* d, void* p, int name, int* v) {
    if (!ready(d)) return 0;
    Surface* s = p;
    if (!s) return fail(BAD_SURFACE, 0);
    switch (name) {
    case WIDTH: *v = s->width; return 1;
    case HEIGHT: *v = s->height; return 1;
    case CONFIG_ID: return attribute(s->config, CONFIG_ID, v);
    case RENDER_BUFFER: *v = BACK_BUFFER; return 1;
    case LARGEST_PBUFFER: *v = 0; return 1;
    }
    return fail(BAD_ATTRIBUTE, 0);
}
E unsigned eglQueryContext(void* d, void* c, int name, int* v) {
    if (!ready(d)) return 0;
    Context* x = c;
    if (!x) return fail(BAD_CONTEXT, 0);
    switch (name) {
    case CONFIG_ID: *v = 0; return x->config ? attribute(x->config, CONFIG_ID, v) : 1;
    case CONTEXT_CLIENT_TYPE: *v = OPENGL_ES_API; return 1;
    case CONTEXT_CLIENT_VERSION: *v = x->major; return 1;
    case RENDER_BUFFER: *v = x->current ? BACK_BUFFER : NONE; return 1;
    }
    return fail(BAD_ATTRIBUTE, 0);
}
E unsigned eglMakeCurrent(void* d, void* draw, void* read, void* c) {
    if (d != display) return fail(BAD_DISPLAY, 0);
    if (!initialized && c) return fail(NOT_INITIALIZED, 0);
    if ((!c && (draw || read)) || !draw != !read) return fail(BAD_MATCH, 0);
    Thread* t = self();
    Context* x = c;
    if (x && x->current && x != t->context) return fail(BAD_ACCESS, 0);
    Context* old = t->context;
    Surface *a = t->draw, *b = t->read;
    if (x) x->current++;
    if (draw) ((Surface*)draw)->current++, ((Surface*)read)->current++;
    t->context = x, t->draw = draw, t->read = read, t->error = SUCCESS;
    if (old) old->current--, drop_context(old);
    if (a) {
        a->current--, b->current--;
        if (b != a) drop_surface(b);
        drop_surface(a);
    }
    return 1;
}
E void* eglGetCurrentContext(void) { return self()->context; }
E void* eglGetCurrentDisplay(void) { return self()->context ? display : NULL; }
E void* eglGetCurrentSurface(int which) {
    Thread* t = self();
    return which == DRAW ? t->draw : which == READ ? t->read : (fail(BAD_PARAMETER, 0), NULL);
}
E unsigned eglReleaseThread(void) {
    if (self()->context) eglMakeCurrent(display, NULL, NULL, NULL);
    self()->error = SUCCESS;
    return 1;
}
E unsigned eglBindAPI(unsigned api) { return api == OPENGL_ES_API ? 1 : fail(BAD_PARAMETER, 0); }
E unsigned eglQueryAPI(void) { return OPENGL_ES_API; }
E unsigned eglSwapBuffers(void* d, void* s) { return !ready(d) ? 0 : s ? 1 : fail(BAD_SURFACE, 0); }
E unsigned eglSwapInterval(void* d, int n) { (void)n; return !ready(d) ? 0 : self()->context ? 1 : fail(BAD_CONTEXT, 0); }
E unsigned eglWaitGL(void) { return 1; }
E unsigned eglWaitClient(void) { return 1; }
E unsigned eglWaitNative(int engine) { (void)engine; return 1; }
E unsigned eglSurfaceAttrib(void* d, void* s, int name, int v) { (void)name, (void)v; return !ready(d) ? 0 : s ? 1 : fail(BAD_SURFACE, 0); }

// The version of the context of this thread, for gles.c: 0 if there is none, 32 for 3.2.
E int __gonidbg_gl_version(void) {
    Context* x = self()->context;
    return !x ? 0 : x->major == 1 ? 11 : 32;
}
E void* eglGetProcAddress(const char* name) {
    return strncmp(name, "egl", 3) && strncmp(name, "gl", 2) ? NULL : dlsym(RTLD_DEFAULT, name);
}
