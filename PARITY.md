# Parity with unidbg

What unidbg offers for 64-bit Android libraries, and where this fork stands. The
goal is the same behaviour, in Go only: no JVM, no cgo, no other module. The
`interp` engine is the one everything here is tested with.

| Area | State | Notes |
|---|---|---|
| ARMv8.0 instructions | done | All of SIMD/FP checked against LLVM's disassembler: nothing missing, nothing extra |
| ARMv8.1+ instructions | done | Those of the features in `internal/arm64/features.go`, which are all that the Motorola of Android 14 announces: atomics, half precision, dot product, complex numbers, BF16, I8MM, SHA-3, SHA-512, SM3, SM4, signed pointers and the rest. A device has those its `/proc/cpuinfo` says, in `getauxval` and the identification registers too, and to another they are undefined. Decoding checked against LLVM, results against QEMU 8.2. No SVE, MTE or MOPS |
| Loading | done | `DT_NEEDED`, packed relocations, ELF TLS (the general-dynamic model is written but untested), libraries from the APK (`LoadAPKLibrary`) |
| Names in several libraries | done | Searched in Android 6's order, by the linker and `dlsym` (`emulator/link.go`). Symbol versions are not compared |
| C++ exceptions | done | |
| Newer libc functions | done | `libcompat.so`, loaded when a library imports from it, and compared with Android 14's libc. Starting programs fails, as `fork` does |
| JNI | done | Every function of `JNINativeInterface`; missing classes and members follow the DEX |
| Java library without a handler | done | `java.lang`, collections in Java's order, digests, AES/DES, Base64, streams, `Context`, `PackageManager` |
| Unanswered Java calls | done | `StrictJNI` stops as unidbg does; `JNIUnanswered` lists them |
| RSA, `Signature`, keys | done | PKCS #1, OAEP, no padding; signatures of RSA (PKCS #1, PSS) and ECDSA on NIST's curves; `KeyFactory`, `KeyPairGenerator`, `BigInteger`, `SecureRandom`, the key of a certificate |
| Other `Cipher`s, DSA, `KeyAgreement`, keys in hardware | no | Left to the handler |
| APK | done | Manifest, v1/v2/v3 certificates, assets |
| `libandroid`, `libjnigraphics` | done | Assets, bitmaps, looper, sensors, configuration and shared memory. Compared with a real Android line by line (`emulator/testdata/ndk.c`). The sensors are those of the device, and measure what a phone on a table would, or `Config.SensorReading`; Java's `SensorManager`, `DisplayMetrics` and `Configuration` agree. Windows, input, choreographer and hardware buffers are stubs |
| Shared mappings | no | Two mappings of one file or `ashmem` region are two copies |
| `libmediandk` | no | |
| System calls | done | All that Android 14's libc makes but `clone`. An application is refused the privileged ones, and hard links |
| Network sockets | no | `socket` fails with `EACCES`, as for an app without permission. Socket pairs work, and netlink tells of the loopback interface |
| `fork`, `clone` | no | Fail with `ENOSYS` |
| Threads, signals, timers | done | `pthread_t` is libc's structure, so its functions work on it. Compared with a real Android, `emulator/testdata/threads.cc` |
| Properties | done | From the property area, as in unidbg, minus the serial number. `Config.Device` changes the whole device: properties, kernel, processor and memory |
| Hooks, tracing, debugger | done | In Go, instead of HookZz, Dobby, Whale and xHook |
| gdb and IDA servers | no | |
| Stack unwinder | no | |
| 32-bit libraries (`armeabi-v7a`) | done | `interp` engine, ARMv7 and ARMv8.0. See [ARM32.md](ARM32.md) |
| Other Android versions | part | 14 (API level 34) runs everything that 6 does: see [ANDROID14.md](ANDROID14.md). unidbg bundles 19, 23 and 36 |
| iOS | no | |

## What is compared with what

- **Instructions:** encodings with LLVM; the saturating ones also with an
  arbitrary-precision model written from the assembly text.
- **32-bit code:** with a translator of ARM code, LLVM, a PC running the same source,
  and Go, for what Android's own libraries compute; see [ARM32.md](ARM32.md).
- **Java library:** with a real JVM, `dvm/testdata/Ref.java`. Keys, RSA, signatures and
  `BigInteger`: `RefCrypto.java`, and Go's own. Where Android 6 is not as a PC (plain
  `"RSA"` has no padding, OAEP's mask, which exception comes when), with its source.
- **APK certificates:** with `apksigner`'s.
- **libc:** with what an Android 11 system prints, `emulator/testdata/libc.txt`.
- **Threads, signals and system calls:** with what an Android 12 system answers,
  `emulator/testdata/threads.txt`.
- **What an application of Android 14 sees:** with what a real application is told on
  Android 12 and 16, by native code (`emulator/testdata/system.txt`) and by the Java
  library (`dvm/testdata/java_android.txt`, `java_framework.txt`).
- **Functions newer than Android 6:** with Android 14's own libc,
  `emulator/testdata/newer.txt`.
- **The order symbols are searched in:** with the source of Android 6's linker,
  `emulator/testdata/order`.
- **Everything else:** with what Linux and Android document, through the libraries
  in `emulator/testdata`. Nothing has been compared with a physical device yet.
