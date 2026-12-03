package investigate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/tobibamidele/blackbox/internal/canonjson"
	"github.com/tobibamidele/blackbox/internal/detect"
	"github.com/tobibamidele/blackbox/internal/ingest"
	"github.com/tobibamidele/blackbox/internal/store"
	"github.com/tobibamidele/blackbox/internal/tf"
)

// JobKind is the job queue kind that runs an investigation.
const JobKind = "investigate"

// Payload is the job payload.
type Payload struct {
	InvestigationID string `json:"investigation_id"`
}

// Window limits keep one request from triggering unbounded CoinGecko usage.
const (
	MinWindow = 5 * time.Minute
	MaxWindow = 7 * 24 * time.Hour
	// MaxActive bounds investigations in flight, protecting the CoinGecko credit budget.
	MaxActive = 5
)

// Errors returned to API callers.
var (
	ErrBadWindow = errors.New("window must be between 5 minutes and 7 days and end in the past")
	ErrNoCrash   = errors.New("no fall of 15% or more within 24 hours found in the last 14 days of hourly candles")
	ErrBusy      = errors.New("too many investigations are running; try again shortly")
)

// Service creates and runs investigations.
type Service struct {
	DB      *store.DB
	Ingest  *ingest.Service
	Network string
	Log     *slog.Logger

	// Analyst writes the cited report after detection. Nil means no agent is configured.
	Analyst Analyst
	// AnalystTimeout bounds the agent run; zero means 4 minutes.
	AnalystTimeout time.Duration
}

// Create validates the window, reuses an identical recent investigation if there is one, and otherwise
// queues a new one. existing reports reuse.
func (s *Service) Create(ctx context.Context, pool string, from, to time.Time) (id, status string, existing bool, err error) {
	if now := time.Now(); to.After(now) {
		to = now
	}
	from, to = from.UTC().Truncate(time.Second), to.UTC().Truncate(time.Second)
	if d := to.Sub(from); d < MinWindow || d > MaxWindow {
		return "", "", false, ErrBadWindow
	}
	p, err := s.Ingest.EnsurePool(ctx, pool)
	if err != nil {
		return "", "", false, err
	}
	if id, st, err := s.DB.RecentInvestigation(ctx, pool, from, to); err == nil {
		return id, st, true, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return "", "", false, err
	}
	var active int
	if err := s.DB.QueryRowContext(ctx, `SELECT count(*) FROM investigations WHERE status IN ('queued','ingesting','detecting','investigating')`).Scan(&active); err != nil {
		return "", "", false, err
	}
	if active >= MaxActive {
		return "", "", false, ErrBusy
	}
	id, err = s.DB.CreateInvestigation(ctx, pool, p.TokenMint, from, to)
	if err != nil {
		return "", "", false, err
	}
	if _, err := s.DB.Enqueue(ctx, JobKind, Payload{InvestigationID: id}); err != nil {
		return "", "", false, err
	}
	if err := s.DB.AppendEvent(ctx, id, "status", map[string]any{"status": store.StatusQueued}); err != nil {
		return "", "", false, err
	}
	return id, store.StatusQueued, false, nil
}

// AutoWindow picks the window around the deepest fall (15% or more within 24 hours) in the pool's last 14 days of hourly candles,
// padded by the crash's own duration (at least 2 hours) on each side.
func (s *Service) AutoWindow(ctx context.Context, pool string) (from, to time.Time, err error) {
	if _, err := s.Ingest.EnsurePool(ctx, pool); err != nil {
		return from, to, err
	}
	h1, _ := tf.Parse("h1")
	now := time.Now().UTC().Truncate(time.Hour)
	start := now.Add(-14 * 24 * time.Hour)
	if _, err := s.Ingest.Candles(ctx, pool, h1, start, now); err != nil {
		return from, to, err
	}
	cs, err := s.DB.Candles(ctx, pool, "h1", start, now)
	if err != nil {
		return from, to, err
	}
	dds := detect.FindCrashes(cs, 0.15, 24*time.Hour) // sudden falls, not slow bleeds from an old high
	if len(dds) == 0 {
		return from, to, ErrNoCrash
	}
	d := dds[0]
	pk, tr := cs[d.PeakIdx].TS, cs[d.TroughIdx].TS
	pad := tr.Sub(pk)
	if pad < 2*time.Hour {
		pad = 2 * time.Hour
	}
	from, to = pk.Add(-pad), tr.Add(time.Hour).Add(pad)
	if to.After(time.Now()) {
		to = time.Now().UTC().Truncate(time.Second)
	}
	if to.Sub(from) > MaxWindow {
		from = to.Add(-MaxWindow)
	}
	return from, to, nil
}

// Run executes an investigation end to end: ingest, detect, bundle. Failures set status failed and are returned
// so the job queue can retry; a retry restarts from ingest, which is idempotent.
func (s *Service) Run(ctx context.Context, id string) error {
	inv, err := s.DB.GetInvestigation(ctx, id)
	if err != nil {
		return err
	}
	fail := func(stage string, err error) error {
		msg := fmt.Sprintf("%s: %v", stage, err)
		_ = s.DB.SetStatus(context.WithoutCancel(ctx), id, store.StatusFailed, msg)
		_ = s.DB.AppendEvent(context.WithoutCancel(ctx), id, "error", map[string]any{"message": msg})
		return fmt.Errorf("investigation %s: %s", id, msg)
	}

	if err := s.DB.SetStatus(ctx, id, store.StatusIngesting, ""); err != nil {
		return err
	}
	cov, err := s.Ingest.Window(ctx, inv.Pool, inv.From, inv.To)
	if err != nil {
		return fail("ingest", err)
	}
	raw, _ := json.Marshal(cov)
	if err := s.DB.SaveCoverage(ctx, id, raw); err != nil {
		return fail("save coverage", err)
	}
	inv.Coverage = raw

	if err := s.DB.SetStatus(ctx, id, store.StatusDetecting, ""); err != nil {
		return err
	}
	loaded, err := Load(ctx, s.DB, inv)
	if err != nil {
		return fail("load evidence", err)
	}
	res := detect.Run(*loaded.Evidence)

	fs := make([]store.Finding, len(res.Findings))
	for i, f := range res.Findings {
		m, err := json.Marshal(f.Metrics)
		if err != nil {
			return fail("encode finding", err)
		}
		fs[i] = store.Finding{ID: f.ID, Kind: f.Kind, Start: f.Start, End: f.End, Severity: f.Severity, Measured: f.Measured, Summary: f.Summary, Metrics: m, Observations: f.Observations}
	}
	det, _ := json.Marshal(map[string]any{"version": res.Version, "episodes": res.Episodes, "skipped": res.Skipped})
	if err := s.DB.SaveDetection(ctx, id, det, fs); err != nil {
		return fail("save findings", err)
	}
	for _, f := range res.Findings {
		if err := s.DB.AppendEvent(ctx, id, "finding", f); err != nil {
			return fail("event", err)
		}
	}

	canonical, hash, err := BuildBundle(s.Network, loaded, res)
	if err != nil {
		return fail("bundle", err)
	}
	if err := s.DB.SaveBundle(ctx, id, canonical, hash[:]); err != nil {
		return fail("save bundle", err)
	}
	hashHex := fmt.Sprintf("%x", hash[:])
	if s.Analyst == nil {
		if err := s.DB.SetStatus(ctx, id, store.StatusReady, ""); err != nil {
			return err
		}
		return s.DB.AppendEvent(ctx, id, "done", map[string]any{"bundle_hash": hashHex, "report": false, "reason": "no agent configured"})
	}
	return s.analyze(ctx, inv, loaded, res, hashHex)
}

// analyze runs the agent and stores its verified report. Agent failures never fail the investigation:
// findings and the bundle are already saved, so the status becomes report_failed and the reason is recorded.
func (s *Service) analyze(ctx context.Context, inv *store.Investigation, loaded *Loaded, res detect.Result, hashHex string) error {
	id := inv.ID
	if err := s.DB.SetStatus(ctx, id, store.StatusInvestigating, ""); err != nil {
		return err
	}
	timeout := s.AnalystTimeout
	if timeout == 0 {
		timeout = 4 * time.Minute
	}
	actx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	emit := func(kind string, data any) {
		if err := s.DB.AppendEvent(context.WithoutCancel(ctx), id, kind, data); err != nil {
			s.Log.Warn("append event", "id", id, "err", err)
		}
	}
	report, err := s.Analyst.Analyze(actx, AnalystInput{Inv: inv, Loaded: loaded, Result: res, BundleHash: hashHex, Emit: emit})
	if err == nil {
		var canonical []byte
		if canonical, err = canonjson.Canonicalize(report); err == nil {
			rh := canonjson.Hash(canonical)
			if err = s.DB.SaveReport(ctx, id, canonical, rh[:]); err == nil {
				emit("report", json.RawMessage(canonical))
				if err = s.DB.SetStatus(ctx, id, store.StatusReady, ""); err == nil {
					return s.DB.AppendEvent(ctx, id, "done", map[string]any{"bundle_hash": hashHex, "report": true, "report_hash": fmt.Sprintf("%x", rh[:])})
				}
			}
		}
	}
	msg := err.Error()
	s.Log.Warn("report failed", "id", id, "err", err)
	if serr := s.DB.SetStatus(context.WithoutCancel(ctx), id, store.StatusReportFailed, msg); serr != nil {
		return serr
	}
	return s.DB.AppendEvent(context.WithoutCancel(ctx), id, "done", map[string]any{"bundle_hash": hashHex, "report": false, "error": msg})
}
