package kernel

import (
	"cmp"
	"encoding/binary"
	"iter"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/suelsilva/gonidbg/internal/memory"
)

// Processes: what each has of its own, how one comes from another, and what is left of
// one that ends. Which one runs is the emulator's to say (Switch).

// Process is what the kernel knows of a process. The rest of a Context is of the system.
type Process struct {
	Pid int
	// ParentPid is the process that this one comes from. 0: init.
	ParentPid int
	Comm      string        // name of the main thread until prctl changes it
	Mem       *memory.Space // what is mapped
	Exited    bool          // it called exit or exit_group, or a signal ended it
	ExitCode  int
	Signal    int // which ended it, if one did
	// CodeTouched is set once the guest makes memory writable or executable with
	// mprotect: it may have rewritten code that is mapped read-only otherwise.
	CodeTouched bool

	brkCur  uint64 // current program break (0 = uninitialized)
	files   map[int32]*openFile
	cloexec map[int32]bool
	cwd     string // "" is /
	umask   *uint32
	sig     signalState
	prctl   map[int32]uint64 // by the PR_GET_ option
	timers  map[int]timer    // POSIX timers by id
	timerID int
	limits  map[uint64][2]uint64

	group, session int // 0: its own
	tells          int // the signal for the parent when it ends
	ended          bool
	reported       bool // a parent that is told of all has been
	stopped        int  // by this signal
	news           int  // stopped or gone on, for who asks: a CLD_ code
}

func (p *Process) groupID() int   { return cmp.Or(p.group, p.Pid) }
func (p *Process) sessionID() int { return cmp.Or(p.session, p.Pid) }

// Stopped reports whether the process is stopped by a signal.
func (p *Process) Stopped() bool { return p.stopped != 0 }

// Flags of clone.
const (
	CloneVM           = 0x100
	CloneFiles        = 0x400
	CloneSighand      = 0x800
	ClonePidfd        = 0x1000
	CloneVfork        = 0x4000
	CloneParent       = 0x8000
	CloneThread       = 0x10000
	CloneSetTLS       = 0x80000
	CloneParentSetTID = 0x100000
	CloneClearTID     = 0x200000
	CloneSetTID       = 0x1000000
	cloneNamespaces   = 0x7e020080

	cldExited, cldKilled, cldStopped, cldContinued = 1, 2, 5, 6
)

// all gives every process, those that ended included.
func (c *Context) all() iter.Seq[*Process] {
	return func(yield func(*Process) bool) {
		if !yield(&c.Process) {
			return
		}
		for _, p := range c.others {
			if p != c.slot && !yield(p) {
				return
			}
		}
	}
}

func (c *Context) processOf(pid int) *Process {
	for p := range c.all() {
		if p.Pid == pid {
			return p
		}
	}
	return nil
}

// ProcessWith is the process with an id, which is not the one that runs.
func (c *Context) ProcessWith(pid int) *Process { return c.processOf(pid) }

// IsChild reports whether the guest made the process that runs.
func (c *Context) IsChild() bool { return c.processOf(c.ParentPid) != nil }

// allFiles gives the open files of every process, some more than once.
func (c *Context) allFiles() iter.Seq[*openFile] {
	return func(yield func(*openFile) bool) {
		for p := range c.all() {
			for _, f := range p.files {
				if !yield(f) {
					return
				}
				if f.sock != nil {
					for _, x := range f.sock.inbox {
						if x.with != nil && !yieldAll(x.with.files, yield) {
							return
						}
					}
				}
			}
		}
		c.inFlight(yield)
	}
}

func yieldAll(files []*openFile, yield func(*openFile) bool) bool {
	for _, f := range files {
		if !yield(f) {
			return false
		}
	}
	return true
}

// Switch makes another process the one that runs. sameMemory says that they share it.
func (c *Context) Switch(to *Process, sameMemory bool) {
	if to == c.Running() {
		return
	}
	if sameMemory {
		to.brkCur = c.brkCur
	}
	*c.slot = c.Process
	c.Process, c.slot = *to, to
	c.Tid = 0
	c.forgetOrphans()
}

// Running is the process that runs, to go back to with Switch.
func (c *Context) Running() *Process {
	if c.slot == nil {
		c.slot = &Process{}
		c.others = append(c.others, c.slot)
	}
	return c.slot
}

// within runs fn as another process does, its memory included.
func (c *Context) within(p *Process, fn func()) {
	if p == &c.Process || p == c.slot || c.Enter == nil {
		c.as(p, fn)
		return
	}
	back, tid := c.Running(), c.Tid
	c.Enter(p)
	fn()
	c.Enter(back)
	c.Tid = tid
}

// as runs fn as another process does, but for its memory.
func (c *Context) as(p *Process, fn func()) {
	if p == &c.Process || p == c.slot {
		fn()
		return
	}
	back, tid := c.Running(), c.Tid
	c.Switch(p, false)
	fn()
	c.Switch(back, false)
	c.Tid = tid
}

// CheckClone tells whether there can be a process, or a thread, with these flags.
func (c *Context) CheckClone(flags uint64) int64 {
	const most = 64
	switch {
	case flags&CloneThread != 0 && flags&CloneSighand == 0, flags&CloneSighand != 0 && flags&CloneVM == 0, flags&0xff > maxSig:
		return -EINVAL
	case flags&cloneNamespaces != 0:
		return -EPERM
	case len(c.others) >= most:
		return -EAGAIN
	}
	return 0
}

// Fork makes a process like the one that runs, for the thread that asks.
func (c *Context) Fork(pid int, flags uint64) *Process {
	c.Running()
	p := &Process{
		Pid: pid, ParentPid: c.Pid, Comm: c.ThreadName(), Mem: c.Mem, CodeTouched: c.CodeTouched, brkCur: c.brkCur,
		files: c.fdTable(), cloexec: c.cloexec, cwd: c.cwd, umask: c.umask, prctl: copyMap(c.prctl),
		group: c.groupID(), session: c.sessionID(), tells: int(flags & 0xff), limits: copyMap(c.limits),
	}
	c.inheritFilters(pid)
	if flags&CloneParent != 0 {
		p.ParentPid = c.ParentPid
	}
	delete(p.prctl, prGetPdeathsig)
	delete(p.prctl, prGetSubreaper)
	if v := c.timerSlack(); v != defaultSlack {
		set(&p.prctl, slackAtStart, v)
	}
	if flags&CloneFiles == 0 {
		p.files, p.cloexec = maps.Clone(c.files), copyMap(c.cloexec)
	} else if c.cloexec == nil {
		c.cloexec = map[int32]bool{}
		p.cloexec = c.cloexec
	}
	p.sig.actions = c.sig.actions
	if flags&CloneSighand == 0 || c.sig.actions == nil {
		p.sig.actions = copyMap(c.sig.actions)
	}
	p.sig.masks = map[int]uint64{pid: c.SigMask()}
	if flags&CloneVM == 0 || flags&CloneVfork != 0 {
		p.sig.stacks = map[int]AltStack{pid: c.AltStack()}
	}
	set(&c.sched, pid, c.sched[c.tid()])
	c.others = append(c.others, p)
	return p
}

// End is what is left to do when the process that runs has ended: its files are closed,
// its children have no parent, and its own is told.
func (c *Context) End() {
	shared := false
	for p := range c.all() {
		shared = shared || p != &c.Process && !p.ended && p.files != nil && sameMap(p.files, c.files)
	}
	if !shared {
		for _, fd := range slices.Sorted(maps.Keys(c.files)) {
			c.closeFd(fd)
		}
	}
	c.ended = true
	c.endTracing()
	c.files, c.cloexec, c.timers = nil, nil, nil
	c.sig = signalState{}
	c.Exited, c.ended, c.stopped = true, true, 0
	for p := range c.all() {
		if p.ParentPid != c.Pid || p == &c.Process {
			continue
		}
		p.ParentPid = c.reaper()
		if parent := c.processOf(p.ParentPid); p.ended && parent != nil { // which hears of it now
			c.tellOf(p, parent)
		}
		if sig := int(p.prctl[prGetPdeathsig]); sig != 0 && !p.ended {
			c.as(p, func() { c.raise(0, SigInfo{Signo: sig, Code: siUser, Pid: c.Pid}) })
		}
	}
	if !c.tracedByOther(&c.Process) {
		c.tellParent(cldExited)
	}
	c.forgetOrphans()
}

// reaper is who gets the children of the process that runs: the nearest of those it comes
// from that has asked for it, or init.
func (c *Context) reaper() int {
	for p := c.processOf(c.ParentPid); p != nil; p = c.processOf(p.ParentPid) {
		if !p.ended && p.prctl[prGetSubreaper] != 0 {
			return p.Pid
		}
	}
	return 1
}

// tellOf sends a process the signal for the end of another.
func (c *Context) tellOf(p, parent *Process) {
	info := SigInfo{Signo: SIGCHLD, Code: cldExited, Pid: p.Pid, Value: uint64(p.ExitCode & 0xff)}
	if p.Signal != 0 {
		info.Code, info.Value = cldKilled, uint64(p.Signal)
	}
	c.as(parent, func() { c.raise(0, info) })
}

func sameMap(a, b map[int32]*openFile) bool {
	if len(a) != len(b) || a == nil {
		return false
	}
	const probe = -12345 // not a descriptor
	a[probe] = nil
	_, same := b[probe]
	delete(a, probe)
	return same
}

// forgetOrphans drops those that ended and whose parent knows, or is init, which always
// waits.
func (c *Context) forgetOrphans() {
	if len(c.others) < 2 {
		return
	}
	c.others = slices.DeleteFunc(slices.Clone(c.others), func(p *Process) bool {
		return p != c.slot && p.ended && !c.tracedByOther(p) && (p.reported || c.processOf(p.ParentPid) == nil)
	})
}

// tellParent sends the parent the signal for what happened to the process that runs.
func (c *Context) tellParent(code int) {
	parent := c.processOf(c.ParentPid)
	if parent == nil || parent.ended {
		return
	}
	const noStops, noWait = 1, 2 // SA_NOCLDSTOP, SA_NOCLDWAIT
	info := SigInfo{Signo: c.tells, Code: int32(code), Pid: c.Pid, Value: uint64(c.ExitCode & 0xff)}
	switch {
	case code == cldExited && c.Signal != 0:
		info.Code, info.Value = cldKilled, uint64(c.Signal)
	case code != cldExited:
		info.Signo, info.Value = SIGCHLD, uint64(c.stopped)
		if code == cldContinued {
			info.Value = SIGCONT
		}
	}
	act := parent.sig.actions[SIGCHLD]
	if code == cldExited && c.tells == SIGCHLD && (act.Handler == sigIGN || act.Flags&noWait != 0) {
		c.reported = true
	}
	if info.Signo == 0 || code != cldExited && act.Flags&noStops != 0 {
		return
	}
	c.as(parent, func() { c.raise(0, info) })
}

// Stop stops the process that runs, or lets it go on.
func (c *Context) Stop(sig int) {
	switch {
	case sig == c.stopped:
		return
	case sig != 0:
		c.stopped, c.news = sig, cldStopped
	default:
		c.news = cldContinued
		defer func() { c.stopped = 0 }()
	}
	c.tellParent(c.news)
}

// ---- waiting for them ------------------------------------------------------

const (
	waitNoHang, waitStopped, waitExited, waitContinued = 1, 2, 4, 8
	waitKeep, waitClones, waitAll                      = 0x1000000, 0x80000000, 0x40000000
)

// child finds one of those that a wait is for with something to tell. any is false if
// there is none at all.
func (c *Context) child(which func(*Process) bool, options uint64) (found *Process, any bool) {
	for p := range c.all() {
		if p.ParentPid != c.Pid || p == &c.Process || p.reported || !which(p) || options&waitAll == 0 && (p.tells != SIGCHLD) != (options&waitClones != 0) {
			continue
		}
		any = true
		if p.ended && c.tracedByOther(p) {
			continue
		}
		if p.ended && options&waitExited != 0 || p.news == cldStopped && options&waitStopped != 0 || p.news == cldContinued && options&waitContinued != 0 {
			if found == nil || p.Pid < found.Pid {
				found = p
			}
		}
	}
	return found, any
}

func (c *Context) childWithPid(pid int) func(*Process) bool {
	own := c.groupID()
	return func(p *Process) bool {
		switch {
		case pid > 0:
			return p.Pid == pid
		case pid == -1:
			return true
		case pid == 0:
			return p.groupID() == own
		}
		return p.groupID() == -pid
	}
}

// awaited is what a call to wait4 or waitid is for.
func (c *Context) awaited(num uint64, a [6]uint64) (which func(*Process) bool, options uint64, err int64) {
	if num == SYS_wait4 {
		if options = uint64(uint32(a[2])); options&^(waitNoHang|waitStopped|waitContinued|waitClones|waitAll|0x20000000) != 0 {
			return nil, 0, -EINVAL
		}
		return c.childWithPid(int(int32(a[0]))), options | waitExited, 0
	}
	options = uint64(uint32(a[3]))
	if options&(waitExited|waitStopped|waitContinued) == 0 || options&^(waitNoHang|waitStopped|waitExited|waitContinued|waitKeep|waitClones|waitAll|0x20000000) != 0 {
		return nil, 0, -EINVAL
	}
	id := int(int32(a[1]))
	switch a[0] {
	case 0:
		return c.childWithPid(-1), options, 0
	case 1:
		if id <= 0 {
			return nil, 0, -EINVAL
		}
		return c.childWithPid(id), options, 0
	case 2:
		if id < 0 {
			return nil, 0, -EINVAL
		}
		return c.childWithPid(-id), options, 0
	case 3:
		f := c.fdTable()[int32(id)]
		if f == nil || f.kind != fkPidfd {
			return nil, 0, -EBADF
		}
		return c.childWithPid(f.pipeID), options, 0
	}
	return nil, 0, -EINVAL
}

// status is the one that wait gives, and the code and value in a siginfo_t.
func (p *Process) status() (status, code, value int) {
	switch {
	case p.ended && p.Signal != 0:
		return p.Signal, cldKilled, p.Signal
	case p.ended:
		return p.ExitCode & 0xff << 8, cldExited, p.ExitCode & 0xff
	case p.news == cldStopped:
		return p.stopped<<8 | 0x7f, cldStopped, p.stopped
	}
	return 0xffff, cldContinued, SIGCONT
}

func (c *Context) told(p *Process, options uint64) {
	switch {
	case options&waitKeep != 0:
	case p.ended:
		p.reported = true
		c.forgetOrphans()
	default:
		p.news = 0
	}
}

func sysWait4(c *Context, a [6]uint64) int64 {
	which, options, err := c.awaited(SYS_wait4, a)
	if err != 0 {
		return err
	}
	t, traced := c.stopOf(which)
	p, any := c.child(which, options)
	status, pid := 0, 0
	switch {
	case t != nil:
		status, _, _ = t.status()
		pid = t.Tid
	case !any && !traced:
		return -ECHILD
	case p == nil:
		return 0 // WNOHANG
	default:
		status, _, _ = p.status()
		pid = p.Pid
	}
	if a[1] != 0 && c.B.MemWrite(a[1], binary.LittleEndian.AppendUint32(nil, uint32(status))) != nil {
		return -EFAULT
	}
	if a[3] != 0 && c.B.MemWrite(a[3], make([]byte, 18*c.word())) != nil { // struct rusage
		return -EFAULT
	}
	if t != nil {
		c.toldOfTracee(t, options)
	} else {
		c.told(p, options)
	}
	return int64(pid)
}

func sysWaitid(c *Context, a [6]uint64) int64 {
	which, options, err := c.awaited(SYS_waitid, a)
	if err != 0 {
		return err
	}
	t, traced := c.stopOf(which)
	p, any := c.child(which, options)
	if !any && !traced {
		return -ECHILD
	}
	var info SigInfo
	if t != nil {
		_, code, value := t.status()
		info = SigInfo{Signo: SIGCHLD, Code: int32(code), Pid: t.Tid, Value: uint64(value)}
	} else if p != nil {
		_, code, value := p.status()
		info = SigInfo{Signo: SIGCHLD, Code: int32(code), Pid: p.Pid, Value: uint64(value)}
	}
	if a[2] != 0 && c.B.MemWrite(a[2], info.Bytes(c.word(), c.User())) != nil {
		return -EFAULT
	}
	if t != nil {
		c.toldOfTracee(t, options)
	} else if p != nil {
		c.told(p, options)
	}
	return 0
}

// waitsForChild is the part of WaitFor for those two.
func (c *Context) waitsForChild(num uint64, a [6]uint64) (ready func() bool, ok bool) {
	which, options, err := c.awaited(num, a)
	if err != 0 || options&waitNoHang != 0 {
		return nil, false
	}
	return func() bool {
		t, traced := c.stopOf(which)
		p, any := c.child(which, options)
		return t != nil || p != nil || !any && !traced
	}, true
}

// ---- groups and sessions ---------------------------------------------------

func sysGetpgid(c *Context, a [6]uint64) int64 {
	p := c.relative(a[0])
	if p == nil {
		return -ESRCH
	}
	return int64(p.groupID())
}

func sysGetsid(c *Context, a [6]uint64) int64 {
	p := c.relative(a[0])
	if p == nil {
		return -ESRCH
	}
	return int64(p.sessionID())
}

// relative is the process with an id, 0 being the one that runs.
func (c *Context) relative(id uint64) *Process {
	if pid := int(int32(id)); pid != 0 {
		return c.processOf(pid)
	}
	return &c.Process
}

func sysSetpgid(c *Context, a [6]uint64) int64 {
	p, group := c.relative(a[0]), int(int32(a[1]))
	switch {
	case group < 0:
		return -EINVAL
	case p == nil || p != &c.Process && p.ParentPid != c.Pid:
		return -ESRCH
	case p.sessionID() == p.Pid || p.sessionID() != c.sessionID():
		return -EPERM
	}
	if group = cmp.Or(group, p.Pid); group != p.Pid {
		found := false
		for q := range c.all() {
			found = found || q.groupID() == group && q.sessionID() == p.sessionID()
		}
		if !found {
			return -EPERM
		}
	}
	p.group = group
	return 0
}

func sysSetsid(c *Context, _ [6]uint64) int64 {
	for p := range c.all() {
		if p.groupID() == c.Pid {
			return -EPERM
		}
	}
	c.group, c.session = c.Pid, c.Pid
	return int64(c.Pid)
}

// ---- signals between them --------------------------------------------------

// signal sends a signal to other processes, or this one, as kill says who.
func (c *Context) signal(pid int, info SigInfo) int64 {
	var to []*Process
	for p := range c.all() {
		switch {
		case p.Pid == pid, pid == 0 && p.groupID() == c.groupID(), pid < -1 && p.groupID() == -pid, pid == -1:
			to = append(to, p)
		}
	}
	if len(to) == 0 {
		return -ESRCH
	}
	for _, p := range to {
		if info.Signo != 0 && !p.ended {
			c.as(p, func() { c.raise(0, info) })
		}
	}
	return 0
}

// ---- execve ----------------------------------------------------------------

// Command is a program that the guest wants to run, for Context.Exec to say what comes of
// it: there are no programs here.
type Command struct {
	Path string
	Args []string // the first is the name it is called by
	Env  []string
	Dir  string

	// What it writes, and the number it ends with.
	Stdout, Stderr []byte
	Status         int
}

func sysExecve(c *Context, a [6]uint64) int64 {
	p, err := c.followAt(workDirFd, a[0])
	if err != 0 {
		return err
	}
	if c.Exec != nil {
		args, bad := c.strings(a[1])
		env, bad2 := c.strings(a[2])
		if bad || bad2 {
			return -EFAULT
		}
		cmd := &Command{Path: p, Args: args, Env: env, Dir: c.workDir()}
		if c.Exec(cmd) {
			for fd, out := range [][]byte{1: cmd.Stdout, 2: cmd.Stderr} {
				if f := c.files[int32(fd)]; len(out) > 0 && f != nil && !c.cloexec[int32(fd)] {
					c.writeFd(int32(fd), out)
				}
			}
			return sysExit(c, [6]uint64{uint64(cmd.Status)})
		}
	}
	if _, _, _, exists := c.pathExists(p); !exists {
		return -ENOENT
	}
	return -EACCES
}

// strings reads an array of them, which ends with a null.
func (c *Context) strings(at uint64) (out []string, bad bool) {
	const most = 4096
	for i := uint64(0); at != 0 && i < most; i++ {
		w, ok := c.words(at+i*c.word(), 1)
		if !ok {
			return nil, true
		}
		if w[0] == 0 {
			break
		}
		out = append(out, c.readCStr(w[0]))
	}
	return out, false
}

// ---- /proc of the others ---------------------------------------------------

// foreign splits a path in /proc of a process that is not the one that runs.
func (c *Context) foreign(p string) (of *Process, self string, ok bool) {
	rest, ok := strings.CutPrefix(p, "/proc/")
	if !ok || len(c.others) < 2 {
		return nil, "", false
	}
	id, file, _ := strings.Cut(rest, "/")
	pid, err := strconv.Atoi(id)
	if err != nil || pid == c.Pid {
		return nil, "", false
	}
	of = c.processOf(pid)
	return of, strings.TrimSuffix("/proc/self/"+file, "/"), of != nil
}

// openForeign opens a file of another process in /proc, as it is now.
func (c *Context) openForeign(other *Process, p, self string, flags uint32) int64 {
	switch _, isDir, _, exists := c.pathExists(p); {
	case !exists:
		return -ENOENT
	case isDir || flags&(oWRONLY|oRDWR) != 0:
		return -EACCES
	case !c.MayTrace(other) && slices.Contains([]string{"maps", "smaps", "mem", "environ", "auxv"}, strings.TrimPrefix(self, "/proc/self/")):
		return -EACCES
	}
	var data []byte
	var err error
	c.within(other, func() { data, err = c.VFS.Read(self) })
	if err != nil {
		return -EACCES
	}
	return int64(c.allocFd(&openFile{path: p, data: data, flags: flags}))
}

// Processes are the ids of all but the one that runs.
func (c *Context) Processes() []int {
	var out []int
	for p := range c.all() {
		if p != &c.Process {
			out = append(out, p.Pid)
		}
	}
	slices.Sort(out)
	return out
}
