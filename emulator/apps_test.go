package emulator

import (
	"slices"
	"testing"
	"time"

	"github.com/suelsilva/gonidbg/dvm"
)

// A year of the applications of some owners: each has its own, most of which stay, and in
// some weeks one comes or goes, months apart, and may come back.
func TestAppsOfAYear(t *testing.T) {
	start := time.Date(2027, 1, 1, 15, 0, 0, 0, time.UTC)
	var first [][]string
	var comes, back, total int
	for _, unit := range []string{"account 1", "account 2", "account 3", "account 4", "account 5", "account 6"} {
		e := ownerOf(t, "moto-g84", unit, start)
		at := func(day int) []dvm.Package {
			m := moment{start.AddDate(0, 0, day), e.seed()}
			all := e.installed(m)
			for _, p := range all {
				if p.Updated.Before(p.Installed) || p.Updated.After(m.at) {
					t.Fatalf("%s: %+v at %s", unit, p, m.at)
				}
			}
			return all
		}
		names := func(all []dvm.Package) (out []string) {
			for _, p := range all {
				if !p.System {
					out = append(out, p.Name)
				}
			}
			return out
		}
		before := names(at(0))
		if again := names(at(0)); !slices.Equal(before, again) {
			t.Errorf("%s has two lists", unit)
		}
		first = append(first, before)
		total += len(before)
		gone := map[string]int{} // when
		since := map[string]time.Time{}
		changes := 0
		for day := 1; day <= 730; day++ {
			all := at(day)
			now := names(all)
			for _, p := range all {
				if old, ok := since[p.Name]; ok && slices.Contains(before, p.Name) && !old.Equal(p.Installed) {
					t.Errorf("%s: %s was installed at %s and at %s", unit, p.Name, old, p.Installed)
				}
				if h := p.Installed.In(time.FixedZone("", -3*3600)).Hour(); !p.System && h < 8 {
					t.Errorf("%s: %s was installed at %s", unit, p.Name, p.Installed)
				}
				since[p.Name] = p.Installed
			}
			for _, n := range now {
				if !slices.Contains(before, n) {
					changes++
					comes++
					if when, ok := gone[n]; ok {
						back++
						if day-when < 30 {
							t.Errorf("%s: %s comes back after %d days", unit, n, day-when)
						}
					}
				}
			}
			for _, n := range before {
				if !slices.Contains(now, n) {
					changes++
					gone[n] = day
				}
			}
			before = now
		}
		if changes < 8 || changes > 90 { // in two years
			t.Errorf("%s: %d changes", unit, changes)
		}
		t.Logf("%s: %d at first, %d in the end, %d changes in two years", unit, len(first[len(first)-1]), len(before), changes)
	}
	if mean := total / len(first); mean < 18 || mean > 45 {
		t.Errorf("%d each", mean)
	}
	if comes == 0 || back == 0 {
		t.Errorf("%d come, %d of them again", comes, back)
	}
	for i := range first {
		for k := range i {
			if slices.Equal(first[i], first[k]) {
				t.Errorf("%d and %d have the same", i, k)
			}
		}
	}
}

// Of many owners, about as many have each application as there should be.
func TestAppsOfMany(t *testing.T) {
	e := ownerOf(t, "moto-g84", "account 1", time.Date(2027, 5, 1, 15, 0, 0, 0, time.UTC))
	const owners = 2000
	have, least, most := map[string]int{}, 1000, 0
	for i := range owners {
		all := e.installed(moment{e.kctx.Now(), uint64(i+1) * 0x9e3779b97f4a7c15})
		n := 0
		for _, p := range all {
			have[p.Name]++
			if !p.System {
				n++
			}
		}
		least, most = min(least, n), max(most, n)
	}
	for _, a := range popular {
		if got := float64(have[a.name]) / owners; got < a.part*0.75-0.015 || got > a.part*1.3+0.015 {
			t.Errorf("%s is in %.1f%% of the phones, and not in about %.0f%%", a.name, 100*got, 100*a.part)
		}
	}
	for _, name := range []string{"android", "com.android.vending", "com.google.android.gms", "com.google.android.providers.media.module", "com.google.android.webview"} {
		if have[name] != owners {
			t.Errorf("%s is not in all", name)
		}
	}
	t.Logf("from %d to %d each", least, most)
	if least < 8 || most > 65 {
		t.Errorf("from %d to %d each", least, most)
	}
}
