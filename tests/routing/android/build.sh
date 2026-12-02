#!/usr/bin/env bash
set -euo pipefail

source_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
output_dir=${1:?Usage: ANDROID_HOME=/path/to/sdk bash build.sh /path/to/output}
sdk=${ANDROID_HOME:?Set ANDROID_HOME to the Android SDK}
tools=$sdk/build-tools/33.0.2
android_jar=$sdk/platforms/android-33/android.jar
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT

mkdir -p -- "$output_dir" "$work/classes" "$work/dex"
output_dir=$(cd -- "$output_dir" && pwd)
javac --release 8 -cp "$android_jar" -d "$work/classes" "$source_dir"/*.java
jar cf "$work/classes.jar" -C "$work/classes" .
"$tools/d8" --min-api 33 --lib "$android_jar" --output "$work/dex" "$work/classes.jar"
keytool -genkeypair -keystore "$work/probe.p12" -storepass android -alias probe \
    -keyalg RSA -keysize 2048 -validity 365 -dname 'CN=AdaptiveVPN Routing Test'

for name in included excluded vpn; do
    manifest=$source_dir/probe.xml
    if [[ $name == vpn ]]; then
        manifest=$source_dir/vpn.xml
    fi
    "$tools/aapt2" link -I "$android_jar" --manifest "$manifest" \
        --rename-manifest-package "dev.adaptivevpn.routing.$name" -o "$work/base.apk"
    zip -q -j "$work/base.apk" "$work/dex/classes.dex"
    "$tools/zipalign" -f -p 4 "$work/base.apk" "$work/aligned.apk"
    "$tools/apksigner" sign --ks "$work/probe.p12" --ks-pass pass:android \
        --out "$output_dir/$name.apk" "$work/aligned.apk"
    "$tools/apksigner" verify "$output_dir/$name.apk"
done
