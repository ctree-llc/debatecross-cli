package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
)

type configStore struct {
	dir string
}

type config struct {
	LastDebateID        string         `json:"last_debate_id,omitempty"`
	LastDebateStartedAt *time.Time     `json:"last_debate_started_at,omitempty"`
	History             []historyEntry `json:"history,omitempty"`
	HistoryClearedAt    *time.Time     `json:"history_cleared_at,omitempty"`
}

const configName = "config.json"

func (s configStore) load() (config, error) {
	var value config
	err := s.readJSON(configName, &value)
	return value, err
}

func (s configStore) save(value config) error {
	return s.writeJSON(configName, value)
}

func (s configStore) readJSON(name string, value any) error {
	data, err := os.ReadFile(filepath.Join(s.dir, name))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

func (s configStore) writeJSON(name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return writePrivateFile(s.dir, name, append(data, '\n'))
}

func (s configStore) lock(ctx context.Context, name string) (func(), error) {
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return nil, err
	}
	lock := flock.New(filepath.Join(s.dir, name+".lock"))
	locked, err := lock.TryLockContext(ctx, 50*time.Millisecond)
	if err != nil {
		return nil, err
	}
	if !locked {
		return nil, ctx.Err()
	}
	return func() { _ = lock.Close() }, nil
}

// CreateTemp makes the file 0600 before writing any bytes. Atomic replacement
// preserves the previous file if the write or close fails.
func writePrivateFile(dir, name string, data []byte) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, "."+name+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), filepath.Join(dir, name))
}
