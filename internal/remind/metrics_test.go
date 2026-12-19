package remind

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/Silentt9879/eranos/internal/push"
)

// What each push service said is counted, once for each browser.
func TestPushesAreCounted(t *testing.T) {
	m := NewMetrics(prometheus.NewRegistry())
	if got := testutil.CollectAndCount(m.pushes); got != 4 {
		t.Errorf("pushes show %d results before any, want all 4 at 0", got)
	}
	pushes := func(result string) float64 { return testutil.ToFloat64(m.pushes.WithLabelValues(result)) }
	h := newHouse(t)
	w := h.worker(noon)
	w.Metrics = m

	h.sender.fail = map[string]error{
		aliPhone:  push.ErrGone,
		aliLaptop: &push.Error{Status: 503, Retry: true},
		jayPhone:  &push.Error{Status: 403, Reason: "wrong key"},
	}
	again := handle(t, w, job(t, Job{Group: h.group.ID, Member: h.ali, At: noon}))
	done(t, w, job(t, Job{Group: h.group.ID, Member: h.jay, At: noon}))
	h.sender.fail = nil
	done(t, w, job(t, again))

	for result, want := range map[string]float64{pushSent: 1, pushGone: 1, pushRetry: 1, pushRefused: 1} {
		if got := pushes(result); got != want {
			t.Errorf("pushes %s: %v, want %v", result, got, want)
		}
	}
}

// running runs s every hour, from now until it's stopped.
func running(t *testing.T, s *Scheduler) (stop func()) {
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		s.Run(ctx, time.Hour)
	}()
	return func() {
		cancel()
		<-stopped
	}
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

// Each check is counted, as it worked or failed, with the reminders it
// queued. A check cut off as the worker stops hasn't failed.
func TestChecksAreCounted(t *testing.T) {
	m := NewMetrics(prometheus.NewRegistry())
	if got := testutil.CollectAndCount(m.checks); got != 2 {
		t.Errorf("checks show %d results before any, want ok and failed at 0", got)
	}
	checks := func(result string) float64 { return testutil.ToFloat64(m.checks.WithLabelValues(result)) }
	queued := func() float64 { return testutil.ToFloat64(m.queued) }

	h := newHouse(t)
	s := h.scheduler(noon)
	s.Metrics = m
	stop := running(t, s)
	waitFor(t, func() bool { return checks("ok") == 1 }, "a check to be counted")
	stop()
	if checks("failed") != 0 || queued() != 2 {
		t.Errorf("%v checks failed and %v reminders queued, want 0 and 2", checks("failed"), queued())
	}

	h = newHouse(t)
	h.queue.fail = errors.New("the queue is down")
	s = h.scheduler(noon)
	s.Metrics = m
	stop = running(t, s)
	waitFor(t, func() bool { return checks("failed") == 1 }, "a failed check to be counted")
	stop()
	if checks("ok") != 1 || queued() != 2 {
		t.Errorf("%v checks worked and %v reminders queued, want 1 and 2", checks("ok"), queued())
	}

	h = newHouse(t)
	ctx, cancel := context.WithCancel(t.Context())
	st := stopping{h.store, cancel}
	s = h.scheduler(noon)
	s.Store, s.Queue, s.Metrics = st, st, m
	s.Run(ctx, time.Hour)
	if checks("ok") != 1 || checks("failed") != 1 || queued() != 2 {
		t.Errorf("after a check cut off: %v worked, %v failed and %v queued, want 1, 1 and 2", checks("ok"), checks("failed"), queued())
	}
}
