// Command eranos runs Eranos's server: the API, and the web app.
//
// Locally it listens on 127.0.0.1:8080, so Windows doesn't ask to open the
// firewall. With PORT set (as hosts like Railway do) it listens on that
// port on every interface.
//
// With ERANOS_MYSQL_DSN set, such as "eranos:secret@tcp(127.0.0.1:3306)/eranos",
// it keeps its data in that MySQL database, and creates or updates the
// tables there as it starts. Without it, it keeps everything in memory.
//
// With ERANOS_WEB_DIR set to the folder of the web app's build (web/dist),
// it serves the app too. Without it, it serves the API alone.
//
// With ERANOS_ORIGINS set, such as "https://eranos.example", the app is
// reached at those addresses too, separated by commas: through a proxy with
// a domain of its own, say. Pages from them may then watch a group live.
//
// With ERANOS_REDIS_URL set, such as "redis://127.0.0.1:6379/0", it passes
// news of changes to the other servers through Redis, so the browsers
// watching a group hear of a change saved through any server. Without it,
// news reaches only the browsers watching through this one.
//
// With ERANOS_REMINDERS=true, the web app offers reminders: a notification
// on the phone of anyone who has owed money for a week. Set it only when
// cmd/eranos-worker runs, which sends them, with the same MySQL database.
//
// With ERANOS_METRICS_ADDR set, such as "127.0.0.1:2112", it serves metrics
// for Prometheus at that address, on /metrics: apart from the app, so that
// they stay private when the app is online.
package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"

	"github.com/Silentt9879/eranos/internal/api"
	"github.com/Silentt9879/eranos/internal/live"
	"github.com/Silentt9879/eranos/internal/metrics"
	"github.com/Silentt9879/eranos/internal/store"
	"github.com/Silentt9879/eranos/internal/web"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	addr := "127.0.0.1:8080"
	if port := os.Getenv("PORT"); port != "" {
		addr = ":" + port
	}

	// On Ctrl+C, or when Docker stops the container (SIGTERM), stop taking
	// new requests and let the ones in progress finish.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var app fs.FS
	webApp := "none: the API alone"
	if dir := os.Getenv("ERANOS_WEB_DIR"); dir != "" {
		app, webApp = os.DirFS(dir), dir
	}

	origins, err := web.ParseOrigins(os.Getenv("ERANOS_ORIGINS"))
	if err != nil {
		log.Error("ERANOS_ORIGINS must list the app's other addresses, separated by commas", "err", err)
		os.Exit(1)
	}
	reminders, err := strconv.ParseBool(cmp.Or(os.Getenv("ERANOS_REMINDERS"), "false"))
	if err != nil {
		log.Error("ERANOS_REMINDERS must be true or false")
		os.Exit(1)
	}
	st, storage, closeStore, err := openStore(ctx)
	if err != nil {
		log.Error("opening the store", "err", err)
		os.Exit(1)
	}
	if reminders && storage != "MySQL" {
		log.Error("reminders need MySQL: the worker that sends them reads the same database")
		os.Exit(1)
	}
	reg := metrics.NewRegistry()
	if db, ok := st.(*store.MySQL); ok {
		metrics.MySQL(reg, db.Stats)
	}
	redis.SetLogger(redisLog{log})
	hub, news, closeLive, err := openLive(ctx, live.NewMetrics(reg))
	if err != nil {
		log.Error("starting live updates", "err", err)
		os.Exit(1)
	}
	listening, stopListening := context.WithCancel(context.Background())
	listened := make(chan struct{})
	go func() {
		defer close(listened)
		if err := hub.Run(listening); err != nil {
			log.Error("live updates from other servers stopped", "err", err)
		}
	}()

	handler, err := api.New(st, hub, log, api.Options{App: app, Reminders: reminders, Metrics: api.NewMetrics(reg), Origins: origins})
	if err != nil {
		log.Error("serving the web app", "err", err)
		os.Exit(1)
	}
	metricsAt, stopMetrics, err := serveMetrics(reg, log)
	if err != nil {
		log.Error("serving metrics", "err", err)
		os.Exit(1)
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	finished := make(chan struct{})
	go func() {
		defer close(finished)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// Browsers watching a group are told to reconnect, which they do, to
		// another server if there is one. Shutdown doesn't wait for their
		// connections, or for news of the last changes to go out: Wait does.
		hub.Close()
		if err := srv.Shutdown(shutdown); err != nil {
			// Each write is one transaction: saved whole, or not at all.
			log.Warn("cut off requests still in progress", "err", err)
		}
		if err := hub.Wait(shutdown); err != nil {
			log.Warn("cut off live connections still closing, or news still going out", "err", err)
		}
	}()

	log.Info("listening", "url", "http://"+addr, "storage", storage, "web", webApp, "also_at", origins, "live", news, "reminders", reminders, "metrics", metricsAt)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Error("server stopped", "err", err)
		os.Exit(1)
	}
	// ListenAndServe returns as soon as shutting down starts. Wait for the
	// requests in progress to finish before closing the store they use.
	<-finished
	stopListening()
	<-listened
	stopMetrics()
	if err := closeLive(); err != nil {
		log.Error("closing the connection to Redis", "err", err)
	}
	if err := closeStore(); err != nil {
		log.Error("closing the store", "err", err)
	}
	log.Info("stopped")
}

// serveMetrics serves reg's metrics at the address ERANOS_METRICS_ADDR names,
// if it's set. It says, for the log, where they're served, and gives a func
// to stop serving them.
func serveMetrics(reg *prometheus.Registry, log *slog.Logger) (at string, stop func(), err error) {
	addr := os.Getenv("ERANOS_METRICS_ADDR")
	if addr == "" {
		return "off", func() {}, nil
	}
	_, shutdown, err := metrics.Serve(addr, reg, log)
	if err != nil {
		return "", nil, fmt.Errorf("ERANOS_METRICS_ADDR: %w", err)
	}
	return "http://" + addr + "/metrics", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdown(ctx); err != nil {
			log.Warn("cut off a request for metrics", "err", err)
		}
	}, nil
}

// openLive connects to the Redis that ERANOS_REDIS_URL names, to pass news
// of changes between servers, or keeps news to this server when it isn't
// set. It also says, for the log, how news travels: never the URL, which
// may hold a password. The hub counts what it does in m.
func openLive(ctx context.Context, m *live.Metrics) (hub *live.Hub, news string, closeLive func() error, err error) {
	url := os.Getenv("ERANOS_REDIS_URL")
	if url == "" {
		return live.NewHub(nil, m), "this server only", func() error { return nil }, nil
	}
	opt, err := redis.ParseURL(url)
	if err != nil {
		// Not err: it may quote the URL, password and all.
		return nil, "", nil, errors.New("ERANOS_REDIS_URL isn't a Redis URL (one looks like redis://host:6379/0)")
	}
	client := redis.NewClient(opt)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// Redis may still be starting: ask until it answers.
	for {
		err := client.Ping(ctx).Err()
		if err == nil {
			break
		}
		select {
		case <-ctx.Done():
			client.Close()
			return nil, "", nil, fmt.Errorf("connecting to Redis: %w", err)
		case <-time.After(time.Second):
		}
	}
	bus, err := live.NewRedis(ctx, client, "eranos:changes")
	if err != nil {
		client.Close()
		return nil, "", nil, fmt.Errorf("subscribing in Redis: %w", err)
	}
	return live.NewHub(bus, m), "Redis", client.Close, nil
}

// redisLog writes go-redis's own messages to the server's log.
type redisLog struct{ log *slog.Logger }

func (l redisLog) Printf(_ context.Context, format string, v ...any) {
	l.log.Warn(fmt.Sprintf(format, v...), "from", "go-redis")
}

// openStore opens the MySQL database that ERANOS_MYSQL_DSN names, or makes a
// store in memory when it isn't set. It also says, for the log, where the
// data is kept: never the DSN, which holds the database's password.
func openStore(ctx context.Context) (s store.Store, storage string, closeStore func() error, err error) {
	dsn := os.Getenv("ERANOS_MYSQL_DSN")
	if dsn == "" {
		return store.NewMemory(), "memory: everything is lost on restart", func() error { return nil }, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	db, err := store.OpenMySQL(ctx, dsn)
	if err != nil {
		return nil, "", nil, err
	}
	return db, "MySQL", db.Close, nil
}
