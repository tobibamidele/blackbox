package e2e

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/tobibamidele/blackbox/internal/agent"
	"github.com/tobibamidele/blackbox/internal/cg"
	"github.com/tobibamidele/blackbox/internal/corpus"
	"github.com/tobibamidele/blackbox/internal/httpapi"
	"github.com/tobibamidele/blackbox/internal/ingest"
	"github.com/tobibamidele/blackbox/internal/investigate"
	"github.com/tobibamidele/blackbox/internal/llm"
)

// TestDumpFixtures writes real API responses for the web app's tests. It is skipped unless DUMP_FIXTURES names a directory:
//
//	DUMP_FIXTURES=../web/src/fixtures E2E_DATABASE_URL=... go test ./e2e -run TestDumpFixtures
//
// The scenario is the full product path: corpus, an investigation with an agent report that survived one verifier rejection,
// then every endpoint the UI reads. The UI tests replay these bytes, so the frontend is checked against what the server really sends.
func TestDumpFixtures(t *testing.T) {
	dir := os.Getenv("DUMP_FIXTURES")
	if dir == "" {
		t.Skip("DUMP_FIXTURES not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	db := newDB(t)
	fake := newFakeCG()
	defer fake.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := context.Background()
	client := cg.New(cg.Options{BaseURL: fake.URL, APIKey: apiKey, RatePerMin: 60000, Logger: log})
	ing := &ingest.Service{CG: client, DB: db, Network: "solana", Log: log}
	if _, err := (&corpus.Builder{CG: client, DB: db, Ingest: ing, Network: "solana", Log: log}).Build(ctx, 10); err != nil {
		t.Fatal(err)
	}
	sh := newAnthropicShim(&brain{mode: "repair"})
	defer sh.Close()
	model, err := llm.New(llm.Config{Provider: "anthropic", APIKey: llmKey, BaseURL: sh.URL})
	if err != nil {
		t.Fatal(err)
	}
	svc := &investigate.Service{DB: db, Ingest: ing, Network: "solana", Log: log, Analyst: &agent.Agent{LLM: model, Log: log}}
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

	fetch := func(path string) ([]byte, http.Header) {
		t.Helper()
		resp, err := http.Get(api.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("GET %s: %d %s", path, resp.StatusCode, b)
		}
		return b, resp.Header
	}
	write := func(name string, b []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dump := func(name, path string) []byte { b, _ := fetch(path); write(name, b); return b }

	invJSON := dump("investigation.json", "/v1/investigations/"+id)
	var inv struct {
		Coverage struct {
			WindowTF string `json:"window_tf"`
		}
		Findings []struct{ ID, Kind string }
	}
	if err := json.Unmarshal(invJSON, &inv); err != nil {
		t.Fatal(err)
	}
	var crashID string
	for _, f := range inv.Findings {
		if f.Kind == "price_crash" {
			crashID = f.ID
		}
	}
	dump("evidence.json", "/v1/investigations/"+id+"/evidence?finding="+crashID)
	dump("similar.json", "/v1/investigations/"+id+"/similar?k=10")
	dump("list.json", "/v1/investigations?limit=30")
	dump("trending.json", "/v1/trending")
	dump("search.json", "/v1/search?q=aaa")
	dump("events.json", "/v1/events?min_drawdown=0.3&limit=100")
	dump("candles.json", "/v1/pools/"+poolA+"/candles?tf="+inv.Coverage.WindowTF+"&from="+itoa(to.Add(-4*time.Hour).Unix())+"&to="+itoa(to.Add(30*time.Minute).Unix()))
	bundle, hdr := fetch("/v1/investigations/" + id + "/bundle")
	write("bundle.bin", bundle)
	b, _ := fetch("/v1/investigations/" + id + "/stream")
	write("stream.txt", b)
	meta, _ := json.Marshal(map[string]any{"id": id, "pool": poolA, "crashFindingId": crashID, "bundleHash": hdr.Get("X-Bundle-SHA256"), "windowTF": inv.Coverage.WindowTF})
	write("meta.json", meta)
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
