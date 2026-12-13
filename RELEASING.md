# dcx のリリース手順（保守者向け）

## 配布物

| OS | ファイル | 署名 |
|---|---|---|
| macOS（Apple Silicon・Intel 共通） | `dcx_<版>_macos.pkg`（`/usr/local/bin/dcx` に入る） | Developer ID Application（バイナリ）・Developer ID Installer（.pkg）・公証・staple |
| Windows x64／ARM64 | `dcx_<版>_windows_x64.msi`／`..._arm64.msi`（利用者ごと・管理者権限なし・利用者の PATH に追加） | 署名なし |
| Linux x64／ARM64 | `dcx_<版>_linux_<amd64\|arm64>.tar.gz` | なし（SHA-256 のみ） |
| 全部 | `SHA256SUMS` | — |

MIT ライセンスは macOS の `/usr/local/share/doc/dcx/LICENSE`、Windows のインストール先の `LICENSE.txt`、Linux の tar.gz 内の `LICENSE` に同梱します。

## 作り方

CI（`.github/workflows/release.yml`）が行います。手元で同じことをするときは次のとおりです（Go 1.26 以上）。

```sh
packaging/build-binaries.sh 1.0.0
packaging/make-pkg.sh 1.0.0 dist/bin/darwin-universal/dcx   # 署名の環境変数が無ければ署名なし（配布不可）
packaging/make-archives.sh 1.0.0
```

`make-pkg.sh` が読む環境変数（値は CI の秘密情報から渡す。リポジトリには書かない）: `DCX_MAC_APP_IDENTITY`・`DCX_MAC_INSTALLER_IDENTITY`・`DCX_NOTARY_KEY_PATH`・`DCX_NOTARY_KEY_ID`・`DCX_NOTARY_ISSUER`。

## 秘密情報

Settings → Environments に `release` を作り、次をその environment の秘密情報として登録する（値はリポジトリ・Issue・ログに書かない）。

`MACOS_APP_CERT_P12_BASE64`・`MACOS_INSTALLER_CERT_P12_BASE64`・`MACOS_CERT_PASSWORD`・`APPLE_NOTARY_KEY_P8`・`APPLE_NOTARY_KEY_ID`・`APPLE_NOTARY_ISSUER_ID`

## リリースの流れ

1. `main` のテストが緑であることを確かめ、タグ `vX.Y.Z`（例 `v1.0.0`）を打って push する。Windows Installer は接尾辞を区別できないため、`1.0.0-rc.1` のような版は Actions の手動実行で試作する。版番号の数値には先頭に 0 を付けず、major と minor は各 255 以下、patch は 65,535 以下にする。
2. ワークフローが**下書き**の GitHub Release を作る（`SHA256SUMS` つき）。
3. 下書きの配布物で受け入れ試験（新しい Windows の標準ユーザーと Mac で、インストール → ログイン → 質問 → ログアウト → アンインストール。Mac は `spctl`・`stapler validate`）を行い、全部通ったら Release を公開する。**公開は取り消しにくい（ダウンロードされた配布物は戻せない）ので、受け入れ試験の前に公開しない。**
4. 導入ページの版・SHA-256 の案内を更新する。
