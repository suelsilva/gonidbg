#!/bin/sh
# Makes the APKs with resources that java_app_test.go reads, with Android's own aapt2:
#   ANDROID_HOME=... sh build-resources.sh
set -e
cd "$(dirname "$0")"
out=$PWD
tools=$ANDROID_HOME/build-tools/36.0.0
jar=$ANDROID_HOME/platforms/android-34/android.jar
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
cd "$dir"
mkdir -p res/values res/values-pt res/values-pt-rBR res/values-land res/values-sw600dp res/values-v31 res/values-night res/raw res/values-hdpi res/values-xxhdpi res/values-xxxhdpi
cat > AndroidManifest.xml <<'XML'
<manifest xmlns:android="http://schemas.android.com/apk/res/android" package="com.example.res" android:versionCode="7" android:versionName="1.2">
<uses-sdk android:minSdkVersion="21" android:targetSdkVersion="34"/><application android:label="@string/name"/></manifest>
XML
cat > res/values/v.xml <<'XML'
<resources>
<string name="name">An app</string><string name="hello">Hello, %1$s! %2$d</string><string name="styled">a <b>bold</b> word</string><string name="alias">@string/name</string>
<string name="system">@android:string/ok</string><string name="odd">é 中 😀 \n "q"</string><string name="empty"></string>
<integer name="count">42</integer><integer name="negative">-7</integer><integer name="hex">0xff</integer><bool name="yes">true</bool><bool name="no">false</bool>
<color name="red">#f00</color><color name="half">#80112233</color><dimen name="pad">16.5dp</dimen><dimen name="text">14sp</dimen><dimen name="tiny">0.2px</dimen><dimen name="inch">1in</dimen>
<item name="ratio" type="dimen" format="float">1.5</item><fraction name="part">25%</fraction>
<string-array name="days"><item>Mon</item><item>@string/name</item><item></item></string-array><integer-array name="numbers"><item>1</item><item>@integer/count</item><item>-3</item></integer-array>
<string name="where">default</string><string name="lang">default</string><string name="night">day</string><string name="sdk">old</string><string name="wide">narrow</string><string name="turn">upright</string>
</resources>
XML
echo '<resources><string name="lang">pt</string><string name="name">Um app</string></resources>' > res/values-pt/v.xml
echo '<resources><string name="lang">pt-BR</string></resources>' > res/values-pt-rBR/v.xml
echo '<resources><string name="turn">sideways</string></resources>' > res/values-land/v.xml
echo '<resources><string name="wide">wide</string></resources>' > res/values-sw600dp/v.xml
echo '<resources><string name="sdk">31</string></resources>' > res/values-v31/v.xml
echo '<resources><string name="night">night</string></resources>' > res/values-night/v.xml
for d in hdpi xxhdpi xxxhdpi; do echo "<resources><string name=\"where\">$d</string></resources>" > res/values-$d/v.xml; done
printf 'raw \001 bytes' > res/raw/blob.bin
"$tools/aapt2" compile --dir res -o res.zip
"$tools/aapt2" link -I "$jar" --manifest AndroidManifest.xml -o "$out/resources.apk" res.zip
sed -i s/Version=\"21/Version=\"34/ AndroidManifest.xml
"$tools/aapt2" link -I "$jar" --manifest AndroidManifest.xml --enable-sparse-encoding --enable-compact-entries -o "$out/resources-compact.apk" res.zip
