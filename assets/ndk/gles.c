// libGLESv2.so, libGLESv3.so and libGLESv1_CM.so: what a program asks of the driver before
// it draws. With no context in the thread there is no answer, as in a phone. Those that
// draw are not here, and are answered by a stub that says so, as in any other library.
//
// Build, as egl.c is, with -Wl,-soname and -o for each of the three, and libEGL.so as another
// input.
#include <stdint.h>
#include <string.h>

#define E __attribute__((visibility("default")))

const char* __gonidbg_graphics(int what, int index);
int __gonidbg_graphics_limit(int name, int* values); // how many it has, or 0
int __gonidbg_gl_version(void);
enum { GL_VENDOR_TEXT = 16, GL_RENDERER_TEXT, GL_VERSION_TEXT, GL_SHADING_TEXT, GL_EXTENSIONS_TEXT, GL_EXTENSION_TEXT, GL1_VERSION_TEXT, GL1_EXTENSIONS_TEXT };

static __thread int error;
static const void* fail(int e) { return error = error ? error : e, (const void*)0; }

E unsigned glGetError(void) { int e = error; error = 0; return __gonidbg_gl_version() ? e : 0; }

E const uint8_t* glGetString(unsigned name) {
    int version = __gonidbg_gl_version();
    if (!version) return 0;
    int what = 0;
    switch (name) {
    case 0x1F00: what = GL_VENDOR_TEXT; break;
    case 0x1F01: what = GL_RENDERER_TEXT; break;
    case 0x1F02: what = version < 20 ? GL1_VERSION_TEXT : GL_VERSION_TEXT; break;
    case 0x1F03: what = version < 20 ? GL1_EXTENSIONS_TEXT : GL_EXTENSIONS_TEXT; break;
    case 0x8B8C: what = version < 20 ? 0 : GL_SHADING_TEXT; break;
    }
    return what ? (const uint8_t*)__gonidbg_graphics(what, 0) : fail(0x500); // GL_INVALID_ENUM
}

static int extensions(void) {
    const char* s = __gonidbg_graphics(GL_EXTENSIONS_TEXT, 0);
    int n = s && *s;
    for (; s && *s; s++) n += *s == ' ' && s[1];
    return n;
}
E const uint8_t* glGetStringi(unsigned name, unsigned i) {
    if (__gonidbg_gl_version() < 30) return 0;
    if (name != 0x1F03) return fail(0x500);
    return i < (unsigned)extensions() ? (const uint8_t*)__gonidbg_graphics(GL_EXTENSION_TEXT, (int)i) : fail(0x501);
}

E void glGetIntegerv(unsigned name, int* v) {
    int version = __gonidbg_gl_version();
    if (!version) return;
    switch (name) {
    case 0x821B: if (version >= 30) { *v = 3; return; } break; // GL_MAJOR_VERSION
    case 0x821C: if (version >= 30) { *v = 2; return; } break;
    case 0x821D: if (version >= 30) { *v = extensions(); return; } break;
    }
    int all[4], n = __gonidbg_graphics_limit((int)name, all);
    for (int i = 0; i < n; i++) v[i] = all[i];
    if (!n) fail(0x500);
}
