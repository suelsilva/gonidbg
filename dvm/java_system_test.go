package dvm

import (
	"net/netip"
	"strings"
	"testing"
	"time"
)

// What an application asks of the system besides what it is: each answer agrees with the
// owner, the configuration and the permissions.
func TestSystem(t *testing.T) {
	const (
		CX, PM, DI   = "android/content/Context->", "android/content/pm/PackageManager->", "android/view/Display->"
		NI, IA, TM   = "java/net/NetworkInterface->", "java/net/InetAddress->", "android/telephony/TelephonyManager->"
		appSet, task = "com/google/android/gms/appset/", "com/google/android/gms/tasks/"
	)
	j := java{t, NewVM()}
	o := &Owner{AppSetID: "0a1b2c3d-0000-4000-8000-00007e577e57", GSFID: 0x3123456789ab7e57, Wifi: true, Online: true, Interface: "wlan0", Address: netip.MustParseAddr("192.168.0.7"),
		Signal: -55, LinkSpeed: 866, Frequency: 5180, Ringer: 1, Volume: map[int]int32{3: 9, 2: 0}, Settings: map[string]string{"secure/ui_night_mode": "2", "secure/default_input_method": "com.example.keys/.Keys"},
		Packages: []Package{{Name: "com.example.game", Opens: true}, {Name: "android", System: true}}}
	props := map[string]string{"persist.sys.timezone": "America/Sao_Paulo", "persist.sys.locale": "pt-BR", "ro.build.version.release": "14", "ro.product.model": "Mine", "ro.build.id": "ID1", "dalvik.vm.heapgrowthlimit": "256m"}
	now := time.Date(2027, 1, 5, 1, 30, 15, 250e6, time.UTC) // 22h30 of the day before, there
	host := Host{API: 34, Now: func() time.Time { return now }, Owner: func() *Owner { return o }, Refresh: func() int32 { return 120 }, Cores: func() int { return 8 }, Pid: func() int { return 77 },
		Property: func(n string) (string, bool) { v, ok := props[n]; return v, ok },
		Configuration: func() Configuration {
			return Configuration{Width: 1080, Height: 2400, HeightDp: 840, WidthDp: 411, Density: 420}
		},
		Features: func() map[string]int32 { return map[string]int32{"android.hardware.nfc": -1} }}
	j.vm.SetHost(host)
	app := j.vm.App()
	app.PackageName, app.Permissions, app.Queries = "com.example.app", []string{"android.permission.INTERNET", "android.permission.CAMERA"}, []string{"*"}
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
	raw := func(o *Object, sig string, args ...string) (ok bool, threw, message string) {
		var refs []uint64
		for _, a := range args {
			refs = append(refs, uint64(uint32(NewString(j.vm, a))))
		}
		_, ok = j.vm.CallJava(o, sig, NewVaList(j.vm, refs))
		if e := j.vm.TakeThrown(); e != nil {
			return ok, e.Class.Name, e.Value.(Exception).Message
		}
		return ok, "", ""
	}

	const self = CX + "checkSelfPermission(" + tS + ")I"
	is(ctx, self, "0", "android.permission.INTERNET")
	is(ctx, self, "-1", "android.permission.CAMERA") // it asks, and nobody said yes
	is(ctx, self, "-1", "android.permission.VIBRATE")
	host.Granted = []string{"android.permission.CAMERA"}
	j.vm.SetHost(host)
	is(ctx, self, "0", "android.permission.CAMERA")
	is(nil, "androidx/core/content/ContextCompat->checkSelfPermission(Landroid/content/Context;"+tS+")I", "0", ctx, "android.permission.CAMERA")
	app.Permissions = nil
	is(ctx, self, "-1", "android.permission.RECORD_AUDIO")
	if ok, _, _ := raw(ctx, self, "android.permission.INTERNET"); ok {
		t.Error("without a manifest nobody knows")
	}

	show := j.call(service("window"), "android/view/WindowManager->getDefaultDisplay()Landroid/view/Display;").(*Object)
	is(show, DI+"getRefreshRate()F", "120.0")
	is(show, DI+"getRotation()I", "0")
	for sig, want := range map[string]int32{"getRealSize": 2400, "getSize": 2400 - 194} {
		p := j.make("android/graphics/Point", "()V")
		j.call(show, DI+sig+"(Landroid/graphics/Point;)V", p)
		x, _ := j.vm.JavaField(p, "android/graphics/Point->x:I")
		if y, _ := j.vm.JavaField(p, "android/graphics/Point->y:I"); x != int32(1080) || y != want {
			t.Errorf("%s: %v x %v, want %d", sig, x, y, want)
		}
	}
	dm := j.make("android/util/DisplayMetrics", "()V")
	j.call(show, DI+"getRealMetrics(Landroid/util/DisplayMetrics;)V", dm)
	if h, _ := j.vm.JavaField(dm, "android/util/DisplayMetrics->heightPixels:I"); h != int32(2400) {
		t.Error(h)
	}

	zone := j.call(nil, "java/util/TimeZone->getDefault()Ljava/util/TimeZone;").(*Object)
	is(zone, "java/util/TimeZone->getID()"+tS, "America/Sao_Paulo")
	is(zone, "java/util/TimeZone->getRawOffset()I", "-10800000")
	cal := j.call(nil, "java/util/Calendar->getInstance()Ljava/util/Calendar;").(*Object)
	const get = "java/util/Calendar->get(I)I"
	for field, want := range map[int]string{1: "2027", 2: "0", 5: "4", 7: "2", 9: "1", 10: "10", 11: "22", 12: "30", 13: "15", 14: "250", 15: "-10800000", 16: "0"} {
		is(cal, get, want, field)
	}
	j.call(cal, "java/util/Calendar->add(II)V", 11, 3)
	is(cal, get, "5", 5)
	is(cal, get, "1", 11)
	summer := j.call(nil, "java/util/TimeZone->getTimeZone("+tS+")Ljava/util/TimeZone;", "America/New_York").(*Object)
	if v := j.call(summer, "java/util/TimeZone->getOffset(J)I", time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC).UnixMilli()); v != int32(-4*3600000) {
		t.Error(v)
	}

	list := j.call(nil, NI+"getNetworkInterfaces()Ljava/util/Enumeration;").(*Object)
	var found []string
	for j.call(list, "java/util/Enumeration->hasMoreElements()Z") == true {
		x := j.call(list, "java/util/Enumeration->nextElement()Ljava/lang/Object;").(*Object)
		in := j.call(x, NI+"getInetAddresses()Ljava/util/Enumeration;").(*Object)
		a := j.call(in, "java/util/Enumeration->nextElement()Ljava/lang/Object;").(*Object)
		found = append(found, j.show(j.call(x, NI+"getName()"+tS))+" "+j.show(j.call(a, IA+"getHostAddress()"+tS)))
		if mac := j.call(x, NI+"getHardwareAddress()[B"); mac != nil {
			t.Error("an address of hardware", mac)
		}
	}
	if got := strings.Join(found, ";"); got != "lo 127.0.0.1;wlan0 192.168.0.7" {
		t.Error(got)
	}
	info := j.call(service("wifi"), "android/net/wifi/WifiManager->getConnectionInfo()Landroid/net/wifi/WifiInfo;").(*Object)
	is(info, "android/net/wifi/WifiInfo->getRssi()I", "-55")
	if ok, threw, _ := raw(service("phone"), TM+"getNetworkType()I"); !ok || threw != exSecurity {
		t.Error("the kind of network is told", threw)
	}

	is(nil, "android/app/ActivityManager->isUserAMonkey()Z", "false")
	rt := j.call(nil, "java/lang/Runtime->getRuntime()Ljava/lang/Runtime;").(*Object)
	is(rt, "java/lang/Runtime->availableProcessors()I", "8")
	const exec = "java/lang/Runtime->exec(" + tS + ")Ljava/lang/Process;"
	if ok, threw, why := raw(rt, exec, "/system/xbin/su -c id"); !ok || threw != exIO || why != `Cannot run program "/system/xbin/su": error=2, No such file or directory` {
		t.Error(ok, threw, why)
	}
	if ok, threw, _ := raw(rt, exec, "getprop"); ok || threw != "" { // it is there, and what it says is not known
		t.Error(ok, threw)
	}
	is(nil, "android/webkit/WebSettings->getDefaultUserAgent(Landroid/content/Context;)"+tS,
		"Mozilla/5.0 (Linux; Android 14; Mine Build/ID1; wv) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Chrome/157.0.0.0 Mobile Safari/537.36", ctx)
	audio := service("audio")
	is(audio, "android/media/AudioManager->getRingerMode()I", "1")
	is(audio, "android/media/AudioManager->getStreamVolume(I)I", "9", 3)
	is(audio, "android/media/AudioManager->getStreamMaxVolume(I)I", "15", 3)
	is(service("uimode"), "android/app/UiModeManager->getNightMode()I", "2")
	keys := j.call(service("input_method"), "android/view/inputmethod/InputMethodManager->getEnabledInputMethodList()Ljava/util/List;").(*Object)
	is(j.call(keys, "java/util/List->get(I)Ljava/lang/Object;", 0).(*Object), "android/view/inputmethod/InputMethodInfo->getPackageName()"+tS, "com.example.keys")
	if ok, _, _ := raw(nil, "android/nfc/NfcAdapter->getDefaultAdapter(Landroid/content/Context;)Landroid/nfc/NfcAdapter;"); ok {
		t.Error("it depends on the version sold")
	}

	pm := j.call(ctx, CX+"getPackageManager()Landroid/content/pm/PackageManager;").(*Object)
	in := j.make("android/content/Intent", "("+tS+")V", "android.intent.action.MAIN")
	j.call(in, "android/content/Intent->addCategory("+tS+")Landroid/content/Intent;", "android.intent.category.LAUNCHER")
	open := j.call(pm, PM+"queryIntentActivities(Landroid/content/Intent;I)Ljava/util/List;", in, 0).(*Object)
	is(open, "java/util/List->size()I", "2") // itself and the game
	a, _ := j.vm.JavaField(j.call(open, "java/util/List->get(I)Ljava/lang/Object;", 1).(*Object), "android/content/pm/ResolveInfo->activityInfo:Landroid/content/pm/ActivityInfo;")
	if name, _ := j.vm.JavaField(a.(*Object), "android/content/pm/ActivityInfo->packageName:"+tS); j.show(name) != "com.example.game" {
		t.Error(j.show(name))
	}
	const launch = PM + "getLaunchIntentForPackage(" + tS + ")Landroid/content/Intent;"
	is(j.call(pm, launch, "com.example.game").(*Object), "android/content/Intent->getPackage()"+tS, "com.example.game")
	if v := j.call(pm, launch, "android"); v != nil {
		t.Error("the system has an icon")
	}
	running := j.call(service("activity"), "android/app/ActivityManager->getRunningAppProcesses()Ljava/util/List;").(*Object)
	if pid, _ := j.vm.JavaField(j.call(running, "java/util/List->get(I)Ljava/lang/Object;", 0).(*Object), "android/app/ActivityManager$RunningAppProcessInfo->pid:I"); pid != int32(77) {
		t.Error(pid)
	}

	cl := j.call(nil, appSet+"AppSet->getClient(Landroid/content/Context;)L"+appSet+"AppSetIdClient;", ctx).(*Object)
	later := j.call(cl, appSet+"AppSetIdClient->getAppSetIdInfo()L"+task+"Task;").(*Object)
	set := j.call(nil, task+"Tasks->await(L"+task+"Task;)Ljava/lang/Object;", later).(*Object)
	is(set, appSet+"AppSetIdInfo->getId()"+tS, o.AppSetID)
	where := j.call(nil, "android/net/Uri->parse("+tS+")Landroid/net/Uri;", "content://com.google.android.gsf.gservices")
	resolver := j.call(ctx, CX+"getContentResolver()Landroid/content/ContentResolver;").(*Object)
	key := j.vm.stringArray([]string{"android_id"})
	cur := j.call(resolver, "android/content/ContentResolver->query(Landroid/net/Uri;["+tS+tS+"["+tS+tS+")Landroid/database/Cursor;", where, nil, nil, key, nil).(*Object)
	is(cur, "android/database/Cursor->moveToFirst()Z", "true")
	is(cur, "android/database/Cursor->getString(I)"+tS, "3540750043037007447", 1)
}
