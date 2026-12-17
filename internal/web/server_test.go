package web

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"mensaplan/internal/catalog"
	"mensaplan/internal/menu"
)

func TestPastDayRedirects(t *testing.T) {
	zone, _ := time.LoadLocation("Europe/Zurich")
	store, err := menu.Open(filepath.Join(t.TempDir(), "menus.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Zone: zone, Store: store}
	today := time.Now().In(zone).Format(time.DateOnly)
	location := func() string {
		w := httptest.NewRecorder()
		s.home(w, httptest.NewRequest("GET", "/?day=2020-01-06&meal=dinner", nil))
		if w.Code != http.StatusFound {
			t.Fatalf("status = %d, want %d", w.Code, http.StatusFound)
		}
		return w.Header().Get("Location")
	}

	// No menus today: drop the day, so the page shows the next day with menus.
	if got, want := location(), "/?meal=dinner"; got != want {
		t.Errorf("without menus today: Location = %q, want %q", got, want)
	}

	// Menus today: go to today.
	store.Replace("a", today, today, map[string]menu.Day{
		today: {Lunch: menu.Meal{Dishes: []menu.Dish{{Name: menu.Same("Soup")}}}},
	})
	if got, want := location(), "/?day="+today+"&meal=dinner"; got != want {
		t.Errorf("with menus today: Location = %q, want %q", got, want)
	}
}

// The page must be the same for every visitor, whatever their browser sends, since Cloudflare
// keeps one copy of it for everyone; redirects must not be kept at all.
func TestPageIsSharedCache(t *testing.T) {
	zone, _ := time.LoadLocation("Europe/Zurich")
	store, err := menu.Open(filepath.Join(t.TempDir(), "menus.json"))
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Zone: zone, Store: store, Catalog: cat, Photos: http.NotFoundHandler(), Log: slog.Default()}).Handler()
	get := func(target, acceptLanguage string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", target, nil)
		r.Header.Set("Accept-Language", acceptLanguage)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	en, de := get("/", "en-US,en;q=0.9"), get("/", "de-CH,de;q=0.9")
	if en.Code != http.StatusOK {
		t.Fatalf("status = %d", en.Code)
	}
	if !strings.Contains(de.Body.String(), `<html lang="en">`) {
		t.Error(`a German browser didn't get <html lang="en">`)
	}
	if en.Body.String() != de.Body.String() {
		t.Error("the page differs by Accept-Language")
	}
	if got := de.Header().Get("CDN-Cache-Control"); got != "max-age=60" {
		t.Errorf("page: CDN-Cache-Control = %q", got)
	}
	if got := de.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("page: Cache-Control = %q", got)
	}

	redirect := get("/?day=2020-01-06", "")
	if redirect.Code != http.StatusFound {
		t.Fatalf("past day: status = %d", redirect.Code)
	}
	if got := redirect.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("redirect: Cache-Control = %q", got)
	}
	if got := redirect.Header().Get("CDN-Cache-Control"); got != "" {
		t.Errorf("redirect: CDN-Cache-Control = %q", got)
	}

	// Without an admin handler there is no admin page; with one, it gets /admin and below,
	// with the security headers.
	if w := get("/admin", ""); w.Code != http.StatusNotFound {
		t.Errorf("/admin without an admin handler: status %d", w.Code)
	}
	var asked []string
	h = (&Server{Zone: zone, Store: store, Catalog: cat, Photos: http.NotFoundHandler(), Log: slog.Default(),
		Admin: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { asked = append(asked, r.URL.Path) })}).Handler()
	for _, path := range []string{"/admin", "/admin/admin.css", "/administrator"} {
		if w := get(path, ""); path != "/administrator" && w.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("%s: no content security policy", path)
		}
	}
	if want := "[/admin /admin/admin.css]"; fmt.Sprint(asked) != want {
		t.Errorf("admin handler asked for %v, want %s", asked, want)
	}
	// Its buttons POST below /admin.
	posted := httptest.NewRecorder()
	h.ServeHTTP(posted, httptest.NewRequest(http.MethodPost, "/admin/refresh", nil))
	if got := asked[len(asked)-1]; got != "/admin/refresh" {
		t.Errorf("POST /admin/refresh didn't reach the admin handler: status %d", posted.Code)
	}

	// Usage reports: without a stats handler the page neither sends them nor offers the
	// setting, and /api/stats doesn't exist; with one, both are there, and the page's hash
	// differs, so saved offline copies are replaced.
	plain := get("/", "").Body.String()
	if strings.Contains(plain, "data-stats") || strings.Contains(plain, `data-setting="stats"`) {
		t.Error("the page sends usage reports without a stats handler")
	}
	r := httptest.NewRequest("POST", "/api/stats", strings.NewReader("{}"))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
		t.Errorf("/api/stats without a stats handler: status %d", w.Code)
	}
	reported := 0
	h = (&Server{Zone: zone, Store: store, Catalog: cat, Photos: http.NotFoundHandler(), Log: slog.Default(),
		Stats: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reported++ })}).Handler()
	withStats := get("/", "").Body.String()
	if !strings.Contains(withStats, `data-stats="on"`) || !strings.Contains(withStats, `data-setting="stats" data-default="on"`) {
		t.Error("with a stats handler, the page doesn't send reports or offer the setting")
	}
	hash := regexp.MustCompile(`data-hash="([0-9a-f]+)"`)
	if hash.FindString(plain) == hash.FindString(withStats) {
		t.Error("the page's hash doesn't change with usage reports")
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/api/stats", strings.NewReader("{}")))
	if reported != 1 {
		t.Errorf("stats handler asked %d times, want 1", reported)
	}
}

func TestSiteURL(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.Host = "evil.example"
	if got := (&Server{Domain: "mensa.miszori.dev"}).siteURL(r); got != "https://mensa.miszori.dev" {
		t.Errorf("with a domain: %q", got)
	}
	if got := (&Server{}).siteURL(r); got != "http://evil.example" {
		t.Errorf("without a domain: %q", got)
	}
}

// /healthz lists sources that haven't refreshed lately as "stale", and menu pages without
// dishes as "empty". Both are [] when all is well, so a monitor can look for that.
func TestHealth(t *testing.T) {
	store, err := menu.Open(filepath.Join(t.TempDir(), "menus.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: store, StaleAfter: 6 * time.Hour}
	health := func() map[string]any {
		w := httptest.NewRecorder()
		s.health(w, httptest.NewRequest("GET", "/healthz", nil))
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	store.MarkUpdated("eth", time.Now())
	store.MarkUpdated("food2050", time.Now().Add(-7*time.Hour))
	got := health()
	if fmt.Sprint(got["stale"]) != "[food2050]" || fmt.Sprint(got["empty"]) != "[]" {
		t.Errorf("stale = %v, empty = %v; want [food2050] and []", got["stale"], got["empty"])
	}
	if !strings.Contains(fmt.Sprint(health()), "empty:[]") {
		t.Errorf("empty must be [], not null: %v", got)
	}

	store.MarkUpdated("food2050", time.Now())
	store.SetEmpty([]string{"uzh-obere-mensa/lunch"})
	got = health()
	if fmt.Sprint(got["stale"]) != "[]" || fmt.Sprint(got["empty"]) != "[uzh-obere-mensa/lunch]" {
		t.Errorf("stale = %v, empty = %v; want [] and [uzh-obere-mensa/lunch]", got["stale"], got["empty"])
	}
}

// /api/days lists each offered day's hash, the same as on the day's page, and a day's hash
// changes when its menus do, also when only a photo arrives (sources publish some photos only
// on the day), while the other days' stay.
func TestDayHashes(t *testing.T) {
	zone, _ := time.LoadLocation("Europe/Zurich")
	store, err := menu.Open(filepath.Join(t.TempDir(), "menus.json"))
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	canteen := cat.Canteens[0].ID
	h := (&Server{Zone: zone, Store: store, Catalog: cat, Photos: http.NotFoundHandler(), Log: slog.Default()}).Handler()
	get := func(target string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", target, nil))
		return w
	}
	hashes := func() map[string]string {
		w := get("/api/days")
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("Cache-Control = %q, want no-store", got)
		}
		var out map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	now := time.Now().In(zone)
	today, tomorrow := now.Format(time.DateOnly), now.AddDate(0, 0, 1).Format(time.DateOnly)
	setMenus := func(photo string) {
		dish := func(name string) menu.Day {
			return menu.Day{Lunch: menu.Meal{Dishes: []menu.Dish{{Name: menu.Same(name), Photo: photo}}}}
		}
		store.Replace(canteen, today, tomorrow, map[string]menu.Day{today: dish("Soup"), tomorrow: dish("Pasta")})
	}

	setMenus("")
	before := hashes()
	if len(before) != 2 || before[today] == "" || before[tomorrow] == "" || before[today] == before[tomorrow] {
		t.Fatalf("hashes = %v, want two different ones for %s and %s", before, today, tomorrow)
	}
	for day, hash := range before {
		if page := get("/?day=" + day).Body.String(); !strings.Contains(page, `data-hash="`+hash+`"`) {
			t.Errorf("the page of %s doesn't have data-hash=%q", day, hash)
		}
	}
	if again := hashes(); again[today] != before[today] {
		t.Errorf("the hash changed without a change to the menus: %s, then %s", before[today], again[today])
	}

	// A photo arrives for today's dish only.
	store.Replace(canteen, today, today, map[string]menu.Day{today: {Lunch: menu.Meal{Dishes: []menu.Dish{{Name: menu.Same("Soup"), Photo: "https://example.com/soup.jpg"}}}}})
	after := hashes()
	if after[today] == before[today] {
		t.Error("today's hash stayed the same when its dish got a photo")
	}
	if after[tomorrow] != before[tomorrow] {
		t.Error("tomorrow's hash changed, though its menus didn't")
	}
}

// Every email address on the page is between Cloudflare's email_off comments. Otherwise
// Cloudflare adds a script for it to the end of the page that the page waits for, and offline
// an iPhone keeps that request waiting, so the page's own script never runs.
func TestEmailOff(t *testing.T) {
	zone, _ := time.LoadLocation("Europe/Zurich")
	store, err := menu.Open(filepath.Join(t.TempDir(), "menus.json"))
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Zone: zone, Store: store, Catalog: cat, Photos: http.NotFoundHandler(), Log: slog.Default()}).Handler()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	page := w.Body.String()
	if !strings.Contains(page, "mensa@miszori.dev") {
		t.Fatal("the feedback address is missing")
	}
	// Outside the comments, no address is left.
	outside := regexp.MustCompile(`(?s)<!--email_off-->.*?<!--/email_off-->`).ReplaceAllString(page, "")
	if addresses := regexp.MustCompile(`[\w.+-]+@[\w-]+\.[\w.]+`).FindAllString(outside, -1); len(addresses) > 0 {
		t.Errorf("addresses outside <!--email_off-->: %v", addresses)
	}
}

// A link with a day that can't be read shows another day, and says so.
func TestUnreadableDay(t *testing.T) {
	zone, _ := time.LoadLocation("Europe/Zurich")
	store, err := menu.Open(filepath.Join(t.TempDir(), "menus.json"))
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, zone) // a Saturday without menus
	soup := map[string]menu.Day{"2026-12-14": {Lunch: menu.Meal{Dishes: []menu.Dish{{Name: menu.Same("Soup")}}}}}
	store.Replace("a", "2026-12-14", "2026-12-14", soup)
	s := &Server{Zone: zone, Store: store, Catalog: cat}

	for requested, want := range map[string]string{
		"foo":        "The day in this link couldn&#39;t be read. Showing Monday 14 December.",
		"2026-02-30": "The day in this link couldn&#39;t be read. Showing Monday 14 December.",
		"2026-14-12": "The day in this link couldn&#39;t be read. Showing Monday 14 December.",
		"":           "No menus for Saturday 12 December. Showing Monday 14 December.",
		"2026-12-14": "",
	} {
		p := s.buildPage("en", requested, "", now)
		if !strings.Contains(string(p.Notice), want) || (want == "" && p.Notice != "") {
			t.Errorf("?day=%s: notice %q, want %q", requested, p.Notice, want)
		}
		if p.Date != "2026-12-14" {
			t.Errorf("?day=%s: shows %s, want 2026-12-14", requested, p.Date)
		}
	}
	if p := s.buildPage("en", "foo", "", now); !strings.Contains(string(p.Notice), "Der Tag in diesem Link konnte nicht gelesen werden. Angezeigt wird Montag, 14. Dezember.") {
		t.Errorf("German text missing: %q", p.Notice)
	}
}

// A dish's counter shows after its name, unless the name already says it.
func TestLineLabel(t *testing.T) {
	for _, c := range []struct {
		name, line menu.Text
		want       string
	}{
		{menu.Same("Gemüse Eintopf"), menu.Same("garden"), `<span class="dish-line">garden</span>`},
		{menu.Same("Poly-Bowls"), menu.Same("POLY-BOWLS"), ``},
		{menu.Same("Tagessuppe: Kürbis"), menu.Same("Tagessuppe"), ``},
		{menu.Same("Hot & Cold Buffet"), menu.Same("Hot & Cold 100g"), `<span class="dish-line">Hot &amp; Cold 100g</span>`},
		{menu.Same("White Chili"), menu.Same("Hit"), `<span class="dish-line">Hit</span>`},
		{menu.Same("Curry"), menu.Text{}, ``},
		// Hidden in one language only.
		{menu.Text{EN: "Soup of the day", DE: "Kürbissuppe"}, menu.Text{EN: "SOUP OF THE DAY", DE: "TAGESSUPPE"},
			`<span class="dish-line" lang="de">TAGESSUPPE</span>`},
		{menu.Text{EN: "Pumpkin soup", DE: "Kürbissuppe"}, menu.Text{EN: "SOUP OF THE DAY", DE: "TAGESSUPPE"},
			`<span class="dish-line" lang="en">SOUP OF THE DAY</span><span class="dish-line" lang="de">TAGESSUPPE</span>`},
	} {
		if got := string(lineLabel(menu.Dish{Name: c.name, Line: c.line})); got != c.want {
			t.Errorf("%v at %v: %s, want %s", c.name, c.line, got, c.want)
		}
	}
}

// A dish's diet shows as an icon named in each language; an unknown diet shows none.
func TestDietIcon(t *testing.T) {
	// The same word in both languages: one icon, for both.
	got := string(dietIcon("vegan"))
	if strings.Count(got, "<svg") != 1 || !strings.Contains(got, `aria-label="vegan"`) || !strings.Contains(got, `href="#diet-vegan"`) || strings.Contains(got, "lang=") {
		t.Errorf("vegan: %s", got)
	}
	got = string(dietIcon("meat"))
	if !strings.Contains(got, `lang="en" role="img" aria-label="meat"`) || !strings.Contains(got, `lang="de" role="img" aria-label="Fleisch"`) {
		t.Errorf("meat: %s", got)
	}
	if got := dietIcon(""); got != "" {
		t.Errorf("unknown diet: %s", got)
	}
}

// The day picker shows whole weeks from Monday, with links only on days with menus.
func TestBuildCalendar(t *testing.T) {
	zone, err := time.LoadLocation("Europe/Zurich")
	if err != nil {
		t.Fatal(err)
	}
	c := buildCalendar([]string{"2026-12-08", "2026-12-09", "2026-12-14", "2026-12-21"}, "2026-12-09", zone)
	if len(c.Weeks) != 3 || len(c.Weekdays) != 7 {
		t.Fatalf("%d weeks, %d weekdays, want 3 and 7", len(c.Weeks), len(c.Weekdays))
	}
	if got := c.Weeks[0][0]; got.Date != "2026-12-07" || got.Day != 7 || got.Link {
		t.Errorf("first cell %+v, want Monday 7 December without a link", got)
	}
	if got := c.Weeks[0][1]; !got.Link || got.Selected {
		t.Errorf("8 December %+v, want a link, not selected", got)
	}
	if got := c.Weeks[0][2]; !got.Link || !got.Selected {
		t.Errorf("9 December %+v, want the selected link", got)
	}
	if got := c.Weeks[2][6].Date; got != "2026-12-27" {
		t.Errorf("last cell %s, want Sunday 27 December", got)
	}
	if !strings.Contains(string(c.Month), "December") || !strings.Contains(string(c.Month), "Dezember") {
		t.Errorf("month %s", c.Month)
	}
	if !strings.Contains(string(c.Weekdays[1].Initial), `lang="de">D<`) {
		t.Errorf("Tuesday's German initial: %s", c.Weekdays[1].Initial)
	}

	// Across a month's end; the clocks don't matter.
	c = buildCalendar([]string{"2026-12-30", "2027-01-04"}, "", zone)
	if len(c.Weeks) != 2 || c.Weeks[0][0].Date != "2026-12-28" || c.Weeks[1][6].Date != "2027-01-10" {
		t.Errorf("weeks across the new year: %d, from %s", len(c.Weeks), c.Weeks[0][0].Date)
	}
	if !strings.Contains(string(c.Month), "December – January") {
		t.Errorf("month across the new year: %s", c.Month)
	}
	if got := buildCalendar(nil, "", zone); len(got.Weeks) != 0 {
		t.Errorf("no menus: %d weeks", len(got.Weeks))
	}
}

// The page links every launch image, for its screen and colours, and each is served.
func TestLaunchImages(t *testing.T) {
	zone, _ := time.LoadLocation("Europe/Zurich")
	store, err := menu.Open(filepath.Join(t.TempDir(), "menus.json"))
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Zone: zone, Store: store, Catalog: cat, Photos: http.NotFoundHandler(), Log: slog.Default()}).Handler()
	get := func(target string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", target, nil))
		return w
	}

	links := regexp.MustCompile(`<link rel="apple-touch-startup-image" href="([^"]+)" media="([^"]+)">`).
		FindAllStringSubmatch(get("/").Body.String(), -1)
	if len(links) == 0 {
		t.Fatal("the page links no launch images")
	}
	themes := map[string]int{}
	for _, link := range links {
		href, media := link[1], link[2]
		m := regexp.MustCompile(`/static/launch/(\d+)x(\d+)x(\d)-(light|dark)\.png\?v=`).FindStringSubmatch(href)
		if m == nil {
			t.Errorf("unexpected launch image %q", href)
			continue
		}
		want := fmt.Sprintf("(device-width: %spx) and (device-height: %spx) and (-webkit-device-pixel-ratio: %s) and (prefers-color-scheme: %s)", m[1], m[2], m[3], m[4])
		if media != want {
			t.Errorf("%s: media = %q, want %q", href, media, want)
		}
		themes[m[4]]++
		if w := get(href); w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" {
			t.Errorf("%s: status %d, Content-Type %q", href, w.Code, w.Header().Get("Content-Type"))
		}
	}
	if themes["light"] != themes["dark"] {
		t.Errorf("%d light and %d dark launch images", themes["light"], themes["dark"])
	}
}

// A text a mode changes is on the page in every mode, the others only once.
func TestModeTexts(t *testing.T) {
	modeTexts["informatiker"]["en"]["lunch"] = "lunch()"
	defer delete(modeTexts["informatiker"]["en"], "lunch")
	want := `<span data-mode-text=""><span lang="en">Lunch</span><span lang="de">Mittag</span></span>` +
		`<span data-mode-text="informatiker"><span lang="en">lunch()</span><span lang="de">Mittag</span></span>`
	if got := string(tr("lunch")); got != want {
		t.Errorf("tr(lunch) = %s\nwant %s", got, want)
	}
	if got := string(tr("dinner")); strings.Contains(got, "data-mode-text") {
		t.Errorf("tr(dinner) = %s, want it once", got)
	}
}

func TestISODates(t *testing.T) {
	day := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	want := `<span data-mode-text=""><span lang="en">Thu 17</span><span lang="de">Do 17</span></span>` +
		`<span data-mode-text="informatiker">2026-12-17</span>`
	if got := string(dated(both(shortDay("en", day), shortDay("de", day)), both(day.Format(time.DateOnly), ""))); got != want {
		t.Errorf("dated = %s\nwant %s", got, want)
	}
	if got := isoMonthSpan(day, day.AddDate(0, 1, 0)); got != "2026-12 – 2027-01" {
		t.Errorf("isoMonthSpan = %q", got)
	}
}
