package detect

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"time"
)

type holderPoint struct {
	TS    time.Time
	Count float64
}

// parseHolderSeries extracts a time series from CoinGecko's holders_chart attributes without
// depending on its exact field names: it finds the longest array of [timestamp, count] pairs.
// Timestamps may be seconds or milliseconds. Returns nil if no such array exists.
func parseHolderSeries(raw json.RawMessage) []holderPoint {
	if len(raw) == 0 {
		return nil
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	var best [][2]float64
	var walk func(any)
	walk = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			for _, e := range t {
				walk(e)
			}
		case []any:
			pairs := make([][2]float64, 0, len(t))
			for _, e := range t {
				p, ok := e.([]any)
				if !ok || len(p) < 2 {
					pairs = nil
					break
				}
				a, ok1 := toNum(p[0])
				b, ok2 := toNum(p[1])
				if !ok1 || !ok2 {
					pairs = nil
					break
				}
				pairs = append(pairs, [2]float64{a, b})
			}
			if len(pairs) > len(best) {
				best = pairs
			}
			for _, e := range t {
				walk(e)
			}
		}
	}
	walk(v)
	var out []holderPoint
	for _, p := range best {
		ts := p[0]
		switch {
		case ts > 1e12:
			ts /= 1000
		case ts < 1e9:
			continue
		}
		out = append(out, holderPoint{time.Unix(int64(ts), 0).UTC(), p[1]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TS.Before(out[j].TS) })
	return out
}

func toNum(x any) (float64, bool) {
	switch t := x.(type) {
	case float64:
		return t, true
	case string:
		var f float64
		if _, err := fmt.Sscanf(t, "%g", &f); err == nil {
			return f, true
		}
	}
	return 0, false
}

// detectHolders has two checks:
//   - holder_drain: decline in holder count inside the window, from CoinGecko's historical chart.
//   - holder_concentration_shift: change in top-10 share between two of OUR token snapshots that
//     bracket the window. CoinGecko has no history of concentration, so this exists only for pools
//     we were already tracking.
func detectHolders(ev Evidence) ([]Finding, []Skipped) {
	var fs []Finding
	var sk []Skipped

	// Holder-count history: use the newest snapshot that carries a chart.
	var chartSnapTS time.Time
	var series []holderPoint
	for i := len(ev.TokenSnaps) - 1; i >= 0; i-- {
		if s := parseHolderSeries(ev.TokenSnaps[i].HoldersChart); len(s) >= 2 {
			series, chartSnapTS = s, ev.TokenSnaps[i].TS
			break
		}
	}
	var in []holderPoint
	for _, p := range series {
		if !p.TS.Before(ev.From.Add(-24*time.Hour)) && !p.TS.After(ev.To) {
			in = append(in, p)
		}
	}
	switch {
	case len(series) == 0:
		sk = append(sk, Skipped{KindHolderDrain, "no holder-count chart was available for this token"})
	case len(in) < 2:
		sk = append(sk, Skipped{KindHolderDrain, "the holder-count chart has fewer than 2 points around the window"})
	default:
		peak, peakI, bestDrop, bestPeak, troughI := in[0].Count, 0, 0.0, 0, 0
		for i, p := range in {
			if p.Count > peak {
				peak, peakI = p.Count, i
			}
			if peak > 0 && (peak-p.Count)/peak > bestDrop {
				bestDrop, troughI, bestPeak = (peak-p.Count)/peak, i, peakI
			}
		}
		if bestDrop >= 0.1 {
			pk, tr := in[bestPeak], in[troughI]
			fs = append(fs, finding(KindHolderDrain, pk.TS, tr.TS, bestDrop*2, true,
				fmt.Sprintf("Holder count fell %s, from %.0f to %.0f, between %s and %s.", pct(bestDrop), pk.Count, tr.Count, pk.TS.Format(time.RFC3339), tr.TS.Format(time.RFC3339)),
				map[string]any{"peak_holders": round(pk.Count), "trough_holders": round(tr.Count), "decline_pct": round(bestDrop * 100), "points": len(in)},
				[]string{tokenSnapRef(chartSnapTS)}))
		} else {
			sk = append(sk, Skipped{KindHolderDrain, fmt.Sprintf("largest holder-count decline was %s (threshold 10%%)", pct(bestDrop))})
		}
	}

	// Concentration: a snapshot at or before the window start and one at or after its end.
	var before, after *int
	for i, s := range ev.TokenSnaps {
		if !s.Top10Pct.Valid {
			continue
		}
		if !s.TS.After(ev.From) {
			j := i
			before = &j
		}
		if after == nil && !s.TS.Before(ev.To) {
			j := i
			after = &j
		}
	}
	if before == nil || after == nil {
		first := "none"
		if len(ev.TokenSnaps) > 0 {
			first = ev.TokenSnaps[0].TS.Format(time.RFC3339)
		}
		sk = append(sk, Skipped{KindConcentration, fmt.Sprintf("needs token snapshots before and after the window; CoinGecko keeps no concentration history and our earliest snapshot is %s", first)})
	} else {
		b, a := ev.TokenSnaps[*before], ev.TokenSnaps[*after]
		delta := a.Top10Pct.Float64 - b.Top10Pct.Float64
		if math.Abs(delta) >= 5 {
			fs = append(fs, finding(KindConcentration, b.TS, a.TS, math.Abs(delta)/30, true,
				fmt.Sprintf("The top 10 holders' share moved from %.1f%% to %.1f%% (%+.1f points) between our snapshots.", b.Top10Pct.Float64, a.Top10Pct.Float64, delta),
				map[string]any{"before_top10_pct": round(b.Top10Pct.Float64), "after_top10_pct": round(a.Top10Pct.Float64), "delta_points": round(delta)},
				[]string{tokenSnapRef(b.TS), tokenSnapRef(a.TS)}))
		} else {
			sk = append(sk, Skipped{KindConcentration, fmt.Sprintf("top-10 share moved %+.1f points (threshold 5)", delta)})
		}
	}
	return fs, sk
}
