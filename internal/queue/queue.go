// Package queue keeps jobs waiting in RabbitMQ, for workers to take.
//
// A job is published to the main queue, and kept there on disk until a
// worker has handled it. A job to try again later goes to the retry queue,
// where it waits RetryAfter, then RabbitMQ moves it back to the main queue.
// A job given up on is moved to the failed queue, to be looked at.
//
// The connection is redialed when it drops. A job taken but not yet
// handled when it drops goes back on the queue, and is handled again: each
// job is handled at least once, and may be handled twice.
package queue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// Options say how jobs are kept and handled. The zero value of each means
// its default.
type Options struct {
	// Name is the main queue's name, and starts the other two's: Name.retry
	// and Name.failed. Default "eranos.reminders".
	Name string
	// RetryAfter is how long a job to try again waits. Default a minute.
	RetryAfter time.Duration
	// Workers is how many jobs are handled at once. Default 4.
	Workers int
	// JobWithin is how long a job can take. Default 20 seconds.
	JobWithin time.Duration
	// Metrics count the jobs handled. Nil counts nothing.
	Metrics *Metrics

	// dial connects to RabbitMQ: tests use it to cut connections.
	dial func(network, addr string) (net.Conn, error)
}

// Handler handles a job. It returns a job to try again later, or an error
// to give the job up on, or neither when the job is done.
type Handler func(ctx context.Context, job []byte) (again []byte, err error)

// ErrClosed is returned by Publish once the broker is closed.
var ErrClosed = errors.New("the queue is closed")

// Broker is the connection to RabbitMQ. It is safe to use from many
// goroutines at once.
type Broker struct {
	url                 string
	opt                 Options
	main, retry, failed string
	log                 *slog.Logger

	mu     sync.Mutex
	conn   *amqp.Connection
	pub    *amqp.Channel // in confirm mode
	closed bool
}

// Open connects to the RabbitMQ that url names, and makes the queues if
// they aren't there. RabbitMQ may still be starting: it tries until ctx is
// done. Its errors never quote url, which holds a password.
func Open(ctx context.Context, url string, opt Options, log *slog.Logger) (*Broker, error) {
	if _, err := amqp.ParseURI(url); err != nil {
		// Not err: it may quote the URL, password and all.
		return nil, errors.New("not a RabbitMQ URL (one looks like amqp://user:password@host:5672/)")
	}
	if opt.Name == "" {
		opt.Name = "eranos.reminders"
	}
	if opt.RetryAfter == 0 {
		opt.RetryAfter = time.Minute
	}
	if opt.Workers == 0 {
		opt.Workers = 4
	}
	if opt.JobWithin == 0 {
		opt.JobWithin = 20 * time.Second
	}
	if opt.dial == nil {
		opt.dial = amqp.DefaultDial(5 * time.Second)
	}
	b := &Broker{url: url, opt: opt, main: opt.Name, retry: opt.Name + ".retry", failed: opt.Name + ".failed", log: log}
	for {
		b.mu.Lock()
		_, err := b.connection()
		b.mu.Unlock()
		if err == nil {
			return b, nil
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(time.Second):
		}
	}
}

// connection gives the connection, dialing again if it has dropped, and
// makes the queues on a new one. The caller holds b.mu.
func (b *Broker) connection() (*amqp.Connection, error) {
	if b.closed {
		return nil, ErrClosed
	}
	if b.conn != nil && !b.conn.IsClosed() {
		return b.conn, nil
	}
	conn, err := amqp.DialConfig(b.url, amqp.Config{
		Dial:       b.opt.dial,
		Properties: amqp.Table{"connection_name": "eranos"},
	})
	if err != nil {
		return nil, fmt.Errorf("connecting to RabbitMQ: %w", err)
	}
	if err := b.declare(conn); err != nil {
		conn.Close()
		return nil, fmt.Errorf("making the queues: %w", err)
	}
	b.conn = conn
	return conn, nil
}

// declare makes the queues, unless they're there. A job rejected from the
// main queue is moved to the failed one, and one that has waited its time
// in the retry queue is moved back to the main one.
func (b *Broker) declare(conn *amqp.Connection) error {
	ch, err := conn.Channel()
	if err != nil {
		return err
	}
	defer ch.Close()
	for _, q := range []struct {
		name string
		args amqp.Table
	}{
		{b.failed, nil},
		{b.main, amqp.Table{"x-dead-letter-exchange": "", "x-dead-letter-routing-key": b.failed}},
		{b.retry, amqp.Table{"x-dead-letter-exchange": "", "x-dead-letter-routing-key": b.main}},
	} {
		if _, err := ch.QueueDeclare(q.name, true, false, false, false, q.args); err != nil {
			return err
		}
	}
	return nil
}

// Publish puts a job on the main queue, and returns once RabbitMQ has
// kept it on disk.
func (b *Broker) Publish(ctx context.Context, job []byte) error {
	return b.publish(ctx, b.main, job, 0)
}

// publish puts a job on a queue, to wait there for wait if it's more than
// zero, and waits for RabbitMQ to confirm it has kept it.
func (b *Broker) publish(ctx context.Context, queue string, job []byte, wait time.Duration) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pub == nil || b.pub.IsClosed() {
		conn, err := b.connection()
		if err != nil {
			return err
		}
		ch, err := conn.Channel()
		if err != nil {
			return err
		}
		if err := ch.Confirm(false); err != nil {
			ch.Close()
			return err
		}
		b.pub = ch
	}
	msg := amqp.Publishing{ContentType: "application/json", DeliveryMode: amqp.Persistent, Body: job}
	if wait > 0 {
		msg.Expiration = strconv.FormatInt(wait.Milliseconds(), 10)
	}
	confirm, err := b.pub.PublishWithDeferredConfirmWithContext(ctx, "", queue, false, false, msg)
	if err != nil {
		return err
	}
	kept, err := confirm.WaitContext(ctx)
	if err != nil {
		return err
	}
	if !kept {
		return errors.New("RabbitMQ didn't keep the job")
	}
	return nil
}

// reconnectAfter is how long Consume waits before connecting again, after
// each try in a row that fails. It keeps waiting the last.
var reconnectAfter = []time.Duration{time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second, 30 * time.Second}

// Consume takes jobs off the main queue and handles them, Options.Workers
// at once, until ctx is done. Then it takes no more, and returns once the
// jobs in progress are handled: each has Options.JobWithin.
func (b *Broker) Consume(ctx context.Context, handle Handler) {
	failed := 0
	for {
		connected, err := b.consume(ctx, handle, failed > 0)
		if ctx.Err() != nil {
			return
		}
		if connected {
			failed = 0
		}
		wait := reconnectAfter[min(failed, len(reconnectAfter)-1)]
		failed++
		b.log.Warn("lost RabbitMQ: connecting again", "in", wait, "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// consume takes jobs off the queue until the connection drops, or ctx is
// done. It says whether it got as far as taking jobs, and logs that it
// did, if it's again.
func (b *Broker) consume(ctx context.Context, handle Handler, again bool) (connected bool, err error) {
	b.mu.Lock()
	conn, err := b.connection()
	b.mu.Unlock()
	if err != nil {
		return false, err
	}
	ch, err := conn.Channel()
	if err != nil {
		return false, err
	}
	// Jobs taken but not handled go back on the queue when the channel
	// closes.
	defer ch.Close()
	if err := ch.Qos(2*b.opt.Workers, 0, false); err != nil {
		return false, err
	}
	jobs, err := ch.Consume(b.main, "", false, false, false, false, nil)
	if err != nil {
		return false, err
	}
	closed := ch.NotifyClose(make(chan *amqp.Error, 1))
	if again {
		b.log.Info("taking jobs from RabbitMQ again")
	}
	b.opt.Metrics.setConsuming(true)
	defer b.opt.Metrics.setConsuming(false)

	var wg sync.WaitGroup
	for range b.opt.Workers {
		wg.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case d, ok := <-jobs:
					if !ok {
						return
					}
					if ctx.Err() != nil {
						d.Nack(false, true)
						return
					}
					b.deliver(ctx, d, handle)
				}
			}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return true, nil
	}
	// RabbitMQ says why it closed the channel before it stops sending
	// jobs. It may stop without closing it, as when the queue is deleted.
	select {
	case err := <-closed:
		if err != nil {
			return true, err
		}
	default:
	}
	return true, errors.New("RabbitMQ stopped sending jobs")
}

// deliver handles a job, then acknowledges it: done, to try again, or
// given up on. RabbitMQ keeps it until then.
func (b *Broker) deliver(ctx context.Context, d amqp.Delivery, handle Handler) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), b.opt.JobWithin)
	defer cancel()
	start := time.Now()
	again, err := run(ctx, handle, d.Body)
	took := time.Since(start)
	switch {
	case err != nil:
		b.opt.Metrics.handled(jobFailed, took)
		b.log.Error("gave up on a job", "err", err)
		err = d.Reject(false) // to the failed queue
	case again != nil:
		if perr := b.publish(ctx, b.retry, again, b.opt.RetryAfter); perr != nil {
			// Not lost: it's handled again, now.
			b.opt.Metrics.handled(jobRequeued, took)
			b.log.Warn("couldn't put a job to try again on the queue", "err", perr)
			err = d.Nack(false, true)
		} else {
			b.opt.Metrics.handled(jobRetry, took)
			err = d.Ack(false)
		}
	default:
		b.opt.Metrics.handled(jobDone, took)
		err = d.Ack(false)
	}
	if err != nil {
		// RabbitMQ puts it back on the queue when the channel closes.
		b.log.Warn("couldn't acknowledge a job", "err", err)
	}
}

// run handles a job, turning a panic into an error, so that a job that
// can't be handled is given up on rather than stopping the worker.
func run(ctx context.Context, handle Handler, job []byte) (again []byte, err error) {
	defer func() {
		if p := recover(); p != nil {
			again, err = nil, fmt.Errorf("handling the job panicked: %v", p)
		}
	}()
	return handle(ctx, job)
}

// Close closes the connection. Jobs taken and not yet acknowledged go back
// on the queue.
func (b *Broker) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	if b.conn == nil {
		return nil
	}
	return b.conn.Close()
}
