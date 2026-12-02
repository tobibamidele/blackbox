// Package e2e exercises the whole data path against a real Postgres and an in-process fake CoinGecko:
// ingest -> storage -> watchtower -> job queue -> HTTP API. It needs a Postgres server; set
// E2E_DATABASE_URL (any database on the server, e.g. postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable)
// and the test creates and drops its own database. Without it the test is skipped.
package e2e

import (
	"context"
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

	"github.com/tobibamidele/blackbox/internal/cg"
	"github.com/tobibamidele/blackbox/internal/httpapi"
	"github.com/tobibamidele/blackbox/internal/ingest"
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
	if trades < 80 || trades != cov.Sources["trades"].Count {
		t.Errorf("trades stored %d, coverage says %d, want ~90 across several pages", trades, cov.Sources["trades"].Count)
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
	if n := count(t, db, `SELECT count(*) FROM token_snapshots WHERE holders_count=1234 AND top10_pct=41.5 AND top_holders IS NOT NULL AND holders_chart IS NOT NULL`); n != 2 {
		t.Errorf("token snapshots: %d, want 2 (not duplicated by the tick, they are fresh)", n)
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
	srv := &httpapi.Server{DB: db, CG: client, Ingest: ing, Network: "solana", Log: log}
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
