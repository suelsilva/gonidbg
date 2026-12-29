package zoneinfo

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"
	_ "time/tzdata"
)

// The index is what bionic reads (tzcode/bionic.cpp): entries of 52 bytes in order of
// name, with where each zone is from the start of the data.
func TestAndroid(t *testing.T) {
	d, be := Android(), binary.BigEndian
	if string(d[:11]) != "tzdata"+Version || d[11] != 0 {
		t.Fatalf("header %q", d[:12])
	}
	index, data, end := be.Uint32(d[12:]), be.Uint32(d[16:]), be.Uint32(d[20:])
	if index != 24 || (data-index)%52 != 0 || int(end) != len(d) {
		t.Fatal(index, data, end, len(d))
	}
	var last string
	zones := map[string][]byte{}
	for at := index; at < data; at += 52 {
		name := string(bytes.TrimRight(d[at:at+40], "\x00"))
		if name <= last {
			t.Errorf("%s after %s", name, last)
		}
		last = name
		from := data + be.Uint32(d[at+40:])
		zones[name] = d[from : from+be.Uint32(d[at+44:])]
	}
	if len(zones) < 590 {
		t.Error("only", len(zones), "zones")
	}
	for _, name := range []string{"Africa/Abidjan", "America/Sao_Paulo", "Asia/Kolkata", "UTC", "Zulu", "Europe/London"} {
		got, err := time.LoadLocationFromTZData(name, zones[name])
		if err != nil {
			t.Error(name, err)
			continue
		}
		want, _ := time.LoadLocation(name)
		for s := int64(0); s < 2e9; s += 11e6 {
			if a, b := time.Unix(s, 0).In(got).String(), time.Unix(s, 0).In(want).String(); a != b {
				t.Errorf("%s: %s, want %s", name, a, b)
				break
			}
		}
	}
}
