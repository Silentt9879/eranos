package live_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Silentt9879/eranos/internal/ledger"
	"github.com/Silentt9879/eranos/internal/live"
	"github.com/Silentt9879/eranos/internal/store"
	"github.com/Silentt9879/eranos/internal/store/storetest"
)

// Passing changes on doesn't change how the store behaves: the wrapped
// store passes every test a store must.
func TestPublishingIsStillAStore(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	storetest.Run(t, func(*testing.T) store.Store {
		return live.Publishing(store.NewMemory(), live.NewHub(nil, nil), log)
	})
}

// recordingBus remembers what was published, or fails to publish. Like
// Redis, it publishes nothing once its context has ended.
type recordingBus struct {
	mu   sync.Mutex
	news []string
	fail error
}

func (b *recordingBus) Publish(ctx context.Context, group string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fail != nil {
		return b.fail
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	b.news = append(b.news, group)
	return nil
}

func (b *recordingBus) Listen(ctx context.Context, _ func(string), _ func()) error {
	<-ctx.Done()
	return nil
}

// took gives what was published since it was last called.
func (b *recordingBus) took() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	news := b.news
	b.news = nil
	return news
}

// Each change saved is passed on, once, for its group. A read, a request
// sent again that saves nothing new, and a refused request pass nothing on.
func TestEachSavedChangeIsPassedOn(t *testing.T) {
	ctx := t.Context()
	bus := &recordingBus{}
	hub := live.NewHub(bus, nil)
	s := live.Publishing(store.NewMemory(), hub, slog.New(slog.NewTextHandler(io.Discard, nil)))
	g, err := s.CreateGroup(ctx, "House", []string{"Jay", "Ali"})
	if err != nil {
		t.Fatal(err)
	}
	jay, ali := g.Members[0].ID, g.Members[1].ID
	e := store.Expense{Description: "Petrol", Amount: 2000, PaidBy: jay, SpentOn: "2026-12-19",
		Shares: []ledger.Share{{Member: jay, Amount: 1000}, {Member: ali, Amount: 1000}}}
	p := store.Payment{From: ali, To: jay, Amount: 1000, PaidOn: "2026-12-19"}
	idem := store.Idempotency{Key: "k1", Fingerprint: "f1"}
	var saved store.Expense
	var paid store.Payment

	steps := []struct {
		name string
		do   func() error
		want int
	}{
		{"adding someone", func() error { _, err := s.AddMember(ctx, g.ID, "Mei"); return err }, 1},
		{"someone already there", func() error { _, err := s.AddMember(ctx, g.ID, "jay"); return err }, 0},
		{"adding an expense", func() error { var err error; saved, _, err = s.AddExpense(ctx, g.ID, e, idem); return err }, 1},
		{"the same expense again", func() error { _, _, err := s.AddExpense(ctx, g.ID, e, idem); return err }, 0},
		{"changing it", func() error { _, err := s.UpdateExpense(ctx, g.ID, saved.ID, 1, e); return err }, 1},
		{"changing an old version", func() error { _, err := s.UpdateExpense(ctx, g.ID, saved.ID, 1, e); return err }, 0},
		{"adding a payment", func() error { var err error; paid, _, err = s.AddPayment(ctx, g.ID, p, idem); return err }, 1},
		{"the same payment again", func() error { _, _, err := s.AddPayment(ctx, g.ID, p, idem); return err }, 0},
		{"an expense paid by a stranger", func() error {
			stranger := e
			stranger.PaidBy = "STRANGER"
			_, _, err := s.AddExpense(ctx, g.ID, stranger, store.Idempotency{Key: "k2", Fingerprint: "f2"})
			return refused(err)
		}, 0},
		{"a payment from a stranger", func() error {
			stranger := p
			stranger.From = "STRANGER"
			_, _, err := s.AddPayment(ctx, g.ID, stranger, store.Idempotency{Key: "k3", Fingerprint: "f3"})
			return refused(err)
		}, 0},
		{"deleting a payment that isn't there", func() error { return refused(s.DeletePayment(ctx, g.ID, "NOSUCHPAYMENT")) }, 0},
		{"reading", func() error {
			_, err := s.Expenses(ctx, g.ID)
			if err == nil {
				_, err = s.Payments(ctx, g.ID)
			}
			return err
		}, 0},
		{"deleting the payment", func() error { return s.DeletePayment(ctx, g.ID, paid.ID) }, 1},
		{"deleting the expense", func() error { return s.DeleteExpense(ctx, g.ID, saved.ID, 2) }, 1},
		{"deleting it again", func() error { return s.DeleteExpense(ctx, g.ID, saved.ID, 2) }, 0},
	}
	for _, step := range steps {
		if err := step.do(); (step.want == 1 && err != nil) || errors.Is(err, errNotRefused) {
			t.Fatalf("%s: %v", step.name, err)
		}
		waitForNews(t, hub)
		news := bus.took()
		if len(news) != step.want || slices.ContainsFunc(news, func(group string) bool { return group != g.ID }) {
			t.Errorf("%s passed on %q, want the group %d time(s)", step.name, news, step.want)
		}
	}
}

// leaving is a store whose browser leaves while a member is being added.
type leaving struct {
	store.Store
	leave context.CancelFunc
}

func (l leaving) AddMember(ctx context.Context, groupID, name string) (store.Member, error) {
	m, err := l.Store.AddMember(ctx, groupID, name)
	l.leave()
	return m, err
}

// A change is passed on even if the browser that made it has left by the
// time it's saved, which ends its request.
func TestNewsOutlivesTheRequest(t *testing.T) {
	bus := &recordingBus{}
	hub := live.NewHub(bus, nil)
	ctx, leave := context.WithCancel(t.Context())
	defer leave()
	memory := store.NewMemory()
	s := live.Publishing(leaving{memory, leave}, hub, slog.New(slog.NewTextHandler(io.Discard, nil)))
	g, err := memory.CreateGroup(t.Context(), "House", []string{"Jay"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddMember(ctx, g.ID, "Ali"); err != nil {
		t.Fatal(err)
	}
	waitForNews(t, hub)
	if news := bus.took(); len(news) != 1 {
		t.Errorf("passed on %q, want the group once", news)
	}
}

var errNotRefused = errors.New("it should have been refused")

// refused is for a step that should be refused: it gives an error only if
// the step wasn't.
func refused(err error) error {
	if err == nil {
		return errNotRefused
	}
	return nil
}

// If the news can't be passed on, the change is still saved, and the
// failure is logged, without the group's ID.
func TestAFailedPublishDoesntFailTheRequest(t *testing.T) {
	var logs bytes.Buffer
	bus := &recordingBus{fail: errors.New("dial tcp 127.0.0.1:6379: connection refused")}
	hub := live.NewHub(bus, nil)
	s := live.Publishing(store.NewMemory(), hub, slog.New(slog.NewTextHandler(&logs, nil)))
	g, err := s.CreateGroup(t.Context(), "House", []string{"Jay"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddMember(t.Context(), g.ID, "Ali"); err != nil {
		t.Fatalf("adding someone while news can't be passed on: %v", err)
	}
	if got := len(members(t, s, g.ID)); got != 2 {
		t.Errorf("the group has %d people, want 2", got)
	}
	waitForNews(t, hub)
	if !strings.Contains(logs.String(), "connection refused") || strings.Contains(logs.String(), g.ID) {
		t.Errorf("the log says %q, want the failure without the group's ID", logs.String())
	}
}

// slowBus holds each publish up until released.
type slowBus struct {
	recordingBus
	started chan string
	release chan struct{}
}

func (b *slowBus) Publish(ctx context.Context, group string) error {
	b.started <- group
	select {
	case <-b.release:
		return b.recordingBus.Publish(ctx, group)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// News goes out in the background: a request doesn't wait for it. While a
// group's news is held up, as while Redis is down, the changes saved
// meanwhile go out after it, once for them all.
func TestNewsGoesOutInTheBackground(t *testing.T) {
	ctx := t.Context()
	bus := &slowBus{started: make(chan string, 100), release: make(chan struct{})}
	hub := live.NewHub(bus, nil)
	memory := store.NewMemory()
	s := live.Publishing(memory, hub, slog.New(slog.NewTextHandler(io.Discard, nil)))
	a, errA := memory.CreateGroup(ctx, "A", []string{"Jay"})
	b, errB := memory.CreateGroup(ctx, "B", []string{"Jay"})
	if err := errors.Join(errA, errB); err != nil {
		t.Fatal(err)
	}

	saved := make(chan error, 1)
	go func() {
		_, err := s.AddMember(ctx, a.ID, "Ali")
		<-bus.started // A's news is on its way, and held up
		for i := range 20 {
			if err == nil {
				_, err = s.AddMember(ctx, a.ID, fmt.Sprint("Ali ", i))
			}
		}
		if err == nil {
			_, err = s.AddMember(ctx, b.ID, "Ali")
		}
		saved <- err
	}()
	select {
	case err := <-saved:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Error("the requests waited for the news to go out")
	}
	close(bus.release)
	waitForNews(t, hub)

	counts := map[string]int{}
	for _, group := range bus.took() {
		counts[group]++
	}
	// A: the news held up, then one for the 20 changes made meanwhile.
	if counts[a.ID] != 2 || counts[b.ID] != 1 || len(counts) != 2 {
		t.Errorf("passed on %v, want A twice and B once", counts)
	}
}

// waitForNews waits for the news on its way to go out.
func waitForNews(t *testing.T, hub *live.Hub) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := hub.Wait(ctx); err != nil {
		t.Fatalf("waiting for the news to go out: %v", err)
	}
}

func members(t *testing.T, s store.Store, groupID string) []store.Member {
	t.Helper()
	g, err := s.Group(t.Context(), groupID)
	if err != nil {
		t.Fatal(err)
	}
	return g.Members
}
