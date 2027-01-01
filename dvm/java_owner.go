package dvm

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

// What is of the owner of the phone: see Owner in the package emulator, which makes it.
// What needs a permission is answered as to an application that was not given it, for what
// it was given is not known.

// Carrier is an operator of mobile telephones.
type Carrier struct {
	Name    string
	Code    string // of the country and of the network, such as "72405"
	Country string // such as "br"
}

// Owner is who has the phone. The identifiers are of tests, and each says so.
type Owner struct {
	AndroidID     string // 16 digits
	AdvertisingID string // a UUID
	DRMID         []byte // deviceUniqueId of Widevine, 32 bytes
	DRMLevel      string // of Widevine, "L1" or "L3"; "": it is not known
	HDCP          string // the most that it has, such as "2.3"
	AppSetID      string // a UUID
	GSFID         uint64 // of the Google Services Framework
	Email         string // of example.com; no application is told

	// What Android keeps for the system and for who has a permission: see Host.PhoneState.
	IMEI   []string // of each slot, 15 digits
	IMSI   string   // of the SIM, 15 digits: the operator is that of tests, 001 01
	ICCID  string   // of the SIM, 19 digits
	Serial string   // of the phone

	Carrier *Carrier // nil: it is not known

	Wifi      bool   // or the mobile network
	Interface string // such as "wlan0"
	Address   netip.Addr
	Online    bool // native code has a network: without it only the loopback interface is seen
	// Of Wi-Fi, if it is there: the signal in dBm, the speed in Mbps and the frequency in MHz.
	Signal, LinkSpeed, Frequency int32

	// Ringer is one of AudioManager.RINGER_MODE_*, and Volume that of each STREAM_*.
	Ringer int32
	Volume map[int]int32

	// Started is when the phone was turned on, and BootID what boot_id says since then.
	Started time.Time
	BootID  string

	// Self is the application that runs, if it has a name: since when it is there.
	Self Package
	// Packages are the applications in it, by name; which of them one sees is another matter.
	Packages []Package

	// Settings are those of android.provider.Settings, as "global/adb_enabled".
	Settings map[string]string
}

func (vm *VM) owner() *Owner {
	if vm.host.Owner == nil {
		return nil
	}
	return vm.host.Owner()
}

var widevine = [16]byte{0xed, 0xef, 0x8b, 0xa9, 0x79, 0xd6, 0x4a, 0xce, 0xa3, 0xc8, 0x27, 0xdc, 0xd5, 0x1d, 0x21, 0xed}

type (
	networkInfo   struct{ wifi bool }
	otherPackage  Package
	installSource struct{ by string } // "": it came with the phone
	advertisingID string
)

func (networkInfo) javaKind() string   { return "NetworkInfo" }
func (otherPackage) javaKind() string  { return "OtherPackage" }
func (installSource) javaKind() string { return "InstallSourceInfo" }
func (advertisingID) javaKind() string { return "AdvertisingIdInfo" }

func (p otherPackage) javaField(vm *VM, name, _ string) (any, bool) {
	switch name {
	case "packageName", "processName":
		return vm.str(p.Name), true
	case "applicationInfo":
		return vm.object("android/content/pm/ApplicationInfo", p), true
	case "firstInstallTime":
		return p.Installed.UnixMilli(), true
	case "lastUpdateTime":
		return p.Updated.UnixMilli(), true
	case "enabled":
		return true, true
	case "flags":
		const system, code, updated, installed = 1, 1 << 2, 1 << 7, 1 << 23
		flags := int32(code | installed)
		if p.System {
			flags |= system
			if p.Updated.After(p.Installed) {
				flags |= updated
			}
		}
		return flags, true
	}
	return nil, false
}

// Package is an application in the phone, besides the one that runs.
type Package struct {
	Name               string
	System             bool // it came with the phone
	Opens              bool // it has an icon to open it with
	Installed, Updated time.Time
}

// seenByAll are the packages that any application sees since Android 11, besides itself:
// those without which it does not work. A phone may have more of them.
var seenByAll = []string{"android", playStore, "com.google.android.gms", "com.google.android.providers.media.module", "com.google.android.webview"}

// seen are those in the phone that this application is told of: all before Android 11, or
// with a permission for it, or if it says that it opens any; or else what it names in
// <queries>, and those that all see.
func (vm *VM) seen() []Package {
	o, a := vm.owner(), &vm.app
	all := vm.host.API < 30 || a.TargetSDK != 0 && a.TargetSDK < 30 || slices.Contains(a.Permissions, "android.permission.QUERY_ALL_PACKAGES") || slices.Contains(a.Queries, "*")
	var out []Package
	for _, p := range o.Packages {
		if p.Name != a.PackageName && (all || slices.Contains(seenByAll, p.Name) || slices.Contains(a.Queries, p.Name) || slices.Contains(vm.host.Packages, p.Name)) {
			out = append(out, p)
		}
	}
	return out
}

// another answers about an application that is not this one. ok is false if it is not
// known what there is.
func (c *call) another(name, class string) (any, bool) {
	if c.vm.owner() == nil || name == "" {
		return nil, false
	}
	for _, p := range c.vm.seen() {
		if p.Name == name {
			return c.vm.object(class, otherPackage(p)), true
		}
	}
	c.vm.Throw("android/content/pm/PackageManager$NameNotFoundException", name)
	return nil, true
}

const (
	playStore  = "com.android.vending"
	exSecurity = "java/lang/SecurityException"
)

func init() {
	const S, tm, net, wifi = "Ljava/lang/String;", "TelephonyManager", "android/net/", "android/net/wifi/"
	of := func(f func(c *call, o *Owner) any) javaFunc { // it is left to the handler if there is no owner
		return func(c *call) any {
			if o := c.vm.owner(); o != nil {
				return f(c, o)
			}
			c.unknown = true
			return nil
		}
	}

	// Identifiers.
	const client = "com/google/android/gms/ads/identifier/AdvertisingIdClient"
	statics[client+"->getAdvertisingIdInfo(Landroid/content/Context;)L"+client+"$Info;"] = of(func(c *call, o *Owner) any {
		return c.vm.object(client+"$Info", advertisingID(o.AdvertisingID))
	})
	define("AdvertisingIdInfo", map[string]javaFunc{
		"getId()" + S:                 func(c *call) any { return c.vm.str(string(c.recv.Value.(advertisingID))) },
		"isLimitAdTrackingEnabled()Z": func(c *call) any { return false },
	})
	// Those that are only for the system since Android 10: an application for an older one
	// gets null, and any other an exception.
	refused := func(name string, get func(c *call, o *Owner) string) javaFunc {
		return func(c *call) any {
			if o := c.vm.owner(); o != nil && c.vm.host.PhoneState {
				if v := get(c, o); v != "" {
					return c.vm.str(v)
				}
				return nil
			}
			if c.vm.host.API < 29 {
				c.unknown = true
				return nil
			}
			if t := c.vm.app.TargetSDK; t == 0 || t >= 29 {
				c.vm.Throw(exSecurity, name+": The user does not meet the requirements to access device identifiers.")
			}
			return nil
		}
	}
	imei := func(_ *call, o *Owner) string { return o.IMEI[0] }
	imeiOf := func(c *call, o *Owner) string {
		if i := c.int(0); i >= 0 && i < len(o.IMEI) {
			return o.IMEI[i]
		} else if c.vm.property("persist.radio.multisim.config", "") == "" {
			c.unknown = true // whether there is another
		}
		return ""
	}
	meid := func(*call, *Owner) string { return "" } // no such network is left
	for sig, get := range map[string]func(*call, *Owner) string{
		"getDeviceId()": imei, "getImei()": imei, "getMeid()": meid, "getDeviceId(I)": imeiOf, "getImei(I)": imeiOf, "getMeid(I)": meid,
		"getSubscriberId()":    func(_ *call, o *Owner) string { return o.IMSI },
		"getSimSerialNumber()": func(_ *call, o *Owner) string { return o.ICCID },
	} {
		name, _, _ := strings.Cut(sig, "(")
		methods[tm+"."+sig+S] = refused(name, get)
	}
	statics["android/os/Build->getSerial()"+S] = refused("getSerial", func(_ *call, o *Owner) string { return o.Serial })

	// Settings. One that is not among them is left to the handler.
	for _, table := range []string{"Secure", "Global", "System"} {
		setting := func(c *call, o *Owner) (string, bool) {
			name := c.str(1)
			if table == "Secure" && name == "android_id" {
				return o.AndroidID, true
			}
			v, ok := o.Settings[strings.ToLower(table)+"/"+name]
			c.unknown = c.unknown || !ok
			return v, ok
		}
		number := func(result string, parse func(s string) any) {
			for _, def := range []string{"", result} {
				kind := map[string]string{"I": "Int", "J": "Long", "F": "Float"}[result]
				statics["android/provider/Settings$"+table+"->get"+kind+"(Landroid/content/ContentResolver;"+S+def+")"+result] = of(func(c *call, o *Owner) any {
					v, ok := setting(c, o)
					if !ok {
						return nil
					}
					n := parse(v)
					if n == nil { // it is not a number
						c.unknown = true
					}
					return n
				})
			}
		}
		statics["android/provider/Settings$"+table+"->getString(Landroid/content/ContentResolver;"+S+")"+S] = of(func(c *call, o *Owner) any {
			if v, ok := setting(c, o); ok {
				return c.vm.str(v)
			}
			return nil
		})
		number("I", func(s string) any {
			if n, err := strconv.ParseInt(s, 10, 32); err == nil {
				return int32(n)
			}
			return nil
		})
		number("J", func(s string) any {
			if n, err := strconv.ParseInt(s, 10, 64); err == nil {
				return n
			}
			return nil
		})
		number("F", func(s string) any {
			if n, err := strconv.ParseFloat(s, 32); err == nil {
				return float32(n)
			}
			return nil
		})
	}

	// The operator.
	carrier := func(get func(c *Carrier) string) javaFunc {
		return of(func(c *call, o *Owner) any {
			if o.Carrier == nil {
				c.unknown = true
				return nil
			}
			return c.vm.str(get(o.Carrier))
		})
	}
	known := func(v any) javaFunc { return of(func(*call, *Owner) any { return v }) }
	slots := func(c *call, _ *Owner) any { // of SIM cards. Some phones only say it when they are on
		switch c.vm.property("persist.radio.multisim.config", "") {
		case "dsds":
			return int32(2)
		case "ssss":
			return int32(1)
		}
		c.unknown = true
		return nil
	}
	name, code, country := func(c *Carrier) string { return c.Name }, func(c *Carrier) string { return c.Code }, func(c *Carrier) string { return c.Country }
	sim := func(c *call, o *Owner, slot int) any { // SIM_STATE_READY, or ABSENT
		c.unknown = o.Carrier == nil
		if slot == 0 {
			return int32(5)
		}
		slots(c, o)
		return int32(1)
	}
	define(tm, map[string]javaFunc{
		"getNetworkOperatorName()" + S: carrier(name), "getSimOperatorName()" + S: carrier(name),
		"getNetworkOperator()" + S: carrier(code), "getSimOperator()" + S: carrier(code),
		"getNetworkCountryIso()" + S: carrier(country), "getSimCountryIso()" + S: carrier(country),
		"getSimState()I":         of(func(c *call, o *Owner) any { return sim(c, o, 0) }),
		"getSimState(I)I":        of(func(c *call, o *Owner) any { return sim(c, o, c.int(0)) }),
		"getPhoneType()I":        known(int32(1)), // GSM
		"getPhoneCount()I":       of(slots),
		"getActiveModemCount()I": of(slots),
		"hasIccCard()Z":          of(func(c *call, o *Owner) any { return o.Carrier != nil }),
		"isNetworkRoaming()Z":    known(false),
	})

	// The network that the phone is in.
	info := func(c *call, o *Owner) any { return c.vm.object(net+"NetworkInfo", networkInfo{o.Wifi}) }
	define("ConnectivityManager", map[string]javaFunc{
		"getActiveNetworkInfo()L" + net + "NetworkInfo;": of(info),
		"getActiveNetwork()L" + net + "Network;":         of(func(c *call, _ *Owner) any { return c.vm.object(net+"Network", android("Network")) }),
		"getNetworkInfo(L" + net + "Network;)L" + net + "NetworkInfo;": of(func(c *call, o *Owner) any {
			if c.obj(0) == nil {
				return nil
			}
			return info(c, o)
		}),
		"getNetworkCapabilities(L" + net + "Network;)L" + net + "NetworkCapabilities;": of(func(c *call, _ *Owner) any {
			if c.obj(0) == nil {
				return nil
			}
			return c.vm.object(net+"NetworkCapabilities", android("NetworkCapabilities"))
		}),
		"isActiveNetworkMetered()Z": of(func(_ *call, o *Owner) any { return !o.Wifi }),
	})
	define("NetworkCapabilities", map[string]javaFunc{
		"hasTransport(I)Z": of(func(c *call, o *Owner) any { // the mobile network, or Wi-Fi: no VPN, nor another
			return c.int(0) == map[bool]int{false: 0, true: 1}[o.Wifi]
		}),
		"hasCapability(I)Z": of(func(c *call, o *Owner) any {
			switch c.int(0) {
			case 11: // NOT_METERED
				return o.Wifi
			case 12, 13, 14, 15, 16, 18, 19, 20, 21: // INTERNET, NOT_RESTRICTED, TRUSTED, NOT_VPN, VALIDATED, NOT_ROAMING, FOREGROUND, NOT_CONGESTED, NOT_SUSPENDED
				return true
			case 17: // CAPTIVE_PORTAL
				return false
			}
			c.unknown = true
			return nil
		}),
	})
	link := func(f func(c *call, wifi bool) any) javaFunc {
		return func(c *call) any { return f(c, c.recv.Value.(networkInfo).wifi) }
	}
	is := func(v bool) javaFunc { return func(*call) any { return v } }
	define("NetworkInfo", map[string]javaFunc{
		"getType()I": link(func(_ *call, wifi bool) any {
			if wifi {
				return int32(1)
			}
			return int32(0)
		}),
		"getTypeName()" + S: link(func(c *call, wifi bool) any {
			if wifi {
				return c.vm.str("WIFI")
			}
			return c.vm.str("MOBILE")
		}),
		"getSubtype()I": link(func(_ *call, wifi bool) any {
			if wifi {
				return int32(0)
			}
			return int32(13) // LTE
		}),
		"getSubtypeName()" + S: link(func(c *call, wifi bool) any {
			if wifi {
				return c.vm.str("")
			}
			return c.vm.str("LTE")
		}),
		"isConnected()Z": is(true), "isAvailable()Z": is(true), "isConnectedOrConnecting()Z": is(true), "isRoaming()Z": is(false), "isFailover()Z": is(false),
	})
	// Without the permission of location, which network it is is not told, nor ever its
	// address of hardware.
	hidden := func(text string) javaFunc { return func(c *call) any { return c.vm.str(text) } }
	define("WifiManager", map[string]javaFunc{
		"isWifiEnabled()Z": known(true),
		"getWifiState()I":  known(int32(3)),
		"getConnectionInfo()L" + wifi + "WifiInfo;": of(func(c *call, _ *Owner) any {
			return c.vm.object(wifi+"WifiInfo", android("WifiInfo"))
		}),
	})
	define("WifiInfo", map[string]javaFunc{
		"getSSID()" + S: hidden("<unknown ssid>"), "getBSSID()" + S: hidden("02:00:00:00:00:00"), "getMacAddress()" + S: hidden("02:00:00:00:00:00"),
		"getNetworkId()I": func(*call) any { return int32(-1) },
		"getIpAddress()I": of(func(_ *call, o *Owner) any {
			if !o.Wifi {
				return int32(0)
			}
			ip := o.Address.As4()
			return int32(binary.LittleEndian.Uint32(ip[:]))
		}),
	})

	// Applications.
	packages := func(kind string) javaFunc {
		return of(func(c *call, _ *Owner) any {
			if c.vm.app.PackageName == "" {
				c.unknown = true
				return nil
			}
			var out []*Object
			if kind == "PackageInfo" {
				out = append(out, c.vm.object("android/content/pm/"+kind, packageInfo{c.int(0)}))
			} else {
				out = append(out, c.vm.object("android/content/pm/"+kind, applicationInfo{}))
			}
			for _, p := range c.vm.seen() {
				out = append(out, c.vm.object("android/content/pm/"+kind, otherPackage(p)))
			}
			return c.vm.object("java/util/ArrayList", &List{items: out})
		})
	}
	// installer is who installed an application, "" if it came with the phone. seen is false
	// if there is none of that name for this one.
	installer := func(c *call, name string) (by string, seen bool) {
		if name == c.vm.app.PackageName {
			return playStore, true
		}
		for _, p := range c.vm.seen() {
			if p.Name == name && p.System {
				return "", true
			} else if p.Name == name {
				return playStore, true
			}
		}
		return "", false
	}
	// textOr is a text, or null if there is none.
	textOr := func(c *call, s string) any {
		if s == "" {
			return nil
		}
		return c.vm.str(s)
	}
	define("PackageManager", map[string]javaFunc{
		"getInstalledPackages(I)Ljava/util/List;":     packages("PackageInfo"),
		"getInstalledApplications(I)Ljava/util/List;": packages("ApplicationInfo"),
		"getInstallerPackageName(" + S + ")" + S: of(func(c *call, _ *Owner) any {
			if c.unknown = c.vm.app.PackageName == ""; c.unknown {
				return nil
			}
			by, seen := installer(c, c.str(0))
			if !seen {
				return c.throwf("java/lang/IllegalArgumentException", "Unknown package: %s", c.str(0))
			}
			return textOr(c, by)
		}),
		"getInstallSourceInfo(" + S + ")Landroid/content/pm/InstallSourceInfo;": of(func(c *call, _ *Owner) any {
			if c.unknown = c.vm.app.PackageName == "" || c.vm.host.API < 30; c.unknown {
				return nil
			}
			by, seen := installer(c, c.str(0))
			if !seen {
				return c.throwf("android/content/pm/PackageManager$NameNotFoundException", "%s", c.str(0))
			}
			return c.vm.object("android/content/pm/InstallSourceInfo", installSource{by})
		}),
	})
	by := func(c *call) any { return textOr(c, c.recv.Value.(installSource).by) }
	define("InstallSourceInfo", map[string]javaFunc{
		"getInstallingPackageName()" + S: by, "getInitiatingPackageName()" + S: by,
		// Who downloaded it is told only to who may install packages.
		"getOriginatingPackageName()" + S: func(c *call) any {
			c.unknown = slices.Contains(c.vm.host.Granted, "android.permission.INSTALL_PACKAGES")
			return nil
		},
	})

	// How it is locked, and what needs a permission.
	define("KeyguardManager", map[string]javaFunc{
		"isDeviceSecure()Z": known(true), "isKeyguardSecure()Z": known(true),
		"isKeyguardLocked()Z": known(false), "isDeviceLocked()Z": known(false), "inKeyguardRestrictedInputMode()Z": known(false),
	})
	needs := func(what, permission string) javaFunc {
		return of(func(c *call, _ *Owner) any {
			if has, _ := c.vm.granted(permission); has {
				c.unknown = true
				return nil
			}
			c.vm.Throw(exSecurity, fmt.Sprintf("%s requires %s.", what, permission))
			return nil
		})
	}
	define("LocationManager", map[string]javaFunc{
		"getLastKnownLocation(" + S + ")Landroid/location/Location;": of(func(c *call, _ *Owner) any {
			if has, _ := c.vm.granted("android.permission.ACCESS_COARSE_LOCATION"); has {
				c.unknown = true // where it is
				return nil
			}
			c.vm.Throw(exSecurity, strconv.Quote(c.str(0))+" location provider requires ACCESS_COARSE_LOCATION or ACCESS_FINE_LOCATION permission.")
			return nil
		}),
		"isLocationEnabled()Z": known(true),
	})
	adapter := func(c *call, _ *Owner) any {
		return c.vm.object("android/bluetooth/BluetoothAdapter", android("BluetoothAdapter"))
	}
	statics["android/bluetooth/BluetoothAdapter->getDefaultAdapter()Landroid/bluetooth/BluetoothAdapter;"] = of(adapter)
	define("BluetoothManager", map[string]javaFunc{"getAdapter()Landroid/bluetooth/BluetoothAdapter;": of(adapter)})
	since12 := func(fn javaFunc) javaFunc {
		return func(c *call) any {
			if c.vm.host.API < 31 {
				c.unknown = true
				return nil
			}
			return fn(c)
		}
	}
	define("BluetoothAdapter", map[string]javaFunc{
		"getAddress()" + S: since12(needs("getAddress", "android.permission.BLUETOOTH_CONNECT")),
		"getName()" + S:    since12(needs("getName", "android.permission.BLUETOOTH_CONNECT")),
	})
	const accounts = "android/accounts/AccountManager"
	statics[accounts+"->get(Landroid/content/Context;)L"+accounts+";"] = of(func(c *call, _ *Owner) any { return c.vm.object(accounts, android("AccountManager")) })
	none := of(func(c *call, _ *Owner) any { return c.vm.object("[Landroid/accounts/Account;", []*Object{}) })
	define("AccountManager", map[string]javaFunc{"getAccounts()[Landroid/accounts/Account;": none, "getAccountsByType(" + S + ")[Landroid/accounts/Account;": none})
}
