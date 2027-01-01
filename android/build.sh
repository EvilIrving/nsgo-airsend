#!/bin/bash
# Builds the AirSend Android host APK: NSGo embedded as an AAR, host manifest
# declares the accessibility service, queries, share filters and MainActivity.
set -euo pipefail
cd "$(dirname "$0")/.."
SDK="${ANDROID_HOME:-$HOME/Library/Android/sdk}"
BT="$(ls -d "$SDK"/build-tools/* | sort -V | tail -1)"
PLAT="$(ls -d "$SDK"/platforms/android-* | sort -V | tail -1)/android.jar"
VER="$(awk '/^version:/ {print $2}' nsgo.yaml)"
VER_CODE="$(echo "$VER" | awk -F. '{printf "%d", $1*10000 + $2*100 + $3}')"
OUT=android/build
rm -rf "$OUT"
mkdir -p "$OUT/aar" "$OUT/gen" "$OUT/classes" "$OUT/dex" "$OUT/stage/lib/arm64-v8a"

go tool nsgo build -embed -target android_arm64 >/dev/null
AAR="dist/AirSend-$VER-android_arm64/AirSend.aar"
(cd "$OUT/aar" && unzip -q "../../../$AAR")

"$BT/aapt2" compile --dir android/res -o "$OUT/res.zip"
"$BT/aapt2" link -o "$OUT/base.apk" --manifest android/AndroidManifest.xml -I "$PLAT" \
  --version-code "$VER_CODE" --version-name "$VER" \
  --java "$OUT/gen" --extra-packages dev.oneo.nsgo "$OUT/res.zip"

javac -encoding UTF-8 -classpath "$PLAT:$OUT/aar/classes.jar" -d "$OUT/classes" \
  $(find android/src "$OUT/gen" -name '*.java')

"$BT/d8" --lib "$PLAT" --min-api 28 --output "$OUT/dex" \
  $(find "$OUT/classes" -name '*.class') "$OUT/aar/classes.jar"

cp "$OUT/base.apk" "$OUT/app.apk"
cp "$OUT/dex/classes.dex" "$OUT/stage/"
cp "$OUT/aar/jni/arm64-v8a/libnsgo.so" "$OUT/stage/lib/arm64-v8a/"
EXTRA=""
if [ -d "$OUT/aar/assets" ]; then
  cp -R "$OUT/aar/assets" "$OUT/stage/assets"
  EXTRA="assets"
fi
(cd "$OUT/stage" && zip -q -r ../app.apk classes.dex lib/arm64-v8a/libnsgo.so $EXTRA)

"$BT/zipalign" -f 4 "$OUT/app.apk" "$OUT/aligned.apk"
# Sign with NSGo's project debug key so the host APK upgrades the standalone build in place.
PEM=".nsgo/android/debug.pem"
if [ -f "$PEM" ]; then
  awk '/BEGIN RSA PRIVATE KEY/,/END RSA PRIVATE KEY/' "$PEM" > "$OUT/debug.key"
  awk '/BEGIN CERTIFICATE/,/END CERTIFICATE/' "$PEM" > "$OUT/debug.crt"
  openssl pkcs12 -export -inkey "$OUT/debug.key" -in "$OUT/debug.crt" \
    -out "$OUT/debug.p12" -name nsgo -passout pass:android >/dev/null 2>&1
  "$BT/apksigner" sign --ks "$OUT/debug.p12" --ks-type PKCS12 --ks-pass pass:android \
    --ks-key-alias nsgo --out dist/releases/airsend-$VER-android-arm64.apk "$OUT/aligned.apk"
else
  "$BT/apksigner" sign --ks "$HOME/.android/debug.keystore" --ks-pass pass:android \
    --key-pass pass:android --ks-key-alias androiddebugkey \
    --out dist/releases/airsend-$VER-android-arm64.apk "$OUT/aligned.apk"
fi
"$BT/apksigner" verify dist/releases/airsend-$VER-android-arm64.apk
(cd dist/releases && shasum -a 256 "airsend-$VER-android-arm64.apk" > "airsend-$VER-android-arm64.apk.sha256")
ls -lh dist/releases/airsend-$VER-android-arm64.apk*
