package emulator

import (
	"bufio"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/sisi0318/gonidbg/internal/arm32"
	"github.com/sisi0318/gonidbg/internal/arm64"
	"github.com/sisi0318/gonidbg/internal/emu"
)

// Debugger is an interactive gdb/lldb-style console debugger for guest code, of
// 64 or 32 bits: breakpoints (by address, symbol, or module+offset), single-step,
// step-over (next), step-out (finish), built-in disassembly, full GP +
// SIMD register & flag inspection/modification, FP backtrace, hex+ASCII
// memory dump, string read, live memory patching, and /proc/self/maps display.
//
// Supported on backends with per-instruction code hooks (interp and unicorn).
type Debugger struct {
	e       *Emulator
	bps     map[uint64]bool
	tempBPs map[uint64]bool // one-shot breakpoints used by next / finish
	steps   int             // remaining single-step instructions
	remove  func()
	sc      *bufio.Scanner
	quiet   bool // without saying where it is, or a prompt

	In  io.Reader // command input  (default os.Stdin)
	Out io.Writer // command output (default os.Stdout)
}

// NewDebugger attaches an interactive debugger to e.
func (e *Emulator) NewDebugger() (*Debugger, error) {
	if !emu.HasCodeHooks(e.be) {
		return nil, fmt.Errorf("debugger needs an engine with per-instruction hooks (current %q)", e.engine)
	}
	d := &Debugger{
		e:       e,
		bps:     map[uint64]bool{},
		tempBPs: map[uint64]bool{},
		In:      os.Stdin,
		Out:     os.Stdout,
	}
	h, err := e.be.HookCode(1, 0, func(b emu.Backend, addr uint64, size uint32) {
		hitTemp := d.tempBPs[addr]
		if hitTemp {
			delete(d.tempBPs, addr)
		}
		hitStep := false
		if d.steps > 0 {
			d.steps--
			if d.steps == 0 {
				hitStep = true
			}
		}
		if hitStep || hitTemp || d.bps[addr] {
			d.repl(addr)
		}
	})
	if err != nil {
		return nil, err
	}
	d.remove = e.trackHook(h)
	return d, nil
}

// Break sets a persistent breakpoint at a guest address.
func (d *Debugger) Break(addr uint64) { d.bps[d.e.abi.plain(addr)] = true }

// BreakSymbol sets a persistent breakpoint at an exported symbol.
func (d *Debugger) BreakSymbol(name string) error {
	addr, ok := d.e.Sym(name)
	if !ok {
		return fmt.Errorf("symbol %q not found", name)
	}
	d.Break(addr)
	return nil
}

// Step arms single-step mode so the debugger breaks at the very next executed
// guest instruction.
func (d *Debugger) Step() { d.steps = 1 }

// Detach removes the debugger's instruction hook.
func (d *Debugger) Detach() {
	if d.remove != nil {
		d.remove()
		d.remove = nil
	}
}

func (d *Debugger) repl(pc uint64) {
	if d.sc == nil {
		d.sc = bufio.NewScanner(d.In)
	}
	if d.quiet {
	} else if in, ok := d.e.nextInsn(pc); ok {
		fmt.Fprintf(d.Out, "\n* break @ 0x%x  %s  |  %s  %s\n", pc, in.Symbol, in.opcode(), in.Text)
	} else {
		fmt.Fprintf(d.Out, "\n* break @ 0x%x  %s\n", pc, d.e.NearestSym(pc))
	}

	for {
		if !d.quiet {
			fmt.Fprint(d.Out, "(gonidbg) ")
		}
		if !d.sc.Scan() { // EOF -> clear step state and resume
			d.steps = 0
			return
		}
		f := strings.Fields(strings.TrimSpace(d.sc.Text()))
		if len(f) == 0 {
			continue
		}
		switch f[0] {
		case "c", "cont", "continue":
			d.steps = 0
			return
		case "s", "si", "step":
			n := 1
			if len(f) > 1 {
				if v, err := strconv.Atoi(f[1]); err == nil && v > 0 {
					n = v
				}
			}
			d.steps = n
			return
		case "n", "ni", "next":
			// Step over calls; single-step everything else.
			if after := d.afterCall(pc); after != 0 {
				d.tempBPs[after] = true
				d.steps = 0
			} else {
				d.steps = 1
			}
			return
		case "fin", "finish":
			if back := d.frames(pc); len(back) == 0 {
				fmt.Fprintln(d.Out, "at top-level frame, or in a function without a frame record; continuing")
			} else {
				d.tempBPs[d.e.abi.plain(back[0])] = true
			}
			d.steps = 0
			return
		case "r", "reg", "regs":
			d.printRegs()
		case "v", "vec", "simd":
			d.printVecs()
		case "u", "dis", "disasm":
			d.printDisasm(pc, f)
		case "bt", "backtrace", "where":
			d.printBacktrace(pc)
		case "x", "mem":
			d.printMem(f)
		case "str", "s0":
			d.printStr(f)
		case "w", "write":
			d.writeMem(f)
		case "set":
			d.setReg(f)
		case "b", "break":
			if len(f) < 2 {
				d.listBreakpoints()
				continue
			}
			a, err := d.evalAddr(f[1], pc)
			if err != nil {
				fmt.Fprintf(d.Out, "bad breakpoint target %q: %v\n", f[1], err)
				continue
			}
			a = d.e.abi.plain(a)
			d.bps[a] = true
			fmt.Fprintf(d.Out, "breakpoint @ 0x%x (%s)\n", a, d.e.NearestSym(a))
		case "d", "del", "delete":
			if len(f) < 2 {
				d.bps = map[uint64]bool{}
				fmt.Fprintln(d.Out, "cleared all breakpoints")
				continue
			}
			a, err := d.evalAddr(f[1], pc)
			if err != nil {
				fmt.Fprintf(d.Out, "bad target %q: %v\n", f[1], err)
				continue
			}
			a = d.e.abi.plain(a)
			delete(d.bps, a)
			fmt.Fprintf(d.Out, "deleted breakpoint @ 0x%x\n", a)
		case "bl", "info":
			d.listBreakpoints()
		case "maps", "modules":
			fmt.Fprint(d.Out, d.e.formatMaps())
		case "q", "quit", "kill":
			_ = d.e.be.Stop()
			d.steps = 0
			return
		case "h", "help", "?":
			d.printHelp()
		default:
			fmt.Fprintln(d.Out, "unknown command; type 'help' for command list")
		}
	}
}

// evalAddr resolves hex/int literals, $reg names, symbol names, "+0xoff"
// (relative to MainModule), or "libfoo.so+0xoff".
func (d *Debugger) evalAddr(expr string, curPC uint64) (uint64, error) {
	expr = strings.TrimSpace(expr)
	if expr == "." {
		return curPC, nil
	}
	if strings.HasPrefix(expr, "$") {
		if r, ok := d.parseRegName(expr[1:]); ok {
			return d.e.be.RegRead(r)
		}
	}
	if strings.HasPrefix(expr, "+") {
		m := d.e.MainModule()
		if m == nil {
			return 0, fmt.Errorf("no main module loaded for %q", expr)
		}
		off, err := parseUintAuto(expr[1:])
		if err != nil {
			return 0, err
		}
		return m.Base + off, nil
	}
	if plus := strings.IndexByte(expr, '+'); plus > 0 {
		lhs, rhs := expr[:plus], expr[plus+1:]
		off, err := parseUintAuto(rhs)
		if err == nil {
			if m := d.e.FindModule(lhs); m != nil {
				return m.Base + off, nil
			}
			if symAddr, ok := d.e.Sym(lhs); ok {
				return symAddr + off, nil
			}
		}
	}
	if symAddr, ok := d.e.Sym(expr); ok {
		return symAddr, nil
	}
	return parseUintAuto(expr)
}

func parseUintAuto(s string) (uint64, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		return strconv.ParseUint(s[2:], 16, 64)
	}
	if v, err := strconv.ParseUint(s, 16, 64); err == nil {
		return v, nil
	}
	return strconv.ParseUint(s, 0, 64)
}

func (d *Debugger) parseRegName(name string) (emu.Reg, bool) {
	s := strings.ToLower(strings.TrimSpace(name))
	if d.e.abi.ptr == 4 {
		return parseRegName32(s, d.e.codeState().Thumb)
	}
	switch s {
	case "sp":
		return emu.RegSP, true
	case "pc":
		return emu.RegPC, true
	case "lr":
		return emu.RegLR, true
	case "fp":
		return emu.RegFP, true
	case "nzcv":
		return emu.RegNZCV, true
	case "tpidr", "tpidr_el0":
		return emu.RegTPIDR_EL0, true
	}
	if strings.HasPrefix(s, "x") || strings.HasPrefix(s, "w") {
		if n, err := strconv.Atoi(s[1:]); err == nil && n >= 0 && n <= 30 {
			return emu.RegX0 + emu.Reg(n), true
		}
	}
	if strings.HasPrefix(s, "d") {
		if n, err := strconv.Atoi(s[1:]); err == nil && n >= 0 && n <= 7 {
			return emu.RegD0 + emu.Reg(n), true
		}
	}
	return 0, false
}

// parseRegName32 is for 32-bit code. The frame pointer is another one in Thumb.
func parseRegName32(s string, thumb bool) (emu.Reg, bool) {
	switch s {
	case "sp", "r13":
		return emu.RegSP, true
	case "lr", "r14":
		return emu.RegLR, true
	case "pc", "r15":
		return emu.RegPC, true
	case "ip":
		return emu.RegX0 + 12, true
	case "fp":
		return framePointer32(thumb), true
	case "cpsr", "nzcv":
		return emu.RegNZCV, true
	case "fpscr":
		return emu.RegFPSCR, true
	}
	if len(s) < 2 {
		return 0, false
	}
	n, err := strconv.Atoi(s[1:])
	switch {
	case err != nil || n < 0:
	case s[0] == 'r' && n <= 12:
		return emu.RegX0 + emu.Reg(n), true
	case s[0] == 'd' && n <= 7:
		return emu.RegD0 + emu.Reg(n), true
	}
	return 0, false
}

func framePointer32(thumb bool) emu.Reg {
	if thumb {
		return emu.RegX0 + 7
	}
	return emu.RegX0 + 11
}

// afterCall is where the function that the instruction at pc is to call returns, or 0
// if it does not call.
func (d *Debugger) afterCall(pc uint64) uint64 {
	in, ok := d.e.nextInsn(pc)
	if !ok {
		return 0
	}
	calls := in.Raw&0xfc000000 == 0x94000000 || in.Raw&0xfffffc1f == 0xd63f0000 // BL, BLR
	if d.e.abi.ptr == 4 {
		regs, err := d.e.be.ReadGPRegs()
		calls = err == nil && flowOf(&in, &regs).Call
	}
	if !calls {
		return 0
	}
	return pc + uint64(in.Size)
}

func (d *Debugger) printRegs32() {
	regs, err := d.e.be.ReadGPRegs()
	if err != nil {
		fmt.Fprintf(d.Out, "register read error: %v\n", err)
		return
	}
	for i := range 13 {
		fmt.Fprintf(d.Out, "R%-2d=0x%08x  ", i, regs[i])
		if i%4 == 3 {
			fmt.Fprintln(d.Out)
		}
	}
	cpsr := regs[33]
	flags := []byte("NZCVQT")
	for i, at := range []int{31, 30, 29, 28, 27, 5} {
		if cpsr>>at&1 == 0 {
			flags[i] = '-'
		}
	}
	fmt.Fprintf(d.Out, "\nSP =0x%08x  LR =0x%08x  PC =0x%08x  CPSR=0x%08x [%s]\n", regs[31], regs[30], d.e.abi.plain(regs[32]), cpsr, flags)
}

func (d *Debugger) printRegs() {
	if d.e.abi.ptr == 4 {
		d.printRegs32()
		return
	}
	rd := func(r emu.Reg) uint64 { v, _ := d.e.be.RegRead(r); return v }
	for i := 0; i <= 30; i++ {
		fmt.Fprintf(d.Out, "X%-2d=0x%016x  ", i, rd(emu.RegX0+emu.Reg(i)))
		if i%4 == 3 {
			fmt.Fprintln(d.Out)
		}
	}
	fmt.Fprintln(d.Out)
	nzcv := rd(emu.RegNZCV)
	fl := [4]byte{'-', '-', '-', '-'}
	if nzcv&(1<<31) != 0 {
		fl[0] = 'N'
	}
	if nzcv&(1<<30) != 0 {
		fl[1] = 'Z'
	}
	if nzcv&(1<<29) != 0 {
		fl[2] = 'C'
	}
	if nzcv&(1<<28) != 0 {
		fl[3] = 'V'
	}
	fmt.Fprintf(d.Out, "SP =0x%016x  LR =0x%016x  PC =0x%016x  NZCV=0x%08x [%s]\n",
		rd(emu.RegSP), rd(emu.RegLR), rd(emu.RegPC), nzcv, string(fl[:]))
}

func (d *Debugger) printVecs() {
	if vr, ok := d.e.be.(emu.VecReader); ok {
		vecs, err := vr.ReadVecRegs()
		if err != nil {
			fmt.Fprintf(d.Out, "vec read error: %v\n", err)
			return
		}
		n, name := 32, "V"
		if d.e.abi.ptr == 4 {
			n, name = 16, "Q"
		}
		for i := range n {
			fmt.Fprintf(d.Out, name+"%-2d = 0x%016x_%016x\n", i, vecs[i][1], vecs[i][0])
		}
		return
	}
	for i := 0; i < 8; i++ {
		v, _ := d.e.be.RegRead(emu.RegD0 + emu.Reg(i))
		fmt.Fprintf(d.Out, "D%-2d = 0x%016x\n", i, v)
	}
}

func (d *Debugger) printDisasm(curPC uint64, f []string) {
	addr := curPC
	count := 8
	if len(f) > 1 {
		a, err := d.evalAddr(f[1], curPC)
		if err != nil {
			fmt.Fprintf(d.Out, "bad address %q: %v\n", f[1], err)
			return
		}
		addr = a
	}
	if len(f) > 2 {
		if n, err := strconv.Atoi(f[2]); err == nil && n > 0 && n <= 256 {
			count = n
		}
	}
	state := arm32.Disassembler{Thumb: d.e.abi.isThumb(addr)}
	addr = d.e.abi.plain(addr)
	if now := d.e.codeState(); addr == curPC {
		state = now
	} else if thumb, known := d.e.thumbAt(addr); known {
		state.Thumb = thumb
	} else {
		state.Thumb = state.Thumb || now.Thumb
	}
	insns, err := d.e.disasm(addr, count, state)
	if err != nil {
		fmt.Fprintf(d.Out, "disasm error: %v\n", err)
		return
	}
	for _, in := range insns {
		mark := "  "
		if in.Addr == curPC {
			mark = "=>"
		} else if d.bps[in.Addr] {
			mark = " *"
		}
		fmt.Fprintf(d.Out, "%s 0x%08x %-28s %-8s  %s\n", mark, in.Addr, in.Symbol, in.opcode(), in.Text)
	}
}

// frames walks the frame records: where the function at pc returns to, and those that
// called it. LR goes first while it has not been used for another call. Nothing obliges
// a function to keep a record, so some may be missing.
func (d *Debugger) frames(pc uint64) (returns []uint64) {
	e := d.e
	// A return address is signed from the start of a function to its end, if the
	// processor has signatures.
	unsigned := func(p uint64) uint64 {
		if e.abi.ptr == 8 {
			return arm64.StripPAC(p)
		}
		return p
	}
	lr, _ := e.be.RegRead(emu.RegLR)
	lr = unsigned(lr)
	fpReg := emu.RegFP
	if e.abi.ptr == 4 {
		fpReg = framePointer32(e.codeState().Thumb)
	}
	fp, _ := e.be.RegRead(fpReg)
	if m := e.ModuleAt(pc); m != nil && e.ModuleAt(lr) == m {
		here, _ := m.Img.SymAt(pc - m.Base)
		back, _ := m.Img.SymAt(e.abi.plain(lr) - m.Base)
		if here == back && pc-m.Base != here.Offset { // from a call it made itself
			lr = 0
		}
	}
	if lr == sentinel {
		return nil
	}
	if e.ModuleAt(lr) != nil {
		returns = append(returns, lr)
	}
	for depth := 0; depth < 30 && fp != 0 && fp&(e.abi.ptr-1) == 0; depth++ {
		next, err1 := e.ReadPointer(fp)
		ret, err2 := e.ReadPointer(fp + e.abi.ptr)
		ret = unsigned(ret)
		if err1 != nil || err2 != nil || e.ModuleAt(ret) == nil {
			break
		}
		if depth != 0 || ret != lr {
			returns = append(returns, ret)
		}
		if next <= fp {
			break
		}
		fp = next
	}
	return returns
}

func (d *Debugger) printBacktrace(curPC uint64) {
	fmt.Fprintf(d.Out, "#0  0x%08x  %s\n", curPC, d.e.NearestSym(curPC))
	for i, ret := range d.frames(curPC) {
		site := d.callSite(ret)
		fmt.Fprintf(d.Out, "#%-2d 0x%08x  %s\n", i+1, site, d.e.NearestSym(site))
	}
}

// callSite is the call that returns to ret.
func (d *Debugger) callSite(ret uint64) uint64 {
	if !d.e.abi.isThumb(ret) {
		return ret - 4
	}
	ret--
	if op, err := d.e.ReadU16(ret - 2); err == nil && op&0xff87 == 0x4780 { // BLX of a register
		return ret - 2
	}
	return ret - 4
}

// evalData is evalAddr for an address whose bytes are wanted. That of code is without
// the Thumb bit.
func (d *Debugger) evalData(expr string, curPC uint64) (uint64, error) {
	v, err := d.evalAddr(expr, curPC)
	if r, ok := d.parseRegName(strings.TrimPrefix(expr, "$")); ok && (r == emu.RegPC || r == emu.RegLR) {
		return d.e.abi.plain(v), err
	}
	if thumb, known := d.e.thumbAt(v); known && thumb {
		v = d.e.abi.plain(v)
	}
	return v, err
}

func (d *Debugger) printMem(f []string) {
	if len(f) < 2 {
		fmt.Fprintln(d.Out, "usage: x ADDR [LEN]")
		return
	}
	pc, _ := d.e.be.RegRead(emu.RegPC)
	addr, err := d.evalData(f[1], d.e.abi.plain(pc))
	if err != nil {
		fmt.Fprintln(d.Out, "bad address")
		return
	}
	n := uint64(64)
	if len(f) > 2 {
		if v, err := strconv.ParseUint(f[2], 0, 64); err == nil && v > 0 {
			n = v
		}
	}
	data, err := d.e.be.MemRead(addr, n)
	if err != nil {
		fmt.Fprintf(d.Out, "read error: %v\n", err)
		return
	}
	for i := 0; i < len(data); i += 16 {
		end := i + 16
		if end > len(data) {
			end = len(data)
		}
		chunk := data[i:end]
		var hexCol, ascCol strings.Builder
		for j := 0; j < 16; j++ {
			if j < len(chunk) {
				fmt.Fprintf(&hexCol, "%02x ", chunk[j])
				if chunk[j] >= 0x20 && chunk[j] < 0x7f {
					ascCol.WriteByte(chunk[j])
				} else {
					ascCol.WriteByte('.')
				}
			} else {
				hexCol.WriteString("   ")
			}
		}
		fmt.Fprintf(d.Out, "0x%08x  %s |%s|\n", addr+uint64(i), hexCol.String(), ascCol.String())
	}
}

func (d *Debugger) printStr(f []string) {
	if len(f) < 2 {
		fmt.Fprintln(d.Out, "usage: str ADDR")
		return
	}
	pc, _ := d.e.be.RegRead(emu.RegPC)
	addr, err := d.evalData(f[1], d.e.abi.plain(pc))
	if err != nil {
		fmt.Fprintf(d.Out, "bad address: %v\n", err)
		return
	}
	s, err := d.e.ReadCStr(addr)
	if err != nil {
		fmt.Fprintf(d.Out, "read error: %v\n", err)
		return
	}
	fmt.Fprintf(d.Out, "0x%08x: %q\n", addr, s)
}

func (d *Debugger) writeMem(f []string) {
	if len(f) < 3 {
		fmt.Fprintln(d.Out, "usage: w ADDR HEXBYTES (e.g. w 0x12001000 1f2003d5)")
		return
	}
	pc, _ := d.e.be.RegRead(emu.RegPC)
	addr, err := d.evalData(f[1], d.e.abi.plain(pc))
	if err != nil {
		fmt.Fprintf(d.Out, "bad address: %v\n", err)
		return
	}
	rawHex := strings.Join(f[2:], "")
	rawHex = strings.TrimPrefix(strings.TrimPrefix(rawHex, "0x"), "0X")
	data, err := hex.DecodeString(rawHex)
	if err != nil {
		fmt.Fprintf(d.Out, "bad hex bytes: %v\n", err)
		return
	}
	if err := d.e.WriteBytes(addr, data); err != nil {
		fmt.Fprintf(d.Out, "write error: %v\n", err)
		return
	}
	_ = d.e.be.FlushCache()
	fmt.Fprintf(d.Out, "wrote %d bytes @ 0x%x\n", len(data), addr)
}

func (d *Debugger) setReg(f []string) {
	if len(f) < 3 {
		fmt.Fprintln(d.Out, "usage: set REG VAL (e.g. set x0 0x2a)")
		return
	}
	regName := strings.TrimPrefix(f[1], "$")
	r, ok := d.parseRegName(regName)
	if !ok {
		fmt.Fprintf(d.Out, "unknown register %q\n", f[1])
		return
	}
	pc, _ := d.e.be.RegRead(emu.RegPC)
	val, err := d.evalAddr(f[2], pc)
	if err != nil {
		val, err = strconv.ParseUint(f[2], 0, 64)
		if err != nil {
			fmt.Fprintf(d.Out, "bad value %q: %v\n", f[2], err)
			return
		}
	}
	switch {
	case r == emu.RegSP:
		d.e.topSPValid = false
	case r == emu.RegPC && !d.e.abi.isThumb(val):
		// The address alone does not change the kind of code, unless it is known.
		if thumb, known := d.e.thumbAt(val); thumb || !known && d.e.codeState().Thumb {
			val |= 1
		}
	}
	if err := d.e.be.RegWrite(r, val); err != nil {
		fmt.Fprintf(d.Out, "reg write error: %v\n", err)
		return
	}
	fmt.Fprintf(d.Out, "%s = 0x%0*x\n", strings.ToUpper(regName), int(2*d.e.abi.ptr), val)
}

func (d *Debugger) listBreakpoints() {
	if len(d.bps) == 0 {
		fmt.Fprintln(d.Out, "no breakpoints set")
		return
	}
	addrs := make([]uint64, 0, len(d.bps))
	for a := range d.bps {
		addrs = append(addrs, a)
	}
	sort.Slice(addrs, func(i, j int) bool { return addrs[i] < addrs[j] })
	for i, a := range addrs {
		fmt.Fprintf(d.Out, "  #%d  0x%08x  %s\n", i+1, a, d.e.NearestSym(a))
	}
}

func (d *Debugger) printHelp() {
	help := `commands:
  c / continue          resume execution
  s / step [N]          single-step 1 (or N) instructions
  n / next              step over function calls (BL/BLR)
  fin / finish          run until current function returns
  u / disasm [ADDR] [N] disassemble N instructions (default: 8 from PC)
  r / regs              dump X0..X30, SP, LR, PC, and NZCV flags
  v / vec               dump SIMD/FP vector registers V0..V31
  bt / backtrace        walk AArch64 FP/LR stack frames
  x ADDR [LEN]          hex + ASCII dump (ADDR accepts hex, sym, mod+0xoff, $reg)
  str ADDR              read NUL-terminated C string at ADDR
  w ADDR HEXBYTES       patch guest memory bytes and flush icache
  set REG VAL           modify register (x0..x30, sp, pc, lr, fp, nzcv)
  b ADDR|SYM            set breakpoint (or list breakpoints if no argument)
  d [ADDR|SYM]          delete breakpoint (or clear all if no argument)
  bl                    list active breakpoints
  maps                  show guest memory mappings (/proc/self/maps)
  q / quit              stop emulation`
	if d.e.abi.ptr == 4 {
		help = strings.NewReplacer("BL/BLR", "BL/BLX", "X0..X30, SP, LR, PC, and NZCV flags", "R0..R12, SP, LR, PC, and CPSR", "V0..V31", "Q0..Q15",
			"AArch64 FP/LR stack frames", "FP/LR stack frames (R7 in Thumb, R11 in ARM code)", "x0..x30, sp, pc, lr, fp, nzcv", "r0..r12, sp, pc, lr, fp, cpsr").Replace(help)
	}
	fmt.Fprintln(d.Out, help)
}
