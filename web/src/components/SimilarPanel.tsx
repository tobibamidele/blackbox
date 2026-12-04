import { useQuery } from "@tanstack/react-query";
import { Stack } from "@phosphor-icons/react";
import { api, type SimilarResponse, type Stat } from "../api";
import { dash, pct, ret, shortAddr, time } from "../lib/format";
import { Empty, ErrorState, Skeleton, Sparkline } from "./ui";

const HORIZON: [keyof SimilarResponse["distribution"], string][] = [["h1", "1h"], ["h6", "6h"], ["h24", "24h"]];

function Distribution({ dist }: { dist: SimilarResponse["distribution"] }) {
  const stats = HORIZON.map(([k, label]) => ({ label, s: dist[k] as Stat | undefined })).filter((x) => x.s);
  const vals = stats.flatMap(({ s }) => (s && s.count > 0 ? [s.p25!, s.p75!, s.median!, 0] : [0]));
  const lo = Math.min(...vals), hi = Math.max(...vals), rng = hi - lo || 1;
  const x = (v: number) => ((v - lo) / rng) * 100;
  return (
    <div className="list">
      {stats.map(({ label, s }) => (
        <div className="dist" key={label}>
          <span className="muted">{label}</span>
          {s && s.count > 0 ? (
            <svg viewBox="0 0 100 14" preserveAspectRatio="none" width="100%" height="22" role="img" aria-label={`${label}: median ${ret(s.median)}, middle half ${ret(s.p25)} to ${ret(s.p75)}`}>
              <line x1={x(0)} x2={x(0)} y1="0" y2="14" stroke="var(--border-strong)" strokeWidth="0.4" />
              <rect x={x(s.p25!)} y="4" width={Math.max(0.8, x(s.p75!) - x(s.p25!))} height="6" rx="1" fill="var(--accent-soft)" stroke="var(--accent)" strokeWidth="0.3" />
              <line x1={x(s.median!)} x2={x(s.median!)} y1="2" y2="12" stroke="var(--accent)" strokeWidth="1" />
            </svg>
          ) : (
            <span className="faint">No outcomes yet: these events are too recent</span>
          )}
          <span className="right num muted">
            {s && s.count > 0 ? `${ret(s.median)} · n=${s.count}` : "n=0"}
          </span>
        </div>
      ))}
    </div>
  );
}

/** Historical crashes that resembled this one and what followed. Presented as a distribution, never a forecast. */
export function SimilarPanel({ investigationId, enabled }: { investigationId: string; enabled: boolean }) {
  const q = useQuery({ queryKey: ["similar", investigationId], queryFn: () => api<SimilarResponse>(`/v1/investigations/${investigationId}/similar?k=10`), enabled });
  if (!enabled) return <Empty icon={<Stack size={22} />} title="Waiting for market data">Lookalikes appear once the data has been fetched.</Empty>;
  if (q.isPending) return <div style={{ display: "grid", gap: 10 }}><Skeleton h={90} /><Skeleton h={200} /></div>;
  if (q.isError) return <ErrorState title="Could not find lookalikes" error={q.error} retry={() => q.refetch()} />;
  const d = q.data;
  if (d.matches.length === 0) {
    return (
      <Empty icon={<Stack size={22} />} title="No comparable events">
        {d.reason ?? (d.corpus_size === 0 ? "The comparison corpus is still empty. The worker builds it at startup, or run `worker corpus`." : "Nothing in the corpus resembles this crash yet.")}
      </Empty>
    );
  }
  return (
    <div style={{ display: "grid", gap: 24 }}>
      <section>
        <div className="section-head">
          <h2>What followed similar crashes</h2>
          <span className="count">{d.matches.length} matches of {d.corpus_size}</span>
        </div>
        <Distribution dist={d.distribution} />
        <p className="faint" style={{ marginTop: 8 }}>
          Return from the trough close, middle half of outcomes (bar) and median (line). Similar shapes do not guarantee similar outcomes; this is history, not a forecast.
        </p>
      </section>
      <section>
        <div className="section-head">
          <h2>Closest events</h2>
          <span className="faint">dashed line is this crash</span>
        </div>
        <div className="list">
          <div className="list-head row-match">
            <span>Similarity</span><span>Fell</span><span>Over</span><span>Volume</span><span>Shape</span><span>After the trough (1h · 6h · 24h)</span>
          </div>
          {d.matches.map((m) => (
            <div className="row row-match static" key={m.event_id}>
              <div>
                <b className="num" style={{ fontWeight: 500 }}>{(m.similarity * 100).toFixed(0)}%</b>
                <div className="faint mono" title={m.pool}>{m.symbol || shortAddr(m.pool)}</div>
              </div>
              <span className="num crash">−{pct(m.depth_pct, 0)}</span>
              <span className="num muted">{m.duration_hours < 1 ? "<1h" : `${m.duration_hours.toFixed(0)}h`}</span>
              <span className="num muted">{m.volume_multiple.toFixed(1)}x</span>
              <Sparkline path={m.price_path} ghost={d.reference?.price_path} />
              <span className="num muted" title={time(m.peak)}>
                {[m.fwd.h1, m.fwd.h6, m.fwd.h24].map((v, i) => (
                  <span key={i} className={v == null ? "faint" : v >= 0 ? "ok" : "crash"} style={{ marginRight: 12 }}>
                    {v == null ? dash : ret(v)}
                  </span>
                ))}
              </span>
            </div>
          ))}
        </div>
      </section>
    </div>
  );
}
