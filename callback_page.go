package main

import (
	_ "embed"
	"encoding/base64"
	"fmt"
	"html"
	"io"
)

// logo.png は公式サイト（debatecross.com）のヘッダーのロゴと同じ画像。
// ループバックの戻り先は外部へ通信しないので、画像はバイナリに埋め込んで data URI で出す。
//
//go:embed logo.png
var logoPNG []byte

var logoDataURI = "data:image/png;base64," + base64.StdEncoding.EncodeToString(logoPNG)

// 色は公式サイトの --bg・--surface・--text・--accent にそろえる。
const callbackPageTemplate = `<!doctype html>
<html lang="ja">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<title>DebateCross</title>
<style>
html,body{margin:0;height:100%%}
body{background:#090b12;color:#e8eaf0;font-family:-apple-system,BlinkMacSystemFont,"Hiragino Sans","Noto Sans JP","Yu Gothic UI",sans-serif;display:flex;align-items:center;justify-content:center}
main{box-sizing:border-box;width:min(440px,calc(100%% - 32px));padding:40px 32px;background:#0f1220;border:1px solid rgba(30,200,232,.25);border-radius:16px;text-align:center}
img{height:40px;width:auto;display:block;margin:0 auto 28px}
p{margin:0;font-size:15px;line-height:1.8}
</style>
</head>
<body>
<main>
<img src="%s" alt="DebateCross" width="153" height="40">
<p>%s</p>
</main>
</body>
</html>`

func writeCallbackPage(w io.Writer, message string) {
	fmt.Fprintf(w, callbackPageTemplate, logoDataURI, html.EscapeString(message))
}
