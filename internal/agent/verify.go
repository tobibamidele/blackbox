package agent

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tobibamidele/blackbox/internal/detect"
	"github.com/tobibamidele/blackbox/internal/investigate"
)

// Report is what the model submits. The agent wraps it with provenance (bundle hash, model, skipped checks) before it is stored.
type Report struct {
	Headline    string          `json:"headline"`
	Timeline    []TimelineEntry `json:"timeline"`
	Hypotheses  []Hypothesis    `json:"hypotheses"`
	Conclusion  string          `json:"conclusion"`
	Limitations []string        `json:"limitations"`
}

// TimelineEntry is one dated beat of the story.
type TimelineEntry struct {
	TS             string   `json:"ts"`
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	FindingIDs     []string `json:"finding_ids"`
	ObservationIDs []string `json:"observation_ids"`
}

// Hypothesis is an explanation the evidence is consistent with.
type Hypothesis struct {
	Statement   string   `json:"statement"`
	Supports    []string `json:"supports"`
	Contradicts []string `json:"contradicts"`
	Confidence  string   `json:"confidence"`
}

// VerifyEnv is what the verifier checks a report against.
type VerifyEnv struct {
	From, To time.Time
	Findings map[string]detect.Finding
	Resolve  func(ref string) (investigate.Obs, bool)
}

// intent and identity language the evidence can never support: BLACKBOX reports what happened in the data, not who did it or why.
var forbidden = regexp.MustCompile(`(?i)\b(rug(ged|s)?(\s?pulls?|\s?pulled)?|scam(s|mer|mers|med)?|fraud(ulent)?|insiders?|manipulat\w*|malicious\w*|intentional(ly)?|deliberate(ly)?|stole|stolen|theft|criminals?|exploit(er|ers|ed)?|hack(ed|er|ers)?|dump(ed|ing)? on|pump[- ]and[- ]dump)\b`)

var (
	rePct  = regexp.MustCompile(`(-?\d[\d,]*(?:\.\d+)?)\s?%`)
	reUSD  = regexp.MustCompile(`\$\s?(\d[\d,]*(?:\.\d+)?)\s?(thousand|million|billion|[KkMmBb])?\b`)
	reMult = regexp.MustCompile(`(\d[\d,]*(?:\.\d+)?)\s?[x×]\b`)
)

type figure struct {
	raw      string  // as written
	value    float64 // numeric value, suffix applied
	decimals int     // digits after the point as written
	scale    float64 // 1, or 1e3/1e6/1e9 for K/M/B
	kind     byte    // '%', '$', 'x'
}

func parseNum(s string) (float64, int) {
	s = strings.ReplaceAll(s, ",", "")
	v, _ := strconv.ParseFloat(s, 64)
	d := 0
	if i := strings.IndexByte(s, '.'); i >= 0 {
		d = len(s) - i - 1
	}
	return v, d
}

// figures extracts every percentage, dollar amount and multiple ("4.5x") from prose.
func figures(text string) []figure {
	var out []figure
	for _, m := range rePct.FindAllStringSubmatch(text, -1) {
		v, d := parseNum(m[1])
		out = append(out, figure{raw: m[0], value: v, decimals: d, scale: 1, kind: '%'})
	}
	for _, m := range reUSD.FindAllStringSubmatch(text, -1) {
		v, d := parseNum(m[1])
		scale := 1.0
		switch strings.ToLower(m[2]) {
		case "k", "thousand":
			scale = 1e3
		case "m", "million":
			scale = 1e6
		case "b", "billion":
			scale = 1e9
		}
		out = append(out, figure{raw: m[0], value: v * scale, decimals: d, scale: scale, kind: '$'})
	}
	for _, m := range reMult.FindAllStringSubmatch(text, -1) {
		v, d := parseNum(m[1])
		out = append(out, figure{raw: m[0], value: v, decimals: d, scale: 1, kind: 'x'})
	}
	return out
}

// matches reports whether f agrees with any candidate within rounding of the digits written (or 0.5% relative).
func (f figure) matches(cands []float64) bool {
	for _, c := range cands {
		options := []float64{c}
		if f.kind == '%' {
			options = append(options, c*100) // metrics store some shares as fractions
		}
		for _, o := range options {
			tol := math.Max(0.5*math.Pow(10, -float64(f.decimals))*f.scale, 0.005*math.Abs(o)) + 1e-9
			if math.Abs(o-f.value) <= tol {
				return true
			}
		}
	}
	return false
}

// numbers collects every number inside a decoded JSON value.
func numbers(v any, skipKeys map[string]bool, out *[]float64) {
	switch t := v.(type) {
	case float64:
		*out = append(*out, t)
	case int:
		*out = append(*out, float64(t))
	case int64:
		*out = append(*out, float64(t))
	case map[string]any:
		for k, e := range t {
			if !skipKeys[k] {
				numbers(e, skipKeys, out)
			}
		}
	case []any:
		for _, e := range t {
			numbers(e, skipKeys, out)
		}
	}
}

var skipTimeKeys = map[string]bool{"ts": true, "block": true, "snapshot_ts": true, "peak_ts": true, "trough_ts": true, "decline_start_ts": true}

// findingNumbers returns the figures a finding supports: its metrics and the figures in its own summary text.
func findingNumbers(f detect.Finding) []float64 {
	var out []float64
	numbers(f.Metrics, skipTimeKeys, &out)
	for _, fg := range figures(f.Summary) {
		out = append(out, fg.value)
	}
	return out
}

// Verify checks a report against the evidence and returns every problem found, phrased so the model can fix them.
// An empty result means the report passed. The checks are deterministic: schema, citations that exist and are
// near the claimed time, every percentage, dollar amount and multiple traceable to cited evidence, no intent or
// identity language, and confidence that the cited evidence can carry.
func Verify(r Report, env VerifyEnv) []string {
	var errs []string
	bad := func(format string, a ...any) { errs = append(errs, fmt.Sprintf(format, a...)) }

	if strings.TrimSpace(r.Headline) == "" {
		bad("headline is empty")
	}
	if strings.TrimSpace(r.Conclusion) == "" {
		bad("conclusion is empty")
	}
	if len(r.Limitations) == 0 {
		bad("limitations must list at least one thing the evidence cannot show")
	}
	if n := len(r.Timeline); n < 1 || n > 12 {
		bad("timeline must have 1 to 12 entries, has %d", n)
	}
	if len(r.Hypotheses) > 5 {
		bad("at most 5 hypotheses are allowed, got %d", len(r.Hypotheses))
	}

	// All numbers in any finding, for loosely-checked summary text (headline, conclusion, hypotheses, limitations).
	var allNums []float64
	ids := make([]string, 0, len(env.Findings))
	for id, f := range env.Findings {
		allNums = append(allNums, findingNumbers(f)...)
		ids = append(ids, id)
	}
	sort.Strings(ids)

	checkText := func(where, text string, cands []float64, cited string) {
		if m := forbidden.FindString(text); m != "" {
			bad("%s uses %q: describe what the data shows, not who did it or why (say, for example, 'consistent with a liquidity-driven selloff')", where, m)
		}
		for _, f := range figures(text) {
			if !f.matches(cands) {
				bad("%s: %q does not match any figure in %s. Quote figures exactly as they appear in tool results%s", where, strings.TrimSpace(f.raw), cited, hint(f, cands))
			}
		}
	}

	var last time.Time
	for i, e := range r.Timeline {
		where := fmt.Sprintf("timeline[%d]", i)
		ts, err := time.Parse(time.RFC3339, e.TS)
		switch {
		case err != nil:
			bad("%s.ts %q is not RFC 3339", where, e.TS)
			continue
		case ts.Before(env.From.Add(-time.Hour)) || ts.After(env.To.Add(time.Hour)):
			bad("%s.ts %s is outside the investigation window %s to %s", where, e.TS, env.From.Format(time.RFC3339), env.To.Format(time.RFC3339))
		case !last.IsZero() && ts.Before(last):
			bad("%s.ts %s is earlier than the previous entry; order the timeline oldest first", where, e.TS)
		}
		last = ts
		if strings.TrimSpace(e.Title) == "" || strings.TrimSpace(e.Description) == "" {
			bad("%s needs a title and a description", where)
		}
		if len(e.Title) > 120 || len(e.Description) > 700 {
			bad("%s is too long (title 120 chars, description 700)", where)
		}
		if len(e.FindingIDs)+len(e.ObservationIDs) == 0 {
			bad("%s cites nothing: add finding_ids and/or observation_ids", where)
			continue
		}

		cands := []float64{}
		near := false
		for _, id := range e.FindingIDs {
			f, ok := env.Findings[id]
			if !ok {
				bad("%s cites unknown finding %q (valid ids: %s)", where, id, strings.Join(ids, ", "))
				continue
			}
			cands = append(cands, findingNumbers(f)...)
			if !ts.Before(f.Start.Add(-30*time.Minute)) && !ts.After(f.End.Add(30*time.Minute)) {
				near = true
			}
		}
		for _, ref := range e.ObservationIDs {
			o, ok := env.Resolve(ref)
			if !ok {
				bad("%s cites unknown observation %q", where, ref)
				continue
			}
			numbers(o.Data, skipTimeKeys, &cands)
			if d := tsOf(o) - ts.Unix(); d >= -1800 && d <= 1800 {
				near = true
			}
		}
		if !near && len(e.FindingIDs)+len(e.ObservationIDs) > 0 {
			bad("%s.ts %s is not within 30 minutes of anything it cites; cite evidence from that moment", where, e.TS)
		}
		checkText(where+".description", e.Description, cands, "the evidence cited by this entry")
		checkText(where+".title", e.Title, cands, "the evidence cited by this entry")
	}

	checkText("headline", r.Headline, allNums, "the findings")
	checkText("conclusion", r.Conclusion, allNums, "the findings")
	for i, l := range r.Limitations {
		checkText(fmt.Sprintf("limitations[%d]", i), l, allNums, "the findings")
	}
	for i, h := range r.Hypotheses {
		where := fmt.Sprintf("hypotheses[%d]", i)
		if strings.TrimSpace(h.Statement) == "" {
			bad("%s.statement is empty", where)
		}
		checkText(where+".statement", h.Statement, allNums, "the findings")
		if h.Confidence != "low" && h.Confidence != "medium" && h.Confidence != "high" {
			bad("%s.confidence must be low, medium or high", where)
		}
		if len(h.Supports)+len(h.Contradicts) == 0 {
			bad("%s must cite at least one finding in supports or contradicts", where)
		}
		measured := 0
		for _, id := range append(append([]string{}, h.Supports...), h.Contradicts...) {
			if _, ok := env.Findings[id]; !ok {
				bad("%s cites unknown finding %q (valid ids: %s)", where, id, strings.Join(ids, ", "))
			}
		}
		for _, id := range h.Supports {
			if f, ok := env.Findings[id]; ok && f.Measured {
				measured++
			}
		}
		if h.Confidence == "high" && measured < 2 {
			bad("%s has confidence high but fewer than 2 supporting findings are measured (not proxy); lower the confidence or cite more measured evidence", where)
		}
	}
	return errs
}

// hint lists a few figures from the cited evidence so a rejected report can be repaired in one step.
func hint(f figure, cands []float64) string {
	seen := map[string]bool{}
	var shown []string
	for _, c := range cands {
		s := strconv.FormatFloat(math.Round(c*1000)/1000, 'f', -1, 64)
		if c != 0 && !seen[s] && len(shown) < 8 {
			seen[s] = true
			shown = append(shown, s)
		}
	}
	if len(shown) == 0 {
		return ""
	}
	return " (figures available: " + strings.Join(shown, ", ") + ")"
}
