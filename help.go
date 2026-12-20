package main

import (
	"errors"
	"fmt"
)

const rootHelp = `dcx — 複数の AI に討論させる DebateCross のコマンドラインツール

使い方:
  dcx <コマンド> [オプション]

コマンド:
  ask       討論を始める（--estimate で無料の見積もり）
  models    使えるモデルの ID とコスト目安を表示する
  result    討論の結果を受け取る（--last で前回の結果）
  history   この端末で始めた討論の履歴を表示する
  cancel    討論を止める
  balance   使える残高と CLI の上限を表示する
  usage     討論の請求額を表示する
  login     この端末でログインする
  logout    ログアウトする
  whoami    利用区分とチャージ前の方の本日の上限・残り件数を表示する
  guide     AI エージェント向けの説明を出す

オプション:
  -h, --help     この一覧を表示する
  --version      版を表示する

例:
  dcx ask --estimate "お題"
  dcx ask --yes --max-cost 300 --output summary "お題"

各コマンドの詳しい説明は dcx <コマンド> --help で表示します。
https://debatecross.com/cli
`

const loginHint = "まだログインしていません。dcx login でログインします。\n"

func (a app) printHelp() exitCode {
	fmt.Fprint(a.stdout, rootHelp)
	if _, err := a.credentials.get(); errors.Is(err, errNoCredential) {
		fmt.Fprint(a.stdout, loginHint)
	}
	return exitOK
}

var commandHelp = map[string]string{
	"ask": `dcx ask [オプション] "<お題>"
  --estimate                     無料の見積もり
  --models ID,ID                 討論に使うモデルの ID を指定する
  --synthesizer ID               統合を担当するモデルの ID を指定する
  --mode converge|hybrid|diverge  討論モードを指定する（既定 converge）
  --yes --max-cost <円>           非対話での開始に必要
  --output final|summary|full    結果の出力範囲を指定する（既定 final）
  --json                         JSON で出力する
  --wait <時間>                   例 30s、20m（既定 20m）
  --no-wait                      開始後に討論 ID を返す
  --file <テキスト>                ファイルからお題を読む

上限は開始時の見積もりで受け付けるかを決めます。実行中に見積もりより費用がかかった分も請求されます。
モデルの ID は dcx models で確認できます。

Windows PowerShell 5.1 で日本語のお題を渡すときは、対話入力、
UTF-8 のファイル（--file）、または UTF-8 の標準入力を使えます。
`,
	"models": `dcx models [--json]
  使えるモデルの ID、会社、既定の役割、コスト目安（最安モデル比）を表示する
  --json  API の応答を JSON で出力する
`,
	"result": `dcx result (<討論 ID> | --last) [--wait] [--output final|summary|full] [--json]
  --last                       この端末で最後に取得した討論 ID を使う
  --wait                       討論の完了を待つ
  --output final|summary|full  結果の出力範囲を指定する（既定 final）
  --json                       JSON で出力する
`,
	"history": `dcx history [--json]
  この端末で始めた討論を新しい順に最大 20 件表示する
  状態は dcx result <討論 ID> で確認する
  --json  JSON で出力する
`,
	"cancel": `dcx cancel <討論 ID> [--json]
  --json  JSON で出力する
`,
	"balance": `dcx balance [--json]
  使える残高、CLI の 1 回と月の上限、今月の受付額と残りを表示する
  --json  JSON で出力する
`,
	"usage": `dcx usage <討論 ID>|--last [--json]
  --last  この端末で最後に始めた討論の請求額を表示する
  --json  JSON で出力する

台帳の現在の請求額を表示します。金額は後から変わることがあります。
`,
	"login": `dcx login [--paste]
  --paste  別の端末のブラウザで許可し、認可コードを貼り付ける
`,
	"logout": `dcx logout
  この端末のキーを取り消し、端末に保存したキーと討論履歴を削除する
`,
	"whoami": `dcx whoami [--json]
  ログイン中のアカウント、有効期限、利用区分、チャージ前の方の本日の上限と残り件数を表示する
  チャージ前の方は提供期間中に限り、1 日の件数上限と有効な残高の範囲で利用できます
  --json  JSON で出力する
`,
	"guide": `dcx guide [--format agents|skill]
  --format agents|skill  説明の形式を指定する（既定 agents）
`,
}
