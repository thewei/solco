import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";
import { viteSingleFile } from "vite-plugin-singlefile";

// The Feedback page for a browser (Feedback web entry, 2026-11-15): one self-contained HTML that the broker's web
// listener (internal/feedback/web.go) embeds and serves. Built by `bun run build:web`, which copies the result to
// internal/feedback/web/index.html; the page talks to the broker through src/web-host.ts instead of a MyGo window.
export default defineConfig({
  plugins: [react(), viteSingleFile()],
  // mermaid would inline ~3 MB into the page; the entry draws diagram blocks as source instead.
  resolve: { alias: { mermaid: fileURLToPath(new URL("./src/web-no-mermaid.ts", import.meta.url)) } },
  build: {
    outDir: "dist-web",
    target: ["chrome90", "safari15"],
    rollupOptions: { input: "web.html" },
  },
});
