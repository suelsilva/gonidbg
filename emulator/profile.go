package emulator

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"

	"github.com/suelsilva/gonidbg/assets"
	"github.com/suelsilva/gonidbg/internal/arm64"
	"github.com/suelsilva/gonidbg/internal/emu"
	"github.com/suelsilva/gonidbg/internal/kernel"
)

// Device is what makes a device that one and not another: its properties, its kernel and
// its processor. It is of a model, and not of one unit of it: what tells one from the
// next, such as a serial number, is for Config.Properties and the JNI handler to say.
type Device struct {
	// Name is what KnownDevice calls it, and About says where what is here comes from.
	Name  string   `json:"name,omitempty"`
	About []string `json:"about,omitempty"`
	// Countries are those where this model, by its exact number, was approved for sale, by
	// their codes of ISO 3166 ("BR"), each with the record that says so. That one is not
	// here says nothing: it was not found, or not looked for.
	Countries map[string]string `json:"countries,omitempty"`
	// KernelRelease and KernelVersion are what uname says (-r and -v).
	KernelRelease string `json:"kernel_release"`
	KernelVersion string `json:"kernel_version"`
	// Screen and Sensors are what it has of them.
	Screen Screen `json:"screen,omitzero"`
	// Widevine is how well it protects what it plays; nil: it is not known.
	Widevine *Widevine `json:"widevine,omitempty"`
	// Refresh is the most times in a second that the screen is drawn; 0: it is not known.
	Refresh int32    `json:"refresh,omitempty"`
	Sensors []Sensor `json:"sensors,omitempty"`
	// Properties are all the system properties: with a Device, no other is there but
	// those of Config.Properties and SetProperty.
	Properties map[string]string `json:"properties"`
	// Hidden are those of Properties that the phone does not let an application read: it
	// sees them as not there. One that Config.Properties has is seen.
	Hidden []string `json:"hidden,omitempty"`
	// StorageGB is what it is sold with, and FileSystems are the types of those of its
	// partitions, by where they are mounted: "/", "/vendor" and "/data".
	StorageGB int `json:"storage_gb,omitempty"`
	// BatteryMAh is how much its battery holds, and CPU how its cores are put together.
	BatteryMAh int    `json:"battery_mah,omitempty"`
	CPU        *Cores `json:"cpu,omitempty"`
	// GPU is what draws, and is nil if it is not known.
	GPU *GPU `json:"gpu,omitempty"`
	// Features are those that PackageManager says it has, with their versions, and -1 for
	// one that only some of the versions sold have, which is not answered; Cameras its
	// cameras, the one it opens first at 0; and Codecs what MediaCodecList has.
	Features    map[string]int32  `json:"features,omitempty"`
	Cameras     []Camera          `json:"cameras,omitempty"`
	Codecs      []Codec           `json:"codecs,omitempty"`
	FileSystems map[string]string `json:"file_systems,omitempty"`
	// Files are those of /proc and /sys that describe the machine, such as /proc/cpuinfo.
	Files map[string]string `json:"files"`
}

// deviceFiles are the files that a Device may have, besides those of cpufreq.
var deviceFiles = []string{"/proc/cpuinfo", "/proc/meminfo", "/proc/version", cpuDir + "/possible", cpuDir + "/present", cpuDir + "/online", cpuDir + "/kernel_max"}

const cpuDir = "/sys/devices/system/cpu"

var country = regexp.MustCompile(`^[A-Z]{2}$`)

// genericDevice is AOSP's own product, which is nobody's phone and says so.
const genericDevice = "generic"

// KnownDevices are the names of the devices that come with the emulator.
func KnownDevices() []string {
	names := []string{genericDevice}
	files, _ := assets.Devices.ReadDir("devices")
	for _, f := range files {
		names = append(names, strings.TrimSuffix(f.Name(), ".json"))
	}
	return names
}

// KnownDevicesOf are those of KnownDevices approved for sale in a country, such as "BR"
// (see Device.Countries).
func KnownDevicesOf(country string) []string {
	return slices.Clone(devicesByCountry()[strings.ToUpper(country)])
}

// devicesByCountry reads all of the devices, once.
var devicesByCountry = sync.OnceValue(func() map[string][]string {
	names := map[string][]string{}
	for _, name := range KnownDevices() {
		b, err := assets.Devices.ReadFile("devices/" + name + ".json")
		if err != nil { // the generic one
			continue
		}
		var d struct{ Countries map[string]string }
		if err := json.Unmarshal(b, &d); err == nil {
			for country, record := range d.Countries {
				if record != "" {
					names[country] = append(names[country], name)
				}
			}
		}
	}
	return names
})

// DeviceFor chooses one of names, such as KnownDevicesOf("BR"), for a unit: any text that
// says whose phone it is, such as the id of an account. The same unit has the same phone in
// every run, with nothing to be kept, whatever the order of names. With more names a unit
// keeps its phone or has one of the new ones, never another of the old. Who needs it to be
// the same for ever, as the phones that come with the emulator grow in number, chooses once
// and keeps Device.Name, for KnownDevice, or keeps the names.
//
// Config.Unit with the same text gives that phone its own days.
func DeviceFor(unit string, names []string) (*Device, error) {
	if unit == "" {
		return nil, errors.New("no unit to choose a device for")
	}
	if len(names) == 0 {
		return nil, errors.New("no devices to choose from")
	}
	return KnownDevice(nameFor(unit, names))
}

// nameFor is the one of names that gets the highest number with this unit: the others do
// not count. Another way would give the units other phones.
func nameFor(unit string, names []string) (chosen string) {
	var highest [sha256.Size]byte
	for _, name := range names {
		if n := sha256.Sum256([]byte(unit + "\x00" + name)); chosen == "" || bytes.Compare(n[:], highest[:]) > 0 {
			chosen, highest = name, n
		}
	}
	return chosen
}

// WriteKnownDevices lists those of a country, or all with "all", one phone to a line: the
// name, the model, the version of Android, the record of Countries and the other countries.
func WriteKnownDevices(w io.Writer, country string) error {
	names := KnownDevices()
	if country == "all" {
		country = ""
	} else if names = KnownDevicesOf(country); names == nil {
		return fmt.Errorf("no phone is known to be sold in %q", country)
	}
	country = strings.ToUpper(country)
	t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, name := range names {
		d, err := KnownDevice(name)
		if err != nil {
			return err
		}
		others := slices.Sorted(maps.Keys(d.Countries))
		others = slices.DeleteFunc(others, func(c string) bool { return c == country })
		model := d.Properties["ro.product.model"]
		if sku := d.Properties["ro.boot.hardware.sku"]; sku != "" {
			model += " " + sku // the number, where the model is a name
		}
		fmt.Fprintf(t, "%s\t%s\tAndroid %s\t", name, model, d.Properties["ro.build.version.release"])
		if country != "" {
			fmt.Fprintf(t, "%s\t", d.Countries[country])
		}
		fmt.Fprintln(t, strings.Join(others, " "))
	}
	return t.Flush()
}

// KnownDevice returns one of KnownDevices, which can be changed before it is used.
func KnownDevice(name string) (*Device, error) {
	if name == genericDevice {
		return &Device{Name: name, Properties: genericProperties()}, nil
	}
	b, err := assets.Devices.ReadFile("devices/" + name + ".json")
	if err != nil {
		return nil, fmt.Errorf("no device %q: there are %s", name, strings.Join(KnownDevices(), ", "))
	}
	return parseDevice(b)
}

// usualDevice is the version's own, read once: nobody changes it. Android 6 has none.
func (a *android) usualDevice() (*Device, error) {
	if a.device == "" {
		return nil, nil
	}
	read, _ := usualDevices.LoadOrStore(a.device, sync.OnceValues(func() (*Device, error) { return KnownDevice(a.device) }))
	return read.(func() (*Device, error))()
}

var usualDevices sync.Map

func parseDevice(b []byte) (*Device, error) {
	d := &Device{}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields() // a misspelt name would be a part that silently is not there
	if err := dec.Decode(d); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("there is something after the end of the device")
	}
	return d, d.check()
}

// ReadDevice reads a device from a file, in the form that Device.Write gives it.
func ReadDevice(file string) (*Device, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	d, err := parseDevice(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return d, nil
}

// Write writes the device to a file.
func (d *Device) Write(file string) error {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false) // it is to be read by people too
	if err := enc.Encode(d); err != nil {
		return err
	}
	return os.WriteFile(file, b.Bytes(), 0o600)
}

// check says what is missing to pass for a device at all.
func (d *Device) check() error {
	for _, name := range []string{"ro.product.model", "ro.build.version.sdk", "ro.build.fingerprint"} {
		if d.Properties[name] == "" {
			return fmt.Errorf("the device has no property %s", name)
		}
	}
	if d.SDK() == 0 {
		return fmt.Errorf("ro.build.version.sdk is %q", d.Properties["ro.build.version.sdk"])
	}
	for c, record := range d.Countries {
		if !country.MatchString(c) || record == "" {
			return fmt.Errorf("countries: %q: %q: it has to be a code such as BR, with the record that says it", c, record)
		}
	}
	for p := range d.Files {
		if !slices.Contains(deviceFiles, p) && !isCPUFreq(p) {
			return fmt.Errorf("%s does not describe the machine: give it with FileResolver or AddFile", p)
		}
	}
	n := d.cores()
	if n < 1 || n > kernel.MaxCores {
		return fmt.Errorf("the device has to have from 1 to %d cores", kernel.MaxCores)
	}
	if c := d.CPU; c != nil && (len(c.Clusters) != n || len(c.Capacity) != 0 && len(c.Capacity) != n) {
		return fmt.Errorf("cpu: it is of %d cores, and the device has %d", len(c.Clusters), n)
	}
	return nil
}

func isCPUFreq(p string) bool {
	core, ok := strings.CutPrefix(p, cpuDir+"/cpu")
	core, file, _ := strings.Cut(core, "/")
	n, err := strconv.Atoi(core)
	return ok && err == nil && n >= 0 && n < kernel.MaxCores && strconv.Itoa(n) == core &&
		(file == "cpufreq/cpuinfo_max_freq" || file == "cpufreq/cpuinfo_min_freq")
}

// SDK is the API level of the device's Android.
func (d *Device) SDK() int {
	n, _ := strconv.Atoi(d.Properties["ro.build.version.sdk"])
	return n
}

// Title is the brand and the model.
func (d *Device) Title() string {
	brand, model := d.Properties["ro.product.brand"], d.Properties["ro.product.model"]
	if brand == "" || strings.HasPrefix(strings.ToLower(model), strings.ToLower(brand)) {
		return model
	}
	return brand + " " + model
}

// NearestAPI is the version of Android, of those there are, that is closest to the
// device's: what to give as Config.API with it.
func (d *Device) NearestAPI() int {
	if d.SDK() < 29 { // where bionic moved to its own package, and dlopen's rules settled
		return 23
	}
	return min(max(d.SDK(), 34), 36)
}

// runs fails if the device says which libraries it runs and those of kind are not among
// them: many phones since 2023 have nothing of 32 bits.
func (d *Device) runs(kind *abi) error {
	if d == nil {
		return nil
	}
	list, says := d.Properties["ro.product.cpu.abilist"]
	if !says || slices.Contains(strings.Split(list, ","), kind.name) {
		return nil
	}
	return fmt.Errorf("%s runs no %s libraries, only %s", d.Title(), kind.name, list)
}

// cores counts them in "possible", which is a range from 0, or else in cpuinfo.
func (d *Device) cores() int {
	if s, ok := d.Files[cpuDir+"/possible"]; ok {
		_, last, isRange := strings.Cut(strings.TrimSpace(s), "-")
		if !isRange {
			return 1
		}
		n, err := strconv.Atoi(last)
		if err != nil {
			return 0
		}
		return n + 1
	}
	if s, ok := d.Files["/proc/cpuinfo"]; ok {
		return strings.Count("\n"+s, "\nprocessor")
	}
	return 8
}

// memory is a line of meminfo in KiB, or 0.
func (d *Device) memory(name string) uint64 {
	for line := range strings.Lines(d.Files["/proc/meminfo"]) {
		if rest, ok := strings.CutPrefix(line, name+":"); ok {
			n, _ := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(rest), " kB"), 10, 64)
			return n
		}
	}
	return 0
}

// cpuinfo is the device's file with the features that are there to be used: a library
// that finds another in it would run instructions that do not exist here. It is also as
// a process of the kind that runs sees it: to those of 32 bits, the kernel names others.
func (d *Device) cpuinfo(available string) string {
	features := strings.Fields(available)
	var b strings.Builder
	for line := range strings.Lines(d.Files["/proc/cpuinfo"]) {
		if name, list, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(name) == "Features" {
			own := strings.Fields(list)
			if slices.Contains(own, "asimd") == slices.Contains(features, "asimd") {
				own = slices.DeleteFunc(own, func(f string) bool { return !slices.Contains(features, f) })
			} else {
				own = features
			}
			line = name + ": " + strings.Join(own, " ") + "\n"
		}
		b.WriteString(line)
	}
	return b.String()
}

// features is what the processor of the device has, of what there are instructions for.
// Those that not all its cores have, no core has: Linux tells programs the same.
func (d *Device) features() arm64.Features {
	f, said := arm64.AllFeatures, false
	for line := range strings.Lines(d.Files["/proc/cpuinfo"]) {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == "Features" {
			f, said = f&arm64.ParseFeatures(v), true
		}
	}
	if !said {
		return arm64.BaseFeatures
	}
	return f | arm64.BaseFeatures
}

// frequency is that of the counter of time, in Hz: BogoMIPS is made from it.
func (d *Device) frequency() uint64 {
	for line := range strings.Lines(d.Files["/proc/cpuinfo"]) {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == "BogoMIPS" {
			mips, _ := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if hz := uint64(mips*1e6/2 + 0.5); hz != 24575000 {
				return hz
			}
			return 24576000 // of Google's chips: BogoMIPS has only two decimals
		}
	}
	return 0
}

// midr is the register that names the processor, made from the first one of cpuinfo.
func (d *Device) midr() (uint64, bool) {
	field := func(name string) (uint64, bool) {
		for line := range strings.Lines(d.Files["/proc/cpuinfo"]) {
			if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == name {
				n, err := strconv.ParseUint(strings.TrimSpace(v), 0, 32)
				return n, err == nil
			}
		}
		return 0, false
	}
	maker, ok1 := field("CPU implementer")
	variant, ok2 := field("CPU variant")
	part, ok3 := field("CPU part")
	revision, ok4 := field("CPU revision")
	return maker<<24 | variant<<20 | 0xf<<16 | part<<4 | revision, ok1 && ok2 && ok3 && ok4
}

// setupProfile puts the device of the configuration in the place of the usual one.
func (e *Emulator) setupProfile() error {
	e.hwcap, e.hwcap2 = e.abi.hwcap, e.abi.hwcap2
	d := e.cfg.Device
	if d == nil {
		return nil
	}
	if err := d.check(); err != nil {
		return err
	}
	e.fs.Cores = d.cores()
	e.kctx.Cores = d.cores()
	e.kctx.Storage, e.kctx.FileSystems = uint64(d.StorageGB)*1e9, d.FileSystems
	if d.KernelRelease != "" {
		e.kctx.Release, e.kctx.Version = d.KernelRelease, d.KernelVersion
		e.fs.SetGen("/proc/version", func() []byte {
			return fmt.Appendf(nil, "Linux version %s (android-build@localhost) %s\n", d.KernelRelease, d.KernelVersion)
		})
	}
	if total := d.memory("MemTotal"); total != 0 {
		e.kctx.MemTotal, e.kctx.MemFree = total<<10, d.memory("MemFree")<<10
	}
	for p, text := range d.Files {
		if p != "/proc/cpuinfo" {
			e.fs.SetGen(p, func() []byte { return []byte(text) })
		}
	}
	if text := d.Files["/proc/meminfo"]; text != "" {
		e.fs.SetGen("/proc/meminfo", func() []byte { return []byte(e.meminfo(text)) })
		e.kctx.Usage = func() kernel.Usage {
			now := Device{Files: map[string]string{"/proc/meminfo": e.meminfo(text)}}
			m := e.moment()
			return kernel.Usage{MemFree: now.memory("MemFree") << 10, Shared: now.memory("Shmem") << 10, Buffers: now.memory("Buffers") << 10,
				SwapTotal: now.memory("SwapTotal") << 10, SwapFree: now.memory("SwapFree") << 10, Written: m.written(), Full: e.full(), Loads: m.loads()}
		}
	}
	e.coreFiles(d)
	if d.Files["/proc/cpuinfo"] != "" {
		e.fs.SetGen("/proc/cpuinfo", func() []byte { return []byte(d.cpuinfo(e.fs.CPUFeatures)) })
	}
	if v, ok := d.midr(); ok {
		if be, ok := e.be.(emu.ProcessorNamer); ok {
			be.SetProcessor(v, d.frequency())
			if e.abi.ptr == 8 {
				f := d.features()
				be.SetFeatures(f)
				be.SetRandom(func(b []byte) { e.kctx.Random(b) })
				e.hwcap, e.hwcap2 = f.HWCap()
				e.kctx.HasBTI = f&arm64.HasBTI != 0
				e.fs.CPUFeatures = f.String()
			}
		}
	}
	return nil
}
