import { useEffect, useRef } from "react";
import { useQuery } from "@tanstack/react-query";
import { X } from "@phosphor-icons/react";
import { api, type Observation } from "../api";
import { dash, shortAddr, time, usd } from "../lib/format";
import { CopyButton, ErrorState, Skeleton } from "./ui";

export interface EvidenceRequest {
  title: string;
  /** Query string for GET /v1/investigations/{id}/evidence: `finding=…` or `ids=a,b`. */
  query: string;
}

const KIND_NAME: Record<string, string> = {
  candle: "Candle",
  trade: "Trade",
  liquidity_event: "Liquidity event",
  pool_snapshot: "Pool snapshot",
  token_snapshot: "Token snapshot",
  benchmark: "SOL price",
};

const px = (n: unknown) => (typeof n === "number" ? (n < 1 ? n.toPrecision(4) : n.toFixed(4)) : dash);

/** The few fields worth showing for each kind of raw row. */
export function obsFields(o: Observation): [string, string][] {
  const d = o.data;
  switch (o.kind) {
    case "candle":
      return [["open", px(d.o)], ["high", px(d.h)], ["low", px(d.l)], ["close", px(d.c)], ["volume", usd(d.v)]];
    case "trade":
      return [["side", String(d.side)], ["value", usd(d.volume_usd)], ["price", px(d.price_usd)], ["wallet", shortAddr(String(d.wallet ?? ""))], ...(d.anomalous ? ([["flag", "anomalous"]] as [string, string][]) : [])];
    case "liquidity_event":
      return [["kind", String(d.kind)], ["value", usd(d.volume_usd)], ["wallet", shortAddr(String(d.wallet ?? ""))]];
    case "pool_snapshot":
      return [["reserve", usd(d.reserve_usd)], ["price", px(d.price_usd)], ["24h volume", usd(d.vol_24h_usd)]];
    case "token_snapshot":
      return [["holders", d.holders_count == null ? dash : String(d.holders_count)], ["top 10", d.top10_pct == null ? dash : `${Number(d.top10_pct).toFixed(1)}%`]];
    case "benchmark":
      return [["SOL", usd(d.price)]];
    default:
      return [];
  }
}

/** Slide-over listing the raw rows behind a finding or citation, with their stable reference ids. */
export function EvidenceDrawer({ investigationId, request, onClose }: { investigationId: string; request: EvidenceRequest | null; onClose: () => void }) {
  const closeBtn = useRef<HTMLButtonElement>(null);
  const q = useQuery({
    queryKey: ["evidence", investigationId, request?.query],
    queryFn: () => api<{ observations: Observation[]; missing: string[] }>(`/v1/investigations/${investigationId}/evidence?${request!.query}`),
    enabled: !!request,
  });

  useEffect(() => {
    if (!request) return;
    closeBtn.current?.focus();
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [request, onClose]);

  if (!request) return null;
  return (
    <>
      <div className="scrim" onClick={onClose} />
      <aside className="drawer" role="dialog" aria-label={request.title}>
        <div className="drawer-head">
          <b style={{ fontWeight: 600 }}>{request.title}</b>
          <span className="muted">Evidence</span>
          <span style={{ flex: 1 }} />
          <button ref={closeBtn} className="btn icon ghost" onClick={onClose} aria-label="Close">
            <X size={16} />
          </button>
        </div>
        <div className="drawer-body">
          {q.isPending && (
            <div style={{ padding: 16, display: "grid", gap: 10 }}>
              <Skeleton h={40} />
              <Skeleton h={40} />
              <Skeleton h={40} />
            </div>
          )}
          {q.isError && <ErrorState title="Could not load evidence" error={q.error} retry={() => q.refetch()} />}
          {q.data?.observations.map((o) => (
            <div className="obs" key={o.id}>
              <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
                <b style={{ fontWeight: 500 }}>{KIND_NAME[o.kind] ?? o.kind}</b>
                <span className="muted">{o.data.ts ? time(o.data.ts) : ""}</span>
                <span style={{ flex: 1 }} />
                <span className="mono faint">{o.id}</span>
                <CopyButton text={o.id} label="Copy reference" />
              </div>
              <div className="obs-fields">
                {obsFields(o).map(([k, v]) => (
                  <span key={k}>
                    {k} <b className="num">{v}</b>
                  </span>
                ))}
              </div>
            </div>
          ))}
          {q.data?.missing.length ? <div className="obs err">Not found: {q.data.missing.join(", ")}</div> : null}
          {q.data && q.data.observations.length === 0 && !q.data.missing.length && <div className="obs muted">No rows.</div>}
        </div>
      </aside>
    </>
  );
}
