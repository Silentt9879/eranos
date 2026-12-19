package metrics

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

func get(t *testing.T, method, url string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(body)
}

// The metrics are served on /metrics, and nothing else is: with the Go
// runtime's, the process's, and those registered. Once stopped, nothing is.
func TestServe(t *testing.T) {
	reg := NewRegistry()
	c := prometheus.NewCounter(prometheus.CounterOpts{Name: "eranos_test_total", Help: "A test."})
	reg.MustRegister(c)
	c.Add(3)
	var logs bytes.Buffer
	addr, stop, err := Serve("127.0.0.1:0", reg, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + addr.String()

	code, body := get(t, "GET", base+"/metrics")
	if code != 200 {
		t.Fatalf("GET /metrics: %d", code)
	}
	for _, want := range []string{"\neranos_test_total 3\n", "\ngo_goroutines ", "\nprocess_cpu_seconds_total "} {
		if !strings.Contains(body, want) {
			t.Errorf("the metrics don't say %q:\n%s", want, body)
		}
	}
	if code, _ := get(t, "GET", base+"/"); code != 404 {
		t.Errorf("GET /: %d, want 404", code)
	}
	if code, _ := get(t, "POST", base+"/metrics"); code != 405 {
		t.Errorf("POST /metrics: %d, want 405", code)
	}

	// The address is taken now.
	if _, _, err := Serve(addr.String(), reg, slog.New(slog.NewTextHandler(&logs, nil))); err == nil {
		t.Error("served twice at one address")
	}
	if err := stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := http.Get(base + "/metrics"); err == nil {
		t.Error("served metrics once stopped")
	}
	if logs.Len() > 0 {
		t.Errorf("logged:\n%s", &logs)
	}
}

// held holds up collecting until it's let go.
type held struct{ collecting, let chan struct{} }

// Describe describes nothing, which makes held an unchecked collector.
func (h held) Describe(chan<- *prometheus.Desc) {}

func (h held) Collect(chan<- prometheus.Metric) {
	close(h.collecting)
	<-h.let
}

// Stopping waits for a request in progress no longer than its context lets
// it.
func TestStopCutsOff(t *testing.T) {
	reg := prometheus.NewRegistry()
	h := held{make(chan struct{}), make(chan struct{})}
	reg.MustRegister(h)
	t.Cleanup(func() { close(h.let) })
	addr, stop, err := Serve("127.0.0.1:0", reg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		res, err := http.Get("http://" + addr.String() + "/metrics")
		if err == nil {
			res.Body.Close()
		}
	}()
	<-h.collecting

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- stop(ctx) }()
	select {
	case err := <-stopped:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("stop: %v, want %v", err, context.DeadlineExceeded)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stop waited 5 seconds for the request in progress")
	}
}

// MySQL's metrics are read from the pool's numbers each time.
func TestMySQL(t *testing.T) {
	reg := prometheus.NewRegistry()
	stats := sql.DBStats{OpenConnections: 3, InUse: 2, WaitCount: 5, WaitDuration: 1500 * time.Millisecond}
	MySQL(reg, func() sql.DBStats { return stats })
	read := func() map[string]float64 {
		families, err := reg.Gather()
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]float64{}
		for _, f := range families {
			m := f.GetMetric()[0]
			got[f.GetName()] = m.GetGauge().GetValue() + m.GetCounter().GetValue()
		}
		return got
	}
	want := map[string]float64{
		"eranos_mysql_connections_open":   3,
		"eranos_mysql_connections_in_use": 2,
		"eranos_mysql_waits_total":        5,
		"eranos_mysql_wait_seconds_total": 1.5,
	}
	got := read()
	for name, v := range want {
		if got[name] != v {
			t.Errorf("%s: %v, want %v", name, got[name], v)
		}
	}
	stats.InUse = 0
	if got := read()["eranos_mysql_connections_in_use"]; got != 0 {
		t.Errorf("in use, read again: %v, want 0", got)
	}
}
