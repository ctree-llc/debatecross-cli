package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// HTTP/2 を話す TLS サーバーに対しても、開始の送信が HTTP/1.1 で成立すること。
// （ALPN に h2 が残ると、HTTP/1 の転送が HTTP/2 の応答を読めずに必ず失敗する）
func TestStartTransportAgainstHTTP2Server(t *testing.T) {
	var proto string
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proto = r.Proto
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":"UNAUTHORIZED","message":"x"}}`))
	}))
	ts.EnableHTTP2 = true
	ts.StartTLS()
	defer ts.Close()

	api := newAPIClient(ts.URL)
	tr := api.start.Transport.(*http.Transport)
	tr.TLSClientConfig.RootCAs = ts.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs

	err := api.startDebate(t.Context(), "", "key", []byte(`{}`), nil)
	failure, ok := err.(*apiFailure)
	if !ok || failure.status != http.StatusUnauthorized {
		t.Fatalf("HTTP/2 対応のサーバーに開始を送れない: %v", err)
	}
	if proto != "HTTP/1.1" {
		t.Fatalf("開始は HTTP/1.1 で送る: got %s", proto)
	}
}
