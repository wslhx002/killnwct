#!/usr/bin/env bash
# 交叉编译 MCTunnel 桌面 / Android(Termux) 二进制。
set -euo pipefail
cd "$(dirname "$0")/.."

VERSION="${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}"
OUT="${OUT:-dist}"
mkdir -p "$OUT"

build() {
  local os="$1" arch="$2" ext="${3:-}"
  echo "==> $os/$arch"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" \
    -o "$OUT/mctunnel-$os-$arch$ext" ./cmd/mctunnel
}

build linux   amd64
build linux   arm64
build linux   arm
build windows amd64 .exe
build windows arm64 .exe
build darwin  amd64
build darwin  arm64
# Android 目前使用纯 Go 构建，只有 arm64 支持内部链接（覆盖绝大多数手机）。
build android arm64

echo
echo "产物目录: $OUT"
ls -lh "$OUT"
