# HTTP API (Phase 1)

Base path `/v1`. JSON only. Every error has the shape:

```json
{ "error": { "code": "bad_request", "message": "tf must be one of m1, m5, m15, h1" } }
```

Codes: `bad_request` (400), `not_found` (404), `rate_limited` (429, with `Retry-After`), `upstream_error` (502, CoinGecko failed), `internal` (500).
Clients are limited to 120 requests/minute per IP (burst 30).

Numeric fields that CoinGecko may not know are `null`, never `0`.

## GET /v1/health
Response `200`:
```json
{ "status": "ok|degraded", "version": "dev", "db_ok": true, "cg_ok": true, "cg_calls": 42, "cg_rate_limited": 0 }
```

## GET /v1/search?q={text}
`q` is a token name, symbol, or pool/token address (min 2 chars). One result per token, represented by its most liquid pool.
```json
{ "results": [ { "mint": "…", "symbol": "BONK", "name": "Bonk", "top_pool": "…", "reserve_usd": 250000.5, "vol_24h_usd": 88000.25 } ] }
```

## GET /v1/trending
```json
{ "pools": [ { "pool": "…", "mint": "…", "symbol": "…", "price_change_24h": -12.5, "vol_24h_usd": 88000.25 } ] }
```

## GET /v1/tokens/{mint}
`404` when CoinGecko knows no pools for the mint. `latest_snapshot` is our own most recent watchtower snapshot of the token's most liquid pool, `null` if that pool is not tracked.
```json
{
  "token": { "mint": "…", "symbol": "…", "name": "…", "decimals": 6, "info": { "…CoinGecko token info attributes…": null } },
  "pools": [ { "address": "…", "dex": "pumpswap", "name": "AAA / SOL", "created_at": "2026-11-29T10:00:00Z", "reserve_usd": 250000.5, "vol_24h_usd": 88000.25 } ],
  "tracked": true,
  "latest_snapshot": { "ts": "2026-12-01T12:00:00Z", "price_usd": 0.0123, "reserve_usd": 250000.5, "vol_24h_usd": 88000.25 }
}
```

## GET /v1/pools/{pool}/candles?tf=&from=&to=
| param | default | notes |
|---|---|---|
| `tf` | `h1` | `m1`, `m5`, `m15`, `h1` |
| `to` | now | RFC 3339 or unix seconds |
| `from` | `to` minus 6h/24h/3d/14d for m1/m5/m15/h1 | at most 5000 candles per request |

The first request for a range fetches from CoinGecko and stores it; repeats are served from Postgres.
`coverage.gaps` lists spans (unix seconds) with no candle. A gap means no swaps happened or CoinGecko holds no data; it is **not** zero volume.
```json
{
  "pool": "…", "tf": "m5",
  "candles": [ { "ts": 1764590400, "o": 1.0, "h": 1.01, "l": 0.99, "c": 1.0, "v": 120.5 } ],
  "coverage": { "from": 1764583200, "to": 1764588600, "gaps": [ { "from": 1764585000, "to": 1764585000 } ] }
}
```

## Operator commands (worker binary)
```
worker ingest POOL [-from RFC3339] [-to RFC3339]   enqueue a window ingest (default: last 24h)
worker track POOL                                   add a pool to the watchtower
```

## Coming in later phases
Investigations (`POST /v1/investigations`, SSE stream, evidence, similar events, bundle), publishing (`publish/prepare`, `publish/confirm`), case registry and challenges. They are specified in the build plan and land with their features.
