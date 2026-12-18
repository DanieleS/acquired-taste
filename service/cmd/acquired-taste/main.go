// Command acquired-taste runs the taste engine's service: it applies the database migrations, then
// receives the Playnite exports and keeps the IGDB catalogue up to date.
package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/danieles/acquired-taste/service/internal/catalogue"
	"github.com/danieles/acquired-taste/service/internal/config"
	"github.com/danieles/acquired-taste/service/internal/igdb"
	"github.com/danieles/acquired-taste/service/internal/migrations"
	"github.com/danieles/acquired-taste/service/internal/server"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib" // database/sql driver for goose
	"github.com/pressly/goose/v3"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))

	cfg, err := config.Load()
	if err != nil {
		fatal("config", err)
	}
	if err := migrate(cfg.DatabaseURL); err != nil {
		fatal("migrations", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	poolCfg, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		fatal("db url", err)
	}
	// The shared Postgres has 100 connections for every service in the house: a few are plenty.
	poolCfg.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		fatal("db pool", err)
	}
	defer pool.Close()

	var cat server.Catalogue
	var client *igdb.Client
	if cfg.HasIGDB() {
		client = igdb.New(cfg.IGDBClientID, cfg.IGDBClientSecret)
		c := catalogue.New(pool, client)
		go c.Loop(ctx, cfg.CatalogueEvery)
		c.Kick() // catch up on whatever arrived while the service was down
		cat = c
		slog.Info("catalogue on", "every", cfg.CatalogueEvery.String())
	} else {
		slog.Warn("catalogue off: set IGDB_CLIENT_ID and IGDB_CLIENT_SECRET")
	}

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           server.New(pool, cfg.IngestToken, cat, client),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       2 * time.Minute,
	}
	go func() {
		slog.Info("listening", "addr", cfg.ListenAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fatal("listen", err)
		}
	}()

	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdown)
	slog.Info("stopped")
}

func migrate(dbURL string) error {
	db, err := sql.Open("pgx", dbURL)
	if err != nil {
		return err
	}
	defer db.Close()
	goose.SetBaseFS(migrations.FS)
	if err := goose.SetDialect("postgres"); err != nil {
		return err
	}
	return goose.Up(db, ".")
}

func fatal(msg string, err error) {
	slog.Error(msg, "err", err)
	os.Exit(1)
}
