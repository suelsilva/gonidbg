package emulator

import (
	"encoding/binary"
	"fmt"
	"testing"
)

// /dev/binder as a program without libbinder uses it: the service manager in the words of
// each Android, and a service of the host's.
func TestBinder(t *testing.T) {
	for _, lib := range []string{"binder.so", "binder-arm32.so"} {
		const name = "com.example.IAdder/default"
		e := bootNDK(t, lib, func(c *Config) {
			c.Services = map[string]Service{name: func(code uint32, data []byte) ([]byte, int32) {
				if code != 3 {
					return nil, -74
				}
				le := binary.LittleEndian
				return le.AppendUint32(nil, le.Uint32(data)+le.Uint32(data[4:])), 0
			}}
		})
		none, one := "reply of 24 with 0 objects", "reply of 24 with 1 objects at 0: 73682a85"
		first := 0x73622a85
		if e.android.api >= 30 {
			none, one, first = "reply of 32 with 0 objects", "reply of 32 with 1 objects at 4: 73682a85", 0
		}
		want := "version 0 8 threads 0 manager -16 odd -22 to write -1 mapped 1 again -16\n" +
			"ping 0 taken 68: 720c 7206 80407203 reply of 0 with 0 objects free 0\n" +
			"no such service 0 taken 68: 720c 7206 80407203 " + none + " free 0 first " + fmt.Sprint(first) + "\n" +
			"service 0 taken 68: 720c 7206 80407203 " + one + " free 0 0 taken 68: 720c 7206 80407203 " + one + " free 0\n" +
			"handle 1, the same 1\n" +
			"method 0 taken 68: 720c 7206 80407203 reply of 4 with 0 objects free 0 says 12\n" +
			"another 0 taken 68: 720c 7206 80407203 status -74 free 0\n" +
			"one way 0 taken 68: 720c 7206\n" +
			"not a handle 0 taken 68: 720c 7211\n" +
			"of the manager 0 taken 68: 720c 7206 80407203 status -74 free 0\n"
		if got := callText(t, e, "binder", name, e.android.api); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", lib, got, want)
		}
	}
}
