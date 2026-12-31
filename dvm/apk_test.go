package dvm

import (
	"archive/zip"
	"bytes"
	"math/rand/v2"
	"os"
	"slices"
	"testing"
)

// A damaged APK is an error, not a crash or a hang.
func TestDamagedAPK(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	for _, name := range []string{"app-v1.apk", "app-v2.apk", "app-v3.apk"} {
		apk, err := os.ReadFile("../emulator/testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		z, err := zip.NewReader(bytes.NewReader(apk), int64(len(apk)))
		if err != nil {
			t.Fatal(err)
		}
		manifest, err := readZip(z, "AndroidManifest.xml")
		if err != nil {
			t.Fatal(err)
		}
		damage := func(b []byte) []byte {
			b = bytes.Clone(b)
			for range 1 + r.IntN(4) {
				b[r.IntN(len(b))] = []byte{0, 0xff, 0x7f, byte(r.Uint32())}[r.IntN(4)]
			}
			return b[:len(b)-r.IntN(2)*r.IntN(len(b))]
		}
		for range 3000 {
			_, _ = parseManifest(damage(manifest))
			_, _ = apkCertificates(damage(apk), z)
		}
	}
}

// Manifests compiled with aapt2: what they ask to see, and not what is outside <queries>.
func TestManifestQueries(t *testing.T) {
	for name, want := range map[string][]string{"queries": {"com.example.asked", "com.example.other"}, "queries-all": {"com.example.asked", "*", "com.example.other"}} {
		raw, err := os.ReadFile("testdata/" + name + ".axml")
		if err != nil {
			t.Fatal(err)
		}
		app, err := parseManifest(raw)
		if err != nil || !slices.Equal(app.Queries, want) || !slices.Equal(app.Permissions, []string{"android.permission.INTERNET", "android.permission.READ_PHONE_STATE"}) || app.PackageName != "com.example.queries" || app.TargetSDK != 34 {
			t.Errorf("%s: %+v, %v", name, app, err)
		}
	}
}
