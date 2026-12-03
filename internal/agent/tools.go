package agent

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/tobibamidele/blackbox/internal/detect"
	"github.com/tobibamidele/blackbox/internal/investigate"
	"github.com/tobibamidele/blackbox/internal/llm"
)

// The agent's tools are read-only views over the investigation's evidence. Every row carries its observation id, so
// anything the model reads can be cited. All figures in tool results (totals, counts, ratios) are computed here in code;
// the model is told never to compute its own.

// toolbox serves tool calls for one investigation.
type toolbox struct {
	l    *investigate.Loaded
	res  detect.Result
	from time.Time
	to   time.Time
}

func obj(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

var (
	tsProp  = map[string]any{"type": "string", "description": "RFC 3339 UTC time, e.g. 2026-12-01T10:30:00Z. Defaults to the investigation window edge."}
	limProp = func(def, max int) map[string]any {
		return map[string]any{"type": "integer", "description": fmt.Sprintf("Maximum rows to return (default %d, at most %d).", def, max)}
	}
)

// definitions returns the tool declarations given to the model, including the final submit_report tool.
func definitions() []llm.Tool {
	return []llm.Tool{
		{Name: "get_findings", Description: "List the deterministic detector findings for this investigation, optionally filtered. Each has an id, metrics and the observation ids it rests on.",
			Parameters: obj(map[string]any{
				"kind":         map[string]any{"type": "string", "description": "Only findings of this kind, e.g. price_crash, liquidity_removal, sell_pressure."},
				"min_severity": map[string]any{"type": "number", "description": "Only findings with severity at or above this (0 to 1)."},
			})},
		{Name: "get_candles", Description: "OHLCV candles. tf 'window' is the fine timeframe covering the investigation window; 'h1' is hourly including the prior week. Rows have observation ids. Large ranges are down-sampled (stride is reported).",
			Parameters: obj(map[string]any{"tf": map[string]any{"type": "string", "enum": []string{"window", "h1"}}, "from": tsProp, "to": tsProp, "limit": limProp(120, 200)}, "tf")},
		{Name: "get_trades", Description: "Swaps in the pool with wallet addresses. The summary covers ALL matching trades; rows are the largest (or earliest) of them. Anomalous trades are excluded unless requested.",
			Parameters: obj(map[string]any{
				"from": tsProp, "to": tsProp,
				"side":              map[string]any{"type": "string", "enum": []string{"buy", "sell"}},
				"min_usd":           map[string]any{"type": "number", "description": "Only trades of at least this USD value."},
				"include_anomalous": map[string]any{"type": "boolean"},
				"order":             map[string]any{"type": "string", "enum": []string{"largest", "time"}, "description": "Row order (default largest)."},
				"limit":             limProp(50, 150),
			})},
		{Name: "get_liquidity_events", Description: "Liquidity add and remove events (only for DEXes CoinGecko supports; otherwise the result says unavailable).",
			Parameters: obj(map[string]any{"from": tsProp, "to": tsProp, "limit": limProp(50, 100)})},
		{Name: "get_pool_snapshots", Description: "Our own snapshots of the pool's reserve, price and volume. Only exists for periods the pool was being watched.",
			Parameters: obj(map[string]any{"from": tsProp, "to": tsProp, "limit": limProp(60, 100)})},
		{Name: "get_holders", Description: "Latest token snapshot: holder count, top-10 share, top holders, and security flags (mint/freeze authority, honeypot). Reflects when the snapshot was taken, not necessarily the event.",
			Parameters: obj(map[string]any{})},
		{Name: "get_benchmark", Description: "SOL/USD prices, used to judge whether the move was market-wide.",
			Parameters: obj(map[string]any{"from": tsProp, "to": tsProp, "limit": limProp(48, 100)})},
		{Name: "run_detector", Description: "Re-run one detector over a narrower time range to test a hypothesis (for example selling in the first 10 minutes of the crash). Returns findings and skipped reasons for that kind only. Its observation ids can be cited; its finding ids cannot.",
			Parameters: obj(map[string]any{
				"kind": map[string]any{"type": "string", "enum": []string{detect.KindCrash, detect.KindVolumeSpike, detect.KindSellPressure, detect.KindLiqRemoval, detect.KindMarketRel}},
				"from": tsProp, "to": tsProp,
			}, "kind", "from", "to")},
		{Name: SubmitTool, Description: "Submit the final report. Call this exactly once you have enough evidence. It is checked by a verifier; if rejected you will be told exactly what to fix.",
			Parameters: reportSchema()},
	}
}

// SubmitTool is the name of the final tool.
const SubmitTool = "submit_report"

func reportSchema() map[string]any {
	str := map[string]any{"type": "string"}
	return obj(map[string]any{
		"headline": map[string]any{"type": "string", "description": "One sentence on what the evidence shows."},
		"timeline": map[string]any{"type": "array", "description": "1 to 12 entries, oldest first.", "items": obj(map[string]any{
			"ts":              map[string]any{"type": "string", "description": "RFC 3339 UTC time inside the window."},
			"title":           str,
			"description":     map[string]any{"type": "string", "description": "What happened. Every figure must come from the cited evidence."},
			"finding_ids":     map[string]any{"type": "array", "items": str, "description": "Ids of findings from get_findings."},
			"observation_ids": map[string]any{"type": "array", "items": str, "description": "Observation ids of rows you read, e.g. candle:m1:1764590400."},
		}, "ts", "title", "description")},
		"hypotheses": map[string]any{"type": "array", "description": "0 to 5 explanations the evidence is consistent with.", "items": obj(map[string]any{
			"statement":   str,
			"supports":    map[string]any{"type": "array", "items": str, "description": "Finding ids that support it."},
			"contradicts": map[string]any{"type": "array", "items": str, "description": "Finding ids that cut against it."},
			"confidence":  map[string]any{"type": "string", "enum": []string{"low", "medium", "high"}},
		}, "statement", "confidence")},
		"conclusion":  map[string]any{"type": "string"},
		"limitations": map[string]any{"type": "array", "items": str, "description": "What the evidence cannot show. At least one."},
	}, "headline", "timeline", "conclusion", "limitations")
}

// ---- argument parsing ----------------------------------------------------------------------

type rangeArgs struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Limit int    `json:"limit"`
}

func (t *toolbox) bounds(a rangeArgs) (time.Time, time.Time, error) {
	from, to := t.from, t.to
	var err error
	if a.From != "" {
		if from, err = time.Parse(time.RFC3339, a.From); err != nil {
			return from, to, fmt.Errorf("from must be RFC 3339, got %q", a.From)
		}
	}
	if a.To != "" {
		if to, err = time.Parse(time.RFC3339, a.To); err != nil {
			return from, to, fmt.Errorf("to must be RFC 3339, got %q", a.To)
		}
	}
	if !to.After(from) {
		return from, to, fmt.Errorf("to must be after from")
	}
	return from.UTC(), to.UTC(), nil
}

func clampLimit(n, def, max int) int {
	if n <= 0 {
		return def
	}
	return min(n, max)
}

func tsOf(o investigate.Obs) int64 { v, _ := o.Data["ts"].(int64); return v }

func iso(unix int64) string { return time.Unix(unix, 0).UTC().Format(time.RFC3339) }

// rowsIn selects observations of a dataset inside [from, to] in time order.
func (t *toolbox) rowsIn(set string, from, to time.Time) []investigate.Obs {
	var out []investigate.Obs
	for _, o := range t.l.Rows[set] {
		if ts := tsOf(o); ts >= from.Unix() && ts <= to.Unix() {
			out = append(out, o)
		}
	}
	return out
}

// downsample keeps at most limit rows, always including the first and last. It reports the stride used.
func downsample(rows []investigate.Obs, limit int) ([]investigate.Obs, int) {
	if len(rows) <= limit || limit < 2 {
		return rows, 1
	}
	stride := (len(rows) + limit - 1) / limit
	var out []investigate.Obs
	for i := 0; i < len(rows); i += stride {
		out = append(out, rows[i])
	}
	if last := rows[len(rows)-1]; out[len(out)-1].ID != last.ID {
		out = append(out, last)
	}
	return out, stride
}

// project returns a compact row for the model: the observation id, ISO time and chosen fields.
func project(o investigate.Obs, fields ...string) map[string]any {
	m := map[string]any{"id": o.ID, "t": iso(tsOf(o))}
	for _, f := range fields {
		if v, ok := o.Data[f]; ok {
			m[f] = v
		}
	}
	return m
}

// ---- dispatch -------------------------------------------------------------------------------

// call executes a tool and returns a JSON-serialisable result.
func (t *toolbox) call(name string, raw json.RawMessage) (any, error) {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	switch name {
	case "get_findings":
		var a struct {
			Kind        string  `json:"kind"`
			MinSeverity float64 `json:"min_severity"`
		}
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, fmt.Errorf("bad arguments: %w", err)
		}
		var out []detect.Finding
		for _, f := range t.res.Findings {
			if (a.Kind == "" || f.Kind == a.Kind) && f.Severity >= a.MinSeverity {
				out = append(out, f)
			}
		}
		skipped := t.res.Skipped
		if a.Kind != "" {
			skipped = nil
			for _, s := range t.res.Skipped {
				if s.Kind == a.Kind {
					skipped = append(skipped, s)
				}
			}
		}
		return map[string]any{"findings": out, "skipped": skipped}, nil

	case "get_candles":
		var a struct {
			TF string `json:"tf"`
			rangeArgs
		}
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, fmt.Errorf("bad arguments: %w", err)
		}
		set := map[string]string{"window": "candles_window", "h1": "candles_hourly"}[a.TF]
		if set == "" {
			return nil, fmt.Errorf("tf must be 'window' or 'h1'")
		}
		from, to, err := t.bounds(a.rangeArgs)
		if err != nil {
			return nil, err
		}
		rows := t.rowsIn(set, from, to)
		var lo, hi, vol float64
		for i, r := range rows {
			l, _ := r.Data["l"].(float64)
			h, _ := r.Data["h"].(float64)
			v, _ := r.Data["v"].(float64)
			if i == 0 || l < lo {
				lo = l
			}
			if h > hi {
				hi = h
			}
			vol += v
		}
		sel, stride := downsample(rows, clampLimit(a.Limit, 120, 200))
		out := make([]map[string]any, len(sel))
		for i, r := range sel {
			out[i] = project(r, "o", "h", "l", "c", "v")
		}
		return map[string]any{"candles": out, "summary": map[string]any{"count": len(rows), "lowest": lo, "highest": hi, "volume_usd": vol, "stride": stride},
			"note": "A missing candle means no swaps in that interval, not zero price."}, nil

	case "get_trades":
		var a struct {
			rangeArgs
			Side             string  `json:"side"`
			MinUSD           float64 `json:"min_usd"`
			IncludeAnomalous bool    `json:"include_anomalous"`
			Order            string  `json:"order"`
		}
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, fmt.Errorf("bad arguments: %w", err)
		}
		from, to, err := t.bounds(a.rangeArgs)
		if err != nil {
			return nil, err
		}
		var rows []investigate.Obs
		var buy, sell float64
		wallets := map[string]bool{}
		anomalous := 0
		for _, o := range t.rowsIn("trades", from, to) {
			if an, _ := o.Data["anomalous"].(bool); an && !a.IncludeAnomalous {
				anomalous++
				continue
			}
			side, _ := o.Data["side"].(string)
			usd, _ := o.Data["volume_usd"].(float64)
			if (a.Side != "" && side != a.Side) || usd < a.MinUSD {
				continue
			}
			rows = append(rows, o)
			if side == "sell" {
				sell += usd
			} else {
				buy += usd
			}
			w, _ := o.Data["wallet"].(string)
			wallets[w] = true
		}
		if a.Order != "time" {
			sort.SliceStable(rows, func(i, j int) bool {
				x, _ := rows[i].Data["volume_usd"].(float64)
				y, _ := rows[j].Data["volume_usd"].(float64)
				return x > y
			})
		}
		n := clampLimit(a.Limit, 50, 150)
		total := len(rows)
		if len(rows) > n {
			rows = rows[:n]
		}
		out := make([]map[string]any, len(rows))
		for i, r := range rows {
			out[i] = project(r, "side", "volume_usd", "price_usd", "wallet")
		}
		return map[string]any{"trades": out, "summary": map[string]any{"count": total, "buy_usd": buy, "sell_usd": sell, "wallets": len(wallets), "anomalous_excluded": anomalous, "rows_returned": len(out)}}, nil

	case "get_liquidity_events":
		var a rangeArgs
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, fmt.Errorf("bad arguments: %w", err)
		}
		from, to, err := t.bounds(a)
		if err != nil {
			return nil, err
		}
		if st := t.l.Evidence.Sources["liquidity_events"]; st == "unsupported" || st == "failed" {
			return map[string]any{"available": false, "reason": "liquidity events are " + st + " for this pool"}, nil
		}
		rows := t.rowsIn("liquidity_events", from, to)
		var add, rem float64
		for _, r := range rows {
			v, _ := r.Data["volume_usd"].(float64)
			if k, _ := r.Data["kind"].(string); k == "add" {
				add += v
			} else {
				rem += v
			}
		}
		n := clampLimit(a.Limit, 50, 100)
		if len(rows) > n {
			rows = rows[:n]
		}
		out := make([]map[string]any, len(rows))
		for i, r := range rows {
			out[i] = project(r, "kind", "volume_usd", "wallet")
		}
		return map[string]any{"available": true, "events": out, "summary": map[string]any{"added_usd": add, "removed_usd": rem, "count": len(out)}}, nil

	case "get_pool_snapshots":
		var a rangeArgs
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, fmt.Errorf("bad arguments: %w", err)
		}
		from, to, err := t.bounds(a)
		if err != nil {
			return nil, err
		}
		rows := t.rowsIn("pool_snapshots", from, to)
		if len(rows) == 0 {
			return map[string]any{"available": false, "reason": "no pool snapshots in this range; measured reserve history exists only for periods the pool was watched"}, nil
		}
		sel, stride := downsample(rows, clampLimit(a.Limit, 60, 100))
		out := make([]map[string]any, len(sel))
		for i, r := range sel {
			out[i] = project(r, "reserve_usd", "price_usd", "vol_24h_usd")
		}
		return map[string]any{"available": true, "snapshots": out, "stride": stride}, nil

	case "get_holders":
		rows := t.l.Rows["token_snapshots"]
		if len(rows) == 0 {
			return map[string]any{"available": false, "reason": "no token snapshot exists"}, nil
		}
		o := rows[len(rows)-1]
		res := project(o, "holders_count", "top10_pct")
		if th, ok := o.Data["top_holders"].(map[string]any); ok {
			if hs, ok := th["holders"].([]any); ok {
				if len(hs) > 10 {
					hs = hs[:10]
				}
				res["top_holders"] = hs
			}
		}
		if info, ok := o.Data["info"].(map[string]any); ok {
			flags := map[string]any{}
			for _, k := range []string{"mint_authority", "freeze_authority", "is_honeypot", "gt_score"} {
				if v, ok := info[k]; ok {
					flags[k] = v
				}
			}
			res["flags"] = flags
		}
		res["available"] = true
		res["note"] = "State at snapshot time, which may be after the event. CoinGecko keeps no history of holder concentration."
		return res, nil

	case "get_benchmark":
		var a rangeArgs
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, fmt.Errorf("bad arguments: %w", err)
		}
		from, to, err := t.bounds(a)
		if err != nil {
			return nil, err
		}
		sel, stride := downsample(t.rowsIn("benchmark_sol", from, to), clampLimit(a.Limit, 48, 100))
		out := make([]map[string]any, len(sel))
		for i, r := range sel {
			out[i] = project(r, "price")
		}
		return map[string]any{"sol_usd": out, "stride": stride}, nil

	case "run_detector":
		var a struct {
			Kind string `json:"kind"`
			rangeArgs
		}
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, fmt.Errorf("bad arguments: %w", err)
		}
		from, to, err := t.bounds(a.rangeArgs)
		if err != nil {
			return nil, err
		}
		if from.Before(t.from.Add(-time.Hour)) || to.After(t.to.Add(time.Hour)) {
			return nil, fmt.Errorf("range must stay within the investigation window %s to %s", t.from.Format(time.RFC3339), t.to.Format(time.RFC3339))
		}
		if to.Sub(from) < 5*time.Minute {
			return nil, fmt.Errorf("range must be at least 5 minutes")
		}
		ev := *t.l.Evidence // shallow copy; slices are re-sliced below, never mutated
		ev.From, ev.To = from, to
		ev.Window, ev.Trades = nil, nil
		for _, c := range t.l.Evidence.Window {
			if !c.TS.Before(from) && !c.TS.After(to) {
				ev.Window = append(ev.Window, c)
			}
		}
		for _, tr := range t.l.Evidence.Trades {
			if !tr.TS.Before(from) && !tr.TS.After(to) {
				ev.Trades = append(ev.Trades, tr)
			}
		}
		r := detect.Run(ev)
		var fs []detect.Finding
		for _, f := range r.Findings {
			if f.Kind == a.Kind {
				fs = append(fs, f)
			}
		}
		var sk []detect.Skipped
		for _, s := range r.Skipped {
			if s.Kind == a.Kind {
				sk = append(sk, s)
			}
		}
		return map[string]any{"ad_hoc": true, "range": []string{from.Format(time.RFC3339), to.Format(time.RFC3339)}, "findings": fs, "skipped": sk,
			"note": "Ad-hoc results: cite their observation ids, not their finding ids."}, nil
	}
	return nil, fmt.Errorf("unknown tool %q", name)
}

// summarize makes a one-line description of a tool result for the live event log.
func summarize(name string, result string, isErr bool) string {
	if isErr {
		return truncate(result, 160)
	}
	var m map[string]any
	if json.Unmarshal([]byte(result), &m) == nil {
		var parts []string
		for _, k := range []string{"findings", "candles", "trades", "events", "snapshots", "sol_usd"} {
			if a, ok := m[k].([]any); ok {
				parts = append(parts, fmt.Sprintf("%d %s", len(a), k))
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, ", ")
		}
	}
	return truncate(result, 120)
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}
