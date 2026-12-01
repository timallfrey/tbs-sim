import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";

// Dev server proxies the API and live feed to tbs-server.
const api = process.env.TBS_API ?? "http://localhost:8090";

export default defineConfig({
  plugins: [react()],
  server: {
    port: 5173,
    proxy: {
      "/api": api,
      "/ws": { target: api, ws: true },
    },
  },
  test: {
    environment: "jsdom",
    globals: true,
    setupFiles: ["./src/test-setup.ts"],
  },
});
