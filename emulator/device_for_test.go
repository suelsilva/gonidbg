package emulator

import (
	"fmt"
	"slices"
	"testing"
)

// The phone of a unit is always the same, in any order of the names, and more names only
// take some units to them.
func TestDeviceFor(t *testing.T) {
	names := KnownDevicesOf("br")
	account := func(i int) string { return fmt.Sprintf("0b9d1c52-6f0e-4a57-9c3e-%012x", i) }
	backwards := slices.Clone(names)
	slices.Reverse(backwards)
	fewer := names[10:]
	const accounts = 20000
	count, moved := map[string]int{}, 0
	for i := range accounts {
		name := nameFor(account(i), names)
		count[name]++
		if i < 300 && (nameFor(account(i), backwards) != name || nameFor(account(i), names) != name) {
			t.Fatalf("%s has two phones", account(i))
		}
		if before := nameFor(account(i), fewer); before != name {
			moved++
			if slices.Contains(fewer, name) {
				t.Fatalf("%s went from %s to %s, which was there already", account(i), before, name)
			}
		}
	}
	// About 190 to each, and to the ten that are new what is theirs.
	for _, name := range names {
		if n := count[name]; n < 120 || n > 270 {
			t.Errorf("%s is the phone of %d of %d", name, n, accounts)
		}
	}
	if want := accounts * 10 / len(names); moved < want*9/10 || moved > want*11/10 {
		t.Errorf("%d have another phone, and not about %d", moved, want)
	}

	t.Logf("%d phones to %d: %d of %d units have a new one", len(fewer), len(names), moved, accounts)

	// Another version of the emulator has to give these very ones.
	fixed := []string{"galaxy-a15", "galaxy-s24", "moto-g54", "moto-g84", "redmi-note-13"}
	for unit, want := range map[string]string{account(1): "moto-g84", account(2): "galaxy-s24", "phone 1": "galaxy-s24", "phone 2": "moto-g84"} {
		if d, err := DeviceFor(unit, fixed); err != nil || d.Name != want {
			t.Errorf("%s: %v %v, want %s", unit, d, err, want)
		}
	}
	for _, bad := range []struct {
		unit  string
		names []string
	}{{"", names}, {"phone 1", nil}, {"phone 1", []string{"no such phone"}}} {
		if d, err := DeviceFor(bad.unit, bad.names); err == nil {
			t.Errorf("%q of %v: %s", bad.unit, bad.names, d.Name)
		}
	}
}
