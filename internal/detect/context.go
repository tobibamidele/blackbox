package detect

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
)

// detectTokenContext reports the token's security flags from the newest snapshot that has token info.
// It is context, not a cause: the snapshot may have been taken after the window, and the summary says so.
func detectTokenContext(ev Evidence) ([]Finding, []Skipped) {
	for i := len(ev.TokenSnaps) - 1; i >= 0; i-- {
		s := ev.TokenSnaps[i]
		if len(s.Info) == 0 {
			continue
		}
		var info struct {
			MintAuthority   any `json:"mint_authority"`
			FreezeAuthority any `json:"freeze_authority"`
			IsHoneypot      any `json:"is_honeypot"`
			GTScore         any `json:"gt_score"`
		}
		if json.Unmarshal(s.Info, &info) != nil {
			continue
		}
		mint, freeze, honey := authState(info.MintAuthority), authState(info.FreezeAuthority), honeypotState(info.IsHoneypot)
		sev := 0.0
		if mint == "active" {
			sev += 0.35
		}
		if freeze == "active" {
			sev += 0.35
		}
		if honey == "yes" {
			sev += 0.6
		}
		m := map[string]any{"mint_authority": mint, "freeze_authority": freeze, "is_honeypot": honey, "snapshot_ts": s.TS.Unix()}
		if n, ok := toNum(info.GTScore); ok {
			m["gt_score"] = round(n)
		}
		f := finding(KindTokenContext, s.TS, s.TS, sev, true,
			fmt.Sprintf("As of %s (the time of our snapshot, not necessarily of the event): mint authority %s, freeze authority %s, honeypot flag %s.",
				s.TS.Format("2006-01-02 15:04 MST"), mint, freeze, honey), m, []string{tokenSnapRef(s.TS)})
		return []Finding{f}, nil
	}
	return nil, []Skipped{{KindTokenContext, "no token info snapshot is available"}}
}

func authState(v any) string {
	switch t := v.(type) {
	case nil:
		return "inactive"
	case bool:
		if t {
			return "active"
		}
		return "inactive"
	case string:
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "", "null", "none", "no", "false", "revoked":
			return "inactive"
		case "unknown":
			return "unknown"
		}
		return "active"
	}
	return "unknown"
}

func honeypotState(v any) string {
	switch t := v.(type) {
	case bool:
		if t {
			return "yes"
		}
		return "no"
	case string:
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "yes", "true":
			return "yes"
		case "no", "false":
			return "no"
		}
	}
	return "unknown"
}

// dataQuality always runs. It states how complete the evidence is so readers can weigh every other finding.
func dataQuality(ev Evidence) Finding {
	expected := int(ev.To.Sub(ev.From)/ev.WindowTF.Step) + 1
	missing := math.Max(0, 1-float64(len(ev.Window))/float64(expected))
	names := make([]string, 0, len(ev.Sources))
	for k := range ev.Sources {
		names = append(names, k)
	}
	sort.Strings(names)
	var parts []string
	srcs := map[string]any{}
	for _, k := range names {
		parts = append(parts, k+"="+ev.Sources[k])
		srcs[k] = ev.Sources[k]
	}
	return finding(KindDataQuality, ev.From, ev.To, 0, true,
		fmt.Sprintf("%d of %d possible %s candles have trades (%s without); %d trades stored. Sources: %s.",
			len(ev.Window), expected, ev.WindowTF.Name, pct(missing), len(ev.Trades), strings.Join(parts, ", ")),
		map[string]any{
			"candles": len(ev.Window), "expected_candles": expected, "missing_fraction": round(missing), "timeframe": ev.WindowTF.Name,
			"trades": len(ev.Trades), "liquidity_events": len(ev.LiqEvents), "pool_snapshots": len(ev.PoolSnaps), "sources": srcs,
		}, nil)
}
