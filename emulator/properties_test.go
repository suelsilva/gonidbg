package emulator

import (
	"math/rand/v2"
	"os"
	"testing"
)

func TestParsePropertyArea(t *testing.T) {
	area, err := os.ReadFile("../assets/android/sdk23/dev/__properties__")
	if err != nil {
		t.Fatal(err)
	}
	if n := len(parsePropertyArea(area)); n < 200 {
		t.Errorf("only %d properties", n)
	}
	r := rand.New(rand.NewPCG(7, 8))
	for range 300 {
		d := append([]byte(nil), area...)
		for range 20 {
			d[128+r.IntN(4096)] = byte(r.Uint32())
		}
		parsePropertyArea(d[:len(d)-r.IntN(2)*r.IntN(len(d))])
	}
}
