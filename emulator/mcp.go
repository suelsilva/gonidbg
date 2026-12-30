package emulator

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sisi0318/gonidbg/internal/emu"
)

// MCPServer lets an AI agent debug the guest: the tools of the Model Context Protocol, over
// Streamable HTTP at /mcp. They have the names and the arguments of unidbg's.
//
// The guest and the emulator are only touched by the goroutine that runs them: a tool waits
// for the guest to stop at a breakpoint, or for Run.
type MCPServer struct {
	e    *Emulator
	d    *Debugger
	l    net.Listener
	http *http.Server

	commands chan *mcpCommand
	closing  chan struct{}
	pause    atomic.Bool

	mu       sync.Mutex
	open     bool // somebody takes commands
	stops    int
	lastStop string
	changed  chan struct{} // closed at each stop, and each event
	events   []string
	dropped  int
	guests   int // calls of the guest that commands are in

	// Only for the goroutine of the emulator.
	tools   []mcpTool
	traces  []func()
	allocs  map[uint64]uint64
	paused  bool
	current uint64 // the PC of the stop
}

type mcpCommand struct {
	fn        func() (text string, resume bool, err error)
	text      string
	err       error
	resumed   bool
	done      chan struct{}
	abandoned bool // nobody waits for it: with mu
}

type mcpParam struct {
	name, kind, about string
	required          bool
}

type mcpTool struct {
	name, about string
	params      []mcpParam
	run         func(a mcpArgs) (text string, resume bool, err error)
}

type mcpArgs map[string]any

const (
	mcpWait      = 20 * time.Second // after which a client would give up
	mcpMaxEvents = 10000
	mcpMaxPolled = 200
)

var mcpVersions = []string{"2025-03-26", "2025-06-18", "2025-11-25"}

const mcpInstructions = `gonidbg MCP: a debugger for native Android libraries, of ARM64 and ARM32, that run in an emulator.

- The guest is stopped, and every tool answers; or it runs, and only check_connection, pause and poll_events do.
- At a breakpoint, inside the guest, call_function and call_symbol are not available.
- continue_execution, step_* and the tools that call the guest wait for the stop they lead to, up to 20 s: a breakpoint, a fault, or the end of the call. Later than that, poll_events has it.
- trace_read, trace_write and trace_code last until the next stop, and poll_events gives what they saw.
- An address is hexadecimal, a symbol, or library.so+0x1234, with the offset that IDA and Ghidra show. An odd one of ARM32 code is of Thumb.
- The arguments of call_function and call_symbol are strings: "0x1234" or "1234", both hexadecimal; "s:text" for a C string; "b:48656c6c6f" for bytes; "null".`

// ServeMCP serves an agent at a TCP address, as "127.0.0.1:8765": its URL is then
// http://127.0.0.1:8765/mcp. Whoever reaches it controls the guest, so it is for this
// machine, and refuses what comes from a web page.
func (e *Emulator) ServeMCP(addr string) (*MCPServer, error) {
	d, err := e.NewDebugger()
	if err != nil {
		return nil, err
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		d.Detach()
		return nil, err
	}
	s := &MCPServer{e: e, d: d, l: l, commands: make(chan *mcpCommand), closing: make(chan struct{}), changed: make(chan struct{}), allocs: map[uint64]uint64{}}
	s.tools = s.builtin()
	d.stopped = s.stopped
	d.until = func(uint64) bool { return s.pause.Swap(false) }
	e.debugFault = func(f *faultInfo) bool {
		_ = e.be.RegWrite(emu.RegPC, f.pc)
		s.stop(e.abi.plain(f.pc), fmt.Sprintf("signal %d, address 0x%x", f.signo, f.addr))
		return false // the guest gets it when it goes on
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", s.serve)
	s.http = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.http.Serve(l) }()
	return s, nil
}

// URL is what an agent connects to.
func (s *MCPServer) URL() string { return "http://" + s.l.Addr().String() + "/mcp" }

// Break stops at an address, as if the agent had asked for it.
func (s *MCPServer) Break(addr uint64) { s.d.Break(addr) }

// AddTool adds a tool that runs the target, for the agent to do it as many times as it
// needs: run calls the guest, and returns what to say. params are names of texts.
func (s *MCPServer) AddTool(name, about string, params []string, run func(args map[string]string) (string, error)) {
	t := mcpTool{name: name, about: about + " (runs the target: set breakpoints and traces before)"}
	for _, p := range params {
		t.params = append(t.params, mcpParam{p, "string", "", false})
	}
	t.run = func(a mcpArgs) (string, bool, error) {
		if s.paused {
			return "", false, errors.New("the guest is stopped inside a call: continue_execution first")
		}
		text := map[string]string{}
		for _, p := range params {
			if v, ok := a[p]; ok {
				text[p] = fmt.Sprint(v)
			}
		}
		s.setOpen(false)
		defer s.setOpen(true)
		out, err := run(text)
		return out, false, err
	}
	s.mu.Lock()
	s.tools = append(slices.Clone(s.tools), t)
	s.mu.Unlock()
}

// Run takes what the agent asks for until ctx is done, or Close: with no code of the guest
// running, functions of it can be called.
func (s *MCPServer) Run(ctx context.Context) error {
	return s.loop(ctx)
}

// Close stops serving. A guest that is stopped goes on. It is for the goroutine that runs
// the guest; to end Run from another one, end its context.
func (s *MCPServer) Close() error {
	select {
	case <-s.closing:
		return nil
	default:
	}
	s.publish("the program ended", true)
	close(s.closing)
	s.clearTraces()
	s.e.debugFault = nil
	s.d.Detach()
	return s.http.Close()
}

// ---- the emulator's side

func (s *MCPServer) loop(ctx context.Context) error {
	s.setOpen(true)
	defer s.setOpen(false)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.closing:
			return nil
		case c := <-s.commands:
			c.text, c.resumed, c.err = c.fn()
			s.mu.Lock()
			late := c.abandoned
			close(c.done)
			s.mu.Unlock()
			if late {
				text := c.text
				if c.err != nil {
					text = "error: " + c.err.Error()
				}
				s.publish("tool_completed: "+text, true)
			}
			if c.resumed {
				return nil
			}
		}
	}
}

func (s *MCPServer) setOpen(open bool) {
	s.mu.Lock()
	s.open = open
	s.mu.Unlock()
}

// stopped is the debugger's, at a breakpoint or after a step.
func (s *MCPServer) stopped(pc uint64) { s.stop(pc, "breakpoint_hit") }

func (s *MCPServer) stop(pc uint64, why string) {
	select {
	case <-s.closing:
		return
	default:
	}
	s.clearTraces()
	s.d.until = func(uint64) bool { return s.pause.Swap(false) }
	s.pause.Store(false)
	was, at := s.paused, s.current
	s.paused, s.current = true, pc
	text := fmt.Sprintf("%s at 0x%x %s", why, pc, s.e.NearestSym(pc))
	if in, ok := s.e.nextInsn(pc); ok {
		text += "\n  " + in.Text
	}
	text += "\n" + s.registers()
	s.setOpen(true)
	s.publish(text, true)
	_ = s.loop(context.Background())
	s.paused, s.current = was, at
}

func (s *MCPServer) clearTraces() {
	for _, off := range s.traces {
		off()
	}
	s.traces = nil
}

// publish adds an event, which may be a stop.
func (s *MCPServer) publish(text string, stop bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.events) >= mcpMaxEvents && !stop {
		s.dropped++
		return
	}
	s.events = append(s.events, text)
	if stop {
		s.stops++
		s.lastStop = text
	}
	close(s.changed)
	s.changed = make(chan struct{})
}

// ---- the agent's side

// submit has a command run, and waits for what comes of it.
func (s *MCPServer) submit(ctx context.Context, fn func() (string, bool, error)) (string, error) {
	c := &mcpCommand{fn: fn, done: make(chan struct{})}
	s.mu.Lock()
	open, stops := s.open, s.stops
	s.mu.Unlock()
	if !open {
		return "", errors.New("the guest is running, or nobody runs it: pause stops it, and poll_events waits for a stop")
	}
	timeout := time.NewTimer(mcpWait)
	defer timeout.Stop()
	select {
	case s.commands <- c:
	case <-s.closing:
		return "", errors.New("the program ended")
	case <-ctx.Done():
		return "", ctx.Err()
	case <-timeout.C:
		return "", errors.New("another tool is running")
	}
	done := c.done
	for {
		s.mu.Lock()
		changed, last, came := s.changed, s.lastStop, s.stops != stops
		finished := false
		select {
		case <-c.done:
			finished = true
		default:
		}
		if came && (!finished || c.resumed) { // it stopped on the way, or that is what it was for
			c.abandoned = !finished
			s.mu.Unlock()
			return last, nil
		}
		s.mu.Unlock()
		if finished && !c.resumed {
			return c.text, c.err
		}
		if finished {
			done = nil
		}
		select {
		case <-done:
		case <-changed:
		case <-ctx.Done():
			return "", s.abandon(c)
		case <-timeout.C:
			_ = s.abandon(c)
			return "still running: poll_events waits for the stop", nil
		}
	}
}

func (s *MCPServer) abandon(c *mcpCommand) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c.abandoned = true
	return errors.New("nobody waits for it")
}

func (s *MCPServer) poll(ctx context.Context, wait time.Duration) string {
	timeout := time.NewTimer(wait)
	defer timeout.Stop()
	for {
		s.mu.Lock()
		if n := min(len(s.events), mcpMaxPolled); n > 0 {
			out := strings.Join(s.events[:n], "\n")
			s.events = slices.Clone(s.events[n:])
			if left := len(s.events); left > 0 {
				out += fmt.Sprintf("\n(%d more)", left)
			}
			if s.dropped > 0 {
				out += fmt.Sprintf("\n(%d were lost: too many)", s.dropped)
				s.dropped = 0
			}
			s.mu.Unlock()
			return out
		}
		changed := s.changed
		s.mu.Unlock()
		select {
		case <-changed:
		case <-timeout.C:
			return "no events"
		case <-ctx.Done():
			return "no events"
		case <-s.closing:
			return "the program ended"
		}
	}
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// local says whether a name in a request is of this machine: a web page that sends one here
// has its own.
func local(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

func (s *MCPServer) serve(w http.ResponseWriter, r *http.Request) {
	if origin := r.Header.Get("Origin"); origin != "" {
		if u, err := url.Parse(origin); err != nil || !local(u.Host) {
			http.Error(w, "from another site", http.StatusForbidden)
			return
		}
	}
	if at, ok := s.l.Addr().(*net.TCPAddr); ok && at.IP.IsLoopback() && !local(r.Host) {
		http.Error(w, "for another host", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost { // there is no stream of our own, nor sessions
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "only POST", http.StatusMethodNotAllowed)
		return
	}
	var m rpcMessage
	reply := func(status int, result any, err *rpcError) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		id := m.ID
		if id == nil {
			id = json.RawMessage("null")
		}
		_ = json.NewEncoder(w).Encode(rpcMessage{JSONRPC: "2.0", ID: id, Result: result, Error: err})
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&m); err != nil {
		reply(http.StatusBadRequest, nil, &rpcError{-32700, "not a message: " + err.Error()})
		return
	}
	if m.ID == nil || m.Method == "" { // a notification, or an answer
		w.WriteHeader(http.StatusAccepted)
		return
	}
	switch m.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(m.Params, &p)
		if !slices.Contains(mcpVersions, p.ProtocolVersion) {
			p.ProtocolVersion = mcpVersions[len(mcpVersions)-1]
		}
		reply(http.StatusOK, map[string]any{
			"protocolVersion": p.ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "gonidbg", "version": "1"},
			"instructions":    mcpInstructions,
		}, nil)
	case "ping":
		reply(http.StatusOK, map[string]any{}, nil)
	case "tools/list":
		reply(http.StatusOK, map[string]any{"tools": s.schemas()}, nil)
	case "tools/call":
		var p struct {
			Name      string  `json:"name"`
			Arguments mcpArgs `json:"arguments"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			reply(http.StatusOK, nil, &rpcError{-32602, err.Error()})
			return
		}
		text, known, err := s.call(r.Context(), p.Name, p.Arguments)
		if !known {
			reply(http.StatusOK, nil, &rpcError{-32602, "no tool " + p.Name})
			return
		}
		if err != nil {
			text = err.Error()
		}
		reply(http.StatusOK, map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": err != nil}, nil)
	default:
		reply(http.StatusOK, nil, &rpcError{-32601, "no method " + m.Method})
	}
}

func (s *MCPServer) allTools() []mcpTool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tools
}

func (s *MCPServer) schemas() []any {
	var out []any
	for _, t := range s.allTools() {
		properties, required := map[string]any{}, []string{}
		for _, p := range t.params {
			v := map[string]any{"type": p.kind}
			if p.about != "" {
				v["description"] = p.about
			}
			if p.kind == "array" {
				v["items"] = map[string]any{"type": "string"}
			}
			properties[p.name] = v
			if p.required {
				required = append(required, p.name)
			}
		}
		schema := map[string]any{"type": "object", "properties": properties}
		if len(required) > 0 {
			schema["required"] = required
		}
		out = append(out, map[string]any{"name": t.name, "description": t.about, "inputSchema": schema})
	}
	return out
}

func (s *MCPServer) call(ctx context.Context, name string, a mcpArgs) (text string, known bool, err error) {
	i := slices.IndexFunc(s.allTools(), func(t mcpTool) bool { return t.name == name })
	if i < 0 {
		return "", false, nil
	}
	t := s.allTools()[i]
	for _, p := range t.params {
		if v, there := a[p.name]; p.required && (!there || v == nil || v == "") {
			return "", true, fmt.Errorf("%s is missing", p.name)
		}
	}
	switch name { // these answer whatever the guest does
	case "check_connection":
		return s.status(), true, nil
	case "poll_events":
		ms, there := a.number("timeout_ms")
		if !there {
			ms = 10000
		}
		return s.poll(ctx, min(time.Duration(ms)*time.Millisecond, mcpWait)), true, nil
	case "pause":
		s.mu.Lock()
		open, stops := s.open, s.stops
		s.mu.Unlock()
		if open {
			return "it is stopped", true, nil
		}
		s.pause.Store(true)
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			s.mu.Lock()
			came, last := s.stops != stops, s.lastStop
			s.mu.Unlock()
			if came {
				return last, true, nil
			}
		}
		s.pause.Store(false)
		return "", true, errors.New("no code of the guest is running")
	}
	text, err = s.submit(ctx, func() (string, bool, error) { return t.run(a) })
	return text, true, err
}

func (s *MCPServer) status() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	kind := "ARM64"
	if s.e.abi.ptr == 4 {
		kind = "ARM32"
	}
	return fmt.Sprintf("Android %s, engine %s\nstopped=%v events=%d", kind, s.e.engine, s.open, len(s.events))
}

// ---- arguments

func (a mcpArgs) text(name string) string {
	switch v := a[name].(type) {
	case nil:
		return ""
	case string:
		return v
	case float64:
		return strconv.FormatInt(int64(v), 10)
	default:
		return fmt.Sprint(v)
	}
}

// number is decimal, as JSON's, or with 0x.
func (a mcpArgs) number(name string) (int, bool) {
	switch v := a[name].(type) {
	case float64:
		return int(v), true
	case string:
		if n, err := strconv.ParseInt(v, 0, 64); err == nil {
			return int(n), true
		}
	}
	return 0, false
}

func (a mcpArgs) flag(name string) bool {
	v, _ := a[name].(bool)
	return v || a[name] == "true"
}

func (s *MCPServer) address(a mcpArgs, name string) (uint64, error) {
	text := a.text(name)
	if lib, symbol, both := strings.Cut(text, "!"); both { // as this server writes them
		symbol, plus, _ := strings.Cut(symbol, "+")
		m := s.e.FindModule(lib)
		at, ok := m.Sym(symbol)
		if !ok {
			return 0, fmt.Errorf("no %s in %s", symbol, lib)
		}
		by, _ := parseUintAuto("0" + plus)
		return at + by, nil
	}
	v, err := s.d.evalAddr(text, s.current)
	if err != nil {
		return 0, fmt.Errorf("%s: %q is not an address, nor a symbol", name, text)
	}
	return v, nil
}

func (s *MCPServer) module(a mcpArgs) (*Module, error) {
	name := a.text("module_name")
	if m := s.e.FindModule(name); m != nil {
		return m, nil
	}
	return nil, fmt.Errorf("no module %q: list_modules has them", name)
}

func hexBytes(text string) ([]byte, error) {
	b, err := hex.DecodeString(strings.ReplaceAll(strings.TrimPrefix(text, "0x"), " ", ""))
	if err != nil {
		return nil, fmt.Errorf("%q is not bytes in hexadecimal", text)
	}
	return b, nil
}
