package e2e

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/tobibamidele/blackbox/internal/cg"
	"github.com/tobibamidele/blackbox/internal/corpus"
	"github.com/tobibamidele/blackbox/internal/httpapi"
	"github.com/tobibamidele/blackbox/internal/ingest"
	"github.com/tobibamidele/blackbox/internal/investigate"
	"github.com/tobibamidele/blackbox/internal/lookalike"
	"github.com/tobibamidele/blackbox/internal/store"
)

// synthCandles builds 100 hourly candles ending at the current hour from a price function of the hour index.
func synthCandles(price func(i int) float64, volume func(i int) float64) []store.Candle {
	base := time.Now().UTC().Truncate(time.Hour).Add(-400 * time.Hour)
	var cs []store.Candle
	for i := 0; i < 100; i++ {
		o, c := price(max(i-1, 0)), price(i)
		cs = append(cs, store.Candle{TS: base.Add(time.Duration(i) * time.Hour), O: o, H: math.Max(o, c) * 1.002, L: math.Min(o, c) * 0.998, C: c, V: volume(i)})
	}
	return cs
}

// TestLookalikes builds a corpus from the (fake) market, adds two synthetic historical crashes with known aftermaths, and checks
// that an investigation's lookalikes rank the identical crash first, a sudden crash next and a slow bleed last, with the outcome
// distribution computed from events that have forward data.
func TestLookalikes(t *testing.T) {
	db := newDB(t)
	fake := newFakeCG()
	defer fake.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := context.Background()
	client := cg.New(cg.Options{BaseURL: fake.URL, APIKey: apiKey, RatePerMin: 60000, Logger: log})
	ing := &ingest.Service{CG: client, DB: db, Network: "solana", Log: log}

	// 1. Corpus build: both fake pools contain the scripted crash; reruns are skipped, not duplicated.
	cb := &corpus.Builder{CG: client, DB: db, Ingest: ing, Network: "solana", Log: log}
	st, err := cb.Build(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if st.PoolsScanned != 2 || st.Events < 2 || st.Failures != 0 {
		t.Fatalf("first build: %+v", st)
	}
	n1, _ := db.EventCount(ctx)
	if st2, _ := cb.Build(ctx, 10); st2.PoolsSkipped != 2 {
		t.Errorf("second build should skip recently scanned pools: %+v", st2)
	}
	if n2, _ := db.EventCount(ctx); n2 != n1 {
		t.Errorf("rebuild changed event count %d -> %d", n1, n2)
	}

	// 2. Two synthetic historical crashes with known aftermaths: a sudden 60% drop that later recovers 50%, and a ten-hour bleed that keeps falling.
	for _, p := range []string{"SynthSudden", "SynthSlow"} {
		if err := db.UpsertTokenPool(ctx, store.Token{Mint: "mint" + p, Symbol: p}, store.Pool{Address: p, Network: "solana", TokenMint: "mint" + p}); err != nil {
			t.Fatal(err)
		}
	}
	wobble := func(i int) float64 { return 0.005 * math.Sin(float64(i)) }
	sudden := synthCandles(func(i int) float64 {
		switch {
		case i < 60:
			return 1 + wobble(i)
		case i < 84:
			return 0.4 + 0.2*float64(i-60)/24
		}
		return 0.6
	}, func(i int) float64 {
		if i == 60 {
			return 10000
		}
		return 600
	})
	slow := synthCandles(func(i int) float64 {
		switch {
		case i < 50:
			return 1 + wobble(i)
		case i < 60:
			return 1 - 0.6*float64(i-49)/10
		case i < 84:
			return 0.4 - 0.08*float64(i-60)/24
		}
		return 0.32
	}, func(i int) float64 { return 600 })
	for _, s := range []struct {
		pool      string
		cs        []store.Candle
		peak, low int
	}{{"SynthSudden", sudden, 59, 60}, {"SynthSlow", slow, 49, 59}} {
		e, err := lookalike.Extract(s.cs, s.cs[s.peak].TS, s.cs[s.low].TS, s.cs[s.peak].C)
		if err != nil {
			t.Fatal(err)
		}
		e.Pool, e.TokenMint, e.Symbol = s.pool, "mint"+s.pool, s.pool
		if err := db.UpsertEvent(ctx, *e); err != nil {
			t.Fatal(err)
		}
		if !e.Fwd24h.Valid {
			t.Fatalf("%s: forward return should exist (24h of data after the trough)", s.pool)
		}
	}

	// 3. Investigate the fake pool's crash and ask for lookalikes over HTTP.
	svc := &investigate.Service{DB: db, Ingest: ing, Network: "solana", Log: log}
	to := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	id, _, _, err := svc.Create(ctx, poolA, to.Add(-3*time.Hour), to)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Run(ctx, id); err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer((&httpapi.Server{DB: db, CG: client, Ingest: ing, Investigate: svc, Network: "solana", Log: log, RatePerMin: 100000, Burst: 1000}).Handler())
	defer api.Close()
	get := func(path string, want int, out any) {
		t.Helper()
		resp, err := http.Get(api.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("GET %s: %d, want %d: %s", path, resp.StatusCode, want, b)
		}
		if out != nil {
			if err := json.Unmarshal(b, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	var sim struct {
		Reference struct {
			PricePath []float64 `json:"price_path"`
		}
		Matches []struct {
			Pool       string
			Similarity float64
			Fwd        map[string]*float64
			PricePath  []float64 `json:"price_path"`
		}
		Distribution map[string]struct {
			Count  int
			Median *float64
		}
		CorpusSize int `json:"corpus_size"`
		Reason     string
	}
	get("/v1/investigations/"+id+"/similar?k=10", 200, &sim)
	if sim.Reason != "" || len(sim.Reference.PricePath) != lookalike.PathLen {
		t.Fatalf("reason %q, reference path %d points", sim.Reason, len(sim.Reference.PricePath))
	}
	// Corpus: pool B's identical crash, the two synthetic ones. Pool A's own events are excluded as the same crash.
	if len(sim.Matches) != 3 {
		t.Fatalf("got %d matches, want 3 (poolB, SynthSudden, SynthSlow): %+v", len(sim.Matches), sim.Matches)
	}
	order := []string{sim.Matches[0].Pool, sim.Matches[1].Pool, sim.Matches[2].Pool}
	if order[0] != poolB || order[1] != "SynthSudden" || order[2] != "SynthSlow" {
		t.Errorf("ranking %v (similarities %.3f, %.3f, %.3f), want [poolB SynthSudden SynthSlow]", order, sim.Matches[0].Similarity, sim.Matches[1].Similarity, sim.Matches[2].Similarity)
	}
	if sim.Matches[0].Similarity < 0.7 || len(sim.Matches[0].PricePath) != lookalike.PathLen {
		t.Errorf("identical crash similarity %.3f, path %d points", sim.Matches[0].Similarity, len(sim.Matches[0].PricePath))
	}
	// Only the two synthetic events have a 24h aftermath (+50% and -20%); the median of those is +15%.
	d24 := sim.Distribution["h24"]
	if d24.Count != 2 || d24.Median == nil || math.Abs(*d24.Median-0.15) > 0.03 {
		t.Errorf("24h distribution %+v, want 2 events with median near 0.15", d24)
	}
	if sim.Matches[0].Fwd["h24"] != nil {
		t.Error("a crash from minutes ago cannot have a 24h aftermath yet")
	}

	var evs struct{ Events []struct{ Pool string } }
	get("/v1/events?min_drawdown=0.3", 200, &evs)
	if len(evs.Events) < 4 {
		t.Errorf("corpus browser returned %d events, want at least 4", len(evs.Events))
	}
	get("/v1/events?min_drawdown=2", 400, nil)
	get("/v1/investigations/"+id+"/similar?k=99", 400, nil)
}
