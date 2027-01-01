package kernel

import (
	"encoding/binary"
	"strconv"
	"strings"
)

// What the policy of an Android version keeps from applications. Context.View decides;
// without it everything that is there can be seen, as on Android 6.

// Access is what somebody wants of a file.
type Access int

const (
	Look  Access = iota // to know that it is there
	Read                // or to list it, a directory
	Write               // or to make it
)

// refuses is the error for an access to p, or 0. Whatever the guest made is its own.
func (c *Context) refuses(p string, how Access) int64 {
	if c.View == nil || c.made(p) {
		return 0
	}
	return -c.View(p, how)
}

// refusesChange is refuses for what takes a name away or changes what it is of.
func (c *Context) refusesChange(p string) int64 {
	if _, _, _, exists := c.pathExists(p); !exists && c.refuses(p, Look) == 0 {
		return 0 // which will be said
	}
	return c.refuses(p, Write)
}

func (c *Context) made(p string) bool {
	if _, ok := c.wfiles[p]; ok {
		return true
	}
	_, pipe := c.fifos[p]
	return c.dirs[p] || pipe
}

// SetLinks gives the system its symbolic links.
func (c *Context) SetLinks(links map[string]string) {
	for from, to := range links {
		set(&c.links, from, to)
	}
}

// SetDumpable is what PR_SET_DUMPABLE does: an application that can be debugged is.
func (c *Context) SetDumpable(yes bool) {
	v := uint64(0)
	if yes {
		v = 1
	}
	set(&c.prctl, prGetDumpable, v)
}

// procLink is the target of a link in /proc that depends on who looks.
func (c *Context) procLink(p string) (string, bool) {
	if rest, ok := strings.CutPrefix(p, "/proc/"+strconv.Itoa(c.Pid)); ok && strings.HasPrefix(rest, "/") {
		p = "/proc/self" + rest
	}
	switch p {
	case "/proc/self":
		return strconv.Itoa(c.Pid), true
	case "/proc/thread-self":
		return strconv.Itoa(c.Pid) + "/task/" + strconv.Itoa(c.tid()), true
	case "/proc/self/exe":
		if c.Arm32 {
			return "/system/bin/app_process32", true
		}
		return "/system/bin/app_process64", true
	case "/proc/self/cwd":
		return c.workDir(), true
	case "/proc/self/root":
		return "/", true
	}
	if ns, ok := strings.CutPrefix(p, "/proc/self/ns/"); ok {
		if id, ok := map[string]int{"cgroup": 4026531835, "ipc": 4026531839, "mnt": 4026533021, "net": 4026531840, "pid": 4026531836, "user": 4026531837, "uts": 4026531838}[ns]; ok {
			return ns + ":[" + strconv.Itoa(id) + "]", true
		}
	}
	if fd, ok := strings.CutPrefix(p, "/proc/self/fd/"); ok {
		n, err := strconv.Atoi(fd)
		switch f := c.fdTable()[int32(n)]; {
		case err != nil:
		case f != nil:
			return f.name(), true
		case n >= 0 && n <= 2:
			return "/dev/null", true
		}
	}
	return "", false
}

// FileSystem is the type of the file system of one of the partitions "/", "/vendor" and
// "/data".
func (c *Context) FileSystem(at string) string {
	if t := c.FileSystems[at]; t != "" {
		return t
	}
	return "ext4"
}

// partition is which of them a path is in, and whether it is only to be read.
func partition(p string) (at string, readOnly bool) {
	for _, dir := range []string{"/data", "/storage", "/sdcard", "/mnt"} {
		if p == dir || strings.HasPrefix(p, dir+"/") {
			return "/data", false
		}
	}
	if p == "/vendor" || strings.HasPrefix(p, "/vendor/") {
		return "/vendor", true
	}
	return "/", true
}

// fileSystem is the number that statfs gives for that of a path.
func (c *Context) fileSystem(p string) uint64 {
	const tmpfs, proc, sysfs, fuse = 0x01021994, 0x9fa0, 0x62656572, 0x65735546
	for _, m := range []struct {
		at  string
		typ uint64
	}{{"/dev", tmpfs}, {"/proc", proc}, {"/sys", sysfs}, {"/storage", fuse}} {
		if p == m.at || strings.HasPrefix(p, m.at+"/") {
			return m.typ
		}
	}
	at, _ := partition(p)
	return map[string]uint64{"ext4": 0xef53, "f2fs": 0xf2f52010, "erofs": 0xe0f5e1e2}[c.FileSystem(at)]
}

// disk is how large the file system of a path is and what of it is free, in blocks. A
// phone keeps some 14 GB of what it is sold with for itself, and this one is in use.
func (c *Context) disk(p string) (blocks, free uint64) {
	if c.Storage == 0 {
		return diskBlocks, diskFree
	}
	if _, readOnly := partition(p); readOnly {
		return 1 << 30 / diskBlockSize, 0
	}
	blocks = (c.Storage - 14e9) / diskBlockSize
	free = blocks / 5 * 3
	if c.Usage != nil {
		now := c.Usage()
		free = uint64(float64(blocks) * (1 - now.Full))
		free -= min(free, now.Written/diskBlockSize)
	}
	return blocks, free
}

// ownerOf is the user and group of a file: root, or the application.
func (c *Context) ownerOf(p string) uint32 {
	if who := c.place(p).Owner; who != 0 {
		return who
	}
	for _, dir := range []string{"/system", "/vendor", "/product", "/system_ext", "/odm", "/apex", "/dev", "/sys"} {
		if p == dir || strings.HasPrefix(p, dir+"/") {
			return 0
		}
	}
	if p == "/" || p == "/data" || p == "/proc" {
		return 0
	}
	return c.User()
}

func sysGetgroups(c *Context, a [6]uint64) int64 {
	switch n := int(int32(a[0])); {
	case n == 0:
	case n < len(c.Groups):
		return -EINVAL
	default:
		var b []byte
		for _, g := range c.Groups {
			b = binary.LittleEndian.AppendUint32(b, g)
		}
		if len(b) > 0 && c.B.MemWrite(a[1], b) != nil {
			return -EFAULT
		}
	}
	return int64(len(c.Groups))
}
