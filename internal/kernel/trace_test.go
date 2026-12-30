package kernel

import "testing"

// What a tracer does after a snapshot is not in it.
func TestTraceesInSnapshots(t *testing.T) {
	c := &Context{Process: Process{Pid: 1}}
	was := c.Trace(1, 2, 3)
	s := c.Snapshot()
	c.StopTracee(was, SIGSTOP, SigInfo{Signo: SIGSTOP})
	c.Restore(s)
	if now := c.TraceeOf(3); now == nil || now.Stopped || now.Tracer != 1 || now.Of != 2 {
		t.Errorf("%+v", now)
	}
	c.StopTracee(c.TraceeOf(3), SIGSTOP, SigInfo{Signo: SIGSTOP})
	c.Restore(s)
	if c.TraceeOf(3).Stopped {
		t.Error("the snapshot changed")
	}
}
