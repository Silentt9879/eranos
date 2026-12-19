package live

import "github.com/prometheus/client_golang/prometheus"

// Metrics count what live updates do on this server, for Prometheus.
type Metrics struct {
	watchers prometheus.Gauge
	news     *prometheus.CounterVec
	resyncs  prometheus.Counter
}

// NewMetrics makes the metrics of live updates, and registers them in reg.
func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		watchers: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "eranos_live_watchers",
			Help: "Browsers watching a group through this server.",
		}),
		news: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "eranos_live_news_total",
			Help: "News of a change, passed on to the browsers watching (sent), or not, as while Redis is down (failed).",
		}, []string{"result"}),
		resyncs: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "eranos_live_resyncs_total",
			Help: "Times every browser watching was told to read its group again, as news may have been lost while the connection to Redis was broken.",
		}),
	}
	// Both results show from the start, at 0, rather than once one happens.
	m.news.WithLabelValues("sent")
	m.news.WithLabelValues("failed")
	reg.MustRegister(m.watchers, m.news, m.resyncs)
	return m
}

func (m *Metrics) watching(n int) {
	if m != nil {
		m.watchers.Add(float64(n))
	}
}

func (m *Metrics) newsWent(err error) {
	if m == nil {
		return
	}
	if err != nil {
		m.news.WithLabelValues("failed").Inc()
	} else {
		m.news.WithLabelValues("sent").Inc()
	}
}

func (m *Metrics) resynced() {
	if m != nil {
		m.resyncs.Inc()
	}
}
