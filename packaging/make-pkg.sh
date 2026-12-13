#!/usr/bin/env bash
# macOS の .pkg を作る（/usr/local/bin/dcx に入る）。
# 使い方: packaging/make-pkg.sh <版> <dcx のバイナリ> <出力先 既定 dist/release>
#
# 環境変数（どれも秘密の値そのものは CI の秘密情報から渡す。リポジトリには書かない）:
#   DCX_MAC_APP_IDENTITY        Developer ID Application の証明書名（バイナリへの署名）
#   DCX_MAC_INSTALLER_IDENTITY  Developer ID Installer の証明書名（.pkg への署名）
#   DCX_NOTARY_KEY_PATH / DCX_NOTARY_KEY_ID / DCX_NOTARY_ISSUER
#                               App Store Connect の API キー（.p8 のパス・キー ID・Issuer ID）。公証に使う
#   DCX_REQUIRE_MAC_SIGNING     true のときは署名・公証に必要な設定をすべて要求する（配布用 CI）。
# 署名・公証の設定を省いた .pkg は手元での確認用。
set -euo pipefail

version="${1:?版を指定してください}"
binary="${2:?dcx のバイナリを指定してください}"
out="${3:-dist/release}"
cd "$(dirname "$0")/.."
[ "$(uname)" = "Darwin" ] || { echo "macOS でだけ動きます" >&2; exit 1; }

if [ "${DCX_REQUIRE_MAC_SIGNING:-}" = true ]; then
  : "${DCX_MAC_APP_IDENTITY:?Developer ID Application の署名設定が必要です}"
  : "${DCX_MAC_INSTALLER_IDENTITY:?Developer ID Installer の署名設定が必要です}"
  : "${DCX_NOTARY_KEY_PATH:?公証用の API キーが必要です}"
  : "${DCX_NOTARY_KEY_ID:?公証用のキー ID が必要です}"
  : "${DCX_NOTARY_ISSUER:?公証用の Issuer ID が必要です}"
fi

mkdir -p "$out"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
root="$work/root"
mkdir -p "$root/usr/local/bin" "$root/usr/local/share/doc/dcx"
cp "$binary" "$root/usr/local/bin/dcx"
chmod 755 "$root/usr/local/bin/dcx"
install -m 644 LICENSE "$root/usr/local/share/doc/dcx/LICENSE"

if [ -n "${DCX_MAC_APP_IDENTITY:-}" ]; then
  codesign --force --options runtime --timestamp --sign "$DCX_MAC_APP_IDENTITY" "$root/usr/local/bin/dcx"
  codesign --verify --strict --verbose=2 "$root/usr/local/bin/dcx"
else
  echo "警告: DCX_MAC_APP_IDENTITY が無いのでバイナリは署名しません" >&2
fi

component="$work/dcx-component.pkg"
pkgbuild --root "$root" --identifier com.debatecross.dcx --version "$version" \
  --install-location / "$component"

final="$out/dcx_${version}_macos.pkg"
if [ -n "${DCX_MAC_INSTALLER_IDENTITY:-}" ]; then
  productbuild --package "$component" --sign "$DCX_MAC_INSTALLER_IDENTITY" --timestamp "$final"
  pkgutil --check-signature "$final"
else
  echo "警告: DCX_MAC_INSTALLER_IDENTITY が無いので .pkg は署名しません（配布不可）" >&2
  productbuild --package "$component" "$final"
fi

if [ -n "${DCX_NOTARY_KEY_PATH:-}" ] && [ -n "${DCX_NOTARY_KEY_ID:-}" ] && [ -n "${DCX_NOTARY_ISSUER:-}" ]; then
  [ -n "${DCX_MAC_INSTALLER_IDENTITY:-}" ] || { echo "公証には署名済みの .pkg が要ります" >&2; exit 1; }
  xcrun notarytool submit "$final" --key "$DCX_NOTARY_KEY_PATH" --key-id "$DCX_NOTARY_KEY_ID" \
    --issuer "$DCX_NOTARY_ISSUER" --wait
  xcrun stapler staple "$final"
  xcrun stapler validate "$final"
  spctl --assess --type install --verbose=2 "$final"
else
  echo "警告: 公証の設定が無いので公証しません（配布不可）" >&2
fi
echo "$final"
