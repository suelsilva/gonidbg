package emulator

import (
	"math"
	"testing"
)

// What a program does to list the cameras, in the library of the NDK.
func TestCameras(t *testing.T) {
	d, err := KnownDevice("galaxy-a34-android15")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Cameras) < 2 || d.Cameras[0].Front || len(d.Codecs) < 40 || len(d.Features) < 60 {
		t.Fatal(d.Cameras, len(d.Codecs), len(d.Features))
	}
	for _, abi := range []string{"arm64-v8a", "armeabi-v7a"} {
		t.Run(abi, func(t *testing.T) { cameras(t, d, abi) })
	}
}

func cameras(t *testing.T, d *Device, abi string) {
	e, err := New(Config{Device: d, ABI: abi})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	size := uint64(8) // of a pointer
	if abi == "armeabi-v7a" {
		size = 4
	}
	if _, err := e.LoadLibrary(e.ownLibrary("libcamera2ndk.so")); err != nil {
		t.Fatal(err)
	}
	call := func(fn string, args ...uint64) uint64 {
		t.Helper()
		v, err := e.CallSymbol(fn, args...)
		if err != nil {
			t.Fatalf("%s: %v", fn, err)
		}
		return v
	}
	p := e.Alloc(256, ProtRead|ProtWrite)
	word := func(at uint64) uint32 { v, _ := e.ReadU32(at); return v }
	pointer := func(at uint64) uint64 {
		if size == 4 {
			return uint64(word(at))
		}
		v, _ := e.ReadU64(at)
		return v
	}
	m := call("ACameraManager_create")
	if r := call("ACameraManager_getCameraIdList", m, p); r != 0 {
		t.Fatal(r)
	}
	list := pointer(p)
	if n := word(list); int(n) != len(d.Cameras) {
		t.Fatal(n)
	}
	for i, c := range d.Cameras {
		id := pointer(pointer(list+size) + size*uint64(i))
		if r := call("ACameraManager_getCameraCharacteristics", m, id, p+8); r != 0 {
			t.Fatal(r)
		}
		x := pointer(p + 8)
		// One of what it says: where it is (its count, and its first value).
		entry := func(tag uint64) (uint32, uint64) {
			if r := call("ACameraMetadata_getConstEntry", x, tag, p+16); r != 0 {
				t.Fatalf("%#x: %d", tag, int32(r))
			}
			return word(p + 24), pointer(p + 24 + size)
		}
		if n, at := entry(0xf0006); n != 2 || word(at) != uint32(c.Width) || word(at+4) != uint32(c.Height) {
			t.Errorf("camera %d is of %dx%d", i, word(at), word(at+4))
		}
		if n, at := entry(0x90002); n != 1 || math.Float32frombits(word(at)) != c.Focal {
			t.Errorf("camera %d: %v", i, math.Float32frombits(word(at)))
		}
		if _, at := entry(0x80005); (word(at)&0xff == 0) != c.Front {
			t.Errorf("camera %d: facing %d", i, word(at)&0xff)
		}
		call("ACameraMetadata_free", x)
	}
	if r := call("ACameraManager_openCamera", m, pointer(pointer(list+size)), p, p+40); int32(r) != -10013 {
		t.Error("it opens: ", int32(r))
	}
	call("ACameraManager_deleteCameraIdList", list)
	call("ACameraManager_delete", m)
}
