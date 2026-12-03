package investigate

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/tobibamidele/blackbox/internal/detect"
	"github.com/tobibamidele/blackbox/internal/store"
)

// AnalystInput is everything an analyst (the LLM agent) receives about a finished detection run.
type AnalystInput struct {
	Inv        *store.Investigation
	Loaded     *Loaded
	Result     detect.Result
	BundleHash string // hex SHA-256 of the canonical bundle; reports bind themselves to it
	// Emit appends an event to the investigation's event log (shown live in the UI).
	Emit func(kind string, data any)
}

// Analyst turns findings into a verified, cited report. It lives behind an interface so this package
// does not depend on the agent or on any model provider. A nil Analyst means investigations stop at
// findings and the bundle.
type Analyst interface {
	// Analyze returns the report as JSON. Returning *ReportRejected means the model produced reports that
	// failed verification; any other error is an infrastructure failure (network, budget, provider).
	Analyze(ctx context.Context, in AnalystInput) (json.RawMessage, error)
}

// ReportRejected is returned when every attempt failed the verifier. Findings and the bundle remain valid.
type ReportRejected struct{ Reasons []string }

func (e *ReportRejected) Error() string {
	return "report rejected by the verifier: " + strings.Join(e.Reasons, "; ")
}
