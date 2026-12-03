package detect

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/tobibamidele/blackbox/internal/store"
)

// benchAt returns the latest benchmark sample at or before t.
func benchAt(b []store.BenchPoint, t time.Time) (store.BenchPoint, bool) {
	i := sort.Search(len(b), func(i int) bool { return b[i].TS.After(t) })
	if i == 0 {
		return store.BenchPoint{}, false
	}
	return b[i-1], true
}

// detectMarketRelative separates a market-wide move from a token-specific one. It fits the token's
// hourly log returns against SOL's over the week before the window (beta), then measures how far the
// window's return differs from what beta times SOL's return predicts.
func detectMarketRelative(ev Evidence) ([]Finding, []Skipped) {
	skip := func(r string) ([]Finding, []Skipped) { return nil, []Skipped{{KindMarketRel, r}} }

	tokenClose := map[int64]float64{}
	for _, c := range ev.Hourly {
		tokenClose[c.TS.Unix()] = c.C
	}
	solHour := map[int64]float64{} // last sample in each hour
	for _, p := range ev.Bench {
		solHour[p.TS.Truncate(time.Hour).Unix()] = p.Price
	}
	baseEnd := ev.From.Truncate(time.Hour).Unix()
	var xs, ys []float64
	for h := range tokenClose {
		n := h + 3600
		if n > baseEnd {
			continue
		}
		t0, t1, s0, s1 := tokenClose[h], tokenClose[n], solHour[h], solHour[n]
		if t0 > 0 && t1 > 0 && s0 > 0 && s1 > 0 {
			ys = append(ys, math.Log(t1/t0))
			xs = append(xs, math.Log(s1/s0))
		}
	}
	if len(xs) < 24 {
		return skip(fmt.Sprintf("only %d hours with both token and SOL prices before the window (need 24)", len(xs)))
	}
	var mx, my float64
	for i := range xs {
		mx += xs[i]
		my += ys[i]
	}
	mx, my = mx/float64(len(xs)), my/float64(len(xs))
	var cov, vx, vy float64
	for i := range xs {
		cov += (xs[i] - mx) * (ys[i] - my)
		vx += (xs[i] - mx) * (xs[i] - mx)
		vy += (ys[i] - my) * (ys[i] - my)
	}
	if vx == 0 || vy == 0 {
		return skip("SOL or token had no variance before the window")
	}
	beta := cov / vx
	r2 := cov * cov / (vx * vy)

	if len(ev.Window) < 2 {
		return skip("fewer than 2 candles in the window")
	}
	first, last := ev.Window[0], ev.Window[len(ev.Window)-1]
	if first.O <= 0 || last.C <= 0 {
		return skip("window candles have no price")
	}
	s0, ok0 := benchAt(ev.Bench, ev.From)
	s1, ok1 := benchAt(ev.Bench, ev.To)
	if !ok0 || !ok1 || s0.Price <= 0 || s1.Price <= 0 {
		return skip("no SOL price at the window boundaries")
	}
	tokenRet := math.Log(last.C / first.O)
	solRet := math.Log(s1.Price / s0.Price)
	abnormal := tokenRet - beta*solRet

	class := "in_line"
	switch {
	case tokenRet < 0 && solRet <= -0.03 && beta*solRet/tokenRet >= 0.5:
		class = "market_wide"
	case math.Abs(abnormal) >= 0.15:
		class = "token_specific"
	}
	f := finding(KindMarketRel, ev.From, ev.To, math.Abs(abnormal)/0.8, true,
		fmt.Sprintf("Over the window the token returned %s and SOL returned %s. With a prior-week beta of %.2f (R² %.2f) the token's move beyond what SOL explains was %s: %s.",
			pct(math.Exp(tokenRet)-1), pct(math.Exp(solRet)-1), beta, r2, pct(math.Exp(abnormal)-1), class),
		map[string]any{
			"beta": round(beta), "r2": round(r2), "token_return_pct": round((math.Exp(tokenRet) - 1) * 100), "sol_return_pct": round((math.Exp(solRet) - 1) * 100),
			"abnormal_return_pct": round((math.Exp(abnormal) - 1) * 100), "classification": class, "baseline_hours": len(xs),
		},
		[]string{candleRef(ev.WindowTF.Name, first.TS), candleRef(ev.WindowTF.Name, last.TS), benchRef(s0.TS), benchRef(s1.TS)})
	return []Finding{f}, nil
}
