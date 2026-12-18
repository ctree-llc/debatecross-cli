package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestWhoamiExpiry(t *testing.T) {
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	const day = 24 * time.Hour
	const loginExpiredMessage = "この端末のログインは期限が切れました。`dcx login` してください。"
	for _, test := range []struct {
		name   string
		left   time.Duration
		json   bool
		code   exitCode
		notice string
		days   int
	}{
		{"11 days", 11 * day, false, exitOK, "", 0},
		{"10 days", 10 * day, false, exitOK, "あと 10 日", 0},
		{"partial day", time.Hour, false, exitOK, "あと 1 日", 0},
		{"JSON notice", 9 * day, true, exitOK, "", 9},
		{"JSON before warning", 11 * day, true, exitOK, "", 0},
		{"expired", -time.Second, false, exitLogin, loginExpiredMessage, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			token := "dcx_cli_" + fakeSecret(t)
			expiry := now.Add(test.left)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/me" || r.Header.Get("Authorization") != "Bearer "+token {
					t.Error("unexpected whoami request")
				}
				if !expiry.After(now) {
					w.WriteHeader(http.StatusUnauthorized)
					writeTestJSON(w, map[string]any{"error": map[string]string{"code": "UNAUTHORIZED", "message": loginExpiredMessage}})
					return
				}
				writeTestJSON(w, map[string]any{
					"owner":            map[string]string{"kind": "person", "email_masked": "t***@example.com", "display_name": "日本語 🌱"},
					"key":              map[string]any{"expires_at": expiry, "other": token},
					"unexpected_field": token,
				})
			}))
			defer server.Close()
			a, creds, stdout, stderr := testApp(t, server.URL)
			a.now = func() time.Time { return now }
			creds.token = token
			args := []string{"whoami"}
			if test.json {
				args = append(args, "--json")
			}
			if code := a.run(t.Context(), args); code != test.code {
				t.Fatalf("got code %d, want %d", code, test.code)
			}
			assertNoSecrets(t, stdout.String()+stderr.String(), token)
			if (test.notice == "" && stderr.Len() != 0) || !strings.Contains(stderr.String(), test.notice) {
				t.Fatal("unexpected expiry notice")
			}
			if test.code == exitLogin {
				if stdout.Len() != 0 {
					t.Fatal("expired credentials produced a successful account response")
				}
				return
			}
			if test.json {
				var output struct {
					EmailMasked string    `json:"email_masked"`
					ExpiresAt   time.Time `json:"expires_at"`
					expiryNotice
				}
				if err := json.Unmarshal(stdout.Bytes(), &output); err != nil || output.EmailMasked != "t***@example.com" || !output.ExpiresAt.Equal(expiry) {
					t.Fatal("unexpected whoami JSON")
				}
				if (test.days == 0 && output.Days != nil) ||
					(test.days != 0 && (output.Days == nil || *output.Days != test.days)) {
					t.Fatal("unexpected JSON expiry notice")
				}
			} else if !strings.Contains(stdout.String(), expiry.Local().Format(time.DateOnly)) || !strings.Contains(stdout.String(), "t***@example.com") {
				t.Fatal("whoami did not display the expiry date and masked email")
			}
		})
	}
}

func TestWhoamiTier(t *testing.T) {
	for _, tc := range []struct {
		name, tier, daily          string
		wantMessage, wantRemaining string
	}{
		{"free", "free", `{"limit":7,"used":2,"resets_at":"2026-12-18T15:00:00Z"}`, "本日 7 件中 2 件受付済み（残り 5 件）", "5"},
		{"lowered limit", "free", `{"limit":1,"used":2}`, "本日 1 件中 2 件受付済み（残り 0 件）", "0"},
		{"missing count", "free", "null", "本日の残り件数は確認できません", "null"},
		{"paid", "paid", "null", "チャージ済み", "null"},
		{"closed", "ineligible", "null", "チャージ前の方の CLI の受付は現在止まっています", "null"},
		{"unavailable", "", "null", "利用区分を確認できません", "null"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, creds, stdout, _ := testApp(t, "http://localhost")
			creds.token = "dcx_cli_" + fakeSecret(t)
			tier := "null"
			if tc.tier != "" {
				tier = fmt.Sprintf("%q", tc.tier)
			}
			a.api.regular.Transport = roundTripperFunc(func(r *http.Request) (*http.Response, error) {
				return jsonResponse(r, 200, fmt.Sprintf(`{"owner":{"kind":"person","email_masked":"a***@example.com"},
					"key":{"expires_at":"2099-01-01T00:00:00Z"},"tier":%s,"limits":{"free_daily_debates":%s}}`, tier, tc.daily)), nil
			})
			if exit := a.run(t.Context(), []string{"whoami"}); exit != exitOK || !strings.Contains(stdout.String(), tc.wantMessage) {
				t.Fatalf("exit %d, output %s", exit, stdout)
			}
			stdout.Reset()
			if exit := a.run(t.Context(), []string{"whoami", "--json"}); exit != exitOK {
				t.Fatalf("exit %d, output %s", exit, stdout)
			}
			fields := checkJSONFields(t, stdout.String(), "email_masked", "expires_at", "tier", "free_daily_remaining")
			if string(fields["tier"]) != tier || string(fields["free_daily_remaining"]) != tc.wantRemaining {
				t.Fatalf("unexpected tier or remaining count: %s", stdout)
			}
		})
	}
}

func TestWhoamiKeepsJapaneseMultilineMessage(t *testing.T) {
	token := "dcx_cli_" + fakeSecret(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "15")
		w.WriteHeader(http.StatusTooManyRequests)
		writeTestJSON(w, map[string]any{"error": map[string]string{
			"code": "RATE_LIMITED", "message": "しばらくお待ちください 🌱\n端末キー " + token + " は伏せます。",
		}})
	}))
	defer server.Close()
	a, creds, stdout, stderr := testApp(t, server.URL)
	creds.token = token
	if code := a.run(t.Context(), []string{"whoami", "--json"}); code != exitRateLimit || stderr.Len() != 0 || !utf8.Valid(stdout.Bytes()) {
		t.Fatalf("unexpected result (code %d)", code)
	}
	var output struct {
		Message string `json:"message"`
		Retry   int    `json:"retry_after_seconds"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &output); err != nil || output.Retry != 15 ||
		output.Message != "しばらくお待ちください 🌱\n端末キー [伏せ字] は伏せます。" {
		t.Fatal("JSON did not preserve Japanese, emoji and newline with the token redacted")
	}
	assertNoSecrets(t, stdout.String(), token)
}

func TestLogoutDeletesLocalKeyRegardlessOfRevokeResult(t *testing.T) {
	for _, status := range []int{http.StatusNoContent, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			token := "dcx_cli_" + fakeSecret(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/me/revoke" || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+token {
					t.Error("unexpected revoke request")
				}
				w.WriteHeader(status)
			}))
			defer server.Close()
			a, creds, stdout, stderr := testApp(t, server.URL)
			creds.token = token
			code := a.run(t.Context(), []string{"logout"})
			if creds.token != "" || (status == http.StatusNoContent && code != exitOK) ||
				(status != http.StatusNoContent && (code != exitUnavailable || !strings.Contains(stderr.String(), revokeInSettings))) {
				t.Fatalf("unexpected logout result (code %d)", code)
			}
			assertNoSecrets(t, stdout.String()+stderr.String(), token)
		})
	}
}

func TestExitCodes(t *testing.T) {
	for _, test := range []struct {
		status int
		code   string
		want   exitCode
	}{
		{500, "", 1}, {400, "INVALID_REQUEST", 2}, {400, "PROMPT_TOO_LONG", 2}, {400, "CONTEXT_BUDGET_EXCEEDED", 2},
		{401, "UNAUTHORIZED", 3}, {402, "INSUFFICIENT_CREDITS", 4}, {403, "CLI_NOT_ELIGIBLE", 4},
		{400, "CLI_MONTHLY_CAP", 4}, {400, "CLI_PER_RUN_CAP", 5}, {400, "BUDGET_EXCEEDED", 5},
		{429, "RATE_LIMITED", 6}, {409, "START_FAILED", 7}, {503, "", 10}, {400, "CLI_UPGRADE_REQUIRED", 11},
	} {
		err := &apiFailure{status: test.status, code: test.code, message: "Internal English message"}
		if code := err.codeForCLI(); code != test.want || strings.Contains(err.Error(), "Internal English message") {
			t.Errorf("unexpected mapping for %d/%s (exit code %d)", test.status, test.code, code)
		}
	}
	a, _, _, _ := testApp(t, "unused")
	if code := a.run(t.Context(), []string{"whoami"}); code != exitLogin {
		t.Errorf("whoami without credentials returned %d", code)
	}
	for code := exitCode(0); code <= 11; code++ {
		want := [...]exitCode{exitOK, exitUnexpected, exitInput, exitLogin, exitBalance, exitConfirmation,
			exitRateLimit, exitDebateFailed, exitCancelled, exitUnknown, exitUnavailable, exitUpgrade}
		if want[code] != code {
			t.Errorf("exit code %d changed to %d", code, want[code])
		}
	}
}
