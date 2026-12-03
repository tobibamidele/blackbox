// Command worker runs the watchtower and the job queue, and offers small operator commands.
//
//	worker                      run watchtower + job loop (default)
//	worker ingest POOL [-from RFC3339] [-to RFC3339]   enqueue a window ingest (default: last 24h)
//	worker track POOL           fetch a pool and add it to the watchtower
//	worker corpus [N]           enqueue a lookalike corpus build over up to N pools (default 300)
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/tobibamidele/blackbox/internal/agent"
	"github.com/tobibamidele/blackbox/internal/cg"
	"github.com/tobibamidele/blackbox/internal/config"
	"github.com/tobibamidele/blackbox/internal/corpus"
	"github.com/tobibamidele/blackbox/internal/ingest"
	"github.com/tobibamidele/blackbox/internal/investigate"
	"github.com/tobibamidele/blackbox/internal/llm"
	"github.com/tobibamidele/blackbox/internal/store"
	"github.com/tobibamidele/blackbox/internal/watchtower"
	"github.com/tobibamidele/blackbox/internal/worker"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("worker", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		return err
	}

	args := os.Args[1:]
	if len(args) > 0 && args[0] == "ingest" {
		fs := flag.NewFlagSet("ingest", flag.ExitOnError)
		from := fs.String("from", "", "window start (RFC3339), default 24h before -to")
		to := fs.String("to", "", "window end (RFC3339), default now")
		pool, rest := splitPool(args[1:])
		fs.Parse(rest)
		if pool == "" {
			return fmt.Errorf("usage: worker ingest POOL [-from T] [-to T]")
		}
		end := time.Now().UTC()
		if *to != "" {
			if end, err = time.Parse(time.RFC3339, *to); err != nil {
				return fmt.Errorf("-to: %w", err)
			}
		}
		start := end.Add(-24 * time.Hour)
		if *from != "" {
			if start, err = time.Parse(time.RFC3339, *from); err != nil {
				return fmt.Errorf("-from: %w", err)
			}
		}
		id, err := db.Enqueue(ctx, worker.KindIngestWindow, worker.IngestWindowPayload{Pool: pool, From: start, To: end})
		if err != nil {
			return err
		}
		fmt.Printf("enqueued job %d\n", id)
		return nil
	}

	if len(args) > 0 && args[0] == "corpus" {
		target := 300
		if len(args) > 1 {
			if _, err := fmt.Sscanf(args[1], "%d", &target); err != nil || target <= 0 {
				return fmt.Errorf("usage: worker corpus [N]")
			}
		}
		id, err := db.Enqueue(ctx, worker.KindBuildCorpus, worker.BuildCorpusPayload{Target: target})
		if err != nil {
			return err
		}
		fmt.Printf("enqueued corpus build %d (up to %d pools)\n", id, target)
		return nil
	}

	if cfg.CGAPIKey == "" {
		return fmt.Errorf("CG_API_KEY is required")
	}
	client := cg.New(cg.Options{BaseURL: cfg.CGBaseURL, APIKey: cfg.CGAPIKey, AuthHeader: cfg.CGAuthHeader, RatePerMin: cfg.CGRatePerMin, Logger: log})
	ing := &ingest.Service{CG: client, DB: db, Network: cfg.Network, Log: log}

	if len(args) > 1 && args[0] == "track" {
		if _, err := ing.RefreshPool(ctx, args[1]); err != nil {
			return err
		}
		return db.SetTracked(ctx, args[1], true)
	}

	wt := &watchtower.Watchtower{CG: client, DB: db, Ingest: ing, Network: cfg.Network, Every: cfg.WatchInterval, TokenEvery: cfg.TokenSnapshotEvery, Log: log}
	inv := &investigate.Service{DB: db, Ingest: ing, Network: cfg.Network, Log: log}
	if cfg.LLM.Enabled() {
		model, err := llm.New(cfg.LLM)
		if err != nil {
			return err
		}
		inv.Analyst = &agent.Agent{LLM: model, Log: log}
		log.Info("agent enabled", "provider", model.Name(), "model", model.Model())
	} else {
		log.Info("agent disabled: set LLM_PROVIDER and LLM_API_KEY to enable cited reports")
	}
	cb := &corpus.Builder{CG: client, DB: db, Ingest: ing, Network: cfg.Network, Log: log}
	w := &worker.Worker{DB: db, Ingest: ing, Investigate: inv, Corpus: cb, Log: log, Poll: 2 * time.Second}
	log.Info("worker started", "network", cfg.Network, "watch_every", cfg.WatchInterval)
	go wt.Run(ctx)
	// Keep the lookalike corpus fresh: build at startup if it is empty, then daily.
	go func() {
		t := time.NewTicker(24 * time.Hour)
		defer t.Stop()
		if n, err := db.EventCount(ctx); err == nil && n == 0 {
			db.Enqueue(ctx, worker.KindBuildCorpus, worker.BuildCorpusPayload{Target: 300})
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				db.Enqueue(ctx, worker.KindBuildCorpus, worker.BuildCorpusPayload{Target: 300})
			}
		}
	}()
	w.Run(ctx)
	return nil
}

// splitPool lets the pool address come before the flags ("ingest POOL -from ...").
func splitPool(args []string) (string, []string) {
	if len(args) > 0 && len(args[0]) > 0 && args[0][0] != '-' {
		return args[0], args[1:]
	}
	return "", args
}
