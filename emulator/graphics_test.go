package emulator

import (
	"strings"
	"testing"
)

// What a program does to ask for the name of what draws, on every kind of it, in both ABIs.
func TestGraphics(t *testing.T) {
	for name, want := range map[string]struct{ vendor, renderer, version string }{
		"galaxy-s25-android16": {"Qualcomm", "Adreno (TM) 830", "OpenGL ES 3.2 V@0800."},
		"moto-g84":             {"Qualcomm", "Adreno (TM) 619", "OpenGL ES 3.2 V@0530.51 (GIT@82d27a90b3, I4ee8f6bced, 1689170680) (Date:07/12/23)"},
		"pixel-8-android15":    {"ARM", "Mali-G715", "OpenGL ES 3.2 v1.r"},
		"galaxy-s24-android15": {"Samsung Electronics Co., Ltd.", "ANGLE (Samsung Xclipse 940) on Vulkan 1.3", "OpenGL ES 3.2 ANGLE"},
	} {
		d, err := KnownDevice(name)
		if err != nil {
			t.Fatal(err)
		}
		abi, wide := "arm64-v8a", true
		if name == "moto-g84" {
			abi, wide = "armeabi-v7a", false
		}
		e, err := New(Config{Device: d, ABI: abi})
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		if _, err := e.LoadLibrary(e.ownLibrary("libGLESv2.so")); err != nil {
			t.Fatal(err)
		}
		call := func(fn string, args ...uint64) uint64 {
			t.Helper()
			v, err := e.CallSymbol(fn, args...)
			if err != nil {
				t.Fatalf("%s, %s: %v", name, fn, err)
			}
			return v
		}
		text := func(p uint64) string {
			t.Helper()
			if p == 0 {
				return ""
			}
			s, err := e.ReadCString(p)
			if err != nil {
				t.Fatal(err)
			}
			return s
		}
		if s := text(call("glGetString", 0x1F01)); s != "" {
			t.Errorf("%s: with no context it is %q", name, s)
		}
		p := e.Alloc(256, ProtRead|ProtWrite)
		words := func(at uint64, v ...uint32) uint64 {
			for i, x := range v {
				_ = e.WriteU32(at+uint64(4*i), x)
			}
			return at
		}
		dpy := call("eglGetDisplay", 0)
		if ok := call("eglInitialize", dpy, p, p+4); uint32(ok) != 1 {
			t.Fatal("eglInitialize")
		}
		if s := text(call("eglQueryString", dpy, 0x3054)); s != "1.5" {
			t.Errorf("%s: EGL %q", name, s)
		}
		if s := text(call("eglQueryString", dpy, 0x3055)); !strings.HasPrefix(s, "EGL_ANDROID_front_buffer_auto_refresh ") || !strings.Contains(s, " EGL_KHR_image_base ") || strings.Contains(s, "EGL_ARM") {
			t.Errorf("%s: %q", name, s)
		}
		wanted := words(p+16, 0x3024, 8, 0x3023, 8, 0x3022, 8, 0x3021, 8, 0x3025, 16, 0x3040, 0x40, 0x3033, 1, 0x3038)
		if ok := call("eglChooseConfig", dpy, wanted, p+128, 1, p+136); uint32(ok) != 1 {
			t.Fatal("eglChooseConfig")
		}
		n, _ := e.ReadU32(p + 136)
		config, _ := e.ReadU64(p + 128)
		if !wide {
			config &= 0xffffffff
		}
		if v := call("eglGetConfigAttrib", dpy, config, 0x3025, p+140); uint32(v) != 1 || n != 1 {
			t.Error("eglGetConfigAttrib", n)
		}
		if depth, _ := e.ReadU32(p + 140); depth != 16 { // the least that will do
			t.Errorf("%s: a depth of %d", name, depth)
		}
		ctx := call("eglCreateContext", dpy, config, 0, words(p+144, 0x3098, 3, 0x3038))
		surface := call("eglCreatePbufferSurface", dpy, config, words(p+160, 0x3057, 16, 0x3056, 16, 0x3038))
		if ctx == 0 || surface == 0 || uint32(call("eglMakeCurrent", dpy, surface, surface, ctx)) != 1 {
			t.Fatal("no context")
		}
		if s := text(call("glGetString", 0x1F00)); s != want.vendor {
			t.Errorf("%s: %q", name, s)
		}
		if s := text(call("glGetString", 0x1F01)); !strings.HasPrefix(s, want.renderer) {
			t.Errorf("%s: %q", name, s)
		}
		if s := text(call("glGetString", 0x1F02)); !strings.HasPrefix(s, want.version) {
			t.Errorf("%s: %q", name, s)
		}
		all := text(call("glGetString", 0x1F03))
		call("glGetIntegerv", 0x821D, p+140)
		count, _ := e.ReadU32(p + 140)
		if list := strings.Fields(all); len(list) < 90 || int(count) != len(list) || text(call("glGetStringi", 0x1F03, uint64(count-1))) != list[len(list)-1] || !strings.Contains(all, "GL_EXT_debug_marker") {
			t.Errorf("%s: %d extensions, and it says %d", name, len(list), count)
		}
		if v := call("glGetStringi", 0x1F03, uint64(count)); v != 0 || uint32(call("glGetError")) != 0x501 || uint32(call("glGetError")) != 0 {
			t.Errorf("%s: one past the last is %#x", name, v)
		}
		if uint32(call("eglMakeCurrent", dpy, 0, 0, 0)) != 1 || call("glGetString", 0x1F01) != 0 {
			t.Errorf("%s: it goes on after the context", name)
		}
	}
}
