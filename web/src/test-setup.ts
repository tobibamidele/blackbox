import { webcrypto } from "node:crypto";

// jsdom lacks these browser APIs; the app uses them (Web Crypto for hash verification, ResizeObserver for charts, EventSource for SSE).
Object.defineProperty(globalThis, "crypto", { value: webcrypto, configurable: true });
class RO {
  observe() {}
  unobserve() {}
  disconnect() {}
}
(globalThis as any).ResizeObserver = RO;
