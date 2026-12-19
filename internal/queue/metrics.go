package queue

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Metrics count what a Broker does with jobs, for Prometheus.
type Metrics struct {
	jobs      *prometheus.CounterVec
	durations prometheus.Histogram
	consuming prometheus.Gauge
}

// NewMetrics makes the metrics of the queue, and registers them in reg.
func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		jobs: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "eranos_queue_jobs_total",
			Help: "Jobs handled, by what became of them: done, put on the retry queue (retry), moved to the failed queue (failed), or put back to be handled again at once (requeued).",
		}, []string{"result"}),
		durations: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "eranos_queue_job_duration_seconds",
			Help: "How long jobs took to handle.",
			// Up to the 20 seconds a job has, by default.
			Buckets: []float64{.01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 20},
		}),
		consuming: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "eranos_queue_consuming",
			Help: "1 while taking jobs from RabbitMQ, and 0 while not, as when the connection is lost.",
		}),
	}
	// Every result shows from the start, at 0, rather than once one happens.
	for _, r := range []string{jobDone, jobRetry, jobFailed, jobRequeued} {
		m.jobs.WithLabelValues(r)
	}
	reg.MustRegister(m.jobs, m.durations, m.consuming)
	return m
}

// What became of a job.
const (
	jobDone     = "done"
	jobRetry    = "retry"
	jobFailed   = "failed"
	jobRequeued = "requeued"
)

func (m *Metrics) handled(result string, took time.Duration) {
	if m == nil {
		return
	}
	m.jobs.WithLabelValues(result).Inc()
	m.durations.Observe(took.Seconds())
}

func (m *Metrics) setConsuming(on bool) {
	if m == nil {
		return
	}
	if on {
		m.consuming.Set(1)
	} else {
		m.consuming.Set(0)
	}
}
