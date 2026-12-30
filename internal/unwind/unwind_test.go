package unwind

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
	"time"
)

// memory is one block at an address: outside it nothing can be read.
func memory(base uint64, b []byte) Reader {
	return func(at, n uint64) ([]byte, error) {
		if at < base || n > uint64(len(b)) || at-base > uint64(len(b))-n {
			return nil, errors.New("not mapped")
		}
		return b[at-base : at-base+n : at-base+n], nil
	}
}

// Whatever a library has for tables, it neither ends the program nor keeps it for long.
func FuzzTables(f *testing.F) {
	const base = 0x10000
	f.Add([]byte("\x01\x1b\x03\x3b\x14\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00\x18\x00\x00\x00"), uint64(8), uint64(base))
	f.Add([]byte("\xf0\xff\xff\x7f\xb0\xac\x1f\x80"), uint64(4), uint64(base+4))
	// More functions than there are numbers, for whom looks in the middle of them.
	f.Add([]byte("\x01\x1b\x04\x3b\x14\x00\x00\x00\xff\xff\xff\xff\xff\xff\xff\xff\x18\x00\x00\x00"), ^uint64(0), ^uint64(0)-8)
	f.Fuzz(func(t *testing.T, b []byte, word, pc uint64) {
		begin := time.Now()
		read := memory(base, b)
		for _, w := range []uint64{4, 8} {
			s := State{Entered: word&1 != 0}
			s.R[PC], s.R[SP] = pc, base
			_ = DWARF(read, base, w, &s, func(p uint64) uint64 { return p })
			// And with the entry found, whatever it says.
			if e, err := parse(read, base); err == nil {
				var r row
				_ = e.run(e.begin, e.beginEnd, &r, &row{}, pc)
				_ = e.run(e.middle, e.middleEnd, &r, &row{}, pc)
			}
			_, _ = evaluate(read, b, &s.R, nil)
		}
		s := State{}
		s.R[PC], s.R[SP] = pc, base
		_ = EHABI(read, base, word, &s)
		s.R[SP] = base
		_ = s.execute(read, b)
		if d := time.Since(begin); d > time.Second {
			t.Errorf("%v for %d bytes", d, len(b))
		}
	})
}

// An expression, an entry or a number that says that it is enormous.
func TestEnormousTables(t *testing.T) {
	const base = 0x10000
	huge := []byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x10} // 1<<60
	run := func(name string, code []byte) {
		t.Helper()
		begin := time.Now()
		e := &entry{codeAlign: 1, dataAlign: 1}
		var r row
		if err := e.run(cursor{read: memory(base, code), at: base}, base+uint64(len(code)), &r, &row{}, 1<<40); err == nil {
			t.Errorf("%s: it makes sense", name)
		}
		if d := time.Since(begin); d > time.Second {
			t.Errorf("%s: %v", name, d)
		}
	}
	run("an expression", append([]byte{0x0f}, huge...))
	run("states", bytes.Repeat([]byte{0x0a}, 1<<16))
	run("instructions", make([]byte, 1<<20))
	run("a number", append([]byte{0x0e}, bytes.Repeat([]byte{0xff}, 1<<20)...))
}

// The instructions of the ARM EHABI, section 10.3, one by one. The stack has at each address
// that address plus 0x100000.
func TestEHABIInstructions(t *testing.T) {
	const sp = 0x20000
	read := func(at, n uint64) ([]byte, error) {
		return binary.LittleEndian.AppendUint32(nil, uint32(at+0x100000)), nil
	}
	word := func(n uint64) uint64 { return sp + 4*n + 0x100000 }
	for _, tc := range []struct {
		name string
		code []byte
		sp   uint64
		regs map[int]uint64
	}{
		{"vsp += 4", []byte{0x00}, sp + 4, nil},
		{"vsp += 256", []byte{0x3f}, sp + 256, nil},
		{"vsp -= 4", []byte{0x40}, sp - 4, nil},
		{"vsp -= 256", []byte{0x7f}, sp - 256, nil},
		{"both", []byte{0x02, 0x41}, sp + 4, nil},
		{"pop {r4, r15}", []byte{0x88, 0x01}, sp + 8, map[int]uint64{4: word(0), PC: word(1)}},
		{"pop {r11, r14}", []byte{0x84, 0x80}, sp + 8, map[int]uint64{11: word(0), LR: word(1), PC: word(1)}},
		{"pop {r12, r13}", []byte{0x83, 0x00}, word(1), map[int]uint64{12: word(0)}},
		{"vsp = r7", []byte{0x97}, 0x7000, nil},
		{"pop {r4}", []byte{0xa0}, sp + 4, map[int]uint64{4: word(0)}},
		{"pop {r4-r11}", []byte{0xa7}, sp + 32, map[int]uint64{4: word(0), 5: word(1), 6: word(2), 7: word(3), 8: word(4), 9: word(5), 10: word(6), 11: word(7)}},
		{"pop {r4, r14}", []byte{0xa8}, sp + 8, map[int]uint64{4: word(0), LR: word(1), PC: word(1)}},
		{"pop {r4-r11, r14}", []byte{0xaf}, sp + 36, map[int]uint64{4: word(0), 5: word(1), 6: word(2), 7: word(3), 8: word(4), 9: word(5), 10: word(6), 11: word(7), LR: word(8), PC: word(8)}},
		{"finish", []byte{0x00, 0xb0, 0x3f}, sp + 4, nil},
		{"pop {r0, r3}", []byte{0xb1, 0x09}, sp + 8, map[int]uint64{0: word(0), 3: word(1)}},
		{"vsp += 0x204", []byte{0xb2, 0x00}, sp + 0x204, nil},
		{"vsp += 0x204 + 0x81<<2", []byte{0xb2, 0x81, 0x01}, sp + 0x204 + 0x204, nil},
		{"pop {d8-d10} of FSTMFDX", []byte{0xb3, 0x82}, sp + 28, nil},
		{"pop {d8} of FSTMFDX", []byte{0xb8}, sp + 12, nil},
		{"pop {d8-d15} of FSTMFDX", []byte{0xbf}, sp + 68, nil},
		{"pop {d16-d18}", []byte{0xc8, 0x02}, sp + 24, nil},
		{"pop {d0-d15}", []byte{0xc9, 0x0f}, sp + 128, nil},
		{"pop {d8}", []byte{0xd0}, sp + 8, nil},
		{"pop {d8-d15}", []byte{0xd7}, sp + 64, nil},
	} {
		var s State
		for i := range s.R {
			s.R[i] = uint64(i) * 0x1000
		}
		s.R[SP] = sp
		want := s
		if err := s.execute(read, tc.code); err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		want.R[SP], want.R[PC] = tc.sp, want.R[LR]
		for i, v := range tc.regs {
			want.R[i] = v
		}
		if s.R != want.R {
			t.Errorf("%s: %#x, want %#x", tc.name, s.R, want.R)
		}
	}
	for name, code := range map[string][]byte{"refuse to unwind": {0x80, 0x00}, "vsp = r13": {0x9d}, "vsp = r15": {0x9f}, "0xb1 0x00": {0xb1, 0x00}, "0xb1 0x10": {0xb1, 0x10}, "0xc0": {0xc0}, "0xca": {0xca}, "0xd8": {0xd8}, "0xff": {0xff}} {
		var s State
		if err := s.execute(read, code); err == nil {
			t.Errorf("%s makes sense", name)
		}
	}
}

// The operations of DWARF 5, section 2.5.1, that unwind tables may have.
func TestExpressions(t *testing.T) {
	const base = 0x4000
	read := memory(base, []byte{1, 2, 3, 4, 5, 6, 7, 0x88, 9, 10, 11, 12, 13, 14, 15, 16})
	var regs [33]uint64
	for i := range regs {
		regs[i] = uint64(i) * 0x100
	}
	for _, tc := range []struct {
		name string
		code []byte
		want uint64
	}{
		{"lit31", []byte{0x4f}, 31}, {"lit0", []byte{0x30}, 0},
		{"breg7 -8", []byte{0x77, 0x78}, 0x700 - 8}, {"breg31 +200", []byte{0x8f, 0xc8, 0x01}, 0x1f00 + 200}, {"bregx 5", []byte{0x92, 0x05, 0x01}, 0x501},
		{"const1u", []byte{0x08, 0xff}, 255}, {"const1s", []byte{0x09, 0xff}, ^uint64(0)}, {"const2u", []byte{0x0a, 0xfe, 0xff}, 0xfffe}, {"const2s", []byte{0x0b, 0xfe, 0xff}, ^uint64(1)},
		{"const4u", []byte{0x0c, 1, 0, 0, 0x80}, 0x80000001}, {"const4s", []byte{0x0d, 1, 0, 0, 0x80}, 0xffffffff80000001}, {"const8u", []byte{0x0e, 1, 2, 3, 4, 5, 6, 7, 8}, 0x0807060504030201},
		{"constu", []byte{0x10, 0x80, 0x02}, 256}, {"consts", []byte{0x11, 0x7f}, ^uint64(0)},
		{"deref", []byte{0x0a, 0x00, 0x40, 0x06}, 0x8807060504030201}, {"deref_size 2", []byte{0x0a, 0x02, 0x40, 0x94, 2}, 0x0403},
		{"dup plus", []byte{0x33, 0x12, 0x22}, 6}, {"over minus", []byte{0x35, 0x32, 0x14, 0x1c}, ^uint64(2)}, {"pick 2", []byte{0x31, 0x32, 0x33, 0x15, 2}, 1},
		{"drop", []byte{0x31, 0x32, 0x13}, 1}, {"swap minus", []byte{0x35, 0x32, 0x16, 0x1c}, ^uint64(2)},
		{"abs", []byte{0x09, 0xfd, 0x19}, 3}, {"neg", []byte{0x33, 0x1f}, ^uint64(2)}, {"not", []byte{0x33, 0x20}, ^uint64(3)},
		{"and", []byte{0x36, 0x33, 0x1a}, 2}, {"or", []byte{0x36, 0x33, 0x21}, 7}, {"xor", []byte{0x36, 0x33, 0x27}, 5},
		{"div", []byte{0x09, 0xf9, 0x32, 0x1b}, ^uint64(2)}, {"mod", []byte{0x37, 0x33, 0x1d}, 1}, {"mul", []byte{0x37, 0x33, 0x1e}, 21},
		{"plus_uconst", []byte{0x37, 0x23, 0x80, 0x01}, 135}, {"shl", []byte{0x37, 0x33, 0x24}, 56}, {"shr", []byte{0x09, 0xf8, 0x31, 0x25}, 0x7ffffffffffffffc}, {"shra", []byte{0x09, 0xf8, 0x31, 0x26}, ^uint64(3)},
		{"eq", []byte{0x33, 0x33, 0x29}, 1}, {"ge", []byte{0x33, 0x33, 0x2a}, 1}, {"gt", []byte{0x33, 0x33, 0x2b}, 0}, {"le", []byte{0x33, 0x33, 0x2c}, 1}, {"lt", []byte{0x09, 0xff, 0x33, 0x2d}, 1}, {"ne", []byte{0x33, 0x33, 0x2e}, 0},
		{"skip", []byte{0x31, 0x2f, 1, 0, 0x32}, 1}, {"bra", []byte{0x31, 0x31, 0x28, 1, 0, 0x32}, 1}, {"bra not taken", []byte{0x31, 0x30, 0x28, 1, 0, 0x32}, 2}, {"nop", []byte{0x35, 0x96}, 5},
	} {
		if got, err := evaluate(read, tc.code, &regs, nil); err != nil || got != tc.want {
			t.Errorf("%s: %#x, %v, want %#x", tc.name, got, err, tc.want)
		}
	}
	first := uint64(7)
	if got, err := evaluate(read, []byte{0x31, 0x22}, &regs, &first); err != nil || got != 8 {
		t.Errorf("with something on the stack: %d, %v", got, err)
	}
	for name, code := range map[string][]byte{"nothing": {}, "plus of nothing": {0x22}, "pick too far": {0x31, 0x15, 4}, "divides by zero": {0x31, 0x30, 0x1b}, "for ever": {0x2f, 0xfd, 0xff}, "unknown": {0xf0}, "half of a number": {0x0c, 1}, "nowhere": {0x31, 0x06}} {
		if got, err := evaluate(read, code, &regs, nil); err == nil {
			t.Errorf("%s: %#x", name, got)
		}
	}
}
