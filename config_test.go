package main

import (
	"os"
	"path/filepath"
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
	if got, err := store.load(); err != nil || got != want {
		t.Fatal("last debate ID did not round-trip")
	}
	data, err := os.ReadFile(filepath.Join(store.dir, "config.json"))
	if err != nil || string(data) != "{\"last_debate_id\":\""+mockRequest1+"\"}\n" {
		t.Fatal("unexpected config fields")
	}
}

func TestWelcomeAndGuide(t *testing.T) {
	a, _, stdout, stderr := testApp(t, "unused")
	if code := a.run(t.Context(), nil); code != exitOK || !strings.Contains(stdout.String(), "はじめての方へ") || stderr.Len() != 0 {
		t.Fatal("Japanese getting-started guide missing")
	}
	for _, format := range []string{"agents", "skill"} {
		stdout.Reset()
		if code := a.run(t.Context(), []string{"guide", "--format", format}); code != exitOK ||
			strings.HasPrefix(stdout.String(), "---\n") != (format == "skill") ||
			!strings.Contains(stdout.String(), "dcx ask --json --yes --max-cost 100 --output summary") {
			t.Fatalf("invalid %s guide (code %d)", format, code)
		}
	}
}
