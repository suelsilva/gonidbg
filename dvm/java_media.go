package dvm

import (
	"slices"
	"strconv"
	"strings"
)

// What the device has, for who asks before using it: its features, its cameras and what it
// can code and decode. Nothing here takes a picture nor plays a sound.

// Camera is one of the device's, as Camera2 describes it.
type Camera struct {
	Front    bool    `json:"front,omitempty"`
	Width    int32   `json:"width"` // of the largest picture, in pixels
	Height   int32   `json:"height"`
	Focal    float32 `json:"focal"` // in mm
	Aperture float32 `json:"aperture"`
	OIS      bool    `json:"ois,omitempty"`   // it steadies itself
	Flash    bool    `json:"flash,omitempty"` // it has a light
}

// Orientation is how much its pictures have to be turned to be upright.
func (c Camera) Orientation() int32 {
	if c.Front {
		return 270
	}
	return 90
}

// Codec is one that MediaCodecList has.
type Codec struct {
	Name    string   `json:"name"`
	Encoder bool     `json:"encoder,omitempty"`
	Types   []string `json:"types"`
	Aliases []string `json:"aliases,omitempty"` // other names that it answers to, each listed too
}

// regular is false for one that needs what an application has to ask for, such as a secure
// surface: only ALL_CODECS has it.
func (c Codec) regular() bool {
	return !strings.HasSuffix(c.Name, ".secure") && !strings.HasSuffix(c.Name, ".tunneled")
}

func (c Codec) vendor() bool {
	return !strings.HasPrefix(c.Name, "c2.android.") && !strings.HasPrefix(c.Name, "OMX.google.")
}

func (c Codec) software() bool { return !c.vendor() || strings.Contains(c.Name, ".sw.") }

type (
	cameraTraits struct{ Camera }
	cameraKey    string
	size         struct{ width, height int32 }
	featureInfo  struct {
		name    *Object
		version int32
		gles    int32
	}
	configurationInfo struct{ gles int32 }
	codecList         struct{ all bool }
	codecInfo         struct {
		Codec
		as string // the name that this one is listed with
	}
)

func (cameraTraits) javaKind() string      { return "CameraCharacteristics" }
func (cameraKey) javaKind() string         { return "CameraKey" }
func (size) javaKind() string              { return "Size" }
func (featureInfo) javaKind() string       { return "FeatureInfo" }
func (configurationInfo) javaKind() string { return "ConfigurationInfo" }
func (codecList) javaKind() string         { return "MediaCodecList" }
func (codecInfo) javaKind() string         { return "MediaCodecInfo" }

func (f featureInfo) javaField(vm *VM, name, _ string) (any, bool) {
	switch name {
	case "name":
		if f.name == nil {
			return nil, true
		}
		return f.name, true
	case "version":
		return f.version, true
	case "reqGlEsVersion":
		return f.gles, true
	case "flags":
		return int32(1), true // FLAG_REQUIRED, as Android fills it for all
	}
	return nil, false
}

func (c configurationInfo) javaField(vm *VM, name, _ string) (any, bool) {
	return c.gles, name == "reqGlEsVersion"
}

func (vm *VM) glesVersion() int32 {
	n, _ := strconv.Atoi(vm.property("ro.opengles.version", "0"))
	return int32(n)
}

func init() {
	const S, camera2, media = "Ljava/lang/String;", "android/hardware/camera2/", "android/media/"
	has := func(c *call) (int32, bool) {
		if c.vm.host.Features == nil || c.vm.host.Features() == nil {
			c.unknown = true
			return 0, false
		}
		v, ok := c.vm.host.Features()[c.str(0)]
		if v < 0 { // it depends on which version of the phone it is
			c.unknown = true
			return 0, false
		}
		return v, ok
	}
	define("PackageManager", map[string]javaFunc{
		"hasSystemFeature(" + S + ")Z":  func(c *call) any { _, ok := has(c); return ok },
		"hasSystemFeature(" + S + "I)Z": func(c *call) any { v, ok := has(c); return ok && int(v) >= c.int(1) },
		"getSystemAvailableFeatures()[Landroid/content/pm/FeatureInfo;": func(c *call) any {
			if c.vm.host.Features == nil || c.vm.host.Features() == nil {
				c.unknown = true
				return nil
			}
			all := c.vm.host.Features()
			names := make([]string, 0, len(all))
			for name, v := range all {
				if v >= 0 {
					names = append(names, name)
				}
			}
			slices.Sort(names)
			var out []*Object
			for _, name := range names {
				out = append(out, c.vm.object("android/content/pm/FeatureInfo", featureInfo{name: c.vm.str(name), version: all[name]}))
			}
			// The last one has no name, and says which OpenGL ES there is.
			out = append(out, c.vm.object("android/content/pm/FeatureInfo", featureInfo{gles: c.vm.glesVersion()}))
			return c.vm.object("[Landroid/content/pm/FeatureInfo;", out)
		},
	})
	define("ActivityManager", map[string]javaFunc{
		"getDeviceConfigurationInfo()Landroid/content/pm/ConfigurationInfo;": func(c *call) any {
			return c.vm.object("android/content/pm/ConfigurationInfo", configurationInfo{c.vm.glesVersion()})
		},
	})
	define("ConfigurationInfo", map[string]javaFunc{
		"getGlEsVersion()" + S: func(c *call) any {
			v := c.recv.Value.(configurationInfo).gles
			return c.vm.str(strconv.Itoa(int(v>>16)) + "." + strconv.Itoa(int(v&0xffff)))
		},
	})

	cameras := func(c *call) []Camera {
		if c.vm.host.Cameras == nil || c.vm.host.Cameras() == nil {
			c.unknown = true
			return nil
		}
		return c.vm.host.Cameras()
	}
	statics["android/hardware/Camera->getNumberOfCameras()I"] = func(c *call) any { return int32(min(len(cameras(c)), 2)) } // of each side, one
	define("CameraManager", map[string]javaFunc{
		"getCameraIdList()[" + S: func(c *call) any {
			var ids []string
			for i := range cameras(c) {
				ids = append(ids, strconv.Itoa(i))
			}
			return c.vm.stringArray(ids)
		},
		"getCameraCharacteristics(" + S + ")L" + camera2 + "CameraCharacteristics;": func(c *call) any {
			all := cameras(c)
			if i, err := strconv.Atoi(c.str(0)); err == nil && i >= 0 && i < len(all) {
				return c.vm.object(camera2+"CameraCharacteristics", cameraTraits{all[i]})
			}
			if !c.unknown {
				c.vm.Throw("java/lang/IllegalArgumentException", "supportsCamera2Api:2404: Unknown camera ID "+c.str(0))
			}
			return nil
		},
	})
	define("CameraCharacteristics", map[string]javaFunc{
		"get(L" + camera2 + "CameraCharacteristics$Key;)Ljava/lang/Object;": func(c *call) any {
			k, ok := c.obj(0), false
			var name cameraKey
			if k != nil {
				name, ok = k.Value.(cameraKey)
			}
			if !ok {
				c.unknown = true
				return nil
			}
			cam := c.recv.Value.(cameraTraits).Camera
			integer := func(n int32) any { return c.vm.object("java/lang/Integer", n) }
			switch name {
			case "LENS_FACING":
				if cam.Front {
					return integer(0)
				}
				return integer(1)
			case "SENSOR_ORIENTATION":
				return integer(cam.Orientation())
			case "FLASH_INFO_AVAILABLE":
				return c.vm.object("java/lang/Boolean", cam.Flash)
			case "LENS_INFO_AVAILABLE_FOCAL_LENGTHS":
				return c.vm.object("[F", []float32{cam.Focal})
			case "LENS_INFO_AVAILABLE_APERTURES":
				return c.vm.object("[F", []float32{cam.Aperture})
			case "LENS_INFO_AVAILABLE_OPTICAL_STABILIZATION":
				if cam.OIS {
					return c.vm.object("[I", []int32{0, 1})
				}
				return c.vm.object("[I", []int32{0})
			case "SENSOR_INFO_PIXEL_ARRAY_SIZE":
				return c.vm.object("android/util/Size", size{cam.Width, cam.Height})
			}
			c.unknown = true
			return nil
		},
	})
	define("Size", map[string]javaFunc{
		"getWidth()I":  func(c *call) any { return c.recv.Value.(size).width },
		"getHeight()I": func(c *call) any { return c.recv.Value.(size).height },
		"toString()" + S: func(c *call) any {
			s := c.recv.Value.(size)
			return c.vm.str(strconv.Itoa(int(s.width)) + "x" + strconv.Itoa(int(s.height)))
		},
	})

	// codecs are those of a list, each followed by itself under its other names.
	codecs := func(c *call, all bool) []codecInfo {
		if c.vm.host.Codecs == nil || c.vm.host.Codecs() == nil {
			c.unknown = true
			return nil
		}
		var out []codecInfo
		for _, x := range c.vm.host.Codecs() {
			if !all && !x.regular() {
				continue
			}
			for _, name := range append([]string{x.Name}, x.Aliases...) {
				out = append(out, codecInfo{x, name})
			}
		}
		return out
	}
	info := func(c *call, x codecInfo) *Object { return c.vm.object(media+"MediaCodecInfo", x) }
	statics[media+"MediaCodecList-><init>(I)V"] = func(c *call) any {
		codecs(c, false)
		return codecList{all: c.int(0) == 1} // ALL_CODECS
	}
	statics[media+"MediaCodecList->getCodecCount()I"] = func(c *call) any { return int32(len(codecs(c, false))) }
	statics[media+"MediaCodecList->getCodecInfoAt(I)L"+media+"MediaCodecInfo;"] = func(c *call) any {
		if all, i := codecs(c, false), c.int(0); i >= 0 && i < len(all) {
			return info(c, all[i])
		}
		if !c.unknown {
			c.vm.Throw("java/lang/IllegalArgumentException", "")
		}
		return nil
	}
	define("MediaCodecList", map[string]javaFunc{
		"getCodecInfos()[L" + media + "MediaCodecInfo;": func(c *call) any {
			var out []*Object
			for _, x := range codecs(c, c.recv.Value.(codecList).all) {
				out = append(out, info(c, x))
			}
			return c.vm.object("[L"+media+"MediaCodecInfo;", out)
		},
	})
	of := func(f func(vm *VM, x codecInfo) any) javaFunc {
		return func(c *call) any { return f(c.vm, c.recv.Value.(codecInfo)) }
	}
	define("MediaCodecInfo", map[string]javaFunc{
		"getName()" + S:            of(func(vm *VM, x codecInfo) any { return vm.str(x.as) }),
		"getCanonicalName()" + S:   of(func(vm *VM, x codecInfo) any { return vm.str(x.Name) }),
		"isEncoder()Z":             of(func(_ *VM, x codecInfo) any { return x.Encoder }),
		"isAlias()Z":               of(func(_ *VM, x codecInfo) any { return x.as != x.Name }),
		"isSoftwareOnly()Z":        of(func(_ *VM, x codecInfo) any { return x.software() }),
		"isHardwareAccelerated()Z": of(func(_ *VM, x codecInfo) any { return !x.software() }),
		"isVendor()Z":              of(func(_ *VM, x codecInfo) any { return x.vendor() }),
		"getSupportedTypes()[" + S: of(func(vm *VM, x codecInfo) any { return vm.stringArray(x.Types) }),
	})
}
