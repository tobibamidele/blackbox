import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, Fingerprint, Info, Link as LinkIcon, MinusCircle, Warning, WarningCircle, XCircle } from "@phosphor-icons/react";
import { ACTIVE, api, type CandlesResponse, type Finding, type Investigation, type Status } from "../api";
import { ActivityLog } from "../components/ActivityLog";
import { BundlePanel } from "../components/BundlePanel";
import { EvidenceDrawer, type EvidenceRequest } from "../components/EvidenceDrawer";
import { FindingList, SkippedList } from "../components/Findings";
import { PriceChart, type ChartHandle, type ChartMarker } from "../components/PriceChart";
import { Hypotheses, Limitations, Provenance, Timeline, type Citation } from "../components/ReportView";
import { SimilarPanel } from "../components/SimilarPanel";
import { TopBar } from "../components/Shell";
import { CopyButton, ErrorState, Skeleton, StatusChip, StepDot } from "../components/ui";
import { clock, copy, kindLabel, shortAddr, span, time } from "../lib/format";
import { useInvestigationStream } from "../lib/stream";

type Tab = "overview" | "findings" | "similar" | "activity" | "bundle";

const STEPS: { status: Status; label: string }[] = [
  { status: "ingesting", label: "Fetch data" },
  { status: "detecting", label: "Analyse" },
  { status: "investigating", label: "Investigate" },
  { status: "ready", label: "Done" },
];

/** Findings that describe the crash story get chart markers; context findings (flags, data quality, market) do not. */
const MARKER_TONE: Record<string, ChartMarker["tone"]> = {
  price_crash: "crash",
  liquidity_removal: "warn",
  reserve_drop: "warn",
  liquidity_price_ordering: "accent",
  sell_pressure: "accent",
  volume_spike: "accent",
  holder_drain: "warn",
};
const MARKER_TEXT: Record<string, string> = {
  price_crash: "Crash",
  liquidity_removal: "Liquidity out",
  reserve_drop: "Reserve drop",
  liquidity_price_ordering: "Order",
  sell_pressure: "Selling",
  volume_spike: "Volume",
  holder_drain: "Holders",
};

function Steps({ status }: { status: Status }) {
  const done = status === "ready" || status === "report_failed";
  const at = STEPS.findIndex((s) => s.status === status);
  return (
    <div className="steps" aria-label="Progress">
      {STEPS.map((s, i) => {
        const state = done || i < at ? "done" : i === at ? "now" : "todo";
        return (
          <span key={s.status} style={{ display: "contents" }}>
            {i > 0 && <i className="step-sep" />}
            <span className={`step ${state}`}>
              <StepDot state={state} />
              {s.label}
            </span>
          </span>
        );
      })}
    </div>
  );
}

function SourceRow({ name, s }: { name: string; s: { status: string; count: number; detail?: string } }) {
  const icon = s.status === "ok" ? <Check size={13} className="ok" /> : s.status === "failed" ? <XCircle size={13} className="crash" /> : <MinusCircle size={13} className="faint" />;
  return (
    <div style={{ display: "flex", alignItems: "center", gap: 6 }} title={s.detail}>
      {icon}
      <span className="muted">{name.replace(/_/g, " ")}</span>
      <span className="faint num" style={{ marginLeft: "auto" }}>{s.status === "ok" ? s.count : s.status}</span>
    </div>
  );
}

function Properties({ inv, candlesName }: { inv: Investigation; candlesName?: string }) {
  return (
    <aside className="props" aria-label="Properties">
      <div className="prop">
        <span className="prop-label">Status</span>
        <span className="prop-value"><StatusChip status={inv.status} /></span>
      </div>
      <div className="prop">
        <span className="prop-label">Pool</span>
        <span className="prop-value">{candlesName ?? ""} <span className="mono faint">{shortAddr(inv.pool, 5)}</span><CopyButton text={inv.pool} label="Copy pool address" /></span>
      </div>
      <div className="prop">
        <span className="prop-label">Token</span>
        <span className="prop-value mono">{shortAddr(inv.token_mint, 5)}<CopyButton text={inv.token_mint} label="Copy token address" /></span>
      </div>
      <div className="prop">
        <span className="prop-label">Window</span>
        <span className="prop-value num">{time(inv.window_start)} → {time(inv.window_end)} <span className="faint">({span(inv.window_start, inv.window_end)})</span></span>
      </div>
      {inv.coverage && (
        <div className="prop">
          <span className="prop-label">Data used</span>
          <div style={{ display: "grid", gap: 4 }}>
            {Object.entries(inv.coverage.sources).map(([k, v]) => <SourceRow key={k} name={k} s={v} />)}
          </div>
        </div>
      )}
      {inv.bundle_hash && (
        <div className="prop">
          <span className="prop-label">Evidence hash</span>
          <span className="prop-value mono"><Fingerprint size={14} className="faint" />{inv.bundle_hash.slice(0, 10)}…<CopyButton text={inv.bundle_hash} label="Copy hash" /></span>
        </div>
      )}
      {inv.detector_version && (
        <div className="prop">
          <span className="prop-label">Detectors</span>
          <span className="prop-value mono muted">{inv.detector_version}</span>
        </div>
      )}
    </aside>
  );
}

export function InvestigationPage({ id }: { id: string }) {
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["inv", id],
    queryFn: () => api<Investigation>(`/v1/investigations/${id}`),
    // The stream triggers refreshes; polling is only a safety net while the investigation runs.
    refetchInterval: (query) => (query.state.data && ACTIVE.includes(query.state.data.status) ? 5000 : false),
  });

  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const refresh = useCallback(() => {
    clearTimeout(timer.current);
    timer.current = setTimeout(() => {
      qc.invalidateQueries({ queryKey: ["inv", id] });
      qc.invalidateQueries({ queryKey: ["investigations"] });
    }, 250);
  }, [qc, id]);
  useEffect(() => () => clearTimeout(timer.current), []);
  const { events, state } = useInvestigationStream(id, refresh);

  const [tab, setTab] = useState<Tab>("overview");
  const [evidence, setEvidence] = useState<EvidenceRequest | null>(null);
  const chart = useRef<ChartHandle>(null);
  const [copied, setCopied] = useState(false);

  const inv = q.data;
  const winTF = inv?.coverage?.window_tf;
  const range = useMemo(() => {
    if (!inv) return null;
    const a = new Date(inv.window_start).getTime() / 1000, b = new Date(inv.window_end).getTime() / 1000;
    const pad = Math.max(900, (b - a) * 0.15);
    return { from: Math.floor(a - pad), to: Math.floor(b + pad) };
  }, [inv?.window_start, inv?.window_end]); // eslint-disable-line react-hooks/exhaustive-deps
  const candles = useQuery({
    queryKey: ["candles", inv?.pool, winTF, range?.from, range?.to],
    queryFn: () => api<CandlesResponse>(`/v1/pools/${inv!.pool}/candles?tf=${winTF}&from=${range!.from}&to=${range!.to}`),
    enabled: !!inv && !!winTF && !!range,
  });

  const markers = useMemo<ChartMarker[]>(
    () => (inv?.findings ?? []).filter((f) => MARKER_TONE[f.kind]).map((f) => ({ ts: new Date(f.start).getTime() / 1000, text: MARKER_TEXT[f.kind], tone: MARKER_TONE[f.kind] })),
    [inv?.findings],
  );

  const focusTs = (ts: number) => {
    setTab("overview");
    setTimeout(() => chart.current?.focus(ts - 300, ts + 300), 50);
  };
  const openEvidenceForFinding = (f: Finding) => setEvidence({ title: kindLabel(f.kind), query: `finding=${encodeURIComponent(f.id)}` });
  const cite = (c: Citation) => setEvidence(c);

  if (q.isPending) {
    return (
      <>
        <TopBar crumbs={[<span key="a">Investigations</span>, <Skeleton key="b" w={120} />]} />
        <div className="scroll"><div className="page"><Skeleton w="60%" h={26} /><div style={{ marginTop: 24 }}><Skeleton h={340} /></div></div></div>
      </>
    );
  }
  if (q.isError || !inv) {
    return (
      <>
        <TopBar crumbs={[<span key="a">Investigations</span>, <b key="b">Not found</b>]} />
        <div className="scroll"><div className="page"><ErrorState title="Could not load this investigation" error={q.error} retry={() => q.refetch()} /></div></div>
      </>
    );
  }

  const name = candles.data?.pool_name;
  const doneEvent = events.find((e) => e.kind === "done");
  const noAgent = inv.status === "ready" && !inv.report && doneEvent?.data?.reason;
  const active = ACTIVE.includes(inv.status);
  const story = inv.findings.filter((f) => MARKER_TONE[f.kind] !== undefined || f.kind === "market_relative");
  const top = [...story].sort((a, b) => b.severity - a.severity).slice(0, 5);
  const headline = inv.report?.headline ?? (active ? `Investigating ${name ?? "this pool"}…` : `${name ?? "Pool"}: crash analysis`);

  return (
    <>
      <TopBar crumbs={[<span key="a">Investigations</span>, <b key="b">{name ?? shortAddr(inv.pool, 5)}</b>]}>
        <button className="btn" onClick={() => copy(window.location.href).then(() => { setCopied(true); setTimeout(() => setCopied(false), 1500); })}>
          {copied ? <Check size={14} className="ok" /> : <LinkIcon size={14} />} {copied ? "Copied" : "Copy link"}
        </button>
      </TopBar>
      <div className="scroll">
        <div className="page">
          <div className="inv-head">
            <div style={{ minWidth: 0 }}>
              <p className="faint" style={{ marginBottom: 4 }}>{name ?? "Pool"} · {time(inv.window_start)} → {clock(inv.window_end)}</p>
              <h1 className="inv-title">{headline}</h1>
              <Steps status={inv.status} />
            </div>
          </div>

          <div className="tabs" role="tablist">
            {([
              ["overview", "Overview", null],
              ["findings", "Findings", inv.findings.length || null],
              ["similar", "Lookalikes", null],
              ["activity", "Activity", events.length || null],
              ["bundle", "Evidence bundle", null],
            ] as [Tab, string, number | null][]).map(([t, label, n]) => (
              <button key={t} role="tab" aria-selected={tab === t} className="tab" onClick={() => setTab(t)}>
                {label}
                {n != null && <span className="count">{n}</span>}
              </button>
            ))}
          </div>

          <div className="split">
            <div style={{ minWidth: 0, display: "grid", gap: 24 }}>
              {tab === "overview" && (
                <>
                  {inv.status === "failed" && (
                    <div className="callout crash" role="alert"><XCircle size={18} /><div><b>The investigation failed.</b> {inv.error}</div></div>
                  )}
                  {inv.status === "report_failed" && (
                    <div className="callout warn" role="alert">
                      <WarningCircle size={18} />
                      <div><b>Findings are ready, but no verified report was produced.</b> {inv.error}<br /><span className="muted">The evidence and hash below are unaffected.</span></div>
                    </div>
                  )}
                  {noAgent && (
                    <div className="callout"><Info size={18} /><div>No AI agent is configured, so this shows the detector findings only. Set <span className="mono">LLM_PROVIDER</span> and <span className="mono">LLM_API_KEY</span> on the worker for a cited report.</div></div>
                  )}
                  {active && inv.findings.length === 0 && <div className="callout"><Info size={18} /><div>Working: the first findings appear here as they are detected.</div></div>}

                  <div className="panel">
                    <div className="chart-wrap">
                      {candles.isPending && <div style={{ padding: 12 }}><Skeleton h={340} /></div>}
                      {candles.isError && <ErrorState title="Could not load the chart" error={candles.error} retry={() => candles.refetch()} />}
                      {candles.data && candles.data.candles.length > 0 && <PriceChart ref={chart} candles={candles.data.candles} markers={markers} />}
                      {candles.data && candles.data.candles.length === 0 && <div className="empty"><b>No candles for this window</b></div>}
                    </div>
                    <div className="chart-tools" style={{ paddingBottom: 10 }}>
                      <span className="legend">
                        <span><i className="dot crash" /> crash</span><span><i className="dot warn" /> liquidity</span><span><i className="dot" style={{ color: "var(--accent)" }} /> activity</span>
                        <span className="faint">{winTF} candles · gaps mean no swaps</span>
                      </span>
                    </div>
                  </div>

                  {inv.report ? (
                    <>
                      <section>
                        <div className="section-head"><h2>What happened</h2></div>
                        <Timeline report={inv.report} onCite={cite} onFocus={focusTs} />
                      </section>
                      {inv.report.hypotheses.length > 0 && (
                        <section><div className="section-head"><h2>What the evidence is consistent with</h2></div><Hypotheses report={inv.report} onCite={cite} /></section>
                      )}
                      <section>
                        <div className="section-head"><h2>Conclusion</h2></div>
                        <p style={{ maxWidth: "70ch" }}>{inv.report.conclusion}</p>
                      </section>
                      <Limitations report={inv.report} />
                      <Provenance report={inv.report} />
                    </>
                  ) : (
                    top.length > 0 && (
                      <section>
                        <div className="section-head"><h2>Strongest findings</h2><button className="btn ghost" onClick={() => setTab("findings")}>All {inv.findings.length}</button></div>
                        <FindingList findings={top} onEvidence={openEvidenceForFinding} onFocus={(f) => focusTs(new Date(f.start).getTime() / 1000)} />
                      </section>
                    )
                  )}
                </>
              )}

              {tab === "findings" && (
                <>
                  {inv.findings.length === 0 ? (
                    <div className="callout"><Warning size={18} /><div>No findings yet.</div></div>
                  ) : (
                    <FindingList findings={inv.findings} onEvidence={openEvidenceForFinding} onFocus={(f) => focusTs(new Date(f.start).getTime() / 1000)} />
                  )}
                  <SkippedList skipped={inv.skipped} />
                </>
              )}
              {tab === "similar" && <SimilarPanel investigationId={id} enabled={!!inv.coverage} />}
              {tab === "activity" && <ActivityLog events={events} live={state !== "closed"} />}
              {tab === "bundle" && <BundlePanel inv={inv} />}
            </div>
            <Properties inv={inv} candlesName={name} />
          </div>
        </div>
      </div>
      <EvidenceDrawer investigationId={id} request={evidence} onClose={() => setEvidence(null)} />
    </>
  );
}
