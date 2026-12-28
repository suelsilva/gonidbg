package dvm

import (
	"archive/zip"
	"bytes"
	"math/rand/v2"
	"os"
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
