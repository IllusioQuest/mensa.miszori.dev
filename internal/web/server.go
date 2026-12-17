// Package web serves the Mensaplan Zürich website: one HTML page rendered on every request from
// the current menus, plus its CSS, JavaScript, fonts and dish photos.
package web

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"mensaplan/internal/catalog"
	"mensaplan/internal/menu"
	"mensaplan/internal/photos"
)

//go:embed templates static
var files embed.FS

// Server holds what the handlers need.
type Server struct {
	Catalog *catalog.Catalog
	Store   *menu.Store
	Photos  http.Handler
	Zone    *time.Location
	Log     *slog.Logger
	// StaleAfter is how old a source's last successful refresh may be before /healthz lists
	// it as stale.
	StaleAfter time.Duration
	// Domain is the public domain (e.g. "mensa.miszori.dev") for absolute links in link
	// previews. Empty or "localhost": the address of the request is used.
	Domain string
	// Release is the version from the VERSION file, e.g. "1.0.0", shown by /healthz.
	Release string
	// Admin, if set, serves /admin and /admin/... (see package admin).
	Admin http.Handler
	// Stats, if set, receives the anonymous usage reports at POST /api/stats (see package
	// stats). Only then does the page send them and offer the setting to turn them off.
	Stats http.Handler

	page    *template.Template
	version string        // changes whenever a static file changes; see staticVersion
	launch  []launchImage // see launchImages
}

// Handler returns the router with all routes.
func (s *Server) Handler() http.Handler {
	s.page = template.Must(template.New("page.html").Funcs(template.FuncMap{
		"price": formatPrice,
		// The feedback address, kept from Cloudflare's Email Obfuscation: for an address, it adds
		// a script to the end of the page that the page waits for, and offline the iPhone keeps
		// that request waiting, so app.js never ran. Cloudflare leaves out what is between these
		// comments, which html/template would otherwise remove.
		"email": func(address string) template.HTML {
			a := html.EscapeString(address)
			return template.HTML(`<!--email_off--><a href="mailto:` + a + `">` + a + `</a><!--/email_off-->`)
		},
		// The address of a dish's large photo, by its key.
		"largePhoto": func(key string) string { return "/photos/" + key + photos.LargeSuffix + ".jpg" },
	}).ParseFS(files, "templates/page.html"))

	static, _ := fs.Sub(files, "static")
	s.version = staticVersion(static)
	s.launch = launchImages(static)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.home)
	mux.Handle("GET /static/", http.StripPrefix("/static/", cacheStatic(http.FileServerFS(static))))
	// Browsers, bookmarks and link previews ask for /favicon.ico on their own.
	mux.Handle("GET /favicon.ico", cacheStatic(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, static, "favicon.ico")
	})))
	// The service worker (offline copies of the menus) must come from the root to act on
	// every page. Browsers check it for a new version on each visit.
	mux.HandleFunc("GET /sw.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, static, "sw.js")
	})
	mux.Handle("GET /photos/{file}", s.Photos)
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("GET /api/days", s.dayHashes)
	if s.Stats != nil {
		mux.Handle("POST /api/stats", s.Stats)
	}
	if s.Admin != nil {
		mux.Handle("GET /admin", s.Admin)
		mux.Handle("GET /admin/", s.Admin)
		mux.Handle("POST /admin/", s.Admin) // the buttons under Manage
	}
	return securityHeaders(mux)
}

// home renders the main page for the requested (or best) day.
func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	now := time.Now().In(s.Zone)
	// A link to a day that has passed (an old bookmark or shared link) moves on to today.
	// Without menus today, it drops the day instead, so the page picks the next day with
	// menus and says so. The redirect is temporary, because "today" changes.
	today := now.Format(time.DateOnly)
	if day := q.Get("day"); day != "" && day < today {
		if _, err := time.Parse(time.DateOnly, day); err == nil {
			if slices.Contains(s.Store.Dates(), today) {
				q.Set("day", today)
			} else {
				q.Del("day")
			}
			// Not kept by Cloudflare either: "today" changes at midnight.
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, "/?"+q.Encode(), http.StatusFound)
			return
		}
	}
	data := s.buildPage(pageLang, q.Get("day"), q.Get("meal"), now)
	data.SiteURL = s.siteURL(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Browsers always ask again, since menus change. Cloudflare may answer from a copy up to a
	// minute old, which is faster than asking the server when others just opened the page. The
	// page is the same for everyone (see pageLang); what depends on the time of day, like which
	// canteens are open, app.js works out in the browser.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("CDN-Cache-Control", "max-age=60")
	if err := s.page.Execute(w, data); err != nil {
		s.Log.Error("rendering page", "err", err)
	}
}

// health answers as long as the server runs; Docker's health check uses it. It also says when
// each source last refreshed, and lists as "stale" those that have not refreshed successfully
// for StaleAfter (or never). Stale menus still count as healthy: restarting the container
// would not bring a source back. "empty" lists the FOOD2050 menu pages ("canteen/meal") that
// have loaded without any dishes for three refreshes in a row: most likely moved to a new URL.
func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	updated := s.Store.Updated()
	stale := []string{}
	for _, source := range []string{"eth", "food2050"} {
		if at, ok := updated[source]; !ok || time.Since(at) > s.StaleAfter {
			stale = append(stale, source)
		}
	}
	empty := s.Store.Empty()
	if empty == nil {
		empty = []string{} // [] rather than null, so a monitor can look for "empty": []
	}
	writeJSON(w, map[string]any{"status": "ok", "version": s.Release, "stale": stale, "empty": empty, "updated": updated, "days": s.Store.Dates()})
}

// ---- building the page ----

// pageData is everything the template shows. It is the same for every visitor: their
// settings are applied in the browser.
type pageData struct {
	Lang    string                                      // pageLang: the language until boot.js knows better
	T       func(key string, args ...any) string        // a text in Lang, for attributes and meta tags
	B       func(key string, args ...any) template.HTML // a text in both languages, see tr
	Version string                                      // appended to CSS and JS links, so browsers fetch new versions
	Launch  []launchImage                               // the images iOS shows while the app starts
	SiteURL string                                      // e.g. "https://mensa.miszori.dev", for link previews

	Date      string // the day shown, YYYY-MM-DD
	Hash      string // changes whenever what the page shows changes; see pageHash
	Menus     string // changes when the menus change, but not with a deploy; see menusHash
	IsToday   bool
	Notice    template.HTML // e.g. "No menus for Saturday 24 October. Showing Monday 26 October."
	Calendar  calendar      // the day picker's weeks; no weeks when there are no menus
	DayLabel  template.HTML // the day shown, short: "Mon 26"
	Meal      string        // "lunch" or "dinner": which one to show first
	Campuses  []option
	Allergens []option
	Canteens  []canteenView
	Footer    template.HTML // where the menus come from
	Updated   template.HTML // when they were last refreshed
	JSTexts   string        // every interface text in both languages and every mode, as JSON, for app.js
	Stats     bool          // the page sends anonymous usage reports, see Server.Stats
}

// calendar is the day picker: whole weeks, Monday to Sunday, from the week of the first day
// with menus to the week of the last. Only days with menus link anywhere. app.js marks today
// and the days before it, so a page saved for offline use stays right on later days.
type calendar struct {
	Month    template.HTML // "December", or "December – January" across a month's end
	Weekdays []weekdayHead // Monday first
	Weeks    [][]calendarDay
}

type weekdayHead struct {
	Initial, Name template.HTML // "M" and "Monday", in both languages
}

type calendarDay struct {
	Date     string        // YYYY-MM-DD
	Day      int           // the day of the month
	Name     template.HTML // e.g. "Tuesday 8 December", for screen readers
	Short    [2]string     // "Tue 8" and "Di 8", for the picker's button the moment it is picked
	Link     bool          // has menus
	Selected bool          // the day shown
}

type option struct {
	ID   string
	Name template.HTML
}

type canteenView struct {
	ID, Name, Campus, CampusName, MapURL string
	Order                                int        // position in the catalog
	Hours                                string     // e.g. "11:15-14:00 17:30-19:30", for app.js
	Lat, Lng                             float64    // for app.js to sort by distance
	Meals                                []mealView // lunch, then dinner
}

type mealView struct {
	Kind     string // "lunch" or "dinner"
	From, To string
	Dishes   []dishView
}

type dishView struct {
	NameEN, NameDE    string // for app.js to recognise starred dishes
	Name, Description template.HTML
	DietIcon          template.HTML // see dietIcon; "" when the diet is unknown
	Line              template.HTML // the counter's label, see lineLabel; "" for none
	Diet              string
	Allergens         template.HTML // display names, comma separated
	AllergenIDs       string        // space separated, for app.js to hide dishes
	Per100g           bool
	Prices            menu.Prices
	Photo             string
	Order             int // position on the source's menu
	// Nutrition values per 100 g for app.js, see nutrients; "" when the source published
	// none. PortionGrams is the portion's weight, "" when unknown.
	Nutrition, PortionGrams string
}

// buildPage decides which day and meal to show and turns the store's data into pageData.
// lang only picks the language of attributes and meta tags; every visible text is in both.
func (s *Server) buildPage(lang, requested, meal string, now time.Time) pageData {
	today := now.Format(time.DateOnly)
	dates := s.offered(today)

	// Which day: the requested one, else today, else the next day with menus.
	date := today
	_, err := time.Parse(time.DateOnly, requested)
	unreadable := requested != "" && err != nil // e.g. "?day=foo" or "2026-02-30" in a link
	if err == nil {
		date = requested
	} else if !slices.Contains(dates, today) && len(dates) > 0 {
		date = dates[0]
	}
	day, _ := time.ParseInLocation(time.DateOnly, date, s.Zone)

	p := pageData{
		Lang:    lang,
		T:       func(key string, args ...any) string { return translate(lang, key, args...) },
		B:       tr,
		Version: s.version,
		Launch:  s.launch,
		Date:    date, IsToday: date == today,
		DayLabel: dated(both(shortDay("en", day), shortDay("de", day)), both(day.Format(time.DateOnly), "")),
	}
	switch {
	case len(dates) == 0:
		p.Notice = tr("nothingYet")
	case unreadable:
		p.Notice = dated(both(translate("en", "unreadableDay", longDay("en", day)), translate("de", "unreadableDay", longDay("de", day))),
			both(translate("en", "unreadableDay", day.Format(time.DateOnly)), translate("de", "unreadableDay", day.Format(time.DateOnly))))
	case requested == "" && date != today:
		todayTime, _ := time.ParseInLocation(time.DateOnly, today, s.Zone)
		p.Notice = dated(both(
			translate("en", "noMenusToday", longDay("en", todayTime), longDay("en", day)),
			translate("de", "noMenusToday", longDay("de", todayTime), longDay("de", day))),
			both(translate("en", "noMenusToday", today, date), translate("de", "noMenusToday", today, date)))
	}
	p.Calendar = buildCalendar(dates, date, s.Zone)
	for _, c := range s.Catalog.Campuses {
		p.Campuses = append(p.Campuses, option{ID: c.ID, Name: both(c.Name, c.Name)})
	}
	for _, a := range menu.Allergens {
		p.Allergens = append(p.Allergens, option{ID: a, Name: both(allergenNames["en"][a], allergenNames["de"][a])})
	}

	// One view per canteen, in catalog order; app.js puts the visitor's favourites first.
	menus := s.Store.On(date)
	hasDinner := false
	for i, c := range s.Catalog.Canteens {
		v := s.canteenView(c, menus[c.ID])
		v.Order = i
		if len(v.Meals[0].Dishes)+len(v.Meals[1].Dishes) == 0 {
			continue
		}
		hasDinner = hasDinner || len(v.Meals[1].Dishes) > 0
		p.Canteens = append(p.Canteens, v)
	}

	// The meal asked for (the picker keeps it when switching days); otherwise lunch, except
	// after 15:00 today, when dinner is what people are looking for. app.js decides the same
	// way for pages saved for offline use.
	switch {
	case meal == "lunch" || meal == "dinner":
		p.Meal = meal
	case p.IsToday && hasDinner && now.Hour() >= 15:
		p.Meal = "dinner"
	default:
		p.Meal = "lunch"
	}

	// When the menus were last refreshed, and the same in Unix time for the Informatiker
	// mode (null for never).
	updated, unix := "", "null"
	if times := s.Store.Updated(); len(times) > 0 {
		var latest time.Time
		for _, u := range times {
			if u.After(latest) {
				latest = u
			}
		}
		updated = latest.In(s.Zone).Format("02.01.2006 15:04")
		unix = strconv.FormatInt(latest.Unix(), 10)
	}
	p.Footer = tr("footer")
	if updated == "" {
		p.Updated = trEach("updated", func(lang string) []any { return []any{texts[lang]["never"], unix} })
	} else {
		p.Updated = tr("updated", updated, unix)
	}

	// {"en": {...}, "de": {...}, "modes": {"informatiker": {"en": {...}, "de": {...}}}}
	js, _ := json.Marshal(map[string]any{"en": texts["en"], "de": texts["de"], "modes": modeTexts})
	p.JSTexts = string(js)
	p.Stats = s.Stats != nil
	p.Menus = menusHash(p)
	p.Hash = pageHash(p)
	return p
}

// offered lists the days the picker offers: those with menus from today on, at most ten.
func (s *Server) offered(today string) []string {
	var dates []string
	for _, d := range s.Store.Dates() {
		if d >= today {
			dates = append(dates, d)
		}
	}
	if len(dates) > 10 {
		dates = dates[:10]
	}
	return dates
}

// pageHash is a short hash of what a day's page shows that can change: its menus (see
// menusHash), the program that renders them (its templates, texts, CSS and JavaScript), and
// whether it sends usage reports, which a restart with STATS changed turns on or off.
// sw.js compares it with the hashes /api/days lists, to know whether its saved copy of a page
// is current.
func pageHash(p pageData) string {
	sum := sha256.New()
	_ = json.NewEncoder(sum).Encode([]any{programVersion(), p.Menus, p.Stats})
	return hex.EncodeToString(sum.Sum(nil)[:6])
}

// menusHash is a short hash of the menus a day's page shows (a photo that arrives later
// included), its notice and the days in the picker. Not the footer's time of the last refresh,
// or the meal shown first, which depends on the time of day, and not the program: a deploy
// leaves it as it is. Opening the site, sw.js compares it between the saved copy shown and a
// newer one, to tell new menus, which show at once, from a deploy, which waits for the next
// start (see menusChanged in sw.js).
func menusHash(p pageData) string {
	sum := sha256.New()
	_ = json.NewEncoder(sum).Encode([]any{p.Date, p.Notice, p.Calendar, p.Canteens})
	return hex.EncodeToString(sum.Sum(nil)[:6])
}

// programVersion is a hash of the running program, which embeds the templates, texts and
// static files, so it changes with any change to how a page looks. Empty if the program
// can't be read; then only changes to the menus change the hashes.
var programVersion = sync.OnceValue(func() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return ""
	}
	return hex.EncodeToString(sum.Sum(nil)[:6])
})

// dayHashes lists the hash of each day's page (see pageHash), so sw.js can check all its
// saved copies with one small request instead of downloading each page again. Neither
// browsers nor Cloudflare keep it: it must be current.
func (s *Server) dayHashes(w http.ResponseWriter, r *http.Request) {
	now := time.Now().In(s.Zone)
	hashes := map[string]string{}
	for _, d := range s.offered(now.Format(time.DateOnly)) {
		hashes[d] = s.buildPage(pageLang, d, "", now).Hash
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, hashes)
}

// canteenView prepares one canteen's menu in both languages. Every dish is included: app.js
// hides those the visitor's settings filter out and puts starred ones first.
func (s *Server) canteenView(c catalog.Canteen, day menu.Day) canteenView {
	v := canteenView{
		ID: c.ID, Name: c.Name, Campus: c.Campus, CampusName: s.Catalog.CampusName(c.Campus),
		Lat: c.Lat, Lng: c.Lng,
		MapURL: "https://www.google.com/maps/search/?api=1&query=" + url.QueryEscape(c.Name+", "+c.Address),
	}
	convert := func(kind string, m menu.Meal) mealView {
		out := mealView{Kind: kind, From: m.From, To: m.To}
		for i, d := range m.Dishes {
			var en, de []string
			for _, a := range d.Allergens {
				en = append(en, allergenNames["en"][a])
				de = append(de, allergenNames["de"][a])
			}
			dv := dishView{
				NameEN:      d.Name.In("en"),
				NameDE:      d.Name.In("de"),
				Name:        both(d.Name.In("en"), d.Name.In("de")),
				Description: both(d.Description.In("en"), d.Description.In("de")),
				Line:        lineLabel(d),
				Diet:        d.Diet,
				DietIcon:    dietIcon(d.Diet),
				Allergens:   both(strings.Join(en, ", "), strings.Join(de, ", ")),
				AllergenIDs: strings.Join(d.Allergens, " "),
				Per100g:     d.Per100g,
				Prices:      d.Prices,
				Photo:       photoKey(d.Photo),
				Order:       i,
			}
			if n := d.Nutrition; n != nil {
				dv.Nutrition = nutrients(n.Per100g)
				if n.PortionGrams > 0 {
					dv.PortionGrams = strconv.FormatFloat(math.Round(n.PortionGrams), 'f', -1, 64)
				}
			}
			out.Dishes = append(out.Dishes, dv)
		}
		return out
	}
	v.Meals = []mealView{convert("lunch", day.Lunch), convert("dinner", day.Dinner)}
	for _, m := range v.Meals {
		if m.From != "" && len(m.Dishes) > 0 {
			v.Hours = strings.TrimSpace(v.Hours + " " + m.From + "-" + m.To)
		}
	}
	return v
}

// photoKey is the name a photo has in /photos/<key>.jpg, or "" for dishes without a photo.
func photoKey(url string) string {
	if url == "" {
		return ""
	}
	return menu.PhotoKey(url)
}

// formatPrice shows 7 as "7.00" and an unknown (zero) price as "–".
func formatPrice(f float64) string {
	if f <= 0 {
		return "–"
	}
	return fmt.Sprintf("%.2f", f)
}

// siteURL is the address visitors use, e.g. "https://mensa.miszori.dev". Link previews
// (Open Graph) need absolute URLs. It comes from Domain, so a request's Host header can't put
// another address into the page. Only without one (trying it out locally) is the request's
// address used.
func (s *Server) siteURL(r *http.Request) string {
	if s.Domain != "" && s.Domain != "localhost" {
		return "https://" + s.Domain
	}
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

// StaticVersion is the static files' version, as the page appends it to their links.
func (s *Server) StaticVersion() string {
	static, _ := fs.Sub(files, "static")
	return staticVersion(static)
}

// staticVersion is a short hash of all static files. The page links to
// /static/app.css?v=<version>, so after a deploy that changed a file, browsers load the new
// one instead of an outdated copy from their cache.
func staticVersion(static fs.FS) string {
	sum := sha256.New()
	_ = fs.WalkDir(static, ".", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			data, _ := fs.ReadFile(static, path)
			sum.Write([]byte(path))
			sum.Write(data)
		}
		return nil
	})
	return hex.EncodeToString(sum.Sum(nil)[:6])
}

// launchImage is an image an iPhone shows while the site, added to the home screen, starts,
// with the screens it is for.
type launchImage struct {
	Path  string // under /static/
	Media string // e.g. "(device-width: 390px) and ... and (prefers-color-scheme: dark)"
}

// launchImages lists the launch images in static/launch, made by test/browser/launch-images.mjs.
// iOS shows one only on a screen of exactly its size, so each is named for its screen, in
// points and pixels per point, and its colours: 390x844x3-dark.png. On a cold start the
// service worker takes iOS some seconds to start, which the image fills instead of a blank
// screen. It can only follow the phone's light or dark mode, not the theme picked on the site.
// The media queries leave out (orientation: portrait), which is reported to keep iOS from
// showing any of them, as is a page without apple-mobile-web-app-capable (see page.html).
// iOS saves the image when the site is added to the home screen, so an icon added before a
// change keeps the old one.
func launchImages(static fs.FS) []launchImage {
	names, _ := fs.Glob(static, "launch/*.png")
	name := regexp.MustCompile(`^launch/(\d+)x(\d+)x(\d)-(light|dark)\.png$`)
	var images []launchImage
	for _, path := range names {
		m := name.FindStringSubmatch(path)
		if m == nil {
			continue
		}
		images = append(images, launchImage{Path: path, Media: fmt.Sprintf(
			"(device-width: %spx) and (device-height: %spx) and (-webkit-device-pixel-ratio: %s) and (prefers-color-scheme: %s)",
			m[1], m[2], m[3], m[4])})
	}
	return images
}

// cacheStatic lets browsers keep versioned links (?v=...) for a year, since their content
// never changes, and anything else (fonts, the icon) for a day.
func cacheStatic(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("v") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=86400")
		}
		h.ServeHTTP(w, r)
	})
}

// securityHeaders adds standard protective headers to every response. The page loads
// nothing from other sites except Cloudflare Web Analytics, so the content security policy
// can be strict.
func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self'; style-src 'self'; script-src 'self' https://static.cloudflareinsights.com; connect-src 'self' https://cloudflareinsights.com; base-uri 'none'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("Permissions-Policy", "geolocation=(self), camera=(), microphone=()") // location: sorting by distance
		h.ServeHTTP(w, r)
	})
}

// nutrients writes nutrition values as app.js reads them: the amounts in the order of
// menu.NutrientKeys, separated by spaces, with "-" for one the source didn't publish. Energy is
// in whole kcal, salt in grams with two decimals, the rest in grams with one.
func nutrients(n menu.Nutrients) string {
	parts := make([]string, len(menu.NutrientKeys))
	for i, key := range menu.NutrientKeys {
		v, ok := n[key]
		decimals := 1
		switch key {
		case "energy":
			decimals = 0
		case "salt":
			decimals = 2
		}
		parts[i] = "-"
		if ok {
			parts[i] = strconv.FormatFloat(v, 'f', decimals, 64)
		}
	}
	return strings.Join(parts, " ")
}

// lineLabel is the label of the counter a dish is served at, shown after its name. A label
// the dish's name already contains, such as "Pasta" on "Pasta Arrabbiata", is left out, in
// each language on its own.
func lineLabel(d menu.Dish) template.HTML {
	en, de := d.Line.In("en"), d.Line.In("de")
	if repeats(en, d.Name.In("en")) {
		en = ""
	}
	if repeats(de, d.Name.In("de")) {
		de = ""
	}
	label := func(lang, text string) string {
		if text == "" {
			return ""
		}
		attr := ""
		if lang != "" {
			attr = ` lang="` + lang + `"`
		}
		return `<span class="dish-line"` + attr + `>` + html.EscapeString(text) + `</span>`
	}
	if en == de {
		return template.HTML(label("", en))
	}
	return template.HTML(label("en", en) + label("de", de))
}

// repeats reports whether the words of line appear one after another in name, ignoring case
// and punctuation: "Tagessuppe" repeats in "Tagessuppe: Kürbis", "Hit" does not in "White".
func repeats(line, name string) bool {
	words := func(s string) string {
		return " " + strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		}), " ") + " "
	}
	l := words(line)
	return strings.TrimSpace(l) != "" && strings.Contains(words(name), l)
}

// dietIcon is the diet's icon from the page's sprite, shown before the dish's name. Its name
// is the icon's tooltip and what screen readers say, in each language.
func dietIcon(diet string) template.HTML {
	en, de := dietNames["en"][diet], dietNames["de"][diet]
	if en == "" {
		return ""
	}
	icon := func(lang, name string) string {
		attr := ""
		if lang != "" {
			attr = ` lang="` + lang + `"`
		}
		name = html.EscapeString(name)
		return `<span class="diet-icon"` + attr + ` role="img" aria-label="` + name + `" title="` + name + `">` +
			`<svg aria-hidden="true"><use href="#diet-` + diet + `"/></svg></span>`
	}
	if en == de {
		return template.HTML(icon("", en))
	}
	return template.HTML(icon("en", en) + icon("de", de))
}

// buildCalendar lays out the days with menus (sorted, YYYY-MM-DD) as whole weeks for the day
// picker, with selected marked.
func buildCalendar(dates []string, selected string, zone *time.Location) calendar {
	if len(dates) == 0 {
		return calendar{}
	}
	first, _ := time.ParseInLocation(time.DateOnly, dates[0], zone)
	last, _ := time.ParseInLocation(time.DateOnly, dates[len(dates)-1], zone)
	var c calendar
	c.Month = dated(both(monthSpan("en", first, last), monthSpan("de", first, last)), both(isoMonthSpan(first, last), ""))
	monday := time.Date(2024, 1, 1, 12, 0, 0, 0, zone) // a Monday
	for i := range 7 {
		d := monday.AddDate(0, 0, i)
		c.Weekdays = append(c.Weekdays, weekdayHead{
			Initial: both(weekdaysInitial["en"][i], weekdaysInitial["de"][i]),
			Name:    both(weekdaysLong["en"][d.Weekday()], weekdaysLong["de"][d.Weekday()]),
		})
	}
	// From the Monday on or before the first day to the Sunday on or after the last. Noon
	// keeps the steps of a day clear of daylight saving changes.
	start := time.Date(first.Year(), first.Month(), first.Day(), 12, 0, 0, 0, zone)
	start = start.AddDate(0, 0, -((int(start.Weekday()) + 6) % 7))
	has := make(map[string]bool, len(dates))
	for _, d := range dates {
		has[d] = true
	}
	for d := start; ; d = d.AddDate(0, 0, 7) {
		if d.Format(time.DateOnly) > dates[len(dates)-1] {
			break
		}
		week := make([]calendarDay, 7)
		for i := range week {
			day := d.AddDate(0, 0, i)
			key := day.Format(time.DateOnly)
			week[i] = calendarDay{
				Date: key, Day: day.Day(), Name: both(longDay("en", day), longDay("de", day)),
				Short: [2]string{shortDay("en", day), shortDay("de", day)},
				Link:  has[key], Selected: key == selected,
			}
		}
		c.Weeks = append(c.Weeks, week)
	}
	return c
}

// isoMonthSpan is monthSpan in ISO 8601: "2026-12", or "2026-12 – 2027-01".
func isoMonthSpan(first, last time.Time) string {
	from, to := first.Format("2006-01"), last.Format("2006-01")
	if from == to {
		return from
	}
	return from + " – " + to
}

// monthSpan names the month of first, or both months when last is in a later one.
func monthSpan(lang string, first, last time.Time) string {
	from, to := months[lang][first.Month()-1], months[lang][last.Month()-1]
	if from == to {
		return from
	}
	return from + " – " + to
}
