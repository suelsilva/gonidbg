package emulator

import (
	"fmt"
	"testing"
	"time"

	"github.com/suelsilva/gonidbg/dvm"
)

// A unit has a life at any time of the clock, on every version and in both ABIs, without a
// device of the catalogue too.
func TestUnitAtAnyTime(t *testing.T) {
	for _, api := range []int{23, 34, 35, 36} {
		for i, seconds := range []int64{1, 1199145600, 1262304000, 2147483700, 4102444800} {
			abi := []string{"", "armeabi-v7a"}[i%2]
			name := fmt.Sprintf("API %d %s at %s", api, abi, time.Unix(seconds, 0).UTC())
			e, err := New(Config{API: api, ABI: abi, Unit: "x", ProcessName: "com.example.app", Epoch: seconds, Network: &Network{}})
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			b, now, up := e.battery(), e.kctx.Now(), e.kctx.SinceBoot()
			if b.Level < 0 || b.Level > 100 || b.Temperature < 150 || b.Temperature > 450 || up < 0 || up > 15*24*time.Hour {
				t.Errorf("%s: on for %s, with %+v", name, up, b)
			}
			o := e.Owner()
			for _, p := range append([]dvm.Package{o.Self}, o.Packages...) {
				if p.Updated.Before(p.Installed) || p.Updated.After(now) && !p.System {
					t.Errorf("%s: %+v", name, p)
				}
			}
			at := e.Alloc(256, ProtRead|ProtWrite)
			for _, p := range []string{"/data", "/system", "/sdcard", "/data/data/com.example.app"} {
				if r, err := e.CallSymbol("stat", e.WriteCStringAlloc(p), at); err != nil || int32(r) != 0 {
					t.Errorf("%s: stat of %s is %d, %v", name, p, int32(r), err)
				}
			}
			e.Close()
		}
	}
}
