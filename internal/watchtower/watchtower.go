// Package watchtower records our own history of tracked pools. CoinGecko exposes only the
// current reserve of a pool, so measured liquidity history exists only for periods we watched.
// The watchtower is therefore started on day one and every investigated pool joins it.
package watchtower

import (
	"context"
	"log/slog"
	"time"

	"github.com/tobibamidele/blackbox/internal/cg"
	"github.com/tobibamidele/blackbox/internal/ingest"
	"github.com/tobibamidele/blackbox/internal/store"
)

// Watchtower snapshots tracked pools and tokens on a schedule.
type Watchtower struct {
	CG         *cg.Client
	DB         *store.DB
	Ingest     *ingest.Service
	Network    string
	Every      time.Duration // pool snapshot interval
	TokenEvery time.Duration // token info/holder snapshot interval
	Log        *slog.Logger
}

// Run ticks until ctx ends. The first tick happens immediately.
func (w *Watchtower) Run(ctx context.Context) {
	t := time.NewTicker(w.Every)
	defer t.Stop()
	for {
		if err := w.Tick(ctx); err != nil && ctx.Err() == nil {
			w.Log.Error("watchtower tick", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick snapshots every tracked pool (50 per API call) and any token whose last snapshot is stale.
func (w *Watchtower) Tick(ctx context.Context) error {
	pools, err := w.DB.TrackedPools(ctx)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Truncate(time.Second)
	seenToken := map[string]bool{}
	var tokens []string
	addrs := make([]string, 0, len(pools))
	for _, p := range pools {
		addrs = append(addrs, p.Address)
		if !seenToken[p.TokenMint] {
			seenToken[p.TokenMint] = true
			tokens = append(tokens, p.TokenMint)
		}
	}
	for lo := 0; lo < len(addrs); lo += 50 {
		hi := min(lo+50, len(addrs))
		infos, err := w.CG.Pools(ctx, w.Network, addrs[lo:hi])
		if err != nil {
			return err
		}
		snaps := make([]store.PoolSnapshot, 0, len(infos))
		for _, i := range infos {
			snaps = append(snaps, store.PoolSnapshot{
				Pool: i.Address, TS: now,
				PriceUSD: i.PriceUSD.Null(), ReserveUSD: i.ReserveUSD.Null(), FDVUSD: i.FDVUSD.Null(), Vol24hUSD: i.Vol24h.Null(),
				Buys24h: i.Buys24h, Sells24h: i.Sells24h, Buyers24h: i.Buyers24h, Sellers24h: i.Sellers24h,
			})
		}
		if err := w.DB.InsertPoolSnapshots(ctx, snaps); err != nil {
			return err
		}
	}
	w.Log.Info("pool snapshots", "pools", len(addrs))

	for _, mint := range tokens {
		last, ok, err := w.DB.LatestTokenSnapshotTime(ctx, mint)
		if err != nil {
			return err
		}
		if ok && now.Sub(last) < w.TokenEvery {
			continue
		}
		if err := w.Ingest.SnapshotToken(ctx, mint); err != nil {
			// One token failing (for example a 404) must not stop snapshots for the others.
			w.Log.Warn("token snapshot failed", "mint", mint, "err", err)
		}
	}
	return nil
}
