package admin

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mensaplan/internal/catalog"
	"mensaplan/internal/menu"
	"mensaplan/internal/monitor"
	"mensaplan/internal/photos"
	"mensaplan/internal/stats"
)

// keyServer serves a JSON Web Key Set like Cloudflare's /cdn-cgi/access/certs, and counts the
// requests for it.
type keyServer struct {
	keys    map[string]*rsa.PrivateKey
	fetched atomic.Int32
}

func (s *keyServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.fetched.Add(1)
	var set struct {
		Keys []map[string]string `json:"keys"`
	}
	for kid, k := range s.keys {
		set.Keys = append(set.Keys, map[string]string{
			"kid": kid, "kty": "RSA", "alg": "RS256",
			"n": base64.RawURLEncoding.EncodeToString(k.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(k.E)).Bytes()),
		})
	}
	_ = json.NewEncoder(w).Encode(set)
}

func sign(t *testing.T, key *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": kid, "typ": "JWT"})
	payload, _ := json.Marshal(claims)
	signed := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
	digest := sha256.Sum256([]byte(signed))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return signed + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestAccess(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	keys := &keyServer{keys: map[string]*rsa.PrivateKey{"k1": key}}
	server := httptest.NewServer(keys)
	defer server.Close()

	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	a := &Access{TeamDomain: server.URL, AUD: "app-aud", HTTP: server.Client(), now: func() time.Time { return now }}
	valid := map[string]any{"aud": []string{"app-aud"}, "iss": server.URL, "exp": now.Add(time.Hour).Unix(), "nbf": now.Add(-time.Minute).Unix(), "email": "me@example.com"}
	with := func(changes map[string]any) map[string]any {
		c := map[string]any{}
		for k, v := range valid {
			c[k] = v
		}
		for k, v := range changes {
			c[k] = v
		}
		return c
	}
	check := func(token string) (string, error) {
		r := httptest.NewRequest(http.MethodGet, "/admin", nil)
		if token != "" {
			r.Header.Set("Cf-Access-Jwt-Assertion", token)
		}
		return a.Check(r)
	}

	if email, err := check(sign(t, key, "k1", valid)); err != nil || email != "me@example.com" {
		t.Fatalf("valid token: %q, %v", email, err)
	}
	if email, err := check(sign(t, key, "k1", with(map[string]any{"aud": "app-aud"}))); err != nil || email == "" {
		t.Errorf("aud as a single string: %v", err)
	}
	for name, token := range map[string]string{
		"no token":           "",
		"not a JWT":          "abc",
		"other application":  sign(t, key, "k1", with(map[string]any{"aud": []string{"other"}})),
		"other team":         sign(t, key, "k1", with(map[string]any{"iss": "https://evil.cloudflareaccess.com"})),
		"expired":            sign(t, key, "k1", with(map[string]any{"exp": now.Add(-2 * time.Minute).Unix()})),
		"no expiry":          sign(t, key, "k1", with(map[string]any{"exp": 0})),
		"not valid yet":      sign(t, key, "k1", with(map[string]any{"nbf": now.Add(5 * time.Minute).Unix()})),
		"signed by another":  sign(t, other, "k1", valid),
		"unknown key":        sign(t, other, "k2", valid),
		"signature replaced": strings.Join(append(strings.Split(sign(t, key, "k1", valid), ".")[:2], "AAAA"), "."),
	} {
		if _, err := check(token); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// "alg": "none" must never pass, whatever the signature.
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","kid":"k1"}`))
	payload, _ := json.Marshal(valid)
	if _, err := check(header + "." + base64.RawURLEncoding.EncodeToString(payload) + "."); err == nil {
		t.Error(`alg "none": accepted`)
	}

	// An unknown key ID fetches the keys again, at most once a minute: Cloudflare rotated them.
	fetched := keys.fetched.Load()
	newKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	keys.keys["k3"] = newKey
	if _, err := check(sign(t, newKey, "k3", valid)); err == nil {
		t.Error("the new key was used before a minute passed")
	}
	if n := keys.fetched.Load() - fetched; n != 0 {
		t.Errorf("keys fetched %d more times within a minute, want 0", n)
	}
	now = now.Add(2 * time.Minute)
	if _, err := check(sign(t, newKey, "k3", with(map[string]any{"exp": now.Add(time.Hour).Unix()}))); err != nil {
		t.Errorf("token with the new key: %v", err)
	}
	if n := keys.fetched.Load() - fetched; n != 1 {
		t.Errorf("keys fetched %d more times, want 1", n)
	}
}

func TestNewAccess(t *testing.T) {
	for _, team := range []string{"myteam", "myteam.cloudflareaccess.com", "https://myteam.cloudflareaccess.com/"} {
		if got := NewAccess(team, "aud", nil).TeamDomain; got != "https://myteam.cloudflareaccess.com" {
			t.Errorf("NewAccess(%q): team domain %q", team, got)
		}
	}
}

func TestPage(t *testing.T) {
	zone, _ := time.LoadLocation("Europe/Zurich")
	dir := t.TempDir()
	mon, err := monitor.Open(filepath.Join(dir, "monitor.json"), zone)
	if err != nil {
		t.Fatal(err)
	}
	store, err := menu.Open(filepath.Join(dir, "menus.json"))
	if err != nil {
		t.Fatal(err)
	}
	cat := &catalog.Catalog{Canteens: []catalog.Canteen{
		{ID: "irchel", Name: "Mensa Irchel", Food2050: []catalog.Food2050Page{{URL: "https://app.food2050.ch/x", Meal: "lunch"}}},
	}}
	mon.RecordRun(monitor.Run{Start: time.Now().Add(-time.Hour), Took: 3 * time.Second,
		Pages: []monitor.Page{{Canteen: "irchel", Meal: "lunch", Result: monitor.PageFailed, Err: "week 2026-12-21: 503 <Service Unavailable>"}}})
	h := mon.Middleware(http.NotFoundHandler())
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	mon.Sample()
	mon.CountUsage(map[string]string{"diet": "vegan", "allergens": "yes", "app": "no"})

	p := &Page{Monitor: mon, Photos: &photos.Handler{Dir: dir, Lookup: store.PhotoURL}, Store: store, Catalog: cat,
		Zone: zone, Release: "1.2.3", StaticVersion: "abc123", StaleAfter: 6 * time.Hour, Log: slog.New(slog.DiscardHandler)}
	// One page: health first, then usage. Health is marked: the sources are stale and the
	// last refresh failed.
	for _, path := range []string{"/admin"} {
		w := httptest.NewRecorder()
		p.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		body := w.Body.String()
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status %d", path, w.Code)
		}
		for _, want := range []string{"Version 1.2.3", "/static/app.css?v=abc123", "Mensa Irchel · lunch", "503 &lt;Service Unavailable&gt;",
			"stale: last refresh", `data-chart="cpu"`, "00:00–24:00: 0 reports", "<td>vegan</td><td class=\"num\">0%</td>", `data-chart="browsers"`,
			`href="#health">Health<span class="dot critical"`, "something needs a look"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: page lacks %q", path, want)
			}
		}
		if h, u := strings.Index(body, `id="part-health"`), strings.Index(body, `id="part-usage"`); h < 0 || u < h {
			t.Errorf("%s: health at %d, usage at %d", path, h, u)
		}
		// Every link in the sidebar leads somewhere on the page.
		for _, m := range regexp.MustCompile(`<a (?:class="side-part" )?href="#([a-z-]+)"`).FindAllStringSubmatch(body, -1) {
			if !strings.Contains(body, `id="`+m[1]+`"`) {
				t.Errorf("%s: the sidebar links to #%s, which isn't there", path, m[1])
			}
		}
		if strings.Contains(body, "<Service") {
			t.Errorf("%s: an error text is not escaped", path)
		}
		if w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Header().Get("X-Robots-Tag"), "noindex") {
			t.Errorf("%s: headers %v", path, w.Header())
		}
	}
	for path, kind := range map[string]string{"/admin/admin.css": "text/css", "/admin/admin.js": "text/javascript", "/admin/data.json": "application/json"} {
		w := httptest.NewRecorder()
		p.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), kind) {
			t.Errorf("%s: %d %s", path, w.Code, w.Header().Get("Content-Type"))
		}
	}

	// The charts' data: a value for every kept minute and day, null where nothing was
	// measured, and the minute just measured at the end.
	w := httptest.NewRecorder()
	p.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/data.json", nil))
	var data chartData
	if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	m := data.Minutes
	if len(m.Requests) != monitor.MinuteSlots || len(m.Memory) != monitor.MinuteSlots {
		t.Fatalf("%d minutes", len(m.Requests))
	}
	last := monitor.MinuteSlots - 1
	if m.Requests[last] == nil || *m.Requests[last] != 1 || m.Memory[last] == nil || *m.Memory[last] <= 0 || m.Requests[0] != nil {
		t.Errorf("minutes: first %v, last %v (memory %v)", m.Requests[0], m.Requests[last], m.Memory[last])
	}
	u := data.Usage
	if last := len(u.Browsers) - 1; u.Browsers[last] == nil || *u.Browsers[last] != 1 || u.Requests[last] == nil || *u.Requests[last] != 1 {
		t.Errorf("usage now: %v browsers, %v requests", u.Browsers[last], u.Requests[last])
	}
	// Each row of the usage table has its reports per day, ending with today's report.
	f := data.Features
	if len(f.Reports) != monitor.KeepDays || f.Reports[monitor.KeepDays-1] == nil || *f.Reports[monitor.KeepDays-1] != 1 {
		t.Errorf("features: %d days, today %v", len(f.Reports), f.Reports[len(f.Reports)-1])
	}
	page := httptest.NewRecorder()
	p.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/admin", nil))
	rows := regexp.MustCompile(`data-key="([^"]+)"`).FindAllStringSubmatch(page.Body.String(), -1)
	shown := map[string]bool{}
	for _, m := range rows {
		field, _, _ := strings.Cut(html.UnescapeString(m[1]), "=")
		shown[field] = true
		if c := f.Counts[html.UnescapeString(m[1])]; len(c) != monitor.KeepDays || c[monitor.KeepDays-1] == nil {
			t.Errorf("no reports per day for the row %s", m[1])
		}
	}
	for field := range stats.Fields {
		if !shown[field] {
			t.Errorf("the usage table has no row for %q: add it to usageFields", field)
		}
	}
	at := time.Now().In(zone)
	if c := data.Clock.Reports; len(c) != 144 || c[(at.Hour()*60+at.Minute())/10] != 1 {
		t.Errorf("reports by time of day: %v", c)
	}
	if m.Start+int64(last)*60 > data.Now || data.Now-(m.Start+int64(last)*60) >= 60 {
		t.Errorf("the last minute starts at %d, now is %d", m.Start+int64(last)*60, data.Now)
	}

	// With Access configured, a request without a valid token gets nothing.
	p.Access = &Access{TeamDomain: "https://team.cloudflareaccess.com", AUD: "aud", now: time.Now}
	for _, path := range []string{"/admin", "/admin/admin.css", "/admin/data.json"} {
		w := httptest.NewRecorder()
		p.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "Irchel") {
			t.Errorf("%s without a token: status %d", path, w.Code)
		}
	}
}

func TestRuns(t *testing.T) {
	start := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	p := &Page{Zone: time.UTC, Catalog: &catalog.Catalog{Canteens: []catalog.Canteen{
		{ID: "a", Name: "A", Food2050: []catalog.Food2050Page{{Meal: "lunch"}, {Meal: "dinner"}}},
		{ID: "eth", Name: "An ETH canteen"},
		{ID: "b", Name: "B", Food2050: []catalog.Food2050Page{{Meal: "lunch"}}},
	}}}
	var snap monitor.Snapshot
	if v := p.runs(snap, 1); len(v.Rows) != 0 || v.Page != 1 || v.Pages != 1 || v.Newer != 0 || v.Older != 0 {
		t.Errorf("without refreshes: %+v", v)
	}
	for i := range 2*runsPerPage + 1 {
		snap.Runs = append(snap.Runs, monitor.Run{Start: start.Add(time.Duration(i) * time.Minute)})
	}
	for _, c := range []struct {
		ask, page, newer, older, rows int
		first                         string
	}{
		{0, 1, 0, 2, 20, "Mon 14.12. 00:40"},
		{1, 1, 0, 2, 20, "Mon 14.12. 00:40"},
		{2, 2, 1, 3, 20, "Mon 14.12. 00:20"},
		{3, 3, 2, 0, 1, "Mon 14.12. 00:00"},
		{99, 3, 2, 0, 1, "Mon 14.12. 00:00"},
		{-1, 1, 0, 2, 20, "Mon 14.12. 00:40"},
	} {
		v := p.runs(snap, c.ask)
		if v.Page != c.page || v.Pages != 3 || v.Newer != c.newer || v.Older != c.older || len(v.Rows) != c.rows || v.Rows[0].Start != c.first {
			t.Errorf("page %d: page %d of %d, newer %d, older %d, %d rows from %s", c.ask, v.Page, v.Pages, v.Newer, v.Older, len(v.Rows), v.Rows[0].Start)
		}
	}
	// Exactly full pages: no empty one after them.
	snap.Runs = snap.Runs[:2*runsPerPage]
	if v := p.runs(snap, 2); v.Pages != 2 || v.Older != 0 || len(v.Rows) != runsPerPage {
		t.Errorf("two full pages: %d pages, older %d, %d rows", v.Pages, v.Older, len(v.Rows))
	}

	var got []string
	for _, c := range p.cells(monitor.Run{ETH: "timeout", Pages: []monitor.Page{
		{Canteen: "b", Meal: "lunch", Result: monitor.PageEmpty}, {Canteen: "a", Meal: "lunch", Result: monitor.PageOK},
	}}) {
		got = append(got, c.Name+" = "+c.Text)
	}
	want := "ETH (all canteens) = failed: timeout, A · lunch = ok, A · dinner = not in this refresh, B · lunch = no dishes in any week"
	if strings.Join(got, ", ") != want {
		t.Errorf("cells: %s", strings.Join(got, ", "))
	}
}

func TestUsageChange(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	day := func(back int) string { return now.AddDate(0, 0, -back).Format(time.DateOnly) }
	snap := monitor.Snapshot{Days: map[string]monitor.Day{
		day(0): {Usage: map[string]int{"reports": 1000, "diet=vegan": 1000}}, // today: not over
		day(1): {Usage: map[string]int{"reports": 112, "diet=vegan": 28}},    // yesterday: 25% vegan
		day(2): {Usage: map[string]int{"reports": 100, "diet=vegan": 20}},    // the day before: 20%
		day(3): {Usage: map[string]int{"reports": 1000, "diet=vegan": 1000}}, // too old
	}}
	v := (&Page{}).usage(snap, now)
	if v.Yesterday != 112 || v.YesterdayChange != (change{"+12%", "up"}) || v.Date != "Sun 13.12." {
		t.Errorf("yesterday, %s: %d reports, change %+v", v.Date, v.Yesterday, v.YesterdayChange)
	}
	for _, row := range v.Shares {
		if row.Value == "vegan" && (row.Count != 28 || row.Percent != "25%" || row.Change != "+5 pts") {
			t.Errorf("vegan: %+v", row)
		}
		if row.Value == "vegetarian" && row.Change != "±0 pts" {
			t.Errorf("vegetarian: %+v", row)
		}
	}
	// The last 24 hours against the 24 before, by report time (now is 12:00): 11:00 today
	// and 13:00 yesterday are in the last 24 hours, 10:00 yesterday in the 24 before.
	at := func(back int, hm string, n int) {
		d := snap.Days[day(back)]
		if d.Usage == nil {
			d.Usage = map[string]int{}
		}
		d.Usage["at="+hm] += n
		snap.Days[day(back)] = d
	}
	at(0, "11:00", 30)
	at(1, "13:00", 25)
	at(1, "10:00", 50)
	if v := (&Page{}).usage(snap, now); v.Day != 55 || v.DayChange != (change{"+10%", "up"}) {
		t.Errorf("last 24 h: %d, change %+v", v.Day, v.DayChange)
	}
	if signed(-4) != "−4" {
		t.Errorf("signed(-4) = %q", signed(-4))
	}
	if c := changed(96, 100); c != (change{"−4%", "down"}) {
		t.Errorf("a fall: %+v", c)
	}
	if c := changed(100, 100); c != (change{"±0%", ""}) {
		t.Errorf("no change: %+v", c)
	}
	// Without reports the day before, there's nothing to compare with.
	delete(snap.Days, day(2))
	if v := (&Page{}).usage(snap, now); v.YesterdayChange != (change{}) || v.Shares[0].Change != "" {
		t.Errorf("change without a day before: %+v, %q", v.YesterdayChange, v.Shares[0].Change)
	}
	// A yesterday without reports still lists every feature, for the chart beside the table.
	delete(snap.Days, day(1))
	if v := (&Page{}).usage(snap, now); v.Yesterday != 0 || len(v.Shares) == 0 || v.Shares[0].Percent != "0%" {
		t.Errorf("without reports yesterday: %+v", v)
	}
}

// fakeFetcher notes what it is asked to fetch.
type fakeFetcher struct {
	asked [][]string
	busy  bool
}

func (f *fakeFetcher) Fetch(only []string) error {
	if f.busy {
		return errors.New("busy")
	}
	f.asked = append(f.asked, only)
	return nil
}
func (f *fakeFetcher) Busy() bool { return f.busy }

func TestManage(t *testing.T) {
	mon, err := monitor.Open(filepath.Join(t.TempDir(), "monitor.json"), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	store, err := menu.Open(filepath.Join(t.TempDir(), "menus.json"))
	if err != nil {
		t.Fatal(err)
	}
	two := []catalog.Food2050Page{{Meal: "lunch"}, {Meal: "dinner"}}
	cat := &catalog.Catalog{Canteens: []catalog.Canteen{{ID: "a", Name: "A", Food2050: two}, {ID: "eth-one", Name: "An ETH canteen", ETH: 9},
		{ID: "b", Name: "B", Food2050: two}, {ID: "new", Name: "New", Food2050: two}}}
	pages := func(canteen, lunch, dinner string) []monitor.Page {
		return []monitor.Page{{Canteen: canteen, Meal: "lunch", Result: lunch, Err: "why"}, {Canteen: canteen, Meal: "dinner", Result: dinner, Err: "why"}}
	}
	ago := func(minutes int) time.Time { return time.Now().Add(-time.Duration(minutes) * time.Minute) }
	mon.RecordRun(monitor.Run{Start: ago(30), ETH: "timeout", Pages: append(pages("a", monitor.PageFailed, monitor.PageFailed), pages("b", monitor.PageOK, monitor.PageEmpty)...)})
	fetcher := &fakeFetcher{}
	p := &Page{Monitor: mon, Photos: &photos.Handler{Dir: t.TempDir(), Lookup: store.PhotoURL}, Store: store, Catalog: cat, Zone: time.UTC,
		StaleAfter: time.Hour, Fetcher: fetcher, Log: slog.New(slog.DiscardHandler)}
	now := func() string {
		snap := mon.Snapshot()
		var out []string
		for _, t := range p.targets(snap, snap.Now) {
			out = append(out, t.ID+"="+t.Text)
		}
		return strings.Join(out, "; ")
	}
	if got, want := now(), "eth=failed: timeout; a=failed: why; b=no dishes for dinner in any week; new=not fetched yet"; got != want {
		t.Errorf("targets: %s, want %s", got, want)
	}

	post := func(path, target string, header ...string) int {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader("target="+target))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if len(header) == 2 {
			r.Header.Set(header[0], header[1])
		}
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		return w.Code
	}
	for _, target := range []string{"a", "failed", "all"} {
		if code := post("/admin/refresh", target, "Sec-Fetch-Site", "same-origin"); code != http.StatusAccepted {
			t.Errorf("refresh %s: status %d", target, code)
		}
	}
	if got := fmt.Sprint(fetcher.asked); got != "[[a] [eth a] []]" {
		t.Errorf("fetched %s", got)
	}
	// Another website can't press the buttons with the operator's login.
	for _, h := range [][]string{{"Sec-Fetch-Site", "cross-site"}, {"Sec-Fetch-Site", "same-site"}, {"Origin", "https://evil.example"}} {
		if code := post("/admin/refresh", "all", h...); code != http.StatusForbidden {
			t.Errorf("%v: status %d, want 403", h, code)
		}
	}
	if code := post("/admin/photos", "all"); code != http.StatusConflict {
		t.Errorf("photos, none failing: status %d", code)
	}
	if code := post("/admin/other", "all"); code != http.StatusNotFound {
		t.Errorf("an unknown action: status %d", code)
	}

	// What was fetched again since the last refresh of everything isn't failing any more, and
	// the part of the history it has is marked.
	tile := func() tile {
		v := p.view(1)
		for _, t := range v.Tiles {
			if t.Label == "Last refresh" {
				return t
			}
		}
		return tile{}
	}
	if got := tile(); got.Status != "critical" || !strings.HasPrefix(got.Note, "2 failing") || !strings.HasPrefix(got.Value, "30 min") {
		t.Errorf("last refresh: %+v", got)
	}
	mon.RecordRun(monitor.Run{Start: ago(5), Manual: true, Only: []string{"eth"}})
	mon.RecordRun(monitor.Run{Start: ago(4), Manual: true, Only: []string{"a"}, Pages: pages("a", monitor.PageOK, monitor.PageOK)})
	if got, want := now(), "eth=ok; a=ok; b=no dishes for dinner in any week; new=not fetched yet"; got != want {
		t.Errorf("targets after fetching: %s, want %s", got, want)
	}
	if got := tile(); got.Status != "good" || !strings.HasPrefix(got.Value, "30 min") {
		t.Errorf("last refresh after fetching: %+v", got)
	}
	if rows := p.view(1).Runs.Rows; !rows[0].Manual || rows[0].ETH != "–" || rows[0].Cells[0].Class != "none" || rows[0].Cells[1].Class != "good" || rows[2].Manual {
		t.Errorf("history: %+v", rows)
	}
	if code := post("/admin/refresh", "failed"); code != http.StatusConflict {
		t.Errorf("refresh failed, with nothing failing: status %d", code)
	}

	fetcher.busy = true
	if code := post("/admin/refresh", "a"); code != http.StatusConflict {
		t.Errorf("while busy: status %d", code)
	}
	w := httptest.NewRecorder()
	p.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/manage.json", nil))
	if got := strings.TrimSpace(w.Body.String()); got != `{"refresh":true,"photos":false}` {
		t.Errorf("manage.json: %s", got)
	}

	// Without a login, nothing happens.
	fetcher.busy, fetcher.asked = false, nil
	p.Access = &Access{TeamDomain: "https://team.cloudflareaccess.com", AUD: "aud", now: time.Now}
	if code := post("/admin/refresh", "all"); code != http.StatusForbidden || len(fetcher.asked) != 0 {
		t.Errorf("without a token: status %d, fetched %v", code, fetcher.asked)
	}
}

// Pressing the buttons again and again, by hand or by a script, starts only so many fetches;
// without a login it starts none, and doesn't fill the list of warnings either.
func TestFlood(t *testing.T) {
	mon, err := monitor.Open(filepath.Join(t.TempDir(), "monitor.json"), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	logs := monitor.NewLogRing(slog.NewTextHandler(io.Discard, nil))
	cat := &catalog.Catalog{}
	for i := range 19 {
		cat.Canteens = append(cat.Canteens, catalog.Canteen{ID: fmt.Sprint("c", i), Food2050: []catalog.Food2050Page{{Meal: "lunch"}}})
	}
	var mu sync.Mutex
	started := 0
	p := &Page{Monitor: mon, Photos: &photos.Handler{}, Catalog: cat, Zone: time.UTC, Log: slog.New(logs),
		Fetcher: fetchFunc(func(only []string) error {
			mu.Lock()
			defer mu.Unlock()
			if started += len(only); only == nil {
				started += 20
			}
			return nil
		})}
	flood := func(target string, n int) map[int]int {
		codes := map[int]int{}
		var wg sync.WaitGroup
		for range n {
			wg.Go(func() {
				r := httptest.NewRequest(http.MethodPost, "/admin/refresh?target="+target, nil)
				r.Header.Set("Cf-Access-Jwt-Assertion", "made.up."+strings.Repeat("x", 20000))
				w := httptest.NewRecorder()
				p.ServeHTTP(w, r)
				mu.Lock()
				codes[w.Code]++
				mu.Unlock()
			})
		}
		wg.Wait()
		return codes
	}

	p.Access = &Access{TeamDomain: "https://team.cloudflareaccess.com", AUD: "aud", now: time.Now}
	if codes := flood("all", 2000); codes[http.StatusForbidden] != 2000 || started != 0 {
		t.Errorf("without a login: %v, %d fetched", codes, started)
	}
	if n := len(logs.Entries()); n != 1 {
		t.Errorf("without a login: %d warnings, want 1", n)
	}

	p.Access = nil
	if codes := flood("nowhere", 500); codes[http.StatusBadRequest] != 500 || started != 0 {
		t.Errorf("an unknown source: %v, %d fetched", codes, started)
	}
	if codes := flood("c1", 1000); codes[http.StatusAccepted] != fetchBurst || started != fetchBurst {
		t.Errorf("one source: %v, %d fetched, want %d", codes, started, fetchBurst)
	}
	if codes := flood("all", 1000); codes[http.StatusTooManyRequests] != 1000 || started != fetchBurst {
		t.Errorf("everything, after that: %v, %d fetched", codes, started)
	}
	// With time, there can be more again, but never more than fetchBurst at once.
	now := time.Now()
	if wait := p.fetches.take(20, now.Add(210*time.Second)); wait != 0 {
		t.Errorf("everything 3.5 minutes later: wait %v", wait)
	}
	var l limiter
	if l.take(1000, now) != 0 || l.take(1, now) == 0 || l.take(60, now.Add(24*time.Hour)) != 0 || l.take(1, now.Add(24*time.Hour)) == 0 {
		t.Error("the limit doesn't fill up to fetchBurst and no further")
	}
}

type fetchFunc func(only []string) error

func (f fetchFunc) Fetch(only []string) error { return f(only) }
func (f fetchFunc) Busy() bool                { return false }

func TestLogRows(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	const down = "FOOD2050 refresh failed, keeping previous menus"
	entry := func(secondsAgo int, level slog.Level, message string, fields ...string) monitor.LogEntry {
		e := monitor.LogEntry{Time: now.Add(-time.Duration(secondsAgo) * time.Second), Level: level, Message: message, Attrs: strings.Join(fields, " ")}
		for i := 0; i < len(fields); i += 2 {
			e.Fields = append(e.Fields, monitor.Field{Key: fields[i], Value: fields[i+1]})
		}
		return e
	}
	// Newest first: a refresh whose requests each time out, with another warning among them,
	// then the refresh an hour before.
	rows := (&Page{Zone: time.UTC}).logRows([]monitor.LogEntry{
		entry(10, slog.LevelWarn, down, "canteen", "b", "week", "2026-12-21", "err", "Get x?b: context deadline exceeded"),
		entry(40, slog.LevelWarn, "something else"),
		entry(100, slog.LevelWarn, down, "canteen", "b", "week", "2026-12-14", "err", "Get x?a: context deadline exceeded"),
		entry(160, slog.LevelWarn, down, "canteen", "a", "week", "2026-12-14", "err", "Get y: context deadline exceeded"),
		entry(170, slog.LevelError, down), // another level: not the same
		entry(3600, slog.LevelWarn, down, "canteen", "a", "week", "2026-12-14", "err", "Get y: 503 Service Unavailable"),
		entry(3610, slog.LevelWarn, down, "canteen", "a", "week", "2026-12-21", "err", "Get y: EOF"),
		entry(9000, slog.LevelError, "photo download failed", "key", "k1", "err", "photo: a"),
		entry(9001, slog.LevelError, "photo download failed", "key", "k2", "err", "photo: b"),
		entry(9002, slog.LevelError, "photo download failed", "key", "k3", "err", "photo: c"),
	}, now)
	var got []string
	for _, r := range rows {
		got = append(got, fmt.Sprintf("%s %s %d %s", r.Time, r.Status, len(r.Entries), r.Summary))
	}
	want := []string{
		"11:59:50 warning 3 2 canteens, 2 weeks: context deadline exceeded",
		"11:59:20 warning 0 ",
		"11:57:10 critical 0 ",
		"11:00:00 warning 2 canteen a, 2 weeks: 503 Service Unavailable; EOF",
		"09:30:00 critical 3 3 photos: 3 different errors",
	}
	if !slices.Equal(got, want) {
		t.Errorf("lines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestWeekdays(t *testing.T) {
	zone, _ := time.LoadLocation("Europe/Zurich")
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, zone) // a Monday
	snap := monitor.Snapshot{Days: map[string]monitor.Day{}}
	if w := weekdays(snap, now); len(w) != 7 || w[0].Average != nil || w[0].Days == nil {
		t.Errorf("without statistics: %+v", w)
	}
	set := func(back, reports int) {
		snap.Days[now.AddDate(0, 0, -back).Format(time.DateOnly)] = monitor.Day{Usage: map[string]int{"reports": reports}}
	}
	set(0, 1000)  // today: not over
	set(7, 30)    // Mondays
	set(14, 41)   //
	set(28, 10)   // the last day 4 weeks back; 21 days back, the server didn't run
	set(35, 1000) // too old
	set(1, 0)     // a Sunday without a report
	w := weekdays(snap, now)
	if a := w[0].Average; a == nil || *a != 27 || len(w[0].Days) != 3 || w[0].Days[0] != (dayReports{"2026-12-07", 30}) {
		t.Errorf("Mondays: %+v", w[0])
	}
	if a := w[6].Average; a == nil || *a != 0 || len(w[6].Days) != 1 {
		t.Errorf("Sundays: %+v", w[6])
	}
	if w[1].Average != nil {
		t.Errorf("Tuesdays, without any: %+v", w[1])
	}

	// Statistics turned on 14 days back, during the day: that day and those before, with the
	// server running but no reports, don't count.
	delete(snap.Days, now.AddDate(0, 0, -35).Format(time.DateOnly))
	set(28, 0)
	if w := weekdays(snap, now); len(w[0].Days) != 1 || *w[0].Average != 30 {
		t.Errorf("Mondays after the statistics began: %+v", w[0])
	}
}

func TestWeek(t *testing.T) {
	zone, _ := time.LoadLocation("Europe/Zurich")
	wednesday := time.Date(2026, 12, 16, 12, 0, 0, 0, zone)
	snap := monitor.Snapshot{Days: map[string]monitor.Day{}}
	for i := range 12 { // 5.12. to 16.12., each day as many reports as its date
		day := wednesday.AddDate(0, 0, -i)
		snap.Days[day.Format(time.DateOnly)] = monitor.Day{Usage: map[string]int{"reports": day.Day()}}
	}
	show := func(now time.Time) string {
		var out []string
		for _, d := range week(snap, now) {
			s := "none"
			if d.Reports != nil {
				s = strconv.Itoa(*d.Reports)
			}
			if !d.Current {
				s += " old"
			}
			out = append(out, d.Date[8:]+"="+s)
		}
		return strings.Join(out, ", ")
	}
	// This week up to yesterday; from today's weekday on, last week.
	if got, want := show(wednesday), "14=14, 15=15, 09=9 old, 10=10 old, 11=11 old, 12=12 old, 13=13 old"; got != want {
		t.Errorf("on a Wednesday: %s, want %s", got, want)
	}
	if got, want := show(wednesday.AddDate(0, 0, -2)), "07=7 old, 08=8 old, 09=9 old, 10=10 old, 11=11 old, 12=12 old, 13=13 old"; got != want {
		t.Errorf("on a Monday: %s, want %s", got, want)
	}
	if got, want := show(wednesday.AddDate(0, 0, 4)), "14=14, 15=15, 16=16, 17=none, 18=none, 19=none, 13=13 old"; got != want {
		t.Errorf("on a Sunday: %s, want %s", got, want)
	}
	// The day the statistics began isn't a full one.
	for i := 2; i < 12; i++ {
		delete(snap.Days, wednesday.AddDate(0, 0, -i).Format(time.DateOnly))
	}
	if got, want := show(wednesday), "14=none, 15=none, 09=none old, 10=none old, 11=none old, 12=none old, 13=none old"; got != want {
		t.Errorf("begun yesterday: %s, want %s", got, want)
	}
}

func TestUsageData(t *testing.T) {
	zone, _ := time.LoadLocation("Europe/Zurich")
	now := time.Date(2026, 12, 14, 12, 5, 0, 0, zone)
	ten := time.Date(2026, 12, 14, 10, 30, 0, 0, zone)
	old := now.AddDate(0, 0, -20)
	var r [8]int
	r[monitor.GroupPage], r[monitor.GroupHealth] = 3, 5 // health checks don't count
	snap := monitor.Snapshot{Minutes: []monitor.Minute{{At: ten.Unix(), Requests: r}, {At: ten.Add(time.Minute).Unix(), Requests: r}}, Days: map[string]monitor.Day{
		old.Format(time.DateOnly): {Requests: 500, Usage: map[string]int{"reports": 40, "at=09:10": 40}},
		now.Format(time.DateOnly): {Requests: 6, Usage: map[string]int{"reports": 2, "at=11:00": 2}},
	}}
	u := (&Page{Zone: zone}).usageData(snap, now, now.Add(-7*24*time.Hour).Unix())
	slot := func(t time.Time) int { return int((t.Unix() - u.Start) / 600) }
	val := func(v *int) any {
		if v == nil {
			return nil
		}
		return *v
	}
	first := time.Date(2026, 9, 16, 0, 0, 0, 0, zone) // 90 days back, today included
	if u.Start != first.Unix() || len(u.Browsers) != slot(now)+1 {
		t.Fatalf("start %v, %d slots", time.Unix(u.Start, 0).In(zone), len(u.Browsers))
	}
	if fine := time.Unix(u.Start+int64(u.Fine)*600, 0).In(zone); fine != time.Date(2026, 12, 8, 0, 0, 0, 0, zone) {
		t.Errorf("10-minute values from %v, want the first midnight 7 days back", fine)
	}
	// An older day: its totals at noon, nothing else that day.
	noon := slot(time.Date(2026, 11, 24, 12, 0, 0, 0, zone))
	if val(u.Requests[noon]) != 500 || val(u.Browsers[noon]) != 40 || u.Browsers[slot(time.Date(2026, 11, 24, 9, 10, 0, 0, zone))] != nil {
		t.Errorf("an older day: %v requests, %v browsers at noon", val(u.Requests[noon]), val(u.Browsers[noon]))
	}
	// Today: per 10 minutes. The 10:30 slot had requests and no report (0), the 11:00 slot a
	// report and no recorded minutes.
	if val(u.Requests[slot(ten)]) != 6 || val(u.Browsers[slot(ten)]) != 0 || val(u.Browsers[slot(now.Add(-65*time.Minute))]) != 2 {
		t.Errorf("today: %v requests and %v browsers at 10:30, %v browsers at 11:00", val(u.Requests[slot(ten)]), val(u.Browsers[slot(ten)]), val(u.Browsers[slot(now.Add(-65*time.Minute))]))
	}
}

func TestPercentile(t *testing.T) {
	var h monitor.Histogram
	if _, ok := percentile(h, 0.95); ok {
		t.Error("percentile of no requests")
	}
	h[0] = 94 // ≤ 5 ms
	h[4] = 6  // ≤ 100 ms
	if v, _ := percentile(h, 0.95); v != 100 {
		t.Errorf("p95 = %v, want 100", v)
	}
	if v, _ := percentile(h, 0.5); v != 5 {
		t.Errorf("p50 = %v, want 5", v)
	}
}

// Acknowledged server errors and log entries no longer make Health red, but new ones do, and so
// does what fails right now.
func TestAcknowledge(t *testing.T) {
	dir := t.TempDir()
	mon, err := monitor.Open(filepath.Join(dir, "monitor.json"), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	store, err := menu.Open(filepath.Join(dir, "menus.json"))
	if err != nil {
		t.Fatal(err)
	}
	store.MarkUpdated("eth", time.Now())
	store.MarkUpdated("food2050", time.Now())
	mon.Logs = monitor.NewLogRing(slog.NewTextHandler(io.Discard, nil))
	log := slog.New(mon.Logs)
	mon.RecordRun(monitor.Run{Start: time.Now()})
	p := &Page{Monitor: mon, Photos: &photos.Handler{Dir: dir, Lookup: store.PhotoURL}, Store: store, Catalog: &catalog.Catalog{},
		Zone: time.UTC, StaleAfter: time.Hour, Log: slog.New(slog.DiscardHandler)}
	fail := func() {
		mon.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "photo unavailable", http.StatusBadGateway)
		})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/photos/aa.jpg", nil))
	}
	ack := func(until string, header ...string) int {
		r := httptest.NewRequest(http.MethodPost, "/admin/ack", strings.NewReader("target="+until))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if len(header) == 2 {
			r.Header.Set(header[0], header[1])
		}
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		return w.Code
	}
	errorTile := func(v view) tile {
		return v.Tiles[slices.IndexFunc(v.Tiles, func(t tile) bool { return t.Label == "Server errors" })]
	}
	if v := p.view(1); v.Problems || v.Unseen.Text != "" {
		t.Fatalf("at first: problems %v, not acknowledged %q", v.Problems, v.Unseen.Text)
	}

	fail()
	log.Error("photo download failed", "key", "aa")
	log.Warn("ETH refresh failed")
	before := p.view(1)
	if !before.Problems || before.Unseen.Status != "closed" || before.Unseen.Text != "server errors, 2 in the list of warnings and errors" || errorTile(before).Status != "critical" {
		t.Errorf("after an error: problems %v, %+v, %+v", before.Problems, before.Unseen, errorTile(before))
	}
	until := strconv.FormatInt(before.Unseen.Until, 10)
	if code := ack(until, "Sec-Fetch-Site", "cross-site"); code != http.StatusForbidden {
		t.Errorf("from another website: status %d", code)
	}
	if code := ack("now"); code != http.StatusBadRequest {
		t.Errorf("without a time: status %d", code)
	}
	if !p.view(1).Problems {
		t.Error("acknowledged by a refused request")
	}

	if code := ack(until); code != http.StatusNoContent {
		t.Errorf("status %d", code)
	}
	v := p.view(1)
	if tile := errorTile(v); v.Problems || v.Unseen.Text != "" || tile.Status != "good" || tile.Value != "1" || !strings.HasSuffix(tile.Note, "acknowledged") {
		t.Errorf("acknowledged: problems %v, %+v, %+v", v.Problems, v.Unseen, tile)
	}
	if len(v.Logs) != 2 || !v.Logs[0].Acked || !v.Logs[1].Acked {
		t.Errorf("the list: %+v", v.Logs)
	}

	// A new error since the page was made, also when the old page's button is pressed again.
	fail()
	ack(until)
	if v := p.view(1); !v.Problems || v.Unseen.Text != "server errors" || errorTile(v).Status != "critical" {
		t.Errorf("a new error: problems %v, %+v", v.Problems, v.Unseen)
	}
	// What fails right now can't be acknowledged.
	ack(strconv.FormatInt(p.view(1).Unseen.Until, 10))
	if p.view(1).Problems {
		t.Error("the new error wasn't acknowledged")
	}
	mon.RecordRun(monitor.Run{Start: time.Now(), ETH: "timeout"})
	ack(strconv.FormatInt(time.Now().UnixNano(), 10))
	if !p.view(1).Problems {
		t.Error("ETH's menus fail, but Health is green")
	}
}
