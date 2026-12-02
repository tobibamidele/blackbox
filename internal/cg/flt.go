package cg

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
)

// Flt decodes the numeric fields CoinGecko sends as JSON strings, numbers or null.
// Valid is false when the field was null, empty or absent, which matters: a missing
// market cap is not a market cap of zero.
type Flt struct {
	V     float64
	Valid bool
}

// UnmarshalJSON accepts "1.5", 1.5, null and "".
func (f *Flt) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "null" || s == `""` {
		return nil
	}
	s = strings.Trim(s, `"`)
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return fmt.Errorf("cg: bad number %q: %w", s, err)
	}
	f.V, f.Valid = v, true
	return nil
}

// Null converts to a nullable SQL value.
func (f Flt) Null() sql.NullFloat64 { return sql.NullFloat64{Float64: f.V, Valid: f.Valid} }
