package remind

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/Silentt9879/eranos/internal/money"
	"github.com/Silentt9879/eranos/internal/push"
	"github.com/Silentt9879/eranos/internal/store"
)

// Sender sends a message to a browser through its push service. A
// *push.Sender is one.
type Sender interface {
	Send(ctx context.Context, sub push.Subscription, m push.Message) error
}

// MaxTries is how many times a reminder is sent to a browser whose push
// service can't take it, before it's given up on.
const MaxTries = 5

// lateAfter is how long after it was queued a reminder can still be sent.
// One that waited longer, as when no worker was running, is released, and
// queued again at the next check within the sending hours.
const lateAfter = time.Hour

// keepFor is how long a push service keeps a reminder for a phone that's
// off. One it can't deliver by then is dropped, and the person is reminded
// again after Rules.After.
const keepFor = 4 * time.Hour

// Worker sends the reminders on the queue.
type Worker struct {
	Store  store.Store
	Sender Sender
	Rules  Rules
	Log    *slog.Logger
	// Metrics count what push services say. Nil counts nothing.
	Metrics *Metrics
	// Now is the time. Nil means time.Now.
	Now func() time.Time
}

func (w *Worker) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

// Handle sends the reminder a job describes to each of the person's
// browsers, saying what they owe now: nothing, if they've settled up since
// it was queued. It forgets browsers that have gone.
//
// It returns a job to queue again, to try later, if some push services
// couldn't take the reminder, or the store couldn't be read. It returns an
// error if the job should be given up on: it can't be read, or it was
// tried MaxTries times.
func (w *Worker) Handle(ctx context.Context, body []byte) (again []byte, err error) {
	var job Job
	if err := json.Unmarshal(body, &job); err != nil || job.Group == "" || job.Member == "" || job.At.IsZero() {
		return nil, errJob
	}
	who := ref(job.Group, job.Member)
	if now := w.now(); now.Sub(job.At) > lateAfter || !w.Rules.Hours.Open(now) {
		if err := w.Store.ReleaseReminder(ctx, job.Group, job.Member, job.At); err != nil {
			return w.later(job, job.Only, err)
		}
		w.Log.Info("released a reminder too late to send", "who", who)
		return nil, nil
	}

	g, expenses, payments, err := records(ctx, w.Store, job.Group)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return w.later(job, job.Only, err)
	}
	to := owing(job.Member, g, expenses, payments)
	var total money.Sen
	for _, t := range to {
		total += t.Amount
	}
	if total < w.Rules.Least {
		w.Log.Info("a reminder isn't needed any more", "who", who)
		return nil, nil
	}
	subs, err := w.Store.Subscriptions(ctx, job.Group, job.Member)
	if err != nil {
		return w.later(job, job.Only, err)
	}
	if job.Only != nil {
		subs = slices.DeleteFunc(subs, func(s store.Subscription) bool {
			return !slices.Contains(job.Only, browser(s.Endpoint))
		})
	}

	payload, err := json.Marshal(notification(g, job.Member, to))
	if err != nil {
		return nil, err
	}
	m := push.Message{Payload: payload, TTL: keepFor, Topic: who}
	errs := make([]error, len(subs))
	var wg sync.WaitGroup
	for i, s := range subs {
		wg.Go(func() {
			errs[i] = w.Sender.Send(ctx, push.Subscription{Endpoint: s.Endpoint, P256DH: s.P256DH, Auth: s.Auth}, m)
		})
	}
	wg.Wait()

	var sent int
	var retry []string
	for i, err := range errs {
		// The push service's host says whose browser it is, and nothing of
		// whom: the rest of the endpoint stays out of the log.
		service := "?"
		if u, perr := url.Parse(subs[i].Endpoint); perr == nil {
			service = u.Hostname()
		}
		switch {
		case err == nil:
			sent++
			w.Metrics.pushed(pushSent)
		case errors.Is(err, push.ErrGone):
			w.Metrics.pushed(pushGone)
			if err := w.Store.ForgetEndpoint(ctx, subs[i].Endpoint); err != nil {
				w.Log.Error("forgetting a browser that has gone", "who", who, "service", service, "err", err)
			} else {
				w.Log.Info("forgot a browser that has gone", "who", who, "service", service)
			}
		case push.Retry(err):
			w.Metrics.pushed(pushRetry)
			retry = append(retry, browser(subs[i].Endpoint))
			w.Log.Warn("a push service couldn't take a reminder", "who", who, "service", service, "err", err)
		default:
			w.Metrics.pushed(pushRefused)
			w.Log.Error("a push service refused a reminder", "who", who, "service", service, "err", err)
		}
	}
	if sent > 0 {
		w.Log.Info("sent a reminder", "who", who, "browsers", sent, "try", job.Tries+1)
	}
	if retry != nil {
		return w.later(job, retry, fmt.Errorf("%d push service(s) couldn't take it", len(retry)))
	}
	return nil, nil
}

// later gives the job to try again, for the browsers in only (all of the
// person's, if nil), or the error to give it up with after MaxTries.
func (w *Worker) later(job Job, only []string, why error) ([]byte, error) {
	job.Tries++
	if job.Tries >= MaxTries {
		return nil, fmt.Errorf("gave up on a reminder after %d tries: %w", job.Tries, why)
	}
	w.Log.Warn("trying a reminder again later", "who", ref(job.Group, job.Member), "tries", job.Tries, "err", why)
	job.Only = only
	return json.Marshal(job)
}
