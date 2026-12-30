package dvm

import (
	"bytes"
	"encoding/binary"
	"math"
	"path"
	"slices"
	"strings"
	"time"
)

// java.io. A stream is a payload that is an input, or an output, and may be around another
// one, which can be any object of these.

// Files are those of the device. Descriptors are the guest's own, and an error is a
// negative errno.
type Files interface {
	FileOpen(path string, flags uint32) int
	FileRead(fd int, p []byte) int
	FileWrite(fd int, p []byte) int
	FileSeek(fd int, off int64, whence int) int64
	FileTruncate(fd int, size int64) int
	FileClose(fd int) int
	FileStat(path string) (size int64, mode uint32, modified time.Time, ok bool)
	FileList(path string) ([]string, bool)
	FileRemove(path string) int
	FileMkdir(path string) int
	FileRename(from, to string) int
	FileSetTime(path string, t time.Time) bool
	FileSpace(path string) (total, free int64)
}

const (
	openRead     = 0
	openWrite    = 1 | 0o100 // and create
	openTruncate = 0o1000
	openAppend   = 0o2000
	exIO         = "java/io/IOException"
	exNoFile     = "java/io/FileNotFoundException"
	exEOF        = "java/io/EOFException"
	exBounds     = "java/lang/IndexOutOfBoundsException"
)

// errnoText is what an exception says of an errno.
func errnoText(e int) string {
	names := map[int]string{1: "EPERM (Operation not permitted)", 2: "ENOENT (No such file or directory)", 9: "EBADF (Bad file descriptor)",
		13: "EACCES (Permission denied)", 17: "EEXIST (File exists)", 20: "ENOTDIR (Not a directory)", 21: "EISDIR (Is a directory)",
		22: "EINVAL (Invalid argument)", 24: "EMFILE (Too many open files)", 30: "EROFS (Read-only file system)", 39: "ENOTEMPTY (Directory not empty)"}
	if s := names[-e]; s != "" {
		return s
	}
	return "errno " + boxText(nil, int32(-e))
}

type input interface {
	pull(c *call, p []byte) int // as InputStream.read([B): -1 is the end
	left(c *call) int
}

type output interface {
	push(c *call, b []byte)
	flush(c *call)
	close(c *call)
}

func (c *call) pullFrom(o *Object, p []byte) int {
	if o == nil {
		c.null = true
		return -1
	}
	in, ok := o.Value.(input)
	if c.unknown = c.unknown || !ok; !ok {
		return -1
	}
	return in.pull(c, p)
}

// pullAll reads to the end.
func (c *call) pullAll(o *Object) []byte {
	var out []byte
	buf := make([]byte, 8192)
	for {
		n := c.pullFrom(o, buf)
		if n < 0 || c.threw() {
			return out
		}
		out = append(out, buf[:n]...)
		if n == 0 {
			return out
		}
	}
}

func (c *call) pushTo(o *Object, b []byte) {
	if out, ok := c.outputOf(o); ok {
		out.push(c, b)
	}
}

func (c *call) outputOf(o *Object) (output, bool) {
	if o == nil {
		c.null = true
		return nil, false
	}
	out, ok := o.Value.(output)
	c.unknown = c.unknown || !ok
	return out, ok
}

// invoke calls another method of the library from within one.
func (c *call) invoke(recv *Object, sig string, args ...any) any {
	raw := make([]uint64, len(args))
	var refs []Ref
	for i, a := range args {
		switch a := a.(type) {
		case *Object:
			if a != nil {
				r := c.vm.Box(a)
				raw[i] = uint64(uint32(r))
				refs = append(refs, r)
			}
		case int:
			raw[i] = uint64(a)
		case int64:
			raw[i] = uint64(a)
		}
	}
	defer func() {
		for _, r := range refs {
			c.vm.Release(r)
		}
	}()
	r, ok := c.vm.CallJava(recv, "x->"+sig, NewVaList(c.vm, raw))
	c.unknown = c.unknown || !ok
	return r
}

// span is a byte[] with an offset and a length, as streams check them.
func (c *call) span(i int) []byte {
	b, off, n := c.bytes(i), c.int(i+1), c.int(i+2)
	if c.null || c.unknown {
		return nil
	}
	if off < 0 || n < 0 || off > len(b)-n {
		if c.vm.modern() {
			c.throwf(exBounds, "Range [%d, %d + %d) out of bounds for length %d", off, off, n, len(b))
		} else {
			c.throwf("java/lang/ArrayIndexOutOfBoundsException", "length=%d; regionStart=%d; regionLength=%d", len(b), off, n)
		}
		return nil
	}
	return b[off : off+n]
}

// ---- the ends of a chain ---------------------------------------------------

func (b *Buffer) pull(_ *call, p []byte) int {
	if b.at >= len(b.data) {
		return -1
	}
	n := copy(p, b.data[b.at:])
	b.at += n
	return n
}
func (b *Buffer) left(*call) int         { return len(b.data) - b.at }
func (b *Buffer) push(_ *call, p []byte) { b.data = append(b.data, p...) }
func (*Buffer) flush(*call)              {}
func (*Buffer) close(*call)              {}

// nullStream is InputStream.nullInputStream, and the opposite.
type nullStream struct{ closed bool }

func (*nullStream) javaKind() string       { return "NullStream" }
func (n *nullStream) cloneWith(cloner) any { c := *n; return &c }
func (n *nullStream) check(c *call) bool {
	if n.closed {
		c.throwf(exIO, "Stream closed")
	}
	return !n.closed
}
func (n *nullStream) pull(c *call, _ []byte) int { n.check(c); return -1 }
func (n *nullStream) left(c *call) int           { n.check(c); return 0 }
func (n *nullStream) push(c *call, _ []byte)     { n.check(c) }
func (*nullStream) flush(*call)                  {}
func (n *nullStream) close(*call)                { n.closed = true }

// fileStream is a FileInputStream or FileOutputStream.
type fileStream struct {
	path   string
	fd     int
	in     bool
	closed bool
}

func (*fileStream) javaKind() string       { return "FileStream" }
func (f *fileStream) cloneWith(cloner) any { c := *f; return &c }

func (f *fileStream) ok(c *call, n int) bool {
	if n < 0 {
		c.throwf(exIO, "%s failed: %s", map[bool]string{true: "read", false: "write"}[f.in], errnoText(n))
	}
	return n >= 0
}

func (f *fileStream) check(c *call) bool {
	if f.closed {
		c.throwf(exIO, "Stream Closed")
	}
	return !f.closed
}

func (f *fileStream) pull(c *call, p []byte) int {
	if !f.check(c) {
		return -1
	}
	n := c.vm.host.Files.FileRead(f.fd, p)
	if !f.ok(c, n) || n == 0 && len(p) > 0 {
		return -1
	}
	return n
}

func (f *fileStream) left(c *call) int {
	if !f.check(c) {
		return 0
	}
	at := c.vm.host.Files.FileSeek(f.fd, 0, 1)
	end := c.vm.host.Files.FileSeek(f.fd, 0, 2)
	c.vm.host.Files.FileSeek(f.fd, at, 0)
	return int(max(end-at, 0))
}

func (f *fileStream) push(c *call, b []byte) {
	if f.check(c) {
		f.ok(c, c.vm.host.Files.FileWrite(f.fd, b))
	}
}
func (*fileStream) flush(*call) {}
func (f *fileStream) close(c *call) {
	if !f.closed {
		f.closed = true
		c.vm.host.Files.FileClose(f.fd)
	}
}

// openFile opens a path for a stream, or throws.
func (c *call) openFile(name string, flags uint32) *fileStream {
	if c.threw() {
		return nil
	}
	if c.vm.host.Files == nil {
		c.unknown = true
		return nil
	}
	fd := -2
	if name != "" {
		p := path.Join("/", name)
		if _, mode, _, ok := c.vm.host.Files.FileStat(p); ok && mode&0o170000 == 0o040000 {
			fd = -21
		} else {
			fd = c.vm.host.Files.FileOpen(p, flags)
		}
	}
	if fd < 0 {
		c.throwf(exNoFile, "%s: open failed: %s", name, errnoText(fd))
		return nil
	}
	return &fileStream{path: name, fd: fd, in: flags == openRead}
}

// fileArg is a File or a String.
func (c *call) fileArg(i int) string {
	o := c.obj(i)
	if o == nil {
		c.null = true
		return ""
	}
	switch v := o.Value.(type) {
	case File:
		return string(v)
	case string:
		return v
	}
	c.unknown = true
	return ""
}

// ---- streams around others -------------------------------------------------

// filterIn is an input around another: kind says which.
type filterIn struct {
	kind   string
	of     *Object
	buf    []byte // read already, not taken
	at     int
	size   int
	mark   int // in buf, -1 for none
	limit  int
	closed bool
	ended  bool
	with   *Object // the MessageDigest, Cipher, Inflater or Checksum
	off    bool    // DigestInputStream.on(false)
	zip    *zipReader
	fail   *failure // to throw once what was read before is taken
}

func (f *filterIn) javaKind() string {
	switch f.kind {
	case "data":
		return "DataIn"
	case "digest":
		return "DigestStream"
	case "zip":
		return "ZipIn"
	}
	return "FilterIn"
}

func (f *filterIn) cloneWith(c cloner) any {
	cp := *f
	cp.of, cp.with, cp.buf = c.object(f.of), c.object(f.with), bytes.Clone(f.buf)
	if f.zip != nil {
		cp.zip = f.zip.cloneWith(c)
	}
	return &cp
}

func (f *filterIn) buffered() bool { return f.kind == "buffered" || f.kind == "pushback" }

// decoded are the kinds that are read to the end at the first read.
func (f *filterIn) decoded() bool {
	return f.kind == "inflate" || f.kind == "gzip" || f.kind == "cipher"
}

func (f *filterIn) fill(c *call) {
	if f.ended {
		return
	}
	f.ended = true
	in := c.pullAll(f.of)
	if c.threw() {
		return
	}
	switch f.kind {
	case "gzip":
		f.buf, f.fail = gunzip(in)
	case "inflate":
		z := newInflater(false)
		if f.with != nil {
			z = f.with.Value.(*zStream).in
		}
		z.in = append(z.in, in...)
		buf := make([]byte, 8192)
		for {
			n, err := z.read(buf)
			f.buf = append(f.buf, buf[:n]...)
			if err != nil {
				f.fail = fail("java/util/zip/ZipException", "%s", err.Error())
			} else if n == 0 && !z.finished {
				f.fail = fail(exEOF, "Unexpected end of ZLIB input stream")
			}
			if n == 0 {
				break
			}
		}
	case "cipher":
		if r, ok := c.invoke(f.with, "doFinal([B)[B", c.vm.byteArray(in)).(*Object); ok && !c.threw() {
			f.buf, _ = r.Value.([]byte)
		} else if x := c.vm.reply.Thrown; x != nil {
			c.vm.reply.Thrown = nil
			f.fail = fail(exIO, "%s", c.vm.text(x))
		}
	}
}

func (f *filterIn) pull(c *call, p []byte) int {
	if f.closed {
		c.throwf(exIO, "Stream closed")
		return -1
	}
	switch {
	case f.kind == "zip":
		return f.zip.pull(c, f, p)
	case f.decoded():
		f.fill(c)
		if f.at < len(f.buf) {
			n := copy(p, f.buf[f.at:])
			f.at += n
			return n
		}
		if f.fail != nil {
			c.throwf(f.fail.class, "%s", f.fail.Error())
		}
		return -1
	case f.buffered():
		if f.at < len(f.buf) {
			n := copy(p, f.buf[f.at:])
			f.at += n
			if n == len(p) || f.of.Value.(input).left(c) <= 0 {
				return n
			}
			if more := f.pull(c, p[n:]); more > 0 {
				n += more
			}
			return n
		}
		if f.mark < 0 && len(p) >= f.size || f.kind == "pushback" {
			return c.pullFrom(f.of, p)
		}
		if f.mark >= 0 && len(f.buf)-f.mark > max(f.limit, f.size) {
			f.mark = -1
		}
		keep := f.buf[len(f.buf):]
		if f.mark >= 0 {
			keep = f.buf[f.mark:]
		}
		more := make([]byte, f.size)
		n := c.pullFrom(f.of, more)
		if n <= 0 {
			return n
		}
		f.at = len(keep)
		if f.mark >= 0 {
			f.mark = 0
		}
		f.buf = append(bytes.Clone(keep), more[:n]...)
		return f.pull(c, p)
	}
	n := c.pullFrom(f.of, p)
	if n > 0 && !f.off && f.with != nil {
		switch f.kind {
		case "digest":
			c.invoke(f.with, "update([BII)V", c.vm.byteArray(bytes.Clone(p[:n])), 0, n)
		case "checked":
			f.with.Value.(checksum).update(p[:n])
		}
	}
	return n
}

func (f *filterIn) left(c *call) int {
	switch {
	case f.closed:
		if f.kind == "data" || f.kind == "filter" || f.kind == "digest" || f.kind == "checked" {
			break
		}
		c.throwf(exIO, "Stream closed")
		return 0
	case f.kind == "zip":
		return int(b2i(!f.zip.entryEnd))
	case f.kind == "cipher":
		return len(f.buf) - f.at
	case f.decoded():
		return int(b2i(!f.ended || f.at < len(f.buf) || f.fail != nil))
	}
	n := len(f.buf) - f.at
	if f.of == nil {
		c.null = true
		return 0
	}
	in, ok := f.of.Value.(input)
	if c.unknown = c.unknown || !ok; !ok {
		return 0
	}
	return n + in.left(c)
}

// filterOut is an output around another.
type filterOut struct {
	kind   string
	of     *Object
	buf    []byte
	size   int
	n      int // DataOutputStream.size
	with   *Object
	off    bool
	closed bool
	done   bool
	sync   bool
	z      *deflater
	crc    Checksum
	zip    *zipWriter
}

func (f *filterOut) javaKind() string {
	switch f.kind {
	case "data":
		return "DataOut"
	case "digest":
		return "DigestStream"
	case "zip":
		return "ZipOut"
	case "deflate", "gzip":
		return "DeflaterOut"
	}
	return "FilterOut"
}

func (f *filterOut) cloneWith(c cloner) any {
	cp := *f
	cp.of, cp.with, cp.buf = c.object(f.of), c.object(f.with), bytes.Clone(f.buf)
	if f.z != nil {
		cp.z = f.z.clone()
	}
	if f.zip != nil {
		cp.zip = f.zip.clone()
	}
	return &cp
}

func (f *filterOut) drain(c *call, z *deflater) {
	b := make([]byte, len(z.out)-z.taken)
	if n := z.read(b); n > 0 {
		c.pushTo(f.of, b[:n])
	}
}

func (f *filterOut) deflater() *deflater {
	if f.with != nil {
		return f.with.Value.(*zStream).out
	}
	return f.z
}

func (f *filterOut) push(c *call, b []byte) {
	switch f.kind {
	case "buffered":
		if len(b) >= f.size {
			f.flushBuffer(c)
			c.pushTo(f.of, b)
			return
		}
		if len(b) > f.size-len(f.buf) {
			f.flushBuffer(c)
		}
		f.buf = append(f.buf, b...)
		return
	case "data":
		f.n = int(uint32(min(f.n+len(b), math.MaxInt32)))
	case "digest":
		c.pushTo(f.of, b)
		if !f.off && !c.threw() {
			c.invoke(f.with, "update([BII)V", c.vm.byteArray(bytes.Clone(b)), 0, len(b))
		}
		return
	case "checked":
		c.pushTo(f.of, b)
		f.with.Value.(checksum).update(b)
		return
	case "cipher":
		if r, ok := c.invoke(f.with, "update([BII)[B", c.vm.byteArray(bytes.Clone(b)), 0, len(b)).(*Object); ok && r != nil && !c.threw() {
			out, _ := r.Value.([]byte)
			c.pushTo(f.of, out)
		}
		return
	case "deflate", "gzip":
		if f.closed {
			c.throwf(exIO, "Stream closed")
			return
		}
		z := f.deflater()
		if z.finished {
			c.throwf(exIO, "write beyond end of stream")
			return
		}
		if len(b) > 0 {
			z.in = append(z.in, b...)
			z.run(flushNone)
			f.crc.update(b)
			f.drain(c, z)
		}
		return
	case "zip":
		f.zip.push(c, f, b)
		return
	}
	c.pushTo(f.of, b)
}

func (f *filterOut) flushBuffer(c *call) {
	if len(f.buf) > 0 {
		b := f.buf
		f.buf = nil
		c.pushTo(f.of, b)
	}
}

func (f *filterOut) flush(c *call) {
	f.flushBuffer(c)
	if (f.kind == "deflate" || f.kind == "gzip") && f.sync && !f.deflater().finished {
		f.deflater().run(flushSync)
		f.drain(c, f.deflater())
	}
	if out, ok := c.outputOf(f.of); ok && !c.threw() {
		out.flush(c)
	}
}

func (f *filterOut) finish(c *call) {
	switch f.kind {
	case "zip":
		f.zip.finish(c, f)
	case "deflate", "gzip":
		z := f.deflater()
		if z.finished {
			return
		}
		z.run(flushFinish)
		f.drain(c, z)
		if f.kind == "gzip" {
			var b [8]byte
			binary.LittleEndian.PutUint32(b[:], f.crc.v)
			binary.LittleEndian.PutUint32(b[4:], uint32(z.totalIn))
			c.pushTo(f.of, b[:])
		}
	}
}

func (f *filterOut) close(c *call) {
	if f.closed {
		return
	}
	if f.kind == "cipher" {
		if r, ok := c.invoke(f.with, "doFinal()[B").(*Object); ok && r != nil && !c.threw() {
			out, _ := r.Value.([]byte)
			c.pushTo(f.of, out)
		}
		c.vm.reply.Thrown = nil // which it keeps for itself
	}
	f.finish(c)
	f.flush(c)
	f.closed = true
	if out, ok := c.outputOf(f.of); ok {
		out.close(c)
	}
}

// ---- the methods -----------------------------------------------------------

func isInput(o *Object) bool  { _, ok := o.Value.(input); return ok }
func isOutput(o *Object) bool { _, ok := o.Value.(output); return ok }

func init() {
	const (
		S  = "Ljava/lang/String;"
		IN = "Ljava/io/InputStream;"
		OS = "Ljava/io/OutputStream;"
		F  = "Ljava/io/File;"
		FD = "Ljava/io/FileDescriptor;"
	)
	// ---- InputStream
	in := func(c *call) input {
		i, ok := c.recv.Value.(input)
		if !ok {
			c.unknown = true
			return &nullStream{}
		}
		return i
	}
	read := func(c *call, p []byte) any {
		if c.threw() {
			return nil
		}
		if f, ok := c.recv.Value.(*filterIn); ok && f.closed && len(p) == 0 {
			return c.throwf(exIO, "Stream closed")
		}
		if f, ok := c.recv.Value.(*filterIn); ok && len(p) == 0 && !f.buffered() && !f.decoded() && f.zip == nil {
			return int32(c.pullFrom(f.of, p)) // which decides
		}
		if len(p) == 0 {
			if b, ok := c.recv.Value.(*Buffer); ok && b.at >= len(b.data) && c.vm.modern() && b.input {
				return int32(-1)
			}
			return int32(0)
		}
		return int32(in(c).pull(c, p))
	}
	full := func(c *call, p []byte) int { // as many as there are
		n := 0
		for n < len(p) {
			k := in(c).pull(c, p[n:])
			if k <= 0 || c.threw() {
				break
			}
			n += k
		}
		return n
	}
	skip := func(c *call, n int64) int64 {
		if f, ok := c.recv.Value.(*filterIn); ok && n < 0 && (f.kind == "gzip" || f.kind == "inflate" || f.kind == "zip") {
			c.throwf(exIllegal, "negative skip length")
			return 0
		}
		if n <= 0 {
			return 0
		}
		if f, ok := c.recv.Value.(*fileStream); ok && f.check(c) { // which goes past the end
			c.vm.host.Files.FileSeek(f.fd, n, 1)
			return n
		}
		if f, ok := c.recv.Value.(*filterIn); ok && f.kind == "buffered" && !f.closed { // what is there, once
			if f.at == len(f.buf) {
				if f.mark < 0 {
					r, _ := c.invoke(f.of, "skip(J)J", n).(int64)
					return r
				}
				if f.pull(c, make([]byte, 1)) <= 0 {
					return 0
				}
				f.at--
			}
			n = min(n, int64(len(f.buf)-f.at))
			f.at += int(n)
			return n
		}
		n = min(n, int64(max(in(c).left(c), 1<<16)))
		return int64(full(c, make([]byte, n)))
	}
	closeIn := func(c *call) any {
		switch v := c.recv.Value.(type) {
		case *filterIn:
			if !v.closed {
				v.closed = v.kind != "filter" && v.kind != "data" && v.kind != "digest" && v.kind != "checked"
				if v.of != nil {
					c.invoke(v.of, "close()V")
				}
			}
		case output:
			v.close(c)
		}
		return nil
	}
	inputs := map[string]javaFunc{
		"read()I": func(c *call) any {
			var b [1]byte
			if n := in(c).pull(c, b[:]); n <= 0 || c.threw() {
				return int32(-1)
			}
			return int32(b[0])
		},
		"read([B)I": func(c *call) any { return read(c, c.bytes(0)) },
		"read([BII)I": func(c *call) any {
			if f, ok := c.recv.Value.(*filterIn); ok && f.closed { // which is looked at first
				return c.throwf(exIO, "Stream closed")
			}
			return read(c, c.span(0))
		},
		"available()I":     func(c *call) any { return int32(in(c).left(c)) },
		"close()V":         closeIn,
		"skip(J)J":         func(c *call) any { return skip(c, c.long(0)) },
		"readAllBytes()[B": func(c *call) any { return c.vm.byteArray(c.pullAll(c.recv)) },
		"readNBytes(I)[B": func(c *call) any {
			if c.int(0) < 0 {
				return c.throwf(exIllegal, "len < 0")
			}
			b := make([]byte, min(c.int(0), max(in(c).left(c), 1<<20)))
			return c.vm.byteArray(b[:full(c, b)])
		},
		"readNBytes([BII)I": func(c *call) any {
			if p := c.span(0); !c.threw() {
				return int32(full(c, p))
			}
			return nil
		},
		"skipNBytes(J)V": func(c *call) any {
			if n := c.long(0); n > 0 && skip(c, n) < n && !c.threw() {
				return c.throwf(exEOF, "")
			}
			return nil
		},
		"transferTo(" + OS + ")J": func(c *call) any {
			if c.obj(0) == nil {
				return c.throwf("java/lang/NullPointerException", "out")
			}
			b := c.pullAll(c.recv)
			c.pushTo(c.obj(0), b)
			return int64(len(b))
		},
		"markSupported()Z": func(*call) any { return false },
		"mark(I)V":         func(*call) any { return nil },
		"reset()V":         func(c *call) any { return c.throwf(exIO, "mark/reset not supported") },
	}
	for _, kind := range []string{"NullStream", "FileStream", "FilterIn", "DataIn", "DigestStream", "ZipIn"} {
		define(kind, inputs)
	}
	// Filters pass on what they do not do themselves.
	passed := func(sig string, answer any) javaFunc {
		return func(c *call) any {
			f, ok := c.recv.Value.(*filterIn)
			if !ok {
				c.unknown = true
				return nil
			}
			switch {
			case f.kind == "buffered":
				switch sig {
				case "markSupported()Z":
					return true
				case "mark(I)V":
					f.mark, f.limit = f.at, c.int(0)
				case "reset()V":
					if f.closed {
						return c.throwf(exIO, "Stream closed")
					}
					if f.mark < 0 {
						return c.throwf(exIO, "Resetting to invalid mark")
					}
					f.at = f.mark
				}
				return answer
			case f.decoded() || f.kind == "zip" || f.kind == "pushback":
				if sig == "reset()V" {
					return c.throwf(exIO, "mark/reset not supported")
				}
				return answer
			}
			if sig == "mark(I)V" {
				return c.invoke(f.of, sig, c.int(0))
			}
			return c.invoke(f.of, sig)
		}
	}
	for _, kind := range []string{"FilterIn", "DataIn", "DigestStream", "ZipIn"} {
		define(kind, map[string]javaFunc{"markSupported()Z": passed("markSupported()Z", false), "mark(I)V": passed("mark(I)V", nil), "reset()V": passed("reset()V", nil)})
	}
	buf := func(c *call) *Buffer { return c.recv.Value.(*Buffer) }
	onlyIn := func(f javaFunc) javaFunc {
		return func(c *call) any {
			if c.unknown = !buf(c).input; c.unknown {
				return nil
			}
			return f(c)
		}
	}
	for sig, f := range inputs {
		if sig != "close()V" && sig != "reset()V" {
			methods["Buffer."+sig] = onlyIn(f)
		}
	}
	define("Buffer", map[string]javaFunc{
		"markSupported()Z": func(*call) any { return true },
		"mark(I)V":         func(c *call) any { buf(c).mark = buf(c).at; return nil },
		"skip(J)J": func(c *call) any {
			left := int64(len(buf(c).data) - buf(c).at)
			if n := c.long(0); n < left {
				left = max(n, 0)
			}
			buf(c).at += int(left)
			return left
		},
		"readAllBytes()[B": func(c *call) any {
			b := buf(c)
			if b.at > len(b.data) {
				return c.throwf(exIllegal, "%d > %d", b.at, len(b.data))
			}
			p := bytes.Clone(b.data[b.at:])
			b.at = len(b.data)
			return c.vm.byteArray(p)
		},
		"reset()V": func(c *call) any {
			if b := buf(c); b.input {
				b.at = b.mark
			} else {
				b.data = nil
			}
			return nil
		},
		"write([BII)V": func(c *call) any {
			if p := c.span(0); !c.threw() {
				buf(c).push(c, p)
			}
			return nil
		},
		"writeBytes([B)V": func(c *call) any { buf(c).push(c, c.bytes(0)); return nil },
		"writeTo(" + OS + ")V": func(c *call) any {
			if c.obj(0) == c.recv {
				buf(c).data = append(buf(c).data, buf(c).data...)
				return nil
			}
			c.pushTo(c.obj(0), bytes.Clone(buf(c).data))
			return nil
		},
		"toString(" + S + ")" + S: func(c *call) any { return c.newString(buf(c).data, c.charset(0)) },
		"toString(I)" + S: func(c *call) any { // with that high part in each character
			u := make([]uint16, len(buf(c).data))
			for i, x := range buf(c).data {
				u[i] = uint16(c.int(0))<<8 | uint16(x)
			}
			return c.vm.str(JavaString(u))
		},
		"toString(Ljava/nio/charset/Charset;)" + S: func(c *call) any { return c.newString(buf(c).data, c.charset(0)) },
	})
	statics["java/io/InputStream->nullInputStream()"+IN] = func(c *call) any { return c.vm.object("java/io/InputStream", &nullStream{}) }
	statics["java/io/OutputStream->nullOutputStream()"+OS] = func(c *call) any { return c.vm.object("java/io/OutputStream", &nullStream{}) }

	wrapIn := func(kind string) javaFunc {
		return func(c *call) any {
			f := &filterIn{kind: kind, of: c.obj(0), size: 8192, mark: -1}
			if c.args.Len() > 1 && (kind == "buffered" || kind == "gzip" || kind == "pushback") {
				if f.size = c.int(1); f.size <= 0 {
					return c.throwf(exIllegal, map[string]string{"buffered": "Buffer size <= 0", "gzip": "buffer size <= 0", "pushback": "size <= 0"}[kind])
				}
			}
			if kind == "gzip" || kind == "inflate" {
				if c.obj(0) == nil {
					c.null = true
					return nil
				}
			}
			if kind == "gzip" { // which reads the header at once
				if f.fill(c); c.threw() {
					return nil
				}
				if f.fail != nil && f.fail.class != "" && len(f.buf) == 0 && f.fail.header {
					return c.throwf(f.fail.class, "%s", f.fail.Error())
				}
			}
			return f
		}
	}
	defineStatic("java/io/FilterInputStream", map[string]javaFunc{"<init>(" + IN + ")V": wrapIn("filter")})
	defineStatic("java/io/BufferedInputStream", map[string]javaFunc{"<init>(" + IN + ")V": wrapIn("buffered"), "<init>(" + IN + "I)V": wrapIn("buffered")})
	defineStatic("java/io/PushbackInputStream", map[string]javaFunc{"<init>(" + IN + ")V": wrapIn("pushback"), "<init>(" + IN + "I)V": wrapIn("pushback")})
	defineStatic("java/io/DataInputStream", map[string]javaFunc{"<init>(" + IN + ")V": wrapIn("data")})
	defineStatic("java/util/zip/GZIPInputStream", map[string]javaFunc{"<init>(" + IN + ")V": wrapIn("gzip"), "<init>(" + IN + "I)V": wrapIn("gzip")})
	defineStatic("java/util/zip/InflaterInputStream", map[string]javaFunc{"<init>(" + IN + ")V": wrapIn("inflate")})

	// ---- FileInputStream, FileOutputStream, File
	open := func(flags func(c *call) uint32) javaFunc {
		return func(c *call) any {
			if f := c.openFile(c.fileArg(0), flags(c)); f != nil {
				return f
			}
			return nil
		}
	}
	fixed := func(flags uint32) func(c *call) uint32 { return func(*call) uint32 { return flags } }
	appending := func(c *call) uint32 {
		if c.args.GetBooleanArg(1) {
			return openWrite | openAppend
		}
		return openWrite | openTruncate
	}
	ofFd := func(in bool) javaFunc {
		return func(c *call) any {
			o := c.obj(0)
			if o == nil {
				c.null = true
				return nil
			}
			fd, ok := o.Value.(fileDescriptor)
			c.unknown = !ok || c.vm.host.Files == nil
			return &fileStream{fd: int(fd), in: in}
		}
	}
	defineStatic("java/io/FileInputStream", map[string]javaFunc{"<init>(" + S + ")V": open(fixed(openRead)), "<init>(" + F + ")V": open(fixed(openRead)), "<init>(" + FD + ")V": ofFd(true)})
	defineStatic("java/io/FileOutputStream", map[string]javaFunc{"<init>(" + S + ")V": open(fixed(openWrite | openTruncate)), "<init>(" + F + ")V": open(fixed(openWrite | openTruncate)),
		"<init>(" + S + "Z)V": open(appending), "<init>(" + F + "Z)V": open(appending), "<init>(" + FD + ")V": ofFd(false)})
	methods["FileStream.getFD()"+FD] = func(c *call) any {
		f := c.recv.Value.(*fileStream)
		return c.vm.fileDescriptor(f.fd)
	}
	defineStatic("java/io/FileDescriptor", map[string]javaFunc{"<init>()V": func(*call) any { return fileDescriptor(-1) }})
	define("FileDescriptor", map[string]javaFunc{
		"valid()Z":   func(c *call) any { return c.recv.Value.(fileDescriptor) >= 0 },
		"sync()V":    func(*call) any { return nil },
		"getInt$()I": func(c *call) any { return int32(c.recv.Value.(fileDescriptor)) },
	})

	// ---- OutputStream
	out := func(c *call) output {
		o, ok := c.recv.Value.(output)
		if !ok {
			c.unknown = true
			return &nullStream{}
		}
		return o
	}
	write := func(c *call, b []byte) any {
		if !c.threw() {
			out(c).push(c, b)
		}
		return nil
	}
	region := func(c *call) []byte { // BufferedOutputStream leaves the check to arraycopy
		if f, ok := c.recv.Value.(*filterOut); ok && f.kind == "buffered" {
			return c.zipSpan(0)
		} else if ok && (f.kind == "deflate" || f.kind == "gzip") && f.deflater().finished {
			c.throwf(exIO, "write beyond end of stream")
			return nil
		}
		return c.span(0)
	}
	outputs := map[string]javaFunc{
		"write(I)V":    func(c *call) any { return write(c, []byte{byte(c.int(0))}) },
		"write([B)V":   func(c *call) any { return write(c, c.bytes(0)) },
		"write([BII)V": func(c *call) any { return write(c, region(c)) },
		"flush()V":     func(c *call) any { out(c).flush(c); return nil },
		"close()V":     closeIn,
		"finish()V": func(c *call) any {
			f, ok := c.recv.Value.(*filterOut)
			if c.unknown = !ok; ok {
				f.finish(c)
			}
			return nil
		},
	}
	for _, kind := range []string{"NullStream", "FileStream", "FilterOut", "DataOut", "DigestStream", "DeflaterOut", "ZipOut"} {
		define(kind, outputs)
	}
	wrapOut := func(kind string) javaFunc {
		return func(c *call) any {
			f := &filterOut{kind: kind, of: c.obj(0), size: 8192}
			if c.args.Len() > 1 && kind == "buffered" {
				if f.size = c.int(1); f.size <= 0 {
					return c.throwf(exIllegal, "Buffer size <= 0")
				}
			}
			return f
		}
	}
	defineStatic("java/io/FilterOutputStream", map[string]javaFunc{"<init>(" + OS + ")V": wrapOut("filter")})
	defineStatic("java/io/BufferedOutputStream", map[string]javaFunc{"<init>(" + OS + ")V": wrapOut("buffered"), "<init>(" + OS + "I)V": wrapOut("buffered")})
	defineStatic("java/io/DataOutputStream", map[string]javaFunc{"<init>(" + OS + ")V": wrapOut("data")})

	// ---- DataInput and DataOutput
	take := func(c *call, n int) []byte {
		b := make([]byte, n)
		if k := full(c, b); k < n && !c.threw() {
			c.throwf(exEOF, "")
		}
		if c.threw() {
			return nil
		}
		return b
	}
	number := func(n int, f func(b []byte) any) javaFunc {
		return func(c *call) any {
			if b := take(c, n); b != nil {
				return f(b)
			}
			return nil
		}
	}
	be := binary.BigEndian
	readUTF := func(c *call) any {
		b := take(c, 2)
		if b == nil {
			return nil
		}
		if b = take(c, int(be.Uint16(b))); c.threw() {
			return nil
		}
		s, ok := decodeModified(b)
		if !ok {
			return c.throwf("java/io/UTFDataFormatException", "malformed input")
		}
		return c.vm.str(s)
	}
	readFully := func(p func(c *call) []byte) javaFunc {
		return func(c *call) any {
			b := p(c)
			if c.threw() {
				return nil
			}
			if n := full(c, b); n < len(b) && !c.threw() {
				return c.throwf(exEOF, "")
			}
			return nil
		}
	}
	define("DataIn", map[string]javaFunc{
		"readFully([B)V":       readFully(func(c *call) []byte { return c.bytes(0) }),
		"readFully([BII)V":     readFully(func(c *call) []byte { return c.span(0) }),
		"skipBytes(I)I":        func(c *call) any { return int32(skip(c, int64(c.int(0)))) },
		"readBoolean()Z":       number(1, func(b []byte) any { return b[0] != 0 }),
		"readByte()B":          number(1, func(b []byte) any { return int8(b[0]) }),
		"readUnsignedByte()I":  number(1, func(b []byte) any { return int32(b[0]) }),
		"readShort()S":         number(2, func(b []byte) any { return int16(be.Uint16(b)) }),
		"readUnsignedShort()I": number(2, func(b []byte) any { return int32(be.Uint16(b)) }),
		"readChar()C":          number(2, func(b []byte) any { return be.Uint16(b) }),
		"readInt()I":           number(4, func(b []byte) any { return int32(be.Uint32(b)) }),
		"readLong()J":          number(8, func(b []byte) any { return int64(be.Uint64(b)) }),
		"readFloat()F":         number(4, func(b []byte) any { return math.Float32frombits(be.Uint32(b)) }),
		"readDouble()D":        number(8, func(b []byte) any { return math.Float64frombits(be.Uint64(b)) }),
		"readUTF()" + S:        readUTF,
		"readLine()" + S: func(c *call) any {
			var u []uint16
			var b [1]byte
			f := c.recv.Value.(*filterIn)
			for {
				if n := f.pull(c, b[:]); n <= 0 {
					if len(u) == 0 || c.threw() {
						return nil
					}
					break
				}
				if b[0] == '\n' {
					break
				}
				if b[0] == '\r' {
					if n := f.pull(c, b[:]); n > 0 && b[0] != '\n' {
						f.of = c.vm.object("java/io/PushbackInputStream", &filterIn{kind: "pushback", of: f.of, buf: []byte{b[0]}, mark: -1})
					}
					break
				}
				u = append(u, uint16(b[0]))
			}
			return c.vm.str(JavaString(u))
		},
	})
	statics["java/io/DataInputStream->readUTF(Ljava/io/DataInput;)"+S] = func(c *call) any {
		if c.obj(0) == nil {
			c.null = true
			return nil
		}
		return c.invoke(c.obj(0), "readUTF()"+S)
	}
	put := func(f func(c *call) []byte) javaFunc { return func(c *call) any { return write(c, f(c)) } }
	define("DataOut", map[string]javaFunc{
		"size()I":          func(c *call) any { return int32(c.recv.Value.(*filterOut).n) },
		"writeBoolean(Z)V": put(func(c *call) []byte { return []byte{byte(b2i(c.args.GetBooleanArg(0)))} }),
		"writeByte(I)V":    put(func(c *call) []byte { return []byte{byte(c.int(0))} }),
		"writeShort(I)V":   put(func(c *call) []byte { return be.AppendUint16(nil, uint16(c.int(0))) }),
		"writeChar(I)V":    put(func(c *call) []byte { return be.AppendUint16(nil, uint16(c.int(0))) }),
		"writeInt(I)V":     put(func(c *call) []byte { return be.AppendUint32(nil, uint32(c.int(0))) }),
		"writeFloat(F)V":   put(func(c *call) []byte { return be.AppendUint32(nil, math.Float32bits(c.float(0))) }),
		"writeLong(J)V":    put(func(c *call) []byte { return be.AppendUint64(nil, uint64(c.long(0))) }),
		"writeDouble(D)V":  put(func(c *call) []byte { return be.AppendUint64(nil, math.Float64bits(c.double(0))) }),
		"writeBytes(" + S + ")V": put(func(c *call) []byte {
			u := units(c.str(0))
			b := make([]byte, len(u))
			for i, x := range u {
				b[i] = byte(x)
			}
			return b
		}),
		"writeChars(" + S + ")V": put(func(c *call) []byte {
			var b []byte
			for _, x := range units(c.str(0)) {
				b = be.AppendUint16(b, x)
			}
			return b
		}),
		"writeUTF(" + S + ")V": func(c *call) any {
			b := EncodeMUTF8(c.str(0))
			if len(b) > 65535 {
				return c.throwf("java/io/UTFDataFormatException", "encoded string too long: %d bytes", len(b))
			}
			return write(c, append(be.AppendUint16(nil, uint16(len(b))), b...))
		},
	})

	// ---- DigestInputStream and the like
	digest := func(kind string, input bool) javaFunc {
		return func(c *call) any {
			if input {
				return &filterIn{kind: kind, of: c.obj(0), with: c.obj(1), mark: -1}
			}
			return &filterOut{kind: kind, of: c.obj(0), with: c.obj(1)}
		}
	}
	const MD = "Ljava/security/MessageDigest;"
	const CI = "Ljavax/crypto/Cipher;"
	const CK = "Ljava/util/zip/Checksum;"
	statics["java/security/DigestInputStream-><init>("+IN+MD+")V"] = digest("digest", true)
	statics["java/security/DigestOutputStream-><init>("+OS+MD+")V"] = digest("digest", false)
	statics["javax/crypto/CipherInputStream-><init>("+IN+CI+")V"] = digest("cipher", true)
	statics["javax/crypto/CipherOutputStream-><init>("+OS+CI+")V"] = digest("cipher", false)
	statics["java/util/zip/CheckedInputStream-><init>("+IN+CK+")V"] = digest("checked", true)
	statics["java/util/zip/CheckedOutputStream-><init>("+OS+CK+")V"] = digest("checked", false)
	with := func(c *call) (**Object, *bool) {
		if f, ok := c.recv.Value.(*filterIn); ok {
			return &f.with, &f.off
		}
		f := c.recv.Value.(*filterOut)
		return &f.with, &f.off
	}
	define("DigestStream", map[string]javaFunc{
		"getMessageDigest()" + MD:       func(c *call) any { w, _ := with(c); return *w },
		"setMessageDigest(" + MD + ")V": func(c *call) any { w, _ := with(c); *w = c.obj(0); return nil },
		"on(Z)V":                        func(c *call) any { _, off := with(c); *off = !c.args.GetBooleanArg(0); return nil },
		"toString()" + S: func(c *call) any {
			w, _ := with(c)
			return c.vm.str("[Digest " + map[bool]string{true: "Input", false: "Output"}[isInput(c.recv)] + " Stream] " + c.vm.text(*w))
		},
	})
	for _, kind := range []string{"FilterIn", "FilterOut"} {
		methods[kind+".getChecksum()"+CK] = func(c *call) any { w, _ := with(c); return *w }
	}
}

// fileDescriptor is the payload of a java.io.FileDescriptor.
type fileDescriptor int

func (fileDescriptor) javaKind() string { return "FileDescriptor" }

// Fd is the number of the descriptor.
func (d fileDescriptor) Fd() int { return int(d) }

func (d fileDescriptor) javaField(_ *VM, name, _ string) (any, bool) {
	return int32(d), name == "descriptor" || name == "fd"
}

func (vm *VM) fileDescriptor(fd int) *Object {
	return vm.object("java/io/FileDescriptor", fileDescriptor(fd))
}

// decodeModified reads modified UTF-8 as DataInput.readUTF does.
func decodeModified(b []byte) (string, bool) {
	var u []uint16
	for i := 0; i < len(b); {
		x := b[i]
		switch {
		case x < 0x80:
			u = append(u, uint16(x))
			i++
		case x>>5 == 6 && i+1 < len(b) && b[i+1]&0xc0 == 0x80:
			u = append(u, uint16(x&31)<<6|uint16(b[i+1]&63))
			i += 2
		case x>>4 == 14 && i+2 < len(b) && b[i+1]&0xc0 == 0x80 && b[i+2]&0xc0 == 0x80:
			u = append(u, uint16(x&15)<<12|uint16(b[i+1]&63)<<6|uint16(b[i+2]&63))
			i += 3
		default:
			return "", false
		}
	}
	return JavaString(u), true
}

// ---- java.io.File ----------------------------------------------------------

func init() {
	const (
		S = "Ljava/lang/String;"
		F = "Ljava/io/File;"
	)
	at := func(c *call) string { return path.Join("/", string(c.recv.Value.(File))) }
	file := func(c *call, p string) any { return c.vm.object("java/io/File", File(p)) }
	// ask is about the file there is, if any.
	ask := func(f func(c *call, size int64, mode uint32, t time.Time) any, none any) javaFunc {
		return func(c *call) any {
			if c.unknown = c.vm.host.Files == nil; c.unknown {
				return nil
			}
			size, mode, t, ok := c.vm.host.Files.FileStat(at(c))
			if !ok || c.recv.Value.(File) == "" {
				return none
			}
			return f(c, size, mode, t)
		}
	}
	dir := func(mode uint32) bool { return mode&0o170000 == 0o040000 }
	act := func(f func(c *call, p string) bool) javaFunc {
		return func(c *call) any {
			if c.unknown = c.vm.host.Files == nil; c.unknown {
				return nil
			}
			r := f(c, at(c))
			if c.threw() {
				return nil
			}
			return r
		}
	}
	list := func(as func(c *call, name string) *Object, class string) javaFunc {
		return func(c *call) any {
			if c.unknown = c.vm.host.Files == nil; c.unknown {
				return nil
			}
			names, ok := c.vm.host.Files.FileList(at(c))
			if !ok {
				return nil
			}
			out := make([]*Object, len(names))
			for i, n := range names {
				out[i] = as(c, n)
			}
			return c.vm.object(class, out)
		}
	}
	mkdirs := func(c *call, p string) bool {
		if _, _, _, ok := c.vm.host.Files.FileStat(p); ok {
			return false
		}
		var missing []string
		for q := p; q != "/"; q = path.Dir(q) {
			if _, _, _, ok := c.vm.host.Files.FileStat(q); ok {
				break
			}
			missing = append(missing, q)
		}
		slices.Reverse(missing)
		for _, q := range missing {
			if c.vm.host.Files.FileMkdir(q) != 0 {
				return false
			}
		}
		return true
	}
	parent := func(c *call) (string, bool) {
		p := string(c.recv.Value.(File))
		i := strings.LastIndexByte(p, '/')
		switch {
		case i < 0 || p == "/":
			return "", false
		case i == 0:
			return "/", true
		}
		return p[:i], true
	}
	yes := func(*call) any { return true }
	space := func(which func(total, free int64) int64) javaFunc {
		return func(c *call) any {
			if c.unknown = c.vm.host.Files == nil; c.unknown {
				return nil
			}
			return which(c.vm.host.Files.FileSpace(at(c)))
		}
	}
	define("File", map[string]javaFunc{
		"isDirectory()Z":  ask(func(_ *call, _ int64, mode uint32, _ time.Time) any { return dir(mode) }, false),
		"isFile()Z":       ask(func(_ *call, _ int64, mode uint32, _ time.Time) any { return mode&0o170000 == 0o100000 }, false),
		"length()J":       ask(func(_ *call, size int64, _ uint32, _ time.Time) any { return size }, int64(0)),
		"lastModified()J": ask(func(_ *call, _ int64, _ uint32, t time.Time) any { return t.UnixMilli() }, int64(0)),
		"canRead()Z": ask(func(c *call, _ int64, mode uint32, _ time.Time) any {
			if dir(mode) {
				return true
			}
			fd := c.vm.host.Files.FileOpen(at(c), openRead)
			if fd >= 0 {
				c.vm.host.Files.FileClose(fd)
			}
			return fd >= 0
		}, false),
		"canWrite()Z":   ask(func(_ *call, _ int64, mode uint32, _ time.Time) any { return mode&0o222 != 0 }, false),
		"canExecute()Z": ask(func(_ *call, _ int64, mode uint32, _ time.Time) any { return mode&0o111 != 0 }, false),
		"isHidden()Z":   func(c *call) any { return strings.HasPrefix(path.Base(at(c)), ".") },
		"isAbsolute()Z": func(c *call) any { return strings.HasPrefix(string(c.recv.Value.(File)), "/") },
		"getParent()" + S: func(c *call) any {
			if p, ok := parent(c); ok {
				return c.vm.str(p)
			}
			return nil
		},
		"getParentFile()" + F: func(c *call) any {
			if p, ok := parent(c); ok {
				return file(c, p)
			}
			return nil
		},
		"getCanonicalPath()" + S: func(c *call) any { return c.vm.str(at(c)) },
		"getCanonicalFile()" + F: func(c *call) any { return file(c, at(c)) },
		"getAbsoluteFile()" + F:  func(c *call) any { return file(c, path.Join("/", string(c.recv.Value.(File)))) },
		"list()[" + S:            list(func(c *call, n string) *Object { return c.vm.str(n) }, "["+S),
		"listFiles()[" + F: list(func(c *call, n string) *Object {
			return c.vm.object("java/io/File", File(path.Join(string(c.recv.Value.(File)), n)))
		}, "["+F),
		"mkdir()Z":        act(func(c *call, p string) bool { return c.vm.host.Files.FileMkdir(p) == 0 }),
		"mkdirs()Z":       act(mkdirs),
		"delete()Z":       act(func(c *call, p string) bool { return c.vm.host.Files.FileRemove(p) == 0 }),
		"deleteOnExit()V": func(*call) any { return nil },
		"createNewFile()Z": act(func(c *call, p string) bool {
			if _, _, _, ok := c.vm.host.Files.FileStat(p); ok {
				return false
			}
			fd := c.vm.host.Files.FileOpen(p, openWrite)
			if fd < 0 {
				c.throwf(exIO, "%s", strings.TrimSpace(strings.Split(errnoText(fd), "(")[1][:len(strings.Split(errnoText(fd), "(")[1])-1]))
				return false
			}
			c.vm.host.Files.FileClose(fd)
			return true
		}),
		"renameTo(" + F + ")Z": act(func(c *call, p string) bool {
			to := c.fileArg(0)
			return !c.threw() && c.vm.host.Files.FileRename(p, path.Join("/", to)) == 0
		}),
		"setLastModified(J)Z": act(func(c *call, p string) bool { return c.vm.host.Files.FileSetTime(p, time.UnixMilli(c.long(0))) }),
		"setReadable(Z)Z":     yes, "setReadable(ZZ)Z": yes, "setWritable(Z)Z": yes, "setWritable(ZZ)Z": yes, "setExecutable(Z)Z": yes, "setExecutable(ZZ)Z": yes, "setReadOnly()Z": yes,
		"getTotalSpace()J":  space(func(total, _ int64) int64 { return total }),
		"getFreeSpace()J":   space(func(_, free int64) int64 { return free }),
		"getUsableSpace()J": space(func(_, free int64) int64 { return free }),
	})
	temp := func(c *call) any {
		if c.obj(0) == nil {
			c.null = true
			return nil
		}
		prefix, suffix := c.str(0), ".tmp"
		if len(prefix) < 3 {
			return c.throwf(exIllegal, "Prefix string %q too short: length must be at least 3", prefix)
		}
		if c.obj(1) != nil {
			suffix = c.str(1)
		}
		where := c.vm.app.DataDir() + "/cache"
		if c.args.Len() > 2 && c.obj(2) != nil {
			where = c.fileArg(2)
		}
		if c.unknown = c.unknown || c.vm.host.Files == nil || c.vm.host.Random == nil; c.unknown {
			return nil
		}
		for {
			var b [8]byte
			c.vm.host.Random(b[:])
			p := where + "/" + prefix + boxText(c.vm, int64(leUint64(b[:])&math.MaxInt64)) + suffix
			if _, _, _, ok := c.vm.host.Files.FileStat(p); ok {
				continue
			}
			f := c.openFile(p, openWrite)
			if f == nil {
				return nil
			}
			f.close(c)
			return file(c, p)
		}
	}
	defineStatic("java/io/File", map[string]javaFunc{"createTempFile(" + S + S + ")" + F: temp, "createTempFile(" + S + S + F + ")" + F: temp})
}
