package emulator

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/suelsilva/gonidbg/dvm"
)

// Every value of every phone has the form and the unit that Android gives it, and agrees
// with the others: in some hours of a week, for an owner of each.
func TestFormats(t *testing.T) {
	const (
		uuid = `[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}`
		pkg  = `^[a-zA-Z][\w]*(\.[a-zA-Z][\w]*)*$`
	)
	for i, name := range KnownDevices() {
		if name == genericDevice {
			continue
		}
		t.Run(name, func(t *testing.T) {
			is := func(what, value, form string) {
				t.Helper()
				if !regexp.MustCompile("^(" + form + ")$").MatchString(value) {
					t.Errorf("%s: %q is not %s", what, value, form)
				}
			}
			between := func(what string, value, least, most float64) {
				t.Helper()
				if value < least || value > most {
					t.Errorf("%s: %v is not from %v to %v", what, value, least, most)
				}
			}
			for k := range 2 {
				at := time.Date(2027, 2, 1+k, (11*k+i)%24, 13, 0, 0, time.UTC)
				e := ownerOf(t, name, "account "+strconv.Itoa(i), at)
				o, p := e.Owner(), e.baseProps
				is("Android ID", o.AndroidID, `[0-9a-f]{16}`)
				is("advertising", o.AdvertisingID, uuid)
				is("app set", o.AppSetID, uuid)
				is("GSF", strconv.FormatUint(o.GSFID, 10), `[34]\d{18}`)
				is("serial", o.Serial, `[A-Z0-9]{8,20}|[a-z0-9]{8,20}`)
				is("boot_id", o.BootID, uuid)
				if len(o.DRMID) != 32 {
					t.Errorf("DRM of %d bytes", len(o.DRMID))
				}
				for _, imei := range o.IMEI {
					is("IMEI", imei, `\d{15}`)
					if luhn(imei[:14]) != imei {
						t.Errorf("IMEI %s does not check", imei)
					}
				}
				is("IMSI", o.IMSI, `\d{15}`)
				is("ICCID", o.ICCID, `89\d{17,18}`)
				if luhn(o.ICCID[:len(o.ICCID)-1]) != o.ICCID {
					t.Errorf("ICCID %s does not check", o.ICCID)
				}
				if o.Carrier == nil {
					t.Fatal("no operator")
				}
				is("operator", o.Carrier.Code+o.Carrier.Country, `724\d\dbr`)
				slots := strings.Count(p["gsm.sim.state"], ",") + 1
				if slots != len(o.IMEI) {
					t.Errorf("%d slots and %d IMEI", slots, len(o.IMEI))
				}

				b := e.battery()
				capacity := float64(e.cfg.Device.BatteryMAh)
				between("level", float64(b.Level), 0, 100)
				between("temperature", float64(b.Temperature), 180, 450) // tenths
				between("voltage", float64(b.Voltage), 3300, 4600)       // mV
				between("charge", float64(b.Charge), 0, capacity*1000)   // µAh
				between("charge against the level", float64(b.Charge)/capacity/10-float64(b.Level), -1.5, 1.5)
				between("current", float64(b.Current), -capacity*1000*1.5, capacity*1000*2) // µA
				if !b.Plugged && b.Current >= 0 || b.Full && (b.Level != 100 || !b.Plugged) {
					t.Errorf("%+v", b)
				}
				total, free := e.kctx.FileSpace("/data")
				between("disk", float64(total)/1e9, 0.75*float64(e.cfg.Device.StorageGB), 1.03*float64(e.cfg.Device.StorageGB))
				between("free", float64(free)/float64(total), 0.1, 0.9)
				all, available, threshold := e.ram()
				if all < 1<<30 || available >= all || available <= threshold {
					t.Errorf("memory %d %d %d", all, available, threshold)
				}
				c := e.configuration()
				between("width", float64(c.Width), 700, 2300)
				between("density", float64(c.Density), 200, 640)
				if o.Wifi {
					between("signal", float64(o.Signal), -90, -30)
					is("address", o.Address.String(), `192\.168\.\d+\.\d+`)
				} else {
					is("address", o.Address.String(), `10\.\d+\.\d+\.\d+`)
				}
				for _, a := range o.Packages {
					is("package", a.Name, pkg[1:len(pkg)-1])
				}
				if !slices.IsSortedFunc(o.Packages, func(a, b dvm.Package) int { return strings.Compare(a.Name, b.Name) }) {
					t.Error("applications out of order")
				}
				for key, form := range map[string]string{"ro.build.fingerprint": `[^/]+/[^/]+/[^:]+:\d+/[^/]+/[^:]+:user/release-keys`, "ro.build.version.security_patch": `20\d\d-\d\d-\d\d`,
					"ro.build.version.sdk": `3[456]`, "ro.sf.lcd_density": `\d{3}`, "ro.build.date.utc": `1\d{9}`, "persist.sys.timezone": `America/Sao_Paulo`} {
					is(key, p[key], form)
				}
			}
		})
	}
}
