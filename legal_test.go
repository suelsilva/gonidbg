package gonidbg

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/suelsilva/gonidbg/assets"
)

// Each library of Android 14, 15 and 16 is the one that SOURCES.md says it is, and each has its
// notice, in the repository and in the binary.
func TestBundledLibraries(t *testing.T) {
	table, err := os.ReadFile("assets/SOURCES.md")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for _, m := range regexp.MustCompile("(?m)^\\| `((?:sdk35/)?lib(?:64)?/[^`]+)` \\|.*`([0-9a-f]{64})` \\|$").FindAllStringSubmatch(string(table), -1) {
		want[m[1]] = m[2]
	}
	seen := 0
	err = fs.WalkDir(assets.FS, "android", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(p, "android/sdk23/") {
			return err
		}
		b, err := assets.FS.ReadFile(p)
		sum := sha256.Sum256(b)
		name := strings.TrimPrefix(strings.TrimPrefix(p, "android/"), "sdk34/")
		if hex.EncodeToString(sum[:]) != want[name] {
			t.Errorf("%s is not the one of the table", name)
		}
		if !strings.Contains(notice, filepath.Base(p)) {
			t.Errorf("%s is not in the NOTICE", name)
		}
		seen++
		return err
	})
	if err != nil || seen != len(want) || seen != 22 {
		t.Errorf("%d files and %d in the table: %v", seen, len(want), err)
	}

	var all strings.Builder
	if err := WriteLicenses(&all); err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`assets/licenses/[\w.-]+\.txt`).FindAllString(notice, -1) {
		text, err := os.ReadFile(m)
		if err != nil || len(text) < 500 || !strings.Contains(all.String(), string(text)) {
			t.Errorf("%s: not printed (%v)", m, err)
		}
	}
	if !strings.Contains(all.String(), "TERMS AND CONDITIONS") || !strings.Contains(all.String(), "OpenSSL Project") {
		t.Error("the licences are not complete")
	}
}
