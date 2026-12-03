// Package worker runs queued jobs. Handlers are registered by kind; each job is retried
// with exponential delay up to its max_attempts and then marked dead for operator review.
package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/tobibamidele/blackbox/internal/corpus"
	"github.com/tobibamidele/blackbox/internal/ingest"
	"github.com/tobibamidele/blackbox/internal/investigate"
	"github.com/tobibamidele/blackbox/internal/store"
)

// Job kinds.
const (
	KindIngestWindow = "ingest_window"
	KindBuildCorpus  = "build_corpus"
)

// BuildCorpusPayload is the payload of a build_corpus job.
type BuildCorpusPayload struct {
	Target int `json:"target"`
}

// IngestWindowPayload is the payload of an ingest_window job.
type IngestWindowPayload struct {
	Pool string    `json:"pool"`
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// Worker polls the job queue.
type Worker struct {
	DB          *store.DB
	Ingest      *ingest.Service
	Investigate *investigate.Service
	Corpus      *corpus.Builder
	Log         *slog.Logger
	Poll        time.Duration
}

// RunOnce claims and executes one job. It reports whether a job was found.
func (w *Worker) RunOnce(ctx context.Context) (bool, error) {
	job, err := w.DB.ClaimJob(ctx)
	if err != nil || job == nil {
		return false, err
	}
	w.Log.Info("job start", "id", job.ID, "kind", job.Kind, "attempt", job.Attempts)
	if err := w.handle(ctx, job); err != nil {
		w.Log.Error("job failed", "id", job.ID, "kind", job.Kind, "err", err)
		if ferr := w.DB.FailJob(ctx, job.ID, err.Error()); ferr != nil {
			return true, ferr
		}
		return true, nil
	}
	return true, w.DB.CompleteJob(ctx, job.ID)
}

func (w *Worker) handle(ctx context.Context, j *store.Job) error {
	switch j.Kind {
	case KindIngestWindow:
		var p IngestWindowPayload
		if err := json.Unmarshal(j.Payload, &p); err != nil {
			return fmt.Errorf("bad payload: %w", err)
		}
		_, err := w.Ingest.Window(ctx, p.Pool, p.From, p.To)
		return err
	case KindBuildCorpus:
		var p BuildCorpusPayload
		if err := json.Unmarshal(j.Payload, &p); err != nil {
			return fmt.Errorf("bad payload: %w", err)
		}
		if p.Target <= 0 {
			p.Target = 300
		}
		_, err := w.Corpus.Build(ctx, p.Target)
		return err
	case investigate.JobKind:
		var p investigate.Payload
		if err := json.Unmarshal(j.Payload, &p); err != nil {
			return fmt.Errorf("bad payload: %w", err)
		}
		return w.Investigate.Run(ctx, p.InvestigationID)
	default:
		return fmt.Errorf("unknown job kind %q", j.Kind)
	}
}

// Run processes jobs until ctx ends, sleeping Poll between empty polls.
func (w *Worker) Run(ctx context.Context) {
	for ctx.Err() == nil {
		found, err := w.RunOnce(ctx)
		if err != nil && ctx.Err() == nil {
			w.Log.Error("worker", "err", err)
		}
		if found && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
		case <-time.After(w.Poll):
		}
	}
}
