package emulator

import (
	"cmp"
	"encoding/binary"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/suelsilva/gonidbg/assets"
	"github.com/suelsilva/gonidbg/dvm"
)

// The sensors and the screen of the device, for the NDK (assets/ndk/android.c) and for
// Java (dvm/java_sensors.go).

// Sensor is one of the device's.
type Sensor = dvm.Sensor

// Screen is that of a device, held upright.
type Screen struct {
	Width  int `json:"width"` // in pixels
	Height int `json:"height"`
	// Bars is how much of the height the system keeps for itself, in dp.
	Bars int `json:"bars_dp"`
}

// nexus5X are the sensors of the device that Android 6 is, from its source: the file
// sensorhal/sensorlist.cpp of device/lge/bullhead, which was only published with
// Android 7.
var nexus5X = sync.OnceValues(func() ([]Sensor, error) {
	b, err := assets.Sensors.ReadFile("sensors/nexus-5x.json")
	if err != nil {
		return nil, err
	}
	var list []Sensor
	return list, json.Unmarshal(b, &list)
})

func (e *Emulator) sensors() []Sensor {
	if d := e.cfg.Device; d != nil {
		return d.Sensors
	}
	list, _ := nexus5X()
	return list
}

func (e *Emulator) screen() Screen {
	if d := e.cfg.Device; d != nil && d.Screen.Width != 0 {
		return d.Screen
	}
	return Screen{1080, 1920, 72} // the Nexus 5X's
}

// appSensors are the sensors as an application sees them. Since Android 12 it needs a
// permission for the fast rates of those that could be used to listen.
func (e *Emulator) appSensors() []Sensor {
	list := slices.Clone(e.sensors())
	target := cmp.Or(int(e.vm.App().TargetSDK), e.android.api)
	if e.android.api < 31 || target < 31 {
		return list
	}
	const fastest = 5000
	for i := range list {
		switch list[i].Type {
		case 1, 2, 4, 14, 16, 35:
			list[i].MinDelay = max(list[i].MinDelay, fastest)
		}
	}
	return list
}

// listSensors is int __gonidbg_sensors(ASensor* out, int max).
func listSensors(e *Emulator, arg func(int) uint64) uint64 {
	list := e.appSensors()
	list = list[:min(len(list), max(0, int(int32(arg(1)))))]
	var b []byte
	for i := range list {
		s := &list[i]
		for _, text := range []string{s.Name, s.Vendor, s.StringType} {
			b = e.abi.appendPointer(b, e.internDlStr(text))
		}
		flags := int32(slices.Index(dvm.SensorModes, s.Mode)) << 1
		if s.WakeUp {
			flags |= 1
		}
		for _, v := range []int32{s.Handle, s.Type, s.MinDelay, s.MaxDelay, s.FifoMax, s.FifoReserved, flags, int32(math.Float32bits(s.Resolution))} {
			b = binary.LittleEndian.AppendUint32(b, uint32(v))
		}
	}
	if e.be.MemWrite(arg(0), b) != nil {
		return 0
	}
	return uint64(len(list))
}

// measure is void __gonidbg_measure(int index, ASensorEvent* event).
func measure(e *Emulator, arg func(int) uint64) uint64 {
	const timestamp, data = 16, 24
	list, i := e.sensors(), int(int32(arg(0)))
	at, err := e.ReadU64(arg(1) + timestamp)
	if err != nil || i < 0 || i >= len(list) {
		return 0
	}
	s := &list[i]
	var b []byte
	values := e.reading(s, time.Duration(at))
	if s.Type == 19 && len(values) > 0 { // the step counter is a whole number
		b = binary.LittleEndian.AppendUint64(b, uint64(values[0]))
		values = nil
	}
	for _, v := range values[:min(len(values), 16)] {
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(v))
	}
	switch s.Type {
	case 1, 2, 3, 4, 9, 10:
		if len(values) == 3 {
			b = append(b, 3) // SENSOR_STATUS_ACCURACY_HIGH
		}
	}
	_ = e.be.MemWrite(arg(1)+data, b)
	return 0
}

// sensorClock is void __gonidbg_clock(int64_t* ns).
func sensorClock(e *Emulator, arg func(int) uint64) uint64 {
	_ = e.WriteU64(arg(0), uint64(e.kctx.TimerClock()))
	return 0
}

// atRest is what each type measures in a phone lying on a table, its top to the north,
// near the sea in the south of Brazil.
var atRest = map[int32][]float32{
	1: {0.05, 0.12, 9.79}, 35: {0.06, 0.1, 9.81, 0.01, -0.02, 0.02},
	2: {-6, 16.5, 14}, 14: {-3, 20.5, 5, 3, 4, -9},
	4: {0, 0, 0}, 16: {0.002, -0.004, 0.001, 0.002, -0.004, 0.001},
	3: {0, -0.7, 0.3}, 9: {0.05, 0.12, 9.8058}, 10: {0, 0, 0},
	11: {0.0061, -0.0026, 0, 0.99998, 0.17}, 20: {0.0061, -0.0026, 0, 0.99998, 0.35}, 15: {0.0061, -0.0026, 0, 0.99998},
	5: {180}, 6: {1015.2}, 19: {0}, 27: {0}, 0x10000: {29.5},
}

// reading is what s measures at a time. What is felt by a real part is never quite the
// same twice: it moves by a step of its resolution.
func (e *Emulator) reading(s *Sensor, at time.Duration) []float32 {
	if e.cfg.SensorReading != nil {
		if v := e.cfg.SensorReading(s, at); v != nil {
			return v
		}
	}
	if s.Reading != nil {
		return s.Reading
	}
	values := slices.Clone(atRest[s.Type])
	switch s.Type {
	case 8: // nothing near
		return []float32{s.MaxRange}
	case 5: // that of a room, with clouds going by
		step := max(s.Resolution, 1)
		values[0] = step * float32(math.Round(float64(values[0]/step)*(1+0.16*e.moment().drift("light", 90*time.Second))))
	case 0x10000:
		m := e.moment()
		m.at = m.at.In(e.timeZone())
		values[0] = float32(math.Round(m.warmth()*10) / 10)
	case 1, 2, 4, 6, 14, 16, 35:
		h := uint64(at) ^ uint64(s.Handle)<<56
		for i := range values[:min(len(values), 3)] {
			h = (h ^ h>>31) * 0x9e3779b97f4a7c15
			values[i] += float32(int(h>>60)%5-2) * s.Resolution
		}
	}
	return values
}

// configuration is how the device is set.
func (e *Emulator) configuration() dvm.Configuration {
	s := e.screen()
	density := 420
	if v, ok := e.GetProperty("ro.sf.lcd_density"); ok {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			density = n
		}
	}
	dp := func(pixels int) int32 { return int32(pixels * 160 / density) }
	c := dvm.Configuration{
		Density: int32(density), SDK: int32(e.android.api), Width: int32(s.Width), Height: int32(s.Height),
		WidthDp: dp(s.Width), HeightDp: dp(s.Height) - int32(s.Bars), SmallestDp: dp(s.Width),
		// Upright, for fingers, without keys but for those on the screen, by day.
		Orientation: 1, Touchscreen: 3, Keyboard: 1, Navigation: 1, KeysHidden: 3, Round: 1, Type: 1, Night: 1, Long: 1,
	}
	if e.owner != nil && e.owner.Settings["secure/ui_night_mode"] == "2" {
		c.Night = 2
	}
	switch long, short := c.HeightDp, c.WidthDp; { // Android's Configuration.reduceScreenLayout
	case long >= 960 && short >= 720:
		c.ScreenSize = 4
	case long >= 640 && short >= 480:
		c.ScreenSize = 3
	case long >= 470:
		c.ScreenSize = 2
	default:
		c.ScreenSize = 1
	}
	if c.HeightDp*3/5 >= c.WidthDp-1 {
		c.Long = 2
	}
	v, _ := e.GetProperty("gsm.sim.operator.numeric")
	if v, _, _ = strings.Cut(v, ","); len(v) >= 5 { // of the first SIM
		mcc, _ := strconv.Atoi(v[:3])
		mnc, _ := strconv.Atoi(v[3:min(len(v), 6)])
		c.MCC, c.MNC = int32(mcc), int32(mnc)
	}
	return c
}

// fillConfiguration is void __gonidbg_configuration(AConfiguration* out).
func fillConfiguration(e *Emulator, arg func(int) uint64) uint64 {
	c := e.configuration()
	const leftToRight = 1
	var b []byte
	for _, v := range []int32{c.MCC, c.MNC, c.Orientation, c.Touchscreen, c.Density, c.Keyboard, c.Navigation, c.KeysHidden, 0, c.SDK,
		c.ScreenSize, c.Long, c.Round, c.Type, c.Night, c.WidthDp, c.HeightDp, c.SmallestDp, leftToRight, 0} {
		b = binary.LittleEndian.AppendUint32(b, uint32(v))
	}
	language, country := e.vm.Locale()
	b = append(b, append([]byte(language), 0, 0)[:2]...)
	b = append(b, append([]byte(country), 0, 0)[:2]...)
	_ = e.be.MemWrite(arg(0), b)
	return 0
}
