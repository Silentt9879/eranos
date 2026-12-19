package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/Silentt9879/eranos/internal/live"
	"github.com/Silentt9879/eranos/internal/store"
)

// timed says how many requests to route were timed, and how long they took
// in all.
func timed(t *testing.T, reg *prometheus.Registry, route string) (n uint64, took float64) {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		if f.GetName() != "eranos_http_request_duration_seconds" {
			continue
		}
		for _, m := range f.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() == "route" && l.GetValue() == route {
					return m.GetHistogram().GetSampleCount(), m.GetHistogram().GetSampleSum()
				}
			}
		}
	}
	return 0, 0
}

// slowReads takes 20 milliseconds to read a group: long enough to time on
// Windows, where Go's clock may time a request of under a millisecond as 0.
type slowReads struct{ store.Store }

func (s slowReads) Group(ctx context.Context, id string) (store.Group, error) {
	time.Sleep(20 * time.Millisecond)
	return s.Store.Group(ctx, id)
}

// Requests are counted and timed by their route pattern and status, never
// their path: no group's or person's ID shows in the metrics. A WebSocket is
// counted once it closes, and isn't timed.
func TestRequestsAreCounted(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := NewMetrics(reg)
	h, err := New(slowReads{store.NewMemory()}, live.NewHub(nil, nil), slog.New(slog.NewTextHandler(io.Discard, nil)), Options{Metrics: m})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	s := &liveServer{t: t, url: srv.URL}

	g := s.group("Jay", "Ali")
	if code := s.send("GET", "/api/groups/"+g.ID, "", nil, nil); code != 200 {
		t.Fatalf("reading the group: %d", code)
	}
	if code := s.send("GET", "/api/groups/"+g.ID+"x", "", nil, nil); code != 404 {
		t.Fatalf("reading a group that isn't there: %d", code)
	}
	if code := s.send("GET", "/no/such/page", "", nil, nil); code != 404 {
		t.Fatalf("a path with no route: %d", code)
	}
	w, _, err := s.watch(g.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	w.conn.CloseNow()

	count := func(route, code string) float64 { return testutil.ToFloat64(m.requests.WithLabelValues(route, code)) }
	waitFor(t, func() bool { return count("GET /api/groups/{group}/live", "101") == 1 }, "the WebSocket to be counted")
	for _, c := range []struct {
		route, code string
		want        float64
	}{
		{"POST /api/groups", "201", 1},
		{"GET /api/groups/{group}", "200", 1},
		{"GET /api/groups/{group}", "404", 1},
		{"(no route)", "404", 1},
		{"GET /api/groups/{group}/live", "101", 1},
	} {
		if got := count(c.route, c.code); got != c.want {
			t.Errorf("%s answered %s: counted %v, want %v", c.route, c.code, got, c.want)
		}
	}
	// Two reads of 20 milliseconds or more, on a clock that may tick only
	// every 15.6.
	if n, took := timed(t, reg, "GET /api/groups/{group}"); n != 2 || took < .03 {
		t.Errorf("timed %d reads of a group, taking %vs, want 2, taking 0.04s or so", n, took)
	}
	if n, _ := timed(t, reg, "POST /api/groups"); n != 1 {
		t.Errorf("timed %d groups made, want 1", n)
	}
	if n, _ := timed(t, reg, "GET /api/groups/{group}/live"); n != 0 {
		t.Errorf("timed %d WebSockets, want none", n)
	}

	// As Prometheus reads them.
	rec := httptest.NewRecorder()
	promhttp.HandlerFor(reg, promhttp.HandlerOpts{}).ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	text := rec.Body.String()
	if want := `eranos_http_requests_total{code="201",route="POST /api/groups"} 1`; !strings.Contains(text, want) {
		t.Errorf("the metrics don't say %q:\n%s", want, text)
	}
	for _, id := range []string{g.ID, g.Members[0].ID, g.Members[1].ID} {
		if strings.Contains(text, id) {
			t.Errorf("the metrics show an ID:\n%s", text)
		}
	}
}

// Without metrics, nothing is counted, and nothing breaks.
func TestNoMetrics(t *testing.T) {
	c := newClient(t)
	if code := c.do(http.MethodPost, "/api/groups", `{"name":"House","members":["Jay"]}`, nil, nil); code != 201 {
		t.Fatalf("making a group: %d", code)
	}
}
