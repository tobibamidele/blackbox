// Package cg is a typed, rate-limited client for the CoinGecko Pro API and its onchain
// (GeckoTerminal) endpoints. Every request goes through one shared token bucket so the
// worker, the API and the probe together stay inside the plan's requests-per-minute limit.
package cg

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tobibamidele/blackbox/internal/ratelimit"
)

const maxRetries = 5

// Options configure a Client.
type Options struct {
	BaseURL    string // e.g. https://pro-api.coingecko.com/api/v3
	APIKey     string
	AuthHeader string // x-cg-pro-api-key or x-cg-demo-api-key
	RatePerMin int
	Logger     *slog.Logger
	HTTPClient *http.Client
}

// Client talks to CoinGecko. It is safe for concurrent use.
type Client struct {
	base, key, header string
	hc                *http.Client
	lim               *ratelimit.Bucket
	log               *slog.Logger

	calls     atomic.Int64
	throttled atomic.Int64
	lastOK    atomic.Bool
	lastAt    atomic.Int64 // unix seconds of the last completed request
}

// New builds a client. A zero RatePerMin defaults to 450.
func New(o Options) *Client {
	if o.RatePerMin <= 0 {
		o.RatePerMin = 450
	}
	if o.HTTPClient == nil {
		o.HTTPClient = &http.Client{Timeout: 45 * time.Second}
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.AuthHeader == "" {
		o.AuthHeader = "x-cg-pro-api-key"
	}
	return &Client{
		base:   strings.TrimRight(o.BaseURL, "/"),
		key:    o.APIKey,
		header: o.AuthHeader,
		hc:     o.HTTPClient,
		// Burst of 10 seconds' worth of budget so short bursts (paging) are not artificially slowed.
		lim: ratelimit.New(o.RatePerMin, max(1, o.RatePerMin/6)),
		log: o.Logger,
	}
}

// Stats is a point-in-time view of client health for /v1/health.
type Stats struct {
	Calls     int64
	Throttled int64 // number of 429 responses seen
	LastOK    bool
	LastAt    time.Time
}

// Stats returns call counters and whether the most recent request succeeded.
func (c *Client) Stats() Stats {
	s := Stats{Calls: c.calls.Load(), Throttled: c.throttled.Load(), LastOK: c.lastOK.Load()}
	if t := c.lastAt.Load(); t > 0 {
		s.LastAt = time.Unix(t, 0)
	}
	return s
}

// APIError is returned for non-retryable HTTP failures (4xx other than 429, or exhausted retries).
type APIError struct {
	Status int
	Path   string
	Body   string
}

func (e *APIError) Error() string {
	b := e.Body
	if len(b) > 300 {
		b = b[:300] + "…"
	}
	return fmt.Sprintf("coingecko %s: HTTP %d: %s", e.Path, e.Status, b)
}

// Do performs exactly one rate-limited request with no retries and returns the raw response.
// The probe uses it to inspect headers and failures; everything else goes through getBody.
func (c *Client) Do(ctx context.Context, path string, q url.Values) (int, http.Header, []byte, error) {
	if err := c.lim.Wait(ctx); err != nil {
		return 0, nil, nil, err
	}
	u := c.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if c.key != "" {
		req.Header.Set(c.header, c.key)
	}
	c.calls.Add(1)
	resp, err := c.hc.Do(req)
	if err != nil {
		c.lastOK.Store(false)
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	c.lastAt.Store(time.Now().Unix())
	c.lastOK.Store(err == nil && resp.StatusCode < 500 && resp.StatusCode != 429)
	return resp.StatusCode, resp.Header, body, err
}

// getBody performs a GET with retries: 429 honours Retry-After, 5xx and transport errors back off
// exponentially with jitter, other 4xx fail immediately as *APIError.
func (c *Client) getBody(ctx context.Context, path string, q url.Values) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		status, hdr, body, err := c.Do(ctx, path, q)
		var wait time.Duration
		switch {
		case err != nil:
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			lastErr = err
			wait = backoff(attempt)
		case status == http.StatusOK:
			return body, nil
		case status == http.StatusTooManyRequests:
			c.throttled.Add(1)
			lastErr = &APIError{Status: status, Path: path, Body: string(body)}
			wait = backoff(attempt)
			if ra, e := strconv.Atoi(hdr.Get("Retry-After")); e == nil && ra > 0 {
				wait = time.Duration(ra) * time.Second
			}
		case status >= 500:
			lastErr = &APIError{Status: status, Path: path, Body: string(body)}
			wait = backoff(attempt)
		default:
			return nil, &APIError{Status: status, Path: path, Body: string(body)}
		}
		if attempt == maxRetries {
			break
		}
		c.log.Warn("coingecko retry", "path", path, "attempt", attempt+1, "wait", wait, "err", lastErr)
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-t.C:
		}
	}
	return nil, lastErr
}

func (c *Client) getJSON(ctx context.Context, path string, q url.Values, out any) error {
	b, err := c.getBody(ctx, path, q)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("coingecko %s: decode: %w", path, err)
	}
	return nil
}

// backoff is 0.5s, 1s, 2s, 4s… with up to 25% jitter, capped at 30s.
func backoff(attempt int) time.Duration {
	d := 500 * time.Millisecond << attempt
	if d > 30*time.Second {
		d = 30 * time.Second
	}
	return d + time.Duration(rand.Int63n(int64(d)/4+1))
}
