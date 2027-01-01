package main

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/suelsilva/gonidbg/emulator"
)

const banner = "Linux version 6.1.0-test (build-user@build-host) (clang) #1 SMP PREEMPT Wed Oct  2 10:06:03 UTC 2024"

func zipped(s string) string {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	_, _ = z.Write([]byte(s))
	_ = z.Close()
	return b.String()
}

// system is a small one: of two phones, with what makes the real ones hard.
func system() map[string]string {
	return map[string]string{
		"system/system/build.prop": "# a comment\nro.build.id=ID1\nro.build.display.id=ID1\nro.build.version.sdk=34\nro.build.version.release_or_codename=14\nro.build.version.incremental=7\n" +
			"ro.build.type=user\nro.build.tags=release-keys\nro.product.property_source_order=odm,vendor,system\nro.product.system.manufacturer=Maker\nro.product.system.model=mainline\nro.sf.lcd_density=1\nro.soc.manufacturer=Chips\nro.soc.model=C1\n" +
			"ro.zygote=zygote64_32\nro.system.product.cpu.abilist=arm64-v8a\n",
		"vendor/build.prop": "ro.product.vendor.model=both\nro.vendor.secret=1\nro.vendor.build.id=V1\nro.build.display.id=vendor\nro.build.ab_update=true\nro.serialno=ABC\n" +
			"import /vendor/build_${ro.boot.product.hardware.sku}.prop\nimport /vendor/missing.prop\nro.sf.lcd_density=2\nro.board.platform=chip\n",
		"vendor/build_one.prop": "ro.product.vendor.brand=Brand\nro.product.vendor.device=one\nro.product.vendor.model=M-1\nro.product.vendor.name=one_global\nro.sf.lcd_density=9\n" +
			"ro.vendor.build.fingerprint=Brand/one_global/one:14/ID1/7:user/release-keys\n",
		"vendor/default.prop":          "ro.sf.lcd_density=7\nro.first=default\nro.board.platform=other\n",
		"vendor/build_two.prop":        "ro.product.vendor.brand=Other\n",
		"vendor/odm/etc/build.prop":    "ro.odm.product.cpu.abilist=arm64-v8a,armeabi-v7a\nro.odm.product.cpu.abilist32=armeabi-v7a\nro.odm.product.cpu.abilist64=arm64-v8a\n",
		"product/etc/build.prop":       "ro.sf.lcd_density=3\npersist.sys.usb.config=mtp\n",
		"more/cust.prop":               "ro.more=yes\n",
		"vendor/etc/fstab.chip":        "# <src> <mnt_point> <type> <flags>\n#x /data ext4 ro\nsystem /system erofs ro wait\nsystem /system ext4 ro wait\n/dev/x /data f2fs noatime wait\nx /vendor swap a b\nbad\n",
		"vendor/etc/fstab.enableswap":  "",
		"boot/kernel":                  "MZ\x1f\x8b\x08 not one" + zipped("Linux version %s\x00.."+banner+"\n\x00"),
		"dtbo/dts/01.dts":              "/ {\n\tcpus {\n\t};\n};\n",
		"vendor_boot/dts/01_board.dts": tree,
	}
}

const tree = `/dts-v1/;

/ {
	compatible = "maker,board";

	ems {
		cpus {
			cpu@0 {
				energy = <0x01>;
			};
		};
	};

	cpus {
		cpu@0 {
			device_type = "cpu";
			compatible = "arm,ananke\0arm,armv8";
			operating-points-v2 = <0x17>;
		};
		cpu@100 {
			device_type = "cpu";
			compatible = "arm,cortex-a55";
			operating-points-v2 = <0x17>;
		};
		cpu@200 {
			device_type = "cpu";
			compatible = "arm,hercules\0arm,armv8";
		};
		l3@0 {
			device_type = "cache";
		};
	};

	table {
		compatible = "operating-points-v2";
		phandle = <0x17>;
		opp0 {
			opp-hz = <0x00 0x77359400>;
		};
		opp1 {
			opp-hz = <0x00 0x1dcd6500>;
		};
	};

	speeds {
		compatible = "samsung,exynos-cpufreq";
		domain@1 {
			sibling-cpus = "2";
			max-freq = <0x29f630>;
			min-freq = <0x82208>;
		};
	};

	timer {
		compatible = "arm,armv8-timer";
		clock-frequency = <0x186a000>;
	};
};
`

func recipe() map[string]any {
	return map[string]any{"name": "one", "about": []string{"A phone."}, "boot": map[string]string{"ro.boot.product.hardware.sku": "one"}, "also": []string{"more/cust.prop"}, "locale": "pt-BR", "time_zone": "America/Sao_Paulo",
		"set": []string{"ro.maker=${ro.product.brand}-${ro.build.id}"}, "screen": map[string]int{"width": 1080, "height": 2340, "bars_dp": 72},
		"memory_gb": 4, "storage_gb": 128, "mem_total_kb": 3800000, "memory": map[string]int{"Dirty": 77}, "sensors": []emulator.Sensor{{Name: "A", Vendor: "B", Type: 1, StringType: "s", Mode: "continuous", MinDelay: 1}}}
}

// made runs the command with the system and the recipe, and gives what it wrote and said.
func made(t *testing.T, files map[string]string, r map[string]any) (*emulator.Device, string) {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		name = filepath.Join(dir, "system", filepath.FromSlash(name))
		_ = os.MkdirAll(filepath.Dir(name), 0o755)
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := r["source"]; !ok {
		r["source"] = filepath.Join(dir, "system")
	}
	b, _ := json.Marshal(r)
	file, out := filepath.Join(dir, "recipe.json"), filepath.Join(dir, "device.json")
	_ = os.WriteFile(file, b, 0o600)
	var said bytes.Buffer
	if run([]string{"-o", out, file}, &said, &said) != 0 {
		return nil, said.String()
	}
	if run([]string{"-check", "-o", out, file}, &said, &said) != 0 {
		t.Errorf("it is not what it wrote: %s", said.String())
	}
	d, err := emulator.ReadDevice(out)
	if err != nil {
		t.Fatal(err)
	}
	return d, said.String()
}

func TestDeviceOfASystem(t *testing.T) {
	d, said := made(t, system(), recipe())
	if d == nil {
		t.Fatal(said)
	}
	for k, want := range map[string]string{
		"ro.product.model": "M-1", "ro.product.manufacturer": "Maker", "ro.product.brand": "Brand", // of the variant, or of the system
		"ro.build.fingerprint": "Brand/one_global/one:14/ID1/7:user/release-keys",
		"ro.build.display.id":  "ID1", "ro.build.ab_update": "true", // the vendor adds to ro.build, and does not change it
		"ro.sf.lcd_density":        "3", // the last wins
		"ro.product.cpu.abilist32": "armeabi-v7a", "ro.product.cpu.abilist": "arm64-v8a,armeabi-v7a",
		"ro.first": "default", "ro.board.platform": "chip",
		"ro.more": "yes", "ro.maker": "Brand-ID1", "ro.hardware": "chip", "persist.sys.locale": "pt-BR", "persist.sys.usb.config": "none",
		"init.svc.zygote_secondary": "running", "ro.vendor.build.id": "V1",
		"ro.vendor.secret": "", "ro.serialno": "", // not to be read, and of one phone
	} {
		if v := d.Properties[k]; v != want {
			t.Errorf("%s = %q, want %q", k, v, want)
		}
	}
	if d.KernelRelease != "6.1.0-test" || !strings.HasPrefix(d.KernelVersion, "#1 SMP") || d.Files["/proc/version"] != banner+"\n" {
		t.Errorf("kernel %q %q %q", d.KernelRelease, d.KernelVersion, d.Files["/proc/version"])
	}
	for file, want := range map[string]string{"possible": "0-2", "cpu0/cpufreq/cpuinfo_min_freq": "500000", "cpu1/cpufreq/cpuinfo_max_freq": "2000000", "cpu2/cpufreq/cpuinfo_max_freq": "2750000"} {
		if d.Files[cpuDir+"/"+file] != want+"\n" {
			t.Errorf("%s: %q", file, d.Files[cpuDir+"/"+file])
		}
	}
	if s := d.Files["/proc/cpuinfo"]; strings.Count(s, "0xd05") != 2 || strings.Count(s, "0xd41") != 1 || strings.Count(s, ": 51.20\n") != 3 {
		t.Error(s)
	}
	if want := map[string]string{"/": "erofs", "/data": "f2fs"}; d.StorageGB != 128 || !maps.Equal(d.FileSystems, want) || !strings.Contains(said, "file system of /vendor is not known") {
		t.Errorf("%d GB, %v", d.StorageGB, d.FileSystems)
	}
	if s := d.Files["/proc/meminfo"]; !strings.Contains(s, "SecPageTables:         0 kB\n") || !strings.Contains(s, "CommitLimit:     3997148 kB\n") || strings.Count(s, "\n") != 45 {
		t.Error(s)
	}
	if s := d.Files["/proc/meminfo"]; !strings.Contains(s, "MemTotal:        3800000 kB\n") || !strings.Contains(s, "Dirty:                77 kB\n") || !strings.Contains(s, "Cached:          1572864 kB\n") {
		t.Error(s)
	}
	if !strings.Contains(said, "ro.serialno is of one phone") {
		t.Error(said)
	}
	// The emulator takes it.
	e, err := emulator.New(emulator.Config{Device: d, AssetRoot: "../../assets"})
	if err != nil {
		t.Fatal(err)
	}
	e.Close()
}

// What the system does not say is asked for, and never made up.
func TestWhatIsNotInTheSystem(t *testing.T) {
	for want, change := range map[string]func(f map[string]string, r map[string]any){
		"no device tree says": func(f map[string]string, r map[string]any) { delete(f, "vendor_boot/dts/01_board.dts") },
		"say timer_hz": func(f map[string]string, r map[string]any) {
			r["cores"] = one55
			delete(f, "vendor_boot/dts/01_board.dts")
		},
		"say min_khz":                 func(f map[string]string, r map[string]any) { edit(f, "opp-hz", "opp-khz") },
		`no core "cortex-z9"`:         func(f map[string]string, r map[string]any) { edit(f, "arm,hercules", "arm,cortex-z9") },
		"not those of the device":     func(f map[string]string, r map[string]any) { r["cores"] = one55 },
		"ends inside a node":          func(f map[string]string, r map[string]any) { edit(f, "\t};\n};\n", "\t};\n") },
		"more nodes end":              func(f map[string]string, r map[string]any) { edit(f, "/dts-v1/;", "};") },
		"does not say its version":    func(f map[string]string, r map[string]any) { f["boot/kernel"] = zipped("nothing") },
		"no kernel":                   func(f map[string]string, r map[string]any) { delete(f, "boot/kernel") },
		"say hardware, of enableswap": func(f map[string]string, r map[string]any) { delete(f, "vendor/etc/fstab.chip") },
		"of one, two":                 func(f map[string]string, r map[string]any) { delete(r, "boot") },
		"does not say ro.product": func(f map[string]string, r map[string]any) {
			r["boot"] = map[string]string{"ro.boot.product.hardware.sku": "two"}
		},
		"does not say ro.soc.model": func(f map[string]string, r map[string]any) {
			f["system/system/build.prop"] = strings.ReplaceAll(f["system/system/build.prop"], "ro.soc.model=C1\n", "")
		},
		"files of properties": func(f map[string]string, r map[string]any) {
			delete(f, "vendor/build.prop")
			delete(f, "vendor/default.prop")
			delete(f, "product/etc/build.prop")
		},
		"is not in the system":       func(f map[string]string, r map[string]any) { r["also"] = []string{"../recipe.json"} },
		"not a property of the boot": func(f map[string]string, r map[string]any) { r["boot"] = map[string]string{"ro.x": "1"} },
		"not name=value":             func(f map[string]string, r map[string]any) { r["set"] = []string{"x"} },
		"a line that is not":         func(f map[string]string, r map[string]any) { r["memory"] = map[string]int{"Memtotal": 1} },
		"more than 4 GB":             func(f map[string]string, r map[string]any) { r["mem_total_kb"] = 5 << 20 },
		"has no locale":              func(f map[string]string, r map[string]any) { delete(r, "locale") },
		"unknown field":              func(f map[string]string, r map[string]any) { r["sensor"] = 1 },
		"no source":                  func(f map[string]string, r map[string]any) { r["source"] = "" },
	} {
		f, r := system(), recipe()
		change(f, r)
		if d, said := made(t, f, r); d != nil || !strings.Contains(said, want) {
			t.Errorf("%s: %s", want, said)
		}
	}
	r := recipe()
	delete(r, "sensors")
	if d, said := made(t, system(), r); d == nil || !strings.Contains(said, "it has no sensors") {
		t.Error(said)
	}
	r = recipe()
	r["cores"] = []Core{{Kind: "cortex-a55", Count: 2}, {Kind: "cortex-a78", Count: 1, Min: 1, Max: 3000000}}
	if d, said := made(t, system(), r); d == nil || !strings.Contains(said, "to 3000000 kHz in the recipe") || d.Files[cpuDir+"/cpu1/cpufreq/cpuinfo_max_freq"] != "2000000\n" {
		t.Error(said)
	}
}

// What says which phone it is may be in /odm, which is a link to /vendor/odm in the
// phones without a partition for it, and in /system, which is inside its partition.
func TestPhoneOfOtherParts(t *testing.T) {
	f := system()
	f["vendor/odm/etc/build.prop"] += "ro.product.odm.model=all\nimport /odm/etc/${ro.boot.product.hardware.sku}_build.prop\n"
	f["vendor/odm/etc/one_build.prop"] = "ro.product.odm.model=M-1-ODM\n"
	d, said := made(t, f, recipe())
	if d == nil || d.Properties["ro.product.model"] != "M-1-ODM" {
		t.Fatal(said)
	}
	f["system/system/build.prop"] += "import /system/build_${ro.boot.product.hardware.sku}.prop\n"
	f["system/system/build_one.prop"] = "ro.of.system=yes\n"
	if d, said = made(t, f, recipe()); d == nil || d.Properties["ro.of.system"] != "yes" {
		t.Fatal(said)
	}
	r := recipe()
	delete(r, "boot")
	delete(f, "vendor/build_one.prop")
	delete(f, "vendor/build_two.prop")
	if _, said = made(t, f, r); !strings.Contains(said, "ro.boot.product.hardware.sku, of one") {
		t.Error(said)
	}
}

var one55 = []Core{{Kind: "cortex-a55", Count: 1, Min: 1, Max: 2}}

func edit(f map[string]string, old, new string) {
	f["vendor_boot/dts/01_board.dts"] = strings.ReplaceAll(tree, old, new)
}

// Cores of one kind may have two speeds.
func TestCoresOfTwoSpeeds(t *testing.T) {
	root, err := parseTree([]byte(strings.Replace(strings.ReplaceAll(tree, "arm,hercules", "arm,ananke"), "<0x82208>", "<0x7a120>", 1))) // the least is the same
	if err != nil {
		t.Fatal(err)
	}
	cores, timer := processor(root)
	if want := []Core{{Kind: "cortex-a55", Count: 2, Min: 500000, Max: 2000000}, {Kind: "cortex-a55", Count: 1, Min: 500000, Max: 2750000}}; !reflect.DeepEqual(cores, want) || timer != 25600000 {
		t.Errorf("%+v, %d Hz", cores, timer)
	}
}

// A tree that says nonsense of its cores is no reason to fail badly.
func TestCoresThatThereAreNot(t *testing.T) {
	for _, which := range []string{"-3-1", "2-900", "7", "x", ""} {
		root, err := parseTree([]byte(strings.Replace(tree, `sibling-cpus = "2"`, `sibling-cpus = "`+which+`"`, 1)))
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		cores, _ := processor(root)
		for _, c := range cores {
			n += c.Count
		}
		if n != 3 {
			t.Errorf("%q: %+v", which, cores)
		}
	}
}

// Qualcomm's trees say only how many cores there are.
// A device tree may have a wrong name for the cores: the recipe says which.
func TestCoresThatTheTreeMisnames(t *testing.T) {
	tree := []Core{{Kind: "cortex-a55", Count: 6, Min: 5, Max: 20}, {Kind: "cortex-a76", Count: 2, Min: 6, Max: 24}}
	cores := []Core{{Kind: "cortex-a55", Count: 6}, {Kind: "cortex-a78", Count: 2}}
	var notes []string
	if err := join(cores, tree, &notes); err == nil {
		t.Error("the names are not the same")
	}
	cores[1].InTree = "cortex-a76"
	if err := join(cores, tree, &notes); err != nil || cores[1].Max != 24 || cores[1].Kind != "cortex-a78" {
		t.Errorf("%+v (%v)", cores, err)
	}
	if cores[1].InTree = "cortex-a75"; join(cores, tree, &notes) == nil {
		t.Error("the name is another in the tree")
	}
	// Some of a kind are faster, and the tree has them together.
	cores = []Core{{Kind: "cortex-a55", Count: 6}, {Kind: "cortex-a76", Count: 1}, {Kind: "cortex-a76", Count: 1}}
	if err := join(cores, tree, &notes); err != nil {
		t.Error(err)
	}
	if cores[2].Count = 2; join(cores, tree, &notes) == nil {
		t.Error("there are more in the recipe")
	}
	if err := join(cores, []Core{{Count: 9}}, &notes); err != nil {
		t.Errorf("a tree that does not name them: %v", err)
	}
	// It may say how fast those that it does not name are.
	tree = []Core{{Kind: "armv9", Count: 4, Min: 3, Max: 17}, {Kind: "armv9", Count: 1, Min: 5, Max: 29}}
	cores = []Core{{Kind: "cortex-a510", Count: 4}, {Kind: "cortex-x3", Count: 1}}
	if err := join(cores, tree, &notes); err != nil || cores[0].Max != 17 || cores[1].Min != 5 || cores[1].Kind != "cortex-x3" {
		t.Errorf("%+v (%v)", cores, err)
	}
}

// A kernel compressed with lz4: literals, a long one, and repetitions that overlap.
func TestKernelInLZ4(t *testing.T) {
	const text = "Linux version 6.1.99-test (a@b) (clang) #1 SMP PREEMPT Thu"
	// Seven times "ab" as two letters and 12 that repeat them, and then the text, which is
	// longer than 15 and ends the block.
	block := append([]byte{0x28, 'a', 'b', 2, 0, 0xf0, byte(len(text) - 15)}, text...)
	image := binary.LittleEndian.AppendUint32(append([]byte("MZ.."), lz4Magic...), uint32(len(block)))
	image = append(append(image, block...), 1, 2, 3)
	if got := string(unLZ4(image[8:])); got != "ababababababab"+text {
		t.Errorf("%q", got)
	}
	banner, release, version, err := kernelBanner(image)
	if err != nil || banner != text || release != "6.1.99-test" || version != "#1 SMP PREEMPT Thu" {
		t.Errorf("%q %q %q (%v)", banner, release, version, err)
	}
	for _, bad := range [][]byte{{0xf0}, {0xf0, 255}, {0x20, 'a'}, {0x10, 'a', 1}, {0x10, 'a', 0, 0}, {0x10, 'a', 2, 0}, {0x1f, 'a', 1, 0, 255}, {}} {
		if out, ok := unLZ4Block(bad, 100); ok {
			t.Errorf("%x is %q", bad, out)
		}
	}
	if out, ok := unLZ4Block([]byte{0x1f, 'a', 1, 0, 200, 0x10, 'b'}, 100); ok || len(out) > 100 {
		t.Errorf("%d bytes, of 100 at most", len(out))
	}
	if _, _, _, err := kernelBanner(append(append([]byte{}, lz4Magic...), 9, 0, 0, 0, 1)); err == nil {
		t.Error("a block that is not all there has a version")
	}
}

func TestCoresOfQualcomm(t *testing.T) {
	for _, name := range []string{"qcom,kryo", "arm,armv8"} {
		coresOfQualcomm(t, name)
	}
}

func coresOfQualcomm(t *testing.T, name string) {
	f, r := system(), recipe()
	f["vendor_boot/dts/01_board.dts"] = strings.NewReplacer("arm,ananke", name, "arm,hercules", name, "arm,cortex-a55", name).Replace(tree)
	r["cores"] = []Core{{Kind: "cortex-a55", Count: 1, Min: 1000, Max: 2000}, {Kind: "cortex-a78", Count: 2, Min: 3000, Max: 4000}}
	if d, said := made(t, f, r); d == nil || strings.Count(d.Files["/proc/cpuinfo"], "0xd41") != 2 || d.Files[cpuDir+"/cpu1/cpufreq/cpuinfo_max_freq"] != "4000\n" {
		t.Error(said)
	}
	r["cores"] = []Core{{Kind: "cortex-a55", Count: 1, Min: 1000, Max: 2000}, {Kind: "cortex-a78", Count: 1, Min: 3000, Max: 4000}}
	if d, said := made(t, f, r); d != nil || !strings.Contains(said, "the recipe has 2 cores, and the device tree 3") {
		t.Error(said)
	}
}

// blob writes a device tree as dtc does.
func blob(root *node) []byte {
	be := binary.BigEndian
	var body, names []byte
	pad := func() {
		for len(body)%4 != 0 {
			body = append(body, 0)
		}
	}
	var add func(n *node)
	add = func(n *node) {
		body = append(append(be.AppendUint32(body, 1), n.name...), 0)
		pad()
		body = be.AppendUint32(body, 4) // nothing
		for k, v := range n.props {
			var value []byte
			if s := n.strings(k); s != nil {
				value = []byte(strings.Join(s, "\x00") + "\x00")
			} else {
				for _, c := range strings.Fields(strings.Trim(v, "<>")) {
					x, _ := strconv.ParseUint(c, 0, 32)
					value = be.AppendUint32(value, uint32(x))
				}
			}
			body = be.AppendUint32(be.AppendUint32(be.AppendUint32(body, 3), uint32(len(value))), uint32(len(names)))
			body = append(body, value...)
			pad()
			names = append(append(names, k...), 0)
		}
		for _, c := range n.children {
			add(c)
		}
		body = be.AppendUint32(body, 2)
	}
	add(root)
	body = be.AppendUint32(body, 9)
	head := make([]byte, 40)
	for i, v := range []int{0xd00dfeed, 40 + len(body) + len(names), 40, 40 + len(body)} {
		be.PutUint32(head[4*i:], uint32(v))
	}
	return append(append(head, body...), names...)
}

// A tree that is not text says the same. A broken one is refused, wherever it is broken.
func TestBlobOfATree(t *testing.T) {
	text, err := parseTree([]byte(tree))
	if err != nil {
		t.Fatal(err)
	}
	b := blob(text.children[0])
	f, r := system(), recipe()
	want, _ := made(t, f, r)
	delete(f, "vendor_boot/dts/01_board.dts")
	f["vendor_boot/dtb/01_board.dtb"] = string(b) + "what the image has after it"
	if d, said := made(t, f, recipe()); d == nil || !reflect.DeepEqual(d.Files, want.Files) {
		t.Fatal(said)
	}
	for n := range b {
		if _, err := parseBlob(b[:n]); err == nil {
			t.Fatalf("the first %d bytes of %d are a tree", n, len(b))
		}
	}
	random := rand.New(rand.NewSource(1))
	for range 20000 {
		broken := bytes.Clone(b)
		for range 1 + random.Intn(4) {
			broken[random.Intn(len(broken))] = byte(random.Intn(256))
		}
		if root, err := parseBlob(broken); err == nil {
			processor(root)
		}
	}
}

// Samsung's older trees call the same thing by another name.
func TestSpeedsByAnotherName(t *testing.T) {
	f := system()
	edit(f, "samsung,exynos-cpufreq", "samsung,exynos-acme")
	if d, said := made(t, f, recipe()); d == nil || d.Files[cpuDir+"/cpu2/cpufreq/cpuinfo_max_freq"] != "2750000\n" {
		t.Error(said)
	}
}

// The trees may come in an image, and Samsung's may have the speeds in a table.
func TestTreeOfTenCores(t *testing.T) {
	var cpus strings.Builder
	for i := range 10 {
		kind := "arm,heyes"
		if i == 9 {
			kind = "arm,hunter-elp"
		} else if i > 3 {
			kind = "arm,hunter-lf"
		}
		fmt.Fprintf(&cpus, "\tcpu@%d00 {\n\t\tdevice_type = \"cpu\";\n\t\tcompatible = \"%s\\0arm,armv9\";\n\t};\n", i, kind)
	}
	domain := func(n int, which, table string) string {
		return fmt.Sprintf("\tdomain@%d {\n\t\tsibling-cpus = \"%s\";\n\t\tmin-freq = <0x61a80>;\n\t\tfreq-table = <%s>;\n\t};\n", n, which, table)
	}
	root, err := parseTree([]byte("/ {\ncpus {\n" + cpus.String() + "};\nf {\n\tcompatible = \"samsung,exynos-cpufreq\";\n" + domain(0, "0-3", "0x61a80 0x1de840") + domain(1, "4-8", "0x61a80 0x278d00") +
		domain(2, "9", "0x61a80 0x2ee000") + "};\ntimer {\n\tcompatible = \"arm,armv8-timer\";\n\tclock-frequency = <0x186a000>;\n};\n};\n"))
	if err != nil {
		t.Fatal(err)
	}
	f := system()
	delete(f, "vendor_boot/dts/01_board.dts")
	f["aosp-device-tree/prebuilts/dtb.img"] = "a head of some bytes" + string(blob(root.children[0]))
	d, said := made(t, f, recipe())
	if d == nil {
		t.Fatal(said)
	}
	info := d.Files["/proc/cpuinfo"]
	if strings.Count(info, "0xd80") != 4 || strings.Count(info, "0xd81") != 5 || strings.Count(info, "0xd82") != 1 || d.Files[cpuDir+"/possible"] != "0-9\n" || d.Files[cpuDir+"/cpu9/cpufreq/cpuinfo_max_freq"] != "3072000\n" {
		t.Errorf("%q\n%s", d.Files, said)
	}
}

// From an address it is the same, and what was kept is not asked for again.
func TestSystemAtAnAddress(t *testing.T) {
	files := system()
	files["vendor_boot/dts/01 board#é%41.dts"] = files["vendor_boot/dts/01_board.dts"]
	delete(files, "vendor_boot/dts/01_board.dts")
	list, asked := "", 0
	for f := range files {
		list += "./" + f + "\n"
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		asked++
		name := strings.TrimPrefix(q.URL.Path, "/dump/")
		text, ok := files[name]
		if name == "all_files.txt" {
			text, ok = list, true
		}
		if !ok || q.URL.RawQuery != "h=main" {
			http.NotFound(w, q)
			return
		}
		_, _ = w.Write([]byte(text))
	}))
	defer server.Close()
	want, said := made(t, files, recipe())
	if want == nil {
		t.Fatal(said)
	}
	cache := filepath.Join(t.TempDir(), "kept")
	for range 2 {
		src, err := openSource(server.URL+"/dump/{path}?h=main", cache)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(recipe())
		file := filepath.Join(t.TempDir(), "r.json")
		_ = os.WriteFile(file, b, 0o600)
		r, err := readRecipe(file)
		if err != nil {
			t.Fatal(err)
		}
		got, _, err := r.device(src)
		if err != nil || !reflect.DeepEqual(got.Properties, want.Properties) || !reflect.DeepEqual(got.Files, want.Files) {
			t.Fatal(err, differences(want, got))
		}
		server.Close() // the second time there is nobody to ask
	}
	if asked == 0 {
		t.Error("nothing was asked for")
	}
}

// The phones that come with the emulator are those of the recipes. Whether the rest of
// each is what its system says takes the network: mkdevice -check.
func TestRecipes(t *testing.T) {
	names := map[string]bool{"generic": true}
	files, _ := filepath.Glob("recipes/*.json")
	for _, file := range files {
		r, err := readRecipe(file)
		if err != nil {
			t.Fatal(err)
		}
		names[r.Name] = true
		d, err := emulator.KnownDevice(r.Name)
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Base(file) != r.Name+".json" || !reflect.DeepEqual(d.About, r.About) || !reflect.DeepEqual(d.Sensors, r.Sensors) || d.Screen != r.Screen || d.StorageGB != r.StorageGB || d.BatteryMAh != r.BatteryMAh || r.BatteryMAh < 2000 || d.CPU == nil || d.CPU.Governor == "" || len(d.CPU.Capacity) == 0 || slices.Max(d.CPU.Capacity) != 1024 || !maps.Equal(d.Countries, r.Countries) || len(d.FileSystems) != 3 {
			t.Errorf("%s: the phone is not that of the recipe: run mkdevice", r.Name)
		}
		if !reflect.DeepEqual(d.Widevine, r.Widevine) || r.Widevine != nil && r.Widevine.Level != "L1" || d.Refresh != r.Refresh || r.Refresh != 0 && (r.Refresh < 60 || r.Refresh > 165) || !reflect.DeepEqual(d.GPU, r.GPU) || !maps.Equal(d.Features, r.Features) || !reflect.DeepEqual(d.Cameras, r.Cameras) || !reflect.DeepEqual(d.Codecs, r.Codecs) {
			t.Errorf("%s: what it has is not that of the recipe: run mkdevice", r.Name)
		}
		if v := d.Features["android.hardware.vulkan.version"]; d.GPU == nil || d.GPU.Renderer == "" || d.GPU.Vulkan != fmt.Sprintf("%d.%d", v>>22, v>>12&1023) || len(d.Features) < 50 || len(d.Codecs) < 40 {
			t.Errorf("%s: %d features, %d codecs, Vulkan %#x and %+v", r.Name, len(d.Features), len(d.Codecs), v, d.GPU)
		}
		for i, c := range d.Cameras {
			if c.Width < 1000 || c.Height < 700 || c.Focal < 1 || c.Aperture < 1 || c.Aperture > 6 || i == 0 && c.Front {
				t.Errorf("%s: camera %d is %+v", r.Name, i, c)
			}
		}
		if m, err := r.meminfo(d.KernelRelease); err != nil || m != d.Files["/proc/meminfo"] {
			t.Errorf("%s: %v %s", r.Name, err, m)
		}
		n := 0
		cores := strings.Split(d.Files["/proc/cpuinfo"], "\n\n")
		for _, c := range r.Cores {
			k := coreKinds[c.Kind]
			if at := r.Revisions[c.Kind]; at != "" {
				_, _ = fmt.Sscanf(at, "r%dp%d", &k.variant, &k.revision)
			}
			for range c.Count {
				if want := fmt.Sprintf("CPU implementer\t: 0x%x\nCPU architecture: 8\nCPU variant\t: 0x%x\nCPU part\t: 0x%03x\nCPU revision\t: %d", k.maker, k.variant, k.part, k.revision); !strings.HasSuffix(cores[n], want) {
					t.Errorf("%s: core %d is not a %s: %s", r.Name, n, c.Kind, cores[n])
				}
				if speed := d.Files[fmt.Sprintf("%s/cpu%d/cpufreq/cpuinfo_max_freq", cpuDir, n)]; c.Max != 0 && speed != fmt.Sprintln(c.Max) {
					t.Errorf("%s: core %d goes to %s", r.Name, n, speed)
				}
				n++
			}
		}
		if n != 0 && n != len(cores)-1 {
			t.Errorf("%s: %d cores, and %d in the recipe", r.Name, len(cores)-1, n)
		}
		for _, line := range r.Set {
			if k, v, _ := strings.Cut(line, "="); d.Properties[k] != properties(d.Properties).expand(v) {
				t.Errorf("%s: %s = %q", r.Name, k, d.Properties[k])
			}
		}
	}
	for _, n := range emulator.KnownDevices() {
		if !names[n] {
			t.Errorf("%s has no recipe", n)
		}
	}
}

// What Linux says of a processor depends on its version too. Each of these was read in a
// phone: github.com/hrw/arm-socs-table and github.com/fastfetch-cli/fastfetch/issues/1529.
func TestAnnounced(t *testing.T) {
	const armv9 = "fp asimd evtstrm aes pmull sha1 sha2 crc32 atomics fphp asimdhp cpuid asimdrdm jscvt fcma lrcpc dcpop sha3 sm3 sm4 asimddp " +
		"sha512 asimdfhm dit uscat ilrcpc flagm"
	of := func(kinds ...string) (cores []Core) {
		for _, k := range kinds {
			cores = append(cores, Core{Kind: k, Count: 1, Min: 1, Max: 2})
		}
		return cores
	}
	gen2 := of("cortex-a510", "cortex-a710", "cortex-a715", "cortex-x3")
	for _, c := range []struct {
		cores   []Core
		release string
		recipe  Recipe
		want    string
	}{
		{gen2, "5.15.123-android13-8", Recipe{}, armv9 + " ssbs sb paca pacg dcpodp flagm2 frint i8mm bf16 bti"},
		{gen2, "5.15.189-android13-8-33", Recipe{}, armv9 + " sb paca pacg dcpodp flagm2 frint i8mm bf16 bti"},                                                              // a Galaxy S23
		{of("cortex-a510", "cortex-a710", "cortex-x2"), "5.10.209-android12-9", Recipe{Hides: []string{"bf16"}}, armv9 + " ssbs sb paca pacg dcpodp flagm2 frint i8mm bti"}, // 125
		{of("cortex-a520", "cortex-a720", "cortex-x4"), "6.1.25-android14-11", Recipe{}, armv9 + " ssbs sb paca pacg dcpodp flagm2 frint i8mm bf16 dgh bti ecv afp"},        // 98
		{of("cortex-a520", "cortex-a720"), "6.6.98-android15-8", Recipe{}, armv9 + " sb paca pacg dcpodp flagm2 frint i8mm bf16 dgh bti ecv afp"},                           // 211
		{of("cortex-a520", "cortex-a720", "cortex-x4"), "6.1.124-android14-11", Recipe{Announces: []string{"wfxt"}}, armv9 + " sb paca pacg dcpodp flagm2 frint i8mm bf16 dgh bti ecv afp wfxt"},
		{of("cortex-a510", "cortex-a715"), "5.15.167-android13-8", Recipe{}, armv9 + " ssbs sb paca pacg dcpodp flagm2 frint i8mm bf16 bti"},
		{of("cortex-a510", "cortex-a715"), "5.15.168-android13-8", Recipe{}, armv9 + " sb paca pacg dcpodp flagm2 frint i8mm bf16 bti"},
		{of("cortex-a55", "cortex-a78"), "6.6.30-android15-8", Recipe{}, features82},
		{of("oryon-phoenix-m", "oryon-phoenix-l"), "6.6.98-android15-8", Recipe{}, featuresOryon},
	} {
		files, err := c.recipe.cpuFiles(c.cores, 19200000, c.release)
		if err != nil {
			t.Fatal(err)
		}
		if _, got, _ := strings.Cut(files["/proc/cpuinfo"], "Features\t: "); !strings.HasPrefix(got, c.want+"\n") {
			t.Errorf("%s of %s: %.400s\nwant %s", c.cores[len(c.cores)-1].Kind, c.release, got, c.want)
		}
	}

	files, err := (&Recipe{Revisions: map[string]string{"cortex-a78": "r1p2"}}).cpuFiles(of("cortex-a55", "cortex-a78"), 19200000, "5.10.1")
	if err != nil || !strings.Contains(files["/proc/cpuinfo"], "CPU variant\t: 0x1\nCPU part\t: 0xd41\nCPU revision\t: 2\n") || !strings.Contains(files["/proc/cpuinfo"], "CPU variant\t: 0x2\nCPU part\t: 0xd05\nCPU revision\t: 0\n") {
		t.Errorf("%v\n%s", err, files["/proc/cpuinfo"])
	}
	for _, r := range []Recipe{{Revisions: map[string]string{"cortex-a78": "1.2"}}, {Revisions: map[string]string{"cortex-x1": "r1p0"}}, {Hides: []string{"sve2"}}, {Announces: []string{"neverland"}}} {
		if _, err := r.cpuFiles(of("cortex-a55", "cortex-a78"), 19200000, "5.10.1"); err == nil {
			t.Errorf("%+v is taken", r)
		}
	}
	if _, err := (&Recipe{}).cpuFiles(of("cortex-a55"), 19200000, "mainline"); err == nil {
		t.Error("a kernel of no version")
	}
}
