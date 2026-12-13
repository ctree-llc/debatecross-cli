package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestStartPostDoesNotRetryOnDroppedConnection(t *testing.T) {
	const data = `{"prompt":"海 🌊\n山"}`
	token, key := "dcx_cli_"+fakeSecret(t), fakeSecret(t)
	var starts atomic.Int32
	warmRemote := make(chan string, 1)
	postRemote := make(chan string, 3)
	m := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			warmRemote <- r.RemoteAddr
			writeTestJSON(w, struct{}{})
			return
		}
		attempt := starts.Add(1)
		postRemote <- r.RemoteAddr
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/api/v1/debates" || string(body) != data || r.Header.Get("Authorization") != "Bearer "+token ||
			r.Header.Get("Idempotency-Key") != key || r.ProtoMajor != 1 {
			t.Error("start request lost data or did not use HTTP/1.1")
		}
		if attempt == 1 {
			w.WriteHeader(http.StatusAccepted)
			writeTestJSON(w, struct{}{})
			return
		}
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			t.Error("start request did not use HTTP/1.1")
			return
		}
		conn, _, err := hijacker.Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Close() // The API received the start but did not return a response.
	}))
	m.EnableHTTP2 = true
	m.StartTLS()
	defer m.Close()
	api := newAPIClient(m.URL)
	for _, client := range []*http.Client{api.regular, api.start} {
		client.Transport.(*http.Transport).TLSClientConfig = m.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	}

	var result struct{}
	if err := api.json(t.Context(), http.MethodGet, "/warm", "", nil, &result); err != nil {
		t.Fatal(err)
	}
	if err := api.startDebate(t.Context(), token, key, []byte(data), &result); err != nil || starts.Load() != 1 {
		t.Fatal("the initial request could not warm the start transport")
	}
	if err := api.startDebate(t.Context(), token, key, []byte(data), &result); !errors.Is(err, errNetwork) || starts.Load() != 2 {
		t.Fatalf("dropped connection resulted in %d sends", starts.Load())
	}
	// A second call is explicit and also uses a new connection.
	if err := api.startDebate(t.Context(), token, key, []byte(data), &result); !errors.Is(err, errNetwork) || starts.Load() != 3 {
		t.Fatalf("explicit second attempt resulted in %d sends", starts.Load())
	}
	warm, first, second, third := <-warmRemote, <-postRemote, <-postRemote, <-postRemote
	if warm == first || warm == second || warm == third || first == second || first == third || second == third {
		t.Fatal("start requests reused a connection")
	}
}

func TestStartPostDoesNotFollowRedirect(t *testing.T) {
	var followed atomic.Bool
	m := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/debates" {
			followed.Store(true)
			return
		}
		http.Redirect(w, r, "/unexpected", http.StatusTemporaryRedirect)
	}))
	defer m.Close()
	api := newAPIClient(m.URL)
	err := api.startDebate(t.Context(), "", "example", []byte("{}"), nil)
	var failure *apiFailure
	if followed.Load() || !errors.As(err, &failure) || failure.status != http.StatusTemporaryRedirect {
		t.Fatal("start did not return the first HTTP response")
	}
}
