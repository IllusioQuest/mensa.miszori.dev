package monitor

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Warnings and errors are saved by day, as one JSON object a line, and a new start (another
// LogFiles for the same directory) adds to them.
func TestLogFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	now := time.Date(2026, 12, 16, 23, 30, 0, 0, time.UTC) // already the 17th in Zurich
	start := func() *slog.Logger {
		return slog.New((&LogFiles{Dir: dir, Zone: zurich, Log: slog.New(slog.DiscardHandler), now: func() time.Time { return now }}).Handler())
	}
	log := start()
	log.Info("refresh done")
	log.Warn("ETH refresh failed", "err", "timeout")
	start().Error("photo download failed", "key", "aa", "err", "404 Not Found\nsecond line")

	raw, err := os.ReadFile(filepath.Join(dir, "2026-12-17.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d lines, want the warning and the error:\n%s", len(lines), raw)
	}
	var entry struct {
		Time                 time.Time
		Level, Msg, Key, Err string
	}
	if err := json.Unmarshal([]byte(lines[1]), &entry); err != nil {
		t.Fatal(err)
	}
	if entry.Level != "ERROR" || entry.Msg != "photo download failed" || entry.Key != "aa" || !strings.HasPrefix(entry.Err, "404") || entry.Time.IsZero() {
		t.Errorf("the error was saved as %s", lines[1])
	}
}

func TestLogFilesPrune(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"2026-11-16.jsonl", "2026-11-17.jsonl", "2026-12-17.jsonl", "2026-01-01.txt", "notes.jsonl"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f := &LogFiles{Dir: dir, Zone: zurich, now: func() time.Time { return time.Date(2026, 12, 17, 12, 0, 0, 0, zurich) }}
	if err := f.Prune(); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if want := []string{"2026-01-01.txt", "2026-11-17.jsonl", "2026-12-17.jsonl", "notes.jsonl"}; !slices.Equal(got, want) {
		t.Errorf("left %v, want %v", got, want)
	}
	if err := (&LogFiles{Dir: filepath.Join(dir, "none"), Zone: zurich}).Prune(); err != nil {
		t.Errorf("without any files yet: %v", err)
	}
}

// A day's file stops growing at maxLogFile, and a file that can't be written is reported to Log
// rather than lost without a word.
func TestLogFilesLimits(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, zurich)
	path := filepath.Join(dir, "2026-12-17.jsonl")
	if err := os.WriteFile(path, make([]byte, maxLogFile-10), 0o644); err != nil {
		t.Fatal(err)
	}
	var console bytes.Buffer
	f := &LogFiles{Dir: dir, Zone: zurich, Log: slog.New(slog.NewTextHandler(&console, nil)), now: func() time.Time { return now }}
	slog.New(f.Handler()).Error("one too many")
	if info, err := os.Stat(path); err != nil || info.Size() != maxLogFile-10 {
		t.Errorf("the full file: %v, %v", info.Size(), err)
	}
	f.Dir = filepath.Join(path, "not-a-directory")
	slog.New(f.Handler()).Error("nowhere to go")
	if !strings.Contains(console.String(), "saving a warning or error failed") {
		t.Errorf("nothing reported:\n%s", &console)
	}
}
