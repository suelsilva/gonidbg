package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// The files of properties in the order that init reads them (PropertyLoadBootDefaults of
// Android 14), with the places where the tools for unpacking put each: the later wins.
var propertyFiles = [][]string{
	{"init_boot/ramdisk/system/etc/ramdisk/build.prop", "boot/ramdisk/system/etc/ramdisk/build.prop", "vendor_boot/ramdisk/system/etc/ramdisk/build.prop"},
	{"system/system/build.prop", "system/build.prop"},
	{"system_ext/etc/build.prop", "system/system/system_ext/etc/build.prop"},
	{"system_dlkm/etc/build.prop", "system/system/system_dlkm/etc/build.prop"},
	{"vendor/default.prop"},
	{"vendor/build.prop"},
	{"vendor_dlkm/etc/build.prop", "vendor/vendor_dlkm/etc/build.prop"},
	{"odm_dlkm/etc/build.prop", "vendor/odm_dlkm/etc/build.prop"},
	{"odm/etc/build.prop", "vendor/odm/etc/build.prop"},
	{"product/etc/build.prop", "system/system/product/etc/build.prop"},
}

// shop is a phone as it leaves the shop, started, and with nothing plugged in.
var shop = map[string]string{
	"ro.boot.verifiedbootstate": "green", "ro.boot.flash.locked": "1", "ro.boot.veritymode": "enforcing", "ro.boot.vbmeta.device_state": "locked",
	"ro.boot.dynamic_partitions": "true", "ro.bootmode": "unknown", "ro.baseband": "unknown", "ro.revision": "0",
	"ro.crypto.state": "encrypted", "ro.crypto.type": "file", "sys.boot_completed": "1", "dev.bootcomplete": "1",
	"init.svc.zygote": "running", "init.svc.adbd": "stopped",
	"sys.usb.state": "none", "sys.usb.config": "none", "persist.sys.usb.config": "none",
}

// identifier is of a name that tells one phone from another.
var identifier = regexp.MustCompile(`(?i)serial|imei|meid|iccid|android_id|macaddr|bdaddr|barcode`)

type properties map[string]string

var reference = regexp.MustCompile(`\$\{([^}]+)\}`)

// expand puts the properties in the place of the ${name} that s has.
func (p properties) expand(s string) string {
	return reference.ReplaceAllStringFunc(s, func(m string) string { return p[m[2:len(m)-1]] })
}

// inParts are the places where an unpacked system has a file of the phone. The part of
// the system has everything of Android in its own /system, and in the phones without a
// partition for it, /odm is a link to /vendor/odm.
func inParts(file string) []string {
	switch {
	case strings.HasPrefix(file, "odm/"):
		return []string{file, "vendor/" + file}
	case strings.HasPrefix(file, "system/"):
		return []string{"system/" + file, file}
	}
	return []string{file}
}

// load reads a file as init does. An import is read where it is.
func (p properties) load(src *source, name string, notes *[]string) error {
	b, err := src.read(name)
	if err != nil {
		return err
	}
	vendors := strings.HasPrefix(name, "vendor") || strings.HasPrefix(name, "odm")
	for line := range strings.Lines(string(b)) {
		line = strings.TrimSpace(line)
		if file, ok := strings.CutPrefix(line, "import "); ok {
			file = strings.TrimPrefix(strings.Fields(file + " ")[0], "/")
			if m := reference.FindStringSubmatchIndex(file); m != nil && p[file[m[2]:m[3]]] == "" {
				var kinds []string
				for _, dir := range inParts(file[:m[0]]) {
					end := file[m[1]:]
					for _, f := range src.matching(func(f string) bool { return strings.HasPrefix(f, dir) && strings.HasSuffix(f, end) }) {
						if kind := strings.TrimSuffix(strings.TrimPrefix(f, dir), end); !slices.Contains(kinds, kind) {
							kinds = append(kinds, kind)
						}
					}
				}
				if kinds != nil {
					*notes = append(*notes, fmt.Sprintf(`the system is of several phones: "boot" can say which %s, of %s`, file[m[2]:m[3]], strings.Join(kinds, ", ")))
				}
				continue
			}
			if file = src.first(inParts(p.expand(file))...); file != "" { // to init one that is missing is no error
				if err := p.load(src, file, notes); err != nil {
					return err
				}
			}
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if k = strings.TrimSpace(k); !ok || k == "" || k[0] == '#' {
			continue
		}
		// The parts of the chip's maker have no permission for those of the system.
		if _, has := p[k]; vendors && has && strings.HasPrefix(k, "ro.build.") {
			continue
		}
		p[k] = strings.TrimSpace(v)
	}
	return nil
}

// loadAll reads all the files that init reads, and then those of more.
func (p properties) loadAll(src *source, more []string, notes *[]string) error {
	found := 0
	for _, places := range propertyFiles {
		if f := src.first(places...); f != "" {
			found++
			if err := p.load(src, f, notes); err != nil {
				return err
			}
		}
	}
	if found < 3 {
		return fmt.Errorf("only %d files of properties are there: is it an unpacked system?", found)
	}
	for _, f := range more {
		if err := p.load(src, f, notes); err != nil {
			return err
		}
	}
	return nil
}

// product fills in ro.product.* from those of the parts, as init does.
func (p properties) product() {
	order := p["ro.product.property_source_order"]
	if order == "" {
		order = "product,odm,vendor,system_ext,system"
	}
	for _, what := range []string{"brand", "device", "manufacturer", "model", "name"} {
		for part := range strings.SplitSeq(order, ",") {
			if v := p["ro.product."+part+"."+what]; v != "" && p["ro.product."+what] == "" {
				p["ro.product."+what] = v
			}
		}
	}
}

// identity fills in the fingerprint and the list of ABIs, as init does.
func (p properties) identity() {
	if p["ro.build.fingerprint"] == "" {
		p["ro.build.fingerprint"] = p.expand("${ro.product.brand}/${ro.product.name}/${ro.product.device}:${ro.build.version.release_or_codename}/" +
			"${ro.build.id}/${ro.build.version.incremental}:${ro.build.type}/${ro.build.tags}")
	}
	if p["ro.product.cpu.abilist"] != "" {
		return
	}
	for _, part := range []string{"product", "odm", "vendor", "system"} {
		if p["ro."+part+".product.cpu.abilist"] != "" {
			for _, bits := range []string{"", "32", "64"} {
				p["ro.product.cpu.abilist"+bits] = p["ro."+part+".product.cpu.abilist"+bits]
			}
			return
		}
	}
}

// ofModel leaves out what an application cannot read, which to it is not there, and what
// is of one phone.
func (p properties) ofModel(notes *[]string) map[string]string {
	readable := []string{"ro.vendor.build.", "ro.vendor.product.", "ro.vndk."}
	private := []string{"vendor.", "persist.vendor.", "ro.vendor."}
	starts := func(k string, with []string) bool {
		return slices.ContainsFunc(with, func(s string) bool { return strings.HasPrefix(k, s) })
	}
	out := map[string]string{}
	for k, v := range p {
		switch {
		case starts(k, private) && !starts(k, readable), k == "ro.build.keys":
		case identifier.MatchString(k) && v != "" && !strings.HasPrefix(k, "persist.log.tag."):
			*notes = append(*notes, k+" is of one phone, and was left out")
		default:
			out[k] = v
		}
	}
	return out
}
