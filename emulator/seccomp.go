package emulator

import (
	"github.com/suelsilva/gonidbg/internal/emu"
	"github.com/suelsilva/gonidbg/internal/kernel"
)

// filtered asks the program's own filters of system calls (seccomp) about the one it is
// making. It reports whether there is nothing left to do.
func (e *Emulator) filtered(b emu.Backend, t *kernel.Tracee) bool {
	nr, _ := b.RegRead(e.abi.callReg())
	pc, _ := b.RegRead(emu.RegPC)
	var args [6]uint64
	for i := range args {
		args[i], _ = b.RegRead(emu.RegX0 + emu.Reg(i))
	}
	kill := func(signo int) bool {
		e.kctx.Kill(signo)
		_ = b.Stop()
		return true
	}
	if e.kctx.Strict() {
		num, _ := e.kctx.Call()
		switch num {
		case kernel.SYS_read, kernel.SYS_write, sysNRexit, kernel.SYS_rt_sigreturn:
			return false
		}
		return kill(kernel.SIGKILL)
	}
	action, data := e.kctx.Filter(uint32(nr), pc, args)
	refuse := func(errno uint32) bool {
		_ = b.RegWrite(emu.RegX0, -uint64(errno))
		return true
	}
	switch action {
	case kernel.FilterAllow, kernel.FilterLog:
		return false
	case kernel.FilterErrno:
		return refuse(min(data, 4095))
	case kernel.FilterTrap:
		if _, handled := e.kctx.FaultAction(kernel.SIGSYS); !handled && t == nil {
			return kill(kernel.SIGSYS)
		}
		info := kernel.SigInfo{Signo: kernel.SIGSYS, Code: 1, Addr: pc, Errno: int32(data), Call: int32(uint32(nr)), Arch: e.kctx.FilterArch()}
		e.fault = &faultInfo{signo: kernel.SIGSYS, code: 1, addr: pc, pc: pc, filter: &info}
		_ = b.Stop()
		return true
	case kernel.FilterTrace:
		if t == nil || !t.Wants(kernel.EventSeccomp) {
			return refuse(kernel.ENOSYS)
		}
		if t.Asked { // and the tracer let it go on
			t.Asked = false
			return false
		}
		t.Asked, t.InCall, t.Message = true, true, uint64(data)
		_ = b.RegWrite(emu.RegPC, e.svcAt(b))
		status := eventStatus(kernel.EventSeccomp)
		if !e.stopInHook(b, t, status, trapInfo(status)) {
			e.resume = true
			_ = b.Stop()
		}
		return true
	case kernel.FilterKillThread:
		if len(e.kctx.Threads()) > 0 && e.canSuspend() {
			return e.handleSchedSyscall(b, sysNRexit, [6]uint64{uint64(kernel.SIGSYS)})
		}
	case kernel.FilterKillProcess:
	default: // one that is unknown kills
	}
	return kill(kernel.SIGSYS)
}
