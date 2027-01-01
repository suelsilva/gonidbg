package emulator

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/suelsilva/gonidbg/internal/emu"
	"github.com/suelsilva/gonidbg/internal/kernel"
)

// Leak is memory that the guest asked for and has not given back.
type Leak struct {
	Kind  string // malloc, calloc...; or mmap
	Addr  uint64
	Size  uint64
	Stack []StackFrame // who asked for it, the innermost first
}

func (l Leak) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "0x%x: %d bytes of %s\n", l.Addr, l.Size, l.Kind)
	for i, f := range l.Stack {
		fmt.Fprintf(&b, "  #%-2d %s\n", i, f)
	}
	return b.String()
}

// LeakTracker keeps what the guest allocates, from TraceLeaks to Stop.
type LeakTracker struct {
	e       *Emulator
	blocks  map[uint64]Leak // of malloc
	maps    []Leak          // of mmap
	pending map[int]*allocation
	returns map[uint64]bool // where there is a hook for the end of a call
	remove  []func()
}

// allocation is a call of malloc, or of its kin, that has not returned.
type allocation struct {
	leak    Leak
	old     uint64 // of realloc
	out     uint64 // of posix_memalign: where it puts the address
	ret, sp uint64
}

// TraceLeaks keeps every block that the guest gets from malloc or from mmap, with the
// functions that asked for it. Stop gives those that were not freed.
func (e *Emulator) TraceLeaks() (*LeakTracker, error) {
	if e.leaks != nil {
		return nil, errors.New("leaks are being traced")
	}
	if !emu.HasCodeHooks(e.be) {
		return nil, fmt.Errorf("leaks need an engine with per-instruction hooks (current %q)", e.engine)
	}
	libc := e.FindModule("libc.so")
	if libc == nil {
		return nil, errors.New("there is no libc")
	}
	t := &LeakTracker{e: e, blocks: map[uint64]Leak{}, pending: map[int]*allocation{}, returns: map[uint64]bool{}}
	hook := func(name string, fn func(h *Hook)) error {
		at, ok := libc.Sym(name)
		if !ok {
			return nil // not in this version
		}
		off, err := e.HookAddr(e.abi.plain(at), fn)
		if err == nil {
			t.remove = append(t.remove, off)
		}
		return err
	}
	err := hook("free", func(h *Hook) {
		if t.pending[e.kctx.ThreadID()] == nil {
			delete(t.blocks, h.Arg(0))
		}
	})
	for name, size := range map[string]func(h *Hook) uint64{
		"malloc":         func(h *Hook) uint64 { return h.Arg(0) },
		"calloc":         func(h *Hook) uint64 { return h.Arg(0) * h.Arg(1) },
		"realloc":        func(h *Hook) uint64 { return h.Arg(1) },
		"memalign":       func(h *Hook) uint64 { return h.Arg(1) },
		"aligned_alloc":  func(h *Hook) uint64 { return h.Arg(1) },
		"posix_memalign": func(h *Hook) uint64 { return h.Arg(2) },
	} {
		err = cmp.Or(err, hook(name, func(h *Hook) { t.enter(h, name, size(h)) }))
	}
	if err != nil {
		t.Stop()
		return nil, err
	}
	e.leaks = t
	return t, nil
}

func (t *LeakTracker) enter(h *Hook, name string, size uint64) {
	tid := t.e.kctx.ThreadID()
	if p := t.pending[tid]; p != nil && h.SP() < p.sp {
		return // one of them calls another
	}
	a := &allocation{leak: Leak{Kind: name, Size: size, Stack: t.e.Backtrace()[1:]}, ret: t.e.abi.plain(h.LR()), sp: h.SP()}
	switch name {
	case "realloc":
		a.old = h.Arg(0)
	case "posix_memalign":
		a.out = h.Arg(0)
	}
	t.pending[tid] = a
	if t.returns[a.ret] || a.ret == t.e.abi.plain(sentinel) {
		return
	}
	off, err := t.e.HookAddr(a.ret, func(h *Hook) { t.leave(h, a.ret) })
	if err == nil {
		t.returns[a.ret] = true
		t.remove = append(t.remove, off)
	}
}

func (t *LeakTracker) leave(h *Hook, at uint64) {
	tid := t.e.kctx.ThreadID()
	a := t.pending[tid]
	if a == nil || a.ret != at || h.SP() < a.sp {
		return
	}
	delete(t.pending, tid)
	got := h.Reg(0)
	if a.out != 0 {
		if got != 0 {
			return
		}
		got, _ = t.e.ReadPointer(a.out)
	}
	if got == 0 {
		if a.old != 0 && a.leak.Size == 0 { // realloc(p, 0)
			delete(t.blocks, a.old)
		}
		return
	}
	delete(t.blocks, a.old)
	a.leak.Addr = got
	t.blocks[got] = a.leak
}

// called is told of the system calls that map memory, once they are done.
func (t *LeakTracker) called(num uint64, args [6]uint64) {
	ret, _ := t.e.be.RegRead(emu.RegX0)
	if t.e.abi.ptr == 4 {
		ret = uint64(int64(int32(ret)))
	}
	if int64(ret) < 0 && int64(ret) >= -4095 {
		return
	}
	if t.e.abi.ptr == 4 {
		ret &= 0xffffffff
	}
	page := func(n uint64) uint64 { return (n + 0xfff) &^ 0xfff }
	add := func(at, size uint64) {
		if t.pending[t.e.kctx.ThreadID()] == nil { // or it is malloc's own
			t.maps = append(t.maps, Leak{"mmap", at, page(size), t.e.Backtrace()})
		}
	}
	switch num {
	case kernel.SYS_mmap:
		t.unmap(ret, page(args[1])) // MAP_FIXED
		add(ret, args[1])
	case kernel.SYS_munmap:
		t.unmap(args[0], page(args[1]))
	case kernel.SYS_mremap:
		t.unmap(args[0], page(args[1]))
		add(ret, args[2])
	}
}

// unmap takes a range out of the blocks that have a part in it.
func (t *LeakTracker) unmap(at, size uint64) {
	var out []Leak
	for _, l := range t.maps {
		end := l.Addr + l.Size
		if at >= end || at+size <= l.Addr {
			out = append(out, l)
			continue
		}
		if at > l.Addr {
			before := l
			before.Size = at - l.Addr
			out = append(out, before)
		}
		if at+size < end {
			after := l
			after.Addr, after.Size = at+size, end-at-size
			out = append(out, after)
		}
	}
	t.maps = out
}

// Leaks are the blocks that nobody has freed so far, by address.
func (t *LeakTracker) Leaks() []Leak {
	out := slices.Clone(t.maps)
	for _, l := range t.blocks {
		out = append(out, l)
	}
	slices.SortFunc(out, func(a, b Leak) int { return cmp.Compare(a.Addr, b.Addr) })
	return out
}

// Stop ends the trace, and gives the leaks.
func (t *LeakTracker) Stop() []Leak {
	for _, off := range t.remove {
		off()
	}
	t.remove = nil
	if t.e.leaks == t {
		t.e.leaks = nil
	}
	return t.Leaks()
}
