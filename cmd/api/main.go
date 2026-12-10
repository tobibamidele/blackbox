// Command api serves the BLACKBOX HTTP API.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/tobibamidele/blackbox/internal/cg"
	"github.com/tobibamidele/blackbox/internal/config"
	"github.com/tobibamidele/blackbox/internal/httpapi"
	"github.com/tobibamidele/blackbox/internal/ingest"
	"github.com/tobibamidele/blackbox/internal/investigate"
	"github.com/tobibamidele/blackbox/internal/store"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg, err := config.Load()
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}
	if cfg.CGAPIKey == "" {
		log.Error("config", "err", "CG_API_KEY is required")
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Error("database", "err", err)
		os.Exit(1)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		log.Error("migrate", "err", err)
		os.Exit(1)
	}

	client := cg.New(cg.Options{BaseURL: cfg.CGBaseURL, APIKey: cfg.CGAPIKey, AuthHeader: cfg.CGAuthHeader, RatePerMin: cfg.CGRatePerMin, Logger: log})
	ing := &ingest.Service{CG: client, DB: db, Network: cfg.Network, Log: log}
	srv := &httpapi.Server{
		DB: db, CG: client, Network: cfg.Network, CORSOrigin: cfg.CORSOrigin, WebDir: cfg.WebDir, Log: log, Ingest: ing,
		Investigate: &investigate.Service{DB: db, Ingest: ing, Network: cfg.Network, Log: log},
	}
	hs := &http.Server{Addr: cfg.HTTPAddr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = hs.Shutdown(shutdown)
	}()
	log.Info("api listening", "addr", cfg.HTTPAddr, "network", cfg.Network)
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("serve", "err", err)
		os.Exit(1)
	}
}
