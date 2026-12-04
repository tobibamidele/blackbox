import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowSquareOut, Fingerprint, SealCheck, XCircle } from "@phosphor-icons/react";
import { apiUrl, type Investigation } from "../api";
import { CopyButton, Empty } from "./ui";

async function sha256Hex(buf: ArrayBuffer): Promise<string> {
  const h = await crypto.subtle.digest("SHA-256", buf);
  return [...new Uint8Array(h)].map((b) => b.toString(16).padStart(2, "0")).join("");
}

interface BundleDoc {
  schema: string;
  detector_version: string;
  datasets: Record<string, { count: number; first_ts: number; last_ts: number; sha256: string }>;
}

/**
 * The evidence bundle: canonical JSON whose SHA-256 is the bundle hash. "Verify in browser" downloads the exact bytes,
 * hashes them locally with the Web Crypto API and compares, so you do not have to trust this server's word for it.
 */
export function BundlePanel({ inv }: { inv: Investigation }) {
  const [result, setResult] = useState<{ ok: boolean; local: string } | "running" | null>(null);
  const bundlePath = `/v1/investigations/${inv.id}/bundle`;
  const doc = useQuery({
    queryKey: ["bundle", inv.id],
    queryFn: async () => {
      const r = await fetch(apiUrl(bundlePath));
      if (!r.ok) throw new Error(`HTTP ${r.status}`);
      return (await r.json()) as BundleDoc;
    },
    enabled: !!inv.bundle_hash,
  });
  if (!inv.bundle_hash) return <Empty icon={<Fingerprint size={22} />} title="No bundle yet">The bundle is built once detection finishes.</Empty>;

  const verify = async () => {
    setResult("running");
    const r = await fetch(apiUrl(bundlePath));
    const local = await sha256Hex(await r.arrayBuffer());
    setResult({ ok: local === inv.bundle_hash && local === r.headers.get("X-Bundle-SHA256"), local });
  };
  const curl = `curl -s ${window.location.origin}${apiUrl(bundlePath)} | sha256sum`;

  return (
    <div style={{ display: "grid", gap: 20 }}>
      <section className="panel panel-pad" style={{ display: "grid", gap: 12 }}>
        <div className="prop">
          <span className="prop-label">Bundle hash (SHA-256 of the canonical JSON)</span>
          <span className="prop-value mono">
            {inv.bundle_hash} <CopyButton text={inv.bundle_hash} label="Copy hash" />
          </span>
        </div>
        {inv.report_hash && (
          <div className="prop">
            <span className="prop-label">Report hash</span>
            <span className="prop-value mono">
              {inv.report_hash} <CopyButton text={inv.report_hash} label="Copy hash" />
            </span>
          </div>
        )}
        <div style={{ display: "flex", gap: 8, alignItems: "center", flexWrap: "wrap" }}>
          <button className="btn primary" onClick={verify} disabled={result === "running"}>
            <SealCheck size={14} /> Verify in browser
          </button>
          <a className="btn" href={apiUrl(bundlePath)} target="_blank" rel="noreferrer">
            <ArrowSquareOut size={14} /> Open bundle JSON
          </a>
          {result && result !== "running" && (
            <span className={result.ok ? "ok" : "crash"} style={{ display: "inline-flex", gap: 6, alignItems: "center" }} role="status">
              {result.ok ? <SealCheck size={16} weight="fill" /> : <XCircle size={16} weight="fill" />}
              {result.ok ? "Hash matches: these exact bytes were hashed in your browser" : `Mismatch: your browser computed ${result.local.slice(0, 12)}…`}
            </span>
          )}
        </div>
        <div className="prop">
          <span className="prop-label">Or from a terminal</span>
          <span className="prop-value mono muted">
            {curl} <CopyButton text={curl} label="Copy command" />
          </span>
        </div>
      </section>

      {doc.data && (
        <section>
          <div className="section-head">
            <h2>Evidence committed to</h2>
            <span className="faint">
              {doc.data.schema} · {doc.data.detector_version}
            </span>
          </div>
          <div className="list">
            {Object.entries(doc.data.datasets).map(([name, d]) => (
              <div className="skipped" style={{ gridTemplateColumns: "180px 80px 1fr" }} key={name}>
                <span>{name.replace(/_/g, " ")}</span>
                <span className="num">{d.count} rows</span>
                <span className="mono faint cell-ellipsis" title={d.sha256}>{d.sha256}</span>
              </div>
            ))}
          </div>
          <p className="faint" style={{ marginTop: 8 }}>
            Each digest covers every row in that table, including rows no finding cites. The hash proves what was committed to and when; it does not prove CoinGecko's data was right.
          </p>
        </section>
      )}
    </div>
  );
}
