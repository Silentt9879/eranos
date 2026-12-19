package remind

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/Silentt9879/eranos/internal/store"
)

// Queue is where reminders wait to be sent.
type Queue interface {
	// Publish puts a job on the queue, and returns once the queue has kept
	// it.
	Publish(ctx context.Context, job []byte) error
}

// Scheduler finds who is due a reminder, and queues it.
type Scheduler struct {
	Store store.Store
	Queue Queue
	Rules Rules
	Log   *slog.Logger
	// Metrics count the checks. Nil counts nothing.
	Metrics *Metrics
	// Now is the time. Nil means time.Now.
	Now func() time.Time
}

func (s *Scheduler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Check queues a reminder for everyone due one now, and says how many it
// queued. Someone is due one when they have a browser to remind them on,
// have owed at least Rules.Least for Rules.After, and haven't been reminded
// in that time. Reminders are only queued within Rules.Hours.
//
// Each reminder is claimed in the store before it's queued, so that of
// several Schedulers checking at once, one queues it. If it can't be
// queued, the claim is released, and the person is due again at the next
// check.
func (s *Scheduler) Check(ctx context.Context) (int, error) {
	// The store keeps times to the microsecond: the claim must be released
	// at the time it was made.
	now := s.now().UTC().Truncate(time.Microsecond)
	if !s.Rules.Hours.Open(now) {
		return 0, nil
	}
	since := now.Add(-s.Rules.After)
	subs, err := s.Store.Subscribers(ctx, since)
	if err != nil {
		return 0, err
	}

	// Read each group once, however many in it are due.
	var groups []string
	members := map[string][]string{}
	for _, sub := range subs {
		if members[sub.GroupID] == nil {
			groups = append(groups, sub.GroupID)
		}
		members[sub.GroupID] = append(members[sub.GroupID], sub.MemberID)
	}
	queued := 0
	for _, id := range groups {
		_, expenses, payments, err := records(ctx, s.Store, id)
		if err != nil {
			return queued, err
		}
		for _, member := range members[id] {
			if !owedThroughout(member, expenses, payments, since, s.Rules.Least) {
				continue
			}
			claimed, err := s.Store.ClaimReminder(ctx, id, member, now, since)
			if err != nil {
				return queued, err
			}
			if !claimed {
				continue
			}
			job, err := json.Marshal(Job{Group: id, Member: member, At: now})
			if err == nil {
				err = s.Queue.Publish(ctx, job)
			}
			if err != nil {
				// When the queue can't be reached, every other reminder would
				// fail the same way: leave them for the next check.
				s.release(ctx, id, member, now)
				return queued, fmt.Errorf("queueing a reminder: %w", err)
			}
			queued++
		}
	}
	return queued, nil
}

// release undoes the claim on a reminder made at at, even as the server
// stops: it's why the reminder couldn't be queued.
func (s *Scheduler) release(ctx context.Context, group, member string, at time.Time) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.Store.ReleaseReminder(ctx, group, member, at); err != nil {
		// Then they're reminded a week later than they should be.
		s.Log.Error("releasing a reminder that couldn't be queued", "who", ref(group, member), "err", err)
	}
}

// Run checks every so often, until ctx is done.
func (s *Scheduler) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		check, cancel := context.WithTimeout(ctx, every)
		n, err := s.Check(check)
		cancel()
		s.Metrics.checked(n, err, ctx.Err() != nil)
		switch {
		case err != nil && ctx.Err() == nil:
			s.Log.Error("checking who is due a reminder", "queued", n, "err", err)
		case n > 0:
			s.Log.Info("queued reminders", "queued", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// records reads a group, its expenses and its payments.
func records(ctx context.Context, s store.Store, id string) (store.Group, []store.Expense, []store.Payment, error) {
	g, err := s.Group(ctx, id)
	if err != nil {
		return store.Group{}, nil, nil, err
	}
	expenses, err := s.Expenses(ctx, id)
	if err != nil {
		return store.Group{}, nil, nil, err
	}
	payments, err := s.Payments(ctx, id)
	if err != nil {
		return store.Group{}, nil, nil, err
	}
	return g, expenses, payments, nil
}
