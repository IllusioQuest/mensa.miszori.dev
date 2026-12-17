// Package admin serves /admin: a page for the site's operator showing what happens behind the
// scenes: the server's load, the menu refreshes, the photo downloads and the latest warnings
// and errors (see package monitor), and the anonymous usage statistics. Its buttons fetch menus
// and photos again, and acknowledge warnings and errors (manage.go).
//
// It is meant to sit behind Cloudflare Access, which asks for the login; every request is
// checked for Access's signed token as well (see Access). Without Access configured, main.go
// doesn't serve the page at all, except for local development.
package admin

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"mensaplan/internal/catalog"
	"mensaplan/internal/menu"
	"mensaplan/internal/monitor"
	"mensaplan/internal/photos"
	"mensaplan/internal/stats"
)

//go:embed admin.html admin.css admin.js
var files embed.FS

var page = template.Must(template.ParseFS(files, "admin.html"))

// Page serves the admin page (/admin), the data for its charts (/admin/data.json), and its CSS
// and JS.
type Page struct {
	Monitor *monitor.Monitor
	Photos  *photos.Handler
	Store   *menu.Store
	Catalog *catalog.Catalog
	Zone    *time.Location
	Release string // the running version
	// StaticVersion is the site's static files' version (web.Server.StaticVersion): the page
	// uses the site's stylesheet.
	StaticVersion string
	StaleAfter    time.Duration // as in web.Server: when a source counts as stale
	// Access checks the Cloudflare Access token. Nil means no check: only for local
	// development (ADMIN_DEV=1, see main.go).
	Access  *Access
	Fetcher Fetcher // optional: without it, Manage has no buttons for the menus
	Log     *slog.Logger

	retrying atomic.Int32 // photos being downloaded again (retryPhotos)
	fetches  limiter
	refused  refusals
}

func (p *Page) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	if p.Access != nil {
		if _, err := p.Access.Check(r); err != nil {
			// Cloudflare turns away anyone not logged in, so a refused request reached the
			// server some other way: worth a warning.
			if n := p.refused.add(time.Now()); n > 0 {
				p.Log.Warn("admin page refused", "requests", n, "err", err)
			}
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
	}
	if r.Method == http.MethodPost {
		p.act(w, r)
		return
	}
	switch r.URL.Path {
	case "/admin":
		refreshes, _ := strconv.Atoi(r.URL.Query().Get("refreshes"))
		v := p.view(refreshes)
		var b strings.Builder
		if err := page.Execute(&b, v); err != nil {
			p.Log.Error("rendering the admin page failed", "err", err)
			http.Error(w, "rendering failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(b.String()))
	case "/admin/data.json":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(p.data())
	case "/admin/manage.json":
		p.progress(w)
	case "/admin/admin.css", "/admin/admin.js":
		http.ServeFileFS(w, r, files, strings.TrimPrefix(r.URL.Path, "/admin/"))
	default:
		http.NotFound(w, r)
	}
}

// ---- what the template shows ----

type view struct {
	Problems      bool // something in the health part needs a look: it gets a red dot
	Unseen        unseen
	Now           string
	Clock         string // the time of day, with seconds
	ClockMS       int64  // the same as Unix milliseconds, from which admin.js goes on
	Release       string
	StaticVersion string
	Uptime        string
	Tiles         []tile
	Sources       []source
	Empty         []string // FOOD2050 pages listed as empty by /healthz
	Days          []dayRow
	Runs          runsView
	Photos        photoView
	Usage         usageView
	Logs          []logRow
	CanFetch      bool     // there is a Fetcher
	Targets       []target // what Manage can fetch
	Failing       []target // those whose latest fetch failed
}

// unseen is what hasn't been acknowledged yet. That is only about warnings and errors, which
// stay after their cause has gone; what fails right now is a problem in any case.
type unseen struct {
	Text   string // e.g. "server errors, 3 warnings or errors in the log"; "" if there is nothing
	Status string // the class of the status dot: "closed" if it makes a problem, else "warn"
	Until  int64  // when the page was made, in Unix nanoseconds: what came later wasn't on it
}

type usageView struct {
	Day             int    // reports in the last 24 hours: the browsers that used the site
	DayChange       change // against the 24 hours before
	Date            string // yesterday, e.g. "Tue 15.12."
	Yesterday       int    // its reports, from midnight to midnight
	YesterdayChange change // against the day before
	Shares          []shareRow
}

// change is how a number changed, in percent. Both are "" without anything to compare with.
type change struct {
	Text  string // e.g. "+8%"
	Class string // "up", "down", or "" for no change
}

type shareRow struct {
	Key          string // "field=value"
	Name         string // the field's name, e.g. "theme", which the chart beside the table shows
	Label        string // the field's label, e.g. "Theme"
	Field, Value string
	Count        int
	Percent      string
	Meter        template.HTML
	Change       string // the share's change against the day before, e.g. "+2 pts"
	Flat         bool   // no change, shown greyed out
}

type tile struct {
	Label, Value, Note string
	Status             string // "", "good", "warning" or "critical"
}

type source struct {
	Name, Updated string
	Stale         bool
}

type dayRow struct {
	Date                                                          string
	Requests, Errors, Refreshes, RefreshFailures                  int
	PhotoDownloads, PhotoGone, PhotoFailures, PhotoLogos, Reports int
}

// runsPerPage is how many refreshes the table shows at a time.
const runsPerPage = 20

// runsView is one page of the table of refreshes, newest first.
type runsView struct {
	Rows         []runRow
	Page, Pages  int // from 1
	Newer, Older int // the pages before and after this one; 0 if there is none
}

type runRow struct {
	ID                         string
	Start, Took, ETH, Food2050 string
	OK, Empty, Failed          int
	Fetched, Cached, DFailed   int
	Status                     string
	Error                      string // ETH's and FOOD2050's errors in full: the table cuts them
	Manual                     bool   // started under Manage
	Photo                      bool   // started for a deleted photo
	Cells                      []cell // ETH, then each menu page: shown when the row is clicked
}

// cell is how ETH or one menu page did in a refresh.
type cell struct {
	Name          string
	Class, Symbol string
	Status        string // the class of the status dot beside Text, "" for none
	Text          string // "ok", "no dishes in any week", "failed: ..."
}

type photoView struct {
	Files, Size string
	Failures    []photoRow
}

type photoRow struct {
	Key, URL, Err, When string
}

// view collects what the page shows. refreshes is the page of the table of refreshes, from 1.
func (p *Page) view(refreshes int) view {
	snap := p.Monitor.Snapshot()
	now := snap.Now.In(p.Zone)
	v := view{
		Now:           now.Format("Mon 02.01.2006 15:04"),
		Clock:         now.Format(time.TimeOnly),
		ClockMS:       now.UnixMilli(),
		Release:       p.Release,
		StaticVersion: p.StaticVersion,
		Uptime:        duration(now.Sub(snap.Started)),
	}
	v.Sources, v.Empty = p.sources(now)
	v.CanFetch, v.Targets = p.Fetcher != nil, p.targets(snap, now)
	v.Failing = failing(v.Targets)
	v.Tiles = p.tiles(snap, now, len(v.Failing))
	v.Days = p.days(snap, now)
	v.Runs = p.runs(snap, refreshes)
	v.Photos = p.photos(now)
	v.Usage = p.usage(snap, now)
	logged := 0 // warnings and errors in the list that aren't acknowledged
	if p.Monitor.Logs != nil {
		entries := p.Monitor.Logs.Entries()
		v.Logs = p.logRows(entries, now)
		for i := range v.Logs {
			v.Logs[i].Acked = !v.Logs[i].latest.After(snap.Acked)
		}
		for _, e := range entries {
			if !e.Time.After(snap.Acked) {
				break // newest first: the others are acknowledged too
			}
			logged++
			if e.Level >= slog.LevelError && now.Sub(e.Time) < 24*time.Hour {
				v.Problems = true
			}
		}
	}
	var parts []string
	if snap.LastError.After(snap.Acked) && now.Sub(snap.LastError) < 24*time.Hour {
		v.Problems = true
		parts = append(parts, "server errors")
	}
	if logged > 0 {
		parts = append(parts, count(logged)+" in the list of warnings and errors")
	}
	v.Unseen = unseen{Text: strings.Join(parts, ", "), Status: "warn", Until: snap.Now.UnixNano()}
	if v.Problems {
		v.Unseen.Status = "closed"
	}
	// The tiles mark server errors not acknowledged yet, a failed refresh and failing photos.
	for _, t := range v.Tiles {
		if t.Status == "warning" || t.Status == "critical" {
			v.Problems = true
		}
	}
	for _, s := range v.Sources {
		v.Problems = v.Problems || s.Stale
	}
	v.Problems = v.Problems || len(v.Empty) > 0
	return v
}

func (p *Page) sources(now time.Time) ([]source, []string) {
	updated := p.Store.Updated()
	var out []source
	for _, name := range []string{"eth", "food2050"} {
		s := source{Name: map[string]string{"eth": "ETH", "food2050": "FOOD2050"}[name], Updated: "never", Stale: true}
		if at, ok := updated[name]; ok {
			s.Updated = when(at.In(p.Zone), now) + " (" + duration(now.Sub(at)) + " ago)"
			s.Stale = now.Sub(at) > p.StaleAfter
		}
		out = append(out, s)
	}
	return out, p.Store.Empty()
}

// tiles are the headline numbers, all over the last 24 hours. failing is how many targets
// failed when they were last fetched.
func (p *Page) tiles(snap monitor.Snapshot, now time.Time, failing int) []tile {
	since := now.Add(-24 * time.Hour).Unix()
	var requests, pages, errors int
	var pageTime monitor.Histogram
	var last *monitor.Minute
	for i, m := range snap.Minutes {
		if m.Heap > 0 {
			last = &snap.Minutes[i]
		}
		if m.At < since {
			continue
		}
		requests += visitors(m)
		pages += m.Requests[monitor.GroupPage]
		errors += m.Status[4]
		for j := range pageTime {
			pageTime[j] += m.PageTime[j]
		}
	}
	tiles := []tile{
		{Label: "Requests", Value: count(requests), Note: "last 24 h, without health checks and this page"},
		{Label: "Page loads", Value: count(pages), Note: "that reached the server (not Cloudflare's copy or offline)"},
	}
	errTile := tile{Label: "Server errors", Value: count(errors), Note: "5xx, last 24 h", Status: "good"}
	switch {
	case errors > 0 && snap.LastError.After(snap.Acked):
		errTile.Status = "critical"
	case errors > 0:
		errTile.Note += ", acknowledged"
	}
	tiles = append(tiles, errTile)
	p95 := "–"
	if v, ok := percentile(pageTime, 0.95); ok {
		p95 = "≤ " + ms(v)
	}
	tiles = append(tiles, tile{Label: "Page time p95", Value: p95, Note: "last 24 h"})
	if last != nil {
		tiles = append(tiles, tile{Label: "Memory", Value: mib(float64(last.Memory)), Note: fmt.Sprintf("heap %s, %d goroutines", mib(float64(last.Heap)), last.Goroutines)})
	}
	// The last refresh of everything. What failed in it and has been fetched since isn't
	// failing any more.
	for _, r := range slices.Backward(snap.Runs) {
		if len(r.Only) > 0 {
			continue
		}
		t := tile{Label: "Last refresh", Value: duration(now.Sub(r.Start)) + " ago", Note: "took " + duration(r.Took), Status: "good"}
		if failing > 0 {
			t.Status, t.Note = "critical", fmt.Sprintf("%d failing; took %s", failing, duration(r.Took))
		}
		tiles = append(tiles, t)
		break
	}
	photos := len(p.Photos.Status().Failures)
	t := tile{Label: "Failing photos", Value: count(photos), Note: "on the menus now", Status: "good"}
	if photos > 0 {
		t.Status = "warning"
	}
	return append(tiles, t)
}

// days builds the table of the last two weeks, newest first.
func (p *Page) days(snap monitor.Snapshot, now time.Time) []dayRow {
	var rows []dayRow
	for i := range 14 {
		day := now.AddDate(0, 0, -i)
		if d, ok := snap.Days[day.Format(time.DateOnly)]; ok {
			rows = append(rows, dayRow{Date: day.Format("Mon 02.01."), Requests: d.Requests, Errors: d.Errors,
				Refreshes: d.Refreshes, RefreshFailures: d.RefreshFailures, PhotoDownloads: d.PhotoDownloads,
				PhotoGone: d.PhotoGone, PhotoFailures: d.PhotoFailures, PhotoLogos: d.PhotoLogos, Reports: d.Usage["reports"]})
		}
	}
	return rows
}

// runs lists one page of the kept refreshes, newest first. A page past either end gives the
// nearest one there is.
func (p *Page) runs(snap monitor.Snapshot, page int) runsView {
	n := len(snap.Runs)
	v := runsView{Pages: max((n+runsPerPage-1)/runsPerPage, 1)}
	v.Page = min(max(page, 1), v.Pages)
	v.Newer = v.Page - 1
	if v.Page < v.Pages {
		v.Older = v.Page + 1
	}
	newest := n - 1 - (v.Page-1)*runsPerPage
	for i := newest; i >= 0 && i > newest-runsPerPage; i-- {
		r := snap.Runs[i]
		row := runRow{ID: strconv.FormatInt(r.Start.UnixNano(), 10), Start: r.Start.In(p.Zone).Format("Mon 02.01. 15:04"), Took: duration(r.Took), ETH: "ok", Food2050: r.Food2050,
			Fetched: r.DetailsFetched, Cached: r.DetailsCached, DFailed: r.DetailsFailed, Status: "good", Manual: r.Manual, Photo: r.Photo, Cells: p.cells(r)}
		if r.ETH != "" {
			row.ETH = r.ETH
		} else if !r.Includes(monitor.TargetETH) {
			row.ETH = "–"
		}
		var errs []string
		if r.ETH != "" {
			errs = append(errs, "ETH: "+r.ETH)
		}
		if r.Food2050 != "" {
			errs = append(errs, "FOOD2050: "+r.Food2050)
		}
		row.Error = strings.Join(errs, "; ")
		for _, pg := range r.Pages {
			switch pg.Result {
			case monitor.PageOK:
				row.OK++
			case monitor.PageEmpty:
				row.Empty++
			case monitor.PageFailed:
				row.Failed++
			}
		}
		if r.Failed() {
			row.Status = "critical"
		}
		v.Rows = append(v.Rows, row)
	}
	return v
}

// cells are the results of one refresh: ETH's, then each menu page's in the catalog's order.
func (p *Page) cells(r monitor.Run) []cell {
	ok := cell{Class: "good", Status: "open", Text: "ok"}
	none := cell{Class: "none", Text: "not in this refresh"}
	failed := func(err string) cell {
		return cell{Class: "critical", Symbol: "✕", Status: "closed", Text: "failed: " + err}
	}
	eth := ok
	if r.ETH != "" {
		eth = failed(r.ETH)
	} else if !r.Includes(monitor.TargetETH) {
		eth = none
	}
	eth.Name = "ETH (all canteens)"
	cells := []cell{eth}
	for _, c := range p.Catalog.Canteens {
		for _, page := range c.Food2050 {
			cl := none
			for _, pg := range r.Pages {
				if pg.Canteen != c.ID || pg.Meal != page.Meal {
					continue
				}
				switch pg.Result {
				case monitor.PageOK:
					cl = ok
				case monitor.PageEmpty:
					cl = cell{Class: "warning", Symbol: "–", Status: "warn", Text: "no dishes in any week"}
				case monitor.PageFailed:
					cl = failed(pg.Err)
				}
			}
			cl.Name = c.Name + " · " + page.Meal
			cells = append(cells, cl)
		}
	}
	return cells
}

// usageFields names the fields of the usage reports, in the order shown. Yes/no fields show
// only the share of "yes".
var usageFields = []struct{ name, label string }{
	{"app", "Opened from the home screen"},
	{"lang", "Language"},
	{"theme", "Theme"},
	{"price", "Price group"},
	{"diet", "Diet filter"},
	{"allergens", "Hides allergens"},
	{"campuses", "Only some campuses"},
	{"favourites", "Starred canteens"},
	{"stars", "Starred dishes"},
	{"near", "Nearest first"},
	{"open", "Open now only"},
	{"budget", "Budget limit"},
	{"search", "Search bar"},
	{"openAll", "Expanded dishes"},
	{"noFooter", "Footer removed"},
}

// shownValues are the values of a field that the table shows: all but "no".
func shownValues(field string) []string {
	values := stats.Fields[field]
	if slices.Equal(values, []string{"yes", "no"}) {
		return []string{"yes"}
	}
	return values
}

// usage builds the number of browsers, and the table of what share of yesterday's usage
// reports had each value and how that changed against the day before. One day only: a browser
// reports once a day, so over several days it would count several times.
func (p *Page) usage(snap monitor.Snapshot, now time.Time) usageView {
	day := now.AddDate(0, 0, -1)
	yesterday := snap.Days[day.Format(time.DateOnly)].Usage
	before := snap.Days[now.AddDate(0, 0, -2).Format(time.DateOnly)].Usage
	v := usageView{
		Date:            day.Format("Mon 02.01."),
		Yesterday:       yesterday["reports"],
		YesterdayChange: changed(yesterday["reports"], before["reports"]),
	}
	// The last 24 hours against the 24 before, by the 10 minutes the reports arrived in.
	slot := now.Truncate(10 * time.Minute)
	var before24 int
	for i := range 2 * 144 {
		t := slot.Add(-time.Duration(i) * 10 * time.Minute)
		n := snap.Days[t.Format(time.DateOnly)].Usage["at="+t.Format("15:04")]
		if i < 144 {
			v.Day += n
		} else {
			before24 += n
		}
	}
	v.DayChange = changed(v.Day, before24)
	for _, f := range usageFields {
		for i, value := range shownValues(f.name) {
			n := yesterday[f.name+"="+value]
			share := 0.0
			if v.Yesterday > 0 {
				share = float64(n) / float64(v.Yesterday)
			}
			row := shareRow{Key: f.name + "=" + value, Name: f.name, Label: f.label, Value: value, Count: n, Percent: strconv.FormatFloat(share*100, 'f', 0, 64) + "%", Meter: Meter(share)}
			if v.Yesterday > 0 && before["reports"] > 0 {
				then := float64(before[f.name+"="+value]) / float64(before["reports"])
				points := math.Round((share - then) * 100)
				row.Change, row.Flat = signed(points)+" pts", points == 0
			}
			if i == 0 {
				row.Field = f.label
			}
			if value == "yes" {
				row.Value = ""
			}
			v.Shares = append(v.Shares, row)
		}
	}
	return v
}

func (p *Page) photos(now time.Time) photoView {
	s := p.Photos.Status()
	v := photoView{Files: count(s.Files), Size: mib(float64(s.Bytes))}
	for _, f := range s.Failures {
		v.Failures = append(v.Failures, photoRow{Key: f.Key, URL: f.URL, Err: f.Err, When: when(f.At.In(p.Zone), now)})
	}
	return v
}

// ---- numbers and times as text ----

func sum(xs []int) int {
	n := 0
	for _, x := range xs {
		n += x
	}
	return n
}

// percentile returns the upper bound of the histogram bucket the q-th request falls in, in
// milliseconds, or false without requests. Requests slower than the last bound count as twice
// that bound.
func percentile(h monitor.Histogram, q float64) (float64, bool) {
	n := sum(h[:])
	if n == 0 {
		return 0, false
	}
	need := int(float64(n)*q + 0.999999)
	seen := 0
	for i, c := range h {
		seen += c
		if seen >= need {
			if i < len(monitor.LatencyBounds) {
				return monitor.LatencyBounds[i], true
			}
			break
		}
	}
	return 2 * monitor.LatencyBounds[len(monitor.LatencyBounds)-1], true
}

// changed compares a number with the one before it.
func changed(now, before int) change {
	if before == 0 {
		return change{}
	}
	percent := math.Round((float64(now)/float64(before) - 1) * 100)
	c := change{Text: signed(percent) + "%"}
	switch {
	case percent > 0:
		c.Class = "up"
	case percent < 0:
		c.Class = "down"
	}
	return c
}

// signed writes a whole number with its sign: "+12", "−4" (a minus sign), "±0".
func signed(v float64) string {
	switch {
	case v > 0:
		return "+" + strconv.FormatFloat(v, 'f', 0, 64)
	case v < 0:
		return "−" + strconv.FormatFloat(-v, 'f', 0, 64)
	}
	return "±0"
}

// count writes a whole number with thin spaces between thousands: 12 345.
func count(n int) string {
	s := strconv.Itoa(n)
	if n < 10000 {
		return s
	}
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteString(" ")
		}
		b.WriteRune(r)
	}
	return b.String()
}

func ms(v float64) string {
	if v >= 1000 {
		return strconv.FormatFloat(v/1000, 'f', -1, 64) + " s"
	}
	return strconv.FormatFloat(v, 'f', -1, 64) + " ms"
}

func mib(v float64) string {
	return strconv.FormatFloat(v/(1<<20), 'f', 0, 64) + " MiB"
}

// duration writes a duration short: "45 s", "12 min", "3 h 5 min", "2 d 4 h".
func duration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return strconv.Itoa(int(d.Seconds())) + " s"
	case d < time.Hour:
		return strconv.Itoa(int(d.Minutes())) + " min"
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h %d min", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%d d %d h", int(d.Hours())/24, int(d.Hours())%24)
}

// when writes a time, with the day only if it isn't today.
func when(t, now time.Time) string {
	if t.Format(time.DateOnly) == now.Format(time.DateOnly) {
		return t.Format("15:04:05")
	}
	return t.Format("Mon 02.01. 15:04")
}

// ---- /admin/data.json: the charts' data ----

// chartData is what admin.js draws: the server's load minute by minute over the kept minutes,
// the browsers and requests over the kept days, and when browsers first open the site. A
// value is null where nothing was measured: the server wasn't running.
type chartData struct {
	Now      int64       `json:"now"` // Unix seconds
	Minutes  minuteData  `json:"minutes"`
	Usage    usageData   `json:"usage"`
	Clock    clockData   `json:"clock"`
	Features featureData `json:"features"`
	Weekdays []weekday   `json:"weekdays"` // Monday to Sunday
	Week     []weekDay   `json:"week"`     // Monday to Sunday
}

// weekdayWeeks is how many weeks back the averages per weekday go.
const weekdayWeeks = 4

// weekday is the average number of usage reports on one day of the week, over its days in the
// last weekdayWeeks weeks, newest first. Average is null without any.
type weekday struct {
	Average *float64     `json:"average"`
	Days    []dayReports `json:"days"`
}

// weekDay is the usage reports of one day of this week, or of last week for the weekdays that
// aren't over yet. Reports is null without a full day of statistics (see fullDays).
type weekDay struct {
	Date    string `json:"date"` // YYYY-MM-DD, in Zurich
	Reports *int   `json:"reports"`
	Current bool   `json:"current"` // of this week
}

type dayReports struct {
	Date    string `json:"date"` // YYYY-MM-DD, in Zurich
	Reports int    `json:"reports"`
}

// featureData is, for each field of the usage reports, how many reports had each of its
// values on each of the kept days. A day is null where nothing was recorded: the server wasn't
// running.
type featureData struct {
	Start   string              `json:"start"`   // the first day, YYYY-MM-DD, in Zurich
	Reports []*int              `json:"reports"` // all reports
	Values  map[string][]string `json:"values"`  // each field's values, in order
	Counts  map[string][]*int   `json:"counts"`  // by "field=value"
}

// usageData is the browsers and requests over the kept days, in 10-minute slots from the first
// day's midnight. From Fine on (the last days, for which requests are kept per minute) every
// slot has its own value; before that, a day has one total, in its 12:00 slot, and admin.js
// shows those days only as a whole.
type usageData struct {
	Start    int64  `json:"start"`    // the first slot's start, Unix seconds: midnight in Zurich
	Fine     int    `json:"fine"`     // the first slot with 10-minute values, at a midnight
	Browsers []*int `json:"browsers"` // usage reports, by when they arrived
	Requests []*int `json:"requests"` // visitors'
}

// clockData is the time of day the usage reports arrived over the last 7 days, in 10-minute
// slots from 00:00: when browsers first opened the site each day.
type clockData struct {
	Reports []int `json:"reports"`
}

type minuteData struct {
	Start    int64                `json:"start"`    // the first minute's start, Unix seconds
	Bounds   []float64            `json:"bounds"`   // the page-time histograms' bucket bounds, ms
	Requests []*int               `json:"requests"` // visitors'
	Errors   []*int               `json:"errors"`   // 5xx
	Page     []*monitor.Histogram `json:"page"`     // page-request durations; null without any
	Memory   []*float64           `json:"memory"`   // the container's, MiB
	CPU      []*float64           `json:"cpu"`      // percent of one core
}

func (p *Page) data() chartData {
	snap := p.Monitor.Snapshot()
	now := snap.Now.In(p.Zone)
	d := chartData{Now: now.Unix()}

	const n = monitor.MinuteSlots
	m := &d.Minutes
	m.Start = now.Unix()/60*60 - (n-1)*60
	m.Bounds = monitor.LatencyBounds[:]
	m.Requests, m.Errors = make([]*int, n), make([]*int, n)
	m.Page, m.Memory, m.CPU = make([]*monitor.Histogram, n), make([]*float64, n), make([]*float64, n)
	for _, min := range snap.Minutes {
		i := (min.At - m.Start) / 60
		if min.At == 0 || i < 0 || i >= n {
			continue
		}
		requests := visitors(min)
		m.Requests[i], m.Errors[i] = &requests, &min.Status[4]
		if sum(min.PageTime[:]) > 0 {
			m.Page[i] = &min.PageTime
		}
		if min.Memory > 0 { // sampled
			memory := round1(float64(min.Memory) / (1 << 20))
			cpu := round1(min.CPU / 60 * 100)
			m.Memory[i], m.CPU[i] = &memory, &cpu
		}
	}

	d.Usage = p.usageData(snap, now, m.Start)

	first := now.AddDate(0, 0, -(monitor.KeepDays - 1))
	f := &d.Features
	f.Start, f.Values, f.Counts = first.Format(time.DateOnly), map[string][]string{}, map[string][]*int{}
	for _, field := range usageFields {
		f.Values[field.name] = stats.Fields[field.name]
		for _, value := range stats.Fields[field.name] {
			f.Counts[field.name+"="+value] = make([]*int, monitor.KeepDays)
		}
	}
	f.Reports = make([]*int, monitor.KeepDays)
	for i := range monitor.KeepDays {
		day, ok := snap.Days[first.AddDate(0, 0, i).Format(time.DateOnly)]
		if !ok {
			continue
		}
		f.Reports[i] = ptr(day.Usage["reports"])
		for key, counts := range f.Counts {
			counts[i] = ptr(day.Usage[key])
		}
	}

	d.Weekdays, d.Week = weekdays(snap, now), week(snap, now)

	d.Clock.Reports = make([]int, 24*6)
	for i := range 7 {
		for key, n := range snap.Days[now.AddDate(0, 0, -i).Format(time.DateOnly)].Usage {
			if at, err := time.Parse("at=15:04", key); err == nil {
				d.Clock.Reports[(at.Hour()*60+at.Minute())/10] += n
			}
		}
	}
	return d
}

// fullDays returns a lookup of a past day's usage reports, by date, for full days only: the
// first day with reports began before the statistics were turned on. Days on which the server
// wasn't running at all are missing too; days it ran without a report count as 0.
func fullDays(snap monitor.Snapshot) func(date string) (reports int, ok bool) {
	first := ""
	for date, d := range snap.Days {
		if d.Usage["reports"] > 0 && (first == "" || date < first) {
			first = date
		}
	}
	return func(date string) (int, bool) {
		d, ok := snap.Days[date]
		return d.Usage["reports"], ok && first != "" && date > first
	}
}

// mondayIndex numbers a weekday from 0 for Monday.
func mondayIndex(t time.Time) int { return (int(t.Weekday()) + 6) % 7 }

// weekdays averages the usage reports per weekday, over full days, without today.
func weekdays(snap monitor.Snapshot, now time.Time) []weekday {
	out := make([]weekday, 7)
	for i := range out {
		out[i].Days = []dayReports{}
	}
	reports := fullDays(snap)
	for i := 1; i <= 7*weekdayWeeks; i++ {
		day := now.AddDate(0, 0, -i)
		date := day.Format(time.DateOnly)
		if n, ok := reports(date); ok {
			w := &out[mondayIndex(day)]
			w.Days = append(w.Days, dayReports{Date: date, Reports: n})
		}
	}
	for i := range out {
		if n := len(out[i].Days); n > 0 {
			total := 0
			for _, d := range out[i].Days {
				total += d.Reports
			}
			average := float64(total) / float64(n)
			out[i].Average = &average
		}
	}
	return out
}

// week lists the usage reports of this week's days up to yesterday, and last week's from
// today's weekday on.
func week(snap monitor.Snapshot, now time.Time) []weekDay {
	out := make([]weekDay, 7)
	reports := fullDays(snap)
	for i := 1; i <= 7; i++ {
		day := now.AddDate(0, 0, -i)
		d := weekDay{Date: day.Format(time.DateOnly), Current: i <= mondayIndex(now)}
		if n, ok := reports(d.Date); ok {
			d.Reports = &n
		}
		out[mondayIndex(day)] = d
	}
	return out
}

// usageData builds the browsers and requests in 10-minute slots (see usageData). minutes is
// the first kept minute.
func (p *Page) usageData(snap monitor.Snapshot, now time.Time, minutes int64) usageData {
	const slot = 10 * 60
	midnight := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, p.Zone) }
	first := midnight(now.AddDate(0, 0, -(monitor.KeepDays - 1)))
	u := usageData{Start: first.Unix()}
	n := int((now.Unix()-u.Start)/slot) + 1
	index := func(t time.Time) int { return int((t.Unix() - u.Start) / slot) }
	// 10-minute values from the first midnight the minutes cover in full.
	fine := midnight(time.Unix(minutes, 0).In(p.Zone))
	if fine.Unix() < minutes {
		fine = fine.AddDate(0, 0, 1)
	}
	u.Fine = min(index(fine), n)
	u.Browsers, u.Requests = make([]*int, n), make([]*int, n)
	add := func(series []*int, i, v int) {
		if series[i] == nil {
			series[i] = new(int)
		}
		*series[i] += v
	}

	for _, m := range snap.Minutes {
		if i := int((m.At - u.Start) / slot); m.At != 0 && i >= u.Fine && i < n {
			add(u.Requests, i, visitors(m))
			add(u.Browsers, i, 0) // the server ran then: no report is 0, not missing
		}
	}
	for day := first; !day.After(now); day = day.AddDate(0, 0, 1) {
		d, ok := snap.Days[day.Format(time.DateOnly)]
		if !ok {
			continue
		}
		if noon := index(day.Add(12 * time.Hour)); noon < u.Fine {
			add(u.Requests, noon, d.Requests)
			add(u.Browsers, noon, d.Usage["reports"])
			continue
		}
		for key, count := range d.Usage {
			if at, err := time.Parse("at=15:04", key); err == nil {
				t := time.Date(day.Year(), day.Month(), day.Day(), at.Hour(), at.Minute(), 0, 0, p.Zone)
				if i := index(t); i >= u.Fine && i < n {
					add(u.Browsers, i, count)
				}
			}
		}
	}
	return u
}

// visitors counts a minute's requests from visitors: without health checks and the admin page.
func visitors(m monitor.Minute) int {
	n := 0
	for g, c := range m.Requests {
		if monitor.Group(g).Visitors() {
			n += c
		}
	}
	return n
}

func ptr(v int) *int { return &v }

func round1(v float64) float64 { return math.Round(v*10) / 10 }
