# Frontend (`web/`)

React 18 + TypeScript + Vite, TanStack Router and Query, Phosphor icons, `lightweight-charts` for candles. Live updates use Server-Sent Events (`EventSource`).

```bash
make web-install   # once
make api           # terminal 1 (needs CG_API_KEY and Postgres)
make worker        # terminal 2
make web-dev       # terminal 3 -> http://localhost:5173 (Vite proxies /v1 to :8080)
```

## Screens
| Route | What it is |
|---|---|
| `/` | Search, recent investigations, trending pools |
| `/trending` | All trending pools |
| `/pool/:pool` | Candles for any pool; "Detect crash" (auto window) or "Investigate this window" |
| `/i/:id` | The investigation: chart with finding markers, the report timeline with citations, findings and the checks that did not fire, lookalikes, the agent's live activity, and the evidence bundle with in-browser hash verification |
| `/corpus` | The historical crashes lookalikes are drawn from |

`⌘K` / `Ctrl K` opens search from anywhere.

## Design
Linear-inspired: dense, quiet, hairline borders, a single periwinkle accent, Inter and JetBrains Mono (bundled, no CDN), dark by default with a light theme via `prefers-color-scheme`.
Colour carries meaning only: red for crashes, amber for caution, green for ok. A proxy-based finding gets a dashed "proxy" chip so it never reads as measured.
All tokens live at the top of `src/styles.css`.

## Live updates
`src/lib/stream.ts` opens `GET /v1/investigations/{id}/stream`. The server replays the full event log first, so a finished investigation fills the Activity tab immediately and a running one keeps streaming.
Each event refreshes the investigation query (debounced). The hook closes the `EventSource` after `done` or `error`; otherwise the browser would reconnect forever.
Production Caddy config disables proxy buffering for `/v1/*` (`flush_interval -1`), which SSE needs.

## Honesty in the UI
- Findings from a proxy are labelled `proxy`.
- "Checks that did not fire" lists every skipped detector with its reason.
- Lookalikes show a distribution and say plainly that it is history, not a forecast; outcomes that have not happened yet show as "no outcomes yet" rather than zero.
- "Verify in browser" downloads the exact bundle bytes, hashes them with Web Crypto and compares, so trust in the server is not required.

## Tests
`make web-test` runs end-to-end tests in jsdom against **recorded real server output** in `src/fixtures/` (written by the Go test `TestDumpFixtures`; regenerate with `make fixtures`).
They drive the investigation page through report, evidence drawer, findings, lookalikes, activity and the browser-side hash check (bytes produced by Go hashed by the browser), and the home page through search to a pool page.
The chart library is stubbed (no canvas in jsdom), so layout and pixels are not covered: look at it in a real browser.
