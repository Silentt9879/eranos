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
package main

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Silentt9879/eranos/internal/api"
	"github.com/Silentt9879/eranos/internal/store"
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

	st, storage, closeStore, err := openStore(ctx)
	if err != nil {
		log.Error("opening the store", "err", err)
		os.Exit(1)
	}
	handler, err := api.New(st, log, app)
	if err != nil {
		log.Error("serving the web app", "err", err)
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
		if err := srv.Shutdown(shutdown); err != nil {
			// Each write is one transaction: saved whole, or not at all.
			log.Warn("cut off requests still in progress", "err", err)
		}
	}()

	log.Info("listening", "url", "http://"+addr, "storage", storage, "web", webApp)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Error("server stopped", "err", err)
		os.Exit(1)
	}
	// ListenAndServe returns as soon as shutting down starts. Wait for the
	// requests in progress to finish before closing the store they use.
	<-finished
	if err := closeStore(); err != nil {
		log.Error("closing the store", "err", err)
	}
	log.Info("stopped")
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
