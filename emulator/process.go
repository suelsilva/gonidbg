package emulator

import (
	"maps"
	"slices"

	"github.com/suelsilva/gonidbg/dvm"
	"github.com/suelsilva/gonidbg/internal/emu"
	"github.com/suelsilva/gonidbg/internal/kernel"
	"github.com/suelsilva/gonidbg/internal/memory"
)

// Processes that the guest creates (fork, vfork, clone). Each has its memory and what the
// kernel has of it; its threads are fibers like the others, and run when they do: while
// the one that was called waits, or in RunThreads. Only one is in place at a time, and the
// scheduler changes it (enter).
//
// The Java side is one for all, as nothing of it runs in a process made by fork.

// Command is a program that the guest runs. See Config.Exec.
type Command = kernel.Command

type process struct {
	child  bool // the guest made it
	k      *kernel.Process
	space  *space
	frames map[uint64]*signalFrame
	over   bool // it ended, or runs another program: who waits in vfork goes on
}

// space is what goes with an address space, of a process or of some.
type space struct {
	pages        *emu.Space
	mem          *memory.Space
	link         linkSnapshot
	strings      map[string]uint64
	props        map[string]uint64
	ndk          ndkState
	assetManager uint64
	scratch      map[uint64]bool
	pins         map[uint64]dvm.Ref
}

func (e *Emulator) spaces() emu.AddressSpaces {
	s, _ := e.be.(emu.AddressSpaces)
	return s
}

// current is the process in place.
func (e *Emulator) current() *process {
	if e.proc == nil {
		e.proc = &process{space: &space{}}
		e.firstProc = e.proc
	}
	return e.proc
}

// enter puts another process in place, except for the registers.
func (e *Emulator) enter(p *process) {
	from := e.current()
	if p == nil || p == from {
		return
	}
	from.k, from.frames = e.kctx.Running(), e.sigFrames
	if from.space != p.space {
		s := from.space
		s.pages, s.mem = e.spaces().Space(), e.mem
		s.strings, s.props, s.ndk, s.assetManager, s.scratch, s.pins = e.dlStrCache, e.propInfos, e.ndk, e.assetManager, e.jniScratch, e.arrayPins
		if s.link.gen != e.linkGen || s.link.syms == nil {
			s.link = e.snapshotLink()
		}
		s = p.space
		e.spaces().SwitchSpace(s.pages)
		e.mem = s.mem
		e.dlStrCache, e.propInfos, e.ndk, e.assetManager, e.jniScratch, e.arrayPins = s.strings, s.props, s.ndk, s.assetManager, s.scratch, s.pins
		e.restoreLink(&s.link)
	}
	e.kctx.Switch(p.k, from.space == p.space)
	e.sigFrames = p.frames
	e.fs.SetPid(e.kctx.Pid, e.kctx.ParentPid)
	e.proc = p
}

// processOf finds a process by what the kernel has of it.
func (e *Emulator) processOf(k *kernel.Process) *process {
	if e.current(); e.kctx.Running() == k {
		return e.proc
	}
	for _, p := range append([]*process{e.first()}, e.processes...) {
		if p.k == k {
			return p
		}
	}
	return nil
}

func (e *Emulator) enterOf(k *kernel.Process) { e.enter(e.processOf(k)) }

// threadsOf calls fn for each live thread of a process, but not for the first process's
// main one, which is not a fiber.
func (e *Emulator) threadsOf(p *process) (fs []*fiber) {
	for _, f := range e.fibers {
		if f.proc == p && f.state != fsDone {
			fs = append(fs, f)
		}
	}
	return fs
}

// copySpace makes the memory of a child.
func (e *Emulator) copySpace() *space {
	be := e.spaces()
	for _, r := range e.mem.Regions() {
		if r.File.Shared && !r.Unbacked {
			_, _ = be.Share(r.Addr, int(r.Size/memory.PageSize)) // of nobody else, so far
		}
	}
	e.rekeyFutexes()
	s := &space{
		pages: be.CopySpace(be.Space()), mem: e.mem.Clone(), link: e.snapshotLink(),
		strings: maps.Clone(e.dlStrCache), props: maps.Clone(e.propInfos), ndk: e.ndk.clone(), assetManager: e.assetManager,
		scratch: maps.Clone(e.jniScratch), pins: maps.Clone(e.arrayPins),
	}
	return s
}

// clone services clone, fork and vfork.
func (e *Emulator) clone(b emu.Backend, flags, stack, parentTID, tls, childTID uint64) {
	args := [6]uint64{flags, stack, parentTID, tls, childTID}
	fail := func(errno uint64) {
		e.kctx.LogCall(kernel.SYS_clone, args, -int64(errno))
		_ = b.RegWrite(emu.RegX0, -errno)
	}
	flags &= 0xffffffff
	if e.spaces() == nil {
		fail(kernel.ENOSYS)
		return
	}
	if err := e.kctx.CheckClone(flags); err != 0 {
		fail(uint64(-err))
		return
	}
	self, err := b.SaveContext()
	if err != nil {
		fail(kernel.ENOMEM)
		return
	}
	defer func() { _ = self.Free() }()
	_ = b.RegWrite(emu.RegX0, 0)
	if stack != 0 {
		_ = b.RegWrite(emu.RegSP, stack)
	}
	if flags&kernel.CloneSetTLS != 0 {
		_ = b.RegWrite(emu.RegTPIDR_EL0, tls)
	}
	ctx, err := b.SaveContext()
	_ = b.RestoreContext(self)
	if err != nil {
		fail(kernel.ENOMEM)
		return
	}

	e.nextFiberID++
	tid := e.firstPid() + e.nextFiberID
	from := e.current()
	f := &fiber{id: e.nextFiberID, tid: tid, ctx: &savedCPU{ctx, 1}, started: true, detached: true, bare: true, state: fsRunnable, proc: from}
	if flags&kernel.CloneClearTID != 0 {
		f.clearTID = childTID
	}
	if flags&kernel.CloneThread != 0 {
		e.kctx.StartThread(tid)
	} else {
		child := &process{child: true, space: from.space, frames: copyFrames(e.sigFrames, e.kctx.Tid, tid)}
		from.k = e.kctx.Running()
		if flags&kernel.CloneVM == 0 {
			child.space = e.copySpace()
		}
		child.k = e.kctx.Fork(tid, flags)
		child.k.Mem = child.space.mem
		if child.space == from.space {
			child.k.Mem = e.mem
		}
		e.processes = append(e.processes, child)
		f.proc = child
	}
	e.fibers = append(e.fibers, f)
	word := []byte{byte(tid), byte(tid >> 8), byte(tid >> 16), byte(tid >> 24)}
	if flags&kernel.CloneParentSetTID != 0 {
		_ = b.MemWrite(parentTID, word)
	}
	if flags&kernel.CloneSetTID != 0 {
		e.enter(f.proc)
		_ = b.MemWrite(childTID, word)
		e.enter(from)
	}
	e.logf("[process] %d makes %d (flags 0x%x)", e.kctx.Pid, tid, flags)
	e.kctx.LogCall(kernel.SYS_clone, args, int64(tid))
	_ = b.RegWrite(emu.RegX0, uint64(tid))
	if flags&kernel.CloneVfork != 0 && e.canSuspend() {
		e.slice.yield, e.slice.vfork = yieldVfork, f.proc // unless its tracer has it stop as well
	}
	e.traceNew(b, flags, f.proc, tid)
	if flags&kernel.CloneVfork == 0 {
		return
	}
	t := e.kctx.Traced()
	if t != nil {
		t.Forked = true
	}
	// It goes on when the other has ended or runs another program.
	if e.canSuspend() {
		_ = b.Stop()
		return
	}
	child := f.proc
	if e.blockOn(b, "in vfork", noTimeout, func() bool { return child.over }) == schedIdle {
		e.stopNote = "deadlock: blocked in vfork and the other process cannot run"
		_ = b.Stop()
	}
	if t != nil && t.Forked {
		e.resumed(t)
	}
}

// first is the process that the emulator started with.
func (e *Emulator) first() *process {
	if p := e.current(); !p.child {
		return p
	}
	return e.firstProc
}

// firstPid is the id of the first process.
func (e *Emulator) firstPid() int {
	p := e.first()
	if p == e.proc {
		return e.kctx.Pid
	}
	return p.k.Pid
}

// endProcess ends the one in place, which is not the first, with all its threads.
func (e *Emulator) endProcess() {
	p := e.proc
	for _, f := range e.threadsOf(p) {
		f.state = fsDone
		f.ctx.release()
		f.ctx = nil
		for r := range f.jni.refs.live {
			e.vm.Release(r)
		}
		f.jni = jniThread{}
	}
	e.fibers = slices.DeleteFunc(slices.Clone(e.fibers), func(f *fiber) bool { return f.proc == p })
	e.logf("[process] %d ends: exit %d, signal %d", e.kctx.Pid, e.kctx.ExitCode, e.kctx.Signal)
	e.kctx.End()
	p.over = true
	releaseFrames(p.frames)
	e.dropDebug(p.k.Pid)
	first := e.first()
	e.enter(first)
	e.processes = slices.DeleteFunc(slices.Clone(e.processes), func(q *process) bool { return q == p })
	if !slices.ContainsFunc(e.processes, func(q *process) bool { return q.space == p.space }) && first.space != p.space {
		e.spaces().DropSpace(p.space.pages)
	}
}

// endsIfChild ends the process in place if it is not the first and has nothing left to
// run, or has been ended. It reports whether it did.
func (e *Emulator) endsIfChild() bool {
	if !e.current().child || !e.kctx.Exited && len(e.threadsOf(e.proc)) > 0 {
		return false
	}
	e.kctx.Exited = true
	e.endProcess()
	return true
}

// ---- snapshots -------------------------------------------------------------

// savedProcess is a process other than the first in a Snapshot.
type savedProcess struct {
	was    *process
	pid    int
	space  *savedSpace
	frames map[uint64]*signalFrame
}

type savedSpace struct {
	was      *space
	copy     space
	contents map[*emu.SharedPage][]byte
}

func (s *space) with(pages *emu.Space, mem *memory.Space) space {
	c := *s
	c.pages, c.mem = pages, mem
	c.strings, c.props, c.ndk, c.scratch, c.pins = maps.Clone(s.strings), maps.Clone(s.props), s.ndk.clone(), maps.Clone(s.scratch), maps.Clone(s.pins)
	return c
}

func (e *Emulator) saveProcesses() (out []savedProcess) {
	spaces := map[*space]*savedSpace{}
	for _, p := range e.processes {
		s := spaces[p.space]
		if s == nil && p.space != e.proc.space {
			s = &savedSpace{was: p.space, copy: p.space.with(e.spaces().CopySpace(p.space.pages), p.space.mem.Clone()), contents: e.spaces().SharedContents(p.space.pages)}
			e.spaces().DropSpace(s.copy.pages) // nobody runs in it
			spaces[p.space] = s
		}
		out = append(out, savedProcess{was: p, pid: p.k.Pid, space: s, frames: copyFrames(p.frames, 0, 0)})
	}
	return out
}

// dropProcesses forgets all but the first, which is put in place.
func (e *Emulator) dropProcesses() {
	first := e.first()
	e.enter(first)
	for _, p := range e.processes {
		p.over = true
		releaseFrames(p.frames)
		if p.space != first.space {
			e.spaces().DropSpace(p.space.pages)
		}
	}
	e.processes = nil
}

// restoreProcesses puts back those of a snapshot, after the first and the kernel were.
func (e *Emulator) restoreProcesses(saved []savedProcess, fibers []*fiber) {
	if len(saved) == 0 {
		return
	}
	now, spaces := map[*process]*process{}, map[*savedSpace]*space{nil: e.proc.space}
	for _, was := range saved {
		s := spaces[was.space]
		if s == nil {
			c := was.space.copy.with(e.spaces().CopySpace(was.space.copy.pages), was.space.copy.mem.Clone())
			s = &c
			spaces[was.space] = s
			for page, b := range was.space.contents {
				_ = e.spaces().WriteShared(page, 0, b)
			}
		}
		p := &process{child: true, k: e.kctx.ProcessWith(was.pid), space: s, frames: copyFrames(was.frames, 0, 0)}
		p.k.Mem = s.mem
		if s == e.proc.space {
			p.k.Mem = e.mem
		}
		now[was.was] = p
		e.processes = append(e.processes, p)
	}
	for _, f := range fibers {
		if p := now[f.proc]; p != nil {
			if f.futex.key.space == f.proc.space {
				f.futex.key.space = p.space
			}
			f.proc = p
		} else {
			f.proc = e.proc
		}
		if f.vfork != nil {
			f.vfork = now[f.vfork]
		}
	}
}
