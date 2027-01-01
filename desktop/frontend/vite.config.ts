import { defineConfig } from "vitest/config";
import { existsSync, readFileSync } from "node:fs";
import { availableParallelism } from "node:os";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { productInfo } from "./src/product.ts";

// Keep the release notes usable offline without shipping the full history
// or granting the development server access to the repository root.
function releaseNotes(suffix = "") {
  const file = new URL(`../../.github/release-notes/v${productInfo.version}${suffix}.md`, import.meta.url);
  return existsSync(file) ? readFileSync(file, "utf8").trim() : "";
}

// https://vitejs.dev/config/
export default defineConfig({
  define: {
    __CURRENT_RELEASE_NOTES__: JSON.stringify({ zh: releaseNotes(), en: releaseNotes(".en") }),
    __PROJECT_LICENSE__: JSON.stringify(readFileSync(new URL("../../LICENSE", import.meta.url), "utf8")),
  },
  // Only curated resources ship with the UI. Never include legacy or
  // user-created files from the old public/skins directory.
  publicDir: "static",
  build: {
    rolldownOptions: {
      output: {
        // Only group the startup graph. A package may also export controls
        // (tables, color pickers, etc.) needed exclusively on lazy pages.
        codeSplitting: {
          groups: [
            { name: "react", tags: ["$initial"], test: /[/\\]node_modules[/\\](?:react|react-dom|scheduler)[/\\]/, priority: 3 },
            { name: "motion", tags: ["$initial"], test: /[/\\]node_modules[/\\](?:framer-motion|motion|motion-dom|motion-utils)[/\\]/, priority: 2 },
            { name: "vendor", tags: ["$initial"], test: /[/\\]node_modules[/\\]/, priority: 1 },
            // main.tsx awaits the preview, which imports shared shell modules.
            // Keep the entry outside that group so neither waits on itself.
            { name: "shell", tags: ["$initial"], test: /[/\\]src[/\\](?!main\.tsx$)/ },
          ],
        },
      },
    },
  },
  server: {
    host: "127.0.0.1",
    port: Number(process.env.WAILS_VITE_PORT) || 9245,
    strictPort: true,
  },
  test: {
    setupFiles: ["./src/testSetup.ts"],
    // Each UI worker loads jsdom and HeroUI. Avoid paging on many-core hosts.
    maxWorkers: Math.min(4, availableParallelism()),
  },
  plugins: [react(), tailwindcss()],
});
