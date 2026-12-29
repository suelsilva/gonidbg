package emulator

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/sisi0318/gonidbg/internal/emu"
)

// bootDevice loads testdata/device.so, whose functions each check one behaviour.
func bootDevice(t *testing.T, mod func(*Config)) *Emulator {
	t.Helper()
	return bootWith(t, "interp", func(c *Config) {
		c.SOPath = deviceLibs[0]
		if mod != nil {
			mod(c)
		}
	})
}

// The same source for both kinds of code.
var deviceLibs = []string{"testdata/device.so", "testdata/device-arm32.so"}

func onBothABIs(t *testing.T, fn func(t *testing.T, boot func(*testing.T, func(*Config)) *Emulator)) {
	t.Helper()
	for i, name := range []string{arm64ABI.name, arm32ABI.name} {
		t.Run(name, func(t *testing.T) {
			fn(t, func(t *testing.T, mod func(*Config)) *Emulator {
				return bootDevice(t, func(c *Config) {
					c.SOPath = deviceLibs[i]
					if mod != nil {
						mod(c)
					}
				})
			})
		})
	}
}

func callInt(t *testing.T, e *Emulator, name string, args ...uint64) int32 {
	t.Helper()
	r, err := e.CallSymbol(name, args...)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return int32(r)
}

func TestDeviceAnswers(t *testing.T) { onBothABIs(t, testDeviceAnswers) }

func testDeviceAnswers(t *testing.T, boot func(*testing.T, func(*Config)) *Emulator) {
	for _, tc := range []struct {
		fn   string
		args []uint64
		want int32
	}{
		{"sig_action_old", nil, 1},
		{"sig_raise", nil, 10*1000 + 100 - 6}, // SIGUSR1, SI_TKILL
		{"sig_kill", nil, 12*1000 + 100},      // SIGUSR2, SI_USER
		{"sig_inline", nil, 10*1000 + 100},
		{"sig_blocked", nil, 1},
		{"sig_ignore", nil, 0},
		{"sig_errors", nil, 1},
		{"sig_altstack", nil, 1},
		{"sig_keeps_state", []uint64{0x10}, 1},
		{"sig_nesting", []uint64{0}, 31},
		{"sig_nesting", []uint64{0x40000000}, 33}, // SA_NODEFER
		{"sig_resethand", nil, 1},
		{"sig_thread", nil, 1},
		{"trap_skip", nil, 77},
		{"ill_skip", nil, 77},
		{"sig_told", []uint64{0x10}, 1},
		{"sig_changes", []uint64{0x10}, 1},
		{"segv_longjmp", []uint64{0x10}, 0x10},
		{"segv_skip", []uint64{0x18}, 77},
		{"thread_name", nil, 1},
		{"prctl_unknown", nil, 1},
		{"poll_pipe", nil, 1},
		{"select_pipe", nil, 1},
		{"epoll_pipe", nil, 1},
		{"poll_threads", []uint64{0}, 1},
		{"poll_threads", []uint64{1}, 1},
		{"poll_thread_timeout", nil, 5},
		{"ioctl_honest", nil, 1},
		{"devices", nil, 1},
		{"cores", nil, 8},
		{"clock_seconds", []uint64{99}, -22},
		{"modules", []uint64{1}, 142},
		{"cpp_catch", []uint64{1}, 0},
		{"cpp_catch", []uint64{21}, 42},
	} {
		t.Run(tc.fn, func(t *testing.T) {
			e := boot(t, nil)
			e.kctx.SetSigMask(0) // an application of Android 14 has some blocked
			for range 2 {        // and it leaves nothing behind
				if got := callInt(t, e, tc.fn, tc.args...); got != tc.want {
					t.Fatalf("%s%v = %d, want %d", tc.fn, tc.args, got, tc.want)
				}
			}
			if n := len(e.sigFrames); n > 1 {
				t.Errorf("%d signal frames left", n)
			}
		})
	}
}

func TestDefaultSignalEndsProcess(t *testing.T) { onBothABIs(t, testDefaultSignalEndsProcess) }

func testDefaultSignalEndsProcess(t *testing.T, boot func(*testing.T, func(*Config)) *Emulator) {
	e := boot(t, nil)
	_, _ = e.CallSymbol("sig_default")
	if !e.kctx.Exited || e.kctx.ExitCode != 128+15 {
		t.Fatalf("exited=%v code=%d, want SIGTERM's 143", e.kctx.Exited, e.kctx.ExitCode)
	}
}

func TestUnhandledFaultIsStillAnError(t *testing.T) { onBothABIs(t, testUnhandledFaultIsStillAnError) }

func testUnhandledFaultIsStillAnError(t *testing.T, boot func(*testing.T, func(*Config)) *Emulator) {
	e := boot(t, nil)
	if _, err := e.CallSymbol("strlen", 0x10); err == nil {
		t.Fatal("a fault with no handler must fail the call")
	}
}

func TestSignalStateIsPartOfSnapshot(t *testing.T) { onBothABIs(t, testSignalStateIsPartOfSnapshot) }

func testSignalStateIsPartOfSnapshot(t *testing.T, boot func(*testing.T, func(*Config)) *Emulator) {
	e := boot(t, nil)
	snap, err := e.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	callInt(t, e, "sig_raise")
	if err := e.Restore(snap); err != nil {
		t.Fatal(err)
	}
	if a, ok := e.kctx.FaultAction(10); ok {
		t.Fatalf("handler %#x survived Restore", a.Handler)
	}
}

func TestSignalKeepsFloatRegisters(t *testing.T) {
	e := bootDevice(t, nil)
	var got float64
	at, ok := e.syms["sig_keeps_fp"]
	if !ok {
		t.Fatal("sig_keeps_fp not found")
	}
	if err := e.be.RegWrite(emu.RegD0, math.Float64bits(16)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.CallFunc(at); err != nil {
		t.Fatal(err)
	}
	bits, _ := e.be.RegRead(emu.RegD0)
	if got = math.Float64frombits(bits); got != 52 {
		t.Fatalf("got %v, want 16*3+4", got)
	}
}

func TestHookReadsFloats(t *testing.T) {
	e := bootDevice(t, nil)
	var a float32
	var b float64
	if _, err := e.HookSymbol("add_f", func(h *Hook) {
		a, b = math.Float32frombits(uint32(h.FReg(0))), math.Float64frombits(h.FReg(1))
		h.SetFReg(1, math.Float64bits(2))
	}); err != nil {
		t.Fatal(err)
	}
	_ = e.be.RegWrite(emu.RegD0, uint64(math.Float32bits(1.5)))
	_ = e.be.RegWrite(emu.RegD0+1, math.Float64bits(-0.25))
	if _, err := e.CallSymbol("add_f"); err != nil {
		t.Fatal(err)
	}
	r, _ := e.be.RegRead(emu.RegD0)
	if got := math.Float32frombits(uint32(r)); a != 1.5 || b != -0.25 || got != 3.5 {
		t.Fatalf("hook saw %v, %v and the call returned %v; want 1.5, -0.25, 3.5", a, b, got)
	}
}

func TestClocks(t *testing.T) { onBothABIs(t, testClocks) }

func testClocks(t *testing.T, boot func(*testing.T, func(*Config)) *Emulator) {
	e := boot(t, func(c *Config) { c.Epoch = 1700000000; c.Uptime = 500 * time.Second })
	for id, want := range map[uint64]int32{0: 1700000000, 5: 1700000000, 1: 500, 4: 500, 6: 500, 7: 500, 2: 0, 3: 0} {
		if got := callInt(t, e, "clock_seconds", id); got != want {
			t.Errorf("clock %d = %d s, want %d", id, got, want)
		}
	}
	// With a pinned clock a wait takes the time it was given, by the same clock.
	if got := callInt(t, e, "cond_timedwait_ms"); got != 110 {
		t.Errorf("pthread_cond_timedwait = %d, want ETIMEDOUT, not before the deadline", got)
	}
	for clock := range uint64(2) {
		if got := callInt(t, e, "futex_deadline_ms", clock); got != 40 {
			t.Errorf("futex wait on clock %d took %d ms, want 40", clock, got)
		}
	}
	up, err := e.fs.Read("/proc/uptime")
	if err != nil || string(up[:4]) != "500." {
		t.Errorf("/proc/uptime = %q, %v", up, err)
	}
}

func TestAuxv(t *testing.T) { onBothABIs(t, testAuxv) }

func testAuxv(t *testing.T, boot func(*testing.T, func(*Config)) *Emulator) {
	e := boot(t, func(c *Config) { c.Auxv = map[uint64]uint64{atHWCap2: 0x42} })
	for k, want := range map[uint64]int32{atHWCap: int32(e.abi.hwcap), atHWCap2: 0x42, atPageSize: 4096, atUID: either[int32](10000, 0)} {
		if got := callInt(t, e, "aux", k); got != want {
			t.Errorf("getauxval(%d) = %#x, want %#x", k, got, want)
		}
		if got := callInt(t, e, "aux_file", k); got != 1 {
			t.Errorf("/proc/self/auxv disagrees with getauxval(%d): %d", k, got)
		}
	}
	p, _ := e.CallSymbol("aux", atPlatform)
	if s, _ := e.ReadCStr(p); s != e.abi.platform {
		t.Errorf("AT_PLATFORM = %q", s)
	}
}

func TestEnviron(t *testing.T) { onBothABIs(t, testEnviron) }

func testEnviron(t *testing.T, boot func(*testing.T, func(*Config)) *Emulator) {
	get := func(e *Emulator, k string) string {
		p, err := e.CallSymbol("env", e.WriteCStringAlloc(k))
		if err != nil || p == 0 {
			return "<none>"
		}
		s, _ := e.ReadCStr(p)
		return s
	}
	e := boot(t, nil)
	if v := get(e, "ANDROID_ROOT"); v != "/system" {
		t.Errorf("ANDROID_ROOT = %q", v)
	}
	e = boot(t, func(c *Config) { c.Env = map[string]string{"A": "b"} })
	if a, p := get(e, "A"), get(e, "PATH"); a != "b" || p != "<none>" {
		t.Errorf("A = %q, PATH = %q; want only the ones configured", a, p)
	}
}

func TestPropertiesFollowBuildProp(t *testing.T) { onBothABIs(t, testPropertiesFollowBuildProp) }

func testPropertiesFollowBuildProp(t *testing.T, boot func(*testing.T, func(*Config)) *Emulator) {
	// With nothing configured at all: this used to be the empty case.
	e := boot(t, nil)
	buf := e.WriteScratch(make([]byte, 128))
	if n := callInt(t, e, "prop", e.WriteCStringAlloc("ro.product.model"), buf); n != either[int32](8, 13) {
		v, _ := e.ReadCStr(buf)
		t.Errorf("ro.product.model = %q without configuration", v)
	}
	if v, ok := e.GetProperty("ro.serialno"); ok {
		t.Errorf("a serial number is given: %q", v)
	}
	e = boot(t, func(c *Config) { c.Properties = map[string]string{"ro.test.mine": "yes", "ro.product.model": "Mine"} })
	if b, _ := e.fs.Read("/system/build.prop"); !strings.Contains(string(b), "\nro.product.model=Mine\n") || !strings.Contains(string(b), fmt.Sprintf("\nro.build.version.sdk=%d\n", defaultAPI)) {
		t.Errorf("build.prop does not agree with the properties:\n%s", b)
	}
	out := e.WriteScratch(make([]byte, 128))
	for _, tc := range []struct{ key, want string }{
		{"ro.build.version.sdk", fmt.Sprint(defaultAPI)}, {"ro.test.mine", "yes"}, {"ro.test.none", ""},
	} {
		k := e.WriteCStringAlloc(tc.key)
		for _, fn := range []string{"prop", "prop_find"} {
			_ = e.be.MemWrite(out, make([]byte, 100))
			n := callInt(t, e, fn, k, out)
			v, _ := e.ReadCStr(out)
			want := int32(len(tc.want))
			if fn == "prop_find" && tc.want == "" {
				want = -1
			}
			if v != tc.want || n != want {
				t.Errorf("%s(%s) = %q (%d), want %q (%d)", fn, tc.key, v, n, tc.want, want)
			}
		}
	}
	if n := callInt(t, e, "prop_count"); int(n) != len(e.propertyNames()) || n < 5 {
		t.Errorf("foreach saw %d properties, want %d", n, len(e.propertyNames()))
	}
}

func jniInt(t *testing.T, e *Emulator, name, sig string, args ...JavaArg) int32 {
	t.Helper()
	r, err := e.CallNativeStatic("t/Device", name, sig, args...)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return int32(r)
}

func TestFindClass(t *testing.T) {
	const str = "(Ljava/lang/String;)I"
	e := bootDevice(t, nil)
	if got := jniInt(t, e, "find", str, ArgString("no/Where")); got != 10 {
		t.Errorf("without a DEX every class is found; got %d", got)
	}
	e = bootDevice(t, func(c *Config) { c.FindClass = func(n string) bool { return n != "no/Where" } })
	if a, b := jniInt(t, e, "find", str, ArgString("no/Where")), jniInt(t, e, "find", str, ArgString("a/B")); a != 1 || b != 10 {
		t.Errorf("Config.FindClass: missing %d, present %d; want 1, 10", a, b)
	}
}

func TestIndexExceptions(t *testing.T) {
	if got := jniInt(t, bootDevice(t, nil), "bounds", "()I"); got != 1101101 {
		t.Errorf("exceptions = %08d, want 01101101", got)
	}
}

func TestModifiedUTF8(t *testing.T) {
	e := bootDevice(t, nil)
	for s, want := range map[string]int32{
		"abc": 3*100000 + 'a' + 'b' + 'c',
		"é":   2*100000 + 0xc3 + 0xa9,
		"😀":   6*100000 + 0xed + 0xa0 + 0xbd + 0xed + 0xb8 + 0x80,
	} {
		if got := jniInt(t, e, "utf", "(Ljava/lang/String;)I", ArgString(s)); got != want {
			t.Errorf("%q: %d, want %d", s, got, want)
		}
	}
}

// A class of the app is found only if its DEX has it, and so are its members.
func TestLookupsFollowDex(t *testing.T) {
	const str = "(Ljava/lang/String;)I"
	const member = "(Ljava/lang/String;Ljava/lang/String;Ljava/lang/String;I)I"
	e := bootDevice(t, func(c *Config) { c.DexPath = "testdata/lookup.dex" })
	for name, want := range map[string]int32{"t/Known": 10, "t/Mentioned": 1, "t/Nope": 1, "android/os/Build": 10, "java/lang/String": 10} {
		if got := jniInt(t, e, "find", str, ArgString(name)); got != want {
			t.Errorf("FindClass(%s) = %02d, want %02d", name, got, want)
		}
	}
	e.VM().ResolveClass("t/Mentioned") // the host vouches for it
	if got := jniInt(t, e, "find", str, ArgString("t/Mentioned")); got != 10 {
		t.Errorf("a class the host resolved is not found: %02d", got)
	}
	for _, tc := range []struct {
		name, sig string
		kind      int32
		want      int32
	}{
		{"inst", "()I", 0, 10}, {"inst", "()I", 1, 1}, {"stat", "()I", 1, 10}, {"nope", "()I", 0, 1}, {"hashCode", "()I", 0, 10},
		{"f", "I", 2, 10}, {"f", "J", 2, 1}, {"f", "I", 3, 1}, {"sf", "I", 3, 10},
	} {
		if got := jniInt(t, e, "member", member, ArgString("t/Known"), ArgString(tc.name), ArgString(tc.sig), ArgInt(tc.kind)); got != tc.want {
			t.Errorf("%s %s (kind %d) = %02d, want %02d", tc.name, tc.sig, tc.kind, got, tc.want)
		}
	}
}
