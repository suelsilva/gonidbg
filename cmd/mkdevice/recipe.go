package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/sisi0318/gonidbg/emulator"
)

// Recipe is what a person says of a phone. The rest is read from its system.
type Recipe struct {
	Name string `json:"name"`
	// About says where what the file has comes from, and what is estimated.
	About []string `json:"about"`
	// Source is the unpacked system: a directory, or an address with {path} in it.
	Source string `json:"source"`
	// Boot are the ro.boot properties that the boot loader gives, such as which phone it
	// is, if the system is of several. Those that Android itself gives need not be here.
	Boot map[string]string `json:"boot,omitempty"`
	// Hardware is ro.hardware, if the names of the fstab files do not say it.
	Hardware string `json:"hardware,omitempty"`
	// Also are other files of properties, read after those of Android.
	Also     []string `json:"also,omitempty"`
	Locale   string   `json:"locale"`
	TimeZone string   `json:"time_zone"`
	// Set are properties, name=value, for what the maker's own init does. A value may have
	// those of others in it: ${ro.product.name}.
	Set []string `json:"set,omitempty"`

	Screen emulator.Screen `json:"screen"`
	// MemoryGB is what the phone is sold with, and MemTotalKB what is left for Linux.
	MemoryGB   int `json:"memory_gb"`
	MemTotalKB int `json:"mem_total_kb"`
	// Memory are lines of /proc/meminfo, in kB, that are not to be estimated.
	Memory map[string]int `json:"memory,omitempty"`

	// Cores and Timer are what the device tree does not say, or says of another version of
	// the chip.
	Cores []Core `json:"cores,omitempty"`
	Timer int    `json:"timer_hz,omitempty"`

	Sensors []emulator.Sensor `json:"sensors"`
}

func readRecipe(file string) (*Recipe, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	r := &Recipe{}
	if err := dec.Decode(r); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	for _, need := range []struct {
		name string
		has  bool
	}{{"name", r.Name != ""}, {"about", len(r.About) > 0}, {"locale", r.Locale != ""}, {"time_zone", r.TimeZone != ""}, {"screen", r.Screen.Width > 0 && r.Screen.Height > 0},
		{"memory_gb", r.MemoryGB > 0}, {"mem_total_kb", r.MemTotalKB > 0}} {
		if !need.has {
			return nil, fmt.Errorf("%s: it has no %s", file, need.name)
		}
	}
	return r, nil
}

// device makes the phone. The notes are what a person has to look at.
func (r *Recipe) device(src *source) (d *emulator.Device, notes []string, err error) {
	d = &emulator.Device{Name: r.Name, About: r.About, Screen: r.Screen, Sensors: r.Sensors}
	if len(r.Sensors) == 0 {
		notes = append(notes, "it has no sensors: the recipe has to say them")
	}
	if d.Properties, err = r.properties(src, &notes); err != nil {
		return nil, notes, err
	}
	if d.Hidden, err = hiddenProperties(src, slices.Sorted(maps.Keys(d.Properties))); err != nil {
		notes = append(notes, fmt.Sprintf("which properties an application cannot read: %v", err))
	}
	if d.Files, err = r.processor(src, &notes); err != nil {
		return nil, notes, err
	}
	if d.Files["/proc/meminfo"], err = r.meminfo(); err != nil {
		return nil, notes, err
	}
	kernel := src.first("boot/kernel", "boot/boot.img-kernel", "aosp-device-tree/prebuilts/kernel", "boot.img")
	if kernel == "" {
		return nil, notes, fmt.Errorf("no kernel is in the system")
	}
	b, err := src.read(kernel)
	if err != nil {
		return nil, notes, err
	}
	banner, release, version, err := kernelBanner(b)
	if err != nil {
		return nil, notes, fmt.Errorf("%s: %w", kernel, err)
	}
	d.Files["/proc/version"], d.KernelRelease, d.KernelVersion = banner+"\n", release, version
	return d, notes, nil
}

func (r *Recipe) properties(src *source, notes *[]string) (map[string]string, error) {
	p := properties{}
	for k, v := range r.Boot {
		if !strings.HasPrefix(k, "ro.boot.") {
			return nil, fmt.Errorf("boot: %s is not a property of the boot loader", k)
		}
		p[k] = v
	}
	if err := p.loadAll(src, r.Also, notes); err != nil {
		return nil, err
	}
	p.product()
	for k, v := range shop {
		p[k] = v
	}
	if strings.HasSuffix(p["ro.zygote"], "64_32") || strings.HasSuffix(p["ro.zygote"], "32_64") {
		p["init.svc.zygote_secondary"] = "running"
	}
	p["persist.sys.locale"], p["persist.sys.timezone"] = r.Locale, r.TimeZone
	hardware := r.Hardware
	if hardware == "" {
		var err error
		if hardware, err = hardwareOf(src, p["ro.board.platform"], p["ro.product.board"]); err != nil {
			return nil, err
		}
	}
	p["ro.hardware"], p["ro.boot.hardware"] = hardware, hardware
	for _, line := range r.Set {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("set: %q is not name=value", line)
		}
		p[k] = p.expand(v)
	}
	p.identity()
	for _, k := range []string{"ro.product.brand", "ro.product.manufacturer", "ro.product.model", "ro.product.name", "ro.product.device", "ro.product.cpu.abilist",
		"ro.soc.manufacturer", "ro.soc.model", "ro.sf.lcd_density"} {
		if p[k] == "" {
			return nil, fmt.Errorf("the system does not say %s: say it in set", k)
		}
	}
	// What init puts together has to be what the maker wrote for one of the parts.
	mine := p["ro.build.fingerprint"]
	if mine != p["ro.vendor.build.fingerprint"] && mine != p["ro.odm.build.fingerprint"] && mine != p["ro.product.build.fingerprint"] {
		*notes = append(*notes, fmt.Sprintf("the fingerprint, %s, is of none of the parts: vendor says %s", mine, p["ro.vendor.build.fingerprint"]))
	}
	return p.ofModel(notes), nil
}

// hardwareOf finds the fstab that is of the chip, whose name ends in ro.hardware.
func hardwareOf(src *source, names ...string) (string, error) {
	const fstab = "vendor/etc/fstab."
	var kinds []string
	for _, f := range src.matching(func(f string) bool { return strings.HasPrefix(f, fstab) }) {
		kinds = append(kinds, strings.TrimPrefix(f, fstab))
	}
	for _, n := range names {
		if slices.Contains(kinds, n) {
			return n, nil
		}
	}
	return "", fmt.Errorf("ro.hardware is not known: say hardware, of %s", strings.Join(kinds, ", "))
}

// processor joins the device tree and the recipe, which wins.
func (r *Recipe) processor(src *source, notes *[]string) (map[string]string, error) {
	var tree []Core
	timer := 0
	trees := func(kind string) []string {
		return src.matching(func(f string) bool {
			return strings.HasSuffix(f, kind) && (strings.HasPrefix(f, "boot/") || strings.HasPrefix(f, "vendor_boot/")) || f == kind
		})
	}
	for _, f := range slices.Concat(trees(".dts"), trees(".dtb"), trees("aosp-device-tree/prebuilts/dtb.img")) { // the same ones, as text and not
		b, err := src.read(f)
		if err != nil {
			return nil, err
		}
		parse := parseTree
		if !strings.HasSuffix(f, ".dts") {
			parse = parseBlob
		}
		root, err := parse(b)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		if tree, timer = processor(root); len(tree) > 0 {
			break
		}
	}
	if r.Timer != 0 {
		timer = r.Timer
	}
	cores := slices.Clone(tree)
	if len(r.Cores) > 0 {
		cores = slices.Clone(r.Cores)
		if err := join(cores, tree, notes); err != nil {
			return nil, err
		}
	}
	if len(cores) == 0 {
		return nil, fmt.Errorf("no device tree says which cores there are: say cores and timer_hz")
	}
	return cpuFiles(cores, timer)
}

// join gives the recipe's cores what only the device tree says of them. They have to agree
// on which there are.
func join(cores, tree []Core, notes *[]string) error {
	if len(tree) == 0 {
		return nil
	}
	if k := tree[0].Kind; k == "armv8" || strings.HasPrefix(k, "qcom,") { // Qualcomm's say how many, and no more
		count := func(list []Core) (n int) {
			for _, c := range list {
				n += c.Count
			}
			return n
		}
		if count(cores) != count(tree) {
			return fmt.Errorf("the recipe has %d cores, and the device tree %d", count(cores), count(tree))
		}
		return nil
	}
	if len(tree) != len(cores) {
		return fmt.Errorf("the recipe's cores are not those of the device tree: %+v", tree)
	}
	for i := range cores {
		c, t := &cores[i], tree[i]
		switch {
		case t.Kind != c.Kind || t.Count != c.Count:
			return fmt.Errorf("the recipe's cores are not those of the device tree: %+v", tree)
		case c.Min == 0 && c.Max == 0:
			c.Min, c.Max = t.Min, t.Max
		case t.Max != 0 && (c.Min != t.Min || c.Max != t.Max):
			*notes = append(*notes, fmt.Sprintf("the %d %s go from %d to %d kHz in the recipe, and from %d to %d in the device tree", c.Count, c.Kind, c.Min, c.Max, t.Min, t.Max))
		}
	}
	return nil
}

// What /proc/meminfo has of a phone of 8 GB that is in use, in kB. It is estimated.
var memoryOf8GB = []struct {
	name string
	kB   int
}{{"MemTotal", 0}, {"MemFree", 524288}, {"MemAvailable", 3670016}, {"Buffers", 6144}, {"Cached", 3145728}, {"SwapCached", 24576}, {"Active", 1835008},
	{"Inactive", 2883584}, {"SwapTotal", 4194300}, {"SwapFree", 3145728}, {"Dirty", 512}, {"Writeback", 0}, {"AnonPages", 1703936}, {"Mapped", 917504}, {"Shmem", 32768}}

func (r *Recipe) meminfo() (string, error) {
	var b strings.Builder
	said := 0
	for _, m := range memoryOf8GB {
		kB := m.kB * r.MemoryGB / 8 / 4 * 4
		if m.name == "MemTotal" {
			kB = r.MemTotalKB
		}
		if v, ok := r.Memory[m.name]; ok {
			kB = v
			said++
		}
		fmt.Fprintf(&b, "%-15s %8d kB\n", m.name+":", kB)
	}
	if said != len(r.Memory) {
		return "", fmt.Errorf("memory has a line that is not known here")
	}
	if r.MemTotalKB > r.MemoryGB<<20 {
		return "", fmt.Errorf("%d kB are more than %d GB", r.MemTotalKB, r.MemoryGB)
	}
	return b.String(), nil
}
