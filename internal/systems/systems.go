// Package systems has what the system of each device of the catalogue holds in the
// directories of its framework and of its libraries: the names, the sizes and the links,
// from the maker's own system. What is in the files is not here.
package systems

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/suelsilva/gonidbg/assets"
	"github.com/suelsilva/gonidbg/internal/vfs"
)

// Dirs are the directories of which everything is known: those of the partition system, and
// those of the others where they are mounted, or inside of it if they are none of their own.
var Dirs = func() (dirs []string) {
	for _, at := range []string{"/system", "/system_ext", "/product", "/system/system_ext", "/system/product"} {
		for _, dir := range []string{"framework", "lib", "lib64"} {
			dirs = append(dirs, at+"/"+dir)
		}
	}
	return append(dirs, "/system/framework/arm", "/system/framework/arm64")
}()

// Programs are the only ones told of in /system/bin.
var Programs = []string{"/system/bin/app_process", "/system/bin/app_process32", "/system/bin/app_process64", "/system/bin/sh", "/system/bin/toybox"}

// Roots are where the other partitions are. Of the two places of each, one leads to the other.
var Roots = []string{"/system_ext", "/system/system_ext", "/product", "/system/product"}

type files = map[string]vfs.ImageFile

func lines(r io.Reader, line func(string) error) error {
	z, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	s := bufio.NewScanner(z)
	for s.Scan() {
		if err := line(s.Text()); err != nil {
			return fmt.Errorf("%q: %w", s.Text(), err)
		}
	}
	return s.Err()
}

func readPaths(r io.Reader) (paths []string, err error) {
	err = lines(r, func(l string) error { paths = append(paths, l); return nil })
	return paths, err
}

// parseFile reads what a file is: "=" and its size, ">" and where it leads to, or "/" for a
// directory.
func parseFile(s string) (f vfs.ImageFile, err error) {
	switch {
	case s == "/":
		f.Dir = true
	case len(s) > 1 && s[0] == '>':
		f.Link = s[1:]
	case len(s) > 1 && s[0] == '=':
		f.Size, err = strconv.ParseInt(s[1:], 10, 64)
	default:
		err = errors.New("it does not say what it is")
	}
	return f, err
}

func formatFile(f vfs.ImageFile) string {
	switch {
	case f.Dir:
		return "/"
	case f.Link != "":
		return ">" + f.Link
	}
	return "=" + strconv.FormatInt(f.Size, 10)
}

// readFiles reads those of a device. Each line is of one: how many paths after the one
// before it, and what it is.
func readFiles(r io.Reader, paths []string) (files, error) {
	out, at := files{}, 0
	err := lines(r, func(l string) error {
		i := max(0, strings.IndexAny(l, "=>/"))
		n, err := strconv.Atoi(l[:i])
		if at += n; err != nil || n < 0 || at >= len(paths) {
			return errors.New("no such path")
		}
		out[paths[at]], err = parseFile(l[i:])
		at++
		return err
	})
	return out, err
}

func open[T any](name string, read func(io.Reader) (T, error)) (out T, err error) {
	f, err := assets.Systems.Open("systems/" + name + ".gz")
	if err != nil {
		return out, err
	}
	defer f.Close()
	if out, err = read(f); err != nil {
		err = fmt.Errorf("assets/systems/%s.gz: %w", name, err)
	}
	return out, err
}

var allPaths = sync.OnceValues(func() ([]string, error) { return open("paths", readPaths) })

func filesOf(device string) (files, error) {
	paths, err := allPaths()
	if err != nil {
		return nil, err
	}
	return open(device, func(r io.Reader) (files, error) { return readFiles(r, paths) })
}

type system struct {
	*vfs.Image
	err error
}

var known sync.Map // by the name of the device, func() system

// Of is that of a device, or nil if it is not known. It is only read: all the emulators of
// that device have the same.
func Of(device string) (*vfs.Image, error) {
	if _, err := fs.Stat(assets.Systems, "systems/"+device+".gz"); err != nil || device == "paths" {
		return nil, nil
	}
	read, _ := known.LoadOrStore(device, sync.OnceValue(func() system {
		f, err := filesOf(device)
		if err != nil {
			return system{nil, err}
		}
		return system{vfs.NewImage(f, Dirs), nil}
	}))
	s := read.(func() system)()
	return s.Image, s.err
}

// Pack writes in dir, which is assets/systems, the devices that there are in from, each in a
// text NAME.txt with a line for each file: its path, a tab, and what it is (see parseFile).
// Those that the emulator already has stay.
func Pack(from, dir string) (names []string, err error) {
	all := map[string]files{}
	have, _ := fs.Glob(assets.Systems, "systems/*.gz")
	for _, p := range have {
		if name := strings.TrimSuffix(path.Base(p), ".gz"); name != "paths" {
			if all[name], err = filesOf(name); err != nil {
				return nil, err
			}
		}
	}
	texts, err := filepath.Glob(filepath.Join(from, "*.txt"))
	if err != nil {
		return nil, err
	}
	for _, p := range texts {
		name := strings.TrimSuffix(filepath.Base(p), ".txt")
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		of := files{}
		for l := range strings.Lines(string(b)) {
			file, what, _ := strings.Cut(strings.TrimRight(l, "\r\n"), "\t")
			if !slices.Contains(Dirs, path.Dir(file)) && !slices.Contains(Programs, file) && !slices.Contains(Roots, file) {
				return nil, fmt.Errorf("%s: %s is not in the directories that are told of", p, file)
			}
			if of[file], err = parseFile(what); err != nil {
				return nil, fmt.Errorf("%s: %s: %w", p, file, err)
			}
		}
		all[name] = of
		names = append(names, name)
	}

	used := map[string]bool{}
	for _, of := range all {
		for p := range of {
			used[p] = true
		}
	}
	paths := slices.Sorted(maps.Keys(used))
	write := func(name string, lines []string) error {
		var b bytes.Buffer
		z, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
		for _, l := range lines {
			_, _ = z.Write([]byte(l + "\n")) // a Buffer takes it all
		}
		if err := z.Close(); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, name+".gz"), b.Bytes(), 0o644)
	}
	if err := write("paths", paths); err != nil {
		return nil, err
	}
	for name, of := range all {
		var lines []string
		skipped := 0
		for _, p := range paths {
			f, ok := of[p]
			if !ok {
				skipped++
				continue
			}
			lines = append(lines, strconv.Itoa(skipped)+formatFile(f))
			skipped = 0
		}
		if err := write(name, lines); err != nil {
			return nil, err
		}
	}
	return names, nil
}
