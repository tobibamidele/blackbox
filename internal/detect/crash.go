package detect

import (
	"fmt"
	"sort"
	"time"

	"github.com/tobibamidele/blackbox/internal/store"
)

// Drawdown is a peak-to-trough decline between two successive highs.
type Drawdown struct {
	PeakIdx, TroughIdx     int
	PeakPrice, TroughPrice float64
	Depth                  float64 // (peak-trough)/peak
}

// FindDrawdowns returns drawdowns of at least minDepth on candle closes. An episode ends when a new
// high is made, so a slow bleed with partial bounces is one episode, and wicks never define a peak.
func FindDrawdowns(cs []store.Candle, minDepth float64) []Drawdown {
	if len(cs) < 2 {
		return nil
	}
	var out []Drawdown
	peakIdx, troughIdx := 0, 0
	peak, trough := cs[0].C, cs[0].C
	closeEpisode := func() {
		if peak > 0 && (peak-trough)/peak >= minDepth {
			out = append(out, Drawdown{PeakIdx: peakIdx, TroughIdx: troughIdx, PeakPrice: peak, TroughPrice: trough, Depth: (peak - trough) / peak})
		}
	}
	for i := 1; i < len(cs); i++ {
		c := cs[i].C
		switch {
		case c >= peak:
			closeEpisode()
			peakIdx, troughIdx, peak, trough = i, i, c, c
		case c < trough:
			troughIdx, trough = i, c
		}
	}
	closeEpisode()
	sort.SliceStable(out, func(i, j int) bool { return out[i].Depth > out[j].Depth })
	return out
}

// FindCrashes returns non-overlapping crashes: for each candle, the fall from the highest close in the preceding maxSpan,
// kept when at least minDepth. Unlike FindDrawdowns it never measures from an all-time high far in the past, so it is
// the right tool for scanning long histories for sudden falls. Deepest crashes win overlaps.
func FindCrashes(cs []store.Candle, minDepth float64, maxSpan time.Duration) []Drawdown {
	var cands []Drawdown
	for i := range cs {
		peakIdx, peak := -1, 0.0
		for j := i; j >= 0 && cs[i].TS.Sub(cs[j].TS) <= maxSpan; j-- {
			if cs[j].C > peak {
				peak, peakIdx = cs[j].C, j
			}
		}
		if peakIdx < 0 || peak <= 0 {
			continue
		}
		if depth := (peak - cs[i].C) / peak; depth >= minDepth {
			cands = append(cands, Drawdown{PeakIdx: peakIdx, TroughIdx: i, PeakPrice: peak, TroughPrice: cs[i].C, Depth: depth})
		}
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].Depth > cands[j].Depth })
	var out []Drawdown
	for _, c := range cands {
		clash := false
		for _, a := range out {
			if c.PeakIdx <= a.TroughIdx && a.PeakIdx <= c.TroughIdx {
				clash = true
				break
			}
		}
		if !clash {
			out = append(out, c)
		}
	}
	return out
}

// detectCrashes reports up to three of the deepest drawdowns in the window (15% or deeper).
func detectCrashes(ev Evidence) ([]Finding, []Skipped) {
	if len(ev.Window) < 5 {
		return nil, []Skipped{{KindCrash, fmt.Sprintf("only %d candles in the window (need at least 5)", len(ev.Window))}}
	}
	dds := FindDrawdowns(ev.Window, 0.15)
	if len(dds) > 3 {
		dds = dds[:3]
	}
	var fs []Finding
	last := ev.Window[len(ev.Window)-1].C
	for _, d := range dds {
		pk, tr := ev.Window[d.PeakIdx], ev.Window[d.TroughIdx]
		end := tr.TS
		if !end.After(pk.TS) {
			end = pk.TS.Add(ev.WindowTF.Step)
		}
		recovered := 0.0
		if d.PeakPrice > d.TroughPrice {
			recovered = clamp01((last - d.TroughPrice) / (d.PeakPrice - d.TroughPrice))
		}
		fs = append(fs, finding(KindCrash, pk.TS, end, d.Depth/0.8, true,
			fmt.Sprintf("Price fell %s from %s to %s over %s; %s of the drop had been recovered by the end of the window.",
				pct(d.Depth), price(d.PeakPrice), price(d.TroughPrice), dur(tr.TS.Sub(pk.TS)), pct(recovered)),
			map[string]any{
				"peak_price": round(d.PeakPrice), "trough_price": round(d.TroughPrice), "depth_pct": round(d.Depth * 100),
				"duration_seconds": int64(tr.TS.Sub(pk.TS).Seconds()), "peak_ts": pk.TS.Unix(), "trough_ts": tr.TS.Unix(),
				"recovered_fraction": round(recovered),
			},
			[]string{candleRef(ev.WindowTF.Name, pk.TS), candleRef(ev.WindowTF.Name, tr.TS)}))
	}
	return fs, nil
}

// blockStart floors t to a multiple of d.
func blockStart(t time.Time, d time.Duration) time.Time { return t.Truncate(d) }
