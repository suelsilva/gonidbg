package dvm

import (
	"math"
)

// Random is the payload of a java.util.Random.
type Random struct {
	seed  int64
	next  float64 // of nextGaussian, which makes two at once
	ready bool
}

func (*Random) javaKind() string       { return "Random" }
func (r *Random) cloneWith(cloner) any { c := *r; return &c }

func (r *Random) setSeed(seed int64) {
	*r = Random{seed: (seed ^ 0x5DEECE66D) & (1<<48 - 1)}
}

func (r *Random) bits(n int) int32 {
	r.seed = (r.seed*0x5DEECE66D + 0xB) & (1<<48 - 1)
	return int32(r.seed >> (48 - n))
}

func (r *Random) long() int64     { return int64(r.bits(32))<<32 + int64(r.bits(32)) }
func (r *Random) double() float64 { return float64(int64(r.bits(26))<<27+int64(r.bits(27))) * 0x1p-53 }
func (r *Random) float() float32  { return float32(r.bits(24)) / (1 << 24) }

func (r *Random) intn(n int32) int32 {
	v := r.bits(31)
	if n&-n == n {
		return int32(int64(n) * int64(v) >> 31)
	}
	for u := v; ; u = r.bits(31) {
		if v = u % n; u-v+(n-1) >= 0 {
			return v
		}
	}
}

func (r *Random) fill(b []byte) {
	for i := 0; i < len(b); {
		for v, n := r.bits(32), min(len(b)-i, 4); n > 0; n-- {
			b[i] = byte(v)
			v >>= 8
			i++
		}
	}
}

func (r *Random) gaussian() float64 {
	if r.ready {
		r.ready = false
		return r.next
	}
	for {
		a, b := 2*r.double()-1, 2*r.double()-1
		if s := float64(a*a) + float64(b*b); s < 1 && s != 0 {
			m := math.Sqrt(-2 * jLog(s) / s)
			r.next, r.ready = b*m, true
			return a * m
		}
	}
}

// boundedInt and the rest are what RandomGenerator does with a range.
func (r *Random) boundedInt(from, to int32) int32 {
	v := r.bits(32)
	n, m := to-from, to-from-1
	switch {
	case n&m == 0:
		return v&m + from
	case n > 0:
		for u := int32(uint32(v) >> 1); ; u = int32(uint32(r.bits(32)) >> 1) {
			if v = u % n; u+m-v >= 0 {
				return v + from
			}
		}
	}
	for v < from || v >= to {
		v = r.bits(32)
	}
	return v
}

func (r *Random) boundedLong(from, to int64) int64 {
	v := r.long()
	n, m := to-from, to-from-1
	switch {
	case n&m == 0:
		return v&m + from
	case n > 0:
		for u := int64(uint64(v) >> 1); ; u = int64(uint64(r.long()) >> 1) {
			if v = u % n; u+m-v >= 0 {
				return v + from
			}
		}
	}
	for v < from || v >= to {
		v = r.long()
	}
	return v
}

// random is what fills bytes from the java.util.Random, or SecureRandom, at argument i.
func (c *call) random(i int) func([]byte) {
	o := c.obj(i)
	if o == nil {
		c.null = true
		return nil
	}
	if r, ok := o.Value.(*Random); ok {
		return r.fill
	}
	if c.vm.host.Random == nil {
		c.unknown = true
	}
	return c.vm.host.Random
}

func init() {
	const cls = "java/util/Random"
	self := func(c *call) *Random { return c.recv.Value.(*Random) }
	defineStatic(cls, map[string]javaFunc{
		"<init>()V": func(c *call) any {
			if c.vm.host.Random == nil {
				c.unknown = true
				return nil
			}
			var b [8]byte
			c.vm.host.Random(b[:])
			r := &Random{}
			r.setSeed(int64(leUint64(b[:])))
			return r
		},
		"<init>(J)V": func(c *call) any { r := &Random{}; r.setSeed(c.long(0)); return r },
	})
	const bad = "java/lang/IllegalArgumentException"
	define("Random", map[string]javaFunc{
		"setSeed(J)V":     func(c *call) any { self(c).setSeed(c.long(0)); return nil },
		"nextInt()I":      func(c *call) any { return self(c).bits(32) },
		"nextLong()J":     func(c *call) any { return self(c).long() },
		"nextBoolean()Z":  func(c *call) any { return self(c).bits(1) != 0 },
		"nextFloat()F":    func(c *call) any { return self(c).float() },
		"nextDouble()D":   func(c *call) any { return self(c).double() },
		"nextGaussian()D": func(c *call) any { return self(c).gaussian() },
		"nextBytes([B)V":  func(c *call) any { self(c).fill(c.bytes(0)); return nil },
		"nextInt(I)I": func(c *call) any {
			if n := c.args.GetIntArg(0); n > 0 {
				return self(c).intn(n)
			}
			if c.vm.modern() {
				return c.throwf(bad, "bound must be positive")
			}
			return c.throwf(bad, "n <= 0: %d", c.int(0))
		},
		"nextInt(II)I": func(c *call) any {
			from, to := c.args.GetIntArg(0), c.args.GetIntArg(1)
			if from >= to {
				return c.throwf(bad, "bound must be greater than origin")
			}
			return self(c).boundedInt(from, to)
		},
		"nextLong(J)J": func(c *call) any {
			if c.long(0) <= 0 {
				return c.throwf(bad, "bound must be positive")
			}
			return self(c).boundedLong(0, c.long(0))
		},
		"nextLong(JJ)J": func(c *call) any {
			if c.long(0) >= c.long(1) {
				return c.throwf(bad, "bound must be greater than origin")
			}
			return self(c).boundedLong(c.long(0), c.long(1))
		},
		"nextDouble(D)D": func(c *call) any {
			to := c.double(0)
			if !(to > 0 && to < math.Inf(1)) {
				return c.throwf(bad, "bound must be finite and positive")
			}
			v := self(c).double() * to
			if v >= to {
				v = math.Nextafter(to, 0)
			}
			return v
		},
		"nextDouble(DD)D": func(c *call) any {
			from, to := c.double(0), c.double(1)
			if !(from < to && to-from < math.Inf(1)) {
				return c.throwf(bad, "bound must be greater than origin")
			}
			v := float64(self(c).double()*(to-from)) + from
			if v >= to {
				v = math.Nextafter(to, math.Inf(-1))
			}
			return v
		},
		"nextFloat(F)F": func(c *call) any {
			to := c.float(0)
			if !(to > 0 && to < float32(math.Inf(1))) {
				return c.throwf(bad, "bound must be finite and positive")
			}
			v := self(c).float() * to
			if v >= to {
				v = math.Nextafter32(to, 0)
			}
			return v
		},
		"nextFloat(FF)F": func(c *call) any {
			from, to := c.float(0), c.float(1)
			if !(from < to && to-from < float32(math.Inf(1))) {
				return c.throwf(bad, "bound must be greater than origin")
			}
			v := float32(self(c).float()*(to-from)) + from
			if v >= to {
				v = math.Nextafter32(to, float32(math.Inf(-1)))
			}
			return v
		},
	})
}
