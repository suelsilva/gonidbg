package dvm

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"testing"
)

// zlibInput is the data that testdata/RefZlib.java compresses too.
func zlibInput(kind string, n int) []byte {
	b := make([]byte, n)
	r := &Random{}
	r.setSeed(int64(n))
	words := strings.Fields("the quick brown fox jumps over the lazy dog a=1&b=2 timestamp=1700000000 deviceId sign app ver")
	switch kind {
	case "zero":
	case "random":
		r.fill(b)
	case "few":
		for i := range b {
			b[i] = byte('a' + r.intn(4))
		}
	case "text":
		for i := 0; i < n; {
			i += copy(b[i:], words[r.intn(int32(len(words)))]+" ")
		}
	case "mixed":
		for i := 0; i < n; {
			switch r.intn(3) {
			case 0:
				k := min(int(r.intn(300)), n-i)
				r.fill(b[i : i+k])
				i += k
			case 1:
				i += copy(b[i:], strings.Repeat(words[r.intn(int32(len(words)))], int(r.intn(40))))
			default:
				if i > 0 {
					from := int(r.intn(int32(i)))
					i += copy(b[i:], b[from:min(from+int(r.intn(2000)), i)])
				}
			}
		}
	}
	return b
}

// The compressed bytes are those of zlib.
func TestDeflateAsZlib(t *testing.T) {
	f, err := os.Open("testdata/zlib_ref.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	n := 0
	for s := bufio.NewScanner(f); s.Scan(); n++ {
		p := strings.Fields(s.Text()) // kind size level strategy raw chunk flush length sha256
		num := func(i int) int { v, _ := strconv.Atoi(p[i]); return v }
		in := zlibInput(p[0], num(1))
		d := newDeflater(num(2), p[4] == "true")
		d.params(num(2), num(3))
		chunk := num(5)
		for rest := in; len(rest) > 0; {
			k := min(chunk, len(rest))
			d.in = append(d.in, rest[:k]...)
			rest = rest[k:]
			d.run(num(6))
		}
		d.run(flushFinish)
		out := make([]byte, len(d.out))
		d.read(out)
		if sum := sha256.Sum256(out); hex.EncodeToString(sum[:]) != p[8] || len(out) != num(7) {
			t.Errorf("%s: %d bytes", s.Text(), len(out))
			if r, err := zlib.NewReader(bytes.NewReader(out)); err == nil && p[4] != "true" {
				back, err := io.ReadAll(r)
				t.Logf("  reads back: %v %v", bytes.Equal(back, in), err)
			}
		}
		z := newInflater(p[4] == "true")
		var back []byte
		buf := make([]byte, 777)
		for rest := out; ; {
			k, err := z.read(buf)
			back = append(back, buf[:k]...)
			if err != nil {
				t.Errorf("%s: inflate: %v", s.Text(), err)
				break
			}
			if k > 0 {
				continue
			}
			if z.finished || len(rest) == 0 {
				break
			}
			more := rest[:min(len(rest), 1+rand.Intn(5000))]
			rest = rest[len(more):]
			z.in = append(z.in, more...)
		}
		if !z.finished || !bytes.Equal(back, in) {
			t.Errorf("%s: inflate gives %d bytes, finished %v", s.Text(), len(back), z.finished)
		}
	}
	if n < 100 {
		t.Errorf("only %d cases", n)
	}
}
