# Parity with unidbg

What unidbg offers for 64-bit Android libraries, and where this fork stands. The
goal is the same behaviour, in Go only: no JVM, no cgo, no other module. The
`interp` engine is the one everything here is tested with.

| Area | State | Notes |
|---|---|---|
| ARMv8.0 instructions | done | All of SIMD/FP checked against LLVM's disassembler: nothing missing, nothing extra |
| ARMv8.1+ instructions | done | Those of the features in `internal/arm64/features.go`, which are all that the Motorola of Android 14 announces: atomics, half precision, dot product, complex numbers, BF16, I8MM, SHA-3, SHA-512, SM3, SM4, signed pointers and the rest. A device has those its `/proc/cpuinfo` says, in `getauxval` and the identification registers too, and to another they are undefined. Those of a Snapdragon 8 Elite too: `RNDR`, the ordered counter, and the bits of `FEAT_AFP`, which change nothing. Decoding checked against LLVM, results against QEMU 8.2. No SVE, MTE or MOPS |
| Loading | done | `DT_NEEDED`, packed relocations, ELF TLS (the general-dynamic model is written but untested), libraries from the APK (`LoadAPKLibrary`) |
| Names in several libraries | done | Searched in Android 6's order, by the linker and `dlsym` (`emulator/link.go`), with the versions that they were linked with. `soinfo` and `r_debug` are in memory |
| C++ exceptions | done | |
| Newer libc functions | done | `libcompat.so`, loaded when a library imports from it, and compared with Android 14's libc |
| JNI | done | Every function of `JNINativeInterface`; missing classes and members follow the DEX |
| Java library without a handler | done | 93% of its methods and all constants: see [What is missing](#what-is-missing). `java.lang`, collections in the order of each Android, `java.io` and `java.nio` on the guest's files and memory, zip, regular expressions, JSON, `Properties`, `Context`, `PackageManager`, `SharedPreferences` in their file, and the resources of the APK |
| Unanswered Java calls | done | `StrictJNI` stops as unidbg does; `JNIUnanswered` lists them |
| RSA, `Signature`, keys | done | PKCS #1, OAEP, no padding; signatures of RSA (PKCS #1, PSS) and ECDSA on NIST's curves; `KeyFactory`, `KeyPairGenerator`, `BigInteger`, `SecureRandom`, the key of a certificate |
| Other ciphers and keys | done | Every mode of AES, DES, Blowfish and RC2, RC4, ChaCha20, wrapping, PBE and PBKDF2; DSA, DH, ECDH and X25519; certificates and the names in them; the providers as objects |
| Keys in hardware | no | `AndroidKeyStore` is left to the handler |
| APK | done | Manifest, v1/v2/v3 certificates, assets |
| `libandroid`, `libjnigraphics` | done | Assets, bitmaps, looper, sensors, configuration and shared memory. Compared with a real Android line by line (`emulator/testdata/ndk.c`). The sensors are those of the device, and measure what a phone on a table would, or `Config.SensorReading`; Java's `SensorManager`, `DisplayMetrics` and `Configuration` agree. Windows, frames, touches, keys and hardware buffers too (`emulator/testdata/media.c`): what is drawn on a Surface of `Emulator.NewSurface` goes to the host. The queue of input of a `NativeActivity`, `ASurfaceControl` and `ASurfaceTexture` are stubs |
| Shared mappings | done | Of `memfd`, `ashmem` and files: one page at several addresses, each with its own protection, and code written at one runs at another. `read`, `write`, `ftruncate`, `mremap` and a private mapping see what Linux's do, line by line (`emulator/testdata/mappings.c`). `interp` engine; on the others each mapping is a copy |
| Between processes | done | Descriptors and credentials through Unix sockets; locks (`fcntl`, `F_OFD_*`, `flock`) with waiting and `EDEADLK`; `seccomp` filters, with every action and `PTRACE_EVENT_SECCOMP`; `setrlimit` kept, and obeyed for descriptors and the size of files. Compared with Linux line by line, in both ABIs (`emulator/testdata/sharing.c`) |
| Accesses that a device refuses | done | After the end of a mapped file; atomic, and of 32 bits multiple, ones that are not aligned, by the rules of Armv8.0 or of 8.4 as the processor is; indirect branches to where there is no `BTI`, if it has it and the library says so. Compared with Linux and QEMU (`emulator/testdata/faults.c`) |
| `/dev/binder` | done | The driver's protocol, and the service manager of each Android. A service is a function of the host (`Config.Services`); nobody calls the guest |
| `libmediandk` | done | Formats, `AImageReader`, and `AMediaDrm` with the schemes and properties of `Config.DRM`: only ClearKey, and no identifier, unless it says otherwise. Compared with Android 12 line by line (`emulator/testdata/media.c`). There are no codecs, and no file is one of media |
| `libEGL`, `libGLESv1_CM`, `libGLESv2`, `libGLESv3`, `libcamera2ndk` | information only | What a phone says of its graphics processor and of its cameras, in those of `assets/devices`. Nothing is drawn, and no camera opens. See [ANDROID14.md](ANDROID14.md). |
| System calls | done | All that Android 14's libc makes. An application is refused the privileged ones, and hard links |
| Network sockets | done | Off unless `Config.Network` says otherwise: `socket` fails with `EACCES`, as for an app without permission. See [Network](#network). TCP, UDP and Unix sockets, compared with Linux line by line (`emulator/testdata/network.c`). Out of the guest, only what it starts, and IPv6 if it is given an address |
| `fork`, `vfork`, `clone` | done | `interp` engine only. The child really runs, with its own memory, as in unidbg. See [Processes](#processes) |
| `ptrace` | done | `interp` engine only. Threads and processes: stops for signals, system calls, single steps and events, memory, registers, `PTRACE_SEIZE`, hardware breakpoints and watchpoints. Compared with Linux line by line (`emulator/testdata/tracing.c`), except what only an ARM processor has |
| Other programs (`execve`, `system`, `popen`) | part | There are none. `Config.Exec` says what each one writes and how it ends; without it, it is as if they did not exist |
| Threads, signals, timers | done | `pthread_t` is libc's structure, so its functions work on it. Compared with a real Android, `emulator/testdata/threads.cc` |
| Properties | done | From the property area, as in unidbg, minus the serial number. `Config.Device` changes the whole device: properties, kernel, processor and memory |
| Hooks, tracing, debugger | done | In Go, instead of HookZz, Dobby, Whale and xHook |
| gdb and IDA servers | done | `Emulator.ServeGDB`, `-gdb` in the command: the remote protocol of gdb, which lldb and IDA ("Remote GDB debugger") speak too. Breakpoints, steps, watchpoints, threads, registers, memory, faults, the list of libraries and their files, and functions called from the debugger. Tried with LLDB 20 in both ABIs; not with gdb or IDA themselves. IDA's own `android_server` is not here |
| Stack unwinder | done | `Emulator.Backtrace`, and `bt` in the debugger: by `.eh_frame` and `.ARM.exidx`, through signal handlers, and by what a function saves where it has no table. Compared with the calls that really happen, one by one: 34000 stacks in both ABIs |
| 32-bit libraries (`armeabi-v7a`) | done | `interp` engine, ARMv7 to ARMv8.6. See [ARM32.md](ARM32.md) |
| Other Android versions | part | 14, 15 and 16 (API levels 34, 35 and 36) run everything that 6 does: see [ANDROID14.md](ANDROID14.md). unidbg bundles 19, 23 and 36 |
| Leaks of memory | done | `Emulator.TraceLeaks`: of `mmap`, and of `malloc` too |
| Agents (MCP), KernelTrace files | done | `Emulator.ServeMCP`, `Emulator.TraceKTR` |
| iOS | no | |

## Network

`Config.Network: &emulator.Network{}` (`-net` in the command) lets the code of the library
use the network of the machine that runs the emulator. **It is real**: a library that
sends something sends it, from your address. That is why it is not on by itself.

- What it reaches: public IPv4 addresses, and with `Address6`, which is the address that
  the guest is told it has, IPv6 ones. Private ones (`192.168.0.0/16`, `10.0.0.0/8`,
  the metadata service of clouds and so on) only with `LAN`. `127.0.0.1` is the guest's own,
  never this machine's, and no port is ever opened for others.
- `Allow` has the last word on each destination, `Log` is told of each, `Dial` puts
  something else in the place of the world (a server of a test, a proxy) and `Resolve` in
  the place of DNS.
- `getaddrinfo` and `gethostbyname` ask what plays netd here, on both versions of Android.
- Time: with a connection open, a wait takes real time, up to `Patience` (30 s) without
  anything coming; after that it is skipped over, as all are without a network.
- A snapshot keeps the connections open at that time, but not what goes through them: a
  connection cannot go back.

## Processes

`fork` copies the memory and the open files; `vfork` and `CLONE_VM` share the memory;
`clone` also makes threads. Waiting, signals between processes, groups, sessions, shared
memory with its locks, pipes, `/proc/<pid>` and `pidfd` are compared with Linux line by line
(`emulator/testdata/processes.c`).

- They take turns, like threads: a child runs while its parent waits for something, or in
  `RunThreads`. A parent that never waits leaves it stopped.
- The Java side is one for all of them.
- A child that returns to where the first process was called from ends there, with 0.
- A process that is not dumpable, as those of an application are not unless it is
  debuggable, keeps the others from tracing it and reading its memory, as on a device.
  `prctl(PR_SET_DUMPABLE, 1)` opens it.
- `PTRACE_TRACEME` of the first process works once, as if whoever started it traced it, but
  nobody is there to stop it. That was not compared with a device.
- What `libc` does in Go here, such as making a thread, makes fewer system calls than a
  device's for who traces them.

## What is missing

Every class of unidbg at commit `ad4004cc` (2026-12-30) was compared with this fork, and
what these documents and the code admit was collected. This is the whole list, in the order
it will be done. An item leaves it when it is done and compared, and what is found missing
later comes in here.

### What a library may notice

1. Done: `ptrace`.
2. Done: the Java library. unidbg hands these classes to the JVM that runs it. Here, of the
   3971 methods that Android 14 has in them, 3700 are answered (93%), and 220 of the others
   take lambdas or streams, which native code does not make. Left to the handler: channels of
   files, `CertPath` and lists of revoked certificates, `FileTime` of a `ZipEntry`,
   encoders and decoders of charsets, charsets other than UTF and Latin-1, `AES/GCM-SIV`, new
   parameters for DSA and DH, and `X509Certificate.toString`, which is OpenSSL's.
3. Done: descriptors sent through a Unix socket, and who sent them.
4. Done: locks on files, of processes, of open files, and `flock`.
5. Done: filters of system calls that a program sets up for itself, but for the one that
   answers through a descriptor (`SECCOMP_FILTER_FLAG_NEW_LISTENER`).
6. Done: the rest of `prctl`, the limits of a process, and the old calls of 32 bits.
7. Done: after the end of a mapped file there is `SIGBUS`, and `EFAULT` for system calls.
8. Done: `SIGBUS` for what has to be aligned and is not, in both ABIs, and `BTI`.
9. Done: the linker's list for debuggers (`r_debug`), Android 6's own (`soinfo`), and the
   versions of symbols. The symbols of the linker itself are nowhere: its file is not here.
10. Done: `libmediandk`, and `libandroid`'s windows, touches, frames and hardware buffers,
    which unidbg does not have. A reader of images that nobody empties loses the oldest one:
    Android makes who draws wait.
11. Done: IPv6 to the outside, with `Network.Address6`, and groups of UDP inside the device.
12. Done: `/dev/binder`, with the service manager and `Config.Services` behind it.
13. Done: half precision of ARMv8.2 in 32 bits, and what came with it and after it: complex
    numbers, dot products, matrices, BF16, `VQRDMLAH`, `VJCVT`.

### Tools

14. Done: a server for gdb, lldb and IDA.
15. Done: the unwinder by `.eh_frame` and `.ARM.exidx`.
16. Done: an MCP server for agents (`Emulator.ServeMCP`, `-mcp`) with the tools of unidbg's,
    but for those that assemble instructions and those of iOS; KernelTrace files
    (`Emulator.TraceKTR`, `-ktr`), read back by a test written from the format, and not by
    Cortex itself; and a library as it is in memory, to load or to read again
    (`Emulator.DumpModule`, `-dump`).
17. Frida's gadget, which takes 1 and 9: see [PLATFORMS.md](PLATFORMS.md).

### Platforms

18. Android 4.4 (API 19): not for now.
19. The Java code of an application run by Android's own runtime (`unidbg-art`), which takes
    a system image that Google does not let others distribute.
20. iOS. For what this and 19 would take, see [PLATFORMS.md](PLATFORMS.md).

### Different on purpose

- Without `Config.Epoch`, a wait that is skipped does not show in the guest's clock: it would
  run ahead of the real one. With it, it does.
- The value of a signed pointer: on a device it comes from keys that change with every start.

## What is compared with what

- **Instructions:** encodings with LLVM; the saturating ones also with an
  arbitrary-precision model written from the assembly text.
- **32-bit code:** with a translator of ARM code, LLVM, a PC running the same source,
  and Go, for what Android's own libraries compute; see [ARM32.md](ARM32.md).
- **Java library:** with a real JVM, `dvm/testdata/Ref.java`. Keys, RSA, signatures and
  `BigInteger`: `RefCrypto.java`, and Go's own. Where Android 6 is not as a PC (plain
  `"RSA"` has no padding, OAEP's mask, which exception comes when), with its source.
  Ciphers, certificates, names, `Properties` and Base64: `RefCiphers.java`, `RefCerts.java` and
  `RefMisc.java`; the names and `Properties` of Android 6 with its own code, run on a JVM. The
  constants are read out of a JVM and of Android's SDK (`Constants.java`), and the resources
  out of an APK that Android's `aapt2` made.
- **APK certificates:** with `apksigner`'s.
- **libc:** with what an Android 11 system prints, `emulator/testdata/libc.txt`.
- **Threads, signals and system calls:** with what an Android 12 system answers,
  `emulator/testdata/threads.txt`.
- **What an application of Android 14 sees:** with what a real application is told on
  Android 12 and 16, by native code (`emulator/testdata/system.txt`) and by the Java
  library (`dvm/testdata/java_android.txt`, `java_framework.txt`).
- **Functions newer than Android 6:** with Android 14's own libc,
  `emulator/testdata/newer.txt`.
- **Network, processes and `ptrace`:** the same C program on Linux and here, in both ABIs and on
  both versions of Android.
- **The order symbols are searched in:** with the source of Android 6's linker,
  `emulator/testdata/order`.
- **Everything else:** with what Linux and Android document, through the libraries
  in `emulator/testdata`. Nothing has been compared with a physical device yet.
