package live

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/Silentt9879/eranos/internal/store"
)

// Publishing wraps a store so that each change it saves to a group is passed
// on through hub. A request sent again that saves nothing new passes nothing
// on, and neither does one that fails.
//
// The change is saved first, and passed on after, in the background: the
// request doesn't wait for it. If passing it on fails, as while Redis is
// down, the failure is logged, and the browsers catch up when they next
// read the group. Hub.Wait waits for the news on its way.
func Publishing(s store.Store, hub *Hub, log *slog.Logger) store.Store {
	return &publishing{Store: s, hub: hub, log: log, news: map[string]bool{}}
}

// publishWithin is how long news has to go out. A request doesn't wait for
// it, so it can be long enough to ride out Redis restarting: go-redis took
// up to 2.5 seconds to publish again once Redis was back.
const publishWithin = 10 * time.Second

type publishing struct {
	store.Store
	hub *Hub
	log *slog.Logger

	mu sync.Mutex
	// news holds the groups with news going out, and whether each has
	// changed again since that news started out.
	news map[string]bool
}

func (p *publishing) AddMember(ctx context.Context, groupID, name string) (store.Member, error) {
	m, err := p.Store.AddMember(ctx, groupID, name)
	p.publish(groupID, err == nil)
	return m, err
}

func (p *publishing) AddExpense(ctx context.Context, groupID string, e store.Expense, idem store.Idempotency) (store.Expense, bool, error) {
	saved, replayed, err := p.Store.AddExpense(ctx, groupID, e, idem)
	p.publish(groupID, err == nil && !replayed)
	return saved, replayed, err
}

func (p *publishing) UpdateExpense(ctx context.Context, groupID, id string, version int64, e store.Expense) (store.Expense, error) {
	saved, err := p.Store.UpdateExpense(ctx, groupID, id, version, e)
	p.publish(groupID, err == nil)
	return saved, err
}

func (p *publishing) DeleteExpense(ctx context.Context, groupID, id string, version int64) error {
	err := p.Store.DeleteExpense(ctx, groupID, id, version)
	p.publish(groupID, err == nil)
	return err
}

func (p *publishing) AddPayment(ctx context.Context, groupID string, pay store.Payment, idem store.Idempotency) (store.Payment, bool, error) {
	saved, replayed, err := p.Store.AddPayment(ctx, groupID, pay, idem)
	p.publish(groupID, err == nil && !replayed)
	return saved, replayed, err
}

func (p *publishing) DeletePayment(ctx context.Context, groupID, id string) error {
	err := p.Store.DeletePayment(ctx, groupID, id)
	p.publish(groupID, err == nil)
	return err
}

// publish passes on that a group changed, if it did. A group has news going
// out at most once at a time, so that while Redis is down, its news doesn't
// pile up: a change saved meanwhile goes out after it, once for them all.
func (p *publishing) publish(groupID string, changed bool) {
	if !changed {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	_, going := p.news[groupID]
	p.news[groupID] = true
	if !going {
		p.hub.sendingNews()
		go p.send(groupID)
	}
}

// send publishes a group's news until there's none left. Each round tells of
// every change saved before it began.
func (p *publishing) send(groupID string) {
	defer p.hub.newsSent()
	for {
		p.mu.Lock()
		if !p.news[groupID] {
			delete(p.news, groupID)
			p.mu.Unlock()
			return
		}
		p.news[groupID] = false
		p.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), publishWithin)
		err := p.hub.Publish(ctx, groupID)
		cancel()
		p.hub.metrics.newsWent(err)
		if err != nil {
			p.log.Warn("couldn't pass on a change to the browsers watching", "err", err)
		}
	}
}
