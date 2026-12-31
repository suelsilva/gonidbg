package emulator

import (
	"fmt"
	"strconv"
	"strings"
)

// Cores is how the cores of a processor are put together, as its device tree has it.
type Cores struct {
	// Clusters has the cluster of each core, from 0, and Capacity how much each can do at
	// its highest speed, next to the 1024 of the fastest ones.
	Clusters []int `json:"clusters"`
	Capacity []int `json:"capacity,omitempty"`
	// Governor is what chooses their speeds.
	Governor string `json:"governor,omitempty"`
}

// speed is one of the files of cpufreq of the device that say how fast a core can go.
func (d *Device) speed(core int, name string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(d.Files[fmt.Sprintf("%s/cpu%d/cpufreq/%s", cpuDir, core, name)]))
	return n
}

// coreFiles puts in /sys what an application can read there of the cores.
func (e *Emulator) coreFiles(d *Device) {
	n := d.cores()
	cpu := d.CPU
	if cpu == nil { // those of one speed are taken for a cluster
		cpu = &Cores{}
		for i := range n {
			at := 0
			if i > 0 {
				at = cpu.Clusters[i-1]
				if d.speed(i, "cpuinfo_max_freq") != d.speed(i-1, "cpuinfo_max_freq") {
					at++
				}
			}
			cpu.Clusters = append(cpu.Clusters, at)
		}
	}
	mask := func(in func(int) bool) (m uint32) {
		for i := range n {
			if in(i) {
				m |= 1 << i
			}
		}
		return m
	}
	// Until 6.0, what the device tree calls a cluster was a package to Linux.
	packages := !e.kernelSince(6, 0)
	set := func(p, format string, args ...any) {
		text := []byte(fmt.Sprintf(format, args...) + "\n")
		e.fs.SetGen(p, func() []byte { return text })
	}
	step := 96000 // Qualcomm's and Samsung's go by about so much; the rest is estimated
	if maker, _ := e.GetProperty("ro.soc.manufacturer"); strings.EqualFold(maker, "Mediatek") {
		step = 50000
	}
	fields := map[string]string{}
	for line := range strings.Lines(d.Files["/proc/cpuinfo"]) {
		if k, v, ok := strings.Cut(line, ":"); ok {
			k, v = strings.TrimSpace(k), strings.TrimSpace(v)
			fields[k] = v
		}
		if strings.TrimSpace(line) != "" {
			continue
		}
		if midr, ok := (&Device{Files: map[string]string{"/proc/cpuinfo": fmt.Sprintf("CPU implementer: %s\nCPU variant: %s\nCPU part: %s\nCPU revision: %s\n",
			fields["CPU implementer"], fields["CPU variant"], fields["CPU part"], fields["CPU revision"])}}).midr(); ok {
			dir := cpuDir + "/cpu" + fields["processor"] + "/regs/identification/"
			set(dir+"midr_el1", "0x%016x", midr)
			set(dir+"revidr_el1", "0x%016x", 0)
		}
		clear(fields)
	}
	for i := range n {
		dir := fmt.Sprintf("%s/cpu%d/", cpuDir, i)
		same := mask(func(j int) bool { return cpu.Clusters[j] == cpu.Clusters[i] })
		all, inPackage, pkg := mask(func(int) bool { return true }), same, cpu.Clusters[i]
		if !packages {
			inPackage, pkg = all, 0
		}
		core := 0
		for j := range i {
			if cpu.Clusters[j] == cpu.Clusters[i] {
				core++
			}
		}
		sets := map[string]uint32{"core_siblings": inPackage, "thread_siblings": 1 << i}
		if e.kernelSince(5, 3) {
			sets["package_cpus"], sets["core_cpus"] = inPackage, 1<<i
		}
		if e.kernelSince(5, 16) {
			sets["cluster_cpus"] = same
			set(dir+"topology/cluster_id", "%d", cpu.Clusters[i])
		}
		for name, m := range sets {
			set(dir+"topology/"+name, "%0*x", (n+3)/4, m)
			set(dir+"topology/"+name+"_list", "%s", coreList(m))
		}
		set(dir+"topology/physical_package_id", "%d", pkg)
		set(dir+"topology/core_id", "%d", core)
		if len(cpu.Capacity) != 0 {
			set(dir+"cpu_capacity", "%d", cpu.Capacity[i])
		}
		set(dir+"online", "1")

		low, high := d.speed(i, "cpuinfo_min_freq"), d.speed(i, "cpuinfo_max_freq")
		if high == 0 {
			continue
		}
		// The cores of a cluster go at one speed.
		first := i
		for first > 0 && cpu.Clusters[first-1] == cpu.Clusters[i] && d.speed(first-1, "cpuinfo_max_freq") == high {
			first--
		}
		last := i
		for last+1 < n && cpu.Clusters[last+1] == cpu.Clusters[i] && d.speed(last+1, "cpuinfo_max_freq") == high {
			last++
		}
		var together []string
		for j := first; j <= last; j++ {
			together = append(together, strconv.Itoa(j))
		}
		policy := fmt.Sprintf("%s/cpufreq/policy%d/", cpuDir, first)
		e.kctx.SetLinks(map[string]string{dir + "cpufreq": "../cpufreq/policy" + strconv.Itoa(first)})
		for _, at := range []string{dir + "cpufreq/", policy} {
			set(at+"affected_cpus", "%s", strings.Join(together, " "))
			set(at+"related_cpus", "%s", strings.Join(together, " "))
			set(at+"cpuinfo_min_freq", "%d", low)
			set(at+"cpuinfo_max_freq", "%d", high)
			set(at+"scaling_min_freq", "%d", low)
			set(at+"scaling_max_freq", "%d", high)
			set(at+"scaling_setspeed", "<unsupported>")
			if cpu.Governor != "" {
				set(at+"scaling_governor", "%s", cpu.Governor)
			}
			e.fs.SetGen(at+"scaling_cur_freq", func() []byte { return fmt.Appendln(nil, e.moment().coreSpeed(first, low, high, step)) })
			e.fs.Dirs[strings.TrimSuffix(at, "/")] = true
			for _, name := range []string{"scaling_min_freq", "scaling_max_freq", "scaling_setspeed", "scaling_governor"} {
				if e.fs.Modes == nil {
					e.fs.Modes = map[string]uint32{}
				}
				e.fs.Modes[at+name] = 0o100644
			}
		}
		for _, at := range []string{"topology", "regs", "regs/identification"} {
			e.fs.Dirs[dir+at] = true
		}
		e.fs.Dirs[cpuDir+"/cpufreq"] = true
	}
}
