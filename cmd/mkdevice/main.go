// Command mkdevice makes a file of assets/devices from the system that a phone's maker
// published, unpacked, and from a recipe with what is not in it or needs a person to say.
//
// What it cannot read it does not make up: it says what is left to look at.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/suelsilva/gonidbg/emulator"
	"github.com/suelsilva/gonidbg/internal/systems"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("mkdevice", flag.ContinueOnError)
	flags.SetOutput(stderr)
	out := flags.String("o", "", "file to write (default: assets/devices/NAME.json)")
	check := flags.Bool("check", false, "write nothing: say how the file differs from what would be written")
	pack := flags.String("pack", "", "directory with a list of files for each device, NAME.txt, to put in assets/systems: see internal/systems.Pack")
	cache := flags.String("cache", "", "directory to keep what is downloaded in, for the next time")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "usage: mkdevice [flags] recipe.json\n\nflags:")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "mkdevice:", err)
		return 1
	}
	if *pack != "" && flags.NArg() == 0 {
		names, err := systems.Pack(*pack, filepath.Join("assets", "systems"))
		if err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "assets/systems: %d devices\n", len(names))
		return 0
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return 2
	}
	r, err := readRecipe(flags.Arg(0))
	if err != nil {
		return fail(err)
	}
	src, err := openSource(r.Source, *cache)
	if err != nil {
		return fail(err)
	}
	d, notes, err := r.device(src)
	for _, n := range notes { // which may be why it failed
		fmt.Fprintln(stderr, "to look at:", n)
	}
	if err != nil {
		return fail(err)
	}
	if *out == "" {
		*out = filepath.Join("assets", "devices", r.Name+".json")
	}
	if !*check {
		if err := d.Write(*out); err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "%s: %d properties, %d sensors\n", *out, len(d.Properties), len(d.Sensors))
		return 0
	}
	old, err := emulator.ReadDevice(*out)
	if err != nil {
		return fail(err)
	}
	lines := differences(old, d)
	for _, l := range lines {
		fmt.Fprintln(stdout, l)
	}
	if len(lines) > 0 {
		return 1
	}
	fmt.Fprintf(stdout, "%s: the same, with %d properties and %d sensors\n", *out, len(d.Properties), len(d.Sensors))
	return 0
}

// differences says, a line for each, what of old is another thing in d.
func differences(old, d *emulator.Device) []string {
	var lines []string
	texts := func(what string, a, b map[string]string) {
		keys := maps.Clone(a)
		if keys == nil {
			keys = map[string]string{}
		}
		maps.Copy(keys, b)
		for _, k := range slices.Sorted(maps.Keys(keys)) {
			x, inA := a[k]
			y, inB := b[k]
			switch {
			case !inA:
				lines = append(lines, fmt.Sprintf("%s: + %s = %q", what, k, y))
			case !inB:
				lines = append(lines, fmt.Sprintf("%s: - %s = %q", what, k, x))
			case x != y:
				lines = append(lines, fmt.Sprintf("%s: %s = %q, was %q", what, k, y, x))
			}
		}
	}
	texts("properties", old.Properties, d.Properties)
	texts("files", old.Files, d.Files)
	for _, f := range []struct {
		name string
		a, b any
	}{{"name", old.Name, d.Name}, {"about", old.About, d.About}, {"kernel_release", old.KernelRelease, d.KernelRelease},
		{"kernel_version", old.KernelVersion, d.KernelVersion}, {"countries", old.Countries, d.Countries}, {"screen", old.Screen, d.Screen}, {"sensors", old.Sensors, d.Sensors}, {"hidden", old.Hidden, d.Hidden}, {"storage_gb", old.StorageGB, d.StorageGB}, {"file_systems", old.FileSystems, d.FileSystems}, {"battery_mah", old.BatteryMAh, d.BatteryMAh}, {"cpu", old.CPU, d.CPU}, {"gpu", old.GPU, d.GPU}, {"features", old.Features, d.Features}, {"cameras", old.Cameras, d.Cameras}, {"codecs", old.Codecs, d.Codecs}, {"refresh", old.Refresh, d.Refresh}, {"widevine", old.Widevine, d.Widevine}} {
		x, _ := json.Marshal(f.a)
		y, _ := json.Marshal(f.b)
		if !bytes.Equal(x, y) {
			lines = append(lines, fmt.Sprintf("%s: %s, was %s", f.name, y, x))
		}
	}
	return lines
}
