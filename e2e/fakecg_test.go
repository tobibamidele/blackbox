package e2e

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// fakeCG is an in-process CoinGecko that serves the response shapes documented at docs.coingecko.com.
// It is deliberately small but behaves like the real API where BLACKBOX depends on it: newest-first
// OHLCV with before_timestamp paging and missing candles, cursor-paged trades and liquidity events,
// a 400 for liquidity events on unsupported DEXes, and a 401 without the API key header.
type fakeCG struct {
	*httptest.Server
	// crashStart is when the scripted crash begins: liquidity is pulled 10 minutes earlier, then over
	// 30 minutes price falls 60% on a volume burst with all-sell flow from two wallets.
	crashStart time.Time
	ohlcvCalls atomic.Int64
	tradeCalls atomic.Int64
}

const (
	poolA  = "PoolAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" // dex: pumpswap (liquidity events supported)
	poolB  = "PoolBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB" // dex: raydium (unsupported)
	mintA  = "MintAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	mintB  = "MintBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
	apiKey = "test-key"
)

var pools = map[string]struct{ mint, symbol, dex string }{
	poolA: {mintA, "AAA", "pumpswap"},
	poolB: {mintB, "BBB", "raydium"},
}

func newFakeCG() *fakeCG {
	f := &fakeCG{crashStart: time.Now().Add(-90 * time.Minute).Truncate(time.Minute)}
	mux := http.NewServeMux()
	const net = "/onchain/networks/solana"
	// Pool routes share a prefix and Go's mux rejects the overlap between /pools/multi/{addrs} and
	// /pools/{addr}/{resource}, so dispatch on path segments here.
	mux.HandleFunc("GET "+net+"/pools/", func(w http.ResponseWriter, r *http.Request) {
		seg := strings.Split(strings.TrimPrefix(r.URL.Path, net+"/pools/"), "/")
		switch {
		case len(seg) == 2 && seg[0] == "multi":
			var docs []any
			for _, a := range strings.Split(seg[1], ",") {
				if _, ok := pools[a]; ok {
					docs = append(docs, poolDoc(a))
				}
			}
			write(w, map[string]any{"data": docs})
		case len(seg) == 1:
			if _, ok := pools[seg[0]]; !ok {
				http.Error(w, `{"error":"pool not found"}`, 404)
				return
			}
			write(w, map[string]any{"data": poolDoc(seg[0]), "included": included(seg[0])})
		case len(seg) == 3 && seg[1] == "ohlcv":
			f.ohlcv(w, r, seg[0], seg[2])
		case len(seg) == 3 && seg[1] == "trades" && seg[2] == "range":
			f.trades(w, r)
		case len(seg) == 2 && seg[1] == "liquidity_events":
			f.liquidity(w, r, seg[0])
		default:
			http.NotFound(w, r)
		}
	})
	mux.HandleFunc("GET "+net+"/tokens/{mint}/info", func(w http.ResponseWriter, r *http.Request) {
		write(w, map[string]any{"data": map[string]any{"attributes": map[string]any{
			"address": r.PathValue("mint"), "name": "Token " + r.PathValue("mint")[:5], "symbol": "TKN", "decimals": 6,
			"holders":        map[string]any{"count": 1234, "distribution_percentage": map[string]any{"top_10": "41.5", "11_20": "10", "21_40": "12", "rest": "36.5"}},
			"mint_authority": nil, "freeze_authority": nil, "is_honeypot": "unknown", "gt_score": 61.2}}})
	})
	mux.HandleFunc("GET "+net+"/tokens/{mint}/top_holders", func(w http.ResponseWriter, r *http.Request) {
		write(w, map[string]any{"data": map[string]any{"attributes": map[string]any{"holders": []any{
			map[string]any{"rank": 1, "address": "Holder1", "amount": "1000000", "percentage": "12.5", "value": "5000"},
			map[string]any{"rank": 2, "address": "Holder2", "amount": "500000", "percentage": "6.25", "value": "2500"}}}}})
	})
	mux.HandleFunc("GET "+net+"/tokens/{mint}/holders_chart", func(w http.ResponseWriter, r *http.Request) {
		write(w, map[string]any{"data": map[string]any{"attributes": map[string]any{"token_holders_list": []any{[]any{time.Now().Unix(), 1234}}}}})
	})
	mux.HandleFunc("GET "+net+"/tokens/{mint}/pools", func(w http.ResponseWriter, r *http.Request) {
		var docs []any
		for a, p := range pools {
			if p.mint == r.PathValue("mint") {
				docs = append(docs, poolDoc(a))
			}
		}
		write(w, map[string]any{"data": docs, "included": append(included(poolA), included(poolB)...)})
	})
	mux.HandleFunc("GET "+net+"/trending_pools", func(w http.ResponseWriter, r *http.Request) {
		write(w, map[string]any{"data": []any{poolDoc(poolA), poolDoc(poolB)}, "included": append(included(poolA), included(poolB)...)})
	})
	listPools := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") != "" && r.URL.Query().Get("page") != "1" {
			write(w, map[string]any{"data": []any{}})
			return
		}
		write(w, map[string]any{"data": []any{poolDoc(poolA), poolDoc(poolB)}, "included": append(included(poolA), included(poolB)...)})
	}
	mux.HandleFunc("GET "+net+"/new_pools", listPools)
	mux.HandleFunc("GET "+net+"/pools", listPools)
	mux.HandleFunc("GET /onchain/search/pools", func(w http.ResponseWriter, r *http.Request) {
		write(w, map[string]any{"data": []any{poolDoc(poolA), poolDoc(poolB)}, "included": append(included(poolA), included(poolB)...)})
	})
	mux.HandleFunc("GET /coins/solana/market_chart/range", func(w http.ResponseWriter, r *http.Request) {
		from, _ := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
		to, _ := strconv.ParseInt(r.URL.Query().Get("to"), 10, 64)
		var prices [][]float64
		for t := from - from%3600 + 3600; t <= to; t += 3600 {
			prices = append(prices, []float64{float64(t * 1000), 150 * (1 + 0.01*math.Sin(float64(t)/2100))})
		}
		write(w, map[string]any{"prices": prices})
	})

	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-cg-pro-api-key") != apiKey {
			http.Error(w, `{"status":{"error_code":401,"error_message":"missing key"}}`, 401)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	return f
}

func write(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func poolDoc(addr string) map[string]any {
	p := pools[addr]
	return map[string]any{
		"id": "solana_" + addr,
		"attributes": map[string]any{
			"address": addr, "name": p.symbol + " / SOL", "pool_created_at": time.Now().Add(-72 * time.Hour).UTC().Format(time.RFC3339),
			"base_token_price_usd": "0.0123", "reserve_in_usd": "250000.5", "fdv_usd": "1200000", "market_cap_usd": nil,
			"volume_usd":                  map[string]any{"h24": "88000.25"},
			"price_change_percentage":     map[string]any{"h24": "-12.5"},
			"transactions":                map[string]any{"h24": map[string]any{"buys": 40, "sells": 55, "buyers": 20, "sellers": 30}},
			"locked_liquidity_percentage": nil,
		},
		"relationships": map[string]any{
			"base_token":  map[string]any{"data": map[string]any{"id": "solana_" + p.mint}},
			"quote_token": map[string]any{"data": map[string]any{"id": "solana_So11111111111111111111111111111111111111112"}},
			"dex":         map[string]any{"data": map[string]any{"id": p.dex}},
		},
	}
}

func included(addr string) []any {
	p := pools[addr]
	return []any{map[string]any{"id": "solana_" + p.mint, "type": "token",
		"attributes": map[string]any{"address": p.mint, "name": "Token " + p.symbol, "symbol": p.symbol, "decimals": 6}}}
}

// price is the scripted pool price: flat with a small wobble (so returns have variance), a 60% fall over 30 minutes
// from crashStart, then a flat floor.
func (f *fakeCG) price(ts int64) float64 {
	cs := f.crashStart.Unix()
	wobble := 0.01 * math.Sin(float64(ts)/1900)
	switch {
	case ts < cs:
		return 1 + wobble
	case ts < cs+1800:
		return 1 + wobble - 0.6*float64(ts-cs)/1800
	default:
		return 0.4 + wobble
	}
}

// volRate is the scripted volume in USD per hour: 600 normally, 20000 during the crash, 1500 for the hour after.
func (f *fakeCG) volRate(ts int64) float64 {
	cs := f.crashStart.Unix()
	switch {
	case ts >= cs && ts < cs+1800:
		return 20000
	case ts >= cs+1800 && ts < cs+5400:
		return 1500
	}
	return 600
}

// ohlcv returns newest-first candles ending at before_timestamp, with every 7th candle missing
// (no swaps in that interval) and history ending 30 days back. Values come from price and volRate.
func (f *fakeCG) ohlcv(w http.ResponseWriter, r *http.Request, _ string, tfName string) {
	f.ohlcvCalls.Add(1)
	q := r.URL.Query()
	agg, _ := strconv.Atoi(q.Get("aggregate"))
	if agg == 0 {
		agg = 1
	}
	step := int64(agg) * map[string]int64{"minute": 60, "hour": 3600, "day": 86400}[tfName]
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit == 0 || limit > 1000 {
		limit = 100
	}
	before := time.Now().Unix()
	if v := q.Get("before_timestamp"); v != "" {
		before, _ = strconv.ParseInt(v, 10, 64)
	}
	start := time.Now().Add(-30 * 24 * time.Hour).Unix()
	var list [][]float64
	for ts := before - before%step; ts >= start && len(list) < limit; ts -= step {
		if (ts/step)%7 == 0 {
			continue
		}
		o, c := f.price(ts), f.price(ts+step)
		h, l, v := math.Max(o, c), math.Min(o, c), 0.0
		for m := ts; m < ts+step; m += 60 {
			p := f.price(m)
			h, l = math.Max(h, p), math.Min(l, p)
			v += f.volRate(m) / 60
		}
		list = append(list, []float64{float64(ts), o, h * 1.002, l * 0.998, c, v})
	}
	write(w, map[string]any{"data": map[string]any{"attributes": map[string]any{"ohlcv_list": list}}})
}

// trades serves one swap per minute in [from, to], 40 per page, cursor = next offset. During the crash every
// trade is a large sell from one of two wallets; otherwise small alternating trades from nine wallets.
// Every 25th trade is flagged anomalous.
func (f *fakeCG) trades(w http.ResponseWriter, r *http.Request) {
	f.tradeCalls.Add(1)
	q := r.URL.Query()
	from, _ := time.Parse("2006-01-02T15:04", q.Get("from"))
	to, _ := time.Parse("2006-01-02T15:04", q.Get("to"))
	cs := f.crashStart.Unix()
	var all []map[string]any
	for ts := to.Unix() - to.Unix()%60; ts >= from.Unix(); ts -= 60 { // newest first
		i := ts / 60
		crash := ts >= cs && ts < cs+1800
		kind, vol, wallet := "buy", "20", i%9
		if i%2 == 0 {
			kind = "sell"
		}
		if crash {
			kind, vol, wallet = "sell", "800", i%2
		}
		all = append(all, map[string]any{"id": fmt.Sprintf("tr_%d", ts), "attributes": map[string]any{
			"block_number": ts / 400, "tx_hash": fmt.Sprintf("sig%d", ts), "tx_from_address": fmt.Sprintf("Wallet%d", wallet),
			"from_token_amount": "1000", "to_token_amount": "2000", "price_from_in_usd": "0.0100", "price_to_in_usd": "0.0110",
			"block_timestamp": time.Unix(ts, 0).UTC().Format(time.RFC3339), "kind": kind, "volume_in_usd": vol, "is_anomalous": i%25 == 0}})
	}
	off, _ := strconv.Atoi(q.Get("cursor"))
	end := min(off+40, len(all))
	next := ""
	if end < len(all) {
		next = strconv.Itoa(end)
	}
	write(w, map[string]any{"data": all[min(off, len(all)):end], "meta": map[string]any{"next_cursor": next}})
}

// liquidity serves 5 events newest first, 2 per page. Liquidity worth $150k is removed 10 minutes before the
// crash and $60k two minutes after it begins; older adds give the pool prior-week liquidity.
// Only pumpswap pools are supported.
func (f *fakeCG) liquidity(w http.ResponseWriter, r *http.Request, addr string) {
	if pools[addr].dex != "pumpswap" {
		http.Error(w, `{"error":"liquidity events are not supported for this pool's dex"}`, 400)
		return
	}
	off, _ := strconv.Atoi(r.URL.Query().Get("cursor"))
	type ev struct {
		id, kind string
		at       time.Time
		usd      string
	}
	evs := []ev{
		{"le_5", "remove", f.crashStart.Add(2 * time.Minute), "60000"},
		{"le_4", "remove", f.crashStart.Add(-10 * time.Minute), "150000"},
		{"le_3", "add", time.Now().Add(-20 * time.Hour), "5000"},
		{"le_2", "add", time.Now().Add(-72 * time.Hour), "20000"},
		{"le_1", "add", time.Now().Add(-5 * 24 * time.Hour), "30000"},
	}
	var all []map[string]any
	for i, e := range evs {
		all = append(all, map[string]any{"id": e.id, "attributes": map[string]any{
			"block_number": 1000 + i, "tx_hash": "lesig_" + e.id, "tx_from_address": "LP1", "block_timestamp": e.at.UTC().Format(time.RFC3339),
			"kind": e.kind, "volume_in_usd": e.usd, "base_token_amount": "1000", "quote_token_amount": "10"}})
	}
	end := min(off+2, len(all))
	next := ""
	if end < len(all) {
		next = strconv.Itoa(end)
	}
	write(w, map[string]any{"data": all[off:end], "meta": map[string]any{"next_cursor": next}})
}
