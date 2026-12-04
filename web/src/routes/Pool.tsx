import { useMemo, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { Lightning, Warning } from "@phosphor-icons/react";
import { api, ApiError, type CandlesResponse } from "../api";
import { PriceChart } from "../components/PriceChart";
import { CopyButton, ErrorState, Skeleton } from "../components/ui";
import { TopBar } from "../components/Shell";
import { shortAddr, time } from "../lib/format";

const TFS = ["m1", "m5", "m15", "h1"] as const;
const RANGES: { label: string; hours: number }[] = [
  { label: "1h", hours: 1 },
  { label: "6h", hours: 6 },
  { label: "24h", hours: 24 },
  { label: "7d", hours: 168 },
];
/** Fine timeframes get short ranges so a request stays under the 5000-candle limit. */
const DEFAULT_TF: Record<number, (typeof TFS)[number]> = { 1: "m1", 6: "m1", 24: "m5", 168: "h1" };

export function PoolPage({ pool }: { pool: string }) {
  const nav = useNavigate();
  const [hours, setHours] = useState(24);
  const [tf, setTf] = useState<(typeof TFS)[number]>("m5");
  // Anchor "now" per selection so the query key is stable between renders.
  const to = useMemo(() => Math.floor(Date.now() / 60000) * 60, [hours, tf]); // eslint-disable-line react-hooks/exhaustive-deps
  const from = to - hours * 3600;
  const tooMany = (hours * 3600) / { m1: 60, m5: 300, m15: 900, h1: 3600 }[tf] > 5000;

  const candles = useQuery({
    queryKey: ["candles", pool, tf, from, to],
    queryFn: () => api<CandlesResponse>(`/v1/pools/${pool}/candles?tf=${tf}&from=${from}&to=${to}`),
    enabled: !tooMany,
  });

  const start = useMutation({
    mutationFn: (body: object) => api<{ id: string }>("/v1/investigations", { method: "POST", body: JSON.stringify({ pool, ...body }) }),
    onSuccess: (r) => nav({ to: "/i/$id", params: { id: r.id } }),
  });
  const name = candles.data?.pool_name ?? shortAddr(pool, 6);

  return (
    <>
      <TopBar crumbs={[<span key="a">Pools</span>, <b key="b">{name}</b>]}>
        <button className="btn" disabled={start.isPending} onClick={() => start.mutate({ auto: true })}>
          <Lightning size={14} /> Detect crash
        </button>
        <button className="btn primary" disabled={start.isPending || tooMany} onClick={() => start.mutate({ window_start: new Date(from * 1000).toISOString(), window_end: new Date(to * 1000).toISOString() })}>
          Investigate this window
        </button>
      </TopBar>
      <div className="scroll">
        <div className="page">
          <h1 className="page-title">{name}</h1>
          <p className="page-sub" style={{ display: "flex", gap: 8, alignItems: "center" }}>
            <span className="mono">{pool}</span>
            <CopyButton text={pool} label="Copy pool address" />
            {candles.data?.dex && <span className="chip">{candles.data.dex}</span>}
          </p>

          {start.isError && (
            <div className="callout warn" style={{ marginTop: 16 }} role="alert">
              <Warning size={18} />
              <div>
                {start.error instanceof ApiError && start.error.code === "no_crash"
                  ? "No sudden fall of 15% or more in the last 14 days. Choose a window yourself and use “Investigate this window”."
                  : `Could not start the investigation: ${(start.error as Error).message}`}
              </div>
            </div>
          )}

          <div className="panel" style={{ marginTop: 16 }}>
            <div className="chart-tools">
              {RANGES.map((r) => (
                <button key={r.label} className={`btn ${hours === r.hours ? "" : "ghost"}`} aria-pressed={hours === r.hours} onClick={() => { setHours(r.hours); setTf(DEFAULT_TF[r.hours]); }}>
                  {r.label}
                </button>
              ))}
              <span style={{ flex: 1 }} />
              <select className="select" value={tf} onChange={(e) => setTf(e.target.value as (typeof TFS)[number])} aria-label="Candle size">
                {TFS.map((t) => <option key={t}>{t}</option>)}
              </select>
            </div>
            <div className="chart-wrap">
              {tooMany && <div className="callout warn" style={{ margin: 12 }}>That range has too many {tf} candles. Pick a larger candle size.</div>}
              {candles.isPending && !tooMany && <div style={{ padding: 12 }}><Skeleton h={340} /></div>}
              {candles.isError && <ErrorState title="Could not load candles" error={candles.error} retry={() => candles.refetch()} />}
              {candles.data && candles.data.candles.length === 0 && <div className="empty"><b>No trades in this range</b>Try a longer range.</div>}
              {candles.data && candles.data.candles.length > 0 && <PriceChart candles={candles.data.candles} />}
            </div>
          </div>
          {candles.data && (
            <p className="faint" style={{ marginTop: 8 }}>
              {candles.data.candles.length} candles, {time(from)} to {time(to)}. Gaps are intervals with no swaps, not zero prices.
            </p>
          )}
        </div>
      </div>
    </>
  );
}
