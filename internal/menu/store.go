package menu

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"
)

// Store keeps all known menus in memory and saves them to a JSON file, so a restart (or a
// menu website being down) does not leave the app empty.
//
// Dates are "YYYY-MM-DD" strings in Zurich time; they sort correctly as plain strings.
type Store struct {
	path string

	mu     sync.RWMutex
	data   storeData
	photos map[string]string // PhotoKey -> photo URL, for every dish in the store
	empty  []string          // menu pages without dishes, "canteen/meal"; not saved, see SetEmpty
	moved  string            // where Open moved an unreadable file, see Moved
}

// storeData is everything that gets written to the JSON file.
type storeData struct {
	// Version is the file's format, storeVersion when this code wrote it. Files written by
	// older code are brought up to date by migrations when they are opened.
	Version int `json:"version"`
	// Days maps date -> canteen id -> what that canteen serves that day.
	Days map[string]map[string]Day `json:"days"`
	// Updated records when each source last refreshed successfully, for /healthz.
	Updated map[string]time.Time `json:"updated"`
	// Details caches what FOOD2050 dish detail pages said, by page URL, so each page is
	// downloaded once (or until its photo appears, see refresh.go).
	Details map[string]Detail `json:"details"`
}

// Detail is what a FOOD2050 dish detail page adds to the weekly menu: prices, a photo and
// nutrition values.
type Detail struct {
	Prices    Prices     `json:"prices"`
	Photo     string     `json:"photo,omitempty"`
	Nutrition *Nutrition `json:"nutrition,omitempty"`
	// Dish is the (German) name of the dish the page was for when it was cached. A page's
	// address names a counter and a day, not a dish, so a canteen that swaps a planned dish
	// shows a different dish at the same address. Empty in entries cached before this field.
	Dish string `json:"dish,omitempty"`
	// Recheck means the photo was deleted at its source (see ForgetPhoto): the page is read
	// again on the next refresh, which usually finds the photo that replaced it. That refresh
	// starts right away (refresh.Refresher.PhotoGone).
	Recheck bool `json:"recheck,omitempty"`
}

// storeVersion is the format this code writes. To change the format, add a step to
// migrations and raise storeVersion, so files written by older code still open.
const storeVersion = 1

// migrations[v] turns a file of version v into version v+1.
var migrations = []func(*storeData){
	// 0 -> 1: cached detail pages were read without their nutrition values. Forgetting them
	// makes the next refresh read every page again.
	func(d *storeData) { d.Details = nil },
}

// Open loads the store from path. A missing file is fine: the store starts empty.
func Open(path string) (*Store, error) {
	s := &Store{path: path, data: storeData{
		Days:    map[string]map[string]Day{},
		Updated: map[string]time.Time{},
		Details: map[string]Detail{},
	}, photos: map[string]string{}}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		s.data.Version = storeVersion
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	// The file is only a cache of what the sources publish, so an unreadable one (cut short by
	// a crash or a full disk, say) is moved aside, and the store starts empty: the first
	// refresh fills it again within a minute.
	if err := json.Unmarshal(raw, &s.data); err != nil || s.data.Version < 0 {
		moved := fmt.Sprintf("%s.broken-%d", path, time.Now().Unix())
		if err := os.Rename(path, moved); err != nil {
			return nil, err
		}
		fresh, err := Open(path)
		if err != nil {
			return nil, err
		}
		fresh.moved = moved
		return fresh, nil
	}
	// A file from newer code (after a rollback) is used as it is: unknown fields are ignored.
	for ; s.data.Version < storeVersion; s.data.Version++ {
		migrations[s.data.Version](&s.data)
	}
	// Files written by older versions may lack a map.
	if s.data.Days == nil {
		s.data.Days = map[string]map[string]Day{}
	}
	if s.data.Updated == nil {
		s.data.Updated = map[string]time.Time{}
	}
	if s.data.Details == nil {
		s.data.Details = map[string]Detail{}
	}
	for _, canteens := range s.data.Days {
		for _, day := range canteens {
			s.indexPhotos(day)
		}
	}
	return s, nil
}

// Replace sets one canteen's menus for every date from..to (inclusive). Dates in that range
// that are missing from days, or empty, are removed: the source says nothing is served.
func (s *Store) Replace(canteen, from, to string, days map[string]Day) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for date := range s.data.Days {
		if date >= from && date <= to {
			delete(s.data.Days[date], canteen)
		}
	}
	for date, day := range days {
		if date < from || date > to || day.Empty() {
			continue
		}
		if s.data.Days[date] == nil {
			s.data.Days[date] = map[string]Day{}
		}
		s.data.Days[date][canteen] = day
		s.indexPhotos(day)
	}
}

// indexPhotos remembers the photo URLs of a day's dishes. Keys of menus that were replaced
// stay until the next Prune, which rebuilds the index.
func (s *Store) indexPhotos(day Day) {
	for _, meal := range []Meal{day.Lunch, day.Dinner} {
		for _, d := range meal.Dishes {
			if d.Photo != "" {
				s.photos[PhotoKey(d.Photo)] = d.Photo
			}
		}
	}
}

// PhotoURL returns the source URL of the photo with this key. Only photos of dishes in the
// store are known, so the photo handler cannot be used to fetch arbitrary URLs.
func (s *Store) PhotoURL(key string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	url, ok := s.photos[key]
	return url, ok
}

// MarkUpdated records a successful refresh of a source ("eth" or "food2050").
func (s *Store) MarkUpdated(source string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Updated[source] = at
}

// SetEmpty records the menu pages ("canteen/meal") that have loaded without dishes for several
// refreshes in a row. It is kept in memory only: the refresher works it out again after a
// restart.
func (s *Store) SetEmpty(pages []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.empty = slices.Clone(pages)
}

// Empty returns the pages recorded by SetEmpty.
func (s *Store) Empty() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.empty)
}

// Updated returns when each source last refreshed successfully.
func (s *Store) Updated() map[string]time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := map[string]time.Time{}
	for k, v := range s.data.Updated {
		out[k] = v
	}
	return out
}

// CachedDetail returns what a FOOD2050 detail page said last time it was fetched.
func (s *Store) CachedDetail(url string) (Detail, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.data.Details[url]
	return d, ok
}

// CacheDetail remembers what a FOOD2050 detail page said.
func (s *Store) CacheDetail(url string, d Detail) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Details[url] = d
}

// ForgetPhoto drops a photo that was deleted at its source from the cached detail pages that
// name it, and marks those pages to be read again (see Detail.Recheck). Until then their dishes
// keep the photo, which the photo handler answers with an error.
func (s *Store) ForgetPhoto(url string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for page, d := range s.data.Details {
		if d.Photo == url {
			d.Photo, d.Recheck = "", true
			s.data.Details[page] = d
		}
	}
}

// CanteensWithPhoto returns the ids of the canteens with a dish that has this photo, by its
// source URL, sorted.
func (s *Store) CanteensWithPhoto(url string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	has := func(d Dish) bool { return d.Photo == url }
	found := map[string]bool{}
	for _, canteens := range s.data.Days {
		for canteen, day := range canteens {
			if slices.ContainsFunc(day.Lunch.Dishes, has) || slices.ContainsFunc(day.Dinner.Dishes, has) {
				found[canteen] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(found))
}

// On returns every canteen's menu for one date. It returns a copy: a refresh may change the
// store while the page is being rendered, and Go maps must not be read and written at the
// same time. The Day values themselves are never changed after they are stored.
func (s *Store) On(date string) map[string]Day {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]Day, len(s.data.Days[date]))
	for canteen, day := range s.data.Days[date] {
		out[canteen] = day
	}
	return out
}

// Dates returns all dates that have at least one menu, sorted.
func (s *Store) Dates() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var dates []string
	for date, canteens := range s.data.Days {
		if len(canteens) > 0 {
			dates = append(dates, date)
		}
	}
	sort.Strings(dates)
	return dates
}

// Prune forgets menus before the given date and cached detail pages of those days, and
// rebuilds the photo index, so photos of dishes no longer on any menu become unknown (and
// their cached files can be deleted, see photos.Handler.Prune).
func (s *Store) Prune(before string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for date := range s.data.Days {
		if date < before {
			delete(s.data.Days, date)
		}
	}
	for url := range s.data.Details {
		// FOOD2050 detail URLs end in the date, e.g. ".../garden/2026-10-26".
		if len(url) >= 10 && url[len(url)-10:] < before {
			delete(s.data.Details, url)
		}
	}
	s.photos = map[string]string{}
	for _, canteens := range s.data.Days {
		for _, day := range canteens {
			s.indexPhotos(day)
		}
	}
}

// Moved returns where Open moved the store's file because it couldn't be read, or "" if it
// read it.
func (s *Store) Moved() string { return s.moved }

// Save writes the store to its file. It writes a temporary file, makes sure it is on disk,
// and renames it, so a crash or power cut never leaves a half-written file behind.
func (s *Store) Save() error {
	s.mu.RLock()
	raw, err := json.Marshal(s.data)
	s.mu.RUnlock()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	// Make the rename itself last. Some file systems can't sync a directory; the file is
	// complete either way, so that is not an error.
	if dir, err := os.Open(filepath.Dir(s.path)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}
