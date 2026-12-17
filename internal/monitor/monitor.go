// Package monitor keeps what the admin page shows about the running server: how many requests
// it answers and how fast, how much memory and CPU it uses, how the menu refreshes and photo
// downloads went, and the latest warnings and errors.
//
// Nothing about visitors is kept: no addresses, no headers, no addresses of pages beyond the
// kind of route (page, photo, ...). Two time scales are kept:
//   - one bucket per minute for the last 7 days (Minutes), for the load graphs
//   - totals per day (Zurich time) for the last 90 days (Days), for trends
//
// Both, and the refresh runs of the last 7 days, are saved to a JSON file (data/monitor.json)
// every few minutes and on shutdown, so a deploy doesn't wipe the history.
package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// MinuteSlots is how many one-minute buckets are kept: 7 days.
const MinuteSlots = 7 * 24 * 60

// KeepDays is how many days of daily totals are kept.
const KeepDays = 90

// keepRuns is how long refresh runs are kept.
const keepRuns = 7 * 24 * time.Hour

// maxRuns is the most of them kept. The timer makes about 200 in that time; the rest is room for
// those started by hand.
const maxRuns = 1000

// saveEvery is how often the data is written to disk while running.
const saveEvery = 10 * time.Minute

// fileVersion is the format of monitor.json this code writes. To change it, add a step to
// migrations and raise fileVersion, as in menu.Store.
const fileVersion = 2

// migrations[v] turns a file of version v into version v+1.
var migrations = []func(*fileData){
	0: func(*fileData) {}, // files without a version: the same as version 1
	1: func(d *fileData) { // LastError wasn't saved: it was in the last minute with an error
		for _, min := range d.Minutes {
			if min.Status[4] > 0 {
				d.LastError = time.Unix(min.At+59, 0)
			}
		}
	},
}

// Group is the kind of route a request was for.
type Group int

const (
	GroupPage   Group = iota // the menu page, /
	GroupStatic              // CSS, JS, fonts, icons, launch images
	GroupPhotos              // dish photos
	GroupAPI                 // /api/...
	GroupSW                  // the service worker, checked by browsers on each visit
	GroupHealth              // /healthz, asked by Docker every 30 s
	GroupAdmin               // the admin page
	GroupOther               // anything else (mostly 404s from scanners)
	groupCount
)

// Visitors tells whether requests of the group come from visitors: all but the health checks
// and the admin page. Request counts count only these.
func (g Group) Visitors() bool { return g != GroupHealth && g != GroupAdmin }

// GroupNames are the groups' names, in Group order.
var GroupNames = [groupCount]string{"page", "static", "photos", "api", "sw", "health", "admin", "other"}

// LatencyBounds are the upper bounds, in milliseconds, of the latency histogram's buckets.
// A last bucket counts everything slower.
var LatencyBounds = [...]float64{5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000}

// Histogram counts requests by duration, in the buckets of LatencyBounds.
type Histogram [len(LatencyBounds) + 1]int

// Minute is one minute of traffic and the server's state at its end.
type Minute struct {
	At         int64           `json:"t"`             // Unix time of the minute's start; 0 for an empty slot
	Requests   [groupCount]int `json:"r"`             // by Group
	Status     [5]int          `json:"s"`             // by status class: 1xx, 2xx, 3xx, 4xx, 5xx
	PageTime   Histogram       `json:"lp"`            // durations of page requests
	PhotoTime  Histogram       `json:"lf"`            // durations of photo requests
	Heap       uint64          `json:"heap,omitzero"` // bytes in live and not yet collected objects
	Memory     uint64          `json:"mem,omitzero"`  // the container's memory, or Go's when unknown
	CPU        float64         `json:"cpu,omitzero"`  // CPU seconds used during the minute
	Goroutines int             `json:"g,omitzero"`
	GCs        uint32          `json:"gc,omitzero"` // garbage collections during the minute
}

// Day is one day's totals.
type Day struct {
	Requests        int `json:"requests"` // visitors' requests: without health checks and the admin page
	Errors          int `json:"errors"`   // responses with status 5xx
	Refreshes       int `json:"refreshes"`
	RefreshFailures int `json:"refreshFailures"` // refreshes in which a source or page failed
	PhotoDownloads  int `json:"photoDownloads"`  // photos downloaded and saved
	PhotoGone       int `json:"photoGone"`       // downloads the source answered with 404
	PhotoFailures   int `json:"photoFailures"`   // other failed downloads
	PhotoLogos      int `json:"photoLogos"`      // images that turned out to be logos
	// Usage counts the anonymous daily reports (see package stats): "reports" is how many
	// arrived, and "field=value" how many of them had that value. The fields are counted
	// independently, never in combination.
	Usage map[string]int `json:"usage,omitempty"`
}

// Run is one menu refresh.
type Run struct {
	Start time.Time     `json:"start"`
	Took  time.Duration `json:"took"`
	// Manual: started on the admin page, not by the timer. Only lists what it fetched, if not
	// everything: TargetETH and canteens' IDs.
	Manual bool     `json:"manual,omitempty"`
	Only   []string `json:"only,omitempty"`
	// Photo: started because a canteen had deleted a photo, to find the one that replaced it.
	Photo bool   `json:"photo,omitempty"`
	ETH   string `json:"eth,omitempty"` // the error, "" if ETH's menus loaded
	// Food2050 is an error of FOOD2050 as a whole ("no menus at all"); errors of single
	// pages are in Pages.
	Food2050 string `json:"food2050,omitempty"`
	Pages    []Page `json:"pages,omitempty"`
	// Detail pages of FOOD2050 dishes: read from the source, taken from the cache, failed.
	DetailsFetched int `json:"detailsFetched"`
	DetailsCached  int `json:"detailsCached"`
	DetailsFailed  int `json:"detailsFailed"`
}

// TargetETH stands for all of ETH's canteens in Run.Only: they come in one answer.
const TargetETH = "eth"

// Includes reports whether the run fetched the target: TargetETH or a FOOD2050 canteen's ID.
func (r Run) Includes(target string) bool {
	return len(r.Only) == 0 || slices.Contains(r.Only, target)
}

// Failed reports whether a source or a menu page failed in the run. Detail pages, which fail
// one at a time now and then and are tried again on the next refresh, don't count.
func (r Run) Failed() bool {
	if r.ETH != "" || r.Food2050 != "" {
		return true
	}
	for _, p := range r.Pages {
		if p.Result == PageFailed {
			return true
		}
	}
	return false
}

// Page is how one FOOD2050 menu page (a canteen's lunch or dinner) did in a refresh.
type Page struct {
	Canteen string `json:"canteen"`
	Meal    string `json:"meal"`
	Result  string `json:"result"` // PageOK, PageEmpty or PageFailed
	Err     string `json:"err,omitempty"`
}

// Results of a Page.
const (
	PageOK     = "ok"
	PageEmpty  = "empty"
	PageFailed = "failed"
)

// fileData is what is saved to monitor.json.
type fileData struct {
	Version int             `json:"version"`
	Minutes []Minute        `json:"minutes"` // only the used slots, oldest first
	Days    map[string]*Day `json:"days"`    // by date, YYYY-MM-DD in Zurich
	Runs    []Run           `json:"runs"`    // oldest first
	// LastError is when the latest response with status 5xx was sent.
	LastError time.Time `json:"lastError,omitzero"`
	// Acked is up to when the operator has acknowledged the warnings and errors.
	Acked time.Time `json:"acked,omitzero"`
}

// Monitor collects and keeps the data. Its methods are safe to call from any goroutine.
type Monitor struct {
	Log  *slog.Logger // optional: gets errors saving the data
	Logs *LogRing     // optional: the latest warnings and errors, shown on the admin page
	// LogFiles, if set, has the saved warnings and errors: Run deletes the old ones.
	LogFiles *LogFiles

	path string
	zone *time.Location
	now  func() time.Time

	mu      sync.Mutex
	minutes [MinuteSlots]Minute
	days    map[string]*Day
	runs    []Run
	started time.Time
	moved   string

	lastError, acked time.Time // see fileData

	lastCPU float64 // CPU seconds used up to the last sample
	lastGCs uint32  // garbage collections up to the last sample
}

// Open loads the history from path. A missing file is fine; an unreadable one is moved aside
// and the history starts empty, so a broken file never keeps the site from starting.
func Open(path string, zone *time.Location) (*Monitor, error) {
	m := &Monitor{path: path, zone: zone, now: time.Now, days: map[string]*Day{}}
	m.started = m.now()
	m.lastCPU, m.lastGCs = cpuSeconds(), gcCycles()
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	var data fileData
	if err := json.Unmarshal(raw, &data); err != nil || data.Version < 0 {
		moved := fmt.Sprintf("%s.broken-%d", path, time.Now().Unix())
		if err := os.Rename(path, moved); err != nil {
			return nil, err
		}
		m.moved = moved
		return m, nil
	}
	// A file from newer code (after a rollback) is used as it is: unknown fields are ignored.
	for ; data.Version < fileVersion; data.Version++ {
		migrations[data.Version](&data)
	}
	for _, min := range data.Minutes {
		if min.At > 0 {
			m.minutes[slot(min.At)] = min
		}
	}
	for date, day := range data.Days {
		if day != nil {
			m.days[date] = day
		}
	}
	m.runs = data.Runs
	m.lastError, m.acked = data.LastError, data.Acked
	m.prune()
	return m, nil
}

// Moved returns where Open moved an unreadable file, or "" if it read it.
func (m *Monitor) Moved() string { return m.moved }

// slot is the index of the bucket for the minute starting at the Unix time at.
func slot(at int64) int { return int((at / 60) % MinuteSlots) }

// minute returns the bucket for the minute containing t, emptied first if it still holds
// the same minute a week earlier. m.mu must be held.
func (m *Monitor) minute(t time.Time) *Minute {
	at := t.Unix() / 60 * 60
	b := &m.minutes[slot(at)]
	if b.At != at {
		*b = Minute{At: at}
	}
	return b
}

// day returns the totals of the Zurich day containing t. m.mu must be held.
func (m *Monitor) day(t time.Time) *Day {
	date := t.In(m.zone).Format(time.DateOnly)
	d := m.days[date]
	if d == nil {
		d = &Day{}
		m.days[date] = d
	}
	return d
}

// observe counts one answered request.
func (m *Monitor) observe(g Group, status int, took time.Duration) {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.minute(now)
	b.Requests[g]++
	if class := status/100 - 1; class >= 0 && class < len(b.Status) {
		b.Status[class]++
	}
	switch g {
	case GroupPage:
		b.PageTime.add(took)
	case GroupPhotos:
		b.PhotoTime.add(took)
	}
	d := m.day(now)
	if g.Visitors() {
		d.Requests++
	}
	if status >= 500 {
		d.Errors++
		m.lastError = now
	}
}

// Acknowledge marks the warnings and errors up to and including the time at as seen. They stay in
// the lists and counts, but the admin page doesn't call for a look because of them any more.
func (m *Monitor) Acknowledge(at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if now := m.now(); at.After(now) {
		at = now // what is yet to come can't have been seen
	}
	if at.After(m.acked) {
		m.acked = at
	}
}

func (h *Histogram) add(took time.Duration) {
	ms := float64(took) / float64(time.Millisecond)
	for i, bound := range LatencyBounds {
		if ms <= bound {
			h[i]++
			return
		}
	}
	h[len(LatencyBounds)]++
}

// Sample records the server's memory, CPU and goroutines in the current minute.
func (m *Monitor) Sample() {
	heap, total, goroutines := runtimeStats()
	memory := containerMemory()
	if memory == 0 {
		memory = total
	}
	cpu, gcs := cpuSeconds(), gcCycles()
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.minute(m.now())
	b.Heap, b.Memory, b.Goroutines = heap, memory, goroutines
	b.CPU = max(cpu-m.lastCPU, 0)
	b.GCs = gcs - m.lastGCs
	m.lastCPU, m.lastGCs = cpu, gcs
}

// RecordRun keeps a finished menu refresh. One of only some canteens doesn't count in the day's
// totals.
func (m *Monitor) RecordRun(r Run) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.runs = append(m.runs, r)
	if len(r.Only) == 0 {
		d := m.day(r.Start)
		d.Refreshes++
		if r.Failed() {
			d.RefreshFailures++
		}
	}
	m.prune()
}

// Photo outcomes, for CountPhoto.
const (
	PhotoDownloaded = "downloaded"
	PhotoGone       = "gone"
	PhotoFailed     = "failed"
	PhotoLogo       = "logo"
)

// CountPhoto counts one photo download by its outcome.
func (m *Monitor) CountPhoto(outcome string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.day(m.now())
	switch outcome {
	case PhotoDownloaded:
		d.PhotoDownloads++
	case PhotoGone:
		d.PhotoGone++
	case PhotoFailed:
		d.PhotoFailures++
	case PhotoLogo:
		d.PhotoLogos++
	}
}

// CountUsage counts one anonymous usage report: "reports", each "field=value", and the 10
// minutes it arrived in, Zurich time ("at=11:30" for 11:30 to 11:40). A browser reports on
// its first visit of the day, so the times show when people first open the site. Like the
// fields, the time is counted on its own.
func (m *Monitor) CountUsage(fields map[string]string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	d := m.day(now)
	if d.Usage == nil {
		d.Usage = map[string]int{}
	}
	d.Usage["reports"]++
	d.Usage["at="+now.In(m.zone).Truncate(10*time.Minute).Format("15:04")]++
	for field, value := range fields {
		d.Usage[field+"="+value]++
	}
}

// prune forgets days, runs and minutes past their keeping time. m.mu must be held.
func (m *Monitor) prune() {
	now := m.now()
	oldest := now.In(m.zone).AddDate(0, 0, -KeepDays).Format(time.DateOnly)
	for date := range m.days {
		if date < oldest {
			delete(m.days, date)
		}
	}
	keep := 0
	for keep < len(m.runs) && now.Sub(m.runs[keep].Start) > keepRuns {
		keep++
	}
	keep = max(keep, len(m.runs)-maxRuns)
	m.runs = append([]Run(nil), m.runs[keep:]...)
	cutoff := now.Unix() - MinuteSlots*60
	for i := range m.minutes {
		if m.minutes[i].At != 0 && m.minutes[i].At <= cutoff {
			m.minutes[i] = Minute{}
		}
	}
}

// Run samples the server every minute and saves the data every saveEvery, until ctx is
// cancelled. It then saves once more.
func (m *Monitor) Run(ctx context.Context) {
	sample := time.NewTicker(time.Minute)
	defer sample.Stop()
	save := time.NewTicker(saveEvery)
	defer save.Stop()
	for {
		select {
		case <-ctx.Done():
			m.Sample()
			m.saveAndLog()
			return
		case <-sample.C:
			m.Sample()
		case <-save.C:
			m.saveAndLog()
		}
	}
}

func (m *Monitor) saveAndLog() {
	if err := m.Save(); err != nil && m.Log != nil {
		m.Log.Error("saving monitor data failed", "err", err)
	}
	if m.LogFiles != nil {
		if err := m.LogFiles.Prune(); err != nil && m.Log != nil {
			m.Log.Error("deleting old log files failed", "err", err)
		}
	}
}

// Save writes the data to its file, by way of a temporary file, so a crash never leaves a
// half-written one.
func (m *Monitor) Save() error {
	m.mu.Lock()
	m.prune()
	data := fileData{Version: fileVersion, Days: m.days, Runs: m.runs, LastError: m.lastError, Acked: m.acked}
	for _, b := range m.ordered() {
		data.Minutes = append(data.Minutes, b)
	}
	raw, err := json.Marshal(data)
	m.mu.Unlock()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.path), 0o755); err != nil {
		return err
	}
	tmp := m.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, m.path)
}

// ordered returns the used minute buckets, oldest first. m.mu must be held.
func (m *Monitor) ordered() []Minute {
	now := m.now().Unix() / 60 * 60
	var out []Minute
	for at := now - (MinuteSlots-1)*60; at <= now; at += 60 {
		if b := m.minutes[slot(at)]; b.At == at {
			out = append(out, b)
		}
	}
	return out
}

// Snapshot is a copy of everything kept, for the admin page.
type Snapshot struct {
	Now     time.Time
	Started time.Time
	Minutes []Minute       // the last 7 days, oldest first, without empty minutes
	Days    map[string]Day // by date
	Runs    []Run          // oldest first

	LastError time.Time // the latest response with status 5xx
	Acked     time.Time // up to when warnings and errors are acknowledged
}

// Snapshot returns a copy of the data.
func (m *Monitor) Snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := Snapshot{Now: m.now(), Started: m.started, Minutes: m.ordered(), Days: map[string]Day{}, Runs: append([]Run(nil), m.runs...), LastError: m.lastError, Acked: m.acked}
	for date, d := range m.days {
		c := *d
		if d.Usage != nil {
			c.Usage = make(map[string]int, len(d.Usage))
			for k, v := range d.Usage {
				c.Usage[k] = v
			}
		}
		s.Days[date] = c
	}
	return s
}
