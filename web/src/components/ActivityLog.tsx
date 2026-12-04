import { ArrowsClockwise, CheckCircle, Lightning, ListMagnifyingGlass, Robot, SealCheck, Wrench, XCircle } from "@phosphor-icons/react";
import type { ReactNode } from "react";
import type { StreamEvent } from "../api";
import { kindLabel } from "../lib/format";
import { Empty } from "./ui";

function argSummary(args: unknown): string {
  if (!args || typeof args !== "object") return "";
  return Object.entries(args as Record<string, unknown>)
    .map(([k, v]) => `${k}: ${typeof v === "string" ? v.replace(/T(\d\d:\d\d):\d\dZ/, " $1") : JSON.stringify(v)}`)
    .join(", ");
}

interface Line {
  icon: ReactNode;
  main: ReactNode;
  sub?: ReactNode;
  tone?: "good" | "bad";
}

function describe(e: StreamEvent): Line | null {
  const d = e.data ?? {};
  switch (e.kind) {
    case "status":
      return { icon: <ArrowsClockwise size={14} />, main: <>Status: <b>{String(d.status).replace("_", " ")}</b></>, sub: d.error ? String(d.error) : undefined, tone: d.status === "failed" ? "bad" : undefined };
    case "finding":
      return { icon: <ListMagnifyingGlass size={14} />, main: <>Finding: <b>{kindLabel(d.kind)}</b></>, sub: d.summary };
    case "agent_step":
      switch (d.type) {
        case "assistant_text":
          return { icon: <Robot size={14} />, main: d.text };
        case "tool_call":
          return { icon: <Wrench size={14} />, main: <>Calls <b className="mono">{d.name}</b></>, sub: argSummary(d.args) };
        case "tool_result":
          return { icon: d.is_error ? <XCircle size={14} /> : <CheckCircle size={14} />, main: <>{d.is_error ? "Tool error" : "Result"}: <span className="muted">{d.summary}</span></>, tone: d.is_error ? "bad" : undefined };
        case "verifier":
          return d.ok
            ? { icon: <SealCheck size={14} weight="fill" />, main: <b>Report passed the verifier</b>, tone: "good" }
            : { icon: <XCircle size={14} weight="fill" />, main: <b>Report rejected: the model must fix it</b>, sub: <ul style={{ margin: "4px 0 0", paddingLeft: 16 }}>{(d.errors as string[]).map((x, i) => <li key={i}>{x}</li>)}</ul>, tone: "bad" };
      }
      return null;
    case "report":
      return { icon: <SealCheck size={14} />, main: <b>Report published to this investigation</b> };
    case "done":
      return { icon: <Lightning size={14} />, main: d.report ? "Done" : <>Done without a report{d.reason ? `: ${d.reason}` : d.error ? `: ${d.error}` : ""}</> };
    case "error":
      return { icon: <XCircle size={14} />, main: <>Failed: {d.message}</>, tone: "bad" };
  }
  return null;
}

/** Live feed of everything the pipeline and the agent did, fed by the investigation's event stream. */
export function ActivityLog({ events, live }: { events: StreamEvent[]; live: boolean }) {
  const lines = events.map((e) => ({ e, l: describe(e) })).filter((x): x is { e: StreamEvent; l: Line } => x.l !== null);
  if (lines.length === 0) {
    return <Empty icon={<Robot size={22} />} title={live ? "Waiting for activity" : "No activity recorded"}>{live ? "Events appear here as the investigation runs." : undefined}</Empty>;
  }
  return (
    <div className="list log" role="log" aria-live="polite">
      {lines.map(({ e, l }, i) => (
        <div className={`log-item ${l.tone ?? ""}`} key={e.id || i}>
          {l.icon}
          <div>
            <div className="log-main">{l.main}</div>
            {l.sub ? <div className="log-sub">{l.sub}</div> : null}
          </div>
          <span className="faint mono">{e.id || ""}</span>
        </div>
      ))}
    </div>
  );
}
