package emulator

import (
	"bytes"
	"crypto/sha3"
	"crypto/sha512"
	"encoding/binary"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/suelsilva/gonidbg/internal/arm64"
	"github.com/suelsilva/gonidbg/internal/emu"
)

// A library compiled for the processor of a phone of today, on the one that has it and
// on one that does not.
func TestProcessorOfToday(t *testing.T) {
	boot := func(device *Device) *Emulator {
		e, err := New(Config{API: 34, Device: device})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { e.Close() })
		if _, err := e.LoadLibrary("testdata/processor.so"); err != nil {
			t.Fatal(err)
		}
		return e
	}
	call := func(e *Emulator, name string, args ...uint64) uint64 {
		t.Helper()
		v, err := e.CallSymbol(name, args...)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return v
	}
	e := boot(nil)
	if a, b := call(e, "capabilities", 0), call(e, "capabilities", 1); a != 0xffbfffff || b != 0x26181 {
		t.Errorf("hwcap %#x, hwcap2 %#x", a, b)
	}
	if v := call(e, "identification"); v != 0x0010101101211052 {
		t.Errorf("id_aa64isar1_el1 = %#x", v)
	}

	msg := []byte("the quick brown fox")
	block := make([]byte, 128)
	copy(block, msg)
	block[len(msg)] = 0x80
	binary.BigEndian.PutUint64(block[120:], uint64(8*len(msg)))
	state := e.Alloc(200, ProtRead|ProtWrite)
	var b []byte
	for _, v := range []uint64{0x6a09e667f3bcc908, 0xbb67ae8584caa73b, 0x3c6ef372fe94f82b, 0xa54ff53a5f1d36f1,
		0x510e527fade682d1, 0x9b05688c2b3e6c1f, 0x1f83d9abfb41bd6b, 0x5be0cd19137e2179} {
		b = binary.LittleEndian.AppendUint64(b, v)
	}
	_ = e.WriteBytes(state, b)
	call(e, "sha512_block", state, e.WriteScratch(block))
	b, _ = e.ReadBytes(state, 64)
	var got []byte
	for i := 0; i < 64; i += 8 {
		got = binary.BigEndian.AppendUint64(got, binary.LittleEndian.Uint64(b[i:]))
	}
	if want := sha512.Sum512(msg); !bytes.Equal(got, want[:]) {
		t.Errorf("SHA-512: %x, want %x", got, want)
	}

	sponge := make([]byte, 200)
	copy(sponge, msg)
	sponge[len(msg)] = 6
	sponge[135] ^= 0x80
	_ = e.WriteBytes(state, sponge)
	call(e, "keccak", state)
	got, _ = e.ReadBytes(state, 32)
	if want := sha3.Sum256(msg); !bytes.Equal(got, want[:]) {
		t.Errorf("SHA3-256: %x, want %x", got, want)
	}

	for name, want := range map[string]int32{"atomics": 0, "unwinds": 0, "jumps": 42, "signatures": 0} {
		if got := int32(call(e, name)); got != want {
			t.Errorf("%s = %d, want %d", name, got, want)
		}
	}

	var singles []byte
	for _, v := range []float32{1.5, 2.25, -3, 0.1} {
		singles = binary.LittleEndian.AppendUint32(singles, math.Float32bits(v))
	}
	call(e, "halves", e.WriteScratch(singles), 4)
	d, _ := e.be.RegRead(emu.RegD0)
	if v := math.Float64frombits(d); v != 16.328125 { // each product and each sum rounded to a half
		t.Errorf("the sum of the squares: %v", v)
	}

	// Signed return addresses are still who called.
	out := debug(t, e, "longjmp", "bt;c", func() error { _, err := e.CallSymbol("jumps"); return err })
	if n := strings.Count(out, "!jumps+0x") + strings.Count(out, "processor.so"); n < 12 {
		t.Errorf("%d callers of longjmp:\n%s", n, out)
	}

	code := e.Alloc(4096, ProtRead|ProtWrite|emu.ProtExec)
	raw := func(insns ...uint32) uint64 {
		var b []byte
		for _, i := range insns {
			b = binary.LittleEndian.AppendUint32(b, i)
		}
		_ = e.WriteBytes(code, b)
		_ = e.be.FlushCache()
		return code
	}
	back, _ := e.Sym("jumps")
	back += 8
	signed, err := e.CallFunc(raw(0xdac10020, 0xd65f03c0), back, 1) // pacia x0, x1; ret
	if err != nil || signed == back {
		t.Fatal(err)
	}
	_, _ = e.be.RegWrite(emu.RegLR, signed), e.be.RegWrite(emu.RegFP, 0)
	if got := (&Debugger{e: e}).frames(); len(got) != 1 || got[0] != back {
		t.Errorf("from a signed LR: %#x, want %#x", got, back)
	}
	// What a resolver of an IFUNC gets: both words of the features.
	if v, err := e.chooseIFunc(raw(0xf9400820, 0xd65f03c0)); err != nil || v != 0x26181 { // ldr x0, [x1, #16]; ret
		t.Errorf("hwcap2 for an IFUNC: %#x, %v", v, err)
	}

	// A processor without them stops at the first, as a real one would.
	generic, err := KnownDevice("generic")
	if err != nil {
		t.Fatal(err)
	}
	var undefined *arm64.UndefinedError
	if _, err := boot(generic).CallSymbol("atomics"); !errors.As(err, &undefined) {
		t.Errorf("on a processor without atomics: %v", err)
	}
}

// The random numbers of the processor come from where all of the emulator's do, and are the
// same again with the same seed.
func TestProcessorsRandomNumbers(t *testing.T) {
	numbers := func(seed int64) [2]uint64 {
		d, err := KnownDevice("galaxy-s25-android16")
		if err != nil {
			t.Fatal(err)
		}
		e, err := New(Config{Device: d, RandSeed: seed})
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		code := e.Alloc(4096, ProtRead|ProtWrite|emu.ProtExec)
		// mrs x0, rndr; csinv x0, x0, xzr, ne; ret
		if err := e.WriteBytes(code, []byte{0x00, 0x24, 0x3b, 0xd5, 0x00, 0x10, 0x9f, 0xda, 0xc0, 0x03, 0x5f, 0xd6}); err != nil {
			t.Fatal(err)
		}
		var n [2]uint64
		for i := range n {
			if n[i], err = e.CallFunc(code); err != nil || n[i] == 0 || n[i] == ^uint64(0) {
				t.Fatalf("%#x, %v", n[i], err)
			}
		}
		return n
	}
	a, b, c := numbers(7), numbers(7), numbers(8)
	if a != b || a == c || a[0] == a[1] {
		t.Errorf("%#x, %#x and with another seed %#x", a, b, c)
	}
}
