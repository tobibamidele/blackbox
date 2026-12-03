package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/lib/pq"
)

// Investigation statuses.
const (
	StatusQueued        = "queued"
	StatusIngesting     = "ingesting"
	StatusDetecting     = "detecting"
	StatusInvestigating = "investigating"
	StatusReady         = "ready"
	StatusReportFailed  = "report_failed"
	StatusFailed        = "failed"
)

// Investigation is one forensic analysis of a pool window.
type Investigation struct {
	ID         string
	Pool       string
	TokenMint  string
	From, To   time.Time
	Status     string
	Error      string
	Coverage   json.RawMessage
	Detection  json.RawMessage
	Bundle     json.RawMessage
	BundleHash []byte
	Report     json.RawMessage
	ReportHash []byte
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// Finding is a stored detector finding.
type Finding struct {
	ID           string
	Kind         string
	Start, End   time.Time
	Severity     float64
	Measured     bool
	Summary      string
	Metrics      json.RawMessage
	Observations []string
}

// CreateInvestigation inserts a queued investigation.
func (d *DB) CreateInvestigation(ctx context.Context, pool, mint string, from, to time.Time) (string, error) {
	var id string
	err := d.QueryRowContext(ctx, `INSERT INTO investigations(pool, token_mint, window_from, window_to) VALUES($1,$2,$3,$4) RETURNING id`, pool, mint, from, to).Scan(&id)
	return id, err
}

// RecentInvestigation returns the newest non-failed investigation of exactly this pool window created in the last 10 minutes.
func (d *DB) RecentInvestigation(ctx context.Context, pool string, from, to time.Time) (string, string, error) {
	var id, status string
	err := d.QueryRowContext(ctx, `SELECT id, status FROM investigations WHERE pool=$1 AND window_from=$2 AND window_to=$3 AND status <> 'failed'
		AND created_at > now() - interval '10 minutes' ORDER BY created_at DESC LIMIT 1`, pool, from, to).Scan(&id, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	return id, status, err
}

// GetInvestigation loads an investigation or returns ErrNotFound.
func (d *DB) GetInvestigation(ctx context.Context, id string) (*Investigation, error) {
	var v Investigation
	var errMsg sql.NullString
	var cov, det, bun, rep []byte
	err := d.QueryRowContext(ctx, `SELECT id, pool, token_mint, window_from, window_to, status, error, coverage, detection, bundle, bundle_hash, report, report_hash, created_at, updated_at
		FROM investigations WHERE id=$1`, id).
		Scan(&v.ID, &v.Pool, &v.TokenMint, &v.From, &v.To, &v.Status, &errMsg, &cov, &det, &bun, &v.BundleHash, &rep, &v.ReportHash, &v.CreatedAt, &v.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		// A malformed uuid is reported by Postgres as an error; treat it as not found.
		var pe *pq.Error
		if errors.As(err, &pe) && pe.Code == "22P02" {
			return nil, ErrNotFound
		}
		return nil, err
	}
	v.Error, v.Coverage, v.Detection, v.Bundle, v.Report = errMsg.String, cov, det, bun, rep
	return &v, nil
}

// SetStatus updates status (and error text for failures) and appends a status event.
func (d *DB) SetStatus(ctx context.Context, id, status, errMsg string) error {
	if _, err := d.ExecContext(ctx, `UPDATE investigations SET status=$2, error=NULLIF($3,''), updated_at=now() WHERE id=$1`, id, status, errMsg); err != nil {
		return err
	}
	data := map[string]any{"status": status}
	if errMsg != "" {
		data["error"] = errMsg
	}
	return d.AppendEvent(ctx, id, "status", data)
}

// SaveCoverage stores the ingest coverage report.
func (d *DB) SaveCoverage(ctx context.Context, id string, coverage json.RawMessage) error {
	_, err := d.ExecContext(ctx, `UPDATE investigations SET coverage=$2, updated_at=now() WHERE id=$1`, id, string(coverage))
	return err
}

// SaveDetection replaces an investigation's findings and detection summary atomically.
func (d *DB) SaveDetection(ctx context.Context, id string, detection json.RawMessage, fs []Finding) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM findings WHERE investigation_id=$1`, id); err != nil {
		return err
	}
	for _, f := range fs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO findings(investigation_id, id, kind, start_ts, end_ts, severity, measured, summary, metrics, observations)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, id, f.ID, f.Kind, f.Start, f.End, f.Severity, f.Measured, f.Summary, string(f.Metrics), pq.Array(f.Observations)); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE investigations SET detection=$2, updated_at=now() WHERE id=$1`, id, string(detection)); err != nil {
		return err
	}
	return tx.Commit()
}

// SaveBundle stores the evidence bundle and its hash.
func (d *DB) SaveBundle(ctx context.Context, id string, bundle json.RawMessage, hash []byte) error {
	_, err := d.ExecContext(ctx, `UPDATE investigations SET bundle=$2, bundle_hash=$3, updated_at=now() WHERE id=$1`, id, string(bundle), hash)
	return err
}

// SaveReport stores the agent's verified report and its canonical hash.
func (d *DB) SaveReport(ctx context.Context, id string, report json.RawMessage, hash []byte) error {
	_, err := d.ExecContext(ctx, `UPDATE investigations SET report=$2, report_hash=$3, updated_at=now() WHERE id=$1`, id, string(report), hash)
	return err
}

// Findings returns an investigation's findings ordered by start time then severity.
func (d *DB) Findings(ctx context.Context, id string) ([]Finding, error) {
	rows, err := d.QueryContext(ctx, `SELECT id, kind, start_ts, end_ts, severity, measured, summary, metrics, observations
		FROM findings WHERE investigation_id=$1 ORDER BY start_ts, severity DESC, id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Finding
	for rows.Next() {
		var f Finding
		var m []byte
		if err := rows.Scan(&f.ID, &f.Kind, &f.Start, &f.End, &f.Severity, &f.Measured, &f.Summary, &m, pq.Array(&f.Observations)); err != nil {
			return nil, err
		}
		f.Metrics = m
		out = append(out, f)
	}
	return out, rows.Err()
}

// InvestigationEvent is one entry of the investigation event log.
type InvestigationEvent struct {
	ID   int64
	Kind string
	Data json.RawMessage
}

// AppendEvent adds an event to an investigation's log.
func (d *DB) AppendEvent(ctx context.Context, id, kind string, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = d.ExecContext(ctx, `INSERT INTO investigation_events(investigation_id, kind, data) VALUES($1,$2,$3)`, id, kind, string(b))
	return err
}

// EventsSince returns events with id greater than after, oldest first.
func (d *DB) EventsSince(ctx context.Context, id string, after int64) ([]InvestigationEvent, error) {
	rows, err := d.QueryContext(ctx, `SELECT id, kind, data FROM investigation_events WHERE investigation_id=$1 AND id > $2 ORDER BY id LIMIT 500`, id, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InvestigationEvent
	for rows.Next() {
		var e InvestigationEvent
		var b []byte
		if err := rows.Scan(&e.ID, &e.Kind, &b); err != nil {
			return nil, err
		}
		e.Data = b
		out = append(out, e)
	}
	return out, rows.Err()
}

// InvestigationSummary is a row of the recent-investigations list.
type InvestigationSummary struct {
	ID, Pool, TokenMint, Symbol, PoolName, Status string
	From, To, CreatedAt                           time.Time
	Headline                                      string
	Findings                                      int
	DepthPct                                      sql.NullFloat64
}

// ListInvestigations returns the newest investigations, optionally for one pool, with the report headline and
// the depth of the deepest crash finding when present.
func (d *DB) ListInvestigations(ctx context.Context, pool string, limit int) ([]InvestigationSummary, error) {
	rows, err := d.QueryContext(ctx, `
		SELECT i.id, i.pool, i.token_mint, COALESCE(t.symbol,''), COALESCE(p.name,''), i.status, i.window_from, i.window_to, i.created_at,
		       COALESCE(i.report->>'headline',''),
		       (SELECT count(*) FROM findings f WHERE f.investigation_id=i.id),
		       (SELECT max((f.metrics->>'depth_pct')::float8) FROM findings f WHERE f.investigation_id=i.id AND f.kind='price_crash')
		FROM investigations i
		JOIN pools p ON p.address=i.pool
		LEFT JOIN tokens t ON t.mint=i.token_mint
		WHERE ($1='' OR i.pool=$1)
		ORDER BY i.created_at DESC LIMIT $2`, pool, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InvestigationSummary
	for rows.Next() {
		var s InvestigationSummary
		if err := rows.Scan(&s.ID, &s.Pool, &s.TokenMint, &s.Symbol, &s.PoolName, &s.Status, &s.From, &s.To, &s.CreatedAt, &s.Headline, &s.Findings, &s.DepthPct); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
