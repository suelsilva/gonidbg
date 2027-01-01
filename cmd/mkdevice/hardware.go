package main

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/suelsilva/gonidbg/emulator"
	"github.com/suelsilva/gonidbg/internal/arm64"
)

// Core is some cores that are alike, one after the other.
type Core struct {
	Kind  string `json:"kind"` // of coreKinds
	Count int    `json:"count"`
	// In kHz. Without them, those of the device tree.
	Min int `json:"min_khz,omitempty"`
	Max int `json:"max_khz,omitempty"`
	// InTree is what the device tree calls them, if it is another kind and it is wrong: some
	// makers of chips leave there the name of the cores of an older one.
	InTree string `json:"in_tree,omitempty"`
}

const (
	features80 = "fp asimd evtstrm aes pmull sha1 sha2 crc32 cpuid"
	features82 = "fp asimd evtstrm aes pmull sha1 sha2 crc32 atomics fphp asimdhp cpuid asimdrdm lrcpc dcpop asimddp"
	features90 = "fp asimd evtstrm aes pmull sha1 sha2 crc32 atomics fphp asimdhp cpuid asimdrdm jscvt fcma lrcpc dcpop sha3 sm3 sm4 asimddp " +
		"sha512 asimdfhm dit uscat ilrcpc flagm ssbs sb paca pacg dcpodp flagm2 frint i8mm bf16 bti"
	featuresOryon = "fp asimd evtstrm aes pmull sha1 sha2 crc32 atomics fphp asimdhp cpuid asimdrdm jscvt fcma lrcpc dcpop sha3 sm3 sm4 asimddp " +
		"sha512 asimdfhm dit uscat ilrcpc flagm ssbs sb paca pacg dcpodp flagm2 frint i8mm bf16 rng bti ecv afp rpres"
)

const arm, qualcomm = 0x41, 0x51

// coreKinds are the cores: what MIDR_EL1 says of them, with the revision that the phones
// of their time have, and what Linux says that a processor with them can do. Qualcomm's of
// the Kryo 2xx have Arm's number for the big ones in some chips, and its own in others.
var coreKinds = map[string]struct {
	maker, part, variant, revision int
	features                       string
}{
	"cortex-a53": {arm, 0xd03, 0, 4, features80},
	"cortex-a73": {arm, 0xd09, 0, 2, features80}, "kryo-2xx-silver": {qualcomm, 0x801, 0xa, 4, features80},
	"kryo-4xx-gold": {qualcomm, 0x804, 0xf, 14, features82}, "kryo-4xx-silver": {qualcomm, 0x805, 0xd, 14, features82},
	"cortex-a75": {arm, 0xd0a, 3, 1, features82},
	"cortex-a77": {arm, 0xd0d, 1, 0, features82}, "cortex-x1": {arm, 0xd44, 1, 1, features82},
	"cortex-x2": {arm, 0xd48, 2, 0, features90}, "cortex-a725": {arm, 0xd87, 0, 1, features90}, "cortex-x925": {arm, 0xd85, 0, 1, features90},
	"cortex-a55": {arm, 0xd05, 2, 0, features82}, "cortex-a76": {arm, 0xd0b, 4, 1, features82}, "cortex-a78": {arm, 0xd41, 1, 1, features82},
	"cortex-a510": {arm, 0xd46, 1, 1, features90}, "cortex-a710": {arm, 0xd47, 2, 0, features90}, "cortex-a715": {arm, 0xd4d, 1, 0, features90}, "cortex-x3": {arm, 0xd4e, 1, 1, features90},
	"cortex-a520": {arm, 0xd80, 0, 1, features90}, "cortex-a720": {arm, 0xd81, 0, 1, features90}, "cortex-x4": {arm, 0xd82, 0, 1, features90},
	// Of the Snapdragon 8 Elite, as a Galaxy S25+ says it: github.com/hrw/arm-socs-table, 115.
	"oryon-phoenix-m": {qualcomm, 0x001, 4, 4, featuresOryon}, "oryon-phoenix-l": {qualcomm, 0x001, 3, 4, featuresOryon},
}

// codenames are what some device trees call them.
var codenames = map[string]string{"ananke": "cortex-a55", "enyo": "cortex-a76", "hercules": "cortex-a78", "hera": "cortex-x1",
	"klein": "cortex-a510", "matterhorn": "cortex-a710", "matterhorn-elp": "cortex-x2", "montblanc": "cortex-x2", "makalu": "cortex-a715", "makalu-elp": "cortex-x3",
	"heyes": "cortex-a520", "hunter-lf": "cortex-a720", "hunter-hf": "cortex-a720", "hunter-elp": "cortex-x4"}

// node is one of a device tree, as dtc writes it.
type node struct {
	name     string
	props    map[string]string
	children []*node
}

func parseTree(b []byte) (*node, error) {
	root := &node{props: map[string]string{}}
	open := []*node{root}
	for line := range strings.Lines(string(b)) {
		line = strings.TrimSpace(line)
		top := open[len(open)-1]
		switch {
		case line == "};":
			if len(open) == 1 {
				return nil, errors.New("not a device tree: more nodes end than begin")
			}
			open = open[:len(open)-1]
		case strings.HasSuffix(line, "{"):
			n := &node{name: strings.TrimSpace(strings.TrimSuffix(line, "{")), props: map[string]string{}}
			top.children = append(top.children, n)
			open = append(open, n)
		case strings.HasSuffix(line, ";"):
			k, v, _ := strings.Cut(strings.TrimSuffix(line, ";"), "=")
			top.props[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	if len(open) != 1 {
		return nil, errors.New("not a device tree: it ends inside a node")
	}
	return root, nil
}

// parseBlob reads a device tree as the boot loader does (dtc's version 17). The values are
// written as dtc would write them.
func parseBlob(b []byte) (*node, error) {
	const begin, end, prop, nop, finish = 1, 2, 3, 4, 9
	be := binary.BigEndian
	bad := errors.New("not a device tree")
	b = b[max(bytes.Index(b, []byte{0xd0, 0x0d, 0xfe, 0xed}), 0):] // an image of them has a head
	if len(b) < 40 || be.Uint32(b) != 0xd00dfeed || be.Uint32(b[4:]) < 40 || uint64(be.Uint32(b[4:])) > uint64(len(b)) {
		return nil, bad
	}
	b = b[:be.Uint32(b[4:])] // what is after it is not of it
	at, names := uint64(be.Uint32(b[8:])), uint64(be.Uint32(b[12:]))
	word := func() uint32 {
		if at+4 > uint64(len(b)) {
			return 0 // which is no token
		}
		at += 4
		return be.Uint32(b[at-4:])
	}
	text := func(from uint64) (string, bool) {
		if from >= uint64(len(b)) {
			return "", false
		}
		s, _, ok := bytes.Cut(b[from:], []byte{0})
		return string(s), ok
	}
	root := &node{props: map[string]string{}}
	open := []*node{root}
	for {
		top := open[len(open)-1]
		switch word() {
		case begin:
			name, ok := text(at)
			if !ok {
				return nil, bad
			}
			at = (at + uint64(len(name)) + 4) &^ 3
			n := &node{name: name, props: map[string]string{}}
			top.children = append(top.children, n)
			open = append(open, n)
		case end:
			if len(open) == 1 {
				return nil, bad
			}
			open = open[:len(open)-1]
		case prop:
			size, from := uint64(word()), uint64(word())
			name, ok := text(names + from)
			if !ok || at+size > uint64(len(b)) {
				return nil, bad
			}
			top.props[name] = written(b[at : at+size])
			at = (at + size + 3) &^ 3
		case nop:
		case finish:
			if len(open) != 1 {
				return nil, bad
			}
			return root, nil
		default:
			return nil, bad
		}
	}
}

// written is a value as in the text of a device tree: of texts, or of numbers.
func written(v []byte) string {
	if n := len(v); n > 1 && v[0] != 0 && v[n-1] == 0 && !bytes.ContainsFunc(v, func(r rune) bool { return r != 0 && (r < ' ' || r > '~') }) {
		return `"` + strings.ReplaceAll(strings.ReplaceAll(string(v[:n-1]), `"`, `\"`), "\x00", `\0`) + `"`
	}
	var cells []string
	for ; len(v) >= 4; v = v[4:] {
		cells = append(cells, fmt.Sprintf("0x%x", binary.BigEndian.Uint32(v)))
	}
	return "<" + strings.Join(cells, " ") + ">"
}

func (n *node) walk(f func(*node)) {
	f(n)
	for _, c := range n.children {
		c.walk(f)
	}
}

// strings are those of a property, which dtc writes with \0 between them.
func (n *node) strings(prop string) []string {
	s, err := strconv.Unquote(strings.ReplaceAll(n.props[prop], `\0`, `\x00`))
	if err != nil {
		return nil
	}
	return strings.Split(s, "\x00")
}

// number is the last cell of a property: of two, the lower half.
func (n *node) number(prop string) int {
	cells := strings.Fields(strings.Trim(n.props[prop], "<>"))
	if len(cells) == 0 {
		return 0
	}
	v, _ := strconv.ParseUint(cells[len(cells)-1], 0, 32)
	return int(v)
}

func (n *node) is(compatible string) bool {
	for _, s := range n.strings("compatible") {
		if s == compatible {
			return true
		}
	}
	return false
}

// processor reads the cores, their speeds and the frequency of the timer, in Hz, from a
// device tree. What it does not say is missing or 0.
func processor(root *node) (cores []Core, timer int) {
	var each []Core // one for each
	tables := map[int]*node{}
	root.walk(func(n *node) {
		if n.is("operating-points-v2") {
			tables[n.number("phandle")] = n
		}
	})
	root.walk(func(n *node) {
		if n.is("arm,armv8-timer") {
			timer = n.number("clock-frequency")
		}
		if n.name != "cpus" {
			return
		}
		for _, cpu := range n.children {
			if t := cpu.strings("device_type"); len(t) == 0 || t[0] != "cpu" { // others have nodes named so too
				continue
			}
			c := Core{Count: 1}
			if names := cpu.strings("compatible"); len(names) > 0 {
				c.Kind = strings.TrimPrefix(names[0], "arm,")
				if k, ok := codenames[c.Kind]; ok {
					c.Kind = k
				}
			}
			if t := tables[cpu.number("operating-points-v2")]; t != nil {
				for _, opp := range t.children {
					if khz := opp.number("opp-hz") / 1000; khz > 0 {
						c.Max = max(c.Max, khz)
						if c.Min == 0 || khz < c.Min {
							c.Min = khz
						}
					}
				}
			}
			each = append(each, c)
		}
	})
	root.walk(func(n *node) { // Samsung's
		if !n.is("samsung,exynos-cpufreq") && !n.is("samsung,exynos-acme") {
			return
		}
		for _, domain := range n.children {
			var from, to int
			if s := domain.strings("sibling-cpus"); len(s) == 0 {
				continue
			} else if k, _ := fmt.Sscanf(s[0], "%d-%d", &from, &to); k < 1 {
				continue
			} else if k == 1 {
				to = from
			}
			for i := max(from, 0); i <= to && i < len(each); i++ {
				each[i].Min, each[i].Max = domain.number("min-freq"), cmp.Or(domain.number("max-freq"), domain.number("freq-table")) // its last
			}
		}
	})
	for _, c := range each {
		if last := len(cores) - 1; last >= 0 && cores[last].Kind == c.Kind && cores[last].Min == c.Min && cores[last].Max == c.Max {
			cores[last].Count++
		} else {
			cores = append(cores, c)
		}
	}
	return cores, timer
}

const cpuDir = "/sys/devices/system/cpu"

// layout is how the tree puts the cores together (its cpu-map), and how much each can do at
// its highest speed, as Linux works it out from their capacity-dmips-mhz. Without a tree it
// is not known, and those of one kind and speed are taken for a cluster.
func layout(root *node, cores []Core) (out *emulator.Cores, right bool) {
	out = &emulator.Cores{}
	var kinds []string
	var speeds []int
	for i, c := range cores {
		for range c.Count {
			out.Clusters, speeds, kinds = append(out.Clusters, i), append(speeds, c.Max/1000), append(kinds, c.Kind)
		}
	}
	if root == nil {
		return out, false
	}
	var phandles, dmips []int
	var clusters [][]int // of phandles
	root.walk(func(n *node) {
		if n.name != "cpus" || len(phandles) > 0 {
			return
		}
		for _, cpu := range n.children {
			if t := cpu.strings("device_type"); len(t) != 0 && t[0] == "cpu" {
				phandles, dmips = append(phandles, cpu.number("phandle")), append(dmips, cpu.number("capacity-dmips-mhz"))
			}
		}
		for _, m := range n.children {
			if m.name != "cpu-map" {
				continue
			}
			m.walk(func(c *node) {
				if !strings.HasPrefix(c.name, "cluster") {
					return
				}
				var of []int
				for _, core := range c.children {
					if strings.HasPrefix(core.name, "core") {
						of = append(of, core.number("cpu"))
					}
				}
				if len(of) > 0 {
					clusters = append(clusters, of)
				}
			})
		}
	})
	if len(phandles) != len(speeds) {
		return out, false
	}
	// The systems with a Snapdragon 8 Elite have the trees of others of its family too.
	for i := 1; i < len(kinds); i++ {
		if strings.HasPrefix(kinds[i], "oryon") && (kinds[i] == kinds[i-1]) != (dmips[i] == dmips[i-1]) {
			return out, true
		}
	}
	where := make([]int, len(phandles))
	for i, p := range phandles {
		if where[i] = slices.IndexFunc(clusters, func(of []int) bool { return slices.Contains(of, p) }); p == 0 || where[i] < 0 {
			where = nil
			break
		}
	}
	if where != nil {
		out.Clusters = where
	}
	most := 0
	for i := range dmips {
		if dmips[i] == 0 {
			return out, true
		}
		most = max(most, dmips[i]*speeds[i])
	}
	if most > 0 {
		for i := range dmips {
			out.Capacity = append(out.Capacity, dmips[i]*speeds[i]*1024/most)
		}
	}
	return out, true
}

// ssbsHidden are the first versions of Linux that no longer say that there is SSBS if a core
// has the mistake of Arm's erratum 3194386, and those that count the Cortex-A715 among them.
var ssbsHidden = map[string][2]int{"5.10": {224, 227}, "5.15": {165, 168}, "6.1": {105, 113}, "6.6": {46, 55}}

// announced is what a kernel says that the processor can do. The cores of Armv9.2 have more
// than those before, and Linux knows of it since 5.17.
func announced(cores []Core, release string) (arm64.Features, error) {
	var major, minor, patch int
	if _, err := fmt.Sscanf(release, "%d.%d.%d", &major, &minor, &patch); err != nil {
		return 0, fmt.Errorf("the version of the kernel, %q: %w", release, err)
	}
	features := arm64.ParseFeatures(coreKinds[cores[0].Kind].features)
	newest := !slices.ContainsFunc(cores, func(c Core) bool { return !slices.Contains(armv92, c.Kind) })
	if newest && (major > 5 || major == 5 && minor >= 17) {
		features |= arm64.HasDGH | arm64.HasECV | arm64.HasAFP
	}
	if hidden, ok := ssbsHidden[fmt.Sprintf("%d.%d", major, minor)]; ok {
		for _, c := range cores {
			big := slices.Contains([]string{"cortex-a76", "cortex-a77", "cortex-a78", "cortex-a710", "cortex-a720", "cortex-a725",
				"cortex-x1", "cortex-x2", "cortex-x3", "cortex-x4", "cortex-x925"}, c.Kind)
			if big && patch >= hidden[0] || c.Kind == "cortex-a715" && patch >= hidden[1] {
				features &^= arm64.HasSSBS
			}
		}
	}
	return features, nil
}

// armv92 are the cores of Armv9.2.
var armv92 = []string{"cortex-a520", "cortex-a720", "cortex-x4", "cortex-a725", "cortex-x925"}

// cpuFiles are the files of /proc and /sys that say what the processor is, to a kernel.
func (r *Recipe) cpuFiles(cores []Core, timer int, release string) (map[string]string, error) {
	if timer <= 0 {
		return nil, errors.New("the frequency of the timer is not known: say timer_hz")
	}
	var features string
	total := 0
	for i, c := range cores {
		k, ok := coreKinds[c.Kind]
		if !ok {
			return nil, fmt.Errorf("no core %q is known here: it has to be put in coreKinds", c.Kind)
		}
		if c.Count < 1 || c.Min <= 0 || c.Max < c.Min {
			return nil, fmt.Errorf("the speeds of the %d %s are not known: say min_khz and max_khz", c.Count, c.Kind)
		}
		if total += c.Count; i > 0 && k.features != features {
			return nil, fmt.Errorf("%s cannot do what the other cores can: they are not of one processor", c.Kind)
		}
		features = k.features
	}
	if total < 1 || total > 32 {
		return nil, fmt.Errorf("%d cores", total)
	}
	can, err := announced(cores, release)
	if err != nil {
		return nil, err
	}
	for _, name := range append(slices.Clone(r.Announces), r.Hides...) {
		if arm64.ParseFeatures(name) == 0 {
			return nil, fmt.Errorf("there is nothing here for %q", name)
		}
	}
	can = (can | arm64.ParseFeatures(strings.Join(r.Announces, " "))) &^ arm64.ParseFeatures(strings.Join(r.Hides, " "))
	for kind := range r.Revisions {
		if !slices.ContainsFunc(cores, func(c Core) bool { return c.Kind == kind }) {
			return nil, fmt.Errorf("a revision of %s, which it does not have", kind)
		}
	}
	files := map[string]string{cpuDir + "/kernel_max": "31\n"} // the 32 of Android's own kernels
	for _, f := range []string{"possible", "present", "online"} {
		files[cpuDir+"/"+f] = fmt.Sprintf("0-%d\n", total-1)
	}
	var info strings.Builder
	n := 0
	for _, c := range cores {
		k := coreKinds[c.Kind]
		if at := r.Revisions[c.Kind]; at != "" {
			if n, err := fmt.Sscanf(at, "r%dp%d", &k.variant, &k.revision); n != 2 || err != nil || at != fmt.Sprintf("r%dp%d", k.variant, k.revision) {
				return nil, fmt.Errorf("%q is not a revision, such as r1p2", at)
			}
		}
		for range c.Count {
			fmt.Fprintf(&info, "processor\t: %d\nBogoMIPS\t: %d.%02d\nFeatures\t: %s\nCPU implementer\t: 0x%x\nCPU architecture: 8\n"+
				"CPU variant\t: 0x%x\nCPU part\t: 0x%03x\nCPU revision\t: %d\n\n", n, timer/500000, timer/5000%100, can, k.maker, k.variant, k.part, k.revision)
			dir := fmt.Sprintf("%s/cpu%d/cpufreq/cpuinfo_", cpuDir, n)
			files[dir+"min_freq"], files[dir+"max_freq"] = fmt.Sprintln(c.Min), fmt.Sprintln(c.Max)
			n++
		}
	}
	files["/proc/cpuinfo"] = info.String()
	return files, nil
}

// lz4Magic begins a kernel in the format of the first lz4, which Linux's own tools make.
var lz4Magic = []byte{0x02, 0x21, 0x4c, 0x18}

// unLZ4 undoes its blocks, each with its size before it, up to where they are not right.
func unLZ4(b []byte) []byte {
	const blockSize = 8 << 20
	var all []byte
	for len(b) >= 4 {
		size := uint64(binary.LittleEndian.Uint32(b))
		if size == 0 || size > uint64(len(b)-4) {
			break
		}
		block, ok := unLZ4Block(b[4:4+size], blockSize)
		if all = append(all, block...); !ok || len(all) > 256<<20 {
			break
		}
		b = b[4+size:]
	}
	return all
}

func unLZ4Block(b []byte, most int) (out []byte, ok bool) {
	at := 0
	// A length goes on in more bytes while they are 255.
	length := func(n int) (int, bool) {
		if n != 15 {
			return n, true
		}
		for at < len(b) {
			c := b[at]
			at++
			if n += int(c); c != 255 {
				return n, true
			}
		}
		return 0, false
	}
	for at < len(b) {
		token := b[at]
		at++
		n, ok := length(int(token >> 4))
		if !ok || n > len(b)-at || len(out)+n > most {
			return out, false
		}
		out = append(out, b[at:at+n]...)
		if at += n; at == len(b) { // the last one has nothing to repeat
			return out, true
		}
		if at+2 > len(b) {
			return out, false
		}
		back := int(b[at]) | int(b[at+1])<<8
		at += 2
		n, ok = length(int(token & 15))
		if n += 4; !ok || back == 0 || back > len(out) || len(out)+n > most {
			return out, false
		}
		for range n { // it may repeat what it is writing
			out = append(out, out[len(out)-back])
		}
	}
	return out, false
}

var bannerPattern = regexp.MustCompile(`Linux version (\d\S*) [ -~]*?(#\d[ -~]*)`)

// kernelBanner is what /proc/version says, read from the kernel or from the image that has
// it, with uname's release and version.
func kernelBanner(b []byte) (banner, release, version string, err error) {
	if i := bytes.Index(b, lz4Magic); i >= 0 {
		if m := bannerPattern.FindSubmatch(unLZ4(b[i+len(lz4Magic):])); m != nil {
			return string(m[0]), string(m[1]), string(m[2]), nil
		}
	}
	for at := 0; ; {
		if m := bannerPattern.FindSubmatch(b); m != nil {
			return string(m[0]), string(m[1]), string(m[2]), nil
		}
		i := bytes.Index(b[at:], []byte{0x1f, 0x8b, 8})
		if i < 0 {
			return "", "", "", errors.New("the kernel does not say its version, or is compressed in a way not known here")
		}
		at += i
		if z, err := gzip.NewReader(bytes.NewReader(b[at:])); err == nil {
			z.Multistream(false)
			plain, _ := io.ReadAll(io.LimitReader(z, 256<<20)) // what comes after it may be anything
			if m := bannerPattern.FindSubmatch(plain); m != nil {
				return string(m[0]), string(m[1]), string(m[2]), nil
			}
		}
		at++
	}
}
