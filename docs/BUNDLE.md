# Evidence bundle

An investigation commits to its evidence with a bundle: a JSON document serialised with RFC 8785 (JSON Canonicalization Scheme) and hashed with SHA-256.
That hash is what is published on Solana in a later phase, so anyone can fetch the bundle, hash it, and compare.

## Layout (`schema: blackbox.bundle/1`)
```
schema, network, pool, pool_name, dex, token_mint
window_from, window_to   unix seconds
window_tf                candle timeframe used for the window (m1, m5, m15 or h1)
detector_version         e.g. detect/1
sources                  ingest status and count per CoinGecko source
datasets                 per evidence table: count, first_ts, last_ts, sha256
findings, episodes, skipped
observations             the full raw rows cited by findings, sorted by id
```
`datasets.*.sha256` is the SHA-256 of the canonical JSON of every row in the table, newline-separated in time order. It commits the bundle to
the complete evidence (including rows no finding cites) without embedding it. Tables: `candles_window`, `candles_hourly`, `trades`, `liquidity_events`, `pool_snapshots`, `token_snapshots`, `benchmark_sol`.

## Why it is reproducible
- Findings are deterministic functions of the evidence, and metrics are rounded to 6 decimals.
- Canonicalisation sorts keys by UTF-16 code units, formats numbers as ECMAScript does, and escapes strings the way `JSON.stringify` does, so any RFC 8785 implementation produces the same bytes.
- The database stores the bundle as `jsonb`, which does not preserve key order or number text. The API therefore re-canonicalises the stored document and refuses to serve it if it no longer hashes to the recorded hash.

## What the hash proves, and what it does not
It proves which findings and evidence an author committed to, and when. It does not prove CoinGecko's data was right: the trust anchor for inputs is CoinGecko and, for our own snapshots, the watchtower's clock.
Pool and token snapshots are our observations; the bundle says which datasets they fill.
