package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
)

const historyLimit = 20
const unknownHistoryID = "ID 不明・Web の履歴で確認"

type historyEntry struct {
	StartedAt    time.Time `json:"started_at"`
	ID           *string   `json:"id"`
	PromptPrefix string    `json:"prompt_prefix"`
}

func (a app) rememberDebate(ctx context.Context, id, prompt string, startedAt time.Time) {
	// A signal may have interrupted the submission. Persist its outcome even then.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := a.recordDebate(ctx, id, prompt, startedAt); err != nil {
		fmt.Fprintln(a.stderr, "この端末の討論履歴を保存できませんでした。")
		if id != "" {
			fmt.Fprintf(a.stderr, "討論 ID は %s です。\n", id)
		}
	}
}

func (a app) recordDebate(ctx context.Context, id, prompt string, startedAt time.Time) error {
	// Share the credential lock with logout so an in-flight ask cannot restore erased history.
	unlock, err := a.store.lock(ctx, "credentials")
	if err != nil {
		return err
	}
	defer unlock()
	value, err := a.store.load()
	if err != nil {
		return err
	}
	if value.HistoryClearedAt != nil && startedAt.Before(*value.HistoryClearedAt) {
		return nil
	}
	prefix := []rune(prompt)
	entry := historyEntry{StartedAt: startedAt.UTC(), PromptPrefix: string(prefix[:min(30, len(prefix))])}
	if id != "" {
		entry.ID = &id
		if value.LastDebateStartedAt == nil || !entry.StartedAt.Before(*value.LastDebateStartedAt) {
			value.LastDebateID = id
			value.LastDebateStartedAt = &entry.StartedAt
		}
	}
	value.History = append([]historyEntry{entry}, value.History...)
	slices.SortStableFunc(value.History, func(a, b historyEntry) int {
		return b.StartedAt.Compare(a.StartedAt)
	})
	value.History = value.History[:min(historyLimit, len(value.History))]
	return a.store.save(value)
}

func (a app) history(jsonMode bool) error {
	value, err := a.store.load()
	if err != nil {
		return commandFailure{exitUnexpected, "この端末の討論履歴を読み取れませんでした。"}
	}
	entries := value.History
	if entries == nil {
		entries = []historyEntry{}
	}
	if jsonMode {
		return json.NewEncoder(a.stdout).Encode(entries)
	}
	if len(entries) == 0 {
		fmt.Fprintln(a.stdout, "この端末の討論履歴はありません。")
	} else {
		fmt.Fprintln(a.stdout, "開始日時\t討論 ID\tお題")
	}
	for _, entry := range entries {
		id := unknownHistoryID
		if entry.ID != nil {
			id = *entry.ID
		}
		prefix := strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, entry.PromptPrefix)
		fmt.Fprintf(a.stdout, "%s\t%s\t%s\n", entry.StartedAt.Local().Format(time.RFC3339), id, prefix)
	}
	_, err = fmt.Fprintln(a.stdout, "状態は `dcx result <ID>` で確認できます。")
	return err
}
