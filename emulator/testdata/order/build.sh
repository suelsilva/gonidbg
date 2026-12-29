#!/bin/sh
# Builds the libraries of order.c and ifunc.c: sh build.sh <NDK>/toolchains/llvm/prebuilt/<host>/bin
set -e
bin=$1
cd "$(dirname "$0")"
for abi in arm64:aarch64-linux-android arm32:armv7a-linux-androideabi; do
	out=${abi%%:*}
	mkdir -p "$out"
	lib() { # name, options and libraries, in the order they are to be searched
		name=$1
		shift
		"$bin/${abi#*:}23-clang" -shared -fPIC -O1 -fno-builtin -fsemantic-interposition -fno-emulated-tls -s -Wl,-z,undefs -Wl,--no-as-needed \
			-DLIB_$name -Wl,-soname,lib$name.so -o "$out/lib$name.so" "$source" "$@"
	}
	source=order.c
	lib first # the other half of the circle, for third to name
	lib third "$out/libfirst.so"
	lib first "$out/libthird.so"
	lib second -Wl,-Bsymbolic
	lib root "$out/libfirst.so" "$out/libsecond.so" -llog -ldl
	lib broken
	lib withbroken "$out/libthird.so" "$out/libbroken.so"
	source=ifunc.c
	lib chooser
	lib chosen "$out/libchooser.so"
	lib undecided
done
