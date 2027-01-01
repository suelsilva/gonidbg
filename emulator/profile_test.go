package emulator

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/suelsilva/gonidbg/dvm"
	"github.com/suelsilva/gonidbg/internal/arm64"
	"github.com/suelsilva/gonidbg/internal/emu"
)

// Each way that a library has of asking what the device is gives the same answer.
func TestDeviceIsOneAndTheSame(t *testing.T) {
	for _, phone := range []struct {
		name      string
		midr      uint64 // of the first core
		frequency uint64
		lastSpeed string
		big       string // the part of the fastest cores, and how many there are
		bigs      int
		bits32    bool
		cores     int
	}{
		{"motorola-edge-50-pro", 0x411fd461, 19200000, "2630400", "0xd4d", 4, true, 8},
		{"motorola-edge-50-pro-android15", 0x411fd461, 19200000, "2630400", "0xd4d", 4, true, 8},
		{"motorola-edge-50-pro-android16", 0x411fd461, 19200000, "2630400", "0xd4d", 4, true, 8},
		{"galaxy-a55", 0x412fd050, 25600000, "2750000", "0xd41", 4, false, 8},
		{"redmi-note-13-5g", 0x412fd050, 13000000, "2400000", "0xd0b", 2, true, 8},
		{"galaxy-a15", 0x412fd050, 13000000, "2200000", "0xd0b", 2, true, 8},
		{"moto-g84", 0x412fd050, 19200000, "2208000", "0xd41", 2, true, 8},
		{"galaxy-s24", 0x410fd801, 25600000, "3207000", "0xd81", 5, false, 10},
		{"galaxy-s23", 0x411fd461, 19200000, "3360000", "0xd47", 2, true, 8},
		{"moto-g54", 0x412fd050, 13000000, "2200000", "0xd41", 2, true, 8},
		{"galaxy-a54", 0x412fd050, 26000000, "2400000", "0xd41", 4, true, 8},
		{"redmi-note-12", 0x51af8014, 19200000, "2803200", "0xd09", 4, true, 8},
		{"moto-g73", 0x412fd050, 13000000, "2200000", "0xd41", 2, true, 8},
		{"moto-g04", 0x412fd050, 26000000, "1612000", "0xd0a", 2, true, 8},
		{"poco-x6", 0x412fd050, 19200000, "2400000", "0xd41", 4, true, 8},
		{"moto-g84-android15", 0x412fd050, 19200000, "2208000", "0xd41", 2, true, 8},
		{"moto-g54-android15", 0x412fd050, 13000000, "2200000", "0xd41", 2, true, 8},
		{"galaxy-s23-ultra-android15", 0x411fd461, 19200000, "3360000", "0xd4e", 1, true, 8},
		{"galaxy-a34", 0x412fd050, 13000000, "2600000", "0xd41", 2, true, 8},
		{"galaxy-a15-android15", 0x412fd050, 13000000, "2200000", "0xd0b", 2, true, 8},
		{"galaxy-s24-android15", 0x410fd801, 25600000, "3207000", "0xd82", 1, false, 10},
		{"motorola-edge-60-pro-android16", 0x411fd461, 13000000, "3350000", "0xd4d", 4, false, 8},
		{"motorola-edge-60-fusion-android15", 0x412fd050, 13000000, "2500000", "0xd41", 4, false, 8},
		{"moto-g85-android16", 0x412fd050, 19200000, "2304000", "0xd41", 2, false, 8},
		{"motorola-edge-50-fusion-android16", 0x412fd050, 19200000, "2208000", "0xd41", 4, true, 8},
		{"pixel-8", 0x411fd461, 24576000, "2914000", "0xd4e", 1, false, 9},
		{"pixel-9-android15", 0x410fd801, 24576000, "3105000", "0xd82", 1, false, 8},
		{"pixel-8-pro-android15", 0x411fd461, 24576000, "2914000", "0xd4e", 1, false, 9},
		{"pixel-9-pro-xl-android16", 0x410fd801, 24576000, "3105000", "0xd82", 1, false, 8},
		{"pixel-7a", 0x412fd050, 24576000, "2850000", "0xd44", 2, false, 8},
		{"pixel-9a-android16", 0x410fd801, 24576000, "3105000", "0xd82", 1, false, 8},
		{"pixel-7-android15", 0x412fd050, 24576000, "2850000", "0xd44", 2, false, 8},
		{"pixel-6-android15", 0x412fd050, 24576000, "2802000", "0xd44", 2, true, 8},
		{"galaxy-a25", 0x412fd050, 26000000, "2400000", "0xd41", 2, true, 8},
		{"galaxy-s24-ultra-android15", 0x410fd801, 19200000, "3398400", "0xd82", 1, false, 8},
		{"galaxy-a52s", 0x412fd050, 19200000, "2400000", "0xd41", 4, true, 8},
		{"galaxy-s23-plus", 0x411fd461, 19200000, "3360000", "0xd4e", 1, true, 8},
		{"galaxy-z-flip5", 0x411fd461, 19200000, "3360000", "0xd4e", 1, true, 8},
		{"galaxy-z-flip6", 0x410fd801, 19200000, "3398400", "0xd82", 1, false, 8},
		{"galaxy-a36-android15", 0x412fd050, 19200000, "2400000", "0xd41", 4, false, 8},
		{"galaxy-a26-android15", 0x412fd050, 26000000, "2400000", "0xd41", 4, true, 8},
		{"galaxy-a05s", 0x51af8014, 19200000, "2400000", "0xd09", 4, true, 8},
		{"galaxy-a24", 0x412fd050, 13000000, "2200000", "0xd0b", 2, true, 8},
		{"redmi-note-13-5g-android15", 0x412fd050, 13000000, "2400000", "0xd0b", 2, true, 8},
		{"redmi-note-13-android15", 0x51af8014, 19200000, "2803200", "0xd09", 4, true, 8},
		{"poco-f6-android16", 0x410fd801, 19200000, "3014400", "0xd82", 1, false, 8},
		{"redmi-13c-android15", 0x411fd050, 13000000, "2000000", "0xd0a", 2, true, 8},
		{"poco-f7-android16", 0x410fd811, 19200000, "3206400", "0xd82", 1, false, 8},
		{"poco-f5-android15", 0x410fd463, 19200000, "2918400", "0xd48", 1, true, 8},
		{"redmi-note-14-pro", 0x412fd050, 13000000, "2200000", "0xd0b", 2, true, 8},
		{"redmi-13-android15", 0x411fd050, 13000000, "2000000", "0xd0a", 2, true, 8},
		{"xiaomi-13-android16", 0x411fd461, 19200000, "3187200", "0xd4e", 1, true, 8},
		{"redmi-12-android15", 0x411fd050, 13000000, "2000000", "0xd0a", 2, true, 8},
		{"redmi-note-12s-android15", 0x412fd050, 13000000, "2050000", "0xd0b", 2, true, 8},
		{"poco-m6-pro-android15", 0x412fd050, 13000000, "2200000", "0xd0b", 2, true, 8},
		{"redmi-note-12-pro-5g", 0x412fd050, 13000000, "2600000", "0xd41", 2, true, 8},
		{"redmi-12c", 0x411fd050, 13000000, "2000000", "0xd0a", 2, true, 8},
		{"poco-x5", 0x412fd050, 19200000, "2208000", "0xd41", 2, true, 8},
		{"redmi-15-android16", 0x51af8014, 19200000, "2803200", "0xd09", 4, true, 8},
		{"pixel-6-pro-android15", 0x412fd050, 24576000, "2802000", "0xd44", 2, true, 8},
		{"pixel-6a-android15", 0x412fd050, 24576000, "2802000", "0xd44", 2, true, 8},
		{"pixel-7-pro-android15", 0x412fd050, 24576000, "2850000", "0xd44", 2, false, 8},
		{"pixel-9-pro-android15", 0x410fd801, 24576000, "3105000", "0xd82", 1, false, 8},
		{"motorola-edge-50-ultra-android15", 0x410fd801, 19200000, "3014400", "0xd82", 1, false, 8},
		{"motorola-edge-30-ultra", 0x410fd463, 19200000, "3187200", "0xd48", 1, true, 8},
		{"moto-g34-android15", 0x412fd050, 19200000, "2208000", "0xd41", 2, true, 8},
		{"motorola-razr-50-android15", 0x412fd050, 13000000, "2500000", "0xd41", 4, false, 8},
		{"xiaomi-13-ultra-android16", 0x411fd461, 19200000, "3187200", "0xd4e", 1, true, 8},
		{"poco-f5-pro-android15", 0x410fd463, 19200000, "2995200", "0xd48", 1, true, 8},
		{"galaxy-a34-android15", 0x412fd050, 13000000, "2600000", "0xd41", 2, true, 8},
		{"galaxy-s24-plus", 0x410fd801, 25600000, "3207000", "0xd82", 1, false, 10},
		{"galaxy-z-flip3", 0x412fd050, 19200000, "2841600", "0xd44", 1, true, 8},
		{"galaxy-a52", 0x51df805e, 19200000, "2323200", "0x804", 2, true, 8},
		{"galaxy-a72", 0x51df805e, 19200000, "2323200", "0x804", 2, true, 8},
		{"xiaomi-14", 0x410fd801, 19200000, "3302400", "0xd82", 1, false, 8},
		{"xiaomi-14-ultra-android15", 0x410fd801, 19200000, "3302400", "0xd82", 1, false, 8},
		{"poco-f6-pro-android15", 0x411fd461, 19200000, "3187200", "0xd4e", 1, true, 8},
		{"xiaomi-12-android15", 0x410fd462, 19200000, "2995200", "0xd48", 1, true, 8},
		{"poco-x4-gt", 0x412fd050, 13000000, "2850000", "0xd41", 4, true, 8},
		{"poco-x6-pro-android15", 0x411fd461, 13000000, "3350000", "0xd4d", 4, false, 8},
		{"redmi-a5-android15", 0x412fd050, 26000000, "1820000", "0xd0a", 2, true, 8},
		{"redmi-a3x", 0x412fd050, 26000000, "1600000", "0xd05", 8, true, 8},
		{"moto-g15-android15", 0x411fd050, 13000000, "2000000", "0xd0a", 2, false, 8},
		{"moto-g17-android15", 0x411fd050, 13000000, "2000000", "0xd0a", 2, false, 8},
		{"motorola-edge-50-fusion-android15", 0x412fd050, 19200000, "2208000", "0xd41", 4, true, 8},
		{"motorola-razr-50-ultra-android15", 0x410fd801, 19200000, "3014400", "0xd82", 1, false, 8},
		{"redmi-note-13-pro-android15", 0x412fd050, 13000000, "2200000", "0xd0b", 2, true, 8},
		{"redmi-note-13-pro-5g-android15", 0x412fd050, 19200000, "2400000", "0xd41", 4, true, 8},
		{"galaxy-a16", 0x412fd050, 26000000, "2400000", "0xd41", 2, true, 8},
		{"pixel-9-android16", 0x410fd801, 24576000, "3105000", "0xd82", 1, false, 8},
		{"poco-m7-android16", 0x51af8014, 19200000, "2803200", "0xd09", 4, true, 8},
		{"pixel-8-android15", 0x411fd461, 24576000, "2914000", "0xd4e", 1, false, 9},
		{"pixel-7a-android15", 0x412fd050, 24576000, "2850000", "0xd44", 2, false, 8},
		{"redmi-note-13-nfc-android15", 0x51af8014, 19200000, "2803200", "0xd09", 4, true, 8},
		{"poco-c71-android15", 0x412fd050, 26000000, "1820000", "0xd0a", 2, true, 8},
		{"poco-c65-android15", 0x411fd050, 13000000, "2000000", "0xd0a", 2, true, 8},
		{"galaxy-s24-ultra", 0x410fd801, 19200000, "3398400", "0xd82", 1, false, 8},
		{"galaxy-s23-ultra", 0x411fd461, 19200000, "3360000", "0xd4e", 1, true, 8},
		{"xiaomi-13-android15", 0x411fd461, 19200000, "3187200", "0xd4e", 1, true, 8},
		{"motorola-edge-50-ultra", 0x410fd801, 19200000, "3014400", "0xd82", 1, false, 8},
		{"redmi-12", 0x411fd050, 13000000, "2000000", "0xd0a", 2, true, 8},
		{"poco-f6-android15", 0x410fd801, 19200000, "3014400", "0xd82", 1, false, 8},
		{"poco-x6-android15", 0x412fd050, 19200000, "2400000", "0xd41", 4, true, 8},
		{"pixel-6", 0x412fd050, 24576000, "2802000", "0xd44", 2, true, 8},
		{"pixel-7", 0x412fd050, 24576000, "2850000", "0xd44", 2, false, 8},
		{"pixel-6a", 0x412fd050, 24576000, "2802000", "0xd44", 2, true, 8},
		{"pixel-9-pro-xl-android15", 0x410fd801, 24576000, "3105000", "0xd82", 1, false, 8},
		{"pixel-9a-android15", 0x410fd801, 24576000, "3105000", "0xd82", 1, false, 8},
		{"pixel-7-pro", 0x412fd050, 24576000, "2850000", "0xd44", 2, false, 8},
		{"poco-f5", 0x410fd463, 19200000, "2918400", "0xd48", 1, true, 8},
		{"poco-f5-pro", 0x410fd463, 19200000, "2995200", "0xd48", 1, true, 8},
		{"poco-f6-pro", 0x411fd461, 19200000, "3187200", "0xd4e", 1, true, 8},
		{"poco-f7-android15", 0x410fd811, 19200000, "3206400", "0xd82", 1, false, 8},
		{"xiaomi-13", 0x411fd461, 19200000, "3187200", "0xd4e", 1, true, 8},
		{"xiaomi-13-ultra-android15", 0x411fd461, 19200000, "3187200", "0xd4e", 1, true, 8},
		{"redmi-note-13-pro-5g", 0x412fd050, 19200000, "2400000", "0xd41", 4, true, 8},
		{"redmi-note-13", 0x51af8014, 19200000, "2803200", "0xd09", 4, true, 8},
		{"motorola-razr-50-ultra", 0x410fd801, 19200000, "3014400", "0xd82", 1, false, 8},
		{"moto-g34", 0x412fd050, 19200000, "2208000", "0xd41", 2, true, 8},
		{"redmi-note-12s", 0x412fd050, 13000000, "2050000", "0xd0b", 2, true, 8},
		{"poco-m6-pro", 0x412fd050, 13000000, "2200000", "0xd0b", 2, true, 8},
		{"redmi-13c", 0x411fd050, 13000000, "2000000", "0xd0a", 2, true, 8},
		{"redmi-13", 0x411fd050, 13000000, "2000000", "0xd0a", 2, true, 8},
		{"poco-x6-pro", 0x411fd461, 13000000, "3350000", "0xd4d", 4, false, 8},
		{"motorola-razr-50", 0x412fd050, 13000000, "2500000", "0xd41", 4, false, 8},
		{"xiaomi-14-ultra", 0x410fd801, 19200000, "3302400", "0xd82", 1, false, 8},
		{"galaxy-m35-android16", 0x412fd050, 26000000, "2400000", "0xd41", 4, true, 8},
		{"motorola-edge-70-android16", 0x410fd801, 19200000, "2803200", "0xd81", 5, false, 8},
		{"galaxy-s23-fe", 0x410fd462, 25600000, "2803000", "0xd48", 1, true, 8},
		{"galaxy-s24-fe", 0x410fd801, 25600000, "3110000", "0xd82", 1, false, 10},
		{"galaxy-z-fold5", 0x411fd461, 19200000, "3360000", "0xd4e", 1, true, 8},
		{"galaxy-s21-ultra", 0x412fd050, 26000000, "2912000", "0xd44", 1, true, 8},
		{"galaxy-z-fold6", 0x410fd801, 19200000, "3398400", "0xd82", 1, false, 8},
		{"galaxy-m14", 0x412fd050, 26000000, "2400000", "0xd41", 2, true, 8},
		{"galaxy-z-fold3", 0x412fd050, 19200000, "2841600", "0xd44", 1, true, 8},
		{"galaxy-m54", 0x412fd050, 26000000, "2400000", "0xd41", 4, true, 8},
		{"motorola-edge-30-neo", 0x412fd050, 19200000, "2208000", "0xd41", 2, true, 8},
		{"moto-g85", 0x412fd050, 19200000, "2304000", "0xd41", 2, false, 8},
		{"moto-g85-android15", 0x412fd050, 19200000, "2304000", "0xd41", 2, false, 8},
		{"motorola-edge-50-fusion", 0x412fd050, 19200000, "2208000", "0xd41", 4, true, 8},
		{"poco-c65", 0x411fd050, 13000000, "2000000", "0xd0a", 2, true, 8},
		{"galaxy-s23-fe-android15", 0x410fd462, 25600000, "2803000", "0xd48", 1, true, 8},
		{"motorola-edge-30", 0x412fd050, 19200000, "2515200", "0xd41", 4, true, 8},
		{"moto-g75", 0x412fd050, 19200000, "2400000", "0xd41", 4, true, 8},
		{"motorola-edge-50-neo", 0x412fd050, 13000000, "2500000", "0xd41", 4, false, 8},
		{"motorola-edge-50-neo-android16", 0x412fd050, 13000000, "2500000", "0xd41", 4, false, 8},
		{"moto-g75-android15", 0x412fd050, 19200000, "2400000", "0xd41", 4, true, 8},
		{"moto-g55-android15", 0x412fd050, 13000000, "2500000", "0xd41", 2, true, 8},
		{"galaxy-s21", 0x412fd050, 19200000, "2912000", "0xd44", 1, true, 8},
		{"moto-g75-android16", 0x412fd050, 19200000, "2400000", "0xd41", 4, true, 8},
		{"galaxy-s21-fe", 0x412fd050, 26000000, "2912000", "0xd44", 1, true, 8},
		{"motorola-edge-70-fusion-android16", 0x410fd801, 19200000, "2496000", "0xd81", 4, false, 8},
		{"moto-g67-android16", 0x412fd050, 13000000, "2400000", "0xd0b", 2, false, 8},
		{"redmi-note-12-5g", 0x412fd050, 19200000, "2016000", "0xd41", 2, true, 8},
		{"xiaomi-13-lite", 0x410fd463, 19200000, "2419200", "0xd47", 4, true, 8},
		{"xiaomi-13-lite-android15", 0x410fd463, 19200000, "2419200", "0xd47", 4, true, 8},
		{"redmi-note-12-android15", 0x51af8014, 19200000, "2803200", "0xd09", 4, true, 8},
		{"motorola-edge-40-android15", 0x412fd050, 13000000, "2600000", "0xd41", 4, true, 8},
		{"galaxy-s25-android15", 0x514f0014, 19200000, "4473600", "0x001", 8, false, 8},
		{"galaxy-s25-android16", 0x514f0014, 19200000, "4473600", "0x001", 8, false, 8},
		{"galaxy-s25-plus-android16", 0x514f0014, 19200000, "4473600", "0x001", 8, false, 8},
		{"galaxy-s25-ultra-android15", 0x514f0014, 19200000, "4473600", "0x001", 8, false, 8},
		{"galaxy-s25-ultra-android16", 0x514f0014, 19200000, "4473600", "0x001", 8, false, 8},
		{"galaxy-s25-edge-android16", 0x514f0014, 19200000, "4473600", "0x001", 8, false, 8},
		{"motorola-razr-60-ultra-android15", 0x514f0014, 19200000, "4320000", "0x001", 8, false, 8},
		{"poco-f8-pro-android16", 0x514f0014, 19200000, "4320000", "0x001", 8, false, 8},
		{"moto-g37-android16", 0x412fd050, 13000000, "2500000", "0xd0b", 2, false, 8},
		{"motorola-thinkphone-android16", 0x410fd463, 19200000, "3187200", "0xd48", 1, true, 8},
		{"moto-g06-android15", 0x411fd050, 13000000, "2000000", "0xd0a", 2, false, 8},
		{"xiaomi-14t", 0x411fd461, 13000000, "3350000", "0xd4d", 4, false, 8},
		{"xiaomi-15t-android15", 0x410fd871, 13000000, "3250000", "0xd87", 8, false, 8},
	} {
		t.Run(phone.name, func(t *testing.T) {
			d, err := KnownDevice(phone.name)
			if err != nil {
				t.Fatal(err)
			}
			kinds := []*abi{arm64ABI}
			if phone.bits32 {
				kinds = append(kinds, arm32ABI)
			} else if _, err := New(Config{Device: d, ABI: arm32ABI.name, AssetRoot: "../assets"}); err == nil || !strings.Contains(err.Error(), "runs no armeabi-v7a") {
				t.Errorf("it has nothing of 32 bits: %v", err)
			}
			sameDevice(t, d, kinds, phone.midr, phone.frequency, phone.lastSpeed, phone.big, phone.bigs, phone.cores)
		})
	}
}

func sameDevice(t *testing.T, d *Device, kinds []*abi, wantMIDR, wantFrequency uint64, lastSpeed, big string, bigs, cores int) {
	p := d.Properties
	if want := p["ro.product.brand"] + "/" + p["ro.product.name"] + "/" + p["ro.product.device"] + ":" + p["ro.build.version.release"] + "/" + p["ro.build.id"] + "/" +
		p["ro.build.version.incremental"] + ":" + p["ro.build.type"] + "/" + p["ro.build.tags"]; p["ro.build.fingerprint"] != want {
		t.Errorf("fingerprint %s, and its parts say %s", p["ro.build.fingerprint"], want)
	}
	for _, kind := range kinds {
		e := orderEmulator(t, "", Config{Device: d, ABI: kind.name})
		call := func(name string, args ...uint64) uint64 {
			t.Helper()
			v, err := e.CallSymbol(name, args...)
			if err != nil {
				t.Fatal(name, err)
			}
			return v
		}
		buf := e.Malloc(4096)
		text := func(at uint64) string { s, _ := e.ReadCString(at); return s }
		for _, name := range []string{"ro.product.model", "ro.build.fingerprint", "ro.board.platform", "ro.build.version.security_patch"} {
			call("__system_property_get", e.WriteCStringAlloc(name), buf)
			if text(buf) != p[name] || p[name] == "" {
				t.Errorf("%s = %q, want %q", name, text(buf), p[name])
			}
		}
		if v, ok := e.VM().JavaField(nil, "android/os/Build->MODEL:Ljava/lang/String;"); !ok || v.(*dvm.Object).Value != d.Properties["ro.product.model"] {
			t.Errorf("Build.MODEL = %v", v)
		}
		call("uname", buf)
		if text(buf+2*65) != d.KernelRelease || text(buf+3*65) != d.KernelVersion || !strings.Contains(d.Files["/proc/version"], d.KernelRelease+" ") {
			t.Errorf("uname: %q %q", text(buf+2*65), text(buf+3*65))
		}
		const conf, online = 96, 97 // _SC_NPROCESSORS_*
		if a, b := call("sysconf", conf), call("sysconf", online); a != uint64(cores) || b != uint64(cores) {
			t.Errorf("%d and %d cores", a, b)
		}
		call("sysinfo", buf)
		b, _ := e.ReadBytes(buf+4*e.abi.ptr, 8)
		total := e.abi.pointer(b)
		if kind.ptr == 4 {
			total *= 4096
		}
		if total != d.memory("MemTotal")<<10 {
			t.Errorf("%d bytes of memory", total)
		}
		set := e.WriteScratch([]byte{0, 0, 0, 0, 0, 0, 0, 0})
		getaffinity := uint64(123)
		if kind.ptr == 4 {
			getaffinity = 242
		}
		if n := int32(call("syscall", getaffinity, 0, 8, set)); n != 8 {
			t.Errorf("sched_getaffinity: %d", n)
		}
		mask, _ := e.ReadBytes(set, 8)
		status, _ := e.fs.Read("/proc/self/status")
		if want := uint64(1)<<cores - 1; binary.LittleEndian.Uint64(mask) != want || !strings.Contains(string(status), fmt.Sprintf("\nCpus_allowed:\t%x\nCpus_allowed_list:\t0-%d\n", want, cores-1)) {
			t.Errorf("the cores it may use: %x\n%s", mask, status)
		}
		for _, k := range []string{"ro.soc.manufacturer", "ro.soc.model", "ro.sf.lcd_density"} {
			if p[k] == "" {
				t.Errorf("no %s", k)
			}
		}
		if v, ok := e.VM().JavaField(nil, "android/os/Build->SOC_MODEL:Ljava/lang/String;"); !ok || v.(*dvm.Object).Value != p["ro.soc.model"] {
			t.Errorf("Build.SOC_MODEL = %v", v)
		}
		info, err := e.fs.Read("/proc/cpuinfo")
		if err != nil || strings.Count(string(info), big) != bigs {
			t.Errorf("cpuinfo: %v\n%s", err, info)
		}
		for line := range strings.Lines(string(info)) {
			if name, list, _ := strings.Cut(line, ":"); strings.TrimSpace(name) == "Features" {
				for _, f := range strings.Fields(list) {
					if !strings.Contains(" "+e.fs.CPUFeatures+" ", " "+f+" ") {
						t.Errorf("it announces %s, which is not there", f)
					}
				}
			}
		}
		if f, err := e.fs.Read(cpuDir + "/cpu" + strconv.Itoa(cores-1) + "/cpufreq/cpuinfo_max_freq"); err != nil || string(f) != lastSpeed+"\n" {
			t.Errorf("the speed of the last core: %q %v", f, err)
		}
		if kind.ptr == 8 { // mrs x0, midr_el1; mrs x1, cntfrq_el0; stp x0, x1, [x2]; ret
			code := e.Alloc(4096, ProtRead|ProtWrite|emu.ProtExec)
			_ = e.WriteBytes(code, binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(nil, 0xd5380000), 0xd53be001), 0xa9000440), 0xd65f03c0))
			if _, err := e.CallFunc(code, 0, 0, buf); err != nil {
				t.Fatal(err)
			}
			// An instruction is there if its feature is announced, and only then.
			for feature, insn := range map[string]uint32{"atomics": 0x88e0fc42 /* casal w0, w2, [x2] */, "asimddp": 0x6e809400 /* udot v0.4s, v0.16b, v0.16b */, "sha3": 0xce000000, /* eor3 v0.16b, v0.16b, v0.16b, v0.16b */
				"rng": 0xd53b2400 /* mrs x0, rndr */, "ecv": 0xd53be0c0 /* mrs x0, cntvctss_el0 */} {
				at := code + 64
				_ = e.WriteBytes(at, binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(nil, insn), 0xd65f03c0))
				_, err := e.CallFunc(at, 0, 0, buf+64)
				if there := slices.Contains(strings.Fields(e.fs.CPUFeatures), feature); there != (err == nil) {
					t.Errorf("%s announced: %v, and its instruction: %v", feature, there, err)
				}
			}
			midr, _ := e.ReadU64(buf)
			frequency, _ := e.ReadU64(buf + 8)
			if midr != wantMIDR || frequency != wantFrequency {
				t.Errorf("the processor says it is %#x, at %d Hz", midr, frequency)
			}
			for _, list := range regexp.MustCompile(`(?m)^Features\s*: (.*)$`).FindAllStringSubmatch(d.Files["/proc/cpuinfo"], -1) {
				if list[1] != e.fs.CPUFeatures || !strings.Contains(string(info), list[0]) {
					t.Errorf("the phone has %s, and here there is %s", list[1], e.fs.CPUFeatures)
				}
			}
		}
	}
}

// What comes with the emulator is of models: nothing in it is of one phone.
func TestKnownDevicesAreNobodys(t *testing.T) {
	one := regexp.MustCompile(`(?i)serial|imei|meid|iccid|android_id|macaddr|bdaddr|phone_?num|barcode`)
	if len(KnownDevices()) < 171 {
		t.Error(KnownDevices())
	}
	for _, name := range KnownDevices() {
		d, err := KnownDevice(name)
		if err != nil {
			t.Fatal(name, err)
		}
		for k, v := range d.Properties {
			if one.MatchString(k) && v != "" && !strings.HasSuffix(k, ".imei.sv") && !strings.HasPrefix(k, "persist.log.tag.") {
				t.Errorf("%s: %s = %s", name, k, v)
			}
		}
		if name != "generic" && len(d.About) == 0 {
			t.Errorf("%s does not say where it comes from", name)
		}
		e, err := New(Config{Device: d, AssetRoot: "../assets"})
		if err != nil {
			t.Fatal(name, err)
		}
		want := 34
		if _, version, says := strings.Cut(name, "-android"); says {
			want = map[string]int{"15": 35, "16": 36}[version]
		}
		if e.API() != want || d.Properties["ro.build.version.sdk"] != strconv.Itoa(want) {
			t.Errorf("%s runs on API %d and says %s, want %d", name, e.API(), d.Properties["ro.build.version.sdk"], want)
		}
		e.Close()
	}
	if _, err := KnownDevice("nope"); err == nil || !strings.Contains(err.Error(), "motorola-edge-50-pro") {
		t.Error(err)
	}
}

// A program may run on any core: it has what all of them have.
func TestDeviceOfUnequalCores(t *testing.T) {
	d := &Device{Files: map[string]string{"/proc/cpuinfo": "processor : 0\nFeatures : fp asimd atomics sve\n\nprocessor : 1\nFeatures : fp asimd atomics sha3\n"}}
	if f := d.features(); f != arm64.BaseFeatures|arm64.HasATOMICS {
		t.Errorf("%s", f)
	}
	if f := (&Device{}).features(); f != arm64.BaseFeatures {
		t.Errorf("of a device that says nothing: %s", f)
	}
}

func TestDeviceOfAFile(t *testing.T) {
	d := &Device{KernelRelease: "3.10.0-mine", KernelVersion: "#7", Properties: map[string]string{
		"ro.product.model": "Mine", "ro.product.brand": "Brand", "ro.build.version.sdk": "23", "ro.build.fingerprint": "f", "ro.serialno": "S1"},
		Files: map[string]string{cpuDir + "/possible": "0-3\n", "/proc/meminfo": "MemTotal: 1000 kB\nMemFree: 10 kB\n"}}
	file := filepath.Join(t.TempDir(), "device.json")
	if err := d.Write(file); err != nil {
		t.Fatal(err)
	}
	d, err := ReadDevice(file)
	if err != nil || d.Title() != "Brand Mine" {
		t.Fatal(err)
	}
	e, err := New(Config{Device: d, AssetRoot: "../assets"})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if e.API() != 23 || e.kctx.Release != "3.10.0-mine" {
		t.Error("the device was not used:", e.API(), e.kctx.Release)
	}
	if v, ok := e.GetProperty("ro.board.platform"); ok {
		t.Errorf("a property of the usual device is still there: %s", v)
	}
	if v, ok := e.GetProperty("ro.serialno"); ok {
		t.Errorf("a serial number of a file of devices: %s", v)
	}
	if n, _ := e.CallSymbol("sysconf", 97); n != 4 {
		t.Errorf("%d cores online", n)
	}
	set := e.WriteScratch([]byte{0xf0, 0, 0, 0, 0, 0, 0, 0})
	if r, _ := e.CallSymbol("sched_setaffinity", 0, 8, set); int32(r) != -1 {
		t.Error("it can run on cores that there are not")
	}

	for name, bad := range map[string]string{"no property": `{}`, "ro.build.version.sdk is": `{"properties":{"ro.product.model":"m","ro.build.fingerprint":"f","ro.build.version.sdk":"x"}}`,
		"does not describe the machine": `{"properties":{"ro.product.model":"m","ro.build.fingerprint":"f","ro.build.version.sdk":"34"},"files":{"/data/x":""}}`,
		"from 1 to 32 cores":            `{"properties":{"ro.product.model":"m","ro.build.fingerprint":"f","ro.build.version.sdk":"34"},"files":{"` + cpuDir + `/possible":"0-32"}}`, "invalid": `[`,
		`unknown field "sensor"`:   `{"properties":{"ro.product.model":"m","ro.build.fingerprint":"f","ro.build.version.sdk":"34"},"sensor":[]}`,
		`unknown field "max_rnge"`: `{"properties":{"ro.product.model":"m","ro.build.fingerprint":"f","ro.build.version.sdk":"34"},"sensors":[{"max_rnge":1}]}`,
		"after the end":            `{"properties":{"ro.product.model":"m","ro.build.fingerprint":"f","ro.build.version.sdk":"34"}} {}`} {
		_ = os.WriteFile(file, []byte(bad), 0o600)
		if _, err := ReadDevice(file); err == nil || !strings.Contains(err.Error()+" invalid", name) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Each phone is in the table of the document, and in the test above.
func TestPhonesAreInTheDocument(t *testing.T) {
	document, err := os.ReadFile("../ANDROID14.md")
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.ReadFile("profile_test.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range KnownDevices() {
		if !strings.Contains(string(document), "`"+name+"`") {
			t.Errorf("%s is not in ANDROID14.md", name)
		}
		if name != genericDevice && !strings.Contains(string(self), "{\""+name+"\", 0x") {
			t.Errorf("%s is not tried", name)
		}
	}
}
