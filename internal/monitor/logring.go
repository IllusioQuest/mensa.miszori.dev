package monitor

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// keepLogs is how many warnings and errors LogRing keeps. While a source is down, each refresh
// logs one for every canteen and week, about 60: this holds most of a day of that.
const keepLogs = 1000

// maxAttrs is how much of a record's attributes, and of its message, is kept, in bytes: an error
// can quote what someone sent, and the message of a crash lists every function it was in.
const maxAttrs = 4 << 10

// LogEntry is one kept warning or error.
type LogEntry struct {
	Time    time.Time
	Level   slog.Level
	Message string
	Attrs   string  // key=value pairs, as the text log writes them
	Fields  []Field // the record's own attributes again, one by one
}

// Field is one attribute of a LogEntry.
type Field struct{ Key, Value string }

// Field returns the value of the attribute with this key, or "".
func (e LogEntry) Field(key string) string {
	for _, f := range e.Fields {
		if f.Key == key {
			return f.Value
		}
	}
	return ""
}

// LogRing is an slog.Handler that passes every record on to another handler and keeps the
// latest warnings and errors in memory, for the admin page. LogFiles saves them.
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
		var fields []Field
		r.Attrs(func(a slog.Attr) bool {
			writeAttr(&b, h.group, a)
			fields = append(fields, Field{Key: h.group + a.Key, Value: short(a.Value.Resolve().String())})
			return true
		})
		h.ring.add(LogEntry{Time: r.Time, Level: r.Level, Message: short(r.Message), Attrs: short(strings.TrimSpace(b.String())), Fields: fields})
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

// short cuts a text after maxAttrs.
func short(s string) string {
	if len(s) <= maxAttrs {
		return s
	}
	return strings.ToValidUTF8(s[:maxAttrs], "") + "…"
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
