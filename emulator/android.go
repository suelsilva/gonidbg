package emulator

import (
	"fmt"
	"os"
	"path/filepath"
)

// android is what depends on the version of Android whose libraries are run. See
// ANDROID14.md.
type android struct {
	api     int
	dir     string                  // of its files, under AssetRoot/android
	threads map[uint64]threadLayout // by the size of a pointer
}

// threadLayout has the offsets in a thread's block, which starts with bionic's
// pthread_internal_t.
type threadLayout struct {
	tid      uint64
	attr     uint64 // pthread_attr_t
	attrSize uint64
	result   uint64 // return_value, stored by pthread_exit
	slots    uint64 // the TLS slots, where the thread pointer points
}

const defaultAPI = 23

var androids = []*android{
	{api: 23, dir: "sdk23", threads: map[uint64]threadLayout{
		8: {tid: 0x10, attr: 0x18, attrSize: 56, result: 0x70, slots: 0xb0},
		4: {tid: 0x08, attr: 0x10, attrSize: 24, result: 0x38, slots: 0x48},
	}},
	// Since Android 10 the slots are not part of the structure, and some are before
	// the thread pointer. Where they go is up to us; here, past the structure.
	{api: 34, dir: "sdk34", threads: map[uint64]threadLayout{
		8: {tid: 0x10, attr: 0x18, attrSize: 56, result: 0x70, slots: 0x800},
		4: {tid: 0x08, attr: 0x10, attrSize: 24, result: 0x38, slots: 0x800},
	}},
}

func chooseAndroid(api int) (*android, error) {
	if api == 0 {
		api = defaultAPI
	}
	var known []int
	for _, a := range androids {
		if a.api == api {
			return a, nil
		}
		known = append(known, a.api)
	}
	return nil, fmt.Errorf("unknown API level %d: want one of %v", api, known)
}

// root is the directory of the version's files, on the host.
func (a *android) root(assets string) string { return filepath.Join(assets, "android", a.dir) }

// in reports whether assets holds what the emulator boots from, for this version and
// kind of code (it is enough to look for libc).
func (a *android) in(assets string, kind *abi) bool {
	st, err := os.Stat(filepath.Join(a.root(assets), kind.lib, "libc.so"))
	return err == nil && !st.IsDir()
}

// API is the API level of the Android whose libraries run: Config.API, or 23.
func (e *Emulator) API() int { return e.android.api }
