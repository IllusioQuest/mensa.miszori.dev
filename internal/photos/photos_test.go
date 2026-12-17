package photos

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHandler(t *testing.T) {
	// A fake photo server: a large picture, and small images under /small/ (a logo, if the
	// source is one that sends logos).
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		side := 1400
		if strings.HasPrefix(r.URL.Path, "/small/") {
			side = 300
		}
		_ = jpeg.Encode(w, image.NewRGBA(image.Rect(0, 0, side, side*2/3)), nil)
	}))
	defer source.Close()

	known := map[string]string{
		"aa11": source.URL + "/photo",
		"bb22": source.URL + "/small/logos/sv",    // from a source that sends logos
		"dd44": source.URL + "/small/photos/soup", // a small real photo from another source
	}
	h := &Handler{
		Dir:         t.TempDir(),
		Lookup:      func(key string) (string, bool) { url, ok := known[key]; return url, ok },
		HTTP:        source.Client(),
		Allowed:     []string{source.URL + "/"},
		LogoSources: []string{source.URL + "/small/logos/"},
	}
	mux := http.NewServeMux()
	mux.Handle("GET /photos/{file}", h)
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}

	rec := get("/photos/aa11.jpg")
	if rec.Code != http.StatusOK {
		t.Fatalf("photo: status %d", rec.Code)
	}
	img, err := jpeg.Decode(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != Size || b.Dy() != Size {
		t.Errorf("thumbnail is %v, want %dx%d", b, Size, Size)
	}

	// The large photo was saved by the same download and keeps the original 3:2 shape. The
	// earlier names of the large photo get the same one.
	rec = get("/photos/aa11" + LargeSuffix + ".jpg")
	if rec.Code != http.StatusOK {
		t.Fatalf("large photo: status %d", rec.Code)
	}
	img, err = jpeg.Decode(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != LargeWidth || b.Dy() != LargeWidth*2/3 {
		t.Errorf("large photo is %v, want %dx%d", b, LargeWidth, LargeWidth*2/3)
	}
	for _, name := range []string{"aa11-large.jpg", "aa11-large2.jpg"} {
		if old := get("/photos/" + name); old.Code != http.StatusOK || !bytes.Equal(old.Body.Bytes(), rec.Body.Bytes()) {
			t.Errorf("%s, an earlier name of the large photo: status %d, or not the current photo", name, old.Code)
		}
	}

	for path, want := range map[string]int{
		"/photos/dd44.jpg":        http.StatusOK,
		"/photos/bb22.jpg":        http.StatusNotFound, // a logo, not a photo
		"/photos/cc33.jpg":        http.StatusNotFound, // not a dish on the menu
		"/photos/..%2Fetc.jpg":    http.StatusNotFound, // not a valid key
		"/photos/aa11.png":        http.StatusNotFound,
		"/photos/bb22-large.jpg":  http.StatusNotFound,
		"/photos/bb22-large2.jpg": http.StatusNotFound,
		"/photos/bb22-large3.jpg": http.StatusNotFound,
		"/photos/aa11-small.jpg":  http.StatusNotFound,
	} {
		if got := get(path).Code; got != want {
			t.Errorf("%s: status %d, want %d", path, got, want)
		}
	}
}

func TestTooLarge(t *testing.T) {
	// A picture whose header says 5100x5000 (25.5 megapixels) is refused before decoding.
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = jpeg.Encode(w, image.NewGray(image.Rect(0, 0, 5100, 5000)), nil)
	}))
	defer source.Close()
	h := &Handler{Dir: t.TempDir(), HTTP: source.Client(), Allowed: []string{source.URL},
		Lookup: func(string) (string, bool) { return source.URL, true }}
	if err := h.fetchOnce(source.URL, "aa"); err == nil {
		t.Error("a 25.5 megapixel image was accepted")
	}
}

func TestLargeCameraPhoto(t *testing.T) {
	// Sizes of photos canteens uploaded: 6000x3375 (20 megapixels) from a camera, 5712x4284
	// (24.5 megapixels) from an iPhone 17 Pro.
	for _, size := range []image.Rectangle{image.Rect(0, 0, 6000, 3375), image.Rect(0, 0, 5712, 4284)} {
		source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = jpeg.Encode(w, image.NewGray(size), nil)
		}))
		h := &Handler{Dir: t.TempDir(), HTTP: source.Client(), Allowed: []string{source.URL},
			Lookup: func(string) (string, bool) { return source.URL, true }}
		if err := h.fetchOnce(source.URL, "aa"); err != nil {
			t.Errorf("a %dx%d photo was refused: %v", size.Dx(), size.Dy(), err)
		}
		source.Close()
	}
}

func TestOneDownloadPerPhoto(t *testing.T) {
	var downloads atomic.Int32
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads.Add(1)
		_ = jpeg.Encode(w, image.NewRGBA(image.Rect(0, 0, 800, 600)), nil)
	}))
	defer source.Close()
	h := &Handler{Dir: t.TempDir(), HTTP: source.Client(), Allowed: []string{source.URL},
		Lookup: func(string) (string, bool) { return source.URL, true }}
	mux := http.NewServeMux()
	mux.Handle("GET /photos/{file}", h)

	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/photos/ab12.jpg", nil))
			if rec.Code != http.StatusOK {
				t.Errorf("status %d", rec.Code)
			}
		}()
	}
	wg.Wait()
	// Requests that arrive after the download finished are served from disk, so at most a
	// handful of downloads can happen; without deduplication it would be 20.
	if n := downloads.Load(); n != 1 {
		t.Errorf("%d downloads for one photo, want 1", n)
	}
}

func TestPrune(t *testing.T) {
	dir := t.TempDir()
	// cc.logo marks a dish no longer on the menu; aa.none is a marker of an earlier version,
	// aa-large.jpg the large photo in an earlier size.
	for _, name := range []string{"aa.jpg", "aa" + LargeSuffix + ".jpg", "aa-large.jpg", "aa.none", "bb.jpg", "bb" + LargeSuffix + ".jpg", "cc.logo"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h := &Handler{Dir: dir, Lookup: func(key string) (string, bool) { return "", key == "aa" }}
	removed, err := h.Prune()
	if err != nil {
		t.Fatal(err)
	}
	left, _ := os.ReadDir(dir)
	if removed != 5 || len(left) != 2 {
		t.Errorf("removed %d, %d files left; want 5 removed and aa's two photos kept", removed, len(left))
	}
}

// A photo saved before the large size changed has its thumbnail, but no large photo of the
// current size: asking for that downloads the photo again, and both sizes are there after.
func TestLargeOfAnEarlierSize(t *testing.T) {
	var downloads atomic.Int32
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads.Add(1)
		_ = jpeg.Encode(w, image.NewRGBA(image.Rect(0, 0, 1400, 1000)), nil)
	}))
	defer source.Close()
	dir := t.TempDir()
	for _, name := range []string{"aa11.jpg", "aa11-large.jpg"} { // the earlier sizes
		if err := os.WriteFile(filepath.Join(dir, name), []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h := &Handler{
		Dir: dir, HTTP: source.Client(), Allowed: []string{source.URL + "/"},
		Lookup: func(key string) (string, bool) { return source.URL + "/photo", key == "aa11" },
	}
	get := func(file string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/photos/"+file, nil)
		r.SetPathValue("file", file)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}

	if rec := get("aa11.jpg"); rec.Code != http.StatusOK || rec.Body.String() != "old" || downloads.Load() != 0 {
		t.Errorf("thumbnail: status %d, %d downloads; want the saved one, no download", rec.Code, downloads.Load())
	}
	rec := get("aa11" + LargeSuffix + ".jpg")
	if rec.Code != http.StatusOK || downloads.Load() != 1 {
		t.Fatalf("large photo: status %d, %d downloads; want 200 after one download", rec.Code, downloads.Load())
	}
	if img, err := jpeg.Decode(bytes.NewReader(rec.Body.Bytes())); err != nil || img.Bounds().Dx() != LargeWidth {
		t.Errorf("large photo: %v, err %v; want %d wide", img.Bounds(), err, LargeWidth)
	}
	if thumb, _ := os.ReadFile(filepath.Join(dir, "aa11.jpg")); string(thumb) == "old" {
		t.Error("the thumbnail wasn't saved again with the large photo")
	}
}

func TestOnlyAllowedSources(t *testing.T) {
	var asked int
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if r.URL.Path == "/elsewhere" {
			http.Redirect(w, r, "http://127.0.0.1:1/internal", http.StatusFound)
			return
		}
		_ = jpeg.Encode(w, image.NewRGBA(image.Rect(0, 0, 800, 600)), nil)
	}))
	defer source.Close()
	h := &Handler{Dir: t.TempDir(), HTTP: source.Client(), Allowed: []string{source.URL + "/photos/"},
		Lookup: func(string) (string, bool) { return "", true }}

	if err := h.fetchOnce(source.URL+"/other/1.jpg", "aa"); err == nil || asked != 0 {
		t.Errorf("a URL outside the allowed prefix was fetched (err %v, %d requests)", err, asked)
	}
	if err := h.fetchOnce(source.URL+"/photos/2.jpg", "bb"); err != nil {
		t.Errorf("an allowed URL failed: %v", err)
	}
	h.Allowed = []string{source.URL + "/elsewhere"}
	if err := h.fetchOnce(source.URL+"/elsewhere", "cc"); err == nil {
		t.Error("a redirect to another address was followed")
	}
}

func TestFailedPhotoWaits(t *testing.T) {
	var asked int
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		http.Error(w, "down", http.StatusInternalServerError)
	}))
	defer source.Close()
	var logged bytes.Buffer
	h := &Handler{Dir: t.TempDir(), HTTP: source.Client(), Allowed: []string{source.URL},
		Lookup: func(string) (string, bool) { return source.URL, true },
		Log:    slog.New(slog.NewTextHandler(&logged, nil))}
	for range 3 {
		if err := h.fetchOnce(source.URL, "aa"); err == nil {
			t.Fatal("a failing download succeeded")
		}
	}
	if asked != 1 {
		t.Errorf("the source was asked %d times within retryAfter, want 1", asked)
	}
	if n := strings.Count(logged.String(), "photo download failed"); n != 1 {
		t.Errorf("the failure was logged %d times, want 1:\n%s", n, &logged)
	}
	if !strings.Contains(logged.String(), "500 Internal Server Error") {
		t.Errorf("the log doesn't say why the download failed:\n%s", &logged)
	}
	// Retry doesn't wait.
	if err := h.Retry("aa"); err == nil || asked != 2 {
		t.Errorf("Retry: %v, the source was asked %d times, want 2", err, asked)
	}
	if f := h.Status().Failures; len(f) != 1 {
		t.Errorf("after a failed Retry: failures %+v", f)
	}
	h.Lookup = func(string) (string, bool) { return "", false }
	if err := h.Retry("bb"); err == nil || asked != 2 {
		t.Errorf("Retry of a photo not on the menus: %v, the source was asked %d times", err, asked)
	}
}

func TestBudget(t *testing.T) {
	b := &budget{free: 10}
	queued := func(n int) { // waits until n requests are waiting
		for {
			b.mu.Lock()
			waiting := len(b.waiting)
			b.mu.Unlock()
			if waiting == n {
				return
			}
			time.Sleep(time.Millisecond)
		}
	}
	none := func(got chan int, taken string) {
		select {
		case n := <-got:
			t.Fatalf("%d was handed out while %s of 10 were taken", n, taken)
		case <-time.After(20 * time.Millisecond):
		}
	}

	b.take(6)
	got := make(chan int, 2)
	go func() { b.take(8); got <- 8 }()
	queued(1)
	// 3 would fit next to the 6, but the 8 asked first, so it waits behind it.
	go func() { b.take(3); got <- 3 }()
	queued(2)
	none(got, "6")
	b.give(6)
	if n := <-got; n != 8 {
		t.Fatalf("%d went first, want 8", n)
	}
	none(got, "8")
	b.give(8)
	if n := <-got; n != 3 {
		t.Fatalf("got %d, want 3", n)
	}
}

// zeroWidthJPEG is a valid JPEG whose header says it is 0 pixels wide. Go decodes it without
// an error, as an empty image.
func zeroWidthJPEG(t *testing.T) []byte {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 16, 16)), nil); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	sof := bytes.Index(b, []byte{0xff, 0xc0}) // start of frame: length, precision, height, width
	if sof < 0 {
		t.Fatal("no SOF0 marker")
	}
	b[sof+7], b[sof+8] = 0, 0
	return b
}

// freed reports whether no download is running and no download slot is taken.
func freed(h *Handler) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.inFlight) == 0 && len(h.slots) == 0
}

// An image without pixels is refused, and doesn't keep its download slot.
func TestImageWithoutPixels(t *testing.T) {
	img := zeroWidthJPEG(t)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(img) }))
	defer source.Close()
	var logs bytes.Buffer
	h := &Handler{Dir: t.TempDir(), HTTP: source.Client(), Allowed: []string{source.URL},
		Lookup: func(string) (string, bool) { return source.URL + "/empty", true },
		Log:    slog.New(slog.NewTextHandler(&logs, nil))}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, photoRequest("ab12.jpg"))
	if rec.Code != http.StatusBadGateway {
		t.Errorf("status %d, want %d", rec.Code, http.StatusBadGateway)
	}
	if !strings.Contains(logs.String(), "has no pixels") {
		t.Errorf("not refused for having no pixels; log: %s", logs.String())
	}
	if !freed(h) {
		t.Error("the download still holds its slot")
	}
}

// A panic during a download (a bug in a decoder, say) fails that photo only: its slot is given
// back, and the requests for it are answered.
func TestPanicFreesSlot(t *testing.T) {
	h := &Handler{Dir: t.TempDir(), Allowed: []string{"https://photos.test/"},
		HTTP:   &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { panic("decoder bug") })},
		Lookup: func(key string) (string, bool) { return "https://photos.test/" + key, true }}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, key := range []string{"a1", "a2", "a3", "a4", "a5", "a6", "a1"} { // more than maxDownloads
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, photoRequest(key+".jpg"))
			if rec.Code != http.StatusBadGateway {
				t.Errorf("%s: status %d, want %d", key, rec.Code, http.StatusBadGateway)
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("requests still waiting after 5 s: slots were not given back")
	}
	if !freed(h) {
		t.Error("a download still holds its slot")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

// A photo its source no longer has (404) is reported to Gone, once per download; other
// failures aren't.
func TestGonePhoto(t *testing.T) {
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/deleted" {
			http.NotFound(w, r)
			return
		}
		http.Error(w, "down", http.StatusInternalServerError)
	}))
	defer source.Close()
	var gone []string
	h := &Handler{Dir: t.TempDir(), HTTP: source.Client(), Allowed: []string{source.URL},
		Gone: func(url string) { gone = append(gone, url) }}
	for range 2 {
		_ = h.fetchOnce(source.URL+"/deleted", "aa")
		_ = h.fetchOnce(source.URL+"/down", "bb")
	}
	if want := []string{source.URL + "/deleted"}; !slices.Equal(gone, want) {
		t.Errorf("Gone called with %q, want %q", gone, want)
	}
}

// Each download is counted once by its outcome, and photos that fail are listed by Status
// with the reason, while they are on the menus.
func TestCountAndStatus(t *testing.T) {
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			_ = jpeg.Encode(w, image.NewRGBA(image.Rect(0, 0, 600, 400)), nil)
		case "/deleted":
			http.NotFound(w, r)
		default:
			http.Error(w, "down", http.StatusInternalServerError)
		}
	}))
	defer source.Close()
	onMenu := map[string]bool{"aa": true, "bb": true, "cc": true}
	var counted []string
	h := &Handler{Dir: t.TempDir(), HTTP: source.Client(), Allowed: []string{source.URL},
		Lookup: func(key string) (string, bool) { return "", onMenu[key] },
		Count:  func(outcome string) { counted = append(counted, outcome) }}
	_ = h.fetchOnce(source.URL+"/ok", "aa")
	_ = h.fetchOnce(source.URL+"/ok", "aa") // already saved: no download
	_ = h.fetchOnce(source.URL+"/deleted", "bb")
	_ = h.fetchOnce(source.URL+"/down", "cc")
	_ = h.fetchOnce(source.URL+"/down", "cc") // tried again too soon: no download
	if want := []string{"downloaded", "gone", "failed"}; !slices.Equal(counted, want) {
		t.Errorf("counted %q, want %q", counted, want)
	}

	if _, err := h.Prune(); err != nil {
		t.Fatal(err)
	}
	s := h.Status()
	if s.Files != 2 || s.Bytes == 0 {
		t.Errorf("cache: %d files, %d bytes; want the thumbnail and the large photo", s.Files, s.Bytes)
	}
	if len(s.Failures) != 2 || s.Failures[0].Key != "cc" || !strings.Contains(s.Failures[0].Err, "500") || s.Failures[1].URL != source.URL+"/deleted" {
		t.Errorf("failures %+v, want cc (newest, 500) and bb", s.Failures)
	}
	delete(onMenu, "bb")
	if _, err := h.Prune(); err != nil {
		t.Fatal(err)
	}
	if s := h.Status(); len(s.Failures) != 1 || s.Failures[0].Key != "cc" {
		t.Errorf("failures after bb left the menus: %+v", s.Failures)
	}
}

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func photoRequest(file string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/photos/"+file, nil)
	r.SetPathValue("file", file)
	return r
}

// Long, narrow images are refused: resizing them needs far more memory than their pixel count
// suggests. Up to 4:1 is fine.
func TestLongNarrowPhoto(t *testing.T) {
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		size := map[string]image.Rectangle{"/tall": image.Rect(0, 0, 100, 500), "/wide": image.Rect(0, 0, 400, 100)}[r.URL.Path]
		_ = jpeg.Encode(w, image.NewRGBA(size), nil)
	}))
	defer source.Close()
	h := &Handler{Dir: t.TempDir(), HTTP: source.Client(), Allowed: []string{source.URL},
		Lookup: func(key string) (string, bool) {
			return map[string]string{"aa11": source.URL + "/tall", "bb22": source.URL + "/wide"}[key], true
		}}
	for file, want := range map[string]int{"aa11.jpg": http.StatusBadGateway, "bb22.jpg": http.StatusOK} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, photoRequest(file))
		if rec.Code != want {
			t.Errorf("%s: status %d, want %d", file, rec.Code, want)
		}
	}
}

// No photo within the limits needs more memory than the whole resize budget, so none waits
// for room that never comes.
func TestResizeMemory(t *testing.T) {
	for _, s := range [][2]int{{6124, 4082}, {4082, 6124}, {5000, 5000}, {2500, 10000}, {10000, 2500}} {
		if m := resizeMemory(s[0], s[1], 8); m > maxResizing {
			t.Errorf("%dx%d (16-bit) needs %d MB, more than the budget of %d MB", s[0], s[1], m>>20, maxResizing>>20)
		}
	}
}

// The large photo is never taller than wide: a portrait photo is cut to its middle square,
// a landscape or square one keeps its shape.
func TestLargePhotoShape(t *testing.T) {
	// A portrait photo with a white band in its middle third and black above and below.
	portrait := image.NewGray(image.Rect(0, 0, 1000, 3000))
	for y := 1000; y < 2000; y++ {
		for x := range 1000 {
			portrait.Pix[y*portrait.Stride+x] = 255
		}
	}
	photos := map[string]image.Image{
		"/portrait": portrait,
		"/square":   image.NewGray(image.Rect(0, 0, 1000, 1000)),
		"/wide":     image.NewGray(image.Rect(0, 0, 1600, 900)),
	}
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = jpeg.Encode(w, photos[r.URL.Path], &jpeg.Options{Quality: 100})
	}))
	defer source.Close()
	urls := map[string]string{"aa11": "/portrait", "bb22": "/square", "cc33": "/wide"}
	h := &Handler{Dir: t.TempDir(), HTTP: source.Client(), Allowed: []string{source.URL},
		Lookup: func(key string) (string, bool) { return source.URL + urls[key], true }}
	for key, want := range map[string]image.Point{"aa11": {828, 828}, "bb22": {828, 828}, "cc33": {828, 466}} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, photoRequest(key+LargeSuffix+".jpg"))
		img, err := jpeg.Decode(bytes.NewReader(rec.Body.Bytes()))
		if err != nil {
			t.Fatalf("%s: status %d, %v", urls[key], rec.Code, err)
		}
		if got := img.Bounds().Size(); got != want {
			t.Errorf("%s: large photo is %v, want %v", urls[key], got, want)
		}
		if key == "aa11" {
			// The middle square is all white: the crop is centred.
			for _, p := range []image.Point{{414, 5}, {414, 414}, {414, 822}} {
				if c := color.GrayModel.Convert(img.At(p.X, p.Y)).(color.Gray); c.Y < 200 {
					t.Errorf("portrait: pixel %v is %d, want white (the middle of the photo)", p, c.Y)
				}
			}
		}
	}
}

// pngChunk is one PNG chunk: length, type, data and checksum, which is wrong when bad is set.
func pngChunk(kind string, data []byte, bad bool) []byte {
	c := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
	c = append(append(c, kind...), data...)
	sum := crc32.ChecksumIEEE(c[4:])
	if bad {
		sum++
	}
	return binary.BigEndian.AppendUint32(c, sum)
}

// A PNG whose metadata has a wrong checksum, as FOOD2050 has sent, is still shown: browsers
// ignore the metadata, and so does the handler.
func TestPNGWithBrokenMetadata(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 400, 400))); err != nil {
		t.Fatal(err)
	}
	good := buf.Bytes()
	ihdrEnd := len(pngSignature) + 12 + 13 // IHDR has 13 bytes of data
	broken := append(append(append([]byte{}, good[:ihdrEnd]...), pngChunk("eXIf", []byte("MM\x00*"), true)...), good[ihdrEnd:]...)
	if _, err := png.Decode(bytes.NewReader(broken)); err == nil {
		t.Fatal("the test image is not broken: Go's decoder reads it as it is")
	}
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(broken) }))
	defer source.Close()
	h := &Handler{Dir: t.TempDir(), HTTP: source.Client(), Allowed: []string{source.URL},
		Lookup: func(string) (string, bool) { return source.URL, true }}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, photoRequest("aa11.jpg"))
	if rec.Code != http.StatusOK {
		t.Errorf("status %d, want 200", rec.Code)
	}
}

// stripPNG keeps what the decoder needs, transparency of a palette image included, and leaves
// anything that isn't a whole PNG as it is.
func TestStripPNG(t *testing.T) {
	pal := image.NewPaletted(image.Rect(0, 0, 2, 1), color.Palette{color.NRGBA{255, 0, 0, 255}, color.NRGBA{0, 0, 255, 0}})
	pal.Pix[1] = 1
	var buf bytes.Buffer
	if err := png.Encode(&buf, pal); err != nil {
		t.Fatal(err)
	}
	ihdrEnd := len(pngSignature) + 12 + 13
	withText := append(append(append([]byte{}, buf.Bytes()[:ihdrEnd]...), pngChunk("tEXt", []byte("a\x00b"), false)...), buf.Bytes()[ihdrEnd:]...)
	stripped := stripPNG(withText)
	if !bytes.Equal(stripped, buf.Bytes()) {
		t.Errorf("stripped PNG differs from the one without metadata")
	}
	img, err := png.Decode(bytes.NewReader(stripped))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, a := img.At(1, 0).RGBA(); a != 0 {
		t.Error("the transparent pixel lost its transparency")
	}
	for _, raw := range [][]byte{[]byte("not a png"), withText[:len(withText)-5]} {
		if got := stripPNG(raw); !bytes.Equal(got, raw) {
			t.Errorf("stripPNG changed %d bytes that aren't a whole PNG", len(raw))
		}
	}
}

func TestASCII(t *testing.T) {
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = jpeg.Encode(w, image.NewRGBA(image.Rect(0, 0, 1200, 800)), nil)
	}))
	defer source.Close()
	// Stands in for the real drawing: a PNG as wide as the photo it was drawn from.
	var drawn atomic.Int32
	draw := func(src, dst string, large bool) error {
		drawn.Add(1)
		f, err := os.Open(src)
		if err != nil {
			return err
		}
		defer f.Close()
		img, err := jpeg.Decode(f)
		if err != nil {
			return err
		}
		out, err := os.Create(dst)
		if err != nil {
			return err
		}
		defer out.Close()
		return png.Encode(out, image.NewRGBA(image.Rect(0, 0, img.Bounds().Dx(), 10)))
	}
	h := &Handler{Dir: t.TempDir(), HTTP: source.Client(), Allowed: []string{source.URL + "/"},
		Lookup: func(key string) (string, bool) { return source.URL + "/photo", key == "aa11" }}
	mux := http.NewServeMux()
	mux.Handle("GET /photos/{file}", h)
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}

	// Without a way to draw them, there are none: the page shows the photos instead.
	if rec := get("/photos/aa11" + ASCIISuffix + ".png"); rec.Code != http.StatusNotFound {
		t.Errorf("without ASCII: status %d, want 404", rec.Code)
	}

	h.ASCII = draw
	for _, c := range []struct {
		file  string
		width int
	}{
		{"aa11" + ASCIISuffix + ".png", Size},
		{"aa11" + ASCIISuffix + "-large.png", LargeWidth},
	} {
		for range 2 { // drawn once, then served from the saved file
			rec := get("/photos/" + c.file)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s: status %d", c.file, rec.Code)
			}
			img, err := png.Decode(bytes.NewReader(rec.Body.Bytes()))
			if err != nil {
				t.Fatalf("%s: %v", c.file, err)
			}
			if img.Bounds().Dx() != c.width {
				t.Errorf("%s drawn from a photo %d wide, want %d", c.file, img.Bounds().Dx(), c.width)
			}
		}
	}
	if n := drawn.Load(); n != 2 {
		t.Errorf("drawn %d times, want 2", n)
	}
	for _, file := range []string{"bb22" + ASCIISuffix + ".png", "aa11-ascii0.png", "aa11" + ASCIISuffix + "-small.png", "AA11" + ASCIISuffix + ".png"} {
		if rec := get("/photos/" + file); rec.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", file, rec.Code)
		}
	}

	// A failed drawing leaves nothing behind, and is tried again on the next request.
	h.ASCII = func(src, dst string, large bool) error {
		_ = os.WriteFile(dst, []byte("half"), 0o644)
		return os.ErrInvalid
	}
	_ = os.Remove(filepath.Join(h.Dir, "aa11"+ASCIISuffix+".png"))
	if rec := get("/photos/aa11" + ASCIISuffix + ".png"); rec.Code != http.StatusBadGateway {
		t.Errorf("failed drawing: status %d, want 502", rec.Code)
	}
	entries, _ := os.ReadDir(h.Dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ASCIISuffix+".png") {
			t.Errorf("failed drawing left %s", e.Name())
		}
	}

	// Pruning keeps the drawings of photos on the menus, of the current kind only.
	for _, name := range []string{"aa11-ascii0.png", "cc33" + ASCIISuffix + ".png"} {
		_ = os.WriteFile(filepath.Join(h.Dir, name), nil, 0o644)
	}
	if _, err := h.Prune(); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{
		"aa11" + ASCIISuffix + "-large.png": true,
		"aa11-ascii0.png":                   false,
		"cc33" + ASCIISuffix + ".png":       false,
	} {
		if _, err := os.Stat(filepath.Join(h.Dir, name)); (err == nil) != want {
			t.Errorf("after pruning, %s there: %v, want %v", name, err == nil, want)
		}
	}
}
