package detect

import (
	"fmt"
	"sort"
	"time"
)

// Run executes every detector over the evidence. Findings are sorted by start time, kind and id so
// the result is deterministic.
func Run(ev Evidence) Result {
	res := Result{Version: Version, Findings: []Finding{}, Skipped: []Skipped{}}
	add := func(fs []Finding, sk []Skipped) {
		res.Findings = append(res.Findings, fs...)
		res.Skipped = append(res.Skipped, sk...)
	}

	crashes, sk := detectCrashes(ev)
	add(crashes, sk)
	var top *Finding
	for i := range crashes {
		if top == nil || crashes[i].Severity > top.Severity {
			top = &crashes[i]
		}
	}

	add(detectVolume(ev))
	liq, sk := detectLiquidity(ev)
	add(liq, sk)
	add(detectSellPressure(ev, top))
	add(detectHolders(ev))
	add(detectMarketRelative(ev))
	add(detectTokenContext(ev))
	res.Findings = append(res.Findings, dataQuality(ev))

	if of := orderingFinding(ev, top, liq); of != nil {
		res.Findings = append(res.Findings, *of)
	}

	// Findings of the same kind may share a start second; make IDs unique deterministically.
	sort.SliceStable(res.Findings, func(i, j int) bool {
		a, b := res.Findings[i], res.Findings[j]
		if !a.Start.Equal(b.Start) {
			return a.Start.Before(b.Start)
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Severity > b.Severity
	})
	seen := map[string]int{}
	for i := range res.Findings {
		f := &res.Findings[i]
		if n := seen[f.ID]; n > 0 {
			f.ID = fmt.Sprintf("%s-%d", f.ID, n+1)
		}
		seen[res.Findings[i].ID]++
	}
	sort.SliceStable(res.Skipped, func(i, j int) bool { return res.Skipped[i].Kind < res.Skipped[j].Kind })
	res.Episodes = episodes(res.Findings)
	return res
}

// episodes merges findings (other than context-only kinds) that overlap or sit within 30 minutes of each other.
func episodes(fs []Finding) []Episode {
	var out []Episode
	for _, f := range fs {
		if informational[f.Kind] {
			continue
		}
		if n := len(out); n > 0 && !f.Start.After(out[n-1].End.Add(30*time.Minute)) {
			if f.End.After(out[n-1].End) {
				out[n-1].End = f.End
			}
			out[n-1].Findings = append(out[n-1].Findings, f.ID)
			continue
		}
		out = append(out, Episode{Start: f.Start, End: f.End, Findings: []string{f.ID}})
	}
	return out
}

// orderingFinding answers "did liquidity move before price?". It compares the start of the strongest
// liquidity finding (measured ones preferred) with the first moment price was 5% below the crash's peak.
func orderingFinding(ev Evidence, crash *Finding, liq []Finding) *Finding {
	if crash == nil {
		return nil
	}
	var l *Finding
	for i := range liq {
		if liq[i].Kind == KindLiqProxy {
			continue // a proxy cannot be placed in time precisely enough
		}
		if l == nil || liq[i].Severity > l.Severity {
			l = &liq[i]
		}
	}
	if l == nil {
		return nil
	}
	peakPrice, _ := crash.Metrics["peak_price"].(float64)
	if peakPrice <= 0 {
		return nil
	}
	var declineStart time.Time
	for _, c := range ev.Window {
		if !c.TS.Before(crash.Start) && c.C <= peakPrice*0.95 {
			declineStart = c.TS
			break
		}
	}
	if declineStart.IsZero() || l.Start.Before(crash.Start.Add(-time.Hour)) || l.Start.After(crash.End) {
		return nil
	}
	lead := declineStart.Sub(l.Start)
	first := lead > 0
	start, end := l.Start, declineStart
	if !first {
		start, end = declineStart, l.Start
	}
	phrase := fmt.Sprintf("Price had already fallen 5%% from its peak %s before the %s began.", dur(-lead), l.Kind)
	sev := 0.2
	if first {
		phrase = fmt.Sprintf("The %s began %s before price had fallen 5%% from its peak.", l.Kind, dur(lead))
		sev = 0.6
	}
	f := finding(KindOrdering, start, end, sev, l.Measured, phrase+" Order alone does not establish cause.",
		map[string]any{"liquidity_first": first, "lead_seconds": int64(lead.Seconds()), "liquidity_finding": l.ID, "crash_finding": crash.ID, "decline_start_ts": declineStart.Unix()},
		uniq(append(append([]string{}, l.Observations...), crash.Observations...)))
	return &f
}
