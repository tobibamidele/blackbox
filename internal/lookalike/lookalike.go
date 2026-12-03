// Package lookalike finds historical crashes that resemble an investigated one and reports what happened next.
//
// A crash is reduced to three 32-point paths on an hourly grid (price relative to the peak, volume relative to the pool's
// own prior week, and price impact per dollar relative to the same baseline) plus a few scalars. Distance combines a
// dynamic time warping distance on the price path (so a crash a little faster or slower still matches), Euclidean
// distance on the other paths, and a scalar term. The weights are heuristics, stated here so nothing is hidden:
// 0.50 price DTW, 0.25 volume, 0.15 impact, 0.10 scalars. Similarity is 1/(1+distance).
//
// The result is always presented as a distribution of what followed similar events, never as a prediction.
package lookalike

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/tobibamidele/blackbox/internal/store"
)

// PathLen is the number of points every path is resampled to.
const PathLen = 32

// Context hours kept around an event on each side of peak and trough.
const contextHours = 6

// MinBaselineHours is the pre-peak history required to express volume against the pool's own norm.
const MinBaselineHours = 24

func median(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	c := append([]float64(nil), xs...)
	sort.Float64s(c)
	if n := len(c); n%2 == 1 {
		return c[n/2]
	}
	return (c[len(c)/2-1] + c[len(c)/2]) / 2
}

// resample linearly interpolates xs to n points.
func resample(xs []float64, n int) []float64 {
	out := make([]float64, n)
	if len(xs) == 0 {
		return out
	}
	if len(xs) == 1 {
		for i := range out {
			out[i] = xs[0]
		}
		return out
	}
	for i := range out {
		pos := float64(i) * float64(len(xs)-1) / float64(n-1)
		lo := int(math.Floor(pos))
		hi := min(lo+1, len(xs)-1)
		f := pos - float64(lo)
		out[i] = xs[lo]*(1-f) + xs[hi]*f
	}
	return out
}

func round6(x float64) float64 { return math.Round(x*1e6) / 1e6 }

func roundAll(xs []float64) []float64 {
	for i := range xs {
		xs[i] = round6(xs[i])
	}
	return xs
}

// Extract builds an event from hourly candles (oldest first, possibly with gaps for hours without swaps).
// peakPrice is the price the decline is measured from. It fails when there is not enough history before the peak.
func Extract(cs []store.Candle, peakTS, troughTS time.Time, peakPrice float64) (*store.Event, error) {
	if peakPrice <= 0 || !troughTS.After(peakTS.Add(-time.Second)) {
		return nil, fmt.Errorf("invalid peak/trough")
	}
	if len(cs) == 0 {
		return nil, fmt.Errorf("no candles")
	}
	hour := func(t time.Time) int64 { return t.Truncate(time.Hour).Unix() / 3600 }
	byHour := map[int64]store.Candle{}
	for _, c := range cs {
		byHour[hour(c.TS)] = c
	}
	first, last := hour(cs[0].TS), hour(cs[len(cs)-1].TS)
	pk, tr := hour(peakTS), hour(troughTS)
	if pk-first < MinBaselineHours {
		return nil, fmt.Errorf("only %d hours of history before the peak (need %d)", pk-first, MinBaselineHours)
	}

	// Baseline: the week before the peak, zero-filled for hours without swaps.
	var baseVol, baseImpact []float64
	for h := max(first, pk-168); h < pk; h++ {
		c, ok := byHour[h]
		if !ok {
			baseVol = append(baseVol, 0)
			continue
		}
		baseVol = append(baseVol, c.V)
		if c.V > 0 && c.O > 0 {
			baseImpact = append(baseImpact, (c.H-c.L)/c.O/c.V)
		}
	}
	vMed, iMed := math.Max(median(baseVol), 1), median(baseImpact)

	start, end := max(first, pk-contextHours), min(last, tr+contextHours)
	// Prices are carried forward through hours with no swaps, starting from the last known close.
	var lastClose float64
	for h := start; h >= first && lastClose == 0; h-- {
		if c, ok := byHour[h]; ok {
			lastClose = c.C
		}
	}
	if lastClose == 0 {
		return nil, fmt.Errorf("no price before the event window")
	}
	closeAt := map[int64]float64{}
	var price, vol, imp []float64
	prevImp, maxVol := 0.0, 0.0
	for h := start; h <= end; h++ {
		c, ok := byHour[h]
		v := 0.0
		if ok {
			lastClose, v = c.C, c.V
			if c.V > 0 && c.O > 0 && iMed > 0 {
				prevImp = math.Max(-5, math.Min(5, math.Log((c.H-c.L)/c.O/c.V/iMed+1e-12)))
			}
		}
		closeAt[h] = lastClose
		price = append(price, math.Log(lastClose/peakPrice))
		vol = append(vol, math.Log1p(v/vMed))
		imp = append(imp, prevImp)
		if h >= pk && h <= tr {
			maxVol = math.Max(maxVol, v)
		}
	}
	if len(price) < 3 {
		return nil, fmt.Errorf("event window has only %d hours", len(price))
	}

	var troughClose float64
	if c, ok := closeAt[tr]; ok {
		troughClose = c
	}
	e := &store.Event{
		PeakTS: peakTS.UTC(), TroughTS: troughTS.UTC(),
		From: time.Unix(start*3600, 0).UTC(), To: time.Unix((end+1)*3600, 0).UTC(),
		DurationHours: round6(troughTS.Sub(peakTS).Hours()), VolumeMultiple: round6(maxVol / vMed),
		Price: roundAll(resample(price, PathLen)), Volume: roundAll(resample(vol, PathLen)), Impact: roundAll(resample(imp, PathLen)),
	}
	// Depth is from the supplied peak price to the lowest close inside the event.
	low := peakPrice
	for h := pk; h <= tr; h++ {
		if c, ok := closeAt[h]; ok && c < low {
			low = c
		}
	}
	e.Depth = round6((peakPrice - low) / peakPrice)

	// What happened after: return from the trough close, only when that much time has actually elapsed in the data.
	if troughClose > 0 {
		set := func(dst *sqlFloat, hoursAfter int64) {
			if tr+hoursAfter <= last {
				if c, ok := closeAt[tr+hoursAfter]; ok {
					dst.set(round6(c/troughClose - 1))
				} else if c2, ok := byHour[tr+hoursAfter]; ok {
					dst.set(round6(c2.C/troughClose - 1))
				}
			}
		}
		// closeAt only covers up to end (trough+6h); extend forward fill for 24h.
		for h := end + 1; h <= min(last, tr+24); h++ {
			if c, ok := byHour[h]; ok {
				lastClose = c.C
			}
			closeAt[h] = lastClose
		}
		f1, f6, f24 := sqlFloat{}, sqlFloat{}, sqlFloat{}
		set(&f1, 1)
		set(&f6, 6)
		set(&f24, 24)
		e.Fwd1h.Float64, e.Fwd1h.Valid = f1.v, f1.ok
		e.Fwd6h.Float64, e.Fwd6h.Valid = f6.v, f6.ok
		e.Fwd24h.Float64, e.Fwd24h.Valid = f24.v, f24.ok
	}
	return e, nil
}

type sqlFloat struct {
	v  float64
	ok bool
}

func (s *sqlFloat) set(v float64) { s.v, s.ok = v, true }

// dtw is the dynamic time warping distance between a and b (equal length) within a Sakoe-Chiba band, averaged per point.
func dtw(a, b []float64, band int) float64 {
	n := len(a)
	inf := math.Inf(1)
	prev := make([]float64, n+1)
	cur := make([]float64, n+1)
	for j := range prev {
		prev[j] = inf
	}
	prev[0] = 0
	for i := 1; i <= n; i++ {
		for j := range cur {
			cur[j] = inf
		}
		for j := max(1, i-band); j <= min(n, i+band); j++ {
			d := math.Abs(a[i-1] - b[j-1])
			cur[j] = d + math.Min(prev[j], math.Min(cur[j-1], prev[j-1]))
		}
		prev, cur = cur, prev
	}
	return prev[n] / float64(n)
}

func rms(a, b []float64) float64 {
	var s float64
	for i := range a {
		d := a[i] - b[i]
		s += d * d
	}
	return math.Sqrt(s / float64(len(a)))
}

// Distance combines the path and scalar distances (see the package comment for weights).
func Distance(a, b store.Event) float64 {
	scalar := 0.5*math.Abs(math.Log1p(a.VolumeMultiple)-math.Log1p(b.VolumeMultiple)) + math.Abs(a.Depth-b.Depth)
	return 0.50*dtw(a.Price, b.Price, 4) + 0.25*rms(a.Volume, b.Volume) + 0.15*rms(a.Impact, b.Impact) + 0.10*scalar
}

// Similarity maps a distance to (0, 1].
func Similarity(dist float64) float64 { return 1 / (1 + dist) }

// Match is a corpus event with its similarity to the query.
type Match struct {
	Event      store.Event
	Similarity float64
}

// Rank scores corpus events against q and returns the best k. Events from the query's own pool within 24 hours of
// its peak are skipped, because they are the same crash.
func Rank(q store.Event, corpus []store.Event, k int) []Match {
	var ms []Match
	for _, e := range corpus {
		if e.Pool == q.Pool && math.Abs(e.PeakTS.Sub(q.PeakTS).Hours()) < 24 {
			continue
		}
		ms = append(ms, Match{Event: e, Similarity: round6(Similarity(Distance(q, e)))})
	}
	sort.SliceStable(ms, func(i, j int) bool {
		if ms[i].Similarity != ms[j].Similarity {
			return ms[i].Similarity > ms[j].Similarity
		}
		return ms[i].Event.ID < ms[j].Event.ID
	})
	if len(ms) > k {
		ms = ms[:k]
	}
	return ms
}

// Stat summarises forward returns across matches that have the data.
type Stat struct {
	Count  int      `json:"count"`
	Median *float64 `json:"median"`
	P25    *float64 `json:"p25"`
	P75    *float64 `json:"p75"`
}

func quantile(sorted []float64, q float64) float64 {
	pos := q * float64(len(sorted)-1)
	lo := int(math.Floor(pos))
	hi := min(lo+1, len(sorted)-1)
	return sorted[lo]*(1-(pos-float64(lo))) + sorted[hi]*(pos-float64(lo))
}

// Distribution returns the spread of forward returns at 1h, 6h and 24h after the trough.
func Distribution(ms []Match) map[string]Stat {
	pick := map[string]func(store.Event) (float64, bool){
		"h1":  func(e store.Event) (float64, bool) { return e.Fwd1h.Float64, e.Fwd1h.Valid },
		"h6":  func(e store.Event) (float64, bool) { return e.Fwd6h.Float64, e.Fwd6h.Valid },
		"h24": func(e store.Event) (float64, bool) { return e.Fwd24h.Float64, e.Fwd24h.Valid },
	}
	out := map[string]Stat{}
	for name, f := range pick {
		var xs []float64
		for _, m := range ms {
			if v, ok := f(m.Event); ok {
				xs = append(xs, v)
			}
		}
		st := Stat{Count: len(xs)}
		if len(xs) > 0 {
			sort.Float64s(xs)
			md, p25, p75 := round6(quantile(xs, 0.5)), round6(quantile(xs, 0.25)), round6(quantile(xs, 0.75))
			st.Median, st.P25, st.P75 = &md, &p25, &p75
		}
		out[name] = st
	}
	return out
}
