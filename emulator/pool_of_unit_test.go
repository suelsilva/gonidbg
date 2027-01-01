package emulator

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/suelsilva/gonidbg/dvm"
)

// seenOf is what a library can tell a phone by, as Java, files and system calls have it.
func seenOf(e *Emulator) (string, error) {
	text := func(path string) string {
		b, err := e.fs.Read(path)
		return fmt.Sprintf("%s: %s %v\n", path, b, err)
	}
	h, err := e.CallNativeStatic("com/exemplo/Lib", "info", "(Landroid/content/Context;)Ljava/lang/String;", ArgObject(e.VM().Application()))
	if err != nil {
		return "", err
	}
	o := *e.Owner()
	carrier := *o.Carrier
	o.Carrier = nil
	out := fmt.Sprintf("%v\n%+v\n%+v\n", e.NativeObject(h).Value, o, carrier)
	for _, name := range []string{"/proc/self/cmdline", "/proc/sys/kernel/random/boot_id", "/proc/self/cgroup", "/proc/self/mountinfo"} {
		out += text(name)
	}
	p := e.Alloc(256, ProtRead|ProtWrite)
	for _, path := range []string{"/data", "/data/user/0/com.example.app", "/data/user/0/com.example.app/files", "/system/build.prop"} {
		r, err := e.CallSymbol("stat", e.WriteCStringAlloc(path), p)
		if err != nil {
			return "", err
		}
		b, _ := e.ReadBytes(p, 128)
		out += fmt.Sprintf("%s: %d %x\n", path, int32(r), b)
	}
	for _, fn := range []string{"getpid", "getppid", "getuid"} {
		r, err := e.CallSymbol(fn)
		if err != nil {
			return "", err
		}
		out += fmt.Sprintf("%s: %d\n", fn, int32(r))
	}
	return out, nil
}

// spoil changes what a call may change.
func spoil(e *Emulator, mark string) error {
	path := "/data/user/0/com.example.app/files/" + mark
	fd, err := e.CallSymbol("open", e.WriteCStringAlloc(path), 0o101, 0o600)
	if err != nil || int32(fd) < 0 {
		return fmt.Errorf("open: %d %v", int32(fd), err)
	}
	for _, c := range []struct {
		fn   string
		args []uint64
	}{{"write", []uint64{fd, e.WriteCStringAlloc(mark), uint64(len(mark))}}, {"close", []uint64{fd}}, {"mkdir", []uint64{e.WriteCStringAlloc(path + ".dir"), 0o700}},
		{"chmod", []uint64{e.WriteCStringAlloc("/data/user/0/com.example.app/files"), 0o711}}, {"utimes", []uint64{e.WriteCStringAlloc("/data/user/0/com.example.app/files"), 0}}} {
		if r, err := e.CallSymbol(c.fn, c.args...); err != nil || int32(r) < 0 {
			return fmt.Errorf("%s: %d %v", c.fn, int32(r), err)
		}
	}
	e.SetProperty("ro.product.model", mark)
	e.AddFile("/proc/sys/kernel/random/boot_id", []byte(mark))
	return nil
}

func unitConfig(unit string, api string) (Config, error) {
	d, err := KnownDevice(api)
	return Config{Device: d, Unit: unit, ProcessName: "com.example.app", SOPath: "testdata/contas.so", Epoch: time.Date(2027, 1, 4, 18, 0, 0, 0, time.UTC).Unix()}, err
}

// After Restore the phone of a unit is as it was, whatever a call did to it.
func TestSnapshotOfAUnit(t *testing.T) {
	for _, device := range []string{"moto-g84", "pixel-8-android15", "galaxy-s25-android16"} {
		c, err := unitConfig("account 1", device)
		if err != nil {
			t.Fatal(err)
		}
		e, err := New(c)
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		vm := e.VM()
		in, _ := vm.NewJava(vm.ResolveClass("android/content/Intent"), "android/content/Intent-><init>()V", dvm.NewVaList(vm, nil))
		intent := vm.NewObject(in.Class, in.Value)
		s, err := e.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		before, err := seenOf(e)
		if err != nil {
			t.Fatal(err)
		}
		for i := range 3 {
			if err := e.Restore(s); err != nil {
				t.Fatal(err)
			}
			if err := spoil(e, fmt.Sprint("call-", i)); err != nil {
				t.Fatal(device, err)
			}
			vm.CallJava(vm.Deref(intent), "android/content/Intent->setAction(Ljava/lang/String;)Landroid/content/Intent;", dvm.NewVaList(vm, []uint64{uint64(uint32(dvm.NewString(vm, "changed")))}))
			if spoiled, err := seenOf(e); err != nil || spoiled == before {
				t.Errorf("%s: nothing is changed, %v", device, err)
			}
			if err := e.Restore(s); err != nil {
				t.Fatal(err)
			}
			if after, err := seenOf(e); err != nil || after != before {
				t.Errorf("%s: %v\n%s\nand before\n%s", device, err, after, before)
			}
			if a := vm.Deref(intent).Value.(*dvm.Intent).Action; a != "" {
				t.Errorf("%s: what Java made keeps %q", device, a)
			}
		}
	}
}

// The workers of a pool are all the unit's phone, one call does not see another, and pools
// of several units do not mix.
func TestPoolOfUnits(t *testing.T) {
	ctx := context.Background()
	var wg sync.WaitGroup
	var mu sync.Mutex
	all := map[string]string{}
	for _, unit := range []string{"account 1", "account 2", "account 3"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := unitConfig(unit, "moto-g84")
			if err != nil {
				t.Error(err)
				return
			}
			p, err := NewPool(3, c, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer p.Close()
			var calls sync.WaitGroup
			for i := range 24 {
				calls.Add(1)
				go func() {
					defer calls.Done()
					err := p.Do(ctx, func(e *Emulator) error {
						seen, err := seenOf(e)
						if err != nil {
							return err
						}
						mu.Lock()
						if all[unit] == "" {
							all[unit] = seen
						}
						same := all[unit] == seen
						mu.Unlock()
						if !same {
							return errors.New("a worker is another phone, or has what another call left:\n" + seen)
						}
						return spoil(e, fmt.Sprint("call-", i))
					})
					if err != nil {
						t.Errorf("%s: %v", unit, err)
					}
				}()
			}
			calls.Wait()
		}()
	}
	wg.Wait()
	if len(all) != 3 || all["account 1"] == all["account 2"] || all["account 2"] == all["account 3"] {
		t.Errorf("%d units, or two are one", len(all))
	}
}
