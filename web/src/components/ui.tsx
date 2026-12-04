import { useState, type ReactNode } from "react";
import { Check, CheckCircle, Circle, CircleDashed, CircleHalf, Copy, Warning, WarningCircle, XCircle } from "@phosphor-icons/react";
import type { Status } from "../api";
import { copy } from "../lib/format";

const STATUS: Record<Status, { label: string; tone: string }> = {
  queued: { label: "Queued", tone: "" },
  ingesting: { label: "Fetching data", tone: "accent" },
  detecting: { label: "Analysing", tone: "accent" },
  investigating: { label: "Investigating", tone: "accent" },
  ready: { label: "Ready", tone: "ok" },
  report_failed: { label: "No report", tone: "warn" },
  failed: { label: "Failed", tone: "crash" },
};

export function StatusIcon({ status, size = 16 }: { status: Status; size?: number }) {
  switch (status) {
    case "ready":
      return <CheckCircle size={size} weight="fill" className="ok" />;
    case "failed":
      return <XCircle size={size} weight="fill" className="crash" />;
    case "report_failed":
      return <WarningCircle size={size} weight="fill" className="warn" />;
    case "queued":
      return <CircleDashed size={size} className="faint" />;
    default:
      return <CircleHalf size={size} weight="fill" className="pulse" style={{ color: "var(--accent)" }} />;
  }
}

export function StatusChip({ status }: { status: Status }) {
  const s = STATUS[status];
  return (
    <span className={`chip ${s.tone}`}>
      <StatusIcon status={status} size={12} />
      {s.label}
    </span>
  );
}

/** Copy-to-clipboard icon button that confirms in place. */
export function CopyButton({ text, label = "Copy" }: { text: string; label?: string }) {
  const [done, setDone] = useState(false);
  return (
    <button
      className="copy"
      aria-label={done ? "Copied" : label}
      title={done ? "Copied" : label}
      onClick={() =>
        copy(text).then(() => {
          setDone(true);
          setTimeout(() => setDone(false), 1500);
        })
      }
    >
      {done ? <Check size={14} className="ok" /> : <Copy size={14} />}
    </button>
  );
}

export function Empty({ icon, title, children }: { icon?: ReactNode; title: string; children?: ReactNode }) {
  return (
    <div className="empty">
      {icon}
      <b>{title}</b>
      {children && <div>{children}</div>}
    </div>
  );
}

/** Error states say what failed and what to do; they never apologise. */
export function ErrorState({ title, error, retry }: { title: string; error: unknown; retry?: () => void }) {
  const msg = error instanceof Error ? error.message : String(error);
  return (
    <Empty icon={<Warning size={22} />} title={title}>
      <div className="err">{msg}</div>
      {retry && (
        <button className="btn" style={{ marginTop: 8 }} onClick={retry}>
          Retry
        </button>
      )}
    </Empty>
  );
}

export function Skeleton({ w = "100%", h = 14 }: { w?: number | string; h?: number }) {
  return <div className="skeleton" style={{ width: w, height: h }} aria-hidden />;
}

export function SeverityBar({ value }: { value: number }) {
  return (
    <span className={`sev ${value >= 0.6 ? "hot" : ""}`} title={`Severity ${(value * 100).toFixed(0)}%`}>
      <i style={{ width: `${Math.max(6, value * 100)}%` }} />
    </span>
  );
}

/** Minimal SVG line chart for a price path. `ghost` draws a second, fainter path behind it for comparison. */
export function Sparkline({ path, ghost, width = 120, height = 28, color = "var(--crash)" }: { path: number[]; ghost?: number[]; width?: number; height?: number; color?: string }) {
  const all = [...path, ...(ghost ?? [])];
  if (all.length < 2) return <svg className="spark" width={width} height={height} />;
  const lo = Math.min(...all), hi = Math.max(...all), rng = hi - lo || 1;
  const d = (p: number[]) => p.map((v, i) => `${i ? "L" : "M"}${((i / (p.length - 1)) * (width - 2) + 1).toFixed(1)},${(height - 2 - ((v - lo) / rng) * (height - 4) + 1).toFixed(1)}`).join("");
  return (
    <svg className="spark" width={width} height={height} viewBox={`0 0 ${width} ${height}`} role="img" aria-label="Price path">
      {ghost && <path d={d(ghost)} fill="none" stroke="var(--faint)" strokeWidth="1.25" strokeDasharray="3 2" />}
      <path d={d(path)} fill="none" stroke={color} strokeWidth="1.5" strokeLinejoin="round" strokeLinecap="round" />
    </svg>
  );
}

export function StepDot({ state }: { state: "done" | "now" | "todo" }) {
  if (state === "done") return <CheckCircle size={14} weight="fill" className="ok" />;
  if (state === "now") return <CircleHalf size={14} weight="fill" className="pulse" style={{ color: "var(--accent)" }} />;
  return <Circle size={14} />;
}
