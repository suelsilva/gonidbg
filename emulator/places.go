package emulator

import (
	"hash/fnv"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/suelsilva/gonidbg/dvm"
	"github.com/suelsilva/gonidbg/internal/kernel"
)

// Where the files of a phone are and since when, with an Owner: the number of each file and
// of its file system, who it is of, and its dates. The partitions of the system are the same
// in all the phones of a model; what is in /data is of one phone. They agree with
// /proc/self/mountinfo, with /proc/self/maps and with when the applications were installed.

// mount is a line of /proc/self/mountinfo.
type mount struct {
	dev, at, typ, options string
	major, minor          uint64
}

// number is how stat says it.
func (m mount) number() uint64 { return m.minor&0xff | m.major<<8 | m.minor&^0xff<<12 }

// flags are those of statfs: what the options say.
func (m mount) flags() uint64 {
	f := uint64(0x20) // ST_VALID
	for option := range strings.SplitSeq(m.options, ",") {
		f |= map[string]uint64{"ro": 1, "nosuid": 2, "nodev": 4, "noexec": 8, "noatime": 0x400, "relatime": 0x1000}[option]
	}
	return f
}

func mixed(parts ...string) uint64 {
	h := fnv.New64a()
	for _, s := range parts {
		_, _ = h.Write([]byte(s + "\x00"))
	}
	x := h.Sum64()
	x = (x ^ x>>31) * 0x9e3779b97f4a7c15
	return x ^ x>>29
}

func below(p, dir string) bool { return p == dir || dir == "/" || strings.HasPrefix(p, dir+"/") }

// mountOf is the file system that a path is in.
func (e *Emulator) mountOf(p string) (found mount) {
	for _, m := range e.mounts() {
		if below(p, m.at) && len(m.at) >= len(found.at) {
			found = m
		}
	}
	return found
}

// imageDate is that of every file of the system's images, and apexDate of its modules'.
var (
	imageDate = time.Unix(1230768000, 0) // 2009, as Android's build writes it
	apexDate  = time.Unix(0, 0)
)

// whereIs tells of one file: what it does not say is as without an owner. It is asked at
// each call about a file, and the answer does not change while the emulator is open, unless
// the application gets another name.
func (e *Emulator) whereIs(p string) kernel.Place {
	if app := e.vm.App().InstallDir(); e.placesOf != app || len(e.places) > 4096 {
		e.places, e.placesOf = map[string]kernel.Place{}, app
	}
	x, ok := e.places[p]
	if !ok {
		x = e.locate(p)
		e.places[p] = x
	}
	return x
}

func (e *Emulator) locate(p string) kernel.Place {
	m := e.mountOf(p)
	x := kernel.Place{Dev: m.number(), Flags: m.flags()}
	onData := m.at == "/data" || m.at == "/storage/emulated"
	switch { // the first of each kind of file system, and those of this phone
	case p == m.at:
		x.Ino = map[string]uint64{"f2fs": 3, "ext4": 2, "erofs": 36}[m.typ]
		if x.Ino == 0 {
			x.Ino = 1
		}
	case onData:
		x.Ino = 1000 + mixed(e.cfg.Unit, e.deviceName(), p)%30_000_000
	}
	switch m.typ { // ext4 makes it of an identifier of its own, and others of the number above
	case "ext4":
		x.Volume = mixed(e.deviceName(), m.at)
		if onData {
			x.Volume = mixed(e.cfg.Unit, e.deviceName(), m.at)
		}
	case "f2fs", "erofs":
		x.Volume = x.Dev
	}

	const system, shell = 1000, 2000
	switch {
	case p == "/data/local/tmp":
		x.Owner = shell
	case p == "/data", p == "/data/data", p == "/data/user", p == "/data/system", p == "/data/misc", below(p, "/data/app"):
		x.Owner = system
	}
	if t, changed := e.dated(p, m); !t.IsZero() {
		x.Modified, x.Changed = t, t
		if !changed.IsZero() {
			x.Changed = changed
		}
	}
	return x
}

// dated is when a file was written, and when it was put where it is, if that is not the
// same. A zero one dates from when the phone was turned on.
func (e *Emulator) dated(p string, m mount) (written, put time.Time) {
	life := e.life(moment{e.opened, e.seed()})
	app, self := e.vm.App(), e.self()
	last := func(of func(installed, updated time.Time) time.Time) time.Time {
		t := life.bought
		for _, x := range slices.Concat(e.owner.Packages, []dvm.Package{self}) {
			if at := of(x.Installed, x.Updated); !x.System && at.After(t) {
				t = at
			}
		}
		return t
	}
	dir := app.InstallDir()
	own := "/data/data/" + app.PackageName
	switch {
	case m.at == "/" || m.at == "/vendor":
		return imageDate, put
	case below(p, "/apex") && p != "/apex":
		return apexDate, put
	case m.at == "/data":
		switch {
		case p == "/data/system":
			return written, put
		case p == "/data/app":
			return last(func(_, updated time.Time) time.Time { return updated }), put
		case p == "/data/data":
			return last(func(installed, _ time.Time) time.Time { return installed }), put
		case self.Name == "":
			return life.bought, put
		case below(p, dir+"/lib") && path.Ext(p) == ".so": // as the APK has them
			return time.Date(1981, 1, 1, 1, 1, 2, 0, life.zone), self.Updated
		case below(p, path.Dir(dir)) || p == own+"/code_cache":
			return self.Updated, put
		case below(p, own):
			return self.Installed, put
		}
		return life.bought, put
	case below(p, "/storage/emulated/0"):
		if name := path.Base(p); name == "DCIM" || name == "Download" || name == "Pictures" {
			return life.updated(name, life.bought), put
		}
		return life.bought, put
	}
	return written, put
}

// shared are the directories that Android makes for everybody's files.
var shared = words("Alarms Android Audiobooks DCIM Documents Download Movies Music Notifications Pictures Podcasts Recordings Ringtones Android/data Android/media Android/obb")

// makePlaces gives the phone the directories that its applications are in.
func (e *Emulator) makePlaces() {
	e.kctx.Places = e.whereIs
	delete(e.fs.Dirs, "/storage/self/primary") // a link
	if !e.android.modern() {
		e.fs.Dirs["/storage/emulated/0"] = true
		e.kctx.SetLinks(map[string]string{"/sdcard": "/storage/self/primary", "/storage/self/primary": "/storage/emulated/0"})
	}
	dir := func(p string, mode uint32) {
		e.fs.Dirs[p] = true
		if e.fs.Modes == nil {
			e.fs.Modes = map[string]uint32{}
		}
		e.fs.Modes[p] = 0o40000 | mode
	}
	for _, name := range shared {
		dir("/storage/emulated/0/"+name, 0o2770)
	}
	app := e.vm.App()
	if app.PackageName == "" {
		return
	}
	own := "/data/data/" + app.PackageName
	dir(own, 0o700)
	dir(own+"/cache", 0o2771)
	dir(own+"/code_cache", 0o2771)
	dir(own+"/files", 0o771)
	installed := app.InstallDir()
	for _, p := range []string{path.Dir(installed), installed, installed + "/lib", installed + "/lib/" + e.abi.appLib} {
		if p != "/data/app" {
			dir(p, 0o755)
		}
	}
	e.fs.Modes[path.Dir(installed)] = 0o40771
}
