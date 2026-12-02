// Package ingest pulls market data for a pool from CoinGecko into Postgres.
//
// Window ingests run several independent sources (candles, trades, liquidity events, token
// info and holders, SOL benchmark). Only fetching the pool itself is fatal; every other source
// records its outcome in a Coverage report, so a later report can say exactly which evidence
// existed instead of silently working with partial data.
package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/tobibamidele/blackbox/internal/cg"
	"github.com/tobibamidele/blackbox/internal/store"
	"github.com/tobibamidele/blackbox/internal/tf"
)

// BaselineSpan is how much history before a window we load so detectors can compute baselines.
const BaselineSpan = 7 * 24 * time.Hour

// maxWindowCandles bounds the candles fetched for the window itself (about four API pages).
const maxWindowCandles = 4000

// Source statuses recorded in Coverage.
const (
	StatusOK          = "ok"
	StatusEmpty       = "empty"       // the call worked but returned nothing for this window
	StatusUnsupported = "unsupported" // CoinGecko does not offer this data for this pool/DEX
	StatusFailed      = "failed"
)

// SourceCoverage describes what one data source returned.
type SourceCoverage struct {
	Status string `json:"status"`
	Count  int    `json:"count"`
	Detail string `json:"detail,omitempty"`
}

// Coverage is the machine readable account of a window ingest.
type Coverage struct {
	Pool     string                    `json:"pool"`
	From     time.Time                 `json:"from"`
	To       time.Time                 `json:"to"`
	WindowTF string                    `json:"window_tf"`
	Sources  map[string]SourceCoverage `json:"sources"`
}

// Service ingests data for one network.
type Service struct {
	CG      *cg.Client
	DB      *store.DB
	Network string
	Log     *slog.Logger
}

// EnsurePool returns the stored pool, fetching and storing it from CoinGecko if we have not seen it.
func (s *Service) EnsurePool(ctx context.Context, addr string) (*store.Pool, error) {
	if p, err := s.DB.GetPool(ctx, addr); err == nil {
		return p, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	return s.RefreshPool(ctx, addr)
}

// RefreshPool fetches pool and base token metadata from CoinGecko and stores them.
func (s *Service) RefreshPool(ctx context.Context, addr string) (*store.Pool, error) {
	info, err := s.CG.Pool(ctx, s.Network, addr)
	if err != nil {
		return nil, fmt.Errorf("fetch pool %s: %w", addr, err)
	}
	if err := s.StorePoolInfo(ctx, *info); err != nil {
		return nil, err
	}
	return s.DB.GetPool(ctx, addr)
}

// StorePoolInfo upserts the token and pool described by a CoinGecko pool object.
func (s *Service) StorePoolInfo(ctx context.Context, p cg.PoolInfo) error {
	if p.Address == "" || p.BaseMint == "" {
		return fmt.Errorf("pool %q has no base token", p.Address)
	}
	var created *time.Time
	if !p.CreatedAt.IsZero() {
		created = &p.CreatedAt
	}
	return s.DB.UpsertTokenPool(ctx,
		store.Token{Mint: p.BaseMint, Symbol: p.BaseSymbol, Name: p.BaseName, Decimals: p.BaseDec},
		store.Pool{Address: p.Address, Network: s.Network, TokenMint: p.BaseMint, QuoteMint: p.QuoteMint, Dex: p.Dex, Name: p.Name, CreatedAt: created})
}

// Candles fetches and stores candles of one timeframe over [from, to], recording coverage.
// Ranges ending within two candle widths of now are recorded as covered only up to that point,
// because the newest candle is still forming and must be refetched next time.
func (s *Service) Candles(ctx context.Context, pool string, t tf.TF, from, to time.Time) (int, error) {
	cs, err := s.CG.OHLCVRange(ctx, s.Network, pool, t.Timeframe, t.Aggregate, from, to)
	if err != nil {
		return 0, err
	}
	rows := make([]store.Candle, len(cs))
	for i, c := range cs {
		rows[i] = store.Candle{TS: c.TS, O: c.O, H: c.H, L: c.L, C: c.C, V: c.V}
	}
	if err := s.DB.UpsertCandles(ctx, pool, t.Name, rows); err != nil {
		return 0, err
	}
	covTo := to
	if limit := time.Now().Add(-2 * t.Step); covTo.After(limit) {
		covTo = limit
	}
	if covTo.After(from) {
		if err := s.DB.RecordCandleCoverage(ctx, pool, t.Name, from, covTo); err != nil {
			return 0, err
		}
	}
	return len(rows), nil
}

// Window ingests everything needed to investigate [from, to] on a pool and marks the pool tracked
// so the watchtower starts building its liquidity history from now on.
func (s *Service) Window(ctx context.Context, addr string, from, to time.Time) (*Coverage, error) {
	if !to.After(from) {
		return nil, fmt.Errorf("window end %s is not after start %s", to, from)
	}
	runID, err := s.DB.StartIngestRun(ctx, addr, from, to)
	if err != nil {
		return nil, err
	}
	cov, runErr := s.window(ctx, addr, from, to)
	var raw json.RawMessage
	if cov != nil {
		raw, _ = json.Marshal(cov)
	}
	msg := ""
	if runErr != nil {
		msg = runErr.Error()
	}
	if err := s.DB.FinishIngestRun(ctx, runID, raw, msg); err != nil {
		s.Log.Error("record ingest run", "err", err)
	}
	return cov, runErr
}

func (s *Service) window(ctx context.Context, addr string, from, to time.Time) (*Coverage, error) {
	pool, err := s.RefreshPool(ctx, addr)
	if err != nil {
		return nil, err
	}
	if err := s.DB.SetTracked(ctx, addr, true); err != nil {
		return nil, err
	}
	wtf := tf.Pick(to.Sub(from), maxWindowCandles)
	cov := &Coverage{Pool: addr, From: from, To: to, WindowTF: wtf.Name, Sources: map[string]SourceCoverage{}}
	record := func(name string, n int, err error) {
		sc := SourceCoverage{Status: StatusOK, Count: n}
		var ae *cg.APIError
		switch {
		case errors.As(err, &ae) && ae.Status == 400:
			sc.Status, sc.Detail = StatusUnsupported, ae.Body
		case err != nil:
			sc.Status, sc.Detail = StatusFailed, err.Error()
		case n == 0:
			sc.Status = StatusEmpty
		}
		cov.Sources[name] = sc
		s.Log.Info("ingest source", "pool", addr, "source", name, "status", sc.Status, "count", n)
	}

	// Window candles at the finest affordable resolution, plus hourly context for baselines.
	n, err := s.Candles(ctx, addr, wtf, from, to)
	record("candles_window", n, err)
	hourly, _ := tf.Parse("h1")
	n, err = s.Candles(ctx, addr, hourly, from.Add(-BaselineSpan), to)
	record("candles_baseline", n, err)

	// Swaps with wallet addresses, used for sell-pressure and seller-concentration detectors.
	n = 0
	err = s.CG.TradesRange(ctx, s.Network, addr, from, to, func(page []cg.Trade) error {
		rows := make([]store.Trade, len(page))
		for i, t := range page {
			rows[i] = store.Trade{ID: t.ID, TS: t.TS, Block: t.Block, TxHash: t.TxHash, Wallet: t.Wallet, Side: t.Side,
				VolumeUSD: t.VolumeUSD, PriceUSD: t.PriceUSD, BaseAmount: t.BaseAmount, Anomalous: t.Anomalous}
		}
		n += len(rows)
		return s.DB.UpsertTrades(ctx, addr, rows)
	})
	record("trades", n, err)

	// Liquidity events cover only some DEXes; "unsupported" is an expected, recorded outcome.
	n = 0
	err = s.CG.LiquidityEvents(ctx, s.Network, addr, from.Add(-BaselineSpan), func(page []cg.LiquidityEvent) error {
		rows := make([]store.LiquidityEvent, len(page))
		for i, e := range page {
			rows[i] = store.LiquidityEvent{ID: e.ID, TS: e.TS, Block: e.Block, TxHash: e.TxHash, Wallet: e.Wallet, Kind: e.Kind, VolumeUSD: e.VolumeUSD, Raw: e.Raw}
		}
		n += len(rows)
		return s.DB.UpsertLiquidityEvents(ctx, addr, rows)
	})
	record("liquidity_events", n, err)

	// Current token state. Holder concentration over time only exists from our own snapshots.
	err = s.SnapshotToken(ctx, pool.TokenMint)
	record("token_snapshot", boolToInt(err == nil), err)

	// SOL benchmark for market-relative returns.
	prices, err := s.CG.SolPrices(ctx, from.Add(-BaselineSpan), to)
	if err == nil {
		ts, ps := make([]time.Time, len(prices)), make([]float64, len(prices))
		for i, p := range prices {
			ts[i], ps[i] = p.TS, p.Price
		}
		err = s.DB.UpsertBenchmark(ctx, "SOL", ts, ps)
	}
	record("benchmark_sol", len(prices), err)

	if ctx.Err() != nil {
		return cov, ctx.Err()
	}
	return cov, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// SnapshotToken stores token info, top holders and the holder-count chart for a token right now.
// Info is required; the holder pieces are optional because they depend on plan and network, and a
// snapshot with only info is still useful.
func (s *Service) SnapshotToken(ctx context.Context, mint string) error {
	info, err := s.CG.TokenInfo(ctx, s.Network, mint)
	if err != nil {
		return fmt.Errorf("token info: %w", err)
	}
	snap := store.TokenSnapshot{Mint: mint, TS: time.Now().UTC().Truncate(time.Second), Info: info.Raw}
	if info.HoldersCount > 0 {
		snap.HoldersCount.Int64, snap.HoldersCount.Valid = info.HoldersCount, true
	}
	snap.Top10Pct = info.Top10Pct.Null()
	if _, raw, err := s.CG.TopHolders(ctx, s.Network, mint); err != nil {
		s.Log.Warn("top holders unavailable", "mint", mint, "err", err)
	} else {
		snap.TopHolders = raw
	}
	if raw, err := s.CG.HoldersChart(ctx, s.Network, mint, "max"); err != nil {
		s.Log.Warn("holders chart unavailable", "mint", mint, "err", err)
	} else {
		snap.HoldersChart = raw
	}
	return s.DB.InsertTokenSnapshot(ctx, snap)
}
