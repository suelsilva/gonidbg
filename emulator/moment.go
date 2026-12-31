package emulator

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/sisi0318/gonidbg/dvm"
)

// What changes in a phone from one moment to the next: the battery, how warm it is, the
// speed of the cores, the memory and the disk in use. All of it is worked out from the
// time and from which phone it is, and nothing is drawn when it is asked for: whoever asks
// at one moment is told the same by every way, what is asked for later has moved on from
// there, and with Config.Epoch a run is like the one before.

// Battery is that of the device at a moment.
type Battery = dvm.Battery

// moment is the time of the guest and what makes one phone's day unlike another's.
type moment struct {
	at   time.Time
	seed uint64
}

func (e *Emulator) moment() moment { return moment{e.kctx.Now(), e.seed()} }

func (e *Emulator) seed() uint64 {
	h := fnv.New64a()
	if d := e.cfg.Device; d != nil {
		_, _ = h.Write([]byte(d.Name + d.Properties["ro.build.fingerprint"]))
	}
	return h.Sum64() ^ uint64(e.cfg.RandSeed)*0x9e3779b97f4a7c15
}

// draw is a number from 0 to 1, always the same for the same what and which.
func (m moment) draw(what string, which int64) float64 {
	h := m.seed
	for _, c := range []byte(what) {
		h = (h ^ uint64(c)) * 0x100000001b3
	}
	h ^= uint64(which) * 0x9e3779b97f4a7c15
	h = (h ^ h>>30) * 0xbf58476d1ce4e5b9
	h = (h ^ h>>27) * 0x94d049bb133111eb
	return float64((h^h>>31)>>11) / (1 << 53)
}

// drift goes from -1 to 1 and back without jumps: every so often it is at another place,
// and in between on its way there.
func (m moment) drift(what string, every time.Duration) float64 {
	n := m.at.UnixNano()
	i := n / int64(every)
	f := float64(n%int64(every)) / float64(every)
	a, b := m.draw(what, i), m.draw(what, i+1)
	return 2*(a+(b-a)*(1-math.Cos(math.Pi*f))/2) - 1
}

// charge is how full the battery is, from 0 to 1, and whether it is plugged in. A day
// begins when it leaves the charger, full, in the morning, and it goes back at night.
func (m moment) charge() (level float64, plugged bool) {
	at := m.at
	midnight := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, at.Location())
	day := midnight.Unix() / 86400
	morning := func(day int64) float64 { return 6.6 + 1.2*m.draw("morning", day) }
	night := func(day int64) float64 { return 21.8 + 1.6*m.draw("night", day) }
	lowest := func(day int64) float64 { return 0.21 + 0.24*m.draw("lowest", day) }
	hour := at.Sub(midnight).Hours()
	if hour >= morning(day) && hour < night(day) {
		f := (hour - morning(day)) / (night(day) - morning(day))
		phase := 2 * math.Pi * m.draw("use", day)
		// Some hours it is used more than others, and it never goes up.
		f += (math.Sin(4*math.Pi*f+phase) - math.Sin(phase)) / (8 * math.Pi)
		return 1 - (1-lowest(day))*f, false
	}
	since := hour - night(day)
	if since < 0 { // since last night
		day--
		since = hour + 24 - night(day)
	}
	// At a constant current up to 80%, and from there slower and slower.
	const rate, knee = 0.55, 0.8 // of the battery in an hour
	level = lowest(day) + rate*since
	if level > knee {
		level = 1 - (1-knee)*math.Exp(-(level-knee)/(1-knee))
	}
	if level > 0.995 {
		level = 1
	}
	return level, true
}

// open is the voltage of a lithium cell with nothing drawn from it, by how full it is.
func open(level float64) float64 {
	curve := []float64{3.30, 3.62, 3.69, 3.74, 3.78, 3.83, 3.90, 3.98, 4.08, 4.19, 4.38}
	i := min(int(level*10), 9)
	return curve[i] + (curve[i+1]-curve[i])*(level*10-float64(i))
}

func (m moment) later(d time.Duration) moment { return moment{m.at.Add(d), m.seed} }

// current is what goes into the battery, in amperes: below 0 when it goes out.
func (m moment) current(capacity float64) float64 {
	const around = 4 * time.Minute
	before, was := m.later(-around).charge()
	after, is := m.later(around).charge()
	level, plugged := m.charge()
	if plugged && level == 1 {
		return 0
	}
	if was != is { // it has just been plugged in, or taken out
		if plugged {
			before, after = level, level+0.55*2*around.Hours()
		} else {
			before, after = level, level-0.05*2*around.Hours()
		}
	}
	mean := (after - before) * capacity / (2 * around.Hours())
	if plugged {
		return mean * (1 + 0.03*m.drift("current", 40*time.Second))
	}
	return mean * (1 + 0.45*m.drift("current", 25*time.Second)) // what runs changes all the time
}

// warmth is how warm the battery is, in degrees Celsius: the air, and what went through it
// in the last half an hour.
func (m moment) warmth() float64 {
	hour := float64(m.at.Hour()) + float64(m.at.Minute())/60
	air := 24.5 + 2.2*math.Sin((hour-9)/24*2*math.Pi) + 1.2*m.drift("air", 5*time.Hour)
	var heat, sum float64
	for i := range 6 {
		weight := math.Exp(-float64(i) / 2)
		amount := math.Abs(m.later(-time.Duration(i) * 6 * time.Minute).current(1)) // of the battery in an hour
		heat, sum = heat+weight*amount, sum+weight
	}
	return air + 3.4 + 11*heat/sum + 0.4*m.drift("warmth", 7*time.Minute)
}

// battery is the device's now.
func (e *Emulator) battery() Battery {
	m := e.moment()
	if e.cfg.Battery != nil {
		return e.cfg.Battery(m.at)
	}
	capacity := 2700.0 // the Nexus 5X's
	if d := e.cfg.Device; d != nil {
		capacity = float64(cmp.Or(d.BatteryMAh, 4500))
	}
	m.at = m.at.In(e.timeZone())
	level, plugged := m.charge()
	amperes := m.current(capacity) / 1000
	volts := open(level) + 0.07*amperes + 0.002*m.drift("volts", 11*time.Second)
	return Battery{
		Level: int32(math.Ceil(level*100 - 1e-9)), Plugged: plugged, Full: plugged && level == 1,
		Voltage: int32(math.Round(min(volts, 4.45) * 1000)), Temperature: int32(math.Round(m.warmth() * 10)),
		Current: int32(math.Round(amperes * 1e6)), Average: int32(math.Round(m.average(capacity) * 1000)),
		Charge: int32(math.Round(level * capacity * 1000)), Technology: "Li-ion",
	}
}

// average is the current of the last minute, in mA.
func (m moment) average(capacity float64) float64 {
	sum := 0.0
	for i := range 6 {
		sum += m.later(-time.Duration(i) * 10 * time.Second).current(capacity)
	}
	return sum / 6
}

func (e *Emulator) timeZone() *time.Location {
	name, _ := e.GetProperty("persist.sys.timezone")
	if z, err := time.LoadLocation(cmp.Or(name, "UTC")); err == nil {
		return z
	}
	return time.UTC
}

// headroom is how near the phone is to having to slow down, as Android has it: at 1 it
// does. The casing is about as warm as the battery.
func (e *Emulator) headroom(ahead time.Duration) float32 {
	m := e.moment()
	m.at = m.at.In(e.timeZone()).Add(ahead)
	const throttles, perDegree = 43, 30
	return float32(1 + (m.warmth()-throttles)/perDegree)
}

// thermalStatus is THERMAL_STATUS_NONE to THERMAL_STATUS_SHUTDOWN.
func (e *Emulator) thermalStatus() int32 {
	switch h := e.headroom(0); {
	case h >= 1:
		return 3
	case h >= 0.9:
		return 1
	}
	return 0
}

// thermal is void __gonidbg_thermal(int ahead, float* headroom, int* status).
func thermal(e *Emulator, arg func(int) uint64) uint64 {
	h := math.Float32bits(e.headroom(time.Duration(int32(arg(0))) * time.Second))
	_ = e.be.MemWrite(arg(1), binary.LittleEndian.AppendUint32(nil, h))
	_ = e.be.MemWrite(arg(2), binary.LittleEndian.AppendUint32(nil, uint32(e.thermalStatus())))
	return 0
}

// busy is how much of a core is in use, from 0 to 1. It changes many times a second.
func (m moment) busy(core int) float64 {
	const tick = 16 * time.Millisecond
	who := "core" + strconv.Itoa(core)
	base := 0.28 + 0.16*m.drift("busy", 3*time.Second)
	return min(1, max(0, base+0.75*math.Pow(m.draw(who, m.at.UnixNano()/int64(tick)), 3)-0.1))
}

// coreSpeed is the speed of a group of cores, in kHz: one of the steps from min to max.
func (m moment) coreSpeed(first, minimum, maximum, step int) int {
	if maximum <= minimum || step <= 0 {
		return maximum
	}
	want := float64(maximum) * m.busy(first) * 1.25
	if want >= float64(maximum) {
		return maximum
	}
	return min(maximum, minimum+max(0, int(math.Ceil((want-float64(minimum))/float64(step))))*step)
}

// inUse is how much more memory than usual the phone has in use now, in kB.
func (e *Emulator) inUse(total uint64) int64 {
	m := e.moment()
	return int64(float64(total) * (0.018*m.drift("memory", 9*time.Minute) + 0.003*m.drift("memory now", 4*time.Second)))
}

// meminfo is /proc/meminfo now: what is in use more or less than in text is of
// applications, and comes out of what is free.
func (e *Emulator) meminfo(text string) string {
	var total uint64
	_, _ = fmt.Sscanf(text, "MemTotal: %d", &total)
	more := e.inUse(total)
	more -= more % 4 // whole pages
	sign := map[string]int64{"MemFree": -1, "MemAvailable": -1, "Active": 1, "Active(anon)": 1, "AnonPages": 1}
	var b strings.Builder
	for line := range strings.Lines(text) {
		name, rest, _ := strings.Cut(line, ":")
		if s := sign[name]; s != 0 {
			n, _ := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(rest), " kB"), 10, 64)
			digits := len(strings.TrimSuffix(strings.TrimRight(rest, "\n"), " kB"))
			line = fmt.Sprintf("%s:%*d kB\n", name, digits, max(n+s*more, n/4))
		}
		b.WriteString(line)
	}
	return b.String()
}

// ram is the memory of the device, what of it an application could have, and what is left
// when the system begins to close those that are not in use, in bytes.
func (e *Emulator) ram() (total, available, threshold int64) {
	b, err := e.fs.Read("/proc/meminfo")
	if err != nil {
		return 0, 0, 0
	}
	now := Device{Files: map[string]string{"/proc/meminfo": string(b)}}
	return int64(now.memory("MemTotal")) << 10, int64(now.memory("MemAvailable")) << 10, 216 << 20
}

// loads are how many threads wanted to run in the last 1, 5 and 15 minutes.
func (m moment) loads() (l [3]float64) {
	for i, span := range []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute} {
		l[i] = 4.6 + (2.1-0.6*float64(i))*m.drift("load", 2*span)
	}
	return l
}

// written is what the applications have written since the start of the day that is still
// there, in bytes.
func (m moment) written() uint64 {
	return uint64(max(0, 260e6+180e6*m.drift("disk", 50*time.Minute)+3e6*m.drift("disk now", 30*time.Second)))
}
