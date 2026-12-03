package detect

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/tobibamidele/blackbox/internal/store"
)

// detectLiquidity runs up to three independent liquidity checks, each labelled by how it knows:
//
//	liquidity_removal               measured: add/remove events (PumpSwap, Meteora DAMM v2 only)
//	reserve_drop                    measured: our own pool snapshots of reserve_in_usd
//	liquidity_proxy_deterioration   proxy:    price impact per dollar traded (Amihud) from hourly candles
//
// CoinGecko exposes only the current reserve, so reserve history exists only for periods we watched.
func detectLiquidity(ev Evidence) ([]Finding, []Skipped) {
	var fs []Finding
	var sk []Skipped
	if f, s := liquidityEvents(ev); f != nil {
		fs = append(fs, *f)
	} else if s != nil {
		sk = append(sk, *s)
	}
	if f, s := reserveDrop(ev); f != nil {
		fs = append(fs, *f)
	} else if s != nil {
		sk = append(sk, *s)
	}
	if f, s := liquidityProxy(ev); f != nil {
		fs = append(fs, *f)
	} else if s != nil {
		sk = append(sk, *s)
	}
	return fs, sk
}

func liquidityEvents(ev Evidence) (*Finding, *Skipped) {
	switch st := ev.Sources["liquidity_events"]; st {
	case "unsupported":
		return nil, &Skipped{KindLiqRemoval, fmt.Sprintf("CoinGecko does not provide liquidity events for this pool's DEX (%q)", ev.Pool.Dex)}
	case "failed":
		return nil, &Skipped{KindLiqRemoval, "liquidity events could not be fetched"}
	}
	var adds, removes []store.LiquidityEvent
	var baselineAdded float64
	for _, e := range ev.LiqEvents {
		inWindow := !e.TS.Before(ev.From) && !e.TS.After(ev.To)
		switch {
		case inWindow && e.Kind == "remove":
			removes = append(removes, e)
		case inWindow && e.Kind == "add":
			adds = append(adds, e)
		case e.TS.Before(ev.From) && e.Kind == "add":
			baselineAdded += e.VolumeUSD
		}
	}
	if len(removes) == 0 {
		return nil, &Skipped{KindLiqRemoval, "no liquidity removals recorded in the window"}
	}

	// Largest amount removed inside any 15 minute span.
	sort.Slice(removes, func(i, j int) bool { return removes[i].TS.Before(removes[j].TS) })
	bestLo, bestHi, best, run, lo := 0, 0, 0.0, 0.0, 0
	for hi := range removes {
		run += removes[hi].VolumeUSD
		for removes[hi].TS.Sub(removes[lo].TS) > 15*time.Minute {
			run -= removes[lo].VolumeUSD
			lo++
		}
		if run > best {
			best, bestLo, bestHi = run, lo, hi
		}
	}
	span := removes[bestLo : bestHi+1]
	start, end := span[0].TS, span[len(span)-1].TS
	wallets := map[string]bool{}
	var obs []string
	largest := 0.0
	for _, e := range span {
		wallets[e.Wallet] = true
		largest = math.Max(largest, e.VolumeUSD)
		if len(obs) < 10 {
			obs = append(obs, liqRef(e.ID))
		}
	}
	var addedInWindow float64
	for _, e := range adds {
		addedInWindow += e.VolumeUSD
	}

	// Reserve reference: the last snapshot at or before the burst, else the earliest we hold.
	reserve, haveReserve := 0.0, false
	for _, s := range ev.PoolSnaps {
		if s.ReserveUSD.Valid && (!haveReserve || !s.TS.After(start)) {
			reserve, haveReserve = s.ReserveUSD.Float64, true
		}
	}
	share := 0.0
	flagged := false
	switch {
	case haveReserve && reserve > 0:
		// A snapshot taken after the burst understates the reserve at the time, so the share is an upper bound
		// of removed/(reserve after) and is reported with its basis.
		share = best / (reserve + best)
		flagged = best >= 1000 && share >= 0.2
	case baselineAdded > 0:
		share = best / baselineAdded
		flagged = best >= 1000 && share >= 0.5
	}
	if !flagged {
		return nil, &Skipped{KindLiqRemoval, fmt.Sprintf("largest 15-minute removal was %s, below the thresholds for a liquidity cliff", usd(best))}
	}
	basis := "prior-week liquidity added"
	if haveReserve && reserve > 0 {
		basis = "reserve at the time of our nearest snapshot"
	}
	f := finding(KindLiqRemoval, start, end, share, true,
		fmt.Sprintf("%s of liquidity was removed within %s by %d wallet(s), about %s of the pool relative to %s.",
			usd(best), dur(end.Sub(start)), len(wallets), pct(share), basis),
		map[string]any{
			"removed_usd": round(best), "removals": len(span), "wallets": len(wallets), "largest_removal_usd": round(largest),
			"added_in_window_usd": round(addedInWindow), "net_flow_usd": round(addedInWindow - best), "share": round(share), "share_basis": basis,
			"reserve_ref_usd": round(reserve), "baseline_added_usd": round(baselineAdded),
		}, obs)
	return &f, nil
}

func reserveDrop(ev Evidence) (*Finding, *Skipped) {
	var snaps []store.PoolSnapshot
	for _, s := range ev.PoolSnaps {
		if s.ReserveUSD.Valid && !s.TS.Before(ev.From.Add(-time.Hour)) && !s.TS.After(ev.To) {
			snaps = append(snaps, s)
		}
	}
	if len(snaps) < 2 {
		r := "fewer than 2 pool snapshots in the window"
		if len(ev.PoolSnaps) > 0 {
			r += fmt.Sprintf(" (our earliest snapshot is %s)", ev.PoolSnaps[0].TS.Format(time.RFC3339))
		} else {
			r += " (this pool was not being watched; measured reserve history starts when tracking starts)"
		}
		return nil, &Skipped{KindReserveDrop, r}
	}
	peakI, troughI, peakV, bestDrop, bestPeakI := 0, 0, snaps[0].ReserveUSD.Float64, 0.0, 0
	for i, s := range snaps {
		v := s.ReserveUSD.Float64
		if v > peakV {
			peakV, peakI = v, i
		}
		if peakV > 0 && (peakV-v)/peakV > bestDrop {
			bestDrop, troughI, bestPeakI = (peakV-v)/peakV, i, peakI
		}
	}
	if bestDrop < 0.3 {
		return nil, &Skipped{KindReserveDrop, fmt.Sprintf("largest reserve decline across %d snapshots was %s (threshold 30%%)", len(snaps), pct(bestDrop))}
	}
	pk, tr := snaps[bestPeakI], snaps[troughI]
	f := finding(KindReserveDrop, pk.TS, tr.TS, bestDrop, true,
		fmt.Sprintf("Pool reserve fell %s, from %s to %s, between our snapshots over %s.", pct(bestDrop), usd(pk.ReserveUSD.Float64), usd(tr.ReserveUSD.Float64), dur(tr.TS.Sub(pk.TS))),
		map[string]any{"peak_reserve_usd": round(pk.ReserveUSD.Float64), "trough_reserve_usd": round(tr.ReserveUSD.Float64), "decline_pct": round(bestDrop * 100), "snapshots": len(snaps)},
		[]string{poolSnapRef(pk.TS), poolSnapRef(tr.TS)})
	return &f, nil
}

// liquidityProxy compares price impact per dollar traded in the window with the pool's prior week.
// A rise means each dollar moved price more than usual, which is what thinner liquidity looks like,
// but it can also reflect volatility, so it is always reported as a proxy.
func liquidityProxy(ev Evidence) (*Finding, *Skipped) {
	impact := func(c store.Candle) (float64, bool) {
		if c.V <= 0 || c.O <= 0 {
			return 0, false
		}
		return (c.H - c.L) / c.O / c.V, true
	}
	var base, win []float64
	var winC []store.Candle
	for _, c := range ev.Hourly {
		v, ok := impact(c)
		if !ok {
			continue
		}
		switch {
		case c.TS.Before(ev.From.Truncate(time.Hour)):
			base = append(base, v)
		case !c.TS.Before(ev.From.Truncate(time.Hour)) && c.TS.Before(ev.To):
			win = append(win, v)
			winC = append(winC, c)
		}
	}
	if len(base) < 24 || len(win) < 2 {
		return nil, &Skipped{KindLiqProxy, fmt.Sprintf("needs 24 baseline and 2 window hourly candles with volume (have %d and %d)", len(base), len(win))}
	}
	bm := median(base)
	if bm <= 0 {
		return nil, &Skipped{KindLiqProxy, "baseline price impact is zero"}
	}
	ratio := median(win) / bm
	if ratio < 5 {
		return nil, &Skipped{KindLiqProxy, fmt.Sprintf("price impact per dollar was %.1fx its prior-week median (threshold 5x)", ratio)}
	}
	var obs []string
	first, last := time.Time{}, time.Time{}
	for i, c := range winC {
		if win[i] >= 5*bm {
			if first.IsZero() {
				first = c.TS
			}
			last = c.TS.Add(time.Hour)
			if len(obs) < 8 {
				obs = append(obs, candleRef("h1", c.TS))
			}
		}
	}
	f := finding(KindLiqProxy, first, last, math.Log10(ratio)/2, false,
		fmt.Sprintf("Price moved %.1fx more per dollar traded than in the pool's prior week (median of hourly candles). This is a proxy for thinner liquidity, not a measured reserve.", ratio),
		map[string]any{"impact_ratio": round(ratio), "baseline_hours": len(base), "window_hours": len(win)}, obs)
	return &f, nil
}
