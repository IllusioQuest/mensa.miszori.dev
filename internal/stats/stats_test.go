package stats

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func report(changes map[string]any) string {
	r := map[string]any{"v": 1}
	for name, values := range Fields {
		r[name] = values[0]
	}
	for k, v := range changes {
		if v == nil {
			delete(r, k)
		} else {
			r[k] = v
		}
	}
	b, _ := json.Marshal(r)
	return string(b)
}

func TestHandler(t *testing.T) {
	var counted []map[string]string
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	h := &Handler{Count: func(f map[string]string) { counted = append(counted, f) }, now: func() time.Time { return now }}
	post := func(body, fetchSite string) int {
		r := httptest.NewRequest(http.MethodPost, "/api/stats", strings.NewReader(body))
		if fetchSite != "" {
			r.Header.Set("Sec-Fetch-Site", fetchSite)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("Cache-Control %q", w.Header().Get("Cache-Control"))
		}
		return w.Code
	}

	if code := post(report(map[string]any{"diet": "vegan", "allergens": "yes"}), "same-origin"); code != http.StatusNoContent {
		t.Fatalf("valid report: status %d", code)
	}
	if len(counted) != 1 || counted[0]["diet"] != "vegan" || counted[0]["allergens"] != "yes" || len(counted[0]) != len(Fields) {
		t.Errorf("counted %v", counted)
	}
	for name, body := range map[string]string{
		"not JSON":             "hello",
		"other version":        report(map[string]any{"v": 2}),
		"no version":           report(map[string]any{"v": nil}),
		"field missing":        report(map[string]any{"diet": nil}),
		"unknown field":        report(map[string]any{"user": "abc123"}),
		"unknown value":        report(map[string]any{"diet": "pescetarian"}),
		"allergen names":       report(map[string]any{"allergens": []string{"gluten"}}),
		"number for a string":  report(map[string]any{"app": 1}),
		"too large":            report(map[string]any{"pad": strings.Repeat("x", 2000)}),
		"an array, not object": "[1]",
	} {
		if code := post(body, ""); code < 400 {
			t.Errorf("%s: status %d, want an error", name, code)
		}
	}
	if code := post(report(nil), "cross-site"); code != http.StatusForbidden {
		t.Errorf("cross-site report: status %d", code)
	}
	if len(counted) != 1 {
		t.Errorf("invalid reports were counted: %d", len(counted))
	}
}

func TestRateLimit(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	n := 0
	h := &Handler{Count: func(map[string]string) { n++ }, now: func() time.Time { return now }}
	post := func() int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/stats", strings.NewReader(report(nil))))
		return w.Code
	}
	for range burst {
		post()
	}
	if code := post(); code != http.StatusTooManyRequests {
		t.Errorf("past the burst: status %d", code)
	}
	now = now.Add(time.Second)
	if code := post(); code != http.StatusNoContent {
		t.Errorf("a second later: status %d", code)
	}
	if n != burst+1 {
		t.Errorf("%d counted, want %d", n, burst+1)
	}
}
