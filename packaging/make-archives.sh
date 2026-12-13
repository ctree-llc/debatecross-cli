#!/usr/bin/env bash
# Linux の tar.gz と、全配布物の SHA-256（SHA256SUMS）を作る。
# 使い方: packaging/make-archives.sh <版> <バイナリの場所 既定 dist/bin> <配布物の置き場 既定 dist/release>
# 置き場にある *.pkg *.msi *.tar.gz をすべて SHA256SUMS に載せる（OS の違いは shasum / sha256sum を使い分ける）。
set -euo pipefail

version="${1:?版を指定してください}"
bin="${2:-dist/bin}"
rel="${3:-dist/release}"
cd "$(dirname "$0")/.."
mkdir -p "$rel"

for arch in amd64 arm64; do
  d="$bin/linux-$arch"
  # Actions の artifact をダウンロードすると実行権限が失われる。
  chmod 755 "$d/dcx"
  name="dcx_${version}_linux_${arch}.tar.gz"
  tar -czf "$rel/$name" -C "$d" dcx -C "$PWD" LICENSE
  echo "archive $name"
done

if command -v sha256sum >/dev/null 2>&1; then
  sum() { sha256sum "$@"; }
else
  sum() { shasum -a 256 "$@"; }
fi
(
  cd "$rel"
  files=$(ls -1 | grep -E '\.(pkg|msi|tar\.gz)$' | LC_ALL=C sort || true)
  [ -n "$files" ] || { echo "配布物がありません" >&2; exit 1; }
  # shellcheck disable=SC2086
  sum $files > SHA256SUMS
  cat SHA256SUMS
)
