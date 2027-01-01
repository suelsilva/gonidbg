// Command gen records what ARM instructions do, by running them on a system that
// executes 32-bit ARM code: a phone, or an emulator image with an ARM translator.
// It needs adb and the NDK, and is only for making ../instructions.txt.gz.
//
//	go run ./internal/arm32/ref/gen -clang $NDK/.../armv7a-linux-androideabi24-clang -serial emulator-5554
package main

import (
	"bytes"
	"compress/gzip"
	"debug/elf"
	"encoding/binary"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/suelsilva/gonidbg/internal/arm32/ref"
)

var (
	clang  = flag.String("clang", "", "armv7a-linux-androideabi24-clang of the NDK")
	adb    = flag.String("adb", "adb", "adb")
	serial = flag.String("serial", "", "device to run on")
	out    = flag.String("o", "internal/arm32/ref/instructions.txt.gz", "file to write")
	picks  = flag.Int("picks", 3, "ways to fill each instruction of a template, for each class of inputs")
	runs   = flag.Int("runs", 4, "inputs for each")
	dir    = flag.String("work", "", "directory to leave the intermediate files in")
)

func main() {
	log.SetFlags(0)
	flag.Parse()
	if *clang == "" || *serial == "" {
		log.Fatal("-clang and -serial are needed")
	}
	if *dir == "" {
		d, err := os.MkdirTemp("", "arm32ref")
		check(err)
		defer os.RemoveAll(d)
		*dir = d
	}
	var codes []ref.Code
	seed := uint32(0)
	refused := map[string]int{}
	for _, thumb := range []bool{false, true} {
		for _, c := range assemble(fill(), thumb, refused) {
			for range *runs {
				seed++
				c.Runs = append(c.Runs, ref.Run{Class: c.class, Seed: seed})
			}
			codes = append(codes, c.Code)
		}
	}
	for t, n := range refused {
		if n == 2 {
			log.Printf("refused in both modes: %s", t)
		}
	}
	codes = run(codes)
	var b bytes.Buffer
	check(ref.Format(&b, codes))
	check(os.WriteFile(filepath.Join(*dir, "instructions.txt"), b.Bytes(), 0o644))
	f, err := os.Create(*out)
	check(err)
	z, _ := gzip.NewWriterLevel(f, gzip.BestCompression)
	_, err = z.Write(b.Bytes())
	check(err)
	check(z.Close())
	check(f.Close())
	log.Printf("%d codes, %d bytes of text", len(codes), b.Len())
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

type filled struct {
	template, asm string
	class         byte
	v8            bool
}

// fill gives every template its registers and numbers. The seed is fixed: the
// same templates give the same instructions.
func fill() []filled {
	r := rand.New(rand.NewPCG(32, 7))
	var list []filled
	for _, g := range groups {
		for _, t := range strings.Split(strings.TrimSpace(g.lines), "\n") {
			for _, one := range variants(strings.ReplaceAll(t, "$S", "<|s>"), 0) {
				seen := map[string]bool{}
				for i := range *picks * len(g.class) {
					if asm := expand(r, one); !seen[asm] {
						seen[asm] = true
						list = append(list, filled{t, asm, g.class[i%len(g.class)], g.v8})
					}
				}
			}
		}
	}
	return list
}

// variants makes, every way there is, the choices that say which instruction this
// is: those in a name, and between D and Q registers. The rest is left to chance.
func variants(t string, from int) []string {
	at := choice.FindStringSubmatchIndex(t[from:])
	if at == nil {
		return []string{t}
	}
	begin, end, body := from+at[0], from+at[1], t[from+at[2]:from+at[3]]
	before := t[strings.LastIndexAny(t[:begin], ";:")+1 : begin]
	if strings.Contains(strings.TrimLeft(before, " "), " ") && !strings.Contains(body, "$q") {
		return variants(t, end)
	}
	var list []string
	for _, o := range strings.Split(body, "|") {
		list = append(list, variants(t[:begin]+o+t[end:], begin+len(o))...)
	}
	return list
}

var (
	choice  = regexp.MustCompile(`<([^<>]*)>`)
	product = regexp.MustCompile(`#(-?)(\d+)\*4`)
	hole    = regexp.MustCompile(`\$([sdq][0-3]|[a-dA-Dlmn?])`)
	gpr     = strings.Fields("r0 r1 r2 r3 r4 r5 r6 r7 r10 r11 r12 lr")
	conds   = strings.Fields("eq ne hs lo mi pl vs vc hi ls ge lt gt le")
)

func expand(r *rand.Rand, t string) string {
	for choice.MatchString(t) { // innermost first
		at := choice.FindStringSubmatchIndex(t)
		body := t[at[2]:at[3]]
		pick := ""
		if lo, hi, ok := strings.Cut(body, ".."); ok && !strings.Contains(body, "|") {
			a, _ := strconv.Atoi(lo)
			b, _ := strconv.Atoi(hi)
			pick = strconv.Itoa(a + r.IntN(b-a+1))
			if r.IntN(4) == 0 {
				pick = []string{lo, hi}[r.IntN(2)]
			}
		} else {
			options := strings.Split(body, "|")
			pick = options[r.IntN(len(options))]
		}
		t = t[:at[0]] + pick + t[at[1]:]
	}
	t = product.ReplaceAllStringFunc(t, func(s string) string {
		m := product.FindStringSubmatch(s)
		n, _ := strconv.Atoi(m[2])
		return "#" + m[1] + strconv.Itoa(n*4)
	})
	different := r.Perm(len(gpr))
	got := map[string]string{}
	return hole.ReplaceAllStringFunc(t, func(h string) string {
		if v, ok := got[h]; ok {
			return v
		}
		v := ""
		switch kind := h[1]; {
		case len(h) == 3 && kind == 'q':
			v = "q" + strconv.Itoa(r.IntN(16))
		case len(h) == 3:
			v = h[1:2] + strconv.Itoa(r.IntN(32))
		case kind == '?':
			if r.IntN(3) == 0 {
				v = conds[r.IntN(len(conds))]
			}
		case strings.ContainsRune("lmn", rune(kind)):
			v = "r" + strconv.Itoa(r.IntN(8))
		case kind >= 'a':
			v = gpr[r.IntN(len(gpr))]
		default:
			v = gpr[different[kind-'A']]
		}
		got[h] = v
		return v
	})
}

type assembled struct {
	ref.Code
	class byte
}

var badLine = regexp.MustCompile(`cases\.s:(\d+):\d+: (error|warning): (.*)`)

// assemble leaves out what does not exist in this mode, and what the assembler
// says has no defined result.
func assemble(list []filled, thumb bool, refused map[string]int) []assembled {
	src, obj := filepath.Join(*dir, "cases.s"), filepath.Join(*dir, "cases.o")
	mode, flagT := ".arm", 0
	if thumb {
		mode, flagT = ".thumb", 1
	}
	all := map[string]bool{}
	for _, f := range list {
		all[f.template] = true
	}
	for {
		var b strings.Builder
		fmt.Fprintf(&b, ".syntax unified; .set THUMB, %d; .section .tab,\"a\"; .text\n", flagT)
		for i, f := range list { // one line each, so that a message names the case
			arch := ".arch armv7-a; .arch_extension idiv; .fpu neon-vfpv4"
			if f.v8 {
				arch = ".arch armv8-a"
			}
			fmt.Fprintf(&b, arch+"; %s; .balign 16; .Lc%d: %s; .Le%d: .section .tab; .long .Lc%d - .Lc0, .Le%d - .Lc%d; .text\n", mode, i, f.asm, i, i, i, i)
		}
		check(os.WriteFile(src, []byte(b.String()), 0o644))
		msg, err := exec.Command(*clang, "-shared", "-nostdlib", "-Wl,--no-gc-sections", "-Wa,-mimplicit-it=always", "-o", obj, src).CombinedOutput()
		drop := map[int]bool{}
		for _, m := range badLine.FindAllStringSubmatch(string(msg), -1) {
			if m[2] == "error" || strings.Contains(m[3], "npredictable") {
				n, _ := strconv.Atoi(m[1])
				drop[n-2] = true
			}
		}
		if len(drop) == 0 {
			if err != nil {
				log.Fatalf("%v\n%s", err, msg)
			}
			break
		}
		kept := list[:0:0]
		for i, f := range list {
			if !drop[i] {
				kept = append(kept, f)
			}
		}
		if len(kept) == len(list) {
			log.Fatalf("the assembler complains of no case in particular:\n%s", msg)
		}
		list = kept
	}
	for _, f := range list {
		delete(all, f.template)
	}
	for t := range all {
		refused[t]++
	}
	e, err := elf.Open(obj)
	check(err)
	defer e.Close()
	text, err := e.Section(".text").Data()
	check(err)
	tab, err := e.Section(".tab").Data()
	check(err)
	var codes []assembled
	seen := map[string]bool{}
	for i, f := range list {
		at, n := binary.LittleEndian.Uint32(tab[i*8:]), binary.LittleEndian.Uint32(tab[i*8+4:])
		c := assembled{ref.Code{Thumb: thumb, Bytes: text[at : at+n], Asm: f.asm}, f.class}
		if n > 56 {
			log.Fatalf("%s: %d bytes", f.asm, n)
		}
		if key := string(c.Bytes) + string(f.class); !seen[key] && n > 0 {
			seen[key] = true
			codes = append(codes, c)
		}
	}
	return codes
}

// mistaken is what Android 11's translator does wrong: a VMOV between two general
// registers and two S ones takes the number of the S register for that of a D one,
// so s30 is s15.
var mistaken = regexp.MustCompile(`^vmov ((r\d+|lr), ){2}s|^vmov s\d+, s\d+, `)

func device(args ...string) string {
	o, err := exec.Command(*adb, append([]string{"-s", *serial}, args...)...).CombinedOutput()
	if err != nil {
		log.Fatalf("adb %v: %v\n%s", args, err, o)
	}
	return string(o)
}

// run executes every case on the device and fills in what came out. The codes that
// kill the runner are ones the device does not know: they are left out.
func run(codes []ref.Code) []ref.Code {
	exe, cases, results := filepath.Join(*dir, "runner"), filepath.Join(*dir, "cases.bin"), filepath.Join(*dir, "results.bin")
	msg, err := exec.Command(*clang, "-marm", "-O1", "-o", exe, "internal/arm32/ref/gen/testdata/runner.c").CombinedOutput()
	if err != nil {
		log.Fatalf("runner: %v\n%s", err, msg)
	}
	var b bytes.Buffer
	b.Write(ref.Memory())
	le := binary.LittleEndian
	for _, c := range codes {
		for _, r := range c.Runs {
			head := make([]byte, 72)
			if c.Thumb {
				head[0] = 1
			}
			le.PutUint32(head[4:], uint32(len(c.Bytes)))
			copy(head[8:], c.Bytes)
			b.Write(head)
			in := ref.Input(r.Class, r.Seed)
			check(binary.Write(&b, le, struct {
				R                [15]uint32
				CPSR, FPSCR, Pad uint32
				D                [32]uint64
			}{in.R, in.CPSR, in.FPSCR, 0, in.D}))
		}
	}
	check(os.WriteFile(cases, b.Bytes(), 0o644))
	const at = "/data/local/tmp/arm32ref"
	device("shell", "mkdir -p "+at)
	device("push", exe, cases, at)
	log.Print(device("shell", "cd "+at+" && chmod 755 runner && s=0; while ./runner cases.bin results.bin $s; s=$?; [ $s -gt 1 ]; do n=$((n+1)); [ $n -gt 400 ] && break; done; echo status $s"))
	device("pull", at+"/results.bin", results)
	device("shell", "rm -r "+at)

	raw, err := os.ReadFile(results)
	check(err)
	take := func(n int) []byte {
		if len(raw) < n {
			log.Fatal("the runner stopped before the end")
		}
		v := raw[:n]
		raw = raw[n:]
		return v
	}
	var kept []ref.Code
	for i := range codes {
		signal := uint32(0)
		for j := range codes[i].Runs {
			r := &codes[i].Runs[j]
			signal |= le.Uint32(take(4))
			s := take(328)
			for k := range r.Out.R {
				r.Out.R[k] = le.Uint32(s[k*4:])
			}
			r.Out.CPSR = le.Uint32(s[60:]) & ref.CPSRMask
			r.Out.FPSCR = le.Uint32(s[64:])
			for k := range r.Out.D {
				r.Out.D[k] = le.Uint64(s[72+k*8:])
			}
			for {
				n := int(le.Uint32(take(4)))
				if n == 0 {
					break
				}
				off := le.Uint32(take(4))
				r.Mem = append(r.Mem, ref.Write{Addr: ref.Window + off, Data: slices.Clone(take(n))})
			}
		}
		if signal != 0 {
			log.Printf("signal %d, left out: thumb=%v %x %s", signal, codes[i].Thumb, codes[i].Bytes, codes[i].Asm)
			continue
		}
		if mistaken.MatchString(codes[i].Asm) {
			continue
		}
		kept = append(kept, codes[i])
	}
	return kept
}
