package main

import (
	"crypto/tls"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"
)

const (
	productionURL = "https://app.debatecross.com"
	maxResponse   = 8 << 20
)

var (
	errNetwork  = errors.New("DebateCross に接続できませんでした。通信やプロキシの設定をご確認ください。")
	errResponse = errors.New("DebateCross からの応答を読み取れませんでした。")
)

type apiClient struct {
	baseURL string
	regular *http.Client
	start   *http.Client
}

func newAPIClient(baseURL string) apiClient {
	regularTransport := http.DefaultTransport.(*http.Transport).Clone()
	startTransport := regularTransport.Clone()
	// HTTP/2 can retry streams independently of HTTP/1.1's idle connections.
	// Keep HTTP/1.1 and a fresh connection for every submission.
	startTransport.Protocols = new(http.Protocols)
	startTransport.Protocols.SetHTTP1(true)
	startTransport.DisableKeepAlives = true
	// Protocols だけでは TLS の ALPN に h2 が残り、HTTP/2 を選ぶサーバー（Vercel）と
	// 食い違って応答を読めない（v0.1.0/v0.1.1 で開始が必ず失敗した）。ALPN も HTTP/1.1 に限る。
	startTransport.ForceAttemptHTTP2 = false
	if startTransport.TLSClientConfig == nil {
		startTransport.TLSClientConfig = &tls.Config{}
	} else {
		startTransport.TLSClientConfig = startTransport.TLSClientConfig.Clone()
	}
	startTransport.TLSClientConfig.NextProtos = []string{"http/1.1"}
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return apiClient{
		baseURL: baseURL,
		regular: &http.Client{Transport: regularTransport, Timeout: 15 * time.Second, CheckRedirect: noRedirect},
		start:   &http.Client{Transport: startTransport, Timeout: 15 * time.Second, CheckRedirect: noRedirect},
	}
}

func (a apiClient) json(ctx context.Context, method, path, token string, input, output any) error {
	var body []byte
	if input != nil {
		var err error
		body, err = json.Marshal(input)
		if err != nil {
			return errResponse
		}
	}
	return a.send(ctx, method, path, token, "", body, output)
}

// startDebate sends one attempt using the bytes and credentials of the caller's
// logical operation. Only the caller decides whether to send another attempt.
func (a apiClient) startDebate(ctx context.Context, token, idempotencyKey string, body []byte, output any) error {
	return a.send(ctx, http.MethodPost, "/api/v1/debates", token, idempotencyKey, body, output)
}

func (a apiClient) send(ctx context.Context, method, path, token, idempotencyKey string, body []byte, output any) error {
	client := a.regular
	isStart := method == http.MethodPost && path == "/api/v1/debates"
	if isStart {
		client = a.start
	}
	req, err := http.NewRequestWithContext(ctx, method, a.baseURL+path, nil)
	if err != nil {
		return errResponse
	}
	req.Header.Set("User-Agent", "dcx/"+version)
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Body = io.NopCloser(bytes.NewReader(body))
		req.ContentLength = int64(len(body))
		req.Header.Set("Content-Type", "application/json")
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}

	res, err := client.Do(req)
	if err != nil {
		return errNetwork
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		failure := readAPIFailure(res)
		// Even malformed or unexpected error messages must not echo credentials.
		failure.message = validTokenInText.ReplaceAllString(redact(failure.message, token, idempotencyKey), "[伏せ字]")
		return failure
	}
	if isStart && res.StatusCode != http.StatusAccepted {
		return errResponse
	}
	if output == nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	// Parse the whole response. A valid-looking token in a cut-off HTTP
	// response must not be treated as a successfully completed exchange.
	if err != nil || len(data) > maxResponse || json.Unmarshal(data, output) != nil {
		return errResponse
	}
	return nil
}

type apiFailure struct {
	status                          int
	code                            string
	message                         string
	retryAfterSeconds               int
	debateID                        string
	reason                          string
	models                          []string
	estimateJPY, capJPY, maxCostJPY *json.Number
}

func readAPIFailure(res *http.Response) *apiFailure {
	var body struct {
		Message string `json:"message"`
		Error   struct {
			APIProblem
			EstimateJPY *json.Number `json:"estimate_jpy"`
			CapJPY      *json.Number `json:"cap_jpy"`
			MaxCostJPY  *json.Number `json:"max_cost_jpy"`
		} `json:"error"`
	}
	failure := &apiFailure{
		status:            res.StatusCode,
		retryAfterSeconds: retryAfter(res.Header.Get("Retry-After"), time.Now()),
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil || len(data) > maxResponse || json.Unmarshal(data, &body) != nil {
		return failure
	}
	failure.code = string(body.Error.Code)
	failure.models = body.Error.Models
	failure.message = body.Error.Message
	if failure.message == "" {
		failure.message = body.Message
	}
	if body.Error.DebateID != nil && debateIDPattern.MatchString(*body.Error.DebateID) {
		failure.debateID = *body.Error.DebateID
	}
	if body.Error.Reason != nil {
		failure.reason = *body.Error.Reason
	}
	failure.estimateJPY, failure.capJPY, failure.maxCostJPY = body.Error.EstimateJPY, body.Error.CapJPY, body.Error.MaxCostJPY
	return failure
}

func retryAfter(value string, now time.Time) int {
	if seconds, err := strconv.Atoi(value); err == nil && seconds > 0 {
		return seconds
	}
	date, err := http.ParseTime(value)
	if err != nil || !date.After(now) {
		return 0
	}
	return int((date.Sub(now)-1)/time.Second + 1)
}

func (a apiClient) revoke(ctx context.Context, token string) error {
	return a.json(ctx, http.MethodPost, "/api/v1/me/revoke", token, nil, nil)
}
