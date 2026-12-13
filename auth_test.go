package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type memoryCredentials struct {
	token   string
	saveErr error
}

func (s *memoryCredentials) get() (string, error) {
	if s.token == "" {
		return "", errNoCredential
	}
	return s.token, nil
}

func (s *memoryCredentials) save(token string) error {
	if s.saveErr == nil {
		s.token = token
	}
	return s.saveErr
}

func (s *memoryCredentials) remove() error {
	s.token = ""
	return nil
}

func testApp(t *testing.T, serverURL string) (app, *memoryCredentials, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	creds := new(memoryCredentials)
	a := app{
		api: newAPIClient(serverURL), store: configStore{dir: t.TempDir()},
		credentials: creds, stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr,
		getenv: func(key string) string {
			if key == "DCX_NO_UPDATE_CHECK" {
				return "1"
			}
			return ""
		},
		now:          time.Now,
		listen:       func() (net.Listener, error) { return net.Listen("tcp4", "127.0.0.1:0") },
		callbackWait: time.Second,
	}
	return a, creds, &stdout, &stderr
}

func fakeSecret(t *testing.T) string {
	t.Helper()
	value, err := randomAuthValue()
	if err != nil {
		t.Fatal(err)
	}
	return value
}

type mockRegistration struct {
	Method        string `json:"method"`
	RedirectURI   string `json:"redirect_uri"`
	State         string `json:"state"`
	CodeChallenge string `json:"code_challenge"`
	DeviceName    string `json:"device_name"`
	DeviceOS      string `json:"device_os"`
	CLIVersion    string `json:"cli_version"`
	Supersedes    *struct {
		ID       string `json:"request_id"`
		Verifier string `json:"code_verifier"`
	} `json:"supersedes"`
}

type authMock struct {
	*httptest.Server
	mu                                                                       sync.Mutex
	t                                                                        *testing.T
	registrations                                                            []mockRegistration
	loginCode, issued, revoked                                               string
	redeems                                                                  int
	changeChallenge, changeMethod, loseExchangeResponse, foreignAuthorizeURL bool
}

const mockRequest1 = "01234567-89ab-4567-8def-012345678901"
const mockRequest2 = "a0124567-89ab-4567-8def-012345678901"

func newAuthMock(t *testing.T, configure ...func(*authMock)) *authMock {
	t.Helper()
	m := &authMock{t: t, loginCode: fakeSecret(t), issued: "dcx_cli_" + fakeSecret(t)}
	for _, configure := range configure {
		configure(m)
	}
	m.Server = httptest.NewUnstartedServer(http.HandlerFunc(m.handle))
	m.Server.Start()
	t.Cleanup(m.Close)
	return m
}

func (m *authMock) handle(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.Method != http.MethodPost || r.Header.Get("Origin") != "" || r.Header.Get("User-Agent") != "dcx/"+version {
		m.t.Error("unexpected authentication request headers or method")
	}
	switch r.URL.Path {
	case authRequestsPath:
		var input mockRegistration
		if json.NewDecoder(r.Body).Decode(&input) != nil || len(input.State) != 43 ||
			len(input.CodeChallenge) != 43 || input.DeviceName == "" || input.DeviceOS == "" || input.CLIVersion != version {
			m.t.Error("invalid registration")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		id := mockRequest1
		if len(m.registrations) > 0 {
			previous := m.registrations[0]
			old := input.Supersedes
			if input.Method != "paste" || old == nil || old.ID != mockRequest1 ||
				independentChallenge(old.Verifier) != previous.CodeChallenge ||
				input.State == previous.State || input.CodeChallenge == previous.CodeChallenge {
				m.t.Error("missing or invalid supersedes binding")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			id = mockRequest2
		}
		if input.Method == "loopback" {
			callback, err := url.Parse(input.RedirectURI)
			if err != nil || callback.Scheme != "http" || callback.Hostname() != "127.0.0.1" ||
				callback.Port() == "" || callback.Path != "/callback" || callback.RawQuery != "" {
				m.t.Error("invalid loopback URI")
			}
		} else if input.Method != "paste" || input.RedirectURI != "" {
			m.t.Error("paste must have no return URI")
		}
		m.registrations = append(m.registrations, input)
		link := m.URL + "/cli/authorize?r=" + id
		if m.foreignAuthorizeURL {
			link = "https://example.invalid/cli/authorize?r=" + id
		}
		writeTestJSON(w, map[string]string{"request_id": id, "authorize_url": link})
	case authTokenPath:
		m.redeems++
		var token struct {
			ID       string `json:"request_id"`
			Method   string `json:"method"`
			Code     string `json:"code"`
			Verifier string `json:"code_verifier"`
		}
		if json.NewDecoder(r.Body).Decode(&token) != nil || len(m.registrations) == 0 {
			m.t.Error("invalid exchange or missing registration")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		index, id := len(m.registrations)-1, mockRequest1
		if index > 0 {
			id = mockRequest2
		}
		expected := m.registrations[index]
		if m.changeChallenge {
			expected.CodeChallenge = independentChallenge("different PKCE verifier")
		}
		if m.changeMethod {
			expected.Method = "loopback"
		}
		if token.ID != id || token.Method != expected.Method || token.Code != m.loginCode ||
			len(token.Verifier) != 43 || independentChallenge(token.Verifier) != expected.CodeChallenge {
			w.WriteHeader(http.StatusBadRequest)
			writeTestJSON(w, map[string]any{"error": map[string]string{"code": "INVALID_REQUEST",
				"message": "接続要求を確認してください。" + token.Code + " " + token.Verifier + " " + m.issued}})
			return
		}
		if m.loseExchangeResponse {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				m.t.Error(err)
				return
			}
			_ = conn.Close()
			return
		}
		writeTestJSON(w, map[string]string{"token": m.issued, "email_masked": "t***@example.com"})
	case "/api/v1/me/revoke":
		m.revoked = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusNoContent)
	default:
		m.t.Error("unexpected API call")
		w.WriteHeader(http.StatusNotFound)
	}
}

func (m *authMock) observed() ([]mockRegistration, int, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]mockRegistration(nil), m.registrations...), m.redeems, m.revoked
}

func writeTestJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func independentChallenge(verifier string) string {
	digest := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

func TestLoopbackLoginValidatesCallback(t *testing.T) {
	m := newAuthMock(t)
	a, creds, out, stderr := testApp(t, m.URL)
	a.openBrowser = func(ctx context.Context, address string) error {
		registrations, _, _ := m.observed()
		if address != m.URL+"/cli/authorize?r="+mockRequest1 || len(registrations) != 1 {
			t.Fatal("unexpected browser URL")
		}
		reg := registrations[0]
		path := reg.RedirectURI + "?code=" + m.loginCode + "&state="
		requests := []struct {
			address, host string
			status        int
		}{
			{path + "wrong", "", 400},
			{strings.Replace(path, "/callback?", "/wrong?", 1) + reg.State, "", 400},
			{strings.Replace(path, "/callback?", "/%63allback?", 1) + reg.State, "", 400},
			{path + reg.State, "wrong.invalid", 400},
			{path + reg.State + "&state=" + reg.State, "", 400},
			{path + reg.State, "", 200},
		}
		for _, callback := range requests {
			r, err := http.NewRequestWithContext(ctx, http.MethodGet, callback.address, nil)
			if err != nil {
				t.Fatal("failed to build callback")
			}
			r.Host = callback.host
			resp, err := http.DefaultClient.Do(r)
			if err != nil {
				t.Fatal("callback could not be sent")
			}
			page, readErr := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if readErr != nil || resp.StatusCode != callback.status || resp.Header.Get("Referrer-Policy") != "no-referrer" ||
				resp.Header.Get("Cache-Control") != "no-store" || bytes.Contains(page, []byte(m.loginCode)) || bytes.Contains(page, []byte(reg.State)) {
				t.Fatalf("invalid callback response for expected status %d", callback.status)
			}
		}
		return nil
	}
	code := a.run(t.Context(), []string{"login"})
	_, redeems, _ := m.observed()
	if code != exitOK || creds.token != m.issued || redeems != 1 {
		t.Fatalf("login returned %d or did not save the issued token", code)
	}
	assertNoSecrets(t, out.String()+stderr.String(), m.issued, m.loginCode)
}

func TestPasteLoginWithRedirectedStreams(t *testing.T) {
	m := newAuthMock(t)
	a, creds, _, _ := testApp(t, m.URL)
	dir := t.TempDir()
	stdin, err := os.Create(filepath.Join(dir, "stdin"))
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	if _, err := fmt.Fprint(stdin, "  "+m.loginCode+"  \r\n別の行 🌱\r\n"); err != nil {
		t.Fatal("could not write redirected code")
	}
	if _, err := stdin.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}

	stdout, err := os.Create(filepath.Join(dir, "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	defer stdout.Close()
	stderr, err := os.Create(filepath.Join(dir, "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer stderr.Close()
	a.stdin, a.stdout, a.stderr = stdin, stdout, stderr
	code := a.run(t.Context(), []string{"login", "--paste"})
	_, redeems, _ := m.observed()
	if code != exitOK || creds.token != m.issued || redeems != 1 {
		t.Fatalf("paste login returned %d or did not save the issued token", code)
	}
	output, err := os.ReadFile(stdout.Name())
	if err != nil || string(output) != "ログイン中: t***@example.com\n" {
		t.Fatal("unexpected redirected stdout")
	}
	prompt, err := os.ReadFile(stderr.Name())
	if err != nil || !bytes.Contains(prompt, []byte("コードを貼り付けて")) {
		t.Fatal("paste instructions missing from redirected stderr")
	}
	assertNoSecrets(t, string(output)+string(prompt), m.issued, m.loginCode)
}

func TestPasteFallback(t *testing.T) {
	for _, cause := range []string{"browser", "timeout", "listener", "SSH_CONNECTION", "SSH_TTY"} {
		t.Run(cause, func(t *testing.T) {
			m := newAuthMock(t)
			a, creds, _, stderr := testApp(t, m.URL)
			a.stdin = strings.NewReader(m.loginCode)
			a.callbackWait = time.Millisecond
			a.openBrowser = func(context.Context, string) error {
				if cause == "browser" {
					return errors.New("failed to open")
				}
				return nil
			}
			wantRegistrations := 2
			switch cause {
			case "listener":
				a.listen = func() (net.Listener, error) { return nil, errors.New("listen failed") }
				wantRegistrations = 1
			case "SSH_CONNECTION", "SSH_TTY":
				a.getenv = func(key string) string {
					if key == cause || key == "DCX_NO_UPDATE_CHECK" {
						return "1"
					}
					return ""
				}
				wantRegistrations = 1
			}
			code := a.run(t.Context(), []string{"login"})
			registrations, redeems, _ := m.observed()
			if code != exitOK || creds.token != m.issued || len(registrations) != wantRegistrations ||
				registrations[len(registrations)-1].Method != "paste" || redeems != 1 ||
				!strings.Contains(stderr.String(), "コードを貼り付けて") {
				t.Fatalf("unexpected fallback result (code %d)", code)
			}
		})
	}
}

func TestLoginRejectsMismatchedPKCEAndMethod(t *testing.T) {
	for _, cause := range []string{"PKCE", "method"} {
		t.Run(cause, func(t *testing.T) {
			m := newAuthMock(t, func(m *authMock) {
				m.changeChallenge, m.changeMethod = cause == "PKCE", cause == "method"
			})
			a, creds, out, stderr := testApp(t, m.URL)
			a.stdin = strings.NewReader(m.loginCode)
			code := a.run(t.Context(), []string{"login", "--paste"})
			_, redeems, _ := m.observed()
			if code != exitInput || creds.token != "" || redeems != 1 {
				t.Fatalf("mismatched %s did not fail safely, code %d", cause, code)
			}
			assertNoSecrets(t, out.String()+stderr.String(), m.issued, m.loginCode)
		})
	}
}

func TestLoginRejectsForeignAuthorizationURL(t *testing.T) {
	m := newAuthMock(t, func(m *authMock) { m.foreignAuthorizeURL = true })
	a, creds, out, stderr := testApp(t, m.URL)
	a.openBrowser = func(context.Context, string) error { t.Fatal("opened untrusted URL"); return nil }
	code := a.run(t.Context(), []string{"login"})
	_, redeems, _ := m.observed()
	if code != exitUnexpected || creds.token != "" ||
		redeems != 0 || strings.Contains(out.String()+stderr.String(), "example.invalid") {
		t.Fatalf("unexpected result (code %d)", code)
	}
}

func TestSaveFailureRevokesOnlyNewKey(t *testing.T) {
	m := newAuthMock(t)
	a, creds, out, stderr := testApp(t, m.URL)
	a.stdin = strings.NewReader(m.loginCode)
	old := "dcx_cli_" + fakeSecret(t)
	creds.token = old
	creds.saveErr = errors.New(m.issued)
	code := a.run(t.Context(), []string{"login", "--paste"})
	_, _, revoked := m.observed()
	if code != exitUnexpected ||
		revoked != "Bearer "+m.issued || creds.token != old ||
		!strings.Contains(stderr.String(), "発行したキーを取り消しました") {
		t.Fatalf("save failure did not revoke the new key (code %d)", code)
	}
	assertNoSecrets(t, out.String()+stderr.String(), m.issued, m.loginCode, old)
}

func TestLostExchangeResponseIsNotRetried(t *testing.T) {
	m := newAuthMock(t, func(m *authMock) { m.loseExchangeResponse = true })
	a, creds, out, stderr := testApp(t, m.URL)
	a.stdin = strings.NewReader(m.loginCode)
	code := a.run(t.Context(), []string{"login", "--paste"})
	_, redeems, _ := m.observed()
	if code != exitUnexpected || redeems != 1 ||
		creds.token != "" || !strings.Contains(stderr.String(), "接続中の端末") {
		t.Fatalf("unexpected result (code %d)", code)
	}
	assertNoSecrets(t, out.String()+stderr.String(), m.issued, m.loginCode)
}

func assertNoSecrets(t *testing.T, output string, secrets ...string) {
	t.Helper()
	for _, secret := range secrets {
		if strings.Contains(output, secret) {
			t.Fatal("a secret appeared in output")
		}
	}
}

func TestReloginDoesNotRevokePreviousKey(t *testing.T) {
	m := newAuthMock(t)
	a, creds, stdout, stderr := testApp(t, m.URL)
	old := "dcx_cli_" + fakeSecret(t)
	creds.token = old
	a.stdin = strings.NewReader(m.loginCode)
	code := a.run(t.Context(), []string{"login", "--paste"})
	_, _, revoked := m.observed()
	if code != exitOK || creds.token != m.issued || revoked != "" ||
		!strings.Contains(stderr.String(), "以前のキーは設定画面で取り消せます") {
		t.Fatalf("relogin did not preserve the old server-side key (code %d)", code)
	}
	assertNoSecrets(t, stdout.String()+stderr.String(), m.issued, old)
}
