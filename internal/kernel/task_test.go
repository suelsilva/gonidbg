package kernel

import "testing"

// Nothing is left of a thread that ended: a program may start any number of them.
func TestEndThread(t *testing.T) {
	h := newFS(t)
	c := h.c
	c.HasThread = func(tid int) bool { return tid == 7 }
	c.SetSigMask(sigBit(10))
	sysPrctl(c, [6]uint64{prSetName, h.path(0, "a name")})
	c.SetScheduler(c.tid(), schedBatch, 0)
	c.StartThread(7)
	c.SetAltStack(7, AltStack{1, 2})
	c.tkill(7, 10) // blocked, as its parent has it
	c.tkill(c.tid(), 10)
	c.Tid = 7
	if c.SigMask() != sigBit(10) || c.ThreadName() != "a name" || sysSchedGetscheduler(c, [6]uint64{}) != schedBatch || c.pendingIn(sigBit(10)) < 0 {
		t.Error("the thread did not inherit")
	}
	c.EndThread(7, 0)
	for what, n := range map[string]int{"masks": len(c.sig.masks), "names": len(c.names), "schedulers": len(c.sched), "pending signals": len(c.sig.pending)} {
		if n != 1 {
			t.Errorf("%d %s left, want the main thread's", n, what)
		}
	}
	if len(c.sig.stacks) != 0 {
		t.Error("its alternate stack is left")
	}
}
