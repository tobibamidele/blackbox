// Formatting helpers. Numbers use the narrow no-break space convention of the UI: compact, tabular, honest about null.

export const dash = "—";

export function usd(n: number | null | undefined): string {
  if (n == null || Number.isNaN(n)) return dash;
  const a = Math.abs(n);
  if (a >= 1e9) return `$${(n / 1e9).toFixed(2)}B`;
  if (a >= 1e6) return `$${(n / 1e6).toFixed(2)}M`;
  if (a >= 1e4) return `$${(n / 1e3).toFixed(1)}K`;
  if (a >= 100) return `$${n.toFixed(0)}`;
  if (a >= 1) return `$${n.toFixed(2)}`;
  return `$${n.toPrecision(3)}`;
}

/** Percent from a value already in percent units (12.5 -> "12.5%"). */
export function pct(n: number | null | undefined, digits = 1): string {
  return n == null || Number.isNaN(n) ? dash : `${n.toFixed(digits)}%`;
}

/** Signed percent from a fractional return (0.15 -> "+15.0%"). */
export function ret(n: number | null | undefined): string {
  if (n == null || Number.isNaN(n)) return dash;
  const p = n * 100;
  return `${p > 0 ? "+" : ""}${p.toFixed(1)}%`;
}

export function shortAddr(a: string, n = 4): string {
  return a.length > n * 2 + 1 ? `${a.slice(0, n)}…${a.slice(-n)}` : a;
}

export function time(iso: string | number): string {
  const d = typeof iso === "number" ? new Date(iso * 1000) : new Date(iso);
  return d.toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false });
}

export function clock(iso: string | number): string {
  const d = typeof iso === "number" ? new Date(iso * 1000) : new Date(iso);
  return d.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
}

export function ago(iso: string): string {
  const s = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000);
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`;
  return `${Math.floor(s / 86400)}d ago`;
}

export function span(fromIso: string, toIso: string): string {
  const m = Math.round((new Date(toIso).getTime() - new Date(fromIso).getTime()) / 60000);
  if (m < 60) return `${m}m`;
  if (m < 2880) return `${(m / 60).toFixed(m % 60 === 0 ? 0 : 1)}h`;
  return `${(m / 1440).toFixed(1)}d`;
}

/** Human names for finding kinds. */
export const KIND_LABEL: Record<string, string> = {
  price_crash: "Price crash",
  volume_spike: "Volume spike",
  volume_dryup: "Volume dry-up",
  liquidity_removal: "Liquidity removed",
  reserve_drop: "Reserve drop",
  liquidity_proxy_deterioration: "Liquidity thinning (proxy)",
  liquidity_price_ordering: "Liquidity vs price order",
  sell_pressure: "Sell pressure",
  holder_drain: "Holder drain",
  holder_concentration_shift: "Holder concentration",
  market_relative: "Versus the market",
  token_context: "Token flags",
  data_quality: "Data quality",
};

export const kindLabel = (k: string) => KIND_LABEL[k] ?? k.replace(/_/g, " ");

export function copy(text: string): Promise<void> {
  return navigator.clipboard?.writeText(text) ?? Promise.reject(new Error("clipboard unavailable"));
}
