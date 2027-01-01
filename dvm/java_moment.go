package dvm

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Battery is the state of the device's battery, for BatteryManager and for the intent that
// tells of it.
type Battery struct {
	Level       int32 // in %
	Plugged     bool  // into a charger
	USB         bool  // that charger is a computer
	Full        bool
	Voltage     int32  // in mV
	Temperature int32  // in tenths of a degree Celsius
	Current     int32  // in µA: what goes in, or, below 0, out
	Average     int32  // that of the last minute
	Charge      int32  // what is in it, in µAh
	Technology  string // such as "Li-ion"
}

// status is one of BatteryManager.BATTERY_STATUS_*.
func (b Battery) status() int32 {
	switch {
	case b.Full:
		return 5
	case b.Plugged:
		return 2
	}
	return 3
}

const batteryChanged = "android.intent.action.BATTERY_CHANGED"

// extras are those of the intent, as Android's BatteryService puts them in.
func (b Battery) extras(vm *VM) map[string]any {
	plugged := int32(0)
	if b.Plugged {
		plugged = 1 // to the mains
		if b.USB {
			plugged = 2
		}
	}
	low := !b.Plugged && b.Level <= 15
	extras := map[string]any{"status": b.status(), "health": int32(2), "present": true, "level": b.Level, "scale": int32(100), "plugged": plugged,
		"voltage": b.Voltage, "temperature": b.Temperature, "technology": vm.str(b.Technology), "battery_low": low, "invalid_charger": int32(0),
		"max_charging_current": int32(0), "max_charging_voltage": int32(0), "charge_counter": b.Charge}
	if b.Plugged {
		extras["max_charging_current"], extras["max_charging_voltage"] = int32(3000000), int32(5000000)
		if b.USB {
			extras["max_charging_current"] = int32(500000)
		}
	}
	return extras
}

// Intent and Bundle are what they carry by name, with the values that a javaFunc returns;
// texts are objects.
type (
	Intent struct {
		Action string
		Extras map[string]any

		categories []string
		target     string // the application that it is for
	}
	intentFilter struct{ actions []string }
	extrasBundle map[string]any
	memoryInfo   struct{ total, available, threshold int64 }
)

// A snapshot keeps them as they were: what a call adds later is not in it.
func (in *Intent) cloneWith(cloner) any {
	x := *in
	x.categories = slices.Clone(in.categories)
	return &x
}
func (f *intentFilter) cloneWith(cloner) any { return &intentFilter{slices.Clone(f.actions)} }

func (*Intent) javaKind() string       { return "Intent" }
func (*intentFilter) javaKind() string { return "IntentFilter" }
func (extrasBundle) javaKind() string  { return "Extras" }
func (*memoryInfo) javaKind() string   { return "MemoryInfo" }

func (m *memoryInfo) javaField(vm *VM, name, _ string) (any, bool) {
	switch name {
	case "totalMem":
		return m.total, true
	case "advertisedMem": // as it is sold: a whole number of GB
		if vm.app.api < 34 {
			return nil, false
		}
		if m.total == 0 {
			return int64(0), true
		}
		return (m.total>>30/2 + 1) * 2e9, true
	case "availMem":
		return m.available, true
	case "threshold":
		return m.threshold, true
	case "lowMemory":
		return m.total != 0 && m.available < m.threshold, true
	}
	return nil, false
}

func init() {
	const (
		S      = "Ljava/lang/String;"
		intent = "Landroid/content/Intent;"
		filter = "Landroid/content/IntentFilter;"
		bundle = "Landroid/os/Bundle;"
	)
	// Those that carry values by name.
	carried := func(c *call) map[string]any {
		if i, ok := c.recv.Value.(*Intent); ok {
			return i.Extras
		}
		return c.recv.Value.(extrasBundle)
	}
	for kind, m := range map[string]struct{ prefix, suffix string }{"Intent": {"get", "Extra"}, "Extras": {"get", ""}} {
		has := "containsKey"
		if kind == "Intent" {
			has = "hasExtra"
		}
		integer := func(c *call) any {
			if v, ok := carried(c)[c.str(0)].(int32); ok {
				return v
			}
			return int32(c.int(1))
		}
		long := func(c *call) any {
			if v, ok := carried(c)[c.str(0)].(int64); ok {
				return v
			}
			return c.args.GetLongArg(1)
		}
		boolean := func(c *call) any {
			if v, ok := carried(c)[c.str(0)].(bool); ok {
				return v
			}
			return c.int(1) != 0
		}
		text := func(c *call) any {
			if o, ok := carried(c)[c.str(0)].(*Object); ok {
				return o
			}
			return nil
		}
		define(kind, map[string]javaFunc{
			has + "(" + S + ")Z":                               func(c *call) any { _, ok := carried(c)[c.str(0)]; return ok },
			m.prefix + "Int" + m.suffix + "(" + S + "I)I":      integer,
			m.prefix + "Long" + m.suffix + "(" + S + "J)J":     long,
			m.prefix + "Boolean" + m.suffix + "(" + S + "Z)Z":  boolean,
			m.prefix + "String" + m.suffix + "(" + S + ")" + S: text,
		})
	}
	define("Extras", map[string]javaFunc{
		"getInt(" + S + ")I":     func(c *call) any { v, _ := carried(c)[c.str(0)].(int32); return v },
		"getLong(" + S + ")J":    func(c *call) any { v, _ := carried(c)[c.str(0)].(int64); return v },
		"getBoolean(" + S + ")Z": func(c *call) any { v, _ := carried(c)[c.str(0)].(bool); return v },
		"size()I":                func(c *call) any { return int32(len(carried(c))) },
		"isEmpty()Z":             func(c *call) any { return len(carried(c)) == 0 },
	})
	define("Intent", map[string]javaFunc{
		"getAction()" + S:      func(c *call) any { return c.vm.str(c.recv.Value.(*Intent).Action) },
		"getExtras()" + bundle: func(c *call) any { return c.vm.object("android/os/Bundle", extrasBundle(carried(c))) },
	})

	// The only thing asked of a filter here is for which actions it is.
	statics["android/content/IntentFilter-><init>("+S+")V"] = func(c *call) any { return &intentFilter{[]string{c.str(0)}} }
	statics["android/content/IntentFilter-><init>()V"] = func(*call) any { return &intentFilter{} }
	of := func(c *call) *intentFilter { return c.recv.Value.(*intentFilter) }
	define("IntentFilter", map[string]javaFunc{
		"addAction(" + S + ")V": func(c *call) any { of(c).actions = append(of(c).actions, c.str(0)); return nil },
		"countActions()I":       func(c *call) any { return int32(len(of(c).actions)) },
		"hasAction(" + S + ")Z": func(c *call) any { return hasText(of(c).actions, c.str(0)) },
		"getAction(I)" + S: func(c *call) any {
			if i := c.int(0); i >= 0 && i < len(of(c).actions) {
				return c.vm.str(of(c).actions[i])
			}
			c.unknown = true
			return nil
		},
	})
	// That of the battery is told at once to whoever registers for it. Nothing else is, nor
	// is anybody called later, so a receiver is for the handler to know of.
	register := func(c *call) any {
		o := c.args.GetObjectArg(1)
		if o == nil {
			c.unknown = true
			return nil
		}
		f, ok := o.Value.(*intentFilter)
		if !ok || c.args.GetObjectArg(0) != nil && !hasText(f.actions, batteryChanged) {
			c.unknown = true
			return nil
		}
		if hasText(f.actions, batteryChanged) && c.vm.host.Battery != nil {
			return c.vm.object("android/content/Intent", &Intent{Action: batteryChanged, Extras: c.vm.host.Battery().extras(c.vm)})
		}
		return nil
	}
	const receiver = "Landroid/content/BroadcastReceiver;"
	define("Context", map[string]javaFunc{
		"registerReceiver(" + receiver + filter + ")" + intent:                          register,
		"registerReceiver(" + receiver + filter + "I)" + intent:                         register,
		"registerReceiver(" + receiver + filter + S + "Landroid/os/Handler;)" + intent:  register,
		"registerReceiver(" + receiver + filter + S + "Landroid/os/Handler;I)" + intent: register,
	})

	// What a phone does not measure is the lowest number there is, since Android 9.
	property := func(c *call) (int64, bool) {
		if c.vm.host.Battery == nil {
			c.unknown = true
			return 0, false
		}
		b := c.vm.host.Battery()
		switch c.int(0) {
		case 1:
			return int64(b.Charge), true
		case 2:
			return int64(b.Current), true
		case 3:
			return int64(b.Average), true
		case 4:
			return int64(b.Level), true
		case 6:
			return int64(b.status()), true
		}
		return 0, false
	}
	define("BatteryManager", map[string]javaFunc{
		"getIntProperty(I)I": func(c *call) any {
			v, ok := property(c)
			if !ok && !c.unknown && (c.vm.app.TargetSDK == 0 || c.vm.app.TargetSDK >= 28) {
				return int32(math.MinInt32)
			}
			return int32(v)
		},
		"getLongProperty(I)J": func(c *call) any {
			v, ok := property(c)
			if !ok && !c.unknown {
				return int64(math.MinInt64)
			}
			return v
		},
		"isCharging()Z": func(c *call) any {
			c.unknown = c.vm.host.Battery == nil
			return !c.unknown && c.vm.host.Battery().Plugged
		},
		"computeChargeTimeRemaining()J": func(c *call) any {
			if c.unknown = c.vm.host.Battery == nil; c.unknown {
				return int64(0)
			}
			b := c.vm.host.Battery()
			if !b.Plugged || b.Full || b.Average <= 0 || b.Level <= 0 {
				return int64(-1)
			}
			left := float64(b.Charge)/float64(b.Level)*100 - float64(b.Charge)
			return int64(left / float64(b.Average) * float64(time.Hour/time.Millisecond))
		},
	})
	power := map[string]javaFunc{
		"getCurrentThermalStatus()I": func(c *call) any {
			if c.unknown = c.vm.host.ThermalStatus == nil; c.unknown {
				return int32(0)
			}
			return c.vm.host.ThermalStatus()
		},
		"getThermalHeadroom(I)F": func(c *call) any {
			if c.unknown = c.vm.host.Headroom == nil; c.unknown {
				return float32(0)
			}
			if s := c.int(0); s >= 0 && s <= 60 {
				return c.vm.host.Headroom(time.Duration(s) * time.Second)
			}
			return float32(math.NaN())
		},
	}
	for name, answer := range map[string]bool{"isInteractive": true, "isScreenOn": true, "isPowerSaveMode": false, "isDeviceIdleMode": false, "isDeviceLightIdleMode": false} {
		power[name+"()Z"] = func(*call) any { return answer }
	}
	define("PowerManager", power)

	statics["android/app/ActivityManager$MemoryInfo-><init>()V"] = func(*call) any { return &memoryInfo{} }
	class := func(name, usual string) javaFunc { // the heap that a property gives, in MB
		return func(c *call) any {
			n, _ := strconv.Atoi(strings.TrimSuffix(c.vm.property(name, usual), "m"))
			return int32(n)
		}
	}
	define("ActivityManager", map[string]javaFunc{
		"getMemoryInfo(Landroid/app/ActivityManager$MemoryInfo;)V": func(c *call) any {
			o := c.args.GetObjectArg(0)
			if o == nil || c.vm.host.RAM == nil {
				c.unknown = true
				return nil
			}
			m, ok := o.Value.(*memoryInfo)
			if !ok {
				c.unknown = true
				return nil
			}
			m.total, m.available, m.threshold = c.vm.host.RAM()
			return nil
		},
		"getMemoryClass()I":      class("dalvik.vm.heapgrowthlimit", "192m"),
		"getLargeMemoryClass()I": class("dalvik.vm.heapsize", "512m"),
		"isLowRamDevice()Z":      func(c *call) any { return c.vm.property("ro.config.low_ram", "false") == "true" },
	})
}

func hasText(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
