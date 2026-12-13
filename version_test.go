package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestVersionCheckOncePerDay(t *testing.T) {
	var calls atomic.Int32
	m := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/api/cli/version" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected version request")
		}
		writeTestJSON(w, map[string]string{"latest": "1.12.0", "min_supported": "1.9.0"})
	}))
	defer m.Close()
	api := newAPIClient(m.URL)
	store := configStore{dir: t.TempDir()}
	clock := func() time.Time { return time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC) }
	ctx := t.Context()
	if info := checkVersion(ctx, api, store, clock, true); info.Latest != "" || calls.Load() != 0 {
		t.Fatal("disabled version check contacted the API")
	}
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			if info := checkVersion(ctx, api, store, clock, false); info.Latest != "1.12.0" {
				t.Error("missing cached version")
			}
		})
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("same-day checks called the API %d times", calls.Load())
	}
	tomorrow := func() time.Time { return clock().Add(24 * time.Hour) }
	info := checkVersion(ctx, api, store, tomorrow, false)
	if calls.Load() != 2 || info.requireSupported("1.10.0") != nil ||
		info.requireSupported("1.9.0") != nil || info.requireSupported("1.8.9") != (commandFailure{exitUpgrade, upgradeMessage}) {
		t.Fatal("daily refresh or minimum version comparison failed")
	}

	var notice strings.Builder
	info.announce("1.10.0", &notice)
	info.announce("1.12.0", &notice)
	if strings.Count(notice.String(), "\n") != 1 || !strings.Contains(notice.String(), "1.12.0") {
		t.Fatal("new-version notice should only be displayed for older versions")
	}
}

func TestFailedVersionCheckCountsForTheDay(t *testing.T) {
	var calls atomic.Int32
	m := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer m.Close()
	api, store := newAPIClient(m.URL), configStore{dir: t.TempDir()}
	for range 3 {
		if info := checkVersion(t.Context(), api, store, time.Now, false); info.Latest != "" || info.MinSupported != "" {
			t.Fatal("failed version check returned a version")
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("version API called %d times", calls.Load())
	}
}
