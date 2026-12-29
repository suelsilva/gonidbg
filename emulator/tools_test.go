package emulator

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// debug runs a function with the debugger stopped at its start, and returns what it
// writes in answer to commands.
func debug(t *testing.T, e *Emulator, at, commands string, call func() error) string {
	t.Helper()
	d, err := e.NewDebugger()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Detach()
	var out strings.Builder
	d.In, d.Out = strings.NewReader(strings.ReplaceAll(commands, ";", "\n")+"\n"), &out
	if err := d.BreakSymbol(at); err != nil {
		t.Fatal(err)
	}
	if err := call(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func wantInOrder(t *testing.T, text string, want ...string) {
	t.Helper()
	rest := text
	for _, w := range want {
		i := strings.Index(rest, w)
		if i < 0 {
			t.Errorf("no %q, or not in its place, in:\n%s", w, text)
			return
		}
		rest = rest[i+len(w):]
	}
}

func TestDisasm32(t *testing.T) {
	e := boot32(t, "testdata/native-arm32.so", nil)
	at, _ := e.Sym("uname_machine_len")
	insns, err := e.Disasm(at, 9)
	if err != nil {
		t.Fatal(err)
	}
	var text []string
	for i, in := range insns {
		if in.Addr&1 != 0 || i > 0 && in.Addr != insns[i-1].Addr+uint64(insns[i-1].Size) {
			t.Errorf("instruction %d at %#x", i, in.Addr)
		}
		text = append(text, in.Text)
	}
	if got := strings.Join(text[:4], "|"); got != "push {r4, r6, r7, lr}|add r7, sp, #0x8|sub sp, #0x188|add.w r4, sp, #0x2" {
		t.Error(got)
	}
	wantInOrder(t, strings.Join(text[7:], "|"), "itee ne", "movne.w r0, #0xffffffff") // an IT block
	if s := insns[2].String(); !regexp.MustCompile(`^0x[0-9a-f]+ \(native-arm32\.so!uname_machine_len\+0x4\): b0e2  sub sp, #0x188$`).MatchString(s) {
		t.Error(s)
	}
	// The symbol says that it is Thumb code, if the address does not.
	again, err := e.Disasm(at&^1, 9)
	if err != nil || fmt.Sprint(again) != fmt.Sprint(insns) {
		t.Errorf("from the plain address: %v, %v", again, err)
	}
	if r, err := e.CallOffset(nil, at&^1-e.MainModule().Base); err != nil || r != 6 { // armv8l
		t.Errorf("CallOffset = %d, %v", r, err)
	}
	if s := e.NearestSym(at); s != "native-arm32.so!uname_machine_len+0x0" {
		t.Error(s)
	}
	arm := boot32(t, "testdata/arm32-arm.so", nil)
	at, _ = arm.Sym("mixed")
	if insns, err = arm.Disasm(at, 1); err != nil || insns[0].Text != "push {r4, r5, r11, lr}" || insns[0].Size != 4 {
		t.Errorf("%v, %v", insns, err)
	}
	// Up to the end of what is mapped.
	page := e.Alloc(0x1000, ProtRead|ProtWrite|ProtExec)
	_ = e.WriteBytes(page+0xffc, []byte{0x00, 0xbf, 0x70, 0x47})
	if insns, err = e.Disasm(page+0xffd, 5); err != nil || len(insns) != 2 || insns[1].Text != "bx lr" {
		t.Errorf("%v, %v", insns, err)
	}
	if _, err = e.Disasm(page+0x3001, 1); err == nil {
		t.Error("disassembled what is not mapped")
	}
}

func TestTrace32(t *testing.T) {
	e := boot32(t, "testdata/native-arm32.so", nil)
	var b strings.Builder
	stop, err := e.TraceWith(&b, TraceConfig{Disasm: true})
	if err != nil {
		t.Fatal(err)
	}
	if r := callInt(t, e, "uname_machine_len"); r != 6 {
		t.Fatal(r)
	}
	stop()
	at, _ := e.Sym("uname_machine_len")
	off := at&^1 - e.MainModule().Base
	wantInOrder(t, b.String(),
		fmt.Sprintf("\n0x%x :b5d0  push {r4, r6, r7, lr}", off), "r0=0x00000000,r1=", "lr=0xffffff00,sp=0xc0", "cpsr=0x",
		":b0e2  sub sp, #0x188 ", " r7=0xc0",
		":f000e8a6  blx 0x", "\nsym:call 0x",
		"  add r12, pc, #0x0", // the PLT is ARM code
		"  ldr pc, [r12, #0x",
		":2800  cmp r0, #0x0", "  itee ne", "  movne.w r0, #0xffffffff", "  addeq.w r0, r4, #0x104", "  blxeq 0x", "\nsym:call 0x",
		":bdd0  pop {r4, r6, r7, pc}", "sp=0xc0")
	if s := b.String(); strings.Contains(s, "x0=") || strings.Contains(s, "r13") || strings.Contains(s, ",=") {
		t.Errorf("registers that are not there:\n%s", s)
	}

	// A call in an IT block whose condition does not hold is not one; and one through a
	// register, and system calls.
	b.Reset()
	code := e.Alloc(0x1000, ProtRead|ProtWrite|ProtExec)
	_ = e.WriteBytes(code, []byte{
		0x10, 0xb5, // push {r4, lr}
		0x00, 0x28, // cmp r0, #0
		0x18, 0xbf, // it ne
		0x88, 0x47, // blxne r1
		0x14, 0x27, // movs r7, #20 (getpid)
		0x00, 0xdf, // svc #0
		0x10, 0xbd, // pop {r4, pc}
	})
	TraceGate, TraceMax = true, 0
	defer func() { TraceGate = false }()
	stop, err = e.TraceInsns(&b, code, code+14, code)
	if err != nil {
		t.Fatal(err)
	}
	slen, _ := e.Sym("slen")
	str := e.WriteCStringAlloc("ab")
	for _, arg := range []uint64{0, str} {
		if _, err := e.CallFunc(code|1, arg, slen); err != nil {
			t.Fatal(err)
		}
	}
	stop()
	// And through LR.
	_ = e.WriteBytes(code, []byte{0x00, 0xb5, 0x8e, 0x46, 0xf0, 0x47, 0x00, 0xbd}) // push {lr}; mov lr, r1; blx lr; pop {pc}
	_ = e.be.FlushCache()
	var viaLR strings.Builder
	stop, err = e.TraceWith(&viaLR, TraceConfig{Start: code, End: code + 8, Base: code})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.CallFunc(code|1, str, slen); err != nil {
		t.Fatal(err)
	}
	stop()
	if !strings.Contains(viaLR.String(), fmt.Sprintf("sym:call r14 0x%x native-arm32.so!slen+0x0\n", slen)) {
		t.Errorf("no call through LR:\n%s", &viaLR)
	}
	call := fmt.Sprintf("sym:call r1 0x%x native-arm32.so!slen+0x0\n", slen)
	if s := b.String(); strings.Count(s, call) != 1 || strings.Count(s, "sym:call") != 1 || strings.Count(s, "sym:svc r7=20 ") != 2 || !strings.Contains(s, "\n0x6 :4788 ") {
		t.Errorf("want one %q and two system calls:\n%s", call, s)
	}
}

func TestDebugger32(t *testing.T) {
	e := boot32(t, "testdata/native-arm32.so", nil)
	at, _ := e.Sym("uname_machine_len")
	run := func() error { _, err := e.CallSymbol("uname_machine_len"); return err }
	sym := "native-arm32.so!uname_machine_len+"
	out := debug(t, e, "uname_machine_len", "r;v;s 5;r;n;bt;u;u slen 1;x $pc 4;x slen 2;str $r4;b +0x"+fmt.Sprintf("%x", at&^1-e.MainModule().Base+0x20)+";bl;c;set r0 0x2a;set r9 beef;r;c", run)
	wantInOrder(t, out,
		sym+"0x0  |  b5d0  push {r4, r6, r7, lr}", "R12=0x", "SP =0xc0", "LR =0xffffff00", fmt.Sprintf("PC =0x%08x", at&^1), "T]",
		"Q15 = 0x",
		sym+"0xc  |  f000e8a6  blx 0x", // after five steps
		"R4 =0xc0",
		sym+"0x10  |  2800  cmp r0, #0x0", // the call was stepped over
		"#0  0x", sym+"0x10\n(gonidbg)",   // no frame but its own: the test called it
		"=> 0x", "cmp r0, #0x0\n", "itee ne\n", "movne.w r0, #0xffffffff\n",
		"native-arm32.so!slen+0x0", "push {",
		"00 28 12 bf", "|.(..|",
		"b5  ", `: "`,
		"breakpoint @ 0x", sym+"0x20",
		"#1  0x", "#2  0x",
		sym+"0x20  |  b062  add sp, #0x188",
		"R0 = 0x0000002a", "R9 = 0x0000beef", "R0 =0x0000002a", "R9 =0x0000beef")
	if r, err := e.CallSymbol("add", 2, 3); err != nil || r != 5 {
		t.Errorf("afterwards add = %d, %v", r, err)
	}

	// Setting PC, here from ARM code to the middle of a Thumb function: the next stop is
	// there.
	out = debug(t, e, "add", "set pc slen;s;c", func() error { _, err := e.CallSymbol("add", e.WriteCStringAlloc("abc"), 0); return err })
	wantInOrder(t, out, "add+0x0", "PC = 0x", "slen+0x0  |  b580  push")
	pc := at&^1 + 0x20
	out = debug(t, e, "uname_machine_len", fmt.Sprintf("s 6;set pc %x;s;c", pc), run)
	wantInOrder(t, out, "PC = 0x"+fmt.Sprintf("%08x", pc|1), sym+"0x20  |  b062  add sp")
}

// Who called, and the way back there, in every kind of code: from the first
// instruction and after the function has used LR.
func TestDebuggerFrames(t *testing.T) {
	for _, lib := range []string{"../examples/native/native.so", "testdata/native-arm32.so"} {
		e := bootWith(t, "interp", func(c *Config) { c.SOPath = lib })
		var from uint64
		mod := e.MainModule()
		// The newer strlen is an IFUNC: the function has the name of one of several.
		strlen := either("strlen", map[bool]string{true: "strlen_a15", false: "__strlen_aarch64"}[e.abi.ptr == 4])
		out := debug(t, e, "strlen", "bt;fin;bt;c;c", func() error {
			r, err := e.CallSymbol("uname_machine_len")
			from = r
			return err
		})
		if from == 0 {
			t.Error("uname_machine_len = 0")
		}
		call := regexp.MustCompile(`(?s)` + strlen + `\+0x0  .*#0 .*` + strlen + `\+0x0\n#1  0x[0-9a-f]+  ` + regexp.QuoteMeta(mod.Name) + `!uname_machine_len\+0x([0-9a-f]+)\n.*\* break @ 0x[0-9a-f]+  ` + regexp.QuoteMeta(mod.Name) + `!uname_machine_len\+0x([0-9a-f]+) `).FindStringSubmatch(out)
		if call == nil {
			t.Errorf("%s:\n%s", lib, out)
			continue
		}
		var site, back int
		_, _ = fmt.Sscanf(call[1]+" "+call[2], "%x %x", &site, &back)
		if back != site+4 {
			t.Errorf("%s: called at %#x and back at %#x", lib, site, back)
		}
	}
	// Called through a register, with an instruction of two bytes. add's own record
	// says the same as LR, and is not another frame.
	e := boot32(t, "testdata/native-arm32.so", nil)
	at, _ := e.Sym("jni_probe")
	_ = e.WriteBytes(at&^1, []byte{0x80, 0xb5, 0x6f, 0x46, 0x88, 0x47, 0x80, 0xbd}) // push {r7, lr}; mov r7, sp; blx r1; pop {r7, pc}
	_ = e.be.FlushCache()
	add, _ := e.Sym("add")
	out := debug(t, e, "add", "bt;s 2;bt;c", func() error { _, err := e.CallFunc(at, 1, add); return err })
	if n := strings.Count(out, "#1  "+fmt.Sprintf("0x%08x", at&^1+4)+"  native-arm32.so!jni_probe+0x4\n"); n != 2 || strings.Contains(out, "#2") {
		t.Errorf("want add called at jni_probe+0x4, twice:\n%s", out)
	}
	// A function that called another has lost LR: the frame record knows.
	e = boot32(t, "testdata/arm32-arm.so", nil)
	out = debug(t, e, "threads", "s 40;bt;fin;c", func() error { _, err := e.CallSymbol("threads"); return err })
	if strings.Contains(out, "0xffffffff") || !strings.Contains(out, "#0  0x") {
		t.Errorf("a frame that is not one:\n%s", out)
	}
}
