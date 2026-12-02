// Command probe is the Day 1 capability check. It calls every CoinGecko endpoint BLACKBOX depends
// on against a real Solana pool with your key, and writes docs/coingecko-probe.md (a human readable
// report) and docs/probe/*.json (raw response samples, git-ignored, useful as test fixtures).
//
//	go run ./cmd/probe [-pool ADDRESS]    (default: the first trending Solana pool)
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tobibamidele/blackbox/internal/cg"
	"github.com/tobibamidele/blackbox/internal/config"
)

type result struct {
	Name    string
	Path    string
	Status  int
	Latency time.Duration
	Note    string
	Limit   string // rate limit headers, if any
}

func main() {
	pool := flag.String("pool", "", "Solana pool address to probe (default: first trending pool)")
	out := flag.String("out", "docs", "output directory")
	flag.Parse()
	// The probe needs no database, so the DATABASE_URL error from Load is deliberately ignored.
	cfg, _ := config.Load()
	if cfg.CGAPIKey == "" {
		fmt.Fprintln(os.Stderr, "CG_API_KEY is required")
		os.Exit(1)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	c := cg.New(cg.Options{BaseURL: cfg.CGBaseURL, APIKey: cfg.CGAPIKey, AuthHeader: cfg.CGAuthHeader, RatePerMin: cfg.CGRatePerMin, Logger: log})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	_ = os.MkdirAll(filepath.Join(*out, "probe"), 0o755)

	var results []result
	var details strings.Builder
	call := func(name, path string, q url.Values) []byte {
		start := time.Now()
		status, hdr, body, err := c.Do(ctx, path, q)
		r := result{Name: name, Path: path, Status: status, Latency: time.Since(start).Round(time.Millisecond)}
		if err != nil {
			r.Note = err.Error()
		} else if status != http.StatusOK {
			r.Note = truncate(string(body), 160)
		}
		for _, h := range []string{"x-ratelimit-limit", "x-ratelimit-remaining", "ratelimit-limit", "ratelimit-remaining", "x-cg-credits-remaining"} {
			if v := hdr.Get(h); v != "" {
				r.Limit += h + "=" + v + " "
			}
		}
		results = append(results, r)
		if status == http.StatusOK {
			_ = os.WriteFile(filepath.Join(*out, "probe", sanitize(name)+".json"), body, 0o644)
		}
		return body
	}

	// Account: plan, limits, credits.
	keyBody := call("key", "/key", nil)
	fmt.Fprintf(&details, "### Account (`/key`)\n\n```json\n%s\n```\n\n", truncate(string(keyBody), 1200))

	network := cfg.Network
	if *pool == "" {
		tp, err := c.TrendingPools(ctx, network)
		if err != nil || len(tp) == 0 {
			fmt.Fprintf(os.Stderr, "could not pick a pool (trending failed: %v); pass -pool\n", err)
			writeReport(*out, cfg, "", results, details.String())
			os.Exit(1)
		}
		*pool = tp[0].Address
	}
	info, err := c.Pool(ctx, network, *pool)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pool %s: %v\n", *pool, err)
		os.Exit(1)
	}
	mint := info.BaseMint
	fmt.Fprintf(&details, "Probed pool `%s` (%s, dex `%s`), base token `%s`.\n\n", *pool, info.Name, info.Dex, mint)

	base := fmt.Sprintf("/onchain/networks/%s", network)
	call("pool", base+"/pools/"+*pool, url.Values{"include": {"base_token,quote_token,dex"}})
	call("pools_multi", base+"/pools/multi/"+*pool, nil)
	call("search_pools", "/onchain/search/pools", url.Values{"query": {info.BaseSymbol}, "network": {network}})
	call("trending_pools", base+"/trending_pools", nil)
	call("token_pools", base+"/tokens/"+mint+"/pools", nil)
	call("token_info", base+"/tokens/"+mint+"/info", nil)
	call("top_holders", base+"/tokens/"+mint+"/top_holders", url.Values{"holders": {"40"}})
	hc := call("holders_chart_max", base+"/tokens/"+mint+"/holders_chart", url.Values{"days": {"max"}})
	fmt.Fprintf(&details, "### holders_chart shape\n\n```json\n%s\n```\n\n", truncate(string(hc), 600))
	call("sol_market_chart", "/coins/solana/market_chart/range", url.Values{"vs_currency": {"usd"}, "from": {i(time.Now().Add(-48 * time.Hour).Unix())}, "to": {i(time.Now().Unix())}})

	// Trades: last hour via range, and how far back the range endpoint reaches.
	now := time.Now().UTC()
	tr := call("trades_range_1h", base+"/pools/"+*pool+"/trades/range", url.Values{
		"from": {now.Add(-time.Hour).Format("2006-01-02T15:04")}, "to": {now.Format("2006-01-02T15:04")},
		"token": {"base"}, "per_page": {"300"}, "include_anomalous": {"true"}})
	fmt.Fprintf(&details, "### trades/range sample (first trade)\n\n```json\n%s\n```\n\n", firstDataItem(tr))
	for _, days := range []int{7, 30} {
		name := fmt.Sprintf("trades_range_%dd_ago", days)
		at := now.AddDate(0, 0, -days)
		call(name, base+"/pools/"+*pool+"/trades/range", url.Values{
			"from": {at.Format("2006-01-02T15:04")}, "to": {at.Add(time.Hour).Format("2006-01-02T15:04")}, "token": {"base"}, "per_page": {"10"}})
	}

	le := call("liquidity_events", base+"/pools/"+*pool+"/liquidity_events", url.Values{"per_page": {"5"}})
	fmt.Fprintf(&details, "### liquidity_events sample (supported DEXes only; `%s` pool is on `%s`)\n\n```json\n%s\n```\n\n", info.Name, info.Dex, firstDataItem(le))

	// OHLCV: each timeframe, plus how deep minute history goes by paging back.
	for _, t := range []struct {
		tf  string
		agg int
	}{{"minute", 1}, {"minute", 5}, {"minute", 15}, {"hour", 1}, {"day", 1}} {
		call(fmt.Sprintf("ohlcv_%s_%d", t.tf, t.agg), base+"/pools/"+*pool+"/ohlcv/"+t.tf, url.Values{"aggregate": {i(int64(t.agg))}, "limit": {"5"}})
	}
	depth, derr := ohlcvDepth(ctx, c, network, *pool, "hour", 1)
	fmt.Fprintf(&details, "### OHLCV history depth (hourly, paged back)\n\nOldest hourly candle reachable: %s (err: %v)\n\n", depth, derr)

	writeReport(*out, cfg, *pool, results, details.String())
	fmt.Printf("wrote %s/coingecko-probe.md and %d samples in %s/probe/\n", *out, len(results), *out)
}

// ohlcvDepth pages hourly candles backwards (max 20 pages) and reports the oldest timestamp reached.
func ohlcvDepth(ctx context.Context, c *cg.Client, network, pool, timeframe string, agg int) (string, error) {
	before := int64(0)
	var oldest time.Time
	for p := 0; p < 20; p++ {
		page, err := c.OHLCVPage(ctx, network, pool, timeframe, agg, before, 1000)
		if err != nil {
			return oldest.Format(time.RFC3339), err
		}
		if len(page) == 0 {
			break
		}
		oldest = page[0].TS
		before = oldest.Unix() - 1
		if len(page) < 1000 {
			break
		}
	}
	if oldest.IsZero() {
		return "none", nil
	}
	return oldest.Format(time.RFC3339), nil
}

func writeReport(dir string, cfg config.Config, pool string, rs []result, details string) {
	var b strings.Builder
	fmt.Fprintf(&b, "# CoinGecko probe report\n\nGenerated %s against `%s` (auth header `%s`). Pool: `%s`.\n\n", time.Now().UTC().Format(time.RFC3339), cfg.CGBaseURL, cfg.CGAuthHeader, pool)
	b.WriteString("| Endpoint | Path | HTTP | Latency | Rate-limit headers | Note |\n|---|---|---|---|---|---|\n")
	for _, r := range rs {
		fmt.Fprintf(&b, "| %s | `%s` | %d | %s | %s | %s |\n", r.Name, r.Path, r.Status, r.Latency, strings.TrimSpace(r.Limit), strings.ReplaceAll(r.Note, "|", "\\|"))
	}
	b.WriteString("\nHTTP 200 means available on this key. 401/403 usually means the plan lacks the endpoint; 400 on liquidity_events means the pool's DEX is unsupported.\n\n")
	b.WriteString(details)
	_ = os.WriteFile(filepath.Join(dir, "coingecko-probe.md"), []byte(b.String()), 0o644)
}

func firstDataItem(body []byte) string {
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(body, &env) != nil {
		return "(no data)"
	}
	var arr []json.RawMessage
	if json.Unmarshal(env.Data, &arr) == nil && len(arr) > 0 {
		return truncate(string(arr[0]), 900)
	}
	return truncate(string(env.Data), 900)
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

func sanitize(s string) string { return strings.NewReplacer("/", "_", " ", "_").Replace(s) }
func i(n int64) string         { return strconv.FormatInt(n, 10) }
