//go:build !linux && !darwin

package loader

// seal is not done here: each emulator has a copy of its own of everything.
func seal([]byte) ([]byte, bool) { return nil, false }
