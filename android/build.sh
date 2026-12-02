#!/usr/bin/env bash
set -euo pipefail

source_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
repo=$(dirname -- "$source_dir")
apk=${1:?Usage: ANDROID_HOME=/path/to/sdk bash android/build.sh /path/to/AdaptiveVPN.apk}
sdk=${ANDROID_HOME:?Set ANDROID_HOME to the Android SDK}
sdk=$(cd -- "$sdk" && pwd)
tools=$sdk/build-tools/33.0.2
android_jar=$sdk/platforms/android-33/android.jar
ndk=${ANDROID_NDK_HOME:-$sdk/ndk/27.3.13750724}
ndk=$(cd -- "$ndk" && pwd)
compiler=$ndk/toolchains/llvm/prebuilt/linux-x86_64/bin
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT

mkdir -p "$work/classes" "$work/dex" "$work/lib/"{x86_64,arm64-v8a} "$(dirname -- "$apk")"
apk=$(realpath -m -- "$apk")
find "$source_dir/src" -name '*.java' -print0 | xargs -0 javac --release 8 -cp "$android_jar" -d "$work/classes"
jar cf "$work/classes.jar" -C "$work/classes" .
"$tools/d8" --min-api 33 --lib "$android_jar" --output "$work/dex" "$work/classes.jar"
(
    cd -- "$repo"
    CGO_ENABLED=1 GOOS=android GOARCH=amd64 CC="$compiler/x86_64-linux-android33-clang" \
        go build -trimpath -buildmode=c-shared -o "$work/lib/x86_64/libavp.so" ./cmd/avp-android
    CGO_ENABLED=1 GOOS=android GOARCH=arm64 CC="$compiler/aarch64-linux-android33-clang" \
        go build -trimpath -buildmode=c-shared -o "$work/lib/arm64-v8a/libavp.so" ./cmd/avp-android
)
"$tools/aapt2" link -I "$android_jar" --manifest "$source_dir/AndroidManifest.xml" -o "$work/app.apk"
(
    cd -- "$work"
    zip -q -j app.apk dex/classes.dex
    zip -q app.apk lib/x86_64/libavp.so lib/arm64-v8a/libavp.so
)
"$tools/zipalign" -f -p 4 "$work/app.apk" "$work/aligned.apk"
if [[ -n ${AVP_ANDROID_KEYSTORE:-} ]]; then
    "${tools}/apksigner" sign --v4-signing-enabled false --ks "$AVP_ANDROID_KEYSTORE" --out "$apk" "$work/aligned.apk"
else
    keytool -genkeypair -keystore "$work/debug.p12" -storepass android -alias avp \
        -keyalg RSA -keysize 2048 -validity 365 -dname 'CN=AdaptiveVPN Local Test'
    "$tools/apksigner" sign --v4-signing-enabled false --ks "$work/debug.p12" --ks-pass pass:android \
        --out "$apk" "$work/aligned.apk"
fi
"$tools/apksigner" verify "$apk"
