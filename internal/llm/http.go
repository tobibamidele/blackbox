package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"strconv"
	"time"
)

// APIError is a failed provider call.
type APIError struct {
	Provider string
	Status   int
	Body     string
}

func (e *APIError) Error() string {
	b := e.Body
	if len(b) > 300 {
		b = b[:300] + "…"
	}
	return fmt.Sprintf("%s: HTTP %d: %s", e.Provider, e.Status, b)
}

// retryable statuses: rate limit, server errors, and Anthropic's 529 overloaded.
func retryable(status int) bool { return status == 429 || status == 529 || status >= 500 }

// postJSON POSTs body as JSON and decodes a 200 response into out. It retries retryable statuses and
// transport errors up to 4 times with exponential backoff, honouring Retry-After.
func postJSON(ctx context.Context, hc *http.Client, provider, url string, headers map[string]string, body, out any) error {
	if hc == nil {
		hc = &http.Client{Timeout: 3 * time.Minute}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	var last error
	for attempt := 0; attempt < 5; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
		if err != nil {
			return err
		}
		req.Header.Set("content-type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		wait := time.Second<<attempt + time.Duration(rand.Int63n(int64(time.Second)))
		resp, err := hc.Do(req)
		if err == nil {
			b, rerr := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
			resp.Body.Close()
			switch {
			case rerr != nil:
				err = rerr
			case resp.StatusCode == http.StatusOK:
				if err := json.Unmarshal(b, out); err != nil {
					return fmt.Errorf("%s: decode response: %w", provider, err)
				}
				return nil
			case retryable(resp.StatusCode):
				err = &APIError{Provider: provider, Status: resp.StatusCode, Body: string(b)}
				if ra, e := strconv.Atoi(resp.Header.Get("Retry-After")); e == nil && ra > 0 && ra < 120 {
					wait = time.Duration(ra) * time.Second
				}
			default:
				return &APIError{Provider: provider, Status: resp.StatusCode, Body: string(b)}
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		last = err
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
	return last
}

// argsOrEmpty makes sure tool arguments are a JSON object, which every provider requires.
func argsOrEmpty(b json.RawMessage) json.RawMessage {
	if len(bytes.TrimSpace(b)) == 0 || string(bytes.TrimSpace(b)) == "null" {
		return json.RawMessage(`{}`)
	}
	return b
}

// httpDoer is the subset of *http.Client the adapters need; nil means a default client.
type httpDoer = *http.Client
