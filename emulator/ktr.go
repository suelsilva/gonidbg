package emulator

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/suelsilva/gonidbg/internal/emu"
)

// Traces in the format of KernelTrace (https://github.com/SoyBeanMilkx/KernelTrace), whose
// Cortex shows calls, control flow and where data comes from. The layout is that of its
// user/src/trailer.c; what each record means, as unidbg writes them.

const (
	ktrMagic        = 0x4652544b // KTRF
	ktrTrailerMagic = 0x5452544b // KTRT
	ktrHeader       = 416
	ktrRanges       = 0xa0
	ktrMaxRanges    = 16
	ktrRegs         = 33 // x0 to x30, sp and nzcv
	ktrFullEvery    = 1024

	ktrFull           = 1 << 0
	ktrReturnToRange  = 1 << 2 // from code that is not traced
	ktrReturnOfCall   = 1 << 5
	ktrNoSnapshots    = 1 << 5
	ktrNoVectors      = 1 << 8
	ktrStopAsked      = 1
	ktrStatusAndCount = 3
)

// ktrThread is what the trace knows of a thread.
type ktrThread struct {
	regs       [ktrRegs]uint64
	records    uint64
	invocation uint32 // of the call that it is in, 0 if none
	started    bool
	prevPC     uint64
	prevInsn   uint32
	exited     bool     // the last instruction jumped out of the ranges
	resume     []uint64 // where the jumps that have not come back return to
	depth      int      // of the calls of the host
}

type ktrTracer struct {
	e       *Emulator
	f       *os.File
	w       *bufio.Writer
	ranges  [][2]uint64
	threads map[int]*ktrThread
	calls   uint32
	steps   uint64
	outside uint64
	body    uint64
	start   time.Time
	err     error
	rec     []byte
}

// TraceKTR records every instruction that runs in a module to a KernelTrace file: the
// registers that changed before each one. It is for 64-bit code. stop ends the file, which
// can be read without that too, but for its last part.
func (e *Emulator) TraceKTR(m *Module, path string) (stop func() error, err error) {
	switch {
	case e.abi.ptr != 8:
		return nil, errors.New("a KernelTrace file is of 64-bit code")
	case m == nil:
		return nil, errors.New("no module to trace")
	case len(m.Name) >= 128:
		return nil, fmt.Errorf("a name of %d bytes does not fit", len(m.Name))
	case !emu.HasCodeHooks(e.be):
		return nil, fmt.Errorf("a trace needs an engine with per-instruction hooks (current %q)", e.engine)
	}
	t := &ktrTracer{e: e, threads: map[int]*ktrThread{}, start: time.Now()}
	for _, s := range m.Img.Segments {
		if s.Flags&1 != 0 { // PF_X
			t.ranges = append(t.ranges, [2]uint64{m.Base + s.Vaddr&^0xfff, m.Base + (s.Vaddr+s.MemSz+0xfff)&^0xfff})
		}
	}
	if n := len(t.ranges); n == 0 || n > ktrMaxRanges {
		return nil, fmt.Errorf("%s has %d segments of code", m.Name, n)
	}
	if t.f, err = os.Create(path); err != nil {
		return nil, err
	}
	le := binary.LittleEndian
	h := make([]byte, ktrHeader)
	le.PutUint32(h, ktrMagic)
	le.PutUint32(h[4:], 1) // it is version 2 once it is finished
	le.PutUint32(h[8:], uint32(e.kctx.Pid))
	le.PutUint32(h[12:], uint32(len(t.ranges)))
	le.PutUint64(h[16:], m.Base)
	copy(h[32:], m.Name)
	for i, r := range t.ranges {
		le.PutUint64(h[ktrRanges+16*i:], r[0])
		le.PutUint64(h[ktrRanges+16*i+8:], r[1])
	}
	if _, err := t.f.Write(h); err != nil {
		t.f.Close()
		return nil, err
	}
	t.w = bufio.NewWriterSize(t.f, 1<<20)
	hook, err := e.be.HookCode(t.ranges[0][0], t.ranges[len(t.ranges)-1][1]-1, func(_ emu.Backend, pc uint64, _ uint32) { t.at(pc) })
	if err != nil {
		t.f.Close()
		return nil, err
	}
	remove := e.trackHook(hook)
	done := false
	return func() error {
		if done {
			return t.err
		}
		done = true
		remove()
		t.finish()
		return t.err
	}, nil
}

func (t *ktrTracer) inside(pc uint64) bool {
	for _, r := range t.ranges {
		if pc >= r[0] && pc < r[1] {
			return true
		}
	}
	return false
}

func (t *ktrTracer) at(pc uint64) {
	if !t.inside(pc) {
		return // between two segments
	}
	e := t.e
	tid := e.kctx.ThreadID()
	th := t.threads[tid]
	if th == nil {
		th = &ktrThread{}
		t.threads[tid] = th
	}
	all, err := e.be.ReadGPRegs()
	if err != nil {
		return
	}
	var regs [ktrRegs]uint64
	copy(regs[:32], all[:32])
	regs[32] = all[33]
	insn, _ := e.insnAt(pc)

	full, flags := false, 0
	switch {
	case th.invocation == 0 || th.depth != e.callDepth:
		t.calls++
		th.invocation, th.depth, th.exited, th.resume = t.calls, e.callDepth, false, nil
		full = true
	case th.exited:
		full = true
		if n := len(th.resume); n > 0 && th.resume[n-1] == pc {
			th.resume = th.resume[:n-1]
			flags = ktrReturnToRange
		}
	case th.started && pc == th.prevPC+4 && th.prevInsn&0xffe0001f == 0xd4000001: // svc
		full = true
	case th.started && !follows(th.prevInsn, th.prevPC, pc): // a signal came
		full = true
	}
	t.record(th, tid, pc, insn, flags, full, &regs)
	t.steps++
	th.started, th.prevPC, th.prevInsn, th.exited = true, pc, insn, false

	const ret, blr = 0xd65f0000, 0xd63f0000
	to, jumps := uint64(0), true
	switch {
	case insn&0x7c000000 == 0x14000000: // b, bl
		to = pc + uint64(int64(int32(insn<<6)>>4))
	case insn&0xff9ffc1f == 0xd61f0000: // br, blr, ret
		to = regs[insn>>5&31]
	default:
		jumps = false
	}
	switch {
	case insn&0xfffffc1f == ret && to == sentinel:
		t.record(th, tid, sentinel, 0, ktrReturnOfCall, true, &regs)
		th.invocation, th.started = 0, false
	case jumps && !t.inside(to):
		th.exited = true
		back := regs[30]
		if insn&0xfc000000 == 0x94000000 || insn&0xfffffc1f == blr {
			back = pc + 4
		}
		if t.inside(back) {
			th.resume = append(th.resume, back)
			t.outside++
		}
	}
}

// follows says whether pc can come after an instruction, if nothing gets in between. Of the
// jumps to where a register says it does not look at which.
func follows(insn uint32, from, pc uint64) bool {
	if pc == from+4 || insn&0xfe000000 == 0xd6000000 {
		return true
	}
	switch {
	case insn&0x7c000000 == 0x14000000: // b, bl
		return pc == from+uint64(int64(int32(insn<<6)>>4))
	case insn&0xfe000000 == 0x54000000, insn&0x7e000000 == 0x34000000: // b.cond; cbz, cbnz
		return pc == from+uint64(int64(int32(insn<<8)>>13)<<2)
	case insn&0x7e000000 == 0x36000000: // tbz, tbnz
		return pc == from+uint64(int64(int32(insn<<13)>>18)<<2)
	}
	return false
}

func (t *ktrTracer) record(th *ktrThread, tid int, pc uint64, insn uint32, flags int, full bool, regs *[ktrRegs]uint64) {
	mask := uint64(1)<<ktrRegs - 1
	if full || th.records%ktrFullEvery == 0 {
		flags |= ktrFull
	} else {
		mask = 0
		for i, v := range regs {
			if v != th.regs[i] {
				mask |= 1 << i
			}
		}
	}
	th.regs = *regs
	th.records++
	le := binary.LittleEndian
	b := le.AppendUint64(t.rec[:0], uint64(time.Since(t.start)))
	b = le.AppendUint64(b, pc)
	b = le.AppendUint64(b, mask)
	b = le.AppendUint32(b, uint32(tid))
	b = le.AppendUint32(b, insn)
	b = le.AppendUint16(b, 0) // the processor
	b = le.AppendUint16(b, uint16(flags))
	b = le.AppendUint32(b, th.invocation)
	for i, v := range regs {
		if mask>>i&1 != 0 {
			b = le.AppendUint64(b, v)
		}
	}
	t.rec = b
	t.body += uint64(len(b))
	if _, err := t.w.Write(b); err != nil && t.err == nil {
		t.err = err
	}
}

func (t *ktrTracer) finish() {
	le := binary.LittleEndian
	var meta []byte
	for _, v := range []uint64{1e9, t.steps, 0, 0, t.outside, ktrNoSnapshots | ktrNoVectors, 0, t.body, t.body, 0, 0, 0, ktrStopAsked | ktrStatusAndCount<<32, 0} {
		meta = le.AppendUint64(meta, v)
	}
	maps := []byte(t.maps())
	var b []byte
	for i, d := range [][]byte{meta, maps} {
		b = le.AppendUint32(b, uint32(i+1))
		b = append(le.AppendUint32(b, uint32(len(d))), d...)
	}
	const footer = 32
	size := uint64(len(b) + footer)
	b = le.AppendUint64(le.AppendUint64(b, ktrHeader+t.body), size)
	for _, v := range []uint32{2, 0, ktrTrailerMagic, 1} {
		b = le.AppendUint32(b, v)
	}
	_, err1 := t.w.Write(b)
	err2 := t.w.Flush()
	_, err3 := t.f.WriteAt([]byte{2}, 4)
	t.err = errors.Join(t.err, err1, err2, err3, t.f.Close())
}

// maps are those of the process, except that the offsets are from the base of each library:
// Cortex finds the base by them.
func (t *ktrTracer) maps() string {
	var b strings.Builder
	bases := map[string]uint64{}
	for _, m := range t.e.modules {
		bases[m.guestPath(t.e.vm.App())] = m.Base
	}
	for _, m := range t.e.mapEntries() {
		off := uint64(0)
		if base, lib := bases[m.label]; lib {
			off = m.lo - base
		}
		label := m.label
		if strings.HasPrefix(label, "[anon") {
			label = ""
		}
		_, _ = io.WriteString(&b, strings.TrimRight(fmt.Sprintf("%08x-%08x %s %08x 00:00 0 %s", m.lo, m.hi, m.perms, off, label), " ")+"\n")
	}
	return b.String()
}
