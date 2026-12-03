// Package investigate turns an ingested pool window into findings and a hashable evidence bundle.
package investigate

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/tobibamidele/blackbox/internal/canonjson"
	"github.com/tobibamidele/blackbox/internal/detect"
	"github.com/tobibamidele/blackbox/internal/ingest"
	"github.com/tobibamidele/blackbox/internal/store"
	"github.com/tobibamidele/blackbox/internal/tf"
)

// Obs is one raw row referenced by a finding. ID has the form kind:part[:part], for example
// candle:m5:1764590400, trade:<id>, liq:<id>, psnap:<unix>, tsnap:<unix> or bench:<unix>.
type Obs struct {
	ID   string         `json:"id"`
	Kind string         `json:"kind"`
	Data map[string]any `json:"data"`
}

// Dataset summarises one evidence table inside a bundle. Digest is the SHA-256 of the canonical JSON
// of every row, newline separated, in order: it commits the bundle to the full data without embedding it.
type Dataset struct {
	Count   int    `json:"count"`
	FirstTS int64  `json:"first_ts"`
	LastTS  int64  `json:"last_ts"`
	Digest  string `json:"sha256"`
}

// Loaded is the evidence for an investigation plus its row views.
type Loaded struct {
	Evidence *detect.Evidence
	Coverage ingest.Coverage
	Rows     map[string][]Obs // dataset name -> rows in order
	index    map[string]Obs
}

// Load reads an investigation's evidence from Postgres.
func Load(ctx context.Context, db *store.DB, inv *store.Investigation) (*Loaded, error) {
	pool, err := db.GetPool(ctx, inv.Pool)
	if err != nil {
		return nil, err
	}
	var cov ingest.Coverage
	if len(inv.Coverage) > 0 {
		if err := json.Unmarshal(inv.Coverage, &cov); err != nil {
			return nil, fmt.Errorf("decode coverage: %w", err)
		}
	}
	wtf, ok := tf.Parse(cov.WindowTF)
	if !ok {
		wtf = tf.Pick(inv.To.Sub(inv.From), 4000)
	}
	base := inv.From.Add(-ingest.BaselineSpan)
	ev := &detect.Evidence{Pool: *pool, From: inv.From, To: inv.To, WindowTF: wtf, Sources: map[string]string{}}
	for k, v := range cov.Sources {
		ev.Sources[k] = v.Status
	}
	if ev.Window, err = db.Candles(ctx, inv.Pool, wtf.Name, inv.From, inv.To); err != nil {
		return nil, err
	}
	if ev.Hourly, err = db.Candles(ctx, inv.Pool, "h1", base, inv.To); err != nil {
		return nil, err
	}
	if ev.Trades, err = db.Trades(ctx, inv.Pool, inv.From, inv.To); err != nil {
		return nil, err
	}
	if ev.LiqEvents, err = db.LiquidityEvents(ctx, inv.Pool, base, inv.To); err != nil {
		return nil, err
	}
	if ev.PoolSnaps, err = db.PoolSnapshots(ctx, inv.Pool, base, inv.To); err != nil {
		return nil, err
	}
	if ev.TokenSnaps, err = db.TokenSnapshots(ctx, pool.TokenMint, base, time.Now().Add(time.Minute)); err != nil {
		return nil, err
	}
	if ev.Bench, err = db.Benchmark(ctx, "SOL", base, inv.To); err != nil {
		return nil, err
	}
	l := &Loaded{Evidence: ev, Coverage: cov}
	l.buildRows()
	return l, nil
}

func nullable(v float64, ok bool) any {
	if !ok {
		return nil
	}
	return v
}

func rawJSON(b json.RawMessage) any {
	if len(b) == 0 {
		return nil
	}
	var v any
	if json.Unmarshal(b, &v) != nil {
		return nil
	}
	return v
}

// buildRows converts evidence into stable row views and the reference index.
func (l *Loaded) buildRows() {
	ev := l.Evidence
	l.Rows = map[string][]Obs{}
	l.index = map[string]Obs{}
	add := func(set string, o Obs) {
		l.Rows[set] = append(l.Rows[set], o)
		l.index[o.ID] = o
	}
	candle := func(tfName string, c store.Candle) Obs {
		return Obs{ID: fmt.Sprintf("candle:%s:%d", tfName, c.TS.Unix()), Kind: "candle",
			Data: map[string]any{"tf": tfName, "ts": c.TS.Unix(), "o": c.O, "h": c.H, "l": c.L, "c": c.C, "v": c.V}}
	}
	for _, c := range ev.Window {
		add("candles_window", candle(ev.WindowTF.Name, c))
	}
	for _, c := range ev.Hourly {
		add("candles_hourly", candle("h1", c))
	}
	for _, t := range ev.Trades {
		add("trades", Obs{ID: "trade:" + t.ID, Kind: "trade", Data: map[string]any{
			"id": t.ID, "ts": t.TS.Unix(), "block": t.Block, "tx": t.TxHash, "wallet": t.Wallet, "side": t.Side,
			"volume_usd": t.VolumeUSD, "price_usd": t.PriceUSD, "base_amount": t.BaseAmount, "anomalous": t.Anomalous}})
	}
	for _, e := range ev.LiqEvents {
		add("liquidity_events", Obs{ID: "liq:" + e.ID, Kind: "liquidity_event", Data: map[string]any{
			"id": e.ID, "ts": e.TS.Unix(), "block": e.Block, "tx": e.TxHash, "wallet": e.Wallet, "kind": e.Kind, "volume_usd": e.VolumeUSD, "raw": rawJSON(e.Raw)}})
	}
	for _, s := range ev.PoolSnaps {
		add("pool_snapshots", Obs{ID: fmt.Sprintf("psnap:%d", s.TS.Unix()), Kind: "pool_snapshot", Data: map[string]any{
			"ts": s.TS.Unix(), "price_usd": nullable(s.PriceUSD.Float64, s.PriceUSD.Valid), "reserve_usd": nullable(s.ReserveUSD.Float64, s.ReserveUSD.Valid),
			"fdv_usd": nullable(s.FDVUSD.Float64, s.FDVUSD.Valid), "vol_24h_usd": nullable(s.Vol24hUSD.Float64, s.Vol24hUSD.Valid),
			"buys_24h": s.Buys24h, "sells_24h": s.Sells24h, "buyers_24h": s.Buyers24h, "sellers_24h": s.Sellers24h}})
	}
	for _, s := range ev.TokenSnaps {
		var hc any
		if s.HoldersCount.Valid {
			hc = s.HoldersCount.Int64
		}
		add("token_snapshots", Obs{ID: fmt.Sprintf("tsnap:%d", s.TS.Unix()), Kind: "token_snapshot", Data: map[string]any{
			"ts": s.TS.Unix(), "holders_count": hc, "top10_pct": nullable(s.Top10Pct.Float64, s.Top10Pct.Valid),
			"info": rawJSON(s.Info), "top_holders": rawJSON(s.TopHolders), "holders_chart": rawJSON(s.HoldersChart)}})
	}
	for _, p := range ev.Bench {
		add("benchmark_sol", Obs{ID: fmt.Sprintf("bench:%d", p.TS.Unix()), Kind: "benchmark", Data: map[string]any{"ts": p.TS.Unix(), "symbol": "SOL", "price": p.Price}})
	}
}

// Datasets returns the digest of every evidence table.
func (l *Loaded) Datasets() (map[string]Dataset, error) {
	out := map[string]Dataset{}
	for _, name := range []string{"candles_window", "candles_hourly", "trades", "liquidity_events", "pool_snapshots", "token_snapshots", "benchmark_sol"} {
		rows := l.Rows[name]
		var buf []byte
		for i, r := range rows {
			b, err := canonjson.Marshal(r.Data)
			if err != nil {
				return nil, fmt.Errorf("dataset %s row %s: %w", name, r.ID, err)
			}
			if i > 0 {
				buf = append(buf, '\n')
			}
			buf = append(buf, b...)
		}
		d := Dataset{Count: len(rows)}
		if len(rows) > 0 {
			d.FirstTS, _ = rows[0].Data["ts"].(int64)
			d.LastTS, _ = rows[len(rows)-1].Data["ts"].(int64)
		}
		h := canonjson.Hash(buf)
		d.Digest = fmt.Sprintf("%x", h[:])
		out[name] = d
	}
	return out, nil
}

// Resolve looks up observation references. Unknown references are returned in missing.
func (l *Loaded) Resolve(refs []string) (found []Obs, missing []string) {
	for _, r := range refs {
		if o, ok := l.index[strings.TrimSpace(r)]; ok {
			found = append(found, o)
		} else {
			missing = append(missing, r)
		}
	}
	return found, missing
}
