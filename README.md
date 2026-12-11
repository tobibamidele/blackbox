# BLACKBOX

**Forensics for Solana token crashes.**

Built for the **Superteam × CoinGecko _Long Tail_ hackathon (1–15 Dec 2026)**.

Paste a Solana pool, and BLACKBOX reconstructs what actually happened to the
token: it ingests CoinGecko market data for the window, runs deterministic
detectors over the evidence, lets an LLM agent explain the crash — with every
claim cited to a finding or a raw observation and checked by a verifier — finds
historical lookalike crashes and what followed them, and commits the whole case
to a canonical, hash-verified **evidence bundle**.

> The long tail of Solana tokens crashes constantly and almost never gets
> explained. A price chart alone can't tell a liquidity rug from a sell-off
> from a market-wide drop. BLACKBOX doesn't guess who did it — it measures
> what happened, shows its working, and labels what it couldn't check.

## Status

| Phase | What | State |
|---|---|---|
| 1 | Data foundation — CoinGecko client, Postgres store, window ingest, watchtower snapshots, job queue | ✅ done |
| 2 | Deterministic detectors + evidence bundle (RFC 8785, SHA-256) | ✅ done |
| 3 | Provider-agnostic investigation agent + deterministic report verifier | ✅ done |
| 4 | Lookalike matching — crash corpus, DTW ranking, outcome distribution | ✅ done |
| 5 | Web UI — React app with SSE live updates, evidence drawer, in-browser bundle verification | ✅ done |
| 6 | On-chain publishing (Anchor program, case registry, challenges) | 🚧 planned — see [Roadmap](#roadmap) |

## What it does

1. **Ingests** a pool window from CoinGecko Pro: OHLCV candles, trades,
   liquidity events, token state, holder data, and a SOL benchmark. Every
   source reports `ok | empty | unsupported | failed` — coverage is never
   silently faked, and a missing candle is a gap, not zero volume.
2. **Detects** with pure, deterministic functions over the loaded evidence:
   price crash, volume spike/dry-up, liquidity removal and reserve drops,
   sell pressure, holder drain and concentration shifts, market-relative
   behaviour, token context and data quality. Checks that lack data record a
   `skipped` entry with the reason instead of returning a weaker answer.
   Proxy-based results are labelled `proxy`, never presented as measured.
3. **Investigates.** An optional LLM agent (Anthropic, OpenAI, OpenRouter,
   Gemini, or any OpenAI-compatible server) tools into the evidence —
   findings, candles, trades, liquidity events, snapshots, benchmark — and
   writes a cited report. A deterministic verifier rejects reports whose
   numbers don't match the cited evidence, whose citations don't exist, or
   that make intent/identity claims ("rug pull", "insider", …). Rejected
   reports go back with the exact problems, up to three attempts.
4. **Finds lookalikes.** A corpus of historical Solana crashes (≥30% drawdown)
   is built from trending/top-volume/newest pools. For a new crash,
   price/volume/impact paths are compared with Dynamic Time Warping and the
   distribution of what happened at +1h/+6h/+24h afterwards is shown —
   explicitly as history, not a forecast.
5. **Bundles the evidence.** Findings, episodes, skipped checks and every
   cited raw row are serialised as RFC 8785 canonical JSON and SHA-256
   hashed. The bundle can be downloaded and re-hashed in the browser
   (Web Crypto) or anywhere else — no trust in this server required.
   On-chain publication of the bundle hash is the planned next phase.

All of it streams live to the web UI over Server-Sent Events.

## Quick start

### Prerequisites

- Docker (for Postgres and the full stack), **or** Go 1.23+ + Postgres 16
- A CoinGecko Pro API key (hackathon keys are **Analyst** tier:
  `https://pro-api.coingecko.com/api/v3`, header `x-cg-pro-api-key`,
  500 req/min, 500k credits/month)
- Optional: an LLM API key for cited agent reports (see
  [Configuration](#configuration))

### Option A — everything in Docker

```bash
cp .env.example .env        # set CG_API_KEY (and LLM_* for agent reports)
docker compose up --build   # postgres + api + worker + web (Caddy on :80)
```

Open <http://localhost:80>. The web app is served by Caddy, which proxies
`/v1/*` to the API (with SSE buffering disabled, which live updates need).

### Option B — run it yourself

```bash
cp .env.example .env            # set CG_API_KEY (hackathon Analyst key)
docker compose up -d postgres   # or point DATABASE_URL at your own Postgres 16
make probe                      # verify what your key can access -> docs/coingecko-probe.md
make api                        # terminal 1 -> http://localhost:8080/v1/health
make worker                     # terminal 2 -> watchtower + job queue (+ agent if LLM configured)
make web-install && make web-dev # terminal 3 -> http://localhost:5173
```

The Vite dev server proxies `/v1` to the API on `:8080`, so no CORS config
is needed locally.

### Investigate a crash

```bash
# auto-window: newest crash in the last 24h (needs api + worker running)
curl -XPOST localhost:8080/v1/investigations \
  -H 'Content-Type: application/json' \
  -d '{"pool":"<POOL_ADDRESS>","auto":true}'

curl localhost:8080/v1/investigations/<id>             # findings, skipped checks, bundle_hash
curl -N localhost:8080/v1/investigations/<id>/stream   # live events (SSE, resumable by event id)
curl localhost:8080/v1/investigations/<id>/bundle      # canonical evidence bundle
curl localhost:8080/v1/investigations/<id>/similar     # lookalike crashes + outcome distribution
```

Or just open the web UI, search a token, open its pool, and hit
**Detect crash** / **Investigate this window**.

Track pools and ingest windows by hand:

```bash
go run ./cmd/worker track  <POOL_ADDRESS>   # add to the watchtower
go run ./cmd/worker ingest <POOL_ADDRESS> -from 2026-12-01T00:00:00Z -to 2026-12-01T06:00:00Z
go run ./cmd/worker corpus [N]              # (re)build the lookalike corpus over up to N pools (default 300)
```

The worker also snapshots tracked pools every minute (50 pools per
CoinGecko call) and builds the lookalike corpus at startup if empty, then daily.

## Deploying (managed Postgres + two containers)

`Dockerfile` builds every binary **and** the web app into one image. `SERVICE`
picks the process: `api` (default) serves the built UI at `/` (with SPA fallback
for client-side routes) and the JSON API at `/v1`; `worker` runs the watchtower,
job queue, corpus and agent. That makes a deploy one web process plus one worker,
both from the same image:

| Process | `SERVICE` | Notes |
|---|---|---|
| API + web UI | `api` (default) | mirrors `make api` + `make web-dev` in one process |
| Worker | `worker` | watchtower, job queue, corpus, agent; no port |

- **Port.** The API listens on `$PORT` when set (Brimble/most PaaS assign it and
  route to it) and falls back to `HTTP_ADDR` (`:8080`) locally.
- **Web assets.** The image sets `WEB_DIR=/app/web`; without a built app the
  API stays JSON-only.
- **Database.** Point `DATABASE_URL` at a reachable Postgres (Neon, RDS, or the
  compose service). Migrations run at startup; no separate migrate step.
  On Neon use the **direct** host, not the `-pooler` one: transaction-mode
  pooling can mix up the protocol-level statements the driver sends, which
  surfaces as intermittent `bind message supplies N parameters` errors.
- **Secrets.** Set `CG_API_KEY` (and `LLM_*` for agent reports) on both
  processes. On Brimble, the worker can reference the API project's keys with
  `{{@project-name.KEY}}` instead of duplicating values.
- **Local equivalent.** `docker compose up --build` still runs Postgres, the
  API, the worker, and Caddy serving `web/dist`, which is what `Caddyfile`
  is for.

## How it works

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

Investigation flow:

`POST /v1/investigations` → row + `investigate` job → worker:
`ingesting` (window ingest, coverage saved) → `detecting` (detectors,
findings saved) → bundle built, canonicalised, hashed → `investigating`
(agent, if configured) → `ready`. Every transition and finding is appended
to an event log the SSE endpoint tails; a failed stage retries through the
Postgres job queue (`FOR UPDATE SKIP LOCKED`), and ingest is idempotent.

Findings cite raw rows by stable string references
(`candle:m1:1764590400`, `trade:{id}`, `liq:{id}`, `psnap:`, `tsnap:`,
`bench:`) — the same reference means the same row in the bundle, the
evidence endpoint, and the agent's report.

Key design decisions (full detail in [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)):

- **Coverage over silence.** Only the pool fetch is fatal; every other
  source records its status. Reports quote coverage so conclusions never
  rest on data that wasn't there.
- **Gaps are not zeros.** OHLCV omits intervals without swaps. We never
  request empty intervals, and the API returns gaps explicitly.
- **Code measures, the model interprets, a verifier decides.** Every figure
  in a report is computed in Go; the LLM only decides what to look at and
  how to tell the story, within what the evidence carries.
- **Own liquidity history.** CoinGecko exposes only current reserves (and
  liquidity events only for PumpSwap / Meteora DAMM v2 on Solana), so the
  watchtower snapshots reserves from the moment a pool is tracked.

## Detectors

All detectors are pure functions of the loaded evidence (`internal/detect`) —
same evidence, same findings, which is what makes them hashable and
reproducible. Thresholds live next to each detector; changing one bumps
`detect.Version`, which is part of every bundle.

| Kind | Fires when (summary) |
|---|---|
| `price_crash` | ≥15% drawdown on candle closes, peak→trough episodes |
| `volume_spike` / `volume_dryup` | 15-min block at 4+ robust z-scores & ≥3× prior-week median hourly volume / ≥3 blocks at ≤10% of baseline |
| `liquidity_removal` | ≥$1,000 removed in 15 min and ≥20% of pool (or ≥50% of prior-week adds) — PumpSwap / Meteora DAMM v2 events |
| `reserve_drop` | ≥30% reserve fall between our watchtower snapshots |
| `liquidity_proxy_deterioration` | median price impact per dollar ≥5× prior week (**proxy**, `measured: false`) |
| `liquidity_price_ordering` | a liquidity finding starting within 1h before the crash — which came first, and by how long (order ≠ cause) |
| `sell_pressure` | sell imbalance ≥0.6, or ≥0.3 with top-5 sellers ≥50% of sell volume / a 5× burst. Lists wallet addresses as facts; never infers identity |
| `holder_drain` / `holder_concentration_shift` | holder count −10%+ / top-10 share moves 5+ points |
| `market_relative` | token vs SOL beta & R² — `market_wide`, `token_specific` or `in_line` |
| `token_context` / `data_quality` | mint/freeze authority, honeypot flag (with snapshot time) / candles present vs possible, per-source ingest status |

Full thresholds, inputs and caveats: [docs/DETECTORS.md](docs/DETECTORS.md).

## Web UI

React 18 + TypeScript + Vite, TanStack Router/Query, Phosphor icons,
`lightweight-charts`. Linear-inspired: dense, quiet, hairline borders, dark
by default with a light theme.

| Route | What it is |
|---|---|
| `/` | Search (`⌘K` from anywhere), recent investigations, trending pools |
| `/trending` | All trending pools |
| `/pool/:pool` | Candles for any pool; "Detect crash" (auto window) or "Investigate this window" |
| `/i/:id` | The investigation: chart with finding markers, cited report timeline, findings + checks that didn't fire, lookalikes, live agent activity, evidence bundle with **in-browser hash verification** |
| `/corpus` | The historical crashes lookalikes are drawn from |

Honesty is built into the UI: proxy findings get a dashed `proxy` chip,
skipped detectors are listed with their reasons, lookalike outcomes that
haven't happened yet show "no outcomes yet" rather than zero, and
**Verify in browser** downloads the exact bundle bytes and re-hashes them
with Web Crypto. Details: [docs/FRONTEND.md](docs/FRONTEND.md).

## HTTP API

Base path `/v1`, JSON only. Errors: `{ "error": { "code", "message" } }` with
`400 bad_request`, `404 not_found`, `409 not_ready`, `429 rate_limited`,
`502 upstream_error`, `500 internal`. Clients are limited to
120 req/min per IP (burst 30). Unknown numeric fields are `null`, never `0`.

| Route | Purpose |
|---|---|
| `GET /v1/health` | status, DB/CoinGecko reachability, CoinGecko call counters |
| `GET /v1/search?q=` | token/pool search, one result per token (most liquid pool) |
| `GET /v1/trending` | trending pools |
| `GET /v1/tokens/{mint}` | token info, pools, tracked flag, latest watchtower snapshot |
| `GET /v1/pools/{pool}/candles?tf=&from=&to=` | candles (`m1/m5/m15/h1`) from Postgres, fetched from CoinGecko on first request; returns coverage gaps |
| `POST /v1/investigations` | start an investigation (`{"pool","auto":true}` or an explicit window) |
| `GET /v1/investigations` | recent investigations |
| `GET /v1/investigations/{id}` | findings, episodes, skipped checks, report, `bundle_hash` |
| `GET /v1/investigations/{id}/stream` | SSE event log (replays history, then live; resumable) |
| `GET /v1/investigations/{id}/evidence` | raw rows behind the findings |
| `GET /v1/investigations/{id}/bundle` | the canonical evidence bundle (refuses to serve it if it no longer hashes to the recorded hash) |
| `GET /v1/investigations/{id}/similar?k=` | lookalike crashes + forward-outcome distribution |
| `GET /v1/events?min_drawdown=&limit=` | browse the lookalike corpus, deepest first |

Full shapes: [docs/API.md](docs/API.md).

## Configuration

Copy `.env.example` to `.env`. Never commit `.env` (it's gitignored).

| Variable | Purpose |
|---|---|
| `DATABASE_URL` | Postgres connection string (required) |
| `CG_API_KEY` | CoinGecko Pro key (required) |
| `CG_BASE_URL` / `CG_AUTH_HEADER` | defaults target the Pro host with `x-cg-pro-api-key`; a Demo key can use `https://api.coingecko.com/api/v3` + `x-cg-demo-api-key` (many endpoints will 4xx) |
| `CG_RATE_PER_MIN` | our outbound budget (default 450; Analyst allows 500) |
| `NETWORK` | GeckoTerminal network id, `solana` |
| `HTTP_ADDR` / `CORS_ORIGIN` | API listen address / CORS origin. `PORT` wins over `HTTP_ADDR` when set (platforms route to `PORT`) |
| `WEB_DIR` | built web app to serve at `/` with SPA fallback; the image sets `/app/web`. Unset means API-only |
| `SERVICE` | which process the container runs: `api` (default), `worker` or `probe` |
| `WATCH_INTERVAL` / `TOKEN_SNAPSHOT_EVERY` | watchtower snapshot cadence |
| `LLM_PROVIDER` | `anthropic` \| `openrouter` \| `openai` \| `openai-compatible` \| `gemini` (inferred from `ANTHROPIC_API_KEY` / `OPENROUTER_API_KEY` / `GEMINI_API_KEY` / `OPENAI_API_KEY` if unset) |
| `LLM_API_KEY` / `LLM_MODEL` / `LLM_BASE_URL` | model credentials; `LLM_MODEL` required except Anthropic (defaults to `claude-sonnet-5-5`); `LLM_BASE_URL` required for `openai-compatible` |

Leave the `LLM_*` variables blank to run without the agent — investigations
still produce findings and a verifiable bundle. Agent details, tools and
what the verifier enforces: [docs/AGENT.md](docs/AGENT.md).

## CoinGecko usage

BLACKBOX is built entirely on the CoinGecko Pro (Analyst) API — see
[docs/coingecko-capabilities.md](docs/coingecko-capabilities.md) for the
endpoint-by-endpoint assumptions. Highlights:

- One shared rate limiter for all outbound calls; the client retries 429
  (honouring `Retry-After`) and 5xx with backoff + jitter.
- `make probe` verifies every assumed endpoint, response shape and limit
  against your live key and writes `docs/coingecko-probe.md`. Where docs and
  probe disagree, the probe wins.
- Not available from CoinGecko: historical reserves and historical holder
  concentration. Both are covered by our own watchtower snapshots from the
  moment a pool is tracked — the bundle says which datasets are ours.
- Credit budget is respected by design: watchtower polling uses the
  multi-pool endpoint (50 pools per call), and ingest is idempotent and
  resumable (`ingest_runs` records each run with its coverage).

## Tests

End-to-end only — that's the level the claims are made at.

```bash
make test       # Go E2E: full data path against real Postgres + in-process fake CoinGecko
                # (ingest, watchtower, jobs, API, agent loop, lookalikes)
                # set E2E_DATABASE_URL if local Postgres isn't the default
make web-test   # UI E2E (jsdom) over recorded real server output (web/src/fixtures/)
make vet        # go vet ./...
```

The CoinGecko fake follows CoinGecko's documented response shapes;
`make probe` is what checks them against the live API. UI fixtures are
regenerated from the Go server with `make fixtures`.

## Project layout

```
cmd/api        HTTP API binary            cmd/worker   watchtower, job queue, agent, corpus
cmd/probe      CoinGecko capability check
internal/
  cg           typed CoinGecko client        detect       deterministic detectors
  store        SQL, migrations, job queue    investigate  evidence loading, bundle
  ingest       window ingest + coverage      agent        tool loop + report verifier
  watchtower   pool/token snapshots          llm          provider-neutral LLM adapters
  corpus       lookalike corpus builder      lookalike    features, DTW ranking
  httpapi      routes, SSE, middleware       canonjson    RFC 8785 canonical JSON
  ratelimit    shared token bucket           tf, config   timeframes, env config
web/           React app (Vite)             e2e/         end-to-end tests
docs/          API, architecture, detectors, agent, lookalikes, bundle, frontend
```

Stack: **Go 1.23** (single binary per service, only `lib/pq` as a
dependency) · **Postgres 16** · **React 18 + TypeScript + Vite** (built with
**bun**) · **Docker Compose + Caddy** for local deployment.

## Docs

- [docs/API.md](docs/API.md) — routes, request/response shapes
- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) — packages and design decisions
- [docs/DETECTORS.md](docs/DETECTORS.md) — every detector, its inputs and thresholds
- [docs/AGENT.md](docs/AGENT.md) — agent loop, providers, verifier rules
- [docs/LOOKALIKES.md](docs/LOOKALIKES.md) — corpus, features, DTW distance, limits
- [docs/BUNDLE.md](docs/BUNDLE.md) — evidence bundle layout and hash reproduction
- [docs/FRONTEND.md](docs/FRONTEND.md) — web app screens, design, and tests
- [docs/coingecko-capabilities.md](docs/coingecko-capabilities.md) — CoinGecko endpoints and limits relied on

## Limitations — stated plainly

- The bundle hash proves which findings and evidence an author committed to,
  and when. It does **not** prove CoinGecko's data was right; the trust
  anchor for inputs is CoinGecko and, for our snapshots, the watchtower's clock.
- Historical reserves/holder concentration exist only from when we started
  watching a pool. Detectors say so when they rely on snapshots.
- Lookalike weights are heuristics, not fitted values; the corpus is recent
  (30 days of hourly history per pool), small, and survivorship-biased.
  Outcomes are a distribution of the past, never a forecast.
- LLM adapters were developed against each provider's documented API and
  tested end-to-end against strict fakes of all three wire formats, not yet
  against every live endpoint. Failures surface as `report_failed` with the
  provider's error; findings and bundle are unaffected.
- Ordering is not causation, and BLACKBOX makes no claims about intent or
  identity — the data shows what happened, not who did it or why.

## Roadmap

- **Phase 6 — publish on Solana.** An Anchor program committing bundle
  hashes as cases: anyone can fetch a bundle, re-hash it, and compare —
  then record challenges against a case on-chain. The bundle format
  (`blackbox.bundle/1`, RFC 8785 + SHA-256) is already designed for this.
- Longer watchtower history, so reserve/holder detectors cover more pools.
- A larger lookalike corpus and fitted (rather than hand-set) DTW weights.

## License

Hackathon project — no license file yet; treat as all-rights-reserved until
one is added.
