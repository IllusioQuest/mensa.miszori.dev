package monitor

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// KeepLogDays is for how many days LogFiles keeps the warnings and errors.
const KeepLogDays = 30

// maxLogFile is how large a day's file may get. A refresh while a source is down writes about 15
// KB, so this is far more than a bad day needs, and all files together can't fill the disk. What
// comes after it that day is only in `docker compose logs`.
const maxLogFile = 5 << 20

// LogFiles saves warnings and errors, so they can be read after a restart or an update, which
// `docker compose logs` forgets. Each day in Zone has its own file, named like 2026-12-17.jsonl,
// with one JSON object a line.
type LogFiles struct {
	Dir  string
	Zone *time.Location
	Log  *slog.Logger // gets what goes wrong here; must not write to these files itself

	now func() time.Time // time.Now, except in tests
}

// Handler returns the slog.Handler that writes to the files.
func (f *LogFiles) Handler() slog.Handler {
	return slog.NewJSONHandler(f, &slog.HandlerOptions{Level: slog.LevelWarn, ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
		if len(groups) == 0 && a.Key == slog.TimeKey && a.Value.Kind() == slog.KindTime {
			a.Value = slog.TimeValue(a.Value.Time().In(f.Zone))
		}
		return a
	}})
}

func (f *LogFiles) today() time.Time {
	if f.now != nil {
		return f.now().In(f.Zone)
	}
	return time.Now().In(f.Zone)
}

// Write adds one line to today's file. The handler calls it once for each record, one at a time.
func (f *LogFiles) Write(line []byte) (int, error) {
	if err := f.write(line); err != nil {
		f.Log.Error("saving a warning or error failed", "err", err)
		return 0, err
	}
	return len(line), nil
}

func (f *LogFiles) write(line []byte) error {
	if err := os.MkdirAll(f.Dir, 0o755); err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(f.Dir, f.today().Format(time.DateOnly)+".jsonl"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err == nil && info.Size()+int64(len(line)) <= maxLogFile {
		_, err = file.Write(line)
	}
	return errors.Join(err, file.Close())
}

// Prune deletes the files older than KeepLogDays.
func (f *LogFiles) Prune() error {
	entries, err := os.ReadDir(f.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	oldest := f.today().AddDate(0, 0, -KeepLogDays).Format(time.DateOnly)
	for _, e := range entries {
		date, ok := strings.CutSuffix(e.Name(), ".jsonl")
		if _, bad := time.Parse(time.DateOnly, date); !ok || bad != nil || date >= oldest {
			continue
		}
		err = errors.Join(err, os.Remove(filepath.Join(f.Dir, e.Name())))
	}
	return err
}
