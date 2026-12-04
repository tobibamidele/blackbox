// End-to-end tests of the UI in jsdom. They replay REAL server output (src/fixtures, written by the Go test TestDumpFixtures):
// the investigation JSON, SSE stream, evidence, lookalikes and the canonical bundle bytes. The browser-side hash check below
// therefore proves that bytes produced by the Go server hash to the same value in the browser's Web Crypto.
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, RouterProvider } from "@tanstack/react-router";
import { createAppRouter } from "./router";

// The chart library needs a canvas; the tests care about the data we hand it, not pixels.
vi.mock("lightweight-charts", () => {
  const series = { setData: vi.fn(), priceScale: () => ({ applyOptions: vi.fn() }) };
  return {
    createChart: () => ({ addSeries: () => series, timeScale: () => ({ fitContent: vi.fn(), setVisibleRange: vi.fn() }), remove: vi.fn() }),
    createSeriesMarkers: () => ({ setMarkers: vi.fn() }),
    CandlestickSeries: "candles",
    HistogramSeries: "hist",
    ColorType: { Solid: "solid" },
  };
});

const dir = join(__dirname, "fixtures");
const text = (f: string) => readFileSync(join(dir, f), "utf8");
const json = (f: string) => JSON.parse(text(f));
const meta = json("meta.json");
const investigation = json("investigation.json");

function jsonResponse(body: string) {
  return new Response(body, { status: 200, headers: { "content-type": "application/json" } });
}

beforeEach(() => {
  vi.stubGlobal("fetch", async (input: string) => {
    const path = new URL(input, "http://localhost").pathname;
    if (path.endsWith("/bundle")) return new Response(readFileSync(join(dir, "bundle.bin")), { status: 200, headers: { "X-Bundle-SHA256": meta.bundleHash } });
    if (path.endsWith("/evidence")) return jsonResponse(text("evidence.json"));
    if (path.endsWith("/similar")) return jsonResponse(text("similar.json"));
    if (path.endsWith("/candles")) return jsonResponse(text("candles.json"));
    if (path === `/v1/investigations/${meta.id}`) return jsonResponse(text("investigation.json"));
    if (path === "/v1/investigations") return jsonResponse(text("list.json"));
    if (path === "/v1/trending") return jsonResponse(text("trending.json"));
    if (path === "/v1/search") return jsonResponse(text("search.json"));
    if (path === "/v1/events") return jsonResponse(text("events.json"));
    return new Response(JSON.stringify({ error: { code: "not_found", message: `unmocked ${path}` } }), { status: 404 });
  });

  // Replays the recorded event stream like the browser would, then goes quiet.
  class FakeEventSource {
    static CLOSED = 2;
    readyState = 1;
    onerror: (() => void) | null = null;
    private listeners = new Map<string, EventListener[]>();
    constructor() {
      const blocks = text("stream.txt").trim().split("\n\n");
      setTimeout(() => {
        for (const b of blocks) {
          const f = Object.fromEntries(b.split("\n").map((l) => [l.slice(0, l.indexOf(": ")), l.slice(l.indexOf(": ") + 2)]));
          if (this.readyState === 2) return;
          (this.listeners.get(f.event) ?? []).forEach((h) => h(new MessageEvent(f.event, { data: f.data, lastEventId: f.id })));
        }
      }, 0);
    }
    addEventListener(k: string, h: EventListener) {
      this.listeners.set(k, [...(this.listeners.get(k) ?? []), h]);
    }
    close() {
      this.readyState = 2;
    }
  }
  vi.stubGlobal("EventSource", FakeEventSource);
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function renderAt(path: string) {
  const router = createAppRouter(createMemoryHistory({ initialEntries: [path] }));
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
}

describe("investigation page", () => {
  it("shows the verified report, its evidence, lookalikes, the agent's activity and a browser-side hash check", async () => {
    const user = userEvent.setup();
    renderAt(`/i/${meta.id}`);

    // Report: headline, timeline, hypotheses and the limitations the verifier insists on.
    expect(await screen.findByRole("heading", { level: 1, name: investigation.report.headline })).toBeTruthy();
    // titles can repeat as citation chips (a finding's kind name), so look for at least one of each
    for (const e of investigation.report.timeline) expect(screen.getAllByText(e.title).length).toBeGreaterThan(0);
    expect(screen.getByText("What this cannot show")).toBeTruthy();
    for (const l of investigation.report.limitations) expect(screen.getByText(l)).toBeTruthy();

    // A citation opens the raw rows behind the claim.
    await user.click(document.querySelector<HTMLButtonElement>(".cite")!);
    const drawer = await screen.findByRole("dialog");
    expect(await within(drawer).findAllByText("Candle")).not.toHaveLength(0);
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    // Findings, including the checks that did not fire and why.
    await user.click(screen.getByRole("tab", { name: /Findings/ }));
    expect((await screen.findAllByText("Price crash")).length).toBeGreaterThan(0);
    expect(screen.getByText("Checks that did not fire")).toBeTruthy();
    for (const s of investigation.skipped) expect(screen.getAllByText(s.reason).length).toBeGreaterThan(0);

    // Lookalikes: presented as history, with the not-a-forecast caveat.
    await user.click(screen.getByRole("tab", { name: /Lookalikes/ }));
    expect(await screen.findByText("Closest events")).toBeTruthy();
    expect(screen.getByText(/history, not a forecast/)).toBeTruthy();

    // Activity: the stream shows the verifier rejecting the first report and accepting the second.
    await user.click(screen.getByRole("tab", { name: /Activity/ }));
    expect(await screen.findByText(/Report rejected/)).toBeTruthy();
    expect(screen.getByText(/Report passed the verifier/)).toBeTruthy();

    // Bundle: hash the exact bytes in the browser and compare with the server's hash.
    await user.click(screen.getByRole("tab", { name: /Evidence bundle/ }));
    await user.click(await screen.findByRole("button", { name: /Verify in browser/ }));
    expect(await screen.findByText(/Hash matches/)).toBeTruthy();
  });
});

describe("home", () => {
  it("lists investigations and trending pools, and the command palette searches and opens a pool", async () => {
    const user = userEvent.setup();
    renderAt("/");
    const list = json("list.json").investigations[0];
    expect(await screen.findByText(list.headline)).toBeTruthy();
    expect(await screen.findByText("Trending on Solana")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: /Search a token, symbol or pool address/ }));
    await user.type(await screen.findByRole("textbox", { name: "Search" }), "aaa");
    const option = await screen.findByRole("option", { name: /AAA/ }, { timeout: 3000 });
    await user.click(option);

    // The pool page loads its candles and offers to investigate.
    expect(await screen.findByRole("heading", { level: 1, name: json("candles.json").pool_name })).toBeTruthy();
    expect(screen.getByRole("button", { name: /Detect crash/ })).toBeTruthy();
  });
});
