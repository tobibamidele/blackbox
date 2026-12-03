# Detectors

All detectors are pure functions of the loaded evidence (`internal/detect`). The same evidence always produces the same findings,
which is what lets a finding be hashed, published and recomputed by someone else. When a check lacks the data it needs it records a
`skipped` entry with the reason instead of returning a weaker answer. Thresholds live next to each detector; change any of them and bump
`detect.Version`, which is part of every bundle.

`measured: true` means the finding rests on data CoinGecko reported or we recorded. `measured: false` marks a proxy.

| Kind | Needs | Fires when | Notes |
|---|---|---|---|
| `price_crash` | at least 5 window candles | drawdown of 15%+ on candle closes (peak to trough; an episode ends at a new high). Top 3 reported | closes, not wicks, define peaks. `recovered_fraction` says how much came back by window end |
| `volume_spike` | 24h+ of pre-window history | a 15-minute block runs at 4+ robust z-scores and 3x or more the pool's prior-week median hourly volume | baseline is zero-filled for no-swap hours but starts at pool creation. Only blocks fully inside the window count |
| `volume_dryup` | baseline median of $50/h or more | 3+ consecutive blocks at or under 10% of baseline | |
| `liquidity_removal` | liquidity events (PumpSwap, Meteora DAMM v2) | $1,000+ removed in any 15 minutes and 20%+ of the pool (relative to our snapshot reserve), or 50%+ of prior-week adds when we hold no snapshot | measured. States its basis and the number of distinct wallets |
| `reserve_drop` | 2+ of our pool snapshots in the window | reserve falls 30%+ between snapshots | measured, but only for periods we were watching |
| `liquidity_proxy_deterioration` | 24 baseline and 2 window hourly candles | median price impact per dollar (range / open / volume) is 5x the prior week | **proxy** (`measured: false`) |
| `liquidity_price_ordering` | a price crash and a non-proxy liquidity finding | liquidity finding starts within an hour before the crash and the first 5% drop | says which came first and by how long. Order does not establish cause |
| `sell_pressure` | 20+ non-anomalous trades in the crash (or window) | imbalance 0.6+, or 0.3+ with top-5 sellers 50%+ of sell volume or a 5x burst | lists the top sellers' wallet addresses as facts; never infers identity. CoinGecko-flagged anomalous trades are excluded and counted |
| `holder_drain` | holder-count chart with 2+ points around the window | holder count falls 10%+ | chart parsed shape-agnostically (longest array of [timestamp, count]) until the probe records its exact format |
| `holder_concentration_shift` | token snapshots before and after the window | top-10 share moves 5+ points | CoinGecko keeps no concentration history, so this exists only for tokens we were already watching |
| `market_relative` | 24+ hours of paired token and SOL prices before the window | always when data exists | beta and R² from hourly log returns; `classification` is `market_wide`, `token_specific` or `in_line` |
| `token_context` | a token snapshot with info | always when data exists | mint and freeze authority, honeypot flag. Snapshot time is stated: it may be after the event |
| `data_quality` | none | always | candles present vs possible, trade count, and every ingest source's status |

Episodes group findings (excluding the three context kinds `token_context`, `data_quality`, `market_relative`) that overlap or sit within 30 minutes of each other.
