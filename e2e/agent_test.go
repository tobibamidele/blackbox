package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/tobibamidele/blackbox/internal/agent"
	"github.com/tobibamidele/blackbox/internal/canonjson"
	"github.com/tobibamidele/blackbox/internal/cg"
	"github.com/tobibamidele/blackbox/internal/ingest"
	"github.com/tobibamidele/blackbox/internal/investigate"
	"github.com/tobibamidele/blackbox/internal/llm"
)

// TestAgentProviders runs the full investigation, including the agent and verifier, once per provider adapter.
// Each run first submits a report that breaks the rules (intent language, a wrong number), must be told what to fix,
// and then submits a good one. A final case never fixes its report and must end report_failed with findings intact.
func TestAgentProviders(t *testing.T) {
	db := newDB(t)
	fake := newFakeCG()
	defer fake.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := cg.New(cg.Options{BaseURL: fake.URL, APIKey: apiKey, RatePerMin: 6000, Logger: log})
	ing := &ingest.Service{CG: client, DB: db, Network: "solana", Log: log}
	ctx := context.Background()

	cases := []struct {
		name, mode string
		shim       func(*brain) *shim
		cfg        func(url string) llm.Config
		wantReady  bool
	}{
		{"anthropic", "repair", newAnthropicShim, func(u string) llm.Config { return llm.Config{Provider: "anthropic", APIKey: llmKey, BaseURL: u} }, true},
		{"openrouter", "repair", newOpenAIShim, func(u string) llm.Config {
			return llm.Config{Provider: "openrouter", APIKey: llmKey, Model: "test-model", BaseURL: u}
		}, true},
		{"gemini", "repair", newGeminiShim, func(u string) llm.Config {
			return llm.Config{Provider: "gemini", APIKey: llmKey, Model: "test-model", BaseURL: u}
		}, true},
		{"never-fixes", "bad", newAnthropicShim, func(u string) llm.Config { return llm.Config{Provider: "anthropic", APIKey: llmKey, BaseURL: u} }, false},
	}
	for k, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sh := tc.shim(&brain{mode: tc.mode})
			defer sh.Close()
			model, err := llm.New(tc.cfg(sh.URL))
			if err != nil {
				t.Fatal(err)
			}
			svc := &investigate.Service{DB: db, Ingest: ing, Network: "solana", Log: log, Analyst: &agent.Agent{LLM: model, Log: log}}

			to := time.Now().UTC().Add(-time.Duration(k+1) * time.Minute).Truncate(time.Second) // distinct window per case
			id, _, _, err := svc.Create(ctx, poolA, to.Add(-3*time.Hour), to)
			if err != nil {
				t.Fatal(err)
			}
			if err := svc.Run(ctx, id); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if len(sh.failures) > 0 {
				t.Fatalf("provider protocol violations: %v", sh.failures)
			}

			inv, err := db.GetInvestigation(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			fs, _ := db.Findings(ctx, id)
			if len(fs) == 0 || len(inv.BundleHash) == 0 {
				t.Fatalf("findings (%d) and bundle must survive an agent outcome", len(fs))
			}

			if !tc.wantReady {
				if inv.Status != "report_failed" || !strings.Contains(inv.Error, "rejected by the verifier") || !strings.Contains(strings.ToLower(inv.Error), "rug pull") || len(inv.Report) != 0 {
					t.Fatalf("status %q, error %q, report %q", inv.Status, inv.Error, inv.Report)
				}
				return
			}
			if inv.Status != "ready" {
				t.Fatalf("status %q: %s", inv.Status, inv.Error)
			}
			var rep struct {
				Schema, Provider, Model, Headline string
				BundleHash                        string `json:"bundle_hash"`
				Timeline                          []struct{ TS, Description string }
				SkippedChecks                     []struct{ Kind string } `json:"skipped_checks"`
				Trace                             struct {
					Steps          int
					SubmitAttempts int            `json:"submit_attempts"`
					ToolCalls      map[string]int `json:"tool_calls"`
				}
			}
			if err := json.Unmarshal(inv.Report, &rep); err != nil {
				t.Fatal(err)
			}
			if rep.Schema != agent.ReportSchema || rep.BundleHash != fmt.Sprintf("%x", inv.BundleHash) || rep.Provider != model.Name() || rep.Headline == "" || len(rep.Timeline) != 3 {
				t.Errorf("report: %+v", rep)
			}
			if rep.Trace.SubmitAttempts != 2 || rep.Trace.ToolCalls["get_findings"] != 1 || rep.Trace.ToolCalls["get_trades"] != 1 || rep.Trace.ToolCalls["get_holders"] != 1 || rep.Trace.ToolCalls["submit_report"] != 2 {
				t.Errorf("trace: %+v", rep.Trace)
			}
			if len(rep.SkippedChecks) == 0 {
				t.Error("skipped checks must be added by code so the model cannot hide them")
			}
			if c, err := canonjson.Canonicalize(inv.Report); err != nil || fmt.Sprintf("%x", canonjson.Hash(c)) != fmt.Sprintf("%x", inv.ReportHash) {
				t.Errorf("report hash does not match the canonical report (err %v)", err)
			}

			// The event log tells the story the UI streams: a rejected submission, then an accepted one, then the report.
			evs, _ := db.EventsSince(ctx, id, 0)
			var verifier []bool
			var sawReport bool
			for _, e := range evs {
				if e.Kind == "report" {
					sawReport = true
				}
				var d struct {
					Type string
					OK   bool
				}
				if e.Kind == "agent_step" && json.Unmarshal(e.Data, &d) == nil && d.Type == "verifier" {
					verifier = append(verifier, d.OK)
				}
			}
			if len(verifier) != 2 || verifier[0] || !verifier[1] || !sawReport {
				t.Errorf("verifier events %v, report event %v", verifier, sawReport)
			}
		})
	}
}
