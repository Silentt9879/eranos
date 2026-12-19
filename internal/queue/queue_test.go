package queue

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// These tests need a RabbitMQ to talk to: ERANOS_TEST_AMQP_URL names it,
// as in amqp://eranos:eranos@127.0.0.1:5672/. Each test makes queues of its
// own, and deletes them.
func testURL(t *testing.T) string {
	t.Helper()
	url := os.Getenv("ERANOS_TEST_AMQP_URL")
	if url == "" {
		t.Skip("ERANOS_TEST_AMQP_URL isn't set")
	}
	return url
}

// logs is a log that tests can read while it's written.
type logs struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

type test struct {
	*Broker
	url  string
	logs *logs
	// conns are the connections the broker dialed.
	mu    sync.Mutex
	conns []net.Conn
}

func open(t *testing.T, opt Options) *test {
	t.Helper()
	tt := &test{url: testURL(t), logs: &logs{}}
	opt.Name = "test." + rand.Text()
	dial := amqp.DefaultDial(5 * time.Second)
	opt.dial = func(network, addr string) (net.Conn, error) {
		c, err := dial(network, addr)
		if err == nil {
			tt.mu.Lock()
			tt.conns = append(tt.conns, c)
			tt.mu.Unlock()
		}
		return c, err
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	b, err := Open(ctx, tt.url, opt, slog.New(slog.NewTextHandler(tt.logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	tt.Broker = b
	t.Cleanup(func() {
		b.Close()
		tt.channel(t, func(ch *amqp.Channel) {
			for _, q := range []string{b.main, b.retry, b.failed} {
				if _, err := ch.QueueDelete(q, false, false, false); err != nil {
					t.Error(err)
				}
			}
		})
	})
	return tt
}

// channel runs f with a channel of a connection of the test's own.
func (tt *test) channel(t *testing.T, f func(*amqp.Channel)) {
	t.Helper()
	conn, err := amqp.Dial(tt.url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ch, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	f(ch)
}

// waiting says how many jobs wait in each queue, not counting those taken
// and not yet acknowledged.
func (tt *test) waiting(t *testing.T) (main, retry, failed int) {
	t.Helper()
	tt.channel(t, func(ch *amqp.Channel) {
		for _, q := range []struct {
			name string
			n    *int
		}{{tt.main, &main}, {tt.retry, &retry}, {tt.failed, &failed}} {
			got, err := ch.QueueDeclarePassive(q.name, true, false, false, false, nil)
			if err != nil {
				t.Fatal(err)
			}
			*q.n = got.Messages
		}
	})
	return main, retry, failed
}

// cut drops every connection the broker dialed, as a network fault would.
func (tt *test) cut() {
	tt.mu.Lock()
	defer tt.mu.Unlock()
	for _, c := range tt.conns {
		c.Close()
	}
	tt.conns = nil
}

func (tt *test) publish(t *testing.T, jobs ...string) {
	t.Helper()
	for _, j := range jobs {
		if err := tt.Publish(t.Context(), []byte(j)); err != nil {
			t.Fatal(err)
		}
	}
}

// consume runs Consume until the test stops it, or ends.
func (tt *test) consume(t *testing.T, handle Handler) (stop func()) {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		tt.Consume(ctx, handle)
	}()
	stop = func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("Consume didn't return")
		}
	}
	t.Cleanup(stop)
	return stop
}

// handled is a handler's record of the jobs it was given.
type handled chan string

func (h handled) next(t *testing.T) string {
	t.Helper()
	select {
	case j := <-h:
		return j
	case <-time.After(10 * time.Second):
		t.Fatal("no job came")
		return ""
	}
}

func (h handled) none(t *testing.T, within time.Duration) {
	t.Helper()
	select {
	case j := <-h:
		t.Fatalf("job %q came", j)
	case <-time.After(within):
	}
}

// Every job published is handled, once, and gone from the queue after.
func TestJobsAreHandled(t *testing.T) {
	tt := open(t, Options{})
	var jobs []string
	for i := range 20 {
		jobs = append(jobs, "job "+string(rune('a'+i)))
	}
	tt.publish(t, jobs...)
	got := make(handled, 100)
	stop := tt.consume(t, func(_ context.Context, job []byte) ([]byte, error) {
		got <- string(job)
		return nil, nil
	})
	var seen []string
	for range jobs {
		seen = append(seen, got.next(t))
	}
	got.none(t, 500*time.Millisecond)
	stop()
	slices.Sort(seen)
	if !slices.Equal(seen, jobs) {
		t.Errorf("handled %v", seen)
	}
	if m, r, f := tt.waiting(t); m+r+f != 0 {
		t.Errorf("left waiting: %d, %d to try again, %d failed", m, r, f)
	}
}

// Options.Workers jobs are handled at once.
func TestJobsAreHandledAtOnce(t *testing.T) {
	tt := open(t, Options{Workers: 4})
	var mu sync.Mutex
	at, most := 0, 0
	all := make(chan struct{})
	tt.consume(t, func(context.Context, []byte) ([]byte, error) {
		mu.Lock()
		at++
		most = max(most, at)
		if at == 4 {
			close(all)
		}
		mu.Unlock()
		select {
		case <-all:
		case <-time.After(5 * time.Second):
		}
		mu.Lock()
		at--
		mu.Unlock()
		return nil, nil
	})
	tt.publish(t, "1", "2", "3", "4", "5", "6")
	select {
	case <-all:
	case <-time.After(10 * time.Second):
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("at most %d jobs at once", most)
	}
}

// A job to try again comes back after RetryAfter, as the handler said to
// try it.
func TestJobsAreTriedAgainLater(t *testing.T) {
	tt := open(t, Options{RetryAfter: 500 * time.Millisecond})
	got := make(handled, 10)
	var first time.Time
	stop := tt.consume(t, func(_ context.Context, job []byte) ([]byte, error) {
		got <- string(job)
		if string(job) == "first try" {
			first = time.Now()
			return []byte("second try"), nil
		}
		return nil, nil
	})
	tt.publish(t, "first try")
	if j := got.next(t); j != "first try" {
		t.Fatalf("got %q", j)
	}
	if j := got.next(t); j != "second try" {
		t.Fatalf("got %q", j)
	}
	if waited := time.Since(first); waited < 500*time.Millisecond || waited > 5*time.Second {
		t.Errorf("tried again after %v", waited)
	}
	got.none(t, 500*time.Millisecond)
	// Stopped, any job taken and not acknowledged would go back.
	stop()
	if m, r, f := tt.waiting(t); m+r+f != 0 {
		t.Errorf("left waiting: %d, %d to try again, %d failed", m, r, f)
	}
}

// A job given up on, because the handler said so, panicked or took too
// long, is kept in the failed queue, as it was.
func TestJobsGivenUpOnAreKept(t *testing.T) {
	tt := open(t, Options{JobWithin: 300 * time.Millisecond})
	tt.consume(t, func(ctx context.Context, job []byte) ([]byte, error) {
		switch string(job) {
		case "bad":
			return nil, errors.New("this job is bad")
		case "worse":
			panic("this job is worse")
		default:
			<-ctx.Done()
			return nil, ctx.Err()
		}
	})
	tt.publish(t, "bad", "worse", "slow")
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, _, f := tt.waiting(t); f == 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the jobs didn't reach the failed queue")
		}
		time.Sleep(100 * time.Millisecond)
	}
	var failed []string
	tt.channel(t, func(ch *amqp.Channel) {
		for range 3 {
			d, ok, err := ch.Get(tt.failed, true)
			if err != nil || !ok {
				t.Fatal(ok, err)
			}
			failed = append(failed, string(d.Body))
		}
	})
	slices.Sort(failed)
	if !slices.Equal(failed, []string{"bad", "slow", "worse"}) {
		t.Errorf("failed: %v", failed)
	}
	for _, said := range []string{"this job is bad", "panicked: this job is worse", "deadline exceeded"} {
		if !strings.Contains(tt.logs.String(), said) {
			t.Errorf("the log doesn't say %q:\n%s", said, tt.logs)
		}
	}
}

// Stopping takes no more jobs, and waits for the ones in progress, which
// aren't cut off. Jobs not yet handled stay on the queue.
func TestStoppingFinishesJobsInProgress(t *testing.T) {
	tt := open(t, Options{Workers: 1})
	started, finish := make(chan struct{}), make(chan struct{})
	var cut error
	var count int
	var mu sync.Mutex
	stop := tt.consume(t, func(ctx context.Context, job []byte) ([]byte, error) {
		mu.Lock()
		count++
		mu.Unlock()
		close(started)
		<-finish
		cut = ctx.Err()
		return nil, nil
	})
	tt.publish(t, "1", "2", "3")
	<-started
	stopped := make(chan struct{})
	go func() {
		stop()
		close(stopped)
	}()
	select {
	case <-stopped:
		t.Fatal("stopped with a job in progress")
	case <-time.After(300 * time.Millisecond):
	}
	close(finish)
	<-stopped
	if cut != nil || count != 1 {
		t.Errorf("handled %d, the job's context: %v", count, cut)
	}
	tt.Close()
	if m, r, f := tt.waiting(t); m != 2 || r+f != 0 {
		t.Errorf("left waiting: %d, %d to try again, %d failed", m, r, f)
	}
}

// When the connection drops, the broker connects again: jobs published
// after are handled, and so, again, is a job in progress as it dropped.
func TestConnectionsDropped(t *testing.T) {
	tt := open(t, Options{Workers: 1})
	got := make(handled, 10)
	hold := make(chan struct{})
	tt.consume(t, func(_ context.Context, job []byte) ([]byte, error) {
		got <- string(job)
		if string(job) == "held" {
			<-hold
		}
		return nil, nil
	})
	tt.publish(t, "before")
	if j := got.next(t); j != "before" {
		t.Fatalf("got %q", j)
	}

	tt.publish(t, "held")
	if j := got.next(t); j != "held" {
		t.Fatalf("got %q", j)
	}
	tt.cut()
	close(hold)
	// It can't be acknowledged: it comes back.
	if j := got.next(t); j != "held" {
		t.Fatalf("got %q", j)
	}

	// The first publish after may find the old connection.
	deadline := time.Now().Add(10 * time.Second)
	for {
		err := tt.Publish(t.Context(), []byte("after"))
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if j := got.next(t); j != "after" {
		t.Fatalf("got %q", j)
	}
	for _, said := range []string{"lost RabbitMQ", "taking jobs from RabbitMQ again"} {
		if !strings.Contains(tt.logs.String(), said) {
			t.Errorf("the log doesn't say %q:\n%s", said, tt.logs)
		}
	}
}

// Once closed, nothing is published.
func TestClosed(t *testing.T) {
	tt := open(t, Options{})
	tt.Close()
	if err := tt.Publish(t.Context(), []byte("late")); !errors.Is(err, ErrClosed) {
		t.Errorf("published after closing: %v", err)
	}
}

// Errors opening a broker never quote its URL, which holds a password.
func TestOpenErrors(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	for _, c := range []struct {
		url    string
		atOnce bool // without waiting for RabbitMQ to start
	}{
		{"http://eranos:secret@127.0.0.1:5672/", true},
		{"amqp://eranos:se cret@127.0.0.1:5672/", true},
		{"amqp://eranos:secret@127.0.0.1:1/", false},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
		start := time.Now()
		b, err := Open(ctx, c.url, Options{}, log)
		took := time.Since(start)
		cancel()
		if err == nil {
			b.Close()
			t.Fatalf("%s: opened", c.url)
		}
		if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "cret@") {
			t.Errorf("the error quotes the URL: %v", err)
		}
		if c.atOnce != (took < time.Second) {
			t.Errorf("%s: gave up after %v", c.url, took)
		}
	}
}
