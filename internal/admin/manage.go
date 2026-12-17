package admin

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"mensaplan/internal/monitor"
)

// This file is what the page's buttons do. Most are in its third part, Manage: buttons that
// fetch menus and photos again now instead of at the next refresh. They POST to /admin/refresh and /admin/photos, which start
// the work and answer at once; admin.js then asks /admin/manage.json until it is done. The one
// under Status acknowledges the warnings and errors (/admin/ack).

// Fetcher starts refreshes of the menus (refresh.Refresher).
type Fetcher interface {
	// Fetch starts a refresh of everything, or of only the given targets (see
	// monitor.Run.Only). It fails while another is running.
	Fetch(only []string) error
	// Busy reports whether a refresh is running.
	Busy() bool
}

// target is what can be fetched on its own: ETH, or a canteen on FOOD2050 with its lunch and
// dinner (its week is replaced only when both loaded).
type target struct {
	ID, Name string
	Status   string // the class of the status dot: "open" (ok), "warn", "closed" (failed), "" (never fetched)
	Text     string // how its latest fetch went
	When     string
	Failed   bool
}

// targets lists everything that can be fetched, with how its latest fetch went.
func (p *Page) targets(snap monitor.Snapshot, now time.Time) []target {
	latest := func(t target, result func(monitor.Run) (status, text string)) target {
		t.Text = "not fetched yet"
		for _, r := range slices.Backward(snap.Runs) {
			if !r.Includes(t.ID) {
				continue
			}
			if status, text := result(r); status != "" {
				t.Status, t.Text, t.When, t.Failed = status, text, when(r.Start.In(p.Zone), now), status == "closed"
				break
			}
		}
		return t
	}
	out := []target{latest(target{ID: monitor.TargetETH, Name: "ETH (all canteens)"}, func(r monitor.Run) (string, string) {
		if r.ETH != "" {
			return "closed", "failed: " + r.ETH
		}
		return "open", "ok"
	})}
	for _, c := range p.Catalog.Canteens {
		if len(c.Food2050) == 0 {
			continue
		}
		out = append(out, latest(target{ID: c.ID, Name: c.Name}, func(r monitor.Run) (status, text string) {
			if r.Food2050 != "" {
				return "closed", "failed: FOOD2050: " + r.Food2050
			}
			var empty []string
			for _, pg := range r.Pages {
				if pg.Canteen != c.ID {
					continue
				}
				switch pg.Result {
				case monitor.PageFailed:
					return "closed", "failed: " + pg.Err
				case monitor.PageEmpty:
					empty = append(empty, pg.Meal)
				}
				status, text = "open", "ok"
			}
			if len(empty) > 0 {
				status, text = "warn", "no dishes for "+strings.Join(empty, " and ")+" in any week"
			}
			return status, text
		}))
	}
	return out
}

// failing picks the targets whose latest fetch failed.
func failing(targets []target) []target {
	var out []target
	for _, t := range targets {
		if t.Failed {
			out = append(out, t)
		}
	}
	return out
}

// act answers the buttons. The login (Access) has been checked; in addition, the request must
// come from this page: another website could otherwise send it with the operator's login.
func (p *Page) act(w http.ResponseWriter, r *http.Request) {
	if err := http.NewCrossOriginProtection().Check(r); err != nil {
		p.Log.Warn("admin action refused", "path", r.URL.Path, "err", err)
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<10)
	switch r.URL.Path {
	case "/admin/refresh":
		p.startRefresh(w, r.FormValue("target"))
	case "/admin/photos":
		p.retryPhotos(w, r.FormValue("target"))
	case "/admin/ack":
		p.acknowledge(w, r.FormValue("target"))
	default:
		http.NotFound(w, r)
	}
}

// acknowledge marks the warnings and errors up to the given time (Unix nanoseconds) as seen: when
// the page that the button is on was made, so what happened since still calls for a look.
func (p *Page) acknowledge(w http.ResponseWriter, until string) {
	at, err := strconv.ParseInt(until, 10, 64)
	if err != nil {
		http.Error(w, "no such time", http.StatusBadRequest)
		return
	}
	p.Monitor.Acknowledge(time.Unix(0, at))
	w.WriteHeader(http.StatusNoContent)
}

// startRefresh fetches one target, "failed" (all whose latest fetch failed) or "all".
func (p *Page) startRefresh(w http.ResponseWriter, what string) {
	if p.Fetcher == nil {
		http.Error(w, "no refreshes here", http.StatusNotFound)
		return
	}
	if p.Fetcher.Busy() {
		http.Error(w, "a refresh is running already", http.StatusConflict)
		return
	}
	snap := p.Monitor.Snapshot()
	targets := p.targets(snap, snap.Now.In(p.Zone))
	var only []string
	cost := 1
	switch what {
	case "all":
		cost = len(targets)
	case "failed":
		for _, t := range failing(targets) {
			only = append(only, t.ID)
		}
		cost = len(only)
		if len(only) == 0 {
			http.Error(w, "nothing is failing", http.StatusConflict)
			return
		}
	default:
		if !slices.ContainsFunc(targets, func(t target) bool { return t.ID == what }) {
			http.Error(w, "no such source", http.StatusBadRequest)
			return
		}
		only = []string{what}
	}
	if !p.allow(w, cost) {
		return
	}
	if err := p.Fetcher.Fetch(only); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// allow takes n from the limit on fetches, or answers that it is too many.
func (p *Page) allow(w http.ResponseWriter, n int) bool {
	wait := p.fetches.take(n, time.Now())
	if wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		http.Error(w, "too many fetches in a short time, try again in "+duration(wait+time.Second), http.StatusTooManyRequests)
	}
	return wait == 0
}

// retryPhotos downloads one failing photo again, by its key, or "all" of them.
func (p *Page) retryPhotos(w http.ResponseWriter, what string) {
	var keys []string
	for _, f := range p.Photos.Status().Failures {
		if what == "all" || what == f.Key {
			keys = append(keys, f.Key)
		}
	}
	if len(keys) == 0 {
		http.Error(w, "not a failing photo", http.StatusConflict)
		return
	}
	// The photo handler downloads a few at a time, and logs what fails. The next ones can be
	// asked for once these are done.
	if !p.retrying.CompareAndSwap(0, int32(len(keys))) {
		http.Error(w, "photos are being fetched already", http.StatusConflict)
		return
	}
	if !p.allow(w, len(keys)) {
		p.retrying.Store(0)
		return
	}
	for _, key := range keys {
		go func() {
			defer p.retrying.Add(-1)
			_ = p.Photos.Retry(key)
		}()
	}
	p.Log.Info("retrying photos", "photos", len(keys))
	w.WriteHeader(http.StatusAccepted)
}

// progress is /admin/manage.json: what is running now.
type progress struct {
	Refresh bool `json:"refresh"`
	Photos  bool `json:"photos"`
}

func (p *Page) progress(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(progress{Refresh: p.Fetcher != nil && p.Fetcher.Busy(), Photos: p.retrying.Load() > 0})
}
