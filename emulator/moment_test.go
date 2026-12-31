package emulator

import (
	"math"
	"strconv"
	"strings"
	"sync"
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

// The battery of a year, minute by minute, of several phones: it never jumps, all that is
// said of it goes together, it stays on the charger for a while, and no day is like another.
func TestBatteryOfAYear(t *testing.T) {
	zone := time.FixedZone("BRT", -3*3600)
	for seed := range uint64(4) {
		const capacity = 5000.0
		from := time.Date(2026, 1, 1, 0, 0, 0, 0, zone)
		first := moment{from, seed}
		last, was := first.charge()
		var plugsAt, unplugsAt [24]int
		var since time.Time
		sessions, full, partial, daytime := 0, 0, 0, 0
		days := map[string]int{}
		day := ""
		lowest := 1.0
		for i := 1; i < 365*24*60; i++ {
			m := moment{from.Add(time.Duration(i) * time.Minute), seed}
			level, plugged := m.charge()
			if level < 0.02 || level > 1 || math.Abs(level-last) > 0.016 {
				t.Fatalf("%d, %s: from %.4f to %.4f", seed, m.at, last, level)
			}
			if plugged == was && (plugged && level < last-1e-9 || !plugged && level >= last) {
				t.Fatalf("%d, %s: plugged in %v, and from %.4f to %.4f", seed, m.at, plugged, last, level)
			}
			if mA := m.current(capacity); !plugged && mA >= 0 || plugged && mA < 0 {
				t.Fatalf("%d, %s: plugged in %v, and %.0f mA", seed, m.at, plugged, mA)
			}
			if i%7 == 0 {
				if w := m.warmth(); w < 21 || w > 43 {
					t.Fatalf("%d, %s: %.1f degrees", seed, m.at, w)
				}
			}
			if plugged != was {
				day += m.at.Format("1504 ")
				if plugged {
					plugsAt[m.at.Hour()]++
					since = m.at
				} else {
					unplugsAt[m.at.Hour()]++
					if !since.IsZero() {
						sessions++
						if d := m.at.Sub(since); d < 15*time.Minute {
							t.Errorf("%d, %s: only %s on the charger", seed, m.at, d)
						} else if d < 4*time.Hour && m.at.Hour() >= 9 && m.at.Hour() < 21 {
							daytime++
						}
						if last > 0.99 {
							full++
						} else {
							partial++
						}
					}
				}
			}
			if m.at.Hour() == 0 && m.at.Minute() == 0 {
				days[day]++
				day = ""
			}
			lowest, last, was = min(lowest, level), level, plugged
		}
		hours := 0
		for _, n := range plugsAt {
			if n > 0 {
				hours++
			}
		}
		same := 0
		for d, n := range days {
			if len(d) > 5 && n > 1 { // of one that was only taken from the charger, the minute may be the same
				same += n
			}
		}
		if hours < 16 || same > 0 || partial < 60 || full < 60 || daytime < 80 || lowest > 0.25 || sessions < 365 || sessions > 1100 {
			t.Errorf("%d: %d sessions, %d of them full, %d not, %d by day; it is plugged in at %v; %d days alike; the lowest is %.2f", seed, sessions, full, partial, daytime, plugsAt, same, lowest)
		}
		if testing.Verbose() {
			t.Logf("%d: %d sessions, %d full, %d partial, %d by day; plugged in at %v; lowest %.2f", seed, sessions, full, partial, daytime, plugsAt, lowest)
		}
	}
}

// Moments can be asked for in any order, by any number at a time.
func TestBatteryKeepsNothing(t *testing.T) {
	from := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	const n = 3000
	want := make([]float64, n)
	for i := range want {
		want[i], _ = moment{from.Add(time.Duration(i) * 53 * time.Minute), 9}.charge()
	}
	var all sync.WaitGroup
	for step := range 8 {
		all.Add(1)
		go func() {
			defer all.Done()
			for k := range n {
				i := (k*(2*step+1) + 7*step) % n
				if got, _ := (moment{from.Add(time.Duration(i) * 53 * time.Minute), 9}).charge(); got != want[i] {
					t.Errorf("%d: %v and then %v", i, want[i], got)
					return
				}
			}
		}()
	}
	all.Wait()
	// What goes out by the current is what is missing from the charge.
	for hour := range 24 * 14 {
		m := moment{from.Add(time.Duration(hour) * time.Hour), 5}
		before, _ := m.charge()
		sum := 0.0
		for i := range 900 {
			sum += m.later(time.Duration(i)*4*time.Second+2*time.Second).current(5000) * 4 / 3600
		}
		after, _ := m.later(time.Hour).charge()
		if gone := (after - before) * 5000; math.Abs(gone-sum) > 12+0.12*math.Abs(gone) {
			t.Errorf("%s: %.0f mAh by the charge, %.0f by the current", m.at, gone, sum)
		}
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

// Two phones of a model are two, and each is itself again another time.
func TestUnits(t *testing.T) {
	d, err := KnownDevice("moto-g54-android15")
	if err != nil {
		t.Fatal(err)
	}
	type state struct {
		levels       string
		up           time.Duration
		blocks, free uint64
	}
	of := func(unit string, at time.Time) (s state) {
		e, err := New(Config{Device: d, Unit: unit, Epoch: at.Unix()})
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		m := e.moment()
		for i := range 96 {
			level, _ := m.later(time.Duration(i) * time.Hour).charge()
			s.levels += strconv.Itoa(int(level*100)) + " "
		}
		s.up = e.kctx.SinceBoot()
		s.free = uint64(e.full() * 1e6)
		return s
	}
	at := time.Date(2026, 8, 5, 15, 0, 0, 0, time.UTC)
	one, again, two := of("phone 1", at), of("phone 1", at), of("phone 2", at)
	if one != again || one.levels == two.levels || one.up == two.up || one.free == two.free {
		t.Errorf("%+v\n%+v\n%+v", one, again, two)
	}
	later := of("phone 1", at.Add(90*time.Minute))
	if later.up != one.up+90*time.Minute || later.free != one.free || one.up < 0 || one.up > 14*24*time.Hour {
		t.Errorf("up for %s, and an hour and a half later for %s", one.up, later.up)
	}
	if of("", at).up != defaultUptime {
		t.Error("without a unit it is as it was")
	}
}
