package llm

import (
	"context"
	"encoding/json"
	"strings"
)

// Anthropic talks to the Anthropic Messages API.
type Anthropic struct {
	APIKey  string
	ModelID string
	BaseURL string // default https://api.anthropic.com
	HTTP    httpDoer
}

func (a *Anthropic) Name() string  { return "anthropic" }
func (a *Anthropic) Model() string { return a.ModelID }

type aBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   string          `json:"content,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
}

type aMessage struct {
	Role    string   `json:"role"`
	Content []aBlock `json:"content"`
}

func (a *Anthropic) Chat(ctx context.Context, req Request) (*Response, error) {
	base := strings.TrimRight(a.BaseURL, "/")
	if base == "" {
		base = "https://api.anthropic.com"
	}
	body := map[string]any{"model": a.ModelID, "max_tokens": max(req.MaxTokens, 1)}
	if req.System != "" {
		body["system"] = req.System
	}
	msgs := make([]aMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		am := aMessage{Role: m.Role}
		// Anthropic requires tool_result blocks to come first in a user message.
		for _, p := range m.Parts {
			if p.Type == PartToolResult {
				am.Content = append(am.Content, aBlock{Type: "tool_result", ToolUseID: p.CallID, Content: p.Content, IsError: p.IsError})
			}
		}
		for _, p := range m.Parts {
			switch p.Type {
			case PartText:
				if p.Text != "" {
					am.Content = append(am.Content, aBlock{Type: "text", Text: p.Text})
				}
			case PartToolCall:
				am.Content = append(am.Content, aBlock{Type: "tool_use", ID: p.CallID, Name: p.Name, Input: argsOrEmpty(p.Args)})
			}
		}
		msgs = append(msgs, am)
	}
	body["messages"] = msgs
	if len(req.Tools) > 0 {
		ts := make([]map[string]any, len(req.Tools))
		for i, t := range req.Tools {
			ts[i] = map[string]any{"name": t.Name, "description": t.Description, "input_schema": t.Parameters}
		}
		body["tools"] = ts
		switch req.Choice.Mode {
		case "required":
			body["tool_choice"] = map[string]any{"type": "any"}
		case "tool":
			body["tool_choice"] = map[string]any{"type": "tool", "name": req.Choice.Name}
		}
	}

	var resp struct {
		Content    []aBlock `json:"content"`
		StopReason string   `json:"stop_reason"`
		Usage      struct {
			In  int `json:"input_tokens"`
			Out int `json:"output_tokens"`
		} `json:"usage"`
	}
	headers := map[string]string{"x-api-key": a.APIKey, "anthropic-version": "2023-06-01"}
	if err := postJSON(ctx, a.HTTP, "anthropic", base+"/v1/messages", headers, body, &resp); err != nil {
		return nil, err
	}
	out := &Response{Message: Message{Role: "assistant", Provider: "anthropic"}, Stop: resp.StopReason, Usage: Usage{resp.Usage.In, resp.Usage.Out}}
	for _, b := range resp.Content {
		switch b.Type {
		case "text":
			out.Message.Parts = append(out.Message.Parts, Part{Type: PartText, Text: b.Text})
		case "tool_use":
			out.Message.Parts = append(out.Message.Parts, Part{Type: PartToolCall, CallID: b.ID, Name: b.Name, Args: argsOrEmpty(b.Input)})
		}
	}
	if resp.StopReason == "tool_use" {
		out.Stop = "tool_calls"
	} else if resp.StopReason == "end_turn" {
		out.Stop = "stop"
	}
	return out, nil
}
