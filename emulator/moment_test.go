package emulator

import (
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
)

func atMoment(t *testing.T, name string, at time.Time) *Emulator {
	t.Helper()
	d, err := KnownDevice(name)
	if err != nil {
		t.Fatal(err)
	}
	e, err := New(Config{Device: d, Epoch: at.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e
}

// The battery of three days, minute by minute: nothing jumps, and all that is said of it
// goes together.
func TestBatteryOfADay(t *testing.T) {
	zone := time.FixedZone("BRT", -3*3600)
	for seed := range uint64(12) {
		const capacity = 5000.0
		from := time.Date(2026, 3, 10, 0, 0, 0, 0, zone)
		last, was := moment{from, seed}.charge()
		lowest, highest := 1.0, 0.0
		var hours [2]float64
		for i := 1; i < 3*24*60; i++ {
			m := moment{from.Add(time.Duration(i) * time.Minute), seed}
			level, plugged := m.charge()
			if level < 0 || level > 1 || math.Abs(level-last) > 0.012 {
				t.Fatalf("%d, %s: from %.4f to %.4f", seed, m.at, last, level)
			}
			if plugged == was && (plugged && level < last-1e-9 || !plugged && level > last+1e-9) {
				t.Fatalf("%d, %s: plugged in %v, and from %.4f to %.4f", seed, m.at, plugged, last, level)
			}
			mA := m.current(capacity)
			if !plugged && mA >= 0 || plugged && mA < 0 {
				t.Fatalf("%d, %s: plugged in %v, and %.0f mA", seed, m.at, plugged, mA)
			}
			if w := m.warmth(); w < 22 || w > 41 {
				t.Fatalf("%d, %s: %.1f degrees", seed, m.at, w)
			}
			lowest, highest = min(lowest, level), max(highest, level)
			if plugged {
				hours[1]++
			} else {
				hours[0]++
			}
			last, was = level, plugged
		}
		if highest != 1 || lowest < 0.15 || lowest > 0.5 || hours[0] < 1.3*hours[1] {
			t.Errorf("%d: from %.2f to %.2f, %v minutes", seed, lowest, highest, hours)
		}
	}
	// What goes out by the current is what is missing from the charge.
	m := moment{time.Date(2026, 3, 10, 12, 0, 0, 0, zone), 5}
	before, _ := m.charge()
	sum := 0.0
	for i := range 1800 {
		sum += m.later(time.Duration(i)*4*time.Second).current(5000) * 4 / 3600
	}
	after, _ := m.later(2 * time.Hour).charge()
	if gone := (after - before) * 5000; math.Abs(gone-sum) > 0.08*math.Abs(gone) {
		t.Errorf("%.0f mAh by the charge, %.0f by the current", gone, sum)
	}
}

// Every way of asking gives the same, at one moment, and another at a later one.
func TestMomentIsOne(t *testing.T) {
	at := time.Date(2026, 5, 12, 18, 0, 0, 0, time.UTC) // three in the afternoon in Brazil
	for _, name := range []string{"galaxy-s25-android16", "moto-g54", "pixel-9-android15"} {
		e, later := atMoment(t, name, at), atMoment(t, name, at.Add(3*time.Hour))
		if a, b := e.battery(), atMoment(t, name, at).battery(); a != b {
			t.Errorf("%s: %+v and %+v", name, a, b)
		}
		a, b := e.battery(), later.battery()
		if a.Plugged || b.Level >= a.Level || b.Charge >= a.Charge || a.Level == 0 || a.Voltage < 3400 || a.Voltage > 4450 {
			t.Errorf("%s: %+v and three hours later %+v", name, a, b)
		}
		capacity := float64(e.cfg.Device.BatteryMAh) * 1000
		if got := int32(math.Ceil(float64(a.Charge)/capacity*100 - 1e-4)); e.cfg.Device.BatteryMAh == 0 || got != a.Level {
			t.Errorf("%s: %d%% of %.0f µAh is %d", name, a.Level, capacity, a.Charge)
		}
		text, err := e.fs.Read("/proc/meminfo")
		if err != nil {
			t.Fatal(err)
		}
		now := Device{Files: map[string]string{"/proc/meminfo": string(text)}}
		if u := e.kctx.Usage(); u.MemFree != now.memory("MemFree")<<10 {
			t.Errorf("%s: sysinfo has %d free, and /proc/meminfo %d kB", name, u.MemFree, now.memory("MemFree"))
		}
		total, available, _ := e.ram()
		if available != int64(now.memory("MemAvailable"))<<10 || total != int64(now.memory("MemTotal"))<<10 || available >= total {
			t.Errorf("%s: %d of %d bytes", name, available, total)
		}
		if other, _ := later.fs.Read("/proc/meminfo"); string(other) == string(text) || len(other) != len(text) {
			t.Errorf("%s: the memory is the same three hours later, or its lines are not", name)
		}
	}
}

func TestSpeedsOfCores(t *testing.T) {
	e := atMoment(t, "galaxy-s25-android16", time.Date(2026, 5, 12, 18, 0, 0, 0, time.UTC))
	read := func(p string) string {
		b, err := e.fs.Read(cpuDir + "/" + p)
		if err != nil {
			t.Error(err)
		}
		return strings.TrimSuffix(string(b), "\n")
	}
	for p, want := range map[string]string{
		"cpu5/cpufreq/related_cpus": "0 1 2 3 4 5", "cpufreq/policy6/affected_cpus": "6 7", "cpu7/cpufreq/scaling_max_freq": "4473600", "cpufreq/policy0/scaling_min_freq": "537600",
		"cpu0/cpufreq/scaling_governor": "walt", "cpu7/topology/core_id": "1", "cpu7/topology/physical_package_id": "0", "cpu7/topology/cluster_id": "1", "cpu2/topology/core_siblings_list": "0-7",
		"cpu2/topology/cluster_cpus": "3f", "cpu2/topology/thread_siblings": "04", "cpu7/cpu_capacity": "1024", "cpu0/regs/identification/midr_el1": "0x00000000514f0014", "cpu7/regs/identification/midr_el1": "0x00000000513f0014",
	} {
		if got := read(p); got != want {
			t.Errorf("%s: %q, want %q", p, got, want)
		}
	}
	seen := map[int]bool{}
	m := e.moment()
	for i := range 400 {
		khz := m.later(time.Duration(i)*50*time.Millisecond).coreSpeed(6, 844800, 4473600, 96000)
		if khz < 844800 || khz > 4473600 || khz != 4473600 && (khz-844800)%96000 != 0 {
			t.Fatal(khz)
		}
		seen[khz] = true
	}
	if len(seen) < 8 {
		t.Errorf("only %d speeds", len(seen))
	}
	if a, b := read("cpu6/cpufreq/scaling_cur_freq"), read("cpufreq/policy6/scaling_cur_freq"); a != b {
		t.Errorf("%s and %s", a, b)
	}
	// Before Linux 6.0 a cluster was a package.
	old := atMoment(t, "moto-g54", time.Unix(1.8e9, 0))
	b, _ := old.fs.Read(cpuDir + "/cpu7/topology/physical_package_id")
	if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err != nil || n != 1 {
		t.Errorf("%q", b)
	}
}

func TestThermalOfTheNDK(t *testing.T) {
	e := atMoment(t, "galaxy-s25-android16", time.Date(2026, 5, 12, 18, 0, 0, 0, time.UTC))
	if _, err := e.LoadLibrary("../assets/android/sdk23/lib64/libandroid.so"); err != nil {
		t.Fatal(err)
	}
	m, err := e.CallSymbol("AThermal_acquireManager")
	if err != nil || m == 0 {
		t.Fatal(m, err)
	}
	if v, err := e.CallSymbol("AThermal_getCurrentThermalStatus", m); err != nil || int32(v) != e.thermalStatus() {
		t.Error(int32(v), err)
	}
	if h := e.headroom(0); h < 0.3 || h > 0.9 {
		t.Error(h)
	}
	for i, want := range []uint64{0, 22} { // the same listener twice: EINVAL
		if v, err := e.CallSymbol("AThermal_registerThermalStatusListener", m, 0x1000, 0); err != nil || v != want {
			t.Error(i, v, err)
		}
	}
}
