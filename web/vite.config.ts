import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

// `npm run dev` proxies the API to a gateway on :5050 (docker compose up).
export default defineConfig({
  plugins: [react()],
  build: { outDir: "../internal/webui/dist", emptyOutDir: true, sourcemap: false, chunkSizeWarningLimit: 1500, assetsInlineLimit: 0 }, // no data: URLs; the CSP blocks them
  server: { proxy: { "/api": "http://localhost:5050", "/auth": "http://localhost:5050" } },
});
