-- Market data ingested from CoinGecko / GeckoTerminal. All writes are idempotent upserts.

CREATE TABLE tokens (
    mint        text PRIMARY KEY,
    symbol      text,
    name        text,
    decimals    int,
    first_seen  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE pools (
    address     text PRIMARY KEY,
    network     text NOT NULL,
    token_mint  text NOT NULL REFERENCES tokens(mint),
    quote_mint  text,
    dex         text,
    name        text,
    created_at  timestamptz,
    -- tracked pools are snapshotted every minute by the watchtower so we accumulate our own liquidity history.
    tracked     boolean NOT NULL DEFAULT false,
    updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX pools_token_idx ON pools(token_mint);
CREATE INDEX pools_tracked_idx ON pools(tracked) WHERE tracked;

-- OHLCV from the pool OHLCV endpoint. tf is one of m1, m5, m15, h1. Volume is USD.
CREATE TABLE candles (
    pool  text NOT NULL REFERENCES pools(address),
    tf    text NOT NULL,
    ts    timestamptz NOT NULL,
    o double precision NOT NULL,
    h double precision NOT NULL,
    l double precision NOT NULL,
    c double precision NOT NULL,
    v double precision NOT NULL,
    PRIMARY KEY (pool, tf, ts)
);

-- Which [from,to] ranges of candles we have already fetched, so absence of a candle
-- (no swaps in that interval) is distinguishable from "never fetched".
CREATE TABLE candle_coverage (
    pool    text NOT NULL REFERENCES pools(address),
    tf      text NOT NULL,
    from_ts timestamptz NOT NULL,
    to_ts   timestamptz NOT NULL,
    PRIMARY KEY (pool, tf, from_ts, to_ts)
);

-- Swaps. trade_id is CoinGecko's trade identifier. side is buy|sell from the base token's viewpoint.
-- price_usd is the base token price in USD at the trade, base_amount the base token quantity.
CREATE TABLE trades (
    pool         text NOT NULL REFERENCES pools(address),
    trade_id     text NOT NULL,
    ts           timestamptz NOT NULL,
    block_number bigint,
    tx_hash      text,
    wallet       text,
    side         text NOT NULL,
    volume_usd   double precision NOT NULL,
    price_usd    double precision NOT NULL,
    base_amount  double precision NOT NULL,
    anomalous    boolean NOT NULL DEFAULT false,
    PRIMARY KEY (pool, trade_id)
);
CREATE INDEX trades_pool_ts_idx ON trades(pool, ts);

-- Liquidity add/remove events (Solana: PumpSwap and Meteora DAMM v2 only). raw keeps the full CoinGecko attributes.
CREATE TABLE liquidity_events (
    pool         text NOT NULL REFERENCES pools(address),
    event_id     text NOT NULL,
    ts           timestamptz NOT NULL,
    block_number bigint,
    tx_hash      text,
    wallet       text,
    kind         text NOT NULL, -- add | remove
    volume_usd   double precision NOT NULL,
    raw          jsonb NOT NULL,
    PRIMARY KEY (pool, event_id)
);
CREATE INDEX liquidity_events_pool_ts_idx ON liquidity_events(pool, ts);

-- Our own history of pool state, written by the watchtower and by investigations. This is the only
-- source of measured reserve history because CoinGecko exposes only the current reserve.
CREATE TABLE pool_snapshots (
    pool        text NOT NULL REFERENCES pools(address),
    ts          timestamptz NOT NULL,
    price_usd   double precision,
    reserve_usd double precision,
    fdv_usd     double precision,
    vol_24h_usd double precision,
    buys_24h    int,
    sells_24h   int,
    buyers_24h  int,
    sellers_24h int,
    PRIMARY KEY (pool, ts)
);

-- Token-level state: token info (authorities, honeypot, developer holding, holder count), the top
-- holders list (max 40 on Solana, current state only), and the holder-count chart as returned by CoinGecko.
CREATE TABLE token_snapshots (
    mint           text NOT NULL REFERENCES tokens(mint),
    ts             timestamptz NOT NULL,
    holders_count  bigint,
    top10_pct      double precision,
    info           jsonb,
    top_holders    jsonb,
    holders_chart  jsonb,
    PRIMARY KEY (mint, ts)
);

-- SOL/USD price used as the market benchmark for market-relative returns.
CREATE TABLE benchmark_prices (
    symbol text NOT NULL,
    ts     timestamptz NOT NULL,
    price  double precision NOT NULL,
    PRIMARY KEY (symbol, ts)
);

-- One row per ingest of a pool window, with a machine readable record of what each source returned.
-- Investigations quote this so every report states exactly which data was and was not available.
CREATE TABLE ingest_runs (
    id          bigserial PRIMARY KEY,
    pool        text NOT NULL,
    window_from timestamptz NOT NULL,
    window_to   timestamptz NOT NULL,
    started_at  timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    coverage    jsonb,
    error       text
);

-- Postgres-backed job queue (SKIP LOCKED). Used by the worker for window ingests and later investigations.
CREATE TABLE jobs (
    id           bigserial PRIMARY KEY,
    kind         text NOT NULL,
    payload      jsonb NOT NULL DEFAULT '{}',
    status       text NOT NULL DEFAULT 'queued', -- queued | running | done | dead
    attempts     int NOT NULL DEFAULT 0,
    max_attempts int NOT NULL DEFAULT 3,
    run_at       timestamptz NOT NULL DEFAULT now(),
    locked_at    timestamptz,
    last_error   text,
    created_at   timestamptz NOT NULL DEFAULT now(),
    finished_at  timestamptz
);
CREATE INDEX jobs_claim_idx ON jobs(run_at) WHERE status IN ('queued','running');
