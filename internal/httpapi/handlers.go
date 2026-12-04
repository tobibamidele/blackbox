package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tobibamidele/blackbox/internal/cg"
	"github.com/tobibamidele/blackbox/internal/store"
	"github.com/tobibamidele/blackbox/internal/tf"
)

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	dbOK := s.DB.PingContext(ctx) == nil
	st := s.CG.Stats()
	// cg_ok is true until a request has actually failed; we do not spend a credit probing on every health check.
	cgOK := st.Calls == 0 || st.LastOK
	status := "ok"
	if !dbOK || !cgOK {
		status = "degraded"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": status, "version": Version, "db_ok": dbOK, "cg_ok": cgOK,
		"cg_calls": st.Calls, "cg_rate_limited": st.Throttled,
	})
}

type searchResult struct {
	Mint      string   `json:"mint"`
	Symbol    string   `json:"symbol"`
	Name      string   `json:"name"`
	TopPool   string   `json:"top_pool"`
	ReserveUS *float64 `json:"reserve_usd"`
	Vol24hUSD *float64 `json:"vol_24h_usd"`
}

func fptr(f cg.Flt) *float64 {
	if !f.Valid {
		return nil
	}
	v := f.V
	return &v
}

// search returns one result per token, represented by its most liquid pool.
func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) < 2 {
		writeErr(w, http.StatusBadRequest, "bad_request", "q must be at least 2 characters")
		return
	}
	pools, err := s.CG.SearchPools(r.Context(), s.Network, q)
	if err != nil {
		upstreamErr(w, err)
		return
	}
	best := map[string]cg.PoolInfo{}
	var order []string
	for _, p := range pools {
		cur, ok := best[p.BaseMint]
		if !ok {
			order = append(order, p.BaseMint)
		}
		if !ok || p.ReserveUSD.V > cur.ReserveUSD.V {
			best[p.BaseMint] = p
		}
	}
	res := make([]searchResult, 0, len(order))
	for _, m := range order {
		p := best[m]
		res = append(res, searchResult{Mint: m, Symbol: p.BaseSymbol, Name: p.BaseName, TopPool: p.Address, ReserveUS: fptr(p.ReserveUSD), Vol24hUSD: fptr(p.Vol24h)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": res})
}

func (s *Server) trending(w http.ResponseWriter, r *http.Request) {
	pools, err := s.CG.TrendingPools(r.Context(), s.Network)
	if err != nil {
		upstreamErr(w, err)
		return
	}
	type item struct {
		Pool           string   `json:"pool"`
		Mint           string   `json:"mint"`
		Symbol         string   `json:"symbol"`
		PriceChange24h *float64 `json:"price_change_24h"`
		Vol24hUSD      *float64 `json:"vol_24h_usd"`
	}
	out := make([]item, 0, len(pools))
	for _, p := range pools {
		out = append(out, item{Pool: p.Address, Mint: p.BaseMint, Symbol: p.BaseSymbol, PriceChange24h: fptr(p.PriceChange24h), Vol24hUSD: fptr(p.Vol24h)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"pools": out})
}

type poolView struct {
	Address    string     `json:"address"`
	Dex        string     `json:"dex"`
	Name       string     `json:"name"`
	CreatedAt  *time.Time `json:"created_at"`
	ReserveUSD *float64   `json:"reserve_usd"`
	Vol24hUSD  *float64   `json:"vol_24h_usd"`
}

// token returns a token's metadata, its pools, and our latest snapshot of its most liquid pool if tracked.
func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	mint := r.PathValue("mint")
	pools, err := s.CG.TokenPools(r.Context(), s.Network, mint)
	if err != nil {
		upstreamErr(w, err)
		return
	}
	if len(pools) == 0 {
		writeErr(w, http.StatusNotFound, "not_found", "no pools found for that token")
		return
	}
	views := make([]poolView, 0, len(pools))
	for _, p := range pools {
		v := poolView{Address: p.Address, Dex: p.Dex, Name: p.Name, ReserveUSD: fptr(p.ReserveUSD), Vol24hUSD: fptr(p.Vol24h)}
		if !p.CreatedAt.IsZero() {
			t := p.CreatedAt
			v.CreatedAt = &t
		}
		views = append(views, v)
	}
	info, err := s.CG.TokenInfo(r.Context(), s.Network, mint)
	if err != nil {
		upstreamErr(w, err)
		return
	}
	resp := map[string]any{
		"token": map[string]any{"mint": mint, "symbol": info.Symbol, "name": info.Name, "decimals": info.Decimals, "info": info.Raw},
		"pools": views, "tracked": false, "latest_snapshot": nil,
	}
	if p, err := s.DB.GetPool(r.Context(), pools[0].Address); err == nil && p.Tracked {
		resp["tracked"] = true
		if snap, err := s.DB.LatestPoolSnapshot(r.Context(), p.Address); err == nil {
			resp["latest_snapshot"] = map[string]any{
				"ts": snap.TS, "price_usd": nullF(snap.PriceUSD.Float64, snap.PriceUSD.Valid), "reserve_usd": nullF(snap.ReserveUSD.Float64, snap.ReserveUSD.Valid),
				"vol_24h_usd": nullF(snap.Vol24hUSD.Float64, snap.Vol24hUSD.Valid),
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func nullF(v float64, ok bool) *float64 {
	if !ok {
		return nil
	}
	return &v
}

// parseTime accepts RFC 3339 or unix seconds.
func parseTime(s string) (time.Time, error) {
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.Unix(n, 0).UTC(), nil
	}
	return time.Parse(time.RFC3339, s)
}

// defaultSpan is how far back we look when `from` is omitted.
var defaultSpan = map[string]time.Duration{"m1": 6 * time.Hour, "m5": 24 * time.Hour, "m15": 3 * 24 * time.Hour, "h1": 14 * 24 * time.Hour}

const maxCandlesPerRequest = 5000

type candleJSON struct {
	TS int64   `json:"ts"`
	O  float64 `json:"o"`
	H  float64 `json:"h"`
	L  float64 `json:"l"`
	C  float64 `json:"c"`
	V  float64 `json:"v"`
}

type gap struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

// candles serves stored candles for a range, fetching from CoinGecko first when we have not
// fetched that range before. `gaps` lists spans with no candle: intervals with no swaps, or data
// CoinGecko does not hold; either way the UI and detectors must not treat them as zero volume.
func (s *Server) candles(w http.ResponseWriter, r *http.Request) {
	pool := r.PathValue("pool")
	q := r.URL.Query()
	tfName := q.Get("tf")
	if tfName == "" {
		tfName = "h1"
	}
	t, ok := tf.Parse(tfName)
	if !ok {
		writeErr(w, http.StatusBadRequest, "bad_request", "tf must be one of m1, m5, m15, h1")
		return
	}
	to := time.Now().UTC()
	if v := q.Get("to"); v != "" {
		var err error
		if to, err = parseTime(v); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_request", "to must be RFC 3339 or unix seconds")
			return
		}
	}
	from := to.Add(-defaultSpan[tfName])
	if v := q.Get("from"); v != "" {
		var err error
		if from, err = parseTime(v); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_request", "from must be RFC 3339 or unix seconds")
			return
		}
	}
	if !to.After(from) {
		writeErr(w, http.StatusBadRequest, "bad_request", "to must be after from")
		return
	}
	if int(to.Sub(from)/t.Step) > maxCandlesPerRequest {
		writeErr(w, http.StatusBadRequest, "bad_request", "range too large for this tf; at most 5000 candles per request")
		return
	}
	pinfo, err := s.Ingest.EnsurePool(r.Context(), pool)
	if err != nil {
		upstreamErr(w, err)
		return
	}
	covered, err := s.DB.CandlesCovered(r.Context(), pool, t.Name, from, to)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "database error")
		return
	}
	if !covered {
		if _, err := s.Ingest.Candles(r.Context(), pool, t, from, to); err != nil {
			upstreamErr(w, err)
			return
		}
	}
	cs, err := s.DB.Candles(r.Context(), pool, t.Name, from, to)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "database error")
		return
	}
	out := make([]candleJSON, len(cs))
	for i, c := range cs {
		out[i] = candleJSON{TS: c.TS.Unix(), O: c.O, H: c.H, L: c.L, C: c.C, V: c.V}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pool": pool, "tf": t.Name, "pool_name": pinfo.Name, "dex": pinfo.Dex, "token_mint": pinfo.TokenMint, "candles": out,
		"coverage": map[string]any{"from": from.Unix(), "to": to.Unix(), "gaps": findGaps(cs, t, from, to)},
	})
}

// findGaps returns spans longer than 1.5 candle widths with no candle, including at the edges.
func findGaps(cs []store.Candle, t tf.TF, from, to time.Time) []gap {
	gaps := []gap{}
	limit := t.Step * 3 / 2
	prev := from.Add(-t.Step) // lets a missing first candle show up as a leading gap
	for _, c := range cs {
		if c.TS.Sub(prev) > limit {
			gaps = append(gaps, gap{From: prev.Add(t.Step).Unix(), To: c.TS.Add(-t.Step).Unix()})
		}
		prev = c.TS
	}
	if to.Sub(prev) > limit {
		gaps = append(gaps, gap{From: prev.Add(t.Step).Unix(), To: to.Unix()})
	}
	return gaps
}
