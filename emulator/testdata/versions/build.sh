#!/bin/sh
# Rebuilds the libraries of TestSymbolVersions and TestLinkerRecords: sh build.sh NDK-BIN
#
# libversions.so has three versions of a function, one of which only who asks for it finds,
# and a function that is only there for those linked long ago. The libuses ones were linked
# with libversions.so as it was at each time.
set -e
cd "$(dirname "$0")"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
for abi in aarch64-linux-android24:arm64-v8a armv7a-linux-androideabi24:armeabi-v7a; do
    cc="$1/${abi%%:*}-clang -shared -fPIC -O1 -s"
    out=${abi##*:}
    mkdir -p "$out"
    for v in 1 2 3; do
        mkdir -p "$work/$v"
        echo "int which(void) { return $v; } int gone(void) { return -$v; }" > "$work/then.c"
        echo "V$v { global: which; gone; local: *; };" > "$work/then.map"
        $cc -Wl,--version-script="$work/then.map" -Wl,-soname,libversions.so -o "$work/$v/libversions.so" "$work/then.c"
        echo "int which(void); int uses(void) { return which(); }" > "$work/uses.c"
        [ $v = 1 ] && echo "int gone(void); int old(void) { return gone(); }" >> "$work/uses.c"
        $cc -L"$work/$v" -Wl,-soname,libuses$v.so -o "$out/libuses$v.so" "$work/uses.c" -lversions
    done
    cat > "$work/now.c" <<'C'
__asm__(".symver which1, which@V1\n.symver which2, which@@V2\n.symver which3, which@V3\n.symver gone1, gone@V1");
int which1(void) { return 1; }
int which2(void) { return 2; }
int which3(void) { return 3; }
int gone1(void) { return -1; }
C
    echo "V1 { global: *; }; V2 {} V1; V3 {} V2;" > "$work/now.map"
    $cc -Wl,--version-script="$work/now.map" -Wl,-soname,libversions.so -o "$out/libversions.so" "$work/now.c"
done
