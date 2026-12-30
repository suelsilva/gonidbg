# Plan: 32-bit libraries (`armeabi-v7a`)

Status: **done: 32-bit libraries run as 64-bit ones do, with threads, signals, system
calls, JNI and the same tools. Only a comparison with a phone is left.** Same rules as the rest of the fork: Go
only, `interp` engine, no cgo, no JVM, no other module. Asking for a 32-bit
library with `unicorn` or `dynarmic` is an error that says so.

## What was measured

| Question | Answer |
|---|---|
| How much ARM is there to implement? | 328k instructions of real code (Android 6 libc, the NDK's libc++, this repository's test libraries) use 134 integer and 48 VFP/NEON mnemonics. 78 of them cover 99% |
| Which modes? | Both. Every library mixes ARM and Thumb-2, except one built without `-mthumb` |
| System libraries? | unidbg has the Android 6 ones, 2.3 MB, under the licences `NOTICE` already lists for the 64-bit set |
| Relocations? | Four in those libraries: `ABS32`, `GLOB_DAT`, `JUMP_SLOT`, `RELATIVE`. They are `REL`: the addend is in the relocated word |
| Guest addresses? | The memory layout is below 4 GiB already. Only the mmap arena has no upper limit |
| Our own guest code? | `assets/compat/compat.c` and `emulator/testdata/kernel.c` build for ARM as they are; `device.c` needs four lines for its registers |

The count covers what compilers emit. Obfuscated code and hand-written assembly
use more, so the decoder is written from the manual, not from this list.

## Design

**Interpreter: a new package, `internal/arm32`.** Same technique as `arm64`:
instructions decoded once per page into a handler and operands. Differences that
shape it:

- Two instruction sets. A page is decoded per mode, since the same bytes can be
  reached as ARM and as Thumb. Thumb entries are per halfword, and one that
  continues on the next page is decoded every time.
- `IT` blocks. The condition is state (`CPSR.IT`), not part of the instruction:
  it must survive a hook, a thread switch and a snapshot in mid-block.
- VFP is computed with integers (`softfloat.go`), for the rounding modes and the
  exception bits, which the 64-bit engine does not have. The host's arithmetic is
  used only where it cannot differ: rounding to nearest, with `IXC` already set.
- PC is a general register: reads give +8 or +4, writes branch and may change
  mode. Any `ldm`, `pop`, `add` or `ldr` can be a jump.
- `D` and `Q` registers overlap `S` ones, and AArch32 NEON always flushes
  denormals and gives the default NaN, while VFP follows `FPSCR`.

**Memory: `arm64.Memory` stays where it is.** It gains a constructor and, per
page, a slot for the second decoder. Its load and store paths do not change, so
64-bit speed should not either; the existing benchmarks decide.

**Everything above the CPU: one description of the ABI.** The emulator, kernel
and loader read registers and pointers in about 300 places. They go through a
small value with the pointer size, the argument registers and the call rules, set
once when the emulator starts. Not a second copy of the emulator.

**Choosing.** `Config.SOPath` decides by its ELF header. Without it,
`Config.ABI = "armeabi-v7a"`; the default stays `arm64-v8a`. One process has one
ABI, as in Android: loading the other kind is an error.

## What differs from 64 bits

| Area | 32 bits |
|---|---|
| Calls | R0 to R3, then the stack. JNI is soft-float: `float` in one register, `double` and `long` in an even pair or 8-aligned on the stack. `va_list` is a pointer |
| JNI | Same table order, 4-byte entries. `jvalue` stays 8 bytes |
| System calls | Number in R7, other numbers, 64-bit arguments in even pairs. `mmap2` counts pages. ARM-only ones: `set_tls`, `cacheflush`, `_llseek` |
| Structures | `stat64`, `timespec`, `iovec`, `msghdr`, `sigaction`, `sysinfo`, `rusage`, `statfs64`, signal frames |
| Thread pointer | `mrc p15, 0, r, c13, c0, 3`; `pthread_internal_t` has other offsets |
| Kernel helpers | Code at `0xffff0fa0`, `0xffff0fc0` and `0xffff0fe0`, called by older libraries |
| C++ exceptions | `.ARM.exidx`, found with `dl_unwind_find_exidx`. In Android 6's `libdl.so` it is a placeholder that returns its argument, as `dl_iterate_phdr` is: it has to be ours |
| Newer libraries | They import `__aeabi_read_tp`, which Android 6 lacks: goes in a 32-bit `libcompat.so` |
| What Java and files say | ABI lists, `os.arch`, `uname`, `/proc/cpuinfo`, `/system/lib` |

## Stages

Each ends with the 64-bit tests passing and its speed unchanged.

1. **Reference: done.** `internal/arm32/ref` has 12421 instructions, half ARM and
   half Thumb, run four times each; `emulator/testdata/libc.txt` has what libc
   and the compiler's 64-bit helpers print. See "The reference" below.
2. **ARM, Thumb-2 and VFP: done.** `internal/arm32`. The 16236 runs of stage 1
   that are not NEON match. Out of 860k encodings, random in 32 bits and all of
   the 16-bit ones, those LLVM knows and this does not are other coprocessors,
   the kernel's instructions and what the manual calls unpredictable.
3. **NEON: done.** All 49316 runs of stage 1 match. Of 300k random vector
   encodings, the only ones LLVM knows and this does not name registers past
   `D31` or use PC as an address.
4. **Loading and libc: done.** `emulator/abi.go` and `emulator/arm32.go`. All of
   the bundled libraries load, `libcrypto`'s SHA-256 is right, and the libc report
   of stage 1 comes out the same as ARM and as Thumb code. C++ exceptions, ELF TLS
   and threads, planned for stage 6, came along (`emulator/testdata/arm32.c`).
5. **Kernel: done.** Structures of longs are read and written by word
   (`internal/kernel/words.go`), and `internal/kernel/arm32.go` has the numbers,
   the arguments in pairs of registers and the calls that arm64 left out. Signal
   frames, planned for stage 6, came along, since timers and waits need them.
   `kernel.c` and the native functions of `device.c` give in 32 bits, as ARM and as
   Thumb code, what they give in 64; `arm32.c` makes the old calls by number.
   What is not served is listed in `internal/kernel/arm32_test.go`.
6. **JNI: done.** `emulator/jni32.go`. `emulator/testdata/jni.c` passes every type
   in the three forms of call, both ways, with the same results in 64 bits, ARM and
   Thumb. The libraries in `emulator/testdata` pass, the one of the APK too, and so do
   the tests of pools, snapshots and threads that have no arm64 code of their own.
   Java, `uname`, `/proc/cpuinfo` and `getauxval` agree on the processor.
   Hooks on functions, planned for stage 7, came along.
7. **Tools: done.** `internal/arm32/disasm.go` and its tables of patterns. It writes
   what `llvm-objdump` does for the instructions of stage 1, random ones of every
   pattern and all the code of the bundled libc, libm, libcrypto and libcpp
   (375k instructions). What differs is a choice: numbers in one base, `push {lr}`
   for `str lr, [sp, #-4]!`, `vext.8` for `vext.32`. Traces and the debugger
   (`emulator/disasm.go`) work in both kinds of code, across calls from one to the
   other and inside `IT` blocks.
8. **Audit: done.** See "The audit" below.

Stages 2 and 3 are most of the code: 5.6k lines, to `internal/arm64`'s 8.9k.

## The audit

- **Random programs.** C++ made at random, of arithmetic of every type, loops that
  become NEON, vectors, calls with many arguments, structures and atomics, built five
  ways each: as ARM and as Thumb code, with other optimizations and processors, and
  for arm64. A PC runs the same source. Of 126018 results of 526
  programs, 6 were others, from three programs. Those are the compiler's: its assembly
  says what the emulator did. One more such program is a test of the repository
  (`emulator/testdata/random.c`).
- **Real libraries**, in 64 and in 32 bits. Android's own `libcrypto`, `libssl`,
  `libz` and `libm` against Go (`emulator/reallibs_test.go`): hashes, AES, 3DES, RC4,
  big numbers, RSA and ECDSA both ways, compression both ways, 28 functions of
  numbers, and a TLS connection. By hand, with libraries that are not in the
  repository: SQLCipher 4.10 answers a script of SQL as SQLite on a PC does, and opens
  its encrypted file again; the 11 MB of MapLibre load and register 549 methods.
- **Sabotage.** Changes to `internal/arm32` picked at random by a program. Of 358, the tests
  noticed 326. Half of the others change no result; the other half has tests now
  (encodings that are not instructions, stores that end where the memory does, NaNs as
  the first operand).
- **Speed.** The same tasks take from 0.8 to 1.6 times what they take in
  64 bits; SHA-512 takes 1.7. SHA-256 took 2.4 until its instructions were here
  too, and takes 0.6 now.

## ARMv8

`internal/arm32/armv8.go` has what ARMv8 added to 32-bit code: loads that acquire and
stores that release, CRC32, `VSEL`, `VMAXNM`, `VRINT`, `VCVT` with a rounding of its own,
half precision from and to `double`, AES, SHA-1, SHA-256 and `VMULL.P64`. Newer
libraries are built with them. How they were checked is in [ANDROID14.md](ANDROID14.md),
stage 7.

`internal/arm32/newer.go` has what came later: half precision (ARMv8.2), its products added
to single ones, complex numbers, dot products and products of matrices, BF16, `VQRDMLAH` and
`VJCVT`. 13500 random instructions, a third of them undefined, do what QEMU 8.2's `max`
processor does, flags of exceptions included (`testdata/newer.txt.gz`). Where the two differ
the manual decided: QEMU writes a register too many for `VCMLA` of `D` registers by an
element, and says that a denormal that was flushed is exactly zero. The program that runs
them loads the registers, jumps to the instruction and prints what changed:
`testdata/newer.c`.

## Risks

- **A wrong instruction gives a wrong answer without failing.** This is why the
  reference comes first. The 64-bit interpreter was compared with Unicorn; that
  needs cgo and is not installed here.
- **The reference is a translator, not an ARM processor.** See the next section
  for what it gets wrong. A phone would settle those cases.
- **The ABI description touches files the 64-bit side depends on.** It is
  introduced alone, with no change of behaviour, before any 32-bit code uses it.

## The reference

Made by `internal/arm32/ref/gen` on Android 11's x86-64 emulator image, whose
translator runs `armeabi-v7a`. Needed only to make it again, as the JVM was for
the Java library; two runs give the same file.

About 45k of its 49k runs were compared with a model written from the rules in
the ARM manual, separately from any interpreter. Integer and saturating
arithmetic, flags, loads and stores, integer NEON and the reciprocal estimates
all agreed. Most of the other 4k are jumps, `IT` blocks and exclusive accesses.
The model was a throwaway script and is not in the repository.

Among those 4k there was a mistake, found when the interpreter disagreed: `VMOV`
between two general registers and two `S` ones used the wrong `S` registers. Its
24 instructions were taken out.

The comparison also found what this translator does its own way. None of it is in
the file, so it is tested from the manual: stage 2 does so for VFP, with exact
arithmetic (`softfloat_test.go`) and cases worked out by hand, and stage 3 for
NEON (`neon_test.go`).

- which NaN comes out of an operation, and its sign;
- `FPSCR`'s cumulative exception bits, except `QC`;
- flush-to-zero, default-NaN, and NEON's treatment of denormals and NaNs;
- rounding modes in `vfma.f64` and its kin, and in conversions from integers;
- NEON `vfma` and `vfms`, which it rounds twice.

The translator does not run `strt`, `strbt`, Thumb `strht`, `fldmiax`, `fstmiax` or the
half-precision `vcvt` at all, and crashes on undefined instructions and in
`longjmp`. System instructions (`svc`, `mrc`, coprocessor loads) are not there.

## Left out

`armeabi` (ARMv5/v6) beyond what v7 runs, hard-float JNI (Android does not have
it), Jazelle, ThumbEE, and Android 4.4's libraries.
