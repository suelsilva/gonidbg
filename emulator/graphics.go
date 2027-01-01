package emulator

import (
	"encoding/binary"
	"fmt"
	"math"
	"strings"

	"github.com/suelsilva/gonidbg/dvm"
)

// GPU is what the driver of the graphics processor says of itself. Nothing is drawn here:
// it is for a library that asks what the phone has (assets/ndk/egl.c and gles.c).
type GPU struct {
	Vendor   string `json:"vendor"`   // glGetString(GL_VENDOR)
	Renderer string `json:"renderer"` // GL_RENDERER, such as "Adreno (TM) 740"
	Version  string `json:"version"`  // GL_VERSION, all of it
	Shading  string `json:"shading"`  // GL_SHADING_LANGUAGE_VERSION
	// Extensions are those of OpenGL ES 3.2 and EGLExtensions the driver's of EGL, to which
	// Android adds its own. Both are in the driver's order, with spaces between them.
	Extensions    string `json:"extensions,omitempty"`
	EGLExtensions string `json:"egl_extensions,omitempty"`
	// Vulkan is the version of its API, such as "1.3".
	Vulkan string `json:"vulkan,omitempty"`
}

// graphicsLibs are the libraries of the NDK that egl.c and gles.c make: they are there if
// it is known what the phone has.
var graphicsLibs = map[string]bool{"libEGL.so": true, "libGLESv2.so": true, "libGLESv3.so": true, "libGLESv1_CM.so": true}

// extensions are the driver's and one that Android always has.
func (g *GPU) extensions() string {
	const marker = "GL_EXT_debug_marker"
	if g.Extensions == "" || strings.Contains(" "+g.Extensions+" ", " "+marker+" ") {
		return g.Extensions
	}
	return marker + " " + g.Extensions
}

func (e *Emulator) gpu() *GPU {
	if d := e.cfg.Device; d != nil {
		return d.GPU
	}
	return nil
}

// The extensions of EGL that Android has whatever the driver, those of the driver that it
// lets through, and those of no display: frameworks/native/opengl/libs/EGL/egl_platform_entries.cpp.
var (
	androidEGL = words(`EGL_ANDROID_front_buffer_auto_refresh EGL_ANDROID_get_native_client_buffer EGL_ANDROID_presentation_time EGL_EXT_surface_CTA861_3_metadata
		EGL_EXT_surface_SMPTE2086_metadata EGL_KHR_get_all_proc_addresses EGL_KHR_swap_buffers_with_damage EGL_ANDROID_get_frame_timestamps`)
	driversEGL = words(`EGL_ANDROID_image_native_buffer EGL_ANDROID_native_fence_sync EGL_ANDROID_recordable EGL_EXT_buffer_age EGL_EXT_create_context_robustness
		EGL_EXT_image_gl_colorspace EGL_EXT_pixel_format_float EGL_EXT_protected_content EGL_EXT_yuv_surface EGL_IMG_context_priority EGL_KHR_config_attribs
		EGL_KHR_create_context EGL_KHR_create_context_no_error EGL_KHR_fence_sync EGL_KHR_gl_colorspace EGL_KHR_gl_renderbuffer_image EGL_KHR_gl_texture_2D_image
		EGL_KHR_gl_texture_3D_image EGL_KHR_gl_texture_cubemap_image EGL_KHR_image EGL_KHR_image_base EGL_KHR_image_pixmap EGL_KHR_lock_surface
		EGL_KHR_mutable_render_buffer EGL_KHR_no_config_context EGL_KHR_partial_update EGL_KHR_reusable_sync EGL_KHR_stream EGL_KHR_stream_consumer_gltexture
		EGL_KHR_stream_cross_process_fd EGL_KHR_stream_fifo EGL_KHR_stream_producer_eglsurface EGL_KHR_surfaceless_context EGL_KHR_wait_sync
		EGL_NV_context_priority_realtime EGL_NV_system_time`)
	clientEGL = words("EGL_EXT_client_extensions EGL_KHR_platform_android EGL_ANGLE_platform_angle")
)

// graphicsText is char* __gonidbg_graphics(int what, int index), with the numbers of egl.c
// and gles.c.
func graphicsText(e *Emulator, arg func(int) uint64) uint64 {
	g := e.gpu()
	if g == nil {
		return 0
	}
	text := ""
	switch arg(0) {
	case 1:
		text = "Android"
	case 2:
		text = "1.4"
		if e.android.api >= 29 {
			text = "1.5"
		}
	case 3:
		has := setOf(g.EGLExtensions)
		list := androidEGL
		for _, x := range driversEGL {
			if has[x] {
				list = append(list[:len(list):len(list)], x)
			}
		}
		text = strings.Join(list, " ") + " " // each with one after it, as there
	case 4:
		text = strings.Join(clientEGL, " ") + " "
	case 16:
		text = g.Vendor
	case 17:
		text = g.Renderer
	case 18:
		text = g.Version
	case 19:
		text = g.Shading
	case 20:
		text = g.extensions()
	case 21:
		if list := strings.Fields(g.extensions()); arg(1) < uint64(len(list)) {
			text = list[arg(1)]
		}
	case 22: // a context of OpenGL ES 1 has the same driver behind it
		_, rest, _ := strings.Cut(strings.TrimPrefix(g.Version, "OpenGL ES "), " ")
		text = strings.TrimSpace("OpenGL ES-CM 1.1 " + rest)
	}
	if text == "" {
		return 0
	}
	return e.internDlStr(text)
}

// graphicsLimit is int __gonidbg_graphics_limit(int name, int* values). What a driver's
// limits are was not found in a source that can be read, so they are said to be missing.
func graphicsLimit(e *Emulator, arg func(int) uint64) uint64 {
	name := uint32(arg(0))
	if e.cfg.Verbose || e.cfg.Logcat != nil {
		msg := fmt.Sprintf("glGetIntegerv(%#x) is not known of this phone", name)
		if e.cfg.Logcat != nil {
			e.cfg.Logcat(5, "gonidbg", msg)
		} else {
			fmt.Println("[gl] " + msg)
		}
	}
	_ = e.be.MemWrite(arg(1), binary.LittleEndian.AppendUint32(nil, 0))
	return 0
}

// Widevine is what the scheme of DRM of that name says of the device.
type Widevine struct {
	Level string `json:"level"`          // "L1", in its chip, or "L3"
	HDCP  string `json:"hdcp,omitempty"` // the most that it has, such as "2.3"
}

// Camera and Codec are one of the device's.
type (
	Camera = dvm.Camera
	Codec  = dvm.Codec
)

// has is the device, or one that says nothing of what it has.
func (e *Emulator) has() *Device {
	if d := e.cfg.Device; d != nil {
		return d
	}
	return &Device{}
}

// cameraTraits is int __gonidbg_camera(int index, struct traits* out), for camera.c: how
// many cameras there are.
func cameraTraits(e *Emulator, arg func(int) uint64) uint64 {
	all := e.has().Cameras
	if i := int(int32(arg(0))); i >= 0 && i < len(all) {
		c := all[i]
		flag := func(b bool) uint32 {
			if b {
				return 1
			}
			return 0
		}
		var b []byte
		for _, v := range []uint32{flag(!c.Front), uint32(c.Width), uint32(c.Height), math.Float32bits(c.Focal), math.Float32bits(c.Aperture), flag(c.OIS), flag(c.Flash), uint32(c.Orientation())} {
			b = binary.LittleEndian.AppendUint32(b, v)
		}
		_ = e.be.MemWrite(arg(1), b)
	}
	return uint64(len(all))
}
