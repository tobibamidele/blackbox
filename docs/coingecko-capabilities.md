# CoinGecko capabilities (from documentation, Dec 1 2026)

**Plan assumed: Analyst** (what hackathon builders receive): 500 requests/minute, 500k credits/month. Everything below is Analyst-tier or lower. `/v1/health` and `make probe` show the live limits; the probe prints `/key` so you can confirm the plan.

This is what the code assumes, taken from CoinGecko's docs and changelog. `make probe` verifies it
against your key and writes `docs/coingecko-probe.md` with real status codes, headers and samples.
Where the two disagree, the probe wins: update this file and the single code location noted.

| Need | Endpoint | Notes |
|---|---|---|
| Plan, limits, credits | `GET /key` | Analyst: 500 req/min, 500k credits/month, 1 credit per call |
| Pool state | `/onchain/networks/solana/pools/{addr}` and `/pools/multi/{a,b,…}` | multi takes up to 50; `reserve_in_usd` is current only |
| Candles | `/pools/{addr}/ohlcv/{minute\|hour\|day}` | `aggregate`, `limit` ≤ 1000, `before_timestamp`; newest first; ≤ 6 months per call; no candle for intervals without swaps |
| Trades | `/pools/{addr}/trades/range` | `from`/`to` ≤ 30 days, cursor paging, `per_page` ≤ 300, wallet in `tx_from_address`, `is_anomalous` |
| Liquidity events | `/pools/{addr}/liquidity_events` | Solana: PumpSwap and Meteora DAMM v2 only (others 400), from May 2026 |
| Token info | `/tokens/{mint}/info` | authorities, honeypot, developer holding, holder count and top-10 share |
| Top holders | `/tokens/{mint}/top_holders` | Analyst+, beta, max 40 on Solana, current state only |
| Holder history | `/tokens/{mint}/holders_chart` | holder count over 7/30/max days; shape recorded by probe |
| SOL benchmark | `/coins/solana/market_chart/range` | granularity chosen by range |
| Discovery | `/onchain/search/pools`, `/trending_pools`, `/tokens/{mint}/pools` | |

Not available from CoinGecko: historical reserves, historical holder concentration.
Both are covered by watchtower snapshots from the moment a pool is tracked.
