package main

import (
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestConfigStoresLastDebateID(t *testing.T) {
	store := configStore{dir: t.TempDir()}
	if clean, err := store.load(); err != nil || clean.LastDebateID != "" {
		t.Fatal("missing config should act as an empty config")
	}
	want := config{LastDebateID: mockRequest1}
	if err := store.save(want); err != nil {
		t.Fatal(err)
	}
	if got, err := store.load(); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal("last debate ID did not round-trip")
	}
	data, err := os.ReadFile(filepath.Join(store.dir, "config.json"))
	if err != nil || string(data) != "{\"last_debate_id\":\""+mockRequest1+"\"}\n" {
		t.Fatal("unexpected config fields")
	}
}

func TestRootHelp(t *testing.T) {
	a, creds, stdout, stderr := testApp(t, "https://unused.invalid")
	a.getenv = func(string) string { return "" }
	a.api.regular.Transport = roundTripperFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("help attempted an HTTP request")
		return nil, nil
	})
	const hint = "まだログインしていません。dcx login でログインします。\n"
	var loggedOut string
	for _, loggedIn := range []bool{false, true} {
		if loggedIn {
			creds.token = "dcx_cli_" + fakeSecret(t)
		}
		var first string
		for _, args := range [][]string{nil, {"--help"}, {"-h"}, {"help"}} {
			stdout.Reset()
			stderr.Reset()
			code := a.run(t.Context(), args)
			got := stdout.String()
			if code != 0 || stderr.Len() != 0 {
				t.Fatalf("help %v: exit %d, stderr %q", args, code, stderr.String())
			}
			if len(args) == 0 {
				first = got
			}
			if got != first || !strings.HasPrefix(got, "dcx — 複数の AI に討論させる DebateCross のコマンドラインツール\n") ||
				strings.Contains(got, "はじめての方へ") || strings.Contains(got, "--synthesizer") {
				t.Fatalf("unexpected root help for %v: %q", args, got)
			}
		}
		if !loggedIn {
			loggedOut = first
		} else if loggedOut != first+hint || !strings.HasSuffix(first, "https://debatecross.com/cli\n") {
			t.Fatal("only logged-out root help should end with the login hint")
		}
	}
}

func TestCommandHelp(t *testing.T) {
	commands := []string{"ask", "models", "result", "history", "cancel", "balance", "usage", "login", "logout", "whoami", "guide"}
	for _, command := range commands {
		t.Run(command, func(t *testing.T) {
			var stdout, stderr strings.Builder
			a := app{stdout: &stdout, stderr: &stderr}
			var longHelp string
			for _, flag := range []string{"--help", "-h"} {
				stdout.Reset()
				stderr.Reset()
				code := a.run(t.Context(), []string{command, flag})
				got := stdout.String()
				if code != 0 || stderr.Len() != 0 || !strings.HasPrefix(got, "dcx "+command) {
					t.Fatalf("%s: exit %d, stdout %q, stderr %q", flag, code, got, stderr.String())
				}
				for _, other := range commands {
					if other != command && strings.Contains(got, "\ndcx "+other) {
						t.Fatalf("help includes usage for %s", other)
					}
				}
				if strings.Contains(got, "Windows PowerShell 5.1") != (command == "ask") || strings.Contains(got, loginHint) {
					t.Fatalf("unexpected help notes: %q", got)
				}
				if flag == "--help" {
					longHelp = got
				} else if got != longHelp {
					t.Fatal("short and long help differ")
				}
			}
		})
	}
}

func TestUnknownCommand(t *testing.T) {
	for _, args := range [][]string{{"foo"}, {"foo", "--help"}} {
		var stdout, stderr strings.Builder
		a := app{stdout: &stdout, stderr: &stderr}
		code := a.run(t.Context(), args)
		want := "`dcx foo` というコマンドはありません。`dcx --help` で使い方を表示します。\n"
		if code != 2 || stdout.Len() != 0 || stderr.String() != want {
			t.Fatalf("%v: exit %d, stdout %q, stderr %q", args, code, stdout.String(), stderr.String())
		}
	}
}

func TestGuide(t *testing.T) {
	a, _, stdout, _ := testApp(t, "unused")
	for _, format := range []string{"agents", "skill"} {
		stdout.Reset()
		if code := a.run(t.Context(), []string{"guide", "--format", format}); code != exitOK ||
			strings.HasPrefix(stdout.String(), "---\n") != (format == "skill") ||
			!strings.Contains(stdout.String(), "dcx ask --json --yes --max-cost 100 --output summary") {
			t.Fatalf("invalid %s guide (code %d)", format, code)
		}
		for _, command := range []string{"dcx models", "dcx history", "dcx result --last", "dcx ask --estimate"} {
			if !strings.Contains(stdout.String(), command) {
				t.Errorf("%s guide is missing %s", format, command)
			}
		}
	}
}
