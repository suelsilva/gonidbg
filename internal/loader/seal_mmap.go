//go:build linux || darwin

package loader

import "syscall"

// seal gives a copy of b that the system lets nobody in this process write to: an emulator
// that tried would end the program, and not change what the others see. It is never freed.
func seal(b []byte) ([]byte, bool) {
	if len(b) == 0 {
		return nil, false
	}
	m, err := syscall.Mmap(-1, 0, len(b), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_ANON|syscall.MAP_PRIVATE)
	if err != nil {
		return nil, false
	}
	copy(m, b)
	if err := syscall.Mprotect(m, syscall.PROT_READ); err != nil {
		_ = syscall.Munmap(m)
		return nil, false
	}
	return m, true
}
