// Package live tells the browsers watching a group when it changes, so that
// what one phone saves shows on the others without reloading.
//
// The news says only that a group changed, and a browser that hears it reads
// the group again over the API. So news that never arrives, as when a phone
// sleeps or a server restarts, costs only an update that comes late: a
// browser also reads the group again each time it reconnects. The API stays
// the one source of truth.
//
// With one server, a Hub passes news straight to the browsers watching it.
// With several sharing a database, each browser watches through one of them,
// so the news must reach every server: a Bus, such as Redis, carries it.
package live

import (
	"context"
	"errors"
	"sync"
)

// MaxWatchers is the most browsers one server lets watch one group at once.
// A group has at most 50 people, so this leaves each a phone and a laptop.
const MaxWatchers = 100

var (
	ErrTooManyWatchers = errors.New("too many browsers are watching this group: close some tabs, then reload")
	ErrStopping        = errors.New("the server is stopping: try again in a moment")
)

// A Bus carries news of changes between the servers that share a database.
type Bus interface {
	// Publish tells every server, this one included, that a group changed.
	Publish(ctx context.Context, group string) error
	// Listen calls changed with the group of each piece of news, from any
	// server, until ctx ends. It calls missed when news may have been lost,
	// as after its connection broke.
	Listen(ctx context.Context, changed func(group string), missed func()) error
}

// Hub passes news of changes to the browsers watching each group through
// this server. Its methods are safe to call from many goroutines at once.
type Hub struct {
	bus     Bus // nil when this is the only server
	metrics *Metrics

	mu       sync.Mutex
	watchers map[string]map[*Watcher]struct{}
	stopping bool
	active   sync.WaitGroup // the watchers
	// sending counts the news on its way, from Publishing, and sent is
	// closed when the count falls to 0. A WaitGroup won't do: news may
	// start out while Wait waits, if requests are still running then.
	sending int
	sent    chan struct{}
}

// NewHub returns a Hub that passes news on through bus, or, with bus nil,
// only to the browsers watching through this server. It counts what it does
// in m, unless m is nil.
func NewHub(bus Bus, m *Metrics) *Hub {
	return &Hub{bus: bus, metrics: m, watchers: map[string]map[*Watcher]struct{}{}}
}

// Publish passes on that a group changed.
func (h *Hub) Publish(ctx context.Context, group string) error {
	if h.bus == nil {
		h.changed(group)
		return nil
	}
	return h.bus.Publish(ctx, group)
}

// Run passes on the news the bus brings, from every server, until ctx ends.
// Without a bus there is nothing to do.
func (h *Hub) Run(ctx context.Context) error {
	if h.bus == nil {
		<-ctx.Done()
		return nil
	}
	return h.bus.Listen(ctx, h.changed, h.missed)
}

// A Watcher hears when one group changes.
type Watcher struct {
	// Changes gets a value when the group changes. Changes close together
	// may come as one: each means only "read the group again". It is closed
	// when the server stops.
	Changes <-chan struct{}

	changes chan struct{}
	hub     *Hub
	group   string
	once    sync.Once
}

// Watch starts watching a group. Call Stop when done.
func (h *Hub) Watch(group string) (*Watcher, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopping {
		return nil, ErrStopping
	}
	if len(h.watchers[group]) >= MaxWatchers {
		return nil, ErrTooManyWatchers
	}
	// Room for one: a change that comes while one is waiting adds nothing.
	c := make(chan struct{}, 1)
	w := &Watcher{Changes: c, changes: c, hub: h, group: group}
	if h.watchers[group] == nil {
		h.watchers[group] = map[*Watcher]struct{}{}
	}
	h.watchers[group][w] = struct{}{}
	h.active.Add(1)
	h.metrics.watching(1)
	return w, nil
}

// Stop stops watching. It's safe to call more than once.
func (w *Watcher) Stop() {
	w.once.Do(func() {
		h := w.hub
		h.mu.Lock()
		if _, ok := h.watchers[w.group][w]; ok {
			delete(h.watchers[w.group], w)
			if len(h.watchers[w.group]) == 0 {
				delete(h.watchers, w.group)
			}
			close(w.changes)
			h.metrics.watching(-1)
		}
		h.mu.Unlock()
		h.active.Done()
	})
}

// Watching gives how many browsers are watching a group through this server.
func (h *Hub) Watching(group string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.watchers[group])
}

// changed tells everyone watching group. It never waits for a watcher: one
// that hasn't taken the last news yet will read the group again anyway.
func (h *Hub) changed(group string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for w := range h.watchers[group] {
		tell(w)
	}
}

// missed tells everyone watching any group, since news for any of them may
// have been lost.
func (h *Hub) missed() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.metrics.resynced()
	for _, group := range h.watchers {
		for w := range group {
			tell(w)
		}
	}
}

// tell gives w news, unless it has some waiting already. The caller holds
// h.mu, which keeps Stop from closing the channel meanwhile.
func tell(w *Watcher) {
	select {
	case w.changes <- struct{}{}:
	default:
	}
}

// Close tells everyone watching that the server is stopping, by closing
// their Changes, and turns away new watchers.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stopping = true
	for _, group := range h.watchers {
		for w := range group {
			close(w.changes)
		}
		h.metrics.watching(-len(group))
	}
	h.watchers = map[string]map[*Watcher]struct{}{}
}

// sendingNews counts news setting out.
func (h *Hub) sendingNews() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sending == 0 {
		h.sent = make(chan struct{})
	}
	h.sending++
}

// newsSent counts news gone out, or given up on.
func (h *Hub) newsSent() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sending--
	if h.sending == 0 {
		close(h.sent)
	}
}

// Wait waits until every watcher has stopped, and no news is on its way, or
// until ctx ends. Call it once the hub is closed, as when the server stops.
func (h *Hub) Wait(ctx context.Context) error {
	stopped := make(chan struct{})
	go func() {
		h.active.Wait()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-ctx.Done():
		return ctx.Err()
	}
	h.mu.Lock()
	sending, sent := h.sending, h.sent
	h.mu.Unlock()
	if sending == 0 {
		return nil
	}
	select {
	case <-sent:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
