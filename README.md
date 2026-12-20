# dcx — DebateCross CLI

[DebateCross](https://debatecross.com) の公式 CLI です。複数の AI（Claude・GPT・Gemini など）に同じお題を討論させ、統合した回答を受け取れます。Claude Code や Codex などの AI エージェントから呼び出して使うことを想定しています。

- 使い方と導入手順: https://debatecross.com/cli
- 料金はご自身の DebateCross の残高から引かれます（チャージは Web から）。CLI からの討論は、1 回と月の出費の上限をマイページで設定できます。

## インストール

[Releases](../../releases) から OS に合った配布物を取得してください。

| OS | ファイル | 備考 |
|---|---|---|
| macOS（Apple Silicon・Intel） | `dcx_<版>_macos.pkg` | Apple の署名・公証つき。`/usr/local/bin/dcx` に入ります |
| Windows（x64・ARM64） | `dcx_<版>_windows_<x64\|arm64>.msi` | 署名なし。SmartScreen の警告が出たときの進め方は導入ページを見てください |
| Linux（x64・ARM64） | `dcx_<版>_linux_<amd64\|arm64>.tar.gz` | 展開して PATH の通った場所へ |

配布物が改ざんされていないことは、Release の `SHA256SUMS` と照らし合わせて確かめられます。

```sh
shasum -a 256 dcx_1.0.0_macos.pkg          # macOS・Linux
Get-FileHash .\dcx_1.0.0_windows_x64.msi -Algorithm SHA256   # Windows（PowerShell）
```

Go が使える環境では、ソースから入れることもできます（Go 1.26 以降）。

```sh
go install github.com/ctree-llc/debatecross-cli@latest
```

## はじめかた

```sh
dcx login                 # ブラウザが開くので「この端末を許可」を押す
dcx ask --estimate "お題"  # 費用の目安（無料・討論は始まりません）
dcx ask "お題"             # 確認してから討論を始め、結果を待つ
```

AI エージェントに使わせるときは、`dcx guide` の出力（エージェント向けの説明）を渡してください。パイプやスクリプトから始めるときは `--yes` と `--max-cost <円>` が必要です。

## コマンド

`dcx`、`dcx --help`、`dcx -h`、`dcx help` でコマンド一覧を表示できます。各コマンドの詳しい使い方は `dcx <コマンド> --help` で確認できます。

- `dcx login` でブラウザを開きます。別の端末のブラウザで許可するときは `dcx login --paste` を使います。
- `dcx whoami [--json]` で伏せ字のアカウント、有効期限、利用区分を確認します。チャージ前の方は、提供期間中に限り、1 日の件数上限と有効な残高の範囲で利用できます。`dcx whoami` で本日の上限と残り件数を確認できます。
- `dcx logout` で現在の端末キーを取り消し、端末の保存を削除します。
- `dcx ask "お題"` で確認してから討論を始め、結果を待ちます。
- `dcx ask --estimate "お題"` は無料の見積もりです。討論を開始しません。
- `dcx ask --no-wait "お題"` で開始後に討論 ID を受け取り、`dcx result <討論 ID> --wait` で結果を待てます。
- `dcx cancel <討論 ID>` でこの端末キーの討論のキャンセルを依頼します。
- `dcx balance` で使える残高、`dcx usage --last` または `dcx usage <討論 ID>` で請求額を確認できます。請求額は後から変わることがあります。
- `dcx guide [--format agents|skill]` でエージェント向けの Markdown を取得します。
- `dcx --version` で手元の版を確認できます。新しい版の確認は `DCX_NO_UPDATE_CHECK=1` で止められます。

キーは macOS のキーチェーン、Windows の資格情報マネージャー、Linux の Secret Service に保存します。Linux で Secret Service が無いときは `~/.config/debatecross/credentials`（`XDG_CONFIG_HOME` 設定時はその配下、権限 600）を使います。

存在しないコマンドなど、使い方や入力に誤りがある場合は終了コード 2 が返ります。
0.1.7 より前の版では、チャージ前の方の受付を断られたときに自動で送り直すことや、開始結果が分からないと表示することがあります。CLI を更新してください。
終了コード 9 で討論 ID が分かるときは `dcx result <討論 ID>` で取得します。ID が分からないときは、同じお題を送る前に Web の討論履歴を確認してください。

## ビルドとテスト

```sh
go test ./...
go build -o dcx .
```

別の OS 向けには `GOOS`・`GOARCH` を指定します（例 `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o dcx.exe .`）。配布版は `-ldflags '-X main.version=1.0.0'` で版を入れます。

API の Go 型（`api_generated.go`）は、公開されている OpenAPI 仕様から生成しています。

```sh
curl -fsS https://app.debatecross.com/api/v1/openapi.json -o openapi.json
node scripts/generate-api.mjs openapi.json
```

## 開発について

このリポジトリは、DebateCross の開発用リポジトリから CLI の部分を書き出した写しです。Issue は歓迎します。Pull Request はそのまま取り込めないことがあります（取り込むときは開発用リポジトリ側で反映します）。

不具合や脆弱性の報告は [SECURITY.md](SECURITY.md) を見てください。

## ライセンス

[MIT](LICENSE) © シーツリー合同会社
