import { Info } from "@phosphor-icons/react";
import type { Finding } from "../api";
import { clock, dash, kindLabel, span } from "../lib/format";
import { SeverityBar } from "./ui";

const METRIC_SHOW: Record<string, string[]> = {
  price_crash: ["depth_pct", "duration_seconds", "recovered_fraction"],
  volume_spike: ["multiple_of_baseline", "volume_usd"],
  volume_dryup: ["peak_rate_usd_per_hour", "baseline_median_usd_per_hour"],
  liquidity_removal: ["removed_usd", "wallets", "share", "net_flow_usd"],
  reserve_drop: ["decline_pct", "peak_reserve_usd", "trough_reserve_usd"],
  liquidity_proxy_deterioration: ["impact_ratio"],
  liquidity_price_ordering: ["liquidity_first", "lead_seconds"],
  sell_pressure: ["imbalance", "top5_sell_share", "sell_usd", "buy_usd", "burst_multiple"],
  holder_drain: ["decline_pct", "peak_holders", "trough_holders"],
  holder_concentration_shift: ["before_top10_pct", "after_top10_pct", "delta_points"],
  market_relative: ["beta", "token_return_pct", "sol_return_pct", "abnormal_return_pct", "classification"],
  token_context: ["mint_authority", "freeze_authority", "is_honeypot"],
  data_quality: ["missing_fraction", "trades", "candles"],
};

function metric(key: string, v: unknown): string {
  if (typeof v === "boolean") return v ? "yes" : "no";
  if (typeof v !== "number") return String(v ?? dash);
  if (key.endsWith("_pct") || key === "decline_pct") return `${v.toFixed(1)}%`;
  if (key.endsWith("_usd") || key.includes("usd_per_hour")) return v >= 1e6 ? `$${(v / 1e6).toFixed(2)}M` : v >= 1e3 ? `$${(v / 1e3).toFixed(1)}K` : `$${v.toFixed(0)}`;
  if (key.includes("fraction") || key === "share" || key.endsWith("_share")) return `${(v * 100).toFixed(1)}%`;
  if (key.endsWith("_seconds")) return span(new Date(0).toISOString(), new Date(v * 1000).toISOString());
  if (key.endsWith("multiple") || key.endsWith("multiple_of_baseline") || key === "impact_ratio") return `${v.toFixed(1)}x`;
  return Number.isInteger(v) ? String(v) : v.toFixed(2);
}

export function FindingList({ findings, onEvidence, onFocus }: { findings: Finding[]; onEvidence: (f: Finding) => void; onFocus?: (f: Finding) => void }) {
  return (
    <div className="list">
      {findings.map((f) => (
        <div className="finding" key={f.id}>
          <div className="finding-head">
            <SeverityBar value={f.severity} />
            <b>{kindLabel(f.kind)}</b>
            {!f.measured && (
              <span className="chip proxy" title="Derived from a proxy measure, not measured data">
                proxy
              </span>
            )}
            <span className="faint">
              {clock(f.start)}
              {f.end !== f.start ? `–${clock(f.end)}` : ""}
            </span>
            <span style={{ flex: 1 }} />
            {onFocus && (
              <button className="btn ghost" onClick={() => onFocus(f)}>
                Show on chart
              </button>
            )}
            {f.observations.length > 0 && (
              <button className="btn" onClick={() => onEvidence(f)}>
                Evidence <span className="faint">{f.observations.length}</span>
              </button>
            )}
          </div>
          <p>{f.summary}</p>
          <div className="metrics">
            {(METRIC_SHOW[f.kind] ?? []).filter((k) => k in f.metrics).map((k) => (
              <span key={k}>
                {k.replace(/_/g, " ")} <b className="num">{metric(k, f.metrics[k])}</b>
              </span>
            ))}
          </div>
        </div>
      ))}
    </div>
  );
}

/** Checks that could not run, with why. Absence of a finding only means something if its check is not listed here. */
export function SkippedList({ skipped }: { skipped: { kind: string; reason: string }[] }) {
  if (skipped.length === 0) return null;
  return (
    <section className="section">
      <div className="section-head">
        <Info size={14} className="faint" />
        <h2>Checks that did not fire</h2>
        <span className="count">{skipped.length}</span>
      </div>
      <p className="muted" style={{ marginBottom: 8 }}>
        These ran or were skipped without producing a finding. The reason tells you which: a threshold not reached, or data that does not exist.
      </p>
      <div className="list">
        {skipped.map((s) => (
          <div className="skipped" key={s.kind}>
            <span>{kindLabel(s.kind)}</span>
            <span>{s.reason}</span>
          </div>
        ))}
      </div>
    </section>
  );
}

