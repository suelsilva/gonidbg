package zoneinfo

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"sync"
	"time"
)

var (
	loaded  sync.Map // by name, a *time.Location
	archive = sync.OnceValues(func() (*zip.Reader, error) { return zip.NewReader(bytes.NewReader(zones), int64(len(zones))) })
)

// Load is time.LoadLocation with the database that is here. Go's looks in the files of the
// machine, which a small container and a Windows without Go do not have, and reads them
// each time: there the phone would be in another zone.
func Load(name string) (*time.Location, error) {
	if name == "UTC" {
		return time.UTC, nil
	}
	if v, ok := loaded.Load(name); ok {
		return v.(*time.Location), nil
	}
	z, err := archive()
	if err != nil {
		return nil, err
	}
	for _, f := range z.File {
		if f.Name != name || name == "" {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer r.Close()
		b, err := io.ReadAll(r)
		if err != nil {
			return nil, err
		}
		l, err := time.LoadLocationFromTZData(name, b)
		if err != nil {
			return nil, err
		}
		v, _ := loaded.LoadOrStore(name, l)
		return v.(*time.Location), nil
	}
	return nil, fmt.Errorf("there is no time zone %q", name)
}
