# Architecture (Phases 1-2: data foundation, detectors and evidence bundle)

```
                 CoinGecko Pro API
                       ^  one shared token bucket (internal/cg)
   +-------------------+-----------------------+
   |                   |                       |
 cmd/api           cmd/worker               cmd/probe
 httpapi           watchtower + job queue   endpoint capability report
   |                   |
   +---- internal/ingest (window ingest, coverage report) ----+
                       |
                  internal/store  ->  Postgres
```

## Packages
| Package | Responsibility |
|---|---|
| `internal/cg` | Typed CoinGecko client: retries (429 honours Retry-After, 5xx backoff with jitter), shared rate limiter, pagination helpers. |
| `internal/ratelimit` | Token bucket used for outbound CoinGecko budget and inbound per-IP throttling. |
| `internal/store` | SQL, embedded migrations, idempotent bulk upserts (unnest), Postgres job queue (`FOR UPDATE SKIP LOCKED`). |
| `internal/ingest` | Pulls a pool window (candles, trades, liquidity events, token state, SOL benchmark) and returns a `Coverage` report that says what each source returned. |
| `internal/watchtower` | Snapshots tracked pools (50 per call) and tokens, building our own liquidity history. |
| `internal/worker` | Runs queued jobs with retry and dead-lettering. |
| `internal/detect` | Deterministic detectors over loaded evidence, findings with evidence references, episodes. See [DETECTORS.md](DETECTORS.md). |
| `internal/investigate` | Loads evidence from Postgres, builds row views and dataset digests, creates and runs investigations (ingest, detect, bundle). |
| `internal/agent` | Tool-calling investigation loop and the deterministic report verifier. See [AGENT.md](AGENT.md). |
| `internal/llm` | Provider-neutral tool-calling interface with Anthropic, OpenAI-compatible (OpenRouter, OpenAI) and Gemini adapters. |
| `internal/lookalike`, `internal/corpus` | Crash feature extraction, DTW ranking and outcome distributions; the corpus builder. See [LOOKALIKES.md](LOOKALIKES.md). |
| `internal/canonjson` | RFC 8785 canonical JSON and hashing. |
| `internal/httpapi` | Routes, JSON errors, SSE, CORS, per-IP throttling, recovery. |

## Decisions worth knowing
- **Coverage over silence.** Only the pool fetch is fatal. Every other source records `ok | empty | unsupported | failed`. Later, reports quote this so conclusions never rest on data that was not there.
- **Gaps are not zeros.** OHLCV omits intervals without swaps. We never request empty intervals, and the API returns gaps explicitly.
- **Own liquidity history.** CoinGecko exposes only the current reserve, and liquidity events exist only for PumpSwap and Meteora DAMM v2 on Solana. The watchtower snapshots reserves from the moment a pool is investigated or tracked.
- **Credit budget.** Analyst allows 500k credits/month at 1 credit per call. Watchtower polls via the multi-pool endpoint: 50 pools per call.
- **Idempotent writes.** Every ingest can be re-run or resumed; `ingest_runs` records each run with its coverage.
- **Assumptions to verify with the probe** (all isolated to one place each): which side of a trade is the base token (`cg/onchain.go` TradesRange), the `holders_chart` response shape (stored raw until a detector needs it), liquidity event field names (stored raw as jsonb), and how far back trades/OHLCV reach for a given pool.

## Investigation flow
`POST /v1/investigations` -> row in `investigations` plus an `investigate` job -> worker: status `ingesting` (window ingest, coverage saved) -> `detecting`
(load evidence, run detectors, save findings) -> bundle built, canonicalised and hashed -> `investigating` (agent, if configured) -> `ready`. Every transition and finding is appended to
`investigation_events`, which the SSE endpoint tails (resumable by event id). A failed stage sets `failed` and the job queue retries; ingest is idempotent.

## Observation references
Findings cite raw rows by stable string references (`candle:m1:1764590400`, `trade:{id}`, `liq:{id}`, `psnap:`, `tsnap:`, `bench:`) instead of database ids,
so the same reference means the same row in the bundle, the evidence endpoint and, later, the agent's report and the on-chain commitment.

## Next phases
Anchor program -> frontend. See the build plan.
