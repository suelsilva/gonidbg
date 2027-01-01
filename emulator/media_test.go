package emulator

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/suelsilva/gonidbg/dvm"
)

func mediaText(t *testing.T, e *Emulator, symbol string, args ...uint64) string {
	t.Helper()
	p, err := e.CallSymbol(symbol, args...)
	if err != nil {
		t.Fatal(err)
	}
	text, err := e.ReadCStr(p)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// What Android 12 answers to the same program.
func TestMedia(t *testing.T) {
	want, err := os.ReadFile("testdata/media.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, lib := range []string{"media.so", "media-arm32.so"} {
		t.Run(lib, func(t *testing.T) {
			e := bootNDK(t, lib, nil)
			clearKey := e.WriteScratch([]byte{0xe2, 0x71, 0x9d, 0x58, 0xa9, 0x85, 0xb3, 0xc9, 0x78, 0x1a, 0xb0, 0x30, 0xaf, 0x78, 0xd3, 0x0e})
			got := mediaText(t, e, "media") + "== ClearKey\n" + mediaText(t, e, "drm", clearKey) + "\n"
			sameLines(t, got, string(want))
			if hits := e.StubHits(); len(hits) != 0 {
				t.Errorf("stubs: %v", hits)
			}
		})
	}
}

func sameLines(t *testing.T, got, want string) {
	t.Helper()
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := range max(len(g), len(w)) {
		var a, b string
		if i < len(g) {
			a = g[i]
		}
		if i < len(w) {
			b = w[i]
		}
		if a != b {
			t.Errorf("line %d\n got %s\nwant %s", i+1, a, b)
		}
	}
}

func TestMediaDRM(t *testing.T) {
	id := [16]byte{1, 2, 3}
	for _, lib := range []string{"media.so", "media-arm32.so"} {
		e := bootNDK(t, lib, func(c *Config) {
			c.DRM = map[[16]byte]DRM{id: {Text: map[string]string{"vendor": "Somebody", "securityLevel": "L1"}, Bytes: map[string][]byte{"deviceUniqueId": {0xab, 0, 0xcd}}}}
		})
		got, _, _ := strings.Cut(mediaText(t, e, "drm", e.WriteScratch(id[:])), " open")
		if want := "supported 1 1 1 vendor 0 Somebody device 0 3:ab00cd none -10004 -10000 set 0 0 L3"; got != want {
			t.Errorf("%s\n got %s\nwant %s", lib, got, want)
		}
	}
}

func TestSurface(t *testing.T) {
	for _, lib := range []string{"media.so", "media-arm32.so"} {
		e := bootNDK(t, lib, nil)
		var frames []Frame
		s := e.NewSurface(20, 10, 1, func(f Frame) { frames = append(frames, f) })
		snap, err := e.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		if got, want := mediaText(t, e, "draw", e.JNIEnv(), uint64(e.VM().Box(s)), uint64(2)), "1 20x10 1 0 0"; got != want {
			t.Errorf("%s: %s, want %s", lib, got, want)
		}
		if len(frames) != 2 || frames[1].Width != 20 || frames[1].Height != 10 {
			t.Fatalf("%s: %d frames", lib, len(frames))
		}
		if c := frames[1].Image().RGBAAt(7, 9); c.R != 7 || c.G != 9 || c.A != 1 {
			t.Errorf("%s: %v", lib, c)
		}
		if n := len(e.ndk.surfaces); n != 0 {
			t.Errorf("%s: %d surfaces left", lib, n)
		}
		if err := e.Restore(snap); err != nil {
			t.Fatal(err)
		}
		if got := mediaText(t, e, "draw", e.JNIEnv(), uint64(e.VM().Box(dvm.NewKeyEvent(e.VM(), &dvm.KeyEvent{}))), uint64(1)); got != "0" {
			t.Errorf("%s: drew on a key: %s", lib, got)
		}
	}
}

func TestTouches(t *testing.T) {
	motion := &dvm.MotionEvent{
		Action: 2, Source: 0x1002, Device: 3, XOffset: 10, YOffset: -5, Down: 5 * time.Second, Time: 6 * time.Second,
		Pointers: []dvm.Pointer{{ID: 0, Tool: 1, X: 100.5, Y: 200, Pressure: 0.5, Size: 0.25}, {ID: 4, Tool: 1, X: 7, Y: 8, Pressure: 1}},
		History:  []dvm.MotionSample{{Time: 5500 * time.Millisecond, Pointers: []dvm.Pointer{{X: 90, Y: 180}, {ID: 4}}}},
	}
	want := "type 2 source 1002 device 3 action 2 down 5000000000 time 6000000000 [0 1 100.5 200 raw 90.5 205 pressure 0.5 size 0.25] [4 1 7 8 raw -3 13 pressure 1 size 0] was 5500000000 90 180" +
		"; type 1 action 1 key 66 repeat 2 meta 1; wrong 0"
	for _, lib := range []string{"media.so", "media-arm32.so"} {
		e := bootNDK(t, lib, nil)
		vm := e.VM()
		m := vm.Box(dvm.NewMotionEvent(vm, motion))
		k := vm.Box(dvm.NewKeyEvent(vm, &dvm.KeyEvent{Action: 1, Key: 66, Repeat: 2, Meta: 1}))
		if got := mediaText(t, e, "touch", e.JNIEnv(), uint64(k), uint64(k)); got != "none" {
			t.Errorf("%s: a key as a touch: %s", lib, got)
		}
		most := *motion
		most.Pointers, most.History = make([]dvm.Pointer, 16), nil
		if got := mediaText(t, e, "touch", e.JNIEnv(), uint64(vm.Box(dvm.NewMotionEvent(vm, &most))), uint64(k)); strings.Count(got, "[") != 16 {
			t.Errorf("%s: sixteen fingers: %s", lib, got)
		}
		most.Pointers = make([]dvm.Pointer, 17)
		if got := mediaText(t, e, "touch", e.JNIEnv(), uint64(vm.Box(dvm.NewMotionEvent(vm, &most))), uint64(k)); got != "none" {
			t.Errorf("%s: more fingers than there is room for: %s", lib, got)
		}
		if got := mediaText(t, e, "touch", e.JNIEnv(), uint64(m), uint64(k)); got != want {
			t.Errorf("%s\n got %s\nwant %s", lib, got, want)
		}
	}
}
