package dvm

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/suelsilva/gonidbg/internal/zoneinfo"
)

// More of what an application asks of the system: its permissions, the screen, the time of
// the place, the disk, the interfaces of the network, sound, and who else there is. What
// depends on who has the phone is left to the handler without an Owner.

type (
	display      struct{}
	point        struct{ x, y int32 }
	realMetrics  struct{ displayMetrics } // the bars included
	timeZone     struct{ *time.Location }
	calendar     struct{ at time.Time }
	statFs       struct{ total, free int64 }
	inetAddress  struct{ netip.Addr }
	netInterface struct {
		name string
		ip   netip.Addr
	}
	androidURI  string
	resolveInfo Package
	process     struct{}
	inputMethod string
	appSetInfo  string
	task        struct{ result *Object }
	cursor      struct {
		row  int
		cols []string
	}
	dhcpInfo struct{ ip, gateway int32 }
)

func (display) javaKind() string      { return "Display" }
func (*point) javaKind() string       { return "Point" }
func (timeZone) javaKind() string     { return "TimeZone" }
func (*calendar) javaKind() string    { return "Calendar" }
func (statFs) javaKind() string       { return "StatFs" }
func (inetAddress) javaKind() string  { return "InetAddress" }
func (netInterface) javaKind() string { return "NetworkInterface" }
func (androidURI) javaKind() string   { return "Uri" }
func (resolveInfo) javaKind() string  { return "ResolveInfo" }
func (process) javaKind() string      { return "RunningAppProcessInfo" }
func (inputMethod) javaKind() string  { return "InputMethodInfo" }
func (appSetInfo) javaKind() string   { return "AppSetIdInfo" }
func (task) javaKind() string         { return "Task" }
func (*cursor) javaKind() string      { return "Cursor" }
func (dhcpInfo) javaKind() string     { return "DhcpInfo" }

func (c *calendar) cloneWith(cloner) any { x := *c; return &x }
func (c *cursor) cloneWith(cloner) any   { x := *c; return &x }
func (p *point) cloneWith(cloner) any    { x := *p; return &x }

func (p *point) javaField(_ *VM, name, _ string) (any, bool) {
	switch name {
	case "x":
		return p.x, true
	case "y":
		return p.y, true
	}
	return nil, false
}

func (m realMetrics) javaField(vm *VM, name, typ string) (any, bool) {
	if name == "heightPixels" && vm.host.Configuration != nil {
		return vm.host.Configuration().Height, true
	}
	return m.displayMetrics.javaField(vm, name, typ)
}

func (r resolveInfo) javaField(vm *VM, name, _ string) (any, bool) {
	return vm.object("android/content/pm/ActivityInfo", otherPackage(r)), name == "activityInfo"
}

func (process) javaField(vm *VM, name, _ string) (any, bool) {
	switch name {
	case "processName":
		return vm.str(vm.app.PackageName), true
	case "pid":
		return int32(vm.host.Pid()), vm.host.Pid != nil
	case "importance":
		return int32(100), true // in the foreground
	case "uid":
		return vm.uid(), true
	case "pkgList":
		return vm.stringArray([]string{vm.app.PackageName}), true
	}
	return nil, false
}

func (d dhcpInfo) javaField(_ *VM, name, _ string) (any, bool) {
	switch name {
	case "ipAddress":
		return d.ip, true
	case "gateway", "dns1", "serverAddress":
		return d.gateway, true
	case "netmask", "dns2":
		return int32(0), true
	case "leaseDuration":
		return int32(86400), true
	}
	return nil, false
}

// dangerous are the permissions that a user gives, or not.
var dangerous = func() map[string]bool {
	m := map[string]bool{}
	for _, name := range strings.Fields(`ACCESS_COARSE_LOCATION ACCESS_FINE_LOCATION ACCESS_BACKGROUND_LOCATION ACCESS_MEDIA_LOCATION ACTIVITY_RECOGNITION ANSWER_PHONE_CALLS
		BLUETOOTH_ADVERTISE BLUETOOTH_CONNECT BLUETOOTH_SCAN BODY_SENSORS BODY_SENSORS_BACKGROUND CALL_PHONE CAMERA GET_ACCOUNTS NEARBY_WIFI_DEVICES POST_NOTIFICATIONS
		PROCESS_OUTGOING_CALLS READ_CALENDAR READ_CALL_LOG READ_CONTACTS READ_EXTERNAL_STORAGE READ_MEDIA_AUDIO READ_MEDIA_IMAGES READ_MEDIA_VIDEO
		READ_MEDIA_VISUAL_USER_SELECTED READ_PHONE_NUMBERS READ_PHONE_STATE READ_SMS RECEIVE_MMS RECEIVE_SMS RECEIVE_WAP_PUSH RECORD_AUDIO SEND_SMS USE_SIP UWB_RANGING
		WRITE_CALENDAR WRITE_CALL_LOG WRITE_CONTACTS WRITE_EXTERNAL_STORAGE`) {
		m["android.permission."+name] = true
	}
	return m
}()

// notForApplications are those that only the system has, or that are given in Settings.
var notForApplications = strings.Fields(`READ_PRIVILEGED_PHONE_STATE WRITE_SECURE_SETTINGS PACKAGE_USAGE_STATS SYSTEM_ALERT_WINDOW WRITE_SETTINGS INSTALL_PACKAGES DELETE_PACKAGES
	READ_LOGS DUMP MANAGE_EXTERNAL_STORAGE REQUEST_INSTALL_PACKAGES LOCAL_MAC_ADDRESS INTERACT_ACROSS_USERS INTERACT_ACROSS_USERS_FULL REBOOT MOUNT_UNMOUNT_FILESYSTEMS`)

// granted is whether the application has a permission. known is false for one that it may
// have asked for, without a manifest to tell.
func (vm *VM) granted(name string) (has, known bool) {
	short, ofAndroid := strings.CutPrefix(name, "android.permission.")
	switch {
	case slices.Contains(vm.host.Granted, name):
		return true, true
	case vm.host.PhoneState && (short == "READ_PHONE_STATE" || short == "READ_PRIVILEGED_PHONE_STATE"):
		return true, true
	case dangerous[name], ofAndroid && slices.Contains(notForApplications, short):
		return false, true
	case vm.app.Permissions == nil:
		return false, false
	}
	return slices.Contains(vm.app.Permissions, name), true
}

func (vm *VM) inet(a netip.Addr) *Object {
	class := "java/net/Inet4Address"
	if a.Is6() {
		class = "java/net/Inet6Address"
	}
	return vm.object(class, inetAddress{a})
}

func addressInt(a netip.Addr) int32 {
	ip := a.As4()
	return int32(binary.LittleEndian.Uint32(ip[:]))
}

// router is where Wi-Fi goes out.
func (o *Owner) router() netip.Addr {
	ip := o.Address.As4()
	ip[3] = 1
	return netip.AddrFrom4(ip)
}

// rooted are the programs that only a phone that was opened has.
var rooted = []string{"su", "magisk", "busybox", "daemonsu", "supolicy", "resetprop", "ksud", "apd"}

func init() {
	const S, pm, cx = "Ljava/lang/String;", "PackageManager", "Context"
	of := func(f func(c *call, o *Owner) any) javaFunc {
		return func(c *call) any {
			if o := c.vm.owner(); o != nil {
				return f(c, o)
			}
			c.unknown = true
			return nil
		}
	}
	is := func(v any) javaFunc { return func(*call) any { return v } }
	text := func(s string) javaFunc { return func(c *call) any { return c.vm.str(s) } }
	null := func(*call) any { return nil }

	// Permissions. They are answered with an owner, or with a manifest.
	check := func(arg int) javaFunc {
		return func(c *call) any {
			has, known := c.vm.granted(c.str(arg))
			if c.unknown = c.unknown || !known || c.vm.owner() == nil && c.vm.app.Permissions == nil; has {
				return int32(0)
			}
			return int32(-1)
		}
	}
	for _, name := range []string{"checkSelfPermission", "checkCallingOrSelfPermission", "checkCallingPermission"} {
		methods[cx+"."+name+"("+S+")I"] = check(0)
	}
	for _, class := range []string{"androidx/core/content/ContextCompat", "androidx/core/app/ActivityCompat", "android/support/v4/content/ContextCompat"} {
		statics[class+"->checkSelfPermission(Landroid/content/Context;"+S+")I"] = check(1)
	}
	methods[pm+".checkPermission("+S+S+")I"] = func(c *call) any {
		if c.str(1) != c.vm.app.PackageName {
			c.unknown = true
			return nil
		}
		return check(0)(c)
	}

	// The screen.
	screen := func(f func(c *call, s Configuration) any) javaFunc {
		return func(c *call) any {
			if c.vm.host.Configuration == nil {
				c.unknown = true
				return nil
			}
			return f(c, c.vm.host.Configuration())
		}
	}
	theDisplay := screen(func(c *call, _ Configuration) any { return c.vm.object("android/view/Display", display{}) })
	define("WindowManager", map[string]javaFunc{"getDefaultDisplay()Landroid/view/Display;": theDisplay})
	define("DisplayManager", map[string]javaFunc{
		"getDisplay(I)Landroid/view/Display;": func(c *call) any {
			if c.int(0) != 0 {
				return nil
			}
			return theDisplay(c)
		},
		"getDisplays()[Landroid/view/Display;": screen(func(c *call, _ Configuration) any {
			return c.vm.object("[Landroid/view/Display;", []*Object{c.vm.object("android/view/Display", display{})})
		}),
	})
	methods[cx+".getDisplay()Landroid/view/Display;"] = theDisplay
	statics["android/util/DisplayMetrics-><init>()V"] = func(*call) any { return android("no metrics") }
	statics["android/graphics/Point-><init>()V"] = func(*call) any { return &point{} }
	statics["android/graphics/Point-><init>(II)V"] = func(c *call) any { return &point{int32(c.int(0)), int32(c.int(1))} }
	metrics := func(v any) javaFunc {
		return screen(func(c *call, _ Configuration) any {
			if o := c.obj(0); o != nil {
				o.Value = v
			} else {
				c.null = true
			}
			return nil
		})
	}
	size := func(whole bool) javaFunc {
		return screen(func(c *call, s Configuration) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			height := s.Height
			if !whole {
				v, _ := displayMetrics{}.javaField(c.vm, "heightPixels", "I")
				height = v.(int32)
			}
			o.Value = &point{s.Width, height}
			return nil
		})
	}
	define("Display", map[string]javaFunc{
		"getMetrics(Landroid/util/DisplayMetrics;)V": metrics(displayMetrics{}), "getRealMetrics(Landroid/util/DisplayMetrics;)V": metrics(realMetrics{}),
		"getSize(Landroid/graphics/Point;)V": size(false), "getRealSize(Landroid/graphics/Point;)V": size(true),
		"getWidth()I": screen(func(_ *call, s Configuration) any { return s.Width }),
		"getHeight()I": screen(func(c *call, _ Configuration) any {
			v, _ := displayMetrics{}.javaField(c.vm, "heightPixels", "I")
			return v
		}),
		"getRefreshRate()F": func(c *call) any {
			if c.vm.host.Refresh == nil || c.vm.host.Refresh() == 0 {
				c.unknown = true
				return nil
			}
			return float32(c.vm.host.Refresh())
		},
		"getRotation()I": is(int32(0)), "getOrientation()I": is(int32(0)), "getDisplayId()I": is(int32(0)), "getState()I": is(int32(2)), // ON
		"getName()" + S: text("Built-in Screen"), "isValid()Z": is(true),
	})

	// The time of the place.
	const TZ, CA = "Ljava/util/TimeZone;", "Ljava/util/Calendar;"
	zoneOf := func(c *call) any {
		return c.vm.object("java/util/TimeZone", timeZone{c.vm.zone()})
	}
	statics["java/util/TimeZone->getDefault()"+TZ] = zoneOf
	statics["java/util/TimeZone->getTimeZone("+S+")"+TZ] = func(c *call) any {
		name := c.str(0)
		if z, err := zoneinfo.Load(name); err == nil && name != "" && name != "Local" {
			return c.vm.object("java/util/TimeZone", timeZone{z})
		}
		c.unknown = true
		return nil
	}
	offset := func(z *time.Location, at time.Time) int32 {
		_, seconds := at.In(z).Zone()
		return int32(seconds * 1000)
	}
	raw := func(z *time.Location, at time.Time) int32 { // without what summer adds
		n := offset(z, at)
		if at.In(z).IsDST() {
			n -= 3600000
		}
		return n
	}
	zone := func(f func(c *call, z *time.Location) any) javaFunc {
		return func(c *call) any { return f(c, c.recv.Value.(timeZone).Location) }
	}
	define("TimeZone", map[string]javaFunc{
		"getID()" + S:     zone(func(c *call, z *time.Location) any { return c.vm.str(z.String()) }),
		"getRawOffset()I": zone(func(c *call, z *time.Location) any { return raw(z, c.vm.now()) }),
		"getOffset(J)I":   zone(func(c *call, z *time.Location) any { return offset(z, time.UnixMilli(c.long(0))) }),
		"inDaylightTime(Ljava/util/Date;)Z": zone(func(c *call, z *time.Location) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			when, ok := o.Value.(Date)
			c.unknown = !ok
			return time.UnixMilli(int64(when)).In(z).IsDST()
		}),
	})
	calendarOf := func(c *call, z *time.Location) any {
		return c.vm.object("java/util/GregorianCalendar", &calendar{c.vm.now().Truncate(time.Millisecond).In(z)})
	}
	statics["java/util/Calendar->getInstance()"+CA] = func(c *call) any {
		return calendarOf(c, c.vm.zone())
	}
	statics["java/util/Calendar->getInstance("+TZ+")"+CA] = func(c *call) any {
		if o := c.obj(0); o != nil {
			if z, ok := o.Value.(timeZone); ok {
				return calendarOf(c, z.Location)
			}
		}
		c.unknown = true
		return nil
	}
	date := func(f func(c *call, k *calendar) any) javaFunc {
		return func(c *call) any { return f(c, c.recv.Value.(*calendar)) }
	}
	define("Calendar", map[string]javaFunc{
		"getTimeInMillis()J": date(func(_ *call, k *calendar) any { return k.at.UnixMilli() }),
		"setTimeInMillis(J)V": date(func(c *call, k *calendar) any {
			k.at = time.UnixMilli(c.long(0)).In(k.at.Location())
			return nil
		}),
		"getTime()Ljava/util/Date;": date(func(c *call, k *calendar) any { return c.vm.object("java/util/Date", Date(k.at.UnixMilli())) }),
		"getTimeZone()" + TZ:        date(func(c *call, k *calendar) any { return c.vm.object("java/util/TimeZone", timeZone{k.at.Location()}) }),
		"get(I)I": date(func(c *call, k *calendar) any {
			t := k.at
			switch c.int(0) {
			case 0:
				return int32(1) // of our era
			case 1:
				return int32(t.Year())
			case 2:
				return int32(t.Month()) - 1
			case 5:
				return int32(t.Day())
			case 6:
				return int32(t.YearDay())
			case 7:
				return int32(t.Weekday()) + 1
			case 8:
				return int32((t.Day()-1)/7 + 1)
			case 9:
				return int32(t.Hour() / 12)
			case 10:
				return int32(t.Hour() % 12)
			case 11:
				return int32(t.Hour())
			case 12:
				return int32(t.Minute())
			case 13:
				return int32(t.Second())
			case 14:
				return int32(t.Nanosecond() / 1e6)
			case 15:
				return raw(t.Location(), t)
			case 16:
				return offset(t.Location(), t) - raw(t.Location(), t)
			}
			c.unknown = true // the weeks depend on the country
			return nil
		}),
		"add(II)V": date(func(c *call, k *calendar) any {
			n := c.int(1)
			switch c.int(0) {
			case 5, 6, 7:
				k.at = k.at.AddDate(0, 0, n)
			case 10, 11:
				k.at = k.at.Add(time.Duration(n) * time.Hour)
			case 12:
				k.at = k.at.Add(time.Duration(n) * time.Minute)
			case 13:
				k.at = k.at.Add(time.Duration(n) * time.Second)
			case 14:
				k.at = k.at.Add(time.Duration(n) * time.Millisecond)
			default: // the end of a month is not the same day of another
				c.unknown = true
			}
			return nil
		}),
	})
	statics["android/text/format/DateFormat->is24HourFormat(Landroid/content/Context;)Z"] = of(func(c *call, _ *Owner) any {
		_, country := c.vm.Locale()
		c.unknown = country != "BR"
		return true
	})

	// The disk.
	space := func(c *call) any {
		if c.vm.host.Files == nil {
			c.unknown = true
			return nil
		}
		total, free := c.vm.host.Files.FileSpace(c.str(0))
		if total == 0 {
			return c.throwf(exIllegal, "Invalid path: %s", c.str(0))
		}
		return statFs{total, free}
	}
	statics["android/os/StatFs-><init>("+S+")V"] = space
	const block = 4096
	fs := func(f func(s statFs) int64) javaFunc { return func(c *call) any { return f(c.recv.Value.(statFs)) } }
	short := func(f func(s statFs) int64) javaFunc {
		return func(c *call) any { return int32(f(c.recv.Value.(statFs))) }
	}
	total, free := func(s statFs) int64 { return s.total / block }, func(s statFs) int64 { return s.free / block }
	define("StatFs", map[string]javaFunc{
		"getTotalBytes()J": fs(func(s statFs) int64 { return s.total / block * block }), "getAvailableBytes()J": fs(func(s statFs) int64 { return s.free / block * block }),
		"getFreeBytes()J": fs(func(s statFs) int64 { return s.free / block * block }), "getBlockSizeLong()J": is(int64(block)), "getBlockSize()I": is(int32(block)),
		"getBlockCountLong()J": fs(total), "getAvailableBlocksLong()J": fs(free), "getFreeBlocksLong()J": fs(free),
		"getBlockCount()I": short(total), "getAvailableBlocks()I": short(free), "getFreeBlocks()I": short(free),
	})
	const env = "android/os/Environment->"
	statics[env+"getExternalStorageState()"+S] = text("mounted")
	statics[env+"getExternalStorageState(Ljava/io/File;)"+S] = text("mounted")
	statics[env+"isExternalStorageEmulated()Z"], statics[env+"isExternalStorageRemovable()Z"] = is(true), is(false)

	// The interfaces of the network.
	const NI, EN, IA = "java/net/NetworkInterface", "Ljava/util/Enumeration;", "Ljava/net/InetAddress;"
	interfaces := func(o *Owner) []netInterface {
		list := []netInterface{{"lo", netip.AddrFrom4([4]byte{127, 0, 0, 1})}}
		if o.Online {
			list = append(list, netInterface{o.Interface, o.Address})
		}
		return list
	}
	enumerate := func(c *call, items []*Object) any {
		return c.vm.object("java/util/Enumeration", c.iterate(c.vm.fixedList(items...)).Value)
	}
	statics[NI+"->getNetworkInterfaces()"+EN] = of(func(c *call, o *Owner) any {
		var out []*Object
		for _, x := range interfaces(o) {
			out = append(out, c.vm.object(NI, x))
		}
		return enumerate(c, out)
	})
	statics[NI+"->getByName("+S+")L"+NI+";"] = of(func(c *call, o *Owner) any {
		for _, x := range interfaces(o) {
			if x.name == c.str(0) {
				return c.vm.object(NI, x)
			}
		}
		return nil
	})
	nic := func(f func(c *call, x netInterface) any) javaFunc {
		return func(c *call) any { return f(c, c.recv.Value.(netInterface)) }
	}
	define("NetworkInterface", map[string]javaFunc{
		"getName()" + S:        nic(func(c *call, x netInterface) any { return c.vm.str(x.name) }),
		"getDisplayName()" + S: nic(func(c *call, x netInterface) any { return c.vm.str(x.name) }),
		"isUp()Z":              is(true), "isVirtual()Z": is(false), "isPointToPoint()Z": is(false),
		"isLoopback()Z": nic(func(_ *call, x netInterface) any { return x.name == "lo" }),
		"getMTU()I": nic(func(_ *call, x netInterface) any {
			if x.name == "lo" {
				return int32(65536)
			}
			return int32(1500)
		}),
		"getHardwareAddress()[B":  null, // since Android 11 nobody is told
		"getInetAddresses()" + EN: nic(func(c *call, x netInterface) any { return enumerate(c, []*Object{c.vm.inet(x.ip)}) }),
	})
	ip := func(f func(c *call, a netip.Addr) any) javaFunc {
		return func(c *call) any { return f(c, c.recv.Value.(inetAddress).Addr) }
	}
	define("InetAddress", map[string]javaFunc{
		"getHostAddress()" + S:  ip(func(c *call, a netip.Addr) any { return c.vm.str(a.String()) }),
		"toString()" + S:        ip(func(c *call, a netip.Addr) any { return c.vm.str("/" + a.String()) }),
		"getAddress()[B":        ip(func(c *call, a netip.Addr) any { return c.vm.byteArray(a.AsSlice()) }),
		"isLoopbackAddress()Z":  ip(func(_ *call, a netip.Addr) any { return a.IsLoopback() }),
		"isSiteLocalAddress()Z": ip(func(_ *call, a netip.Addr) any { return a.Is4() && a.IsPrivate() }),
		"isLinkLocalAddress()Z": ip(func(_ *call, a netip.Addr) any { return a.IsLinkLocalUnicast() }),
		"isAnyLocalAddress()Z":  ip(func(_ *call, a netip.Addr) any { return a.IsUnspecified() }),
		"isMulticastAddress()Z": ip(func(_ *call, a netip.Addr) any { return a.IsMulticast() }),
	})
	const net = "android/net/"
	define("ConnectivityManager", map[string]javaFunc{
		"getLinkProperties(L" + net + "Network;)L" + net + "LinkProperties;": of(func(c *call, _ *Owner) any {
			if c.obj(0) == nil {
				return nil
			}
			return c.vm.object(net+"LinkProperties", android("LinkProperties"))
		}),
		"getAllNetworks()[L" + net + "Network;": of(func(c *call, _ *Owner) any {
			return c.vm.object("[L"+net+"Network;", []*Object{c.vm.object(net+"Network", android("Network"))})
		}),
	})
	define("LinkProperties", map[string]javaFunc{
		"getInterfaceName()" + S: of(func(c *call, o *Owner) any { return c.vm.str(o.Interface) }),
		"getDnsServers()Ljava/util/List;": of(func(c *call, o *Owner) any {
			if !o.Wifi { // those of the operator are not known
				c.unknown = true
				return nil
			}
			return c.vm.fixedList(c.vm.inet(o.router()))
		}),
	})
	overWifi := func(f func(o *Owner) any, off any) javaFunc {
		return of(func(_ *call, o *Owner) any {
			if o.Wifi {
				return f(o)
			}
			return off
		})
	}
	define("WifiInfo", map[string]javaFunc{
		"getRssi()I":      overWifi(func(o *Owner) any { return o.Signal }, int32(-127)),
		"getLinkSpeed()I": overWifi(func(o *Owner) any { return o.LinkSpeed }, int32(-1)),
		"getFrequency()I": overWifi(func(o *Owner) any { return o.Frequency }, int32(-1)),
	})
	define("WifiManager", map[string]javaFunc{
		"getScanResults()Ljava/util/List;": of(func(c *call, _ *Owner) any { // it needs that of location
			if has, _ := c.vm.granted("android.permission.ACCESS_FINE_LOCATION"); has {
				c.unknown = true
			}
			return c.vm.fixedList()
		}),
		"getDhcpInfo()L" + net + "DhcpInfo;": of(func(c *call, o *Owner) any {
			d := dhcpInfo{}
			if o.Wifi {
				d = dhcpInfo{addressInt(o.Address), addressInt(o.router())}
			}
			return c.vm.object(net+"DhcpInfo", d)
		}),
	})
	statics[net+"Proxy->getDefaultHost()"+S], statics[net+"Proxy->getDefaultPort()I"] = null, is(int32(-1))
	needsPhone := func(name string, get func(c *call, o *Owner) any) javaFunc {
		return of(func(c *call, o *Owner) any {
			if has, _ := c.vm.granted("android.permission.READ_PHONE_STATE"); !has && c.vm.host.API >= 30 {
				return c.throwf(exSecurity, "%s: Neither user nor current process has android.permission.READ_PHONE_STATE.", name)
			}
			return get(c, o)
		})
	}
	lte := func(*call, *Owner) any { return int32(13) }
	define("TelephonyManager", map[string]javaFunc{
		"getNetworkType()I": needsPhone("getNetworkType", lte), "getDataNetworkType()I": needsPhone("getDataNetworkType", lte),
		"getLine1Number()" + S: needsPhone("getLine1Number", func(c *call, _ *Owner) any { return c.vm.str("") }), // most SIM cards do not say
		"getDataState()I":      overWifi(func(*Owner) any { return int32(0) }, int32(2)),
		"getAllCellInfo()Ljava/util/List;": of(func(c *call, _ *Owner) any {
			if has, _ := c.vm.granted("android.permission.ACCESS_FINE_LOCATION"); has {
				c.unknown = true
				return nil
			}
			return c.throwf(exSecurity, "getAllCellInfo: Neither user nor current process has android.permission.ACCESS_FINE_LOCATION.")
		}),
	})

	// Signs of who looks into it.
	statics["android/app/ActivityManager->isUserAMonkey()Z"], statics["android/app/ActivityManager->isRunningInTestHarness()Z"] = is(false), is(false)
	statics["android/os/Debug->waitingForDebugger()Z"] = is(false)
	statics["android/os/UserHandle->myUserId()I"] = is(int32(0))
	statics["java/lang/Runtime->getRuntime()Ljava/lang/Runtime;"] = func(c *call) any { return c.vm.object("java/lang/Runtime", android("Runtime")) }
	exec := func(get func(c *call) string) javaFunc {
		return func(c *call) any {
			program := get(c)
			if name := path.Base(program); !c.threw() && slices.Contains(rooted, name) && (c.vm.host.Exists == nil || !c.vm.host.Exists(program)) {
				return c.throwf(exIO, `Cannot run program "%s": error=2, No such file or directory`, program)
			}
			c.unknown = !c.null // what another says is not known
			return nil
		}
	}
	line := exec(func(c *call) string {
		if f := strings.Fields(c.str(0)); len(f) > 0 {
			return f[0]
		}
		return ""
	})
	words := exec(func(c *call) string {
		if o := c.obj(0); o != nil {
			if all, ok := o.Value.([]*Object); ok && len(all) > 0 && all[0] != nil {
				s, _ := all[0].Value.(string)
				return s
			}
		}
		return ""
	})
	define("Runtime", map[string]javaFunc{
		"exec(" + S + ")Ljava/lang/Process;": line, "exec(" + S + "[" + S + ")Ljava/lang/Process;": line,
		"exec([" + S + ")Ljava/lang/Process;": words, "exec([" + S + "[" + S + ")Ljava/lang/Process;": words,
		"availableProcessors()I": func(c *call) any {
			if c.vm.host.Cores == nil || c.vm.host.Cores() == 0 {
				c.unknown = true
				return nil
			}
			return int32(c.vm.host.Cores())
		},
		"maxMemory()J": func(c *call) any {
			n, err := strconv.ParseInt(strings.TrimSuffix(c.vm.property("dalvik.vm.heapgrowthlimit", ""), "m"), 10, 64)
			c.unknown = err != nil
			return n << 20
		},
	})

	// The browser that applications have inside. Its version is estimated from the date:
	// another comes out every four weeks.
	statics["android/webkit/WebSettings->getDefaultUserAgent(Landroid/content/Context;)"+S] = of(func(c *call, _ *Owner) any {
		version := 143 + int(c.vm.now().Sub(time.Date(2025, 12, 2, 0, 0, 0, 0, time.UTC)).Hours()/24/28)
		return c.vm.str(fmt.Sprintf("Mozilla/5.0 (Linux; Android %s; %s Build/%s; wv) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Chrome/%d.0.0.0 Mobile Safari/537.36",
			c.vm.property("ro.build.version.release", ""), c.vm.property("ro.product.model", ""), c.vm.property("ro.build.id", ""), version))
	})

	// Sound, keys and how it looks.
	most := func(c *call, stream int) int32 {
		switch samsung := strings.EqualFold(c.vm.property("ro.product.manufacturer", ""), "samsung"); {
		case stream == 3 || samsung && stream != 0:
			return 15
		case stream == 0:
			return 5
		}
		return 7
	}
	define("AudioManager", map[string]javaFunc{
		"getRingerMode()I": of(func(_ *call, o *Owner) any { return o.Ringer }),
		"getStreamVolume(I)I": of(func(c *call, o *Owner) any {
			v, ok := o.Volume[c.int(0)]
			c.unknown = !ok
			return min(v, most(c, c.int(0)))
		}),
		"getStreamMaxVolume(I)I": of(func(c *call, _ *Owner) any { return most(c, c.int(0)) }),
		"isMusicActive()Z":       of(func(*call, *Owner) any { return false }), "isWiredHeadsetOn()Z": of(func(*call, *Owner) any { return false }),
		"isBluetoothA2dpOn()Z": of(func(*call, *Owner) any { return false }), "isMicrophoneMute()Z": of(func(*call, *Owner) any { return false }),
		"getMode()I": of(func(*call, *Owner) any { return int32(0) }),
	})
	define("UiModeManager", map[string]javaFunc{
		"getCurrentModeType()I": is(int32(1)),
		"getNightMode()I": of(func(c *call, o *Owner) any {
			n, err := strconv.Atoi(o.Settings["secure/ui_night_mode"])
			c.unknown = err != nil
			return int32(n)
		}),
	})
	const im = "android/view/inputmethod/InputMethodInfo"
	keyboards := of(func(c *call, o *Owner) any {
		return c.vm.fixedList(c.vm.object(im, inputMethod(o.Settings["secure/default_input_method"])))
	})
	define("InputMethodManager", map[string]javaFunc{"getEnabledInputMethodList()Ljava/util/List;": keyboards, "getInputMethodList()Ljava/util/List;": keyboards})
	define("InputMethodInfo", map[string]javaFunc{
		"getId()" + S: func(c *call) any { return c.vm.str(string(c.recv.Value.(inputMethod))) },
		"getPackageName()" + S: func(c *call) any {
			name, _, _ := strings.Cut(string(c.recv.Value.(inputMethod)), "/")
			return c.vm.str(name)
		},
	})
	define("Vibrator", map[string]javaFunc{"hasVibrator()Z": is(true)})
	define("UserManager", map[string]javaFunc{"isSystemUser()Z": is(true), "isUserUnlocked()Z": is(true), "isManagedProfile()Z": is(false)})
	methods["PowerManager.isIgnoringBatteryOptimizations("+S+")Z"] = of(func(*call, *Owner) any { return false })
	methods["NotificationManager.areNotificationsEnabled()Z"] = of(func(c *call, _ *Owner) any {
		has, _ := c.vm.granted("android.permission.POST_NOTIFICATIONS")
		return has || c.vm.host.API < 33
	})
	statics["android/nfc/NfcAdapter->getDefaultAdapter(Landroid/content/Context;)Landroid/nfc/NfcAdapter;"] = func(c *call) any {
		if c.vm.host.Features == nil || c.vm.host.Features() == nil {
			c.unknown = true
			return nil
		}
		switch v, ok := c.vm.host.Features()["android.hardware.nfc"]; {
		case !ok:
			return nil
		case v < 0:
			c.unknown = true
			return nil
		}
		return c.vm.object("android/nfc/NfcAdapter", nil)
	}

	// Who else there is.
	statics["android/content/Intent-><init>()V"] = func(*call) any { return &Intent{} }
	statics["android/content/Intent-><init>("+S+")V"] = func(c *call) any { return &Intent{Action: c.str(0)} }
	const IN = "Landroid/content/Intent;"
	intent := func(c *call) *Intent { return c.recv.Value.(*Intent) }
	define("Intent", map[string]javaFunc{
		"setAction(" + S + ")" + IN:   func(c *call) any { intent(c).Action = c.str(0); return c.recv },
		"addCategory(" + S + ")" + IN: func(c *call) any { intent(c).categories = append(intent(c).categories, c.str(0)); return c.recv },
		"setPackage(" + S + ")" + IN:  func(c *call) any { intent(c).target = c.str(0); return c.recv },
		"getPackage()" + S: func(c *call) any {
			if intent(c).target == "" {
				return nil
			}
			return c.vm.str(intent(c).target)
		},
	})
	const main, launcher = "android.intent.action.MAIN", "android.intent.category.LAUNCHER"
	define(pm, map[string]javaFunc{
		"queryIntentActivities(" + IN + "I)Ljava/util/List;": of(func(c *call, _ *Owner) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			// What each can open is not known, but for its icon.
			in, ok := o.Value.(*Intent)
			if !ok || in.Action != main || !slices.Contains(in.categories, launcher) {
				c.unknown = true
				return nil
			}
			var out []*Object
			if own := c.vm.app.PackageName; own != "" && (in.target == "" || in.target == own) {
				out = append(out, c.vm.object("android/content/pm/ResolveInfo", resolveInfo{Name: own}))
			}
			for _, p := range c.vm.seen() {
				if p.Opens && (in.target == "" || in.target == p.Name) {
					out = append(out, c.vm.object("android/content/pm/ResolveInfo", resolveInfo(p)))
				}
			}
			return c.vm.object("java/util/ArrayList", &List{items: out})
		}),
		"getLaunchIntentForPackage(" + S + ")" + IN: of(func(c *call, _ *Owner) any {
			for _, p := range append(c.vm.seen(), Package{Name: c.vm.app.PackageName, Opens: true}) {
				if p.Name == c.str(0) && p.Opens && p.Name != "" {
					return c.vm.object("android/content/Intent", &Intent{Action: main, target: p.Name, categories: []string{launcher}})
				}
			}
			return nil
		}),
	})
	define("ActivityManager", map[string]javaFunc{
		"getRunningAppProcesses()Ljava/util/List;": of(func(c *call, _ *Owner) any { // it is told only of its own
			if c.vm.app.PackageName == "" {
				c.unknown = true
				return nil
			}
			return c.vm.object("java/util/ArrayList", &List{items: []*Object{c.vm.object("android/app/ActivityManager$RunningAppProcessInfo", process{})}})
		}),
		"getRunningServices(I)Ljava/util/List;": of(func(c *call, _ *Owner) any { return c.vm.object("java/util/ArrayList", &List{}) }),
	})

	// The identifiers of Google that are not that of advertising.
	const appSet, tasks = "com/google/android/gms/appset/", "com/google/android/gms/tasks/"
	statics[appSet+"AppSet->getClient(Landroid/content/Context;)L"+appSet+"AppSetIdClient;"] = of(func(c *call, _ *Owner) any {
		return c.vm.object(appSet+"AppSetIdClient", android("AppSetIdClient"))
	})
	methods["AppSetIdClient.getAppSetIdInfo()L"+tasks+"Task;"] = of(func(c *call, o *Owner) any {
		return c.vm.object(tasks+"Task", task{c.vm.object(appSet+"AppSetIdInfo", appSetInfo(o.AppSetID))})
	})
	define("AppSetIdInfo", map[string]javaFunc{
		"getId()" + S: func(c *call) any { return c.vm.str(string(c.recv.Value.(appSetInfo))) },
		"getScope()I": is(int32(1)), // of the applications of one developer: SCOPE_APP
	})
	define("Task", map[string]javaFunc{
		"isComplete()Z": is(true), "isSuccessful()Z": is(true), "isCanceled()Z": is(false),
		"getResult()Ljava/lang/Object;":       func(c *call) any { return c.recv.Value.(task).result },
		"getException()Ljava/lang/Exception;": null,
	})
	statics[tasks+"Tasks->await(L"+tasks+"Task;)Ljava/lang/Object;"] = func(c *call) any {
		if o := c.obj(0); o != nil {
			if t, ok := o.Value.(task); ok {
				return t.result
			}
		}
		c.unknown = true
		return nil
	}
	const U = "Landroid/net/Uri;"
	statics["android/net/Uri->parse("+S+")"+U] = func(c *call) any { return c.vm.object("android/net/Uri$StringUri", androidURI(c.str(0))) }
	define("Uri", map[string]javaFunc{"toString()" + S: func(c *call) any { return c.vm.str(string(c.recv.Value.(androidURI))) }})
	methods["ContentResolver.query("+U+"["+S+S+"["+S+S+")Landroid/database/Cursor;"] = of(func(c *call, o *Owner) any {
		to := c.obj(0)
		if to == nil {
			c.null = true
			return nil
		}
		where, _ := to.Value.(androidURI)
		args := c.obj(3)
		var key string
		if args != nil {
			if all, ok := args.Value.([]*Object); ok && len(all) == 1 && all[0] != nil {
				key, _ = all[0].Value.(string)
			}
		}
		if strings.TrimSuffix(string(where), "/") != "content://com.google.android.gsf.gservices" || key != "android_id" {
			c.unknown = true
			return nil
		}
		return c.vm.object("android/database/Cursor", &cursor{-1, []string{key, strconv.FormatUint(o.GSFID, 10)}})
	})
	row := func(f func(c *call, k *cursor) any) javaFunc {
		return func(c *call) any { return f(c, c.recv.Value.(*cursor)) }
	}
	define("Cursor", map[string]javaFunc{
		"moveToFirst()Z":    row(func(_ *call, k *cursor) any { k.row = 0; return true }),
		"moveToNext()Z":     row(func(_ *call, k *cursor) any { k.row = min(k.row+1, 1); return k.row == 0 }),
		"getCount()I":       is(int32(1)),
		"getColumnCount()I": row(func(_ *call, k *cursor) any { return int32(len(k.cols)) }),
		"getString(I)" + S: row(func(c *call, k *cursor) any {
			if i := c.int(0); k.row == 0 && i >= 0 && i < len(k.cols) {
				return c.vm.str(k.cols[i])
			}
			return c.throwf("android/database/CursorIndexOutOfBoundsException", "Index %d requested, with a size of 1", k.row)
		}),
		"close()V": null, "isClosed()Z": is(false),
	})
}
