package live

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// heard reports whether w has news waiting, without waiting for any.
func heard(w *Watcher) bool {
	select {
	case _, open := <-w.Changes:
		return open
	default:
		return false
	}
}

func watch(t *testing.T, h *Hub, group string) *Watcher {
	t.Helper()
	w, err := h.Watch(group)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Stop)
	return w
}

// News of a change reaches everyone watching that group, and nobody else.
func TestNewsReachesTheGroupsWatchers(t *testing.T) {
	h := NewHub(nil, nil)
	a1, a2, b := watch(t, h, "A"), watch(t, h, "A"), watch(t, h, "B")

	if err := h.Publish(t.Context(), "A"); err != nil {
		t.Fatal(err)
	}
	if !heard(a1) || !heard(a2) {
		t.Error("someone watching A didn't hear of A's change")
	}
	if heard(b) {
		t.Error("someone watching B heard of A's change")
	}
}

// Passing news on never waits for a browser that's slow to take it: news
// that comes while some is waiting adds nothing, since either way the
// browser reads the group again.
func TestNewsNeverWaits(t *testing.T) {
	h := NewHub(nil, nil)
	w := watch(t, h, "A")
	done := make(chan struct{})
	go func() {
		for range 1000 {
			h.Publish(context.Background(), "A")
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("publishing waited for a watcher that wasn't listening")
	}
	if !heard(w) {
		t.Error("the watcher heard nothing")
	}
	if heard(w) {
		t.Error("the watcher heard more than once for changes it hadn't taken yet")
	}
}

// A watcher that stops leaves nothing behind, and stopping twice is safe.
func TestStoppingLeavesNothingBehind(t *testing.T) {
	h := NewHub(nil, nil)
	w, err := h.Watch("A")
	if err != nil {
		t.Fatal(err)
	}
	if got := h.Watching("A"); got != 1 {
		t.Errorf("watching A: %d, want 1", got)
	}
	w.Stop()
	w.Stop()
	if got := h.Watching("A"); got != 0 {
		t.Errorf("watching A after the stop: %d, want 0", got)
	}
	if _, open := <-w.Changes; open {
		t.Error("a stopped watcher's Changes is still open")
	}
	h.Publish(t.Context(), "A")
	if err := waitOn(t.Context(), t, h); err != nil {
		t.Errorf("waiting with nobody watching: %v", err)
	}
}

// One server lets at most MaxWatchers browsers watch a group, and a place
// frees up when one stops. Other groups aren't affected.
func TestAGroupHasAtMostMaxWatchers(t *testing.T) {
	h := NewHub(nil, nil)
	var first *Watcher
	for i := range MaxWatchers {
		w := watch(t, h, "A")
		if i == 0 {
			first = w
		}
	}
	if _, err := h.Watch("A"); !errors.Is(err, ErrTooManyWatchers) {
		t.Errorf("one more: %v, want ErrTooManyWatchers", err)
	}
	watch(t, h, "B")
	first.Stop()
	watch(t, h, "A")
}

// Closing tells every watcher the server is stopping, turns new ones away,
// and Wait waits for the watchers to stop.
func TestCloseTellsEveryoneAndWaits(t *testing.T) {
	h := NewHub(nil, nil)
	a, b := watch(t, h, "A"), watch(t, h, "B")
	h.Close()
	for _, w := range []*Watcher{a, b} {
		if _, open := <-w.Changes; open {
			t.Error("a watcher's Changes is still open after Close")
		}
	}
	if _, err := h.Watch("A"); !errors.Is(err, ErrStopping) {
		t.Errorf("watching after Close: %v, want ErrStopping", err)
	}
	h.Publish(t.Context(), "A") // nobody to tell, and nothing to break

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := waitOn(ctx, t, h); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("waiting while two watchers haven't stopped: %v", err)
	}
	a.Stop()
	b.Stop()
	if err := waitOn(t.Context(), t, h); err != nil {
		t.Errorf("waiting once they stopped: %v", err)
	}
}

// waitOn runs h.Wait, and fails the test if it hasn't returned within 2
// seconds, rather than hang.
func waitOn(ctx context.Context, t *testing.T, h *Hub) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- h.Wait(ctx) }()
	select {
	case err := <-done:
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("Wait didn't return")
		return nil
	}
}

// memBus is a Bus between hubs in one test, as Redis is between servers.
type memBus struct {
	mu        sync.Mutex
	listeners []func(string)
	missers   []func()
	ready     sync.WaitGroup
}

func (b *memBus) Publish(_ context.Context, group string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, l := range b.listeners {
		l(group)
	}
	return nil
}

func (b *memBus) Listen(ctx context.Context, changed func(string), missed func()) error {
	b.mu.Lock()
	b.listeners = append(b.listeners, changed)
	b.missers = append(b.missers, missed)
	b.mu.Unlock()
	b.ready.Done()
	<-ctx.Done()
	return nil
}

// lose is what happens when the connection to Redis breaks and is made again.
func (b *memBus) lose() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, m := range b.missers {
		m()
	}
}

// With a bus, a change saved through one server reaches the browsers
// watching through another. When news may have been lost, every watcher
// is told to read its group again.
func TestABusCarriesNewsBetweenServers(t *testing.T) {
	bus := &memBus{}
	bus.ready.Add(2)
	one, two := NewHub(bus, nil), NewHub(bus, nil)
	for _, h := range []*Hub{one, two} {
		go h.Run(t.Context())
	}
	bus.ready.Wait()

	onTwo := watch(t, two, "A")
	elsewhere := watch(t, two, "B")
	if err := one.Publish(t.Context(), "A"); err != nil {
		t.Fatal(err)
	}
	if !heard(onTwo) {
		t.Error("a change saved through one server didn't reach a watcher on the other")
	}
	if heard(elsewhere) {
		t.Error("a watcher of another group heard of it")
	}

	bus.lose()
	if !heard(onTwo) || !heard(elsewhere) {
		t.Error("after news may have been lost, a watcher wasn't told to read its group again")
	}
}

// Watching, stopping and publishing all at once, from many goroutines.
func TestAllAtOnce(t *testing.T) {
	h := NewHub(nil, nil)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			for range 200 {
				w, err := h.Watch("A")
				if err != nil {
					t.Error(err)
					return
				}
				h.Publish(context.Background(), "A")
				if i%2 == 0 {
					heard(w)
				}
				w.Stop()
			}
		})
	}
	wg.Wait()
	if got := h.Watching("A"); got != 0 {
		t.Errorf("watching A at the end: %d, want 0", got)
	}
}

// Wait copes with news setting out while it waits, as it may when a server
// stops with requests still running, and waits for that news too.
func TestWaitWhileNewsComesAndGoes(t *testing.T) {
	h := NewHub(nil, nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 5000 {
			h.sendingNews()
			h.newsSent()
		}
	}()
	for range 500 {
		if err := waitOn(t.Context(), t, h); err != nil {
			t.Fatal(err)
		}
	}
	<-done

	h.sendingNews()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := waitOn(ctx, t, h); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("waiting with news on its way: %v", err)
	}
	h.newsSent()
	if err := waitOn(t.Context(), t, h); err != nil {
		t.Errorf("waiting once it's gone: %v", err)
	}
}
