// Package zoneinfo has the time zones in the form Android's libc reads them.
package zoneinfo

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"encoding/binary"
	"io"
	"slices"
	"strings"
	"sync"
)

// zoneinfo.zip is lib/time/zoneinfo.zip of the Go distribution: IANA's Time Zone
// Database, which is in the public domain, compiled.
//
//go:embed zoneinfo.zip
var zones []byte

// Version is that of the database, as lib/time/update.bash gives it.
const Version = "2025a"

// Android is the file "tzdata": a header, an index of the zones by name and then the
// contents of each.
var Android = sync.OnceValue(func() []byte {
	const headerSize, nameSize = 24, 40
	z, err := zip.NewReader(bytes.NewReader(zones), int64(len(zones)))
	if err != nil {
		panic(err)
	}
	files := slices.DeleteFunc(slices.Clone(z.File), func(f *zip.File) bool { return strings.HasSuffix(f.Name, "/") })
	slices.SortFunc(files, func(a, b *zip.File) int { return strings.Compare(a.Name, b.Name) })
	be := binary.BigEndian
	var index, data []byte
	for _, f := range files {
		r, err := f.Open()
		if err != nil {
			panic(err)
		}
		zone, err := io.ReadAll(r)
		if err != nil {
			panic(err)
		}
		entry := make([]byte, nameSize)
		copy(entry[:nameSize-1], f.Name)
		entry = be.AppendUint32(entry, uint32(len(data)))
		entry = be.AppendUint32(entry, uint32(len(zone)))
		index = append(append(index, entry...), 0, 0, 0, 0) // and an offset nobody uses
		data = append(data, zone...)
	}
	out := append([]byte("tzdata"+Version), 0)
	out = be.AppendUint32(out, headerSize)
	out = be.AppendUint32(out, uint32(headerSize+len(index)))
	out = be.AppendUint32(out, uint32(headerSize+len(index)+len(data)))
	return append(append(out, index...), data...)
})
