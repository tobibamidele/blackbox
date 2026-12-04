import { useQuery } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { Lightning, MagnifyingGlass, TrendDown, TrendUp } from "@phosphor-icons/react";
import { api, type InvestigationSummary, type TrendingPool } from "../api";
import { ago, pct, span, usd } from "../lib/format";
import { Empty, ErrorState, Skeleton, StatusIcon } from "../components/ui";
import { modKey, openPalette, TopBar } from "../components/Shell";

export function InvestigationRow({ r }: { r: InvestigationSummary }) {
  const nav = useNavigate();
  return (
    <div className="row row-inv" role="link" tabIndex={0} onClick={() => nav({ to: "/i/$id", params: { id: r.id } })} onKeyDown={(e) => e.key === "Enter" && nav({ to: "/i/$id", params: { id: r.id } })}>
      <StatusIcon status={r.status} />
      <b style={{ fontWeight: 500 }} className="cell-ellipsis">{r.symbol || r.pool_name}</b>
      <span className="muted cell-ellipsis">{r.headline ?? (r.findings > 0 ? `${r.findings} findings` : r.status === "failed" ? "Failed" : "Working…")}</span>
      <span className={`right num ${r.crash_depth_pct ? "crash" : "faint"}`}>{r.crash_depth_pct ? `−${pct(r.crash_depth_pct, 0)}` : "—"}</span>
      <span className="right faint num">{span(r.window_start, r.window_end)} window</span>
      <span className="right faint">{ago(r.created_at)}</span>
    </div>
  );
}

export function TrendingRows({ pools }: { pools: TrendingPool[] }) {
  const nav = useNavigate();
  return (
    <div className="list">
      {pools.map((p) => {
        const up = (p.price_change_24h ?? 0) >= 0;
        return (
          <div className="row row-trend" key={p.pool} role="link" tabIndex={0} onClick={() => nav({ to: "/pool/$pool", params: { pool: p.pool } })} onKeyDown={(e) => e.key === "Enter" && nav({ to: "/pool/$pool", params: { pool: p.pool } })}>
            {up ? <TrendUp size={16} className="ok" /> : <TrendDown size={16} className="crash" />}
            <b style={{ fontWeight: 500 }} className="cell-ellipsis">{p.symbol || p.pool.slice(0, 8)}</b>
            <span className={`right num ${up ? "ok" : "crash"}`}>{p.price_change_24h == null ? "—" : `${up ? "+" : ""}${pct(p.price_change_24h)}`}</span>
            <span className="right num muted">{usd(p.vol_24h_usd)} 24h</span>
            <span className="right faint">Open</span>
          </div>
        );
      })}
    </div>
  );
}

export function HomePage() {
  const recent = useQuery({ queryKey: ["investigations", "list"], queryFn: () => api<{ investigations: InvestigationSummary[] }>("/v1/investigations?limit=30"), refetchInterval: 10000 });
  const trending = useQuery({ queryKey: ["trending"], queryFn: () => api<{ pools: TrendingPool[] }>("/v1/trending"), staleTime: 60000 });
  return (
    <>
      <TopBar crumbs={[<b key="a">Investigations</b>]} />
      <div className="scroll">
        <div className="page">
          <h1 className="page-title">What happened to that token?</h1>
          <p className="page-sub" style={{ maxWidth: "60ch" }}>
            Find a Solana token that crashed. BLACKBOX reconstructs the event from market data, explains it with cited evidence, and finds crashes that looked like it.
          </p>
          <button className="search" style={{ marginTop: 16 }} onClick={openPalette}>
            <MagnifyingGlass size={16} />
            Search a token, symbol or pool address
            <span className="kbd">{modKey} K</span>
          </button>

          <section className="section">
            <div className="section-head">
              <h2>Recent investigations</h2>
              {recent.data && <span className="count">{recent.data.investigations.length}</span>}
            </div>
            {recent.isPending && <div className="list" style={{ padding: 14, display: "grid", gap: 12 }}><Skeleton /><Skeleton /><Skeleton /></div>}
            {recent.isError && <div className="list"><ErrorState title="Could not load investigations" error={recent.error} retry={() => recent.refetch()} /></div>}
            {recent.data && recent.data.investigations.length === 0 && (
              <div className="list">
                <Empty icon={<Lightning size={22} />} title="No investigations yet">Open a trending pool below, or search for a token, then choose “Detect crash”.</Empty>
              </div>
            )}
            {recent.data && recent.data.investigations.length > 0 && <div className="list">{recent.data.investigations.map((r) => <InvestigationRow key={r.id} r={r} />)}</div>}
          </section>

          <section className="section">
            <div className="section-head">
              <h2>Trending on Solana</h2>
              <Link to="/trending" className="muted">See all</Link>
            </div>
            {trending.isPending && <div className="list" style={{ padding: 14, display: "grid", gap: 12 }}><Skeleton /><Skeleton /><Skeleton /></div>}
            {trending.isError && <div className="list"><ErrorState title="Could not load trending pools" error={trending.error} retry={() => trending.refetch()} /></div>}
            {trending.data && <TrendingRows pools={trending.data.pools.slice(0, 6)} />}
          </section>
        </div>
      </div>
    </>
  );
}

export function TrendingPage() {
  const trending = useQuery({ queryKey: ["trending"], queryFn: () => api<{ pools: TrendingPool[] }>("/v1/trending"), staleTime: 60000 });
  return (
    <>
      <TopBar crumbs={[<b key="a">Trending</b>]} />
      <div className="scroll">
        <div className="page">
          <h1 className="page-title">Trending pools</h1>
          <p className="page-sub">What CoinGecko lists as trending on Solana right now. Open one to see its chart and look for a crash.</p>
          <section className="section">
            {trending.isPending && <div className="list" style={{ padding: 14, display: "grid", gap: 12 }}><Skeleton /><Skeleton /><Skeleton /></div>}
            {trending.isError && <div className="list"><ErrorState title="Could not load trending pools" error={trending.error} retry={() => trending.refetch()} /></div>}
            {trending.data && <TrendingRows pools={trending.data.pools} />}
          </section>
        </div>
      </div>
    </>
  );
}
