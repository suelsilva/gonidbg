package emulator

// hostMemory is the memory of the guest for the direct buffers of the Java library.
type hostMemory struct{ e *Emulator }

func (m hostMemory) ReadMemory(addr uint64, p []byte) bool {
	b, err := m.e.be.MemRead(addr, uint64(len(p)))
	copy(p, b)
	return err == nil
}

func (m hostMemory) WriteMemory(addr uint64, p []byte) bool { return m.e.be.MemWrite(addr, p) == nil }

func (m hostMemory) AllocMemory(size int) uint64 { return m.e.Malloc(uint64(size)) }
