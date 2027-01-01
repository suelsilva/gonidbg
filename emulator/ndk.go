package emulator

import (
	"encoding/binary"
	"io"
	"maps"

	"github.com/suelsilva/gonidbg/dvm"
	"github.com/suelsilva/gonidbg/internal/emu"
)

// The NDK libraries that a library may need besides libc and liblog: the assets of
// libandroid.so, the rest of which is guest code (assets/ndk/android.c), as libmediandk.so
// is (assets/ndk/media.c), and the bitmaps of libjnigraphics.so. Their other functions are stubs that StubHits counts.

// ndkLib and mediaLib are loaded for the libraries that need them, or open them.
const (
	ndkLib    = "libandroid.so"
	mediaLib  = "libmediandk.so"
	cameraLib = "libcamera2ndk.so"
)

var ownNDK = map[string]bool{ndkLib: true, mediaLib: true, "libEGL.so": true, "libGLESv2.so": true, "libGLESv3.so": true, "libGLESv1_CM.so": true, cameraLib: true}

// ndkLibs can be opened with dlopen though there is no file.
var ndkLibs = map[string]bool{"libjnigraphics.so": true}

const dlNDKHandle = 0x7fff0011

// asset is an open AAsset or AAssetDir.
type asset struct {
	data  []byte
	pos   int64
	buf   uint64   // AAsset_getBuffer's copy
	names []string // of a directory
}

// ndkState is what the guest has open, by the address that stands for it.
type ndkState struct {
	assets map[uint64]asset
	pixels map[uint64]*dvm.Bitmap // locked bitmaps, by the address of their pixels

	surfaces map[uint64]*dvm.Object // of the windows, by a number
	surface  uint64                 // the last one
}

func (s ndkState) clone() ndkState {
	return ndkState{maps.Clone(s.assets), maps.Clone(s.pixels), maps.Clone(s.surfaces), s.surface}
}

type cFunc func(e *Emulator, arg func(i int) uint64) uint64

func (e *Emulator) installNDK() {
	e.ndk = ndkState{assets: map[uint64]asset{}, pixels: map[uint64]*dvm.Bitmap{}, surfaces: map[uint64]*dvm.Object{}}
	for name, fn := range ndkFuncs {
		e.hostByName[name] = func(e *Emulator, b emu.Backend) {
			r := fn(e, func(i int) uint64 { return e.arg(b, i) })
			if e.abi.ptr == 4 {
				e.return32(b, r)
			} else {
				_ = b.RegWrite(emu.RegX0, r)
			}
		}
	}
}

func (e *Emulator) openAsset(a asset) uint64 {
	p := e.Malloc(16) // an address of its own
	e.ndk.assets[p] = a
	return p
}

const errResult = ^uint64(0) // -1

func assetSize(e *Emulator, arg func(int) uint64) uint64 {
	return uint64(len(e.ndk.assets[arg(0)].data))
}

func assetSeek(e *Emulator, arg func(int) uint64) uint64 {
	offset := int64(arg(1)) // an off_t, which is a long
	if e.abi.ptr == 4 {
		offset = int64(int32(offset))
	}
	return e.seekAsset(arg(0), offset, arg(2))
}

func assetSeek64(e *Emulator, arg func(int) uint64) uint64 {
	if e.abi.ptr == 4 { // the offset is in R2 and R3
		return e.seekAsset(arg(0), int64(arg(2)|arg(3)<<32), arg(4))
	}
	return assetSeek(e, arg)
}

func (e *Emulator) seekAsset(asset uint64, to int64, whence uint64) uint64 {
	a, ok := e.ndk.assets[asset]
	switch uint32(whence) {
	case io.SeekCurrent:
		to += a.pos
	case io.SeekEnd:
		to += int64(len(a.data))
	}
	if !ok || to < 0 || to > int64(len(a.data)) {
		return errResult
	}
	a.pos = to
	e.ndk.assets[asset] = a
	return uint64(to)
}

func assetLeft(e *Emulator, arg func(int) uint64) uint64 {
	a := e.ndk.assets[arg(0)]
	return uint64(int64(len(a.data)) - a.pos)
}

func assetClose(e *Emulator, arg func(int) uint64) uint64 {
	if a, ok := e.ndk.assets[arg(0)]; ok {
		if a.buf != 0 {
			e.Free(a.buf)
		}
		delete(e.ndk.assets, arg(0))
		e.Free(arg(0))
	}
	return 0
}

var ndkFuncs = map[string]cFunc{
	// What libandroid.so asks of here: see sensors.go.
	"__gonidbg_surface": openSurface, "__gonidbg_posted": posted, "__gonidbg_forget_surface": forgetSurface, "__gonidbg_java_surface": javaSurface,
	"__gonidbg_event": readEvent, "__gonidbg_drm": hasDRM, "__gonidbg_drm_property": propertyOfDRM, "__gonidbg_drm_session": sessionOfDRM,
	"__gonidbg_sensors": listSensors, "__gonidbg_measure": measure, "__gonidbg_clock": sensorClock, "__gonidbg_configuration": fillConfiguration,
	"__gonidbg_thermal": thermal, "__gonidbg_graphics": graphicsText, "__gonidbg_graphics_limit": graphicsLimit, "__gonidbg_camera": cameraTraits,

	"AAssetManager_fromJava": func(e *Emulator, arg func(int) uint64) uint64 {
		if e.vm.Deref(dvm.Ref(int32(arg(1)))) == nil {
			return 0
		}
		if e.assetManager == 0 {
			e.assetManager = e.Malloc(16)
		}
		return e.assetManager
	},
	"AAssetManager_open": func(e *Emulator, arg func(int) uint64) uint64 {
		name, _ := e.ReadCStr(arg(1))
		data, err := e.vm.OpenAsset(name)
		if err != nil {
			e.logf("[asset] %s: %v", name, err)
			return 0
		}
		return e.openAsset(asset{data: data})
	},
	"AAsset_read": func(e *Emulator, arg func(int) uint64) uint64 {
		a, ok := e.ndk.assets[arg(0)]
		if !ok {
			return errResult
		}
		d := a.data[a.pos:]
		d = d[:min(uint64(len(d)), arg(2))]
		if e.be.MemWrite(arg(1), d) != nil {
			return errResult
		}
		a.pos += int64(len(d))
		e.ndk.assets[arg(0)] = a
		return uint64(len(d))
	},
	"AAsset_getBuffer": func(e *Emulator, arg func(int) uint64) uint64 {
		a, ok := e.ndk.assets[arg(0)]
		if ok && a.buf == 0 {
			a.buf = e.WriteScratch(append(a.data[:len(a.data):len(a.data)], 0))
			e.ndk.assets[arg(0)] = a
		}
		return a.buf
	},
	"AAsset_getLength": assetSize, "AAsset_getLength64": assetSize,
	"AAsset_getRemainingLength": assetLeft, "AAsset_getRemainingLength64": assetLeft,
	"AAsset_seek": assetSeek, "AAsset_seek64": assetSeek64,
	"AAsset_close":                assetClose,
	"AAsset_isAllocated":          func(*Emulator, func(int) uint64) uint64 { return 1 },
	"AAsset_openFileDescriptor":   func(*Emulator, func(int) uint64) uint64 { return errResult }, // as for a compressed one
	"AAsset_openFileDescriptor64": func(*Emulator, func(int) uint64) uint64 { return errResult },

	"AAssetManager_openDir": func(e *Emulator, arg func(int) uint64) uint64 {
		name, _ := e.ReadCStr(arg(1))
		names, err := e.vm.ListAssets(name)
		if err != nil {
			e.logf("[asset] %s: %v", name, err)
		}
		return e.openAsset(asset{names: names})
	},
	"AAssetDir_getNextFileName": func(e *Emulator, arg func(int) uint64) uint64 {
		a, ok := e.ndk.assets[arg(0)]
		if !ok || a.pos >= int64(len(a.names)) {
			return 0
		}
		a.pos++
		e.ndk.assets[arg(0)] = a
		return e.internDlStr(a.names[a.pos-1])
	},
	"AAssetDir_rewind": func(e *Emulator, arg func(int) uint64) uint64 {
		if a, ok := e.ndk.assets[arg(0)]; ok {
			a.pos = 0
			e.ndk.assets[arg(0)] = a
		}
		return 0
	},
	"AAssetDir_close": assetClose,

	"AndroidBitmap_getInfo": func(e *Emulator, arg func(int) uint64) uint64 {
		b := e.bitmap(arg(1))
		if b == nil {
			return errResult // ANDROID_BITMAP_RESULT_BAD_PARAMETER
		}
		const rgba8888 = 1
		var info []byte
		for _, v := range []int{b.Width, b.Height, b.Width * 4, rgba8888, 0} {
			info = binary.LittleEndian.AppendUint32(info, uint32(v))
		}
		if e.be.MemWrite(arg(2), info) != nil {
			return errResult
		}
		return 0
	},
	"AndroidBitmap_lockPixels": func(e *Emulator, arg func(int) uint64) uint64 {
		b := e.bitmap(arg(1))
		if b == nil {
			return errResult
		}
		p := e.lockedAt(b)
		if p == 0 {
			p = e.WriteScratch(b.Pixels)
			e.ndk.pixels[p] = b
		}
		if arg(2) != 0 {
			_ = e.WritePointer(arg(2), p)
		}
		return 0
	},
	"AndroidBitmap_unlockPixels": func(e *Emulator, arg func(int) uint64) uint64 {
		b := e.bitmap(arg(1))
		p := e.lockedAt(b)
		if p == 0 {
			return errResult
		}
		if d, err := e.be.MemRead(p, uint64(len(b.Pixels))); err == nil {
			copy(b.Pixels, d)
		}
		delete(e.ndk.pixels, p)
		e.Free(p)
		return 0
	},
}

func (e *Emulator) bitmap(ref uint64) *dvm.Bitmap {
	if o := e.vm.Deref(dvm.Ref(int32(ref))); o != nil {
		b, _ := o.Value.(*dvm.Bitmap)
		return b
	}
	return nil
}

func (e *Emulator) lockedAt(b *dvm.Bitmap) uint64 {
	for p, x := range e.ndk.pixels {
		if x == b && b != nil {
			return p
		}
	}
	return 0
}
