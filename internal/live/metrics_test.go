package live

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/Silentt9879/eranos/internal/store"
)

// The count of watchers follows browsers starting and stopping, and the
// hub closing. Stopping twice, or after the hub has closed, counts once.
func TestWatchersAreCounted(t *testing.T) {
	m := NewMetrics(prometheus.NewRegistry())
	h := NewHub(nil, m)
	watchers := func() float64 { return testutil.ToFloat64(m.watchers) }

	a1, a2, b := watch(t, h, "A"), watch(t, h, "A"), watch(t, h, "B")
	if got := watchers(); got != 3 {
		t.Fatalf("watchers: %v, want 3", got)
	}
	a1.Stop()
	a1.Stop()
	if got := watchers(); got != 2 {
		t.Fatalf("watchers after one stopped, twice: %v, want 2", got)
	}
	h.Close()
	if got := watchers(); got != 0 {
		t.Fatalf("watchers after the hub closed: %v, want 0", got)
	}
	a2.Stop()
	b.Stop()
	if _, err := h.Watch("A"); !errors.Is(err, ErrStopping) {
		t.Fatalf("watching a closed hub: %v", err)
	}
	if got := watchers(); got != 0 {
		t.Fatalf("watchers after the rest stopped: %v, want 0", got)
	}
}

// failingBus can't publish, as when Redis is down.
type failingBus struct{}

func (failingBus) Publish(context.Context, string) error { return errors.New("redis is down") }
func (failingBus) Listen(ctx context.Context, _ func(string), _ func()) error {
	<-ctx.Done()
	return nil
}

// News that goes out is counted as sent, and news that can't as failed.
// Telling every watcher to read again, after news may have been lost, is
// counted too.
func TestNewsIsCounted(t *testing.T) {
	m := NewMetrics(prometheus.NewRegistry())
	if got := testutil.CollectAndCount(m.news); got != 2 {
		t.Errorf("news shows %d results before any, want sent and failed at 0", got)
	}
	news := func(result string) float64 { return testutil.ToFloat64(m.news.WithLabelValues(result)) }
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := t.Context()

	bus := &memBus{}
	bus.ready.Add(1)
	h := NewHub(bus, m)
	go h.Run(ctx)
	bus.ready.Wait()
	s := Publishing(store.NewMemory(), h, log)
	g, err := s.CreateGroup(ctx, "House", []string{"Jay"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddMember(ctx, g.ID, "Ali"); err != nil {
		t.Fatal(err)
	}
	waitForNewsOn(t, h)
	if news("sent") != 1 || news("failed") != 0 {
		t.Errorf("news: %v sent and %v failed, want 1 and 0", news("sent"), news("failed"))
	}

	bus.lose()
	if got := testutil.ToFloat64(m.resyncs); got != 1 {
		t.Errorf("resyncs: %v, want 1", got)
	}

	down := NewHub(failingBus{}, m)
	s = Publishing(store.NewMemory(), down, log)
	g, err = s.CreateGroup(ctx, "House", []string{"Jay"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddMember(ctx, g.ID, "Ali"); err != nil {
		t.Fatal(err)
	}
	waitForNewsOn(t, down)
	if news("sent") != 1 || news("failed") != 1 {
		t.Errorf("news: %v sent and %v failed, want 1 and 1", news("sent"), news("failed"))
	}
}

// waitForNewsOn waits for the news on its way through h to go out.
func waitForNewsOn(t *testing.T, h *Hub) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := h.Wait(ctx); err != nil {
		t.Fatalf("waiting for the news to go out: %v", err)
	}
}
