// Package photos serves dish photos in two sizes: a small square thumbnail for the dish list
// and a large one for an opened dish, in the photo's original shape but never taller than wide
// (a portrait photo is cropped to its middle square).
//
// The sources' photos are large (ETH 1920x1280, UZH about 1400x1400, a few hundred KB each),
// far too big for a phone. The first request for a photo downloads it once and saves both
// sizes on disk; every later request is served from those files.
//
// Pages link to /photos/<key>.jpg (thumbnail) and /photos/<key>-large3.jpg (see LargeSuffix),
// where key is menu.PhotoKey of the source URL. The handler only fetches URLs it can look up by key, i.e.
// photos of dishes on the menus, so it cannot be abused to download arbitrary addresses.
package photos

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png" // sources may send PNG or WebP instead of JPEG
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Size is the thumbnail edge length in pixels: three times the 56px it is shown at, so it
// stays sharp on high-density phone screens.
const Size = 168

// LargeWidth is the width of the large photo: an opened dish shows it nearly as wide as a
// phone screen (about 350px), so this is sharp at well over twice that. With LargeQuality,
// such a photo is about 75 KB, little more than half of one 1080 pixels wide at quality 80,
// which phones download for every dish on every day they keep for offline use.
const LargeWidth = 828

// Quality and LargeQuality are the JPEG qualities of the thumbnail and the large photo.
const (
	Quality      = 80
	LargeQuality = 75
)

// LargeSuffix ends the large photo's name (<key>-large3.jpg). Its number goes up whenever
// the large photo's size, shape or quality change: browsers keep a photo for a month and the
// offline copies for as long as a page shows it, so only a new name makes them fetch the new
// one. The earlier names, -large and -large2 (before portrait photos were cropped), are still
// answered with the current photo.
const LargeSuffix = "-large3"

// ASCIISuffix marks a photo drawn as ASCII art, for the page's hidden Informatiker mode:
// /photos/<key>-ascii1.png is the thumbnail drawn so, /photos/<key>-ascii1-large.png the large
// photo. They are drawn from the saved photos by Handler.ASCII, on the first request for each,
// and saved next to them. Like LargeSuffix's, its number goes up whenever the drawing changes,
// so browsers fetch the new one.
const ASCIISuffix = "-ascii1"

// oldLargeSuffixes are the names of earlier sizes, answered like LargeSuffix; their files
// are deleted by Prune.
var oldLargeSuffixes = []string{"-large", "-large2"}

// minSide sorts out placeholders: for some dishes ETH returns a small caterer logo instead of
// a photo. The logos seen so far are 326 pixels on their short side, the smallest real ETH
// photos 365. Only sources listed in Handler.LogoSources are checked: UZH sends real photos
// as small as 480x270.
const minSide = 350

// Limits for what a source may send. Decoding needs about 4 bytes per pixel, so a huge image
// could use gigabytes of memory. Most real photos are 2-3 megapixels, but canteens also upload
// straight from phones, tablets and cameras: 12 to 24.5 megapixels (an iPhone 17 Pro's 5712 x
// 4284) and a few MB have been seen.
const (
	maxBytes  = 15 << 20   // 15 MB
	maxPixels = 25_000_000 // e.g. 6124 x 4082
)

// retryAfter is how long a photo whose download failed is not tried again: every request for
// it would otherwise start a new download from a source that is failing.
const retryAfter = 5 * time.Minute

// maxDownloads is how many photos are downloaded at the same time. The first visit to a page
// asks for dozens of photos at once; the rest wait their turn.
const maxDownloads = 4

// maxAspect is how many times longer one side of a photo may be than the other. Dish photos
// are between 1:1 and about 16:9 (or 9:16 before cropping), so a longer image is refused.
const maxAspect = 4

// resizeMemory estimates the memory, in bytes, that decoding a w x h photo and making both
// sizes of it needs: the decoded image (4 bytes per pixel, 8 for 16-bit images), the resizer's
// temporary buffer for each size (32 bytes per output column and source row) and the outputs.
// Both sizes are made from at most side (the shorter side) rows: a portrait photo is cropped.
func resizeMemory(w, h, bytesPerPixel int) int {
	side := min(w, h)
	largeW := min(w, LargeWidth)
	largeH := (side*largeW + w/2) / w
	return w*h*bytesPerPixel + largeW*side*32 + largeW*largeH*4 + Size*side*32 + Size*Size*4
}

// maxResizing is how much memory (as estimated by resizeMemory) decoding and resizing may use
// at the same time: three of the largest photos allowed, or four phone photos (as many as are
// downloaded at a time). Without it, four of the largest at once used up to 1.85 GB of memory.
// With it, in a container with the limits of docker-compose.yml, 12 photos asked for at once
// peaked at about 850 MiB when 6124 x 4082 JPEGs and at about 1000 MiB when 2500 x 10000 PNGs
// (the tallest allowed). No photo within maxPixels and maxAspect needs more than this.
var maxResizing = 3 * resizeMemory(6124, 4082, 4)

var (
	errNotAPhoto      = errors.New("image is a placeholder, not a photo")
	errRecentlyFailed = errors.New("photo download failed recently")
	errGone           = errors.New("photo no longer at its source")
)

// Handler serves GET /photos/{file}, where file is "<key>.jpg" or "<key>-large3.jpg" (or an
// earlier name of the large photo, see LargeSuffix), or one of those drawn as ASCII art,
// "<key>-ascii1.png" or "<key>-ascii1-large.png" (see ASCIISuffix).
type Handler struct {
	Dir    string                                 // where thumbnails are cached
	Lookup func(key string) (url string, ok bool) // source URL of a photo key (menu.Store.PhotoURL)
	HTTP   *http.Client
	// Allowed lists the URL prefixes photos may be downloaded from, redirects included. The
	// URLs come from the menu sources; this keeps a broken or hostile source from making the
	// server request other addresses, such as ones inside the Docker network.
	Allowed []string
	// LogoSources lists the URL prefixes whose small images are logos rather than photos
	// (see minSide). Images from other sources are shown whatever their size.
	LogoSources []string
	Log         *slog.Logger // optional: gets the reason of each failed download
	// Gone, if set, is called with a photo's source URL when the source answers 404: the
	// photo was deleted there, usually because the canteen replaced it. The menus can then
	// look up the dish's current photo (refresh.Refresher.PhotoGone).
	Gone func(url string)
	// ASCII, if set, draws a saved photo as ASCII art (see ASCIISuffix): it reads the JPEG at
	// src, the thumbnail or (large) the large photo, and writes a PNG to dst. It is called once
	// per file and one at a time. Without it, ASCII photos are not found, and the page shows the
	// photos themselves instead.
	ASCII func(src, dst string, large bool) error
	// Count, if set, is called once for every download with its outcome: "downloaded",
	// "gone" (404), "logo" (a placeholder, not a photo) or "failed" (see monitor.CountPhoto).
	Count func(outcome string)

	drawing  sync.Mutex // held while ASCII draws a photo
	mu       sync.Mutex
	inFlight map[string]*download // photos being downloaded right now, by key
	failed   map[string]Failure   // the last failed download of a photo, by key
	files    int                  // photo files on disk after the last Prune
	bytes    int64                // their size
	slots    chan struct{}        // one per running download, at most maxDownloads
	resizing *budget              // memory used for resizing, at most maxResizing
}

// budget hands out a limited amount (here: bytes of memory) in the order it was asked for, so
// a large photo waiting for room is not overtaken by small ones again and again.
type budget struct {
	mu      sync.Mutex
	free    int
	waiting []*waiter
}

type waiter struct {
	n     int
	ready chan struct{}
}

// take waits until n is free and takes it. n must not be more than the whole budget.
func (b *budget) take(n int) {
	b.mu.Lock()
	if len(b.waiting) == 0 && n <= b.free {
		b.free -= n
		b.mu.Unlock()
		return
	}
	w := &waiter{n: n, ready: make(chan struct{})}
	b.waiting = append(b.waiting, w)
	b.mu.Unlock()
	<-w.ready
}

// give returns n, and lets the waiters through that now fit, first come first served.
func (b *budget) give(n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.free += n
	for len(b.waiting) > 0 && b.waiting[0].n <= b.free {
		w := b.waiting[0]
		b.waiting = b.waiting[1:]
		b.free -= w.n
		close(w.ready)
	}
}

// download is one photo being fetched; requests for the same photo wait for it instead of
// downloading it again.
type download struct {
	done chan struct{}
	err  error
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	file := r.PathValue("file")
	if name, ok := strings.CutSuffix(file, ".png"); ok {
		h.serveASCII(w, r, name)
		return
	}
	name, ok := strings.CutSuffix(file, ".jpg")
	key, large := largeKey(name)
	if !ok || !validKey(key) {
		http.NotFound(w, r)
		return
	}
	path := h.photoPath(key, large)
	if !h.available(w, r, key, path) {
		return
	}
	// A key always stands for the same source URL, so browsers may keep it for a long time.
	w.Header().Set("Cache-Control", "public, max-age=2592000, immutable")
	http.ServeFile(w, r, path)
}

// photoPath is where the thumbnail of key is saved, or with large its large photo.
func (h *Handler) photoPath(key string, large bool) string {
	if large {
		return filepath.Join(h.Dir, key+LargeSuffix+".jpg")
	}
	return filepath.Join(h.Dir, key+".jpg")
}

// available makes sure the photo of key is saved at path, downloading it if it isn't yet. If
// that fails, it answers the request with the reason and returns false.
func (h *Handler) available(w http.ResponseWriter, r *http.Request, key, path string) bool {
	none := filepath.Join(h.Dir, key+".logo") // marks keys that turned out not to be photos
	if _, err := os.Stat(none); err == nil {
		http.NotFound(w, r)
		return false
	}
	if _, err := os.Stat(path); err == nil {
		return true
	}
	url, known := h.Lookup(key)
	if !known {
		http.NotFound(w, r)
		return false
	}
	err := h.fetchOnce(url, key)
	if errors.Is(err, errNotAPhoto) {
		_ = os.WriteFile(none, nil, 0o644)
		http.NotFound(w, r)
		return false
	}
	if err != nil {
		http.Error(w, "photo unavailable", http.StatusBadGateway)
		return false
	}
	return true
}

// serveASCII answers /photos/<name>.png: a photo drawn as ASCII art (see ASCIISuffix), drawn
// from the saved photo on the first request and saved for the next ones.
func (h *Handler) serveASCII(w http.ResponseWriter, r *http.Request, name string) {
	key, large, ok := asciiKey(name)
	if !ok || !validKey(key) || h.ASCII == nil {
		http.NotFound(w, r)
		return
	}
	path := filepath.Join(h.Dir, name+".png")
	if _, err := os.Stat(path); err != nil {
		src := h.photoPath(key, large)
		if !h.available(w, r, key, src) {
			return
		}
		if err := h.draw(src, path, large); err != nil {
			if h.Log != nil {
				h.Log.Error("drawing photo as ASCII art failed", "key", key, "large", large, "err", err)
			}
			http.Error(w, "photo unavailable", http.StatusBadGateway)
			return
		}
	}
	w.Header().Set("Cache-Control", "public, max-age=2592000, immutable")
	http.ServeFile(w, r, path)
}

// draw has ASCII draw src into dst, one photo at a time. It draws into a temporary file first,
// so a half-written one is never served, and not at all if another request has drawn it
// meanwhile.
func (h *Handler) draw(src, dst string, large bool) (err error) {
	h.drawing.Lock()
	defer h.drawing.Unlock()
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("drawing %s: %v", src, p)
		}
	}()
	tmp := fmt.Sprintf("%s.%d.tmp", dst, time.Now().UnixNano())
	if err := h.ASCII(src, tmp, large); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// asciiKey reads the name of a photo drawn as ASCII art without its ".png": "<key>-ascii1" or
// "<key>-ascii1-large". ok is false for any other name, an earlier ASCIISuffix's included.
func asciiKey(name string) (key string, large, ok bool) {
	name, large = strings.CutSuffix(name, "-large")
	key, ok = strings.CutSuffix(name, ASCIISuffix)
	return key, large, ok
}

// fetchOnce makes sure each photo is downloaded once at a time, and at most maxDownloads
// photos in total.
func (h *Handler) fetchOnce(url, key string) (err error) {
	h.mu.Lock()
	if h.inFlight == nil {
		h.inFlight = map[string]*download{}
		h.slots = make(chan struct{}, maxDownloads)
		h.resizing = &budget{free: maxResizing}
	}
	if d, ok := h.inFlight[key]; ok {
		h.mu.Unlock()
		<-d.done
		return d.err
	}
	if f, ok := h.failed[key]; ok && time.Since(f.At) < retryAfter {
		h.mu.Unlock()
		return errRecentlyFailed
	}
	d := &download{done: make(chan struct{})}
	h.inFlight[key] = d
	slots := h.slots
	h.mu.Unlock()

	// Whatever happens below, even a panic while decoding a broken image, the requests waiting
	// for this photo are let go, and the download counts as failed or done.
	downloaded := false // false: another request had already saved it
	defer func() {
		if p := recover(); p != nil {
			d.err = fmt.Errorf("photo %s: %v", url, p)
			downloaded = true
		}
		failed := d.err != nil && !errors.Is(d.err, errNotAPhoto)
		h.mu.Lock()
		delete(h.inFlight, key)
		if failed {
			if h.failed == nil {
				h.failed = map[string]Failure{}
			}
			h.failed[key] = Failure{Key: key, URL: url, Err: d.err.Error(), At: time.Now()}
		} else {
			delete(h.failed, key)
		}
		h.mu.Unlock()
		close(d.done)
		// Logged here, once per download: the requests waiting for it and those turned away
		// until retryAfter has passed would only repeat it.
		if failed && h.Log != nil {
			h.Log.Error("photo download failed", "key", key, "url", url, "err", d.err)
		}
		if errors.Is(d.err, errGone) && h.Gone != nil {
			h.Gone(url)
		}
		if downloaded && h.Count != nil {
			h.Count(outcome(d.err))
		}
		err = d.err
	}()

	// Another request may have finished this photo between our caller's check and now. A
	// photo saved before the large size changed has a thumbnail but no large photo of the
	// current size: it is downloaded again.
	if !h.saved(key) {
		slots <- struct{}{}
		defer func() { <-slots }() // runs first, also after a panic
		d.err = h.fetch(url, key)
		downloaded = true
	}
	return d.err
}

// outcome names how a download ended, for Count.
func outcome(err error) string {
	switch {
	case err == nil:
		return "downloaded"
	case errors.Is(err, errGone):
		return "gone"
	case errors.Is(err, errNotAPhoto):
		return "logo"
	}
	return "failed"
}

// Failure is a photo whose last download failed.
type Failure struct {
	Key string
	URL string
	Err string
	At  time.Time
}

// Status is what the admin page shows about the photos.
type Status struct {
	Files    int       // photo files on disk after the last Prune (two per photo)
	Bytes    int64     // their size
	Failures []Failure // photos on the menus whose last download failed, newest first
}

// Status returns the photo cache's size and the photos that currently fail.
func (h *Handler) Status() Status {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := Status{Files: h.files, Bytes: h.bytes}
	for key, f := range h.failed {
		if h.Lookup != nil {
			if _, known := h.Lookup(key); !known {
				continue // no longer on any menu
			}
		}
		s.Failures = append(s.Failures, f)
	}
	slices.SortFunc(s.Failures, func(a, b Failure) int { return b.At.Compare(a.At) })
	return s
}

// Retry downloads a photo again now, also if its last download failed less than retryAfter ago.
func (h *Handler) Retry(key string) error {
	url, ok := h.Lookup(key)
	if !ok {
		return fmt.Errorf("no photo %q on the menus", key)
	}
	h.mu.Lock()
	delete(h.failed, key)
	h.mu.Unlock()
	return h.fetchOnce(url, key)
}

// saved reports whether both sizes of a photo are on disk.
func (h *Handler) saved(key string) bool {
	for _, name := range []string{key + ".jpg", key + LargeSuffix + ".jpg"} {
		if _, err := os.Stat(filepath.Join(h.Dir, name)); err != nil {
			return false
		}
	}
	return true
}

// largeKey splits the name of a photo file (without .jpg) into its key and whether it is the
// large photo, by its current or an earlier name.
func largeKey(name string) (key string, large bool) {
	for _, suffix := range append([]string{LargeSuffix}, oldLargeSuffixes...) {
		if key, ok := strings.CutSuffix(name, suffix); ok {
			return key, true
		}
	}
	return name, false
}

// allowed reports whether a photo may be downloaded from url.
func (h *Handler) allowed(url string) bool {
	return hasPrefix(url, h.Allowed)
}

func hasPrefix(url string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(url, prefix) {
			return true
		}
	}
	return false
}

// fetch downloads one photo and stores both sizes.
func (h *Handler) fetch(url, key string) error {
	if !h.allowed(url) {
		return fmt.Errorf("photo %s: not from an allowed source", url)
	}
	client := *h.HTTP
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !h.allowed(req.URL.String()) {
			return fmt.Errorf("photo %s: redirect to %s refused", url, req.URL)
		}
		return nil
	}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("photo %s: %s: %w", url, resp.Status, errGone)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("photo %s: %s", url, resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return fmt.Errorf("photo %s: %w", url, err)
	}
	if len(raw) > maxBytes {
		return fmt.Errorf("photo %s: larger than %d bytes", url, maxBytes)
	}
	raw = stripPNG(raw)
	// Check the dimensions in the header before decoding the pixels.
	config, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("photo %s: %w", url, err)
	}
	w, ht := config.Width, config.Height
	switch {
	case w <= 0 || ht <= 0:
		return fmt.Errorf("photo %s: %dx%d has no pixels", url, w, ht)
	case w*ht > maxPixels:
		return fmt.Errorf("photo %s: %dx%d is too large", url, w, ht)
	case w > maxAspect*ht || ht > maxAspect*w:
		return fmt.Errorf("photo %s: %dx%d is too long and narrow", url, w, ht)
	}
	// Wait until there is room to decode and resize it (see maxResizing). A 16-bit image takes
	// twice the memory once decoded.
	bytesPerPixel := 4
	switch config.ColorModel {
	case color.RGBA64Model, color.NRGBA64Model, color.Gray16Model:
		bytesPerPixel = 8
	}
	weight := min(resizeMemory(w, ht, bytesPerPixel), maxResizing)
	h.resizing.take(weight)
	defer h.resizing.give(weight)
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("photo %s: %w", url, err)
	}

	b := src.Bounds()
	// The header may promise pixels the data doesn't have (Go can't read a JPEG whose height
	// comes later in the file, and decodes it as 0 rows).
	if b.Dx() <= 0 || b.Dy() <= 0 {
		return fmt.Errorf("photo %s: %dx%d has no pixels", url, b.Dx(), b.Dy())
	}
	side := min(b.Dx(), b.Dy())
	if side < minSide && hasPrefix(url, h.LogoSources) {
		return errNotAPhoto
	}

	// Thumbnail: crop the largest centred square, then scale it down.
	crop := image.Rect(0, 0, side, side).Add(image.Pt(b.Min.X+(b.Dx()-side)/2, b.Min.Y+(b.Dy()-side)/2))
	thumb := image.NewRGBA(image.Rect(0, 0, Size, Size))
	draw.CatmullRom.Scale(thumb, thumb.Bounds(), src, crop, draw.Src, nil)

	// Large: the whole photo, scaled down to LargeWidth (never up). A portrait photo is cut to
	// the same centred square as the thumbnail: an opened dish is never taller than wide.
	whole := b
	if b.Dy() > b.Dx() {
		whole = crop
	}
	width := min(whole.Dx(), LargeWidth)
	height := (whole.Dy()*width + whole.Dx()/2) / whole.Dx() // rounded
	large := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.CatmullRom.Scale(large, large.Bounds(), src, whole, draw.Src, nil)

	if err := os.MkdirAll(h.Dir, 0o755); err != nil {
		return err
	}
	// The thumbnail is written last: pages only link to the large photo after showing the
	// thumbnail, so by then both exist.
	if err := save(large, filepath.Join(h.Dir, key+LargeSuffix+".jpg"), LargeQuality); err != nil {
		return err
	}
	return save(thumb, filepath.Join(h.Dir, key+".jpg"), Quality)
}

// save writes img as a JPEG of the given quality. It writes to a temporary name first so a
// half-written file is never served.
func save(img image.Image, path string, quality int) error {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.tmp", path, time.Now().UnixNano())
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Prune deletes cached photos whose key Lookup no longer knows, i.e. photos of dishes that
// are no longer on any menu, large photos of an earlier size (see LargeSuffix), photos drawn
// as ASCII art of an earlier kind (see ASCIISuffix), and temporary
// files left behind by a crash. It also counts the photos left, for Status.
func (h *Handler) Prune() (removed int, err error) {
	entries, err := os.ReadDir(h.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	files, size := 0, int64(0)
	for _, e := range entries {
		name := e.Name()
		stale := false
		if strings.HasSuffix(name, ".tmp") {
			info, err := e.Info()
			stale = err == nil && time.Since(info.ModTime()) > time.Hour
		} else if strings.HasSuffix(name, ".none") {
			// Markers of earlier versions, which also turned away small real photos: removed,
			// so those photos are tried again.
			stale = true
		} else if base, _, _ := strings.Cut(name, "."); strings.HasSuffix(name, ".png") {
			// Drawn as ASCII art: kept as long as its photo, unless drawn by an earlier
			// ASCIISuffix.
			key, _, ok := asciiKey(base)
			_, known := h.Lookup(key)
			stale = !ok || !known
		} else {
			key, large := largeKey(base)
			_, known := h.Lookup(key)
			stale = !known || large && base != key+LargeSuffix
		}
		// RemoveAll: what package ascii leaves behind after a crash is a folder.
		if stale && os.RemoveAll(filepath.Join(h.Dir, name)) == nil {
			removed++
			continue
		}
		if strings.HasSuffix(name, ".jpg") {
			if info, err := e.Info(); err == nil {
				files++
				size += info.Size()
			}
		}
	}
	h.mu.Lock()
	h.files, h.bytes = files, size
	for key := range h.failed {
		if _, known := h.Lookup(key); !known {
			delete(h.failed, key) // no longer on any menu
		}
	}
	h.mu.Unlock()
	return removed, nil
}

// pngSignature starts every PNG file.
const pngSignature = "\x89PNG\r\n\x1a\n"

// pngChunks are the parts of a PNG that Go's decoder reads. It skips all others (metadata such
// as EXIF, colour profiles and text) but still refuses the whole image when one of them has a
// wrong checksum, which browsers ignore: FOOD2050 has sent photos whose EXIF chunk was broken.
var pngChunks = map[string]bool{"IHDR": true, "PLTE": true, "tRNS": true, "IDAT": true, "IEND": true}

// stripPNG returns a PNG with only the chunks in pngChunks, so broken metadata can't spoil a
// photo. Anything else, and a PNG whose chunks don't add up, is returned as it is, for the
// decoder to judge.
func stripPNG(raw []byte) []byte {
	if !bytes.HasPrefix(raw, []byte(pngSignature)) {
		return raw
	}
	out := append(make([]byte, 0, len(raw)), pngSignature...)
	rest := raw[len(pngSignature):]
	for len(rest) >= 12 { // length, type and checksum take 12 bytes
		n := binary.BigEndian.Uint32(rest)
		if uint64(n) > uint64(len(rest)-12) {
			break
		}
		chunk, kind := rest[:12+n], string(rest[4:8])
		if pngChunks[kind] {
			out = append(out, chunk...)
		}
		if kind == "IEND" {
			return out
		}
		rest = rest[12+n:]
	}
	return raw
}

// validKey accepts only lowercase hex, so a key can never escape the cache folder.
func validKey(key string) bool {
	if key == "" || len(key) > 64 {
		return false
	}
	for _, r := range key {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}
