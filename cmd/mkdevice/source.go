package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// placeholder is where a path goes in the address of a source.
const placeholder = "{path}"

// source is an unpacked system: a directory, or an address with a {path} in it. Paths in
// it are as in system/system/build.prop, with no slash before.
type source struct {
	from  string
	cache string // directory of what was downloaded, or ""
	files []string
}

// openSource finds which files there are: those that all_files.txt names, which the usual
// tools for unpacking write, or those in the directory.
func openSource(from, cache string) (*source, error) {
	s := &source{from: from, cache: cache}
	if from == "" {
		return nil, errors.New("the recipe has no source")
	}
	list, err := s.read("all_files.txt")
	if err == nil {
		for line := range strings.Lines(string(list)) {
			s.files = append(s.files, strings.TrimPrefix(strings.TrimSpace(line), "./"))
		}
		return s, nil
	}
	if s.remote() {
		return nil, fmt.Errorf("the list of files: %w", err)
	}
	err = filepath.WalkDir(from, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		rel, err := filepath.Rel(from, p)
		s.files = append(s.files, filepath.ToSlash(rel))
		return err
	})
	return s, err
}

func (s *source) remote() bool { return strings.Contains(s.from, "://") }

// first is the first of paths that there is, or "".
func (s *source) first(paths ...string) string {
	for _, p := range paths {
		if slices.Contains(s.files, p) {
			return p
		}
	}
	return ""
}

// matching are the files that f accepts.
func (s *source) matching(f func(string) bool) []string {
	var found []string
	for _, p := range s.files {
		if f(p) {
			found = append(found, p)
		}
	}
	return found
}

func (s *source) read(name string) ([]byte, error) {
	if !filepath.IsLocal(filepath.FromSlash(name)) { // a recipe or a property may name anything
		return nil, fmt.Errorf("%s is not in the system", name)
	}
	if !s.remote() {
		return os.ReadFile(filepath.Join(s.from, filepath.FromSlash(name)))
	}
	kept := ""
	if s.cache != "" {
		kept = filepath.Join(s.cache, url.QueryEscape(s.address(name)))
		if b, err := os.ReadFile(kept); err == nil {
			return b, nil
		}
	}
	b, err := download(s.address(name))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if kept != "" {
		if err := os.MkdirAll(s.cache, 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(kept, b, 0o644); err != nil {
			return nil, err
		}
	}
	return b, nil
}

func (s *source) address(name string) string {
	parts := strings.Split(path.Clean(name), "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Replace(s.from, placeholder, strings.Join(parts, "/"), 1)
}

func download(address string) ([]byte, error) {
	const most = 256 << 20 // a kernel is some 40 MB
	client := http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Get(address)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, most+1))
	if err == nil && len(b) > most {
		err = errors.New("too large")
	}
	return b, err
}
