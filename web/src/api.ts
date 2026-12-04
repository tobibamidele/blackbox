// Typed client for the BLACKBOX HTTP API. Shapes mirror docs/API.md.

const BASE: string = import.meta.env.VITE_API_URL ?? "";

/** Absolute or proxied URL for an API path; used by EventSource and file links. */
export const apiUrl = (path: string) => BASE + path;

export class ApiError extends Error {
  constructor(
    public status: number,
    public code: string,
    message: string,
  ) {
    super(message);
  }
}

export async function api<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(apiUrl(path), {
    ...init,
    headers: { ...(init?.body ? { "content-type": "application/json" } : {}), ...init?.headers },
  });
  const text = await res.text();
  let body: any = null;
  try {
    body = text ? JSON.parse(text) : null;
  } catch {
    /* non-JSON error bodies fall through to the status text */
  }
  if (!res.ok) {
    throw new ApiError(res.status, body?.error?.code ?? "error", body?.error?.message || res.statusText || `HTTP ${res.status}`);
  }
  return body as T;
}

// ---- types ---------------------------------------------------------------------------------

export type Status = "queued" | "ingesting" | "detecting" | "investigating" | "ready" | "report_failed" | "failed";

export interface Finding {
  id: string;
  kind: string;
  start: string;
  end: string;
  severity: number;
  measured: boolean;
  summary: string;
  metrics: Record<string, unknown>;
  observations: string[];
}

export interface SourceCoverage {
  status: "ok" | "empty" | "unsupported" | "failed";
  count: number;
  detail?: string;
}

export interface Coverage {
  pool: string;
  window_tf: string;
  sources: Record<string, SourceCoverage>;
}

export interface TimelineEntry {
  ts: string;
  title: string;
  description: string;
  finding_ids?: string[];
  observation_ids?: string[];
}

export interface Report {
  schema: string;
  bundle_hash: string;
  provider: string;
  model: string;
  generated_at: string;
  headline: string;
  timeline: TimelineEntry[];
  hypotheses: { statement: string; supports?: string[]; contradicts?: string[]; confidence: "low" | "medium" | "high" }[];
  conclusion: string;
  limitations: string[];
  skipped_checks: { kind: string; reason: string }[];
  trace: { steps: number; submit_attempts: number; tool_calls: Record<string, number>; input_tokens: number; output_tokens: number };
}

export interface Investigation {
  id: string;
  status: Status;
  error: string | null;
  pool: string;
  token_mint: string;
  window_start: string;
  window_end: string;
  created_at: string;
  detector_version: string | null;
  findings: Finding[];
  episodes: { start: string; end: string; findings: string[] }[];
  skipped: { kind: string; reason: string }[];
  coverage: Coverage | null;
  bundle_hash: string | null;
  report_hash: string | null;
  report: Report | null;
}

export interface InvestigationSummary {
  id: string;
  status: Status;
  pool: string;
  pool_name: string;
  token_mint: string;
  symbol: string;
  window_start: string;
  window_end: string;
  created_at: string;
  headline: string | null;
  findings: number;
  crash_depth_pct: number | null;
}

export interface Candle {
  ts: number;
  o: number;
  h: number;
  l: number;
  c: number;
  v: number;
}

export interface CandlesResponse {
  pool: string;
  tf: string;
  pool_name?: string;
  dex?: string;
  token_mint?: string;
  candles: Candle[];
  coverage: { from: number; to: number; gaps: { from: number; to: number }[] };
}

export interface SearchResult {
  mint: string;
  symbol: string;
  name: string;
  top_pool: string;
  reserve_usd: number | null;
  vol_24h_usd: number | null;
}

export interface TrendingPool {
  pool: string;
  mint: string;
  symbol: string;
  price_change_24h: number | null;
  vol_24h_usd: number | null;
}

export interface Observation {
  id: string;
  kind: string;
  data: Record<string, any>;
}

export interface Forward {
  h1: number | null;
  h6: number | null;
  h24: number | null;
}

export interface EventMatch {
  event_id: number;
  pool: string;
  symbol: string;
  peak: string;
  trough: string;
  similarity: number;
  depth_pct: number;
  duration_hours: number;
  volume_multiple: number;
  price_path: number[];
  fwd: Forward;
}

export interface Stat {
  count: number;
  median: number | null;
  p25: number | null;
  p75: number | null;
}

export interface SimilarResponse {
  reference: (EventMatch & { price_path: number[] }) | null;
  matches: EventMatch[];
  distribution: Partial<Record<"h1" | "h6" | "h24", Stat>>;
  corpus_size: number;
  reason?: string;
  note?: string;
}

export interface StreamEvent {
  id: number;
  kind: "status" | "finding" | "agent_step" | "report" | "done" | "error";
  data: any;
}

export const ACTIVE: Status[] = ["queued", "ingesting", "detecting", "investigating"];
