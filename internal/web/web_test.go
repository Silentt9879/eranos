package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

var app = fstest.MapFS{
	"index.html":                {Data: []byte("<!doctype html><title>Eranos</title>")},
	"assets/index-B2x9.js":      {Data: []byte("console.log(1)")},
	"assets/index-C7aa.css":     {Data: []byte("body{}")},
	"assets/fonts/x-1a2b.woff2": {Data: []byte("font")},
	"icon.svg":                  {Data: []byte("<svg/>")},
}

func newMux(t *testing.T) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := Register(mux, app); err != nil {
		t.Fatal(err)
	}
	return mux
}

func get(mux *http.ServeMux, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	return rec
}

// The home page and every group's page are the app's one page, which the
// browser checks for a new version each time.
func TestPagesAreTheApp(t *testing.T) {
	mux := newMux(t)
	for _, path := range []string{"/", "/g/7KQ2M4ZB5XWJ3N8RFT6HPVDCYA", "/index.html"} {
		rec := get(mux, path)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "<title>Eranos</title>") {
			t.Errorf("%s: %d %q", path, rec.Code, rec.Body)
		}
		if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
			t.Errorf("%s: Content-Type %q", path, got)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
			t.Errorf("%s: Cache-Control %q", path, got)
		}
	}
}

// A group's link holds its secret ID: the browser mustn't send it on to
// another site, and the page mustn't load anything from one.
func TestPagesKeepTheLinkHere(t *testing.T) {
	rec := get(newMux(t), "/g/7KQ2M4ZB5XWJ3N8RFT6HPVDCYA")
	h := rec.Header()
	if got := h.Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("Referrer-Policy %q", got)
	}
	if got := h.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options %q", got)
	}
	csp := h.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'self'", "script-src 'self'", "connect-src 'self'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("Content-Security-Policy %q lacks %q", csp, want)
		}
	}
}

// Assets are named by their contents, so they're kept for a year.
func TestAssetsAreKeptForAYear(t *testing.T) {
	mux := newMux(t)
	for path, want := range map[string]string{
		"/assets/index-B2x9.js":      "text/javascript; charset=utf-8",
		"/assets/index-C7aa.css":     "text/css; charset=utf-8",
		"/assets/fonts/x-1a2b.woff2": "font/woff2",
	} {
		rec := get(mux, path)
		if rec.Code != 200 {
			t.Errorf("%s: %d", path, rec.Code)
			continue
		}
		if got := rec.Header().Get("Content-Type"); got != want {
			t.Errorf("%s: Content-Type %q, want %q", path, got, want)
		}
		if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
			t.Errorf("%s: Cache-Control %q", path, got)
		}
		if rec.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("%s: no Content-Security-Policy", path)
		}
	}
	rec := get(mux, "/icon.svg")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/svg+xml" || rec.Header().Get("Cache-Control") != "public, max-age=3600" {
		t.Errorf("/icon.svg: %d %v", rec.Code, rec.Header())
	}
}

// Anything else is 404: no folder listings, nothing past a group's page,
// and a missing file's 404 is never cached, or a later build couldn't fix it.
func TestEverythingElseIsNotFound(t *testing.T) {
	mux := newMux(t)
	for _, path := range []string{
		"/assets/", "/assets/fonts", "/assets/fonts/", "/assets/missing.js", "/missing.svg",
		"/g/", "/g/7KQ2M4ZB5XWJ3N8RFT6HPVDCYA/expenses",
	} {
		rec := get(mux, path)
		if rec.Code != 404 {
			t.Errorf("%s: %d, want 404", path, rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != "" {
			t.Errorf("%s: a 404 with Cache-Control %q", path, got)
		}
	}
}

// Only GET: a page is never posted to.
func TestOnlyGet(t *testing.T) {
	rec := httptest.NewRecorder()
	newMux(t).ServeHTTP(rec, httptest.NewRequest("POST", "/g/7KQ2M4ZB5XWJ3N8RFT6HPVDCYA", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d, want 405", rec.Code)
	}
}

func TestNeedsAnIndex(t *testing.T) {
	if err := Register(http.NewServeMux(), fstest.MapFS{"assets/a.js": {}}); err == nil {
		t.Error("an app without index.html was accepted")
	}
}
