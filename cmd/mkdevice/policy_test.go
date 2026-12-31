package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A policy in small: what is of the system, and a vendor's part of an older version, which
// still lets every process read what the system's no longer does.
var smallPolicy = map[string]string{
	"system/system/etc/selinux/plat_sepolicy.cil": `; a comment (with a list
(typeattributeset domain (untrusted_app shell init))
(typeattributeset base_1 (and (domain) (not (untrusted_app))))
(typeattributeset both (or (shell) (init)))
(allow domain build_prop (file (read getattr map open)))
(allow base_1 debug_prop (file (read open)))
(allow both shell_prop (file (read)))
(allow untrusted_app written_prop (file (write)))
(allow untrusted_app socket_prop (sock_file (read)))
(optional some_optional (allow (all) open_prop (file (read))))
(typeattributeset loop (loop))
(allow loop nobody_prop (file (read)))
(genfscon proc "/a (b" (u object_r proc ((s0) (s0))))`,
	"system/system/etc/selinux/mapping/33.0.cil":  `(typeattributeset build_prop_33_0 (build_prop old_prop))`,
	"system/system/etc/selinux/mapping/34.0.cil":  `(typeattributeset build_prop_33_0 (debug_prop))`,
	"vendor/etc/selinux/vendor_sepolicy.cil":      `(allow domain build_prop_33_0 (file (read)))`,
	"vendor/etc/selinux/plat_sepolicy_vers.txt":   "33.0\n",
	"vendor/etc/selinux/vendor_property_contexts": "vendor.  u:object_r:build_prop:s0\nvendor.secret u:object_r:debug_prop:s0 exact string\n",
	"system/system/etc/selinux/plat_property_contexts": `# comment
ro.build. u:object_r:build_prop:s0
ro.build.x u:object_r:debug_prop:s0
ro.build.x.exact u:object_r:build_prop:s0 exact string
ro.old u:object_r:old_prop:s0 exact bool # said here
sh. u:object_r:shell_prop:s0
w u:object_r:written_prop:s0
socket u:object_r:socket_prop:s0
open* u:object_r:open_prop:s0
nobody u:object_r:nobody_prop:s0
bad`,
}

func policySource(t *testing.T, files map[string]string) *source {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s, err := openSource(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestHiddenProperties(t *testing.T) {
	names := []string{"ro.build.id", "ro.build.x", "ro.build.x.more", "ro.build.x.exact", "ro.old", "ro.older", "sh.a", "w", "socket", "opened", "nobody", "other", "vendor.a", "vendor.secret", "vendor.secrets"}
	got, err := hiddenProperties(policySource(t, smallPolicy), names)
	want := strings.Fields("nobody other ro.build.x ro.build.x.more ro.older sh.a socket vendor.secret w")
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("%v (%v)\nwant %v", got, err, want)
	}
}

func TestPolicyThatIsNot(t *testing.T) {
	for what, c := range map[string]struct {
		file, text, says string
	}{
		"no version":    {"vendor/etc/selinux/plat_sepolicy_vers.txt", "", "no policy"},
		"other version": {"vendor/etc/selinux/plat_sepolicy_vers.txt", "99.0", `version "99.0"`},
		"open list":     {"vendor/etc/selinux/vendor_sepolicy.cil", "(allow (a)", "does not end"},
		"closed list":   {"vendor/etc/selinux/vendor_sepolicy.cil", "(a))", "did not begin"},
	} {
		files := map[string]string{}
		for name, text := range smallPolicy {
			files[name] = text
		}
		if files[c.file] = c.text; c.text == "" {
			delete(files, c.file)
		}
		if _, err := hiddenProperties(policySource(t, files), []string{"a"}); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if _, err := hiddenProperties(policySource(t, map[string]string{"a": ""}), nil); err == nil {
		t.Error("a system without a policy has one")
	}
}
