package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
)

// This file fakes three model providers (Anthropic, OpenAI-compatible/OpenRouter, Gemini) with one scripted "model brain".
// Each shim speaks its provider's wire format strictly enough to catch adapter mistakes: tool results must answer the right
// calls in the right order, OpenRouter reasoning fields and Gemini thought signatures must be echoed back unchanged, and Gemini
// schemas must use its upper-case OpenAPI subset. The brain behaves like a model reading tool results: it takes figures from
// the findings it was given.

const llmKey = "k"

type toolRes struct {
	Name, Content string
	IsError       bool
}

// conv is a provider-neutral view of the conversation a shim received.
type conv struct {
	assistantTurns int
	results        []toolRes
}

type call struct {
	Name string
	Args map[string]any
}

type decision struct {
	Text  string
	Calls []call
}

// brain scripts the model. mode "repair" submits a rule-breaking report first and a good one after rejection;
// "bad" never submits a good report.
type brain struct{ mode string }

type findingView struct {
	ID, Kind, Start, End string
	Metrics              map[string]any
	Observations         []string
}

func findingsFrom(c conv) []findingView {
	for _, r := range c.results {
		if r.Name == "get_findings" && !r.IsError {
			var out struct{ Findings []findingView }
			if json.Unmarshal([]byte(r.Content), &out) == nil {
				return out.Findings
			}
		}
	}
	return nil
}

func (b *brain) next(c conv) decision {
	fs := findingsFrom(c)
	byKind := map[string]findingView{}
	for _, f := range fs {
		byKind[f.Kind] = f
	}
	crash := byKind["price_crash"]
	switch {
	case c.assistantTurns == 0:
		return decision{Text: "Reviewing the findings first.", Calls: []call{{"get_findings", map[string]any{}}}}
	case c.assistantTurns == 1:
		return decision{Calls: []call{
			{"get_trades", map[string]any{"from": crash.Start, "to": crash.End, "side": "sell", "limit": 5}},
			{"get_holders", map[string]any{}},
		}}
	}
	bad := b.mode == "bad" || (b.mode == "repair" && c.assistantTurns == 2)
	return decision{Calls: []call{{"submit_report", b.report(byKind, bad)}}}
}

func num(f findingView, k string) float64 { v, _ := f.Metrics[k].(float64); return v }

func (b *brain) report(k map[string]findingView, bad bool) map[string]any {
	c, l, s := k["price_crash"], k["liquidity_removal"], k["sell_pressure"]
	first := func(f findingView) []string {
		if len(f.Observations) == 0 {
			return nil
		}
		return f.Observations[:1]
	}
	if bad {
		return map[string]any{
			"headline": "The pool crashed.",
			"timeline": []any{map[string]any{"ts": c.Start, "title": "Crash",
				"description": "A rug pull wiped out 99% of the price.", "finding_ids": []string{c.ID}}},
			"conclusion": "A rug pull happened.", "limitations": []string{"None."},
		}
	}
	type entry struct {
		ts string
		m  map[string]any
	}
	entries := []entry{
		{l.Start, map[string]any{"ts": l.Start, "title": "Liquidity removed",
			"description": fmt.Sprintf("About $%.0f of liquidity was removed from the pool before the price fell.", num(l, "removed_usd")),
			"finding_ids": []string{l.ID}, "observation_ids": first(l)}},
		{c.Start, map[string]any{"ts": c.Start, "title": "Price fell",
			"description": fmt.Sprintf("Price fell %.1f%% from its peak.", num(c, "depth_pct")),
			"finding_ids": []string{c.ID}, "observation_ids": first(c)}},
		{s.Start, map[string]any{"ts": s.Start, "title": "Selling concentrated",
			"description": fmt.Sprintf("The five largest selling wallets made up %.1f%% of sell volume.", num(s, "top5_sell_share")*100),
			"finding_ids": []string{s.ID}, "observation_ids": first(s)}},
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].ts < entries[j].ts })
	tl := make([]any, len(entries))
	for i, e := range entries {
		tl[i] = e.m
	}
	return map[string]any{
		"headline": "Liquidity left the pool before price fell, and selling was concentrated in a few wallets.",
		"timeline": tl,
		"hypotheses": []any{map[string]any{
			"statement": "The evidence is consistent with a liquidity-driven selloff; the data does not show who traded or why.",
			"supports":  []string{l.ID, c.ID}, "confidence": "high"}},
		"conclusion":  "Liquidity removal preceded the price decline. This does not establish cause or intent.",
		"limitations": []string{"CoinGecko keeps no history of holder concentration.", "The data cannot establish identity or intent."},
	}
}

// ---- shared helpers --------------------------------------------------------------------------

type shim struct {
	*httptest.Server
	mu       sync.Mutex
	requests int
	failures []string // protocol violations the shim saw; the test fails if any
}

func (s *shim) fail(w http.ResponseWriter, format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	s.mu.Lock()
	s.failures = append(s.failures, msg)
	s.mu.Unlock()
	http.Error(w, msg, http.StatusBadRequest)
}

func (s *shim) count() { s.mu.Lock(); s.requests++; s.mu.Unlock() }

func jsonOut(w http.ResponseWriter, v any) {
	w.Header().Set("content-type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func rawArgs(m map[string]any) json.RawMessage { b, _ := json.Marshal(m); return b }

// ---- Anthropic -------------------------------------------------------------------------------

func newAnthropicShim(b *brain) *shim {
	s := &shim{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.count()
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != llmKey || r.Header.Get("anthropic-version") == "" {
			s.fail(w, "anthropic: bad path or headers: %s", r.URL.Path)
			return
		}
		var req struct {
			System   string `json:"system"`
			Messages []struct {
				Role    string
				Content []map[string]any
			}
			Tools []struct {
				Name        string
				InputSchema map[string]any `json:"input_schema"`
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.System == "" || len(req.Tools) == 0 {
			s.fail(w, "anthropic: bad request body: %v", err)
			return
		}
		var c conv
		names := map[string]string{}
		for i, m := range req.Messages {
			if m.Role == "assistant" {
				c.assistantTurns++
				var want []string
				for _, blk := range m.Content {
					if blk["type"] == "tool_use" {
						id := blk["id"].(string)
						names[id] = blk["name"].(string)
						want = append(want, id)
					}
				}
				if len(want) > 0 {
					if i+1 >= len(req.Messages) {
						continue // the latest assistant turn is answered by this very request being absent; nothing to check
					}
					next := req.Messages[i+1].Content
					for j, id := range want {
						if j >= len(next) || next[j]["type"] != "tool_result" || next[j]["tool_use_id"] != id {
							s.fail(w, "anthropic: tool_use %s not answered in order by a leading tool_result", id)
							return
						}
					}
				}
				continue
			}
			for _, blk := range m.Content {
				if blk["type"] == "tool_result" {
					content, _ := blk["content"].(string)
					isErr, _ := blk["is_error"].(bool)
					c.results = append(c.results, toolRes{names[blk["tool_use_id"].(string)], content, isErr})
				}
			}
		}
		d := b.next(c)
		var content []map[string]any
		if d.Text != "" {
			content = append(content, map[string]any{"type": "text", "text": d.Text})
		}
		for i, cl := range d.Calls {
			content = append(content, map[string]any{"type": "tool_use", "id": fmt.Sprintf("toolu_%d_%d", c.assistantTurns, i), "name": cl.Name, "input": cl.Args})
		}
		jsonOut(w, map[string]any{"content": content, "stop_reason": "tool_use", "usage": map[string]any{"input_tokens": 1000, "output_tokens": 200}})
	}))
	return s
}

// ---- OpenAI-compatible (OpenRouter) ----------------------------------------------------------

func newOpenAIShim(b *brain) *shim {
	s := &shim{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.count()
		if r.URL.Path != "/chat/completions" || r.Header.Get("authorization") != "Bearer "+llmKey {
			s.fail(w, "openai: bad path or auth: %s", r.URL.Path)
			return
		}
		var req struct {
			MaxTokens int `json:"max_tokens"`
			Messages  []map[string]json.RawMessage
			Tools     []struct {
				Type     string
				Function struct {
					Name       string
					Parameters map[string]any
				}
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.MaxTokens == 0 || len(req.Tools) == 0 || req.Tools[0].Type != "function" {
			s.fail(w, "openai: bad request body (max_tokens, tools[].type=function): %v", err)
			return
		}
		str := func(m map[string]json.RawMessage, k string) string {
			var v string
			json.Unmarshal(m[k], &v)
			return v
		}
		var c conv
		names := map[string]string{}
		for i, m := range req.Messages {
			switch str(m, "role") {
			case "assistant":
				c.assistantTurns++
				// Reasoning fields from the previous response must come back untouched, or reasoning models reject the next turn.
				if str(m, "reasoning") != fmt.Sprintf("thinking-%d", c.assistantTurns) || len(m["reasoning_details"]) == 0 {
					s.fail(w, "openai: assistant turn %d did not echo reasoning/reasoning_details", c.assistantTurns)
					return
				}
				var calls []struct {
					ID       string
					Function struct{ Name, Arguments string }
				}
				json.Unmarshal(m["tool_calls"], &calls)
				for j, tc := range calls {
					names[tc.ID] = tc.Function.Name
					// tool messages must follow immediately, in order
					if i+1+j >= len(req.Messages) || str(req.Messages[i+1+j], "role") != "tool" || str(req.Messages[i+1+j], "tool_call_id") != tc.ID {
						if i+1+j < len(req.Messages) || i+1 < len(req.Messages) {
							s.fail(w, "openai: tool_call %s not answered by an immediately following tool message", tc.ID)
							return
						}
					}
				}
			case "tool":
				c.results = append(c.results, toolRes{names[str(m, "tool_call_id")], str(m, "content"), strings.HasPrefix(str(m, "content"), "ERROR: ")})
			}
		}
		d := b.next(c)
		msg := map[string]any{"role": "assistant", "content": nil, "reasoning": fmt.Sprintf("thinking-%d", c.assistantTurns+1),
			"reasoning_details": []any{map[string]any{"type": "reasoning.text", "text": "t"}}, "refusal": nil}
		if d.Text != "" {
			msg["content"] = d.Text
		}
		var calls []any
		for i, cl := range d.Calls {
			// arguments travel as a JSON string, as in the real API
			calls = append(calls, map[string]any{"id": fmt.Sprintf("call_%d_%d", c.assistantTurns, i), "type": "function",
				"function": map[string]any{"name": cl.Name, "arguments": string(rawArgs(cl.Args))}})
		}
		msg["tool_calls"] = calls
		jsonOut(w, map[string]any{"choices": []any{map[string]any{"message": msg, "finish_reason": "tool_calls"}},
			"usage": map[string]any{"prompt_tokens": 1000, "completion_tokens": 200}})
	}))
	return s
}

// ---- Gemini ----------------------------------------------------------------------------------

func checkGeminiSchema(v any) string {
	switch t := v.(type) {
	case map[string]any:
		for k, e := range t {
			if k == "additionalProperties" || k == "$schema" {
				return "unsupported keyword " + k
			}
			if k == "type" {
				if s, ok := e.(string); ok && s != strings.ToUpper(s) {
					return "type must be upper-case: " + s
				}
			}
			if msg := checkGeminiSchema(e); msg != "" {
				return msg
			}
		}
	case []any:
		for _, e := range t {
			if msg := checkGeminiSchema(e); msg != "" {
				return msg
			}
		}
	}
	return ""
}

func newGeminiShim(b *brain) *shim {
	s := &shim{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.count()
		if r.URL.Path != "/v1beta/models/test-model:generateContent" || r.Header.Get("x-goog-api-key") != llmKey {
			s.fail(w, "gemini: bad path or key header: %s", r.URL.Path)
			return
		}
		var req struct {
			SystemInstruction map[string]any
			Contents          []struct {
				Role  string
				Parts []map[string]any
			}
			Tools []struct {
				FunctionDeclarations []map[string]any
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Tools) == 0 || len(req.Tools[0].FunctionDeclarations) == 0 || req.SystemInstruction == nil {
			s.fail(w, "gemini: bad request body: %v", err)
			return
		}
		for _, d := range req.Tools[0].FunctionDeclarations {
			if msg := checkGeminiSchema(d["parameters"]); msg != "" {
				s.fail(w, "gemini: function %v schema: %s", d["name"], msg)
				return
			}
		}
		var c conv
		for i, m := range req.Contents {
			if m.Role == "model" {
				c.assistantTurns++
				var calls []string
				for j, p := range m.Parts {
					if fc, ok := p["functionCall"].(map[string]any); ok {
						// Gemini 3 rejects function calls whose thought signature was not sent back.
						if p["thoughtSignature"] != fmt.Sprintf("sig-%d-%d", c.assistantTurns, j) {
							s.fail(w, "gemini: functionCall in turn %d lost its thoughtSignature", c.assistantTurns)
							return
						}
						calls = append(calls, fc["name"].(string))
					}
				}
				if len(calls) > 0 && i+1 < len(req.Contents) {
					next := req.Contents[i+1]
					if next.Role != "user" || len(next.Parts) != len(calls) {
						s.fail(w, "gemini: %d function calls answered by %d parts", len(calls), len(next.Parts))
						return
					}
					for j, name := range calls {
						fr, _ := next.Parts[j]["functionResponse"].(map[string]any)
						resp, isObj := fr["response"].(map[string]any)
						if fr == nil || fr["name"] != name || !isObj {
							s.fail(w, "gemini: functionResponse %d should be an object response for %s, got %v", j, name, next.Parts[j])
							return
						}
						body, _ := json.Marshal(resp)
						isErr := resp["error"] != nil
						content := string(body)
						if v, ok := resp["error"].(string); ok {
							content = v
						}
						c.results = append(c.results, toolRes{name, content, isErr})
					}
				}
			}
		}
		d := b.next(c)
		var parts []any
		if d.Text != "" {
			parts = append(parts, map[string]any{"text": d.Text})
		}
		for i, cl := range d.Calls {
			parts = append(parts, map[string]any{"functionCall": map[string]any{"name": cl.Name, "args": cl.Args}, "thoughtSignature": fmt.Sprintf("sig-%d-%d", c.assistantTurns+1, len(parts))})
			_ = i
		}
		jsonOut(w, map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"role": "model", "parts": parts}, "finishReason": "STOP"}},
			"usageMetadata": map[string]any{"promptTokenCount": 1000, "candidatesTokenCount": 200}})
	}))
	return s
}
