// The site for the browser tests: the real web server, with menus made up here instead of
// fetched from the canteens, so the tests don't depend on what the canteens publish (or on
// weekends and holidays without menus). Photos go through the real photo handler, from a
// made-up source in this program.
//
//	go run ./test/browser/site -addr 127.0.0.1:18090
//
// Photos are sent with Cache-Control: no-store, so the browser keeps no copy of its own: the
// tests see only what the offline worker saved. Pages come without Cloudflare's analytics,
// which the tests have no business reaching.
//
// The admin page is at /admin, without a login, recording the test site's own requests.
//
// It prints "ready <address>" once it listens. Besides the site, it answers a few addresses
// the tests use to change things:
//
//	POST /__test/change?day=YYYY-MM-DD   renames the first dish of that day ("... (changed)")
//	POST /__test/photo?day=YYYY-MM-DD    gives the dish of that day without a photo (the
//	                                     third lunch dish of the first canteen) one, as when a
//	                                     photo comes later; answers "photo <canteen> <day>"
//	POST /__test/mode?delay=ms           answers everything after that long
//	POST /__test/mode?down=1             drops every connection, as if offline
//	POST /__test/mode?hang=1             answers nothing, as iPhones in flight mode do: their
//	                                     requests wait instead of failing. Photos already on
//	                                     their way come only in part.
//	POST /__test/mode?photodelay=ms      answers the large photos after that long
//	POST /__test/mode?deployed=1         as after a deploy: the pages link another version of
//	                                     the static files, and their hashes change, those in
//	                                     /api/days too (their menus' hashes stay)
//	POST /__test/mode                    back to normal
//	GET  /__test/log                     the page and /api/days requests since the last call
//	                                     (pages fetched by app.js are marked " (app)")
//	GET  /__test/stats                   the usage reports counted since the last call, and
//	                                     the bodies of all reports POSTed (valid or not)
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mensaplan/internal/admin"
	"mensaplan/internal/ascii"
	"mensaplan/internal/catalog"
	"mensaplan/internal/menu"
	"mensaplan/internal/monitor"
	"mensaplan/internal/photos"
	"mensaplan/internal/stats"
	"mensaplan/internal/web"
)

// Days is how many days have menus, from today on.
const Days = 5

func main() {
	addr := flag.String("addr", "127.0.0.1:18090", "where to listen")
	flag.Parse()

	zone, err := time.LoadLocation("Europe/Zurich")
	if err != nil {
		log.Fatal(err)
	}
	cat, err := catalog.Load()
	if err != nil {
		log.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "mensaplan-browser-test-")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(dir)
	store, err := menu.Open(filepath.Join(dir, "menus.json"))
	if err != nil {
		log.Fatal(err)
	}

	// The photo source: a 1200x800 picture in a colour of its own for every address.
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := fnv.New32a()
		h.Write([]byte(r.URL.Path))
		v := h.Sum32()
		img := image.NewRGBA(image.Rect(0, 0, 1200, 800))
		draw.Draw(img, img.Bounds(), &image.Uniform{color.RGBA{uint8(v), uint8(v >> 8), uint8(v >> 16), 255}}, image.Point{}, draw.Src)
		_ = jpeg.Encode(w, img, nil)
	}))
	defer source.Close()

	fill(store, cat, zone, source.URL)
	store.MarkUpdated("eth", time.Now())
	store.MarkUpdated("food2050", time.Now())

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	photoHandler := &photos.Handler{
		Dir: filepath.Join(dir, "photos"), Lookup: store.PhotoURL, HTTP: source.Client(),
		Allowed: []string{source.URL + "/"}, Log: logger,
	}
	// The Informatiker mode's photos, as on the real site (helpers.mjs sets COLORTERM).
	if err := ascii.Works(photoHandler.Dir); err != nil {
		log.Printf("photos as ASCII art are off: %v", err)
	} else {
		photoHandler.ASCII = ascii.Draw
	}
	site := &web.Server{
		Catalog: cat, Store: store, Zone: zone, Log: logger, Release: "test",
		Photos: photoHandler, StaleAfter: 6 * time.Hour,
	}
	if err := writeHistory(filepath.Join(dir, "monitor.json"), zone); err != nil {
		log.Fatal(err)
	}
	mon, err := monitor.Open(filepath.Join(dir, "monitor.json"), zone)
	if err != nil {
		log.Fatal(err)
	}
	mon.Sample()
	recordRuns(mon, cat)
	mon.Logs = monitor.NewLogRing(slog.NewTextHandler(io.Discard, nil)) // not DiscardHandler: it takes no records at all
	logProblems(slog.New(mon.Logs), cat)
	// One usage report today, for the admin page's table: in English, nothing starred.
	mon.CountUsage(map[string]string{"app": "no", "lang": "en", "theme": "system", "stars": "0", "favourites": "0"})
	// A server error, for Acknowledge on the admin page.
	mon.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "photo unavailable", http.StatusBadGateway)
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/photos/aa.jpg", nil))
	t := &controls{store: store, catalog: cat, photoSource: source.URL}
	site.Stats = &stats.Handler{Count: t.countStats}
	site.Admin = &admin.Page{
		Monitor: mon, Photos: photoHandler, Store: store, Catalog: cat, Zone: zone, Release: "test",
		StaticVersion: site.StaticVersion(), StaleAfter: site.StaleAfter, Log: logger,
		Fetcher: &fetcher{mon: mon, catalog: cat},
	}
	t.site = mon.Middleware(site.Handler())

	listener, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("ready", listener.Addr())
	log.Fatal(http.Serve(listener, t))
}

// logProblems logs what a refresh does while a source is down, and a warning with a text of 600
// characters that can't be broken anywhere, for the admin page's list.
func logProblems(log *slog.Logger, cat *catalog.Catalog) {
	log.Warn("a long one", "err", strings.Repeat("x", 600))
	for _, c := range cat.Canteens {
		if len(c.Food2050) > 0 {
			for _, week := range []string{"2026-12-14", "2026-12-21", "2026-12-28"} {
				log.Warn("FOOD2050 refresh failed, keeping previous menus", "canteen", c.ID, "week", week, "err", "Get \"https://food2050.example/"+strings.Repeat(c.ID, 30)+"\": server misbehaving")
			}
		}
	}
}

// fetcher stands in for the menus' refresher, for the buttons under Manage: a refresh takes half
// a second and always goes well. It changes no menus.
type fetcher struct {
	mon     *monitor.Monitor
	catalog *catalog.Catalog
	busy    atomic.Bool
}

func (f *fetcher) Busy() bool { return f.busy.Load() }

func (f *fetcher) Fetch(only []string) error {
	if !f.busy.CompareAndSwap(false, true) {
		return errors.New("a refresh is running already")
	}
	go func() {
		defer f.busy.Store(false)
		run := monitor.Run{Start: time.Now(), Manual: true, Only: only, Took: 500 * time.Millisecond}
		time.Sleep(run.Took)
		for _, c := range f.catalog.Canteens {
			for _, p := range c.Food2050 {
				if run.Includes(c.ID) {
					run.Pages = append(run.Pages, monitor.Page{Canteen: c.ID, Meal: p.Meal, Result: monitor.PageOK})
				}
			}
		}
		f.mon.RecordRun(run)
	}()
	return nil
}

// writeHistory saves usage reports for the 35 days before today, as if the site had run then:
// on a Monday 10, a Tuesday 20, up to 70 on a Sunday, and 4 more in the latest week.
func writeHistory(path string, zone *time.Location) error {
	days := map[string]monitor.Day{}
	for i := 1; i <= 35; i++ {
		day := time.Now().In(zone).AddDate(0, 0, -i)
		n := 10 * ((int(day.Weekday())+6)%7 + 1)
		if i <= 7 {
			n += 4
		}
		days[day.Format(time.DateOnly)] = monitor.Day{Usage: map[string]int{"reports": n}}
	}
	data, err := json.Marshal(map[string]any{"version": 1, "days": days})
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// recordRuns records 45 refreshes for the admin page, one an hour up to now. In the latest, the
// first menu page had no dishes and the second failed; in the one before, ETH failed with a long
// error. All others went well.
func recordRuns(mon *monitor.Monitor, cat *catalog.Catalog) {
	const runs = 45
	for i := range runs {
		run := monitor.Run{Start: time.Now().Add(-time.Duration(runs-1-i) * time.Hour), Took: 30 * time.Second, DetailsFetched: 122, DetailsCached: 204}
		for _, c := range cat.Canteens {
			for _, p := range c.Food2050 {
				run.Pages = append(run.Pages, monitor.Page{Canteen: c.ID, Meal: p.Meal, Result: monitor.PageOK})
			}
		}
		if i == runs-1 {
			run.Pages[0].Result = monitor.PageEmpty
			run.Pages[1].Result, run.Pages[1].Err = monitor.PageFailed, "503 Service Unavailable"
		}
		if i == runs-2 {
			run.ETH = "eth: english menus: GET https://eth.example/cookpit-pub-services/v1/weeklyrotas?client-id=test&lang=en&rs-first=0&rs-size=50&valid-after=2026-12-14: " + strings.Repeat("x", 600) + " (the end)"
		}
		mon.RecordRun(run)
	}
}

// fill puts Days days of menus into the store: four canteens, each with three dishes for
// lunch and two for dinner, most of them with a photo.
func fill(store *menu.Store, cat *catalog.Catalog, zone *time.Location, photoSource string) {
	today := time.Now().In(zone)
	from := today.Format(time.DateOnly)
	to := today.AddDate(0, 0, Days-1).Format(time.DateOnly)
	diets := []string{"vegan", "vegetarian", "meat", "fish"}
	for c, canteen := range cat.Canteens[:4] {
		days := map[string]menu.Day{}
		for d := range Days {
			date := today.AddDate(0, 0, d).Format(time.DateOnly)
			dish := func(meal string, n int) menu.Dish {
				name := fmt.Sprintf("%s %s %d, day %d", canteen.ID, meal, n+1, d+1)
				dish := menu.Dish{
					Name: menu.Same(name), Description: menu.Same("With a side of test data"),
					Diet: diets[(c+n)%len(diets)], Allergens: []string{"gluten"},
					Prices: menu.Prices{Student: 6.5 + float64(n), Staff: 9, External: 11.5},
				}
				if n < 2 { // the third dish of a meal has no photo
					dish.Photo = photoSource + "/" + strconv.Itoa(c) + "/" + date + "/" + meal + strconv.Itoa(n) + ".jpg"
				}
				return dish
			}
			days[date] = menu.Day{
				Lunch:  menu.Meal{From: "11:00", To: "14:00", Dishes: []menu.Dish{dish("lunch", 0), dish("lunch", 1), dish("lunch", 2)}},
				Dinner: menu.Meal{From: "17:00", To: "23:59", Dishes: []menu.Dish{dish("dinner", 0), dish("dinner", 1)}},
			}
		}
		store.Replace(canteen.ID, from, to, days)
	}
}

// controls answers the tests' own addresses (see the top of this file) and passes everything
// else to the site, slowed down or dropped as the tests ask.
type controls struct {
	site        http.Handler
	store       *menu.Store
	catalog     *catalog.Catalog
	photoSource string

	mu         sync.Mutex
	delay      time.Duration
	photoDelay time.Duration
	down, hang bool
	deployed   bool
	hangSince  time.Time
	log        []string
	counted    []map[string]string // usage reports counted, see /__test/stats
	posted     []string            // bodies of every POST to /api/stats
}

func (c *controls) countStats(fields map[string]string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.counted = append(c.counted, fields)
}

func (c *controls) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/__test/change":
		c.change(w, r.URL.Query().Get("day"))
		return
	case "/__test/photo":
		c.photo(w, r.URL.Query().Get("day"))
		return
	case "/__test/mode":
		q := r.URL.Query()
		ms, _ := strconv.Atoi(q.Get("delay"))
		photoMS, _ := strconv.Atoi(q.Get("photodelay"))
		c.mu.Lock()
		c.delay, c.photoDelay = time.Duration(ms)*time.Millisecond, time.Duration(photoMS)*time.Millisecond
		if q.Has("hang") && !c.hang {
			c.hangSince = time.Now()
		}
		c.down, c.hang, c.deployed = q.Has("down"), q.Has("hang"), q.Has("deployed")
		c.mu.Unlock()
		return
	case "/__test/stats":
		c.mu.Lock()
		out := map[string]any{"counted": append([]map[string]string{}, c.counted...), "posted": append([]string{}, c.posted...)}
		c.counted, c.posted = nil, nil
		c.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
		return
	case "/api/stats":
		body, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
		c.mu.Lock()
		c.posted = append(c.posted, string(body))
		c.mu.Unlock()
		r.Body = io.NopCloser(bytes.NewReader(body))
	case "/__test/log":
		c.mu.Lock()
		entries := c.log
		c.log = nil
		c.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(append([]string{}, entries...))
		return
	}

	started := time.Now()
	c.mu.Lock()
	delay, down := c.delay, c.down
	if r.URL.Path == "/api/days" || r.URL.Path == "/" && r.URL.RawQuery != "" {
		entry := r.URL.RequestURI()
		if r.Header.Get("X-Mensaplan-Page") == "1" {
			entry += " (app)"
		}
		c.log = append(c.log, entry)
	}
	c.mu.Unlock()
	if down {
		if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
			conn.Close()
		}
		return
	}
	time.Sleep(delay)
	if strings.HasPrefix(r.URL.Path, "/photos/") && strings.Contains(r.URL.Path, "-large") {
		c.mu.Lock()
		photoDelay := c.photoDelay
		c.mu.Unlock()
		time.Sleep(photoDelay)
	}
	c.mu.Lock()
	hang, under, deployed := c.hang, started.Before(c.hangSince), c.deployed
	c.mu.Unlock()
	if hang {
		// A photo already on its way starts to come, then stops; anything else gets no answer.
		if under && strings.HasPrefix(r.URL.Path, "/photos/") {
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("Content-Length", "100000")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte{0xff, 0xd8, 0xff})
			_ = http.NewResponseController(w).Flush()
		}
		<-r.Context().Done()
		return
	}
	switch {
	case strings.HasPrefix(r.URL.Path, "/photos/"):
		w = &noStore{ResponseWriter: w}
	case r.URL.Path == "/":
		rewrite(w, r, c.site, func(body []byte) []byte {
			body = withoutAnalytics(body)
			if deployed {
				body = staticVersion.ReplaceAll(body, []byte("${1}0"))
				body = pageHash.ReplaceAll(body, []byte("${1}0"))
			}
			return body
		})
		return
	case r.URL.Path == "/api/days" && deployed:
		rewrite(w, r, c.site, func(body []byte) []byte { return dayHash.ReplaceAll(body, []byte("${1}0")) })
		return
	}
	c.site.ServeHTTP(w, r)
}

// analytics is Cloudflare's analytics script in a page (see templates/page.html).
var analytics = regexp.MustCompile(`<script[^>]*static\.cloudflareinsights\.com[^>]*></script>`)

// withoutAnalytics leaves Cloudflare's analytics script out of a page.
func withoutAnalytics(page []byte) []byte {
	if !analytics.Match(page) && bytes.Contains(page, []byte("<html")) {
		log.Fatal("no analytics script in the page: update the analytics pattern")
	}
	return analytics.ReplaceAll(page, nil)
}

// After a deploy (see the top of this file), the version in the links to static files, the
// page's hash and those in /api/days get a 0 added: different, and still hexadecimal.
var (
	staticVersion = regexp.MustCompile(`(/static/[^"?]+\?v=[0-9a-f]+)`)
	pageHash      = regexp.MustCompile(`(data-hash="[0-9a-f]+)`)
	dayHash       = regexp.MustCompile(`("\d{4}-\d{2}-\d{2}": *"[0-9a-f]+)`)
)

// rewrite serves what the site answers, with its body changed by change.
func rewrite(w http.ResponseWriter, r *http.Request, site http.Handler, change func([]byte) []byte) {
	page := httptest.NewRecorder()
	site.ServeHTTP(page, r)
	body := page.Body.Bytes()
	if page.Code == http.StatusOK {
		body = change(body)
	}
	for name, values := range page.Header() {
		w.Header()[name] = values
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(page.Code)
	_, _ = w.Write(body)
}

// noStore sends a response with Cache-Control: no-store, whatever the handler set.
type noStore struct {
	http.ResponseWriter
	wrote bool
}

func (w *noStore) WriteHeader(code int) {
	if !w.wrote {
		w.wrote = true
		w.Header().Set("Cache-Control", "no-store")
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *noStore) Write(b []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

// change renames the first lunch and dinner dish of a day's first canteen, so the day's page
// changes.
func (c *controls) change(w http.ResponseWriter, day string) {
	menus := c.store.On(day)
	for _, canteen := range c.catalog.Canteens {
		d, ok := menus[canteen.ID]
		if !ok {
			continue
		}
		lunch := append([]menu.Dish{}, d.Lunch.Dishes...)
		dinner := append([]menu.Dish{}, d.Dinner.Dishes...)
		lunch[0].Name = menu.Same(lunch[0].Name.EN + " (changed)")
		dinner[0].Name = menu.Same(dinner[0].Name.EN + " (changed)")
		d.Lunch.Dishes, d.Dinner.Dishes = lunch, dinner
		c.store.Replace(canteen.ID, day, day, map[string]menu.Day{day: d})
		fmt.Fprintln(w, "changed", canteen.ID, day)
		return
	}
	http.Error(w, "no menus on "+day, http.StatusNotFound)
}

// photo gives the third lunch dish of a day's first canteen, the one without a photo, a photo,
// so the day's page changes by that photo only.
func (c *controls) photo(w http.ResponseWriter, day string) {
	menus := c.store.On(day)
	for _, canteen := range c.catalog.Canteens {
		d, ok := menus[canteen.ID]
		if !ok {
			continue
		}
		lunch := append([]menu.Dish{}, d.Lunch.Dishes...)
		lunch[2].Photo = c.photoSource + "/later/" + day + ".jpg"
		d.Lunch.Dishes = lunch
		c.store.Replace(canteen.ID, day, day, map[string]menu.Day{day: d})
		fmt.Fprintln(w, "photo", canteen.ID, day)
		return
	}
	http.Error(w, "no menus on "+day, http.StatusNotFound)
}
