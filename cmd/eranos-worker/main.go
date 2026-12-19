// Command eranos-worker sends Eranos's reminders: a notification on the
// phone of anyone who has owed money for a week, and has turned reminders
// on.
//
// Every minute it checks who is due a reminder, and puts each on a queue
// in RabbitMQ; and it sends the reminders on the queue. Several can run at
// once: each reminder is queued once, and sent once.
//
// It needs ERANOS_MYSQL_DSN, naming the server's MySQL database, as for
// the server, and ERANOS_AMQP_URL, naming the RabbitMQ, such as
// "amqp://eranos:secret@127.0.0.1:5672/".
//
// ERANOS_PUSH_CONTACT is a mailto: or https: URL at which the push services
// can reach whoever runs it, such as "mailto:you@example.com". Apple's
// refuses notifications without one, so without it, no iPhone, iPad or Mac
// running Safari gets reminders.
//
// To try it out, ERANOS_REMIND_AFTER says how long someone must owe money
// to be reminded, instead of a week, such as "2m", and ERANOS_REMIND_HOURS
// says when reminders are sent, in Malaysian time, instead of "10-20".
//
// With ERANOS_METRICS_ADDR set, such as "127.0.0.1:2113", it serves metrics
// for Prometheus at that address, on /metrics.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/Silentt9879/eranos/internal/metrics"
	"github.com/Silentt9879/eranos/internal/push"
	"github.com/Silentt9879/eranos/internal/queue"
	"github.com/Silentt9879/eranos/internal/remind"
	"github.com/Silentt9879/eranos/internal/store"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	// On Ctrl+C, or when Docker stops the container (SIGTERM), take no more
	// reminders, and finish the ones in progress.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, log); err != nil {
		log.Error("sending reminders", "err", err)
		os.Exit(1)
	}
	log.Info("stopped")
}

func run(ctx context.Context, log *slog.Logger) error {
	rules, err := rulesFromEnv()
	if err != nil {
		return err
	}
	dsn, url := os.Getenv("ERANOS_MYSQL_DSN"), os.Getenv("ERANOS_AMQP_URL")
	if dsn == "" {
		return errors.New("ERANOS_MYSQL_DSN isn't set: reminders need the server's MySQL database")
	}
	if url == "" {
		return errors.New("ERANOS_AMQP_URL isn't set: reminders wait in RabbitMQ")
	}
	contact := os.Getenv("ERANOS_PUSH_CONTACT")
	if contact == "" {
		log.Warn("ERANOS_PUSH_CONTACT isn't set: Apple's push service refuses notifications without a contact, so Safari gets no reminders")
	} else if err := push.CheckContact(contact); err != nil {
		return fmt.Errorf("ERANOS_PUSH_CONTACT: %w", err)
	}

	// MySQL and RabbitMQ may still be starting: wait for them, up to 30
	// seconds.
	starting, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	db, err := store.OpenMySQL(starting, dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	reg := metrics.NewRegistry()
	metrics.MySQL(reg, db.Stats)
	broker, err := queue.Open(starting, url, queue.Options{Metrics: queue.NewMetrics(reg)}, log)
	if err != nil {
		return err
	}
	defer broker.Close()
	keys, err := remind.Keys(starting, db)
	if err != nil {
		return fmt.Errorf("reading the server's key for push services: %w", err)
	}

	metricsAt := "off"
	if addr := os.Getenv("ERANOS_METRICS_ADDR"); addr != "" {
		_, stopMetrics, err := metrics.Serve(addr, reg, log)
		if err != nil {
			return fmt.Errorf("ERANOS_METRICS_ADDR: %w", err)
		}
		// Once the reminders in progress are finished, as run returns.
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := stopMetrics(ctx); err != nil {
				log.Warn("cut off a request for metrics", "err", err)
			}
		}()
		metricsAt = "http://" + addr + "/metrics"
	}

	m := remind.NewMetrics(reg)
	scheduler := &remind.Scheduler{Store: db, Queue: broker, Rules: rules, Log: log, Metrics: m}
	worker := &remind.Worker{Store: db, Sender: &push.Sender{Keys: keys, Contact: contact}, Rules: rules, Log: log, Metrics: m}
	log.Info("sending reminders", "after", rules.After, "hours", rules.Hours.String(), "contact", contact != "", "metrics", metricsAt)
	var wg sync.WaitGroup
	wg.Go(func() { scheduler.Run(ctx, time.Minute) })
	wg.Go(func() { broker.Consume(ctx, worker.Handle) })
	wg.Wait()
	return nil
}

// rulesFromEnv gives the rules for reminders: the default ones, changed as
// ERANOS_REMIND_AFTER and ERANOS_REMIND_HOURS say.
func rulesFromEnv() (remind.Rules, error) {
	rules := remind.Default
	if s := os.Getenv("ERANOS_REMIND_AFTER"); s != "" {
		after, err := time.ParseDuration(s)
		if err != nil || after < time.Minute {
			return rules, fmt.Errorf("ERANOS_REMIND_AFTER is %q: it must be a minute or more, such as 2m or 168h", s)
		}
		rules.After = after
	}
	if s := os.Getenv("ERANOS_REMIND_HOURS"); s != "" {
		hours, err := remind.ParseHours(s)
		if err != nil {
			return rules, fmt.Errorf("ERANOS_REMIND_HOURS: %w", err)
		}
		rules.Hours = hours
	}
	return rules, nil
}
