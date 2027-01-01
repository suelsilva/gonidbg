//go:build linux || darwin

package loader

import (
	"bytes"
	"os"
	"reflect"
	"runtime/debug"
	"testing"
)

// What emulators have in common cannot be written to, not even by a mistake of ours.
func TestSealedCannotBeWritten(t *testing.T) {
	const lib = "../../assets/android/sdk23/lib64/libc.so"
	img, err := Open(lib)
	if err != nil {
		t.Fatal(err)
	}
	disk, err := os.ReadFile(lib)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := Open(lib); err != nil || !img.sealed || &again.raw[0] != &img.raw[0] {
		t.Fatalf("it is not shared: %v", err)
	}
	defer debug.SetPanicOnFault(debug.SetPanicOnFault(true))
	for _, at := range []int{0, 4096, len(img.raw) / 2, len(img.raw) - 1} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("byte %d was written to", at)
				}
			}()
			img.raw[at] ^= 1
		}()
	}
	if !bytes.Equal(img.raw, disk) {
		t.Error("it is not what the file has")
	}
}

// Every table of an Image is of who opened it: one that is added to Image and forgotten in
// clone is found here.
func TestOpenedImagesAreApart(t *testing.T) {
	for _, lib := range []string{"../../assets/android/sdk23/lib64/libc.so", "../../assets/android/sdk23/lib/libc.so", "../../examples/native/native.so"} {
		one, err := Open(lib)
		if err != nil {
			t.Fatal(err)
		}
		two, _ := Open(lib)
		a, b := reflect.ValueOf(one).Elem(), reflect.ValueOf(two).Elem()
		for i := range a.NumField() {
			name := a.Type().Field(i).Name
			if k := a.Field(i).Kind(); k != reflect.Slice && k != reflect.Map || a.Field(i).Len() == 0 || name == "raw" {
				continue
			}
			if a.Field(i).Pointer() == b.Field(i).Pointer() {
				t.Errorf("%s: %s is the same in both", lib, name)
			}
		}
	}
}

// The bytes that a program gives are its own: they are not kept.
func TestGivenBytesAreNotShared(t *testing.T) {
	raw, err := os.ReadFile("../../assets/android/sdk23/lib64/liblog.so")
	if err != nil {
		t.Fatal(err)
	}
	if img, err := ParseBytes("liblog.so", raw); err != nil || img.sealed {
		t.Fatalf("sealed, or %v", err)
	}
}
