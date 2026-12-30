# Platforms that are not here

What it would take to have them, from reading the source of unidbg's modules (September 2026)
and what this fork has already. Nothing here was tried: each needs files of others that have
to be downloaded first, under their terms.

| | Android's own Java runtime | iOS | Frida's gadget |
|---|---|---|---|
| In unidbg | `unidbg-art`, 4.7k lines of Java | `unidbg-ios`, 65k lines | 0.4k lines |
| Files needed | 444 MB from Google, 741 MB unpacked | a firmware of Apple, of gigabytes | one library of the Frida project |
| May the repository have them | no | no | yes, by its licence |
| What there is to reuse here | nearly all of the emulator | the processors, memory, debuggers, traces | all |
| Go only | yes | yes | yes |
| Recommendation | worth doing | a project of its own | first, it is the smallest |

## Android's own Java runtime (ART)

**What it gives.** The Java code of an application runs: classes, static initializers, what a
library asks of its own Java side. Today that is the handler's work (`Config.JNI`), helped by
the 3700 methods of the Java library that are done in Go. An application whose native code
calls much of its own Java, or a signature that is computed half in Java, needs one method
answered by hand for each of those calls.

**How unidbg does it.** It loads `libart.so` of Android 16 as one more library, calls
`JNI_CreateJavaVM` with the boot class path of the system, and from there uses the real JNI.
Methods are replaced, or answered by the host, for the services that are other processes on a
device. There are no activities, and only 64-bit code runs.

**What is here already.** The linker with namespaces and the libraries of Android 14;
threads, futexes, signals with their frames (ART turns a `SIGSEGV` into a
`NullPointerException`), `sigaltstack`, `memfd`, shared mappings, `membarrier`,
`/dev/binder` with a service manager and services of the host, `/proc/self/maps` and the rest
of the files of a process, and copies of a booted emulator in milliseconds.

**What is missing.**

1. A reader of the system image: a disk of the SDK's emulator, an ext4 partition and the
   modules (`.apex`) in it. unidbg has 0.6k lines for that.
2. Files mapped a page at a time. A mapping reads the whole file now, and the classes of the
   system with their compiled code are a good part of those 741 MB.
3. What ART asks that nobody asked before. It is found by running it, one failure at a time:
   this is where the time goes, and what cannot be told beforehand.
4. The bridge: objects of the guest in Go, methods answered by Go, and services of the system
   such as the package manager and the settings.
5. A choice of version. unidbg uses Android 16; the libraries here are those of 14, and ART
   has to be of the same system as its `libc.so`.

**Risks.** Speed: the interpreter runs all of it, and nobody has measured how long ART takes to
start on it. A snapshot after the start pays that once for each process of the host, and not
for each call, so what matters is the memory and the time of that one start. That should be
the first thing to try, and to decide by.

**How to begin.** Download the image, unpack it with a throwaway tool, and call
`JNI_CreateJavaVM`. If it comes back, measure it: the rest is known work. That is a small part
of the whole, and answers the only open question.

## iOS

**What it gives.** Mach-O programs and libraries: C, Objective-C and Swift, for 64 bits, and
for 32 in the old systems.

**What there is to reuse.** The interpreters of both kinds of code, memory, snapshots, the
debugger, the servers for gdb and agents, and the traces. Nothing of what is Linux.

**What is missing**, by the size that it has in unidbg:

| Part | Lines of Java |
|---|---|
| Mach traps and messages: ports, tasks, threads, memory | 10.5k |
| System calls of Darwin, files, `kevent`, signals, threads | about 21k |
| Structures of the kernel and of the libraries | 4.7k |
| Mach-O, `dyld`, the shared cache of the system's libraries, and the rest | about 19k |
| Reading firmware: IPSW, HFS and APFS, LZFSE, encrypted images | 3.2k |
| Keychain, entitlements, IOKit, the Objective-C runtime | 3.6k |

**The files.** The libraries come from a firmware of Apple, which each user has to download.
They cannot be in a repository, nor in its tests: those would run only where the files are.
Without them there is nothing to compare with either.

**Recommendation.** Not as a part of this work. It shares no more than the processors
and the tools with what is here, and by the size that it has in unidbg it would add as much as
half of this repository again, for something that no Android library needs.
If it is ever wanted, its place is a package of its own over `internal/emu`, beginning by
Mach-O files that bring all they need, before the system's libraries.

## Frida's gadget

**What it gives.** Scripts of Frida, and its tools, on what is emulated.

**What it needs.** `libfrida-gadget.so` is a library like any other, which starts threads,
opens a socket and changes code. unidbg only supports it with 64-bit code of Android 16. What
it uses is here since the last steps: `ptrace`, the lists of the linker, threads that wait in
real time, the network inside the device, and code that changes while it runs.

**What is missing** is to try it: one file to download, and then what fails. Hooks in Go
(`HookAddr`, `Replace`) and the servers for gdb and for agents do most of what a script is for,
so it matters to who has scripts already.
