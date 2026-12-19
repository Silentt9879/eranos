package api

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Metrics count the server's requests, for Prometheus. Requests are counted
// by their route pattern, as they're logged, never by their path: a path
// holds a group's ID, which is the secret in its link.
type Metrics struct {
	requests  *prometheus.CounterVec
	durations *prometheus.HistogramVec
}

// NewMetrics makes the server's metrics, and registers them in reg.
func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "eranos_http_requests_total",
			Help: "Requests answered, by route pattern and status.",
		}, []string{"route", "code"}),
		durations: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "eranos_http_request_duration_seconds",
			Help: "How long requests took to answer, by route pattern. WebSockets aren't timed: they stay open.",
			// From a millisecond, as most requests take a few.
			Buckets: []float64{.001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
		}, []string{"route"}),
	}
	reg.MustRegister(m.requests, m.durations)
	return m
}

// request counts a request answered with status after took. A WebSocket,
// which answered 101 and stayed open, is counted but not timed.
func (m *Metrics) request(route string, status int, took time.Duration) {
	if m == nil {
		return
	}
	m.requests.WithLabelValues(route, strconv.Itoa(status)).Inc()
	if status != http.StatusSwitchingProtocols {
		m.durations.WithLabelValues(route).Observe(took.Seconds())
	}
}
