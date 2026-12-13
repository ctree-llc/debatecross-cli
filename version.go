package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

// Release builds set this with -ldflags "-X main.version=...".
var version = "0.0.0-dev"

const versionCacheName = "version.json"

type versionInfo struct {
	Latest       string `json:"latest"`
	MinSupported string `json:"min_supported"`
}

type versionCache struct {
	CheckedAt time.Time `json:"checked_at"`
	versionInfo
}

func semverString(value string) string {
	if strings.HasPrefix(value, "v") {
		return value
	}
	return "v" + value
}

func (v versionInfo) requireSupported(current string) error {
	if semver.IsValid(semverString(v.MinSupported)) && semver.Compare(semverString(current), semverString(v.MinSupported)) < 0 {
		return commandFailure{exitUpgrade, upgradeMessage}
	}
	return nil
}

func (v versionInfo) announce(current string, stderr io.Writer) {
	if semver.Compare(semverString(v.Latest), semverString(current)) > 0 {
		fmt.Fprintf(stderr, "新しい版の dcx（%s）があります。\n", v.Latest)
	}
}

func checkVersion(ctx context.Context, api apiClient, store configStore, clock func() time.Time, disabled bool) versionInfo {
	if disabled {
		return versionInfo{}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	var cached versionCache
	unlock, err := store.lock(ctx, "version")
	if err != nil {
		_ = store.readJSON(versionCacheName, &cached)
		return cached.versionInfo
	}
	defer unlock()
	now := clock()
	_ = store.readJSON(versionCacheName, &cached)
	if elapsed := now.Sub(cached.CheckedAt); elapsed >= 0 && elapsed < 24*time.Hour {
		return cached.versionInfo
	}

	// Record the attempt before the call so failures and interruptions count
	// toward the one-check-per-day limit as well.
	cached.CheckedAt = now
	if err := store.writeJSON(versionCacheName, cached); err != nil {
		return cached.versionInfo
	}
	var info versionInfo
	if api.json(ctx, http.MethodGet, "/api/cli/version", "", nil, &info) == nil &&
		semver.IsValid(semverString(info.Latest)) && semver.IsValid(semverString(info.MinSupported)) {
		cached.versionInfo = info
		_ = store.writeJSON(versionCacheName, cached)
	}
	return cached.versionInfo
}
