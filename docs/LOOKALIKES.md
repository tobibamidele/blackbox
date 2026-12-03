# Lookalike matching

For an investigated crash, BLACKBOX finds historical crashes that looked similar and shows what happened afterwards. It is presented as a distribution of outcomes, never as a prediction: similar shapes do not guarantee similar futures, and the corpus is small.

## The corpus
`worker corpus [N]` (also run at startup if empty, then daily) discovers up to N Solana pools from trending, top-volume and newest listings, loads 30 days of hourly candles for each (one call per pool), and stores every crash: a fall of at least 30% from the highest close within the preceding 12 hours (`detect.FindCrashes`; deepest wins overlaps).
Pools scanned in the last 12 hours are skipped, so builds resume. Events need at least 24 hours of pool history before the peak.

## Features (`internal/lookalike`)
Each event is reduced to three 32-point paths on an hourly grid from 6 hours before the peak to 6 hours after the trough, plus scalars:
- **price**: ln(close / peak price). Hours without swaps carry the last close forward.
- **volume**: ln(1 + hourly volume / the pool's median hourly volume over the week before the peak).
- **impact**: ln(price impact per dollar / its prior-week median), where impact is (high - low) / open / volume. Clamped to +/-5.
- **scalars**: depth, duration in hours, and the peak event-hour volume as a multiple of baseline.

## Distance
`0.50 * DTW(price) + 0.25 * RMS(volume) + 0.15 * RMS(impact) + 0.10 * scalars`, with DTW in a Sakoe-Chiba band of 4 so crashes slightly faster or slower still match. Similarity is `1 / (1 + distance)`.
The weights are heuristics, not fitted values. Events from the same pool within 24 hours of the query's peak are excluded (they are the same crash).

## Outcomes
Forward returns are measured from the trough close at 1, 6 and 24 hours, and are `null` until that much hourly data exists. The distribution reports count, median and quartiles over matches that have the data, so a crash from an hour ago contributes nothing yet and the count says how thin the evidence is.

## Limits worth stating
- Query features are built from the investigation's hourly candles while the peak and trough come from the finer detector, so even an identical crash scores below 1.
- 30 days of hourly history per pool means events are recent and the corpus is only as large as the pools scanned.
- Survivorship: pools CoinGecko still lists are over-represented relative to ones that went to zero and vanished.
