package kernel

import (
	"encoding/binary"
	"path"
	"slices"
	"strconv"
	"strings"
)

// inotify: what the guest does to files that it watches. Nothing else touches them.

const (
	inAccess       = 0x1
	inModify       = 0x2
	inAttrib       = 0x4
	inCloseWrite   = 0x8
	inCloseNowrite = 0x10
	inOpen         = 0x20
	inMovedFrom    = 0x40
	inMovedTo      = 0x80
	inCreate       = 0x100
	inDelete       = 0x200
	inDeleteSelf   = 0x400
	inMoveSelf     = 0x800
	inIgnored      = 0x8000
	inAllEvents    = 0xfff

	inOnlyDir    = 0x01000000
	inDontFollow = 0x02000000
	inMaskCreate = 0x10000000
	inMaskAdd    = 0x20000000
	inIsDir      = 0x40000000
	inOneshot    = 0x80000000

	inotifyHead = 16 // struct inotify_event, before the name
)

type watch struct {
	wd   int32
	path string
	mask uint32
}

type inotifyEvent struct {
	wd           int32
	mask, cookie uint32
	name         string
}

func (ev inotifyEvent) bytes() []byte {
	le := binary.LittleEndian
	n := 0
	if ev.name != "" {
		n = (len(ev.name) + 16) &^ 15 // with at least one zero
	}
	b := make([]byte, inotifyHead+n)
	le.PutUint32(b, uint32(ev.wd))
	le.PutUint32(b[4:], ev.mask)
	le.PutUint32(b[8:], ev.cookie)
	le.PutUint32(b[12:], uint32(n))
	copy(b[inotifyHead:], ev.name)
	return b
}

// inotifyState is replaced, and its slices never modified in place: snapshots share it.
type inotifyState struct {
	watches []watch
	events  []inotifyEvent
	last    int32
}

func (s inotifyState) with(ev inotifyEvent) inotifyState {
	if n := len(s.events); n > 0 && s.events[n-1] == ev {
		return s // the same again is told once
	}
	s.events = append(s.events[:len(s.events):len(s.events)], ev)
	return s
}

func (s inotifyState) without(wd int32) inotifyState {
	var left []watch
	for _, w := range s.watches {
		if w.wd != wd {
			left = append(left, w)
		}
	}
	s.watches = left
	return s.with(inotifyEvent{wd: wd, mask: inIgnored})
}

func sysInotifyInit1(c *Context, a [6]uint64) int64 {
	if a[0]&^(oNONBLOCK|oCLOEXEC) != 0 {
		return -EINVAL
	}
	c.watching = true
	fd := c.allocFd(&openFile{path: "anon_inode:inotify", kind: fkInotify, flags: uint32(a[0]) & oNONBLOCK})
	if a[0]&oCLOEXEC != 0 {
		set(&c.cloexec, fd, true)
	}
	return int64(fd)
}

func (c *Context) inotify(fd uint64) (*openFile, int64) {
	f := c.fdTable()[int32(fd)]
	switch {
	case f == nil && onFd(c, [6]uint64{fd}) != 0:
		return nil, -EBADF
	case f == nil || f.kind != fkInotify:
		return nil, -EINVAL
	}
	return f, 0
}

func sysInotifyAddWatch(c *Context, a [6]uint64) int64 {
	mask := uint32(a[2])
	if mask&inAllEvents == 0 || mask&inMaskAdd != 0 && mask&inMaskCreate != 0 {
		return -EINVAL
	}
	f, err := c.inotify(a[0])
	if err != 0 {
		return err
	}
	p, err := c.followUnless(workDirFd, a[1], uint64(mask), inDontFollow)
	if err != 0 {
		return err
	}
	_, isDir, _, exists := c.pathExists(p)
	switch {
	case !exists:
		return -ENOENT
	case mask&inOnlyDir != 0 && !isDir:
		return -ENOTDIR
	}
	p = c.watchedPath(p)
	s := f.inotify
	for i, w := range s.watches {
		if w.path != p {
			continue
		}
		if mask&inMaskCreate != 0 {
			return -EEXIST
		}
		if mask&inMaskAdd != 0 {
			mask |= w.mask
		}
		s.watches = append([]watch(nil), s.watches...)
		s.watches[i].mask = mask
		f.inotify = s
		return int64(w.wd)
	}
	s.last++
	s.watches = append(s.watches[:len(s.watches):len(s.watches)], watch{s.last, p, mask})
	f.inotify = s
	return int64(s.last)
}

func sysInotifyRmWatch(c *Context, a [6]uint64) int64 {
	f, err := c.inotify(a[0])
	if err != 0 {
		return err
	}
	for _, w := range f.inotify.watches {
		if w.wd == int32(a[1]) {
			f.inotify = f.inotify.without(w.wd)
			f.seq++
			return 0
		}
	}
	return -EINVAL
}

// watchedPath is the one name of files that have several.
func (c *Context) watchedPath(p string) string {
	if rest, ok := strings.CutPrefix(p, "/proc/"+strconv.Itoa(c.Pid)); ok && (rest == "" || rest[0] == '/') {
		return "/proc/self" + rest
	}
	return p
}

// notify tells the watchers of p and of its directory what happened to it.
func (c *Context) notify(p string, mask, cookie uint32) {
	if !c.watching {
		return
	}
	p = c.watchedPath(p)
	dir, name := path.Dir(p), path.Base(p)
	told := map[*openFile]bool{}
	for _, f := range c.fdTable() {
		if f.kind != fkInotify || told[f] {
			continue
		}
		told[f] = true
		s := f.inotify
		// What happens to a name in a directory is told to those that watch it; the
		// rest to those of the file too, after them.
		const ofNames = inCreate | inDelete | inMovedFrom | inMovedTo
		const ofFiles = inDeleteSelf | inMoveSelf
		for _, w := range f.inotify.watches {
			if w.path == dir && w.mask&mask&inAllEvents != 0 && mask&ofFiles == 0 && p != "/" {
				s = s.with(inotifyEvent{w.wd, mask, cookie, name}).once(w)
			}
		}
		for _, w := range f.inotify.watches {
			if w.path != p || mask&ofNames != 0 {
				continue
			}
			if w.mask&mask&inAllEvents != 0 {
				s = s.with(inotifyEvent{wd: w.wd, mask: mask}).once(w)
			}
			if mask&inDeleteSelf != 0 {
				s = s.without(w.wd)
			}
		}
		if len(s.events) != len(f.inotify.events) {
			f.seq++
		}
		f.inotify = s
	}
}

// moveWatches makes the watches of a file, or of what is in a directory, follow it.
func (c *Context) moveWatches(oldP, newP string) {
	oldP, newP = c.watchedPath(oldP), c.watchedPath(newP)
	for _, f := range c.fdTable() {
		watches := slices.Clone(f.inotify.watches)
		for i, w := range watches {
			if rest, ok := strings.CutPrefix(w.path, oldP); ok && (rest == "" || rest[0] == '/') {
				watches[i].path = newP + rest
			}
		}
		f.inotify.watches = watches
	}
}

// once drops a watch that was only for one event.
func (s inotifyState) once(w watch) inotifyState {
	if w.mask&inOneshot == 0 {
		return s
	}
	return s.without(w.wd)
}

// notifyGone is for a file that nothing names any more.
func (c *Context) notifyGone(p string) {
	if !c.watching {
		return
	}
	c.notifySelf(p, inAttrib) // it has one name less
	c.notify(p, inDeleteSelf, 0)
}

// notifySelf leaves out the watchers of the directory.
func (c *Context) notifySelf(p string, mask uint32) {
	p = c.watchedPath(p)
	for _, f := range c.fdTable() {
		for _, w := range f.inotify.watches {
			if w.path == p && w.mask&mask != 0 {
				f.inotify = f.inotify.with(inotifyEvent{wd: w.wd, mask: mask}).once(w)
				f.seq++
			}
		}
	}
}

func dirBit(isDir bool) uint32 {
	if isDir {
		return inIsDir
	}
	return 0
}

// notifyClosed is for the last descriptor of f.
func (c *Context) notifyClosed(f *openFile) {
	if !c.watching || f.kind != fkNormal && f.kind != fkDir {
		return
	}
	mask := uint32(inCloseNowrite)
	if f.flags&(oWRONLY|oRDWR) != 0 {
		mask = inCloseWrite
	}
	c.notify(f.path, mask|dirBit(f.kind == fkDir), 0)
}

func (c *Context) readInotify(f *openFile, dst, n uint64) int64 {
	if len(f.inotify.events) == 0 {
		return -EAGAIN
	}
	var out []byte
	s := f.inotify
	for len(s.events) > 0 {
		b := s.events[0].bytes()
		if uint64(len(out)+len(b)) > n {
			break
		}
		out, s.events = append(out, b...), s.events[1:]
	}
	if len(out) == 0 {
		return -EINVAL
	}
	if c.B.MemWrite(dst, out) != nil {
		return -EFAULT
	}
	f.inotify = s
	return int64(len(out))
}
