// Package web serves the web app's built files. The home page and a group's
// page get the same index.html, and the app reads the address itself.
//
// A group's page is reached by its link, which holds the group's secret ID.
// So every page goes out with Referrer-Policy: no-referrer, which stops the
// browser passing the link on to any other site, and a Content-Security-Policy
// that lets the page load and talk to nothing but this server.
package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"path"
	"regexp"
)

// Register adds the app's routes to mux. app holds the files Vite built:
// index.html at the top, and files named by their contents under assets/.
func Register(mux *http.ServeMux, app fs.FS) error {
	if _, err := fs.Stat(app, "index.html"); err != nil {
		return fmt.Errorf("the web app has no index.html: %w", err)
	}
	// The page names the assets of the build it came with, so the browser
	// must check for a new one every time.
	page := func(w http.ResponseWriter, r *http.Request) {
		serve(w, r, app, "index.html", "no-cache")
	}
	mux.HandleFunc("GET /{$}", page)
	mux.HandleFunc("GET /g/{group}", page)
	// Vite puts a hash of each file's contents in its name, so a name never
	// changes contents, and the browser can keep it for a year.
	mux.HandleFunc("GET /assets/{file...}", func(w http.ResponseWriter, r *http.Request) {
		serve(w, r, app, "assets/"+r.PathValue("file"), "public, max-age=31536000, immutable")
	})
	// The service worker, which shows reminders, keeps its name too, and
	// the browser must check for a new one each time, as for the page.
	mux.HandleFunc("GET /sw.js", func(w http.ResponseWriter, r *http.Request) {
		serve(w, r, app, "sw.js", "no-cache")
	})
	// Files from Vite's public folder, such as the icon, keep their names.
	mux.HandleFunc("GET /{file}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("file") == "index.html" {
			page(w, r)
			return
		}
		serve(w, r, app, r.PathValue("file"), "public, max-age=3600")
	})
	return groupManifests(mux, app)
}

// groupManifests gives each group's page a web app manifest of its own,
// which starts at that page, so that the app added to a home screen from it
// opens the group. The app's own manifest starts at the home page, which
// lists the groups this browser has opened: but an iPhone keeps a home
// screen app's storage apart from Safari's, so there it would list none.
func groupManifests(mux *http.ServeMux, app fs.FS) error {
	b, err := fs.ReadFile(app, "manifest.webmanifest")
	if err != nil {
		return nil // an app without a manifest can't be installed
	}
	var manifest map[string]any
	if err := json.Unmarshal(b, &manifest); err != nil {
		return fmt.Errorf("the web app's manifest.webmanifest isn't valid: %w", err)
	}
	mux.HandleFunc("GET /g/{group}/manifest.webmanifest", func(w http.ResponseWriter, r *http.Request) {
		start := "/g/" + url.PathEscape(r.PathValue("group"))
		mine := maps.Clone(manifest)
		// The id tells installed apps apart: one for each group.
		mine["start_url"], mine["id"] = start, start
		b, err := json.Marshal(mine)
		if err != nil {
			http.Error(w, "the manifest couldn't be made", http.StatusInternalServerError)
			return
		}
		h := w.Header()
		secure(h, r)
		h.Set("Content-Type", types[".webmanifest"])
		h.Set("Cache-Control", "no-cache")
		w.Write(b)
	})
	return nil
}

// secure sets the headers every response from the app goes out with.
func secure(h http.Header, r *http.Request) {
	h.Set("Content-Security-Policy", policy(r.Host))
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
}

// policy lets a page load and talk to nothing but this server, at host.
// 'self' takes in a WebSocket to the same host, but Safari hasn't always
// agreed, so the host is named for that too, when it's a plain one.
func policy(host string) string {
	connect := "'self'"
	if plainHost.MatchString(host) {
		connect += " ws://" + host + " wss://" + host
	}
	return "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; " +
		"connect-src " + connect + "; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
}

// plainHost is a host name or IPv4 address, and perhaps a port: nothing
// that could change the policy's meaning.
var plainHost = regexp.MustCompile(`^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*(:[0-9]{1,5})?$`)

// types are the content types of the files Vite makes. They're set here so
// they are the same everywhere: Windows takes some from the registry, and
// the image has no list of its own.
var types = map[string]string{
	".html":        "text/html; charset=utf-8",
	".js":          "text/javascript; charset=utf-8",
	".css":         "text/css; charset=utf-8",
	".svg":         "image/svg+xml",
	".png":         "image/png",
	".ico":         "image/x-icon",
	".webmanifest": "application/manifest+json",
	".json":        "application/json",
	".woff2":       "font/woff2",
	".txt":         "text/plain; charset=utf-8",
}

// serve sends one file from app, or 404 when there's no file by that name.
// It never lists a folder, and a 404 is never cached.
func serve(w http.ResponseWriter, r *http.Request, app fs.FS, name, cache string) {
	h := w.Header()
	secure(h, r)

	if !fs.ValidPath(name) {
		http.NotFound(w, r)
		return
	}
	f, err := app.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	content, ok := f.(io.ReadSeeker)
	if !ok {
		b, err := io.ReadAll(f)
		if err != nil {
			http.Error(w, "the file couldn't be read", http.StatusInternalServerError)
			return
		}
		content = bytes.NewReader(b)
	}
	if t, ok := types[path.Ext(name)]; ok {
		h.Set("Content-Type", t)
	}
	h.Set("Cache-Control", cache)
	http.ServeContent(w, r, name, info.ModTime(), content)
}
