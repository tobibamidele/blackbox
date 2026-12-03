// Package llm is a provider-neutral interface for tool-calling chat models, with adapters for
// Anthropic, OpenAI-compatible APIs (OpenAI, OpenRouter, and anything speaking the same dialect) and Gemini.
//
// The agent is written only against the neutral types below. Each adapter translates them to and from its
// provider's wire format and keeps hold of provider-specific data a tool loop must echo back unchanged
// (Gemini thought signatures, OpenRouter reasoning details) in the Raw fields, which callers never inspect.
package llm

import (
	"context"
	"encoding/json"
)

// Part types.
const (
	PartText       = "text"
	PartToolCall   = "tool_call"
	PartToolResult = "tool_result"
)

// Part is one piece of a message. Which fields apply depends on Type:
//
//	text         Text
//	tool_call    CallID, Name, Args (a JSON object)
//	tool_result  CallID, Name, Content, IsError  (answers the tool_call with the same CallID)
type Part struct {
	Type    string          `json:"type"`
	Text    string          `json:"text,omitempty"`
	CallID  string          `json:"call_id,omitempty"`
	Name    string          `json:"name,omitempty"`
	Args    json.RawMessage `json:"args,omitempty"`
	Content string          `json:"content,omitempty"`
	IsError bool            `json:"is_error,omitempty"`
	// Raw is provider-specific data for this part that must be sent back unchanged.
	Raw json.RawMessage `json:"-"`
}

// Message is one conversation turn. Role is "user" or "assistant".
// A tool result is sent as a user message whose parts are tool_result parts.
type Message struct {
	Role  string `json:"role"`
	Parts []Part `json:"parts"`
	// Provider names the adapter that produced this message; Raw is only echoed back to that adapter.
	Provider string          `json:"-"`
	Raw      json.RawMessage `json:"-"`
}

// Text returns the concatenated text parts.
func (m Message) Text() string {
	s := ""
	for _, p := range m.Parts {
		if p.Type == PartText {
			s += p.Text
		}
	}
	return s
}

// ToolCalls returns the message's tool_call parts in order.
func (m Message) ToolCalls() []Part {
	var out []Part
	for _, p := range m.Parts {
		if p.Type == PartToolCall {
			out = append(out, p)
		}
	}
	return out
}

// Tool describes a callable tool. Parameters is a JSON Schema object; adapters adapt it to each provider's dialect.
type Tool struct {
	Name        string
	Description string
	Parameters  map[string]any
}

// Choice controls whether the model may or must call tools.
type Choice struct {
	Mode string // "auto" (default), "required" (some tool), or "tool" (the tool named Name)
	Name string
}

// Request is a provider-neutral chat request. The model is fixed per client.
type Request struct {
	System    string
	Messages  []Message
	Tools     []Tool
	Choice    Choice
	MaxTokens int
}

// Usage is token accounting for one response.
type Usage struct {
	InputTokens  int
	OutputTokens int
}

// Response is a model turn.
type Response struct {
	Message Message
	Stop    string // "stop", "tool_calls", "length" or the provider's own value
	Usage   Usage
}

// Client is implemented by every adapter. The agent depends only on this interface.
type Client interface {
	// Name identifies the provider, for logs and reports.
	Name() string
	// Model is the model id in use.
	Model() string
	Chat(ctx context.Context, req Request) (*Response, error)
}
