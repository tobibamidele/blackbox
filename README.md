# BLACKBOX

Forensics for Solana token crashes, built for the Superteam x CoinGecko *Long Tail* hackathon (Dec 1-15, 2026).
Paste a token, reconstruct what happened from CoinGecko market data, let an agent explain it with cited
evidence, find historical lookalikes, and publish the case on Solana where others can verify and challenge it.

**Status: Phases 1-4 complete (data foundation; detectors and evidence bundle; provider-agnostic investigation agent with a verifier; lookalike matching).** The frontend and the Anchor program follow the build plan.

## Quick start
```bash
cp .env.example .env            # add CG_API_KEY (hackathon Analyst key)
docker compose up -d postgres   # or point DATABASE_URL at your own Postgres 16
make probe                      # verify what your key can access -> docs/coingecko-probe.md
make api                        # http://localhost:8080/v1/health
make worker                     # watchtower + job queue (+ agent if an LLM is configured)
```
To get cited reports, set `LLM_PROVIDER`, `LLM_API_KEY` and `LLM_MODEL` in `.env` (Anthropic, OpenRouter, OpenAI, Gemini or any OpenAI-compatible server; see [docs/AGENT.md](docs/AGENT.md)).
Investigate a crash (needs `make api` and `make worker` running):
```bash
curl -XPOST localhost:8080/v1/investigations -d '{"pool":"<POOL_ADDRESS>","auto":true}'
curl localhost:8080/v1/investigations/<id>          # findings, skipped checks, bundle_hash
curl -N localhost:8080/v1/investigations/<id>/stream   # live events
```
Track a pool and ingest a window by hand:
```bash
go run ./cmd/worker track  <POOL_ADDRESS>
go run ./cmd/worker ingest <POOL_ADDRESS> -from 2026-12-01T00:00:00Z -to 2026-12-01T06:00:00Z
```

## Tests
One end-to-end test drives ingest, storage, watchtower, job queue and HTTP API against a real Postgres and an in-process fake CoinGecko:
```bash
make test    # needs Postgres; set E2E_DATABASE_URL if it is not the local default
```
The fake follows CoinGecko's documented response shapes; `make probe` is what checks them against the live API.

## Docs
- [docs/API.md](docs/API.md): routes, methods, request/response shapes
- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md): packages and design decisions
- [docs/DETECTORS.md](docs/DETECTORS.md): every detector, its inputs and thresholds
- [docs/AGENT.md](docs/AGENT.md): the agent, supported LLM providers and what the verifier enforces
- [docs/LOOKALIKES.md](docs/LOOKALIKES.md): how lookalike crashes are found and compared
- [docs/BUNDLE.md](docs/BUNDLE.md): the evidence bundle and how its hash is reproduced
- [docs/coingecko-capabilities.md](docs/coingecko-capabilities.md): the CoinGecko endpoints and limits this relies on

## Layout
```
cmd/api       HTTP API            cmd/worker  watchtower + jobs + operator commands
cmd/probe     capability check    internal/   cg, store, ingest, watchtower, worker, httpapi, ratelimit, tf, config
e2e/          end-to-end test     docs/       API, architecture, CoinGecko notes
```
