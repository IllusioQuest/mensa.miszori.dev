package monitor

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// keepLogs is how many warnings and errors LogRing keeps.
const keepLogs = 200

// LogEntry is one kept warning or error.
type LogEntry struct {
	Time    time.Time
	Level   slog.Level
	Message string
	Attrs   string // key=value pairs, as the text log writes them
}

// LogRing is an slog.Handler that passes every record on to another handler and keeps the
// latest warnings and errors in memory, for the admin page. They are not saved: the full log
// is in `docker compose logs`.
type LogRing struct {
	inner slog.Handler
	attrs string // from WithAttrs, written before each record's own
	group string // from WithGroup, prefixed to keys
	ring  *ring
}

type ring struct {
	mu      sync.Mutex
	entries []LogEntry // oldest first, at most keepLogs
}

// NewLogRing returns a handler that passes records on to inner.
func NewLogRing(inner slog.Handler) *LogRing {
	return &LogRing{inner: inner, ring: &ring{}}
}

func (h *LogRing) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

func (h *LogRing) Handle(ctx context.Context, r slog.Record) error {
	if r.Level >= slog.LevelWarn {
		var b strings.Builder
		b.WriteString(h.attrs)
		r.Attrs(func(a slog.Attr) bool {
			writeAttr(&b, h.group, a)
			return true
		})
		h.ring.add(LogEntry{Time: r.Time, Level: r.Level, Message: r.Message, Attrs: strings.TrimSpace(b.String())})
	}
	return h.inner.Handle(ctx, r)
}

func (h *LogRing) WithAttrs(attrs []slog.Attr) slog.Handler {
	var b strings.Builder
	b.WriteString(h.attrs)
	for _, a := range attrs {
		writeAttr(&b, h.group, a)
	}
	return &LogRing{inner: h.inner.WithAttrs(attrs), attrs: b.String(), group: h.group, ring: h.ring}
}

func (h *LogRing) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	return &LogRing{inner: h.inner.WithGroup(name), attrs: h.attrs, group: h.group + name + ".", ring: h.ring}
}

// Entries returns the kept warnings and errors, newest first.
func (h *LogRing) Entries() []LogEntry {
	h.ring.mu.Lock()
	defer h.ring.mu.Unlock()
	out := make([]LogEntry, len(h.ring.entries))
	for i, e := range h.ring.entries {
		out[len(out)-1-i] = e
	}
	return out
}

func (r *ring) add(e LogEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.entries) == keepLogs {
		r.entries = append(r.entries[:0], r.entries[1:]...)
	}
	r.entries = append(r.entries, e)
}

// writeAttr writes " key=value", groups flattened to "group.key".
func writeAttr(b *strings.Builder, prefix string, a slog.Attr) {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return
	}
	if a.Value.Kind() == slog.KindGroup {
		p := prefix
		if a.Key != "" {
			p += a.Key + "."
		}
		for _, g := range a.Value.Group() {
			writeAttr(b, p, g)
		}
		return
	}
	b.WriteString(" ")
	b.WriteString(prefix + a.Key)
	b.WriteString("=")
	b.WriteString(a.Value.String())
}
