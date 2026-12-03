import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

// The dev server forwards the hub API to the hub at its default address, so the browser sees one origin.
const hub = "http://127.0.0.1:7400";

export default defineConfig({
  plugins: [react()],
  // The hub embeds the build and serves it (hub/internal/web).
  build: { outDir: "../hub/internal/web/dist", emptyOutDir: true },
  server: {
    proxy: {
      "/github": hub,
      "/health": hub,
      "/issues": hub,
      "/settings": hub,
      "/workreg": hub,
      "/ws": { target: hub, ws: true },
    },
  },
  test: {
    environment: "jsdom",
    setupFiles: ["src/test-setup.ts"],
  },
});
