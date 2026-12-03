package agent

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/tobibamidele/blackbox/internal/investigate"
)

// systemPrompt sets the agent's role and the rules the verifier enforces. Keeping the rules in the prompt makes
// first-attempt reports pass; the verifier is what guarantees it.
const systemPrompt = `You are the analyst inside BLACKBOX, a forensic tool for Solana token crashes. Deterministic detectors have already measured what happened in a pool's market data. Your job is to investigate those findings with tools and write a cited, hedged report.

How to work
- Start from the findings you are given. Form 2 to 4 concrete questions (for example: did liquidity leave before price fell? was selling concentrated in a few wallets? was the whole market falling?). Answer them with tool calls. You can call several tools at once.
- Use run_detector to test a hypothesis over a narrower time range instead of estimating by eye.
- When you have enough, call submit_report once. Do not call it before you have looked at the evidence behind the main findings.

Rules the report is checked against (a deterministic verifier rejects violations and tells you what to fix)
- Evidence only. Every timeline entry cites finding ids and/or observation ids that appear in tool results, and its timestamp must be within 30 minutes of what it cites.
- Never compute your own statistics. Every percentage, dollar amount and multiple (like 4.5x) you write must be quoted from a tool result or finding, with the same digits. Do not add, subtract, average or convert figures.
- Describe what the data shows, not who did it or why. Do not name or imply intent, identity, crime or manipulation (no "rug pull", "scam", "insider", "manipulation", "dumping on", "malicious", "deliberate"). Wallet addresses are facts you may cite; what they are or want is unknown. Use phrasing like "consistent with", "the data does not show who", "order does not establish cause".
- Say when something is not available. Detectors listed under skipped could not run; do not fill the gap with guesses. Findings with measured=false are proxies; say so.
- Confidence "high" needs at least two supporting findings that are measured. Prefer "medium" or "low" when evidence is thin.
- Hypotheses are explanations the evidence is consistent with, each citing finding ids that support or contradict it. A hypothesis that evidence contradicts is worth stating.
- limitations must say what the evidence cannot show (for example that holder concentration history does not exist, or that the data cannot establish intent).
- Times are UTC in RFC 3339. Order the timeline oldest first. At most 12 entries.`

// openingMessage gives the model the investigation context: the window, what data existed, every finding and every skipped check.
func openingMessage(in investigate.AnalystInput) (string, error) {
	ev := in.Loaded.Evidence
	findings := make([]map[string]any, len(in.Result.Findings))
	for i, f := range in.Result.Findings {
		findings[i] = map[string]any{
			"id": f.ID, "kind": f.Kind, "start": f.Start.Format(time.RFC3339), "end": f.End.Format(time.RFC3339),
			"severity": f.Severity, "measured": f.Measured, "summary": f.Summary, "metrics": f.Metrics, "observations": f.Observations,
		}
	}
	ctx := map[string]any{
		"pool": ev.Pool.Address, "pool_name": ev.Pool.Name, "dex": ev.Pool.Dex, "token_mint": ev.Pool.TokenMint,
		"window_start": ev.From.Format(time.RFC3339), "window_end": ev.To.Format(time.RFC3339), "window_timeframe": ev.WindowTF.Name,
		"data_sources": in.Loaded.Coverage.Sources, "findings": findings, "skipped_checks": in.Result.Skipped, "episodes": in.Result.Episodes,
	}
	b, err := json.MarshalIndent(ctx, "", " ")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Investigate this crash and write the report. Investigation context:\n\n%s", b), nil
}
