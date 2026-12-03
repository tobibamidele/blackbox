-- The lookalike corpus: historical crash events with resampled feature paths and what happened afterwards.

CREATE TABLE events (
    id              bigserial PRIMARY KEY,
    pool            text NOT NULL REFERENCES pools(address),
    token_mint      text NOT NULL,
    symbol          text,
    peak_ts         timestamptz NOT NULL,
    trough_ts       timestamptz NOT NULL,
    window_from     timestamptz NOT NULL,
    window_to       timestamptz NOT NULL,
    depth           double precision NOT NULL,   -- (peak - trough) / peak
    duration_hours  double precision NOT NULL,
    volume_multiple double precision NOT NULL,   -- peak event-hour volume / prior-week median hourly volume
    price_path      double precision[] NOT NULL, -- ln(close / peak price), resampled to 32 points
    volume_path     double precision[] NOT NULL, -- ln(1 + hourly volume / baseline median), 32 points
    impact_path     double precision[] NOT NULL, -- ln(price impact per dollar / baseline median), 32 points
    fwd_1h          double precision,            -- return from the trough close, null until that much time has passed
    fwd_6h          double precision,
    fwd_24h         double precision,
    created_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (pool, peak_ts)
);
CREATE INDEX events_depth_idx ON events(depth);

-- Pools whose history has been scanned for events, so corpus builds resume instead of repeating work.
CREATE TABLE corpus_pools (
    pool     text PRIMARY KEY REFERENCES pools(address),
    built_at timestamptz NOT NULL DEFAULT now(),
    events   int NOT NULL
);
