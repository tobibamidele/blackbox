package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/tobibamidele/blackbox/internal/investigate"
	"github.com/tobibamidele/blackbox/internal/lookalike"
	"github.com/tobibamidele/blackbox/internal/store"
)

type matchJSON struct {
	EventID        int64               `json:"event_id"`
	Pool           string              `json:"pool"`
	Symbol         string              `json:"symbol"`
	Peak           time.Time           `json:"peak"`
	Trough         time.Time           `json:"trough"`
	WindowFrom     time.Time           `json:"window_from"`
	WindowTo       time.Time           `json:"window_to"`
	Similarity     float64             `json:"similarity"`
	DepthPct       float64             `json:"depth_pct"`
	DurationHours  float64             `json:"duration_hours"`
	VolumeMultiple float64             `json:"volume_multiple"`
	PricePath      []float64           `json:"price_path"`
	Fwd            map[string]*float64 `json:"fwd"`
}

func nf(v store.Event) map[string]*float64 {
	p := func(x float64, ok bool) *float64 {
		if !ok {
			return nil
		}
		return &x
	}
	return map[string]*float64{
		"h1": p(v.Fwd1h.Float64, v.Fwd1h.Valid), "h6": p(v.Fwd6h.Float64, v.Fwd6h.Valid), "h24": p(v.Fwd24h.Float64, v.Fwd24h.Valid),
	}
}

func eventJSON(e store.Event, sim float64) matchJSON {
	return matchJSON{EventID: e.ID, Pool: e.Pool, Symbol: e.Symbol, Peak: e.PeakTS.UTC(), Trough: e.TroughTS.UTC(), WindowFrom: e.From.UTC(), WindowTo: e.To.UTC(),
		Similarity: sim, DepthPct: e.Depth * 100, DurationHours: e.DurationHours, VolumeMultiple: e.VolumeMultiple, PricePath: e.Price, Fwd: nf(e)}
}

// similarEvents finds historical crashes resembling the investigation's deepest crash and reports what followed them.
// The distribution is what happened after similar events, not a forecast.
func (s *Server) similarEvents(w http.ResponseWriter, r *http.Request) {
	inv, ok := s.loadInvestigation(w, r)
	if !ok {
		return
	}
	if len(inv.Coverage) == 0 {
		writeErr(w, http.StatusConflict, "not_ready", "investigation has not ingested its data yet")
		return
	}
	k := 10
	if v := r.URL.Query().Get("k"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 20 {
			writeErr(w, http.StatusBadRequest, "bad_request", "k must be between 1 and 20")
			return
		}
		k = n
	}
	size, err := s.DB.EventCount(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "database error")
		return
	}
	empty := func(reason string) {
		writeJSON(w, http.StatusOK, map[string]any{"reference": nil, "matches": []any{}, "distribution": map[string]any{}, "corpus_size": size, "reason": reason})
	}
	fs, err := s.DB.Findings(r.Context(), inv.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "database error")
		return
	}
	var crash *store.Finding
	for i := range fs {
		if fs[i].Kind == "price_crash" && (crash == nil || fs[i].Severity > crash.Severity) {
			crash = &fs[i]
		}
	}
	if crash == nil {
		empty("this investigation found no price crash to compare")
		return
	}
	var m struct {
		PeakTS    float64 `json:"peak_ts"`
		TroughTS  float64 `json:"trough_ts"`
		PeakPrice float64 `json:"peak_price"`
	}
	if json.Unmarshal(crash.Metrics, &m) != nil || m.PeakPrice <= 0 {
		empty("the crash finding has no peak price")
		return
	}
	loaded, err := investigate.Load(r.Context(), s.DB, inv)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "could not load evidence")
		return
	}
	q, err := lookalike.Extract(loaded.Evidence.Hourly, time.Unix(int64(m.PeakTS), 0), time.Unix(int64(m.TroughTS), 0), m.PeakPrice)
	if err != nil {
		empty("could not build comparison features: " + err.Error())
		return
	}
	q.Pool = inv.Pool
	corpus, err := s.DB.Events(r.Context(), "", 0, 5000)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "database error")
		return
	}
	ms := lookalike.Rank(*q, corpus, k)
	out := make([]matchJSON, len(ms))
	for i, m := range ms {
		out[i] = eventJSON(m.Event, m.Similarity)
	}
	ref := eventJSON(*q, 1)
	writeJSON(w, http.StatusOK, map[string]any{
		"reference": ref, "matches": out, "distribution": lookalike.Distribution(ms), "corpus_size": size,
		"note": "Distribution of what followed similar historical events (return from the trough close). It is not a forecast.",
	})
}

// listEvents browses the lookalike corpus.
func (s *Server) listEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	minDD, limit := 0.3, 50
	if v := q.Get("min_drawdown"); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || f < 0 || f > 1 {
			writeErr(w, http.StatusBadRequest, "bad_request", "min_drawdown must be a fraction between 0 and 1")
			return
		}
		minDD = f
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 200 {
			writeErr(w, http.StatusBadRequest, "bad_request", "limit must be between 1 and 200")
			return
		}
		limit = n
	}
	evs, err := s.DB.Events(r.Context(), q.Get("pool"), minDD, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "database error")
		return
	}
	out := make([]matchJSON, len(evs))
	for i, e := range evs {
		out[i] = eventJSON(e, 0)
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": out})
}
