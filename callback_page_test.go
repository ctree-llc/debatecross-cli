package main

import (
	"bytes"
	"image/png"
	"strings"
	"testing"
)

func TestCallbackPageBranding(t *testing.T) {
	if _, err := png.Decode(bytes.NewReader(logoPNG)); err != nil {
		t.Fatalf("埋め込みのロゴが PNG として読めない: %v", err)
	}
	var b strings.Builder
	writeCallbackPage(&b, "ターミナルに戻って<確認>してください。")
	page := b.String()
	for _, want := range []string{
		`<img src="data:image/png;base64,`,
		`alt="DebateCross"`,
		"background:#090b12",
		"ターミナルに戻って&lt;確認&gt;してください。",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("ページに %q が無い", want)
		}
	}
	if strings.Contains(page, "%!") || strings.Contains(page, "<確認>") {
		t.Error("書式の崩れか、エスケープされていない文字がある")
	}
	if strings.Contains(page, "http://") || strings.Contains(page, "https://") {
		t.Error("ループバックのページから外部へ通信してはいけない")
	}
}
