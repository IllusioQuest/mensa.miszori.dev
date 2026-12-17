package admin

import (
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"mensaplan/internal/monitor"
)

// logRow is a line of the warnings and errors: one of them, or several with the same message
// that came shortly after each other. While a source is down, every refresh logs the same for
// each canteen and week.
type logRow struct {
	ID                   string // stays the same while more of them join the line
	Time, Level, Message string
	Status               string
	Attrs                string // of a single one
	Summary              string // of several: what they were about, and why
	Entries              []logLine
	Acked                bool // all of them are acknowledged
	latest               time.Time
}

type logLine struct{ Time, Attrs string }

// logGap is the longest pause between two warnings of one line: longer than a request may take
// before it counts as failed, shorter than the time between two refreshes.
const logGap = 2 * time.Minute

// logRows groups the entries, which come newest first, into lines, newest first.
func (p *Page) logRows(entries []monitor.LogEntry, now time.Time) []logRow {
	var groups [][]monitor.LogEntry
	latest := map[string]int{} // by level and message: the group that may go on
	for _, e := range entries {
		key := e.Level.String() + " " + e.Message
		if i, ok := latest[key]; ok {
			if g := groups[i]; g[len(g)-1].Time.Sub(e.Time) <= logGap {
				groups[i] = append(g, e)
				continue
			}
		}
		latest[key] = len(groups)
		groups = append(groups, []monitor.LogEntry{e})
	}
	var rows []logRow
	for _, g := range groups {
		row := logRow{ID: strconv.FormatInt(g[len(g)-1].Time.UnixNano(), 10), Time: when(g[0].Time.In(p.Zone), now), Level: g[0].Level.String(), Message: g[0].Message, Status: "warning", latest: g[0].Time}
		if g[0].Level >= slog.LevelError {
			row.Status = "critical"
		}
		if len(g) == 1 {
			row.Attrs = g[0].Attrs
		} else {
			row.Summary = summary(g)
			for _, e := range g {
				row.Entries = append(row.Entries, logLine{Time: when(e.Time.In(p.Zone), now), Attrs: e.Attrs})
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// summary says what several entries with the same message were about and why they came, e.g.
// "19 canteens, 3 weeks: server misbehaving".
func summary(g []monitor.LogEntry) string {
	distinct := func(value func(monitor.LogEntry) string) []string {
		var out []string
		seen := map[string]bool{"": true}
		for _, e := range g {
			if v := value(e); !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		}
		return out
	}
	var about []string
	for _, f := range []struct{ key, many string }{{"canteen", "canteens"}, {"week", "weeks"}, {"key", "photos"}} {
		switch values := distinct(func(e monitor.LogEntry) string { return e.Field(f.key) }); len(values) {
		case 0:
		case 1:
			about = append(about, f.key+" "+values[0])
		default:
			about = append(about, fmt.Sprintf("%d %s", len(values), f.many))
		}
	}
	// The end of an error is its cause; what comes before differs, as it names the address.
	reasons := distinct(func(e monitor.LogEntry) string {
		err := e.Field("err")
		return err[strings.LastIndex(err, ": ")+1:]
	})
	why := ""
	switch {
	case len(reasons) > 2:
		why = fmt.Sprintf("%d different errors", len(reasons))
	case len(reasons) > 0:
		for i := range reasons {
			reasons[i] = strings.TrimSpace(reasons[i])
		}
		why = strings.Join(reasons, "; ")
	}
	if len(about) == 0 || why == "" {
		return strings.Join(about, ", ") + why
	}
	return strings.Join(about, ", ") + ": " + why
}
