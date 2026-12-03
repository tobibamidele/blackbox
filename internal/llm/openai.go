package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// OpenAI speaks the Chat Completions dialect used by OpenAI, OpenRouter and many other gateways and
// self-hosted servers. Flavor only changes small details: the max-tokens field name and extra headers.
type OpenAI struct {
	APIKey  string
	ModelID string
	BaseURL string // e.g. https://api.openai.com/v1 or https://openrouter.ai/api/v1
	Flavor  string // "openai", "openrouter" or "compatible"
	HTTP    httpDoer
}

func (o *OpenAI) Name() string {
	if o.Flavor == "" {
		return "openai"
	}
	return o.Flavor
}
func (o *OpenAI) Model() string { return o.ModelID }

// extraKeys are assistant-message fields (OpenRouter reasoning) that must be echoed back for tool loops to work
// on reasoning models. Anything else the server returns is ignored, since strict servers reject unknown fields.
var extraKeys = []string{"reasoning", "reasoning_details"}

func (o *OpenAI) Chat(ctx context.Context, req Request) (*Response, error) {
	var msgs []map[string]any
	if req.System != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": req.System})
	}
	for _, m := range req.Messages {
		switch m.Role {
		case "assistant":
			am := map[string]any{"role": "assistant"}
			if t := m.Text(); t != "" {
				am["content"] = t
			} else {
				am["content"] = nil
			}
			var calls []map[string]any
			for _, p := range m.ToolCalls() {
				calls = append(calls, map[string]any{"id": p.CallID, "type": "function",
					"function": map[string]any{"name": p.Name, "arguments": string(argsOrEmpty(p.Args))}})
			}
			if len(calls) > 0 {
				am["tool_calls"] = calls
			}
			if m.Provider == o.Name() && len(m.Raw) > 0 {
				var extra map[string]json.RawMessage
				if json.Unmarshal(m.Raw, &extra) == nil {
					for k, v := range extra {
						am[k] = v
					}
				}
			}
			msgs = append(msgs, am)
		default: // user: tool results become separate tool messages, which must directly follow the assistant turn
			var text []string
			for _, p := range m.Parts {
				switch p.Type {
				case PartToolResult:
					c := p.Content
					if p.IsError {
						c = "ERROR: " + c
					}
					msgs = append(msgs, map[string]any{"role": "tool", "tool_call_id": p.CallID, "content": c})
				case PartText:
					text = append(text, p.Text)
				}
			}
			if len(text) > 0 {
				msgs = append(msgs, map[string]any{"role": "user", "content": strings.Join(text, "\n")})
			}
		}
	}
	body := map[string]any{"model": o.ModelID, "messages": msgs}
	if req.MaxTokens > 0 {
		if o.Flavor == "openai" {
			body["max_completion_tokens"] = req.MaxTokens
		} else {
			body["max_tokens"] = req.MaxTokens
		}
	}
	if len(req.Tools) > 0 {
		ts := make([]map[string]any, len(req.Tools))
		for i, t := range req.Tools {
			ts[i] = map[string]any{"type": "function", "function": map[string]any{"name": t.Name, "description": t.Description, "parameters": t.Parameters}}
		}
		body["tools"] = ts
		switch req.Choice.Mode {
		case "required":
			body["tool_choice"] = "required"
		case "tool":
			body["tool_choice"] = map[string]any{"type": "function", "function": map[string]any{"name": req.Choice.Name}}
		}
	}

	base := strings.TrimRight(o.BaseURL, "/")
	headers := map[string]string{"authorization": "Bearer " + o.APIKey}
	if o.Flavor == "openrouter" {
		headers["X-Title"] = "BLACKBOX"
	}
	var resp struct {
		Choices []struct {
			Message      map[string]json.RawMessage `json:"message"`
			FinishReason string                     `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			In  int `json:"prompt_tokens"`
			Out int `json:"completion_tokens"`
		} `json:"usage"`
		// Some gateways (OpenRouter) report failures inside a 200 response.
		Error *struct {
			Message string `json:"message"`
			Code    any    `json:"code"`
		} `json:"error"`
	}
	if err := postJSON(ctx, o.HTTP, o.Name(), base+"/chat/completions", headers, body, &resp); err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return nil, &APIError{Provider: o.Name(), Status: 200, Body: fmt.Sprintf("%v: %s", resp.Error.Code, resp.Error.Message)}
	}
	if len(resp.Choices) == 0 {
		return nil, &APIError{Provider: o.Name(), Status: 200, Body: "response has no choices"}
	}
	ch := resp.Choices[0]
	out := &Response{Message: Message{Role: "assistant", Provider: o.Name()}, Stop: ch.FinishReason, Usage: Usage{resp.Usage.In, resp.Usage.Out}}
	var content string
	if raw, ok := ch.Message["content"]; ok {
		_ = json.Unmarshal(raw, &content) // null or a string; other shapes are ignored
	}
	if content != "" {
		out.Message.Parts = append(out.Message.Parts, Part{Type: PartText, Text: content})
	}
	var calls []struct {
		ID       string `json:"id"`
		Function struct {
			Name string `json:"name"`
			Args string `json:"arguments"`
		} `json:"function"`
	}
	if raw, ok := ch.Message["tool_calls"]; ok {
		_ = json.Unmarshal(raw, &calls)
	}
	for i, c := range calls {
		id := c.ID
		if id == "" {
			id = fmt.Sprintf("call_%d", i) // some servers omit ids
		}
		out.Message.Parts = append(out.Message.Parts, Part{Type: PartToolCall, CallID: id, Name: c.Function.Name, Args: argsOrEmpty(json.RawMessage(c.Function.Args))})
	}
	extra := map[string]json.RawMessage{}
	for _, k := range extraKeys {
		if v, ok := ch.Message[k]; ok && string(v) != "null" {
			extra[k] = v
		}
	}
	if len(extra) > 0 {
		out.Message.Raw, _ = json.Marshal(extra)
	}
	if len(calls) > 0 {
		out.Stop = "tool_calls"
	}
	return out, nil
}
