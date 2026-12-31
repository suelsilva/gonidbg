package kernel

import (
	"cmp"
	"time"
)

// What Linux keeps for each thread, besides its signals.

// schedState is how a thread is scheduled. The zero value is that of a new process.
type schedState struct {
	policy   int
	nice     int
	affinity uint32 // the cores it may use; 0: all
}

const (
	schedOther = 0
	schedFIFO  = 1
	schedRR    = 2
	schedBatch = 3
	schedIdle  = 5

	schedResetOnFork = 0x40000000
)

// StartThread gives a new thread what it inherits from the one that creates it.
func (c *Context) StartThread(tid int) {
	if m := c.SigMask(); m != 0 {
		set(&c.sig.masks, tid, m)
	}
	set(&c.names, tid, c.ThreadName())
	if s := c.sched[c.tid()]; s != (schedState{}) {
		set(&c.sched, tid, s)
	}
	c.inheritFilters(tid)
}

// inheritFilters gives a new thread or process those of the running one.
func (c *Context) inheritFilters(tid int) {
	if f := c.filters[c.tid()]; f != nil {
		set(&c.filters, tid, f)
	}
	if c.strict[c.tid()] {
		set(&c.strict, tid, true)
	}
}

// EndThread forgets a thread.
func (c *Context) EndThread(tid, code int) {
	if tid != c.Pid {
		c.endTracee(tid, code&0xff<<8)
	}
	delete(c.sig.masks, tid)
	delete(c.sig.stacks, tid)
	delete(c.sig.suspended, tid)
	delete(c.names, tid)
	delete(c.sched, tid)
	delete(c.filters, tid)
	delete(c.strict, tid)
	c.dropPending(func(p pendingSignal) bool { return p.tid == tid })
}

// NameOf is the name of a thread: what prctl set, or the process's.
func (c *Context) NameOf(tid int) string {
	if n, ok := c.names[tid]; ok {
		return n
	}
	return c.Comm
}

// ThreadName is the running thread's.
func (c *Context) ThreadName() string { return c.NameOf(c.tid()) }

// task is the thread that an id names, 0 for the running one.
func (c *Context) task(id uint64) (tid int, err int64) {
	if int32(id) < 0 {
		return 0, -EINVAL
	}
	if !c.knownTask(id) {
		return 0, -ESRCH
	}
	if tid = int(int32(id)); tid == 0 {
		tid = c.tid()
	}
	return tid, 0
}

// SetScheduler is sched_setscheduler for a thread.
func (c *Context) SetScheduler(tid, policy, priority int) int64 {
	switch policy &^= schedResetOnFork; policy {
	case schedFIFO, schedRR:
		if priority < 1 || priority > 99 {
			return -EINVAL
		}
		return -EPERM
	case schedOther, schedBatch, schedIdle:
		if priority != 0 {
			return -EINVAL
		}
	default:
		return -EINVAL
	}
	s := c.sched[tid]
	s.policy = policy
	set(&c.sched, tid, s)
	return 0
}

func (c *Context) schedParam(at uint64) (priority int, err int64) {
	v, fault := c.B.MemRead(at, 4)
	if fault != nil {
		return 0, -EFAULT
	}
	return int(int32(uint32(v[0]) | uint32(v[1])<<8 | uint32(v[2])<<16 | uint32(v[3])<<24)), 0
}

func sysSchedSetscheduler(c *Context, a [6]uint64) int64 {
	tid, err := c.task(a[0])
	if err != 0 {
		return err
	}
	priority, err := c.schedParam(a[2])
	if err != 0 {
		return err
	}
	return c.SetScheduler(tid, int(int32(a[1])), priority)
}

func sysSchedSetparam(c *Context, a [6]uint64) int64 {
	tid, err := c.task(a[0])
	if err != 0 {
		return err
	}
	priority, err := c.schedParam(a[1])
	if err != 0 {
		return err
	}
	return c.SetScheduler(tid, c.sched[tid].policy, priority)
}

func sysSchedGetscheduler(c *Context, a [6]uint64) int64 {
	tid, err := c.task(a[0])
	if err != 0 {
		return err
	}
	return int64(c.sched[tid].policy)
}

func sysSchedGetparam(c *Context, a [6]uint64) int64 {
	if _, err := c.task(a[0]); err != 0 {
		return err
	}
	if c.B.MemWrite(a[1], make([]byte, 4)) != nil {
		return -EFAULT
	}
	return 0
}

func sysSchedRRGetInterval(c *Context, a [6]uint64) int64 {
	if _, err := c.task(a[0]); err != 0 {
		return err
	}
	return c.putWords(a[1], 0, uint64(4*time.Millisecond))
}

// MaxCores is how many Android's own kernels are built for (CONFIG_NR_CPUS).
const MaxCores = 32

// allCores is the mask of the cores that there are.
func (c *Context) allCores() uint32 { return uint32(1<<cmp.Or(c.Cores, 8) - 1) }

// Affinity is the mask of the cores that a thread may use.
func (c *Context) Affinity(tid int) uint32 { return cmp.Or(c.sched[tid].affinity, c.allCores()) }

func sysSchedSetaffinity(c *Context, a [6]uint64) int64 {
	tid, err := c.task(a[0])
	if err != 0 {
		return err
	}
	b, fault := c.B.MemRead(a[2], min(a[1], 8))
	if fault != nil {
		return -EFAULT
	}
	var mask uint32
	for i, v := range b[:min(len(b), MaxCores/8)] {
		mask |= uint32(v) << (8 * i)
	}
	if mask &= c.allCores(); mask == 0 {
		return -EINVAL // none of those there are
	}
	s := c.sched[tid]
	s.affinity = mask
	set(&c.sched, tid, s)
	return 0
}

// priorityOf is the thread that setpriority and getpriority are about. The process is
// alone in its group, and is all that its user runs.
func (c *Context) priorityOf(which, who uint64) (tid int, err int64) {
	switch which {
	case 0:
		if tid, err = c.task(who); err != 0 {
			err = -ESRCH
		}
		return tid, err
	case 1, 2:
		return c.Pid, 0
	}
	return 0, -EINVAL
}

func sysSetpriority(c *Context, a [6]uint64) int64 {
	tid, err := c.priorityOf(a[0], a[1])
	if err != 0 {
		return err
	}
	s := c.sched[tid]
	s.nice = max(-20, min(19, int(int32(a[2])))) // init lets every process go down to -20
	set(&c.sched, tid, s)
	return 0
}

func sysGetpriority(c *Context, a [6]uint64) int64 {
	tid, err := c.priorityOf(a[0], a[1])
	if err != 0 {
		return err
	}
	return int64(20 - c.sched[tid].nice) // the system call's encoding
}
