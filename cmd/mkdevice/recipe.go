package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/suelsilva/gonidbg/emulator"
)

// Recipe is what a person says of a phone. The rest is read from its system.
type Recipe struct {
	Name string `json:"name"`
	// About says where what the file has comes from, and what is estimated.
	About []string `json:"about"`
	// Countries are where the phone was approved for sale, with the record that says so.
	Countries map[string]string `json:"countries,omitempty"`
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
	// StorageGB is what the phone is sold with, and FileSystems what its table of partitions
	// (fstab) does not say of the types of "/", "/vendor" and "/data".
	StorageGB   int               `json:"storage_gb"`
	FileSystems map[string]string `json:"file_systems,omitempty"`
	// Memory are lines of /proc/meminfo, in kB, that are not to be estimated.
	Memory map[string]int `json:"memory,omitempty"`

	// Cores and Timer are what the device tree does not say, or says of another version of
	// the chip.
	Cores []Core `json:"cores,omitempty"`
	Timer int    `json:"timer_hz,omitempty"`
	// Revisions are those of its cores, by their kind, as Arm writes them: r1p2. Without
	// one, it is that of coreKinds.
	Revisions map[string]string `json:"revisions,omitempty"`
	// Announces and Hides are what Linux says that its processor can do, and not, unlike what
	// others with the same cores and the same kernel say. See announced.
	Announces []string `json:"announces,omitempty"`
	Hides     []string `json:"hides,omitempty"`

	// BatteryMAh is what its battery holds, and Governor what chooses the speeds of its
	// cores, if its system does not say it.
	BatteryMAh int    `json:"battery_mah"`
	Governor   string `json:"governor,omitempty"`
	// GPU is what the driver of the system says of itself.
	GPU      *emulator.GPU      `json:"gpu,omitempty"`
	Refresh  int32              `json:"refresh,omitempty"`
	Widevine *emulator.Widevine `json:"widevine,omitempty"`
	// Features, Cameras and Codecs are what the phone has of them.
	Features map[string]int32  `json:"features,omitempty"`
	Cameras  []emulator.Camera `json:"cameras,omitempty"`
	Codecs   []emulator.Codec  `json:"codecs,omitempty"`
	// Together is how its cores are put together, if no device tree of its system says it.
	Together *emulator.Cores `json:"together,omitempty"`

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
		{"memory_gb", r.MemoryGB > 0}, {"mem_total_kb", r.MemTotalKB > 0}, {"storage_gb", r.StorageGB >= 32}} {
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
	if d.Files, d.CPU, err = r.processor(src, d.Properties["ro.board.platform"], release, &notes); err != nil {
		return nil, notes, err
	}
	d.Files["/proc/version"], d.KernelRelease, d.KernelVersion = banner+"\n", release, version
	if d.Files["/proc/meminfo"], err = r.meminfo(release); err != nil {
		return nil, notes, err
	}
	d.StorageGB, d.Countries, d.BatteryMAh, d.GPU = r.StorageGB, r.Countries, r.BatteryMAh, r.GPU
	d.Features, d.Cameras, d.Codecs, d.Refresh, d.Widevine = r.Features, r.Cameras, r.Codecs, r.Refresh, r.Widevine
	if d.CPU != nil {
		if d.CPU.Governor, err = r.governor(src, &notes, d.Properties["ro.board.platform"], d.Properties["ro.hardware"], d.Properties["ro.soc.model"]); err != nil {
			return nil, notes, err
		}
	}
	if d.FileSystems, err = r.fileSystems(src, d.Properties["ro.hardware"], d.Properties["ro.board.platform"], &notes); err != nil {
		return nil, notes, err
	}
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

// fileSystems are those of the table of partitions. Of several types for one, which are
// tried in their order, the first is taken.
func (r *Recipe) fileSystems(src *source, hardware, platform string, notes *[]string) (map[string]string, error) {
	types := map[string]string{}
	maps.Copy(types, r.FileSystems)
	tables := src.matching(func(f string) bool {
		dir, name := path.Split(f)
		return (name == "fstab."+hardware || name == "fstab."+platform || name == "fstab.default") && (dir == "vendor/etc/" || dir == "odm/etc/" || strings.HasSuffix(dir, "ramdisk/") || strings.HasSuffix(dir, "ramdisk/first_stage_ramdisk/"))
	})
	for _, f := range tables {
		b, err := src.read(f)
		if err != nil {
			return nil, err
		}
		for line := range strings.Lines(string(b)) {
			p := strings.Fields(line)
			if len(p) < 4 || strings.HasPrefix(p[0], "#") {
				continue
			}
			at := map[string]string{"/": "/", "/system": "/", "/vendor": "/vendor", "/data": "/data"}[p[1]]
			if at != "" && types[at] == "" && slices.Contains([]string{"ext4", "f2fs", "erofs"}, p[2]) {
				types[at] = p[2]
			}
		}
	}
	for _, at := range []string{"/", "/vendor", "/data"} {
		if types[at] == "" {
			*notes = append(*notes, "the type of the file system of "+at+" is not known: say it in file_systems")
		}
	}
	return types, nil
}

// processor joins the device tree and the recipe, which wins.
func (r *Recipe) processor(src *source, platform, release string, notes *[]string) (map[string]string, *emulator.Cores, error) {
	var tree []Core
	var at *node // the tree they are of
	timer := 0
	trees := func(kind string) []string {
		return src.matching(func(f string) bool {
			return strings.HasSuffix(f, kind) && (strings.HasPrefix(f, "boot/") || strings.HasPrefix(f, "vendor_boot/") || strings.HasPrefix(f, "vendor_kernel_boot/")) || f == kind
		})
	}
	files := slices.Concat(trees(".dts"), trees(".dtb"), trees("/dtb.img"), trees("aosp-device-tree/prebuilts/dtb.img")) // the same ones, as text and not
	// A system for phones of several chips has the trees of all: those with the name of this
	// one's go before.
	ours := regexp.MustCompile(`(^|[^a-z0-9])` + regexp.QuoteMeta(platform) + `[^a-z0-9]`)
	slices.SortStableFunc(files, func(a, b string) int {
		rank := map[bool]int{true: 0, false: 1}
		return rank[platform != "" && ours.MatchString(a)] - rank[platform != "" && ours.MatchString(b)]
	})
	for _, f := range files {
		b, err := src.read(f)
		if err != nil {
			return nil, nil, err
		}
		parse := parseTree
		if !strings.HasSuffix(f, ".dts") {
			parse = parseBlob
		}
		root, err := parse(b)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", f, err)
		}
		if tree, timer = processor(root); len(tree) > 0 {
			at = root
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
			return nil, nil, err
		}
	}
	if len(cores) == 0 {
		return nil, nil, fmt.Errorf("no device tree says which cores there are: say cores and timer_hz")
	}
	out, err := r.cpuFiles(cores, timer, release)
	if err != nil {
		return nil, nil, err
	}
	together, right := layout(at, cores)
	for i := 0; i < len(files) && (!right || len(together.Capacity) == 0); i++ { // that of another chip: one of the others may be this one's
		b, err := src.read(files[i])
		if err != nil {
			return nil, nil, err
		}
		parse := parseTree
		if !strings.HasSuffix(files[i], ".dts") {
			parse = parseBlob
		}
		if root, err := parse(b); err == nil {
			if other, fits := layout(root, cores); fits && (!right || len(other.Capacity) > 0) {
				together, right = other, true
			}
		}
	}
	if r.Together != nil {
		if len(r.Together.Clusters) != len(together.Clusters) {
			return nil, nil, fmt.Errorf("together is of %d cores", len(r.Together.Clusters))
		}
		together, right = &emulator.Cores{Clusters: r.Together.Clusters, Capacity: r.Together.Capacity}, true
	}
	if !right {
		*notes = append(*notes, "no device tree says how its cores are put together: those of one speed are taken for a cluster")
	}
	return out, together, nil
}

// join gives the recipe's cores what only the device tree says of them. They have to agree
// on which there are.
func join(cores, tree []Core, notes *[]string) error {
	if len(tree) == 0 {
		return nil
	}
	named := tree[0].Kind != "" && !strings.HasPrefix(tree[0].Kind, "armv")
	sameGroups := slices.EqualFunc(cores, tree, func(a, b Core) bool { return a.Count == b.Count })
	if !named && !sameGroups || strings.HasPrefix(tree[0].Kind, "qcom,") { // Qualcomm's say how many, and no more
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
	// Those of a kind may be of several speeds, of which the tree does not tell.
	byKind := func(list []Core) (all []Core) {
		for _, c := range list {
			k := cmp.Or(c.InTree, c.Kind)
			if n := len(all); n > 0 && all[n-1].Kind == k {
				all[n-1].Count += c.Count
				continue
			}
			all = append(all, Core{Kind: k, Count: c.Count})
		}
		return all
	}
	if len(tree) < len(cores) && slices.Equal(byKind(cores), byKind(tree)) {
		return nil
	}
	if len(tree) != len(cores) {
		return fmt.Errorf("the recipe's cores are not those of the device tree: %+v", tree)
	}
	for i := range cores {
		c, t := &cores[i], tree[i]
		switch {
		case named && t.Kind != cmp.Or(c.InTree, c.Kind) || t.Count != c.Count:
			return fmt.Errorf("the recipe's cores are not those of the device tree: %+v", tree)
		case c.Min == 0 && c.Max == 0:
			c.Min, c.Max = t.Min, t.Max
		case t.Max != 0 && (c.Min != t.Min || c.Max != t.Max):
			*notes = append(*notes, fmt.Sprintf("the %d %s go from %d to %d kHz in the recipe, and from %d to %d in the device tree", c.Count, c.Kind, c.Min, c.Max, t.Min, t.Max))
		}
	}
	return nil
}

// What /proc/meminfo has of a phone of 8 GB that is in use, in kB, in the order of Linux.
// It is estimated. What is the same in any is fixed.
var memoryOf8GB = []struct {
	name  string
	kB    int
	fixed bool
}{{"MemTotal", 0, true}, {"MemFree", 524288, false}, {"MemAvailable", 3670016, false}, {"Buffers", 6144, false}, {"Cached", 3145728, false}, {"SwapCached", 24576, false}, {"Active", 1835008, false},
	{"Inactive", 2883584, false}, {"Active(anon)", 819200, false}, {"Inactive(anon)", 1032192, false}, {"Active(file)", 1015808, false}, {"Inactive(file)", 1851392, false}, {"Unevictable", 180224, false},
	{"Mlocked", 147456, false}, {"SwapTotal", 4194300, false}, {"SwapFree", 3145728, false}, {"Dirty", 512, false}, {"Writeback", 0, true}, {"AnonPages", 1703936, false}, {"Mapped", 917504, false}, {"Shmem", 32768, false},
	{"KReclaimable", 311296, false}, {"Slab", 622592, false}, {"SReclaimable", 163840, false}, {"SUnreclaim", 458752, false}, {"KernelStack", 57344, false}, {"ShadowCallStack", 14336, false}, {"PageTables", 114688, false},
	{"SecPageTables", 0, true}, {"NFS_Unstable", 0, true}, {"Bounce", 0, true}, {"WritebackTmp", 0, true}, {"CommitLimit", 0, true}, {"Committed_AS", 98566144, false}, {"VmallocTotal", 263061440, true}, {"VmallocUsed", 163840, false},
	{"VmallocChunk", 0, true}, {"Percpu", 16384, false}, {"AnonHugePages", 0, true}, {"ShmemHugePages", 0, true}, {"ShmemPmdMapped", 0, true}, {"FileHugePages", 0, true}, {"FilePmdMapped", 0, true},
	{"CmaTotal", 327680, false}, {"CmaFree", 16384, false}}

// meminfo is that of a kernel, by its version, of which a line depends.
func (r *Recipe) meminfo(release string) (string, error) {
	var b strings.Builder
	said, swap := 0, 0
	for _, m := range memoryOf8GB {
		kB := m.kB
		if !m.fixed {
			kB = kB * r.MemoryGB / 8 / 4 * 4
		}
		switch m.name {
		case "MemTotal":
			kB = r.MemTotalKB
		case "CommitLimit":
			kB = swap + r.MemTotalKB/2
		case "SecPageTables": // since 6.1
			var major, minor int
			if fmt.Sscanf(release, "%d.%d", &major, &minor); major < 6 || major == 6 && minor < 1 {
				continue
			}
		}
		if v, ok := r.Memory[m.name]; ok {
			kB = v
			said++
		}
		if m.name == "SwapTotal" {
			swap = kB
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

// governor is what the start-up scripts of the system choose for the speeds of the cores.
func (r *Recipe) governor(src *source, notes *[]string, names ...string) (string, error) {
	if r.Governor != "" {
		return r.Governor, nil
	}
	names = append(names, r.Boot["ro.boot.product.vendor.sku"])
	for i := range names {
		names[i] = regexp.QuoteMeta(strings.ToLower(names[i]))
	}
	names = slices.DeleteFunc(names, func(s string) bool { return s == "" })
	ours := regexp.MustCompile(`^vendor/.*(post_boot-(` + strings.Join(names, "|") + `)([-_]\w+)*\.sh|/init\.(` + strings.Join(names, "|") + `)[\w.]*\.rc)$`)
	files := src.matching(func(f string) bool { return ours.MatchString(f) && !strings.Contains(f, "usb") })
	files = append(files, src.matching(func(f string) bool { return f == "vendor/bin/init.qcom.post_boot.sh" })...)
	chosen := regexp.MustCompile(`(?m)(?:echo\s+"?([\w-]+)"?\s*>\s*|write\s+)/sys/\S*scaling_governor(?:\s+([\w-]+))?`)
	for _, f := range files {
		b, err := src.read(f)
		if err != nil {
			return "", err
		}
		found := ""
		for _, m := range chosen.FindAllSubmatch(b, -1) {
			if g := cmp.Or(string(m[1]), string(m[2])); found != "walt" && g != "" { // which has another one for when it is not there
				found = g
			}
		}
		if found != "" {
			if strings.HasSuffix(f, "init.qcom.post_boot.sh") {
				found = "schedutil" // it has those of all the chips there were
			}
			return found, nil
		}
	}
	*notes = append(*notes, "what chooses the speeds of the cores is not known: say governor")
	return "", nil
}
