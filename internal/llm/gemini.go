package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
)

// Gemini talks to the Gemini API (generateContent) with function calling.
type Gemini struct {
	APIKey  string
	ModelID string
	BaseURL string // default https://generativelanguage.googleapis.com
	HTTP    httpDoer

	seq atomic.Int64 // generates call ids, since Gemini identifies calls by name and position
}

func (g *Gemini) Name() string  { return "gemini" }
func (g *Gemini) Model() string { return g.ModelID }

const generatedIDPrefix = "gemini-call-"

// geminiSchema converts a JSON Schema into the OpenAPI subset Gemini accepts: upper-case types and only
// supported keywords (no additionalProperties, $schema, default and so on).
func geminiSchema(s map[string]any) map[string]any {
	out := map[string]any{}
	switch t := s["type"].(type) {
	case string:
		out["type"] = strings.ToUpper(t)
	case []any: // ["string","null"]
		for _, v := range t {
			if str, _ := v.(string); str == "null" {
				out["nullable"] = true
			} else if str != "" {
				out["type"] = strings.ToUpper(str)
			}
		}
	}
	for _, k := range []string{"description", "enum", "format", "required", "minimum", "maximum", "minItems", "maxItems"} {
		if v, ok := s[k]; ok {
			out[k] = v
		}
	}
	if props, ok := s["properties"].(map[string]any); ok {
		np := map[string]any{}
		for k, v := range props {
			if m, ok := v.(map[string]any); ok {
				np[k] = geminiSchema(m)
			}
		}
		out["properties"] = np
	}
	if items, ok := s["items"].(map[string]any); ok {
		out["items"] = geminiSchema(items)
	}
	return out
}

// resultObject wraps a tool result as the JSON object Gemini requires for functionResponse.response.
func resultObject(p Part) any {
	if p.IsError {
		return map[string]any{"error": p.Content}
	}
	var v any
	if json.Unmarshal([]byte(p.Content), &v) == nil {
		if m, ok := v.(map[string]any); ok {
			return m
		}
		return map[string]any{"result": v}
	}
	return map[string]any{"result": p.Content}
}

func (g *Gemini) Chat(ctx context.Context, req Request) (*Response, error) {
	var contents []map[string]any
	for _, m := range req.Messages {
		role := "user"
		if m.Role == "assistant" {
			role = "model"
		}
		var parts []any
		for _, p := range m.Parts {
			// Parts that came from Gemini are echoed verbatim: Gemini 3 rejects function calls whose thought signature was dropped.
			if len(p.Raw) > 0 && m.Provider == "gemini" {
				parts = append(parts, p.Raw)
				continue
			}
			switch p.Type {
			case PartText:
				if p.Text != "" {
					parts = append(parts, map[string]any{"text": p.Text})
				}
			case PartToolCall:
				parts = append(parts, map[string]any{"functionCall": map[string]any{"name": p.Name, "args": argsOrEmpty(p.Args)}})
			case PartToolResult:
				fr := map[string]any{"name": p.Name, "response": resultObject(p)}
				if p.CallID != "" && !strings.HasPrefix(p.CallID, generatedIDPrefix) {
					fr["id"] = p.CallID
				}
				parts = append(parts, map[string]any{"functionResponse": fr})
			}
		}
		if len(parts) > 0 {
			contents = append(contents, map[string]any{"role": role, "parts": parts})
		}
	}
	body := map[string]any{"contents": contents}
	if req.System != "" {
		body["systemInstruction"] = map[string]any{"parts": []any{map[string]any{"text": req.System}}}
	}
	if req.MaxTokens > 0 {
		body["generationConfig"] = map[string]any{"maxOutputTokens": req.MaxTokens}
	}
	if len(req.Tools) > 0 {
		decls := make([]map[string]any, len(req.Tools))
		for i, t := range req.Tools {
			decls[i] = map[string]any{"name": t.Name, "description": t.Description, "parameters": geminiSchema(t.Parameters)}
		}
		body["tools"] = []any{map[string]any{"functionDeclarations": decls}}
		switch req.Choice.Mode {
		case "required":
			body["toolConfig"] = map[string]any{"functionCallingConfig": map[string]any{"mode": "ANY"}}
		case "tool":
			body["toolConfig"] = map[string]any{"functionCallingConfig": map[string]any{"mode": "ANY", "allowedFunctionNames": []string{req.Choice.Name}}}
		}
	}

	base := strings.TrimRight(g.BaseURL, "/")
	if base == "" {
		base = "https://generativelanguage.googleapis.com"
	}
	url := fmt.Sprintf("%s/v1beta/models/%s:generateContent", base, strings.TrimPrefix(g.ModelID, "models/"))
	var resp struct {
		Candidates []struct {
			Content struct {
				Parts []json.RawMessage `json:"parts"`
			} `json:"content"`
			FinishReason string `json:"finishReason"`
		} `json:"candidates"`
		PromptFeedback struct {
			BlockReason string `json:"blockReason"`
		} `json:"promptFeedback"`
		Usage struct {
			In      int `json:"promptTokenCount"`
			Out     int `json:"candidatesTokenCount"`
			Thought int `json:"thoughtsTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := postJSON(ctx, g.HTTP, "gemini", url, map[string]string{"x-goog-api-key": g.APIKey}, body, &resp); err != nil {
		return nil, err
	}
	if len(resp.Candidates) == 0 {
		return nil, &APIError{Provider: "gemini", Status: 200, Body: "no candidates (blockReason: " + resp.PromptFeedback.BlockReason + ")"}
	}
	c := resp.Candidates[0]
	out := &Response{Message: Message{Role: "assistant", Provider: "gemini"}, Stop: strings.ToLower(c.FinishReason), Usage: Usage{resp.Usage.In, resp.Usage.Out + resp.Usage.Thought}}
	for _, raw := range c.Content.Parts {
		var p struct {
			Text         string `json:"text"`
			Thought      bool   `json:"thought"`
			FunctionCall *struct {
				ID   string          `json:"id"`
				Name string          `json:"name"`
				Args json.RawMessage `json:"args"`
			} `json:"functionCall"`
			Signature string `json:"thoughtSignature"`
		}
		if json.Unmarshal(raw, &p) != nil {
			continue
		}
		switch {
		case p.FunctionCall != nil:
			id := p.FunctionCall.ID
			if id == "" {
				id = fmt.Sprintf("%s%d", generatedIDPrefix, g.seq.Add(1))
			}
			out.Message.Parts = append(out.Message.Parts, Part{Type: PartToolCall, CallID: id, Name: p.FunctionCall.Name, Args: argsOrEmpty(p.FunctionCall.Args), Raw: raw})
		case p.Text != "" && !p.Thought:
			part := Part{Type: PartText, Text: p.Text}
			if p.Signature != "" {
				part.Raw = raw
			}
			out.Message.Parts = append(out.Message.Parts, part)
		}
	}
	if len(out.Message.ToolCalls()) > 0 {
		out.Stop = "tool_calls"
	} else if out.Stop == "stop" || out.Stop == "" {
		out.Stop = "stop"
	}
	return out, nil
}
