// Package stats receives the anonymous usage reports the page sends, once a day per browser
// unless the visitor turned them off (see sendStats in app.js), and counts them.
//
// A report says only which features are on, never their contents: whether allergens are
// hidden, not which ones; how many dishes are starred (in ranges), not which. It carries no identifier, and
// nothing about the request (address, headers) is kept but the 10 minutes it arrived in. Each
// field, and that time, is counted on its own into the day's totals (monitor.CountUsage),
// never in combination with the others, so no one's set of answers can be pieced together
// again.
package stats

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"
)

// Version is the report format this code reads ("v").
const Version = 1

// Fields lists every field of a report with the values it may have. A report must have
// exactly these fields.
var Fields = map[string][]string{
	"app":        yesNo,                            // opened from the home screen
	"lang":       {"en", "de"},                     // the page's language
	"theme":      {"system", "light", "dark"},      // the theme setting
	"price":      {"student", "staff", "external"}, // the price group
	"diet":       {"all", "vegetarian", "vegan"},   // the diet filter
	"allergens":  yesNo,                            // hides dishes with some allergens
	"campuses":   yesNo,                            // shows only some campuses
	"favourites": amount,                           // how many canteens are starred
	"stars":      amount,                           // how many dishes are starred
	"near":       yesNo,                            // nearest first
	"open":       yesNo,                            // open now only
	"budget":     yesNo,                            // has a budget limit
	"search":     yesNo,                            // the search bar is on
	"openAll":    yesNo,                            // expanded dishes
	"noFooter":   yesNo,                            // footer removed
}

var (
	yesNo = []string{"yes", "no"}
	// amount is a count in ranges, so that a rare exact number can't stand for one person.
	amount = []string{"0", "1", "2", "3-5", "6-10", "11+"}
)

const (
	maxBody = 1 << 10 // a report is about 250 bytes
	// The rate limit, for all reports together: a burst of burst, then perSecond. Real
	// reports come once a day per browser; this only caps how fast made-up ones can inflate
	// the counts.
	burst     = 30
	perSecond = 2.0
)

// Handler serves POST /api/stats.
type Handler struct {
	Count func(fields map[string]string) // counts a valid report (monitor.CountUsage)

	now    func() time.Time
	mu     sync.Mutex
	tokens float64
	last   time.Time
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// Only the site's own pages send reports. Browsers say where a request comes from;
	// anything else can send it anyway, which the rate limit caps.
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		http.Error(w, "reports only from the site itself", http.StatusForbidden)
		return
	}
	if !h.allow() {
		http.Error(w, "too many reports", http.StatusTooManyRequests)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(raw) > maxBody {
		http.Error(w, "report too large", http.StatusRequestEntityTooLarge)
		return
	}
	fields, ok := parse(raw)
	if !ok {
		http.Error(w, "not a valid report", http.StatusBadRequest)
		return
	}
	h.Count(fields)
	w.WriteHeader(http.StatusNoContent)
}

// parse checks a report and returns its fields, or false if it isn't exactly a report of
// this version.
func parse(raw []byte) (map[string]string, bool) {
	var report map[string]json.RawMessage
	if json.Unmarshal(raw, &report) != nil {
		return nil, false
	}
	var v int
	if json.Unmarshal(report["v"], &v) != nil || v != Version {
		return nil, false
	}
	if len(report) != len(Fields)+1 {
		return nil, false
	}
	fields := make(map[string]string, len(Fields))
	for name, allowed := range Fields {
		var value string
		if json.Unmarshal(report[name], &value) != nil || !slices.Contains(allowed, value) {
			return nil, false
		}
		fields[name] = value
	}
	return fields, true
}

// allow takes a token from the rate limit's bucket, if there is one.
func (h *Handler) allow() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	if h.now != nil {
		now = h.now()
	}
	if h.last.IsZero() {
		h.tokens = burst
	} else {
		h.tokens = min(burst, h.tokens+now.Sub(h.last).Seconds()*perSecond)
	}
	h.last = now
	if h.tokens < 1 {
		return false
	}
	h.tokens--
	return true
}
