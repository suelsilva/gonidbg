package emulator

import (
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/suelsilva/gonidbg/dvm"
)

func bootNDK(t *testing.T, lib string, change func(*Config)) *Emulator {
	t.Helper()
	cfg := Config{SOPath: "testdata/" + lib, AssetRoot: "../assets", Epoch: 1700000000}
	if change != nil {
		change(&cfg)
	}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e
}

func ndkText(t *testing.T, e *Emulator, symbol string) string {
	t.Helper()
	p, err := e.CallSymbol(symbol)
	if err != nil {
		t.Fatal(err)
	}
	s, err := e.ReadCStr(p)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// The looper, the configuration, the queues of sensors and the shared memory, against
// what an Android prints (testdata/ndk.c).
func TestNDKAsAndroid(t *testing.T) {
	want, err := os.ReadFile("testdata/ndk.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, lib := range []string{"ndk.so", "ndk-arm32.so"} {
		e := bootNDK(t, lib, nil)
		got := strings.Split(ndkText(t, e, "ndk"), "\n")
		for i, line := range strings.Split(string(want), "\n") {
			if i >= len(got) || got[i] != line {
				t.Errorf("%s, line %d: %q, want %q", lib, i+1, slices.Concat(got, []string{"nothing"})[min(i, len(got))], line)
			}
		}
		if hits := e.StubHits(); len(hits) != 0 {
			t.Errorf("%s: left to stubs: %v", lib, hits)
		}
		if r, err := e.CallSymbol("first_thread"); err != nil || int32(r) != -1 {
			t.Errorf("the first thread's looper: %d, %v", int32(r), err)
		}
	}
}

// deviceSensors is what a library finds: name, vendor, type, its name, handle, resolution,
// least delay, both buffers, mode, whether it wakes, and the first values.
func deviceSensors(t *testing.T, e *Emulator) map[string][]string {
	all := map[string][]string{}
	for line := range strings.Lines(ndkText(t, e, "device_sensors")) {
		f := strings.Split(strings.TrimSpace(line), "|")
		if all[f[3]] == nil { // of two of a kind, the one that does not wake the phone is first
			all[f[3]] = append(f[:11:11], strings.Fields(f[11])...)
		}
	}
	return all
}

func TestSensorsOfTheDevice(t *testing.T) {
	want := either(map[string]string{
		"android.sensor.accelerometer":           "BMI160 accelerometer|Bosch|1|android.sensor.accelerometer|1|0.0023942|2500|3000|5736|0|0",
		"android.sensor.proximity":               "RPR0521 Proximity Sensor|Rohm|8|android.sensor.proximity|6|1|200000|300|7170|1|1|5.0000",
		"android.sensor.significant_motion":      "Significant motion|Google|17|android.sensor.significant_motion|12|1|-1|0|0|2|1",
		"com.google.sensor.internal_temperature": "BMP280 temperature|Bosch|65536|com.google.sensor.internal_temperature|5|0.01|40000|20|7170|0|0|",
	}, map[string]string{
		"android.sensor.accelerometer":      "icm4x6xx Accelerometer Non-wakeup|TDK-Invensense|1|android.sensor.accelerometer|1|0.0023942|5000|3000|10000|0|0",
		"android.sensor.proximity":          "stk_stk3acx Proximity Sensor Non-wakeup|sensortek|8|android.sensor.proximity|15|5|0|0|10000|1|0|5.0000",
		"android.sensor.significant_motion": "sns_smd  Wakeup|QTI|17|android.sensor.significant_motion|29|1|-1|0|0|2|1",
		"android.sensor.step_counter":       "pedometer  Non-wakeup|QTI|19|android.sensor.step_counter|32|1|0|0|10000|1|0|0",
	})
	for _, lib := range []string{"ndk.so", "ndk-arm32.so"} {
		e := bootNDK(t, lib, nil)
		got := deviceSensors(t, e)
		if len(got) != either(24, 22) {
			t.Errorf("%s: %d sensors", lib, len(got))
		}
		for name, line := range want {
			if s := strings.Join(got[name], "|"); !strings.HasPrefix(s, line) {
				t.Errorf("%s: %s\nwant %s", lib, s, line)
			}
		}
		if g := got["com.google.sensor.internal_temperature"]; g != nil {
			if c, err := strconv.ParseFloat(g[11], 64); err != nil || c < 22 || c > 41 {
				t.Errorf("%s: %v degrees", lib, g[11:])
			}
		}
		if g := got["android.sensor.accelerometer"]; len(g) < 14 || !strings.HasPrefix(g[13], "9.7") {
			t.Errorf("%s: gravity in %v", lib, g)
		}
	}
}

// Every phone that comes with the emulator has all of its sensors there, and each measures.
func TestSensorsOfKnownDevices(t *testing.T) {
	for _, name := range KnownDevices() {
		if name == genericDevice {
			continue
		}
		t.Run(name, func(t *testing.T) {
			d, err := KnownDevice(name)
			if err != nil {
				t.Fatal(err)
			}
			got := deviceSensors(t, bootNDK(t, "ndk.so", func(c *Config) { c.Device = d }))
			handles := map[int32]bool{}
			for _, s := range d.Sensors {
				if handles[s.Handle] {
					t.Errorf("%s: another has the handle %d", s.Name, s.Handle)
				}
				handles[s.Handle] = true
				if s.Resolution <= 0 || s.MaxRange < s.Resolution || (s.Mode == "one-shot") != (s.MinDelay < 0) || (s.Mode == "continuous") != (s.MinDelay > 0) {
					t.Errorf("%+v", s)
				}
				if g := got[s.StringType]; len(g) == 0 {
					t.Errorf("%s is not there", s.StringType)
				} else if s.Mode == "continuous" && len(g) < 12 {
					t.Errorf("%s measured nothing: %v", s.StringType, g)
				}
			}
			for _, want := range []string{"accelerometer", "gyroscope", "magnetic_field", "light", "proximity"} {
				missing := strings.Contains(strings.Join(d.About, " "), "no "+map[string]string{"magnetic_field": "compass"}[want]+strings.TrimPrefix(want, "magnetic_field")) // the phone has none, and its file says so
				if (got["android.sensor."+want] == nil) != missing {
					t.Errorf("%s: %v", want, got["android.sensor."+want])
				}
			}
		})
	}
}

// What a sensor measures can be said: for one in the device, or for all as time goes by.
func TestSensorReadings(t *testing.T) {
	d, err := KnownDevice("motorola-edge-50-pro")
	if err != nil {
		t.Fatal(err)
	}
	for i := range d.Sensors {
		if d.Sensors[i].Type == 5 {
			d.Sensors[i].Reading = []float32{12.5}
		}
	}
	var times []time.Duration
	e := bootNDK(t, "ndk.so", func(c *Config) {
		c.Device = d
		c.SensorReading = func(s *Sensor, at time.Duration) []float32 {
			switch s.Type {
			case 19:
				return []float32{4321}
			case 4:
				times = append(times, at)
				return []float32{1, 2, 3, 4, 5, 6}
			}
			return nil
		}
	})
	got := deviceSensors(t, e)
	for name, want := range map[string]string{"android.sensor.light": "12.5000 0.0000 0.0000 0.0000 0.0000 0.0000", "android.sensor.step_counter": "4321",
		"android.sensor.gyroscope": "1.0000 2.0000 3.0000 4.0000 5.0000 6.0000"} {
		if s := strings.Join(got[name][11:], " "); s != want {
			t.Errorf("%s: %s, want %s", name, s, want)
		}
	}
	if len(times) == 0 || times[0] < defaultUptime || times[0] > defaultUptime+time.Minute {
		t.Errorf("measured at %v", times)
	}

	// Built for Android 11, an application gets the fast rates without asking.
	e = bootNDK(t, "ndk.so", func(c *Config) { c.Device, c.TargetSDK = d, 30 })
	if got := deviceSensors(t, e)["android.sensor.accelerometer"]; got[6] != "2000" {
		t.Errorf("the least delay: %s", got[6])
	}
	// One without sensors.
	generic, _ := KnownDevice(genericDevice)
	e = bootNDK(t, "ndk.so", func(c *Config) { c.Device = generic })
	if got := ndkText(t, e, "device_sensors"); got != "" {
		t.Errorf("the generic device has %s", got)
	}
}

func TestReadingsMove(t *testing.T) {
	e := bootNDK(t, "ndk.so", nil)
	list := e.sensors()
	i := slices.IndexFunc(list, func(s Sensor) bool { return s.Type == 1 })
	seen := map[float32]bool{}
	for n := range 100 {
		v := e.reading(&list[i], time.Duration(n)*5*time.Millisecond)
		if len(v) != 3 || math.Abs(float64(v[2]-9.79)) > 0.0048+1e-6 {
			t.Fatalf("%v", v)
		}
		seen[v[2]] = true
	}
	if len(seen) != 5 {
		t.Errorf("%d values, want 5", len(seen))
	}
}

func TestConfigurationOfTheDevice(t *testing.T) {
	want := either(
		dvm.Configuration{Density: 420, SDK: 23, WidthDp: 411, HeightDp: 659, SmallestDp: 411, Width: 1080, Height: 1920, Orientation: 1, Touchscreen: 3, Keyboard: 1, Navigation: 1, KeysHidden: 3, ScreenSize: 2, Long: 1, Round: 1, Type: 1, Night: 1},
		dvm.Configuration{Density: 450, SDK: int32(defaultAPI), WidthDp: 433, HeightDp: 892, SmallestDp: 433, Width: 1220, Height: 2712, Orientation: 1, Touchscreen: 3, Keyboard: 1, Navigation: 1, KeysHidden: 3, ScreenSize: 2, Long: 2, Round: 1, Type: 1, Night: 1})
	e := bootNDK(t, "ndk.so", nil)
	if c := e.configuration(); c != want {
		t.Errorf("%+v\nwant %+v", c, want)
	}
	e = bootNDK(t, "ndk.so", func(c *Config) {
		c.Properties = map[string]string{"gsm.sim.operator.numeric": "72405", "ro.sf.lcd_density": "240", "persist.sys.locale": "pt-BR"}
	})
	c := e.configuration()
	if c.MCC != 724 || c.MNC != 5 || c.Density != 240 || c.ScreenSize != either[int32](4, 4) {
		t.Errorf("%+v", c)
	}
	for _, lib := range []string{"ndk.so", "ndk-arm32.so"} { // through the library
		e := bootNDK(t, lib, func(c *Config) {
			c.Properties = map[string]string{"persist.sys.locale": "pt-BR", "gsm.sim.operator.numeric": "724299"}
		})
		conf, err := e.CallSymbol("AConfiguration_new")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.CallSymbol("AConfiguration_fromAssetManager", conf, 0); err != nil {
			t.Fatal(err)
		}
		c := e.configuration()
		for name, want := range map[string]int32{"Mcc": 724, "Mnc": 299, "Orientation": 1, "Touchscreen": 3, "Density": c.Density, "Keyboard": 1, "Navigation": 1, "KeysHidden": 3, "NavHidden": 0,
			"SdkVersion": c.SDK, "ScreenSize": 2, "ScreenLong": c.Long, "ScreenRound": 1, "UiModeType": 1, "UiModeNight": 1, "ScreenWidthDp": c.WidthDp, "ScreenHeightDp": c.HeightDp,
			"SmallestScreenWidthDp": c.SmallestDp, "LayoutDirection": 1, "GrammaticalGender": 0} {
			if got, err := e.CallSymbol("AConfiguration_get"+name, conf); err != nil || int32(got) != want {
				t.Errorf("%s: %s = %d, %v, want %d", lib, name, int32(got), err, want)
			}
		}
		none, _ := e.CallSymbol("AConfiguration_new")
		if d, err := e.CallSymbol("AConfiguration_diff", conf, none); err != nil || d != 0xffff { // all but the gender
			t.Errorf("%s: differs from nothing in %#x, %v", lib, d, err)
		}
		text := e.Malloc(4)
		for name, want := range map[string]string{"Language": "pt", "Country": "BR"} {
			if _, err := e.CallSymbol("AConfiguration_get"+name, conf, text); err != nil {
				t.Fatal(err)
			}
			if b, _ := e.ReadBytes(text, 2); string(b) != want {
				t.Errorf("%s: %s = %q", lib, name, b)
			}
		}
	}
}

// Java says the same as the NDK.
func TestSensorsInJava(t *testing.T) {
	e := bootNDK(t, "ndk.so", func(c *Config) { c.Properties = map[string]string{"persist.sys.locale": "pt-BR"} })
	vm := e.VM()
	call := func(o *dvm.Object, sig string, args ...uint64) any {
		t.Helper()
		r, ok := vm.CallJava(o, sig, dvm.NewVaList(vm, args))
		if !ok {
			t.Fatalf("no answer for %s", sig)
		}
		return r
	}
	const sensor, manager = "android/hardware/Sensor->", "android/hardware/SensorManager->"
	app, name := vm.Application(), dvm.NewString(vm, "sensor")
	m := call(app, "android/content/Context->getSystemService(Ljava/lang/String;)Ljava/lang/Object;", uint64(name)).(*dvm.Object)
	list := call(m, manager+"getSensorList(I)Ljava/util/List;", uint64(math.MaxUint64)).(*dvm.Object)
	native := e.appSensors()
	if n := call(list, "java/util/List->size()I"); n != int32(len(native)) {
		t.Errorf("%v sensors, want %d", n, len(native))
	}
	for i, s := range native {
		o := call(list, "java/util/List->get(I)Ljava/lang/Object;", uint64(i)).(*dvm.Object)
		for sig, want := range map[string]any{
			"getName()Ljava/lang/String;": s.Name, "getVendor()Ljava/lang/String;": s.Vendor, "getStringType()Ljava/lang/String;": s.StringType,
			"getType()I": s.Type, "getVersion()I": s.Version, "getMaximumRange()F": s.MaxRange, "getResolution()F": s.Resolution, "getPower()F": s.Power,
			"getMinDelay()I": s.MinDelay, "getMaxDelay()I": s.MaxDelay, "getFifoMaxEventCount()I": s.FifoMax, "getFifoReservedEventCount()I": s.FifoReserved,
			"isWakeUpSensor()Z": s.WakeUp, "getReportingMode()I": int32(slices.Index(dvm.SensorModes, s.Mode)),
		} {
			got := call(o, sensor+sig)
			if text, ok := got.(*dvm.Object); ok {
				got = text.Value
			}
			if got != want {
				t.Errorf("%s: %s = %v, want %v", s.Name, sig, got, want)
			}
		}
	}
	for typ, want := range map[int32]string{1: either("BMI160 accelerometer", "icm4x6xx Accelerometer Non-wakeup"), 8: either("RPR0521 Proximity Sensor", "stk_stk3acx Proximity Sensor Wakeup"), 21: ""} {
		o := call(m, manager+"getDefaultSensor(I)Landroid/hardware/Sensor;", uint64(typ))
		if o == nil || o == (*dvm.Object)(nil) {
			if want != "" {
				t.Errorf("no default of type %d", typ)
			}
			continue
		}
		if got := call(o.(*dvm.Object), sensor+"getName()Ljava/lang/String;").(*dvm.Object).Value; got != want {
			t.Errorf("the default of type %d is %v", typ, got)
		}
	}
	first := call(list, "java/util/List->get(I)Ljava/lang/Object;", 0).(*dvm.Object)
	if got, want := call(first, sensor+"toString()Ljava/lang/String;").(*dvm.Object).Value, either(
		`{Sensor name="RPR0521 Proximity Sensor", vendor="Rohm", version=1, type=8, maxRange=5.0, resolution=1.0, power=0.0, minDelay=200000}`,
		`{Sensor name="icm4x6xx Accelerometer Non-wakeup", vendor="TDK-Invensense", version=1, type=1, maxRange=78.4532, resolution=0.0023942017, power=0.17, minDelay=5000}`); got != want {
		t.Errorf("%v\nwant %s", got, want)
	}

	res := call(app, "android/content/Context->getResources()Landroid/content/res/Resources;").(*dvm.Object)
	field := func(o *dvm.Object, sig string) any {
		t.Helper()
		v, ok := vm.JavaField(o, sig)
		if !ok {
			t.Fatalf("no field %s", sig)
		}
		return v
	}
	metrics := call(res, "android/content/res/Resources->getDisplayMetrics()Landroid/util/DisplayMetrics;").(*dvm.Object)
	for name, want := range map[string]any{"widthPixels:I": either[int32](1080, 1220), "heightPixels:I": either[int32](1731, 2509), "densityDpi:I": either[int32](420, 450), "density:F": either[float32](2.625, 2.8125)} {
		if got := field(metrics, "android/util/DisplayMetrics->"+name); got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	conf := call(res, "android/content/res/Resources->getConfiguration()Landroid/content/res/Configuration;").(*dvm.Object)
	for name, want := range map[string]int32{"densityDpi": either[int32](420, 450), "screenWidthDp": either[int32](411, 433), "screenHeightDp": either[int32](659, 892), "screenLayout": either[int32](0x152, 0x162), "uiMode": 0x11, "keyboardHidden": 1, "hardKeyboardHidden": 2, "orientation": 1} {
		if got := field(conf, "android/content/res/Configuration->"+name+":I"); got != want {
			t.Errorf("%s = %v, want %#x", name, got, want)
		}
	}
	locale := field(conf, "android/content/res/Configuration->locale:Ljava/util/Locale;").(*dvm.Object)
	if got := call(locale, "java/util/Locale->toString()Ljava/lang/String;").(*dvm.Object).Value; got != "pt_BR" {
		t.Errorf("locale %v", got)
	}
}

func TestSensorsThatWake(t *testing.T) {
	d, err := KnownDevice(genericDevice)
	if err != nil {
		t.Fatal(err)
	}
	for i, wake := range []bool{false, true, false} {
		d.Sensors = append(d.Sensors, Sensor{Name: string(rune('a' + i)), Type: []int32{8, 8, 1}[i], Handle: int32(i), Mode: "on-change", WakeUp: wake})
	}
	d.Screen = Screen{Width: 1080, Height: 1920}
	e := bootNDK(t, "ndk.so", func(c *Config) { c.Device = d })
	vm := e.VM()
	m := func() *dvm.Object {
		o, _ := vm.CallJava(vm.Application(), "android/content/Context->getSystemService(Ljava/lang/String;)Ljava/lang/Object;", dvm.NewVaList(vm, []uint64{uint64(dvm.NewString(vm, "sensor"))}))
		return o.(*dvm.Object)
	}()
	manager, err := e.CallSymbol("ASensorManager_getInstance")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		typ, wake uint64 // 2: the one of the type
		want      string
	}{{8, 2, "b"}, {8, 0, "a"}, {8, 1, "b"}, {1, 2, "c"}, {1, 1, ""}, {5, 2, ""}} {
		sig, symbol, args := "getDefaultSensor(I)", "ASensorManager_getDefaultSensor", []uint64{c.typ}
		if c.wake != 2 {
			sig, symbol, args = "getDefaultSensor(IZ)", symbol+"Ex", append(args, c.wake)
		}
		java := ""
		if o, _ := vm.CallJava(m, "android/hardware/SensorManager->"+sig+"Landroid/hardware/Sensor;", dvm.NewVaList(vm, args)); o != nil && o != (*dvm.Object)(nil) {
			java = o.(*dvm.Object).Value.(*Sensor).Name
		}
		s, err := e.CallSymbol(symbol, append([]uint64{manager}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		native := ""
		if s != 0 {
			p, _ := e.CallSymbol("ASensor_getName", s)
			native, _ = e.ReadCStr(p)
		}
		if java != c.want || native != c.want {
			t.Errorf("of type %d, wakes %d: %q and %q, want %q", c.typ, c.wake, java, native, c.want)
		}
	}
}

func TestAccuracyOfReadings(t *testing.T) {
	e := bootNDK(t, "ndk.so", nil)
	event := e.Malloc(104)
	for i, s := range e.sensors() {
		_ = e.WriteBytes(event, make([]byte, 104))
		measure(e, func(n int) uint64 { return []uint64{uint64(i), event}[n] })
		b, _ := e.ReadBytes(event+24, 16)
		if want := slices.Contains([]int32{1, 2, 3, 4, 9, 10}, s.Type); want != (b[12] == 3 && b[13] == 0) {
			t.Errorf("%s: %x", s.Name, b)
		}
	}
	// The rates that are slower than the limit of an application stay as they are.
	for _, s := range e.appSensors() {
		if s.Type == 2 && s.MinDelay != either[int32](20000, 10000) {
			t.Errorf("%s: %d", s.Name, s.MinDelay)
		}
	}
}

func TestScreenSizes(t *testing.T) {
	e := bootNDK(t, "ndk.so", func(c *Config) { c.Properties = map[string]string{"ro.sf.lcd_density": "160"} })
	for _, c := range []struct{ width, height, size, long int }{
		{320, 426, 1, 1}, {320, 469, 1, 1}, {320, 531, 2, 1}, {320, 533, 2, 2}, {411, 731, 2, 2}, {480, 640, 3, 1}, {479, 797, 2, 2}, {720, 960, 4, 1}, {719, 960, 3, 1},
	} {
		e.cfg.Device = &Device{Screen: Screen{Width: c.width, Height: c.height}}
		if got := e.configuration(); int(got.ScreenSize) != c.size || int(got.Long) != c.long {
			t.Errorf("%d x %d: size %d, long %d; want %d, %d", c.width, c.height, got.ScreenSize, got.Long, c.size, c.long)
		}
	}
}

// Events come at the rate that was asked for, within what the sensor can do.
func TestRatesOfSensors(t *testing.T) {
	want := either(
		"every 2500 and 320000 us, uneven 0, backwards 0, light 1, more than 1200\nevery 50000 and 0 us, uneven 0, backwards 0, light 0, more than 0\nevery 2500 and 0 us, uneven 0, backwards 0, light 0, more than 1200\n",
		"every 5000 and 1000000 us, uneven 0, backwards 0, light 1, more than 600\nevery 50000 and 0 us, uneven 0, backwards 0, light 0, more than 0\nevery 5000 and 0 us, uneven 0, backwards 0, light 0, more than 600\n") +
		"after 10 s: 129, up to 0 ms ago, then 0\nit is out of the looper: 0\nname: mine\n"
	for _, lib := range []string{"ndk.so", "ndk-arm32.so"} {
		if got := ndkText(t, bootNDK(t, lib, nil), "sensor_rates"); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", lib, got, want)
		}
		e := bootNDK(t, lib, func(c *Config) { c.Epoch = 0 })
		if r, err := e.CallSymbol("busy"); err != nil || int32(r) != -3 {
			t.Errorf("%s: busy = %d, %v", lib, int32(r), err)
		}
	}
}

// A program without an assets directory has the library too, whichever version runs.
func TestNDKFromTheBinary(t *testing.T) {
	for _, version := range androids {
		dir, err := unpackAssets(t.TempDir(), version)
		if err != nil {
			t.Fatal(err)
		}
		for _, lib := range []string{"ndk.so", "ndk-arm32.so"} {
			e := bootNDK(t, lib, func(c *Config) { c.API, c.AssetRoot = version.api, dir })
			if m := e.FindModule(ndkLib); m == nil || !strings.HasPrefix(m.path, dir) {
				t.Errorf("API %d, %s: %v", version.api, lib, m)
			}
			if m, err := e.LoadLibrary(e.ownLibrary(mediaLib)); err != nil || !strings.HasPrefix(m.path, dir) {
				t.Errorf("API %d, %s: %v %v", version.api, mediaLib, m, err)
			}
		}
	}
}
