package dvm

import (
	"fmt"
	"math/big"
)

// java.math.BigInteger: its payload is a *big.Int, which nothing changes after it is
// made.

// maxBigBits is where calculations are left to the handler instead of taking all the
// memory there is.
const maxBigBits = 1 << 20

func (vm *VM) bigInteger(x *big.Int) *Object {
	if x == nil {
		return nil
	}
	return vm.object("java/math/BigInteger", x)
}

// bigBytes is BigInteger.toByteArray: two's complement, as short as it can be.
func bigBytes(x *big.Int) []byte {
	if x.Sign() >= 0 {
		return x.FillBytes(make([]byte, x.BitLen()/8+1))
	}
	n := new(big.Int).Not(x).BitLen()/8 + 1
	return new(big.Int).Add(x, new(big.Int).Lsh(big.NewInt(1), uint(8*n))).FillBytes(make([]byte, n))
}

func bigFromBytes(b []byte) *big.Int {
	x := new(big.Int).SetBytes(b)
	if len(b) > 0 && b[0] >= 0x80 {
		x.Sub(x, new(big.Int).Lsh(big.NewInt(1), uint(8*len(b))))
	}
	return x
}

// bigHash is hashCode as Android 6 has it. A PC's multiplies by 31, from the other end.
func bigHash(x *big.Int) int32 {
	var h int32
	b := new(big.Int).Abs(x).Bytes()
	for len(b) > 0 {
		from := max(len(b)-4, 0)
		var word int32
		for _, v := range b[from:] {
			word = word<<8 | int32(v)
		}
		h, b = h*33+word, b[:from]
	}
	return h * int32(x.Sign())
}

func (c *call) big(i int) *big.Int {
	o := c.obj(i)
	if o == nil {
		c.null = true
		return new(big.Int)
	}
	x, ok := o.Value.(*big.Int)
	if !ok {
		c.unknown = true
		return new(big.Int)
	}
	return x
}

func init() {
	const (
		S = "Ljava/lang/String;"
		B = "Ljava/math/BigInteger;"
	)
	parse := func(c *call, s string, radix int) any {
		if c.threw() {
			return nil
		}
		x, ok := new(big.Int).SetString(s, max(min(radix, 36), 2))
		if !ok || radix < 2 || radix > 36 {
			c.vm.Throw("java/lang/NumberFormatException", fmt.Sprintf("Invalid BigInteger: %s", s))
			return nil
		}
		return x
	}
	statics["java/math/BigInteger-><init>("+S+")V"] = func(c *call) any { return parse(c, c.str(0), 10) }
	statics["java/math/BigInteger-><init>("+S+"I)V"] = func(c *call) any { return parse(c, c.str(0), c.int(1)) }
	statics["java/math/BigInteger-><init>([B)V"] = func(c *call) any {
		b := c.bytes(0)
		if !c.threw() && len(b) == 0 {
			c.vm.Throw("java/lang/NumberFormatException", "value.length == 0")
		}
		return bigFromBytes(b)
	}
	statics["java/math/BigInteger-><init>(I[B)V"] = func(c *call) any {
		x, sign := new(big.Int).SetBytes(c.bytes(1)), c.int(0)
		switch {
		case c.threw():
		case sign < -1 || sign > 1:
			c.vm.Throw("java/lang/NumberFormatException", fmt.Sprintf("Invalid signum: %d", sign))
		case sign == 0 && x.Sign() != 0:
			c.vm.Throw("java/lang/NumberFormatException", "signum-magnitude mismatch")
		case sign < 0:
			x.Neg(x)
		}
		return x
	}
	statics["java/math/BigInteger->valueOf(J)"+B] = func(c *call) any { return c.vm.bigInteger(big.NewInt(c.args.GetLongArg(0))) }

	self := func(c *call) *big.Int { return c.recv.Value.(*big.Int) }
	// binary is an operation on another number. fail is why it cannot be made.
	binary := func(op func(z, x, y *big.Int) *big.Int, fail func(y *big.Int) string) javaFunc {
		return func(c *call) any {
			x, y := self(c), c.big(0)
			if c.threw() {
				return nil
			}
			if why := fail(y); why != "" {
				c.vm.Throw("java/lang/ArithmeticException", why)
				return nil
			}
			return c.vm.bigInteger(op(new(big.Int), x, y))
		}
	}
	always := func(*big.Int) string { return "" }
	divisor := func(y *big.Int) string {
		if y.Sign() == 0 {
			return "divide by zero"
		}
		return ""
	}
	modulus := func(y *big.Int) string {
		if y.Sign() <= 0 {
			return "m.signum() <= 0"
		}
		return ""
	}
	shift := func(c *call, n int) any {
		if x := self(c); n >= 0 {
			if c.unknown = x.BitLen()+n > maxBigBits; !c.unknown {
				return c.vm.bigInteger(new(big.Int).Lsh(x, uint(n)))
			}
		} else {
			return c.vm.bigInteger(new(big.Int).Rsh(x, uint(-n)))
		}
		return nil
	}
	low := func(c *call) int64 { // the last 64 bits, as two's complement
		x := new(big.Int).And(self(c), new(big.Int).SetUint64(1<<64-1))
		return int64(x.Uint64())
	}
	define("BigInteger", map[string]javaFunc{
		"add(" + B + ")" + B:       binary((*big.Int).Add, always),
		"subtract(" + B + ")" + B:  binary((*big.Int).Sub, always),
		"multiply(" + B + ")" + B:  binary((*big.Int).Mul, always),
		"and(" + B + ")" + B:       binary((*big.Int).And, always),
		"or(" + B + ")" + B:        binary((*big.Int).Or, always),
		"xor(" + B + ")" + B:       binary((*big.Int).Xor, always),
		"divide(" + B + ")" + B:    binary((*big.Int).Quo, divisor),
		"remainder(" + B + ")" + B: binary((*big.Int).Rem, divisor),
		"mod(" + B + ")" + B:       binary((*big.Int).Mod, modulus),
		"gcd(" + B + ")" + B: binary(func(z, x, y *big.Int) *big.Int {
			return z.GCD(nil, nil, new(big.Int).Abs(x), new(big.Int).Abs(y))
		}, always),
		"modInverse(" + B + ")" + B: func(c *call) any {
			m := c.big(0)
			if c.threw() {
				return nil
			}
			if m.Sign() <= 0 {
				c.vm.Throw("java/lang/ArithmeticException", "modulus not positive")
				return nil
			}
			z := new(big.Int).ModInverse(self(c), m)
			if z == nil {
				c.vm.Throw("java/lang/ArithmeticException", "BigInteger not invertible.")
				return nil
			}
			return c.vm.bigInteger(z.Mod(z, m))
		},
		"modPow(" + B + B + ")" + B: func(c *call) any {
			e, m := c.big(0), c.big(1)
			if c.threw() {
				return nil
			}
			if m.Sign() <= 0 {
				c.vm.Throw("java/lang/ArithmeticException", "modulus.signum() <= 0")
				return nil
			}
			z := new(big.Int).Exp(new(big.Int).Mod(self(c), m), e, m)
			if z == nil {
				c.vm.Throw("java/lang/ArithmeticException", "BigInteger not invertible.")
				return nil
			}
			return c.vm.bigInteger(z.Mod(z, m))
		},
		"pow(I)" + B: func(c *call) any {
			n := c.int(0)
			if n < 0 {
				c.vm.Throw("java/lang/ArithmeticException", fmt.Sprintf("exp < 0: %d", n))
				return nil
			}
			if c.unknown = self(c).BitLen() > 1 && self(c).BitLen() > maxBigBits/max(n, 1); c.unknown {
				return nil
			}
			return c.vm.bigInteger(new(big.Int).Exp(self(c), big.NewInt(int64(n)), nil))
		},
		"negate()" + B:      func(c *call) any { return c.vm.bigInteger(new(big.Int).Neg(self(c))) },
		"abs()" + B:         func(c *call) any { return c.vm.bigInteger(new(big.Int).Abs(self(c))) },
		"shiftLeft(I)" + B:  func(c *call) any { return shift(c, c.int(0)) },
		"shiftRight(I)" + B: func(c *call) any { return shift(c, -c.int(0)) },
		"testBit(I)Z": func(c *call) any {
			n := c.int(0)
			if n < 0 {
				c.vm.Throw("java/lang/ArithmeticException", fmt.Sprintf("n < 0: %d", n))
				return nil
			}
			return self(c).Bit(n) != 0
		},
		"bitLength()I": func(c *call) any {
			if x := self(c); x.Sign() < 0 {
				return int32(new(big.Int).Not(x).BitLen())
			}
			return int32(self(c).BitLen())
		},
		"signum()I":             func(c *call) any { return int32(self(c).Sign()) },
		"compareTo(" + B + ")I": func(c *call) any { return int32(self(c).Cmp(c.big(0))) },
		"toByteArray()[B":       func(c *call) any { return c.vm.byteArray(bigBytes(self(c))) },
		"toString(I)" + S: func(c *call) any {
			radix := c.int(0)
			if radix < 2 || radix > 36 {
				radix = 10
			}
			return c.vm.str(self(c).Text(radix))
		},
		"intValue()I":  func(c *call) any { return int32(low(c)) },
		"longValue()J": func(c *call) any { return low(c) },
	})
}
