import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Database } from "@phosphor-icons/react";
import { api, type EventMatch } from "../api";
import { dash, pct, ret, shortAddr, time } from "../lib/format";
import { Empty, ErrorState, Skeleton, Sparkline } from "../components/ui";
import { TopBar } from "../components/Shell";

export function CorpusPage() {
  const [min, setMin] = useState(0.3);
  const q = useQuery({ queryKey: ["events", min], queryFn: () => api<{ events: EventMatch[] }>(`/v1/events?min_drawdown=${min}&limit=100`) });
  return (
    <>
      <TopBar crumbs={[<b key="a">Lookalike corpus</b>]} />
      <div className="scroll">
        <div className="page">
          <h1 className="page-title">Lookalike corpus</h1>
          <p className="page-sub" style={{ maxWidth: "62ch" }}>
            Historical Solana crashes the comparison draws on: a fall of at least 30% within 12 hours, from 30 days of hourly data per pool. The worker rebuilds it daily.
          </p>
          <div style={{ marginTop: 16, display: "flex", gap: 8, alignItems: "center" }}>
            <span className="muted">Fell at least</span>
            <select className="select" value={min} onChange={(e) => setMin(Number(e.target.value))} aria-label="Minimum fall">
              {[0.3, 0.5, 0.7, 0.9].map((v) => <option key={v} value={v}>{v * 100}%</option>)}
            </select>
            {q.data && <span className="faint">{q.data.events.length} events</span>}
          </div>
          <section className="section">
            {q.isPending && <div className="list" style={{ padding: 14, display: "grid", gap: 12 }}><Skeleton /><Skeleton /><Skeleton /></div>}
            {q.isError && <div className="list"><ErrorState title="Could not load the corpus" error={q.error} retry={() => q.refetch()} /></div>}
            {q.data && q.data.events.length === 0 && (
              <div className="list"><Empty icon={<Database size={22} />} title="The corpus is empty">The worker builds it at startup. To build it now run <span className="mono">worker corpus</span>.</Empty></div>
            )}
            {q.data && q.data.events.length > 0 && (
              <div className="list">
                <div className="list-head row-event">
                  <span>Token</span><span>Fell</span><span>Over</span><span>Volume</span><span>Shape</span><span>After the trough (1h · 6h · 24h)</span>
                </div>
                {q.data.events.map((e) => (
                  <div className="row row-event static" key={e.event_id}>
                    <span className="mono cell-ellipsis" title={`${e.pool}\n${time(e.peak)}`}>{e.symbol || shortAddr(e.pool)}</span>
                    <span className="num crash">−{pct(e.depth_pct, 0)}</span>
                    <span className="num muted">{e.duration_hours < 1 ? "<1h" : `${e.duration_hours.toFixed(0)}h`}</span>
                    <span className="num muted">{e.volume_multiple.toFixed(1)}x</span>
                    <Sparkline path={e.price_path} />
                    <span className="num">
                      {[e.fwd.h1, e.fwd.h6, e.fwd.h24].map((v, i) => (
                        <span key={i} className={v == null ? "faint" : v >= 0 ? "ok" : "crash"} style={{ marginRight: 12 }}>{v == null ? dash : ret(v)}</span>
                      ))}
                    </span>
                  </div>
                ))}
              </div>
            )}
          </section>
        </div>
      </div>
    </>
  );
}
