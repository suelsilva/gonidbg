# Newer versions of Android: 14, 15 and 16

This is the plan of Android 14 (API level 34), as it was done. What is of Android 15 and 16
is in [a section of its own](#android-15-and-16).

Status: **the 8 stages are done, and the libraries are in the repository.** Same rules as
the rest of the fork: Go only, `interp` engine, no cgo, no JVM, no other module. Both
versions are kept, side by side. Android 6 stays the default; `Config.API: 34`, or
`-api 34` in the command, runs Android 14.

Where the libraries come from is in [assets/SOURCES.md](assets/SOURCES.md), with the hash
of each. The tests run everything on both versions: `go test ./...`, and
`GONIDBG_TEST_API=34 go test -count=1 ./emulator` (without `-count=1`, Go may show the
result it kept of the other version).

## Why

The emulator says it is Android 6 and has its libraries. A library built for a newer
system runs if what it misses is in `libcompat.so`. What cannot be patched that way
is the behaviour: another allocator, other thread structures, another
`dlopen`, other properties.

## What was measured

| Question | Answer |
|---|---|
| Why 14? | It is the last version whose libraries are all published, built, in AOSP: bionic in `prebuilts/runtime`, the others in `prebuilts/vndk/v34`, which ended there. For 15 and 16 only bionic is, and it is the same file for both: they came later, with the rest from 14 |
| Which files? | From branch `android14-release`: `com.android.runtime-arm64.apex` (11.2 MB) and `-arm.apex` (5.2 MB), of which only libc, libm, libdl and `ld-android` are kept. From `vndk/v34`: libc++, libz, libcrypto and libssl for both, 4.5 MB |
| Under which licence? | All of them allow redistribution: bionic Apache 2.0 and BSD, libc++ MIT or NCSA, zlib its own, BoringSSL those of OpenSSL and ISC. In `NOTICE` and `assets/licenses`, and in every binary (`gonidbg -licenses`) |
| And liblog? | Published only as a stub to link with. Either built from its source with the NDK, or Android 6's, whose output is done in Go anyway |
| The emulator images of the SDK? | No. Android 11 and 12 for PC do have ARM libraries, but their libc hands `malloc`, `exit` and others to the PC's (`native_bridge_malloc`): it is not the libc of a phone. The SDK's terms are another obstacle. They are good to try things on |
| Newer libraries of an app on Android 6's libc? | They work: Android 12's libcrypto, libssl, libc++ and libz load and initialize today |
| The newer libc, as things are? | It loads, and `atoi`, `getpid` and `snprintf` give the right text. What fails is below |

What failed with Android 12's libc (the images'), and then in the same way with the real
one of Android 14:

| What | Why |
|---|---|
| `strlen` crashes, and 8 more of `<string.h>` | They are `IFUNC` symbols: the address is of a function that chooses which one to use. The loader calls it as if it were the function |
| `snprintf` ends in a deadlock, `libc++` and `libcrypto` do not initialize | `TLS_SLOT_BIONIC_TLS`, at -1 from the thread pointer, holds the libc's data of each thread. Here there is something else in that place |
| the allocator does not start | It reserves 8.25 GB without using them (`PROT_NONE`), and the arena refuses |
| `__loader_shared_globals` and others are stubs | They are the dynamic linker's half, `ld-android.so`, which here is Go |

Of 217 system calls that libc can make, 52 answered `ENOSYS`: extended attributes,
`inotify`, links, `splice`, `pidfd_*`, `process_vm_readv`, `mlock2`, and those that an
application is refused.

## Stages

Each one ends with the tests of the repository passing, on Android 6 and on what
exists of 14.

1. **Choosing the version: done.** `Config.API`, 23 or 34, and `-api` in the command.
   `emulator/android.go` has what depends on it: the directory of the files and the
   offsets in a thread's structure. Those of Android 14 are the same as Android 6's up
   to the TLS slots, which are no longer in it.
2. **Loader: done.** `IFUNC` symbols and `IRELATIVE` relocations, on both versions.
   Every library of a load is mapped before any is relocated, since choosing a function
   runs the library's code. Android 14's libc starts in both ABIs, and its string
   functions are right.
3. **Start of the process: done.** `emulator/start.go`. Android 14's libc runs its own
   constructors, `__libc_preinit` and the others, with what the linker leaves for it:
   the shared globals, the slot below the thread pointer, the data of each thread, the
   guard of the stack. The offsets in those structures were read from the code of the
   libc that is used. The allocator, `snprintf`, `strerror`, C++ exceptions,
   thread-local variables, libcrypto and libssl work.
4. **Memory: done.** A mapping without access is
   only an entry in a table until some of it gets access. The interpreter ignores the
   top byte of the address of data, as every 64-bit ARM process sees it: the allocator
   keeps a mark there. `malloc` returns addresses with `0xb4` in that byte to
   applications built for Android 11 and later (`Config.TargetSDK`, or the APK's), as
   the system does, and what compares addresses in Go takes them with it and without.
5. **Threads and signals: done**, on both versions. `emulator/testdata/threads.cc` has
   30 probes of threads, locks, signals and system calls, with what they print on
   Android 12's emulator image, where libc and kernel are real. Before, 6 of the first 25
   gave the same with Android 14's libc; now all do, in both ABIs, and Android 6's differ
   only where its libc does (`olderLibc` in `threadsref_test.go`). What was wrong or
   missing:
   - a signal did not wake a thread that slept or waited for a lock; `EINTR` and
     `SA_RESTART` are as in Linux now, and so are the order of signals and that an old
     one is not counted twice;
   - locks with priority inheritance (`FUTEX_LOCK_PI`), which Android 14's libc uses and
     which lost counts, and wakes for some waiters only (`FUTEX_WAKE_BITSET`);
   - each thread's alternate stack for signals, name, scheduling, place in `/proc`, and a
     stack or a policy that the program chose for it;
   - while the main thread sleeps, the others and the timers run at their times, not once
     at the end;
   - the 52 calls: symbolic links, named pipes, extended attributes,
     `inotify`, `splice`, the memory of the process, `pidfd_*`, capabilities.
6. **What an application sees: done.** Two references, both of a real application on the
   emulator images of Android 12 and 16, which agree on nearly everything, and Android
   14's source where they do not: `emulator/testdata/system.cc` for native code and
   `dvm/testdata/RefAndroid.java`, `RefAndroidExtra.java` for the Java library.
   - **Libraries:** the runtime's are in `/apex` for `/proc/self/maps`, `dladdr` and
     `dl_iterate_phdr`; what the linker wrote is read-only afterwards. `dlopen` has
     namespaces: the application's libraries and the public ones, and for the others
     the linker's messages. `dlsym(RTLD_DEFAULT)` finds what was loaded with who asks,
     not what another library of the application has. `dladdr` names a symbol only if the
     address is in it, on both versions: it used to name the one before.
   - **Files:** what the policy hides (`emulator/appview.go`), which error comes for
     each, symbolic links, modes, owners, and `/proc/self` as a kernel 5.15 writes it.
     `/proc/self/mem` reads and writes the memory, on both versions.
   - **Process:** environment, limits, groups, parent, signals that ART leaves blocked,
     `AT_SECURE`, seccomp told but not done.
   - **Time zones:** there were none, and every local time was GMT. Now IANA's 2025a.
     Android 6 keeps its own file, of 2015, in which Brazil still has summer time.
   - **Properties and `Build`:** those of the device (see below).
   - **Java library:** the exceptions of conscrypt and of the little that BouncyCastle
     still does, GCM's rule of not encrypting twice, `BigInteger.hashCode`, what is said
     of bad indexes and numbers, `System.getProperty`, `Context`'s directories.
     3,620 cases are the same. OAEP turned out not to have changed.

   Not the same, and why: 106 lines of `system.txt` begin with `#`. Most are of
   the image (its processor, its version, files that are not here). The others are
   limits: the linker and `[vdso]` are not in the map of the memory, `liblog` is Android
   6's, and files that exist but have nothing to show (`/system/bin/sh`,
   `framework.jar`) cannot be opened. `Double.toString` gives the shortest digits, as
   Android 16 does; Android 14 gives one more for some numbers, as 1 in 6 powers of two.
7. **ARMv8 instructions in 32-bit code: done.** `internal/arm32/armv8.go`. Android 14's 32-bit libraries are built for
   them and Android 6's were not. libc++ does not start without loads and stores with
   acquire and release, and libm rounds with `VRINT`. libcrypto and libz use AES, SHA
   and CRC32 if the processor says it has them, which it now does (`AT_HWCAP2`), on
   Android 6 too. Checked with LLVM (encodings and text); a translator of ARM code
   (`lda` and `stl` in 32 bits, the others through the same C program built for 64,
   where only the maximum of +0 and -0 was other: it goes by PC rules there, and this by
   the manual's); Go (AES, SHA, rounding, the real libcrypto, libz, libm and a TLS 1.3
   connection of Android 14); and random C++ programs, against a PC.
8. **Audit: done.** All the tests of `emulator` run on either version
   (`GONIDBG_TEST_API=34`), and pass. What it found:
   - `libcompat.so`, which gives Android 6 the functions of newer versions, was compared
     with Android 14's own libc (`emulator/testdata/newer.cc`, 371 lines in each ABI).
     About 45 answers were wrong, some of them badly: `in6addr_any` was not exported,
     the C11 mutexes had the wrong constants, `iconv` took encodings that Android does
     not have, the signals above 32 did not exist in 32 bits, positions beyond 4 GiB
     were cut there, `glob` had neither braces nor escapes.
   - Of what the NDK offers, by its own lists: libc, libm, libdl, liblog and libz are
     complete on 14, with `libcompat.so` for what the published libc is too old for,
     except what only Android 15 has. On 6, libz's newer functions,
     `backtrace_symbols` and `posix_spawn` were added.
     Missing: the complex functions of `long double`, the lists of all users and groups,
     sanitizers' hooks.
   - Android 14's `getifaddrs` failed without a netlink socket. There is one now,
     compared with Linux's.
   - `open` of a directory that does not exist gave `ENOTDIR`.

What is left: a `liblog` of its own. `libandroid` has its looper, sensors and configuration
now, on both versions (`assets/ndk/android.c`).

## The processor

The newer instructions are in `internal/arm64/newer*.go`. How they were checked:

- **Which words are instructions:** 1.1 million of them, against LLVM's disassembler with
  and without the extensions. Nothing missing, nothing extra.
- **Results:** 60 thousand cases against QEMU 8.2, with NaNs, infinities, denormals and
  limits. Where it was different, it was QEMU's doing: `LDAPUR` with a negative offset
  reads another address than `LDUR` there, and scalar `FCVTZS` of a half leaves the sign
  in the bits above. 4400 of the cases are in the tests (`testdata/newer.bin.gz`).
- **A program:** `emulator/testdata/processor.cc`, from today's compiler, against Go's own
  SHA-512 and SHA-3, with exceptions and `longjmp` through signed return addresses.

It also found two mistakes in what was there before: infinity times zero plus a quiet NaN
has to be the default NaN, and `FMAXV` and its kin go by halves, which tells which NaN
comes out.

What is not as in a phone:

- The signature of a pointer is another function's, with fixed keys: a real one depends on
  keys nobody can read. A wrong one is a `SIGILL` at the check, as with `FEAT_FPAC`.
- `BTI` marks do nothing: a jump to where there is none is not refused.
- Atomics that cross 16 bytes work, where a phone gives `SIGBUS`.
- `FPCR`'s rounding mode counts only in conversions, and `FPSR` has only `QC`, as before. The
  modes of `FEAT_AFP`, in processors that have it, are kept as they are written, and change
  nothing: `NEP`, `AH` (which `FEAT_RPRES` goes with) and `FIZ`.
- `RNDR` never runs out of numbers: they are those of `getrandom`.

## The phones

`KnownDevice` has these, with the Android 14 that their makers published, unless the name says another. Each file in
`assets/devices` says where every part of it comes from, and what in it is estimated.
[PHONES.md](PHONES.md) has what confirms each.

The last column is `Countries`: where that exact model number was approved for sale, with the
record that says so in the file. `BR` is always the number of its approval by Anatel, from
[its open data](https://www.anatel.gov.br/dadosabertos/paineis_de_dados/certificacao_de_produtos/produtos_certificados.zip); the other countries are
those of the regulatory labels that Motorola puts in the system for that number. An empty one
says nothing of where the phone is sold: it was not found, or not looked for. To use only the
phones of a country:

```go
for _, name := range emulator.KnownDevicesOf("BR") {
	d, _ := emulator.KnownDevice(name) // d.Countries["BR"] is "Anatel 117072300330"
	...
}
```

```bash
go run ./cmd/gonidbg -devices BR    # their names, numbers, versions of Android and records
go run ./cmd/sotrace -aparelhos BR
```

| Name | Processor | Kernel | Libraries | Approved for sale in |
| --- | --- | --- | --- | --- |
| `motorola-edge-50-pro` (the default) | Snapdragon 7 Gen 3: 4 Cortex-A715 and 4 Cortex-A510 | 5.15 | 64 and 32 bits | BR, AR, ES, FR, GB, IT, MX, PL |
| `motorola-edge-50-pro-android15` (the default of 15) | the same phone, with Android 15 | 5.15 | 64 and 32 bits | BR, AR, ES, FR, GB, IT, MX, PL |
| `motorola-edge-50-pro-android16` (the default of 16) | the same phone, with Android 16 | 5.15 | 64 and 32 bits | BR, AR, ES, FR, GB, IT, MX, PL |
| `galaxy-a05s` | Snapdragon 680: 4 Cortex-A73 and 4 Kryo Silver | 5.15 | 64 and 32 bits | |
| `galaxy-a15` | Helio G99: 2 Cortex-A76 and 6 Cortex-A55 | 5.10 | 64 and 32 bits | |
| `galaxy-a15-android15` | Helio G99: 2 Cortex-A76 and 6 Cortex-A55 | 5.10 | 64 and 32 bits | |
| `galaxy-a16` | Exynos 1330: 2 Cortex-A78 and 6 Cortex-A55 | 5.15 | 64 and 32 bits | |
| `galaxy-a24` | Helio G99: 2 Cortex-A76 and 6 Cortex-A55 | 5.10 | 64 and 32 bits | |
| `galaxy-a25` | Exynos 1280: 2 Cortex-A78 and 6 Cortex-A55 | 5.10 | 64 and 32 bits | BR |
| `galaxy-a26-android15` | Exynos 1380: 4 Cortex-A78 and 4 Cortex-A55 | 5.15 | 64 and 32 bits | |
| `galaxy-a34` | Dimensity 1080: 2 Cortex-A78 and 6 Cortex-A55 | 4.19 | 64 and 32 bits | |
| `galaxy-a34-android15` | Dimensity 1080: 2 Cortex-A78 and 6 Cortex-A55 | 6.6 | 64 and 32 bits | |
| `galaxy-a36-android15` | Snapdragon 6 Gen 3: 4 Cortex-A78 and 4 Cortex-A55 | 6.6 | 64 bits only | |
| `galaxy-a52` | Snapdragon 720G: 2 Kryo-4xx-Gold and 6 Kryo-4xx-Silver | 4.14 | 64 and 32 bits | |
| `galaxy-a52s` | Snapdragon 778G: 4 Cortex-A78 and 4 Cortex-A55 | 5.4 | 64 and 32 bits | BR |
| `galaxy-a54` | Exynos 1380: 4 Cortex-A78 and 4 Cortex-A55 | 5.15 | 64 and 32 bits | |
| `galaxy-a55` | Exynos 1480: 4 Cortex-A78 and 4 Cortex-A55 | 6.1 | 64 bits only | BR |
| `galaxy-a72` | Snapdragon 720G: 2 Kryo-4xx-Gold and 6 Kryo-4xx-Silver | 4.14 | 64 and 32 bits | |
| `galaxy-m14` | Exynos 1330: 2 Cortex-A78 and 6 Cortex-A55 | 5.15 | 64 and 32 bits | BR |
| `galaxy-m35-android16` | Exynos 1380: 4 Cortex-A78 and 4 Cortex-A55 | 5.15 | 64 and 32 bits | BR |
| `galaxy-m54` | Exynos 1380: 4 Cortex-A78 and 4 Cortex-A55 | 5.15 | 64 and 32 bits | BR |
| `galaxy-s21` | Exynos 2100: 1 Cortex-X1, 3 Cortex-A78 and 4 Cortex-A55 | 5.4 | 64 and 32 bits | BR |
| `galaxy-s21-fe` | Exynos 2100: 1 Cortex-X1, 3 Cortex-A78 and 4 Cortex-A55 | 5.4 | 64 and 32 bits | BR |
| `galaxy-s21-ultra` | Exynos 2100: 1 Cortex-X1, 3 Cortex-A78 and 4 Cortex-A55 | 5.4 | 64 and 32 bits | BR |
| `galaxy-s23` | Snapdragon 8 Gen 2: 1 Cortex-X3, 2 Cortex-A715, 2 Cortex-A710 and 3 Cortex-A510 | 5.15 | 64 and 32 bits | BR |
| `galaxy-s23-fe` | Exynos 2200: 1 Cortex-X2, 3 Cortex-A710 and 4 Cortex-A510 | 5.10 | 64 and 32 bits | BR |
| `galaxy-s23-fe-android15` | Exynos 2200: 1 Cortex-X2, 3 Cortex-A710 and 4 Cortex-A510 | 5.10 | 64 and 32 bits | BR |
| `galaxy-s23-plus` | Snapdragon 8 Gen 2: 1 Cortex-X3, 2 Cortex-A710, 2 Cortex-A715 and 3 Cortex-A510 | 5.15 | 64 and 32 bits | BR |
| `galaxy-s23-ultra` | Snapdragon 8 Gen 2: 1 Cortex-X3, 2 Cortex-A710, 2 Cortex-A715 and 3 Cortex-A510 | 5.15 | 64 and 32 bits | BR |
| `galaxy-s23-ultra-android15` | Snapdragon 8 Gen 2: 1 Cortex-X3, 2 Cortex-A710, 2 Cortex-A715 and 3 Cortex-A510 | 5.15 | 64 and 32 bits | BR |
| `galaxy-s24` | Exynos 2400: 1 Cortex-X4, 5 Cortex-A720 and 4 Cortex-A520 | 6.1 | 64 bits only | BR |
| `galaxy-s24-android15` | Exynos 2400: 1 Cortex-X4, 5 Cortex-A720 and 4 Cortex-A520 | 6.1 | 64 bits only | BR |
| `galaxy-s24-fe` | Exynos 2400e: 1 Cortex-X4, 5 Cortex-A720 and 4 Cortex-A520 | 6.1 | 64 bits only | BR |
| `galaxy-s24-plus` | Exynos 2400: 1 Cortex-X4, 5 Cortex-A720 and 4 Cortex-A520 | 6.1 | 64 bits only | BR |
| `galaxy-s24-ultra` | Snapdragon 8 Gen 3: 1 Cortex-X4, 5 Cortex-A720 and 2 Cortex-A520 | 6.1 | 64 bits only | BR |
| `galaxy-s24-ultra-android15` | Snapdragon 8 Gen 3: 1 Cortex-X4, 5 Cortex-A720 and 2 Cortex-A520 | 6.1 | 64 bits only | BR |
| `galaxy-s25-android15` | Snapdragon 8 Elite: 2 Oryon-Phoenix-L and 6 Oryon-Phoenix-M | 6.6 | 64 bits only | BR |
| `galaxy-s25-android16` | Snapdragon 8 Elite: 2 Oryon-Phoenix-L and 6 Oryon-Phoenix-M | 6.6 | 64 bits only | BR |
| `galaxy-s25-edge-android16` | Snapdragon 8 Elite: 2 Oryon-Phoenix-L and 6 Oryon-Phoenix-M | 6.6 | 64 bits only | BR |
| `galaxy-s25-plus-android16` | Snapdragon 8 Elite: 2 Oryon-Phoenix-L and 6 Oryon-Phoenix-M | 6.6 | 64 bits only | BR |
| `galaxy-s25-ultra-android15` | Snapdragon 8 Elite: 2 Oryon-Phoenix-L and 6 Oryon-Phoenix-M | 6.6 | 64 bits only | BR |
| `galaxy-s25-ultra-android16` | Snapdragon 8 Elite: 2 Oryon-Phoenix-L and 6 Oryon-Phoenix-M | 6.6 | 64 bits only | BR |
| `galaxy-z-flip3` | Snapdragon 888: 1 Cortex-X1, 3 Cortex-A78 and 4 Cortex-A55 | 5.4 | 64 and 32 bits | BR |
| `galaxy-z-flip5` | Snapdragon 8 Gen 2: 1 Cortex-X3, 2 Cortex-A710, 2 Cortex-A715 and 3 Cortex-A510 | 5.15 | 64 and 32 bits | BR |
| `galaxy-z-flip6` | Snapdragon 8 Gen 3: 1 Cortex-X4, 5 Cortex-A720 and 2 Cortex-A520 | 6.1 | 64 bits only | BR |
| `galaxy-z-fold3` | Snapdragon 888: 1 Cortex-X1, 3 Cortex-A78 and 4 Cortex-A55 | 5.4 | 64 and 32 bits | BR |
| `galaxy-z-fold5` | Snapdragon 8 Gen 2: 1 Cortex-X3, 2 Cortex-A710, 2 Cortex-A715 and 3 Cortex-A510 | 5.15 | 64 and 32 bits | BR |
| `galaxy-z-fold6` | Snapdragon 8 Gen 3: 1 Cortex-X4, 5 Cortex-A720 and 2 Cortex-A520 | 6.1 | 64 bits only | BR |
| `moto-g04` | Unisoc T606: 2 Cortex-A75 and 6 Cortex-A55 | 5.15 | 64 and 32 bits | BR |
| `moto-g06-android15` | Helio G81: 2 Cortex-A75 and 6 Cortex-A55 | 6.6 | 64 bits only | BR |
| `moto-g15-android15` | Helio G81: 2 Cortex-A75 and 6 Cortex-A55 | 6.6 | 64 bits only | BR |
| `moto-g17-android15` | Helio G81: 2 Cortex-A75 and 6 Cortex-A55 | 6.6 | 64 bits only | BR |
| `moto-g34` | Snapdragon 695: 2 Cortex-A78 and 6 Cortex-A55 | 5.4 | 64 and 32 bits | BR |
| `moto-g34-android15` | Snapdragon 695: 2 Cortex-A78 and 6 Cortex-A55 | 5.4 | 64 and 32 bits | BR, MX |
| `moto-g37-android16` | Dimensity 6300: 2 Cortex-A76 and 6 Cortex-A55 | 5.15 | 64 bits only | BR |
| `moto-g54` | Dimensity 7020: 2 Cortex-A78 and 6 Cortex-A55 | 5.10 | 64 and 32 bits | BR |
| `moto-g54-android15` | Dimensity 7020: 2 Cortex-A78 and 6 Cortex-A55 | 5.10 | 64 and 32 bits | BR |
| `moto-g55-android15` | Dimensity 7025: 2 Cortex-A78 and 6 Cortex-A55 | 5.10 | 64 and 32 bits | BR, CL, CO, MX |
| `moto-g67-android16` | Dimensity 6300: 2 Cortex-A76 and 6 Cortex-A55 | 5.15 | 64 bits only | BR, AR, MX |
| `moto-g73` | Dimensity 930: 2 Cortex-A78 and 6 Cortex-A55 | 5.10 | 64 and 32 bits | BR |
| `moto-g75` | Snapdragon 6 Gen 3: 4 Cortex-A78 and 4 Cortex-A55 | 5.10 | 64 and 32 bits | BR |
| `moto-g75-android15` | Snapdragon 6 Gen 3: 4 Cortex-A78 and 4 Cortex-A55 | 5.10 | 64 and 32 bits | BR |
| `moto-g75-android16` | Snapdragon 6 Gen 3: 4 Cortex-A78 and 4 Cortex-A55 | 6.6 | 64 and 32 bits | BR |
| `moto-g84` | Snapdragon 695: 2 Cortex-A78 and 6 Cortex-A55 | 5.4 | 64 and 32 bits | BR, AR, MX |
| `moto-g84-android15` | Snapdragon 695: 2 Cortex-A78 and 6 Cortex-A55 | 5.4 | 64 and 32 bits | BR, AR, MX |
| `moto-g85` | Snapdragon 6s Gen 3: 2 Cortex-A78 and 6 Cortex-A55 | 6.1 | 64 bits only | BR, AR, MX |
| `moto-g85-android15` | Snapdragon 6s Gen 3: 2 Cortex-A78 and 6 Cortex-A55 | 6.1 | 64 bits only | BR, AR, MX |
| `moto-g85-android16` | Snapdragon 6s Gen 3: 2 Cortex-A78 and 6 Cortex-A55 | 6.1 | 64 bits only | BR, AR, MX |
| `motorola-edge-30` | Snapdragon 778G+: 4 Cortex-A78 and 4 Cortex-A55 | 5.4 | 64 and 32 bits | BR, AR, AU, CO, GB, IN, IT, KR, MX, PL, RU |
| `motorola-edge-30-neo` | Snapdragon 695: 2 Cortex-A78 and 6 Cortex-A55 | 5.4 | 64 and 32 bits | BR, AR, CL, CO, GB, IT, MX, PE, PL |
| `motorola-edge-30-ultra` | Snapdragon 8+ Gen 1: 1 Cortex-X2, 3 Cortex-A710 and 4 Cortex-A510 | 5.10 | 64 and 32 bits | BR, AR, GB, IN, MX, PE, PL |
| `motorola-edge-40-android15` | Dimensity 8020: 4 Cortex-A78 and 4 Cortex-A55 | 6.6 | 64 and 32 bits | BR, AR, CL, CO, ES, GB, IN, IT, KR, MX, PE |
| `motorola-edge-50-fusion` | Snapdragon 6 Gen 1: 4 Cortex-A78 and 4 Cortex-A55 | 5.10 | 64 and 32 bits | BR, AR, MX |
| `motorola-edge-50-fusion-android15` | Snapdragon 6 Gen 1: 4 Cortex-A78 and 4 Cortex-A55 | 5.10 | 64 and 32 bits | BR, AR, MX |
| `motorola-edge-50-fusion-android16` | Snapdragon 6 Gen 1: 4 Cortex-A78 and 4 Cortex-A55 | 5.10 | 64 and 32 bits | BR, AR, MX |
| `motorola-edge-50-neo` | Dimensity 7300: 4 Cortex-A78 and 4 Cortex-A55 | 6.1 | 64 bits only | BR, CO, MX |
| `motorola-edge-50-neo-android16` | Dimensity 7300: 4 Cortex-A78 and 4 Cortex-A55 | 6.1 | 64 bits only | BR, CO, MX |
| `motorola-edge-50-ultra` | Snapdragon 8s Gen 3: 1 Cortex-X4, 4 Cortex-A720 and 3 Cortex-A520 | 6.1 | 64 bits only | BR, AR, CL, CO, IN, MX, PE |
| `motorola-edge-50-ultra-android15` | Snapdragon 8s Gen 3: 1 Cortex-X4, 4 Cortex-A720 and 3 Cortex-A520 | 6.1 | 64 bits only | BR, AR, CL, CO, IN, MX, PE |
| `motorola-edge-60-fusion-android15` | Dimensity 7300: 4 Cortex-A78 and 4 Cortex-A55 | 6.1 | 64 bits only | BR, AR, MX |
| `motorola-edge-60-pro-android16` | Dimensity 8350: 4 Cortex-A715 and 4 Cortex-A510 | 6.1 | 64 bits only | BR, AR, ES, GB, IT, MX, PL, RU |
| `motorola-edge-70-android16` | Snapdragon 7 Gen 4: 5 Cortex-A720 and 3 Cortex-A520 | 6.6 | 64 bits only | BR, AR, CL, CO, MX, PE |
| `motorola-edge-70-fusion-android16` | Snapdragon 7s Gen 3: 4 Cortex-A720 and 4 Cortex-A520 | 6.1 | 64 bits only | BR, AR |
| `motorola-razr-50` | Dimensity 7300X: 4 Cortex-A78 and 4 Cortex-A55 | 6.1 | 64 bits only | BR, AU, ES, GB, IN, IT, MX, PL |
| `motorola-razr-50-android15` | Dimensity 7300X: 4 Cortex-A78 and 4 Cortex-A55 | 6.1 | 64 bits only | BR, AU, ES, GB, IN, IT, MX, PL |
| `motorola-razr-50-ultra` | Snapdragon 8s Gen 3: 1 Cortex-X4, 4 Cortex-A720 and 3 Cortex-A520 | 6.1 | 64 bits only | BR, AR, AU, ES, GB, IN, IT, KR, MX |
| `motorola-razr-50-ultra-android15` | Snapdragon 8s Gen 3: 1 Cortex-X4, 4 Cortex-A720 and 3 Cortex-A520 | 6.1 | 64 bits only | BR, AR, AU, ES, GB, IN, IT, KR, MX |
| `motorola-razr-60-ultra-android15` | Snapdragon 8 Elite: 2 Oryon-Phoenix-L and 6 Oryon-Phoenix-M | 6.6 | 64 bits only | BR, AR, ES, GB, IT, MX, RU |
| `motorola-thinkphone-android16` | Snapdragon 8+ Gen 1: 1 Cortex-X2, 3 Cortex-A710 and 4 Cortex-A510 | 5.10 | 64 and 32 bits | BR, CL, ES, GB, IN, MX, PE, PL |
| `pixel-6` | Tensor: 2 Cortex-X1, 2 Cortex-A76 and 4 Cortex-A55 | 5.10 | 64 and 32 bits | |
| `pixel-6-android15` | Tensor: 2 Cortex-X1, 2 Cortex-A76 and 4 Cortex-A55 | 6.1 | 64 and 32 bits | |
| `pixel-6-pro-android15` | Tensor: 2 Cortex-X1, 2 Cortex-A76 and 4 Cortex-A55 | 6.1 | 64 and 32 bits | |
| `pixel-6a` | Tensor: 2 Cortex-X1, 2 Cortex-A76 and 4 Cortex-A55 | 5.10 | 64 and 32 bits | |
| `pixel-6a-android15` | Tensor: 2 Cortex-X1, 2 Cortex-A76 and 4 Cortex-A55 | 6.1 | 64 and 32 bits | |
| `pixel-7` | Tensor G2: 2 Cortex-X1, 2 Cortex-A78 and 4 Cortex-A55 | 5.10 | 64 bits only | |
| `pixel-7-android15` | Tensor G2: 2 Cortex-X1, 2 Cortex-A78 and 4 Cortex-A55 | 6.1 | 64 bits only | |
| `pixel-7-pro` | Tensor G2: 2 Cortex-X1, 2 Cortex-A78 and 4 Cortex-A55 | 5.10 | 64 bits only | |
| `pixel-7-pro-android15` | Tensor G2: 2 Cortex-X1, 2 Cortex-A78 and 4 Cortex-A55 | 6.1 | 64 bits only | |
| `pixel-7a` | Tensor G2: 2 Cortex-X1, 2 Cortex-A78 and 4 Cortex-A55 | 5.10 | 64 bits only | |
| `pixel-7a-android15` | Tensor G2: 2 Cortex-X1, 2 Cortex-A78 and 4 Cortex-A55 | 6.1 | 64 bits only | |
| `pixel-8` | Tensor G3: 1 Cortex-X3, 4 Cortex-A715 and 4 Cortex-A510 | 5.15 | 64 bits only | |
| `pixel-8-android15` | Tensor G3: 1 Cortex-X3, 4 Cortex-A715 and 4 Cortex-A510 | 6.1 | 64 bits only | |
| `pixel-8-pro-android15` | Tensor G3: 1 Cortex-X3, 4 Cortex-A715 and 4 Cortex-A510 | 6.1 | 64 bits only | |
| `pixel-9-android15` | Tensor G4: 1 Cortex-X4, 3 Cortex-A720 and 4 Cortex-A520 | 6.1 | 64 bits only | |
| `pixel-9-android16` | Tensor G4: 1 Cortex-X4, 3 Cortex-A720 and 4 Cortex-A520 | 6.1 | 64 bits only | |
| `pixel-9-pro-android15` | Tensor G4: 1 Cortex-X4, 3 Cortex-A720 and 4 Cortex-A520 | 6.1 | 64 bits only | |
| `pixel-9-pro-xl-android15` | Tensor G4: 1 Cortex-X4, 3 Cortex-A720 and 4 Cortex-A520 | 6.1 | 64 bits only | |
| `pixel-9-pro-xl-android16` | Tensor G4: 1 Cortex-X4, 3 Cortex-A720 and 4 Cortex-A520 | 6.1 | 64 bits only | |
| `pixel-9a-android15` | Tensor G4: 1 Cortex-X4, 3 Cortex-A720 and 4 Cortex-A520 | 6.1 | 64 bits only | |
| `pixel-9a-android16` | Tensor G4: 1 Cortex-X4, 3 Cortex-A720 and 4 Cortex-A520 | 6.1 | 64 bits only | |
| `poco-c65` | Helio G85: 2 Cortex-A75 and 6 Cortex-A55 | 4.19 | 64 and 32 bits | BR |
| `poco-c65-android15` | Helio G85: 2 Cortex-A75 and 6 Cortex-A55 | 6.6 | 64 and 32 bits | BR |
| `poco-c71-android15` | T7250: 2 Cortex-A75 and 6 Cortex-A55 | 5.15 | 64 and 32 bits | BR |
| `poco-f5` | Snapdragon 7+ Gen 2: 1 Cortex-X2, 3 Cortex-A710 and 4 Cortex-A510 | 5.10 | 64 and 32 bits | |
| `poco-f5-android15` | Snapdragon 7+ Gen 2: 1 Cortex-X2, 3 Cortex-A710 and 4 Cortex-A510 | 5.10 | 64 and 32 bits | |
| `poco-f5-pro` | Snapdragon 8+ Gen 1: 1 Cortex-X2, 3 Cortex-A710 and 4 Cortex-A510 | 5.10 | 64 and 32 bits | |
| `poco-f5-pro-android15` | Snapdragon 8+ Gen 1: 1 Cortex-X2, 3 Cortex-A710 and 4 Cortex-A510 | 5.10 | 64 and 32 bits | |
| `poco-f6-android15` | Snapdragon 8s Gen 3: 1 Cortex-X4, 4 Cortex-A720 and 3 Cortex-A520 | 6.1 | 64 bits only | |
| `poco-f6-android16` | Snapdragon 8s Gen 3: 1 Cortex-X4, 4 Cortex-A720 and 3 Cortex-A520 | 6.1 | 64 bits only | |
| `poco-f6-pro` | Snapdragon 8 Gen 2: 1 Cortex-X3, 2 Cortex-A710, 2 Cortex-A715 and 3 Cortex-A510 | 5.15 | 64 and 32 bits | |
| `poco-f6-pro-android15` | Snapdragon 8 Gen 2: 1 Cortex-X3, 2 Cortex-A710, 2 Cortex-A715 and 3 Cortex-A510 | 5.15 | 64 and 32 bits | |
| `poco-f7-android15` | Snapdragon 8s Gen 4: 1 Cortex-X4 and 7 Cortex-A720 | 6.6 | 64 bits only | |
| `poco-f7-android16` | Snapdragon 8s Gen 4: 1 Cortex-X4 and 7 Cortex-A720 | 6.6 | 64 bits only | |
| `poco-f8-pro-android16` | Snapdragon 8 Elite: 2 Oryon-Phoenix-L and 6 Oryon-Phoenix-M | 6.6 | 64 bits only | BR |
| `poco-m6-pro` | Helio G99 Ultra: 2 Cortex-A76 and 6 Cortex-A55 | 5.10 | 64 and 32 bits | |
| `poco-m6-pro-android15` | Helio G99 Ultra: 2 Cortex-A76 and 6 Cortex-A55 | 5.10 | 64 and 32 bits | |
| `poco-m7-android16` | Snapdragon 685: 4 Cortex-A73 and 4 Kryo Silver | 5.15 | 64 and 32 bits | |
| `poco-x4-gt` | Dimensity 8100: 4 Cortex-A78 and 4 Cortex-A55 | 5.10 | 64 and 32 bits | |
| `poco-x5` | Snapdragon 695: 2 Cortex-A78 and 6 Cortex-A55 | 5.4 | 64 and 32 bits | BR |
| `poco-x6` | Snapdragon 7s Gen 2: 4 Cortex-A78 and 4 Cortex-A55 | 5.10 | 64 and 32 bits | BR |
| `poco-x6-android15` | Snapdragon 7s Gen 2: 4 Cortex-A78 and 4 Cortex-A55 | 5.10 | 64 and 32 bits | BR |
| `poco-x6-pro` | Dimensity 8300 Ultra: 4 Cortex-A715 and 4 Cortex-A510 | 6.1 | 64 bits only | BR |
| `poco-x6-pro-android15` | Dimensity 8300 Ultra: 4 Cortex-A715 and 4 Cortex-A510 | 6.1 | 64 bits only | BR |
| `redmi-12` | Helio G88: 2 Cortex-A75 and 6 Cortex-A55 | 4.19 | 64 and 32 bits | |
| `redmi-12-android15` | Helio G88: 2 Cortex-A75 and 6 Cortex-A55 | 6.6 | 64 and 32 bits | |
| `redmi-12c` | Helio G85: 2 Cortex-A75 and 6 Cortex-A55 | 4.19 | 64 and 32 bits | BR |
| `redmi-13` | Helio G91 Ultra: 2 Cortex-A75 and 6 Cortex-A55 | 5.10 | 64 and 32 bits | |
| `redmi-13-android15` | Helio G91 Ultra: 2 Cortex-A75 and 6 Cortex-A55 | 6.6 | 64 and 32 bits | |
| `redmi-13c` | Helio G85: 2 Cortex-A75 and 6 Cortex-A55 | 4.19 | 64 and 32 bits | BR |
| `redmi-13c-android15` | Helio G85: 2 Cortex-A75 and 6 Cortex-A55 | 6.6 | 64 and 32 bits | BR |
| `redmi-15-android16` | Snapdragon 685: 4 Cortex-A73 and 4 Kryo Silver | 5.15 | 64 and 32 bits | |
| `redmi-a3x` | T603: 8 Cortex-A55 | 5.15 | 64 and 32 bits | |
| `redmi-a5-android15` | T7250: 2 Cortex-A75 and 6 Cortex-A55 | 5.15 | 64 and 32 bits | BR |
| `redmi-note-12` | Snapdragon 685: 4 Cortex-A73 and 4 Kryo 265 Silver (as a Cortex-A53) | 5.15 | 64 and 32 bits | BR |
| `redmi-note-12-5g` | Snapdragon 4 Gen 1: 2 Cortex-A78 and 6 Cortex-A55 | 5.4 | 64 and 32 bits | BR |
| `redmi-note-12-android15` | Snapdragon 685: 4 Cortex-A73 and 4 Kryo Silver | 5.15 | 64 and 32 bits | BR |
| `redmi-note-12-pro-5g` | Dimensity 1080: 2 Cortex-A78 and 6 Cortex-A55 | 4.19 | 64 and 32 bits | BR |
| `redmi-note-12s` | Helio G96: 2 Cortex-A76 and 6 Cortex-A55 | 4.19 | 64 and 32 bits | |
| `redmi-note-12s-android15` | Helio G96: 2 Cortex-A76 and 6 Cortex-A55 | 6.6 | 64 and 32 bits | |
| `redmi-note-13` | Snapdragon 685: 4 Cortex-A73 and 4 Kryo Silver | 5.15 | 64 and 32 bits | BR |
| `redmi-note-13-5g` | Dimensity 6080: 2 Cortex-A76 and 6 Cortex-A55 | 5.10 | 64 and 32 bits | BR |
| `redmi-note-13-5g-android15` | Dimensity 6080: 2 Cortex-A76 and 6 Cortex-A55 | 6.6 | 64 and 32 bits | BR |
| `redmi-note-13-android15` | Snapdragon 685: 4 Cortex-A73 and 4 Kryo Silver | 5.15 | 64 and 32 bits | BR |
| `redmi-note-13-nfc-android15` | Snapdragon 685: 4 Cortex-A73 and 4 Kryo Silver | 5.15 | 64 and 32 bits | |
| `redmi-note-13-pro-5g` | Snapdragon 7s Gen 2: 4 Cortex-A78 and 4 Cortex-A55 | 5.10 | 64 and 32 bits | BR |
| `redmi-note-13-pro-5g-android15` | Snapdragon 7s Gen 2: 4 Cortex-A78 and 4 Cortex-A55 | 5.10 | 64 and 32 bits | BR |
| `redmi-note-13-pro-android15` | Helio G99 Ultra: 2 Cortex-A76 and 6 Cortex-A55 | 5.10 | 64 and 32 bits | |
| `redmi-note-14-pro` | Helio G100 Ultra: 2 Cortex-A76 and 6 Cortex-A55 | 5.10 | 64 and 32 bits | BR |
| `xiaomi-12-android15` | Snapdragon 8 Gen 1: 1 Cortex-X2, 3 Cortex-A710 and 4 Cortex-A510 | 5.10 | 64 and 32 bits | BR |
| `xiaomi-13` | Snapdragon 8 Gen 2: 1 Cortex-X3, 2 Cortex-A710, 2 Cortex-A715 and 3 Cortex-A510 | 5.15 | 64 and 32 bits | |
| `xiaomi-13-android15` | Snapdragon 8 Gen 2: 1 Cortex-X3, 2 Cortex-A710, 2 Cortex-A715 and 3 Cortex-A510 | 5.15 | 64 and 32 bits | |
| `xiaomi-13-android16` | Snapdragon 8 Gen 2: 1 Cortex-X3, 2 Cortex-A710, 2 Cortex-A715 and 3 Cortex-A510 | 5.15 | 64 and 32 bits | |
| `xiaomi-13-lite` | Snapdragon 7 Gen 1: 4 Cortex-A710 and 4 Cortex-A510 | 5.10 | 64 and 32 bits | BR |
| `xiaomi-13-lite-android15` | Snapdragon 7 Gen 1: 4 Cortex-A710 and 4 Cortex-A510 | 5.10 | 64 and 32 bits | BR |
| `xiaomi-13-ultra-android15` | Snapdragon 8 Gen 2: 1 Cortex-X3, 2 Cortex-A710, 2 Cortex-A715 and 3 Cortex-A510 | 5.15 | 64 and 32 bits | |
| `xiaomi-13-ultra-android16` | Snapdragon 8 Gen 2: 1 Cortex-X3, 2 Cortex-A710, 2 Cortex-A715 and 3 Cortex-A510 | 5.15 | 64 and 32 bits | |
| `xiaomi-14` | Snapdragon 8 Gen 3: 1 Cortex-X4, 5 Cortex-A720 and 2 Cortex-A520 | 6.1 | 64 bits only | |
| `xiaomi-14-ultra` | Snapdragon 8 Gen 3: 1 Cortex-X4, 5 Cortex-A720 and 2 Cortex-A520 | 6.1 | 64 bits only | |
| `xiaomi-14-ultra-android15` | Snapdragon 8 Gen 3: 1 Cortex-X4, 5 Cortex-A720 and 2 Cortex-A520 | 6.1 | 64 bits only | |
| `xiaomi-14t` | Dimensity 8300 Ultra: 4 Cortex-A715 and 4 Cortex-A510 | 6.1 | 64 bits only | BR |
| `xiaomi-15t-android15` | Dimensity 8400 Ultra: 8 Cortex-A725 | 6.6 | 64 bits only | BR |
| `generic` | AOSP's own build, which is nobody's phone | | 64 and 32 bits | |

- They are models, not phones: there is no serial number, IMEI or `android_id` in them.
- What changes is what describes the machine: properties, kernel, processor, memory, screen
  and sensors. The libraries are those of the version of Android, the same for all of its
  phones, not those that each maker built.
- The names of the chips, the memory, the screens, the speeds and the sensors, with their
  names and makers, are those of real phones: Google Play's catalogue of devices, as
  exported by one of its developers, and deviceinfo.app, to which their owners send them.
- The processors are of four kinds. Those with a Cortex-A510 or newer are of Armv9, here with
  what they have of Armv8 up to 8.7. Those with a Cortex-A55 and no newer are of Armv8.2: an
  instruction that they do not announce, such as those of SHA-3, is not there, as on the
  phone. Those of the Snapdragon 680 and 685 (Galaxy A05s, Redmi 15, Note 12 and Note 13, POCO
  M7) are of Armv8.0: the atomics of Armv8.1, and all that came after, end in `SIGILL`.
  Those of the Snapdragon 8 Elite (Galaxy S25, Razr 60 Ultra, POCO F8 Pro) have Qualcomm's own
  cores, with random numbers from an instruction: their `/proc/cpuinfo` was compared with those
  of two real phones, and is the same line by line.
- An application does not see all of the properties: which ones it cannot read (`Hidden`) was
  worked out from the SELinux policy of each phone, and it is as if they were not there. They
  differ. `ro.debuggable` and `ro.secure`, for one, are out of reach only where the vendor's
  part of the phone is of Android 14 or newer, which is in some 60 of them: that of an older
  one still lets them through. What `Config.Properties` has is always seen.
- What changes from one moment to the next is worked out from the time of the guest
  (`emulator/moment.go`), so that all the ways of asking agree and nothing jumps: the battery
  (`BatteryManager`, the intent `BATTERY_CHANGED`), how warm the phone is (`PowerManager`,
  `AThermal_*`), the speeds of the cores (`scaling_cur_freq`), and the memory and the disk in
  use. The days are ones that the emulator makes up, not measured in a phone, and none is like
  another (`emulator/habits.go`): it charges the whole night, or for a while in the morning, or
  twice in an afternoon, from the mains or from a computer, to the end or not. They come out of
  the date, the model and `Config.Unit`, any text that says which phone of that model it is:
  two units live different days, and one is always the same, in every run, with nothing kept
  anywhere. A unit also has its own disk in use and time since it was started. `Config.Battery`
  gives another battery, and with `Config.Epoch` it is always the same moment.
- **Who has it** (`Emulator.Owner`, `emulator/owner.go`): with a `Config.Unit` there is an
  operator, a network, applications that come and go (`emulator/apps.go`), sound, settings, `boot_id` and identifiers, which agree in Java, in the
  properties and in native code. The identifiers have the form of real ones and all end
  with `7e57`, so that they can be told apart: they are for tests. IMEI, IMSI,
  ICCID and serial number are refused, unless `Config.PhoneState` says that the application may.
- **Which phone a unit is**: `DeviceFor(unit, KnownDevicesOf("BR"))` chooses one of a list
  for a text such as the id of an account, always the same one, with nothing kept. With the
  same text in `Config.Unit` it has its own days too:

  ```go
  d, err := emulator.DeviceFor(account, emulator.KnownDevicesOf("BR"))
  e, err := emulator.New(emulator.Config{Device: d, Unit: account})
  ```

  When there are more phones to choose from, a unit keeps its own or has one of the new
  ones, never another of the old: from 96 to 106, about 1 in 11 changes. To have the same for
  ever, choose once, keep `d.Name` with the account, and use `KnownDevice` from then on: see
  [CONTAS.md](CONTAS.md), in Portuguese.
- **What the phone has** (`gpu`, `features`, `cameras` and `codecs` of the device): each of the
  phones says which graphics processor draws, which features `PackageManager` lists, which
  cameras there are and what `MediaCodecList` has. It is what a program asks for to know
  where it is, and nothing more: **nothing is drawn, no picture is taken and no sound or
  video is coded.**
  - `libEGL` and `libGLESv1_CM/v2/v3` are the project's own (`assets/ndk/egl.c`, `gles.c`).
    They make displays, configurations, contexts and surfaces, and `glGetString`,
    `glGetStringi` and `eglQueryString` give the texts of the phone's driver: the version is
    that in the driver of its very system, and the extensions are those in it that a real
    list of the same processor, or of the nearest one there is, also has. In those of ARM the
    version ends in a number that was not found. The limits of `glGetIntegerv` are not known:
    one is refused with `GL_INVALID_ENUM`, and the log says which was asked for.
  - `PackageManager.hasSystemFeature` and `getSystemAvailableFeatures` come from the files of
    permissions in the system, with what Android adds. One that only some of the versions
    sold have (NFC in a Galaxy A15) is not answered, and those of the maker are not there.
  - `CameraManager` and `libcamera2ndk` list the cameras: where they look, how big their
    pictures are, focal length, aperture and whether they steady themselves. Which one has
    which number, how each is turned and which has the light are estimated. Any other key is
    not answered, and opening one is refused as if the application had no permission. Where
    no phone of the model was found to say it, as in the Galaxy M54, there are no `cameras`,
    and it is not answered.
  - `MediaCodecList` comes from `media_codecs*.xml` in the system (or, where its about says
    so, in that of another phone of the maker with the same chip), and Android's own. Names,
    other names, types and whether one codes or decodes are there; capabilities (sizes,
    profiles) are not answered.
  - `libvulkan` is not there: only the version is known, from the features.
- The files of `/sys/devices/system/cpu` have how the cores are put together and how much each
  can do, from the device tree of the phone's system. The steps between the lowest and the
  highest speed are estimated, so `scaling_available_frequencies` and `stats` are not there.
- The disk is as large as the phone's, less what Android keeps, and its file systems are those
  of its table of partitions: `f2fs` for data in all of these, and for the system `erofs`, or
  `ext4` in some 30 of them.
  `/proc/meminfo` has all the lines of a phone's, most of them estimated.
- Those of Armv9 lack their SVE2 and MTE here, which they do not announce either. Of the phones,
  those with an Exynos, a Tensor or a chip of MediaTek do, and those with a Snapdragon do not.
- The revision of the cores and the list of what they can do are those that a phone with the same
  chip says, in 135 of the files; each says which. In the other 36 they are those of its nearest
  relative. The list changes with the kernel, and that is done here for the version of each:
  `ssbs` is no longer said since 5.10.224, 5.15.165, 6.1.105 and 6.6.46, if a core has Arm's
  erratum 3194386, and the kernels of Samsung say `bf16` where those of others hide it.
- A phone of 64 bits only refuses a library of 32 bits with an error.
- The Moto G54 has an Android 14 of another edition than that in Brazil: its file says which.
- The file of each phone begins with `about`: which edition it is, where each thing comes from,
  what is estimated, and what it does not have, such as a gyroscope or a compass. Of many of
  the Galaxy the system of the one sold in Brazil was not found, and it is that of another
  country, with another name, model and build.
- Not here, for want of something that says them:
  - phones with a Snapdragon 8 Elite Gen 5 (Galaxy S26 Ultra): it announces SVE2 and SME, and
    there are no instructions of those here;
  - the Razr 60 Ultra with Android 16 and the Edge 50 Neo with 15: the systems that were found
    are of the Chinese edition;
  - the Razr 40, the Razr 40 Ultra, the Edge 30 Fusion, the Moto G23, the POCO M4 5G, the POCO X5
    Pro and the Redmi 12 5G: no list was found of all the sensors that a real one has;
  - those of OnePlus, OPPO and realme, whose init joins the properties of parts of its own, and
    those of Nothing, whose system does not say the memory of Java;
  - the Galaxy A13 5G and the Redmi A3, whose systems run 32-bit applications only.
  - the Moto G53, whose Android 14 was found only in the edition of China.
- Another phone is a file in the same form, for `ReadDevice` or `-device file.json`.

`cmd/mkdevice` makes the files, from the system that the maker published, unpacked in a
directory or at an address, and from a recipe (`cmd/mkdevice/recipes`):

```bash
go run ./cmd/mkdevice cmd/mkdevice/recipes/galaxy-a55.json          # writes assets/devices/galaxy-a55.json
go run ./cmd/mkdevice -check cmd/mkdevice/recipes/galaxy-a55.json   # says how the file differs from the system
go run ./cmd/mkdevice -pack lists                                    # adds the files of its system to assets/systems
```

`lists` is a directory with a `NAME.txt` for each device: a line for each file that its system has in `framework`, `lib`
and `lib64` of each partition, with its path as the phone has it, a tab, and `=size`, `>target` of a link, or `/` for a directory (see
`internal/systems`). They are read from the same system as the rest, and a test wants one for every device. A library sees the
names, the sizes and the links; what is in the files is not here.

- From the system: the properties, joined as `init` does; the kernel; and the cores, their
  speeds and the timer, if there is a device tree.
- From the recipe, by a person: where the system is, which of its phones it is, what the
  maker's own `init` does, the screen, the memory, the sensors, and what to say of it all.
- What it does not find it asks for, or says that somebody has to look at. A property that
  tells one phone from another is left out.

## Android 15 and 16

`Config.API: 35` and `36`, `-api` in the command, `-android 15` and `16` in `sotrace`. All the
tests run on both, and the phone is the same Motorola, with each version.

- **Libraries:** AOSP publishes one bionic for the two, older than either. It starts as Android
  14's does, with one offset changed. The 19 functions of Android 15 that it lacks and the 9 of
  Android 16 are in `libcompat.so`, and `dlsym` and weak references find those of the version
  that runs, and no other. `gmtime` says `UTC` and not `GMT`, and in Android 16 `SIGRTMIN` is
  42, as theirs do. libc++, libz, libcrypto and libssl are Android 14's.
- **Reference:** an application and a program on Android 16's emulator image, for native code
  (`latest.cc`, `newer.cc`, `threads.cc`, `system.cc`) and for Java (`RefNewer.java`,
  `RefAndroid.java`, `RefAndroidExtra.java`), and AOSP's sources of 14, 15 and 16. There is no
  image of Android 15 here: what is said of it is by its source.
- **Java:** of the 3,860 cases of Android 14, one is other. What Android 15 changed counts for
  applications that are for it (`Config.TargetSDK`): the codes of Hebrew, Yiddish and
  Indonesian, the class of `Arrays.asList(...).toArray()`, indexes 0 in `String.format`. New
  constants of `Build`, versions of the libraries.
- **What it found that was wrong in all versions:** `renameat2` did not look at its flags; a file
  with a slash after its name was taken for a directory; a signal that ends `ppoll`, `pselect`
  or `epoll_pwait` was handled later than it should; `sched_getaffinity` took any size; in
  Android 14, `new Locale("he")` was not `iw`.
- **Not as in a phone:** `mbrlen` of no bytes is 0 and not -2; upper and lower case of letters
  that are not ASCII do not change in `towupper` and `towlower`, which ask ICU (in every
  version); `Random.ints` and TLS of the Java library are left to the handler; pages are of
  4 KB, as in the phones that are here. Nothing was compared with a phone.

## Open questions

- **Which device?** Settled: Android 6 is a Nexus 5X, as in unidbg, and Android 14 a
  Motorola Edge 50 Pro, unless `Config.Device` or `-device` says another. See below.
- **Cost**, measured: an emulator starts in 10 ms, to Android 6's 6, and takes 4 to 5 MB,
  to its 2.
- **Size.** The binary carries the libraries: 7.4 MB more for this version and its
  notices. A program that finds no `assets` directory unpacks only the version it runs.

## Risks

- **The list of what fails can grow**, as it did with the ARMv8 instructions.
- **Structures without a symbol to find them by.** Offsets inside libc change between
  versions; each has to be read from the source of the exact build and tested.
- **Nothing to compare with but the source and the SDK's images** until there is a
  phone.
