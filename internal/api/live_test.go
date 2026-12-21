package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Silentt9879/eranos/internal/live"
	"github.com/Silentt9879/eranos/internal/store"
)

// lockedBuffer is a log that server goroutines can write at once.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type liveServer struct {
	t    *testing.T
	url  string
	hub  *live.Hub
	logs *lockedBuffer
}

// startLive runs the API on a real server, whose read and write timeouts
// are much shorter than a browser stays connected.
func startLive(t *testing.T) *liveServer {
	t.Helper()
	return startLiveWith(t, Options{})
}

// startLiveWith runs the API on a real server, as startLive does, with opt.
func startLiveWith(t *testing.T, opt Options) *liveServer {
	t.Helper()
	hub := live.NewHub(nil, nil)
	logs := &lockedBuffer{}
	h, err := New(store.NewMemory(), hub, slog.New(slog.NewTextHandler(logs, nil)), opt)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(h)
	srv.Config.ReadTimeout = 200 * time.Millisecond
	srv.Config.WriteTimeout = 200 * time.Millisecond
	srv.Start()
	t.Cleanup(srv.Close)
	return &liveServer{t, srv.URL, hub, logs}
}

// send makes a request, and decodes the answer into out, if given.
func (s *liveServer) send(method, path, body string, headers map[string]string, out any) int {
	s.t.Helper()
	req, err := http.NewRequest(method, s.url+path, strings.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer res.Body.Close()
	if out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			s.t.Fatalf("%s %s: %v", method, path, err)
		}
	}
	return res.StatusCode
}

func (s *liveServer) group(members ...string) store.Group {
	s.t.Helper()
	var g store.Group
	body, _ := json.Marshal(map[string]any{"name": "House", "members": members})
	if code := s.send("POST", "/api/groups", string(body), nil, &g); code != 201 {
		s.t.Fatalf("making a group: %d", code)
	}
	return g
}

// watcher is a browser watching a group: what it hears comes on news, and
// end has why the connection ended, once it has.
type watcher struct {
	conn *websocket.Conn
	news chan string
	end  chan error
}

func (s *liveServer) watch(groupID string, header http.Header) (*watcher, *http.Response, error) {
	s.t.Helper()
	url := "ws" + strings.TrimPrefix(s.url, "http") + "/api/groups/" + groupID + "/live"
	conn, res, err := websocket.Dial(s.t.Context(), url, &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		return nil, res, err
	}
	s.t.Cleanup(func() { conn.CloseNow() })
	w := &watcher{conn: conn, news: make(chan string, 10), end: make(chan error, 1)}
	go func() {
		for {
			_, b, err := conn.Read(context.Background())
			if err != nil {
				w.end <- err
				return
			}
			w.news <- string(b)
		}
	}()
	return w, res, nil
}

// heard waits up to d for news.
func (w *watcher) heard(d time.Duration) (string, bool) {
	select {
	case m := <-w.news:
		return m, true
	case <-time.After(d):
		return "", false
	}
}

// A browser watching a group hears of each change saved to it, for as long
// as it stays, well past the server's read and write timeouts. It hears
// nothing when nothing changed, or another group did.
func TestWatchingAGroup(t *testing.T) {
	s := startLive(t)
	g, other := s.group("Jay", "Ali"), s.group("Mei")
	jay, ali := g.Members[0].ID, g.Members[1].ID
	base := "/api/groups/" + g.ID
	w, _, err := s.watch(g.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond) // past the server's timeouts

	expense := `{"description":"Petrol","amount":"80","paidBy":"` + jay + `"}`
	key := map[string]string{"Idempotency-Key": "k1"}
	var e store.Expense
	var p store.Payment
	changes := []struct {
		name   string
		change func() int
		want   int
	}{
		{"adding an expense", func() int { return s.send("POST", base+"/expenses", expense, key, &e) }, 201},
		{"changing it", func() int {
			return s.send("PUT", base+"/expenses/"+e.ID, strings.Replace(expense, "80", "90", 1), map[string]string{"If-Match": `"1"`}, nil)
		}, 200},
		{"adding someone", func() int { return s.send("POST", base+"/members", `{"name":"Mei"}`, nil, nil) }, 201},
		{"deleting the expense", func() int {
			return s.send("DELETE", base+"/expenses/"+e.ID, "", map[string]string{"If-Match": `"2"`}, nil)
		}, 204},
		{"paying", func() int {
			return s.send("POST", base+"/payments", `{"from":"`+ali+`","to":"`+jay+`","amount":"10"}`, nil, &p)
		}, 201},
		{"deleting the payment", func() int { return s.send("DELETE", base+"/payments/"+p.ID, "", nil, nil) }, 204},
	}
	for _, c := range changes {
		if code := c.change(); code != c.want {
			t.Fatalf("%s: %d, want %d", c.name, code, c.want)
		}
		if m, ok := w.heard(2 * time.Second); !ok || m != `{"type":"changed"}` {
			t.Errorf("%s: heard %q, %v; want the news", c.name, m, ok)
		}
	}

	// Nothing new: the expense sent again, a read, another group's change.
	s.send("POST", base+"/expenses", expense, key, nil)
	s.send("GET", base+"/balances", "", nil, nil)
	s.send("POST", "/api/groups/"+other.ID+"/members", `{"name":"Wei"}`, nil, nil)
	if m, ok := w.heard(300 * time.Millisecond); ok {
		t.Errorf("heard %q when nothing in the group changed", m)
	}
}

// Only a group that exists can be watched, and only from a page of this
// server's: the browser says which site a page is from, in Origin.
func TestWhoCanWatch(t *testing.T) {
	s := startLive(t)
	g := s.group("Jay")

	if _, res, err := s.watch("NOSUCHGROUPNOSUCHGROUP0000", nil); err == nil || res == nil || res.StatusCode != 404 {
		t.Errorf("an unknown group: %v, want 404", err)
	}
	evil := http.Header{"Origin": {"https://evil.example"}}
	if _, res, err := s.watch(g.ID, evil); err == nil || res == nil || res.StatusCode != 403 {
		t.Errorf("from a page on another site: %v, want 403", err)
	}
	ours := http.Header{"Origin": {s.url}}
	if _, _, err := s.watch(g.ID, ours); err != nil {
		t.Errorf("from a page of this server's: %v", err)
	}
	if code := s.send("GET", "/api/groups/"+g.ID+"/live", "", nil, nil); code != http.StatusUpgradeRequired {
		t.Errorf("a plain GET: %d, want 426", code)
	}
}

// Behind a proxy with a domain of its own, the server is asked for by its
// host's name, but the page is from that domain: one of its other origins.
// A page from there may watch, by that scheme only, and still no other.
func TestPagesFromTheOtherOriginsCanWatch(t *testing.T) {
	s := startLiveWith(t, Options{Origins: []string{"https://eranos.example"}})
	g := s.group("Jay")

	for origin, ok := range map[string]bool{
		"https://eranos.example":              true,
		s.url:                                 true,
		"http://eranos.example":               false,
		"https://evil.example":                false,
		"https://eranos.example.evil.example": false,
		"https://eranos.example:8443":         false,
	} {
		_, res, err := s.watch(g.ID, http.Header{"Origin": {origin}})
		if ok && err != nil {
			t.Errorf("from %s: %v, want it accepted", origin, err)
		}
		if !ok && (err == nil || res == nil || res.StatusCode != 403) {
			t.Errorf("from %s: %v, want 403", origin, err)
		}
	}
}

// A browser that leaves is forgotten, and the log names the route, never
// the group's ID.
func TestAWatcherThatLeavesIsForgotten(t *testing.T) {
	s := startLive(t)
	g := s.group("Jay")
	w, _, err := s.watch(g.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.hub.Watching(g.ID); got != 1 {
		t.Fatalf("watching: %d, want 1", got)
	}
	w.conn.Close(websocket.StatusNormalClosure, "")
	waitFor(t, func() bool { return s.hub.Watching(g.ID) == 0 }, "the server to forget the watcher")
	waitFor(t, func() bool {
		return strings.Contains(s.logs.String(), `route="GET /api/groups/{group}/live" status=101`)
	}, "the log line")
	if strings.Contains(s.logs.String(), g.ID) {
		t.Errorf("the log holds the group's ID: %s", s.logs)
	}
}

// When the server stops, a browser watching is told it's going away, and
// so reconnects.
func TestStoppingSendsWatchersAway(t *testing.T) {
	s := startLive(t)
	g := s.group("Jay")
	w, _, err := s.watch(g.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.hub.Close()
	select {
	case err := <-w.end:
		if websocket.CloseStatus(err) != websocket.StatusGoingAway {
			t.Errorf("the connection ended with %v, want going away", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the connection stayed open")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := s.hub.Wait(ctx); err != nil {
		t.Errorf("waiting for the connection to be done with: %v", err)
	}
	if code := s.send("GET", "/api/groups/"+g.ID+"/live", "", nil, nil); code != 503 {
		t.Errorf("watching while stopping: %d, want 503", code)
	}
}

// Pings keep a quiet connection open, and when there's no room for one
// more browser, it's told so.
func TestPingsAndRoom(t *testing.T) {
	was := pingEvery
	pingEvery = 50 * time.Millisecond
	t.Cleanup(func() { pingEvery = was })
	s := startLive(t)
	g := s.group("Jay")
	w, _, err := s.watch(g.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond) // a few pings
	s.send("POST", "/api/groups/"+g.ID+"/members", `{"name":"Ali"}`, nil, nil)
	if _, ok := w.heard(2 * time.Second); !ok {
		t.Error("after a few pings, the browser heard nothing")
	}

	for range live.MaxWatchers - 1 {
		if _, err := s.hub.Watch(g.ID); err != nil {
			t.Fatal(err)
		}
	}
	_, res, err := s.watch(g.ID, nil)
	if err == nil || res == nil || res.StatusCode != 503 {
		t.Errorf("one browser too many: %v, want 503", err)
	}
}

// A browser that stops answering, gone without closing its connection, is
// forgotten.
func TestASilentWatcherIsForgotten(t *testing.T) {
	was, wasWithin := pingEvery, answerWithin
	pingEvery, answerWithin = 50*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { pingEvery, answerWithin = was, wasWithin })
	s := startLive(t)
	g := s.group("Jay")
	url := "ws" + strings.TrimPrefix(s.url, "http") + "/api/groups/" + g.ID + "/live"
	// It never reads, so it never answers a ping.
	conn, _, err := websocket.Dial(t.Context(), url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if got := s.hub.Watching(g.ID); got != 1 {
		t.Fatalf("watching: %d, want 1", got)
	}
	waitFor(t, func() bool { return s.hub.Watching(g.ID) == 0 }, "the server to forget the silent watcher")
}

func waitFor(t *testing.T, ok func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("waited 5 seconds for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
