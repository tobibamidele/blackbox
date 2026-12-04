import { Fingerprint, WarningCircle } from "@phosphor-icons/react";
import type { Report } from "../api";
import { clock, kindLabel, time } from "../lib/format";

export interface Citation {
  title: string;
  query: string;
}

function Cite({ label, onClick }: { label: string; onClick: () => void }) {
  return (
    <button className="cite" onClick={onClick} title="Show the evidence behind this">
      {label}
    </button>
  );
}

/** Prefix of a finding id is its kind: price_crash-1764590400 -> "Price crash". */
const findingName = (id: string) => kindLabel(id.replace(/-\d+(-\d+)?$/, ""));

export function Timeline({ report, onCite, onFocus }: { report: Report; onCite: (c: Citation) => void; onFocus: (ts: number) => void }) {
  return (
    <div className="timeline">
      {report.timeline.map((e, i) => (
        <div className="tl-item" key={i}>
          <button className="tl-time num mono" style={{ background: "none", border: 0, cursor: "pointer", color: "inherit" }} onClick={() => onFocus(new Date(e.ts).getTime() / 1000)} title={time(e.ts)}>
            {clock(e.ts).slice(0, 5)}
          </button>
          <div className="tl-rail">
            <i className="tl-dot" />
          </div>
          <div>
            <div className="tl-title">{e.title}</div>
            <p className="tl-desc">{e.description}</p>
            <div className="cites">
              {e.finding_ids?.map((id) => <Cite key={id} label={findingName(id)} onClick={() => onCite({ title: findingName(id), query: `finding=${encodeURIComponent(id)}` })} />)}
              {e.observation_ids?.map((id) => <Cite key={id} label={id} onClick={() => onCite({ title: id, query: `ids=${encodeURIComponent(id)}` })} />)}
            </div>
          </div>
        </div>
      ))}
    </div>
  );
}

function Confidence({ level }: { level: "low" | "medium" | "high" }) {
  const n = { low: 1, medium: 2, high: 3 }[level];
  return (
    <span className="chip">
      <span className="conf" aria-hidden>
        {[1, 2, 3].map((i) => (
          <i key={i} className={i <= n ? "on" : ""} />
        ))}
      </span>
      {level} confidence
    </span>
  );
}

export function Hypotheses({ report, onCite }: { report: Report; onCite: (c: Citation) => void }) {
  if (report.hypotheses.length === 0) return null;
  return (
    <div className="panel panel-pad">
      {report.hypotheses.map((h, i) => (
        <div className="hyp" key={i}>
          <p>{h.statement}</p>
          <div className="cites" style={{ alignItems: "center" }}>
            <Confidence level={h.confidence} />
            {h.supports?.map((id) => <Cite key={id} label={`supports · ${findingName(id)}`} onClick={() => onCite({ title: findingName(id), query: `finding=${encodeURIComponent(id)}` })} />)}
            {h.contradicts?.map((id) => <Cite key={id} label={`against · ${findingName(id)}`} onClick={() => onCite({ title: findingName(id), query: `finding=${encodeURIComponent(id)}` })} />)}
          </div>
        </div>
      ))}
    </div>
  );
}

export function Limitations({ report }: { report: Report }) {
  return (
    <div className="callout">
      <WarningCircle size={18} />
      <div>
        <b style={{ color: "var(--text)", fontWeight: 500 }}>What this cannot show</b>
        <ul style={{ margin: "6px 0 0", paddingLeft: 18 }}>
          {report.limitations.map((l, i) => (
            <li key={i}>{l}</li>
          ))}
        </ul>
      </div>
    </div>
  );
}

export function Provenance({ report }: { report: Report }) {
  return (
    <p className="faint" style={{ display: "flex", gap: 6, alignItems: "center" }}>
      <Fingerprint size={14} />
      Written by {report.model} ({report.provider}) and checked by the verifier. Submitted {report.trace.submit_attempts}×, {report.trace.steps} steps.
    </p>
  );
}
