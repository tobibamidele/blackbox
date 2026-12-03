// Package corpus builds the lookalike corpus: it scans many Solana pools' hourly history for crashes and stores each one
// as a feature event with what happened afterwards. Builds are resumable (pools scanned recently are skipped) and cheap:
// one hourly OHLCV call per pool covers 30 days.
package corpus

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/tobibamidele/blackbox/internal/cg"
	"github.com/tobibamidele/blackbox/internal/detect"
	"github.com/tobibamidele/blackbox/internal/ingest"
	"github.com/tobibamidele/blackbox/internal/lookalike"
	"github.com/tobibamidele/blackbox/internal/store"
	"github.com/tobibamidele/blackbox/internal/tf"
)

// Thresholds for what counts as a corpus event.
const (
	MinDepth      = 0.30 // a fall of at least 30%...
	MaxDuration   = 12   // ...from peak to trough within 12 hours
	HistoryDays   = 30
	RescanAfter   = 12 * time.Hour
	maxPoolsPages = 10
)

// Builder scans pools into events.
type Builder struct {
	CG      *cg.Client
	DB      *store.DB
	Ingest  *ingest.Service
	Network string
	Log     *slog.Logger
}

// Stats summarises a build.
type Stats struct {
	PoolsSeen, PoolsScanned, PoolsSkipped, Events, Failures int
}

// discover collects up to target distinct pools from trending, new and top-volume listings.
func (b *Builder) discover(ctx context.Context, target int) ([]cg.PoolInfo, error) {
	seen := map[string]bool{}
	var out []cg.PoolInfo
	add := func(ps []cg.PoolInfo) {
		for _, p := range ps {
			if p.Address != "" && p.BaseMint != "" && !seen[p.Address] && len(out) < target {
				seen[p.Address] = true
				out = append(out, p)
			}
		}
	}
	if ps, err := b.CG.TrendingPools(ctx, b.Network); err != nil {
		b.Log.Warn("corpus: trending pools", "err", err)
	} else {
		add(ps)
	}
	lists := []struct {
		name string
		f    func(context.Context, string, int) ([]cg.PoolInfo, error)
	}{{"top", b.CG.TopPools}, {"new", b.CG.NewPools}}
	for _, l := range lists {
		for page := 1; page <= maxPoolsPages && len(out) < target; page++ {
			ps, err := l.f(ctx, b.Network, page)
			if err != nil {
				b.Log.Warn("corpus: listing failed", "list", l.name, "page", page, "err", err)
				break
			}
			if len(ps) == 0 {
				break
			}
			add(ps)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("corpus: no pools discovered")
	}
	return out, nil
}

// Build scans up to target pools and returns what it found.
func (b *Builder) Build(ctx context.Context, target int) (Stats, error) {
	var st Stats
	pools, err := b.discover(ctx, target)
	if err != nil {
		return st, err
	}
	h1, _ := tf.Parse("h1")
	now := time.Now().UTC().Truncate(time.Hour)
	for _, p := range pools {
		if ctx.Err() != nil {
			return st, ctx.Err()
		}
		st.PoolsSeen++
		if done, err := b.DB.CorpusPoolScannedSince(ctx, p.Address, time.Now().Add(-RescanAfter)); err == nil && done {
			st.PoolsSkipped++
			continue
		}
		n, err := b.scan(ctx, p, h1, now)
		if err != nil {
			st.Failures++
			b.Log.Warn("corpus: scan failed", "pool", p.Address, "err", err)
			continue
		}
		st.PoolsScanned++
		st.Events += n
	}
	b.Log.Info("corpus build finished", "seen", st.PoolsSeen, "scanned", st.PoolsScanned, "skipped", st.PoolsSkipped, "events", st.Events, "failures", st.Failures)
	return st, nil
}

// scan loads a pool's hourly history and stores every qualifying crash.
func (b *Builder) scan(ctx context.Context, p cg.PoolInfo, h1 tf.TF, now time.Time) (int, error) {
	if err := b.Ingest.StorePoolInfo(ctx, p); err != nil {
		return 0, err
	}
	from := now.Add(-HistoryDays * 24 * time.Hour)
	if _, err := b.Ingest.Candles(ctx, p.Address, h1, from, now); err != nil {
		return 0, err
	}
	cs, err := b.DB.Candles(ctx, p.Address, "h1", from, now)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, d := range detect.FindCrashes(cs, MinDepth, MaxDuration*time.Hour) {
		pk, tr := cs[d.PeakIdx].TS, cs[d.TroughIdx].TS
		e, err := lookalike.Extract(cs, pk, tr, d.PeakPrice)
		if err != nil {
			continue // not enough history around this one; not an error for the pool
		}
		e.Pool, e.TokenMint, e.Symbol = p.Address, p.BaseMint, p.BaseSymbol
		if err := b.DB.UpsertEvent(ctx, *e); err != nil {
			return n, err
		}
		n++
	}
	return n, b.DB.MarkCorpusPool(ctx, p.Address, n)
}
