package remind

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Silentt9879/eranos/internal/ledger"
	"github.com/Silentt9879/eranos/internal/money"
	"github.com/Silentt9879/eranos/internal/push"
	"github.com/Silentt9879/eranos/internal/store"
)

// noon is when the tests check who is due: within the sending hours.
var noon = time.Date(2026, 12, 21, 12, 0, 0, 0, myt)

// house is a group where Mei paid RM150.00 for groceries, split three ways,
// over a week ago, so that Ali and Jay each owe her RM50.00. Ali has two
// browsers to remind him on, and Jay one.
type house struct {
	store  *aged
	group  store.Group
	ali    string
	mei    string
	jay    string
	log    bytes.Buffer
	queue  queue
	sender sender
}

const (
	aliPhone  = "https://fcm.googleapis.com/fcm/send/ali-phone"
	aliLaptop = "https://wns2-sg2p.notify.windows.com/w/?token=ali-laptop"
	jayPhone  = "https://web.push.apple.com/jay-phone"
)

func newHouse(t *testing.T) *house {
	t.Helper()
	h := &house{store: &aged{Store: store.NewMemory(), at: map[string]time.Time{}, old: noon.AddDate(0, 0, -10)}}
	ctx := t.Context()
	g, err := h.store.CreateGroup(ctx, "Sri Petaling house", []string{"Ali", "Mei", "Jay"})
	if err != nil {
		t.Fatal(err)
	}
	h.group = g
	h.ali, h.mei, h.jay = g.Members[0].ID, g.Members[1].ID, g.Members[2].ID
	shares, _ := ledger.SplitEqual(15000, []string{h.ali, h.mei, h.jay})
	if _, _, err := h.store.AddExpense(ctx, g.ID, store.Expense{Description: "Groceries", Amount: 15000, PaidBy: h.mei, SpentOn: "2026-12-11", Shares: shares}, store.Idempotency{}); err != nil {
		t.Fatal(err)
	}
	h.subscribe(t, h.ali, aliPhone)
	h.subscribe(t, h.ali, aliLaptop)
	h.subscribe(t, h.jay, jayPhone)
	t.Cleanup(func() {
		// Nothing logged says which group, or which browser.
		for _, secret := range []string{g.ID, "ali-phone", "ali-laptop", "jay-phone"} {
			if strings.Contains(h.log.String(), secret) {
				t.Errorf("the log holds %q:\n%s", secret, h.log.String())
			}
		}
	})
	return h
}

func (h *house) subscribe(t *testing.T, member, endpoint string) {
	t.Helper()
	if err := h.store.Subscribe(t.Context(), h.group.ID, member, store.Subscription{Endpoint: endpoint, P256DH: "key-" + endpoint, Auth: "auth-" + endpoint}); err != nil {
		t.Fatal(err)
	}
}

// pay records a payment, made at a time.
func (h *house) pay(t *testing.T, from, to string, amount money.Sen, at time.Time) {
	t.Helper()
	p, _, err := h.store.AddPayment(t.Context(), h.group.ID, store.Payment{From: from, To: to, Amount: amount, PaidOn: "2026-12-20"}, store.Idempotency{})
	if err != nil {
		t.Fatal(err)
	}
	h.store.at[p.ID] = at
}

func (h *house) logger() *slog.Logger { return slog.New(slog.NewTextHandler(&h.log, nil)) }

func (h *house) scheduler(at time.Time) *Scheduler {
	return &Scheduler{Store: h.store, Queue: &h.queue, Rules: Default, Log: h.logger(), Now: func() time.Time { return at }}
}

func (h *house) worker(at time.Time) *Worker {
	return &Worker{Store: h.store, Sender: &h.sender, Rules: Default, Log: h.logger(), Now: func() time.Time { return at }}
}

// aged has the records added at the times it says, rather than when they
// were: at the time at gives for a record's ID, or else at old.
type aged struct {
	store.Store
	mu  sync.Mutex
	at  map[string]time.Time
	old time.Time
}

func (a *aged) when(id string) time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	if t, ok := a.at[id]; ok {
		return t
	}
	return a.old
}

func (a *aged) Expenses(ctx context.Context, id string) ([]store.Expense, error) {
	es, err := a.Store.Expenses(ctx, id)
	for i := range es {
		es[i].CreatedAt = a.when(es[i].ID)
	}
	return es, err
}

func (a *aged) Payments(ctx context.Context, id string) ([]store.Payment, error) {
	ps, err := a.Store.Payments(ctx, id)
	for i := range ps {
		ps[i].CreatedAt = a.when(ps[i].ID)
	}
	return ps, err
}

// queue keeps what's published, unless told to fail.
type queue struct {
	mu   sync.Mutex
	jobs []Job
	fail error
}

func (q *queue) Publish(_ context.Context, body []byte) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.fail != nil {
		return q.fail
	}
	var j Job
	if err := json.Unmarshal(body, &j); err != nil {
		return err
	}
	q.jobs = append(q.jobs, j)
	return nil
}

func (q *queue) take() []Job {
	q.mu.Lock()
	defer q.mu.Unlock()
	jobs := q.jobs
	q.jobs = nil
	return jobs
}

// sender keeps what's sent, and answers with the error fail has for the
// endpoint, if any.
type sender struct {
	mu   sync.Mutex
	sent []sent
	fail map[string]error
}

type sent struct {
	sub push.Subscription
	m   push.Message
}

func (s *sender) Send(_ context.Context, sub push.Subscription, m push.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, sent{sub, m})
	return s.fail[sub.Endpoint]
}

// to gives the endpoints sent to since it was last asked, in order.
func (s *sender) to() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, x := range s.sent {
		out = append(out, x.sub.Endpoint)
	}
	s.sent = nil
	slices.Sort(out)
	return out
}

func whom(jobs []Job) []string {
	var out []string
	for _, j := range jobs {
		out = append(out, j.Member)
	}
	slices.Sort(out)
	return out
}

func sorted(s ...string) []string {
	slices.Sort(s)
	return s
}

func check(t *testing.T, s *Scheduler, want int) {
	t.Helper()
	n, err := s.Check(t.Context())
	if err != nil || n != want {
		t.Fatalf("queued %d, %v; want %d", n, err, want)
	}
}

// Everyone who has owed money for a week is queued a reminder, once a
// week, saying who and when.
func TestDueAreQueuedOnceAWeek(t *testing.T) {
	h := newHouse(t)
	at := noon.UTC()
	check(t, h.scheduler(noon), 2)
	jobs := h.queue.take()
	if got, want := whom(jobs), sorted(h.ali, h.jay); !slices.Equal(got, want) {
		t.Fatalf("queued %v, want %v", got, want)
	}
	for _, j := range jobs {
		if j.Group != h.group.ID || !j.At.Equal(at) || j.Tries != 0 || j.Only != nil {
			t.Errorf("job %+v", j)
		}
	}

	check(t, h.scheduler(noon), 0)
	check(t, h.scheduler(noon.Add(time.Hour)), 0)
	check(t, h.scheduler(noon.Add(Default.After-time.Minute)), 0)
	check(t, h.scheduler(noon.Add(Default.After+time.Minute)), 2)
}

// Only those who owe money, have for a week, and have a browser to remind
// them on are reminded.
func TestOnlyThoseWhoOweAreQueued(t *testing.T) {
	h := newHouse(t)
	h.subscribe(t, h.mei, "https://fcm.googleapis.com/fcm/send/mei-phone")
	h.pay(t, h.jay, h.mei, 5000, noon.Add(-time.Hour))
	if err := h.store.Unsubscribe(t.Context(), h.group.ID, h.ali, aliPhone); err != nil {
		t.Fatal(err)
	}
	check(t, h.scheduler(noon), 1)
	if got := whom(h.queue.take()); !slices.Equal(got, []string{h.ali}) {
		t.Errorf("queued %v, want Ali alone", got)
	}
	if err := h.store.Unsubscribe(t.Context(), h.group.ID, h.ali, aliLaptop); err != nil {
		t.Fatal(err)
	}
	check(t, h.scheduler(noon.Add(Default.After+time.Minute)), 0)
}

// Reminders are queued only within the sending hours. Nothing is claimed
// outside them.
func TestQueuedOnlyWithinHours(t *testing.T) {
	h := newHouse(t)
	early := time.Date(2026, 12, 21, 9, 59, 0, 0, myt)
	check(t, h.scheduler(early), 0)
	check(t, h.scheduler(early.Add(time.Minute)), 2)
	late := time.Date(2026, 12, 28, 20, 0, 0, 0, myt)
	check(t, h.scheduler(late), 0)
	check(t, h.scheduler(late.Add(-time.Minute)), 2)
}

// A reminder that can't be queued is released, and queued at the next
// check.
func TestUnqueuedRemindersAreReleased(t *testing.T) {
	h := newHouse(t)
	h.queue.fail = errors.New("the queue is down")
	n, err := h.scheduler(noon).Check(t.Context())
	if n != 0 || err == nil || !strings.Contains(err.Error(), "the queue is down") {
		t.Fatalf("queued %d, %v", n, err)
	}
	h.queue.fail = nil
	check(t, h.scheduler(noon.Add(time.Minute)), 2)
}

// Of several schedulers checking at once, one queues each reminder.
func TestSchedulersAtOnceQueueOnce(t *testing.T) {
	h := newHouse(t)
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, err := h.scheduler(noon).Check(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got, want := whom(h.queue.take()), sorted(h.ali, h.jay); !slices.Equal(got, want) {
		t.Errorf("queued %v, want %v", got, want)
	}
}

func job(t *testing.T, j Job) []byte {
	t.Helper()
	b, err := json.Marshal(j)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func handle(t *testing.T, w *Worker, body []byte) Job {
	t.Helper()
	again, err := w.Handle(t.Context(), body)
	if err != nil {
		t.Fatal(err)
	}
	var j Job
	if again != nil {
		if err := json.Unmarshal(again, &j); err != nil {
			t.Fatal(err)
		}
	}
	return j
}

// done handles a job, and fails unless nothing is left to try again.
func done(t *testing.T, w *Worker, body []byte) {
	t.Helper()
	if again := handle(t, w, body); again.Group != "" {
		t.Errorf("to try again: %+v", again)
	}
}

// A reminder reaches each of the person's browsers, saying what they owe,
// to whom, and where.
func TestRemindersAreSent(t *testing.T) {
	h := newHouse(t)
	done(t, h.worker(noon), job(t, Job{Group: h.group.ID, Member: h.ali, At: noon}))
	if len(h.sender.sent) != 2 {
		t.Fatalf("sent %d", len(h.sender.sent))
	}
	for _, s := range h.sender.sent {
		if s.sub.P256DH != "key-"+s.sub.Endpoint || s.sub.Auth != "auth-"+s.sub.Endpoint {
			t.Errorf("sent with keys %+v", s.sub)
		}
		var n Notification
		if err := json.Unmarshal(s.m.Payload, &n); err != nil {
			t.Fatal(err)
		}
		want := Notification{
			Title: "You owe Mei RM50.00",
			Body:  "In Sri Petaling house. Tap to settle up.",
			URL:   "/g/" + h.group.ID,
			Tag:   "eranos-" + ref(h.group.ID, h.ali),
		}
		if n != want || s.m.TTL != keepFor || s.m.Topic != ref(h.group.ID, h.ali) {
			t.Errorf("sent %+v, TTL %v, topic %q", n, s.m.TTL, s.m.Topic)
		}
	}
	if got, want := h.sender.to(), sorted(aliPhone, aliLaptop); !slices.Equal(got, want) {
		t.Errorf("sent to %v, want %v", got, want)
	}
}

// Someone who settled up while the reminder waited isn't reminded, nor is
// someone who has nothing to remind them on, or isn't in the group.
func TestRemindersNotNeeded(t *testing.T) {
	h := newHouse(t)
	w := h.worker(noon)
	h.pay(t, h.ali, h.mei, 4950, noon.Add(-time.Minute))
	done(t, w, job(t, Job{Group: h.group.ID, Member: h.ali, At: noon}))
	if err := h.store.Unsubscribe(t.Context(), h.group.ID, h.jay, jayPhone); err != nil {
		t.Fatal(err)
	}
	done(t, w, job(t, Job{Group: h.group.ID, Member: h.jay, At: noon}))
	done(t, w, job(t, Job{Group: h.group.ID, Member: "nobody", At: noon}))
	done(t, w, job(t, Job{Group: "nowhere", Member: h.ali, At: noon}))
	if got := h.sender.to(); got != nil {
		t.Errorf("sent to %v", got)
	}
}

// A browser whose push service says it has gone is forgotten. One whose
// push service refuses the reminder outright isn't sent it again.
func TestGoneBrowsersAreForgotten(t *testing.T) {
	h := newHouse(t)
	h.sender.fail = map[string]error{aliPhone: push.ErrGone, aliLaptop: &push.Error{Status: 403, Reason: "wrong key"}}
	done(t, h.worker(noon), job(t, Job{Group: h.group.ID, Member: h.ali, At: noon}))
	subs, err := h.store.Subscriptions(t.Context(), h.group.ID, h.ali)
	if err != nil || len(subs) != 1 || subs[0].Endpoint != aliLaptop {
		t.Errorf("Ali's browsers now: %v, %v", subs, err)
	}
}

// A browser whose push service can't take the reminder now is sent it
// again later, and only that browser, up to MaxTries times in all.
func TestBusyPushServicesAreTriedAgain(t *testing.T) {
	h := newHouse(t)
	w := h.worker(noon)
	h.sender.fail = map[string]error{aliPhone: &push.Error{Status: 503, Retry: true}}
	again := handle(t, w, job(t, Job{Group: h.group.ID, Member: h.ali, At: noon}))
	if again.Tries != 1 || !slices.Equal(again.Only, []string{browser(aliPhone)}) || again.Group != h.group.ID || again.Member != h.ali || !again.At.Equal(noon) {
		t.Fatalf("to try again: %+v", again)
	}
	h.sender.to()
	for try := 2; try < MaxTries; try++ {
		again = handle(t, w, job(t, again))
		if again.Tries != try || !slices.Equal(h.sender.to(), []string{aliPhone}) {
			t.Fatalf("try %d: %+v", try, again)
		}
	}
	if b, err := w.Handle(t.Context(), job(t, again)); b != nil || err == nil {
		t.Errorf("after %d tries: %s, %v", MaxTries, b, err)
	}

	// Once the push service is back, the browser gets it, and nothing more
	// is left to try.
	h.sender.fail = nil
	again.Tries = 1
	done(t, w, job(t, again))
	if got := h.sender.to(); !slices.Equal(got, []string{aliPhone, aliPhone}) {
		t.Errorf("sent to %v", got)
	}
}

// A reminder that waited too long on the queue, or until after the
// sending hours, isn't sent: it's released, to be queued again.
func TestLateRemindersAreReleased(t *testing.T) {
	evening := time.Date(2026, 12, 21, 19, 30, 0, 0, myt)
	for _, c := range []struct{ queued, handled time.Time }{
		{noon, noon.Add(lateAfter + time.Second)},
		{evening, evening.Add(30 * time.Minute)}, // 8 at night
	} {
		h := newHouse(t)
		check(t, h.scheduler(c.queued), 2)
		for _, j := range h.queue.take() {
			done(t, h.worker(c.handled), job(t, j))
		}
		if got := h.sender.to(); got != nil {
			t.Errorf("sent at %v to %v", c.handled, got)
		}
		check(t, h.scheduler(c.queued.Add(time.Minute)), 2)
	}

	// On time, it's sent.
	h := newHouse(t)
	done(t, h.worker(noon.Add(lateAfter)), job(t, Job{Group: h.group.ID, Member: h.jay, At: noon}))
	if got := h.sender.to(); !slices.Equal(got, []string{jayPhone}) {
		t.Errorf("sent to %v", got)
	}
}

// A job that can't be read is given up on at once.
func TestBadJobs(t *testing.T) {
	h := newHouse(t)
	for _, body := range []string{"", "{", "[]", "{}", `{"group":"g","member":"m"}`, `{"group":"g","at":"2026-12-21T04:00:00Z"}`} {
		if again, err := h.worker(noon).Handle(t.Context(), []byte(body)); again != nil || !errors.Is(err, errJob) {
			t.Errorf("%q: %s, %v", body, again, err)
		}
	}
}

// broken fails to read groups, or to release reminders.
type broken struct{ store.Store }

func (broken) Group(context.Context, string) (store.Group, error) {
	return store.Group{}, errors.New("MySQL is down")
}

func (broken) ReleaseReminder(context.Context, string, string, time.Time) error {
	return errors.New("MySQL is down")
}

// A reminder too late to send, which can't be released, is tried again.
func TestUnreleasedRemindersAreTriedAgain(t *testing.T) {
	h := newHouse(t)
	w := h.worker(noon.Add(2 * lateAfter))
	w.Store = broken{h.store}
	if again := handle(t, w, job(t, Job{Group: h.group.ID, Member: h.ali, At: noon})); again.Tries != 1 || again.Only != nil {
		t.Errorf("to try again: %+v", again)
	}
}

// stopping is a store that, like MySQL's, does nothing once its context
// is done, and a queue that's cut off as the server stops.
type stopping struct {
	store.Store
	stop func()
}

func (s stopping) ReleaseReminder(ctx context.Context, group, member string, at time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.Store.ReleaseReminder(ctx, group, member, at)
}

func (s stopping) Publish(ctx context.Context, _ []byte) error {
	s.stop()
	return ctx.Err()
}

// A reminder cut off on its way to the queue, as the server stops, is
// released all the same.
func TestStoppingReleasesReminders(t *testing.T) {
	h := newHouse(t)
	ctx, stop := context.WithCancel(t.Context())
	st := stopping{h.store, stop}
	s := h.scheduler(noon)
	s.Store, s.Queue = st, st
	if n, err := s.Check(ctx); n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("queued %d, %v", n, err)
	}
	check(t, h.scheduler(noon.Add(time.Minute)), 2)
}

// When the store can't be read, the reminder is tried again later, for
// the same browsers.
func TestStoreDownMeansLater(t *testing.T) {
	h := newHouse(t)
	w := h.worker(noon)
	w.Store = broken{h.store}
	only := []string{browser(aliLaptop)}
	again := handle(t, w, job(t, Job{Group: h.group.ID, Member: h.ali, At: noon, Tries: 2, Only: only}))
	if again.Tries != 3 || !slices.Equal(again.Only, only) {
		t.Errorf("to try again: %+v", again)
	}
	if !strings.Contains(h.log.String(), "MySQL is down") {
		t.Errorf("the log doesn't say why:\n%s", h.log.String())
	}

	// Down by the time it's to read the person's browsers.
	w.Store = unsubscribable{h.store}
	if again := handle(t, w, job(t, Job{Group: h.group.ID, Member: h.ali, At: noon})); again.Tries != 1 || again.Only != nil {
		t.Errorf("to try again: %+v", again)
	}
	if got := h.sender.to(); got != nil {
		t.Errorf("sent to %v", got)
	}
}

// unsubscribable fails to read anyone's browsers.
type unsubscribable struct{ store.Store }

func (unsubscribable) Subscriptions(context.Context, string, string) ([]store.Subscription, error) {
	return nil, errors.New("MySQL is down")
}
