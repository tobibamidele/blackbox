package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Trades returns stored swaps in [from, to] oldest first, including anomalous ones (flagged).
func (d *DB) Trades(ctx context.Context, pool string, from, to time.Time) ([]Trade, error) {
	rows, err := d.QueryContext(ctx, `SELECT trade_id, ts, COALESCE(block_number,0), COALESCE(tx_hash,''), COALESCE(wallet,''), side, volume_usd, price_usd, base_amount, anomalous
		FROM trades WHERE pool=$1 AND ts BETWEEN $2 AND $3 ORDER BY ts, trade_id`, pool, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Trade
	for rows.Next() {
		var t Trade
		if err := rows.Scan(&t.ID, &t.TS, &t.Block, &t.TxHash, &t.Wallet, &t.Side, &t.VolumeUSD, &t.PriceUSD, &t.BaseAmount, &t.Anomalous); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// LiquidityEvents returns stored liquidity events in [from, to] oldest first.
func (d *DB) LiquidityEvents(ctx context.Context, pool string, from, to time.Time) ([]LiquidityEvent, error) {
	rows, err := d.QueryContext(ctx, `SELECT event_id, ts, COALESCE(block_number,0), COALESCE(tx_hash,''), COALESCE(wallet,''), kind, volume_usd, raw
		FROM liquidity_events WHERE pool=$1 AND ts BETWEEN $2 AND $3 ORDER BY ts, event_id`, pool, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LiquidityEvent
	for rows.Next() {
		var e LiquidityEvent
		var raw []byte
		if err := rows.Scan(&e.ID, &e.TS, &e.Block, &e.TxHash, &e.Wallet, &e.Kind, &e.VolumeUSD, &raw); err != nil {
			return nil, err
		}
		e.Raw = raw
		out = append(out, e)
	}
	return out, rows.Err()
}

// PoolSnapshots returns our snapshots of a pool in [from, to] oldest first.
func (d *DB) PoolSnapshots(ctx context.Context, pool string, from, to time.Time) ([]PoolSnapshot, error) {
	rows, err := d.QueryContext(ctx, `SELECT pool, ts, price_usd, reserve_usd, fdv_usd, vol_24h_usd, COALESCE(buys_24h,0), COALESCE(sells_24h,0), COALESCE(buyers_24h,0), COALESCE(sellers_24h,0)
		FROM pool_snapshots WHERE pool=$1 AND ts BETWEEN $2 AND $3 ORDER BY ts`, pool, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PoolSnapshot
	for rows.Next() {
		var s PoolSnapshot
		if err := rows.Scan(&s.Pool, &s.TS, &s.PriceUSD, &s.ReserveUSD, &s.FDVUSD, &s.Vol24hUSD, &s.Buys24h, &s.Sells24h, &s.Buyers24h, &s.Sellers24h); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// TokenSnapshots returns token snapshots in [from, to] oldest first.
func (d *DB) TokenSnapshots(ctx context.Context, mint string, from, to time.Time) ([]TokenSnapshot, error) {
	rows, err := d.QueryContext(ctx, `SELECT mint, ts, holders_count, top10_pct, info, top_holders, holders_chart
		FROM token_snapshots WHERE mint=$1 AND ts BETWEEN $2 AND $3 ORDER BY ts`, mint, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TokenSnapshot
	for rows.Next() {
		var s TokenSnapshot
		var info, th, hc []byte
		if err := rows.Scan(&s.Mint, &s.TS, &s.HoldersCount, &s.Top10Pct, &info, &th, &hc); err != nil {
			return nil, err
		}
		s.Info, s.TopHolders, s.HoldersChart = info, th, hc
		out = append(out, s)
	}
	return out, rows.Err()
}

// BenchPoint is a benchmark price.
type BenchPoint struct {
	TS    time.Time
	Price float64
}

// Benchmark returns benchmark prices in [from, to] oldest first.
func (d *DB) Benchmark(ctx context.Context, symbol string, from, to time.Time) ([]BenchPoint, error) {
	rows, err := d.QueryContext(ctx, `SELECT ts, price FROM benchmark_prices WHERE symbol=$1 AND ts BETWEEN $2 AND $3 ORDER BY ts`, symbol, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BenchPoint
	for rows.Next() {
		var p BenchPoint
		if err := rows.Scan(&p.TS, &p.Price); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// LatestCoverage returns the coverage of the most recent finished ingest run for exactly this window.
func (d *DB) LatestCoverage(ctx context.Context, pool string, from, to time.Time) (json.RawMessage, error) {
	var raw []byte
	err := d.QueryRowContext(ctx, `SELECT coverage FROM ingest_runs WHERE pool=$1 AND window_from=$2 AND window_to=$3 AND coverage IS NOT NULL ORDER BY id DESC LIMIT 1`, pool, from, to).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return raw, err
}
