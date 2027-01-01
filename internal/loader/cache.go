package loader

import (
	"maps"
	"os"
	"slices"
	"sync"
	"time"
)

// The libraries of Android are the same in every emulator, and the one that is tried is
// often too. Each is read and understood once. What is in the file is shown to all from memory
// that cannot be written to (seal), so that nothing goes from one to another by it: what an
// emulator changes is in its own copy.

type fileID struct {
	path     string
	size     int64
	modified time.Time
}

const mostCached = 128 // libraries, of which an emulator loads some ten; what comes later is not kept

var cache struct {
	sync.Mutex
	images map[fileID]*Image
}

// Open is Parse, for a file that has probably been read before. The Image is the caller's:
// whoever changes anything in it does so for nobody else.
func Open(path string) (*Image, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	id := fileID{path, info.Size(), info.ModTime()}
	cache.Lock()
	img := cache.images[id]
	cache.Unlock()
	if img == nil {
		if img, err = Parse(path); err != nil {
			return nil, err
		}
		cache.Lock()
		if known := cache.images[id]; known != nil { // another was faster
			img = known
		} else if len(cache.images) < mostCached {
			if raw, ok := seal(img.raw); ok {
				img.raw, img.sealed = raw, true
			}
			if cache.images == nil {
				cache.images = map[fileID]*Image{}
			}
			cache.images[id] = img
		}
		cache.Unlock()
	}
	return img.clone(), nil
}

// clone is an Image with tables of its own. Only raw is that of img, when it is sealed.
func (img *Image) clone() *Image {
	own := *img
	own.Segments, own.Relocs, own.Syms = slices.Clone(img.Segments), slices.Clone(img.Relocs), slices.Clone(img.Syms)
	own.AddrSyms, own.Imports = slices.Clone(img.AddrSyms), slices.Clone(img.Imports)
	own.InitArray, own.Needed = slices.Clone(img.InitArray), slices.Clone(img.Needed)
	own.Exports, own.IFuncs, own.Hidden = maps.Clone(img.Exports), maps.Clone(img.IFuncs), maps.Clone(img.Hidden)
	own.versions, own.Dynamic = maps.Clone(img.versions), maps.Clone(img.Dynamic)
	own.definitions = maps.Clone(img.definitions)
	for name, d := range own.definitions {
		own.definitions[name] = slices.Clone(d)
	}
	return &own
}

// Settle makes an export that is an IFUNC the function that was chosen for it, at value.
func (img *Image) Settle(name string, value uint64) {
	img.Exports[name] = value
	delete(img.IFuncs, name)
}
