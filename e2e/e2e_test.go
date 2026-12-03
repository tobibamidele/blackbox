// Package e2e exercises the whole data path against a real Postgres and an in-process fake CoinGecko:
// ingest -> storage -> watchtower -> job queue -> HTTP API. It needs a Postgres server; set
// E2E_DATABASE_URL (any database on the server, e.g. postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable)
// and the test creates and drops its own database. Without it the test is skipped.
package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tobibamidele/blackbox/internal/canonjson"
	"github.com/tobibamidele/blackbox/internal/cg"
	"github.com/tobibamidele/blackbox/internal/httpapi"
	"github.com/tobibamidele/blackbox/internal/ingest"
	"github.com/tobibamidele/blackbox/internal/investigate"
	"github.com/tobibamidele/blackbox/internal/store"
	"github.com/tobibamidele/blackbox/internal/watchtower"
	"github.com/tobibamidele/blackbox/internal/worker"
)

// newDB creates a throwaway database on the server named by E2E_DATABASE_URL and migrates it.
func newDB(t *testing.T) *store.DB {
	t.Helper()
	base := os.Getenv("E2E_DATABASE_URL")
	if base == "" {
		t.Skip("E2E_DATABASE_URL not set")
	}
	ctx := context.Background()
	admin, err := store.Open(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("blackbox_e2e_%d", time.Now().UnixNano())
	if _, err := admin.Exec("CREATE DATABASE " + name); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(base)
	u.Path = "/" + name
	db, err := store.Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		admin.Exec("DROP DATABASE " + name + " WITH (FORCE)")
		admin.Close()
	})
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return db
}

func count(t *testing.T, db *store.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPipeline(t *testing.T) {
	db := newDB(t)
	fake := newFakeCG()
	defer fake.Close()
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	client := cg.New(cg.Options{BaseURL: fake.URL, APIKey: apiKey, AuthHeader: "x-cg-pro-api-key", RatePerMin: 6000, Logger: log})
	ing := &ingest.Service{CG: client, DB: db, Network: "solana", Log: log}

	// 1. Window ingest on a pool whose DEX supports liquidity events.
	to := time.Now().UTC()
	from := to.Add(-3 * time.Hour)
	cov, err := ing.Window(ctx, poolA, from, to)
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{"candles_window", "candles_baseline", "trades", "liquidity_events", "token_snapshot", "benchmark_sol"} {
		if got := cov.Sources[src].Status; got != ingest.StatusOK {
			t.Errorf("source %s: status %q (%s), want ok", src, got, cov.Sources[src].Detail)
		}
	}
	if cov.Sources["liquidity_events"].Count != 5 {
		t.Errorf("liquidity events: got %d, want 5 (cursor paging across 3 pages)", cov.Sources["liquidity_events"].Count)
	}
	trades := count(t, db, `SELECT count(*) FROM trades WHERE pool=$1`, poolA)
	if trades < 150 || trades != cov.Sources["trades"].Count {
		t.Errorf("trades stored %d, coverage says %d, want ~180 across several pages", trades, cov.Sources["trades"].Count)
	}
	if n := count(t, db, `SELECT count(*) FROM trades WHERE pool=$1 AND anomalous`, poolA); n == 0 {
		t.Error("anomalous trades were not flagged")
	}
	if n := count(t, db, `SELECT count(*) FROM trades WHERE pool=$1 AND side='buy' AND price_usd=0.0110 AND base_amount=2000`, poolA); n == 0 {
		t.Error("buy trades should use the to-side price and amount")
	}
	// A missing candle every 7th interval must leave gaps, not zero candles.
	if n := count(t, db, `SELECT count(*) FROM candles WHERE pool=$1 AND v=0`, poolA); n != 0 {
		t.Errorf("found %d zero-volume candles", n)
	}

	// Idempotence: ingesting the same window again must not duplicate anything.
	if _, err := ing.Window(ctx, poolA, from, to); err != nil {
		t.Fatal(err)
	}
	if n := count(t, db, `SELECT count(*) FROM trades WHERE pool=$1`, poolA); n != trades {
		t.Errorf("re-ingest changed trade count %d -> %d", trades, n)
	}

	// 2. A pool on an unsupported DEX records that source as unsupported without failing the ingest.
	cov, err = ing.Window(ctx, poolB, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if got := cov.Sources["liquidity_events"].Status; got != ingest.StatusUnsupported {
		t.Errorf("poolB liquidity_events: %q, want unsupported", got)
	}
	if n := count(t, db, `SELECT count(*) FROM ingest_runs WHERE finished_at IS NOT NULL AND error IS NULL`); n != 3 {
		t.Errorf("ingest runs recorded: %d, want 3", n)
	}

	// 3. Watchtower snapshots both tracked pools in one multi-pool call.
	wt := &watchtower.Watchtower{CG: client, DB: db, Ingest: ing, Network: "solana", Every: time.Minute, TokenEvery: time.Hour, Log: log}
	if err := wt.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if n := count(t, db, `SELECT count(*) FROM pool_snapshots WHERE reserve_usd=250000.5`); n != 2 {
		t.Errorf("pool snapshots: %d, want 2", n)
	}
	// Window ingests snapshot the token too (once per second at most), so count tokens, not rows.
	if n := count(t, db, `SELECT count(DISTINCT mint) FROM token_snapshots WHERE holders_count=1234 AND top10_pct=41.5 AND top_holders IS NOT NULL AND holders_chart IS NOT NULL`); n != 2 {
		t.Errorf("tokens with full snapshots: %d, want 2", n)
	}

	// 4. Job queue: a good job completes, a bad one is requeued with its error recorded.
	okID, _ := db.Enqueue(ctx, worker.KindIngestWindow, worker.IngestWindowPayload{Pool: poolA, From: from, To: to})
	badID, _ := db.Enqueue(ctx, "nonsense", map[string]any{})
	w := &worker.Worker{DB: db, Ingest: ing, Log: log, Poll: time.Millisecond}
	for i := 0; i < 2; i++ {
		if found, err := w.RunOnce(ctx); err != nil || !found {
			t.Fatalf("RunOnce: found=%v err=%v", found, err)
		}
	}
	if st, _, _, _ := db.JobStatus(ctx, okID); st != "done" {
		t.Errorf("ingest job status %q, want done", st)
	}
	if st, lastErr, attempts, _ := db.JobStatus(ctx, badID); st != "queued" || attempts != 1 || !strings.Contains(lastErr, "unknown job kind") {
		t.Errorf("bad job: status=%q attempts=%d err=%q", st, attempts, lastErr)
	}

	// 5. HTTP API.
	srv := &httpapi.Server{DB: db, CG: client, Ingest: ing, Network: "solana", Log: log, RatePerMin: 100000, Burst: 1000}
	api := httptest.NewServer(srv.Handler())
	defer api.Close()
	get := func(path string, want int, out any) {
		t.Helper()
		resp, err := http.Get(api.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("GET %s: status %d, want %d: %s", path, resp.StatusCode, want, body)
		}
		if out != nil {
			if err := json.Unmarshal(body, out); err != nil {
				t.Fatalf("GET %s: %v: %s", path, err, body)
			}
		}
	}

	var health struct {
		Status string `json:"status"`
		DBOK   bool   `json:"db_ok"`
	}
	get("/v1/health", 200, &health)
	if health.Status != "ok" || !health.DBOK {
		t.Errorf("health: %+v", health)
	}

	var search struct {
		Results []struct {
			Mint, Symbol string
			TopPool      string `json:"top_pool"`
		} `json:"results"`
	}
	get("/v1/search?q=aaa", 200, &search)
	if len(search.Results) != 2 || search.Results[0].Mint != mintA || search.Results[0].TopPool != poolA {
		t.Errorf("search: %+v", search.Results)
	}
	get("/v1/search?q=a", 400, nil)

	var trending struct {
		Pools []struct {
			Pool           string
			PriceChange24h *float64 `json:"price_change_24h"`
		}
	}
	get("/v1/trending", 200, &trending)
	if len(trending.Pools) != 2 || trending.Pools[0].PriceChange24h == nil || *trending.Pools[0].PriceChange24h != -12.5 {
		t.Errorf("trending: %+v", trending.Pools)
	}

	var tok struct {
		Token   struct{ Mint, Symbol string }
		Pools   []struct{ Address, Dex string }
		Tracked bool
		Latest  *struct {
			ReserveUSD float64 `json:"reserve_usd"`
		} `json:"latest_snapshot"`
	}
	get("/v1/tokens/"+mintA, 200, &tok)
	if tok.Token.Mint != mintA || len(tok.Pools) != 1 || !tok.Tracked || tok.Latest == nil || tok.Latest.ReserveUSD != 250000.5 {
		t.Errorf("token: %+v", tok)
	}

	var cd struct {
		Candles []struct{ TS int64 } `json:"candles"`
		Cov     struct {
			Gaps []struct{ From, To int64 } `json:"gaps"`
		} `json:"coverage"`
	}
	q := fmt.Sprintf("/v1/pools/%s/candles?tf=m5&from=%d&to=%d", poolA, to.Add(-2*time.Hour).Unix(), to.Add(-30*time.Minute).Unix())
	get(q, 200, &cd)
	if len(cd.Candles) < 15 || len(cd.Cov.Gaps) == 0 {
		t.Errorf("candles: %d returned, %d gaps; want >=15 candles and at least one gap", len(cd.Candles), len(cd.Cov.Gaps))
	}
	before := fake.ohlcvCalls.Load()
	get(q, 200, nil) // second identical request must be served from Postgres
	if fake.ohlcvCalls.Load() != before {
		t.Error("repeat candle request hit CoinGecko again; coverage cache is not working")
	}
	get("/v1/pools/"+poolA+"/candles?tf=m7", 400, nil)
	get("/v1/pools/NoSuchPool/candles", 404, nil)

	var apiErr struct {
		Error struct{ Code, Message string }
	}
	get("/v1/nope", 404, &apiErr)
	if apiErr.Error.Code != "not_found" {
		t.Errorf("error shape: %+v", apiErr)
	}
	// 6. Investigation: create -> worker -> findings -> evidence -> bundle -> stream.
	srv.Investigate = &investigate.Service{DB: db, Ingest: ing, Network: "solana", Log: log}
	w.Investigate = srv.Investigate
	post := func(path, body string, want int, out any) {
		t.Helper()
		resp, err := http.Post(api.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("POST %s: status %d, want %d: %s", path, resp.StatusCode, want, raw)
		}
		if out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				t.Fatalf("POST %s: %v: %s", path, err, raw)
			}
		}
	}
	toT := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	fromT := toT.Add(-3 * time.Hour)
	reqBody := fmt.Sprintf(`{"pool":%q,"window_start":%q,"window_end":%q}`, poolA, fromT.Format(time.RFC3339), toT.Format(time.RFC3339))
	var created, again struct {
		ID       string
		Status   string
		Existing bool
	}
	post("/v1/investigations", reqBody, 202, &created)
	post("/v1/investigations", reqBody, 202, &again)
	if created.Status != "queued" || created.Existing || !again.Existing || again.ID != created.ID {
		t.Errorf("create/idempotency: first %+v, repeat %+v", created, again)
	}
	post("/v1/investigations", fmt.Sprintf(`{"pool":%q,"window_start":%q,"window_end":%q}`, poolA, toT.Add(-time.Minute).Format(time.RFC3339), toT.Format(time.RFC3339)), 400, nil)
	post("/v1/investigations", `{"pool":"x","bogus":1}`, 400, nil)
	post("/v1/investigations", `{}`, 400, nil)
	get("/v1/investigations/not-a-uuid", 404, nil)

	if found, err := w.RunOnce(ctx); err != nil || !found {
		t.Fatalf("investigation job: found=%v err=%v", found, err)
	}
	type findingView struct {
		ID, Kind     string
		Measured     bool
		Observations []string
		Metrics      map[string]any
	}
	var inv struct {
		Status     string
		Error      *string
		BundleHash *string `json:"bundle_hash"`
		Findings   []findingView
		Skipped    []struct{ Kind, Reason string }
	}
	get("/v1/investigations/"+created.ID, 200, &inv)
	if inv.Status != "ready" {
		t.Fatalf("investigation status %q, error %v", inv.Status, inv.Error)
	}
	byKind := map[string]findingView{}
	for _, f := range inv.Findings {
		byKind[f.Kind] = f
	}
	for _, k := range []string{"price_crash", "volume_spike", "liquidity_removal", "sell_pressure", "liquidity_price_ordering", "market_relative", "token_context", "data_quality"} {
		if _, ok := byKind[k]; !ok {
			t.Errorf("missing finding %q; got %d findings, skipped %+v", k, len(inv.Findings), inv.Skipped)
		}
	}
	num := func(f findingView, key string) float64 { v, _ := f.Metrics[key].(float64); return v }
	if d := num(byKind["price_crash"], "depth_pct"); d < 50 {
		t.Errorf("crash depth %.1f%%, want >= 50", d)
	}
	if m := num(byKind["volume_spike"], "multiple_of_baseline"); m < 10 {
		t.Errorf("volume multiple %.1f, want >= 10", m)
	}
	if !byKind["liquidity_removal"].Measured || num(byKind["liquidity_removal"], "removed_usd") < 200000 {
		t.Errorf("liquidity removal: %+v", byKind["liquidity_removal"])
	}
	if first, _ := byKind["liquidity_price_ordering"].Metrics["liquidity_first"].(bool); !first {
		t.Errorf("liquidity was pulled before price fell; ordering finding says %+v", byKind["liquidity_price_ordering"].Metrics)
	}
	if s := num(byKind["sell_pressure"], "top5_sell_share"); s < 0.9 {
		t.Errorf("top-5 sell share %.2f, want ~1 (two wallets sold everything)", s)
	}
	if c, _ := byKind["market_relative"].Metrics["classification"].(string); c != "token_specific" {
		t.Errorf("market-relative classification %q, want token_specific", c)
	}
	skipped := map[string]string{}
	for _, s := range inv.Skipped {
		skipped[s.Kind] = s.Reason
	}
	for _, k := range []string{"reserve_drop", "holder_drain", "holder_concentration_shift"} {
		if skipped[k] == "" {
			t.Errorf("%s should be skipped with a reason, skipped=%v", k, skipped)
		}
	}

	// Evidence: a finding's observations resolve to raw rows.
	var evd struct {
		Observations []struct{ ID, Kind string }
		Missing      []string
	}
	get("/v1/investigations/"+created.ID+"/evidence?finding="+byKind["price_crash"].ID, 200, &evd)
	if len(evd.Observations) != 2 || evd.Observations[0].Kind != "candle" || len(evd.Missing) != 0 {
		t.Errorf("crash evidence: %+v", evd)
	}
	get("/v1/investigations/"+created.ID+"/evidence?finding=nope", 404, nil)
	get("/v1/investigations/"+created.ID+"/evidence", 400, nil)

	// Bundle: canonical bytes whose SHA-256 is the recorded hash.
	resp, err := http.Get(api.URL + "/v1/investigations/" + created.ID + "/bundle")
	if err != nil {
		t.Fatal(err)
	}
	bundle, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	sum := sha256.Sum256(bundle)
	if got := fmt.Sprintf("%x", sum[:]); inv.BundleHash == nil || got != *inv.BundleHash || got != resp.Header.Get("X-Bundle-SHA256") {
		t.Errorf("bundle hash %s, recorded %v, header %s", got, inv.BundleHash, resp.Header.Get("X-Bundle-SHA256"))
	}
	if again, err := canonjson.Canonicalize(bundle); err != nil || !bytes.Equal(again, bundle) {
		t.Errorf("bundle is not canonical JSON (err %v)", err)
	}
	var bd struct {
		Schema       string
		Datasets     map[string]struct{ Count int }
		Observations []struct{ ID string }
	}
	if err := json.Unmarshal(bundle, &bd); err != nil || bd.Schema != "blackbox.bundle/1" || bd.Datasets["trades"].Count < 150 || len(bd.Observations) == 0 {
		t.Errorf("bundle content: err=%v %+v", err, bd.Schema)
	}

	// Stream: every finding is replayed, then done.
	resp, err = http.Get(api.URL + "/v1/investigations/" + created.ID + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	sse, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if n := strings.Count(string(sse), "event: finding"); n != len(inv.Findings) || !strings.Contains(string(sse), "event: done") || !strings.Contains(string(sse), `"status":"ready"`) {
		t.Errorf("stream: status %d, %d finding events (want %d), done=%v, body %.300q", resp.StatusCode, n, len(inv.Findings), strings.Contains(string(sse), "event: done"), sse)
	}

	// Recent investigations list for the home screen.
	var list struct {
		Investigations []struct {
			ID         string
			Symbol     string
			Findings   int
			CrashDepth *float64 `json:"crash_depth_pct"`
		}
	}
	get("/v1/investigations?limit=5", 200, &list)
	if len(list.Investigations) == 0 || list.Investigations[0].Findings == 0 || list.Investigations[0].Symbol == "" {
		t.Errorf("investigation list: %+v", list.Investigations)
	}
	get("/v1/investigations?limit=0", 400, nil)

	// Auto window finds the crash on its own.
	var auto struct {
		ID          string
		WindowStart time.Time `json:"window_start"`
	}
	post("/v1/investigations", fmt.Sprintf(`{"pool":%q,"auto":true}`, poolA), 202, &auto)
	if auto.ID == "" || !auto.WindowStart.Before(fake.crashStart) {
		t.Errorf("auto window starts %s, want before the crash at %s", auto.WindowStart, fake.crashStart)
	}

}

// TestBadKey confirms an invalid API key surfaces as an upstream error, not a crash or empty result.
func TestBadKey(t *testing.T) {
	fake := newFakeCG()
	defer fake.Close()
	client := cg.New(cg.Options{BaseURL: fake.URL, APIKey: "wrong", RatePerMin: 6000, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	_, err := client.Pool(context.Background(), "solana", poolA)
	if ae, ok := err.(*cg.APIError); !ok || ae.Status != 401 {
		t.Fatalf("got %v, want APIError 401", err)
	}
}
