package emulator

import (
	"encoding/binary"
	"math"
	"time"

	"github.com/suelsilva/gonidbg/dvm"
)

// The windows, the touches and the DRM of the device, for the NDK (assets/ndk).

// DRM is a scheme of DRM of the device.
type DRM = dvm.DRM

// Frame is what native code drew on a Surface.
type Frame = dvm.Frame

// NewSurface makes an android.view.Surface to give to native code. posted, if not nil, gets
// each frame that is drawn on it, as it is posted. format is of ANativeWindow_LegacyFormat:
// 1 is RGBA_8888.
func (e *Emulator) NewSurface(width, height, format int, posted func(Frame)) *dvm.Object {
	return dvm.NewSurface(e.vm, &dvm.Surface{Width: width, Height: height, Format: format, Posted: posted})
}

// openSurface is long __gonidbg_surface(void* surface, int32_t* size).
func openSurface(e *Emulator, arg func(int) uint64) uint64 {
	o := e.vm.Deref(dvm.Ref(int32(arg(0))))
	if o == nil {
		return 0
	}
	s, ok := o.Value.(*dvm.Surface)
	if !ok || s.Released {
		return 0
	}
	var b []byte
	for _, v := range []int{s.Width, s.Height, s.Format} {
		b = binary.LittleEndian.AppendUint32(b, uint32(v))
	}
	if e.be.MemWrite(arg(1), b) != nil {
		return 0
	}
	e.ndk.surface++
	e.ndk.surfaces[e.ndk.surface] = o
	return e.ndk.surface
}

func forgetSurface(e *Emulator, arg func(int) uint64) uint64 {
	delete(e.ndk.surfaces, arg(0))
	return 0
}

func javaSurface(e *Emulator, arg func(int) uint64) uint64 {
	return uint64(uint32(e.vm.Box(e.ndk.surfaces[arg(0)])))
}

// posted is void __gonidbg_posted(long surface, const ANativeWindow_Buffer* b, size_t size).
func posted(e *Emulator, arg func(int) uint64) uint64 {
	o := e.ndk.surfaces[arg(0)]
	if o == nil {
		return 0
	}
	s := o.Value.(*dvm.Surface)
	if s.Posted == nil {
		return 0
	}
	b, err := e.be.MemRead(arg(1), 16)
	if err != nil {
		return 0
	}
	at, err := e.ReadPointer(arg(1) + 16)
	if err != nil {
		return 0
	}
	pixels, err := e.be.MemRead(at, arg(2))
	if err != nil {
		return 0
	}
	field := func(i int) int { return int(int32(binary.LittleEndian.Uint32(b[i*4:]))) }
	s.Posted(Frame{Width: field(0), Height: field(1), Stride: field(2), Format: field(3), Pixels: pixels})
	return 0
}

// readEvent is int32_t __gonidbg_event(void* event, int32_t type, AInputEvent* out): the size
// of what it writes, if out is not NULL.
func readEvent(e *Emulator, arg func(int) uint64) uint64 {
	const key, motion, pointers = 1, 2, 16
	o := e.vm.Deref(dvm.Ref(int32(arg(0))))
	if o == nil {
		return 0
	}
	var b []byte
	i32 := func(vs ...int32) {
		for _, v := range vs {
			b = binary.LittleEndian.AppendUint32(b, uint32(v))
		}
	}
	f32 := func(vs ...float32) {
		for _, v := range vs {
			b = binary.LittleEndian.AppendUint32(b, math.Float32bits(v))
		}
	}
	i64 := func(v time.Duration) { b = binary.LittleEndian.AppendUint64(b, uint64(v)) }
	switch v := o.Value.(type) {
	case *dvm.KeyEvent:
		if arg(1) != key {
			return 0
		}
		i32(key, v.Source, v.Device, v.Action, v.Flags, v.Meta, 0, 0, 0, 0, v.Key, v.Scan, v.Repeat, 0, 0)
		f32(0, 0, 0, 0)
		i32(0)
		i64(v.Down)
		i64(v.Time)
	case *dvm.MotionEvent:
		if arg(1) != motion || len(v.Pointers) > pointers {
			return 0
		}
		i32(motion, v.Source, v.Device, v.Action, v.Flags, v.Meta, v.Buttons, v.Edge, v.Button, v.Classification, 0, 0, 0, int32(len(v.Pointers)), int32(len(v.History)))
		f32(v.XOffset, v.YOffset, 1, 1)
		i32(0)
		i64(v.Down)
		i64(v.Time)
		for _, s := range append(v.History[:len(v.History):len(v.History)], dvm.MotionSample{Time: v.Time, Pointers: v.Pointers}) {
			i64(s.Time)
			for i := range pointers {
				var p dvm.Pointer
				if i < len(s.Pointers) {
					p = s.Pointers[i]
				}
				i32(p.ID, p.Tool)
				f32(p.X, p.Y, p.Pressure, p.Size, p.TouchMajor, p.TouchMinor, p.ToolMajor, p.ToolMinor, p.Orientation, 0)
			}
		}
	default:
		return 0
	}
	if out := arg(2); out != 0 && e.be.MemWrite(out, b) != nil {
		return 0
	}
	return uint64(len(b))
}

func (e *Emulator) drm(uuid uint64) (d DRM, ok bool) {
	b, err := e.be.MemRead(uuid, 16)
	if err != nil {
		return d, false
	}
	return e.vm.DRM([16]byte(b))
}

func hasDRM(e *Emulator, arg func(int) uint64) uint64 {
	if _, ok := e.drm(arg(0)); ok {
		return 1
	}
	return 0
}

// propertyOfDRM is int32_t __gonidbg_drm_property(const uint8_t uuid[16], const char* name,
// int32_t bytes, void* out, int32_t max).
func propertyOfDRM(e *Emulator, arg func(int) uint64) uint64 {
	d, _ := e.drm(arg(0))
	name, _ := e.ReadCStr(arg(1))
	v, ok := d.Bytes[name]
	if arg(2) == 0 {
		var text string
		text, ok = d.Text[name]
		v = []byte(text)
	}
	if !ok {
		return errResult
	}
	if n := int(int32(arg(4))); n > 0 {
		_ = e.be.MemWrite(arg(3), v[:min(n, len(v))])
	}
	return uint64(len(v))
}

func sessionOfDRM(e *Emulator, arg func(int) uint64) uint64 {
	id := make([]byte, 16)
	e.kctx.Random(id)
	_ = e.be.MemWrite(arg(0), id)
	return uint64(len(id))
}
