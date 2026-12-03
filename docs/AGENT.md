# The investigation agent

After detection, an agent investigates the findings with tools and writes a cited report. It is optional: with no LLM configured, investigations stop at findings and the evidence bundle.

## Division of labour
- **Code measures.** Detectors and tool summaries compute every figure.
- **The model interprets.** It decides what to look at, tests hypotheses, and writes the story.
- **A verifier decides what is accepted.** The model cannot publish a claim the evidence does not carry.

## Providers
The agent depends only on the neutral interface in `internal/llm`. Pick one provider in `.env`:

| `LLM_PROVIDER` | Notes |
|---|---|
| `anthropic` | `LLM_MODEL` optional (defaults to `claude-sonnet-5-5`) |
| `openrouter` | OpenAI-compatible at `https://openrouter.ai/api/v1`. `LLM_MODEL` required, and the model must support tool calling |
| `openai` | `LLM_MODEL` required |
| `openai-compatible` | Any Chat Completions server (vLLM, Ollama `/v1`, LiteLLM…). `LLM_MODEL` and `LLM_BASE_URL` required |
| `gemini` | `LLM_MODEL` required (for example a `gemini-…` model id from Google's model list) |

If `LLM_PROVIDER` is unset it is inferred from `ANTHROPIC_API_KEY`, `OPENROUTER_API_KEY`, `GEMINI_API_KEY`/`GOOGLE_API_KEY` or `OPENAI_API_KEY`.
Model names change often, so non-Anthropic providers have no default: the error tells you which variable to set.

Adapters translate the neutral request into each wire format and keep provider-specific data that tool loops must echo back: Gemini `thoughtSignature` on function calls, and OpenRouter `reasoning` / `reasoning_details` on assistant messages.
Tool schemas are converted per provider (Gemini gets its upper-case OpenAPI subset). Switching provider changes nothing else: same tools, same verifier, same report.

## Tools (all read-only; every row carries an observation id)
`get_findings`, `get_candles`, `get_trades`, `get_liquidity_events`, `get_pool_snapshots`, `get_holders`, `get_benchmark`, `run_detector` (re-run one detector over a narrower range), and the final `submit_report`.
Summaries in tool results (totals, counts, ratios) are computed in Go. Results over 14,000 characters are truncated with a note to narrow the range.

## Loop
At most 12 model turns (the last three force `submit_report`), 250,000 total tokens, 4 minutes. A reply with no tool call is nudged twice, then fails.
A rejected report is sent back with the exact problems and may be fixed twice (three submissions in total).

## What the verifier checks (`internal/agent/verify.go`)
- Structure: headline, conclusion and at least one limitation; 1 to 12 timeline entries in time order inside the window (plus or minus an hour); at most 5 hypotheses with valid confidence.
- Citations: every timeline entry cites finding ids and/or observation ids that exist, and its timestamp is within 30 minutes of something it cites.
- Numbers: every percentage, dollar amount and multiple (for example `4.5x`) in a timeline entry must match a figure in the evidence that entry cites, to the rounding of the digits written. Headline, conclusion, hypotheses and limitations may use any finding's figures. On rejection the verifier lists available figures.
- Language: no intent or identity claims (rug pull, scam, insider, manipulation, malicious, deliberate and similar). The data shows what happened, not who did it or why.
- Confidence: `high` requires at least two supporting findings that are measured, not proxies.

## Outcomes
- **Accepted:** the report is stored with its canonical hash, bound to the bundle hash, and streamed as a `report` event. Status `ready`.
- **Rejected three times, or provider/budget/timeout failure:** status `report_failed` with the reason in `error`. Findings, evidence endpoint and bundle are unaffected and still verifiable.

## Caveats
The adapters were developed against each provider's documented API and tested end to end against strict fakes of all three wire formats, not yet against live endpoints. Likeliest first-contact issues: a model that does not support tool calling (OpenRouter routes to many), a model id typo, and Gemini model-specific requirements. Failures surface as `report_failed` with the provider's error text.
