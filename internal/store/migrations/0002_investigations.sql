-- Investigations, their findings, and an append-only event log that the UI tails over SSE.

CREATE TABLE investigations (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    pool        text NOT NULL REFERENCES pools(address),
    token_mint  text NOT NULL,
    window_from timestamptz NOT NULL,
    window_to   timestamptz NOT NULL,
    -- queued | ingesting | detecting | investigating | ready | report_failed | failed
    status      text NOT NULL DEFAULT 'queued',
    error       text,
    coverage    jsonb,         -- ingest coverage: what each data source returned
    detection   jsonb,         -- detector version, episodes, and detectors that could not run (with reasons)
    bundle      jsonb,         -- the evidence bundle (canonical JSON is regenerated from this)
    bundle_hash bytea,         -- sha256 of the canonical bundle bytes
    report      jsonb,         -- the agent's cited report (later phase)
    report_hash bytea,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    CHECK (window_to > window_from)
);
CREATE INDEX investigations_pool_idx ON investigations(pool, window_from, window_to, created_at DESC);

-- Findings are deterministic functions of the evidence. id is stable (kind + start time) so reports can cite it.
CREATE TABLE findings (
    investigation_id uuid NOT NULL REFERENCES investigations(id) ON DELETE CASCADE,
    id               text NOT NULL,
    kind             text NOT NULL,
    start_ts         timestamptz NOT NULL,
    end_ts           timestamptz NOT NULL,
    severity         real NOT NULL,
    measured         boolean NOT NULL,   -- false when derived from a proxy rather than measured data
    summary          text NOT NULL,
    metrics          jsonb NOT NULL,
    observations     text[] NOT NULL,    -- stable references to raw rows, resolved by the evidence endpoint
    PRIMARY KEY (investigation_id, id)
);

CREATE TABLE investigation_events (
    id               bigserial PRIMARY KEY,
    investigation_id uuid NOT NULL REFERENCES investigations(id) ON DELETE CASCADE,
    kind             text NOT NULL,      -- status | finding | agent_step | report | done | error
    data             jsonb NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX investigation_events_idx ON investigation_events(investigation_id, id);
