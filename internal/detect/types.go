// Package detect holds BLACKBOX's deterministic forensic detectors. They are pure functions of the
// loaded Evidence: the same evidence always yields the same findings, so findings can be hashed,
// published and independently recomputed. Detectors never guess: when data needed for a check is
// missing they record a Skipped entry with the reason instead of returning a weaker answer silently.
package detect

import (
	"time"

	"github.com/tobibamidele/blackbox/internal/store"
	"github.com/tobibamidele/blackbox/internal/tf"
)

// Version identifies the detector logic. Bump it whenever a threshold or algorithm changes,
// because it is part of every evidence bundle.
const Version = "detect/1"

// Evidence is everything the detectors may look at for one pool window.
type Evidence struct {
	Pool     store.Pool
	From, To time.Time
	WindowTF tf.TF

	Window     []store.Candle         // candles of WindowTF inside [From, To]
	Hourly     []store.Candle         // h1 candles in [From-7d, To], used for baselines
	Trades     []store.Trade          // swaps inside [From, To]; anomalous ones are flagged, not removed
	LiqEvents  []store.LiquidityEvent // liquidity events in [From-7d, To]
	PoolSnaps  []store.PoolSnapshot   // our own pool snapshots in [From-7d, To]
	TokenSnaps []store.TokenSnapshot  // token snapshots from From-7d until now
	Bench      []store.BenchPoint     // SOL/USD in [From-7d, To]

	// Sources maps each ingest source to its status (ok, empty, unsupported, failed).
	Sources map[string]string
}

// Finding is one thing a detector observed. Observations are stable references to the raw rows
// behind it (see internal/investigate for the reference formats).
type Finding struct {
	ID           string         `json:"id"`
	Kind         string         `json:"kind"`
	Start        time.Time      `json:"start"`
	End          time.Time      `json:"end"`
	Severity     float64        `json:"severity"` // 0..1
	Measured     bool           `json:"measured"` // false when derived from a proxy rather than measured data
	Summary      string         `json:"summary"`
	Metrics      map[string]any `json:"metrics"`
	Observations []string       `json:"observations"`
}

// Skipped records a check that could not run and why.
type Skipped struct {
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
}

// Episode groups findings that overlap in time into one story beat.
type Episode struct {
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	Findings []string  `json:"findings"`
}

// Result is the output of Run.
type Result struct {
	Version  string    `json:"version"`
	Findings []Finding `json:"findings"`
	Skipped  []Skipped `json:"skipped"`
	Episodes []Episode `json:"episodes"`
}

// Finding kinds.
const (
	KindCrash         = "price_crash"
	KindVolumeSpike   = "volume_spike"
	KindVolumeDryup   = "volume_dryup"
	KindLiqRemoval    = "liquidity_removal"
	KindReserveDrop   = "reserve_drop"
	KindLiqProxy      = "liquidity_proxy_deterioration"
	KindOrdering      = "liquidity_price_ordering"
	KindSellPressure  = "sell_pressure"
	KindHolderDrain   = "holder_drain"
	KindConcentration = "holder_concentration_shift"
	KindMarketRel     = "market_relative"
	KindTokenContext  = "token_context"
	KindDataQuality   = "data_quality"
)

// informational kinds are context for the report and are not part of the crash story's episodes.
var informational = map[string]bool{KindTokenContext: true, KindDataQuality: true, KindMarketRel: true}
