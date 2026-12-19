package queue

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func eventually(t *testing.T, ok func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("waited 10 seconds for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// timed says how many jobs were timed, and how long they took in all.
func timed(t *testing.T, reg *prometheus.Registry) (n uint64, took float64) {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		if f.GetName() == "eranos_queue_job_duration_seconds" {
			h := f.GetMetric()[0].GetHistogram()
			return h.GetSampleCount(), h.GetSampleSum()
		}
	}
	return 0, 0
}

// What becomes of each job is counted, and each is timed. The broker says
// it's consuming while it takes jobs, and not once it has stopped.
func TestJobsAreCounted(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := NewMetrics(reg)
	if got := testutil.CollectAndCount(m.jobs); got != 4 {
		t.Errorf("jobs show %d results before any, want all 4 at 0", got)
	}
	jobs := func(result string) float64 { return testutil.ToFloat64(m.jobs.WithLabelValues(result)) }
	consuming := func() float64 { return testutil.ToFloat64(m.consuming) }

	tt := open(t, Options{RetryAfter: 100 * time.Millisecond, Metrics: m})
	stop := tt.consume(t, func(_ context.Context, job []byte) ([]byte, error) {
		switch string(job) {
		case "try again":
			return []byte("tried again"), nil
		case "bad":
			return nil, errors.New("this job is bad")
		case "slow":
			// Long enough to time on Windows, where Go's clock may time a
			// job of under a millisecond as 0.
			time.Sleep(30 * time.Millisecond)
		}
		return nil, nil
	})
	eventually(t, func() bool { return consuming() == 1 }, "the broker to say it's consuming")
	tt.publish(t, "fine", "slow", "try again", "bad")
	eventually(t, func() bool { return jobs(jobDone) == 3 && jobs(jobFailed) == 1 }, "the jobs to be counted")
	if jobs(jobRetry) != 1 || jobs(jobRequeued) != 0 {
		t.Errorf("%v jobs to try again and %v put back, want 1 and 0", jobs(jobRetry), jobs(jobRequeued))
	}
	if n, took := timed(t, reg); n != 5 || took < .025 {
		t.Errorf("timed %d jobs, taking %vs, want 5, taking 0.03s or more", n, took)
	}
	stop()
	if got := consuming(); got != 0 {
		t.Errorf("consuming once stopped: %v", got)
	}
}

// A job to try again that can't be put on the retry queue goes back on the
// main one, to be handled again at once, and is counted so.
func TestRequeuedJobsAreCounted(t *testing.T) {
	m := NewMetrics(prometheus.NewRegistry())
	tt := open(t, Options{Metrics: m})
	tt.consume(t, func(context.Context, []byte) ([]byte, error) {
		// Closed, the broker can't put anything on a queue.
		tt.Close()
		return []byte("try again"), nil
	})
	tt.publish(t, "job")
	eventually(t, func() bool { return testutil.ToFloat64(m.jobs.WithLabelValues(jobRequeued)) == 1 }, "the job to be put back")
	if got := testutil.ToFloat64(m.jobs.WithLabelValues(jobRetry)); got != 0 {
		t.Errorf("counted %v jobs to try again, want 0", got)
	}
}
