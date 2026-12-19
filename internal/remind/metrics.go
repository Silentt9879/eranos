package remind

import "github.com/prometheus/client_golang/prometheus"

// Metrics count what the Scheduler and the Worker do, for Prometheus.
type Metrics struct {
	checks *prometheus.CounterVec
	queued prometheus.Counter
	pushes *prometheus.CounterVec
}

// NewMetrics makes the metrics of reminders, and registers them in reg.
func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		checks: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "eranos_reminder_checks_total",
			Help: "Checks for who is due a reminder, that worked (ok) or not (failed).",
		}, []string{"result"}),
		queued: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "eranos_reminders_queued_total",
			Help: "Reminders put on the queue to be sent.",
		}),
		pushes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "eranos_reminder_pushes_total",
			Help: "Reminders handed to a browser's push service, by what it said: it took it (sent), the browser has gone (gone), it couldn't take it now (retry), or it refused it (refused).",
		}, []string{"result"}),
	}
	// Every result shows from the start, at 0, rather than once one happens.
	for _, r := range []string{"ok", "failed"} {
		m.checks.WithLabelValues(r)
	}
	for _, r := range []string{pushSent, pushGone, pushRetry, pushRefused} {
		m.pushes.WithLabelValues(r)
	}
	reg.MustRegister(m.checks, m.queued, m.pushes)
	return m
}

// What a push service said about a reminder.
const (
	pushSent    = "sent"
	pushGone    = "gone"
	pushRetry   = "retry"
	pushRefused = "refused"
)

// checked counts a check that queued n reminders, and failed if err isn't
// nil. A check cut off as the worker stops hasn't failed: it's not counted.
func (m *Metrics) checked(n int, err error, stopping bool) {
	if m == nil {
		return
	}
	m.queued.Add(float64(n))
	switch {
	case err == nil:
		m.checks.WithLabelValues("ok").Inc()
	case !stopping:
		m.checks.WithLabelValues("failed").Inc()
	}
}

func (m *Metrics) pushed(result string) {
	if m != nil {
		m.pushes.WithLabelValues(result).Inc()
	}
}
