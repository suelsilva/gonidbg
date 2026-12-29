package emulator

import (
	"fmt"
	"testing"
)

// What a PC computes with testdata/random.c: for each function, with four seeds.
var randomResults = [][4]uint64{
	{0x8495aa051c790bfd, 0x985568d17cd0d22b, 0x64871f15ee4bc403, 0xc976668738d6fc12},
	{0x9c44a95fd4825196, 0xb82c3ab946bc5a1d, 0xa7440bc5f2e5e503, 0x5a66fc6757169a36},
	{0x9a0ba37362a1248d, 0x18bb611eeddebaee, 0x8954a5e38a759295, 0xab5eab72102741a3},
	{0x8bc7748f31e88dfd, 0xa633d56d46aa329e, 0xc17f57c4f39fa16f, 0x33856fb1d1c7bfcf},
	{0x2feac8064cee5c18, 0x54a71fddc90ed06b, 0x221234225605c306, 0x52516d6c128ee342},
	{0x2013e07fa3d434c9, 0x38fbf88c013c9854, 0x639f50c70dc8203, 0x812e98264cf45952},
	{0x57efa40b4e0652d7, 0x41e1592a434902bf, 0x2702a1164a4c1941, 0x6d95317114db7be},
	{0xc3294212ac775247, 0x31846b224201995d, 0xe437cb09deebefba, 0x22585d8e4b2eff67},
	{0xc659b28fc8a713dc, 0x14690238ac086f5a, 0x7142b95987118a6b, 0xea71144423730673},
	{0x7becddc1ba790529, 0x29ba6afad925bc8b, 0xe48c4ef5d68bc5ed, 0x8db66954852af4ae},
	{0xd4d10d87fed25406, 0xc028927a99b7b1b0, 0x9fbcd24210cbfad0, 0xa6715eb36c420cb6},
	{0xce6d7d4446602a63, 0xd4cf643eaccee751, 0x551e358ad8efd48e, 0xad07532a1ed46bd6},
	{0x7fd5894d72cb1843, 0xbf3566b9c378f356, 0xa258ab29a9966f21, 0xbffbb3600b8fda0a},
	{0xc245280fc65d0245, 0x52039973ee77d9d9, 0x1c67a40a5214fa97, 0xa4538a061c478d73},
	{0x5d64c0421e5116c1, 0x20a7f90c92c06e95, 0x5969dc508661a858, 0x63b59d44c93be5af},
	{0x54ce6f946ded684c, 0x80f340c7a7d6bc7c, 0x6fa0c9d4cce8a63f, 0xca172923af08646f},
	{0x9a33b920cb6c3298, 0x7295557bac4ef28b, 0x36930013622a6d0b, 0xbef2d5696e546cad},
	{0x866a2aed46f8c82, 0xec014eb70562f4cf, 0xeec67314dddc21dd, 0x819b6efdce7bcb2c},
	{0x3ded2c96e418edbd, 0x243efc07a1602dfc, 0xc73edf67fa60cee6, 0x3d663f74b6c9f4ab},
	{0x3b803f5e9149614e, 0xae93c691527a0988, 0xeb890c219f246da8, 0xd07b9ee9c1432916},
}

func TestRandomPrograms(t *testing.T) {
	for _, lib := range []string{"testdata/random-arm.so", "testdata/random-thumb.so"} {
		e := boot32(t, lib, nil)
		out := e.Malloc(8)
		for i, want := range randomResults {
			for seed, w := range want {
				if _, err := e.CallSymbol(fmt.Sprintf("f%d", i), uint64(uint32(seed+1)*2654435761), out); err != nil {
					t.Fatalf("%s: f%d: %v", lib, i, err)
				}
				if got, _ := e.ReadU64(out); got != w {
					t.Errorf("%s: f%d, seed %d: %#x, want %#x", lib, i, seed+1, got, w)
				}
			}
		}
	}
}
