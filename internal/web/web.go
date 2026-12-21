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
	"strings"
)

// Register adds the app's routes to mux. app holds the files Vite built:
// index.html at the top, and files named by their contents under assets/.
// origins are the other addresses the app is reached at, as ParseOrigins
// gives them, whose pages may talk to the server too.
func Register(mux *http.ServeMux, app fs.FS, origins []string) error {
	if _, err := fs.Stat(app, "index.html"); err != nil {
		return fmt.Errorf("the web app has no index.html: %w", err)
	}
	f := files{app, sockets(origins)}
	// The page names the assets of the build it came with, so the browser
	// must check for a new one every time. And a proxy in front must pass it
	// on as it is: Cloudflare, say, would add its Web Analytics script, which
	// the policy blocks, and which would tell Cloudflare the page's address,
	// with the group's secret ID in it.
	page := func(w http.ResponseWriter, r *http.Request) {
		f.serve(w, r, "index.html", "no-cache, no-transform")
	}
	mux.HandleFunc("GET /{$}", page)
	mux.HandleFunc("GET /g/{group}", page)
	// Vite puts a hash of each file's contents in its name, so a name never
	// changes contents, and the browser can keep it for a year.
	mux.HandleFunc("GET /assets/{file...}", func(w http.ResponseWriter, r *http.Request) {
		f.serve(w, r, "assets/"+r.PathValue("file"), "public, max-age=31536000, immutable")
	})
	// The service worker, which shows reminders, keeps its name too, and
	// the browser must check for a new one each time, as for the page.
	mux.HandleFunc("GET /sw.js", func(w http.ResponseWriter, r *http.Request) {
		f.serve(w, r, "sw.js", "no-cache")
	})
	// Files from Vite's public folder, such as the icon, keep their names.
	mux.HandleFunc("GET /{file}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("file") == "index.html" {
			page(w, r)
			return
		}
		f.serve(w, r, r.PathValue("file"), "public, max-age=3600")
	})
	return f.groupManifests(mux)
}

// ParseOrigins reads the other addresses the app is reached at, such as
// "https://eranos.example": a domain of its own, in front of the one its
// host gives it. Each is http or https and a plain host, perhaps with a
// port, and they're separated by commas. It gives them back in lower case,
// as a browser names a page's site in Origin.
func ParseOrigins(list string) ([]string, error) {
	var origins []string
	for o := range strings.SplitSeq(list, ",") {
		o = strings.TrimSpace(o)
		if o == "" {
			continue
		}
		u, err := url.Parse(strings.ToLower(o))
		if err != nil || u.Scheme != "http" && u.Scheme != "https" || !plainHost.MatchString(u.Host) ||
			u.User != nil || u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			return nil, fmt.Errorf("%q isn't an origin, such as https://eranos.example", o)
		}
		origins = append(origins, u.Scheme+"://"+u.Host)
	}
	return origins, nil
}

// sockets gives the WebSocket addresses of origins, for the policy.
func sockets(origins []string) string {
	var b strings.Builder
	for _, o := range origins {
		if host, ok := strings.CutPrefix(o, "https://"); ok {
			b.WriteString(" wss://" + host)
		} else if host, ok := strings.CutPrefix(o, "http://"); ok {
			b.WriteString(" ws://" + host)
		}
	}
	return b.String()
}

// files serves the app's files, each with the headers it needs.
type files struct {
	app fs.FS
	// sockets are the WebSocket addresses of the app's other origins.
	sockets string
}

// groupManifests gives each group's page a web app manifest of its own,
// which starts at that page, so that the app added to a home screen from it
// opens the group. The app's own manifest starts at the home page, which
// lists the groups this browser has opened: but an iPhone keeps a home
// screen app's storage apart from Safari's, so there it would list none.
func (f files) groupManifests(mux *http.ServeMux) error {
	b, err := fs.ReadFile(f.app, "manifest.webmanifest")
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
		f.secure(h, r)
		h.Set("Content-Type", types[".webmanifest"])
		h.Set("Cache-Control", "no-cache")
		w.Write(b)
	})
	return nil
}

// secure sets the headers every response from the app goes out with.
func (f files) secure(h http.Header, r *http.Request) {
	h.Set("Content-Security-Policy", policy(r.Host, f.sockets))
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
}

// policy lets a page load and talk to nothing but this server, at host.
// 'self' takes in a WebSocket to the same host, but Safari hasn't always
// agreed, so the host is named for that too, when it's a plain one. Behind
// a proxy with a domain of its own, host is the one the proxy asked for,
// not the page's, so sockets name the page's: the app's other origins.
func policy(host, sockets string) string {
	connect := "'self'"
	if plainHost.MatchString(host) {
		connect += " ws://" + host + " wss://" + host
	}
	connect += sockets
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

// serve sends one file from the app, or 404 when there's no file by that
// name. It never lists a folder, and a 404 is never cached.
func (f files) serve(w http.ResponseWriter, r *http.Request, name, cache string) {
	h := w.Header()
	f.secure(h, r)

	if !fs.ValidPath(name) {
		http.NotFound(w, r)
		return
	}
	file, err := f.app.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	content, ok := file.(io.ReadSeeker)
	if !ok {
		b, err := io.ReadAll(file)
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
