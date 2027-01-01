package emulator

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/suelsilva/gonidbg/internal/emu"
)

const secretOf = "the secret of unit " // and its number

// pagesOf calls fn with each page that the guest has.
func pagesOf(t *testing.T, e *Emulator, fn func(m mapEntry, at uint64, page []byte)) {
	for _, m := range e.mapEntries() {
		if m.perms == "---p" && m.hi-m.lo > 64<<20 { // what malloc only reserves, which is gigabytes
			continue
		}
		for at := m.lo; at < m.hi; at += 4096 {
			if b, err := e.ReadBytes(at, 4096); err == nil {
				fn(m, at, b)
			}
		}
	}
}

// codeOf is what there is in the parts of libraries that the guest cannot write to.
func codeOf(t *testing.T, e *Emulator) map[string][]byte {
	code := map[string][]byte{}
	pagesOf(t, e, func(m mapEntry, at uint64, page []byte) {
		if strings.HasPrefix(m.label, "/") && !strings.Contains(m.perms, "w") {
			code[fmt.Sprintf("%s at %#x, %s", m.label, at, m.perms)] = page
		}
	})
	return code
}

// taint leaves the secret of a unit wherever it can: in every page of its memory, those of
// the code of libraries too, as shared memory and not, in files and in a property.
func taint(t *testing.T, e *Emulator, secret string) error {
	if err := spoil(e, secret); err != nil {
		return err
	}
	shared, _ := e.be.(emu.SharedMapper)
	var failed error
	n := 0
	pagesOf(t, e, func(_ mapEntry, at uint64, _ []byte) {
		n++
		if n%2 == 0 && shared != nil { // as a mapping that others have too
			pages, err := shared.Share(at, 1)
			if err == nil {
				err = shared.WriteShared(pages[0], 64, []byte(secret))
			}
			if err != nil {
				failed = err
			}
		} else if err := e.WriteBytes(at+64, []byte(secret)); err != nil {
			failed = err
		}
	})
	if n < 200 {
		return fmt.Errorf("only %d pages", n)
	}
	return failed
}

// Units that are open at the same time, in parallel, and one after another: nothing of one
// is ever in another, and each is what it is when it is alone.
func TestUnitsAreApart(t *testing.T) {
	devices := []string{"moto-g84", "pixel-8-android15", "galaxy-s25-android16"}
	const units = 6
	config := func(i int) Config {
		c, err := unitConfig(fmt.Sprint("account ", i), devices[i%len(devices)])
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	var alone [units]string
	var code [units]map[string][]byte
	for i := range units {
		e, err := New(config(i))
		if err != nil {
			t.Fatal(err)
		}
		code[i] = codeOf(t, e)
		if alone[i], err = seenOf(e); err != nil {
			t.Fatal(err)
		}
		e.Close()
	}
	// clean checks that e has no secret, but for that of its own unit.
	clean := func(i int, e *Emulator, own bool) {
		mine, found := []byte(fmt.Sprint(secretOf, i, ".")), 0
		pagesOf(t, e, func(m mapEntry, at uint64, page []byte) {
			if bytes.Contains(page, mine) {
				found++
			}
			if rest := bytes.ReplaceAll(page, mine, nil); bytes.Contains(rest, []byte(secretOf)) {
				t.Errorf("unit %d has the secret of another at %#x, %s", i, at, m.label)
			}
		})
		if own != (found > 0) {
			t.Errorf("unit %d has its own secret in %d pages", i, found)
		}
		for j := range units {
			secret := fmt.Sprint(secretOf, j, ".")
			_, err := e.fs.Read("/data/user/0/com.example.app/files/" + secret)
			if had := err == nil; had && (j != i || !own) {
				t.Errorf("unit %d has the file of %d", i, j)
			}
			buf := e.Alloc(128, ProtRead|ProtWrite)
			if _, err := e.CallSymbol("__system_property_get", e.WriteCStringAlloc("ro.product.model"), buf); err != nil && !own {
				t.Error(err)
			}
			if b, _ := e.ReadBytes(buf, 92); bytes.Contains(b, []byte(secret)) && (j != i || !own) {
				t.Errorf("unit %d has the property of %d", i, j)
			}
		}
	}
	for round := range 2 {
		var ready, done sync.WaitGroup
		ready.Add(units)
		for i := range units {
			done.Add(1)
			go func() {
				defer done.Done()
				e, err := New(config(i))
				if err != nil {
					ready.Done()
					t.Error(err)
					return
				}
				defer e.Close()
				for name, page := range codeOf(t, e) {
					if !bytes.Equal(page, code[i][name]) {
						t.Errorf("round %d, unit %d: %s is not as when it is alone", round, i, name)
					}
				}
				if seen, err := seenOf(e); err != nil || seen != alone[i] {
					t.Errorf("round %d, unit %d is not as when it is alone: %v", round, i, err)
				}
				clean(i, e, false)
				err = taint(t, e, fmt.Sprint(secretOf, i, "."))
				ready.Done()
				if err != nil {
					t.Error(err)
					return
				}
				ready.Wait() // now all have written everywhere
				clean(i, e, true)
			}()
		}
		done.Wait()
	}
	// Who comes afterwards finds nothing either.
	for i := range units {
		e, err := New(config(i))
		if err != nil {
			t.Fatal(err)
		}
		clean(i, e, false)
		if seen, err := seenOf(e); err != nil || seen != alone[i] {
			t.Errorf("unit %d is not as before: %v", i, err)
		}
		e.Close()
	}
}
