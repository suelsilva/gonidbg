package kernel

import (
	"slices"
	"strings"
)

// Extended attributes: the user's, kept by path, and SELinux's, which every file has.

const (
	xattrCreate  = 1
	xattrReplace = 2
	maxXattrName = 255
	maxXattrSize = 64 << 10

	selinuxAttr = "security.selinux"
)

// selinuxContext is the label of a file, as the policy of Android gives it by path.
func selinuxContext(p string) string {
	kind := "app_data_file"
	switch {
	case strings.HasPrefix(p, "/system/lib"):
		kind = "system_lib_file"
	case strings.HasPrefix(p, "/system"), strings.HasPrefix(p, "/apex"):
		kind = "system_file"
	case strings.HasPrefix(p, "/data/local/tmp"):
		kind = "shell_data_file"
	case strings.HasPrefix(p, "/data/app"):
		kind = "apk_data_file"
	case strings.HasPrefix(p, "/dev"):
		kind = "device"
	case strings.HasPrefix(p, "/proc"):
		return "u:r:untrusted_app:s0\x00"
	case strings.HasPrefix(p, "/sys"):
		kind = "sysfs"
	}
	return "u:object_r:" + kind + ":s0\x00"
}

// xattrOf makes a call on a path, its last link followed or not, or on a descriptor.
func xattrOf(fn func(c *Context, p string, a [6]uint64) int64, follow, fd bool) Handler {
	return func(c *Context, a [6]uint64) int64 {
		p := ""
		if fd {
			if r := onFd(c, a); r != 0 {
				return r
			}
			if f := c.fdTable()[int32(a[0])]; f != nil {
				p = f.path
			}
		} else if p = c.resolveAt(workDirFd, a[0]); follow {
			var err int64
			if p, err = c.follow(p, true); err != 0 {
				return err
			}
		}
		if _, _, _, exists := c.pathExists(p); !exists && !fd {
			return -ENOENT
		}
		return fn(c, p, a)
	}
}

// xattrName reads and checks a name.
func (c *Context) xattrName(at uint64) (name string, err int64) {
	name = c.readCStr(at)
	if name == "" || len(name) > maxXattrName {
		return "", -ERANGE
	}
	space, rest, _ := strings.Cut(name, ".")
	if !slices.Contains([]string{"user", "security", "trusted", "system"}, space) || rest == "" {
		return "", -EOPNOTSUPP
	}
	return name, 0
}

// answer writes data to a buffer of size bytes; with size 0 it only tells how long it is.
func (c *Context) answer(data []byte, at, size uint64) int64 {
	switch {
	case size == 0:
	case uint64(len(data)) > size:
		return -ERANGE
	case len(data) > 0 && c.B.MemWrite(at, data) != nil:
		return -EFAULT
	}
	return int64(len(data))
}

func getxattr(c *Context, p string, a [6]uint64) int64 {
	name, err := c.xattrName(a[1])
	if err != 0 {
		return err
	}
	if name == selinuxAttr {
		return c.answer([]byte(selinuxContext(p)), a[2], a[3])
	}
	v, ok := c.xattrs[p][name]
	if !ok {
		return -ENODATA
	}
	return c.answer([]byte(v), a[2], a[3])
}

func setxattr(c *Context, p string, a [6]uint64) int64 {
	name, err := c.xattrName(a[1])
	switch {
	case a[4]&^(xattrCreate|xattrReplace) != 0:
		return -EINVAL
	case err != 0:
		return err
	case a[3] > maxXattrSize:
		return -E2BIG
	case !strings.HasPrefix(name, "user."):
		return -EPERM
	}
	value, fault := c.B.MemRead(a[2], a[3])
	if fault != nil {
		return -EFAULT
	}
	_, had := c.xattrs[p][name]
	if had && a[4]&xattrCreate != 0 {
		return -EEXIST
	}
	if !had && a[4]&xattrReplace != 0 {
		return -ENODATA
	}
	all := copyMap(c.xattrs[p]) // snapshots share the old one
	set(&all, name, string(value))
	set(&c.xattrs, p, all)
	c.notify(p, inAttrib, 0)
	return 0
}

func listxattr(c *Context, p string, a [6]uint64) int64 {
	names := []string{selinuxAttr}
	for name := range c.xattrs[p] {
		names = append(names, name)
	}
	slices.Sort(names)
	return c.answer([]byte(strings.Join(names, "\x00")+"\x00"), a[1], a[2])
}

func removexattr(c *Context, p string, a [6]uint64) int64 {
	name, err := c.xattrName(a[1])
	if err != 0 {
		return err
	}
	if !strings.HasPrefix(name, "user.") {
		return -EPERM
	}
	if _, had := c.xattrs[p][name]; !had {
		return -ENODATA
	}
	all := copyMap(c.xattrs[p])
	delete(all, name)
	c.xattrs[p] = all
	c.notify(p, inAttrib, 0)
	return 0
}
