package kernel

import (
	"slices"
	"testing"
)

// Every call of the EABI that is known by name is served, but for these.
func TestARM32Coverage(t *testing.T) {
	missing := []string{}
	for num, name := range arm32Names {
		to, same := arm32Same()[num]
		switch {
		case same && table[to] == nil:
			missing = append(missing, name)
		case !same && arm32Calls[name] == nil && arm32Handlers[num] == nil:
			missing = append(missing, name)
		}
		if same && arm32Handlers[num] != nil {
			t.Errorf("%s has a handler that is never used", name)
		}
	}
	slices.Sort(missing)
	want := []string{
		// Not on arm64 either.
		"clone", "inotify_add_watch", "inotify_init", "inotify_init1", "inotify_rm_watch", "link", "linkat", "mknod", "mknodat",
		"seccomp", "setgroups", "symlink", "symlinkat",
		// The emulator's: they block, switch threads or end a handler.
		"clock_nanosleep", "futex", "nanosleep", "rt_sigreturn", "sched_yield",
		// Forms that nothing has used since long before Android.
		"futimesat", "getdents",
	}
	slices.Sort(want)
	if !slices.Equal(missing, want) {
		t.Errorf("not served: %v\nwant: %v", missing, want)
	}
}
