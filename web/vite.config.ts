import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// Em desenvolvimento a API roda em http://127.0.0.1:8080 (QL_HTTP_ADDR=:8080).
export default defineConfig({
  plugins: [react()],
  build: { outDir: "../internal/web/dist", emptyOutDir: true },
  server: { port: 5173, proxy: { "/api": "http://127.0.0.1:8080" } },
});
