package emulator

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Which phones are sold in Brazil is said by the record of Anatel, and what the file of
// each says in words has to be the same.
func TestPhonesOfACountry(t *testing.T) {
	record := regexp.MustCompile(`^Anatel \d{12}$`)
	brazil := KnownDevicesOf("br")
	for _, name := range KnownDevices() {
		d, err := KnownDevice(name)
		if err != nil {
			t.Fatal(err)
		}
		n, is := d.Countries["BR"], slices.Contains(brazil, name)
		if is != (n != "") || is && !record.MatchString(n) {
			t.Errorf("%s: %q, and it is in the list: %v", name, n, is)
		}
		if name == genericDevice {
			continue
		}
		says := strings.Contains(d.About[0], "Brazil") && !strings.Contains(d.About[0], "n Brazil it is") && !strings.Contains(d.About[0], "not among the phones approved in Brazil")
		if says != is {
			t.Errorf("%s: the record is %q, and it says: %s", name, n, d.About[0])
		}
	}
	for name, want := range map[string]bool{"moto-g84": true, "galaxy-s24-ultra": true, "redmi-13c": true, "pixel-9-android15": false, "galaxy-a15": false, genericDevice: false} {
		if slices.Contains(brazil, name) != want {
			t.Errorf("%s in Brazil: %v", name, !want)
		}
	}
	if names := KnownDevicesOf("ZZ"); names != nil {
		t.Error(names)
	}
}

func TestListOfPhones(t *testing.T) {
	var brazil, all bytes.Buffer
	if err := WriteKnownDevices(&brazil, "BR"); err != nil {
		t.Fatal(err)
	}
	if err := WriteKnownDevices(&all, "all"); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(brazil.String(), "\n"); n != len(KnownDevicesOf("BR")) || strings.Count(all.String(), "\n") != len(KnownDevices()) || n == 0 {
		t.Errorf("%d phones\n%s", n, all.String())
	}
	line := regexp.MustCompile(`(?m)^moto-g84-android15 +moto g84 5G XT2347-1 +Android 15 +Anatel \d{12} +AR MX$`)
	if !line.MatchString(brazil.String()) || strings.Contains(brazil.String(), "pixel") || !regexp.MustCompile(`(?m)^moto-g84 .*Android 14 +AR BR MX$`).MatchString(all.String()) || !strings.Contains(all.String(), "pixel") {
		t.Error(brazil.String())
	}
	if err := WriteKnownDevices(&all, "ZZ"); err == nil {
		t.Error("there is a phone of no country")
	}
}

func TestCountriesHaveARecord(t *testing.T) {
	d, err := KnownDevice("moto-g84")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "device.json")
	for _, bad := range []map[string]string{{"BR": ""}, {"Brazil": "Anatel 1"}, {"br": "Anatel 1"}} {
		d.Countries = bad
		if err := d.Write(file); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadDevice(file); err == nil || !strings.Contains(err.Error(), "countries") {
			t.Errorf("%v: %v", bad, err)
		}
	}
	_ = os.Remove(file)
}
