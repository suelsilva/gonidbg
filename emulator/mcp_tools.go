package emulator

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/suelsilva/gonidbg/internal/emu"
)

// The tools of MCPServer. They run on the goroutine of the emulator.

const (
	mcpMaxRead    = 0x10000
	mcpMaxListed  = 500
	mcpMaxResults = 50
)

func (s *MCPServer) builtin() []mcpTool {
	e, d := s.e, s.d
	need := func(name, about string) mcpParam { return mcpParam{name, "string", about, true} }
	may := func(name, about string) mcpParam { return mcpParam{name, "string", about, false} }
	count := func(name, about string) mcpParam { return mcpParam{name, "integer", about, false} }
	temporary := mcpParam{"temporary", "boolean", "Removed after the first hit", false}
	args := mcpParam{"args", "array", "See the instructions", false}

	// A tool that only answers, with one address or none.
	answer := func(fn func(a mcpArgs) (string, error)) func(mcpArgs) (string, bool, error) {
		return func(a mcpArgs) (string, bool, error) {
			text, err := fn(a)
			return text, false, err
		}
	}
	at := func(fn func(at uint64, a mcpArgs) (string, error)) func(mcpArgs) (string, bool, error) {
		return answer(func(a mcpArgs) (string, error) {
			v, err := s.address(a, "address")
			if err != nil {
				return "", err
			}
			return fn(v, a)
		})
	}
	resume := func(fn func(a mcpArgs) error) func(mcpArgs) (string, bool, error) {
		return func(a mcpArgs) (string, bool, error) {
			if !s.paused {
				return "", false, errors.New("the guest is not stopped inside a call: call_function or call_symbol runs it")
			}
			err := fn(a)
			return "", err == nil, err
		}
	}
	breakAt := func(addr uint64, a mcpArgs) (string, error) {
		plain := e.abi.plain(addr)
		if _, err := e.be.MemRead(plain, 2); err != nil {
			return "", fmt.Errorf("nothing at 0x%x", plain)
		}
		if a.flag("temporary") {
			d.tempBPs[plain] = true
		} else {
			d.bps[plain] = true
		}
		return fmt.Sprintf("breakpoint at 0x%x %s", plain, e.NearestSym(plain)), nil
	}

	return []mcpTool{
		{"check_connection", "Architecture, engine and whether the guest is stopped. Answers always.", nil, nil},
		{"poll_events", "Waits for events: what the traces saw, and the stops. Answers always.", []mcpParam{count("timeout_ms", "10000 if not given; 0 does not wait")}, nil},
		{"pause", "Stops a guest that is running, at its next instruction.", nil, nil},

		{"read_memory", "Memory in hexadecimal and text.", []mcpParam{need("address", "Where"), count("size", "Bytes: 0x70 if not given, 0x10000 at most")}, at(func(at uint64, a mcpArgs) (string, error) {
			n, there := a.number("size")
			if !there {
				n = 0x70
			}
			if n < 1 || n > mcpMaxRead {
				return "", fmt.Errorf("size from 1 to %#x", mcpMaxRead)
			}
			b, err := e.be.MemRead(at, uint64(n))
			if err != nil {
				return "", err
			}
			return hexDump(at, b), nil
		})},
		{"write_memory", "Writes bytes to memory, or code.", []mcpParam{need("address", "Where"), need("hex_bytes", `As "48656c6c6f"`)}, at(func(at uint64, a mcpArgs) (string, error) {
			b, err := hexBytes(a.text("hex_bytes"))
			if err != nil {
				return "", err
			}
			if err := e.WriteBytes(at, b); err != nil {
				return "", err
			}
			_ = e.be.FlushCache()
			return fmt.Sprintf("%d bytes at 0x%x", len(b), at), nil
		})},
		{"list_memory_map", "The mapped memory, as /proc/self/maps.", nil, answer(func(mcpArgs) (string, error) { return e.formatMaps(), nil })},
		{"search_memory", "Looks for bytes, or a text, in the mapped memory.", []mcpParam{need("pattern", "Bytes in hexadecimal, ?? for any; or the text"), may("type", "hex, or string"),
			may("module_name", "Only in this library"), may("start", "Only from here"), may("end", "Only up to here"), may("scope", "stack or heap"), count("max_results", "50 if not given")}, answer(s.search)},

		{"get_registers", "The general registers.", nil, answer(func(mcpArgs) (string, error) { return s.registers(), nil })},
		{"get_register", "One register.", []mcpParam{need("name", "As X0, R0, SP, PC, LR, D0")}, answer(func(a mcpArgs) (string, error) {
			r, ok := d.parseRegName(a.text("name"))
			if !ok {
				return "", fmt.Errorf("no register %q", a.text("name"))
			}
			v, err := e.be.RegRead(r)
			return fmt.Sprintf("%s = 0x%x%s", strings.ToUpper(a.text("name")), v, s.preview(v)), err
		})},
		{"set_register", "Changes a register.", []mcpParam{need("name", "As X0, R0, SP, PC, LR"), need("value", "In hexadecimal, or an address")}, answer(func(a mcpArgs) (string, error) {
			v, err := s.address(a, "value")
			if err != nil {
				return "", err
			}
			var out bytes.Buffer
			d.Out = &out
			d.setReg([]string{"set", a.text("name"), fmt.Sprintf("0x%x", v)})
			return strings.TrimSpace(out.String()), nil
		})},

		{"disassemble", "Instructions at an address.", []mcpParam{need("address", "Where"), count("count", "10 if not given")}, at(func(at uint64, a mcpArgs) (string, error) {
			n, there := a.number("count")
			if !there {
				n = 10
			}
			list, err := e.Disasm(at, min(max(n, 1), mcpMaxListed))
			var b strings.Builder
			for _, in := range list {
				mark := "  "
				if d.bps[in.Addr] {
					mark = "* "
				}
				if s.paused && in.Addr == s.current {
					mark = "> "
				}
				fmt.Fprintf(&b, "%s0x%08x %-28s %-8s %s\n", mark, in.Addr, in.Symbol, in.opcode(), in.Text)
			}
			if len(list) > 0 {
				err = nil
			}
			return b.String(), err
		})},

		{"add_breakpoint", "Stops before an instruction.", []mcpParam{need("address", "Where"), temporary}, at(breakAt)},
		{"add_breakpoint_by_symbol", "Stops at an exported function.", []mcpParam{need("module_name", "Library"), need("symbol_name", "As JNI_OnLoad"), temporary}, answer(func(a mcpArgs) (string, error) {
			m, err := s.module(a)
			if err != nil {
				return "", err
			}
			at, ok := m.Sym(a.text("symbol_name"))
			if !ok {
				return "", fmt.Errorf("no %s in %s", a.text("symbol_name"), m.Name)
			}
			return breakAt(at, a)
		})},
		{"add_breakpoint_by_offset", "Stops at an offset of a library, as IDA and Ghidra show it.", []mcpParam{need("module_name", "Library"), need("offset", "In hexadecimal"), temporary}, answer(func(a mcpArgs) (string, error) {
			m, err := s.module(a)
			if err != nil {
				return "", err
			}
			off, err := parseUintAuto(a.text("offset"))
			if err != nil {
				return "", err
			}
			return breakAt(m.Base+off, a)
		})},
		{"remove_breakpoint", "", []mcpParam{need("address", "Where")}, at(func(at uint64, _ mcpArgs) (string, error) {
			at = e.abi.plain(at)
			if !d.bps[at] && !d.tempBPs[at] {
				return "", fmt.Errorf("no breakpoint at 0x%x", at)
			}
			delete(d.bps, at)
			delete(d.tempBPs, at)
			return fmt.Sprintf("removed the one at 0x%x", at), nil
		})},
		{"list_breakpoints", "", nil, answer(func(mcpArgs) (string, error) {
			var b strings.Builder
			for _, set := range []map[uint64]bool{d.bps, d.tempBPs} {
				for _, at := range slices.Sorted(maps.Keys(set)) {
					fmt.Fprintf(&b, "0x%x %s\n", at, e.NearestSym(at))
				}
			}
			if b.Len() == 0 {
				return "none", nil
			}
			return b.String(), nil
		})},

		{"continue_execution", "Lets the guest go on to its next stop.", nil, resume(func(mcpArgs) error { d.steps = 0; return nil })},
		{"step_into", "Runs instructions, going into calls.", []mcpParam{count("count", "1 if not given")}, resume(func(a mcpArgs) error {
			n, _ := a.number("count")
			d.steps = max(n, 1)
			return nil
		})},
		{"step_over", "Runs an instruction, and the whole of what it calls.", nil, resume(func(mcpArgs) error {
			if after := d.afterCall(s.current); after != 0 {
				d.tempBPs[after] = true
			} else {
				d.steps = 1
			}
			return nil
		})},
		{"step_out", "Runs until the function returns.", nil, resume(func(mcpArgs) error {
			back := d.frames()
			if len(back) == 0 {
				return errors.New("the function was called by the host")
			}
			d.tempBPs[e.abi.plain(back[0])] = true
			return nil
		})},
		{"next_block", "Runs until a jump that is taken.", nil, resume(func(mcpArgs) error {
			last := s.current
			d.until = func(pc uint64) bool {
				jumped := pc != last && pc-last > 4
				last = pc
				return jumped || s.pause.Swap(false)
			}
			return nil
		})},
		{"step_until_mnemonic", "Runs until an instruction of a name.", []mcpParam{need("mnemonic", "As bl or ret, in lower case")}, resume(func(a mcpArgs) error {
			want := strings.ToLower(a.text("mnemonic"))
			d.until = func(pc uint64) bool {
				in, ok := e.nextInsn(pc)
				name, _, _ := strings.Cut(in.Text, " ")
				return ok && name == want || s.pause.Swap(false)
			}
			return nil
		})},

		{"trace_read", "Until the next stop, an event for each read of a range.", []mcpParam{need("begin", "From"), need("end", "To, and not that"), may("break_on", "Stops at a read of this address")}, answer(func(a mcpArgs) (string, error) {
			return s.traceMemory(a, false)
		})},
		{"trace_write", "Until the next stop, an event for each write to a range, with the value.", []mcpParam{need("begin", "From"), need("end", "To, and not that"), may("break_on", "Stops at a write to this address")}, answer(func(a mcpArgs) (string, error) {
			return s.traceMemory(a, true)
		})},
		{"trace_code", "Until the next stop, an event for each instruction of a range, with the registers that changed.", []mcpParam{need("begin", "From"), need("end", "To, and not that"), may("break_on", "Stops at this instruction")}, answer(s.traceCode)},

		{"get_callstack", "The functions that have not returned.", nil, answer(func(mcpArgs) (string, error) {
			if !s.paused {
				return "", errors.New("the guest is not stopped inside a call")
			}
			var b strings.Builder
			for i, f := range e.Backtrace() {
				fmt.Fprintf(&b, "#%-2d %s%s\n", i, f, map[bool]string{true: "  (a signal came here)"}[f.Signal])
			}
			return b.String(), nil
		})},
		{"get_threads", "The threads of the guest.", nil, answer(func(mcpArgs) (string, error) {
			var b strings.Builder
			self := e.kctx.ThreadID()
			fmt.Fprintf(&b, "%d main%s\n", e.firstPid(), map[bool]string{true: ", running"}[self == e.firstPid()])
			for _, f := range e.fibers {
				if f.state != fsDone {
					fmt.Fprintf(&b, "%d of %s%s\n", f.tid, e.NearestSym(e.abi.plain(f.routine)), map[bool]string{true: ", running"}[f.tid == self])
				}
			}
			return b.String(), nil
		})},

		{"find_symbol", "Where a symbol is, or the one before an address.", []mcpParam{may("module_name", "Library"), may("symbol_name", "Name"), may("address", "Address")}, answer(func(a mcpArgs) (string, error) {
			if a.text("address") != "" {
				at, err := s.address(a, "address")
				return fmt.Sprintf("0x%x %s", at, e.NearestSym(e.abi.plain(at))), err
			}
			name := a.text("symbol_name")
			if a.text("module_name") != "" {
				m, err := s.module(a)
				if err != nil {
					return "", err
				}
				if at, ok := m.Sym(name); ok {
					return fmt.Sprintf("0x%x %s!%s, offset 0x%x", at, m.Name, name, at-m.Base), nil
				}
				return "", fmt.Errorf("no %q in %s", name, m.Name)
			}
			if at, ok := e.Sym(name); ok {
				return fmt.Sprintf("0x%x %s", at, e.NearestSym(e.abi.plain(at))), nil
			}
			return "", fmt.Errorf("no symbol %q", name)
		})},
		{"list_modules", "The libraries that are loaded.", []mcpParam{may("filter", "Part of the name")}, answer(func(a mcpArgs) (string, error) {
			var b strings.Builder
			for _, m := range e.modules {
				if strings.Contains(strings.ToLower(m.Name), strings.ToLower(a.text("filter"))) {
					fmt.Fprintf(&b, "0x%x-0x%x %s\n", m.Base, m.Base+m.Size(), m.Name)
				}
			}
			return b.String(), nil
		})},
		{"get_module_info", "", []mcpParam{need("module_name", "Library")}, answer(func(a mcpArgs) (string, error) {
			m, err := s.module(a)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("%s\nbase 0x%x, size 0x%x\n%d exports\nneeds %s\nfile %s", m.Name, m.Base, m.Size(), len(m.Img.Exports), strings.Join(m.Img.Needed, " "), m.path), nil
		})},
		{"list_exports", "", []mcpParam{need("module_name", "Library"), may("filter", "Part of the name")}, answer(func(a mcpArgs) (string, error) {
			m, err := s.module(a)
			if err != nil {
				return "", err
			}
			var b strings.Builder
			n := 0
			for _, name := range slices.Sorted(maps.Keys(m.Img.Exports)) {
				if !strings.Contains(strings.ToLower(name), strings.ToLower(a.text("filter"))) {
					continue
				}
				if n++; n <= mcpMaxListed {
					fmt.Fprintf(&b, "0x%x %s\n", m.Base+m.Img.Exports[name], name)
				}
			}
			if n > mcpMaxListed {
				fmt.Fprintf(&b, "(and %d more: use filter)\n", n-mcpMaxListed)
			}
			return b.String(), nil
		})},

		{"read_string", "A C string.", []mcpParam{need("address", "Where"), count("max_length", "256 if not given")}, at(func(at uint64, a mcpArgs) (string, error) {
			text, err := e.ReadCStr(at)
			n, there := a.number("max_length")
			if !there {
				n = 256
			}
			return strconv.Quote(text[:min(len(text), max(n, 0))]), err
		})},
		{"read_std_string", "A std::string of libc++.", []mcpParam{need("address", "Of the object")}, at(s.stdString)},
		{"read_pointer", "A pointer, and those that it leads to.", []mcpParam{need("address", "Where"), count("depth", "1 if not given"), count("offset", "Added to each one before it is read")}, at(func(at uint64, a mcpArgs) (string, error) {
			depth, _ := a.number("depth")
			off, _ := a.number("offset")
			var b strings.Builder
			for range min(max(depth, 1), 32) {
				from := at + uint64(off)
				v, err := e.ReadPointer(from)
				if err != nil {
					fmt.Fprintf(&b, "[0x%x] cannot be read\n", from)
					break
				}
				fmt.Fprintf(&b, "[0x%x] = 0x%x%s\n", from, v, s.preview(v))
				at = v
			}
			return b.String(), nil
		})},
		{"read_typed", "Memory as numbers.", []mcpParam{need("address", "Where"), need("type", "int8 to int64, uint8 to uint64, float, double or pointer"), count("count", "1 if not given")}, at(s.typed)},

		{"call_function", "Calls a function of the guest. Not while it is stopped inside a call.", []mcpParam{need("address", "Where"), args, count("preview_size", "Bytes to show of what the result points to; 64 if not given")}, at(s.callGuest)},
		{"call_symbol", "Calls an exported function. Not while the guest is stopped inside a call.", []mcpParam{need("module_name", "Library"), need("symbol_name", "Name"), args, count("preview_size", "As call_function's")}, answer(func(a mcpArgs) (string, error) {
			m, err := s.module(a)
			if err != nil {
				return "", err
			}
			at, ok := m.Sym(a.text("symbol_name"))
			if !ok {
				return "", fmt.Errorf("no %s in %s", a.text("symbol_name"), m.Name)
			}
			return s.callGuest(at, a)
		})},

		{"allocate_memory", "Memory that can be read and written.", []mcpParam{count("size", "Bytes"), may("data", "What to put there, in hexadecimal")}, answer(func(a mcpArgs) (string, error) {
			b, err := hexBytes(a.text("data"))
			if err != nil {
				return "", err
			}
			n, _ := a.number("size")
			if n = max(n, len(b)); n <= 0 || n > emu.MaxMemReadLen {
				return "", errors.New("size, or data, is missing")
			}
			at := e.Malloc(uint64(n))
			if at == 0 {
				return "", errors.New("no memory left")
			}
			s.allocs[at] = uint64(n)
			return fmt.Sprintf("0x%x, %d bytes", at, n), e.WriteBytes(at, b)
		})},
		{"free_memory", "Gives back what allocate_memory gave.", []mcpParam{need("address", "Where")}, at(func(at uint64, _ mcpArgs) (string, error) {
			if _, ok := s.allocs[at]; !ok || !e.Free(at) {
				return "", fmt.Errorf("0x%x is not from allocate_memory", at)
			}
			delete(s.allocs, at)
			return "done", nil
		})},
		{"list_allocations", "What allocate_memory gave.", nil, answer(func(mcpArgs) (string, error) {
			var b strings.Builder
			for _, at := range slices.Sorted(maps.Keys(s.allocs)) {
				fmt.Fprintf(&b, "0x%x, %d bytes\n", at, s.allocs[at])
			}
			return b.String(), nil
		})},
		{"dump_module", "Writes a library to a file as it is in memory, after it has decrypted itself.", []mcpParam{need("module_name", "Library"), need("path", "File of this machine to create")}, answer(func(a mcpArgs) (string, error) {
			m, err := s.module(a)
			if err != nil {
				return "", err
			}
			return "written to " + a.text("path"), e.DumpModule(m, a.text("path"))
		})},
	}
}

func hexDump(at uint64, b []byte) string {
	var out strings.Builder
	for len(b) > 0 {
		row := b[:min(16, len(b))]
		text := []byte(nil)
		fmt.Fprintf(&out, "%08x:", at)
		for i := range 16 {
			if i >= len(row) {
				out.WriteString("   ")
				continue
			}
			fmt.Fprintf(&out, " %02x", row[i])
			if c := row[i]; c >= ' ' && c < 0x7f {
				text = append(text, c)
			} else {
				text = append(text, '.')
			}
		}
		fmt.Fprintf(&out, "  %s\n", text)
		b, at = b[len(row):], at+16
	}
	return out.String()
}

func (s *MCPServer) registers() string {
	var out bytes.Buffer
	s.d.Out = &out
	s.d.printRegs()
	return out.String()
}

// preview says what a value points to, if it does.
func (s *MCPServer) preview(v uint64) string {
	e := s.e
	b, err := e.be.MemRead(v, 1)
	if err != nil || v < 0x1000 {
		return ""
	}
	if m := e.ModuleAt(v); m != nil {
		return " " + e.NearestSym(e.abi.plain(v))
	}
	if c := b[0]; c >= ' ' && c < 0x7f {
		if text, err := e.ReadCStr(v); err == nil && len(text) > 2 {
			printable := !strings.ContainsFunc(text[:min(len(text), 64)], func(r rune) bool { return r < ' ' && r != '\n' && r != '\t' || r == 0xfffd })
			if printable {
				return " " + strconv.Quote(text[:min(len(text), 64)])
			}
		}
	}
	return ""
}

func (s *MCPServer) search(a mcpArgs) (string, error) {
	e := s.e
	var want, mask []byte
	if a.text("type") == "string" {
		want = []byte(a.text("pattern"))
		mask = bytes.Repeat([]byte{0xff}, len(want))
	} else {
		text := strings.ReplaceAll(a.text("pattern"), " ", "")
		for i := 0; i+1 < len(text); i += 2 {
			if text[i:i+2] == "??" {
				want, mask = append(want, 0), append(mask, 0)
				continue
			}
			v, err := strconv.ParseUint(text[i:i+2], 16, 8)
			if err != nil {
				return "", fmt.Errorf("pattern: %q", text[i:i+2])
			}
			want, mask = append(want, byte(v)), append(mask, 0xff)
		}
	}
	if len(want) == 0 {
		return "", errors.New("an empty pattern")
	}
	low, high := uint64(0), uint64(math.MaxUint64)
	if a.text("module_name") != "" {
		m, err := s.module(a)
		if err != nil {
			return "", err
		}
		low, high = m.Base, m.Base+m.Size()
	}
	for name, to := range map[string]*uint64{"start": &low, "end": &high} {
		if a.text(name) != "" {
			v, err := s.address(a, name)
			if err != nil {
				return "", err
			}
			*to = v
		}
	}
	limit, there := a.number("max_results")
	if !there {
		limit = mcpMaxResults
	}
	var b strings.Builder
	n := 0
	last := uint64(0) // some lines of the map cover the same pages
	for _, r := range e.mapEntries() {
		switch scope := a.text("scope"); {
		case r.perms[0] != 'r', scope == "stack" && r.label != "[stack]", scope == "heap" && (strings.HasPrefix(r.label, "/") || r.label == "[stack]" || r.perms[1] != 'w'):
			continue
		}
		lo, hi := max(r.lo, low, last), min(r.hi, high)
		for lo < hi {
			// In parts, with what may go from one to the next.
			part := min(hi-lo, 1<<20)
			d, err := e.be.MemRead(lo, min(part+uint64(len(want)-1), hi-lo))
			if err != nil {
				if part = 0x1000 - lo&0xfff; part >= hi-lo {
					break
				}
				if d, err = e.be.MemRead(lo, part); err != nil {
					lo += part
					continue
				}
			}
			for i := 0; i+len(want) <= len(d) && uint64(i) < part; i++ {
				if mask[0] == 0xff { // go fast to the first byte
					k := bytes.IndexByte(d[i:], want[0])
					if k < 0 {
						break
					}
					if i += k; i+len(want) > len(d) || uint64(i) >= part {
						break
					}
				}
				same := true
				for j := range want {
					if d[i+j]&mask[j] != want[j] {
						same = false
						break
					}
				}
				if !same {
					continue
				}
				if n++; n > limit {
					return b.String() + "(and more)", nil
				}
				at := lo + uint64(i)
				where := r.label
				if e.ModuleAt(at) != nil {
					where = e.NearestSym(at)
				}
				fmt.Fprintf(&b, "0x%x %s\n", at, where)
			}
			lo += part
		}
		last = max(last, r.hi)
	}
	if n == 0 {
		return "not found", nil
	}
	return b.String(), nil
}

func (s *MCPServer) stdString(at uint64, _ mcpArgs) (string, error) {
	e := s.e
	ptr := e.abi.ptr
	b, err := e.be.MemRead(at, 3*ptr)
	if err != nil {
		return "", err
	}
	var text []byte
	if b[0]&1 != 0 { // a long one: capacity, size, pointer
		n := e.abi.pointer(b[ptr:])
		if n > mcpMaxRead {
			return "", fmt.Errorf("its size would be %d: it is no std::string", n)
		}
		if text, err = e.be.MemRead(e.abi.pointer(b[2*ptr:]), n); err != nil {
			return "", err
		}
	} else if n := uint64(b[0] >> 1); n <= 3*ptr-2 {
		text = b[1 : 1+n]
	} else {
		return "", errors.New("it is no std::string")
	}
	return fmt.Sprintf("%d bytes: %q", len(text), text), nil
}

func (s *MCPServer) typed(at uint64, a mcpArgs) (string, error) {
	e := s.e
	kind := a.text("type")
	size := map[string]int{"int8": 1, "uint8": 1, "int16": 2, "uint16": 2, "int32": 4, "uint32": 4, "int64": 8, "uint64": 8, "float": 4, "double": 8, "pointer": int(e.abi.ptr)}[kind]
	if size == 0 {
		return "", fmt.Errorf("no type %q", kind)
	}
	n, there := a.number("count")
	if !there {
		n = 1
	}
	n = min(max(n, 1), 4096)
	b, err := e.be.MemRead(at, uint64(n*size))
	if err != nil {
		return "", err
	}
	var out strings.Builder
	for i := range n {
		v := binary.LittleEndian.Uint64(append(append([]byte(nil), b[i*size:(i+1)*size]...), make([]byte, 8)...))
		text := ""
		switch {
		case kind == "float":
			text = strconv.FormatFloat(float64(math.Float32frombits(uint32(v))), 'g', -1, 32)
		case kind == "double":
			text = strconv.FormatFloat(math.Float64frombits(v), 'g', -1, 64)
		case kind == "pointer":
			text = fmt.Sprintf("0x%x%s", v, s.preview(v))
		case kind[0] == 'u':
			text = strconv.FormatUint(v, 10)
		default:
			shift := 64 - 8*size
			text = strconv.FormatInt(int64(v<<shift)>>shift, 10)
		}
		fmt.Fprintf(&out, "0x%x: %s\n", at+uint64(i*size), text)
	}
	return out.String(), nil
}

func (s *MCPServer) callGuest(at uint64, a mcpArgs) (string, error) {
	e := s.e
	if s.paused {
		return "", errors.New("the guest is stopped inside a call: continue_execution first")
	}
	var values, scratch []uint64
	defer func() {
		for _, p := range scratch {
			e.Free(p)
		}
	}()
	list, _ := a["args"].([]any)
	for i, x := range list {
		text := fmt.Sprint(x)
		switch {
		case text == "null":
			values = append(values, 0)
		case strings.HasPrefix(text, "s:"):
			values = append(values, e.WriteCStringAlloc(text[2:]))
			scratch = append(scratch, values[i])
		case strings.HasPrefix(text, "b:"):
			b, err := hexBytes(text[2:])
			if err != nil {
				return "", err
			}
			values = append(values, e.WriteScratch(append(b, 0)[:max(len(b), 1)]))
			scratch = append(scratch, values[i])
		default:
			v, err := s.d.evalAddr(text, 0)
			if err != nil {
				return "", fmt.Errorf("argument %d: %q", i, text)
			}
			values = append(values, v)
		}
	}
	s.setOpen(false) // until it stops, or ends
	defer s.setOpen(true)
	r, err := e.CallFunc(e.CodeAddr(at), values...)
	if err != nil {
		return "", err
	}
	out := fmt.Sprintf("returned 0x%x (%d)%s", r, int64(r), s.preview(r))
	n, there := a.number("preview_size")
	if !there {
		n = 64
	}
	if n > 0 && r >= 0x1000 {
		if b, err := e.be.MemRead(r, uint64(min(n, mcpMaxRead))); err == nil {
			out += "\n" + hexDump(r, b)
		}
	}
	return out, nil
}

// ---- traces

func (s *MCPServer) traceRange(a mcpArgs) (begin, end, stopAt uint64, err error) {
	if begin, err = s.address(a, "begin"); err != nil {
		return
	}
	if end, err = s.address(a, "end"); err != nil {
		return
	}
	if end <= begin {
		return 0, 0, 0, errors.New("end is not after begin")
	}
	if a.text("break_on") != "" {
		stopAt, err = s.address(a, "break_on")
	}
	return
}

func (s *MCPServer) traceMemory(a mcpArgs, writes bool) (string, error) {
	begin, end, stopAt, err := s.traceRange(a)
	if err != nil {
		return "", err
	}
	e := s.e
	seen := func(kind string, at uint64, size int, value string) {
		pc, _ := e.be.RegRead(emu.RegPC)
		pc = e.abi.plain(pc)
		s.publish(fmt.Sprintf("%s 0x%x, %d bytes%s, by 0x%x %s", kind, at, size, value, pc, e.NearestSym(pc)), false)
		if stopAt != 0 && at <= stopAt && stopAt < at+uint64(size) {
			s.d.steps = 1 // after the instruction
		}
	}
	var off func()
	if writes {
		off, err = e.HookMemWrite(begin, end, func(_ *Hook, at uint64, size int, v int64) { seen("write", at, size, fmt.Sprintf(": 0x%x", uint64(v))) })
	} else {
		off, err = e.HookMemRead(begin, end, func(_ *Hook, at uint64, size int) {
			value := ""
			if b, err := e.be.MemRead(at, uint64(size)); err == nil {
				slices.Reverse(b)
				value = fmt.Sprintf(": 0x%x", b)
			}
			seen("read", at, size, value)
		})
	}
	if err != nil {
		return "", err
	}
	s.traces = append(s.traces, off)
	return fmt.Sprintf("tracing 0x%x to 0x%x until the next stop", begin, end), nil
}

func (s *MCPServer) traceCode(a mcpArgs) (string, error) {
	begin, end, stopAt, err := s.traceRange(a)
	if err != nil {
		return "", err
	}
	e := s.e
	names := &gpRegNames
	if e.abi.ptr == 4 {
		names = &gpRegNames32
	}
	var before [34]uint64
	known := false
	off, err := e.HookRange(e.abi.plain(begin), end, func(_ *Hook, pc uint64) {
		pc = e.abi.plain(pc)
		regs, _ := e.be.ReadGPRegs()
		var changed []string
		for i, v := range regs {
			if known && i != gpIdxPC && names[i] != "" && v != before[i] {
				changed = append(changed, fmt.Sprintf("%s=0x%x", names[i], v))
			}
		}
		before, known = regs, true
		in, _ := e.nextInsn(pc)
		s.publish(strings.TrimRight(fmt.Sprintf("0x%x %s  %s  %s", pc, e.NearestSym(pc), in.Text, strings.Join(changed, " ")), " "), false)
	})
	if err != nil {
		return "", err
	}
	if stopAt != 0 {
		s.d.tempBPs[e.abi.plain(stopAt)] = true
	}
	s.traces = append(s.traces, off)
	return fmt.Sprintf("tracing 0x%x to 0x%x until the next stop", begin, end), nil
}
