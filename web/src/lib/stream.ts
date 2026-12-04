import { useEffect, useRef, useState } from "react";
import { apiUrl, type StreamEvent } from "../api";

const KINDS: StreamEvent["kind"][] = ["status", "finding", "agent_step", "report", "done", "error"];

/**
 * Subscribes to an investigation's Server-Sent Events. The server replays the whole event log first, so a finished
 * investigation fills the activity feed instantly and a running one keeps streaming. The stream ends after `done` or
 * `error`; we close the EventSource then, otherwise the browser would reconnect forever.
 * `onActivity` fires for every event so the caller can refresh derived data.
 */
export function useInvestigationStream(id: string, onActivity: () => void) {
  const [events, setEvents] = useState<StreamEvent[]>([]);
  const [state, setState] = useState<"connecting" | "live" | "closed">("connecting");
  const cb = useRef(onActivity);
  cb.current = onActivity;

  useEffect(() => {
    setEvents([]);
    setState("connecting");
    const es = new EventSource(apiUrl(`/v1/investigations/${id}/stream`));
    const handle = (e: Event) => {
      // `error` is also the name of the browser's own connection-failure event, which carries no data.
      if (!("data" in e)) return;
      const m = e as MessageEvent;
      let data: unknown = m.data;
      try {
        data = JSON.parse(m.data);
      } catch {
        /* leave as text */
      }
      const ev: StreamEvent = { id: Number(m.lastEventId) || 0, kind: m.type as StreamEvent["kind"], data };
      setEvents((prev) => (ev.id !== 0 && prev.some((p) => p.id === ev.id) ? prev : [...prev, ev]));
      setState("live");
      if (ev.kind === "done" || ev.kind === "error") {
        es.close();
        setState("closed");
      }
      cb.current();
    };
    KINDS.forEach((k) => es.addEventListener(k, handle));
    es.onerror = () => {
      if (es.readyState === EventSource.CLOSED) setState("closed");
    };
    return () => es.close();
  }, [id]);

  return { events, state };
}
