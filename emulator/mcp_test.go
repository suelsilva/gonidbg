package emulator

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type mcpClient struct {
	t   *testing.T
	url string
	id  int
}

func (c *mcpClient) post(headers map[string]string, body string) (int, string) {
	c.t.Helper()
	r, err := http.NewRequest(http.MethodPost, c.url, strings.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range headers {
		if k == "Host" {
			r.Host = v
		}
		r.Header.Set(k, v)
	}
	w, err := http.DefaultClient.Do(r)
	if err != nil {
		c.t.Fatal(err)
	}
	defer w.Body.Close()
	out, _ := io.ReadAll(w.Body)
	return w.StatusCode, string(out)
}

func (c *mcpClient) rpc(method string, params any, result any) *rpcError {
	c.t.Helper()
	c.id++
	p, _ := json.Marshal(params)
	status, out := c.post(nil, fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":%q,"params":%s}`, c.id, method, p))
	var m struct {
		ID     int
		Result json.RawMessage
		Error  *rpcError
	}
	if err := json.Unmarshal([]byte(out), &m); err != nil || status != 200 || m.ID != c.id {
		c.t.Fatalf("%s: %d %s", method, status, out)
	}
	if m.Error == nil {
		if err := json.Unmarshal(m.Result, result); err != nil {
			c.t.Fatal(err)
		}
	}
	return m.Error
}

func (c *mcpClient) tool(name string, pairs ...any) (string, bool) {
	c.t.Helper()
	args := map[string]any{}
	for i := 0; i < len(pairs); i += 2 {
		args[pairs[i].(string)] = pairs[i+1]
	}
	var r struct {
		Content []struct{ Type, Text string }
		IsError bool
	}
	if err := c.rpc("tools/call", map[string]any{"name": name, "arguments": args}, &r); err != nil {
		c.t.Fatalf("%s: %v", name, err)
	}
	return r.Content[0].Text, !r.IsError
}

// want asks for an answer with all of these in it.
func (c *mcpClient) want(parts []string, name string, pairs ...any) string {
	c.t.Helper()
	text, ok := c.tool(name, pairs...)
	for _, p := range parts {
		if !ok || !strings.Contains(text, p) {
			c.t.Errorf("%s %v: %q, want %q (%v)", name, pairs, text, p, ok)
		}
	}
	return text
}

func (c *mcpClient) refuse(part, name string, pairs ...any) {
	c.t.Helper()
	if text, ok := c.tool(name, pairs...); ok || !strings.Contains(text, part) {
		c.t.Errorf("%s %v: %q (%v), want it to fail with %q", name, pairs, text, ok, part)
	}
}

func serveMCP(t *testing.T, lib string) (*Emulator, *MCPServer, *mcpClient) {
	t.Helper()
	e := bootNDK(t, lib, nil)
	s, err := e.ServeMCP("127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	ended := make(chan struct{})
	t.Cleanup(func() { s.Close(); <-ended })
	s.AddTool("twice", "Runs outer two times.", []string{"with"}, func(a map[string]string) (string, error) {
		var out []string
		for range 2 {
			r, err := e.CallSymbol("outer", uint64(len(a["with"])))
			if err != nil {
				return "", err
			}
			out = append(out, fmt.Sprint(r))
		}
		return strings.Join(out, ","), nil
	})
	go func() {
		defer close(ended)
		_ = s.Run(context.Background())
	}()
	return e, s, &mcpClient{t: t, url: s.URL()}
}

func TestMCP(t *testing.T) {
	for _, lib := range debuggedLibs {
		t.Run(lib, func(t *testing.T) {
			e, _, c := serveMCP(t, lib)
			var hello struct {
				ProtocolVersion, Instructions string
				Capabilities                  struct{ Tools *struct{} }
			}
			c.rpc("initialize", map[string]any{"protocolVersion": "2025-06-18"}, &hello)
			if hello.ProtocolVersion != "2025-06-18" || hello.Capabilities.Tools == nil || hello.Instructions == "" {
				t.Errorf("%+v", hello)
			}
			if status, out := c.post(nil, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); status != 202 || out != "" {
				t.Errorf("a notification: %d %s", status, out)
			}
			var list struct {
				Tools []struct {
					Name        string
					InputSchema struct {
						Type       string
						Properties map[string]struct{ Type string }
						Required   []string
					}
				}
			}
			c.rpc("tools/list", struct{}{}, &list)
			names := map[string]bool{}
			for _, tool := range list.Tools {
				names[tool.Name] = true
				if tool.InputSchema.Type != "object" {
					t.Errorf("%+v", tool)
				}
				for _, r := range tool.InputSchema.Required {
					if tool.InputSchema.Properties[r].Type == "" {
						t.Errorf("%s needs %s, which it does not have", tool.Name, r)
					}
				}
			}
			if len(names) < 40 || !names["twice"] || !names["search_memory"] {
				t.Errorf("%d tools", len(names))
			}

			// With nothing running.
			c.want([]string{"stopped=true"}, "check_connection")
			c.want([]string{"returned 0x34 (52)"}, "call_symbol", "module_name", lib, "symbol_name", "outer", "args", []string{"4"})
			c.refuse("no nothing", "call_symbol", "module_name", lib, "symbol_name", "nothing")
			c.refuse("not stopped inside", "continue_execution")
			c.refuse("is missing", "read_memory")
			c.want([]string{lib}, "list_modules", "filter", "DEBUG")
			c.want([]string{"needs", "libc.so"}, "get_module_info", "module_name", lib)
			c.want([]string{"leaf", "middle"}, "list_exports", "module_name", lib)
			counter, _ := e.Sym("counter")
			at := fmt.Sprintf("0x%x", counter)
			c.want([]string{at, "counter"}, "find_symbol", "symbol_name", "counter", "module_name", lib)
			c.want([]string{lib + "!counter+0x0"}, "find_symbol", "address", at)
			c.want([]string{"4 bytes"}, "write_memory", "address", "counter", "hex_bytes", "2a000000")
			c.want([]string{": 42\n"}, "read_typed", "address", "counter", "type", "int32")
			c.want([]string{": 1.5\n"}, "read_typed", "address", "number", "type", "double")
			c.want([]string{"2a 00 00 00 "}, "read_memory", "address", at, "size", 4)
			mem := c.want([]string{"5 bytes"}, "allocate_memory", "data", "68656c6c6f")
			where, _, _ := strings.Cut(mem, ",")
			c.want([]string{`"hello"`}, "read_string", "address", where)
			c.want([]string{where}, "search_memory", "pattern", "hello", "type", "string")
			c.want([]string{where}, "search_memory", "pattern", "68 ?? 6c6c", "start", where)
			c.want([]string{where}, "list_allocations")
			c.want(nil, "free_memory", "address", where)
			c.refuse("not from", "free_memory", "address", where)
			c.want([]string{","}, "twice", "with", "x")

			pointer := func(vs ...uint64) string {
				var b []byte
				for _, v := range vs {
					b = e.abi.appendPointer(b, v)
				}
				return fmt.Sprintf("0x%x", e.WriteScratch(b))
			}
			where2 := pointer(counter)
			text := e.WriteCStringAlloc("hello, world")
			long, none := pointer(0x21, 12, text), pointer(0x21, 1<<20, text)
			short := pointer(4|'h'<<8|'i'<<16, 0, 0)

			// Stopped inside a call.
			c.want([]string{"leaf"}, "add_breakpoint_by_symbol", "module_name", lib, "symbol_name", "leaf")
			c.want([]string{"leaf"}, "list_breakpoints")
			c.want(nil, "write_memory", "address", "counter", "hex_bytes", "05000000")
			c.want([]string{"breakpoint_hit", lib + "!leaf"}, "call_symbol", "module_name", lib, "symbol_name", "outer", "args", []string{"4"})
			stack := c.want([]string{"leaf", "middle", "outer"}, "get_callstack")
			if strings.Count(stack, "\n") != 3 {
				t.Errorf("stack %s", stack)
			}
			c.want([]string{" = 0x4"}, "get_register", "name", map[bool]string{true: "R0", false: "X0"}[strings.Contains(lib, "32")])
			c.want([]string{"> 0x"}, "disassemble", "address", ".", "count", 3)
			c.want([]string{"main, running"}, "get_threads")
			c.refuse("stopped inside", "call_function", "address", "leaf")
			c.refuse("stopped inside", "twice")
			c.want([]string{"leaf+0x"}, "step_into")
			c.want([]string{"middle+0x"}, "step_out")
			c.want([]string{" = " + at, "counter"}, "read_pointer", "address", where2, "depth", 1)
			c.want([]string{`12 bytes: "hello, world"`}, "read_std_string", "address", long)
			c.want([]string{`2 bytes: "hi"`}, "read_std_string", "address", short)
			c.refuse("no std::string", "read_std_string", "address", none)
			c.want([]string{"tracing"}, "trace_read", "begin", at, "end", fmt.Sprintf("0x%x", counter+4))
			c.want([]string{"breakpoint_hit"}, "next_block")
			c.want([]string{"tracing"}, "trace_write", "begin", at, "end", fmt.Sprintf("0x%x", counter+4))
			leaf, _ := e.Sym("leaf")
			leaf = e.abi.plain(leaf)
			c.want([]string{"tracing"}, "trace_code", "begin", fmt.Sprintf("0x%x", leaf), "end", fmt.Sprintf("0x%x", leaf+8))
			for { // forget what came before
				if text, _ := c.tool("poll_events", "timeout_ms", 0); text == "no events" {
					break
				}
			}
			c.want([]string{"breakpoint_hit", "leaf"}, "continue_execution")
			c.want([]string{"write " + at + ", 4 bytes: 0xe, by", "middle", "leaf"}, "poll_events", "timeout_ms", 0)
			c.want([]string{"removed"}, "remove_breakpoint", "address", "leaf")
			c.want([]string{"tool_completed: returned 0x34"}, "continue_execution")
			c.want([]string{"none"}, "list_breakpoints")
			c.want([]string{"stopped=true"}, "check_connection")

			// A fault is a stop too.
			c.want([]string{"signal 11", "broken"}, "call_symbol", "module_name", lib, "symbol_name", "broken", "args", []string{"10"})
			if text, _ := c.tool("continue_execution"); !strings.Contains(text, "tool_completed: error") {
				t.Error(text)
			}
		})
	}
}

func TestMCPRefuses(t *testing.T) {
	_, s, c := serveMCP(t, "debugged.so")
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	for _, tc := range []struct {
		headers map[string]string
		status  int
	}{
		{nil, 200}, {map[string]string{"Origin": "http://localhost:3000"}, 200}, {map[string]string{"Origin": "https://example.com"}, 403},
		{map[string]string{"Origin": "null"}, 403}, {map[string]string{"Host": "example.com"}, 403}, {map[string]string{"Host": "localhost:1"}, 200},
	} {
		if status, out := c.post(tc.headers, ping); status != tc.status {
			t.Errorf("%v: %d %s", tc.headers, status, out)
		}
	}
	if status, _ := c.post(nil, "nonsense"); status != 400 {
		t.Errorf("nonsense: %d", status)
	}
	if r, err := http.Get(s.URL()); err != nil || r.StatusCode != 405 {
		t.Errorf("GET: %v %v", r, err)
	}
	var none struct{}
	if err := c.rpc("nothing/here", none, &none); err == nil || err.Code != -32601 {
		t.Errorf("%+v", err)
	}
	if err := c.rpc("tools/call", map[string]any{"name": "nothing"}, &none); err == nil || err.Code != -32602 {
		t.Errorf("%+v", err)
	}
}

func TestMCPPause(t *testing.T) {
	e, _, c := serveMCP(t, "debugged.so")
	c.want(nil, "write_memory", "address", "leaf", "hex_bytes", "00000014") // b .
	c.want(nil, "add_breakpoint", "address", "middle")
	c.want([]string{"middle"}, "call_symbol", "module_name", "debugged.so", "symbol_name", "outer", "args", []string{"1"})
	went := make(chan string)
	go func() {
		text, _ := (&mcpClient{t: t, url: c.url, id: 100}).tool("continue_execution")
		went <- text
	}()
	time.Sleep(30 * time.Millisecond)
	c.want([]string{"stopped=false"}, "check_connection")
	c.refuse("running", "get_registers")
	c.want([]string{"leaf"}, "pause")
	if text := <-went; !strings.Contains(text, "leaf") {
		t.Error(text)
	}
	leaf, _ := e.Sym("leaf")
	c.want(nil, "set_register", "name", "PC", "value", fmt.Sprintf("0x%x", leaf+8)) // its ret
	c.want([]string{"middle"}, "continue_execution")
	c.want(nil, "write_memory", "address", "leaf", "hex_bytes", "c0035fd6")
	c.want([]string{"tool_completed: returned"}, "continue_execution")
}

// A library that changes its own code is written as it is, and can be loaded again.
func TestDumpModule(t *testing.T) {
	for _, lib := range debuggedLibs {
		e := bootNDK(t, lib, nil)
		original, err := os.ReadFile("testdata/" + lib)
		if err != nil {
			t.Fatal(err)
		}
		m := e.MainModule()
		same, err := e.ModuleBytes(m)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(same, original) {
			n := 0
			for i := range same {
				if same[i] != original[i] {
					n++
				}
			}
			t.Errorf("%s: %d bytes differ, with nothing changed", lib, n)
		}
		leaf, _ := e.Sym("leaf")
		code := []byte{0x40, 0x05, 0x80, 0x52, 0xc0, 0x03, 0x5f, 0xd6} // mov w0, #42; ret
		if e.abi.ptr == 4 {
			code = []byte{42, 0x20, 0x70, 0x47} // movs r0, #42; bx lr
		}
		counter, _ := e.Sym("counter")
		if e.WriteBytes(e.abi.plain(leaf), code) != nil || e.WriteU32(counter, 100) != nil {
			t.Fatal("cannot write")
		}
		path := filepath.Join(t.TempDir(), "dumped.so")
		if err := e.DumpModule(m, path); err != nil {
			t.Fatal(err)
		}
		again := bootNDK(t, lib, func(c *Config) { c.SOPath = path })
		if got, err := again.CallSymbol("middle", 5); err != nil || got != 43 {
			t.Errorf("%s: %d, %v", lib, got, err)
		}
		// The same, of a library that has no file.
		bytesOf, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		m2, err := again.LoadModuleBytes(bytesOf, "from memory")
		if err != nil {
			t.Fatal(err)
		}
		if b, err := again.ModuleBytes(m2); err != nil || !bytes.Equal(b, bytesOf) {
			t.Errorf("%s: from memory: %d bytes, %v", lib, len(b), err)
		}
		if _, err := again.ModuleBytes(nil); err == nil {
			t.Error("of no module")
		}
		if at, _ := again.Sym("counter"); func() uint32 { v, _ := again.ReadU32(at); return v }() != 105 {
			t.Errorf("%s: its data are not there", lib)
		}
	}
}
