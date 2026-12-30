package kernel

import (
	"maps"
	"slices"
)

// What the kernel knows of the threads that are traced with ptrace. The emulator, which has
// the registers, does the calls (emulator/ptrace.go); this is who traces whom, what a
// tracer is to be told, and what happens when one of the two ends.

// Tracee is a thread that a process traces.
type Tracee struct {
	Tid    int
	Of     int // its process
	Tracer int // the process that does

	Options uint64
	Seized  bool
	Mode    int    // how it goes on: a Trace constant
	Message uint64 // PTRACE_GETEVENTMSG

	Stopped bool
	Status  int     // of the stop, as wait gives it from bit 8 on: the signal, and an event
	Info    SigInfo // of a stop for a signal
	told    bool

	Inject SigInfo // the signal to go on with; Signo 0: none
	// Interrupt: PTRACE_INTERRUPT has asked for a stop.
	Interrupt bool

	// Call is which side of a system call it has stopped at, if one: 1 before, 2 after.
	Call     int
	InCall   bool // it stopped before the call that it makes
	Renamed  bool // the tracer has it make another call than the register says: Number
	Number   uint64
	Finished bool // that call has ended, or the step, and it is to stop for that
	ToldExit bool // PTRACE_EVENT_EXIT
	Forked   bool // it waits in vfork, and is to stop after that
	Asked    bool // PTRACE_EVENT_SECCOMP, for the call that it makes

	ended bool
	end   int // the status it ended with
}

// How a tracee goes on.
const (
	TraceCont = iota
	TraceSyscall
	TraceStep
)

// PTRACE_O_ options, and the events they turn on.
const (
	TraceSysGood  = 1
	traceExitKill = 0x100000

	EventFork, EventVfork, EventClone, EventVforkDone, EventExit, EventSeccomp, EventStop = 1, 2, 3, 5, 6, 7, 128

	cldTrapped = 4
)

// Wants reports whether an event stops the thread.
func (t *Tracee) Wants(event int) bool { return t.Options&(1<<event) != 0 }

// Traced is the running thread if it is traced, or nil.
func (c *Context) Traced() *Tracee {
	if len(c.tracees) == 0 {
		return nil
	}
	return c.tracees[c.tid()]
}

// TraceeOf is a thread that is traced, or nil.
func (c *Context) TraceeOf(tid int) *Tracee {
	if t := c.tracees[tid]; t != nil && !t.ended {
		return t
	}
	return nil
}

// TracerOf is the process that traces a thread, or 0.
func (c *Context) TracerOf(tid int) int {
	if t := c.TraceeOf(tid); t != nil {
		return t.Tracer
	}
	return 0
}

// MayTrace reports whether the process that runs may look into another: they have the same
// user, but one that is not dumpable keeps everybody out.
func (c *Context) MayTrace(p *Process) bool {
	return p.Pid == c.Pid || p.prctl[prGetDumpable] == 1
}

// Trace makes a thread of a process a tracee.
func (c *Context) Trace(tracer, of, tid int) *Tracee {
	t := &Tracee{Tid: tid, Of: of, Tracer: tracer}
	set(&c.tracees, tid, t)
	return t
}

// StopTracee stops a thread for its tracer to see.
func (c *Context) StopTracee(t *Tracee, status int, info SigInfo) {
	t.Stopped, t.Status, t.Info, t.told = true, status, info, false
	t.Interrupt = false
	c.tellTracer(t, SigInfo{Signo: SIGCHLD, Code: cldTrapped, Pid: t.Tid, Value: uint64(status)})
}

func (c *Context) tellTracer(t *Tracee, info SigInfo) {
	p := c.processOf(t.Tracer)
	if p == nil || p.ended || t.Stopped && p.sig.actions[SIGCHLD].Flags&1 != 0 { // SA_NOCLDSTOP
		return
	}
	c.as(p, func() { c.raise(0, info) })
}

// ResumeTracee lets it go on, with a signal if signo is not 0.
func (c *Context) ResumeTracee(t *Tracee, mode, signo int) {
	if signo != 0 {
		if t.Info.Signo != signo {
			t.Info = SigInfo{Signo: signo, Code: siUser, Pid: t.Tracer}
		}
		t.Inject = t.Info
	}
	t.Stopped, t.Mode, t.Call, t.Info = false, mode, 0, SigInfo{}
}

// Detach ends the tracing.
func (c *Context) Detach(t *Tracee) {
	t.Options, t.Interrupt, t.Finished = 0, false, false
	delete(c.tracees, t.Tid)
	if signo := t.Inject.Signo; signo != 0 { // which it now gets like any other
		if p := c.processOf(t.Of); p != nil && !p.ended {
			c.as(p, func() { c.raise(t.Tid, t.Inject) })
		}
	}
}

// RaiseIn sends a signal to another process, or to a thread of it if tid is not 0.
func (c *Context) RaiseIn(p *Process, tid int, info SigInfo) {
	if !p.ended {
		c.as(p, func() { c.raise(tid, info) })
	}
}

// MaskOf is the signals that a thread of another process has blocked.
func (c *Context) MaskOf(p *Process, tid int) (mask uint64) {
	c.as(p, func() { mask = c.sig.masks[tid] })
	return mask
}

func (c *Context) SetMaskOf(p *Process, tid int, mask uint64) {
	c.as(p, func() { set(&c.sig.masks, tid, mask&^(sigBit(SIGKILL)|sigBit(SIGSTOP))) })
}

// endTracee notes how a traced thread ended, for its tracer to ask.
func (c *Context) endTracee(tid, status int) {
	t := c.TraceeOf(tid)
	if t == nil {
		return
	}
	p := c.processOf(t.Tracer)
	if p == nil || p.ended {
		delete(c.tracees, tid)
		return
	}
	t.ended, t.end, t.Stopped, t.told = true, status, false, false
	info := SigInfo{Signo: SIGCHLD, Code: cldExited, Pid: tid, Value: uint64(status >> 8 & 0xff)}
	if status&0x7f != 0 {
		info.Code, info.Value = cldKilled, uint64(status&0x7f)
	}
	c.tellTracer(t, info)
}

// endTracing is the part of End for a process that traces, or is traced.
func (c *Context) endTracing() {
	for _, tid := range slices.Sorted(maps.Keys(c.tracees)) {
		t := c.tracees[tid]
		switch {
		case t.Tracer == c.Pid:
			delete(c.tracees, tid)
			if p := c.processOf(t.Of); p != nil && !p.ended && t.Options&traceExitKill != 0 {
				c.as(p, func() { c.raise(0, SigInfo{Signo: SIGKILL, Code: siUser, Pid: c.Pid}) })
			}
		case t.Of == c.Pid && !t.ended:
			if status, _, _ := c.status(); tid != c.Pid || t.Tracer != c.ParentPid {
				c.endTracee(tid, status)
			} else {
				delete(c.tracees, tid) // its parent is told anyway
			}
		}
	}
}

// tracedByOther reports whether somebody else is to be told first of the end of a process.
func (c *Context) tracedByOther(p *Process) bool {
	t := c.tracees[p.Pid]
	return t != nil && t.ended && t.Tracer != p.ParentPid
}

// stopOf finds a tracee of the process that runs with something to tell. any is false if
// there is none that the wait is for.
func (c *Context) stopOf(which func(*Process) bool) (found *Tracee, any bool) {
	for _, tid := range slices.Sorted(maps.Keys(c.tracees)) {
		t := c.tracees[tid]
		if t.Tracer != c.Pid {
			continue
		}
		as := Process{Pid: tid, group: tid}
		if p := c.processOf(t.Of); p != nil {
			as.group = p.groupID()
		}
		if !which(&as) {
			continue
		}
		any = true
		if (t.Stopped || t.ended) && !t.told && found == nil {
			found = t
		}
	}
	return found, any
}

// status is what wait gives for a tracee, with the code and the value of a siginfo_t.
func (t *Tracee) status() (status, code, value int) {
	switch {
	case t.ended && t.end&0x7f != 0:
		return t.end, cldKilled, t.end & 0x7f
	case t.ended:
		return t.end, cldExited, t.end >> 8
	}
	return t.Status<<8 | 0x7f, cldTrapped, t.Status
}

func (c *Context) toldOfTracee(t *Tracee, options uint64) {
	if options&waitKeep != 0 {
		return
	}
	t.told = true
	if !t.ended {
		return
	}
	delete(c.tracees, t.Tid)
	if p := c.processOf(t.Tid); p != nil && p.ended { // now it is its parent's turn
		c.as(p, func() { c.tellParent(cldExited) })
		c.forgetOrphans()
	}
}

func copyTracees(in map[int]*Tracee) map[int]*Tracee {
	if in == nil {
		return nil
	}
	out := make(map[int]*Tracee, len(in))
	for tid, t := range in {
		c := *t
		out[tid] = &c
	}
	return out
}
