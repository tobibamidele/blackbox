package llm

import (
	"fmt"
	"strings"
)

// Config selects and configures a provider. The zero value means no model is configured.
type Config struct {
	Provider string // anthropic | openai | openrouter | openai-compatible | gemini
	APIKey   string
	Model    string
	BaseURL  string // optional override; required for openai-compatible
}

// Enabled reports whether a provider and key are configured.
func (c Config) Enabled() bool { return c.Provider != "" && c.APIKey != "" }

// ConfigFromEnv reads LLM_PROVIDER, LLM_API_KEY, LLM_MODEL and LLM_BASE_URL. If LLM_PROVIDER is unset it
// infers the provider from whichever provider-specific key is present (ANTHROPIC_API_KEY, OPENROUTER_API_KEY,
// GEMINI_API_KEY or GOOGLE_API_KEY, OPENAI_API_KEY), and LLM_API_KEY falls back to that provider's own variable.
func ConfigFromEnv(get func(string) string) Config {
	c := Config{Provider: strings.ToLower(strings.TrimSpace(get("LLM_PROVIDER"))), APIKey: get("LLM_API_KEY"), Model: get("LLM_MODEL"), BaseURL: get("LLM_BASE_URL")}
	keyVars := map[string][]string{
		"anthropic":  {"ANTHROPIC_API_KEY"},
		"openrouter": {"OPENROUTER_API_KEY"},
		"gemini":     {"GEMINI_API_KEY", "GOOGLE_API_KEY"},
		"openai":     {"OPENAI_API_KEY"},
	}
	first := func(names []string) string {
		for _, n := range names {
			if v := get(n); v != "" {
				return v
			}
		}
		return ""
	}
	if c.Provider == "" {
		for _, p := range []string{"anthropic", "openrouter", "gemini", "openai"} {
			if first(keyVars[p]) != "" {
				c.Provider = p
				break
			}
		}
	}
	if c.APIKey == "" {
		c.APIKey = first(keyVars[c.Provider])
	}
	return c
}

// New builds the client for a Config. A model must be given for every provider except Anthropic,
// because model names change faster than this code; the error says which variable to set.
func New(c Config) (Client, error) {
	if !c.Enabled() {
		return nil, fmt.Errorf("llm: no provider configured (set LLM_PROVIDER and LLM_API_KEY)")
	}
	model := c.Model
	switch c.Provider {
	case "anthropic":
		if model == "" {
			model = "claude-sonnet-5-5"
		}
		return &Anthropic{APIKey: c.APIKey, ModelID: model, BaseURL: c.BaseURL}, nil
	case "openai", "openrouter", "openai-compatible":
		if model == "" {
			return nil, fmt.Errorf("llm: LLM_MODEL is required for provider %q", c.Provider)
		}
		base, flavor := c.BaseURL, c.Provider
		switch c.Provider {
		case "openai":
			if base == "" {
				base = "https://api.openai.com/v1"
			}
		case "openrouter":
			if base == "" {
				base = "https://openrouter.ai/api/v1"
			}
		default:
			flavor = "compatible"
			if base == "" {
				return nil, fmt.Errorf("llm: LLM_BASE_URL is required for provider openai-compatible")
			}
		}
		return &OpenAI{APIKey: c.APIKey, ModelID: model, BaseURL: base, Flavor: flavor}, nil
	case "gemini":
		if model == "" {
			return nil, fmt.Errorf("llm: LLM_MODEL is required for provider gemini")
		}
		return &Gemini{APIKey: c.APIKey, ModelID: model, BaseURL: c.BaseURL}, nil
	}
	return nil, fmt.Errorf("llm: unknown provider %q (use anthropic, openai, openrouter, openai-compatible or gemini)", c.Provider)
}
