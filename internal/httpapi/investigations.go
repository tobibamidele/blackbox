package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tobibamidele/blackbox/internal/investigate"
	"github.com/tobibamidele/blackbox/internal/store"
)

type createReq struct {
	Pool        string `json:"pool"`
	WindowStart string `json:"window_start"`
	WindowEnd   string `json:"window_end"`
	Auto        bool   `json:"auto"`
}

// createInvestigation queues an investigation for a pool window, or, with auto, for the window around
// the pool's deepest drawdown in the last 14 days. Identical requests within 10 minutes return the same id.
func (s *Server) createInvestigation(w http.ResponseWriter, r *http.Request) {
	var req createReq
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "body must be JSON: {pool, window_start, window_end} or {pool, auto:true}")
		return
	}
	req.Pool = strings.TrimSpace(req.Pool)
	if req.Pool == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "pool is required")
		return
	}
	var from, to time.Time
	var err error
	if req.Auto {
		from, to, err = s.Investigate.AutoWindow(r.Context(), req.Pool)
		if errors.Is(err, investigate.ErrNoCrash) {
			writeErr(w, http.StatusUnprocessableEntity, "no_crash", err.Error())
			return
		}
		if err != nil {
			upstreamErr(w, err)
			return
		}
	} else {
		if from, err = parseTime(req.WindowStart); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_request", "window_start must be RFC 3339 or unix seconds")
			return
		}
		if to, err = parseTime(req.WindowEnd); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_request", "window_end must be RFC 3339 or unix seconds")
			return
		}
	}
	id, status, existing, err := s.Investigate.Create(r.Context(), req.Pool, from, to)
	switch {
	case errors.Is(err, investigate.ErrBadWindow):
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, investigate.ErrBusy):
		w.Header().Set("Retry-After", "15")
		writeErr(w, http.StatusTooManyRequests, "busy", err.Error())
	case err != nil:
		upstreamErr(w, err)
	default:
		writeJSON(w, http.StatusAccepted, map[string]any{
			"id": id, "status": status, "existing": existing,
			"window_start": from.UTC().Truncate(time.Second), "window_end": minTime(to, time.Now()).UTC().Truncate(time.Second),
		})
	}
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

type findingJSON struct {
	ID           string          `json:"id"`
	Kind         string          `json:"kind"`
	Start        time.Time       `json:"start"`
	End          time.Time       `json:"end"`
	Severity     float64         `json:"severity"`
	Measured     bool            `json:"measured"`
	Summary      string          `json:"summary"`
	Metrics      json.RawMessage `json:"metrics"`
	Observations []string        `json:"observations"`
}

func (s *Server) loadInvestigation(w http.ResponseWriter, r *http.Request) (*store.Investigation, bool) {
	inv, err := s.DB.GetInvestigation(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "not_found", "no such investigation")
		return nil, false
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "database error")
		return nil, false
	}
	return inv, true
}

func (s *Server) getInvestigation(w http.ResponseWriter, r *http.Request) {
	inv, ok := s.loadInvestigation(w, r)
	if !ok {
		return
	}
	fs, err := s.DB.Findings(r.Context(), inv.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "database error")
		return
	}
	out := make([]findingJSON, len(fs))
	for i, f := range fs {
		out[i] = findingJSON{f.ID, f.Kind, f.Start.UTC(), f.End.UTC(), f.Severity, f.Measured, f.Summary, f.Metrics, f.Observations}
	}
	resp := map[string]any{
		"id": inv.ID, "status": inv.Status, "error": nilIfEmpty(inv.Error), "pool": inv.Pool, "token_mint": inv.TokenMint,
		"window_start": inv.From.UTC(), "window_end": inv.To.UTC(), "findings": out,
		"coverage": rawOrNil(inv.Coverage), "report": rawOrNil(inv.Report), "bundle_hash": nil, "report_hash": nil,
		"created_at": inv.CreatedAt.UTC(), "episodes": []any{}, "skipped": []any{}, "detector_version": nil,
	}
	if len(inv.BundleHash) > 0 {
		resp["bundle_hash"] = fmt.Sprintf("%x", inv.BundleHash)
	}
	if len(inv.ReportHash) > 0 {
		resp["report_hash"] = fmt.Sprintf("%x", inv.ReportHash)
	}
	if len(inv.Detection) > 0 {
		var d struct {
			Version  string            `json:"version"`
			Episodes []json.RawMessage `json:"episodes"`
			Skipped  []json.RawMessage `json:"skipped"`
		}
		if json.Unmarshal(inv.Detection, &d) == nil {
			resp["detector_version"] = d.Version
			if d.Episodes != nil {
				resp["episodes"] = d.Episodes
			}
			if d.Skipped != nil {
				resp["skipped"] = d.Skipped
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func rawOrNil(b json.RawMessage) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

// streamInvestigation tails the investigation's event log as Server-Sent Events. It resumes from
// Last-Event-ID (or ?after=) and ends after the done or error event.
func (s *Server) streamInvestigation(w http.ResponseWriter, r *http.Request) {
	inv, ok := s.loadInvestigation(w, r)
	if !ok {
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "internal", "streaming unsupported")
		return
	}
	var after int64
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		after, _ = strconv.ParseInt(v, 10, 64)
	} else if v := r.URL.Query().Get("after"); v != "" {
		after, _ = strconv.ParseInt(v, 10, 64)
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no") // keep proxies from buffering the stream
	w.WriteHeader(http.StatusOK)
	fl.Flush()

	tick := time.NewTicker(400 * time.Millisecond)
	defer tick.Stop()
	beat := time.NewTicker(15 * time.Second)
	defer beat.Stop()
	for {
		evs, err := s.DB.EventsSince(r.Context(), inv.ID, after)
		if err != nil {
			return
		}
		for _, e := range evs {
			// jsonb text has spaces after separators; send compact JSON so a data line stays small and uniform.
			var compact bytes.Buffer
			data := []byte(e.Data)
			if json.Compact(&compact, data) == nil {
				data = compact.Bytes()
			}
			fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", e.ID, e.Kind, data)
			after = e.ID
			if e.Kind == "done" || e.Kind == "error" {
				fl.Flush()
				return
			}
		}
		if len(evs) > 0 {
			fl.Flush()
		}
		select {
		case <-r.Context().Done():
			return
		case <-beat.C:
			fmt.Fprint(w, ": keepalive\n\n")
			fl.Flush()
		case <-tick.C:
		}
	}
}

// investigationEvidence resolves observation references to the raw rows behind findings.
// Use ?finding={finding id} for everything a finding cites, or ?ids=a,b,c for specific references.
func (s *Server) investigationEvidence(w http.ResponseWriter, r *http.Request) {
	inv, ok := s.loadInvestigation(w, r)
	if !ok {
		return
	}
	if len(inv.Coverage) == 0 {
		writeErr(w, http.StatusConflict, "not_ready", "investigation has not ingested its data yet")
		return
	}
	var refs []string
	if fid := r.URL.Query().Get("finding"); fid != "" {
		fs, err := s.DB.Findings(r.Context(), inv.ID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "database error")
			return
		}
		for _, f := range fs {
			if f.ID == fid {
				refs = f.Observations
			}
		}
		if refs == nil {
			writeErr(w, http.StatusNotFound, "not_found", "no such finding in this investigation")
			return
		}
	} else if ids := r.URL.Query().Get("ids"); ids != "" {
		refs = strings.Split(ids, ",")
		if len(refs) > 200 {
			writeErr(w, http.StatusBadRequest, "bad_request", "at most 200 ids per request")
			return
		}
	} else {
		writeErr(w, http.StatusBadRequest, "bad_request", "provide finding={id} or ids=a,b,c")
		return
	}
	loaded, err := investigate.Load(r.Context(), s.DB, inv)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "could not load evidence")
		return
	}
	found, missing := loaded.Resolve(refs)
	if found == nil {
		found = []investigate.Obs{}
	}
	if missing == nil {
		missing = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"observations": found, "missing": missing})
}

// investigationBundle returns the exact canonical bytes whose SHA-256 is the bundle hash.
func (s *Server) investigationBundle(w http.ResponseWriter, r *http.Request) {
	inv, ok := s.loadInvestigation(w, r)
	if !ok {
		return
	}
	c, err := investigate.CanonicalFromStored(inv)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusConflict, "not_ready", "the bundle is not built yet")
		return
	}
	if err != nil {
		s.Log.Error("bundle integrity", "id", inv.ID, "err", err)
		writeErr(w, http.StatusInternalServerError, "internal", "bundle failed its integrity check")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Bundle-SHA256", fmt.Sprintf("%x", inv.BundleHash))
	w.WriteHeader(http.StatusOK)
	w.Write(c)
}

// listInvestigations returns the newest investigations for the home screen.
func (s *Server) listInvestigations(w http.ResponseWriter, r *http.Request) {
	limit := 20
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 100 {
			writeErr(w, http.StatusBadRequest, "bad_request", "limit must be between 1 and 100")
			return
		}
		limit = n
	}
	rows, err := s.DB.ListInvestigations(r.Context(), r.URL.Query().Get("pool"), limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "database error")
		return
	}
	type item struct {
		ID          string    `json:"id"`
		Status      string    `json:"status"`
		Pool        string    `json:"pool"`
		PoolName    string    `json:"pool_name"`
		TokenMint   string    `json:"token_mint"`
		Symbol      string    `json:"symbol"`
		WindowStart time.Time `json:"window_start"`
		WindowEnd   time.Time `json:"window_end"`
		CreatedAt   time.Time `json:"created_at"`
		Headline    any       `json:"headline"`
		Findings    int       `json:"findings"`
		CrashDepth  *float64  `json:"crash_depth_pct"`
	}
	out := make([]item, len(rows))
	for i, r := range rows {
		out[i] = item{r.ID, r.Status, r.Pool, r.PoolName, r.TokenMint, r.Symbol, r.From.UTC(), r.To.UTC(), r.CreatedAt.UTC(), nilIfEmpty(r.Headline), r.Findings, nullF(r.DepthPct.Float64, r.DepthPct.Valid)}
	}
	writeJSON(w, http.StatusOK, map[string]any{"investigations": out})
}
