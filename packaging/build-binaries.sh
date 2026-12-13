#!/usr/bin/env bash
# dcx のバイナリを OS・CPU ごとに作る。秘密情報は使わない（署名は別スクリプト）。
# 使い方: packaging/build-binaries.sh <版 例 1.0.0> [出力先 既定 dist/bin]
# 出力: <出力先>/<os>-<arch>/dcx(.exe)。macOS の lipo が使える環境では darwin-universal/dcx も作る。
set -euo pipefail

version="${1:?版（例 1.0.0）を指定してください}"
out="${2:-dist/bin}"
cd "$(dirname "$0")/.."

targets="darwin-arm64 darwin-amd64 windows-amd64 windows-arm64 linux-amd64 linux-arm64"
for t in $targets; do
  os="${t%-*}"
  arch="${t#*-}"
  exe="dcx"
  [ "$os" = "windows" ] && exe="dcx.exe"
  mkdir -p "$out/$t"
  echo "build $t"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" \
    go build -trimpath -ldflags "-s -w -X main.version=${version}" -o "$out/$t/$exe" .
done

if command -v lipo >/dev/null 2>&1; then
  mkdir -p "$out/darwin-universal"
  lipo -create -output "$out/darwin-universal/dcx" "$out/darwin-arm64/dcx" "$out/darwin-amd64/dcx"
  echo "build darwin-universal"
fi
