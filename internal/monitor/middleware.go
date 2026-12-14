package monitor

import (
	"io"
	"net/http"
	"strings"
	"time"
)

// Middleware counts every request next answers: its kind of route, its status and how long it
// took. Nothing else about the request is kept. Counting can never break a request: should it
// panic, the panic is dropped and the response is unaffected.
func (m *Monitor) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		finished := false
		defer func() {
			status := sw.status
			switch {
			case !finished:
				status = http.StatusInternalServerError // the handler panicked
			case status == 0:
				status = http.StatusOK // nothing written: net/http sends 200
			}
			func() {
				defer func() { _ = recover() }()
				m.observe(group(r.URL.Path), status, time.Since(start))
			}()
		}()
		next.ServeHTTP(sw, r)
		finished = true
	})
}

// group sorts a request path into its Group.
func group(path string) Group {
	switch {
	case path == "/":
		return GroupPage
	case strings.HasPrefix(path, "/static/"), path == "/favicon.ico":
		return GroupStatic
	case strings.HasPrefix(path, "/photos/"):
		return GroupPhotos
	case strings.HasPrefix(path, "/api/"):
		return GroupAPI
	case path == "/sw.js":
		return GroupSW
	case path == "/healthz":
		return GroupHealth
	case path == "/admin" || strings.HasPrefix(path, "/admin/"):
		return GroupAdmin
	}
	return GroupOther
}

// statusWriter remembers the status of a response.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// ReadFrom keeps the fast path http.ServeFile uses to send files (sendfile) when the
// underlying writer has it.
func (w *statusWriter) ReadFrom(r io.Reader) (int64, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if rf, ok := w.ResponseWriter.(io.ReaderFrom); ok {
		return rf.ReadFrom(r)
	}
	return io.Copy(w.ResponseWriter, r)
}

// Unwrap lets http.ResponseController reach the underlying writer (to flush, or to set
// deadlines).
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
