package detect

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/tobibamidele/blackbox/internal/store"
)

const volBlock = 15 * time.Minute

// baselineHourlyVolumes returns USD volume per hour for the week before the window, zero-filled for
// hours without swaps (a missing OHLCV candle means no swaps) but starting at pool creation so a new
// pool's pre-launch hours do not drag the baseline to zero.
func baselineHourlyVolumes(ev Evidence) []float64 {
	start := ev.From.Add(-7 * 24 * time.Hour).Truncate(time.Hour)
	if ev.Pool.CreatedAt != nil && ev.Pool.CreatedAt.After(start) {
		start = ev.Pool.CreatedAt.Truncate(time.Hour).Add(time.Hour)
	}
	end := ev.From.Truncate(time.Hour)
	have := map[int64]float64{}
	for _, c := range ev.Hourly {
		if c.TS.Before(end) {
			have[c.TS.Unix()] = c.V
		}
	}
	var out []float64
	for t := start; t.Before(end); t = t.Add(time.Hour) {
		out = append(out, have[t.Unix()])
	}
	return out
}

// detectVolume finds spikes and dry-ups of trading volume against the pool's own prior week.
// Volume is compared as a USD-per-hour rate over 15-minute blocks that lie fully inside the window.
func detectVolume(ev Evidence) ([]Finding, []Skipped) {
	base := baselineHourlyVolumes(ev)
	if len(base) < 24 {
		r := fmt.Sprintf("only %d hours of pre-window history (need at least 24)", len(base))
		return nil, []Skipped{{KindVolumeSpike, r}, {KindVolumeDryup, r}}
	}
	if len(ev.Window) == 0 {
		r := "no candles in the window"
		return nil, []Skipped{{KindVolumeSpike, r}, {KindVolumeDryup, r}}
	}
	med := median(base)
	scale := math.Max(1.4826*mad(base, med), math.Max(0.25*med, 1))

	type block struct {
		start time.Time
		rate  float64
		z     float64
		cs    []store.Candle
	}
	var blocks []block
	for t := blockStart(ev.From, volBlock); t.Before(ev.To); t = t.Add(volBlock) {
		if t.Before(ev.From) || t.Add(volBlock).After(ev.To) {
			continue // partial blocks would understate the rate
		}
		blocks = append(blocks, block{start: t})
	}
	idx := map[int64]int{}
	for i, b := range blocks {
		idx[b.start.Unix()] = i
	}
	for _, c := range ev.Window {
		if i, ok := idx[blockStart(c.TS, volBlock).Unix()]; ok {
			blocks[i].rate += c.V * float64(time.Hour/volBlock)
			blocks[i].cs = append(blocks[i].cs, c)
		}
	}
	for i := range blocks {
		blocks[i].z = (blocks[i].rate - med) / scale
	}

	var fs []Finding
	emitRun := func(kind string, run []block, summary func(peak float64, total float64) string, sev float64) {
		var total, peak float64
		var cs []store.Candle
		for _, b := range run {
			total += b.rate / float64(time.Hour/volBlock)
			peak = math.Max(peak, b.rate)
			cs = append(cs, b.cs...)
		}
		sort.Slice(cs, func(i, j int) bool { return cs[i].V > cs[j].V })
		var obs []string
		for i := 0; i < len(cs) && i < 5; i++ {
			obs = append(obs, candleRef(ev.WindowTF.Name, cs[i].TS))
		}
		start, end := run[0].start, run[len(run)-1].start.Add(volBlock)
		fs = append(fs, finding(kind, start, end, sev, true, summary(peak, total), map[string]any{
			"peak_rate_usd_per_hour": round(peak), "baseline_median_usd_per_hour": round(med),
			"multiple_of_baseline": round(peak / math.Max(med, 1)), "volume_usd": round(total), "blocks": len(run),
			"baseline_hours": len(base),
		}, obs))
	}

	var run []block
	flush := func(kind string, minLen int, summary func(float64, float64) string, sevOf func([]block) float64) {
		if len(run) >= minLen {
			emitRun(kind, run, summary, sevOf(run))
		}
		run = nil
	}
	spike := func(b block) bool { return b.z >= 4 && b.rate >= 3*math.Max(med, 1) }
	for _, b := range blocks {
		if spike(b) {
			run = append(run, b)
		} else {
			flush(KindVolumeSpike, 1, func(peak, total float64) string {
				return fmt.Sprintf("Volume ran at up to %s/hour, %.1fx the pool's prior-week median of %s/hour (%s traded in the burst).",
					usd(peak), peak/math.Max(med, 1), usd(med), usd(total))
			}, func(r []block) float64 {
				m := 0.0
				for _, b := range r {
					m = math.Max(m, b.rate)
				}
				return math.Log10(m/math.Max(med, 1)) / 2
			})
		}
	}
	flush(KindVolumeSpike, 1, func(peak, total float64) string {
		return fmt.Sprintf("Volume ran at up to %s/hour, %.1fx the pool's prior-week median of %s/hour (%s traded in the burst).",
			usd(peak), peak/math.Max(med, 1), usd(med), usd(total))
	}, func(r []block) float64 {
		m := 0.0
		for _, b := range r {
			m = math.Max(m, b.rate)
		}
		return math.Log10(m/math.Max(med, 1)) / 2
	})

	if med >= 50 { // a dry-up is only meaningful for a pool that normally trades
		dry := func(b block) bool { return b.rate <= 0.1*med }
		dryMsg := func(peak, total float64) string {
			return fmt.Sprintf("Trading nearly stopped: at most %s/hour against a prior-week median of %s/hour.", usd(peak), usd(med))
		}
		for _, b := range blocks {
			if dry(b) {
				run = append(run, b)
			} else {
				flush(KindVolumeDryup, 3, dryMsg, func([]block) float64 { return 0.5 })
			}
		}
		flush(KindVolumeDryup, 3, dryMsg, func([]block) float64 { return 0.5 })
	}
	return fs, nil
}
