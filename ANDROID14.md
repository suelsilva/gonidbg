# Plan: a newer Android (14, API level 34)

Status: **stages 1 and 2 of 8 are done.** Same rules as the rest of the fork: Go only,
`interp` engine, no cgo, no JVM, no other module. Both versions are kept, side by side.
Android 6 stays the default until this one passes the same tests.

The libraries are not in the repository yet. The tests that need them look in
`$GONIDBG_ANDROID14`, a directory with `android/sdk34/lib64` and `lib` in it, and are
skipped without it.

## Why

The emulator says it is Android 6 and has its libraries. A library built for a newer
system runs if what it misses is in `libcompat.so`. What cannot be patched that way
is the behaviour: another allocator, other thread structures, another
`dlopen`, other properties.

## What was measured

| Question | Answer |
|---|---|
| Why 14? | It is the last version whose libraries are all published, built, in AOSP: bionic in `prebuilts/runtime`, the others in `prebuilts/vndk/v34`, which ended there. For 15 and 16 only bionic is, and it is the same file for both |
| Which files? | From branch `android14-release`: `com.android.runtime-arm64.apex` (11.2 MB) and `-arm.apex` (5.2 MB), of which only libc, libm, libdl and `ld-android` are kept. From `vndk/v34`: libc++, libz, libcrypto and libssl for both, 4.5 MB |
| Under which licence? | All of them allow redistribution: bionic Apache 2.0 and BSD, libc++ MIT or NCSA, zlib its own, BoringSSL those of OpenSSL and ISC. To be written in `NOTICE` when they enter |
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

Of 211 system calls that libc can make, 50 answer `ENOSYS`: extended attributes,
`inotify`, `membarrier`'s neighbours, message queues, `pidfd_*`, `mlock2`,
`process_madvise`. Part of them is also refused to an application on a phone.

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
3. **Start of the process.** The linker's half in Go: the shared globals, the slots
   below the thread pointer, the block of data of each thread, the order of
   `__libc_preinit`. Done when `snprintf`, `strerror`, `localtime` and C++ exceptions
   work.
4. **Memory.** Reservations of gigabytes that cost nothing until they are used, as the
   allocator (scudo) makes them. In 32 bits it asks for less. Snapshots and `Restore`
   have to stay as fast as they are.
5. **Threads and signals.** `pthread_create` and the rest on the new structures; the
   calls to the kernel that are missing.
6. **What an application sees.** Properties, `Build`, `/apex` paths in
   `/proc/self/maps` and `dladdr`, `dlopen` with namespaces (what Android 7 and later
   refuse to an application), `/dev/__properties__` as a directory, and what changed in
   the Java library: PSS, OAEP's mask, plain `"RSA"`, exceptions.
7. **ARMv8 instructions in 32-bit code.** Android 14's 32-bit libraries are built for
   them and Android 6's were not. libc++ does not start without loads and stores with
   acquire and release, and libm rounds with `VRINT`. libcrypto and libz use AES, SHA
   and CRC32 if the processor says it has them.
8. **Audit.** The random programs, the real libraries and the sabotage that the 32 bits
   went through, on both versions, in both ABIs; memory and start-up time.

## Open questions

- **Which device?** Android 6's properties are a Nexus 5X's, from unidbg. For 14 there
  is nothing to copy; the neutral choice is a generic AOSP build that says so. The
  values of a real device are the user's to give.
- **Size.** The binary carries the libraries: about 7 MB more, if both versions go.

## Risks

- **The list of what fails can grow**, as it did with the ARMv8 instructions.
- **Structures without a symbol to find them by.** Offsets inside libc change between
  versions; each has to be read from the source of the exact build and tested.
- **Nothing to compare with but the source and the SDK's images** until there is a
  phone.
