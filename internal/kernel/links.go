package kernel

import (
	"path"
	"strconv"
	"strings"
)

// Symbolic links and named pipes, which only the guest makes: the system image has
// none here. Paths are followed when they are read from the guest, so the rest of the
// kernel sees what they lead to.

const maxLinks = 40 // on the way to one file, as in Linux

// follow replaces the links in p, the last component's only if last.
func (c *Context) follow(p string, last bool) (string, int64) {
	if rest, ok := strings.CutPrefix(p, "/proc/thread-self"); ok && strings.HasPrefix(rest, "/") {
		p = "/proc/self/task/" + strconv.Itoa(c.tid()) + rest
	}
	if last && strings.HasPrefix(p, "/proc/") {
		// Those to files. What a descriptor is of may have no name any more.
		if target, ok := c.procLink(p); ok && strings.HasPrefix(target, "/") {
			return c.follow(strings.TrimSuffix(target, " (deleted)"), true)
		}
	}
	if len(c.links) == 0 {
		return p, 0
	}
	for range maxLinks {
		at, target := 0, ""
		for at < len(p) {
			next := strings.IndexByte(p[at+1:], '/')
			if next < 0 {
				at = len(p)
			} else {
				at += 1 + next
			}
			if target = c.links[p[:at]]; target != "" {
				break
			}
		}
		if target == "" || at == len(p) && !last {
			return p, 0
		}
		if !strings.HasPrefix(target, "/") {
			target = path.Dir(p[:at]) + "/" + target
		}
		p = path.Clean(target + p[at:])
	}
	return p, -ELOOP
}

// followAt is resolveAt for the calls that go on from a link to what it names.
func (c *Context) followAt(dirfd, addr uint64) (string, int64) {
	p := c.resolveAt(dirfd, addr)
	if p == "" {
		return "", -ENOENT
	}
	p, err := c.follow(p, true)
	if err == 0 && c.namesDir(addr) {
		if _, _, _, there := c.pathExists(p); there && !c.isDir(p) {
			return p, -ENOTDIR
		}
	}
	return p, err
}

// namesDir reports whether a path says, with a slash at the end, that it is a directory's.
func (c *Context) namesDir(addr uint64) bool {
	raw := c.readCStr(addr)
	return len(raw) > 1 && strings.HasSuffix(raw, "/")
}

// followUnless is followAt, unless flags has the bit that says not to follow.
func (c *Context) followUnless(dirfd, addr, flags, bit uint64) (string, int64) {
	if flags&bit != 0 && !c.namesDir(addr) {
		return c.resolveAt(dirfd, addr), 0
	}
	return c.followAt(dirfd, addr)
}

const atSymlinkNofollow = 0x100

func sysSymlinkat(c *Context, a [6]uint64) int64 {
	target, p := c.readCStr(a[0]), c.resolveAt(a[1], a[2])
	if target == "" || p == "" {
		return -ENOENT
	}
	if err := c.refuses(p, Write); err != 0 {
		return err
	}
	if _, _, _, exists := c.pathExists(p); exists {
		return -EEXIST
	}
	set(&c.links, p, target)
	c.notify(p, inCreate, 0)
	return 0
}

// sysLinkat refuses: the policy of Android does not let applications make hard links.
func sysLinkat(c *Context, a [6]uint64) int64 {
	if _, _, _, exists := c.pathExists(c.resolveAt(a[0], a[1])); !exists {
		return -ENOENT
	}
	if _, _, _, exists := c.pathExists(c.resolveAt(a[2], a[3])); exists {
		return -EEXIST
	}
	return -EACCES
}

const (
	modeType   = 0xf000
	modeFIFO   = 0x1000
	modeSocket = 0xc000
	modeFile   = 0x8000
	modeLink   = 0xa000
)

func sysMknodat(c *Context, a [6]uint64) int64 {
	p := c.resolveAt(a[0], a[1])
	if p == "" {
		return -ENOENT
	}
	if err := c.refuses(p, Write); err != 0 {
		return err
	}
	kind := a[2] & modeType
	if kind != modeFIFO && kind != modeFile && kind != 0 {
		return -EPERM // devices, and sockets, which come from bind
	}
	if _, _, _, exists := c.pathExists(p); exists {
		return -EEXIST
	}
	if kind == modeFIFO {
		c.nextPipeID++
		set(&c.fifos, p, c.nextPipeID)
	} else {
		c.wstore()[p] = nil
		delete(c.deleted, p)
	}
	c.notify(p, inCreate, 0)
	return 0
}

// openFifo opens a named pipe. On Linux that waits for somebody to open the other end;
// here the first read does (openFile.alone).
func (c *Context) openFifo(p string, id int, flags uint32) int64 {
	if id < 0 {
		return -ENXIO // a socket
	}
	f := &openFile{path: p, flags: flags, pipeID: id}
	switch {
	case flags&oRDWR != 0:
		f.kind = fkPipeRW
	case flags&oWRONLY != 0:
		if flags&oNONBLOCK != 0 && !c.pipeOpen(id, fkPipeR) {
			return -ENXIO
		}
		f.kind = fkPipeW
	default:
		f.kind, f.alone = fkPipeR, flags&oNONBLOCK == 0 && !c.pipeOpen(id, fkPipeW)
	}
	if f.kind != fkPipeR {
		for _, other := range c.fdTable() {
			if other.pipeID == id && other.kind == fkPipeR {
				other.alone = false
			}
		}
	}
	return int64(c.allocFd(f))
}

// moveSpecial gives newP what oldP has besides data, or drops it if newP is "".
func (c *Context) moveSpecial(oldP, newP string) (moved bool) {
	if v, ok := c.links[oldP]; ok {
		delete(c.links, oldP)
		if moved = true; newP != "" {
			c.links[newP] = v
		}
	}
	if v, ok := c.fifos[oldP]; ok {
		delete(c.fifos, oldP)
		if moved = true; newP != "" {
			c.fifos[newP] = v
		}
	}
	if v, ok := c.xattrs[oldP]; ok {
		delete(c.xattrs, oldP)
		if newP != "" {
			c.xattrs[newP] = v
		}
	}
	return moved
}
