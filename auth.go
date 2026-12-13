package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
)

const (
	authRequestsPath = "/api/cli/auth/requests"
	authTokenPath    = "/api/cli/auth/token"
	authorizePath    = "/cli/authorize"
	callbackPath     = "/callback"
	revokeInSettings = "設定画面の「接続中の端末」で取り消してください。"
	loginIncomplete  = "ログインを完了できませんでした。設定画面の「接続中の端末」で、使われていない端末を取り消してから、もう一度 `dcx login` してください。"
)

var (
	authCodePattern    = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	requestIDPattern   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	maskedEmailPattern = regexp.MustCompile(`^[^@\s*]?\*+@[A-Za-z0-9.-]+$`)
)

type authMethod string

const (
	loopback authMethod = "loopback"
	paste    authMethod = "paste"
)

type supersededRequest struct {
	ID       string `json:"request_id"`
	Verifier string `json:"code_verifier"`
}

type authRegistration struct {
	Method        authMethod         `json:"method"`
	RedirectURI   string             `json:"redirect_uri,omitempty"`
	State         string             `json:"state"`
	CodeChallenge string             `json:"code_challenge"`
	DeviceName    string             `json:"device_name"`
	DeviceOS      string             `json:"device_os"`
	CLIVersion    string             `json:"cli_version"`
	Supersedes    *supersededRequest `json:"supersedes,omitempty"`
}

type authRegistered struct {
	ID           string `json:"request_id"`
	AuthorizeURL string `json:"authorize_url"`
}

type authExchange struct {
	ID       string     `json:"request_id"`
	Method   authMethod `json:"method"`
	Code     string     `json:"code"`
	Verifier string     `json:"code_verifier"`
}

type issuedToken struct {
	Token       string `json:"token"`
	EmailMasked string `json:"email_masked"`
}

type authAttempt struct {
	id, verifier, state, authorizeURL string
	method                            authMethod
}

func randomAuthValue() (string, error) {
	var entropy [32]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(entropy[:]), nil
}

func challenge(verifier string) string {
	digest := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

func (a app) register(ctx context.Context, method authMethod, redirect string, previous *authAttempt) (authAttempt, error) {
	state, err := randomAuthValue()
	if err != nil {
		return authAttempt{}, err
	}
	verifier, err := randomAuthValue()
	if err != nil {
		return authAttempt{}, err
	}
	host, _ := os.Hostname()
	deviceName := []rune(strings.TrimSpace(displayText(strings.NewReplacer("\n", " ", "\t", " ").Replace(host))))
	if len(deviceName) > 64 {
		deviceName = deviceName[:64]
	}
	if len(deviceName) == 0 {
		deviceName = []rune("dcx")
	}
	input := authRegistration{
		Method: method, RedirectURI: redirect, State: state, CodeChallenge: challenge(verifier),
		DeviceName: string(deviceName), DeviceOS: runtime.GOOS, CLIVersion: version,
	}
	if previous != nil {
		input.Supersedes = &supersededRequest{ID: previous.id, Verifier: previous.verifier}
	}
	var registered authRegistered
	if err := a.api.json(ctx, http.MethodPost, authRequestsPath, "", input, &registered); err != nil {
		secrets := []string{state, verifier, input.CodeChallenge}
		if previous != nil {
			secrets = append(secrets, previous.state, previous.verifier)
		}
		return authAttempt{}, hideAuthSecrets(err, secrets...)
	}

	if !requestIDPattern.MatchString(registered.ID) {
		return authAttempt{}, errResponse
	}
	// Compare against a URL constructed from the trusted API origin and request
	// ID. Never open an arbitrary URL supplied by the response.
	authorizeURL := a.api.baseURL + authorizePath + "?r=" + registered.ID
	if registered.AuthorizeURL != authorizeURL && registered.AuthorizeURL != authorizePath+"?r="+registered.ID {
		return authAttempt{}, errResponse
	}
	return authAttempt{id: registered.ID, verifier: verifier, state: state, authorizeURL: authorizeURL, method: method}, nil
}

func hideAuthSecrets(err error, secrets ...string) error {
	var failure *apiFailure
	if errors.As(err, &failure) {
		failure.message = redact(failure.message, secrets...)
	}
	return err
}

func (a app) login(ctx context.Context, pasteMode bool) error {
	var previous *authAttempt
	if !pasteMode && a.getenv("SSH_CONNECTION") == "" && a.getenv("SSH_TTY") == "" {
		listener, err := a.listen()
		if err == nil {
			attempt, code, err := a.loginLoopback(ctx, listener)
			if err != nil {
				return err
			}
			if code != "" {
				return a.exchange(ctx, attempt, code)
			}
			previous = &attempt
		}
	}

	attempt, err := a.register(ctx, paste, "", previous)
	if err != nil {
		return err
	}
	fmt.Fprintln(a.stderr, "ブラウザで次の URL を開き、この端末を許可してください。")
	fmt.Fprintln(a.stderr, attempt.authorizeURL)
	fmt.Fprint(a.stderr, "許可画面のコードを貼り付けて Enter を押してください。\n")
	code, err := readPastedCode(a.stdin)
	if err != nil {
		return err
	}
	return a.exchange(ctx, attempt, code)
}

func readPastedCode(input io.Reader) (string, error) {
	var text string
	var err error
	if file, ok := input.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		fd := int(file.Fd())
		state, rawErr := term.MakeRaw(fd)
		if rawErr != nil {
			return "", commandFailure{exitUnexpected, "端末でコードを読み取れませんでした。"}
		}
		defer term.Restore(fd, state)
		input := struct {
			io.Reader
			io.Writer
		}{file, io.Discard}
		text, err = term.NewTerminal(input, "").ReadPassword("")
		if errors.Is(err, io.EOF) {
			return "", commandFailure{exitUnknown, "ログインをキャンセルしました。"}
		}
		if errors.Is(err, term.ErrPasteIndicator) {
			err = nil
		}
	} else {
		var data []byte
		data, err = bufio.NewReaderSize(input, 4096).ReadSlice('\n')
		text = string(data)
	}
	code := strings.TrimSpace(text)
	if (err != nil && err != io.EOF) || !authCodePattern.MatchString(code) {
		return "", commandFailure{exitInput, "許可画面に表示されたコードを確認してください。"}
	}
	return code, nil
}

func (a app) loginLoopback(ctx context.Context, listener net.Listener) (authAttempt, string, error) {
	defer listener.Close()
	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok || (!address.IP.Equal(net.IPv4(127, 0, 0, 1)) && !address.IP.Equal(net.IPv6loopback)) || address.Port < 1024 {
		return authAttempt{}, "", errResponse
	}
	redirect := url.URL{Scheme: "http", Host: address.String(), Path: callbackPath}

	attempt, err := a.register(ctx, loopback, redirect.String(), nil)
	if err != nil {
		return authAttempt{}, "", err
	}

	codes := make(chan string, 1)
	server := &http.Server{
		Handler:           callbackHandler(redirect.Host, attempt.state, codes),
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second,
	}
	stopped := make(chan struct{})
	go func() {
		_ = server.Serve(listener)
		close(stopped)
	}()
	defer func() {
		stop, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if server.Shutdown(stop) != nil {
			_ = server.Close()
		}
	}()

	browserCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	err = a.openBrowser(browserCtx, attempt.authorizeURL)
	cancel()
	if ctx.Err() != nil {
		return attempt, "", commandFailure{exitUnknown, "ログインをキャンセルしました。"}
	}
	if err != nil {
		return attempt, "", nil
	}

	timer := time.NewTimer(a.callbackWait)
	defer timer.Stop()
	select {
	case code := <-codes:
		return attempt, code, nil
	case <-timer.C:
		return attempt, "", nil
	case <-stopped:
		return attempt, "", nil
	case <-ctx.Done():
		return attempt, "", commandFailure{exitUnknown, "ログインをキャンセルしました。"}
	}
}

func callbackHandler(host, state string, codes chan<- string) http.Handler {
	var accepted sync.Once
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		params, err := url.ParseQuery(r.URL.RawQuery)
		states, authCodes := params["state"], params["code"]
		status, message := http.StatusBadRequest, "この戻り先は無効です。許可画面からやり直してください。"
		if r.Method == http.MethodGet && r.Host == host && r.URL.Scheme == "" &&
			r.URL.EscapedPath() == callbackPath && err == nil && len(params) == 2 &&
			len(states) == 1 && len(authCodes) == 1 && subtle.ConstantTimeCompare([]byte(states[0]), []byte(state)) == 1 &&
			authCodePattern.MatchString(authCodes[0]) {
			accepted.Do(func() {
				status, message = http.StatusOK, "ターミナルに戻ってログイン結果を確認してください。"
				codes <- authCodes[0]
			})
		}
		w.WriteHeader(status)
		fmt.Fprintf(w, "<!doctype html><html lang=ja><meta charset=utf-8><title>DebateCross</title><p>%s</p></html>", message)
	})
}

func (a app) exchange(ctx context.Context, attempt authAttempt, code string) error {
	var issued issuedToken
	input := authExchange{ID: attempt.id, Method: attempt.method, Code: code, Verifier: attempt.verifier}
	err := a.api.json(ctx, http.MethodPost, authTokenPath, "", input, &issued)
	if errors.Is(err, errNetwork) || errors.Is(err, errResponse) || (err == nil && !validToken.MatchString(issued.Token)) {
		return commandFailure{exitUnexpected, loginIncomplete}
	}
	if err != nil {
		return hideAuthSecrets(err, code, attempt.state, attempt.verifier)
	}

	unlock, err := a.store.lock(ctx, "credentials")
	if err != nil {
		return a.revokeAfterSaveFailure(issued.Token)
	}
	defer unlock()
	_, readErr := a.credentials.get()
	if err := a.credentials.save(issued.Token); err != nil {
		return a.revokeAfterSaveFailure(issued.Token)
	}
	if email := maskedEmail(issued.EmailMasked); email != "" {
		fmt.Fprintf(a.stdout, "ログイン中: %s\n", email)
	} else {
		fmt.Fprintln(a.stdout, "ログインしました。")
	}
	if readErr == nil {
		fmt.Fprintln(a.stderr, "以前のキーは設定画面で取り消せます。")
	}
	return nil
}

func (a app) revokeAfterSaveFailure(token string) error {
	// Attempt cleanup even if the command's context has already been canceled.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	message := "端末キーを保存できませんでした。"
	if err := a.api.revoke(ctx, token); err != nil {
		message += "サーバーでの取り消しを確認できませんでした。" + revokeInSettings
	} else {
		message += "発行したキーを取り消しました。"
	}
	return commandFailure{exitUnexpected, message}
}

func maskedEmail(value string) string {
	if maskedEmailPattern.MatchString(value) {
		return value
	}
	return ""
}
