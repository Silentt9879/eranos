// Package metrics serves Eranos's metrics, for Prometheus to collect.
//
// The packages with something to count define their own metrics (api, live,
// queue and remind), and register them in the registry this package makes.
// No metric is labelled with a group or a person: a group's ID is the
// secret in its link, and a label for each group would make a series for
// each group too.
//
// The metrics are served on an address of their own, apart from the app,
// so that putting the app online doesn't put its metrics online.
package metrics

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// NewRegistry returns a registry holding the Go runtime's metrics and the
// process's: memory, goroutines, garbage collection, CPU and open files.
func NewRegistry() *prometheus.Registry {
	reg := prometheus.NewRegistry()
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	return reg
}

// MySQL registers metrics of a pool of connections to MySQL, read from
// stats each time they're collected: the connections open and in use, and
// how often, and how long, requests waited for one because all were in use.
func MySQL(reg prometheus.Registerer, stats func() sql.DBStats) {
	reg.MustRegister(
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "eranos_mysql_connections_open",
			Help: "Connections to MySQL that are open, in use or idle.",
		}, func() float64 { return float64(stats().OpenConnections) }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "eranos_mysql_connections_in_use",
			Help: "Connections to MySQL in use.",
		}, func() float64 { return float64(stats().InUse) }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name: "eranos_mysql_waits_total",
			Help: "Times a request waited for a connection to MySQL, as all were in use.",
		}, func() float64 { return float64(stats().WaitCount) }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name: "eranos_mysql_wait_seconds_total",
			Help: "Time spent waiting for a connection to MySQL, as all were in use.",
		}, func() float64 { return stats().WaitDuration.Seconds() }),
	)
}

// Serve serves reg's metrics at addr, on /metrics, until stop is called. It
// returns once it's listening, with the address it listens on, or with the
// error if it can't listen. stop returns once serving has ended, and the
// requests in progress have finished or ctx is done.
func Serve(addr string, reg *prometheus.Registry, log *slog.Logger) (listening net.Addr, stop func(context.Context) error, err error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelError),
		// Counts the metrics that couldn't be collected, in reg.
		Registry: reg,
	}))
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
	}
	served := make(chan struct{})
	go func() {
		defer close(served)
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			log.Error("serving metrics stopped", "err", err)
		}
	}()
	stop = func(ctx context.Context) error {
		// Shutdown closes the listener first, so Serve returns even if ctx
		// is done before the requests are.
		err := srv.Shutdown(ctx)
		<-served
		return err
	}
	return ln.Addr(), stop, nil
}
