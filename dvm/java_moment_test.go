package dvm

import (
	"math"
	"testing"
	"time"
)

// What Java is told of the battery, of how warm the phone is and of its memory.
func TestMoment(t *testing.T) {
	const (
		ctxClass, BM, PM, AM = "android/content/Context->", "android/os/BatteryManager->", "android/os/PowerManager->", "android/app/ActivityManager->"
		IF, IN, BU           = "android/content/IntentFilter->", "android/content/Intent->", "android/os/Bundle->"
		register             = ctxClass + "registerReceiver(Landroid/content/BroadcastReceiver;Landroid/content/IntentFilter;)Landroid/content/Intent;"
	)
	j := java{t, NewVM()}
	b := Battery{Level: 63, Voltage: 3912, Temperature: 291, Current: -412000, Average: -390000, Charge: 3150000, Technology: "Li-ion"}
	props := map[string]string{"dalvik.vm.heapgrowthlimit": "256m", "dalvik.vm.heapsize": "512m"}
	j.vm.SetHost(Host{API: 34, Battery: func() Battery { return b }, RAM: func() (int64, int64, int64) { return 7982 << 20, 3100 << 20, 216 << 20 },
		ThermalStatus: func() int32 { return 1 }, Headroom: func(ahead time.Duration) float32 { return 0.5 + float32(ahead.Seconds())/100 },
		Property: func(n string) (string, bool) { v, ok := props[n]; return v, ok }})
	ctx := j.vm.Application()
	service := func(name string) *Object {
		return j.call(ctx, ctxClass+"getSystemService("+tS+")Ljava/lang/Object;", name).(*Object)
	}
	is := func(o *Object, sig string, want any, args ...any) {
		t.Helper()
		if got := j.call(o, sig, args...); got != want {
			t.Errorf("%s of %v: %v, want %v", sig, args, got, want)
		}
	}
	battery := service("batterymanager")
	const property = BM + "getIntProperty(I)I"
	for id, want := range map[int]int32{1: 3150000, 2: -412000, 3: -390000, 4: 63, 5: math.MinInt32, 6: 3} {
		is(battery, property, want, id)
	}
	is(battery, BM+"getLongProperty(I)J", int64(math.MinInt64), 5)
	is(battery, BM+"getLongProperty(I)J", int64(3150000), 1)
	is(battery, BM+"isCharging()Z", false)
	is(battery, BM+"computeChargeTimeRemaining()J", int64(-1))

	filter := j.make("android/content/IntentFilter", "("+tS+")V", "android.intent.action.BATTERY_CHANGED")
	is(filter, IF+"hasAction("+tS+")Z", true, "android.intent.action.BATTERY_CHANGED")
	intent := j.call(ctx, register, nil, filter).(*Object)
	const integer = IN + "getIntExtra(" + tS + "I)I"
	for name, want := range map[string]int32{"level": 63, "scale": 100, "status": 3, "health": 2, "plugged": 0, "voltage": 3912, "temperature": 291, "charge_counter": 3150000, "nothing": -7} {
		is(intent, integer, want, name, -7)
	}
	is(intent, IN+"getBooleanExtra("+tS+"Z)Z", true, "present", 0)
	if s := j.show(j.call(intent, IN+"getStringExtra("+tS+")"+tS, "technology")); s != "Li-ion" {
		t.Error(s)
	}
	extras := j.call(intent, IN+"getExtras()Landroid/os/Bundle;").(*Object)
	is(extras, BU+"getInt("+tS+")I", int32(63), "level")
	is(extras, BU+"containsKey("+tS+")Z", false, "nothing")
	// One that is not told to who asks, and somebody to be called later.
	other := j.make("android/content/IntentFilter", "("+tS+")V", "android.intent.action.SCREEN_ON")
	if o, _ := j.call(ctx, register, nil, other).(*Object); o != nil {
		t.Error(o)
	}

	b = Battery{Level: 40, Plugged: true, Current: 2500000, Average: 2500000, Charge: 2000000}
	is(battery, property, int32(2), 6)
	is(battery, BM+"isCharging()Z", true)
	is(battery, BM+"computeChargeTimeRemaining()J", int64(1.2*3600*1000)) // 3000 mAh at 2500 mA
	is(intent, integer, int32(63), "level", 0)                            // what it was when it was told

	power := service("power")
	is(power, PM+"getCurrentThermalStatus()I", int32(1))
	is(power, PM+"getThermalHeadroom(I)F", float32(0.6), 10)
	is(power, PM+"isInteractive()Z", true)
	is(power, PM+"isPowerSaveMode()Z", false)
	activity := service("activity")
	info := j.make("android/app/ActivityManager$MemoryInfo", "()V")
	j.call(activity, AM+"getMemoryInfo(Landroid/app/ActivityManager$MemoryInfo;)V", info)
	for name, want := range map[string]any{"totalMem:J": int64(7982 << 20), "availMem:J": int64(3100 << 20), "threshold:J": int64(216 << 20), "lowMemory:Z": false, "advertisedMem:J": int64(8e9)} {
		if v, ok := j.vm.JavaField(info, "android/app/ActivityManager$MemoryInfo->"+name); !ok || v != want {
			t.Errorf("%s: %v, %v, want %v", name, v, ok, want)
		}
	}
	is(activity, AM+"getMemoryClass()I", int32(256))
	is(activity, AM+"getLargeMemoryClass()I", int32(512))
}
