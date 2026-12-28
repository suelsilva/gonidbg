#!/bin/sh
# Rebuilds app-v1.apk, app-v2.apk and app-v3.apk, the same app signed with each
# scheme: ./build-apk.sh NDK-BIN BUILD-TOOLS ANDROID-JAR
# The key is made on the spot and thrown away; app-cert.sha256 is its certificate's.
set -e
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"
mkdir -p lib/arm64-v8a assets/sub
echo 'int dep_value(void) { return 1234; }' > dep.c
"$1/aarch64-linux-android24-clang" -shared -fPIC -Oz -s -o lib/arm64-v8a/libdep.so dep.c
"$1/aarch64-linux-android24-clang++" -x c++ -shared -fPIC -Oz -fno-builtin -static-libstdc++ -s -o lib/arm64-v8a/libapp.so "$here/app.c" -Llib/arm64-v8a -ldep -landroid -ljnigraphics
printf 'hello asset' > assets/hello.txt
echo 1 > assets/sub/b; echo 2 > assets/sub/a
cp "$here/lookup.dex" classes.dex
cat > AndroidManifest.xml <<XML
<manifest xmlns:android="http://schemas.android.com/apk/res/android" package="com.example.app" android:versionCode="321" android:versionName="1.2.3-beta">
  <uses-sdk android:minSdkVersion="21" android:targetSdkVersion="34"/>
  <application android:debuggable="true" android:label="Test"/>
</manifest>
XML
"$2/aapt2" link --manifest AndroidManifest.xml -I "$3" -o base.apk
zip -q base.apk classes.dex assets/hello.txt assets/sub/a assets/sub/b lib/arm64-v8a/*.so
"$2/zipalign" -f 4 base.apk aligned.apk
keytool -genkeypair -keystore k.jks -storepass testtest -alias k -keyalg RSA -validity 10000 -dname CN=gonidbg-test 2>/dev/null
for v in 1 2 3; do
  "$2/apksigner" sign --ks k.jks --ks-pass pass:testtest --min-sdk-version 21 \
    --v1-signing-enabled $([ $v = 1 ] && echo true || echo false) --v2-signing-enabled $([ $v = 2 ] && echo true || echo false) \
    --v3-signing-enabled $([ $v = 3 ] && echo true || echo false) --out "$here/app-v$v.apk" aligned.apk
  rm -f "$here/app-v$v.apk.idsig"
done
keytool -exportcert -keystore k.jks -storepass testtest -alias k 2>/dev/null | sha256sum | cut -d' ' -f1 > "$here/app-cert.sha256"
