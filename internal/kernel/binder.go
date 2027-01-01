package kernel

import (
	"encoding/binary"
	"slices"
	"unicode/utf16"

	"github.com/suelsilva/gonidbg/internal/memory"
)

// /dev/binder, through which a program reaches the services of the system without Java.
// The service manager is here; the services are those of Context.Services, and each answers
// for itself.

// Service answers one call of a service: its code and the parcel that came, whole. status
// is 0, or one of Android's, as -74, UNKNOWN_TRANSACTION; then there is no reply.
type Service func(code uint32, data []byte) (reply []byte, status int32)

// binderFile is what the driver keeps for who has it open.
type binderFile struct {
	at, size uint64 // where it is mapped: what others send is put there
	used     uint64
	buffers  int            // that nobody has given back
	pending  map[int][]byte // what each thread is to read
	handles  []string       // the services that it knows, by handle, from 1 on
}

const (
	binderWriteRead   = 0xc0306201
	binderMaxThreads  = 0x40046205
	binderManager     = 0x40046207
	binderThreadExit  = 0x40046208
	binderVersion     = 0xc0046209
	binderSpam        = 0x40046210
	binderTransaction = 0x40406300
	binderWithBuffers = 0x40486311 // BC_TRANSACTION_SG
	binderFree        = 0x40086303

	brNoop, brComplete, brFailed, brReply = 0x720c, 0x7206, 0x7211, 0x80407203

	transactionSize = 64
	oneWay          = 1 // TF_ONE_WAY
	statusCode      = 8 // TF_STATUS_CODE

	unknownTransaction = -74
	nameNotFound       = -2
)

func (c *Context) openBinder(flags uint32) *openFile {
	return &openFile{path: "/dev/binder", kind: fkBinder, flags: flags, binder: &binderFile{}}
}

func (b *binderFile) clone() *binderFile {
	if b == nil {
		return nil
	}
	cp := *b
	cp.pending, cp.handles = map[int][]byte{}, slices.Clone(b.handles)
	for tid, p := range b.pending {
		cp.pending[tid] = slices.Clone(p)
	}
	return &cp
}

// mapBinder is mmap of the driver.
func (c *Context) mapBinder(f *openFile, length uint64, prot int) int64 {
	const most = 4 << 20
	switch {
	case prot&2 != 0: // PROT_WRITE
		return -EPERM
	case f.binder.at != 0:
		return -EBUSY
	case c.Mem == nil:
		return -ENODEV
	}
	at := c.Mem.Mmap(length, prot, descFileMap)
	if at == 0 || c.B.MemMap(at, length, prot) != nil {
		return -ENOMEM
	}
	c.Mem.SetFile(at, memory.File{Path: f.path})
	f.binder.at, f.binder.size = at, min(length, most)
	return int64(at)
}

func (c *Context) binderIoctl(f *openFile, op uint32, at uint64) int64 {
	switch op {
	case binderVersion:
		if c.B.MemWrite(at, []byte{8, 0, 0, 0}) != nil {
			return -EINVAL
		}
		return 0
	case binderMaxThreads, binderThreadExit, binderSpam:
		return 0
	case binderManager:
		return -EBUSY // there is one
	case binderWriteRead:
		return c.binderCall(f, at)
	}
	return -EINVAL
}

// binderCall is BINDER_WRITE_READ. A struct binder_write_read has 64-bit fields for every
// process: the size of what is written, how much of it was taken, where it is, and the same
// for what is read.
func (c *Context) binderCall(f *openFile, at uint64) int64 {
	le := binary.LittleEndian
	h, err := c.B.MemRead(at, 48)
	if err != nil {
		return -EFAULT
	}
	word := func(i int) uint64 { return le.Uint64(h[8*i:]) }
	result := int64(0)
	b := f.binder
	if size, done := word(0), word(1); size > done {
		w, err := c.B.MemRead(word(2)+done, size-done)
		if err != nil {
			return -EFAULT
		}
		for len(w) >= 4 {
			command := le.Uint32(w)
			n := int(command >> 16 & 0x3fff)
			if command>>8&0xff != 'c' || len(w) < 4+n {
				result = -EINVAL
				break
			}
			body := w[4 : 4+n]
			switch command {
			case binderTransaction, binderWithBuffers:
				c.transact(b, body)
			case binderFree:
				if b.buffers = max(b.buffers-1, 0); b.buffers == 0 {
					b.used = 0
				}
			}
			w = w[4+n:]
		}
		le.PutUint64(h[8:], size-uint64(len(w)))
	}
	if size, done := word(3), word(4); result == 0 && size > done {
		p := b.pending[c.tid()]
		if len(p) == 0 && f.flags&oNONBLOCK != 0 {
			result = -EAGAIN
		}
		if done == 0 {
			p = append(le.AppendUint32(nil, brNoop), p...)
		}
		n := min(size-done, uint64(len(p)))
		if c.B.MemWrite(word(5)+done, p[:n]) != nil {
			return -EFAULT
		}
		delete(b.pending, c.tid())
		le.PutUint64(h[32:], done+n)
	}
	if c.B.MemWrite(at, h) != nil {
		return -EFAULT
	}
	return result
}

// binderBlocks reports whether a call of the driver would wait for others to call, which
// nobody does.
func (c *Context) binderBlocks(f *openFile, at uint64) bool {
	if f.flags&oNONBLOCK != 0 || len(f.binder.pending[c.tid()]) > 0 {
		return false
	}
	le := binary.LittleEndian
	h, err := c.B.MemRead(at, 48)
	if err != nil || le.Uint64(h[24:]) <= le.Uint64(h[32:]) {
		return false
	}
	if size, done := le.Uint64(h), le.Uint64(h[8:]); size > done {
		w, err := c.B.MemRead(le.Uint64(h[16:])+done, size-done)
		if err != nil {
			return false
		}
		for len(w) >= 4 {
			command := le.Uint32(w)
			if command == binderTransaction || command == binderWithBuffers || command>>8&0xff != 'c' {
				return false
			}
			w = w[min(len(w), 4+int(command>>16&0x3fff)):]
		}
	}
	return true
}

// transact calls a service with a struct binder_transaction_data, and leaves what the
// thread is to read.
func (c *Context) transact(b *binderFile, t []byte) {
	le := binary.LittleEndian
	say := func(p ...byte) { set(&b.pending, c.tid(), append(b.pending[c.tid()], p...)) }
	number := func(v uint32) []byte { return le.AppendUint32(nil, v) }
	handle, code, flags := le.Uint32(t), le.Uint32(t[16:]), le.Uint32(t[20:])
	data, err := c.B.MemRead(le.Uint64(t[48:]), le.Uint64(t[32:]))
	if err != nil || int(handle) > len(b.handles) {
		say(number(brFailed)...)
		return
	}
	say(number(brComplete)...)
	var reply []byte
	var offsets []uint64
	status := int32(unknownTransaction)
	const ping = 0x5f504e47 // _PNG
	switch {
	case handle == 0:
		reply, offsets, status = c.serviceManager(b, code, data)
	case code == ping:
		status = 0
	default:
		if s := c.Services[b.handles[handle-1]]; s != nil {
			reply, status = s(code, data)
		}
	}
	if flags&oneWay != 0 {
		return
	}
	flags = 0
	if status != 0 {
		reply, offsets, flags = le.AppendUint32(nil, uint32(status)), nil, statusCode
	}
	size := uint64(len(reply)+7) &^ 7
	if b.used+size+uint64(8*len(offsets)) > b.size {
		say(number(brFailed)...)
		return
	}
	at := b.at + b.used
	all := append(slices.Clone(reply), make([]byte, size-uint64(len(reply)))...)
	for _, o := range offsets {
		all = le.AppendUint64(all, o)
	}
	_ = c.B.MemWrite(at, all)
	b.used += uint64(len(all))
	b.buffers++
	r := make([]byte, transactionSize)
	le.PutUint32(r[20:], flags)
	le.PutUint32(r[28:], 1000) // the system
	le.PutUint64(r[32:], uint64(len(reply)))
	le.PutUint64(r[40:], uint64(8*len(offsets)))
	le.PutUint64(r[48:], at)
	le.PutUint64(r[56:], at+size)
	say(append(number(brReply), r...)...)
}

// serviceManager answers for IServiceManager, whose parcels have changed since it was
// written in AIDL.
func (c *Context) serviceManager(b *binderFile, code uint32, data []byte) (reply []byte, offsets []uint64, status int32) {
	const ping, getService, checkService, addService, listServices = 0x5f504e47, 1, 2, 3, 4
	le := binary.LittleEndian
	aidl := c.AndroidAPI >= 30
	if code == ping {
		return nil, nil, 0
	}
	name := parcelName(data)
	switch code {
	case getService, checkService:
		handle := uint32(0)
		if _, ok := c.Services[name]; ok {
			i := slices.Index(b.handles, name)
			if i < 0 {
				i = len(b.handles)
				b.handles = append(b.handles, name)
			}
			handle = uint32(i + 1)
		}
		const local, remote = 0x73622a85, 0x73682a85 // BINDER_TYPE_BINDER, which is null, and _HANDLE
		if aidl {
			reply = le.AppendUint32(reply, 0) // no exception
		}
		at := uint64(len(reply))
		kind, flags := uint32(local), uint32(0)
		if handle != 0 {
			kind, flags, offsets = remote, 0x17f, []uint64{at}
		}
		reply = le.AppendUint64(le.AppendUint64(le.AppendUint32(le.AppendUint32(reply, kind), flags), uint64(handle)), 0)
		if aidl { // the stability of its interface
			stability := uint32(0)
			if handle != 0 {
				stability = 12 // the system's
			}
			reply = le.AppendUint32(reply, stability)
		}
		return reply, offsets, 0
	case addService: // not for an application
		if aidl {
			const security = -1
			return append(le.AppendUint32(nil, uint32(0xffffffff&security)), 0xff, 0xff, 0xff, 0xff, 0, 0, 0, 0), nil, 0
		}
		return nil, nil, -EPERM
	}
	return nil, nil, unknownTransaction
}

// parcelName is the string after the name of the interface in a parcel.
func parcelName(data []byte) string {
	le := binary.LittleEndian
	text := func(at int) (string, int, bool) { // a String16
		if at < 0 || at+4 > len(data) {
			return "", 0, false
		}
		n := int(int32(le.Uint32(data[at:])))
		end := at + 4 + 2*(n+1)
		if n < 0 || n > 1000 || end > len(data) {
			return "", 0, false
		}
		u := make([]uint16, n)
		for i := range u {
			u[i] = le.Uint16(data[at+4+2*i:])
		}
		return string(utf16.Decode(u)), (end + 3) &^ 3, true
	}
	for _, at := range []int{4, 8, 12} { // the policy; who works for whom; a mark
		if iface, next, ok := text(at); ok && iface == "android.os.IServiceManager" {
			name, _, _ := text(next)
			return name
		}
	}
	return ""
}
