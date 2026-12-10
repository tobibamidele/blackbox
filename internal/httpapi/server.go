// Package httpapi serves the BLACKBOX JSON API. Routes use Go 1.22 method+path patterns.
// Every error is {"error":{"code","message"}}; see docs/API.md for the full contract.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tobibamidele/blackbox/internal/cg"
	"github.com/tobibamidele/blackbox/internal/ingest"
	"github.com/tobibamidele/blackbox/internal/investigate"
	"github.com/tobibamidele/blackbox/internal/ratelimit"
	"github.com/tobibamidele/blackbox/internal/store"
)

// Version is reported by /v1/health. Override at build time with -ldflags.
var Version = "dev"

// Server holds the API's dependencies.
type Server struct {
	DB          *store.DB
	CG          *cg.Client
	Ingest      *ingest.Service
	Investigate *investigate.Service
	Network     string
	CORSOrigin  string
	// WebDir optionally holds a built web app (index.html + assets) served at / with SPA fallback.
	WebDir string
	Log    *slog.Logger

	// Per-IP request limit; zero values mean 120 requests/minute with a burst of 30.
	RatePerMin, Burst int

	limMu sync.Mutex
	lims  map[string]*ratelimit.Bucket
}

// Handler builds the routed handler with middleware applied.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/health", s.health)
	mux.HandleFunc("GET /v1/search", s.search)
	mux.HandleFunc("GET /v1/trending", s.trending)
	mux.HandleFunc("GET /v1/tokens/{mint}", s.token)
	mux.HandleFunc("GET /v1/pools/{pool}/candles", s.candles)
	mux.HandleFunc("POST /v1/investigations", s.createInvestigation)
	mux.HandleFunc("GET /v1/investigations", s.listInvestigations)
	mux.HandleFunc("GET /v1/investigations/{id}", s.getInvestigation)
	mux.HandleFunc("GET /v1/investigations/{id}/stream", s.streamInvestigation)
	mux.HandleFunc("GET /v1/investigations/{id}/evidence", s.investigationEvidence)
	mux.HandleFunc("GET /v1/investigations/{id}/bundle", s.investigationBundle)
	mux.HandleFunc("GET /v1/investigations/{id}/similar", s.similarEvents)
	mux.HandleFunc("GET /v1/events", s.listEvents)
	mux.HandleFunc("/", s.root)
	return s.recoverer(s.cors(s.throttle(s.logRequests(mux))))
}

// root serves the built web app when WebDir holds one and otherwise reports an unknown route.
// Unknown /v1 paths always stay JSON: API clients must never receive the HTML app shell.
func (s *Server) root(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/v1" || strings.HasPrefix(r.URL.Path, "/v1/") {
		writeErr(w, http.StatusNotFound, "not_found", "no such route")
		return
	}
	index := filepath.Join(s.WebDir, "index.html")
	if s.WebDir == "" || !isFile(index) {
		writeErr(w, http.StatusNotFound, "not_found", "no such route")
		return
	}
	// path.Clean with a leading slash removes any "..", so the join cannot escape WebDir.
	rel := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if rel != "" && filepath.IsLocal(filepath.FromSlash(rel)) {
		full := filepath.Join(s.WebDir, filepath.FromSlash(rel))
		if isFile(full) {
			if strings.HasPrefix(rel, "assets/") { // Vite hashes these names; they never change in place
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			http.ServeFile(w, r, full)
			return
		}
	}
	// Client-side routes (/i/:id, /pool/:pool) fall back to the app shell.
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, index)
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

// ---- JSON helpers --------------------------------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type errBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	var b errBody
	b.Error.Code, b.Error.Message = code, msg
	writeJSON(w, status, b)
}

// upstreamErr maps a CoinGecko failure to an API error: 404/400 from CoinGecko means the caller
// asked for something that does not exist; anything else is a bad gateway.
func upstreamErr(w http.ResponseWriter, err error) {
	var ae *cg.APIError
	switch {
	case errors.As(err, &ae) && (ae.Status == 404 || ae.Status == 400):
		writeErr(w, http.StatusNotFound, "not_found", "CoinGecko has no data for that identifier")
	case errors.Is(err, context.Canceled):
		writeErr(w, 499, "canceled", "request canceled")
	default:
		writeErr(w, http.StatusBadGateway, "upstream_error", "CoinGecko request failed")
	}
}

// ---- middleware ----------------------------------------------------------------------------

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(c int) { w.status = c; w.ResponseWriter.WriteHeader(c) }

// Flush lets streaming handlers (SSE) flush through the logging wrapper.
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap exposes the underlying writer to http.ResponseController.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: 200}
		next.ServeHTTP(sw, r)
		s.Log.Info("http", "method", r.Method, "path", r.URL.Path, "status", sw.status, "ms", time.Since(start).Milliseconds())
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				s.Log.Error("panic", "value", v, "path", r.URL.Path)
				writeErr(w, http.StatusInternalServerError, "internal", "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := s.CORSOrigin
		if origin == "" {
			origin = "*"
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// throttle applies a per-IP limit of 120 requests/minute with a burst of 30. Endpoints that fan out
// to CoinGecko share the client-side limiter on top of this, so one visitor cannot drain the budget.
func (s *Server) throttle(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			ip = r.RemoteAddr
		}
		if xf := r.Header.Get("X-Forwarded-For"); xf != "" { // set by Caddy in deployment
			ip = strings.TrimSpace(strings.Split(xf, ",")[0])
		}
		s.limMu.Lock()
		if s.lims == nil {
			s.lims = map[string]*ratelimit.Bucket{}
		}
		b, ok := s.lims[ip]
		if !ok {
			if len(s.lims) > 10000 { // bound memory; dropping buckets only resets abusers' history
				s.lims = map[string]*ratelimit.Bucket{}
			}
			rate, burst := s.RatePerMin, s.Burst
			if rate == 0 {
				rate, burst = 120, 30
			}
			b = ratelimit.New(rate, burst)
			s.lims[ip] = b
		}
		s.limMu.Unlock()
		if !b.Allow() {
			w.Header().Set("Retry-After", "5")
			writeErr(w, http.StatusTooManyRequests, "rate_limited", "too many requests")
			return
		}
		next.ServeHTTP(w, r)
	})
}
