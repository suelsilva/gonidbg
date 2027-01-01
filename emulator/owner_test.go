package emulator

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/suelsilva/gonidbg/dvm"
)

func ownerOf(t *testing.T, device, unit string, at time.Time) *Emulator {
	t.Helper()
	d, err := KnownDevice(device)
	if err != nil {
		t.Fatal(err)
	}
	e, err := New(Config{Device: d, Unit: unit, Epoch: at.Unix(), Network: &Network{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e
}

// The owner of a unit is always the same, that of another is another, and each identifier
// has the form of a real one and the mark of a test.
func TestOwner(t *testing.T) {
	at := time.Date(2027, 1, 5, 23, 30, 0, 0, time.UTC)
	seen := map[string]string{}
	for i := range 60 {
		unit := fmt.Sprint("account ", i)
		o, again := ownerOf(t, "moto-g84", unit, at).Owner(), ownerOf(t, "moto-g84", unit, at.AddDate(0, 0, 3)).Owner()
		if o.AndroidID != again.AndroidID || o.AdvertisingID != again.AdvertisingID || string(o.DRMID) != string(again.DRMID) || o.Email != again.Email || *o.Carrier != *again.Carrier {
			t.Fatalf("%s changes from one day to another: %+v %+v", unit, o, again)
		}
		if len(o.DRMID) != 32 {
			t.Errorf("%d bytes", len(o.DRMID))
		}
		for form, id := range map[string]string{
			"^[0-9a-f]{12}" + TestMark + "$": o.AndroidID,
			"^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{4}" + TestMark + TestMark + "$":  o.AdvertisingID,
			"^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{4}" + TestMark + TestMark + " $": o.AppSetID + " ",
			"^[0-9a-f]{56}" + TestMark + TestMark + "$":                                                        fmt.Sprintf("%x", o.DRMID),
			"^3[0-9a-f]{11}" + TestMark + "$":                                                                  fmt.Sprintf("%x", o.GSFID),
			"^" + testIMEI + "[0-9]{7}$":                                                                       o.IMEI[0],
			"^" + testIMEI + "[0-9]{7} $":                                                                      o.IMEI[1] + " ", // of the other slot
			"^00101[0-9]{10}$":                                                                                 o.IMSI,
			"^8900101[0-9]{12}$":                                                                               o.ICCID,
			"^[0-9A-F]{8}7E57$":                                                                                o.Serial,
			`^test-[0-9a-f]{10}@example\.com$`:                                                                 o.Email,
		} {
			if !regexp.MustCompile(form).MatchString(id) {
				t.Errorf("%s: %q is not %s", unit, id, form)
			}
			if other := seen[id]; other != "" {
				t.Errorf("%s and %s have %s", other, unit, id)
			}
			seen[id] = unit
		}
		if again.IMEI[0] != o.IMEI[0] || again.IMSI != o.IMSI || again.ICCID != o.ICCID || again.Serial != o.Serial || o.IMEI[0] == o.IMEI[1] {
			t.Errorf("%s: %+v %+v", unit, o, again)
		}
		seen[o.Carrier.Name] = "a carrier"
	}
	for _, c := range carriers {
		if seen[c.Name] == "" {
			t.Errorf("nobody has %s", c.Name)
		}
	}
	d, _ := KnownDevice("moto-g84")
	e, err := New(Config{Device: d})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if o, v := e.Owner(), e.baseProps["gsm.operator.numeric"]; o != nil || v != "" {
		t.Errorf("without a unit: %+v, %q", o, v)
	}
}

// The network is Wi-Fi at night and the mobile one at times of the day; and what Java, the
// properties and native code say of it, and of the operator, is one.
func TestOwnerAgrees(t *testing.T) {
	brazil := time.FixedZone("", -3*3600)
	kinds := map[bool]int{}
	for hour := range 48 {
		at := time.Date(2027, 1, 5, 3, 20, 0, 0, brazil).Add(time.Duration(hour) * time.Hour)
		e := ownerOf(t, "moto-g84", "account 1", at)
		o := e.Owner()
		kinds[o.Wifi]++
		if night := at.Hour() < 5; night && !o.Wifi {
			t.Errorf("%s: not at home", at)
		}
		if (o.Interface == "wlan0") != o.Wifi || o.Address.String()[:3] != map[bool]string{true: "192", false: "10."}[o.Wifi] {
			t.Errorf("%s: %+v", at, o)
		}
		if l := e.kctx.Link; l.Name != o.Interface || l.Address != o.Address || l.Mobile == o.Wifi {
			t.Errorf("%s: %+v", at, l)
		}
		numeric, _ := e.GetProperty("gsm.sim.operator.numeric")
		c := e.configuration()
		if numeric != o.Carrier.Code+"," || fmt.Sprintf("%d%02d", c.MCC, c.MNC) != o.Carrier.Code {
			t.Errorf("%q, %d %d and %+v", numeric, c.MCC, c.MNC, o.Carrier)
		}
		vm := e.VM()
		service := vm.Application()
		args := dvm.NewVaList(vm, []uint64{uint64(uint32(dvm.NewString(vm, "phone")))})
		phone, ok := vm.CallJava(service, "android/content/Context->getSystemService(Ljava/lang/String;)Ljava/lang/Object;", args)
		if !ok {
			t.Fatal("no service")
		}
		if v, ok := vm.CallJava(phone.(*dvm.Object), "android/telephony/TelephonyManager->getSimOperator()Ljava/lang/String;", dvm.NewVaList(vm, nil)); !ok || v.(*dvm.Object).Value != o.Carrier.Code {
			t.Errorf("Java says %v", v)
		}
	}
	if kinds[true] == 0 || kinds[false] == 0 {
		t.Errorf("Wi-Fi in %d hours, and not in %d", kinds[true], kinds[false])
	}
}

func TestLuhn(t *testing.T) {
	for _, s := range []string{"490154203237518", "79927398713"} { // examples of the standard
		if got := luhn(s[:len(s)-1]); got != s {
			t.Errorf("%s, want %s", got, s)
		}
	}
}

// boot_id lasts as long as the phone is on.
func TestBootID(t *testing.T) {
	at := time.Date(2027, 1, 5, 12, 0, 0, 0, time.UTC)
	id := func(unit string, at time.Time) string {
		b, err := ownerOf(t, "moto-g84", unit, at).fs.Read("/proc/sys/kernel/random/boot_id")
		if err != nil || !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}\n$`).Match(b) {
			t.Fatalf("%q %v", b, err)
		}
		return strings.TrimSpace(string(b))
	}
	seen := map[string]bool{}
	last, changes := "", 0
	for i := range 8 * 21 {
		if v := id("account 1", at.Add(time.Duration(i)*3*time.Hour)); v != last {
			if seen[v] {
				t.Errorf("%s comes back", v)
			}
			seen[v], last = true, v
			changes++
		}
	}
	if changes < 3 || changes > 5 { // it is started once a week
		t.Errorf("%d in three weeks", changes)
	}
	e := ownerOf(t, "moto-g84", "account 1", at) // its week begins at four in the morning there
	m := e.moment()
	m.at = m.at.In(time.FixedZone("", -3*3600))
	if up := m.at.Sub(m.upSince()); e.kctx.SinceBoot() != up {
		t.Errorf("up for %s, and not %s", e.kctx.SinceBoot(), up)
	}
	if o := e.Owner(); o.BootID != id("account 1", at) || o.Started.Sub(m.upSince()).Abs() > time.Second {
		t.Errorf("%s, on since %s", o.BootID, o.Started)
	}
	if id("account 1", at) == id("account 2", at) {
		t.Error("two phones have one")
	}
}

// The tables of CONTAS.md are what comes out.
func TestAccountsOfTheDocument(t *testing.T) {
	b, err := os.ReadFile("../CONTAS.md")
	if err != nil {
		t.Fatal(err)
	}
	at := func(day int) time.Time { return time.Date(2027, 1, day, 18, 0, 0, 0, time.UTC) }
	has := func(unit string, texts ...string) {
		t.Helper()
		for _, s := range texts {
			if !strings.Contains(string(b), s) {
				t.Errorf("%s: %s is not there", unit, s)
			}
		}
	}
	const moto = "0b9d1c52-6f0e-4a57-9c3e-000000000001"
	for unit, device := range map[string]string{moto: "moto-g84", "42": "galaxy-s24"} {
		o := ownerOf(t, device, unit, at(4)).Owner()
		drm := fmt.Sprintf("%x", o.DRMID)
		has(unit, o.AndroidID, o.AdvertisingID, o.AppSetID, fmt.Sprintf("%x", o.GSFID), drm[:8]+"…"+drm[56:], o.Email, o.IMSI, o.ICCID, o.Serial, o.Carrier.Name+", "+o.Carrier.Code, "`"+o.Interface+"`, "+o.Address.String())
		has(unit, o.IMEI...)
	}
	for days, on := range map[string][]int{"| 4 a 9 de janeiro | ": {4, 9}, "| 10 a 14 de janeiro | ": {10, 14}, "| 15 de janeiro | ": {15}} {
		for _, day := range on {
			o := ownerOf(t, "moto-g84", moto, at(day)).Owner()
			has(moto, days+o.Started.Format("02/01, 15:04")+" | `"+o.BootID+"` |")
		}
	}
	for _, name := range []string{"android", "com.android.vending", "com.google.android.gms", "com.google.android.providers.media.module", "com.google.android.webview"} {
		has("any", "`"+name+"`")
	}
	// The year of its applications.
	e := ownerOf(t, "moto-g84", moto, at(4))
	var had []string
	for day := range 365 {
		var now []string
		m := moment{at(4 + day), e.seed()}
		for _, p := range e.installed(m) {
			if !p.System {
				now = append(now, p.Name)
			}
		}
		if day == 0 {
			has(moto, fmt.Sprintf("Em 4 de janeiro ela tem %d:\n\n```text\n%s\n```", len(now), strings.Join(now, "\n")))
		} else {
			date := m.at.Format("02/01")
			for _, name := range now {
				if !slices.Contains(had, name) {
					has(moto, "| "+date+" | instala | `"+name+"` |")
				}
			}
			for _, name := range had {
				if !slices.Contains(now, name) {
					has(moto, "| "+date+" | remove | `"+name+"` |")
				}
			}
		}
		had = now
	}
}

// How the identifiers begin is spread evenly, as in real ones: a sample taken by a prefix
// has its part of the accounts.
func TestIdentifiersAreSpread(t *testing.T) {
	e := ownerOf(t, "moto-g84", "account 1", time.Date(2027, 1, 5, 12, 0, 0, 0, time.UTC))
	const accounts = 8000
	count := map[string]map[string]int{}
	seen := map[string]bool{}
	for i := range accounts {
		e.cfg.Unit = fmt.Sprint("account ", i)
		o := e.newOwner()
		for name, id := range map[string]string{"Android ID": e.androidID(), "advertising": o.AdvertisingID, "app set": o.AppSetID, "DRM": fmt.Sprintf("%x", o.DRMID), "serial": o.Serial} {
			if seen[name+id] {
				t.Fatalf("two have the %s %s", name, id)
			}
			seen[name+id] = true
			if count[name] == nil {
				count[name] = map[string]int{}
			}
			count[name][strings.ToLower(id[:1])]++
			count[name][strings.ToLower("2nd "+id[1:2])]++
		}
	}
	for name, of := range count {
		if len(of) != 32 {
			t.Errorf("%s begins in %d ways", name, len(of))
		}
		for digit, n := range of {
			if n < accounts/16*80/100 || n > accounts/16*120/100 {
				t.Errorf("%s: %d of %d have %s", name, n, accounts, digit)
			}
		}
	}
}

// The disk of StatFs is that of statfs, and the screen that of the phone.
func TestSystemOfAPhone(t *testing.T) {
	e := ownerOf(t, "moto-g84", "account 1", time.Date(2027, 1, 5, 12, 0, 0, 0, time.UTC))
	vm := e.VM()
	call := func(o *dvm.Object, sig string, args ...string) any {
		t.Helper()
		var refs []uint64
		for _, a := range args {
			refs = append(refs, uint64(uint32(dvm.NewString(vm, a))))
		}
		v, ok := vm.CallJava(o, sig, dvm.NewVaList(vm, refs))
		if !ok {
			t.Fatalf("%s is not answered", sig)
		}
		return v
	}
	const S = "Ljava/lang/String;"
	fs, ok := vm.NewJava(vm.ResolveClass("android/os/StatFs"), "android/os/StatFs-><init>("+S+")V", dvm.NewVaList(vm, []uint64{uint64(uint32(dvm.NewString(vm, "/data")))}))
	if !ok {
		t.Fatal("no StatFs")
	}
	total, free := e.kctx.FileSpace("/data")
	if a, b := call(fs, "android/os/StatFs->getTotalBytes()J"), call(fs, "android/os/StatFs->getAvailableBytes()J"); a != total/4096*4096 || b != free/4096*4096 || total < 100e9 {
		t.Errorf("%v and %v, not %d and %d", a, b, total, free)
	}
	window := call(vm.Application(), "android/content/Context->getSystemService("+S+")Ljava/lang/Object;", "window").(*dvm.Object)
	display := call(window, "android/view/WindowManager->getDefaultDisplay()Landroid/view/Display;").(*dvm.Object)
	if hz := call(display, "android/view/Display->getRefreshRate()F"); hz != float32(120) {
		t.Errorf("%v Hz", hz)
	}
	if n := call(call(nil, "java/lang/Runtime->getRuntime()Ljava/lang/Runtime;").(*dvm.Object), "java/lang/Runtime->availableProcessors()I"); n != int32(8) {
		t.Errorf("%v cores", n)
	}
	night := call(call(vm.Application(), "android/content/Context->getSystemService("+S+")Ljava/lang/Object;", "uimode").(*dvm.Object), "android/app/UiModeManager->getNightMode()I")
	if night != e.configuration().Night {
		t.Errorf("night mode %v, and %d", night, e.configuration().Night)
	}
}

// So are those of IDENTIFICADORES.md.
func TestIdentifiersOfTheDocument(t *testing.T) {
	b, err := os.ReadFile("../IDENTIFICADORES.md")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2027, 1, 4, 18, 0, 0, 0, time.UTC)
	one, two := ownerOf(t, "moto-g84", "0b9d1c52-6f0e-4a57-9c3e-000000000001", at).Owner(), ownerOf(t, "galaxy-s24", "42", at).Owner()
	code := func(s ...string) string { return "`" + strings.Join(s, "`, `") + "`" }
	for name, of := range map[string]func(o *Owner) string{
		"Android ID": func(o *Owner) string { return code(o.AndroidID) }, "Publicidade": func(o *Owner) string { return code(o.AdvertisingID) },
		"App Set ID": func(o *Owner) string { return code(o.AppSetID) }, "GSF ID, em decimal": func(o *Owner) string { return code(fmt.Sprint(o.GSFID)) },
		"DRM": func(o *Owner) string { return code(fmt.Sprintf("%x", o.DRMID)) }, "IMEI": func(o *Owner) string { return code(o.IMEI...) },
		"IMSI": func(o *Owner) string { return code(o.IMSI) }, "Chip": func(o *Owner) string { return code(o.ICCID) },
		"Número de série": func(o *Owner) string { return code(o.Serial) }, "E-mail": func(o *Owner) string { return code(o.Email) },
		"`boot_id`": func(o *Owner) string { return code(o.BootID) },
	} {
		if row := "| " + name + " | " + of(one) + " | " + of(two) + " |"; !strings.Contains(string(b), row) {
			t.Errorf("%s is not there", row)
		}
	}
}
