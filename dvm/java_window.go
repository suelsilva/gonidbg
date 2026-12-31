package dvm

import (
	"image"
	"maps"
	"slices"
	"time"
)

// Surface is the payload of an android.view.Surface: something to draw on.
type Surface struct {
	Width, Height int
	Format        int // of ANativeWindow_LegacyFormat: 1 is RGBA_8888
	// Posted gets what is drawn.
	Posted   func(Frame)
	Released bool
}

// Frame is what was drawn on a Surface. A line has Stride pixels, of which Width are seen.
type Frame struct {
	Width, Height, Stride, Format int
	Pixels                        []byte
}

// Image is the frame as a Go image, sharing its pixels, or nil if they are not RGBA_8888 or
// RGBX_8888.
func (f Frame) Image() *image.RGBA {
	if f.Format != 1 && f.Format != 2 {
		return nil
	}
	return &image.RGBA{Pix: f.Pixels, Stride: f.Stride * 4, Rect: image.Rect(0, 0, f.Width, f.Height)}
}

func (*Surface) javaKind() string           { return "Surface" }
func (s *Surface) cloneWith(cloner) any     { c := *s; return &c }
func (*MotionEvent) javaKind() string       { return "MotionEvent" }
func (m *MotionEvent) cloneWith(cloner) any { return m.clone() }
func (*KeyEvent) javaKind() string          { return "KeyEvent" }
func (*mediaDRM) javaKind() string          { return "MediaDrm" }

// NewSurface makes an android.view.Surface.
func NewSurface(vm *VM, s *Surface) *Object { return vm.object("android/view/Surface", s) }

// Pointer is a finger on the screen, or what else points. Orientation is in radians.
type Pointer struct {
	ID          int32
	Tool        int32 // of MotionEvent.TOOL_TYPE_*: 1 is a finger
	X, Y        float32
	Pressure    float32
	Size        float32
	TouchMajor  float32
	TouchMinor  float32
	ToolMajor   float32
	ToolMinor   float32
	Orientation float32
}

// MotionSample is where the pointers were at a time.
type MotionSample struct {
	Time     time.Duration // since the device was turned on
	Pointers []Pointer
}

// MotionEvent is the payload of an android.view.MotionEvent. X and Y are those of the view:
// the screen's are these without the offset.
type MotionEvent struct {
	Action, Source, Device, Flags, Meta, Buttons, Edge, Button, Classification int32

	XOffset, YOffset float32
	Down, Time       time.Duration // since the device was turned on
	Pointers         []Pointer
	History          []MotionSample // before now, the oldest first
}

func (m *MotionEvent) clone() *MotionEvent {
	c := *m
	c.Pointers, c.History = slices.Clone(m.Pointers), slices.Clone(m.History)
	return &c
}

// NewMotionEvent makes an android.view.MotionEvent.
func NewMotionEvent(vm *VM, m *MotionEvent) *Object {
	return vm.object("android/view/MotionEvent", m.clone())
}

// KeyEvent is the payload of an android.view.KeyEvent.
type KeyEvent struct {
	Action, Key, Scan, Repeat, Source, Device, Flags, Meta int32

	Down, Time time.Duration // since the device was turned on
}

// NewKeyEvent makes an android.view.KeyEvent.
func NewKeyEvent(vm *VM, k *KeyEvent) *Object {
	c := *k
	return vm.object("android/view/KeyEvent", &c)
}

// DRM are the properties of a scheme of DRM, by name.
type DRM struct {
	Text  map[string]string
	Bytes map[string][]byte

	partial bool // it has others, which are not known
}

// clearKey is what every Android has, as Android 12 describes it.
var clearKey = [16]byte{0xe2, 0x71, 0x9d, 0x58, 0xa9, 0x85, 0xb3, 0xc9, 0x78, 0x1a, 0xb0, 0x30, 0xaf, 0x78, 0xd3, 0x0e}

// DRM is a scheme that the device has.
func (vm *VM) DRM(uuid [16]byte) (DRM, bool) {
	if vm.host.DRM == nil && uuid == clearKey {
		return DRM{Text: map[string]string{"vendor": "Google", "version": "1.2", "description": "ClearKey CDM", "algorithms": "", "listenerTestSupport": "true"}}, true
	}
	if o := vm.owner(); vm.host.DRM == nil && uuid == widevine && o != nil {
		d := DRM{Text: map[string]string{"vendor": "Google", "description": "Widevine CDM", "algorithms": "AES/CBC/NoPadding,HmacSHA256"},
			Bytes: map[string][]byte{"deviceUniqueId": o.DRMID}, partial: true}
		if o.DRMLevel != "" {
			d.Text["securityLevel"] = o.DRMLevel
		}
		if o.HDCP != "" {
			d.Text["maxHdcpLevel"] = "HDCP-" + o.HDCP
		}
		return d, true
	}
	d, ok := vm.host.DRM[uuid]
	return d, ok
}

type mediaDRM struct {
	DRM
	released bool
}

func (m *mediaDRM) cloneWith(cloner) any {
	return &mediaDRM{DRM{maps.Clone(m.Text), maps.Clone(m.Bytes), m.partial}, m.released}
}

func init() {
	const S = "Ljava/lang/String;"
	surface := func(c *call) *Surface { return c.recv.Value.(*Surface) }
	define("Surface", map[string]javaFunc{
		"isValid()Z": func(c *call) any { return !surface(c).Released },
		"release()V": func(c *call) any { surface(c).Released = true; return nil },
	})

	ms := func(d time.Duration) any { return d.Milliseconds() }
	inputs := func(source, device, meta, flags func(c *call) int32) map[string]javaFunc {
		return map[string]javaFunc{
			"getSource()I":    func(c *call) any { return source(c) },
			"getDeviceId()I":  func(c *call) any { return device(c) },
			"getMetaState()I": func(c *call) any { return meta(c) },
			"getFlags()I":     func(c *call) any { return flags(c) },
			"recycle()V":      func(*call) any { return nil },
		}
	}
	key := func(c *call) *KeyEvent { return c.recv.Value.(*KeyEvent) }
	define("KeyEvent", inputs(func(c *call) int32 { return key(c).Source }, func(c *call) int32 { return key(c).Device },
		func(c *call) int32 { return key(c).Meta }, func(c *call) int32 { return key(c).Flags }))
	define("KeyEvent", map[string]javaFunc{
		"getAction()I":      func(c *call) any { return key(c).Action },
		"getKeyCode()I":     func(c *call) any { return key(c).Key },
		"getScanCode()I":    func(c *call) any { return key(c).Scan },
		"getRepeatCount()I": func(c *call) any { return key(c).Repeat },
		"getDownTime()J":    func(c *call) any { return ms(key(c).Down) },
		"getEventTime()J":   func(c *call) any { return ms(key(c).Time) },
	})

	motion := func(c *call) *MotionEvent { return c.recv.Value.(*MotionEvent) }
	define("MotionEvent", inputs(func(c *call) int32 { return motion(c).Source }, func(c *call) int32 { return motion(c).Device },
		func(c *call) int32 { return motion(c).Meta }, func(c *call) int32 { return motion(c).Flags }))
	define("MotionEvent", map[string]javaFunc{
		"getAction()I":         func(c *call) any { return motion(c).Action },
		"getActionMasked()I":   func(c *call) any { return motion(c).Action & 0xff },
		"getActionIndex()I":    func(c *call) any { return motion(c).Action >> 8 & 0xff },
		"getActionButton()I":   func(c *call) any { return motion(c).Button },
		"getButtonState()I":    func(c *call) any { return motion(c).Buttons },
		"getEdgeFlags()I":      func(c *call) any { return motion(c).Edge },
		"getClassification()I": func(c *call) any { return motion(c).Classification },
		"getPointerCount()I":   func(c *call) any { return int32(len(motion(c).Pointers)) },
		"getHistorySize()I":    func(c *call) any { return int32(len(motion(c).History)) },
		"getDownTime()J":       func(c *call) any { return ms(motion(c).Down) },
		"getEventTime()J":      func(c *call) any { return ms(motion(c).Time) },
		"getEventTimeNano()J":  func(c *call) any { return int64(motion(c).Time) },
	})
	// at is a pointer, now or in the history, by the numbers that Java gives.
	at := func(c *call, pointer, history int) *Pointer {
		m := motion(c)
		list := m.Pointers
		if history >= 0 {
			if history >= len(m.History) {
				c.throwf(exIllegal, "historyPos out of range")
				return nil
			}
			list = m.History[history].Pointers
		}
		if pointer < 0 || pointer >= len(list) {
			c.throwf(exIllegal, "pointerIndex out of range")
			return nil
		}
		return &list[pointer]
	}
	of := func(name, result string, get func(m *MotionEvent, p *Pointer) any) {
		one := func(pointer, history func(c *call) int) javaFunc {
			return func(c *call) any {
				if p := at(c, pointer(c), history(c)); p != nil {
					return get(motion(c), p)
				}
				return nil
			}
		}
		none, first := func(*call) int { return -1 }, func(*call) int { return 0 }
		arg := func(i int) func(c *call) int { return func(c *call) int { return max(c.int(i), 0) } }
		define("MotionEvent", map[string]javaFunc{
			"get" + name + "(I)" + result: one(func(c *call) int { return c.int(0) }, none),
		})
		if result == "F" {
			define("MotionEvent", map[string]javaFunc{
				"get" + name + "()F":             one(first, none),
				"getHistorical" + name + "(I)F":  one(first, arg(0)),
				"getHistorical" + name + "(II)F": one(func(c *call) int { return c.int(0) }, arg(1)),
			})
		}
	}
	of("PointerId", "I", func(_ *MotionEvent, p *Pointer) any { return p.ID })
	of("ToolType", "I", func(_ *MotionEvent, p *Pointer) any { return p.Tool })
	of("X", "F", func(_ *MotionEvent, p *Pointer) any { return p.X })
	of("Y", "F", func(_ *MotionEvent, p *Pointer) any { return p.Y })
	of("RawX", "F", func(m *MotionEvent, p *Pointer) any { return p.X - m.XOffset })
	of("RawY", "F", func(m *MotionEvent, p *Pointer) any { return p.Y - m.YOffset })
	of("Pressure", "F", func(_ *MotionEvent, p *Pointer) any { return p.Pressure })
	of("Size", "F", func(_ *MotionEvent, p *Pointer) any { return p.Size })
	of("TouchMajor", "F", func(_ *MotionEvent, p *Pointer) any { return p.TouchMajor })
	of("TouchMinor", "F", func(_ *MotionEvent, p *Pointer) any { return p.TouchMinor })
	of("ToolMajor", "F", func(_ *MotionEvent, p *Pointer) any { return p.ToolMajor })
	of("ToolMinor", "F", func(_ *MotionEvent, p *Pointer) any { return p.ToolMinor })
	of("Orientation", "F", func(_ *MotionEvent, p *Pointer) any { return p.Orientation })
	methods["MotionEvent.getHistoricalEventTime(I)J"] = func(c *call) any {
		m, i := motion(c), c.int(0)
		if i < 0 || i >= len(m.History) {
			return c.throwf(exIllegal, "historyPos out of range")
		}
		return ms(m.History[i].Time)
	}
	methods["MotionEvent.findPointerIndex(I)I"] = func(c *call) any {
		return int32(slices.IndexFunc(motion(c).Pointers, func(p Pointer) bool { return p.ID == int32(c.int(0)) }))
	}

	scheme := func(c *call) (DRM, bool) {
		o := c.obj(0)
		if o == nil {
			c.throwf(exIllegal, "uuid cannot be null")
			return DRM{}, false
		}
		id, _ := o.Value.(UUID)
		return c.vm.DRM(id)
	}
	drm := func(f func(c *call, m *mediaDRM) any) javaFunc {
		return func(c *call) any {
			m := c.recv.Value.(*mediaDRM)
			if m.released {
				return c.throwf(exIllegalState, "MediaDrm obj is null")
			}
			return f(c, m)
		}
	}
	supported := func(c *call) any { _, ok := scheme(c); return ok }
	defineStatic("android/media/MediaDrm", map[string]javaFunc{
		"<init>(Ljava/util/UUID;)V": func(c *call) any {
			d, ok := scheme(c)
			if c.threw() {
				return nil
			}
			if !ok {
				return c.throwf("android/media/UnsupportedSchemeException", "Failed to instantiate drm object.")
			}
			return &mediaDRM{DRM: DRM{maps.Clone(d.Text), maps.Clone(d.Bytes), d.partial}}
		},
		"isCryptoSchemeSupported(Ljava/util/UUID;)Z":          supported,
		"isCryptoSchemeSupported(Ljava/util/UUID;" + S + ")Z": supported,
	})
	release := func(c *call) any { c.recv.Value.(*mediaDRM).released = true; return nil }
	define("MediaDrm", map[string]javaFunc{
		"getPropertyString(" + S + ")" + S: drm(func(c *call, m *mediaDRM) any {
			v, ok := m.Text[c.str(0)]
			if !ok && m.partial {
				c.unknown = true
				return nil
			} else if !ok {
				return c.throwf(exIllegal, "Failed to get property: Invalid parameter")
			}
			return c.vm.str(v)
		}),
		"getPropertyByteArray(" + S + ")[B": drm(func(c *call, m *mediaDRM) any {
			v, ok := m.Bytes[c.str(0)]
			if !ok && m.partial {
				c.unknown = true
				return nil
			} else if !ok {
				return c.throwf("android/media/MediaDrm$MediaDrmStateException", "Failed to get property")
			}
			return c.vm.byteArray(slices.Clone(v))
		}),
		"setPropertyString(" + S + S + ")V": drm(func(c *call, m *mediaDRM) any {
			if _, ok := m.Text[c.str(0)]; !ok {
				return c.throwf("android/media/MediaDrm$MediaDrmStateException", "Failed to set property")
			}
			m.Text[c.str(0)] = c.str(1)
			return nil
		}),
		"openSession()[B": drm(func(c *call, _ *mediaDRM) any {
			id := make([]byte, 16)
			if c.vm.host.Random != nil {
				c.vm.host.Random(id)
			}
			return c.vm.byteArray(id)
		}),
		"closeSession([B)V": drm(func(*call, *mediaDRM) any { return nil }),
		"release()V":        release,
		"close()V":          release,
	})
}
