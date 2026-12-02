// Package tf defines the candle timeframes BLACKBOX stores and serves.
// Names are stable identifiers used in the database and the HTTP API.
package tf

import "time"

// TF maps our timeframe name to CoinGecko's (timeframe, aggregate) pair.
type TF struct {
	Name      string        // m1, m5, m15, h1
	Timeframe string        // CoinGecko path segment: minute | hour
	Aggregate int           // CoinGecko aggregate parameter
	Step      time.Duration // candle width
}

// All lists the supported timeframes, finest first.
var All = []TF{
	{"m1", "minute", 1, time.Minute},
	{"m5", "minute", 5, 5 * time.Minute},
	{"m15", "minute", 15, 15 * time.Minute},
	{"h1", "hour", 1, time.Hour},
}

// Parse returns the timeframe with the given name.
func Parse(name string) (TF, bool) {
	for _, t := range All {
		if t.Name == name {
			return t, true
		}
	}
	return TF{}, false
}

// Pick returns the finest timeframe that covers span with at most maxCandles candles.
func Pick(span time.Duration, maxCandles int) TF {
	for _, t := range All {
		if int(span/t.Step)+1 <= maxCandles {
			return t
		}
	}
	return All[len(All)-1]
}
