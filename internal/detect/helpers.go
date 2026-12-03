package detect

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// round keeps metrics to six decimals so findings hash identically across platforms.
func round(x float64) float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return 0
	}
	return math.Round(x*1e6) / 1e6
}

func clamp01(x float64) float64 { return math.Max(0, math.Min(1, x)) }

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

// mad is the median absolute deviation around med.
func mad(xs []float64, med float64) float64 {
	d := make([]float64, len(xs))
	for i, x := range xs {
		d[i] = math.Abs(x - med)
	}
	return median(d)
}

func candleRef(tf string, ts time.Time) string { return fmt.Sprintf("candle:%s:%d", tf, ts.Unix()) }
func tradeRef(id string) string                { return "trade:" + id }
func liqRef(id string) string                  { return "liq:" + id }
func poolSnapRef(ts time.Time) string          { return fmt.Sprintf("psnap:%d", ts.Unix()) }
func tokenSnapRef(ts time.Time) string         { return fmt.Sprintf("tsnap:%d", ts.Unix()) }
func benchRef(ts time.Time) string             { return fmt.Sprintf("bench:%d", ts.Unix()) }

func usd(x float64) string {
	switch {
	case math.Abs(x) >= 1e6:
		return fmt.Sprintf("$%.2fM", x/1e6)
	case math.Abs(x) >= 1e3:
		return fmt.Sprintf("$%.1fK", x/1e3)
	default:
		return fmt.Sprintf("$%.2f", x)
	}
}

func price(x float64) string { return "$" + fmt.Sprintf("%.6g", x) }

func pct(frac float64) string { return fmt.Sprintf("%.1f%%", frac*100) }

func dur(d time.Duration) string {
	d = d.Round(time.Minute)
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

func finding(kind string, start, end time.Time, sev float64, measured bool, summary string, metrics map[string]any, obs []string) Finding {
	if obs == nil {
		obs = []string{}
	}
	return Finding{
		ID: fmt.Sprintf("%s-%d", kind, start.Unix()), Kind: kind, Start: start.UTC(), End: end.UTC(),
		Severity: round(clamp01(sev)), Measured: measured, Summary: summary, Metrics: metrics, Observations: obs,
	}
}

func uniq(ss []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(ss))
	for _, s := range ss {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func joinSkipped(parts ...string) string { return strings.Join(parts, "; ") }
