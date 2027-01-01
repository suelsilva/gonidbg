package emulator

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/suelsilva/gonidbg/assets"
)

type unpacked struct {
	once sync.Once
	dir  string
	err  error
}

var embeddedRoots sync.Map // *android to *unpacked

// embeddedAssetRoot unpacks the version's sysroot compiled into the binary and returns
// the directory to use as Config.AssetRoot. It is the fallback for when no
// assets/ directory is found on disk — a binary copied somewhere on its own.
// The files go to the user cache directory once and are reused afterwards.
func embeddedAssetRoot(version *android) (string, error) {
	v, _ := embeddedRoots.LoadOrStore(version, &unpacked{})
	root := v.(*unpacked)
	root.once.Do(func() {
		base, err := os.UserCacheDir()
		if err != nil {
			base = os.TempDir()
		}
		root.dir, root.err = unpackAssets(filepath.Join(base, "gonidbg"), version)
	})
	return root.dir, root.err
}

// has reports whether an embedded file is one of the version's.
func (a *android) has(p string) bool {
	for _, r := range a.roots("") {
		if strings.HasPrefix(p, filepath.ToSlash(r)+"/") {
			return true
		}
	}
	return false
}

// walkEmbedded calls fn for the files that a version needs: its own, and the emulator's
// own libraries, which are with the first one's.
func walkEmbedded(version *android, fn func(p string, data []byte) error) error {
	return fs.WalkDir(assets.FS, "android", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !version.has(p) && path.Base(p) != compatLib && !ownNDK[path.Base(p)] {
			return err
		}
		data, err := assets.FS.ReadFile(p)
		if err != nil {
			return err
		}
		return fn(p, data)
	})
}

// unpackAssets makes sure the version's embedded sysroot exists under base and returns
// its directory. The directory name carries a digest of the embedded contents,
// so a new build with different assets never reuses an old unpacked copy, and a
// half-written one is never used: files are written to a temporary directory
// that is renamed into place only when complete.
func unpackAssets(base string, version *android) (string, error) {
	sum := sha256.New()
	err := walkEmbedded(version, func(p string, data []byte) error {
		fmt.Fprintf(sum, "%s\x00%d\x00", p, len(data))
		sum.Write(data)
		return nil
	})
	if err != nil {
		return "", err
	}
	final := filepath.Join(base, "assets-"+hex.EncodeToString(sum.Sum(nil))[:16])
	if version.lacks(final, arm64ABI) == "" {
		return final, nil
	}
	if err := os.MkdirAll(base, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(base, "assets-unpack-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp) // a no-op once the rename below has moved it
	err = walkEmbedded(version, func(p string, data []byte) error {
		dst := filepath.Join(tmp, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0o644)
	})
	if err != nil {
		return "", err
	}
	if err := os.Rename(tmp, final); err != nil {
		// Another process unpacked the same contents first; use its copy.
		if version.lacks(final, arm64ABI) == "" {
			return final, nil
		}
		return "", err
	}
	return final, nil
}
