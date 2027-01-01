package kernel

import "time"

// The files of the guest for the host: what the Java library does with them is the same
// as what native code does, down to the descriptors. A negative result is an errno.

// FileOpen opens a path, which has to be absolute, with the flags of open(2).
func (c *Context) FileOpen(path string, flags uint32) int { return int(c.open(path, flags)) }

// FileRead reads from where the descriptor is. 0 is the end.
func (c *Context) FileRead(fd int, p []byte) int {
	f := c.fdTable()[int32(fd)]
	switch {
	case f == nil:
		return -EBADF
	case f.kind == fkDir:
		return -EISDIR
	case f.kind == fkRandom:
		c.Random(p)
		return len(p)
	case f.kind == fkZero:
		clear(p)
		return len(p)
	case f.kind == fkNull:
		return 0
	}
	d := c.fileData(f)
	if f.pos >= int64(len(d)) {
		return 0
	}
	n := copy(p, d[f.pos:])
	f.pos += int64(n)
	return n
}

// FileWrite writes where the descriptor is, or at the end if it was opened to append.
func (c *Context) FileWrite(fd int, p []byte) int {
	f := c.fdTable()[int32(fd)]
	switch {
	case f == nil:
		if fd == 1 || fd == 2 {
			return len(p)
		}
		return -EBADF
	case f.kind == fkNull:
		return len(p)
	case !f.writable:
		return -EBADF
	case len(p) == 0:
		return 0
	}
	off := f.pos
	if f.flags&oAPPEND != 0 {
		off = int64(len(c.wstore()[f.path]))
	}
	return int(c.writeOverlay(f, off, p, true))
}

// FileSeek is lseek.
func (c *Context) FileSeek(fd int, off int64, whence int) int64 {
	return sysLseek(c, [6]uint64{uint64(fd), uint64(off), uint64(whence)})
}

// FileTruncate is ftruncate.
func (c *Context) FileTruncate(fd int, size int64) int {
	return int(sysFtruncate(c, [6]uint64{uint64(fd), uint64(size)}))
}

// FileClose is close.
func (c *Context) FileClose(fd int) int { return int(sysClose(c, [6]uint64{uint64(fd)})) }

// FileStat says what there is at a path.
func (c *Context) FileStat(path string) (size int64, mode uint32, modified time.Time, ok bool) {
	size, _, mode, ok = c.pathExists(path)
	return size, mode, time.Unix(0, int64(c.allTimes(inoFor(path), c.place(path))[1])), ok
}

// FileList are the names in a directory.
func (c *Context) FileList(path string) ([]string, bool) {
	if !c.isDir(path) {
		return nil, false
	}
	var out []string
	for _, e := range c.dirEntries(path) {
		if e.Name != "." && e.Name != ".." {
			out = append(out, e.Name)
		}
	}
	return out, true
}

// FileRemove removes a file or an empty directory, FileMkdir makes a directory and
// FileRename moves.
func (c *Context) FileRemove(path string) int {
	if err := c.refusesChange(path); err != 0 {
		return int(err)
	}
	dir := c.isDir(path)
	r := c.unlink(path, dir, dir)
	if r == 0 && !dir {
		c.notifyGone(path)
	}
	return int(r)
}

func (c *Context) FileMkdir(path string) int {
	if _, _, _, ok := c.pathExists(path); ok {
		return -EEXIST
	}
	if err := c.refuses(path, Write); err != 0 {
		return int(err)
	}
	if c.dirs == nil {
		c.dirs = map[string]bool{}
	}
	c.dirs[path] = true
	c.touch(path)
	c.notify(path, inCreate|inIsDir, 0)
	return 0
}

func (c *Context) FileRename(from, to string) int {
	if err := min(c.refusesChange(from), c.refusesChange(to)); err != 0 {
		return int(err)
	}
	return int(c.rename(from, to))
}

// FileSpace is the size of the file system of a path, and what is free of it.
func (c *Context) FileSpace(path string) (total, free int64) {
	if _, _, _, ok := c.pathExists(path); !ok {
		return 0, 0
	}
	blocks, left := c.disk(path)
	return int64(blocks * diskBlockSize), int64(left * diskBlockSize)
}

// FileSetTime sets when a file was modified.
func (c *Context) FileSetTime(path string, t time.Time) bool {
	if _, _, _, ok := c.pathExists(path); !ok {
		return false
	}
	at := time.Duration(t.UnixNano())
	set(&c.times, inoFor(path), [2]time.Duration{at, at})
	return true
}
