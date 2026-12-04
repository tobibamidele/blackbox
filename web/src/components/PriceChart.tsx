import { forwardRef, useEffect, useImperativeHandle, useRef } from "react";
import { CandlestickSeries, ColorType, HistogramSeries, createChart, createSeriesMarkers, type IChartApi, type ISeriesApi, type ISeriesMarkersPluginApi, type SeriesMarker, type Time, type UTCTimestamp } from "lightweight-charts";
import type { Candle } from "../api";

export interface ChartMarker {
  ts: number;
  text: string;
  tone: "crash" | "warn" | "accent";
}

export interface ChartHandle {
  /** Scroll the chart to show [from, to] (unix seconds) with some context around it. */
  focus(from: number, to: number): void;
}

const css = (name: string) => getComputedStyle(document.documentElement).getPropertyValue(name).trim();

/** Candlesticks with a volume histogram and finding markers. Colours come from the design tokens. */
export const PriceChart = forwardRef<ChartHandle, { candles: Candle[]; markers?: ChartMarker[]; height?: number }>(function PriceChart({ candles, markers = [], height = 340 }, ref) {
  const host = useRef<HTMLDivElement>(null);
  const chart = useRef<IChartApi | null>(null);
  const price = useRef<ISeriesApi<"Candlestick"> | null>(null);
  const volume = useRef<ISeriesApi<"Histogram"> | null>(null);
  const markerApi = useRef<ISeriesMarkersPluginApi<Time> | null>(null);

  useImperativeHandle(ref, () => ({
    focus(from, to) {
      const pad = Math.max(600, (to - from) * 1.5);
      chart.current?.timeScale().setVisibleRange({ from: (from - pad) as UTCTimestamp, to: (to + pad) as UTCTimestamp });
    },
  }));

  useEffect(() => {
    if (!host.current) return;
    const c = createChart(host.current, {
      height,
      autoSize: true,
      layout: { background: { type: ColorType.Solid, color: "transparent" }, textColor: css("--muted"), fontFamily: css("--sans"), fontSize: 11 },
      grid: { vertLines: { color: css("--border") }, horzLines: { color: css("--border") } },
      rightPriceScale: { borderColor: css("--border"), scaleMargins: { top: 0.08, bottom: 0.25 } },
      timeScale: { borderColor: css("--border"), timeVisible: true, secondsVisible: false },
      crosshair: { vertLine: { color: css("--faint"), labelBackgroundColor: css("--raised") }, horzLine: { color: css("--faint"), labelBackgroundColor: css("--raised") } },
    });
    const up = css("--ok"), down = css("--crash");
    price.current = c.addSeries(CandlestickSeries, { upColor: up, downColor: down, borderVisible: false, wickUpColor: up, wickDownColor: down, priceFormat: { type: "price", precision: 6, minMove: 0.000001 } });
    volume.current = c.addSeries(HistogramSeries, { priceFormat: { type: "volume" }, priceScaleId: "" });
    volume.current.priceScale().applyOptions({ scaleMargins: { top: 0.8, bottom: 0 } });
    markerApi.current = createSeriesMarkers(price.current, []);
    chart.current = c;
    return () => {
      c.remove();
      chart.current = price.current = volume.current = markerApi.current = null;
    };
  }, [height]);

  useEffect(() => {
    if (!price.current || !volume.current) return;
    const up = css("--ok"), down = css("--crash");
    price.current.setData(candles.map((k) => ({ time: k.ts as UTCTimestamp, open: k.o, high: k.h, low: k.l, close: k.c })));
    volume.current.setData(candles.map((k) => ({ time: k.ts as UTCTimestamp, value: k.v, color: (k.c >= k.o ? up : down) + "66" })));
    chart.current?.timeScale().fitContent();
  }, [candles]);

  useEffect(() => {
    if (!markerApi.current || candles.length === 0) return;
    const colour = { crash: css("--crash"), warn: css("--warn"), accent: css("--accent") };
    const times = candles.map((k) => k.ts);
    // Markers must sit on a bar: snap each to the latest candle at or before its timestamp.
    const snap = (ts: number) => {
      let best = times[0];
      for (const t of times) if (t <= ts) best = t;
      return best;
    };
    const ms: SeriesMarker<Time>[] = markers
      .map((m) => ({ time: snap(m.ts) as UTCTimestamp, position: "aboveBar" as const, shape: "arrowDown" as const, color: colour[m.tone], text: m.text }))
      .sort((a, b) => (a.time as number) - (b.time as number)); // markers must be in time order
    markerApi.current.setMarkers(ms);
  }, [markers, candles]);

  return <div ref={host} className="chart" style={{ height }} role="img" aria-label="Price chart with finding markers" />;
});
