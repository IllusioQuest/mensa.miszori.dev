package admin

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mensaplan/internal/catalog"
	"mensaplan/internal/menu"
	"mensaplan/internal/monitor"
	"mensaplan/internal/photos"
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
			"stale: last refresh", `data-chart="cpu"`, "1 reports, 0.1 a day", "<td>vegan</td><td class=\"num\">100%</td>", `data-chart="browsers"`,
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
	if len(rows) != 32 {
		t.Errorf("%d rows in the usage table", len(rows))
	}
	for _, m := range rows {
		if c := f.Counts[html.UnescapeString(m[1])]; len(c) != monitor.KeepDays || c[monitor.KeepDays-1] == nil {
			t.Errorf("no reports per day for the row %s", m[1])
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
		day(0):  {Usage: map[string]int{"reports": 60, "diet=vegan": 15}}, // this week: 112 reports, 25% vegan
		day(6):  {Usage: map[string]int{"reports": 52, "diet=vegan": 13}},
		day(7):  {Usage: map[string]int{"reports": 100, "diet=vegan": 20}},    // the week before: 100, 20%
		day(14): {Usage: map[string]int{"reports": 1000, "diet=vegan": 1000}}, // too old
	}}
	v := (&Page{}).usage(snap, now)
	if v.Week != 112 || v.Change != "+12%" {
		t.Errorf("total: %d reports, change %q", v.Week, v.Change)
	}
	for _, row := range v.Shares {
		if row.Value == "vegan" && (row.Percent != "25%" || row.Change != "+5 pts") {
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
	if v := (&Page{}).usage(snap, now); v.Day != 55 || v.DayChange != "+10%" {
		t.Errorf("last 24 h: %d, change %q", v.Day, v.DayChange)
	}
	if signed(-4) != "−4" {
		t.Errorf("signed(-4) = %q", signed(-4))
	}
	// Without reports the week before, there's nothing to compare with.
	delete(snap.Days, day(7))
	if v := (&Page{}).usage(snap, now); v.Change != "" || v.Shares[0].Change != "" {
		t.Errorf("change without a week before: %q, %q", v.Change, v.Shares[0].Change)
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
