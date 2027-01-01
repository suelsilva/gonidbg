package dvm

import (
	"fmt"
	"math"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"
)

// Every method of the Java library gives what its signature says, and no argument, be it
// null, negative or of another class, ends the program: a library asks what it likes.
func TestEveryAnswerHasItsType(t *testing.T) {
	now := time.Date(2027, 1, 5, 12, 0, 0, 0, time.UTC)
	o := &Owner{AndroidID: "e6134dfa60b87e57", AdvertisingID: "u", AppSetID: "u", DRMID: make([]byte, 32), IMEI: []string{"007357006861832"}, IMSI: "001010908702627", ICCID: "8900101406220601025", Serial: "3BD403F27E57",
		Carrier: &Carrier{"TIM", "72403", "br"}, Wifi: true, Online: true, Interface: "wlan0", Address: netip.MustParseAddr("192.168.0.7"), Volume: map[int]int32{3: 5},
		Settings: map[string]string{"secure/ui_night_mode": "1", "secure/default_input_method": "a/b"}, Self: Package{Name: "com.example.app", Installed: now, Updated: now}, Packages: []Package{{Name: "com.example.other", Opens: true, Installed: now, Updated: now}}}
	newVM := func() *VM {
		vm := NewVM()
		vm.SetHost(Host{API: 34, Now: func() time.Time { return now }, Uptime: func() time.Duration { return time.Hour }, Random: func(b []byte) { clear(b) }, Pid: func() int { return 7 }, Owner: func() *Owner { return o }, PhoneState: true, Stack: func() ([]StackFrame, bool) { return []StackFrame{NativeFrame("a/B", "c")}, true },
			Property: func(n string) (string, bool) { return "1", strings.HasPrefix(n, "ro.build.version.sdk") }, Exists: func(string) bool { return false },
			Battery: func() Battery { return Battery{Level: 50} }, RAM: func() (int64, int64, int64) { return 3, 2, 1 }, ThermalStatus: func() int32 { return 0 }, Headroom: func(time.Duration) float32 { return 0.5 },
			Features: func() map[string]int32 { return map[string]int32{"a": 1} }, Cameras: func() []Camera { return []Camera{{Width: 1, Height: 1}} }, Codecs: func() []Codec { return []Codec{{Name: "c2.android.a", Types: []string{"audio/a"}}} },
			Configuration: func() Configuration {
				return Configuration{Width: 1080, Height: 2400, Density: 420, HeightDp: 800, WidthDp: 411}
			}, Refresh: func() int32 { return 60 }, Cores: func() int { return 8 }})
		vm.App().PackageName = "com.example.app"
		return vm
	}
	// One of each kind that only we make; those with a name for a value are all the same.
	samples := map[string]any{"Display": display{}, "Point": &point{1, 2}, "TimeZone": timeZone{time.UTC}, "Calendar": &calendar{now}, "StatFs": statFs{1 << 30, 1 << 20}, "InetAddress": inetAddress{o.Address}, "NetworkInterface": netInterface{"lo", o.Address},
		"Uri": androidURI("content://a"), "ResolveInfo": resolveInfo{Name: "a"}, "InputMethodInfo": inputMethod("a/b"), "AppSetIdInfo": appSetInfo("u"), "Task": task{}, "Cursor": &cursor{0, []string{"a", "b"}}, "DhcpInfo": dhcpInfo{1, 2},
		"NetworkInfo": networkInfo{true}, "InstallSourceInfo": installSource{playStore}, "StackTraceElement": NativeFrame("a/B", "c"), "AdvertisingIdInfo": advertisingID("u"), "Intent": &Intent{}, "IntentFilter": &intentFilter{}, "CameraCharacteristics": cameraTraits{Camera{Width: 1}}, "Size": size{1, 2},
		"MediaCodecInfo": codecInfo{Codec{Name: "a"}, "a"}, "MediaCodecList": codecList{}, "ConfigurationInfo": configurationInfo{1}, "MediaDrm": &mediaDRM{DRM: DRM{partial: true}}, "String": "text", "Date": Date(0), "UUID": UUID{}, "Locale": Locale{"pt", "BR"}}
	// Of these any name is one.
	named := func(kind string) any {
		if v, ok := samples[kind]; ok {
			return v
		}
		return android(kind)
	}
	called, bad := 0, map[string]bool{}
	try := func(sig string, fn javaFunc, recv any, class string) {
		params, result, _ := strings.Cut(sig[strings.IndexByte(sig, '(')+1:], ")")
		for _, kind := range []string{"zero", "negative", "text", "wrong"} {
			vm := newVM()
			var ref uint64
			switch kind {
			case "text":
				ref = uint64(uint32(NewString(vm, "text")))
			case "wrong":
				ref = uint64(uint32(NewLong(vm, 3)))
			case "negative":
				ref = 0
			}
			var args []uint64
			for i := 0; i < len(params); i++ {
				switch params[i] {
				case '[', 'L':
					for i < len(params) && params[i] == '[' {
						i++
					}
					if i < len(params) && params[i] == 'L' {
						i += strings.IndexByte(params[i:], ';')
					}
					args = append(args, ref)
				default:
					args = append(args, map[string]uint64{"negative": math.MaxUint64}[kind])
				}
			}
			c := &call{vm: vm, args: NewVaList(vm, args)}
			if recv != nil {
				c.recv = vm.object("java/lang/Object", recv)
			} else {
				c.cls = vm.ResolveClass(class)
			}
			func() {
				defer func() {
					if x := recover(); x != nil && !bad[sig] {
						bad[sig] = true
						t.Errorf("%s with %s arguments: %v", sig, kind, x)
					}
				}()
				called++
				v, ok := c.run(fn)
				if !ok || vm.TakeThrown() != nil || strings.Contains(sig, "<init>") {
					return
				}
				right := false
				switch result {
				case "I":
					_, right = v.(int32)
				case "J":
					_, right = v.(int64)
				case "Z":
					_, right = v.(bool)
				case "F":
					_, right = v.(float32)
				case "D":
					_, right = v.(float64)
				case "B":
					_, right = v.(int8)
				case "S":
					_, right = v.(int16)
				case "C":
					_, right = v.(uint16)
				case "V":
					right = true
				default:
					_, right = v.(*Object)
					right = right || v == nil
				}
				if !right && !bad[sig] {
					bad[sig] = true
					t.Errorf("%s gives a %T", sig, v)
				}
			}()
		}
	}
	for sig, fn := range statics {
		class, _, _ := strings.Cut(sig, "->")
		try(sig, fn, nil, class)
	}
	kinds := map[string]bool{}
	for sig, fn := range methods {
		kind, _, _ := strings.Cut(sig, ".")
		_, sampled := samples[kind]
		if !sampled && !slices.Contains(strings.Fields("PackageManager TelephonyManager ConnectivityManager WifiManager WifiInfo NetworkCapabilities LinkProperties KeyguardManager LocationManager BluetoothAdapter BluetoothManager AccountManager AudioManager UiModeManager InputMethodManager WindowManager DisplayManager ActivityManager BatteryManager PowerManager CameraManager AppSetIdClient ContentResolver Runtime Vibrator UserManager NotificationManager SensorManager AccessibilityManager Resources SigningInfo Context"), kind) {
			continue
		}
		kinds[kind] = true
		try(sig, fn, named(kind), "")
	}
	t.Log(fmt.Sprintf("%d calls of %d static methods and of those of %d classes", called, len(statics), len(kinds)))
}
