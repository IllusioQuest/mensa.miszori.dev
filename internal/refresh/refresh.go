// Package refresh keeps the menu store up to date: it asks every source for the current and
// next weeks on start, on every full hour, and whenever a canteen opens for lunch or dinner
// (canteens upload photos and last changes around then).
//
// A source that fails leaves the menus it delivered earlier untouched, so a website being
// down for a while only means slightly older data, never an empty app. The same goes for a
// FOOD2050 page that suddenly has no dishes for a week it had dishes for. A source that answers
// but has no menus at all for three weeks counts as failed too: that happens when its API or
// website changed, not because every canteen closed.
//
// The admin page can also start a refresh, of everything or only of some canteens (Fetch). And
// when a FOOD2050 canteen deletes a photo, usually to replace it, its menus are fetched again
// right away (PhotoGone).
package refresh

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mensaplan/internal/catalog"
	"mensaplan/internal/eth"
	"mensaplan/internal/food2050"
	"mensaplan/internal/menu"
	"mensaplan/internal/monitor"
	"mensaplan/internal/photos"
)

// Refresher holds everything a refresh needs.
type Refresher struct {
	Catalog  *catalog.Catalog
	Store    *menu.Store
	ETH      *eth.Client
	Food2050 *food2050.Client
	Photos   *photos.Handler  // optional: its cached photos are pruned after each refresh
	Monitor  *monitor.Monitor // optional: gets a summary of each refresh, for the admin page
	Zone     *time.Location   // Europe/Zurich
	Log      *slog.Logger

	emptyRuns map[string]int // "canteen/meal" -> refreshes in a row its FOOD2050 page had no dishes

	// The refresh running now, for Monitor. Only Once and what it calls write run; the detail
	// pages are read concurrently, so they are counted atomically.
	run     monitor.Run
	details struct{ fetched, cached, failed atomic.Int32 }

	// What FOOD2050's freshness depends on: when the last refresh of everything ended, and the
	// canteens that failed then and haven't loaded since.
	lastFull time.Time
	failing  map[string]bool

	mu      sync.Mutex
	asked   chan []string // a refresh asked for by Fetch, for Run; see requests
	waiting bool          // asked holds one
	running bool
	// Photos deleted at their source, by URL: each has its canteens fetched again once, however
	// often it is asked for. They are forgotten when they are on no menu any more.
	gone    map[string]bool
	refetch map[string]bool // the canteens to fetch again for them
	wake    chan struct{}   // tells Run that refetch has some; see wakes
}

// ErrBusy is Fetch's answer while a refresh is running.
var ErrBusy = errors.New("a refresh is running already")

// Fetch has Run refresh now: everything, or only the given targets (monitor.TargetETH or IDs of
// canteens on FOOD2050). It returns at once; Busy tells when the refresh is done.
func (r *Refresher) Fetch(only []string) error {
	for _, target := range only {
		if target != monitor.TargetETH && !slices.ContainsFunc(r.Catalog.Canteens, func(c catalog.Canteen) bool {
			return c.ID == target && len(c.Food2050) > 0
		}) {
			return fmt.Errorf("nothing to fetch for %q", target)
		}
	}
	asked := r.requests()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running || r.waiting {
		return ErrBusy
	}
	r.waiting = true
	asked <- only // has room: waiting was false
	return nil
}

// Busy reports whether a refresh is running or about to.
func (r *Refresher) Busy() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.running || r.waiting
}

// requests returns the channel Fetch asks Run through.
func (r *Refresher) requests() chan []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.asked == nil {
		r.asked = make(chan []string, 1)
	}
	return r.asked
}

// PhotoGone is told that a photo was deleted at its source (photos.Handler.Gone). It has Run
// fetch the photo's canteens on FOOD2050 again, after the refresh running now if there is one:
// the canteen usually replaced the photo, and the dish would otherwise stay without one until
// the next refresh. A canteen's page that goes on naming the deleted photo doesn't start
// another: from then on, only the refreshes on the timer look for a new one.
func (r *Refresher) PhotoGone(url string) {
	r.Store.ForgetPhoto(url)
	var canteens []string
	for _, id := range r.Store.CanteensWithPhoto(url) {
		if slices.ContainsFunc(r.Catalog.Canteens, func(c catalog.Canteen) bool { return c.ID == id && len(c.Food2050) > 0 }) {
			canteens = append(canteens, id)
		}
	}
	if len(canteens) == 0 {
		return
	}
	wake := r.wakes()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.gone[url] {
		return
	}
	if r.gone == nil {
		r.gone, r.refetch = map[string]bool{}, map[string]bool{}
	}
	r.gone[url] = true
	for _, id := range canteens {
		r.refetch[id] = true
	}
	select {
	case wake <- struct{}{}:
	default: // Run has been told already
	}
	r.Log.Info("photo deleted at its source, fetching its menus again", "canteens", canteens, "url", url)
}

// wakes returns the channel PhotoGone wakes Run through.
func (r *Refresher) wakes() chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.wake == nil {
		r.wake = make(chan struct{}, 1)
	}
	return r.wake
}

// toRefetch lists the canteens PhotoGone wants fetched again.
func (r *Refresher) toRefetch() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Sorted(maps.Keys(r.refetch))
}

// emptyAfter is how many refreshes in a row a FOOD2050 page must load without dishes before
// /healthz lists it as empty (one to three hours). FOOD2050 sometimes answers with empty weeks
// for a few minutes (seen around midnight), which shouldn't set off an alarm.
const emptyAfter = 3

// Run refreshes once, then on every full hour and at every opening time in today's menus, and
// when Fetch or PhotoGone asks for it, until ctx is cancelled.
func (r *Refresher) Run(ctx context.Context) {
	for {
		r.Once(ctx)
		// A refresh asked for doesn't move the next one: if that comes due meanwhile, it follows
		// right after.
		timer := time.NewTimer(time.Until(r.next(time.Now())))
		for due := false; !due; {
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case only := <-r.requests():
				r.refresh(ctx, monitor.Run{Manual: true, Only: only})
			case <-r.wakes():
				// None are left if another refresh has fetched them since.
				if only := r.toRefetch(); len(only) > 0 {
					r.refresh(ctx, monitor.Run{Photo: true, Only: only})
				}
			case <-timer.C:
				due = true
			}
		}
	}
}

// next is when the refresh after now is due: the next full hour, or the first time a canteen
// opens before that. A canteen that opened while the last refresh was running waits for the
// next one.
func (r *Refresher) next(now time.Time) time.Time {
	now = now.In(r.Zone)
	next := now.Truncate(time.Hour).Add(time.Hour) // Zurich's offsets are whole hours
	today := now.Format(time.DateOnly)
	for _, day := range r.Store.On(today) {
		for _, meal := range []menu.Meal{day.Lunch, day.Dinner} {
			if meal.From == "" || len(meal.Dishes) == 0 {
				continue
			}
			opens, err := time.ParseInLocation(time.DateOnly+" 15:04", today+" "+meal.From, r.Zone)
			if err == nil && opens.After(now) && opens.Before(next) {
				next = opens
			}
		}
	}
	return next
}

// weeks is how many weeks are fetched, starting with the current one. Menus are usually
// published one or two weeks ahead.
const weeks = 3

// Once refreshes all sources for the coming weeks, then saves the store.
func (r *Refresher) Once(ctx context.Context) { r.refresh(ctx, monitor.Run{}) }

// refresh fetches what run includes for the coming weeks, then saves the store.
func (r *Refresher) refresh(ctx context.Context, run monitor.Run) {
	r.mu.Lock()
	r.running = true
	if run.Manual {
		r.waiting = false
	}
	maps.DeleteFunc(r.refetch, func(canteen string, _ bool) bool { return run.Includes(canteen) })
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.running = false
		r.mu.Unlock()
	}()

	now := time.Now().In(r.Zone)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, r.Zone)
	monday := today.AddDate(0, 0, -((int(today.Weekday()) + 6) % 7))
	lastDay := monday.AddDate(0, 0, 7*weeks-1)

	started := time.Now()
	r.run = run
	r.run.Start = started
	r.details.fetched.Store(0)
	r.details.cached.Store(0)
	r.details.failed.Store(0)
	if run.Includes(monitor.TargetETH) {
		r.refreshETH(ctx, monday, lastDay)
	}
	r.refreshFood2050(ctx, monday)

	r.Store.Prune(today.AddDate(0, 0, -1).Format(time.DateOnly))
	r.mu.Lock()
	maps.DeleteFunc(r.gone, func(url string, _ bool) bool {
		_, onMenu := r.Store.PhotoURL(menu.PhotoKey(url))
		return !onMenu
	})
	r.mu.Unlock()
	if err := r.Store.Save(); err != nil {
		r.Log.Error("saving menus failed", "err", err)
	}
	if r.Photos != nil {
		if removed, err := r.Photos.Prune(); err != nil {
			r.Log.Error("pruning photos failed", "err", err)
		} else if removed > 0 {
			r.Log.Info("pruned photos of past dishes", "files", removed)
		}
	}
	r.Log.Info("refresh done", "manual", run.Manual, "photo", run.Photo, "only", run.Only, "took", time.Since(started).Round(time.Millisecond), "days", len(r.Store.Dates()))
	// A refresh cut short by shutting down would only show failures that aren't real.
	if r.Monitor != nil && ctx.Err() == nil {
		run := r.run
		run.Took = time.Since(started)
		run.DetailsFetched = int(r.details.fetched.Load())
		run.DetailsCached = int(r.details.cached.Load())
		run.DetailsFailed = int(r.details.failed.Load())
		r.Monitor.RecordRun(run)
	}
}

// refreshETH fetches every ETH canteen in one go (the API returns all facilities at once).
func (r *Refresher) refreshETH(ctx context.Context, from, to time.Time) {
	menus, err := r.ETH.Menus(ctx, from, to)
	if err == nil && len(menus) == 0 {
		err = errors.New("no menus at all")
	}
	if err != nil {
		r.Log.Warn("ETH refresh failed, keeping previous menus", "err", err)
		r.run.ETH = err.Error()
		return
	}
	for _, c := range r.Catalog.Canteens {
		if c.ETH != 0 {
			r.Store.Replace(c.ID, from.Format(time.DateOnly), to.Format(time.DateOnly), menus[c.ETH])
		}
	}
	r.Store.MarkUpdated("eth", time.Now())
}

// refreshFood2050 fetches each FOOD2050 canteen that r.run includes, week by week. A
// canteen-week is only replaced when all its pages loaded.
func (r *Refresher) refreshFood2050(ctx context.Context, monday time.Time) {
	full := len(r.run.Only) == 0
	type result struct {
		canteen   string
		weekStart time.Time
		days      map[string]menu.Day
	}
	var results []result
	dishes := 0
	var empty []emptyPage
	unsure := map[string]bool{}    // canteens whose pages didn't all load: emptiness unknown
	problem := map[string]string{} // canteen -> its first failed week, for Monitor
	for _, c := range r.Catalog.Canteens {
		if !r.run.Includes(c.ID) {
			unsure[c.ID] = true // not looked at
			continue
		}
		loaded := 0                 // weeks whose pages all loaded
		perPage := map[string]int{} // page URL -> dishes in those weeks
		for w := range weeks {
			weekStart := monday.AddDate(0, 0, 7*w)
			days, pageDishes, err := r.food2050Week(ctx, c, weekStart)
			if err != nil {
				r.Log.Warn("FOOD2050 refresh failed, keeping previous menus", "canteen", c.ID, "week", weekStart.Format(time.DateOnly), "err", err)
				if problem[c.ID] == "" {
					problem[c.ID] = "week " + weekStart.Format(time.DateOnly) + ": " + err.Error()
				}
				continue
			}
			if page := r.suddenlyEmpty(c, weekStart, pageDishes); page != nil {
				r.Log.Warn("FOOD2050 page suddenly has no dishes, keeping previous menus", "canteen", c.ID, "meal", page.Meal, "week", weekStart.Format(time.DateOnly), "url", page.URL)
				if problem[c.ID] == "" {
					problem[c.ID] = "week " + weekStart.Format(time.DateOnly) + ": " + page.Meal + " page suddenly has no dishes"
				}
				continue
			}
			if days != nil {
				loaded++
				results = append(results, result{c.ID, weekStart, days})
				for _, day := range days {
					dishes += len(day.Lunch.Dishes) + len(day.Dinner.Dishes)
				}
			}
			for page, n := range pageDishes {
				perPage[page] += n
			}
		}
		// A page that loads but has no dishes in any week has most likely moved: FOOD2050
		// sometimes moves a menu to a new address and leaves the old one empty.
		if loaded < weeks {
			unsure[c.ID] = true
			continue
		}
		for _, page := range c.Food2050 {
			if perPage[page.URL] == 0 {
				empty = append(empty, emptyPage{c.ID, page.Meal, page.URL})
			}
		}
	}
	r.run.Pages = slices.DeleteFunc(pageResults(r.Catalog, problem, empty), func(p monitor.Page) bool { return !r.run.Includes(p.Canteen) })
	// One canteen alone may well have no menus, e.g. in the holidays.
	if full && len(results) > 0 && dishes == 0 {
		r.Log.Warn("FOOD2050 refresh failed, keeping previous menus", "err", "no menus at all")
		r.run.Food2050 = "no menus at all"
		r.lastFull = time.Time{} // only another full refresh can make the source fresh again
		return
	}
	// Empty pages are logged at once, and listed by /healthz once they have been empty for
	// emptyAfter refreshes in a row. A page with dishes starts counting again; one whose canteen
	// failed to load keeps its count. Only the refreshes on the timer count: several in a few
	// minutes, by hand or for deleted photos, say nothing about the hours emptyAfter stands for.
	if r.emptyRuns == nil {
		r.emptyRuns = map[string]int{}
	}
	isEmpty := map[string]bool{}
	for _, p := range empty {
		key := p.canteen + "/" + p.meal
		isEmpty[key] = true
		if !r.run.Manual && !r.run.Photo {
			r.emptyRuns[key]++
		}
		r.Log.Warn("FOOD2050 canteen has no dishes, check its URL", "canteen", p.canteen, "meal", p.meal, "weeks", weeks, "refreshes", r.emptyRuns[key], "url", p.url)
	}
	var list []string
	for _, c := range r.Catalog.Canteens {
		for _, page := range c.Food2050 {
			key := c.ID + "/" + page.Meal
			if !isEmpty[key] && !unsure[c.ID] {
				delete(r.emptyRuns, key)
			}
			if r.emptyRuns[key] >= emptyAfter {
				list = append(list, key)
			}
		}
	}
	slices.Sort(list)
	r.Store.SetEmpty(list)
	for _, res := range results {
		r.Store.Replace(res.canteen, res.weekStart.Format(time.DateOnly), res.weekStart.AddDate(0, 0, 6).Format(time.DateOnly), res.days)
	}
	r.markFood2050(full, problem)
}

// markFood2050 marks FOOD2050 as updated after a refresh of everything without a problem, or
// after one that loaded the last canteens that had failed in the latest refresh of everything:
// the menus are then as fresh as that refresh.
func (r *Refresher) markFood2050(full bool, problem map[string]string) {
	if full {
		r.lastFull, r.failing = time.Now(), map[string]bool{}
		for canteen := range problem {
			r.failing[canteen] = true
		}
		if len(problem) == 0 {
			r.Store.MarkUpdated("food2050", r.lastFull)
		}
		return
	}
	before := len(r.failing)
	for _, canteen := range r.run.Only {
		if problem[canteen] == "" {
			delete(r.failing, canteen)
		}
	}
	if before > 0 && len(r.failing) == 0 && !r.lastFull.IsZero() {
		r.Store.MarkUpdated("food2050", r.lastFull)
	}
}

// emptyPage is a FOOD2050 page that loaded without dishes in any week.
type emptyPage struct{ canteen, meal, url string }

// pageResults lists how each FOOD2050 page did, for Monitor: failed if any week of its canteen
// failed (with the first error), empty if it had no dishes in any week, else ok.
func pageResults(cat *catalog.Catalog, problem map[string]string, empty []emptyPage) []monitor.Page {
	isEmpty := map[string]bool{}
	for _, e := range empty {
		isEmpty[e.canteen+"/"+e.meal] = true
	}
	var pages []monitor.Page
	for _, c := range cat.Canteens {
		for _, page := range c.Food2050 {
			p := monitor.Page{Canteen: c.ID, Meal: page.Meal, Result: monitor.PageOK}
			switch {
			case problem[c.ID] != "":
				p.Result, p.Err = monitor.PageFailed, problem[c.ID]
			case isEmpty[c.ID+"/"+page.Meal]:
				p.Result = monitor.PageEmpty
			}
			pages = append(pages, p)
		}
	}
	return pages
}

// suddenlyEmpty returns the first of a canteen's pages that has no dishes in the week starting
// at weekStart although the store has dishes for its meal in that week, or nil. Such a page is
// most likely a broken answer (FOOD2050's CDN has served empty copies of full pages for an
// hour), so the week counts as failed and keeps its menus. If the page stays empty, the source
// goes stale; a menu that really moved is noticed that way.
func (r *Refresher) suddenlyEmpty(c catalog.Canteen, weekStart time.Time, pageDishes map[string]int) *catalog.Food2050Page {
	for i, page := range c.Food2050 {
		if pageDishes[page.URL] > 0 {
			continue
		}
		for d := range 7 {
			day := r.Store.On(weekStart.AddDate(0, 0, d).Format(time.DateOnly))[c.ID]
			meal := day.Lunch
			if page.Meal == "dinner" {
				meal = day.Dinner
			}
			if len(meal.Dishes) > 0 {
				return &c.Food2050[i]
			}
		}
	}
	return nil
}

// food2050Week builds one canteen's menus for one week, and counts the dishes on each of its
// pages (by URL). It returns nil, nil, nil for canteens that are not on FOOD2050.
func (r *Refresher) food2050Week(ctx context.Context, c catalog.Canteen, weekStart time.Time) (map[string]menu.Day, map[string]int, error) {
	if len(c.Food2050) == 0 {
		return nil, nil, nil
	}
	days := map[string]menu.Day{}
	dishes := map[string]int{}
	for _, page := range c.Food2050 {
		items, err := r.Food2050.Week(ctx, page.URL, weekStart)
		if err != nil {
			return nil, nil, err
		}
		for _, list := range items {
			dishes[page.URL] += len(list)
		}
		now := time.Now().In(r.Zone)
		r.addDetails(ctx, items, now.Format(time.DateOnly), now.AddDate(0, 0, 1).Format(time.DateOnly))
		for date, list := range items {
			day := days[date]
			meal := &day.Lunch
			hours := c.Lunch
			if page.Meal == "dinner" {
				meal, hours = &day.Dinner, c.Dinner
			}
			meal.From, meal.To, _ = strings.Cut(hours, "-")
			for _, it := range list {
				meal.Dishes = append(meal.Dishes, it.Dish)
			}
			days[date] = day
		}
	}
	return days, dishes, nil
}

// addDetails fills in prices and photos from the dishes' detail pages, four pages at a time.
// Detail pages are cached in the store and normally downloaded only once. The exceptions:
//   - dishes for today or tomorrow: canteens upload photos shortly before or on the day, so
//     those pages are checked again on every refresh. Until then a page may already show the
//     photo from the last time the recipe was served, so having a photo doesn't mean it is
//     the day's.
//   - a different dish than the one cached: a page's address names a counter and a day, so a
//     swapped dish has the same address.
//   - dishes without prices: those aren't cached, so prices published later still show.
//   - pages whose photo was deleted at its source (menu.Detail.Recheck): the canteen usually
//     replaced it, and the page names the new one.
//
// A failed page leaves the dish with what was cached for it, if anything.
func (r *Refresher) addDetails(ctx context.Context, items map[string][]food2050.Item, today, tomorrow string) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for date, list := range items {
		for i := range list {
			it := &list[i]
			if it.DetailURL == "" {
				continue
			}
			name := it.Dish.Name.DE
			cached, ok := r.Store.CachedDetail(it.DetailURL)
			if ok && cached.Dish == name && !cached.Recheck && date != today && date != tomorrow {
				it.Dish.Prices, it.Dish.Photo, it.Dish.Nutrition = cached.Prices, cached.Photo, cached.Nutrition
				r.details.cached.Add(1)
				continue
			}
			// After a failure, use what was cached for this dish. Entries cached before
			// names were kept count too.
			fallback := ok && (cached.Dish == name || cached.Dish == "")
			wg.Add(1)
			go func() {
				defer wg.Done()
				slots <- struct{}{}
				defer func() { <-slots }()
				d, err := r.Food2050.Detail(ctx, it.DetailURL)
				if err != nil {
					r.details.failed.Add(1)
					r.Log.Debug("detail page failed", "url", it.DetailURL, "err", err)
					if fallback {
						it.Dish.Prices, it.Dish.Photo, it.Dish.Nutrition = cached.Prices, cached.Photo, cached.Nutrition
					}
					return
				}
				r.details.fetched.Add(1)
				it.Dish.Prices, it.Dish.Photo, it.Dish.Nutrition = d.Prices, d.Photo, d.Nutrition
				if d.Prices != (menu.Prices{}) {
					d.Dish = name
					r.Store.CacheDetail(it.DetailURL, d)
				}
			}()
		}
	}
	wg.Wait()
}
