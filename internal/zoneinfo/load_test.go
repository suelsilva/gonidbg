package zoneinfo

import (
	"testing"
	"time"
)

// The zones are those of Go's own database, and a name that is none is an error.
func TestLoad(t *testing.T) {
	for _, name := range []string{"America/Sao_Paulo", "America/New_York", "Asia/Kolkata", "GMT", "UTC"} {
		got, err := Load(name)
		if err != nil {
			t.Fatal(err)
		}
		want, err := time.LoadLocation(name)
		if err != nil {
			t.Fatal(err)
		}
		if got.String() != name {
			t.Errorf("%s is called %s", name, got)
		}
		for year := 1990; year < 2040; year++ {
			for _, month := range []time.Month{time.January, time.July, time.November} {
				at := time.Date(year, month, 15, 12, 0, 0, 0, time.UTC)
				if a, b := at.In(got).Format(time.RFC1123Z), at.In(want).Format(time.RFC1123Z); a != b {
					t.Errorf("%s: %s, and Go's %s", name, a, b)
				}
			}
		}
	}
	for _, name := range []string{"", "Local", "../etc/passwd", "America/", "nowhere"} {
		if z, err := Load(name); err == nil {
			t.Errorf("%q is %s", name, z)
		}
	}
}
