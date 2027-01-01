package emulator

import (
	"bytes"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/suelsilva/gonidbg/internal/loader"
)

// A large mapping without access takes addresses and nothing else, until some of it
// is given access.
func TestReservations(t *testing.T) {
	for _, kind := range []*abi{arm64ABI, arm32ABI} {
		t.Run(kind.name, func(t *testing.T) {
			e := orderEmulator(t, "", Config{ABI: kind.name})
			size := uint64(0x210000000) // what scudo asks for
			if kind.ptr == 4 {
				size = 0x20000000
			}
			call := func(name string, args ...uint64) int64 {
				t.Helper()
				r, err := e.CallSymbol(name, args...)
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if kind.ptr == 4 && uint32(r) > 0xfffff000 {
					return int64(int32(r))
				}
				return int64(r)
			}
			const none, rw, private, fixed = 0, 3, 0x4022, 0x4032 // MAP_NORESERVE too
			reserve := func() uint64 {
				t.Helper()
				at := call("mmap", 0, size, none, private, kind.allOnes(), 0)
				if at <= 0 {
					t.Fatalf("mmap = %d", at)
				}
				return uint64(at)
			}
			fails := func(what string, addr uint64) {
				t.Helper()
				if _, err := e.CallSymbol("strlen", addr); err == nil {
					t.Errorf("%s: 0x%x can be read", what, addr)
				}
			}
			holds := func(what string, addr uint64, want string) {
				t.Helper()
				if n, err := e.CallSymbol("strlen", addr); err != nil || n != uint64(len(want)) {
					t.Errorf("%s: strlen = %d (%v)", what, n, err)
				}
				if got, err := e.ReadCStr(addr); err != nil || got != want {
					t.Errorf("%s: 0x%x has %q (%v), want %q", what, addr, got, err, want)
				}
			}

			start := time.Now()
			at := reserve()
			if d := time.Since(start); d > time.Second {
				t.Errorf("it took %v", d)
			}
			if r, ok := e.mem.Find(at + size - 1); !ok || r.Addr != at || !r.Unbacked {
				t.Errorf("the region is %+v", r)
			}
			if maps := e.formatMaps(); !strings.Contains(maps, "---p") {
				t.Error("it is not in the maps")
			}
			fails("at first", at)
			empty, err := e.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			defer empty.Free()

			for range 2 { // the second time after Restore
				page := at + 0x5000
				if r := call("mprotect", page, 0x3000, rw); r != 0 {
					t.Fatalf("mprotect = %d", r)
				}
				_ = e.WriteCString(page, "kept")
				holds("with access", page, "kept")
				fails("before it", page-0x1000)
				fails("after it", page+0x3000)

				// More of it, with and without pages yet.
				if r := call("mprotect", page-0x2000, 0x8000, rw); r != 0 {
					t.Fatalf("mprotect of both kinds = %d", r)
				}
				holds("still", page, "kept")
				holds("new pages", page-0x1000, "")
				holds("and after", page+0x4000, "")

				if r := call("mprotect", at, 0x10000, none); r != 0 {
					t.Fatalf("mprotect without access = %d", r)
				}
				fails("closed", page)
				if r := call("mprotect", page, 0x1000, rw); r != 0 {
					t.Fatal("not opened again")
				}
				holds("opened again", page, "kept")

				if r := call("madvise", at, size, 4); r != 0 { // MADV_DONTNEED
					t.Errorf("madvise = %d", r)
				}
				holds("given back", page, "")
				if r := call("mmap", at+0x100000, 0x2000, rw, fixed, kind.allOnes(), 0); uint64(r) != at+0x100000 {
					t.Errorf("mmap in its place = 0x%x", r)
				}
				holds("mapped over it", at+0x101000, "")
				if r := call("mprotect", at+size-0x1000, 0x2000, rw); r != -1 {
					t.Errorf("mprotect past the end = %d", r)
				}
				unused := at + 0x200000
				if r := call("mprotect", unused, 0x1000, none); r != 0 {
					t.Errorf("mprotect without access of what had none = %d", r)
				}
				if r := call("mprotect", unused, 0x1000, rw); r != 0 {
					t.Errorf("and then with it = %d", r)
				}
				holds("after both", unused, "")
				if r := call("munmap", unused+0x2000, 0x1000); r != 0 {
					t.Errorf("munmap of a piece = %d", r)
				}
				if r := call("mprotect", unused, 0x4000, rw); r != -1 {
					t.Errorf("mprotect over a hole = %d", r)
				}
				if err := e.Restore(empty); err != nil {
					t.Fatal(err)
				}
				fails("after Restore", page)
				fails("after Restore, mapped over", at+0x100000)
			}

			before := len(e.mem.Regions())
			if r := call("munmap", at, size); r != 0 {
				t.Errorf("munmap = %d", r)
			}
			if n := len(e.mem.Regions()); n != before-1 {
				t.Errorf("%d regions, and there were %d", n, before)
			}
			if again := reserve(); again != at {
				t.Errorf("the addresses are not free: 0x%x, and it was 0x%x", again, at)
			}
			if kind.ptr == 8 {
				if r := call("mmap", 0, 1<<47, none, private, kind.allOnes(), 0); r != -1 {
					t.Errorf("mmap of more than there is = %d", r)
				}
			}
		})
	}
}

// The processor ignores the top byte of the address of data: libc's own functions
// work on marked pointers, and the kernel takes them.
func TestMarkedPointers(t *testing.T) {
	e := orderEmulator(t, "", Config{})
	const mark = 0xb4 << 56
	from, to := e.WriteCStringAlloc(strings.Repeat("0123456789", 900)), e.Alloc(0x3000, ProtRead|ProtWrite) // more than two pages
	if n, err := e.CallSymbol("strlen", from|mark); err != nil || n != 9000 {
		t.Errorf("strlen = %d (%v)", n, err)
	}
	if _, err := e.CallSymbol("memcpy", to|mark, from|1<<56, 9001); err != nil {
		t.Error(err)
	}
	if got, _ := e.ReadCStr(to); len(got) != 9000 {
		t.Errorf("copied %d bytes", len(got))
	}
	if got, err := e.ReadCStr(to | mark); err != nil || len(got) != 9000 {
		t.Errorf("read from Go: %d bytes (%v)", len(got), err)
	}
	if n, err := e.CallSymbol("syscall", 278, to|mark, 16, 0); err != nil || n != 16 {
		t.Errorf("getrandom = %d (%v)", n, err)
	}
	// The kernel's half of the addresses is not reached that way.
	if _, err := e.CallSymbol("strlen", from|0xff80<<48); err == nil || !strings.Contains(err.Error(), "0xff80") {
		t.Errorf("an address of the kernel's: %v", err)
	}
}

// Android 14's libc starts itself with what the linker leaves for it, and what needs
// its data of each thread works.
func TestAndroid14Starts(t *testing.T) {
	for _, kind := range []*abi{arm64ABI, arm32ABI} {
		t.Run(kind.name, func(t *testing.T) {
			cfg := android14(kind)
			cfg.ProcessName, cfg.Env, cfg.RandSeed, cfg.MaxSyscalls = "com.example.app", map[string]string{"WHO": "me"}, 3, 3
			e := orderEmulator(t, "", cfg) // the start makes more than three system calls
			e.cfg.MaxSyscalls = 0
			str := e.WriteCStringAlloc
			call := func(name string, args ...uint64) uint64 {
				t.Helper()
				r, err := e.CallSymbol(name, args...)
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				return r
			}
			text := func(p uint64) string { s, _ := e.ReadCStr(p); return s }

			if got := text(call("getprogname")); got != "com.example.app" {
				t.Errorf("getprogname = %q", got)
			}
			if got := text(call("getenv", str("WHO"))); got != "me" {
				t.Errorf("getenv = %q", got)
			}
			buf := e.Alloc(0x1000, ProtRead|ProtWrite)
			if n := call("snprintf", buf, 100, str("%d %s %x"), 42, str("text"), 255); text(buf) != "42 text ff" || int32(n) != 10 {
				t.Errorf("snprintf wrote %q, and said %d", text(buf), int32(n))
			}
			// The text of an error there is not goes in the thread's own buffer.
			if got := text(call("strerror", 9999)); got != "Unknown error 9999" {
				t.Errorf("strerror = %q", got)
			}
			if got := text(call("strerror", 2)); got != "No such file or directory" {
				t.Errorf("strerror = %q", got)
			}
			if at := call("strerror", 9999); at < mainThread+e.thread.tls || at >= mainThread+tlsSize {
				t.Errorf("the buffer is at 0x%x, out of the thread's block", at)
			}

			for _, s := range e.modules[0].Img.AddrSyms {
				if s.Name == "__libc_tls_generation_copy" {
					if v, _ := e.ReadPointer(e.modules[0].Base + s.Offset); v != 1 {
						t.Errorf("the generation of the thread-local variables is %d", v)
					}
				}
			}

			// malloc is its own, too.
			var blocks []uint64
			for _, n := range []uint64{1, 100, 5000, 70000, 3 << 20} {
				p := call("malloc", n)
				if p == 0 || call("memset", p, 'x', n) != p || call("malloc_usable_size", p) < n {
					t.Errorf("malloc(%d) = 0x%x", n, p)
				}
				blocks = append(blocks, p)
			}
			for _, p := range blocks {
				call("free", p)
			}
			if p := call("calloc", 1, 5000); bytes.ContainsRune(mustRead(t, e, p, 5000), 'x') {
				t.Error("calloc gave what was there")
			}

			// The guard against overflows of the stack is drawn, and is the same in the
			// three places it is read from.
			at, _ := e.Sym("__stack_chk_guard")
			guard, _ := e.ReadPointer(at)
			slot, _ := e.ReadPointer(mainThread + e.thread.slots + tlsSlotStackGuard*kind.ptr)
			if guard == 0 || guard != slot {
				t.Errorf("the guard is 0x%x, and 0x%x in the thread's slot", guard, slot)
			}

			// Its number is known without asking the kernel.
			var asked bytes.Buffer
			e.kctx.Strace = &asked
			if pid := call("getpid"); int(pid) != e.kctx.Pid || asked.Len() != 0 {
				t.Errorf("getpid = %d, asking %q", pid, asked.String())
			}
			e.kctx.Strace = nil
			// The variables of libraries do not reach the data of libc's.
			if _, err := e.reserveTLS(&loader.Image{TLSMemSz: 0xa000, TLSAlign: 8}); err == nil {
				t.Error("40 KB of variables of a library fit")
			}
			if top, _ := e.ReadPointer(mainThread + e.thread.stackTop); top != stackBase+stackSize {
				t.Errorf("the stack ends at 0x%x", top)
			}

			// Keys, on the main thread, and the list of threads.
			key := e.Alloc(8, ProtRead|ProtWrite)
			call("pthread_key_create", key, 0)
			k, _ := e.ReadU32(key)
			call("pthread_setspecific", uint64(k), 0x1234)
			if got := call("pthread_getspecific", uint64(k)); got != 0x1234 {
				t.Errorf("pthread_getspecific = 0x%x", got)
			}
			if self := call("pthread_self"); self != mainThread || int32(call("pthread_gettid_np", self)) != int32(e.kctx.Pid) {
				t.Errorf("the main thread is 0x%x", self)
			}
			if head, _ := e.ReadPointer(e.threadList); head != mainThread {
				t.Errorf("the first thread of the list is 0x%x", head)
			}
			if next, _ := e.ReadPointer(mainThread); next != 0 {
				t.Errorf("and after it comes 0x%x", next)
			}

			cfg.RandSeed = 4
			other := orderEmulator(t, "", cfg)
			if v, _ := other.ReadPointer(at); v == guard {
				t.Error("another seed gives the same guard")
			}
		})
	}
}

// The test libraries, written for Android 6, on Android 14.
func TestLibrariesOnAndroid14(t *testing.T) {
	for _, kind := range []*abi{arm64ABI, arm32ABI} {
		t.Run(kind.name, func(t *testing.T) {
			cfg := android14(kind)
			lib := func(name string) string {
				return "testdata/" + name + map[bool]string{true: "-arm32"}[kind.ptr == 4] + ".so"
			}
			if got := callInt(t, orderEmulator(t, lib("device"), cfg), "cpp_catch", 21); got != 42 {
				t.Errorf("a C++ exception: %d", got)
			}
			if got := callInt(t, orderEmulator(t, lib("compat"), cfg), "elf_tls"); got != 606 {
				t.Errorf("thread-local variables: %d", got)
			}
			for _, fn := range []string{"suspends", "files", "memory", "socketpairs"} {
				if got := callInt(t, orderEmulator(t, lib("kernel"), cfg), fn); got != 1 {
					t.Errorf("%s: check %d failed", fn, -got)
				}
			}
		})
	}
}

func mustRead(t *testing.T, e *Emulator, addr, n uint64) []byte {
	t.Helper()
	b, err := e.be.MemRead(addr, n)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Applications for Android 11 and later get addresses with 0xb4 in the top byte from
// malloc, in 64 bits. What compares addresses takes them with it and without.
func TestMarkedAddresses(t *testing.T) {
	for _, api := range []int{34, 35, 36} {
		t.Run(strconv.Itoa(api), func(t *testing.T) { markedAddresses(t, newer(api, arm64ABI)) })
	}
}

func markedAddresses(t *testing.T, of Config) {
	const mark = uint64(0xb4) << 56
	for _, target := range []int{0, 34, 29} {
		cfg := of
		cfg.TargetSDK = target
		e := orderEmulator(t, "", cfg)
		call := func(name string, args ...uint64) uint64 {
			t.Helper()
			v, err := e.CallSymbol(name, args...)
			if err != nil {
				t.Fatal(name, err)
			}
			return v
		}
		p := call("malloc", 3*4096)
		if marked := p&(0xff<<56) == mark; marked != (target != 29) {
			t.Errorf("for version %d, malloc gives %#x", target, p)
		}
		if target == 29 {
			continue
		}
		plain := p &^ (0xff << 56)
		if e.WriteCString(p, "text") != nil || e.ModuleAt(e.modules[0].Base+100|mark) != e.modules[0] {
			t.Error("the host does not take it")
		}
		if s, _ := e.ReadCString(plain); s != "text" {
			t.Errorf("read without the mark: %q", s)
		}
		for name, args := range map[string][]uint64{"mprotect": {4096, 3}, "madvise": {4096, 4}, "mlock": {4096}, "msync": {4096, 4}, "mincore": {4096, plain}} {
			if r := call(name, append([]uint64{(p + 4095) &^ 4095}, args...)...); int32(r) != 0 {
				t.Errorf("%s = %d", name, int32(r))
			}
		}
		// A thread that waits by one address is woken by the other.
		sem, thread := call("malloc", 16), e.Malloc(8)
		call("sem_init", sem, 0, 0)
		wait, _ := e.Sym("sem_wait")
		if r := call("pthread_create", thread, 0, wait, sem); r != 0 {
			t.Fatal("pthread_create", r)
		}
		call("usleep", 1000)
		call("sem_post", sem&^(0xff<<56))
		id, _ := e.ReadU64(thread)
		if r := call("pthread_join", id, 0); r != 0 {
			t.Error("pthread_join", r)
		}
		call("free", p)
	}
}
