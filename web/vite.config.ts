import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";

// In development the API runs on :8080; proxying /v1 avoids CORS and lets EventSource work on the same origin.
// In production Caddy serves the built files and proxies /v1 the same way, so VITE_API_URL stays empty.
export default defineConfig({
  plugins: [react()],
  server: { port: 5173, proxy: { "/v1": { target: process.env.VITE_PROXY_TARGET ?? "http://localhost:8080", changeOrigin: true } } },
  build: { sourcemap: true, chunkSizeWarningLimit: 900 },
  // These are integration tests that render the whole app in jsdom; 30s keeps them stable under bun.
  test: { environment: "jsdom", setupFiles: ["./src/test-setup.ts"], css: false, testTimeout: 30000, hookTimeout: 30000 },
});
