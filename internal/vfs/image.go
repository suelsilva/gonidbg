package vfs

import (
	"maps"
	"path"
	"slices"
	"strings"
)

// Image is what there is in some directories of the partitions of a phone's system: of
// these everything is known, and what is not in it is not there. It does not change once
// made, and many VFS may have the same. There is one for each phone that is in use, so it is
// kept small.
type Image struct {
	paths []string // in order
	sizes []int64  // of each of them, or what it is instead of a file
	links map[string]string
	known map[string]bool // the directories
}

const isDir, isLink = -1, -2

// ImageFile is one of them.
type ImageFile struct {
	Size int64
	Link string // where it leads to, if it is a symbolic link
	Dir  bool
}

// NewImage makes it out of the files by their paths, and of the directories that are known.
func NewImage(files map[string]ImageFile, known []string) *Image {
	m := &Image{paths: slices.Sorted(maps.Keys(files)), sizes: make([]int64, len(files)), links: map[string]string{}, known: map[string]bool{}}
	for _, dir := range known {
		m.known[dir] = true
	}
	for i, p := range m.paths {
		switch f := files[p]; {
		case f.Dir:
			m.sizes[i] = isDir
		case f.Link != "":
			m.sizes[i], m.links[p] = isLink, f.Link
		default:
			m.sizes[i] = f.Size
		}
	}
	return m
}

// Find tells of a path. known is false if m says nothing of it, neither that it is there.
func (m *Image) Find(p string) (f ImageFile, there, known bool) {
	if m == nil {
		return f, false, false
	}
	if m.known[p] {
		i, _ := slices.BinarySearch(m.paths, p+"/")
		return ImageFile{Dir: true}, i < len(m.paths) && strings.HasPrefix(m.paths[i], p+"/"), true
	}
	i, there := slices.BinarySearch(m.paths, p)
	if !there {
		return f, false, m.known[path.Dir(p)]
	}
	switch m.sizes[i] {
	case isDir:
		f.Dir = true
	case isLink:
		f.Link = m.links[p]
	default:
		f.Size = m.sizes[i]
	}
	return f, true, true
}

// list is what there is in a directory, as far as m knows.
func (m *Image) list(dir string, add func(name string, isDir bool)) {
	if m == nil {
		return
	}
	for d := range m.known {
		if _, there, _ := m.Find(d); there && path.Dir(d) == dir {
			add(path.Base(d), true)
		}
	}
	if !m.known[dir] {
		return
	}
	i, _ := slices.BinarySearch(m.paths, dir+"/")
	for ; i < len(m.paths) && strings.HasPrefix(m.paths[i], dir+"/"); i++ {
		if name := m.paths[i][len(dir)+1:]; !strings.Contains(name, "/") {
			add(name, m.sizes[i] == isDir)
		}
	}
}

// Links are its symbolic links.
func (m *Image) Links() map[string]string { return maps.Clone(m.links) }

// onlyNamed reports whether a file is known from the Image alone, without what is in it,
// and how long it is.
func (v *VFS) onlyNamed(clean string) (size int64, yes bool) {
	f, there, _ := v.Image.Find(clean)
	if !there || f.Dir {
		return 0, false
	}
	if _, ok := v.Size(clean); ok {
		return 0, false
	}
	return f.Size, true
}

// SealedSize is how long a file is that Mode says is sealed.
func (v *VFS) SealedSize(guest string) int64 {
	n, _ := v.onlyNamed(path.Clean(guest))
	return n
}
