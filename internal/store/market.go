package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/lib/pq"
)

// ---- tokens and pools ----------------------------------------------------------------------

// Token is a token row.
type Token struct {
	Mint, Symbol, Name string
	Decimals           int
}

// Pool is a pool row.
type Pool struct {
	Address, Network, TokenMint, QuoteMint, Dex, Name string
	CreatedAt                                         *time.Time
	Tracked                                           bool
}

// UpsertTokenPool stores a token and its pool together. Existing symbol/name are kept if the new value is empty.
func (d *DB) UpsertTokenPool(ctx context.Context, t Token, p Pool) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO tokens(mint, symbol, name, decimals) VALUES($1,$2,$3,$4)
		ON CONFLICT (mint) DO UPDATE SET
			symbol   = COALESCE(NULLIF(EXCLUDED.symbol,''), tokens.symbol),
			name     = COALESCE(NULLIF(EXCLUDED.name,''), tokens.name),
			decimals = COALESCE(EXCLUDED.decimals, tokens.decimals)`,
		t.Mint, t.Symbol, t.Name, nullInt(t.Decimals)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO pools(address, network, token_mint, quote_mint, dex, name, created_at) VALUES($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (address) DO UPDATE SET
			dex = COALESCE(NULLIF(EXCLUDED.dex,''), pools.dex),
			name = COALESCE(NULLIF(EXCLUDED.name,''), pools.name),
			quote_mint = COALESCE(NULLIF(EXCLUDED.quote_mint,''), pools.quote_mint),
			created_at = COALESCE(EXCLUDED.created_at, pools.created_at),
			updated_at = now()`,
		p.Address, p.Network, p.TokenMint, p.QuoteMint, p.Dex, p.Name, p.CreatedAt); err != nil {
		return err
	}
	return tx.Commit()
}

func nullInt(i int) sql.NullInt64 { return sql.NullInt64{Int64: int64(i), Valid: i != 0} }

// GetPool returns a pool or ErrNotFound.
func (d *DB) GetPool(ctx context.Context, addr string) (*Pool, error) {
	var p Pool
	var quote, dex, name sql.NullString
	var created sql.NullTime
	err := d.QueryRowContext(ctx, `SELECT address, network, token_mint, quote_mint, dex, name, created_at, tracked FROM pools WHERE address=$1`, addr).
		Scan(&p.Address, &p.Network, &p.TokenMint, &quote, &dex, &name, &created, &p.Tracked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	p.QuoteMint, p.Dex, p.Name = quote.String, dex.String, name.String
	if created.Valid {
		p.CreatedAt = &created.Time
	}
	return &p, nil
}

// SetTracked marks a pool for watchtower snapshots.
func (d *DB) SetTracked(ctx context.Context, addr string, tracked bool) error {
	_, err := d.ExecContext(ctx, `UPDATE pools SET tracked=$2 WHERE address=$1`, addr, tracked)
	return err
}

// TrackedPools lists pools the watchtower snapshots.
func (d *DB) TrackedPools(ctx context.Context) ([]Pool, error) {
	rows, err := d.QueryContext(ctx, `SELECT address, network, token_mint FROM pools WHERE tracked ORDER BY address`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Pool
	for rows.Next() {
		var p Pool
		if err := rows.Scan(&p.Address, &p.Network, &p.TokenMint); err != nil {
			return nil, err
		}
		p.Tracked = true
		out = append(out, p)
	}
	return out, rows.Err()
}

// ---- candles -------------------------------------------------------------------------------

// Candle is a stored OHLCV bucket.
type Candle struct {
	TS         time.Time
	O, H, L, C float64
	V          float64
}

// UpsertCandles bulk-inserts candles for one pool and timeframe.
func (d *DB) UpsertCandles(ctx context.Context, pool, tf string, cs []Candle) error {
	return chunk(len(cs), 5000, func(lo, hi int) error {
		n := hi - lo
		ts, o, h, l, c, v := make([]float64, n), make([]float64, n), make([]float64, n), make([]float64, n), make([]float64, n), make([]float64, n)
		for i, k := range cs[lo:hi] {
			ts[i], o[i], h[i], l[i], c[i], v[i] = float64(k.TS.Unix()), k.O, k.H, k.L, k.C, k.V
		}
		_, err := d.ExecContext(ctx, `
			INSERT INTO candles(pool, tf, ts, o, h, l, c, v)
			SELECT $1, $2, to_timestamp(t.ts), t.o, t.h, t.l, t.c, t.v
			FROM unnest($3::float8[], $4::float8[], $5::float8[], $6::float8[], $7::float8[], $8::float8[]) AS t(ts,o,h,l,c,v)
			ON CONFLICT (pool, tf, ts) DO UPDATE SET o=EXCLUDED.o, h=EXCLUDED.h, l=EXCLUDED.l, c=EXCLUDED.c, v=EXCLUDED.v`,
			pool, tf, pq.Array(ts), pq.Array(o), pq.Array(h), pq.Array(l), pq.Array(c), pq.Array(v))
		return err
	})
}

// Candles returns stored candles in [from, to] oldest first.
func (d *DB) Candles(ctx context.Context, pool, tf string, from, to time.Time) ([]Candle, error) {
	rows, err := d.QueryContext(ctx, `SELECT ts,o,h,l,c,v FROM candles WHERE pool=$1 AND tf=$2 AND ts BETWEEN $3 AND $4 ORDER BY ts`, pool, tf, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Candle
	for rows.Next() {
		var k Candle
		if err := rows.Scan(&k.TS, &k.O, &k.H, &k.L, &k.C, &k.V); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// RecordCandleCoverage remembers that [from,to] was fetched for pool/tf.
func (d *DB) RecordCandleCoverage(ctx context.Context, pool, tf string, from, to time.Time) error {
	_, err := d.ExecContext(ctx, `INSERT INTO candle_coverage(pool,tf,from_ts,to_ts) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, pool, tf, from, to)
	return err
}

// CandlesCovered reports whether a single earlier fetch fully covers [from,to].
func (d *DB) CandlesCovered(ctx context.Context, pool, tf string, from, to time.Time) (bool, error) {
	var ok bool
	err := d.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM candle_coverage WHERE pool=$1 AND tf=$2 AND from_ts<=$3 AND to_ts>=$4)`, pool, tf, from, to).Scan(&ok)
	return ok, err
}

// ---- trades and liquidity events -----------------------------------------------------------

// Trade is a stored swap.
type Trade struct {
	ID         string
	TS         time.Time
	Block      int64
	TxHash     string
	Wallet     string
	Side       string
	VolumeUSD  float64
	PriceUSD   float64
	BaseAmount float64
	Anomalous  bool
}

// UpsertTrades bulk-inserts swaps for a pool.
func (d *DB) UpsertTrades(ctx context.Context, pool string, ts []Trade) error {
	return chunk(len(ts), 3000, func(lo, hi int) error {
		n := hi - lo
		id, tx, wallet, side := make([]string, n), make([]string, n), make([]string, n), make([]string, n)
		when, vol, price, amt := make([]float64, n), make([]float64, n), make([]float64, n), make([]float64, n)
		block := make([]int64, n)
		anom := make([]bool, n)
		for i, t := range ts[lo:hi] {
			id[i], tx[i], wallet[i], side[i] = t.ID, t.TxHash, t.Wallet, t.Side
			when[i], vol[i], price[i], amt[i] = float64(t.TS.UnixNano())/1e9, t.VolumeUSD, t.PriceUSD, t.BaseAmount
			block[i], anom[i] = t.Block, t.Anomalous
		}
		_, err := d.ExecContext(ctx, `
			INSERT INTO trades(pool, trade_id, ts, block_number, tx_hash, wallet, side, volume_usd, price_usd, base_amount, anomalous)
			SELECT $1, t.id, to_timestamp(t.ts), t.block, t.tx, t.wallet, t.side, t.vol, t.price, t.amt, t.anom
			FROM unnest($2::text[], $3::float8[], $4::bigint[], $5::text[], $6::text[], $7::text[], $8::float8[], $9::float8[], $10::float8[], $11::bool[])
			     AS t(id, ts, block, tx, wallet, side, vol, price, amt, anom)
			ON CONFLICT (pool, trade_id) DO UPDATE SET anomalous = EXCLUDED.anomalous`,
			pool, pq.Array(id), pq.Array(when), pq.Array(block), pq.Array(tx), pq.Array(wallet), pq.Array(side),
			pq.Array(vol), pq.Array(price), pq.Array(amt), pq.Array(anom))
		return err
	})
}

// LiquidityEvent is a stored liquidity add/remove.
type LiquidityEvent struct {
	ID        string
	TS        time.Time
	Block     int64
	TxHash    string
	Wallet    string
	Kind      string
	VolumeUSD float64
	Raw       json.RawMessage
}

// UpsertLiquidityEvents bulk-inserts liquidity events for a pool.
func (d *DB) UpsertLiquidityEvents(ctx context.Context, pool string, es []LiquidityEvent) error {
	return chunk(len(es), 2000, func(lo, hi int) error {
		n := hi - lo
		id, tx, wallet, kind, raw := make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n)
		when, vol := make([]float64, n), make([]float64, n)
		block := make([]int64, n)
		for i, e := range es[lo:hi] {
			id[i], tx[i], wallet[i], kind[i], raw[i] = e.ID, e.TxHash, e.Wallet, e.Kind, string(e.Raw)
			when[i], vol[i], block[i] = float64(e.TS.UnixNano())/1e9, e.VolumeUSD, e.Block
		}
		_, err := d.ExecContext(ctx, `
			INSERT INTO liquidity_events(pool, event_id, ts, block_number, tx_hash, wallet, kind, volume_usd, raw)
			SELECT $1, t.id, to_timestamp(t.ts), t.block, t.tx, t.wallet, t.kind, t.vol, t.raw::jsonb
			FROM unnest($2::text[], $3::float8[], $4::bigint[], $5::text[], $6::text[], $7::text[], $8::float8[], $9::text[])
			     AS t(id, ts, block, tx, wallet, kind, vol, raw)
			ON CONFLICT (pool, event_id) DO NOTHING`,
			pool, pq.Array(id), pq.Array(when), pq.Array(block), pq.Array(tx), pq.Array(wallet), pq.Array(kind), pq.Array(vol), pq.Array(raw))
		return err
	})
}

// ---- snapshots and benchmark ---------------------------------------------------------------

// PoolSnapshot is a point-in-time pool state.
type PoolSnapshot struct {
	Pool                                     string
	TS                                       time.Time
	PriceUSD, ReserveUSD, FDVUSD, Vol24hUSD  sql.NullFloat64
	Buys24h, Sells24h, Buyers24h, Sellers24h int
}

// InsertPoolSnapshots stores snapshots; a second snapshot with the same pool and timestamp is ignored.
func (d *DB) InsertPoolSnapshots(ctx context.Context, ss []PoolSnapshot) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	st, err := tx.PrepareContext(ctx, `
		INSERT INTO pool_snapshots(pool, ts, price_usd, reserve_usd, fdv_usd, vol_24h_usd, buys_24h, sells_24h, buyers_24h, sellers_24h)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) ON CONFLICT DO NOTHING`)
	if err != nil {
		return err
	}
	defer st.Close()
	for _, s := range ss {
		if _, err := st.ExecContext(ctx, s.Pool, s.TS, s.PriceUSD, s.ReserveUSD, s.FDVUSD, s.Vol24hUSD, s.Buys24h, s.Sells24h, s.Buyers24h, s.Sellers24h); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LatestPoolSnapshot returns the newest snapshot for a pool, or ErrNotFound.
func (d *DB) LatestPoolSnapshot(ctx context.Context, pool string) (*PoolSnapshot, error) {
	var s PoolSnapshot
	err := d.QueryRowContext(ctx, `SELECT pool, ts, price_usd, reserve_usd, fdv_usd, vol_24h_usd, buys_24h, sells_24h, buyers_24h, sellers_24h
		FROM pool_snapshots WHERE pool=$1 ORDER BY ts DESC LIMIT 1`, pool).
		Scan(&s.Pool, &s.TS, &s.PriceUSD, &s.ReserveUSD, &s.FDVUSD, &s.Vol24hUSD, &s.Buys24h, &s.Sells24h, &s.Buyers24h, &s.Sellers24h)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &s, err
}

// TokenSnapshot is token info plus holder data at a moment in time.
type TokenSnapshot struct {
	Mint         string
	TS           time.Time
	HoldersCount sql.NullInt64
	Top10Pct     sql.NullFloat64
	Info         json.RawMessage
	TopHolders   json.RawMessage
	HoldersChart json.RawMessage
}

// InsertTokenSnapshot stores a token snapshot.
func (d *DB) InsertTokenSnapshot(ctx context.Context, s TokenSnapshot) error {
	_, err := d.ExecContext(ctx, `
		INSERT INTO token_snapshots(mint, ts, holders_count, top10_pct, info, top_holders, holders_chart)
		VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING`,
		s.Mint, s.TS, s.HoldersCount, s.Top10Pct, nullJSON(s.Info), nullJSON(s.TopHolders), nullJSON(s.HoldersChart))
	return err
}

func nullJSON(b json.RawMessage) any {
	if len(b) == 0 {
		return nil
	}
	return string(b)
}

// LatestTokenSnapshotTime returns when a token was last snapshotted.
func (d *DB) LatestTokenSnapshotTime(ctx context.Context, mint string) (time.Time, bool, error) {
	var t sql.NullTime
	if err := d.QueryRowContext(ctx, `SELECT max(ts) FROM token_snapshots WHERE mint=$1`, mint).Scan(&t); err != nil {
		return time.Time{}, false, err
	}
	return t.Time, t.Valid, nil
}

// UpsertBenchmark stores benchmark prices for a symbol (e.g. SOL).
func (d *DB) UpsertBenchmark(ctx context.Context, symbol string, ts []time.Time, price []float64) error {
	return chunk(len(ts), 5000, func(lo, hi int) error {
		n := hi - lo
		secs := make([]float64, n)
		for i := range secs {
			secs[i] = float64(ts[lo+i].Unix())
		}
		_, err := d.ExecContext(ctx, `
			INSERT INTO benchmark_prices(symbol, ts, price)
			SELECT $1, to_timestamp(t.ts), t.p FROM unnest($2::float8[], $3::float8[]) AS t(ts,p)
			ON CONFLICT (symbol, ts) DO UPDATE SET price=EXCLUDED.price`,
			symbol, pq.Array(secs), pq.Array(price[lo:hi]))
		return err
	})
}

// ---- ingest runs ---------------------------------------------------------------------------

// StartIngestRun records the start of a window ingest and returns its id.
func (d *DB) StartIngestRun(ctx context.Context, pool string, from, to time.Time) (int64, error) {
	var id int64
	err := d.QueryRowContext(ctx, `INSERT INTO ingest_runs(pool, window_from, window_to) VALUES($1,$2,$3) RETURNING id`, pool, from, to).Scan(&id)
	return id, err
}

// FinishIngestRun stores the coverage report and any fatal error.
func (d *DB) FinishIngestRun(ctx context.Context, id int64, coverage json.RawMessage, runErr string) error {
	_, err := d.ExecContext(ctx, `UPDATE ingest_runs SET finished_at=now(), coverage=$2, error=NULLIF($3,'') WHERE id=$1`, id, nullJSON(coverage), runErr)
	return err
}
