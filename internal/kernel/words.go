package kernel

import (
	"encoding/binary"
	"time"
)

// Most structures of the system call interface are made of longs and pointers, and
// have the same fields in the same order in 32 and in 64 bits. Reading and writing
// them word by word serves both.

// word is the size of a long, and of a pointer.
func (c *Context) word() uint64 {
	if c.Arm32 {
		return 4
	}
	return 8
}

// words reads n longs, without sign.
func (c *Context) words(at, n uint64) ([]uint64, bool) {
	size := c.word()
	b, err := c.B.MemRead(at, n*size)
	if err != nil {
		return nil, false
	}
	out := make([]uint64, n)
	for i := range out {
		if size == 4 {
			out[i] = uint64(binary.LittleEndian.Uint32(b[i*4:]))
		} else {
			out[i] = binary.LittleEndian.Uint64(b[i*8:])
		}
	}
	return out, true
}

// signed is a long as a number.
func (c *Context) signed(v uint64) int64 {
	if c.Arm32 {
		return int64(int32(v))
	}
	return int64(v)
}

func (c *Context) appendWords(b []byte, vs ...uint64) []byte {
	for _, v := range vs {
		if c.Arm32 {
			b = binary.LittleEndian.AppendUint32(b, uint32(v))
		} else {
			b = binary.LittleEndian.AppendUint64(b, v)
		}
	}
	return b
}

// putWords writes longs. It returns 0 or -EFAULT.
func (c *Context) putWords(at uint64, vs ...uint64) int64 {
	if c.B.MemWrite(at, c.appendWords(nil, vs...)) != nil {
		return -EFAULT
	}
	return 0
}

// spec is a time as a struct timespec has it.
func spec(d time.Duration) (sec, nsec uint64) {
	return uint64(d / time.Second), uint64(d % time.Second)
}

// timespecOf reads the two longs of a relative struct timespec; an invalid one is no
// time at all.
func (c *Context) timespecOf(w []uint64) time.Duration {
	sec, nsec := c.signed(w[0]), c.signed(w[1])
	if sec < 0 || nsec < 0 || nsec >= int64(time.Second) {
		return 0
	}
	const maxSec = 1 << 32 // stay clear of overflow
	return time.Duration(min(sec, maxSec))*time.Second + time.Duration(nsec)
}

func (c *Context) timespec(at uint64) time.Duration {
	w, ok := c.words(at, 2)
	if !ok {
		return 0
	}
	return c.timespecOf(w)
}
