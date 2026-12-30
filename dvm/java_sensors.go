package dvm

import (
	"fmt"
	"math"
	"slices"
)

// Sensor is one of the device's, as Android describes it. Times are in microseconds.
type Sensor struct {
	Name       string `json:"name"`
	Vendor     string `json:"vendor"`
	Version    int32  `json:"version,omitempty"`
	Handle     int32  `json:"handle,omitempty"`
	Type       int32  `json:"type"` // of ASENSOR_TYPE_*
	StringType string `json:"string_type"`

	MaxRange     float32 `json:"max_range,omitempty"`
	Resolution   float32 `json:"resolution,omitempty"`
	Power        float32 `json:"power,omitempty"` // mA
	MinDelay     int32   `json:"min_delay,omitempty"`
	MaxDelay     int32   `json:"max_delay,omitempty"`
	FifoReserved int32   `json:"fifo_reserved,omitempty"`
	FifoMax      int32   `json:"fifo_max,omitempty"`
	WakeUp       bool    `json:"wake_up,omitempty"`
	Mode         string  `json:"mode"` // one of SensorModes
	// Reading is what it measures, if not what one would in a phone lying on a table.
	Reading []float32 `json:"reading,omitempty"`
}

// SensorModes are the ways of reporting, by Android's number.
var SensorModes = []string{"continuous", "on-change", "one-shot", "special"}

func (*Sensor) javaKind() string { return "Sensor" }

func (s *Sensor) mode() int32 { return int32(slices.Index(SensorModes, s.Mode)) }

// wakesUp are the types whose default sensor is one that wakes the device up.
var wakesUp = map[int32]bool{8: true, 17: true, 22: true, 23: true, 24: true, 25: true, 26: true, 34: true, 36: true}

func (vm *VM) sensors() []*Object {
	if vm.host.Sensors == nil {
		return nil
	}
	if vm.sensorObjects == nil {
		for _, s := range vm.host.Sensors() {
			vm.sensorObjects = append(vm.sensorObjects, vm.object("android/hardware/Sensor", &s))
		}
	}
	return vm.sensorObjects
}

func init() {
	const S, sensor = "Ljava/lang/String;", "Landroid/hardware/Sensor;"
	of := func(o *Object) *Sensor { return o.Value.(*Sensor) }
	// The one of a type that Android gives: it goes by whether it wakes the device up.
	pick := func(wake func(c *call) bool) javaFunc {
		return func(c *call) any {
			for _, o := range c.vm.sensors() {
				if s := of(o); s.Type == int32(c.int(0)) && s.WakeUp == wake(c) {
					return o
				}
			}
			c.unknown = c.vm.host.Sensors == nil
			return nil
		}
	}
	define("SensorManager", map[string]javaFunc{
		"getDefaultSensor(I)" + sensor:  pick(func(c *call) bool { return wakesUp[int32(c.int(0))] }),
		"getDefaultSensor(IZ)" + sensor: pick(func(c *call) bool { return c.int(1) != 0 }),
		"getSensorList(I)Ljava/util/List;": func(c *call) any {
			c.unknown = c.vm.host.Sensors == nil
			const all = -1
			var list []*Object
			for _, o := range c.vm.sensors() {
				if typ := int32(c.int(0)); typ == all || typ == of(o).Type {
					list = append(list, o)
				}
			}
			return c.vm.object("java/util/Collections$UnmodifiableRandomAccessList", &List{items: list})
		},
		"getDynamicSensorList(I)Ljava/util/List;": func(c *call) any { return NewList(c.vm) },
		"isDynamicSensorDiscoverySupported()Z":    func(*call) any { return false },
	})
	get := func(f func(vm *VM, s *Sensor) any) javaFunc {
		return func(c *call) any { return f(c.vm, of(c.recv)) }
	}
	define("Sensor", map[string]javaFunc{
		"getName()" + S:                      get(func(vm *VM, s *Sensor) any { return vm.str(s.Name) }),
		"getVendor()" + S:                    get(func(vm *VM, s *Sensor) any { return vm.str(s.Vendor) }),
		"getStringType()" + S:                get(func(vm *VM, s *Sensor) any { return vm.str(s.StringType) }),
		"getVersion()I":                      get(func(_ *VM, s *Sensor) any { return s.Version }),
		"getHandle()I":                       get(func(_ *VM, s *Sensor) any { return s.Handle }),
		"getType()I":                         get(func(_ *VM, s *Sensor) any { return s.Type }),
		"getId()I":                           get(func(*VM, *Sensor) any { return int32(0) }), // as for one that is not dynamic
		"getMaximumRange()F":                 get(func(_ *VM, s *Sensor) any { return s.MaxRange }),
		"getResolution()F":                   get(func(_ *VM, s *Sensor) any { return s.Resolution }),
		"getPower()F":                        get(func(_ *VM, s *Sensor) any { return s.Power }),
		"getMinDelay()I":                     get(func(_ *VM, s *Sensor) any { return s.MinDelay }),
		"getMaxDelay()I":                     get(func(_ *VM, s *Sensor) any { return s.MaxDelay }),
		"getFifoReservedEventCount()I":       get(func(_ *VM, s *Sensor) any { return s.FifoReserved }),
		"getFifoMaxEventCount()I":            get(func(_ *VM, s *Sensor) any { return s.FifoMax }),
		"getReportingMode()I":                get(func(_ *VM, s *Sensor) any { return s.mode() }),
		"isWakeUpSensor()Z":                  get(func(_ *VM, s *Sensor) any { return s.WakeUp }),
		"isDynamicSensor()Z":                 get(func(*VM, *Sensor) any { return false }),
		"isAdditionalInfoSupported()Z":       get(func(*VM, *Sensor) any { return false }),
		"isDirectChannelTypeSupported(I)Z":   get(func(*VM, *Sensor) any { return false }),
		"getHighestDirectReportRateLevel()I": get(func(*VM, *Sensor) any { return int32(0) }),
		"toString()" + S: get(func(vm *VM, s *Sensor) any {
			f := func(v float32) string { return javaFloat(float64(v), 32) }
			return vm.str(fmt.Sprintf(`{Sensor name="%s", vendor="%s", version=%d, type=%d, maxRange=%s, resolution=%s, power=%s, minDelay=%d}`,
				s.Name, s.Vendor, s.Version, s.Type, f(s.MaxRange), f(s.Resolution), f(s.Power), s.MinDelay))
		}),
	})
	define("Resources", map[string]javaFunc{
		"getDisplayMetrics()Landroid/util/DisplayMetrics;": func(c *call) any {
			return c.vm.object("android/util/DisplayMetrics", displayMetrics{})
		},
		"getConfiguration()Landroid/content/res/Configuration;": func(c *call) any {
			return c.vm.object("android/content/res/Configuration", configuration{})
		},
	})
	methods["Context.getResources()Landroid/content/res/Resources;"] = func(c *call) any {
		c.unknown = c.vm.host.Configuration == nil
		return c.vm.object("android/content/res/Resources", android("Resources"))
	}
	statics["android/content/res/Resources->getSystem()Landroid/content/res/Resources;"] = methods["Context.getResources()Landroid/content/res/Resources;"]
}

// Configuration is how the device is set, with Android's numbers (ACONFIGURATION_*).
// Sizes in dp do not count the bars of the system, and those in pixels are the screen's.
type Configuration struct {
	MCC, MNC, Density, SDK                           int32
	WidthDp, HeightDp, SmallestDp                    int32
	Width, Height                                    int32
	Orientation, Touchscreen, Keyboard, Navigation   int32
	KeysHidden, ScreenSize, Long, Round, Type, Night int32
}

type displayMetrics struct{}

func (displayMetrics) javaKind() string { return "DisplayMetrics" }

func (displayMetrics) javaField(vm *VM, name, _ string) (any, bool) {
	if vm.host.Configuration == nil {
		return nil, false
	}
	c := vm.host.Configuration()
	scale := float32(c.Density) * (1.0 / 160)
	switch name {
	case "widthPixels":
		return c.Width, true
	case "density", "scaledDensity":
		return scale, true
	case "densityDpi":
		return c.Density, true
	case "heightPixels": // what an application has: without the bars
		return c.Height - int32(math.Round(float64(float32(int32(float32(c.Height)/scale)-c.HeightDp)*scale))), true
	}
	return nil, false // the true size of a pixel
}

type configuration struct{}

func (configuration) javaKind() string { return "Configuration" }

func (configuration) javaField(vm *VM, name, _ string) (any, bool) {
	if vm.host.Configuration == nil {
		return nil, false
	}
	c := vm.host.Configuration()
	switch name {
	case "locale":
		return vm.object("java/util/Locale", vm.locale()), true
	case "fontScale":
		return float32(1), true
	case "mcc":
		return c.MCC, true
	case "mnc":
		return c.MNC, true
	case "densityDpi":
		return c.Density, true
	case "orientation":
		return c.Orientation, true
	case "touchscreen":
		return c.Touchscreen, true
	case "keyboard":
		return c.Keyboard, true
	case "navigation":
		return c.Navigation, true
	case "keyboardHidden":
		return int32(1), true
	case "hardKeyboardHidden", "navigationHidden":
		return int32(2), true
	case "screenWidthDp":
		return c.WidthDp, true
	case "screenHeightDp":
		return c.HeightDp, true
	case "smallestScreenWidthDp":
		return c.SmallestDp, true
	case "screenLayout": // size, long, left to right, and round
		return c.ScreenSize | c.Long<<4 | 1<<6 | c.Round<<8, true
	case "uiMode":
		return c.Type | c.Night<<4, true
	}
	return nil, false
}
