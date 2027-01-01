package emulator

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"maps"
	"net/netip"
	"strings"
	"time"

	"github.com/suelsilva/gonidbg/dvm"
)

// What is of the owner of a phone and not of its model: the operator, the network it is in,
// the settings and the identifiers. All of it comes out of Config.Unit and the device, so
// it agrees with itself and is the same in every run. Without a Unit there is no owner,
// and all this is left to the Jni handler, which goes first in any case.
//
// The identifiers are for tests, and say so: they have the form and the size of real ones,
// but all end with the same mark, to be told apart (see TestMark), so that how they begin is
// spread as in real ones. Those that Android does not
// give to an application (IMEI, IMSI, serial number) are refused, as it does.

// Owner is what Emulator.Owner gives.
type Owner = dvm.Owner

// TestMark ends the identifiers of an Owner, in hexadecimal: it reads "test". The IMEI, the
// IMSI and the ICCID are of the ranges that the standards keep for tests, which are told by
// how they begin.
const TestMark = "7e57"

// Owner is who has the phone, or nil without a Config.Unit.
func (e *Emulator) Owner() *Owner {
	if e.owner == nil {
		return nil
	}
	o := *e.owner
	o.AndroidID = e.androidID() // these depend on the application, which can come later
	o.Self = e.self()
	return &o
}

// androidID is another for each signer of applications, since Android 8.
func (e *Emulator) androidID() string {
	whose := "android id"
	if e.android.api >= 26 {
		for _, s := range e.vm.App().Signatures {
			whose += "\x00" + string(s)
		}
	}
	return hex.EncodeToString(e.identity(whose, 6)) + TestMark
}

// identity gives n bytes for a purpose, always the same for the phone.
func (e *Emulator) identity(what string, n int) []byte {
	var out []byte
	for i := 0; len(out) < n; i++ {
		b := sha256.Sum256(fmt.Appendf(nil, "%s\x00%s\x00%s\x00%d", e.cfg.Unit, e.deviceName(), what, i))
		out = append(out, b[:]...)
	}
	return out[:n]
}

func (e *Emulator) deviceName() string {
	if d := e.cfg.Device; d != nil {
		return d.Name
	}
	return ""
}

// uuidOf makes a random UUID of 16 bytes.
func uuidOf(b []byte) string {
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// carriers are the three big ones of Brazil, each with about its part of the lines.
var carriers = []struct {
	upTo float64
	dvm.Carrier
}{
	{0.40, dvm.Carrier{Name: "VIVO", Code: "72411", Country: "br"}},
	{0.74, dvm.Carrier{Name: "Claro BR", Code: "72405", Country: "br"}},
	{1.01, dvm.Carrier{Name: "TIM", Code: "72403", Country: "br"}},
}

// carrier is the owner's, for a phone that is in Brazil.
func (e *Emulator) carrier() *dvm.Carrier {
	if e.cfg.Unit == "" || e.baseProps["persist.sys.timezone"] != "America/Sao_Paulo" {
		return nil
	}
	x := moment{seed: e.seed()}.draw("carrier", 0)
	for _, c := range carriers {
		if x < c.upTo {
			return &c.Carrier
		}
	}
	return nil
}

// carrierProperties are what the telephone part of Android sets, for each of the slots.
func (e *Emulator) carrierProperties() map[string]string {
	c := e.carrier()
	if c == nil {
		return nil
	}
	first, state := "", "LOADED"
	if e.baseProps["persist.radio.multisim.config"] == "dsds" { // the second is empty
		first, state = ",", "LOADED,ABSENT"
	}
	props := map[string]string{"gsm.sim.state": state, "gsm.operator.isroaming": "false" + strings.Replace(first, ",", ",false", 1)}
	for _, of := range []string{"gsm.operator.", "gsm.sim.operator."} {
		props[of+"alpha"], props[of+"numeric"], props[of+"iso-country"] = c.Name+first, c.Code+first, c.Country+first
	}
	return props
}

// atWifi is whether the phone is in a Wi-Fi network: at home, and where its owner spends the
// day if there is one there. On the way it is not.
func (m moment) atWifi() bool {
	at := m.at.Add(-weekStarts * time.Hour)
	day := time.Date(at.Year(), at.Month(), at.Day(), weekStarts, 0, 0, 0, at.Location())
	id, hour := day.Unix()/3600, m.at.Sub(day).Hours()
	in := func(what string, from, to float64) float64 { return from + (to-from)*m.draw(what, id) }
	leaves, away, place := in("leaves", 3, 5.6), in("away", 7.5, 11.5), m.draw("work has wifi", 0) < 0.6
	if d := day.Weekday(); d == time.Saturday || d == time.Sunday {
		if m.draw("goes out", id) > 0.65 {
			return true
		}
		leaves, away, place = in("leaves", 5.5, 15), in("away", 1.5, 5), m.draw("there is wifi", id) < 0.35
	}
	way := in("way", 0.3, 1.2)
	switch {
	case hour < leaves || hour > leaves+away:
		return true
	case hour < leaves+way || hour > leaves+away-way:
		return false
	}
	return place
}

// mobileInterface is what the interface of the mobile network is called with each maker of
// chips. The number at the end depends on the phone and is estimated.
func (e *Emulator) mobileInterface() string {
	maker, _ := e.GetProperty("ro.soc.manufacturer")
	switch strings.ToLower(maker) {
	case "mediatek":
		return "ccmni1"
	case "samsung", "google":
		return "rmnet1"
	case "spreadtrum":
		return "seth_lte0"
	}
	return "rmnet_data1"
}

// An IMEI that begins with 00 is of a phone for tests, and the network 01 of the country 001
// is that of tests: no phone nor SIM that is sold has them.
const (
	testIMEI    = "00735700"
	testNetwork = "00101"
)

// digits makes a digit of each byte.
func digits(b []byte) string {
	for i := range b {
		b[i] = '0' + b[i]%10
	}
	return string(b)
}

// luhn adds the digit that checks the others.
func luhn(s string) string {
	sum := 0
	for i := range len(s) {
		n := int(s[len(s)-1-i] - '0')
		if i%2 == 0 {
			if n *= 2; n > 9 {
				n -= 9
			}
		}
		sum += n
	}
	return s + string(rune('0'+(10-sum%10)%10))
}

// newOwner works out who has the phone, as it is when it is started: the network does not
// change while the emulator runs.
func (e *Emulator) newOwner() *Owner {
	if e.cfg.Unit == "" {
		return nil
	}
	m := e.moment()
	m.at = m.at.In(e.timeZone())
	o := &Owner{Carrier: e.carrier(), Interface: "wlan0", Wifi: true, Settings: e.settings(m), Packages: e.installed(m)}
	if net := e.cfg.Network; net != nil && net.Address.Is4() {
		o.Address = net.Address
	} else if o.Carrier == nil || m.atWifi() {
		b := e.identity("home", 2)
		o.Address = netip.AddrFrom4([4]byte{192, 168, []byte{0, 1, 15, 100}[b[0]%4], 2 + b[1]%250})
	} else {
		b := e.identity(fmt.Sprint("mobile ", m.at.Unix()/21600), 3)
		o.Wifi, o.Interface = false, e.mobileInterface()
		o.Address = netip.AddrFrom4([4]byte{10, b[0], b[1], 1 + b[2]%254})
	}

	b := e.identity("advertising", 16)
	copy(b[12:], []byte{0x7e, 0x57, 0x7e, 0x57})
	o.AdvertisingID = uuidOf(b)
	o.DRMID = e.identity("drm", 32)
	copy(o.DRMID[28:], []byte{0x7e, 0x57, 0x7e, 0x57})
	o.AppSetID = uuidOf(append(e.identity("app set", 12), 0x7e, 0x57, 0x7e, 0x57))
	o.GSFID = e.gsfID()
	if w := e.has().Widevine; w != nil {
		o.DRMLevel, o.HDCP = w.Level, w.HDCP
	}
	e.fillNetwork(o, m)
	o.Started, o.BootID = e.started().In(e.timeZone()), e.bootID()
	slots := 1
	if e.baseProps["persist.radio.multisim.config"] == "dsds" {
		slots = 2
	}
	for i := range slots {
		o.IMEI = append(o.IMEI, luhn(testIMEI+digits(e.identity(fmt.Sprint("imei ", i), 6))))
	}
	o.IMSI = testNetwork + digits(e.identity("imsi", 10))
	o.ICCID = luhn("89" + testNetwork + digits(e.identity("iccid", 11)))
	o.Serial = strings.ToUpper(hex.EncodeToString(e.identity("serial", 4)) + TestMark)
	o.Email = "test-" + hex.EncodeToString(e.identity("email", 5)) + "@example.com"
	return o
}

// settings are those of Settings.Secure, Global and System that an application may ask for.
func (e *Emulator) settings(m moment) map[string]string {
	pick := func(what string, of ...string) string { return of[int(m.draw(what, 0)*float64(len(of)))] }
	yes := func(what string, p float64) string {
		if m.draw(what, 0) < p {
			return "1"
		}
		return "0"
	}
	keyboard := "com.google.android.inputmethod.latin/com.android.inputmethod.latin.LatinIME"
	if maker, _ := e.GetProperty("ro.product.manufacturer"); strings.EqualFold(maker, "samsung") {
		keyboard = "com.samsung.android.honeyboard/.service.HoneyBoardService"
	}
	return map[string]string{
		"secure/default_input_method": keyboard, "secure/accessibility_enabled": "0", "secure/location_mode": "3",
		"global/adb_enabled": "0", "global/development_settings_enabled": "0", "global/airplane_mode_on": "0",
		"global/auto_time": "1", "global/auto_time_zone": "1", "global/device_provisioned": "1", "global/mobile_data": "1",
		"global/stay_on_while_plugged_in": "0", "global/wifi_on": "1", "global/bluetooth_on": yes("bluetooth", 0.6),
		"system/screen_brightness": fmt.Sprint(int(30 + 200*m.draw("brightness", m.at.Unix()/3600))), "system/screen_brightness_mode": yes("automatic", 0.75),
		"system/screen_off_timeout": pick("timeout", "30000", "30000", "60000", "120000", "300000"), "system/accelerometer_rotation": yes("rotation", 0.4),
		"system/font_scale":    "1.0",
		"secure/ui_night_mode": pick("night mode", "1", "2"), // light, or dark
	}
}

// started is when the phone was turned on.
func (e *Emulator) started() time.Time {
	return e.kctx.Now().Add(-e.kctx.SinceBoot()).Round(time.Second)
}

// gsfID is a number that begins with 3, as those that Google gives.
func (e *Emulator) gsfID() uint64 {
	b := e.identity("gsf", 8)
	b[0], b[6], b[7] = b[0]&0x0f|0x30, 0x7e, 0x57
	return binary.BigEndian.Uint64(b)
}

// fillNetwork says how good the network is, and how loud the phone.
func (e *Emulator) fillNetwork(o *Owner, m moment) {
	hour := m.at.Unix() / 3600
	o.Online = e.cfg.Network != nil
	if o.Wifi {
		o.Signal = int32(-42 - 32*m.draw("signal", hour))
		o.LinkSpeed, o.Frequency = 866, 5180
		if m.draw("old router", 0) < 0.35 {
			o.LinkSpeed, o.Frequency = 144, 2437
		}
		if o.Signal < -62 {
			o.LinkSpeed /= 2
		}
	}
	// Most are silent or shake at work and at night.
	quiet := 0.35
	if h := m.at.Hour(); h < 7 || h >= 23 {
		quiet = 0.6
	}
	o.Ringer = 2
	if x := m.draw("ringer", hour/6); x < quiet*0.6 {
		o.Ringer = 1
	} else if x < quiet {
		o.Ringer = 0
	}
	level := func(what string, most float64) int32 { return int32(1 + most*m.draw(what, hour/6)) }
	o.Volume = map[int]int32{0: level("voice", 4), 3: level("music", 14), 4: level("alarm", 6), 1: 0, 2: 0, 5: 0}
	if o.Ringer == 2 {
		ring := level("ring", 6)
		o.Volume[1], o.Volume[2], o.Volume[5] = ring, ring, ring
	}
}

// bootID tells one start of the phone from another: it is the same while it is on.
func (e *Emulator) bootID() string {
	b := sha256.Sum256(fmt.Appendf(nil, "%x\x00boot\x00%d", e.seed(), e.started().Unix()))
	return uuidOf(b[:16])
}

func (e *Emulator) addCarrier() { maps.Copy(e.baseProps, e.carrierProperties()) }
