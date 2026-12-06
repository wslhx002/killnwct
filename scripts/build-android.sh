#!/usr/bin/env bash
# 手工构建 Android APK（无需 Gradle / Android Studio）。
# 依赖：Android SDK build-tools、platforms、JDK、zip。
set -euo pipefail
cd "$(dirname "$0")/.."
ROOT="$(pwd)"

if [ -z "${ANDROID_HOME:-}" ] && [ -z "${ANDROID_SDK_ROOT:-}" ]; then
  for d in "$HOME/android-sdk" /opt/android-sdk /usr/lib/android-sdk; do
    if [ -d "$d/build-tools" ]; then export ANDROID_HOME="$d"; break; fi
  done
fi
SDK="${ANDROID_HOME:-${ANDROID_SDK_ROOT:-}}"
if [ -z "$SDK" ] || [ ! -d "$SDK/build-tools" ]; then
  echo "未找到 Android SDK，请设置 ANDROID_HOME（需含 build-tools 与 platforms）" >&2
  exit 1
fi

BT="$(ls -d "$SDK"/build-tools/* 2>/dev/null | sort -V | tail -1)"
PLATFORM="$(ls -d "$SDK"/platforms/android-* 2>/dev/null | sort -V | tail -1)"
ANDROID_JAR="$PLATFORM/android.jar"
if [ ! -f "$ANDROID_JAR" ]; then
  echo "缺少 $ANDROID_JAR，请先安装 platforms;android-34" >&2
  exit 1
fi

VERSION="${VERSION:-0.2.1}"
OUT="${OUT:-dist}"
BUILD="android/build"
APK="$OUT/lanlink-$VERSION.apk"

# d8 8.x 无法处理 JDK 22+ 生成的 class 文件（内部 NPE），因此强制使用 JDK 17~21。
find_jdk() {
  local cand ver
  for cand in "${JAVA17_HOME:-}" /opt/jdk17 "$HOME/jdk17" "${JAVA_HOME:-}"; do
    [ -n "$cand" ] && [ -x "$cand/bin/javac" ] || continue
    ver="$("$cand/bin/javac" -version 2>&1 | awk '{print $2}' | cut -d. -f1)"
    if [ "${ver:-0}" -ge 17 ] && [ "${ver:-0}" -le 21 ]; then
      echo "$cand"
      return 0
    fi
  done
  return 1
}
JDK="$(find_jdk || true)"
if [ -z "$JDK" ]; then
  echo "需要 JDK 17~21（JDK 22+ 生成的 class 文件会让 d8 崩溃）。" >&2
  echo "请设置 JAVA17_HOME，或安装到 /opt/jdk17。" >&2
  exit 1
fi
export JAVA_HOME="$JDK"
JAVAC="$JDK/bin/javac"

rm -rf "$BUILD"
mkdir -p "$BUILD/classes" "$BUILD/dex" "$BUILD/lib/arm64-v8a" "$OUT"

echo "==> [1/7] 编译 Android arm64 内核"
CGO_ENABLED=0 GOOS=android GOARCH=arm64 \
  go build -trimpath -ldflags "-s -w -X main.version=$VERSION" \
  -o "$BUILD/lib/arm64-v8a/liblanlink.so" ./cmd/lanlink

echo "==> [2/7] aapt2 link（生成基础 APK 与 R.java）"
"$BT/aapt2" link \
  -I "$ANDROID_JAR" \
  --manifest android/AndroidManifest.xml \
  -o "$BUILD/base.apk" \
  --java "$BUILD/gen" \
  --min-sdk-version 24 \
  --target-sdk-version 34 \
  --version-code 1 \
  --version-name "$VERSION"

echo "==> [3/7] javac（Java 源码 -> class）"
find android/java "$BUILD/gen" -name '*.java' 2>/dev/null > "$BUILD/sources.txt" || true
mkdir -p "$BUILD/classes"
"$JAVAC" -source 8 -target 8 -bootclasspath "$ANDROID_JAR" -encoding UTF-8 \
  -Xlint:-options -d "$BUILD/classes" @"$BUILD/sources.txt"

echo "==> [4/7] d8（class -> classes.dex）"
# shellcheck disable=SC2046
"$BT/d8" --min-api 24 --lib "$ANDROID_JAR" --output "$BUILD/dex" \
  $(find "$BUILD/classes" -name '*.class')

echo "==> [5/7] 打包 classes.dex 与 native 库"
cp "$BUILD/base.apk" "$BUILD/unsigned.apk"
(
  cd "$BUILD"
  zip -q -j unsigned.apk dex/classes.dex
  zip -q -r unsigned.apk lib
)

echo "==> [6/7] zipalign"
"$BT/zipalign" -f -p 4 "$BUILD/unsigned.apk" "$BUILD/aligned.apk"

echo "==> [7/7] 签名"
# 使用仓库内固定位置的调试签名密钥，保证后续版本可以直接覆盖安装。
KS="$ROOT/android/debug.keystore"
if [ ! -f "$KS" ]; then
  "$JDK/bin/keytool" -genkeypair -keystore "$KS" -storepass android -keypass android \
    -alias androiddebugkey -keyalg RSA -keysize 2048 -validity 10000 \
    -dname "CN=Android Debug,O=Android,C=US" >/dev/null 2>&1
fi
"$BT/apksigner" sign \
  --ks "$KS" --ks-pass pass:android --key-pass pass:android \
  --out "$APK" "$BUILD/aligned.apk"

"$BT/apksigner" verify --verbose "$APK" | head -6

echo
echo "APK 产物: $APK"
ls -lh "$APK"
