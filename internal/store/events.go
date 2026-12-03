package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/lib/pq"
)

// Event is one historical crash in the lookalike corpus.
type Event struct {
	ID                      int64
	Pool, TokenMint, Symbol string
	PeakTS, TroughTS        time.Time
	From, To                time.Time
	Depth, DurationHours    float64
	VolumeMultiple          float64
	Price, Volume, Impact   []float64
	Fwd1h, Fwd6h, Fwd24h    sql.NullFloat64
}

// UpsertEvent stores an event, replacing an earlier one for the same pool and peak (forward returns fill in over time).
func (d *DB) UpsertEvent(ctx context.Context, e Event) error {
	_, err := d.ExecContext(ctx, `
		INSERT INTO events(pool, token_mint, symbol, peak_ts, trough_ts, window_from, window_to, depth, duration_hours, volume_multiple,
			price_path, volume_path, impact_path, fwd_1h, fwd_6h, fwd_24h)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
		ON CONFLICT (pool, peak_ts) DO UPDATE SET trough_ts=EXCLUDED.trough_ts, window_from=EXCLUDED.window_from, window_to=EXCLUDED.window_to,
			depth=EXCLUDED.depth, duration_hours=EXCLUDED.duration_hours, volume_multiple=EXCLUDED.volume_multiple,
			price_path=EXCLUDED.price_path, volume_path=EXCLUDED.volume_path, impact_path=EXCLUDED.impact_path,
			fwd_1h=EXCLUDED.fwd_1h, fwd_6h=EXCLUDED.fwd_6h, fwd_24h=EXCLUDED.fwd_24h`,
		e.Pool, e.TokenMint, e.Symbol, e.PeakTS, e.TroughTS, e.From, e.To, e.Depth, e.DurationHours, e.VolumeMultiple,
		pq.Array(e.Price), pq.Array(e.Volume), pq.Array(e.Impact), e.Fwd1h, e.Fwd6h, e.Fwd24h)
	return err
}

// Events returns up to limit events, deepest first, optionally only those of one pool or at least minDepth deep.
func (d *DB) Events(ctx context.Context, pool string, minDepth float64, limit int) ([]Event, error) {
	rows, err := d.QueryContext(ctx, `
		SELECT id, pool, token_mint, COALESCE(symbol,''), peak_ts, trough_ts, window_from, window_to, depth, duration_hours, volume_multiple,
		       price_path, volume_path, impact_path, fwd_1h, fwd_6h, fwd_24h
		FROM events WHERE ($1 = '' OR pool = $1) AND depth >= $2 ORDER BY depth DESC, id LIMIT $3`, pool, minDepth, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.Pool, &e.TokenMint, &e.Symbol, &e.PeakTS, &e.TroughTS, &e.From, &e.To, &e.Depth, &e.DurationHours, &e.VolumeMultiple,
			pq.Array(&e.Price), pq.Array(&e.Volume), pq.Array(&e.Impact), &e.Fwd1h, &e.Fwd6h, &e.Fwd24h); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// EventCount returns the number of events in the corpus.
func (d *DB) EventCount(ctx context.Context) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT count(*) FROM events`).Scan(&n)
	return n, err
}

// MarkCorpusPool records that a pool's history was scanned.
func (d *DB) MarkCorpusPool(ctx context.Context, pool string, events int) error {
	_, err := d.ExecContext(ctx, `INSERT INTO corpus_pools(pool, events) VALUES($1,$2) ON CONFLICT (pool) DO UPDATE SET built_at=now(), events=EXCLUDED.events`, pool, events)
	return err
}

// CorpusPoolScannedSince reports whether a pool was scanned after t.
func (d *DB) CorpusPoolScannedSince(ctx context.Context, pool string, t time.Time) (bool, error) {
	var ok bool
	err := d.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM corpus_pools WHERE pool=$1 AND built_at > $2)`, pool, t).Scan(&ok)
	return ok, err
}
