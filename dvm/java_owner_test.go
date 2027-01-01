package dvm

import (
	"net/netip"
	"testing"
	"time"
)

// What Java is told of the owner of the phone, what it is refused, and that without an
// owner it is left to the handler.
func TestOwner(t *testing.T) {
	const (
		CX, TM, CM      = "android/content/Context->", "android/telephony/TelephonyManager->", "android/net/ConnectivityManager->"
		NI, NC, WI      = "android/net/NetworkInfo->", "android/net/NetworkCapabilities->", "android/net/wifi/WifiInfo->"
		PM, client      = "android/content/pm/PackageManager->", "com/google/android/gms/ads/identifier/AdvertisingIdClient"
		resolver, group = "(Landroid/content/ContentResolver;" + tS, "android/provider/Settings$"
	)
	j := java{t, NewVM()}
	day := func(n int) time.Time { return time.Unix(1700000000+int64(n)*86400, 0) }
	o := &Owner{AndroidID: "7e57000000000001", AdvertisingID: "7e577e57-0000-4000-8000-000000000001", DRMID: make([]byte, 32), DRMLevel: "L1", HDCP: "2.3", Carrier: &Carrier{"Claro BR", "72405", "br"},
		IMEI: []string{"007357001234563", "007357007654320"}, IMSI: "001017357000001", ICCID: "8900101735700000014", Serial: "7E5700000001",
		Packages: []Package{{Name: "android", System: true, Installed: day(0), Updated: day(0)}, {Name: "com.android.vending", System: true, Installed: day(0), Updated: day(9)},
			{Name: "com.example.app"}, {Name: "com.example.asked", Installed: day(3), Updated: day(8)}, {Name: "com.example.hidden", Installed: day(4), Updated: day(4)}, {Name: "com.example.other", Installed: day(5), Updated: day(5)}},
		Wifi: true, Interface: "wlan0", Address: netip.MustParseAddr("192.168.0.7"), Settings: map[string]string{"global/adb_enabled": "0", "system/font_scale": "1.0", "secure/default_input_method": "a/b"}}
	host := Host{API: 34, Owner: func() *Owner { return o }, Packages: []string{"com.example.other"}, Property: func(n string) (string, bool) { return "dsds", n == "persist.radio.multisim.config" }}
	j.vm.SetHost(host)
	j.vm.App().PackageName, j.vm.App().Queries = "com.example.app", []string{"com.example.asked"}
	ctx := j.vm.Application()
	service := func(name string) *Object {
		return j.call(ctx, CX+"getSystemService("+tS+")Ljava/lang/Object;", name).(*Object)
	}
	is := func(o *Object, sig, want string, args ...any) {
		t.Helper()
		if got := j.show(j.call(o, sig, args...)); got != want {
			t.Errorf("%s of %v: %s, want %s", sig, args, got, want)
		}
	}
	phone, net, wifi := service("phone"), service("connectivity"), service("wifi")
	is(phone, TM+"getSimOperator()"+tS, "72405")
	is(phone, TM+"getNetworkOperatorName()"+tS, "Claro BR")
	is(phone, TM+"getSimCountryIso()"+tS, "br")
	is(phone, TM+"getSimState()I", "5")
	is(phone, TM+"getSimState(I)I", "1", 1)
	is(phone, TM+"getPhoneCount()I", "2")
	is(nil, group+"Secure->getString"+resolver+")"+tS, "7e57000000000001", nil, "android_id")
	is(nil, group+"Secure->getString"+resolver+")"+tS, "a/b", nil, "default_input_method")
	is(nil, group+"Global->getInt"+resolver+"I)I", "0", nil, "adb_enabled", 7)
	is(nil, group+"Global->getInt"+resolver+")I", "0", nil, "adb_enabled")
	if v := j.call(nil, group+"System->getFloat"+resolver+")F", nil, "font_scale"); v != float32(1) {
		t.Error(v)
	}
	info := j.call(nil, client+"->getAdvertisingIdInfo(Landroid/content/Context;)L"+client+"$Info;", ctx).(*Object)
	is(info, client+"$Info->getId()"+tS, o.AdvertisingID)
	is(info, client+"$Info->isLimitAdTrackingEnabled()Z", "false")
	if d, ok := j.vm.DRM(widevine); !ok || len(d.Bytes["deviceUniqueId"]) != 32 || d.Text["securityLevel"] != "L1" || d.Text["maxHdcpLevel"] != "HDCP-2.3" {
		t.Error("there is no Widevine")
	}
	drm := j.make("android/media/MediaDrm", "(Ljava/util/UUID;)V", j.call(nil, "java/util/UUID->fromString("+tS+")Ljava/util/UUID;", "edef8ba9-79d6-4ace-a3c8-27dcd51d21ed"))
	is(drm, "android/media/MediaDrm->getPropertyString("+tS+")"+tS, "L1", "securityLevel")
	if _, ok := j.vm.CallJava(drm, "android/media/MediaDrm->getPropertyString("+tS+")"+tS, NewVaList(j.vm, []uint64{uint64(uint32(NewString(j.vm, "systemId")))})); ok || j.vm.TakeThrown() != nil {
		t.Error("it has a systemId, which is not known: it is for the handler to say")
	}

	for _, on := range []bool{true, false} {
		o.Wifi = on
		kind, typ, ip, rssi := "WIFI", "1", "117483712", "true"
		if !on {
			kind, typ, ip, rssi = "MOBILE", "0", "0", "false"
		}
		n := j.call(net, CM+"getActiveNetworkInfo()Landroid/net/NetworkInfo;").(*Object)
		is(n, NI+"getTypeName()"+tS, kind)
		is(n, NI+"getType()I", typ)
		is(n, NI+"isConnected()Z", "true")
		active := j.call(net, CM+"getActiveNetwork()Landroid/net/Network;")
		caps := j.call(net, CM+"getNetworkCapabilities(Landroid/net/Network;)Landroid/net/NetworkCapabilities;", active).(*Object)
		is(caps, NC+"hasTransport(I)Z", rssi, 1)
		is(caps, NC+"hasTransport(I)Z", "false", 4) // a VPN
		is(caps, NC+"hasCapability(I)Z", rssi, 11)
		is(caps, NC+"hasCapability(I)Z", "true", 15)
		w := j.call(wifi, "android/net/wifi/WifiManager->getConnectionInfo()Landroid/net/wifi/WifiInfo;").(*Object)
		is(w, WI+"getIpAddress()I", ip)
		is(w, WI+"getSSID()"+tS, "<unknown ssid>")
		is(w, WI+"getMacAddress()"+tS, "02:00:00:00:00:00")
	}

	pm := j.call(ctx, CX+"getPackageManager()Landroid/content/pm/PackageManager;").(*Object)
	is(pm, PM+"getInstallerPackageName("+tS+")"+tS, playStore, "com.example.app")
	list := j.call(pm, PM+"getInstalledPackages(I)Ljava/util/List;", 0).(*Object)
	is(list, "java/util/List->size()I", "5")
	const get = PM + "getPackageInfo(" + tS + "I)Landroid/content/pm/PackageInfo;"
	for _, name := range []string{"com.example.app", "com.android.vending", "com.example.asked", "com.example.other"} {
		p, _ := j.call(pm, get, name, 0).(*Object)
		if v, _ := j.vm.JavaField(p, "android/content/pm/PackageInfo->packageName:"+tS); j.show(v) != name {
			t.Errorf("%s is %v", name, v)
		}
	}
	missing := NewVaList(j.vm, []uint64{uint64(uint32(NewString(j.vm, "com.example.hidden"))), 0})
	if _, ok := j.vm.CallJava(pm, get, missing); !ok || j.vm.TakeThrown().Class.Name != "android/content/pm/PackageManager$NameNotFoundException" {
		t.Error("what it may not see is found")
	}
	p := j.call(pm, get, "com.example.asked", 0).(*Object)
	for field, want := range map[string]any{"firstInstallTime:J": day(3).UnixMilli(), "lastUpdateTime:J": day(8).UnixMilli()} {
		if v, _ := j.vm.JavaField(p, "android/content/pm/PackageInfo->"+field); v != want {
			t.Errorf("%s = %v, want %v", field, v, want)
		}
	}
	for name, want := range map[string]int32{"com.android.vending": 1 | 1<<7, "com.example.asked": 0} {
		a := j.call(pm, PM+"getApplicationInfo("+tS+"I)Landroid/content/pm/ApplicationInfo;", name, 0).(*Object)
		if v, _ := j.vm.JavaField(a, "android/content/pm/ApplicationInfo->flags:I"); v.(int32)&(1|1<<7) != want {
			t.Errorf("%s: %#x", name, v)
		}
	}
	is(pm, PM+"getInstallerPackageName("+tS+")"+tS, playStore, "com.example.asked")
	const source, IS = PM + "getInstallSourceInfo(" + tS + ")Landroid/content/pm/InstallSourceInfo;", "android/content/pm/InstallSourceInfo->"
	for name, by := range map[string]any{"com.example.app": playStore, "com.example.asked": playStore, "com.android.vending": nil} {
		s := j.call(pm, source, name).(*Object)
		for method, want := range map[string]any{"getInstallingPackageName()": by, "getInitiatingPackageName()": by, "getOriginatingPackageName()": nil} {
			if got := j.call(s, IS+method+tS); want == nil && got != nil || want != nil && j.show(got) != want {
				t.Errorf("%s: %s is %v, want %v", name, method, j.show(got), want)
			}
		}
	}
	if _, ok := j.vm.CallJava(pm, source, missing); !ok || j.vm.TakeThrown().Class.Name != "android/content/pm/PackageManager$NameNotFoundException" {
		t.Error("who installed what it may not see is told")
	}
	size := func(why string, want int) {
		t.Helper()
		list := j.call(pm, PM+"getInstalledApplications(I)Ljava/util/List;", 0).(*Object)
		if n := j.call(list, "java/util/List->size()I"); n != int32(want) {
			t.Errorf("%s: it sees %v, want %d", why, n, want)
		}
	}
	app := j.vm.App()
	app.Queries = nil
	size("that asks for nothing", 4)
	app.Queries = []string{"*"}
	size("that opens any", 6)
	app.Queries, app.Permissions = nil, []string{"android.permission.QUERY_ALL_PACKAGES"}
	size("with the permission", 6)
	app.Permissions, app.TargetSDK = nil, 29
	size("made for Android 10", 6)
	app.TargetSDK = 0
	for i, want := range []string{"com.example.app", "android"} {
		p := j.call(list, "java/util/List->get(I)Ljava/lang/Object;", i).(*Object)
		if v, _ := j.vm.JavaField(p, "android/content/pm/PackageInfo->packageName:"+tS); j.show(v) != want {
			t.Errorf("%d is %v", i, v)
		}
	}
	is(service("keyguard"), "android/app/KeyguardManager->isDeviceSecure()Z", "true")

	// What an application may not have.
	raw := func(o *Object, sig string, args ...uint64) (any, bool, string) {
		v, ok := j.vm.CallJava(o, sig, NewVaList(j.vm, args))
		if e := j.vm.TakeThrown(); e != nil {
			return v, ok, e.Class.Name
		}
		return v, ok, ""
	}
	refusals := map[string]*Object{TM + "getDeviceId()" + tS: phone, TM + "getImei()" + tS: phone, TM + "getImei(I)" + tS: phone, TM + "getSubscriberId()" + tS: phone,
		TM + "getSimSerialNumber()" + tS: phone, "android/os/Build->getSerial()" + tS: nil,
		"android/location/LocationManager->getLastKnownLocation(" + tS + ")Landroid/location/Location;": service("location")}
	for sig, on := range refusals {
		if v, ok, threw := raw(on, sig, uint64(uint32(NewString(j.vm, "gps")))); v != nil || !ok || threw != exSecurity {
			t.Errorf("%s: %v %v %q", sig, v, ok, threw)
		}
	}
	j.vm.App().TargetSDK = 28 // it is told nothing, and is not stopped
	if v, ok, threw := raw(phone, TM+"getDeviceId()"+tS); v != nil || !ok || threw != "" {
		t.Errorf("%v %v %q", v, ok, threw)
	}

	// One that may read them.
	host.PhoneState = true
	j.vm.SetHost(host)
	is(phone, TM+"getImei()"+tS, o.IMEI[0])
	is(phone, TM+"getDeviceId()"+tS, o.IMEI[0])
	is(phone, TM+"getImei(I)"+tS, o.IMEI[1], 1)
	is(phone, TM+"getSubscriberId()"+tS, o.IMSI)
	is(phone, TM+"getSimSerialNumber()"+tS, o.ICCID)
	is(nil, "android/os/Build->getSerial()"+tS, o.Serial)
	for _, sig := range []string{"getMeid()" + tS, "getImei(I)" + tS} {
		if v, ok, threw := raw(phone, TM+sig, 2); v != nil || !ok || threw != "" {
			t.Errorf("%s: %v %v %q", sig, v, ok, threw)
		}
	}

	host.Owner = nil
	j.vm.SetHost(host)
	for _, sig := range []string{"getSimOperator()" + tS, "getSimState()I", "isNetworkRoaming()Z"} {
		if v, ok, _ := raw(phone, TM+sig); ok {
			t.Errorf("with nobody, %s: %v", sig, v)
		}
	}
}
