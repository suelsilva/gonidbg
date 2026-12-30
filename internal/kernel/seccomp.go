package kernel

import (
	"encoding/binary"
	"slices"
)

// Filters of system calls that a program sets up for itself: seccomp, and the programs of
// BSD's packet filter that it is written in.

// filter is one program of a thread, and those from before it, which are asked too.
type filter struct {
	program []bpf
	before  *filter
}

// bpf is a struct sock_filter.
type bpf struct {
	code   uint16
	jt, jf uint8
	k      uint32
}

// What a filter says of a call, in the order of who wins.
const (
	FilterKillProcess = 0x80000000
	FilterKillThread  = 0
	FilterTrap        = 0x00030000
	FilterErrno       = 0x00050000
	filterNotify      = 0x7fc00000
	FilterTrace       = 0x7ff00000
	FilterLog         = 0x7ffc0000
	FilterAllow       = 0x7fff0000

	filterAction = 0xffff0000

	seccompStrict, seccompFilter = 1, 2

	archARM64, archARM = 0xc00000b7, 0x40000028
)

// Filtering reports whether the running thread has a filter.
func (c *Context) Filtering() bool {
	return len(c.filters) > 0 && c.filters[c.tid()] != nil || c.strict[c.tid()]
}

// Strict reports whether the running thread may only read, write and end.
func (c *Context) Strict() bool { return c.strict[c.tid()] }

// Filter is what the filters of the running thread say of a call: an action and its data.
// nr is the number that the code gave, and pc where it goes on.
func (c *Context) Filter(nr uint32, pc uint64, args [6]uint64) (action, data uint32) {
	arch := uint32(archARM64)
	if c.Arm32 {
		arch = archARM
	}
	le := binary.LittleEndian
	b := le.AppendUint64(le.AppendUint32(le.AppendUint32(nil, nr), arch), pc)
	for _, a := range args {
		b = le.AppendUint64(b, a)
	}
	verdict := uint32(FilterAllow)
	for f := c.filters[c.tid()]; f != nil; f = f.before {
		// The highest bit is the sign: killing the process comes before all.
		if v := runBPF(f.program, b); int32(v&filterAction) < int32(verdict&filterAction) {
			verdict = v
		}
	}
	return verdict & filterAction, verdict &^ filterAction
}

// FilterArch is the architecture that a filter, and a signal about one, name.
func (c *Context) FilterArch() uint32 {
	if c.Arm32 {
		return archARM
	}
	return archARM64
}

func runBPF(p []bpf, data []byte) uint32 {
	var a, x uint32
	var m [16]uint32
	for i := 0; i < len(p); i++ {
		o := p[i]
		v := o.k
		if o.code&8 != 0 {
			v = x
		}
		switch o.code {
		case 0x20: // LD W ABS
			a = binary.LittleEndian.Uint32(data[o.k:])
		case 0x80, 0x81: // LD, LDX W LEN
			if o.code == 0x80 {
				a = uint32(len(data))
			} else {
				x = uint32(len(data))
			}
		case 0x00:
			a = o.k
		case 0x01:
			x = o.k
		case 0x60:
			a = m[o.k]
		case 0x61:
			x = m[o.k]
		case 0x02:
			m[o.k] = a
		case 0x03:
			m[o.k] = x
		case 0x07:
			x = a
		case 0x87:
			a = x
		case 0x06:
			return o.k
		case 0x16:
			return a
		case 0x04, 0x0c:
			a += v
		case 0x14, 0x1c:
			a -= v
		case 0x24, 0x2c:
			a *= v
		case 0x34, 0x3c:
			if v == 0 {
				return 0
			}
			a /= v
		case 0x44, 0x4c:
			a |= v
		case 0x54, 0x5c:
			a &= v
		case 0xa4, 0xac:
			a ^= v
		case 0x64, 0x6c:
			a <<= v & 31
		case 0x74, 0x7c:
			a >>= v & 31
		case 0x84:
			a = -a
		case 0x05:
			i += int(o.k)
		default:
			yes := false
			switch o.code &^ 8 {
			case 0x15:
				yes = a == v
			case 0x25:
				yes = a > v
			case 0x35:
				yes = a >= v
			case 0x45:
				yes = a&v != 0
			}
			if yes {
				i += int(o.jt)
			} else {
				i += int(o.jf)
			}
		}
	}
	return 0
}

var bpfCodes = []uint16{0x20, 0x80, 0x81, 0x00, 0x01, 0x60, 0x61, 0x02, 0x03, 0x07, 0x87, 0x06, 0x16, 0x04, 0x0c, 0x14, 0x1c, 0x24, 0x2c, 0x34, 0x3c,
	0x44, 0x4c, 0x54, 0x5c, 0xa4, 0xac, 0x64, 0x6c, 0x74, 0x7c, 0x84, 0x05, 0x15, 0x1d, 0x25, 0x2d, 0x35, 0x3d, 0x45, 0x4d}

// checkBPF is what the kernel asks of a program before it takes it.
func checkBPF(p []bpf) bool {
	const sizeOfData = 64
	written := make([]uint32, len(p)+1) // at each place, the words of memory that are surely set
	for i := range written {
		written[i] = 0xffff
	}
	var set uint32
	for i, o := range p {
		set &= written[i]
		left := len(p) - i - 1
		if !slices.Contains(bpfCodes, o.code) {
			return false
		}
		switch o.code {
		case 0x20:
			if o.k >= sizeOfData || o.k&3 != 0 {
				return false
			}
		case 0x34:
			if o.k == 0 {
				return false
			}
		case 0x64, 0x74:
			if o.k >= 32 {
				return false
			}
		case 0x02, 0x03, 0x60, 0x61:
			if o.k >= 16 {
				return false
			}
			if o.code < 4 {
				set |= 1 << o.k
			} else if set&(1<<o.k) == 0 {
				return false
			}
		case 0x05:
			if int64(o.k) >= int64(left) {
				return false
			}
			written[i+1+int(o.k)] &= set
			set = 0xffff
		default:
			if o.code&7 == 5 {
				if int(o.jt) >= left || int(o.jf) >= left {
					return false
				}
				written[i+1+int(o.jt)] &= set
				written[i+1+int(o.jf)] &= set
				set = 0xffff
			}
		}
	}
	last := p[len(p)-1].code
	return last == 0x06 || last == 0x16
}

func (c *Context) mode() int {
	switch {
	case c.strict[c.tid()]:
		return seccompStrict
	case c.filters[c.tid()] != nil, c.Sandboxed:
		return seccompFilter
	}
	return 0
}

// setStrict leaves the running thread with read, write and exit.
func (c *Context) setStrict() int64 {
	if c.mode() == seccompFilter {
		return -EINVAL
	}
	set(&c.strict, c.tid(), true)
	return 0
}

// addFilter takes a struct sock_fprog.
func (c *Context) addFilter(at, flags uint64) int64 {
	const tsync, wantsLog, speculation, listener, tsyncErrno, killable, all = 1, 2, 4, 8, 16, 32, 63
	switch {
	case flags&^all != 0, flags&listener != 0 && flags&tsync != 0 && flags&tsyncErrno == 0, flags&killable != 0 && flags&listener == 0:
		return -EINVAL
	case flags&listener != 0: // there is no descriptor to answer for another program with
		return -EINVAL
	}
	w, ok := c.words(at, 2)
	if !ok {
		return -EFAULT
	}
	n, from := int(uint16(w[0])), w[1]
	if n == 0 || n > 4096 {
		return -EINVAL
	}
	if c.prctl[prGetNoNewPriv] == 0 {
		return -EACCES
	}
	b, err := c.B.MemRead(from, uint64(8*n))
	if err != nil {
		return -EFAULT
	}
	p := make([]bpf, n)
	for i := range p {
		o := b[8*i:]
		p[i] = bpf{binary.LittleEndian.Uint16(o), o[2], o[3], binary.LittleEndian.Uint32(o[4:])}
	}
	if !checkBPF(p) || c.mode() == seccompStrict {
		return -EINVAL
	}
	mine := c.filters[c.tid()]
	f := &filter{p, mine}
	if flags&tsync != 0 {
		var others []int
		if c.Threads != nil {
			others = c.Threads()
		}
		for _, tid := range others {
			if !mine.has(c.filters[tid]) {
				if flags&tsyncErrno != 0 {
					return -ESRCH
				}
				return int64(tid)
			}
		}
		for _, tid := range others {
			set(&c.filters, tid, f)
		}
	}
	set(&c.filters, c.tid(), f)
	return 0
}

// has reports whether g is f or one from before it. None is before all.
func (f *filter) has(g *filter) bool {
	for ; f != g; f = f.before {
		if f == nil {
			return false
		}
	}
	return true
}

func sysSeccomp(c *Context, a [6]uint64) int64 {
	switch uint32(a[0]) {
	case 0: // SECCOMP_SET_MODE_STRICT
		if a[1] != 0 || a[2] != 0 {
			return -EINVAL
		}
		return c.setStrict()
	case 1: // SECCOMP_SET_MODE_FILTER
		return c.addFilter(a[2], a[1]&0xffffffff)
	case 2: // SECCOMP_GET_ACTION_AVAIL
		if a[1] != 0 {
			return -EINVAL
		}
		b, err := c.B.MemRead(a[2], 4)
		if err != nil {
			return -EFAULT
		}
		switch binary.LittleEndian.Uint32(b) {
		case FilterKillProcess, FilterKillThread, FilterTrap, FilterErrno, filterNotify, FilterTrace, FilterLog, FilterAllow:
			return 0
		}
		return -EOPNOTSUPP
	case 3: // SECCOMP_GET_NOTIF_SIZES
		if a[1] != 0 {
			return -EINVAL
		}
		if c.B.MemWrite(a[2], []byte{80, 0, 24, 0, 64, 0}) != nil {
			return -EFAULT
		}
		return 0
	}
	return -EINVAL
}
