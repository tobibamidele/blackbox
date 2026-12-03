// Package agent is BLACKBOX's investigation agent: a tool-calling loop over an investigation's evidence that
// ends in a report checked by a deterministic verifier. It is written against the provider-neutral llm.Client,
// so it runs unchanged on Anthropic, Gemini or any OpenAI-compatible service such as OpenRouter.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/tobibamidele/blackbox/internal/detect"
	"github.com/tobibamidele/blackbox/internal/investigate"
	"github.com/tobibamidele/blackbox/internal/llm"
)

// ReportSchema versions the stored report layout.
const ReportSchema = "blackbox.report/1"

// Agent implements investigate.Analyst.
type Agent struct {
	LLM llm.Client
	Log *slog.Logger

	// MaxSteps bounds model turns (default 12). The last three are forced to call submit_report.
	MaxSteps int
	// MaxRepairs is how many times a rejected report is sent back for fixing (default 2, so 3 attempts).
	MaxRepairs int
	// TokenBudget bounds total input+output tokens for one run (default 250000).
	TokenBudget int
	// MaxToolChars truncates each tool result (default 14000).
	MaxToolChars int
}

var _ investigate.Analyst = (*Agent)(nil)

func (a *Agent) defaults() (steps, repairs, budget, toolChars int) {
	steps, repairs, budget, toolChars = a.MaxSteps, a.MaxRepairs, a.TokenBudget, a.MaxToolChars
	if steps == 0 {
		steps = 12
	}
	if repairs == 0 {
		repairs = 2
	}
	if budget == 0 {
		budget = 250000
	}
	if toolChars == 0 {
		toolChars = 14000
	}
	return
}

// Analyze runs the loop and returns the stored report document.
func (a *Agent) Analyze(ctx context.Context, in investigate.AnalystInput) (json.RawMessage, error) {
	maxSteps, maxRepairs, budget, toolChars := a.defaults()
	log := a.Log
	if log == nil {
		log = slog.Default()
	}
	tb := &toolbox{l: in.Loaded, res: in.Result, from: in.Loaded.Evidence.From, to: in.Loaded.Evidence.To}
	env := VerifyEnv{From: tb.from, To: tb.to, Findings: map[string]detect.Finding{}, Resolve: func(ref string) (investigate.Obs, bool) {
		o, _ := in.Loaded.Resolve([]string{ref})
		if len(o) == 0 {
			return investigate.Obs{}, false
		}
		return o[0], true
	}}
	for _, f := range in.Result.Findings {
		env.Findings[f.ID] = f
	}

	opening, err := openingMessage(in)
	if err != nil {
		return nil, err
	}
	msgs := []llm.Message{{Role: "user", Parts: []llm.Part{{Type: llm.PartText, Text: opening}}}}
	tools := definitions()

	var tokensIn, tokensOut, attempts, nudges int
	used := map[string]int{}
	var lastErrors []string

	for step := 1; step <= maxSteps; step++ {
		req := llm.Request{System: systemPrompt, Messages: msgs, Tools: tools, MaxTokens: 4096}
		if step > maxSteps-3 { // out of research steps: the model must now submit
			req.Choice = llm.Choice{Mode: "tool", Name: SubmitTool}
		}
		resp, err := a.LLM.Chat(ctx, req)
		if err != nil {
			return nil, fmt.Errorf("%s (%s) step %d: %w", a.LLM.Name(), a.LLM.Model(), step, err)
		}
		tokensIn += resp.Usage.InputTokens
		tokensOut += resp.Usage.OutputTokens
		if tokensIn+tokensOut > budget {
			return nil, fmt.Errorf("token budget of %d exceeded at step %d", budget, step)
		}
		msgs = append(msgs, resp.Message)
		if t := strings.TrimSpace(resp.Message.Text()); t != "" {
			in.Emit("agent_step", map[string]any{"step": step, "type": "assistant_text", "text": truncate(t, 600)})
		}

		calls := resp.Message.ToolCalls()
		if len(calls) == 0 {
			// The model answered in prose. Remind it of the contract, a limited number of times.
			if nudges++; nudges > 2 {
				return nil, fmt.Errorf("the model did not call submit_report (stop reason %q)", resp.Stop)
			}
			msgs = append(msgs, llm.Message{Role: "user", Parts: []llm.Part{{Type: llm.PartText,
				Text: "Continue by calling tools, or call submit_report if you have enough evidence. A plain-text answer is not accepted."}}})
			continue
		}

		var results []llm.Part
		var accepted json.RawMessage
		for _, c := range calls {
			used[c.Name]++
			in.Emit("agent_step", map[string]any{"step": step, "type": "tool_call", "name": c.Name, "args": json.RawMessage(argsOrEmpty(c.Args))})
			res := llm.Part{Type: llm.PartToolResult, CallID: c.CallID, Name: c.Name}

			if c.Name == SubmitTool {
				var rep Report
				if err := json.Unmarshal(c.Args, &rep); err != nil {
					lastErrors = []string{"the report is not valid JSON for the schema: " + err.Error()}
				} else {
					lastErrors = Verify(rep, env)
				}
				if len(lastErrors) == 0 {
					doc, err := a.finalize(in, rep, tokensIn, tokensOut, step, attempts+1, used)
					if err != nil {
						return nil, err
					}
					in.Emit("agent_step", map[string]any{"step": step, "type": "verifier", "ok": true})
					accepted = doc
					res.Content = "accepted"
				} else {
					attempts++
					in.Emit("agent_step", map[string]any{"step": step, "type": "verifier", "ok": false, "errors": lastErrors})
					if attempts > maxRepairs {
						return nil, &investigate.ReportRejected{Reasons: lastErrors}
					}
					res.IsError = true
					res.Content = "The report was rejected. Fix every problem below and call submit_report again:\n- " + strings.Join(lastErrors, "\n- ")
				}
				results = append(results, res)
				continue
			}

			out, err := tb.call(c.Name, c.Args)
			if err != nil {
				res.IsError, res.Content = true, err.Error()
			} else {
				b, merr := json.Marshal(out)
				if merr != nil {
					res.IsError, res.Content = true, "could not encode result: "+merr.Error()
				} else {
					res.Content = string(b)
					if len(res.Content) > toolChars {
						res.Content = res.Content[:toolChars] + fmt.Sprintf(`… [truncated: result exceeded %d characters; narrow the time range or lower limit]`, toolChars)
					}
				}
			}
			in.Emit("agent_step", map[string]any{"step": step, "type": "tool_result", "name": c.Name, "is_error": res.IsError, "summary": summarize(c.Name, res.Content, res.IsError)})
			results = append(results, res)
		}
		if accepted != nil {
			log.Info("report accepted", "provider", a.LLM.Name(), "model", a.LLM.Model(), "steps", step, "attempts", attempts+1)
			return accepted, nil
		}
		msgs = append(msgs, llm.Message{Role: "user", Parts: results})
	}
	if len(lastErrors) > 0 {
		return nil, &investigate.ReportRejected{Reasons: lastErrors}
	}
	return nil, fmt.Errorf("no report after %d steps", maxSteps)
}

func argsOrEmpty(b json.RawMessage) json.RawMessage {
	if len(b) == 0 {
		return json.RawMessage(`{}`)
	}
	return b
}

// finalize wraps a verified report with provenance: which bundle it describes, which model wrote it, what checks
// could not run, and how the agent worked. Skipped checks are added by code so a model cannot leave them out.
func (a *Agent) finalize(in investigate.AnalystInput, rep Report, tokIn, tokOut, steps, attempts int, used map[string]int) (json.RawMessage, error) {
	if rep.Hypotheses == nil {
		rep.Hypotheses = []Hypothesis{}
	}
	tools := make([]string, 0, len(used))
	for n := range used {
		tools = append(tools, n)
	}
	sort.Strings(tools)
	counts := map[string]int{}
	for _, n := range tools {
		counts[n] = used[n]
	}
	doc := map[string]any{
		"schema": ReportSchema, "bundle_hash": in.BundleHash, "provider": a.LLM.Name(), "model": a.LLM.Model(),
		"generated_at": time.Now().UTC().Format(time.RFC3339),
		"headline":     rep.Headline, "timeline": rep.Timeline, "hypotheses": rep.Hypotheses, "conclusion": rep.Conclusion, "limitations": rep.Limitations,
		"skipped_checks": in.Result.Skipped,
		"trace":          map[string]any{"steps": steps, "submit_attempts": attempts, "tool_calls": counts, "input_tokens": tokIn, "output_tokens": tokOut},
	}
	return json.Marshal(doc)
}
