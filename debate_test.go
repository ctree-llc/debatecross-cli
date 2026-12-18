package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testDebateID = "9c632359-66e1-4911-868c-afc55a597558"

func TestStartCertainty(t *testing.T) {
	for _, test := range []struct {
		name          string
		status        int
		problem       string
		dropFirst     bool
		want          exitCode
		wantRecovered bool
		withID        bool
		retryAfter    string
	}{
		{"too long", 400, "PROMPT_TOO_LONG", false, exitInput, false, false, ""},
		{"context budget", 400, "CONTEXT_BUDGET_EXCEEDED", false, exitInput, false, false, ""},
		{"upgrade", 400, "CLI_UPGRADE_REQUIRED", false, exitUpgrade, false, false, ""},
		{"rate limit", 429, "RATE_LIMITED", false, exitRateLimit, false, false, "13"},
		{"suspension", 503, "TEMPORARILY_UNAVAILABLE", false, exitUnavailable, false, false, "30"},
		{"lost then too long", 400, "PROMPT_TOO_LONG", true, exitUnknown, false, false, ""},
		{"lost then context budget", 400, "CONTEXT_BUDGET_EXCEEDED", true, exitUnknown, false, false, ""},
		{"lost then rate limit", 429, "RATE_LIMITED", true, exitUnknown, false, false, "3"},
		{"lost then unavailable", 503, "TEMPORARILY_UNAVAILABLE", true, exitUnknown, false, false, "3"},
		{"lost then replay", 202, "", true, exitOK, true, true, ""},
		{"lost then confirmed enqueue failure", 409, "START_FAILED", true, exitDebateFailed, false, true, ""},
		{"failed enqueue without ID", 409, "START_FAILED", false, exitUnknown, false, false, ""},
		{"unknown with ID", 503, "TEMPORARILY_UNAVAILABLE", false, exitUnknown, false, true, "3"},
		{"deleted immediately after acceptance", 404, "NOT_FOUND", false, exitUnknown, false, false, ""},
		{"unexpected success status", 200, "", false, exitUnknown, false, true, ""},
		{"retry-after beyond deadline", 503, "", false, exitUnknown, false, false, "600"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var requests atomic.Int32
			m := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if string(body) != `{"prompt":"お題🌊"}` || r.Header.Get("Idempotency-Key") != "original" || r.Header.Get("Authorization") != "Bearer original" {
					t.Error("start request changed")
				}
				if requests.Add(1) == 1 && test.dropFirst {
					dropResponse(t, w)
					return
				}
				if test.retryAfter != "" {
					w.Header().Set("Retry-After", test.retryAfter)
				}
				w.WriteHeader(test.status)
				if test.status < 300 {
					writeTestJSON(w, map[string]any{"id": testDebateID, "status": "queued"})
					return
				}
				details := map[string]any{"code": test.problem}
				if test.withID {
					details["debate_id"] = testDebateID
				}
				if test.name == "suspension" {
					details["reason"] = "suspended"
				}
				writeTestJSON(w, map[string]any{"error": details})
			}))
			defer m.Close()
			a, _, out, stderr := testApp(t, m.URL)
			limit := 500 * time.Millisecond
			if test.dropFirst {
				limit = 4 * time.Second
			}
			start := time.Now()
			reply, err := a.sendDebateUntil(t.Context(), "original", "original", []byte(`{"prompt":"お題🌊"}`), limit)
			exit := printIfFailed(a, true, err)
			if exit != test.want || (reply.ID == testDebateID) != test.wantRecovered {
				t.Fatalf("exit %d, reply ID %q, stdout %s", exit, reply.ID, out)
			}
			wantRequests := int32(1)
			if test.dropFirst {
				wantRequests = 2
			}
			if requests.Load() != wantRequests {
				t.Fatalf("%d POSTs, want %d", requests.Load(), wantRequests)
			}
			if test.name == "retry-after beyond deadline" && time.Since(start) >= limit {
				t.Fatal("waited even though Retry-After exceeded the deadline")
			}
			if test.want == exitUnknown && !test.withID &&
				(!strings.Contains(out.String(), `"outcome":"unknown"`) || !strings.Contains(out.String(), `"history_url":`)) {
				t.Fatal("missing unknown outcome or history URL")
			}
			if test.problem == "RATE_LIMITED" && !test.dropFirst && !strings.Contains(out.String(), `"retry_after_seconds":13`) {
				t.Fatal("missing API retry hint")
			}
			if test.withID && err != nil && test.status >= 400 &&
				(!strings.Contains(out.String(), testDebateID) || !strings.Contains(stderr.String(), testDebateID)) {
				t.Fatal("missing known ID in stdout or stderr")
			}
		})
	}
}

func TestAskStartRejections(t *testing.T) {
	type rejection struct {
		status                int
		code, reason, message string
	}
	daily := rejection{429, "CLI_FREE_DAILY_CAP", "", "チャージ前の方の CLI は 1 日 5 件までです。"}
	freeHourly := rejection{503, "TEMPORARILY_UNAVAILABLE", "free_global_hourly_cap", "現在、チャージ前の方の CLI の受付が混み合っています。"}
	globalHourly := rejection{503, "TEMPORARILY_UNAVAILABLE", "global_hourly_cap", "現在、CLI 全体の受付上限に達しています。しばらく待ってから再度お試しください。"}
	eligibility := rejection{503, "TEMPORARILY_UNAVAILABLE", "eligibility_unavailable", "一時的に CLI の利用資格を確認できませんでした。"}
	premium := rejection{400, "MODEL_NOT_AVAILABLE", "", "このモデルは、チャージ前は使えません。"}
	balance := rejection{402, "INSUFFICIENT_CREDITS", "", "使える残高が不足しています。"}
	for _, tc := range []struct {
		name string
		rejection
		id                  string
		jsonMode, dropFirst bool
		want                exitCode
	}{
		{"global cap", globalHourly, "", false, false, exitUnavailable},
		{"global cap JSON", globalHourly, "", true, false, exitUnavailable},
		{"free hourly cap", freeHourly, "", true, false, exitUnavailable},
		{"eligibility unavailable", eligibility, "", true, false, exitUnavailable},
		{"free daily cap", daily, "", true, false, exitRateLimit},
		{"premium model", premium, "", true, false, exitInput},
		{"insufficient credits before caps", balance, "", true, false, exitBalance},
		{"lost then global cap", globalHourly, "", true, true, exitUnknown},
		{"lost then free hourly cap", freeHourly, "", true, true, exitUnknown},
		{"lost then eligibility unavailable", eligibility, "", true, true, exitUnknown},
		{"lost then free daily cap", daily, "", true, true, exitUnknown},
		{"lost then premium model", premium, "", true, true, exitUnknown},
		{"lost then insufficient credits", balance, "", true, true, exitUnknown},
		{"no reason", rejection{503, "TEMPORARILY_UNAVAILABLE", "", ""}, "", true, false, exitUnknown},
		{"wrong code", rejection{503, "SERVICE_UNAVAILABLE", "global_hourly_cap", ""}, "", true, false, exitUnknown},
		{"known ID", globalHourly, testDebateID, true, false, exitUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, creds, stdout, stderr := testApp(t, "http://localhost")
			creds.token = "dcx_cli_" + fakeSecret(t)
			var keys []string
			a.api.start.Transport = roundTripperFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/debates" {
					t.Fatalf("unexpected start request: %s %s", r.Method, r.URL.Path)
				}
				keys = append(keys, r.Header.Get("Idempotency-Key"))
				if tc.dropFirst && len(keys) == 1 {
					return nil, io.ErrUnexpectedEOF
				}
				problem := map[string]any{"code": tc.code, "reason": tc.reason, "message": tc.message, "debate_id": tc.id}
				if tc.rejection == premium {
					problem["models"] = []string{"a"}
				}
				body, err := json.Marshal(map[string]any{"error": problem})
				if err != nil {
					t.Fatal(err)
				}
				res := jsonResponse(r, tc.status, string(body))
				if tc.status == 429 || tc.status == 503 {
					res.Header = http.Header{"Retry-After": {"1200"}}
				}
				return res, nil
			})
			a.api.regular.Transport = roundTripperFunc(func(r *http.Request) (*http.Response, error) {
				return jsonResponse(r, 404, "{}"), nil
			})
			args := []string{"ask", "--yes", "--max-cost", "100", "--models", "a,b", "--synthesizer", "c"}
			if tc.jsonMode {
				args = append(args, "--json")
			}
			exit := a.run(t.Context(), append(args, "比較してください"))
			if exit != tc.want {
				t.Fatalf("exit %d, want %d: %s %s", exit, tc.want, stdout, stderr)
			}
			wantPosts := 1
			if tc.dropFirst {
				wantPosts = 2
			}
			if len(keys) != wantPosts || keys[0] == "" || keys[0] != keys[len(keys)-1] {
				t.Fatalf("unexpected idempotency keys: %v", keys)
			}
			switch {
			case !tc.jsonMode:
				if strings.TrimSpace(stderr.String()) != tc.message {
					t.Fatalf("unexpected message: %q", stderr)
				}
			case tc.want == exitUnavailable || tc.want == exitRateLimit:
				fields := checkJSONFields(t, stdout.String(), "message", "retry_after_seconds")
				if string(fields["message"]) != fmt.Sprintf("%q", tc.message) || string(fields["retry_after_seconds"]) != "1200" {
					t.Fatalf("unexpected rejection: %s", stdout)
				}
			case tc.want == exitBalance:
				fields := checkJSONFields(t, stdout.String(), "message")
				if string(fields["message"]) != `"残高が不足しています。設定画面からチャージしてください。 http://localhost/settings"` {
					t.Fatalf("missing balance guidance: %s", stdout)
				}
			case tc.want == exitInput:
				fields := checkJSONFields(t, stdout.String(), "message")
				if string(fields["message"]) != fmt.Sprintf("%q", tc.message) {
					t.Fatalf("unexpected rejection: %s", stdout)
				}
			case tc.id != "":
				if !strings.Contains(stdout.String(), tc.id) || !strings.Contains(stderr.String(), "dcx result "+tc.id) {
					t.Fatalf("missing result command: %s %s", stdout, stderr)
				}
			default:
				fields := checkJSONFields(t, stdout.String(), "message", "outcome", "history_url")
				if string(fields["outcome"]) != `"unknown"` || string(fields["history_url"]) != `"http://localhost/"` {
					t.Fatalf("missing history guidance: %s", stdout)
				}
			}
		})
	}
}

func TestStartReplaysUnrecognized503(t *testing.T) {
	a, _, _, _ := testApp(t, "http://localhost")
	calls := 0
	a.api.start.Transport = roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != "{}" || r.Header.Get("Idempotency-Key") != "original" {
			t.Fatal("retry changed the request")
		}
		calls++
		if calls == 1 {
			res := jsonResponse(r, 503, `{"error":{"code":"TEMPORARILY_UNAVAILABLE","reason":"unrecognized"}}`)
			res.Header = http.Header{"Retry-After": {"1"}}
			return res, nil
		}
		return jsonResponse(r, 202, `{"id":"`+testDebateID+`","status":"queued"}`), nil
	})
	reply, err := a.sendDebateUntil(t.Context(), "token", "original", []byte("{}"), 4*time.Second)
	if err != nil || calls != 2 || reply.ID != testDebateID {
		t.Fatalf("unexpected retry result: calls=%d, reply=%v, error=%v", calls, reply, err)
	}
}

func TestStartDeadlineCancelsInFlightPOST(t *testing.T) {
	entered := make(chan struct{}, 1)
	m := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		entered <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	defer m.Close()
	a, _, _, _ := testApp(t, m.URL)
	start := time.Now()
	_, err := a.sendDebateUntil(t.Context(), "token", "operation", []byte("{}"), 300*time.Millisecond)
	select {
	case <-entered:
	default:
		t.Fatal("POST was never attempted")
	}
	if printIfFailed(a, false, err) != exitUnknown || time.Since(start) > time.Second {
		t.Fatal("the HTTP request exceeded the attempt budget")
	}
}

func TestStartPinsPayloadAndKeyThroughCredentialRotation(t *testing.T) {
	type request struct{ token, key, body string }
	var starts []request
	var modelRequests int
	var changeCredential func()
	transport := roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/v1/models":
			modelRequests++
			return jsonResponse(r, 200, `{"defaults":{"models":["provider/a","provider/b"],"synthesizer":"provider/c"}}`), nil
		case "/api/v1/debates":
			body, _ := io.ReadAll(r.Body)
			starts = append(starts, request{r.Header.Get("Authorization"), r.Header.Get("Idempotency-Key"), string(body)})
			if len(starts) == 1 {
				changeCredential()
				return nil, io.ErrUnexpectedEOF
			}
			return jsonResponse(r, 202, `{"id":"`+testDebateID+`","status":"queued","estimate":{"total_jpy":50},"reserved_jpy":50}`), nil
		default:
			return jsonResponse(r, 404, "{}"), nil
		}
	})
	a, creds, out, _ := testApp(t, "http://localhost")
	firstToken := "dcx_cli_" + fakeSecret(t)
	creds.token = firstToken
	changeCredential = func() { creds.token = "dcx_cli_" + fakeSecret(t) }
	a.api.start.Transport = transport
	a.api.regular.Transport = transport
	args := []string{"ask", "--yes", "--max-cost", "100", "--json", "--no-wait", "山と海 🌊\nを比較"}
	if exit := a.run(t.Context(), args); exit != exitOK {
		t.Fatalf("first command: %d, %s", exit, out)
	}
	if len(starts) != 2 || starts[0] != starts[1] || starts[0].token != "Bearer "+firstToken || starts[0].key == "" || modelRequests != 1 {
		t.Fatal("retry did not keep the original resolved operation")
	}
	checkJSONFields(t, out.String(), "id", "status", "created_at", "poll_after_seconds", "web_url", "cli_version")
	if cfg, err := a.store.load(); err != nil || cfg.LastDebateID != testDebateID {
		t.Fatal("could not read the last accepted debate ID")
	}
	a2, nextCreds, _, _ := testApp(t, "http://localhost")
	a2.store = a.store
	a2.api = a.api
	nextCreds.token = creds.token
	if exit := a2.run(t.Context(), []string{"ask", "--yes", "--max-cost=200", "--no-wait", "--models=provider/x,provider/y", "--synthesizer=provider/z", "--mode=diverge", args[len(args)-1]}); exit != exitOK {
		t.Fatalf("next command: %d", exit)
	}
	if len(starts) != 3 || starts[2].token != "Bearer "+nextCreds.token || starts[2].key == starts[0].key || modelRequests != 1 {
		t.Fatal("a later invocation replayed the previous operation")
	}
	var input APICreateDebate
	if json.Unmarshal([]byte(starts[2].body), &input) != nil || input.MaxCostJPY.String() != "200" ||
		*input.Mode != "diverge" || !reflect.DeepEqual(input.Models, []string{"provider/x", "provider/y"}) || input.Synthesizer != "provider/z" {
		t.Fatal("explicit options were not sent")
	}
	config, err := os.ReadFile(filepath.Join(a.store.dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	fields := checkJSONFields(t, string(config), "last_debate_id", "last_debate_started_at", "history")
	var entries []json.RawMessage
	if err := json.Unmarshal(fields["history"], &entries); err != nil || len(entries) != 2 {
		t.Fatal("expected one local history entry per start, including the recovered start")
	}
	for _, entry := range entries {
		checkJSONFields(t, string(entry), "started_at", "id", "prompt_prefix")
	}
}

func TestAskConfirmation(t *testing.T) {
	for _, test := range []struct {
		name string
		tty  bool
		args []string
		in   string
		want exitCode
	}{
		{"no flags", false, nil, "", exitConfirmation},
		{"only yes", false, []string{"--yes"}, "", exitConfirmation},
		{"only cap", false, []string{"--max-cost=100"}, "", exitConfirmation},
		{"yes switches TTY to noninteractive", true, []string{"--yes"}, "y\n", exitConfirmation},
		{"TTY declines", true, nil, "\n", exitConfirmation},
		{"TTY confirms", true, nil, "y\n", exitOK},
		{"noninteractive confirms", false, []string{"--yes", "--max-cost=100"}, "", exitOK},
	} {
		t.Run(test.name, func(t *testing.T) {
			var starts atomic.Int32
			m := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/debates" {
					starts.Add(1)
					w.WriteHeader(202)
					writeTestJSON(w, map[string]any{"id": testDebateID, "status": "queued"})
					return
				}
				w.WriteHeader(404)
			}))
			defer m.Close()
			a, creds, _, stderr := testApp(t, m.URL)
			creds.token = "dcx_cli_" + fakeSecret(t)
			a.isTerminal = func() bool { return test.tty }
			a.stdin = strings.NewReader(test.in)
			args := append([]string{"ask", "お題", "--models=a,b", "--synthesizer=c", "--no-wait"}, test.args...)
			if code := a.run(t.Context(), args); code != test.want || (starts.Load() == 1) != (test.want == exitOK) {
				t.Fatalf("exit=%d sends=%d", code, starts.Load())
			}
			if test.tty && len(test.args) == 0 && !strings.Contains(stderr.String(), "開始しますか？ [y/N]") {
				t.Fatal("TTY did not ask for confirmation")
			}
			if strings.Contains(stderr.String(), "¥") {
				t.Fatal("confirmation contained a monetary amount")
			}
		})
	}
}

func TestResultAndUsageOutput(t *testing.T) {
	var gets atomic.Int32
	m := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/me":
			writeTestJSON(w, map[string]any{
				"owner": map[string]any{"kind": "person", "email_masked": "t***@example.invalid"},
				"key":   map[string]any{"expires_at": "2026-02-11T00:00:00Z"},
			})
		case "/api/v1/debates/" + testDebateID:
			n := gets.Add(1)
			if n == 1 && r.URL.Query().Get("include") != "responses,summary" {
				t.Error("wrong include for full output")
			}
			if n > 1 && r.URL.RawQuery != "" {
				t.Error("usage included extra data")
			}
			fmt.Fprintf(w, `{"id":"%s","status":"completed","mode":"converge","models":["a","b"],
				"synthesizer":"c","api_key_id":"private","client_reference_id":"private","reserved_jpy":1000,"estimate":{"total_jpy":500},
				"created_at":"2026-01-01T00:00:00Z","progress":{"current_round":3,"cost":70},"final_answer":"統合回答",
				"cost":{"total_jpy":%d,"system_fee_jpy":15,"ai_token_jpy":%d,"final":%t},
				"summary":{"round1":{"common_points":["共通点"],"comparison_table":[{"topic":"比較","cost":25}],"cost":50},"round2":null},
				"responses":[{"round":3,"model":"c","status":"completed","content":"回答","charge_jpy":10,"error_code":"ignored"}]}`,
				testDebateID, 15+n, n, n > 2)
		default:
			w.WriteHeader(404)
		}
	}))
	defer m.Close()
	a, creds, out, stderr := testApp(t, m.URL)
	creds.token = "dcx_cli_" + fakeSecret(t)
	a.now = func() time.Time { return time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC) }
	if code := a.run(t.Context(), []string{"result", testDebateID, "--output=full", "--json"}); code != exitOK {
		t.Fatalf("result exit %d", code)
	}
	obj := checkJSONFields(t, out.String(), "id", "status", "mode", "models", "synthesizer", "created_at", "started_at",
		"completed_at", "progress", "poll_after_seconds", "final_answer", "failure", "web_url", "summary", "responses", "cli_version")
	checkJSONFields(t, string(obj["progress"]), "current_round")
	var responses []json.RawMessage
	if json.Unmarshal(obj["responses"], &responses) != nil || len(responses) != 1 {
		t.Fatal("missing full response")
	}
	checkJSONFields(t, string(responses[0]), "round", "model", "status", "content")
	for _, field := range []string{"cost", "estimate", "reserved_jpy", "charge_jpy", "api_key_id", "client_reference_id"} {
		if strings.Contains(out.String(), `"`+field+`"`) {
			t.Errorf("field %s escaped the result projection", field)
		}
	}
	if !strings.Contains(stderr.String(), "あと 10 日") {
		t.Fatal("missing expiry notice")
	}
	if err := a.store.save(config{LastDebateID: testDebateID}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := a.run(t.Context(), []string{"usage", "--last"}); code != exitOK ||
		!strings.Contains(out.String(), "現在の請求額 ¥17") || !strings.Contains(out.String(), "精算中（金額は変わることがあります）") {
		t.Fatalf("usage during settlement: exit %d, %s", code, out)
	}
	out.Reset()
	if code := a.run(t.Context(), []string{"usage", "--json", testDebateID}); code != exitOK {
		t.Fatalf("usage exit %d", code)
	}
	obj = checkJSONFields(t, out.String(), "total_jpy", "system_fee_jpy", "ai_token_jpy", "final")
	if string(obj["total_jpy"]) != "18" || string(obj["final"]) != "true" {
		t.Fatal("usage returned stale data")
	}
}

func TestEstimateOnlyUsesEstimateEndpoint(t *testing.T) {
	for _, useFile := range []bool{false, true} {
		t.Run(fmt.Sprintf("file=%t", useFile), func(t *testing.T) {
			const prompt = "日本語と🌊\nを比べる"
			var estimates atomic.Int32
			m := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/estimates":
					estimates.Add(1)
					var input APICreateEstimate
					if json.NewDecoder(r.Body).Decode(&input) != nil || input.Prompt != prompt || r.Header.Get("Idempotency-Key") != "" {
						t.Error("estimate sent the wrong request")
					}
					writeTestJSON(w, map[string]any{"estimate": map[string]any{"total_jpy": 21.25}, "per_run_cap_jpy": 100})
				case "/api/v1/me":
					w.WriteHeader(404)
				default:
					t.Error("estimate reached an unexpected endpoint")
					w.WriteHeader(500)
				}
			}))
			defer m.Close()
			a, creds, out, _ := testApp(t, m.URL)
			creds.token = "dcx_cli_" + fakeSecret(t)
			args := []string{"ask", "--estimate", "--json", "--models=a,b", "--synthesizer=c"}
			if useFile {
				name := filepath.Join(t.TempDir(), "お題.txt")
				if err := os.WriteFile(name, []byte("\uFEFF"+prompt+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--file", name)
			} else {
				a.stdin = strings.NewReader(prompt)
			}
			if code := a.run(t.Context(), args); code != exitOK || estimates.Load() != 1 || out.String() != "{\"estimate_jpy\":21.25}\n" {
				t.Fatalf("estimate returned %d %s", code, out)
			}
			if _, err := os.Stat(filepath.Join(a.store.dir, "config.json")); !os.IsNotExist(err) {
				t.Fatal("estimate stored an operation")
			}
		})
	}
}

func TestResultInterruptDuringFetch(t *testing.T) {
	for _, wait := range []bool{false, true} {
		t.Run(fmt.Sprintf("wait=%t", wait), func(t *testing.T) {
			a, _, _, stderr := testApp(t, "http://example.test")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var gets, cancels int
			a.api.regular.Transport = roundTripperFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method == http.MethodGet && r.URL.Path == "/api/v1/debates/"+testDebateID {
					gets++
					cancel()
					return nil, context.Canceled
				}
				if r.Method == http.MethodPost && r.URL.Path == "/api/v1/debates/"+testDebateID+"/cancel" {
					cancels++
					return jsonResponse(r, http.StatusAccepted, `{"id":"`+testDebateID+`","cancel_requested":true}`), nil
				}
				t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				return nil, context.Canceled
			})
			err := a.result(ctx, "key", testDebateID, debateOptions{waitForResult: wait, wait: time.Minute}, 0, true, bufio.NewReader(strings.NewReader("y\n")))
			if code := printIfFailed(a, false, err); code != exitUnknown {
				t.Fatalf("exit = %d, want %d", code, exitUnknown)
			}
			prompted := strings.Contains(stderr.String(), "キャンセルしますか？ [y/N]")
			if gets != 1 || prompted != wait || (cancels == 1) != wait {
				t.Fatalf("gets=%d, prompted=%t, cancels=%d; wait=%t", gets, prompted, cancels, wait)
			}
		})
	}
}

func TestWaitInterrupt(t *testing.T) {
	for _, tty := range []bool{false, true} {
		t.Run(fmt.Sprintf("tty=%t", tty), func(t *testing.T) {
			var cancels atomic.Int32
			m := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/debates/"+testDebateID+"/cancel" || r.Method != "POST" {
					t.Error("unexpected call during detach")
				}
				cancels.Add(1)
				w.WriteHeader(202)
				writeTestJSON(w, map[string]any{"id": testDebateID, "cancel_requested": true})
			}))
			defer m.Close()
			a, _, out, stderr := testApp(t, m.URL)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			err := a.finishWaiting(ctx, "key", testDebateID, tty, bufio.NewReader(strings.NewReader("y\n")))
			if code := printIfFailed(a, true, err); code != exitUnknown || (cancels.Load() == 1) != tty {
				t.Fatalf("exit %d, %d cancel calls", code, cancels.Load())
			}
			if !strings.Contains(out.String(), testDebateID) || !strings.Contains(stderr.String(), testDebateID) {
				t.Fatal("detach did not include the ID")
			}
		})
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonResponse(r *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Request: r}
}

func dropResponse(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	conn, _, err := w.(http.Hijacker).Hijack()
	if err != nil {
		t.Error(err)
		return
	}
	_ = conn.Close()
}

func checkJSONFields(t *testing.T, output string, keys ...string) map[string]json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(output), &fields) != nil || len(fields) != len(keys) {
		t.Fatalf("expected only %v, got %s", keys, output)
	}
	for _, key := range keys {
		if _, exists := fields[key]; !exists {
			t.Errorf("missing %s", key)
		}
	}
	return fields
}

func TestAskWaitTimeoutReturnsKnownID(t *testing.T) {
	m := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/debates":
			w.WriteHeader(http.StatusAccepted)
			writeTestJSON(w, map[string]any{"id": testDebateID, "status": "queued", "poll_after_seconds": 30})
		case "/api/v1/me":
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Error("started polling before the server hint")
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer m.Close()
	a, creds, out, stderr := testApp(t, m.URL)
	creds.token = "dcx_cli_" + fakeSecret(t)
	if code := a.run(t.Context(), []string{"ask", "お題", "--models=a,b", "--synthesizer=c", "--yes", "--max-cost=100", "--wait=50ms", "--json"}); code != exitUnknown {
		t.Fatalf("wait timeout returned %d", code)
	}
	value := checkJSONFields(t, out.String(), "id", "message")
	if string(value["id"]) != `"`+testDebateID+`"` ||
		!strings.Contains(stderr.String(), "dcx result "+testDebateID) ||
		!strings.Contains(stderr.String(), "料金がかかります") {
		t.Fatal("wait timeout did not provide the ID and explain continued billing")
	}
}

func TestResultReturnsConfirmedStartFailure(t *testing.T) {
	m := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/debates/"+testDebateID {
			fmt.Fprintf(w, `{"id":%q,"status":"failed","failure":{"code":"START_FAILED","retryable":true}}`, testDebateID)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer m.Close()
	a, creds, out, stderr := testApp(t, m.URL)
	creds.token = "dcx_cli_" + fakeSecret(t)
	if code := a.run(t.Context(), []string{"result", testDebateID, "--json"}); code != exitDebateFailed {
		t.Fatalf("confirmed start failure returned %d", code)
	}
	if !strings.Contains(out.String(), `"code":"START_FAILED"`) || !strings.Contains(stderr.String(), "請求はありません") {
		t.Fatal("confirmed failure did not explain that the debate was not charged")
	}
}

func TestAskRequiresSupportedCLI(t *testing.T) {
	m := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/cli/version":
			fmt.Fprint(w, `{"min_supported":"999.0.0","latest":"999.0.0"}`)
		case "/api/v1/me":
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Error("an unsupported CLI attempted to start a debate")
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer m.Close()
	a, creds, _, _ := testApp(t, m.URL)
	creds.token = "dcx_cli_" + fakeSecret(t)
	a.getenv = func(string) string { return "" }
	if code := a.run(t.Context(), []string{"ask", "お題", "--models=a,b", "--synthesizer=c", "--yes", "--max-cost=100"}); code != exitUpgrade {
		t.Fatalf("unsupported CLI returned %d", code)
	}
}
