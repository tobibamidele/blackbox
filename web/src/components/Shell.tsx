import { useEffect, useRef, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link, useNavigate, useRouterState } from "@tanstack/react-router";
import { ChartLine, Database, Lightning, MagnifyingGlass, TrendUp } from "@phosphor-icons/react";
import { api, type InvestigationSummary, type SearchResult } from "../api";
import { StatusIcon } from "./ui";
import { usd } from "../lib/format";

/** Opens the command palette from anywhere; the shell owns its state. */
export const OPEN_PALETTE = "blackbox:open-palette";
export const openPalette = () => window.dispatchEvent(new Event(OPEN_PALETTE));

const isMac = typeof navigator !== "undefined" && /Mac|iPhone|iPad/.test(navigator.platform);
export const modKey = isMac ? "⌘" : "Ctrl";

function Sidebar() {
  const path = useRouterState({ select: (s) => s.location.pathname });
  const recent = useQuery({ queryKey: ["investigations", "recent"], queryFn: () => api<{ investigations: InvestigationSummary[] }>("/v1/investigations?limit=6"), refetchInterval: 15000 });
  const item = (to: string, icon: ReactNode, label: string) => (
    <Link to={to} className="nav" aria-current={path === to ? "page" : undefined}>
      {icon}
      {label}
    </Link>
  );
  return (
    <nav className="sidebar" aria-label="Main">
      <div className="brand">
        <span className="brand-mark"><i /></span>
        BLACKBOX
      </div>
      <button className="nav" onClick={openPalette}>
        <MagnifyingGlass size={16} />
        Search
        <span className="kbd">{modKey} K</span>
      </button>
      {item("/", <Lightning size={16} />, "Investigations")}
      {item("/trending", <TrendUp size={16} />, "Trending")}
      {item("/corpus", <Database size={16} />, "Lookalike corpus")}
      {recent.data && recent.data.investigations.length > 0 && <div className="nav-label">Recent</div>}
      {recent.data?.investigations.map((r) => (
        <Link key={r.id} to="/i/$id" params={{ id: r.id }} className="recent-link" title={r.headline ?? r.pool_name}>
          <StatusIcon status={r.status} size={13} />
          <span>{r.symbol || r.pool_name || r.pool.slice(0, 6)}</span>
        </Link>
      ))}
    </nav>
  );
}

interface Item {
  key: string;
  label: string;
  meta?: string;
  icon: ReactNode;
  go: () => void;
}

/** ⌘K: search tokens and pools by name, symbol or address, and jump to places. */
function CommandPalette() {
  const [open, setOpen] = useState(false);
  const [q, setQ] = useState("");
  const [debounced, setDebounced] = useState("");
  const [sel, setSel] = useState(0);
  const nav = useNavigate();
  const input = useRef<HTMLInputElement>(null);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setOpen((o) => !o);
      }
      if (e.key === "Escape") setOpen(false);
    };
    const onOpen = () => setOpen(true);
    window.addEventListener("keydown", onKey);
    window.addEventListener(OPEN_PALETTE, onOpen);
    return () => {
      window.removeEventListener("keydown", onKey);
      window.removeEventListener(OPEN_PALETTE, onOpen);
    };
  }, []);
  useEffect(() => {
    if (open) {
      setQ("");
      setSel(0);
      setTimeout(() => input.current?.focus(), 0);
    }
  }, [open]);
  useEffect(() => {
    const t = setTimeout(() => setDebounced(q.trim()), 250);
    return () => clearTimeout(t);
  }, [q]);

  const search = useQuery({
    queryKey: ["search", debounced],
    queryFn: () => api<{ results: SearchResult[] }>(`/v1/search?q=${encodeURIComponent(debounced)}`),
    enabled: open && debounced.length >= 2,
  });

  const close = () => setOpen(false);
  const go = (fn: () => void) => () => {
    close();
    fn();
  };
  const places: Item[] = [
    { key: "home", label: "Investigations", icon: <Lightning size={16} />, go: go(() => nav({ to: "/" })) },
    { key: "trending", label: "Trending pools", icon: <TrendUp size={16} />, go: go(() => nav({ to: "/trending" })) },
    { key: "corpus", label: "Lookalike corpus", icon: <Database size={16} />, go: go(() => nav({ to: "/corpus" })) },
  ].filter((p) => !q || p.label.toLowerCase().includes(q.toLowerCase()));
  const tokens: Item[] = (search.data?.results ?? []).map((r) => ({
    key: r.mint,
    label: `${r.symbol || "?"} ${r.name && r.name !== r.symbol ? `· ${r.name}` : ""}`,
    meta: r.reserve_usd != null ? `${usd(r.reserve_usd)} liquidity` : undefined,
    icon: <ChartLine size={16} />,
    go: go(() => nav({ to: "/pool/$pool", params: { pool: r.top_pool } })),
  }));
  const items = [...tokens, ...places];

  useEffect(() => setSel(0), [debounced, search.data]);
  if (!open) return null;

  const onKey = (e: React.KeyboardEvent) => {
    if (e.key === "ArrowDown") {
      e.preventDefault();
      setSel((s) => Math.min(items.length - 1, s + 1));
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      setSel((s) => Math.max(0, s - 1));
    } else if (e.key === "Enter" && items[sel]) {
      items[sel].go();
    }
  };

  return (
    <>
      <div className="scrim" style={{ zIndex: 50 }} onClick={close} />
      <div className="palette" role="dialog" aria-label="Search" onKeyDown={onKey}>
        <div className="palette-input">
          <MagnifyingGlass size={18} className="faint" />
          <input ref={input} value={q} onChange={(e) => setQ(e.target.value)} placeholder="Search a token, symbol or pool address" aria-label="Search" />
          <span className="kbd">Esc</span>
        </div>
        <div className="palette-list" role="listbox">
          {debounced.length >= 2 && search.isFetching && <div className="palette-group">Searching…</div>}
          {debounced.length >= 2 && search.isError && <div className="palette-group err">Search failed: {(search.error as Error).message}</div>}
          {tokens.length > 0 && <div className="palette-group">Tokens</div>}
          {items.map((it, i) => (
            <div key={it.key}>
              {i === tokens.length && places.length > 0 && <div className="palette-group">Go to</div>}
              <div className="palette-item" role="option" aria-selected={i === sel} onMouseEnter={() => setSel(i)} onClick={it.go}>
                {it.icon}
                <span>{it.label}</span>
                {it.meta && <span className="meta">{it.meta}</span>}
              </div>
            </div>
          ))}
          {debounced.length >= 2 && !search.isFetching && tokens.length === 0 && !search.isError && <div className="palette-group">No tokens match “{debounced}”</div>}
        </div>
      </div>
    </>
  );
}

/** App chrome: sidebar, command palette and the scroll region pages render into. */
export function Shell({ children }: { children: ReactNode }) {
  return (
    <div className="shell">
      <Sidebar />
      <div className="main">{children}</div>
      <CommandPalette />
    </div>
  );
}

export function TopBar({ crumbs, children }: { crumbs: ReactNode[]; children?: ReactNode }) {
  return (
    <header className="topbar">
      <div className="crumbs">
        {crumbs.map((c, i) => (
          <span key={i} style={{ display: "contents" }}>
            {i > 0 && <span className="faint">/</span>}
            {c}
          </span>
        ))}
      </div>
      <span className="grow" />
      {children}
    </header>
  );
}
