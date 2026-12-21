package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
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
	"sw.js":                     {Data: []byte("self.addEventListener('push', () => {})")},
	"manifest.webmanifest": {Data: []byte(`{"name":"Eranos","start_url":"/","id":"/","display":"standalone",` +
		`"icons":[{"src":"/icon-192.png","sizes":"192x192","type":"image/png"}]}`)},
}

func newMux(t *testing.T) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := Register(mux, app, nil); err != nil {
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
// browser checks for a new version each time, and no proxy may change.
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
		if got := rec.Header().Get("Cache-Control"); got != "no-cache, no-transform" {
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
	for _, want := range []string{"default-src 'self'", "script-src 'self'", "frame-ancestors 'none'",
		// The live updates' WebSocket, to this server only.
		"connect-src 'self' ws://example.com wss://example.com;"} {
		if !strings.Contains(csp, want) {
			t.Errorf("Content-Security-Policy %q lacks %q", csp, want)
		}
	}
}

// A page asked for by an odd name gets the policy without it, and only
// 'self' for the WebSocket.
func TestTheHostCantChangeThePolicy(t *testing.T) {
	mux := newMux(t)
	for host, want := range map[string]string{
		"127.0.0.1:8080":               "connect-src 'self' ws://127.0.0.1:8080 wss://127.0.0.1:8080;",
		"eranos.example":               "connect-src 'self' ws://eranos.example wss://eranos.example;",
		"evil.example;script-src *":    "connect-src 'self';",
		"[::1]:8080":                   "connect-src 'self';",
		"a.example wss://evil.example": "connect-src 'self';",
		"eranos.example:8080:9090":     "connect-src 'self';",
	} {
		req := httptest.NewRequest("GET", "/", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		csp := rec.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, want) || strings.Count(csp, ";") != 8 {
			t.Errorf("for %q: %q, want %q", host, csp, want)
		}
	}
}

// Behind a proxy with a domain of its own, the page is at that domain, so
// the policy names it for the WebSocket, by its scheme.
func TestThePolicyNamesTheOtherOrigins(t *testing.T) {
	mux := http.NewServeMux()
	if err := Register(mux, app, []string{"https://eranos.example", "http://127.0.0.1:8787"}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/g/7KQ2M4ZB5XWJ3N8RFT6HPVDCYA", "/g/7KQ2M4ZB5XWJ3N8RFT6HPVDCYA/manifest.webmanifest"} {
		csp := get(mux, path).Header().Get("Content-Security-Policy")
		want := "connect-src 'self' ws://example.com wss://example.com wss://eranos.example ws://127.0.0.1:8787;"
		if !strings.Contains(csp, want) || strings.Count(csp, ";") != 8 {
			t.Errorf("%s: %q, want %q", path, csp, want)
		}
	}
}

// The other origins are checked as the server starts, so that nothing in
// them can change the policy's meaning, and they're compared as browsers
// send them.
func TestParseOrigins(t *testing.T) {
	for list, want := range map[string][]string{
		"":                           nil,
		" , ":                        nil,
		"https://eranos.example":     {"https://eranos.example"},
		",https://eranos.example, ,": {"https://eranos.example"},
		"HTTPS://Eranos.Example/, http://127.0.0.1:8787": {"https://eranos.example", "http://127.0.0.1:8787"},
	} {
		got, err := ParseOrigins(list)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("ParseOrigins(%q) = %q, %v; want %q", list, got, err, want)
		}
	}
	for _, list := range []string{
		"eranos.example",
		"wss://eranos.example",
		"https://",
		"https://eranos.example/app",
		"https://eranos.example?a",
		"https://eranos.example?",
		"https://eranos.example#a",
		"https://me@eranos.example",
		"https://*.example",
		"https://[::1]:8080",
		"https://eranos.example;script-src *",
		"https://eranos.example wss://evil.example",
		"https://eranos.example, evil.example",
	} {
		if got, err := ParseOrigins(list); err == nil {
			t.Errorf("ParseOrigins(%q) = %q, want an error", list, got)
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

// The service worker is checked for a new version each time, as the page
// is.
func TestTheServiceWorkerIsNeverKept(t *testing.T) {
	rec := get(newMux(t), "/sw.js")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "text/javascript; charset=utf-8" || rec.Header().Get("Cache-Control") != "no-cache" {
		t.Errorf("/sw.js: %d %v", rec.Code, rec.Header())
	}
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Error("/sw.js: no Content-Security-Policy")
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

// The app's manifest starts at the home page, and each group's page has one
// that starts at that page, so the app added to a home screen from it opens
// the group. Everything else in it is the app's.
func TestEachGroupHasItsOwnManifest(t *testing.T) {
	mux := newMux(t)
	for path, start := range map[string]string{
		"/manifest.webmanifest":                                      "/",
		"/g/7KQ2M4ZB5XWJ3N8RFT6HPVDCYA/manifest.webmanifest":         "/g/7KQ2M4ZB5XWJ3N8RFT6HPVDCYA",
		"/g/" + "a%20b%3F" + "/manifest.webmanifest":                 "/g/a%20b%3F",
		"/g/" + "%3Cscript%3E" + "/manifest.webmanifest":             "/g/%3Cscript%3E",
		"/g/" + "x%2F..%2F..%2Fevil" + "/manifest.webmanifest":       "/g/x%2F..%2F..%2Fevil",
		"/g/" + "%22%2C%22scope%22%3A%22x" + "/manifest.webmanifest": "/g/%22%2C%22scope%22:%22x",
	} {
		rec := get(mux, path)
		if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/manifest+json" {
			t.Errorf("%s: %d, Content-Type %q", path, rec.Code, rec.Header().Get("Content-Type"))
			continue
		}
		if rec.Header().Get("Content-Security-Policy") == "" || rec.Header().Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("%s: without the security headers: %v", path, rec.Header())
		}
		var m struct {
			Name     string           `json:"name"`
			StartURL string           `json:"start_url"`
			ID       string           `json:"id"`
			Display  string           `json:"display"`
			Scope    *string          `json:"scope"`
			Icons    []map[string]any `json:"icons"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Errorf("%s: %v in %s", path, err, rec.Body)
			continue
		}
		if m.StartURL != start || m.ID != start || m.Name != "Eranos" || m.Display != "standalone" || len(m.Icons) != 1 || m.Scope != nil {
			t.Errorf("%s: %+v, want it to start at %s", path, m, start)
		}
	}
	// A group's manifest names its group: it's never kept for another.
	rec := get(mux, "/g/7KQ2M4ZB5XWJ3N8RFT6HPVDCYA/manifest.webmanifest")
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Errorf("a group's manifest: Cache-Control %q, want no-cache", got)
	}

	// Without a manifest, nothing is installable, and there's no group one.
	mux = http.NewServeMux()
	if err := Register(mux, fstest.MapFS{"index.html": {}}, nil); err != nil {
		t.Fatal(err)
	}
	if rec := get(mux, "/g/7KQ2M4ZB5XWJ3N8RFT6HPVDCYA/manifest.webmanifest"); rec.Code != 404 {
		t.Errorf("a group's manifest without the app's: %d, want 404", rec.Code)
	}
	if err := Register(http.NewServeMux(), fstest.MapFS{"index.html": {}, "manifest.webmanifest": {Data: []byte("{")}}, nil); err == nil {
		t.Error("a manifest that isn't JSON was accepted")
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
	if err := Register(http.NewServeMux(), fstest.MapFS{"assets/a.js": {}}, nil); err == nil {
		t.Error("an app without index.html was accepted")
	}
}
