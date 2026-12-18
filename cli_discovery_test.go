package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testCatalog = `{"defaults":{"models":["a/first","b/second"],"synthesizer":"a/first"},"models":[
{"id":"a/first","provider":"a","available":true,"pricing":{"input_jpy_per_1m":20,"output_jpy_per_1m":10}},
{"id":"b/second","provider":"b","available":true,"pricing":{"input_jpy_per_1m":10,"output_jpy_per_1m":30}},
{"id":"c/locked","provider":"c","available":false,"pricing":{"input_jpy_per_1m":1,"output_jpy_per_1m":8}},
{"id":"d/missing","provider":"d","available":true,"pricing":null}],"future_field":null}`

func TestModelsAndUnknownID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/models":
			if r.Method != http.MethodGet || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer dcx_cli_") {
				t.Error("models did not use the personal credential")
			}
			fmt.Fprint(w, testCatalog)
		case "/api/v1/estimates":
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"code":"UNKNOWN_MODEL","message":"モデルの一覧を取り直してください。"}}`)
		case "/api/v1/debates":
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"code":"MODEL_NOT_AVAILABLE","message":"モデルの一覧を取り直してください。"}}`)
		case "/api/v1/me":
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Errorf("unexpected API call: %s", r.URL.Path)
		}
	}))
	defer server.Close()
	a, creds, out, stderr := testApp(t, server.URL)
	creds.token = "dcx_cli_" + fakeSecret(t)

	if code := a.run(t.Context(), []string{"models"}); code != exitOK {
		t.Fatalf("models exit %d: %s", code, stderr)
	}
	for _, want := range []string{"a/first\ta\t参加・統合役\t×2.0", "b/second\tb\t参加\t×4.0", "d/missing\td\t—\t—"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("models missing %q: %s", want, out)
		}
	}
	if strings.Contains(out.String(), "c/locked") || strings.Contains(out.String(), "¥") {
		t.Fatalf("models exposed a locked model or absolute price: %s", out)
	}
	out.Reset()
	if code := a.run(t.Context(), []string{"models", "--json"}); code != exitOK || out.String() != testCatalog+"\n" {
		t.Fatalf("models JSON did not preserve the response: exit %d, %s", code, out)
	}

	const wantMessage = "指定されたモデルは利用できません。`dcx models` で使えるモデルの ID を確かめてください。"
	for _, args := range [][]string{
		{"ask", "--estimate", "--models", "x/missing,b/second", "お題"},
		{"ask", "--yes", "--max-cost", "100", "--synthesizer", "c/locked", "お題"},
	} {
		stderr.Reset()
		if code := a.run(t.Context(), args); code != exitInput || !strings.Contains(stderr.String(), wantMessage) {
			t.Fatalf("%v: exit %d, %s", args, code, stderr)
		}
	}
}

func TestHistoryAndLastResult(t *testing.T) {
	starts := 0
	lastID := func(n int) string { return fmt.Sprintf("00000000-0000-0000-0000-%012d", n) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/debates":
			starts++
			if starts == 22 {
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, `{"error":{"code":"START_FAILED"}}`)
				return
			}
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprintf(w, `{"id":%q,"status":"queued"}`, lastID(starts))
		case "/api/v1/debates/" + lastID(21):
			if r.URL.Query().Get("include") != "responses,summary" {
				t.Error("result --last lost the output option")
			}
			fmt.Fprintf(w, `{"id":%q,"status":"completed","final_answer":"統合回答"}`, lastID(21))
		case "/api/v1/me":
			w.WriteHeader(http.StatusNotFound)
		case "/api/v1/me/revoke":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected API call: %s", r.URL.Path)
		}
	}))
	defer server.Close()
	a, creds, out, stderr := testApp(t, server.URL)
	creds.token = "dcx_cli_" + fakeSecret(t)

	run := func(want exitCode, args ...string) string {
		t.Helper()
		out.Reset()
		stderr.Reset()
		if code := a.run(t.Context(), args); code != want {
			t.Fatalf("%v: exit %d, want %d, stdout %s, stderr %s", args, code, want, out, stderr)
		}
		return out.String()
	}
	prefix := strings.Repeat("海🌊", 15)
	sent := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	for n := 1; n <= 22; n++ {
		sent = sent.Add(time.Minute)
		a.now = func() time.Time { return sent }
		want := exitOK
		if n == 22 {
			want = exitUnknown
		}
		run(want, "ask", "--yes", "--max-cost", "100", "--models", "a/first,b/second", "--synthesizer", "a/first", "--no-wait", prefix+"ここから保存しない")
	}
	result := run(exitOK, "result", "--last", "--wait", "--output", "full", "--json")
	if !strings.Contains(result, lastID(21)) || !strings.Contains(result, "統合回答") {
		t.Fatalf("result --last did not fetch the last known ID: %s", result)
	}
	run(exitInput, "result", "--last", lastID(21))

	// Even with version checks enabled, history must remain completely local.
	a.getenv = func(string) string { return "" }
	regularTransport := a.api.regular.Transport
	a.api.regular.Transport = roundTripperFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("history attempted an API call")
		return nil, nil
	})
	output := run(exitOK, "history", "--json")
	var entries []historyEntry
	if err := json.Unmarshal([]byte(output), &entries); err != nil || len(entries) != 20 {
		t.Fatalf("unexpected history: %s", output)
	}
	for i, entry := range entries {
		wantTime := sent.Add(-time.Duration(i) * time.Minute)
		if !entry.StartedAt.Equal(wantTime) || entry.PromptPrefix != prefix ||
			(i == 0 && entry.ID != nil) || (i > 0 && (entry.ID == nil || *entry.ID != lastID(22-i))) {
			t.Errorf("incorrect history entry %d: %+v", i, entry)
		}
	}
	if output := run(exitOK, "history"); !strings.Contains(output, unknownHistoryID) ||
		!strings.Contains(output, "dcx result <ID>") {
		t.Fatalf("history instructions missing: %s", output)
	}
	path := filepath.Join(a.store.dir, configName)
	if data, err := os.ReadFile(path); err != nil || strings.Contains(string(data), "ここから保存しない") {
		t.Fatal("history did not persist only the first 30 characters")
	}

	a.api.regular.Transport = regularTransport
	a.getenv = func(string) string { return "1" }
	a.now = func() time.Time { return sent.Add(time.Second) }
	run(exitOK, "logout")
	if data, err := os.ReadFile(path); err != nil || strings.Contains(string(data), prefix) || strings.Contains(string(data), lastID(21)) {
		t.Fatal("logout did not erase debate records")
	}
	if err := a.recordDebate(t.Context(), lastID(22), prefix, sent); err != nil {
		t.Fatal(err)
	}
	if output := run(exitOK, "history", "--json"); output != "[]\n" {
		t.Fatalf("history remained after logout: %s", output)
	}
	run(exitInput, "result", "--last")
}

func TestBalanceLimitsAndWhoami(t *testing.T) {
	for _, test := range []struct {
		name, cap, remaining, wantCap, wantRemaining string
	}{
		{"limited", "100", "80.25", "¥100", "¥80.25"},
		{"no cap", "null", "null", "上限なし", "上限なし"},
		{"zero remaining", "100", "0", "¥100", "¥0"},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/balance":
					fmt.Fprint(w, `{"available_jpy":123.45}`)
				case "/api/v1/me":
					fmt.Fprintf(w, `{"owner":{"kind":"person","email_masked":"a***@example.com"},
"key":{"expires_at":"2099-01-01T00:00:00Z"},"spend":{"per_run_cap_jpy":%s,"monthly_cap_jpy":%s,"month_to_date_jpy":19.75,"monthly_remaining_jpy":%s}}`, test.cap, test.cap, test.remaining)
				default:
					t.Errorf("unexpected API call: %s", r.URL.Path)
				}
			}))
			defer server.Close()
			a, creds, out, stderr := testApp(t, server.URL)
			creds.token = "dcx_cli_" + fakeSecret(t)
			run := func(args ...string) string {
				t.Helper()
				out.Reset()
				stderr.Reset()
				if code := a.run(t.Context(), args); code != exitOK {
					t.Fatalf("%v: exit %d, %s", args, code, stderr)
				}
				return out.String()
			}
			output := run("balance")
			for _, want := range []string{"使える残高 ¥123.45", "1 回の上限 " + test.wantCap, "月の上限 " + test.wantCap, "今月の利用額（受付額） ¥19.75", "月の残り " + test.wantRemaining} {
				if !strings.Contains(output, want) {
					t.Errorf("balance output missing %q: %s", want, output)
				}
			}
			jsonOutput := checkJSONFields(t, run("balance", "--json"), "available_jpy", "limits")
			limits := checkJSONFields(t, string(jsonOutput["limits"]), "per_run_cap_jpy", "monthly_cap_jpy", "month_to_date_jpy", "monthly_remaining_jpy")
			if string(limits["per_run_cap_jpy"]) != test.cap || string(limits["monthly_cap_jpy"]) != test.cap ||
				string(limits["monthly_remaining_jpy"]) != test.remaining || string(limits["month_to_date_jpy"]) != "19.75" {
				t.Fatalf("unexpected JSON limits: %s", jsonOutput["limits"])
			}
			checkJSONFields(t, run("whoami", "--json"), "email_masked", "expires_at", "tier", "free_daily_remaining")
		})
	}
}
